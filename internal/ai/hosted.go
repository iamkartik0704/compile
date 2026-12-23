package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const hostedModel = "compile-hosted"

type HostedConfig struct {
	ProjectURL     string `json:"projectURL"`
	PublishableKey string `json:"publishableKey"`
	AccessToken    string `json:"accessToken"`
}

func (c *Client) callHosted(ctx context.Context, prompt string, cfg PromptConfig, emit func(string)) error {
	if len(cfg.Images) != 0 {
		return errors.New("Compile-hosted AI supports text only. Remove the image attachments or choose a model with your own API key")
	}
	hosted := cfg.Hosted
	if hosted == nil || hosted.AccessToken == "" || hosted.PublishableKey == "" {
		return errors.New("sign in to use Compile AI credits")
	}

	endpoint, err := url.Parse(hosted.ProjectURL)
	if err != nil || endpoint.User != nil || (endpoint.Path != "" && endpoint.Path != "/") ||
		endpoint.RawQuery != "" || endpoint.Fragment != "" || endpoint.ForceQuery {
		return errors.New("invalid Compile credits project URL")
	}
	host := strings.ToLower(endpoint.Hostname())
	cloud := endpoint.Scheme == "https" && strings.HasSuffix(host, ".supabase.co") && endpoint.Port() == ""
	local := endpoint.Scheme == "http" && (host == "127.0.0.1" || host == "localhost")
	if !cloud && !local {
		return errors.New("Compile AI credits require a Supabase project URL")
	}
	endpoint.Path = "/functions/v1/ai-credits"
	payload, err := json.Marshal(struct {
		Action        string `json:"action"`
		Prompt        string `json:"prompt"`
		WorkspaceStep bool   `json:"workspaceStep,omitempty"`
	}{Action: "generate", Prompt: prompt, WorkspaceStep: cfg.workspaceStep})
	if err != nil || len(payload) > 512<<10 {
		return errors.New("the hosted AI prompt is too large")
	}

	ctx, cancel := context.WithTimeout(ctx, 130*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint.String(), bytes.NewReader(payload))
	if err != nil {
		return errors.New("could not prepare the hosted AI request")
	}
	req.Header.Set("Authorization", "Bearer "+hosted.AccessToken)
	req.Header.Set("apikey", hosted.PublishableKey)
	req.Header.Set("Content-Type", "application/json")

	// The completion is returned after the server settles its actual token usage.
	// Give the hosted route a longer response-header budget than streamed calls.
	client := *c.streamClient
	client.Transport = http.DefaultTransport
	res, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return errors.New("could not reach Compile-hosted AI")
	}
	defer res.Body.Close()

	var reply struct {
		Text  string `json:"text"`
		Error string `json:"error"`
	}
	err = json.NewDecoder(io.LimitReader(res.Body, 256<<10)).Decode(&reply)
	if res.StatusCode != http.StatusOK {
		if err == nil && reply.Error != "" && len(reply.Error) <= 300 && res.StatusCode != http.StatusUnauthorized {
			return errors.New(reply.Error)
		}
		if res.StatusCode == http.StatusUnauthorized {
			return errors.New("your session expired; sign in again to use Compile AI credits")
		}
		return errors.New("Compile-hosted AI is temporarily unavailable")
	}
	if err != nil || reply.Text == "" {
		return errors.New("Compile-hosted AI returned an invalid response")
	}
	emit(reply.Text)
	return nil
}
