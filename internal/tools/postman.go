package tools

import (
	"context"
	"io"
	"net/http"
	"strings"
	"time"
)

const maxPostmanBodyBytes = 10 * 1024 * 1024 // 10 MB safety cap

type PostmanOptions struct {
	Method  string            `json:"method,omitempty"`
	Headers map[string]string `json:"headers,omitempty"`
	Body    string            `json:"body,omitempty"`
}

type PostmanResponse struct {
	Success    bool              `json:"success"`
	Status     int               `json:"status,omitempty"`
	StatusText string            `json:"statusText,omitempty"`
	Headers    map[string]string `json:"headers,omitempty"`
	Data       string            `json:"data,omitempty"`
	Error      string            `json:"error,omitempty"`
}

var postmanClient = &http.Client{
	Timeout: 30 * time.Second,
	CheckRedirect: func(req *http.Request, via []*http.Request) error {
		initial := via[0].URL
		if len(via) >= 10 || req.URL.Scheme != initial.Scheme || !strings.EqualFold(req.URL.Host, initial.Host) {
			return http.ErrUseLastResponse
		}
		return nil
	},
}

func DoPostmanRequest(ctx context.Context, rawURL string, opts PostmanOptions) PostmanResponse {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return PostmanResponse{Success: false, Error: "URL is required"}
	}

	method := strings.ToUpper(strings.TrimSpace(opts.Method))
	if method == "" {
		method = http.MethodGet
	}

	var bodyReader io.Reader
	if opts.Body != "" && method != http.MethodGet && method != http.MethodHead {
		bodyReader = strings.NewReader(opts.Body)
	}

	req, err := http.NewRequestWithContext(ctx, method, rawURL, bodyReader)
	if err != nil {
		return PostmanResponse{Success: false, Error: err.Error()}
	}

	for k, v := range opts.Headers {
		if strings.TrimSpace(k) != "" {
			req.Header.Set(k, v)
		}
	}

	resp, err := postmanClient.Do(req)
	if err != nil {
		return PostmanResponse{Success: false, Error: err.Error()}
	}
	defer resp.Body.Close()

	rawBody, err := io.ReadAll(io.LimitReader(resp.Body, maxPostmanBodyBytes))
	if err != nil {
		return PostmanResponse{Success: false, Error: err.Error()}
	}

	headers := make(map[string]string, len(resp.Header))
	for k, vals := range resp.Header {
		headers[strings.ToLower(k)] = strings.Join(vals, ", ")
	}

	statusText := http.StatusText(resp.StatusCode)
	if parts := strings.SplitN(resp.Status, " ", 2); len(parts) == 2 && parts[1] != "" {
		statusText = parts[1]
	}

	return PostmanResponse{
		Success:    true,
		Status:     resp.StatusCode,
		StatusText: statusText,
		Headers:    headers,
		Data:       string(rawBody),
	}
}
