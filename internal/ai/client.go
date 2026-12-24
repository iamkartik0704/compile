package ai

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"compile-sidecar/internal/keyring"
)

const (
	freeMessageLimit = 2
	freeUsageFile    = "free-usage.json"
)

var complexKeywords = []string{
	"fix", "bug", "architect", "complex", "logic",
	"refactor", "debug", "optimize", "design pattern",
	"security", "vulnerability", "error", "crash",
	"performance", "memory leak", "race condition",
}

type CustomConfig struct {
	ModelID string `json:"modelId,omitempty"`
	BaseURL string `json:"baseURL,omitempty"`
}

type PromptConfig struct {
	Model         string        `json:"model,omitempty"`
	Provider      string        `json:"provider,omitempty"`
	EmitEvent     string        `json:"emitEvent,omitempty"`
	Images        []string      `json:"images,omitempty"`
	CustomConfig  *CustomConfig `json:"customConfig,omitempty"`
	Hosted        *HostedConfig `json:"hosted,omitempty"`
	QueueEventID  string        `json:"queueEventId,omitempty"`
	workspaceStep bool
}

type PromptResult struct {
	Status string `json:"status"`
	Model  string `json:"model"`
	Error  string `json:"error,omitempty"`
}

type CompletionResult struct {
	Success bool   `json:"success"`
	Text    string `json:"text,omitempty"`
	Error   string `json:"error,omitempty"`
}

type DebuggerResult struct {
	Success bool   `json:"success"`
	Error   string `json:"error,omitempty"`
}

type Client struct {
	store           *keyring.Store
	registry        *Registry
	streamClient    *http.Client
	proxyURL        string
	appSecret       string
	usageMu         sync.Mutex
	onChunk         func(eventName, chunk string)
	onModelResolved func(model string)
}

func NewClient(
	store *keyring.Store,
	onChunk func(eventName, chunk string),
	onModelResolved func(model string),
) *Client {
	stopRedirect := func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	metaClient := &http.Client{Timeout: 15 * time.Second, CheckRedirect: stopRedirect}
	// No total timeout on streamClient so long code responses aren't cut off mid-stream; ctx handles cancellation.
	streamTransport := &http.Transport{
		Proxy: http.ProxyFromEnvironment,
		DialContext: (&net.Dialer{
			Timeout:   15 * time.Second,
			KeepAlive: 15 * time.Second,
		}).DialContext,
		TLSHandshakeTimeout:   15 * time.Second,
		ResponseHeaderTimeout: 60 * time.Second,
		IdleConnTimeout:       25 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
		// Use HTTP/1.1 for SSE streams to prevent stale pooled HTTP/2 header hangs
		ForceAttemptHTTP2: false,
		TLSNextProto:      make(map[string]func(authority string, c *tls.Conn) http.RoundTripper),
	}
	streamClient := &http.Client{Transport: streamTransport, CheckRedirect: stopRedirect}

	return &Client{
		store:           store,
		registry:        NewRegistry(store, metaClient),
		streamClient:    streamClient,
		proxyURL:        strings.TrimSpace(os.Getenv("VITE_PROXY_URL")),
		appSecret:       strings.TrimSpace(os.Getenv("VITE_APP_SECRET")),
		onChunk:         onChunk,
		onModelResolved: onModelResolved,
	}
}

func (c *Client) ResolveAutoMode(prompt string) string {
	lower := strings.ToLower(prompt)
	isComplex := false
	for _, kw := range complexKeywords {
		if strings.Contains(lower, kw) {
			isComplex = true
			break
		}
	}

	ideal := "gemini-flash"
	if isComplex {
		ideal = "claude-opus"
	}

	configured := c.store.ConfiguredProviders()
	if entry, ok := c.registry.Resolve(ideal, "", nil); ok && configured[entry.Provider] {
		return ideal
	}

	if fallback := c.registry.FirstConfiguredModel(configured); fallback != "" {
		return fallback
	}
	return ideal
}

//////

// func (c *Client) SendPrompt(ctx context.Context, prompt string, cfg PromptConfig) PromptResult {
// 	model := strings.TrimSpace(cfg.Model)
// 	if model == "" || model == "auto" {
// 		model = c.ResolveAutoMode(prompt)
// 	}

// 	c.emitModelResolved(model)

// 	emitEvent := cfg.EmitEvent
// 	if emitEvent == "" {
// 		emitEvent = "ai-stream-chunk"
// 	}

// 	err := c.routeToProvider(ctx, model, prompt, cfg, func(chunk string) {
// 		c.emitChunk(emitEvent, chunk)
// 	})
// 	if err != nil {
// 		c.emitChunk(emitEvent, fmt.Sprintf("\n// ❌ Error: %s\n", err.Error()))
// 		return PromptResult{Status: "error", Model: model, Error: err.Error()}
// 	}

// 	c.emitChunk(emitEvent, "\n")
// 	return PromptResult{Status: "done", Model: model}
// }

// func (c *Client) SendInlinePrompt(ctx context.Context, prompt string, cfg PromptConfig) PromptResult {
// 	model := strings.TrimSpace(cfg.Model)
// 	if model == "" || model == "auto" {
// 		model = c.ResolveAutoMode(prompt)
// 	}

// 	emitEvent := cfg.EmitEvent
// 	if emitEvent == "" {
// 		emitEvent = "inline-ai-stream-chunk"
// 	}

// 	err := c.routeToProvider(ctx, model, prompt, cfg, func(chunk string) {
// 		c.emitChunk(emitEvent, chunk)
// 	})
// 	if err != nil {
// 		c.emitChunk(emitEvent, fmt.Sprintf("\n// ❌ Error: %s\n", err.Error()))
// 		return PromptResult{Status: "error", Model: model, Error: err.Error()}
// 	}
// 	return PromptResult{Status: "done", Model: model}
// }

// func (c *Client) GetCompletion(ctx context.Context, prompt string, cfg PromptConfig) CompletionResult {
// 	model := strings.TrimSpace(cfg.Model)
// 	if model == "" || model == "auto" {
// 		model = c.ResolveAutoMode(prompt)
// 	}

// 	var sb strings.Builder
// 	err := c.routeToProvider(ctx, model, prompt, cfg, func(chunk string) {
// 		if !strings.HasPrefix(chunk, "//") {
// 			sb.WriteString(chunk)
// 		}
// 	})
// 	if err != nil {
// 		return CompletionResult{Success: false, Error: err.Error()}
// 	}
// 	return CompletionResult{Success: true, Text: sb.String()}
// }

// func (c *Client) StreamDebugger(ctx context.Context, prompt string, cfg PromptConfig) DebuggerResult {
// 	model := strings.TrimSpace(cfg.Model)
// 	if model == "" || model == "auto" {
// 		model = c.ResolveAutoMode(prompt)
// 	}

// 	emitEvent := cfg.EmitEvent
// 	if emitEvent == "" {
// 		emitEvent = "ai-debugger-stream"
// 	}

// 	err := c.routeToProvider(ctx, model, prompt, cfg, func(chunk string) {
// 		c.emitChunk(emitEvent, chunk)
// 	})
// 	if err != nil {
// 		c.emitChunk(emitEvent, fmt.Sprintf("\n// ❌ Error: %s\n", err.Error()))
// 		return DebuggerResult{Success: false, Error: err.Error()}
// 	}
// 	return DebuggerResult{Success: true}
// }

func (c *Client) SendPrompt(ctx context.Context, prompt string, cfg PromptConfig) PromptResult {
	model := strings.TrimSpace(cfg.Model)
	if model == "" || model == "auto" {
		model = c.ResolveAutoMode(prompt)
	}

	c.emitModelResolved(model)

	emitEvent := cfg.EmitEvent
	if emitEvent == "" {
		emitEvent = "ai-stream-chunk"
	}

	resolvedModel, err := c.routeToProvider(ctx, model, prompt, cfg, func(chunk string) {
		c.emitChunk(emitEvent, chunk)
	})
	if err != nil {
		c.emitChunk(emitEvent, fmt.Sprintf("\n// ❌ Error: %s\n", err.Error()))
		return PromptResult{Status: "error", Model: resolvedModel, Error: err.Error()}
	}

	c.emitChunk(emitEvent, "\n")
	return PromptResult{Status: "done", Model: resolvedModel}
}

func (c *Client) SendInlinePrompt(ctx context.Context, prompt string, cfg PromptConfig) PromptResult {
	model := strings.TrimSpace(cfg.Model)
	if model == "" || model == "auto" {
		model = c.ResolveAutoMode(prompt)
	}

	emitEvent := cfg.EmitEvent
	if emitEvent == "" {
		emitEvent = "inline-ai-stream-chunk"
	}

	resolvedModel, err := c.routeToProvider(ctx, model, prompt, cfg, func(chunk string) {
		c.emitChunk(emitEvent, chunk)
	})
	if err != nil {
		c.emitChunk(emitEvent, fmt.Sprintf("\n// ❌ Error: %s\n", err.Error()))
		return PromptResult{Status: "error", Model: resolvedModel, Error: err.Error()}
	}
	return PromptResult{Status: "done", Model: resolvedModel}
}

func (c *Client) GetCompletion(ctx context.Context, prompt string, cfg PromptConfig) CompletionResult {
	model := strings.TrimSpace(cfg.Model)
	if model == "" || model == "auto" {
		model = c.ResolveAutoMode(prompt)
	}

	var sb strings.Builder
	_, err := c.routeToProvider(ctx, model, prompt, cfg, func(chunk string) {
		if !strings.HasPrefix(chunk, "//") {
			sb.WriteString(chunk)
		}
	})
	if err != nil {
		return CompletionResult{Success: false, Error: err.Error()}
	}
	return CompletionResult{Success: true, Text: sb.String()}
}

// CompleteWorkspaceStep collects a single tool response without streaming it
// into chat or applying the autocomplete-specific comment filter.
func (c *Client) CompleteWorkspaceStep(ctx context.Context, prompt string, cfg PromptConfig) (string, error) {
	model := strings.TrimSpace(cfg.Model)
	if model == "" || model == "auto" {
		model = c.ResolveAutoMode(prompt)
	}
	cfg.Images = nil
	cfg.workspaceStep = true
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var output strings.Builder
	tooLarge := false
	_, err := c.routeToProvider(ctx, model, prompt, cfg, func(chunk string) {
		if output.Len()+len(chunk) > 64<<10 {
			tooLarge = true
			cancel()
		}
		if !tooLarge {
			output.WriteString(chunk)
		}
	})
	if tooLarge {
		return "", errors.New("the model response exceeds 64 KiB; try a smaller workspace task")
	}
	if err != nil {
		return "", err
	}
	text := output.String()
	if strings.HasPrefix(text, "// ⚠️") {
		return "", errors.New(strings.TrimSpace(strings.TrimPrefix(strings.SplitN(text, "\n", 2)[0], "// ⚠️")))
	}
	if strings.HasPrefix(text, "// ℹ️") {
		return "", errors.New("choose a configured AI provider to run workspace tasks")
	}
	return text, nil
}

func (c *Client) StreamDebugger(ctx context.Context, prompt string, cfg PromptConfig) DebuggerResult {
	model := strings.TrimSpace(cfg.Model)
	if model == "" || model == "auto" {
		model = c.ResolveAutoMode(prompt)
	}

	emitEvent := cfg.EmitEvent
	if emitEvent == "" {
		emitEvent = "ai-debugger-stream"
	}

	_, err := c.routeToProvider(ctx, model, prompt, cfg, func(chunk string) {
		c.emitChunk(emitEvent, chunk)
	})
	if err != nil {
		c.emitChunk(emitEvent, fmt.Sprintf("\n// ❌ Error: %s\n", err.Error()))
		return DebuggerResult{Success: false, Error: err.Error()}
	}
	return DebuggerResult{Success: true}
}

/////

func (c *Client) ListProviderModels(ctx context.Context, provider string, forceRefresh bool) ([]ProviderModel, error) {
	return c.registry.ListModels(ctx, provider, forceRefresh)
}

func (c *Client) ListAllConfiguredModels(ctx context.Context, forceRefresh bool) map[string][]ProviderModel {
	return c.registry.ListAllConfiguredModels(ctx, forceRefresh)
}
func (c *Client) routeToProvider(ctx context.Context, modelID, prompt string, cfg PromptConfig, emit func(string)) (string, error) {
	if modelID == hostedModel {
		return modelID, c.callHosted(ctx, prompt, cfg, emit)
	}
	entry, ok := c.registry.Resolve(modelID, cfg.Provider, cfg.CustomConfig)
	if !ok {
		return modelID, fmt.Errorf("unknown model: %s", modelID)
	}

	if entry.Type == "simulation" {
		emit(fmt.Sprintf("// ℹ️ %s uses local/self-hosted inference.\n// This is a simulated response.\n\n", modelID))
		streamSimulation(ctx, modelID, emit)
		return modelID, nil
	}

	apiKey := c.store.GetRawAPIKey(entry.Provider)
	if apiKey == "" {
		if entry.Provider == "google" && c.proxyURL != "" && c.getFreeMessagesUsed() < freeMessageLimit {
			// Allow free proxy fallback when configured
		} else if entry.Provider == "google" && c.proxyURL != "" {
			emit(fmt.Sprintf(
				"// ⚠️ Free messages (%d/%d) exhausted. No API key configured for \"google\".\n"+
					"// Go to Settings (gear icon) → Select \"google\" → Paste your API key → Save.\n"+
					"// Then try again.\n",
				freeMessageLimit, freeMessageLimit,
			))
			return modelID, nil
		} else {
			emit(fmt.Sprintf(
				"// ⚠️ No API key configured for \"%s\".\n"+
					"// Go to Settings (gear icon) → Select \"%s\" → Paste your API key → Save.\n"+
					"// Then try again.\n",
				entry.Provider, entry.Provider,
			))
			return modelID, nil
		}
	}

	resolvedModel := modelID
	err := c.executeStream(ctx, entry, apiKey, prompt, cfg.Images, emit)

	// Layer 3: Auto-Heal on HTTP 404 / 410 / deprecated model errors
	if err != nil && isModelRetiredError(err) && apiKey != "" {
		if healed, ok := c.registry.AutoHeal(ctx, modelID, entry); ok {
			resolvedModel = healed.APIModel
			c.emitModelResolved(healed.APIModel)
			err = c.executeStream(ctx, healed, apiKey, prompt, cfg.Images, emit)
		}
	}

	if err != nil {
		return resolvedModel, fmt.Errorf("%s", formatUserFriendlyError(entry.Provider, err))
	}
	return resolvedModel, nil
}

// func (c *Client) routeToProvider(ctx context.Context, modelID, prompt string, cfg PromptConfig, emit func(string)) error {
// 	entry, ok := c.registry.Resolve(modelID, cfg.Provider, cfg.CustomConfig)
// 	if !ok {
// 		emit(fmt.Sprintf("// Unknown model: %s\n", modelID))
// 		return nil
// 	}

// 	if entry.Type == "simulation" {
// 		emit(fmt.Sprintf("// ℹ️ %s uses local/self-hosted inference.\n// This is a simulated response.\n\n", modelID))
// 		streamSimulation(ctx, modelID, emit)
// 		return nil
// 	}

// 	apiKey := c.store.GetRawAPIKey(entry.Provider)
// 	if apiKey == "" {
// 		if entry.Provider == "google" && c.proxyURL != "" && c.getFreeMessagesUsed() < freeMessageLimit {
// 			// Allow free proxy fallback when configured
// 		} else if entry.Provider == "google" && c.proxyURL != "" {
// 			emit(fmt.Sprintf(
// 				"// ⚠️ Free messages (%d/%d) exhausted. No API key configured for \"google\".\n"+
// 					"// Go to Settings (gear icon) → Select \"google\" → Paste your API key → Save.\n"+
// 					"// Then try again.\n",
// 				freeMessageLimit, freeMessageLimit,
// 			))
// 			return nil
// 		} else {
// 			emit(fmt.Sprintf(
// 				"// ⚠️ No API key configured for \"%s\".\n"+
// 					"// Go to Settings (gear icon) → Select \"%s\" → Paste your API key → Save.\n"+
// 					"// Then try again.\n",
// 				entry.Provider, entry.Provider,
// 			))
// 			return nil
// 		}
// 	}

// 	err := c.executeStream(ctx, entry, apiKey, prompt, cfg.Images, emit)

// 	// Layer 3: Auto-Heal on HTTP 404 / deprecated model errors
// 	if err != nil && isModelRetiredError(err) && apiKey != "" {
// 		if healed, ok := c.registry.AutoHeal(ctx, modelID, entry); ok {
// 			c.emitModelResolved(healed.APIModel)
// 			err = c.executeStream(ctx, healed, apiKey, prompt, cfg.Images, emit)
// 		}
// 	}

// 	if err != nil {
// 		emit(fmt.Sprintf("\n// ❌ Error: %s\n", formatUserFriendlyError(entry.Provider, err)))
// 	}
// 	return nil
// }

func (c *Client) executeStream(ctx context.Context, entry ModelEntry, apiKey, prompt string, images []string, emit func(string)) error {
	switch entry.Type {
	case "anthropic":
		return c.streamAnthropic(ctx, apiKey, entry.APIModel, prompt, images, emit)
	case "gemini":
		return c.streamGemini(ctx, apiKey, entry.APIModel, prompt, images, emit)
	case "openai-compatible":
		return c.streamOpenAICompatible(ctx, apiKey, entry.BaseURL, entry.APIModel, prompt, images, emit)
	default:
		emit(fmt.Sprintf("// Unknown provider type: %s\n", entry.Type))
		return nil
	}
}

func (c *Client) emitChunk(eventName, chunk string) {
	if c.onChunk != nil {
		c.onChunk(eventName, chunk)
	}
}

func (c *Client) emitModelResolved(model string) {
	if c.onModelResolved != nil {
		c.onModelResolved(model)
	}
}

func (c *Client) getFreeMessagesUsed() int {
	c.usageMu.Lock()
	defer c.usageMu.Unlock()

	raw, err := os.ReadFile(filepath.Join(c.store.ConfigDir(), freeUsageFile))
	if err != nil {
		return 0
	}
	var data struct {
		Count int `json:"count"`
	}
	if json.Unmarshal(raw, &data) != nil {
		return 0
	}
	return data.Count
}

func (c *Client) incrementFreeMessagesUsed() {
	c.usageMu.Lock()
	defer c.usageMu.Unlock()

	p := filepath.Join(c.store.ConfigDir(), freeUsageFile)
	count := 0
	if raw, err := os.ReadFile(p); err == nil {
		var data struct {
			Count int `json:"count"`
		}
		if json.Unmarshal(raw, &data) == nil {
			count = data.Count
		}
	}
	raw, _ := json.Marshal(struct {
		Count int `json:"count"`
	}{Count: count + 1})
	_ = os.WriteFile(p, raw, 0o600)
}
