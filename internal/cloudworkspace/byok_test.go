package cloudworkspace

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"compile-sidecar/internal/ai"
	"compile-sidecar/internal/cirepro"
	"compile-sidecar/internal/workspaceagent"
)

func TestBYOKTaskUsesPassAndSurvivesDesktopDisconnect(t *testing.T) {
	dir := t.TempDir()
	workerKey := strings.Repeat("b", 64)
	key := "sk-or-v1-" + strings.Repeat("f", 64)
	var starts atomic.Int32
	auth := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/auth/v1/user" {
			sendJSON(w, 200, map[string]string{"id": owner, "email_confirmed_at": "2026-12-25"})
			return
		}
		var request map[string]string
		if r.URL.Path != "/functions/v1/ai-credits" || json.NewDecoder(r.Body).Decode(&request) != nil {
			t.Error("unexpected credit service request")
			w.WriteHeader(400)
			return
		}
		switch request["action"] {
		case "cloud_pass_status":
			if r.Header.Get("Authorization") != "Bearer "+owner {
				t.Error("pass lookup needs the user's session")
			}
			expires := time.Now().Add(time.Hour)
			sendJSON(w, 200, cloudPassState{Status: "ok", Remaining: 4, ExpiresAt: &expires})
		case "cloud_pass_start":
			if r.Header.Get("Authorization") != "" || r.Header.Get("X-Compile-Background-Owner") != owner ||
				r.Header.Get("X-Compile-Background-Key") != workerKey || !uuid.MatchString(request["requestId"]) {
				t.Error("pass start did not use the bound worker credential")
			}
			starts.Add(1)
			sendJSON(w, 200, cloudPassState{Status: "started"})
		default:
			t.Error("personal-key task used the hosted AI wallet")
			w.WriteHeader(400)
		}
	}))
	defer auth.Close()
	config := ai.HostedConfig{ProjectURL: auth.URL, PublishableKey: "test-public"}
	runner := func(_ context.Context, archive io.Reader, _, _ string) (cirepro.WorkspaceTestResult, error) {
		data, err := io.ReadAll(archive)
		if err == nil && (bytes.Contains(data, []byte(key)) || !bytes.Contains(data, []byte("return 0"))) {
			t.Error("sandbox received an unexpected snapshot")
		}
		return cirepro.WorkspaceTestResult{Executed: 1}, err
	}
	service, err := NewService(dir, config, workerKey, []string{owner}, runner)
	if err != nil {
		t.Fatal(err)
	}
	service.complete = func(context.Context, string, string, func(string)) (string, error) {
		t.Error("worker used hosted inference for a personal-key task")
		return "", fmt.Errorf("unexpected hosted inference")
	}
	server := httptest.NewServer(service.Handler())
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	submission := &Submission{
		ID: newID(), Label: "fixture", Request: workspaceagent.Request{Task: "Fix the sum", Runner: "node"},
		Snapshot: archiveOf(t, "sum.cjs", "return 1\n"), BYOK: &BYOKRequest{Key: key, Consent: true},
	}
	if _, err := Request(ctx, server.URL, owner, "submit", submission.ID, submission); err == nil {
		t.Fatal("accepted personal-key submission with the pilot disabled")
	}
	// Enable before starting the worker or admitting tasks. Make a fresh server
	// so the feature configuration does not change while requests are served.
	server.Close()
	service.EnableBYOK()
	var calls atomic.Int32
	steps := []string{
		`{"tool":"read","path":"sum.cjs"}`,
		`{"tool":"edit","path":"sum.cjs","search":"return 1","replacement":"return 0"}`,
		`{"tool":"test"}`,
		`{"tool":"finish","summary":"Fixed the initial value."}`,
	}
	service.byok.client = &http.Client{Transport: transportFunc(func(req *http.Request) (*http.Response, error) {
		if req.URL.Scheme != "https" || req.URL.Host != "openrouter.ai" || req.Header.Get("Authorization") != "Bearer "+key {
			t.Error("unexpected OpenRouter endpoint or credential")
		}
		response := httptest.NewRecorder()
		switch req.URL.Path {
		case "/api/v1/key":
			sendJSON(response, 200, map[string]any{"data": map[string]float64{"limit": 1, "limit_remaining": 0.5}})
		case "/api/v1/chat/completions":
			raw, err := io.ReadAll(req.Body)
			if err != nil || bytes.Contains(raw, []byte(key)) || !bytes.Contains(raw, []byte(openRouterWorkspaceModel)) ||
				!bytes.Contains(raw, []byte(`"max_tokens":2048`)) || !bytes.Contains(raw, []byte(`"data_collection":"deny"`)) {
				t.Error("unexpected OpenRouter request limits or credential in prompt")
			}
			at := int(calls.Add(1)) - 1
			if at >= len(steps) {
				t.Error("the model request was replayed")
				return nil, fmt.Errorf("unexpected provider call")
			}
			sendJSON(response, 200, map[string]any{"choices": []any{
				map[string]any{"message": map[string]string{"content": steps[at]}},
			}})
		default:
			t.Error("unexpected OpenRouter path")
			response.WriteHeader(404)
		}
		return response.Result(), nil
	})}
	server = httptest.NewServer(service.Handler())
	defer server.Close()
	submission.BYOK.Consent = false
	if _, err := Request(ctx, server.URL, owner, "submit", submission.ID, submission); err == nil {
		t.Fatal("accepted the key without consent")
	}
	submission.BYOK.Consent = true
	submission.Request.Task = key
	if _, err := Request(ctx, server.URL, owner, "submit", submission.ID, submission); err == nil {
		t.Fatal("accepted a key in the task prompt")
	}
	submission.Request.Task = "Fix the sum"
	if _, err := Request(ctx, server.URL, owner, "submit", submission.ID, submission); err != nil {
		t.Fatal(err)
	}
	if _, err := Request(ctx, server.URL, owner, "cancel", submission.ID, nil); err != nil {
		t.Fatal(err)
	}
	if starts.Load() != 0 || len(service.byok.keys) != 0 {
		t.Fatal("canceling a queued task used a pass start or retained the key")
	}

	submission.ID = newID()
	desktop, disconnect := context.WithCancel(ctx)
	reply, err := Request(desktop, server.URL, owner, "submit", submission.ID, submission)
	disconnect()
	if err != nil || reply.Job.Status != "queued" || reply.Job.Funding != byokFunding {
		t.Fatalf("submit did not return a queued personal-key task: %v", err)
	}
	if _, err := Request(ctx, server.URL, owner, "submit", submission.ID, submission); err != nil {
		t.Fatalf("duplicate submission failed: %v", err)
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
	for reply.Job.active() {
		reply, err = Request(ctx, server.URL, owner, "get", submission.ID, nil)
		if err != nil {
			t.Fatal(err)
		}
		if reply.Job.active() && !sleep(ctx, 20*time.Millisecond) {
			t.Fatal(ctx.Err())
		}
	}
	if reply.Job.Status != "ready" || reply.Job.Result == nil || reply.Job.Result.Verification.Status != "passed" {
		t.Fatalf("unexpected personal-key outcome: %+v", reply.Job)
	}
	if starts.Load() != 1 || int(calls.Load()) != len(steps) {
		t.Fatal("expected one pass start and one model call per step")
	}
	record, err := os.ReadFile(filepath.Join(dir, submission.ID+".json"))
	if err != nil || bytes.Contains(record, []byte(key)) {
		t.Fatal("job could not be read safely without disclosing the credential")
	}
	reopened, err := NewService(dir, config, workerKey, []string{owner}, runner)
	if err != nil || reopened.jobs[submission.ID].Status != "ready" {
		t.Fatalf("reopen completed result: %v", err)
	}
}

func TestRestartDropsQueuedPersonalKeyJobs(t *testing.T) {
	dir := t.TempDir()
	config := ai.HostedConfig{ProjectURL: "http://127.0.0.1", PublishableKey: "test-public"}
	key := strings.Repeat("b", 64)
	runner := func(context.Context, io.Reader, string, string) (cirepro.WorkspaceTestResult, error) {
		return cirepro.WorkspaceTestResult{}, nil
	}
	service, err := NewService(dir, config, key, []string{owner}, runner)
	if err != nil {
		t.Fatal(err)
	}
	task := record{Job: Job{ID: newID(), Status: "queued", Created: time.Now(), Funding: byokFunding}, Owner: owner}
	if err := service.save(task); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(service.snapshotPath(task.ID), []byte("fixture"), 0o600); err != nil {
		t.Fatal(err)
	}
	reopened, err := NewService(dir, config, key, []string{owner}, runner)
	if err != nil {
		t.Fatal(err)
	}
	if reopened.jobs[task.ID].Status != "failed" {
		t.Fatal("a queued personal-key task was recovered without its credential")
	}
	if _, err := os.Stat(service.snapshotPath(task.ID)); !os.IsNotExist(err) {
		t.Fatal("failed personal-key task retained its snapshot")
	}
}
