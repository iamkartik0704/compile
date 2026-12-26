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
const openRouterWorkspaceModel = "qwen/qwen3-coder-next"
const byokMaxOutputTokens = 2048

var errBYOKPass = errors.New("A cloud day pass with a task remaining is required.")

// BYOKRequest is used only on submission. Credentials are never part of a Job.
type BYOKRequest struct {
	Provider string `json:"provider,omitempty"`
	Key      string `json:"key"`
	Consent  bool   `json:"consent"`
}

type keyProvider struct {
	name          string
	model         string
	checkURL      string
	completionURL string
	keyPattern    *regexp.Regexp
}

var keyProviders = map[string]keyProvider{
	byokFunding: {
		name: "OpenRouter", model: openRouterWorkspaceModel,
		checkURL:      "https://openrouter.ai/api/v1/key",
		completionURL: "https://openrouter.ai/api/v1/chat/completions",
		keyPattern:    regexp.MustCompile(`^sk-or-[A-Za-z0-9_-]{20,180}$`),
	},
	"anthropic": {
		name: "Anthropic", model: "claude-haiku-5-5",
		checkURL:      "https://api.anthropic.com/v1/models/claude-haiku-5-5",
		completionURL: "https://api.anthropic.com/v1/messages",
		keyPattern:    regexp.MustCompile(`^sk-ant-api[0-9]{2}-[A-Za-z0-9_-]{20,180}$`),
	},
	"groq": {
		name: "Groq", model: "qwen/qwen3.8-27b",
		checkURL:      "https://api.groq.com/openai/v1/models",
		completionURL: "https://api.groq.com/openai/v1/chat/completions",
		keyPattern:    regexp.MustCompile(`^gsk_[A-Za-z0-9_-]{20,180}$`),
	},
	"gemini": {
		name: "Google Gemini", model: "gemini-3.5-flash-lite",
		checkURL:      "https://generativelanguage.googleapis.com/v1beta/models/gemini-3.5-flash-lite",
		completionURL: "https://generativelanguage.googleapis.com/v1beta/models/gemini-3.5-flash-lite:generateContent",
	},
	"deepseek": {
		name: "DeepSeek", model: "deepseek-flash",
		checkURL:      "https://api.deepseek.com/models",
		completionURL: "https://api.deepseek.com/chat/completions",
	},
	"openai": {
		name: "OpenAI", model: "gpt-5.4-mini",
		checkURL:      "https://api.openai.com/v1/models/gpt-5.4-mini",
		completionURL: "https://api.openai.com/v1/chat/completions",
	},
}

func (b *byokService) provider(funding string) (keyProvider, bool) {
	provider, supported := keyProviders[funding]
	if supported && provider.keyPattern == nil {
		return provider, b != nil && b.privateKeys[funding] != ""
	}
	return provider, b != nil && supported && (provider.name == "OpenRouter" || b.directEnabled)
}

func (p keyProvider) authorize(req *http.Request, key string) {
	switch p.name {
	case "Anthropic":
		req.Header.Set("x-api-key", key)
		req.Header.Set("anthropic-version", "2023-06-01")
	case "Google Gemini":
		req.Header.Set("x-goog-api-key", key)
	default:
		req.Header.Set("Authorization", "Bearer "+key)
	}
}

type byokService struct {
	client        *http.Client
	keys          map[string]string // Protected by Service.mu. Never serialized.
	privateKeys   map[string]string // Set at startup for the single private pilot account.
	directEnabled bool
}

// EnableBYOK must run before serving requests or starting the worker.
func (s *Service) EnableBYOK(directProviders bool) {
	s.byok = &byokService{client: networkClient, keys: make(map[string]string), directEnabled: directProviders}
}

var privateProviderKey = regexp.MustCompile(`^[A-Za-z0-9_.-]{20,512}$`)

// EnablePrivateBYOK uses project credentials installed by the operator on their own worker.
func (s *Service) EnablePrivateBYOK(keys map[string]string) error {
	if len(keys) == 0 {
		return nil
	}
	if s.byok == nil || len(s.allowed) != 1 {
		return errors.New("private provider keys require a personal-key worker with exactly one allowed Compile account")
	}
	privateKeys := make(map[string]string, len(keys))
	for id, key := range keys {
		provider, ok := keyProviders[id]
		if !ok || provider.keyPattern != nil || !privateProviderKey.MatchString(key) || strings.HasPrefix(key, "sk-admin-") {
			return errors.New("invalid private inference provider or credential")
		}
		privateKeys[id] = key
	}
	s.byok.privateKeys = privateKeys
	return nil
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
	provider, supported := s.byok.provider(r.Funding)
	if !supported {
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
		return s.byok.complete(ctx, provider, key, prompt)
	}, nil
}

func (b *byokService) checkKey(ctx context.Context, provider keyProvider, key string) error {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, provider.checkURL, nil)
	if err != nil {
		return errors.New("Could not prepare provider key verification.")
	}
	provider.authorize(req, key)
	res, err := b.client.Do(req)
	if err != nil {
		return errors.New("Could not reach " + provider.name + " to verify the API key.")
	}
	if res.StatusCode == http.StatusUnauthorized || res.StatusCode == http.StatusForbidden ||
		res.StatusCode == http.StatusNotFound {
		res.Body.Close()
		return errors.New(provider.name + " rejected the API key or model access.")
	}
	if provider.name != "OpenRouter" {
		var model struct {
			ID   string `json:"id"`
			Name string `json:"name"`
			Data []struct {
				ID string `json:"id"`
			} `json:"data"`
		}
		if err := decodeResponse(res, &model, 128<<10); err != nil {
			return errors.New("Could not verify the API key on " + provider.name + ".")
		}
		if model.ID == provider.model || (provider.name == "Google Gemini" && model.Name == "models/"+provider.model) {
			return nil
		}
		for _, entry := range model.Data {
			if entry.ID == provider.model {
				return nil
			}
		}
		return errors.New("Could not verify model access on " + provider.name + ".")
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

func (b *byokService) complete(ctx context.Context, provider keyProvider, key, prompt string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 75*time.Second)
	defer cancel()
	fields := map[string]any{
		"model":    provider.model,
		"messages": []map[string]string{{"role": "user", "content": prompt}},
	}
	switch provider.name {
	case "Groq":
		fields["max_completion_tokens"] = byokMaxOutputTokens
		fields["reasoning_effort"] = "none"
		fields["response_format"] = map[string]string{"type": "json_object"}
	case "Anthropic":
		fields["max_tokens"] = byokMaxOutputTokens
		fields["thinking"] = map[string]string{"type": "disabled"}
	case "DeepSeek":
		fields["max_tokens"] = byokMaxOutputTokens
		fields["thinking"] = map[string]string{"type": "disabled"}
		fields["response_format"] = map[string]string{"type": "json_object"}
	case "OpenAI":
		fields["max_completion_tokens"] = byokMaxOutputTokens
		fields["reasoning_effort"] = "none"
		fields["response_format"] = map[string]string{"type": "json_object"}
	case "Google Gemini":
		fields = map[string]any{
			"contents": []any{map[string]any{"role": "user", "parts": []map[string]string{{"text": prompt}}}},
			"generationConfig": map[string]any{
				"maxOutputTokens":  byokMaxOutputTokens,
				"responseMimeType": "application/json",
				"thinkingConfig":   map[string]string{"thinkingLevel": "MINIMAL"},
			},
		}
	case "OpenRouter":
		fields["max_tokens"] = byokMaxOutputTokens
		fields["provider"] = map[string]any{"data_collection": "deny", "require_parameters": true}
	}
	payload, err := json.Marshal(fields)
	if err != nil {
		return "", errors.New("Could not prepare the model request.")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, provider.completionURL, bytes.NewReader(payload))
	if err != nil {
		return "", errors.New("Could not prepare the model request.")
	}
	provider.authorize(req, key)
	req.Header.Set("Content-Type", "application/json")
	res, err := b.client.Do(req)
	if err != nil {
		return "", errors.New("The " + provider.name + " request did not complete.")
	}
	switch res.StatusCode {
	case http.StatusUnauthorized, http.StatusForbidden:
		res.Body.Close()
		return "", errors.New(provider.name + " rejected the API key or model access.")
	case http.StatusPaymentRequired:
		res.Body.Close()
		return "", errors.New("Check your " + provider.name + " account balance and spending limits.")
	case http.StatusTooManyRequests:
		res.Body.Close()
		return "", errors.New(provider.name + " reached its rate limit. Try a new task later.")
	case http.StatusServiceUnavailable:
		res.Body.Close()
		return "", errors.New(provider.name + " model is temporarily unavailable. Try a new task later.")
	case http.StatusBadRequest:
		res.Body.Close()
		return "", errors.New(provider.name + " rejected the workspace action request.")
	}
	var reply struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
		Candidates []struct {
			Content struct {
				Parts []struct {
					Text    string `json:"text"`
					Thought bool   `json:"thought"`
				} `json:"parts"`
			} `json:"content"`
		} `json:"candidates"`
	}
	if err := decodeResponse(res, &reply, 128<<10); err != nil {
		return "", errors.New(provider.name + " did not return a workspace response.")
	}
	var content string
	if provider.name == "Anthropic" {
		var message strings.Builder
		for _, block := range reply.Content {
			if block.Type == "text" {
				message.WriteString(block.Text)
			}
		}
		content = message.String()
	} else if provider.name == "Google Gemini" && len(reply.Candidates) == 1 {
		var message strings.Builder
		for _, part := range reply.Candidates[0].Content.Parts {
			if !part.Thought {
				message.WriteString(part.Text)
			}
		}
		content = message.String()
	} else if len(reply.Choices) == 1 {
		content = reply.Choices[0].Message.Content
	}
	if strings.TrimSpace(content) == "" || strings.Contains(content, key) {
		return "", errors.New(provider.name + " returned an unusable workspace response.")
	}
	return content, nil
}
