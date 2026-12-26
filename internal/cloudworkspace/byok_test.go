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
	cases := []struct {
		provider, key, funding, checkURL, completionURL, model, capField string
	}{
		{"", "sk-or-v1-" + strings.Repeat("f", 64), "openrouter",
			"https://openrouter.ai/api/v1/key", "https://openrouter.ai/api/v1/chat/completions",
			"qwen/qwen3-coder-next", "max_tokens"},
		{"openrouter-deepseek", "sk-or-v1-" + strings.Repeat("f", 64), "openrouter-deepseek",
			"https://openrouter.ai/api/v1/key", "https://openrouter.ai/api/v1/chat/completions",
			"deepseek/deepseek-v4.1-flash-1214", "max_tokens"},
		{"openrouter-gemini", "sk-or-v1-" + strings.Repeat("f", 64), "openrouter-gemini",
			"https://openrouter.ai/api/v1/key", "https://openrouter.ai/api/v1/chat/completions",
			"google/gemini-3.5-flash", "max_tokens"},
		{"openrouter-openai", "sk-or-v1-" + strings.Repeat("f", 64), "openrouter-openai",
			"https://openrouter.ai/api/v1/key", "https://openrouter.ai/api/v1/chat/completions",
			"openai/gpt-oss-120b", "max_tokens"},
		{"anthropic", "sk-ant-api03-" + strings.Repeat("a", 64), "anthropic",
			"https://api.anthropic.com/v1/models/claude-haiku-5-5", "https://api.anthropic.com/v1/messages",
			"claude-haiku-5-5", "max_tokens"},
		{"groq", "gsk_" + strings.Repeat("g", 64), "groq",
			"https://api.groq.com/openai/v1/models", "https://api.groq.com/openai/v1/chat/completions",
			"openai/gpt-oss-20b", "max_completion_tokens"},
	}
	for _, tc := range cases {
		t.Run(tc.funding, func(t *testing.T) {
			checkBYOKTask(t, tc.provider, tc.key, tc.funding, tc.checkURL, tc.completionURL, tc.model, tc.capField)
		})
	}
}

func checkBYOKTask(t *testing.T, provider, key, funding, checkURL, completionURL, model, capField string) {
	t.Helper()
	dir := t.TempDir()
	workerKey := strings.Repeat("b", 64)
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
		Snapshot: archiveOf(t, "sum.cjs", "return 1\n"), BYOK: &BYOKRequest{Provider: provider, Key: key, Consent: true},
	}
	if _, err := Request(ctx, server.URL, owner, "submit", submission.ID, submission); err == nil {
		t.Fatal("accepted personal-key submission with the pilot disabled")
	}
	// Enable before starting the worker or admitting tasks. Make a fresh server
	// so the feature configuration does not change while requests are served.
	server.Close()
	direct := funding == "anthropic" || funding == "groq"
	if direct {
		service.EnableBYOK(false)
		openRouterOnly := httptest.NewServer(service.Handler())
		_, err := Request(ctx, openRouterOnly.URL, owner, "submit", submission.ID, submission)
		openRouterOnly.Close()
		if err == nil || !strings.Contains(err.Error(), "provider is unavailable") {
			t.Fatal("direct providers must be gated independently")
		}
	}
	service.EnableBYOK(direct)
	var calls atomic.Int32
	steps := []string{
		`{"tool":"read","path":"sum.cjs"}`,
		`{"tool":"edit","path":"sum.cjs","search":"return 1","replacement":"return 0"}`,
		`{"tool":"test"}`,
		`{"tool":"finish","summary":"Fixed the initial value."}`,
	}
	service.byok.client = &http.Client{Transport: transportFunc(func(req *http.Request) (*http.Response, error) {
		if funding == "anthropic" {
			if req.Header.Get("x-api-key") != key || req.Header.Get("anthropic-version") != "2023-06-01" ||
				req.Header.Get("Authorization") != "" {
				t.Error("unexpected Anthropic authentication")
			}
		} else if req.Header.Get("Authorization") != "Bearer "+key || req.Header.Get("x-api-key") != "" {
			t.Error("unexpected inference authentication")
		}
		response := httptest.NewRecorder()
		switch req.URL.String() {
		case checkURL:
			if req.Method != http.MethodGet {
				t.Error("key verification must use a metadata endpoint")
			}
			switch funding {
			case "anthropic":
				sendJSON(response, 200, map[string]string{"id": model})
			case "groq":
				sendJSON(response, 200, map[string]any{"data": []map[string]string{{"id": model}}})
			default:
				sendJSON(response, 200, map[string]any{"data": map[string]float64{"limit": 1, "limit_remaining": 0.5}})
			}
		case completionURL:
			raw, err := io.ReadAll(req.Body)
			var fields map[string]any
			if req.Method != http.MethodPost || err != nil || bytes.Contains(raw, []byte(key)) ||
				json.Unmarshal(raw, &fields) != nil || fields["model"] != model || fields[capField] != float64(2048) {
				t.Error("unexpected inference request limits or credential in prompt")
			}
			if !direct && !bytes.Contains(raw, []byte(`"data_collection":"deny"`)) {
				t.Error("missing OpenRouter data collection preference")
			}
			useFunction := funding == "groq" || funding == "openrouter-openai"
			if useFunction && (fields["tool_choice"] != "required" ||
				!bytes.Contains(raw, []byte(`"name":"read"`)) || !bytes.Contains(raw, []byte(`"name":"test"`))) {
				t.Error("missing structured workspace action request")
			}
			at := int(calls.Add(1)) - 1
			if at >= len(steps) {
				t.Error("the model request was replayed")
				return nil, fmt.Errorf("unexpected provider call")
			}
			if funding == "anthropic" {
				sendJSON(response, 200, map[string]any{"content": []map[string]string{
					{"type": "thinking", "thinking": "ignore this block"},
					{"type": "text", "text": steps[at]},
				}})
			} else if useFunction {
				var call map[string]any
				if err := json.Unmarshal([]byte(steps[at]), &call); err != nil {
					return nil, err
				}
				name := call["tool"].(string)
				delete(call, "tool")
				args, err := json.Marshal(call)
				if err != nil {
					return nil, err
				}
				sendJSON(response, 200, map[string]any{"choices": []any{
					map[string]any{"message": map[string]any{"tool_calls": []any{
						map[string]any{"type": "function", "function": map[string]string{
							"name": name, "arguments": string(args),
						}},
					}}},
				}})
			} else {
				sendJSON(response, 200, map[string]any{"choices": []any{
					map[string]any{"message": map[string]string{"content": steps[at]}},
				}})
			}
		default:
			t.Error("unexpected inference URL")
			response.WriteHeader(404)
		}
		return response.Result(), nil
	})}
	server = httptest.NewServer(service.Handler())
	defer server.Close()
	submission.BYOK.Provider = "unsupported-provider"
	if _, err := Request(ctx, server.URL, owner, "submit", submission.ID, submission); err == nil {
		t.Fatal("accepted an unsupported provider")
	}
	submission.BYOK.Provider = provider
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
	if err != nil || reply.Job.Status != "queued" || reply.Job.Funding != funding {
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
	for _, funding := range []string{"openrouter", "anthropic", "groq"} {
		t.Run(funding, func(t *testing.T) { checkRestartDropsQueuedPersonalKeyJob(t, funding) })
	}
}

func checkRestartDropsQueuedPersonalKeyJob(t *testing.T, funding string) {
	t.Helper()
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
	task := record{Job: Job{ID: newID(), Status: "queued", Created: time.Now(), Funding: funding}, Owner: owner}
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
