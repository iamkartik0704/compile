package ai

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestHostedCreditsRoute(t *testing.T) {
	var rejectCredits atomic.Bool
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/functions/v1/ai-credits" ||
			r.Header.Get("Authorization") != "Bearer session" || r.Header.Get("apikey") != "public-key" {
			t.Errorf("unexpected request: %s", r.URL.Path)
		}
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body["action"] != "generate" ||
			body["prompt"] != "Explain this code" {
			t.Errorf("unexpected request body: %v (%v)", body, err)
		}
		_, _ = w.Write([]byte(`{"text":"hello","charged":12}`))
	}))
	defer target.Close()

	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if rejectCredits.Load() {
			w.WriteHeader(http.StatusPaymentRequired)
			_, _ = w.Write([]byte(`{"error":"Not enough AI credits."}`))
			return
		}
		http.Redirect(w, r, target.URL, http.StatusTemporaryRedirect)
	}))
	defer gateway.Close()

	c := NewClient(nil, nil, nil)
	cfg := PromptConfig{Hosted: &HostedConfig{
		ProjectURL: target.URL, PublishableKey: "public-key", AccessToken: "session",
	}}
	var answer strings.Builder
	emit := func(text string) { answer.WriteString(text) }
	model, err := c.routeToProvider(context.Background(), hostedModel, "Explain this code", cfg, emit)
	if err != nil || model != hostedModel || answer.String() != "hello" {
		t.Fatalf("model %q, response %q, error %v", model, answer.String(), err)
	}
	cfg.Hosted.ProjectURL = gateway.URL
	rejectCredits.Store(true)
	if err := c.callHosted(context.Background(), "Explain", cfg, emit); err == nil || err.Error() != "Not enough AI credits." {
		t.Fatalf("unexpected out-of-credit result: %v", err)
	}
	rejectCredits.Store(false)
	if err := c.callHosted(context.Background(), "Explain", cfg, emit); err == nil {
		t.Fatal("accepted a redirect")
	}
}

func TestHostedQueueKeepsRequestIDAndSeparatesProgress(t *testing.T) {
	var polls, generated atomic.Int32
	var firstID atomic.Value
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		id, _ := body["requestId"].(string)
		if !queueEventID.MatchString(id) {
			t.Errorf("invalid request ID %q", id)
		}
		if firstID.Load() == nil {
			firstID.Store(id)
		}
		if firstID.Load() != id {
			t.Error("queue and generation request IDs differ")
		}
		if body["queueOnly"] == true {
			if polls.Add(1) == 1 {
				w.Header().Set("Retry-After", "1")
				w.WriteHeader(http.StatusAccepted)
				_, _ = w.Write([]byte(`{"status":"queued"}`))
				return
			}
			_, _ = w.Write([]byte(`{"status":"admitted"}`))
			return
		}
		generated.Add(1)
		_, _ = w.Write([]byte(`{"text":"answer","charged":47}`))
	}))
	defer target.Close()
	const scope = "10000000-0000-4000-8000-000000000001"
	var states []string
	c := NewClient(nil, func(event, state string) {
		if event != "hosted-ai-queue:"+scope {
			t.Errorf("unexpected progress event %q", event)
		}
		states = append(states, state)
	}, nil)
	cfg := PromptConfig{QueueEventID: scope, Hosted: &HostedConfig{
		ProjectURL: target.URL, PublishableKey: "public-key", AccessToken: "session",
	}}
	var output strings.Builder
	err := c.callHosted(context.Background(), "Explain", cfg, func(text string) { output.WriteString(text) })
	if err != nil || output.String() != "answer" || polls.Load() != 2 || generated.Load() != 1 ||
		strings.Join(states, ",") != "queued,clear" {
		t.Fatalf("output %q, polls %d, generations %d, progress %v, error %v", output.String(),
			polls.Load(), generated.Load(), states, err)
	}
}

func TestBackgroundStepUsesWorkerCredentialAndKeepsRequestID(t *testing.T) {
	const owner = "10000000-0000-4000-8000-000000000001"
	key := strings.Repeat("b", 64)
	var requestID atomic.Value
	var generated atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/functions/v1/ai-credits" ||
			r.Header.Get("X-Compile-Background-Owner") != owner ||
			r.Header.Get("X-Compile-Background-Key") != key ||
			r.Header.Get("Authorization") != "" {
			t.Error("the worker must send its own credential and the task owner without a session token")
		}
		var body struct {
			Action        string
			RequestID     string
			WorkspaceStep bool
			QueueOnly     bool
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
			w.WriteHeader(400)
			return
		}
		if !body.WorkspaceStep || body.Action != "generate" || !queueEventID.MatchString(body.RequestID) {
			t.Error("unexpected background model request")
		}
		if body.QueueOnly {
			requestID.Store(body.RequestID)
			_, _ = w.Write([]byte(`{"status":"admitted"}`))
			return
		}
		if requestID.Load() != body.RequestID {
			t.Error("inference and reservation IDs differ")
		}
		generated.Add(1)
		_, _ = w.Write([]byte(`{"text":"finished","charged":47}`))
	}))
	defer target.Close()
	result, err := CompleteBackgroundStep(t.Context(), HostedConfig{
		ProjectURL: target.URL, PublishableKey: "public-key",
	}, owner, key, "Finish the task", func(string) {})
	if err != nil || result != "finished" || generated.Load() != 1 {
		t.Fatalf("background generation result %q, attempts %d, error %v", result, generated.Load(), err)
	}
}
