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
const workspaceActionFunction = "workspace_action"

var workspaceActionTool = map[string]any{
	"type": "function",
	"function": map[string]any{
		"name":        workspaceActionFunction,
		"description": "Send one requested action to the Compile workspace agent.",
		"parameters": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"tool":        map[string]any{"type": "string", "enum": []string{"search", "read", "edit", "test", "finish"}},
				"query":       map[string]string{"type": "string"},
				"path":        map[string]string{"type": "string"},
				"start":       map[string]string{"type": "integer"},
				"lines":       map[string]string{"type": "integer"},
				"search":      map[string]string{"type": "string"},
				"replacement": map[string]string{"type": "string"},
				"create":      map[string]string{"type": "boolean"},
				"summary":     map[string]string{"type": "string"},
			},
			"required":             []string{"tool"},
			"additionalProperties": false,
		},
	},
}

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
	byokFunding:           openRouterProvider(openRouterWorkspaceModel),
	"openrouter-deepseek": openRouterProvider("deepseek/deepseek-v4.1-flash-1214"),
	"openrouter-gemini":   openRouterProvider("google/gemini-3.5-flash"),
	"openrouter-openai":   openRouterProvider("openai/gpt-oss-120b"),
	"anthropic": {
		name: "Anthropic", model: "claude-haiku-5-5",
		checkURL:      "https://api.anthropic.com/v1/models/claude-haiku-5-5",
		completionURL: "https://api.anthropic.com/v1/messages",
		keyPattern:    regexp.MustCompile(`^sk-ant-api[0-9]{2}-[A-Za-z0-9_-]{20,180}$`),
	},
	"groq": {
		name: "Groq", model: "openai/gpt-oss-20b",
		checkURL:      "https://api.groq.com/openai/v1/models",
		completionURL: "https://api.groq.com/openai/v1/chat/completions",
		keyPattern:    regexp.MustCompile(`^gsk_[A-Za-z0-9_-]{20,180}$`),
	},
}

var openRouterKeyPattern = regexp.MustCompile(`^sk-or-[A-Za-z0-9_-]{20,180}$`)

func openRouterProvider(model string) keyProvider {
	return keyProvider{
		name: "OpenRouter", model: model,
		checkURL:      "https://openrouter.ai/api/v1/key",
		completionURL: "https://openrouter.ai/api/v1/chat/completions",
		keyPattern:    openRouterKeyPattern,
	}
}

func (b *byokService) provider(funding string) (keyProvider, bool) {
	provider, supported := keyProviders[funding]
	return provider, b != nil && supported && (provider.name == "OpenRouter" || b.directEnabled)
}

func (p keyProvider) authorize(req *http.Request, key string) {
	if p.name == "Anthropic" {
		req.Header.Set("x-api-key", key)
		req.Header.Set("anthropic-version", "2023-06-01")
		return
	}
	req.Header.Set("Authorization", "Bearer "+key)
}

type byokService struct {
	client        *http.Client
	keys          map[string]string // Protected by Service.mu. Never serialized.
	directEnabled bool
}

// EnableBYOK must run before serving requests or starting the worker.
func (s *Service) EnableBYOK(directProviders bool) {
	s.byok = &byokService{client: networkClient, keys: make(map[string]string), directEnabled: directProviders}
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
			Data []struct {
				ID string `json:"id"`
			} `json:"data"`
		}
		if err := decodeResponse(res, &model, 128<<10); err != nil {
			return errors.New("Could not verify the API key on " + provider.name + ".")
		}
		if provider.name == "Anthropic" && model.ID == provider.model {
			return nil
		}
		if provider.name == "Groq" {
			for _, entry := range model.Data {
				if entry.ID == provider.model {
					return nil
				}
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
	useFunction := provider.name == "Groq" || provider.model == "openai/gpt-oss-120b"
	if useFunction {
		// The provider formats the action. The workspace agent validates and executes it.
		fields["messages"] = []map[string]string{
			{"role": "system", "content": "When the workspace instructions ask for a JSON action, pass that JSON as the arguments of workspace_action. Call workspace_action exactly once. It is the only function you can call."},
			{"role": "user", "content": prompt},
		}
		fields["tools"] = []any{workspaceActionTool}
		fields["tool_choice"] = map[string]any{"type": "function", "function": map[string]string{"name": workspaceActionFunction}}
	}
	switch provider.name {
	case "Groq":
		fields["max_completion_tokens"] = byokMaxOutputTokens
		fields["reasoning_effort"] = "low"
		fields["parallel_tool_calls"] = false
	case "Anthropic":
		fields["max_tokens"] = byokMaxOutputTokens
		fields["thinking"] = map[string]string{"type": "disabled"}
	case "OpenRouter":
		fields["max_tokens"] = byokMaxOutputTokens
		fields["provider"] = map[string]any{"data_collection": "deny", "require_parameters": true}
		if provider.model != openRouterWorkspaceModel {
			fields["reasoning"] = map[string]string{"effort": "low"}
		}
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
	}
	var reply struct {
		Choices []struct {
			Message struct {
				Content   string `json:"content"`
				ToolCalls []struct {
					Type     string `json:"type"`
					Function struct {
						Name      string `json:"name"`
						Arguments string `json:"arguments"`
					} `json:"function"`
				} `json:"tool_calls"`
			} `json:"message"`
		} `json:"choices"`
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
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
	} else if len(reply.Choices) == 1 {
		message := reply.Choices[0].Message
		if useFunction {
			calls := message.ToolCalls
			if len(calls) == 1 && calls[0].Type == "function" && calls[0].Function.Name == workspaceActionFunction {
				content = calls[0].Function.Arguments
			}
		} else {
			content = message.Content
		}
	}
	if strings.TrimSpace(content) == "" || strings.Contains(content, key) {
		return "", errors.New(provider.name + " returned an unusable workspace response.")
	}
	return content, nil
}
