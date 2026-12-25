package cloudworkspace

import (
	"archive/tar"
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"compile-sidecar/internal/ai"
	"compile-sidecar/internal/cirepro"
	"compile-sidecar/internal/workspaceagent"
)

const owner = "10000000-0000-4000-8000-000000000001"
const other = "10000000-0000-4000-8000-000000000002"

func TestCloudWorkspaceContinuesAfterSubmit(t *testing.T) {
	dir := t.TempDir()
	auth := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if id != owner && id != other {
			w.WriteHeader(401)
			return
		}
		switch r.URL.Path {
		case "/auth/v1/user":
			sendJSON(w, 200, map[string]string{"id": id, "email_confirmed_at": "2026-12-01"})
		case "/functions/v1/ai-credits":
			sendJSON(w, 200, map[string]int{"available": 1000})
		default:
			t.Error("unexpected Supabase endpoint")
			w.WriteHeader(404)
		}
	}))
	defer auth.Close()
	config := ai.HostedConfig{ProjectURL: auth.URL, PublishableKey: "test-public"}
	nodeTest := func(_ context.Context, archive io.Reader, runner, project string) (cirepro.WorkspaceTestResult, error) {
		if runner != "node" || project != "." {
			t.Errorf("unexpected test configuration %q %q", runner, project)
		}
		tr := tar.NewReader(archive)
		file, err := tr.Next()
		if err != nil || file.Name != "sum.cjs" {
			t.Errorf("wrong test snapshot: %v", err)
			return cirepro.WorkspaceTestResult{}, err
		}
		raw, err := io.ReadAll(tr)
		if err != nil || string(raw) != "return 0\n" {
			t.Errorf("the proposed change did not reach tests")
		}
		return cirepro.WorkspaceTestResult{Executed: 1}, err
	}
	service, err := NewService(dir, config, strings.Repeat("b", 64), []string{owner, other}, nodeTest)
	if err != nil {
		t.Fatal(err)
	}
	waiting, released := make(chan struct{}), make(chan struct{})
	actions := []string{
		`{"tool":"read","path":"sum.cjs"}`,
		`{"tool":"edit","path":"sum.cjs","search":"return 1","replacement":"return 0"}`,
		`{"tool":"test"}`,
		`{"tool":"finish","summary":"Fixed the initial value."}`,
	}
	service.complete = func(ctx context.Context, id, _ string, report func(string)) (string, error) {
		if id != owner || len(actions) == 0 {
			t.Error("unexpected inference owner or repeated step")
			return "", ctx.Err()
		}
		if len(actions) == 4 {
			report("queued")
			close(waiting)
			select {
			case <-released:
				report("clear")
			case <-ctx.Done():
				return "", ctx.Err()
			}
		}
		step := actions[0]
		actions = actions[1:]
		return step, nil
	}
	server := httptest.NewServer(service.Handler())
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	id := newID()
	submission := &Submission{ID: id, Label: "fixture",
		Request: workspaceagent.Request{Task: "Fix the sum", Runner: "node"}, Snapshot: archiveOf(t, "sum.cjs", "return 1\n")}
	submitCtx, disconnect := context.WithCancel(ctx)
	reply, err := Request(submitCtx, server.URL, owner, "submit", id, submission)
	disconnect()
	if err != nil || reply.Job.Status != "queued" {
		t.Fatalf("submit: %+v, %v", reply, err)
	}
	duplicate, err := Request(ctx, server.URL, owner, "submit", id, submission)
	if err != nil || duplicate.Job.ID != id {
		t.Fatalf("idempotent submission: %+v, %v", duplicate, err)
	}
	otherJob := *submission
	otherJob.ID = newID()
	if _, err := Request(ctx, server.URL, owner, "submit", otherJob.ID, &otherJob); err == nil {
		t.Fatal("accepted a second active task for the same account")
	}
	if _, err := Request(ctx, server.URL, other, "get", id, nil); err == nil {
		t.Fatal("another account could read the task")
	}
	if _, err := Request(ctx, server.URL, other, "cancel", id, nil); err == nil {
		t.Fatal("another account could cancel the task")
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		service.Run(ctx)
	}()
	defer func() {
		cancel()
		<-done
	}()
	select {
	case <-waiting:
	case <-ctx.Done():
		t.Fatal("the worker did not reach the inference queue")
	}
	reply, err = Request(ctx, server.URL, owner, "get", id, nil)
	if err != nil || reply.Job.Status != "waiting-for-ai" {
		t.Fatalf("waiting for AI: %+v, %v", reply, err)
	}
	close(released)
	for {
		reply, err = Request(ctx, server.URL, owner, "get", id, nil)
		if err != nil {
			t.Fatal(err)
		}
		if !reply.Job.active() {
			break
		}
		if !sleep(ctx, 20*time.Millisecond) {
			t.Fatal(ctx.Err())
		}
	}
	result := reply.Job.Result
	if reply.Job.Status != "ready" || result == nil || result.Verification.Status != "passed" ||
		len(result.Edits) != 1 || result.Edits[0].Before != "return 1\n" || result.Edits[0].After != "return 0\n" {
		t.Fatalf("unexpected task result: %+v", reply.Job)
	}
	if _, err := os.Stat(service.snapshotPath(id)); !os.IsNotExist(err) {
		t.Fatal("finished task snapshot was retained")
	}
	cancel()
	<-done
	reopened, err := NewService(dir, config, strings.Repeat("b", 64), []string{owner, other}, nodeTest)
	if err != nil || reopened.jobs[id].Result == nil {
		t.Fatalf("reopen saved job: %v", err)
	}
}

func TestCloudWorkspaceRejectsCredentialArchive(t *testing.T) {
	data := archiveOf(t, ".env", "fixture")
	if workspaceagent.ValidateCloudSnapshot(data) == nil {
		t.Fatal("accepted a credential file in a manually constructed archive")
	}
}

func archiveOf(t *testing.T, name, text string) []byte {
	t.Helper()
	var archive bytes.Buffer
	tw := tar.NewWriter(&archive)
	if err := tw.WriteHeader(&tar.Header{Name: name, Size: int64(len(text)), Mode: 0o644}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write([]byte(text)); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	return archive.Bytes()
}
