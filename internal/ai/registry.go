package ai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"compile-sidecar/internal/keyring"
)

const (
	modelsOverrideFile = "models.json"
	modelCacheTTL      = 30 * time.Minute
)

type ModelEntry struct {
	Provider string `json:"provider"`
	APIModel string `json:"apiModel"`
	Type     string `json:"type"` // "gemini", "anthropic", "openai-compatible", "simulation"
	BaseURL  string `json:"baseURL,omitempty"`
}

type ProviderModel struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Provider    string `json:"provider"`
	Description string `json:"description,omitempty"`
}

type cachedModelList struct {
	models    []ProviderModel
	fetchedAt time.Time
}

type Registry struct {
	mu           sync.RWMutex
	store        *keyring.Store
	httpClient   *http.Client
	defaults     map[string]ModelEntry
	healed       map[string]ModelEntry
	liveCache    map[string]cachedModelList
	providerBase map[string]string
}

func NewRegistry(store *keyring.Store, httpClient *http.Client) *Registry {
	return &Registry{
		store:      store,
		httpClient: httpClient,
		healed:     make(map[string]ModelEntry),
		liveCache:  make(map[string]cachedModelList),
		providerBase: map[string]string{
			"openai":      "https://api.openai.com/v1",
			"deepseek":    "https://api.deepseek.com/v1",
			"qwen":        "https://dashscope.aliyuncs.com/compatible-mode/v1",
			"mistral":     "https://api.mistral.ai/v1",
			"nvidia":      "https://integrate.api.nvidia.com/v1",
			"huggingface": "https://api-inference.huggingface.co/v1",
			"groq":        "https://api.groq.com/openai/v1",
		},
		defaults: map[string]ModelEntry{
			// Google Gemini (late-2026 active IDs; auto-heals if future models retire)
			// Google Gemini 4 (first-class) + rolling legacy aliases
			"gemini-4-hydrogen": {Provider: "google", APIModel: "gemini-4-hydrogen", Type: "gemini"},
			"gemini-4-neon":     {Provider: "google", APIModel: "gemini-4-neon", Type: "gemini"},
			"gemini-4-carbon":   {Provider: "google", APIModel: "gemini-4-carbon", Type: "gemini"},
			"gemini-flash":      {Provider: "google", APIModel: "gemini-4-hydrogen", Type: "gemini"},
			"gemini-1.5-flash":  {Provider: "google", APIModel: "gemini-4-hydrogen", Type: "gemini"},
			"gemini-flash-lite": {Provider: "google", APIModel: "gemini-flash-lite-latest", Type: "gemini"},
			"gemini-pro":        {Provider: "google", APIModel: "gemini-4-neon", Type: "gemini"},
			"gemini-1.5-pro":    {Provider: "google", APIModel: "gemini-4-neon", Type: "gemini"},

			// Anthropic Claude
			"claude-sonnet": {Provider: "anthropic", APIModel: "claude-sonnet-5-5", Type: "anthropic"},
			"claude-opus":   {Provider: "anthropic", APIModel: "claude-opus-5-5", Type: "anthropic"},
			"claude-haiku":  {Provider: "anthropic", APIModel: "claude-haiku-5-5", Type: "anthropic"},

			// OpenAI
			"openai-default": {Provider: "openai", APIModel: "gpt-4o", Type: "openai-compatible", BaseURL: "https://api.openai.com/v1"},

			// DeepSeek
			"deepseek-chat": {Provider: "deepseek", APIModel: "deepseek-chat", Type: "openai-compatible", BaseURL: "https://api.deepseek.com/v1"},
			"deepseek-r1":   {Provider: "deepseek", APIModel: "deepseek-reasoner", Type: "openai-compatible", BaseURL: "https://api.deepseek.com/v1"},

			// Qwen
			"qwen-plus":  {Provider: "qwen", APIModel: "qwen-plus", Type: "openai-compatible", BaseURL: "https://dashscope.aliyuncs.com/compatible-mode/v1"},
			"qwen-max":   {Provider: "qwen", APIModel: "qwen-max", Type: "openai-compatible", BaseURL: "https://dashscope.aliyuncs.com/compatible-mode/v1"},
			"qwen-turbo": {Provider: "qwen", APIModel: "qwen-turbo", Type: "openai-compatible", BaseURL: "https://dashscope.aliyuncs.com/compatible-mode/v1"},

			// Mistral
			"mistral-large": {Provider: "mistral", APIModel: "mistral-large-latest", Type: "openai-compatible", BaseURL: "https://api.mistral.ai/v1"},
			"mistral-small": {Provider: "mistral", APIModel: "mistral-small-latest", Type: "openai-compatible", BaseURL: "https://api.mistral.ai/v1"},

			// Nvidia & HuggingFace
			"nvidia-llama-3.1-70b":   {Provider: "nvidia", APIModel: "meta/llama-3.1-70b-instruct", Type: "openai-compatible", BaseURL: "https://integrate.api.nvidia.com/v1"},
			"nvidia-nemotron-4-340b": {Provider: "nvidia", APIModel: "nvidia/nemotron-4-340b-instruct", Type: "openai-compatible", BaseURL: "https://integrate.api.nvidia.com/v1"},
			"hf-llama-3.1-70b":       {Provider: "huggingface", APIModel: "meta-llama/Meta-Llama-3.1-70B-Instruct", Type: "openai-compatible", BaseURL: "https://api-inference.huggingface.co/v1"},

			// Groq (active chat models; retired mixtral/gemma aliases auto-route to active models)
			"groq-llama-3":   {Provider: "groq", APIModel: "llama-3.3-70b-versatile", Type: "openai-compatible", BaseURL: "https://api.groq.com/openai/v1"},
			"groq-llama-70b": {Provider: "groq", APIModel: "llama-3.3-70b-versatile", Type: "openai-compatible", BaseURL: "https://api.groq.com/openai/v1"},
			"groq-llama-8b":  {Provider: "groq", APIModel: "llama-3.1-8b-instant", Type: "openai-compatible", BaseURL: "https://api.groq.com/openai/v1"},
			"groq-gemma":     {Provider: "groq", APIModel: "llama-3.1-8b-instant", Type: "openai-compatible", BaseURL: "https://api.groq.com/openai/v1"},
			"groq-mixtral":   {Provider: "groq", APIModel: "llama-3.3-70b-versatile", Type: "openai-compatible", BaseURL: "https://api.groq.com/openai/v1"},

			// Local / Simulation placeholders
			"gpt-oss-120b": {Provider: "oss", APIModel: "", Type: "simulation"},
			"llama-4":      {Provider: "meta", APIModel: "", Type: "simulation"},
		},
	}
}

// Resolve maps a logical alias OR a raw live provider model ID into a runnable ModelEntry.
func (r *Registry) Resolve(modelID string, providerHint string, customCfg *CustomConfig) (ModelEntry, bool) {
	modelID = strings.TrimSpace(modelID)
	if modelID == "" {
		return ModelEntry{}, false
	}

	// 1. Dynamic custom OpenAI-compatible provider
	if modelID == "custom" {
		apiModel, baseURL := "", ""
		if customCfg != nil {
			apiModel = strings.TrimSpace(customCfg.ModelID)
			baseURL = strings.TrimSpace(customCfg.BaseURL)
		}
		if apiModel == "" || baseURL == "" {
			if saved := r.store.GetCustomConfig(); saved != nil {
				if apiModel == "" {
					if v, ok := saved["modelId"].(string); ok {
						apiModel = strings.TrimSpace(v)
					}
				}
				if baseURL == "" {
					if v, ok := saved["baseURL"].(string); ok {
						baseURL = strings.TrimSpace(v)
					}
				}
			}
		}
		return ModelEntry{
			Provider: "custom",
			APIModel: apiModel,
			Type:     "openai-compatible",
			BaseURL:  strings.TrimRight(baseURL, "/"),
		}, true
	}

	// 2. User-editable %AppData%\compile-editor\models.json override (no recompile needed)
	if overrides := r.loadOverrides(); overrides != nil {
		if entry, ok := overrides[modelID]; ok {
			return r.fillDefaults(entry), true
		}
	}

	// 3. Previously auto-healed mapping in memory
	r.mu.RLock()
	if entry, ok := r.healed[modelID]; ok {
		r.mu.RUnlock()
		return entry, true
	}
	// 4. Built-in logical alias
	if entry, ok := r.defaults[modelID]; ok {
		r.mu.RUnlock()
		return entry, true
	}
	r.mu.RUnlock()

	// 5. Direct pass-through for any live/newly-released raw model ID (e.g. "gemini-4-hydrogen", "claude-haiku-5-5")
	provider := strings.TrimSpace(providerHint)
	if provider == "" {
		provider = inferProviderFromModelID(modelID)
	}
	if provider != "" {
		return r.entryForRawModel(provider, modelID), true
	}

	return ModelEntry{}, false
}

// FirstConfiguredModel returns the first alias whose provider currently has a saved API key.
func (r *Registry) FirstConfiguredModel(configured map[string]bool) string {
	preferredOrder := []string{
		"gemini-flash",
		"claude-sonnet",
		"deepseek-chat",
		"groq-llama-3",
		"openai-default",
		"mistral-large",
		"qwen-plus",
		"nvidia-llama-3.1-70b",
		"hf-llama-3.1-70b",
	}
	for _, id := range preferredOrder {
		if entry, ok := r.defaults[id]; ok && configured[entry.Provider] {
			return id
		}
	}
	if configured["custom"] {
		return "custom"
	}
	return ""
}

// AutoHeal refreshes live models from the provider's API when a model returns 404/deprecated,
// picks the closest active successor, caches it, and returns the repaired entry.
func (r *Registry) AutoHeal(ctx context.Context, logicalID string, failed ModelEntry) (ModelEntry, bool) {
	models, err := r.ListModels(ctx, failed.Provider, true)
	if err != nil || len(models) == 0 {
		return ModelEntry{}, false
	}

	replacement := pickBestReplacement(logicalID, failed.APIModel, models)
	if replacement == "" || replacement == failed.APIModel {
		return ModelEntry{}, false
	}

	repaired := failed
	repaired.APIModel = replacement

	r.mu.Lock()
	r.healed[logicalID] = repaired
	r.mu.Unlock()

	return repaired, true
}

// ListModels queries a provider's live /models endpoint (cached for 30 minutes unless forceRefresh is true).
func (r *Registry) ListModels(ctx context.Context, provider string, forceRefresh bool) ([]ProviderModel, error) {
	provider = strings.TrimSpace(strings.ToLower(provider))
	if provider == "" {
		return nil, errors.New("provider is required")
	}

	if !forceRefresh {
		r.mu.RLock()
		cached, ok := r.liveCache[provider]
		r.mu.RUnlock()
		if ok && time.Since(cached.fetchedAt) < modelCacheTTL {
			return cached.models, nil
		}
	}

	apiKey := r.store.GetRawAPIKey(provider)
	if apiKey == "" {
		return nil, fmt.Errorf(`no API key configured for provider "%s"`, provider)
	}

	var (
		models []ProviderModel
		err    error
	)

	switch provider {
	case "google":
		models, err = r.fetchGeminiModels(ctx, apiKey)
	case "anthropic":
		models, err = r.fetchAnthropicModels(ctx, apiKey)
	case "custom":
		baseURL := ""
		if saved := r.store.GetCustomConfig(); saved != nil {
			if v, ok := saved["baseURL"].(string); ok {
				baseURL = strings.TrimRight(strings.TrimSpace(v), "/")
			}
		}
		if baseURL == "" {
			return nil, errors.New("custom provider baseURL is not configured")
		}
		models, err = r.fetchOpenAICompatibleModels(ctx, provider, baseURL, apiKey)
	default:
		baseURL, ok := r.providerBase[provider]
		if !ok {
			return nil, fmt.Errorf(`model discovery not supported for provider "%s"`, provider)
		}
		models, err = r.fetchOpenAICompatibleModels(ctx, provider, baseURL, apiKey)
	}

	if err != nil {
		return nil, err
	}

	sort.Slice(models, func(i, j int) bool {
		return models[i].ID < models[j].ID
	})

	r.mu.Lock()
	r.liveCache[provider] = cachedModelList{
		models:    models,
		fetchedAt: time.Now(),
	}
	r.mu.Unlock()

	return models, nil
}

// ListAllConfiguredModels queries /models across every provider that has a saved key.
func (r *Registry) ListAllConfiguredModels(ctx context.Context, forceRefresh bool) map[string][]ProviderModel {
	configured := r.store.ConfiguredProviders()
	result := make(map[string][]ProviderModel)
	var mu sync.Mutex
	var wg sync.WaitGroup

	for provider := range configured {
		if provider == "oss" || provider == "meta" {
			continue
		}
		wg.Add(1)
		go func(p string) {
			defer wg.Done()
			listCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
			defer cancel()

			models, err := r.ListModels(listCtx, p, forceRefresh)
			if err == nil && len(models) > 0 {
				mu.Lock()
				result[p] = models
				mu.Unlock()
			}
		}(provider)
	}

	wg.Wait()
	return result
}

func (r *Registry) fetchGeminiModels(ctx context.Context, apiKey string) ([]ProviderModel, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://generativelanguage.googleapis.com/v1beta/models?pageSize=200", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("x-goog-api-key", apiKey)

	resp, err := r.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4*1024*1024))
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("gemini /models HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	var parsed struct {
		Models []struct {
			Name                       string   `json:"name"`
			DisplayName                string   `json:"displayName"`
			Description                string   `json:"description"`
			SupportedGenerationMethods []string `json:"supportedGenerationMethods"`
		} `json:"models"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, err
	}

	var out []ProviderModel
	for _, m := range parsed.Models {
		supportsChat := false
		for _, method := range m.SupportedGenerationMethods {
			if method == "generateContent" {
				supportsChat = true
				break
			}
		}
		if !supportsChat {
			continue
		}
		id := strings.TrimPrefix(m.Name, "models/")
		if isNonChatModelID(id) {
			continue
		}
		name := m.DisplayName
		if name == "" {
			name = id
		}
		out = append(out, ProviderModel{
			ID:          id,
			Name:        name,
			Provider:    "google",
			Description: m.Description,
		})
	}
	return out, nil
}

func (r *Registry) fetchAnthropicModels(ctx context.Context, apiKey string) ([]ProviderModel, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://api.anthropic.com/v1/models?limit=100", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("x-api-key", apiKey)
	req.Header.Set("anthropic-version", "2023-06-01")

	resp, err := r.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(io.LimitReader(resp.Body, 2*1024*1024))
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("anthropic /models HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	var parsed struct {
		Data []struct {
			ID          string `json:"id"`
			DisplayName string `json:"display_name"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, err
	}

	out := make([]ProviderModel, 0, len(parsed.Data))
	for _, m := range parsed.Data {
		name := m.DisplayName
		if name == "" {
			name = m.ID
		}
		out = append(out, ProviderModel{
			ID:       m.ID,
			Name:     name,
			Provider: "anthropic",
		})
	}
	return out, nil
}

func (r *Registry) fetchOpenAICompatibleModels(ctx context.Context, provider, baseURL, apiKey string) ([]ProviderModel, error) {
	endpoint := strings.TrimRight(baseURL, "/") + "/models"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+apiKey)

	resp, err := r.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4*1024*1024))
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("%s /models HTTP %d: %s", provider, resp.StatusCode, strings.TrimSpace(string(body)))
	}

	var parsed struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, err
	}

	out := make([]ProviderModel, 0, len(parsed.Data))
	for _, m := range parsed.Data {
		if m.ID == "" || isNonChatModelID(m.ID) {
			continue
		}
		out = append(out, ProviderModel{
			ID:       m.ID,
			Name:     m.ID,
			Provider: provider,
		})
	}
	return out, nil
}

func (r *Registry) loadOverrides() map[string]ModelEntry {
	if r.store == nil {
		return nil
	}
	raw, err := os.ReadFile(filepath.Join(r.store.ConfigDir(), modelsOverrideFile))
	if err != nil {
		return nil
	}
	var overrides map[string]ModelEntry
	if err := json.Unmarshal(raw, &overrides); err != nil {
		return nil
	}
	return overrides
}

func (r *Registry) fillDefaults(entry ModelEntry) ModelEntry {
	if entry.Type == "" {
		switch entry.Provider {
		case "google":
			entry.Type = "gemini"
		case "anthropic":
			entry.Type = "anthropic"
		default:
			entry.Type = "openai-compatible"
		}
	}
	if entry.Type == "openai-compatible" && entry.BaseURL == "" {
		entry.BaseURL = r.providerBase[entry.Provider]
	}
	return entry
}

func (r *Registry) entryForRawModel(provider, modelID string) ModelEntry {
	return r.fillDefaults(ModelEntry{
		Provider: provider,
		APIModel: modelID,
	})
}

func inferProviderFromModelID(id string) string {
	lower := strings.ToLower(id)
	switch {
	case strings.HasPrefix(lower, "gemini-"):
		return "google"
	case strings.HasPrefix(lower, "claude-"):
		return "anthropic"
	case strings.HasPrefix(lower, "deepseek-"):
		return "deepseek"
	case strings.HasPrefix(lower, "qwen"):
		return "qwen"
	case strings.HasPrefix(lower, "mistral-"), strings.HasPrefix(lower, "codestral"):
		return "mistral"
	case strings.HasPrefix(lower, "gpt-"), strings.HasPrefix(lower, "o1"), strings.HasPrefix(lower, "o3"), strings.HasPrefix(lower, "o4"):
		return "openai"
	default:
		return ""
	}
}
////
func isNonChatModelID(id string) bool {
	lower := strings.ToLower(id)
	skipSubstrings := []string{
		"embed", "whisper", "tts", "audio", "imagen", "veo", "aqa",
		"moderation", "dall-e", "transcribe", "prompt-guard", "safeguard",
		"rerank", "bge-", "realtime", "-live", "nano-banana",
		"lyria", "-image", "robotics", "computer-use", "deep-research", "antigravity",
	}
	for _, s := range skipSubstrings {
		if strings.Contains(lower, s) {
			return true
		}
	}
	return false
}

func pickBestReplacement(logicalID, failedAPIModel string, available []ProviderModel) string {
	hint := strings.ToLower(logicalID + " " + failedAPIModel)
	familyKeywords := []string{"flash-lite", "flash", "carbon", "hydrogen", "neon", "pro", "sonnet", "opus", "haiku", "reasoner", "llama", "qwen", "mistral"}

	var desired []string
	for _, kw := range familyKeywords {
		if strings.Contains(hint, kw) {
			desired = append(desired, kw)
		}
	}

	bestID := ""
	bestScore := -1
	for _, m := range available {
		lower := strings.ToLower(m.ID)
		if lower == strings.ToLower(failedAPIModel) {
			continue
		}
		score := 0
		for _, kw := range desired {
			if strings.Contains(lower, kw) {
				score += 10
			}
		}
		// Prefer official rolling aliases (e.g. gemini-flash-latest, gemini-pro-latest)
		if strings.HasSuffix(lower, "-latest") {
			score += 6
		}
		if !strings.Contains(lower, "preview") && !strings.Contains(lower, "exp") {
			score += 2
		}
		// Deprioritize specialized omni/gemma variants when healing standard chat aliases
		if strings.Contains(lower, "omni") && !strings.Contains(hint, "omni") {
			score -= 5
		}
		if score > bestScore || (score == bestScore && m.ID > bestID) {
			bestScore = score
			bestID = m.ID
		}
	}
	return bestID
}