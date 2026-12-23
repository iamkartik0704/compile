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
		var body map[string]string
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
