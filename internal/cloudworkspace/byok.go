package cloudworkspace

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"time"

	"compile-sidecar/internal/workspaceagent"
)

const byokFunding = "openrouter"
const openRouterAPI = "https://openrouter.ai/api/v1"
const openRouterWorkspaceModel = "qwen/qwen3-coder-next"

var openRouterKey = regexp.MustCompile(`^sk-or-[A-Za-z0-9_-]{20,180}$`)
var errBYOKPass = errors.New("A cloud day pass with a task remaining is required.")

// BYOKRequest is used only on submission. Credentials are never part of a Job.
type BYOKRequest struct {
	Key     string `json:"key"`
	Consent bool   `json:"consent"`
}

type byokService struct {
	client *http.Client
	keys   map[string]string // Protected by Service.mu. Never serialized.
}

// EnableBYOK must run before serving requests or starting the worker.
func (s *Service) EnableBYOK() {
	s.byok = &byokService{client: networkClient, keys: make(map[string]string)}
}

type cloudPassState struct {
	Status    string     `json:"status"`
	Remaining int        `json:"remaining"`
	ExpiresAt *time.Time `json:"expiresAt"`
}

func (s *Service) cloudPass(ctx context.Context, token, owner, action, id string) (cloudPassState, error) {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	body, err := json.Marshal(map[string]string{"action": "cloud_pass_" + action, "requestId": id})
	if err != nil {
		return cloudPassState{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		s.auth.ProjectURL+"/functions/v1/ai-credits", bytes.NewReader(body))
	if err != nil {
		return cloudPassState{}, err
	}
	req.Header.Set("apikey", s.auth.PublishableKey)
	req.Header.Set("Content-Type", "application/json")
	if action == "start" {
		req.Header.Set("X-Compile-Background-Owner", owner)
		req.Header.Set("X-Compile-Background-Key", s.backgroundKey)
	} else {
		req.Header.Set("Authorization", token)
	}
	res, err := networkClient.Do(req)
	if err != nil {
		return cloudPassState{}, err
	}
	var state cloudPassState
	err = decodeResponse(res, &state, 16<<10)
	return state, err
}

func (state cloudPassState) active(now time.Time) bool {
	return state.Status == "ok" && state.Remaining > 0 &&
		state.ExpiresAt != nil && state.ExpiresAt.After(now)
}

func (s *Service) startBYOK(ctx context.Context, r record) (workspaceagent.Completer, error) {
	if s.byok == nil {
		return nil, errBYOKPass
	}
	s.mu.Lock()
	key := s.byok.keys[r.ID]
	delete(s.byok.keys, r.ID)
	s.mu.Unlock()
	if key == "" || ctx.Err() != nil {
		return nil, errBYOKPass
	}
	state, err := s.cloudPass(ctx, "", r.Owner, "start", r.ID)
	if err != nil {
		return nil, err
	}
	if state.Status != "started" {
		return nil, errBYOKPass
	}
	return func(ctx context.Context, prompt string) (string, error) {
		return s.byok.complete(ctx, key, prompt)
	}, nil
}

func (b *byokService) checkKey(ctx context.Context, key string) error {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, openRouterAPI+"/key", nil)
	if err != nil {
		return errors.New("Could not prepare OpenRouter key verification.")
	}
	req.Header.Set("Authorization", "Bearer "+key)
	res, err := b.client.Do(req)
	if err != nil {
		return errors.New("Could not reach OpenRouter to verify the API key.")
	}
	if res.StatusCode == http.StatusUnauthorized || res.StatusCode == http.StatusForbidden {
		res.Body.Close()
		return errors.New("OpenRouter rejected this API key.")
	}
	var reply struct {
		Data struct {
			Limit         *float64 `json:"limit"`
			Remaining     *float64 `json:"limit_remaining"`
			ManagementKey bool     `json:"is_management_key"`
		} `json:"data"`
	}
	if err := decodeResponse(res, &reply, 32<<10); err != nil {
		return errors.New("Could not verify the OpenRouter API key.")
	}
	if reply.Data.ManagementKey || reply.Data.Limit == nil || *reply.Data.Limit <= 0 {
		return errors.New("Use a dedicated OpenRouter inference key with a spending limit.")
	}
	if reply.Data.Remaining == nil || *reply.Data.Remaining <= 0 {
		return errors.New("This OpenRouter key has reached its spending limit.")
	}
	return nil
}

func (b *byokService) complete(ctx context.Context, key, prompt string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 75*time.Second)
	defer cancel()
	payload, err := json.Marshal(map[string]any{
		"model":      openRouterWorkspaceModel,
		"messages":   []map[string]string{{"role": "user", "content": prompt}},
		"max_tokens": 2048,
		"provider":   map[string]any{"data_collection": "deny", "require_parameters": true},
	})
	if err != nil {
		return "", errors.New("Could not prepare the OpenRouter request.")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, openRouterAPI+"/chat/completions", bytes.NewReader(payload))
	if err != nil {
		return "", errors.New("Could not prepare the OpenRouter request.")
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Content-Type", "application/json")
	res, err := b.client.Do(req)
	if err != nil {
		return "", errors.New("The OpenRouter request did not complete.")
	}
	switch res.StatusCode {
	case http.StatusUnauthorized, http.StatusForbidden:
		res.Body.Close()
		return "", errors.New("OpenRouter rejected the API key or model access.")
	case http.StatusPaymentRequired:
		res.Body.Close()
		return "", errors.New("Check the OpenRouter account balance and key spending limit.")
	case http.StatusTooManyRequests:
		res.Body.Close()
		return "", errors.New("OpenRouter reached its rate limit. Try a new task later.")
	}
	var reply struct {
		Choices []struct {
			Message struct{ Content string } `json:"message"`
		} `json:"choices"`
	}
	if err := decodeResponse(res, &reply, 128<<10); err != nil || len(reply.Choices) != 1 {
		return "", errors.New("OpenRouter did not return a workspace response.")
	}
	content := reply.Choices[0].Message.Content
	if strings.TrimSpace(content) == "" || strings.Contains(content, key) {
		return "", errors.New("OpenRouter returned an unusable workspace response.")
	}
	return content, nil
}
