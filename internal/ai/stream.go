package ai

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

type apiError struct {
	StatusCode int
	Message    string
}

func (e *apiError) Error() string {
	if e.StatusCode > 0 {
		return fmt.Sprintf("HTTP %d: %s", e.StatusCode, e.Message)
	}
	return e.Message
}

// func isModelRetiredError(err error) bool {
// 	var ae *apiError
// 	if !errors.As(err, &ae) {
// 		return false
// 	}
// 	lower := strings.ToLower(ae.Message)
// 	if ae.StatusCode == http.StatusNotFound {
// 		return true
// 	}
// 	if ae.StatusCode == http.StatusBadRequest {
// 		for _, marker := range []string{
// 			"not found", "model_not_found", "does not exist",
// 			"deprecated", "decommissioned", "no longer supported", "invalid model",
// 		} {
// 			if strings.Contains(lower, marker) {
// 				return true
// 			}
// 		}
// 	}
// 	return false
// }
func isModelRetiredError(err error) bool {
	var ae *apiError
	if !errors.As(err, &ae) {
		return false
	}
	lower := strings.ToLower(ae.Message)
	if ae.StatusCode == http.StatusNotFound || ae.StatusCode == http.StatusGone {
		return true
	}
	if ae.StatusCode == http.StatusBadRequest {
		for _, marker := range []string{
			"not found", "model_not_found", "does not exist",
			"deprecated", "decommissioned", "retired", "shut down",
			"no longer supported", "no longer available", "invalid model",
		} {
			if strings.Contains(lower, marker) {
				return true
			}
		}
	}
	return false
}
func parseDataURL(dataURL string) (mimeType, base64Data string, ok bool) {
	comma := strings.Index(dataURL, ",")
	if comma <= 0 {
		return "", "", false
	}
	header := dataURL[:comma]
	base64Data = dataURL[comma+1:]
	colon := strings.Index(header, ":")
	semi := strings.Index(header, ";")
	if colon < 0 || semi <= colon {
		return "", "", false
	}
	return header[colon+1 : semi], base64Data, true
}

func (c *Client) streamAnthropic(ctx context.Context, apiKey, apiModel, prompt string, images []string, emit func(string)) error {
	var content any = prompt
	if len(images) > 0 {
		blocks := make([]map[string]any, 0, len(images)+1)
		for _, img := range images {
			if mimeType, b64, ok := parseDataURL(img); ok {
				blocks = append(blocks, map[string]any{
					"type": "image",
					"source": map[string]any{
						"type":       "base64",
						"media_type": mimeType,
						"data":       b64,
					},
				})
			}
		}
		blocks = append(blocks, map[string]any{"type": "text", "text": prompt})
		content = blocks
	}

	payload := map[string]any{
		"model":      apiModel,
		"max_tokens": 4096,
		"stream":     true,
		"messages": []map[string]any{
			{"role": "user", "content": content},
		},
	}

	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://api.anthropic.com/v1/messages", bytes.NewReader(bodyBytes))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-api-key", apiKey)
	req.Header.Set("anthropic-version", "2023-06-01")

	resp, err := c.streamClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		return readAPIError(resp)
	}

	return scanSSE(resp.Body, func(data string) {
		var ev struct {
			Type  string `json:"type"`
			Delta struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"delta"`
		}
		if json.Unmarshal([]byte(data), &ev) == nil && ev.Type == "content_block_delta" && ev.Delta.Type == "text_delta" && ev.Delta.Text != "" {
			emit(ev.Delta.Text)
		}
	})
}

func (c *Client) streamGemini(ctx context.Context, apiKey, apiModel, prompt string, images []string, emit func(string)) error {
	baseURL := "https://generativelanguage.googleapis.com"
	useProxy := false
	if apiKey == "" {
		if c.proxyURL == "" {
			return errors.New("no Google API key configured and proxy URL is not set")
		}
		useProxy = true
		baseURL = strings.TrimRight(c.proxyURL, "/")
	}

	endpoint := fmt.Sprintf("%s/v1beta/models/%s:streamGenerateContent?alt=sse", baseURL, url.PathEscape(apiModel))

	parts := make([]map[string]any, 0, len(images)+1)
	parts = append(parts, map[string]any{"text": prompt})
	for _, img := range images {
		if mimeType, b64, ok := parseDataURL(img); ok {
			parts = append(parts, map[string]any{
				"inlineData": map[string]any{
					"mimeType": mimeType,
					"data":     b64,
				},
			})
		}
	}

	payload := map[string]any{
		"contents": []map[string]any{
			{"role": "user", "parts": parts},
		},
	}

	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(bodyBytes))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if useProxy {
		req.Header.Set("X-App-Secret", c.appSecret)
	} else {
		req.Header.Set("x-goog-api-key", apiKey)
	}

	resp, err := c.streamClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		return readAPIError(resp)
	}

	if useProxy {
		c.incrementFreeMessagesUsed()
	}

	return scanSSE(resp.Body, func(data string) {
		var chunk struct {
			Candidates []struct {
				Content struct {
					Parts []struct {
						Text string `json:"text"`
					} `json:"parts"`
				} `json:"content"`
			} `json:"candidates"`
		}
		if json.Unmarshal([]byte(data), &chunk) == nil {
			for _, cand := range chunk.Candidates {
				for _, part := range cand.Content.Parts {
					if part.Text != "" {
						emit(part.Text)
					}
				}
			}
		}
	})
}

func (c *Client) streamOpenAICompatible(ctx context.Context, apiKey, baseURL, apiModel, prompt string, images []string, emit func(string)) error {
	if baseURL == "" {
		baseURL = "https://api.openai.com/v1"
	}
	endpoint := strings.TrimRight(baseURL, "/") + "/chat/completions"

	var content any = prompt
	if len(images) > 0 {
		parts := make([]map[string]any, 0, len(images)+1)
		parts = append(parts, map[string]any{"type": "text", "text": prompt})
		for _, img := range images {
			parts = append(parts, map[string]any{
				"type":      "image_url",
				"image_url": map[string]any{"url": img},
			})
		}
		content = parts
	}

	payload := map[string]any{
		"model":      apiModel,
		"stream":     true,
		"max_tokens": 4096,
		"messages": []map[string]any{
			{"role": "user", "content": content},
		},
	}

	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(bodyBytes))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+apiKey)
	if strings.Contains(baseURL, "openrouter.ai") {
		req.Header.Set("HTTP-Referer", "https://github.com/comiple/ide")
		req.Header.Set("X-Title", "comiple IDE")
	}

	resp, err := c.streamClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		return readAPIError(resp)
	}

	return scanSSE(resp.Body, func(data string) {
		var chunk struct {
			Choices []struct {
				Delta struct {
					Content string `json:"content"`
				} `json:"delta"`
			} `json:"choices"`
		}
		if json.Unmarshal([]byte(data), &chunk) == nil && len(chunk.Choices) > 0 {
			if text := chunk.Choices[0].Delta.Content; text != "" {
				emit(text)
			}
		}
	})
}

func streamSimulation(ctx context.Context, modelID string, emit func(string)) {
	type sim struct {
		tokens []string
		delays []int
	}
	responses := map[string]sim{
		"gpt-oss-120b": {
			tokens: []string{"// GPT-OSS 120B (Simulated — no hosted API)\n", "export ", "default ", "function ", "handler(", "req, res", ") {\n", "  const { ", "prompt ", "} = req.body;\n", "  const result ", "= model.", "generate(prompt);\n", "  res.json({ result });\n", "}"},
			delays: []int{80, 40, 40, 40, 40, 40, 30, 40, 30, 40, 50, 30, 50, 50, 30},
		},
		"llama-4": {
			tokens: []string{"// Llama 4 Open Source (Simulated — no hosted API)\n", "import ", "torch\n", "from ", "transformers ", "import ", "AutoModelForCausalLM\n\n", "model ", "= AutoModelForCausalLM.", "from_pretrained(\n", "  \"meta-llama/Llama-4\"\n", ")\n", "output = ", "model.generate(", "input_ids, ", "max_length=512", ")\n"},
			delays: []int{90, 40, 30, 30, 50, 30, 60, 20, 40, 60, 50, 50, 30, 40, 50, 40, 50},
		},
	}

	s, ok := responses[modelID]
	if !ok {
		emit(fmt.Sprintf("// No simulation available for model: %s\n", modelID))
		return
	}

	for i, tok := range s.tokens {
		delay := 80
		if i < len(s.delays) {
			delay = s.delays[i]
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Duration(delay) * time.Millisecond):
			emit(tok)
		}
	}
}

func scanSSE(body io.Reader, onData func(string)) error {
	scanner := bufio.NewScanner(body)
	// Raise max line buffer to 2 MB so large SSE chunks don't hit bufio.ErrTooLong
	scanner.Buffer(make([]byte, 0, 64*1024), 2*1024*1024)

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "" || data == "[DONE]" {
			continue
		}
		onData(data)
	}
	return scanner.Err()
}

func readAPIError(resp *http.Response) error {
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 16*1024))
	msg := strings.TrimSpace(string(raw))

	// Extract clean message from standard JSON error envelopes if present
	var envelope struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
		Message string `json:"message"`
	}
	if json.Unmarshal(raw, &envelope) == nil {
		if envelope.Error.Message != "" {
			msg = envelope.Error.Message
		} else if envelope.Message != "" {
			msg = envelope.Message
		}
	}
	if msg == "" {
		msg = resp.Status
	}
	return &apiError{StatusCode: resp.StatusCode, Message: msg}
}

func formatUserFriendlyError(provider string, err error) string {
	msg := err.Error()
	lower := strings.ToLower(msg)

	switch {
	case strings.Contains(lower, "401") || strings.Contains(lower, "authentication") || strings.Contains(lower, "invalid_api_key") || strings.Contains(lower, "unauthorized"):
		return fmt.Sprintf(`Invalid API key for "%s". Please check your key in Settings.`, provider)
	case strings.Contains(lower, "429") || strings.Contains(lower, "rate_limit") || strings.Contains(lower, "rate limit"):
		return fmt.Sprintf(`Rate limit exceeded for "%s". Please wait a moment and try again.`, provider)
	case strings.Contains(lower, "insufficient_quota") || strings.Contains(lower, "billing"):
		return fmt.Sprintf(`Billing/quota issue with your "%s" account. Check your API plan.`, provider)
	case strings.Contains(lower, "no such host") || strings.Contains(lower, "connection refused") || strings.Contains(lower, "dial tcp"):
		return fmt.Sprintf(`Network error — cannot reach "%s" API. Check your internet connection.`, provider)
	case strings.Contains(lower, "503") || strings.Contains(lower, "overloaded") || strings.Contains(lower, "high demand") || strings.Contains(lower, "service unavailable"):
		return fmt.Sprintf(`API Overloaded: "%s" is currently experiencing high demand. Please try again later.`, provider)
	case strings.Contains(lower, "500") || strings.Contains(lower, "502"):
		return fmt.Sprintf(`Server Error: The "%s" API is currently down or unresponsive.`, provider)
	case strings.Contains(lower, "timeout") || strings.Contains(lower, "deadline exceeded"):
		return fmt.Sprintf(`Request to "%s" timed out waiting for a response. Please try again.`, provider)
	default:
		return msg
	}
}
