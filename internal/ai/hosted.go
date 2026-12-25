package ai

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const hostedModel = "compile-hosted"

var queueEventID = regexp.MustCompile(`^[a-f0-9-]{36}$`)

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
	return callHostedRequest(ctx, prompt, *hosted, "", cfg.workspaceStep, func(state string) {
		if queueEventID.MatchString(cfg.QueueEventID) {
			c.emitChunk("hosted-ai-queue:"+cfg.QueueEventID, state)
		}
	}, emit)
}

// CompleteBackgroundStep uses the same queue protocol as a desktop workspace
// task. Only the trusted job server can authorize a turn on an owner's behalf.
func CompleteBackgroundStep(ctx context.Context, config HostedConfig, owner, secret, prompt string, state func(string)) (string, error) {
	config.AccessToken = secret
	var output string
	err := callHostedRequest(ctx, prompt, config, owner, true, state, func(text string) { output = text })
	return output, err
}

func callHostedRequest(ctx context.Context, prompt string, hosted HostedConfig, owner string, workspaceStep bool, report func(string), emit func(string)) error {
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
	client := http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	var random [16]byte
	if _, err := rand.Read(random[:]); err != nil {
		return errors.New("could not create the hosted AI request ID")
	}
	random[6] = (random[6] & 0x0f) | 0x40
	random[8] = (random[8] & 0x3f) | 0x80
	id := fmt.Sprintf("%x-%x-%x-%x-%x", random[:4], random[4:6], random[6:8], random[8:10], random[10:])
	type message struct {
		Action        string `json:"action"`
		RequestID     string `json:"requestId"`
		Prompt        string `json:"prompt,omitempty"`
		WorkspaceStep bool   `json:"workspaceStep,omitempty"`
		QueueOnly     bool   `json:"queueOnly,omitempty"`
	}
	type reply struct {
		Status string `json:"status"`
		Text   string `json:"text"`
		Error  string `json:"error"`
	}
	request := func(ctx context.Context, data message) (int, time.Duration, reply, error) {
		var result reply
		payload, err := json.Marshal(data)
		if err != nil || len(payload) > 512<<10 {
			return 0, 0, result, errors.New("the hosted AI prompt is too large")
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint.String(), bytes.NewReader(payload))
		if err != nil {
			return 0, 0, result, errors.New("could not prepare the hosted AI request")
		}
		if owner != "" {
			req.Header.Set("X-Compile-Background-Owner", owner)
			req.Header.Set("X-Compile-Background-Key", hosted.AccessToken)
		} else {
			req.Header.Set("Authorization", "Bearer "+hosted.AccessToken)
		}
		req.Header.Set("apikey", hosted.PublishableKey)
		req.Header.Set("Content-Type", "application/json")
		res, err := client.Do(req)
		if err != nil {
			if ctx.Err() != nil {
				return 0, 0, result, ctx.Err()
			}
			return 0, 0, result, errors.New("could not reach Compile-hosted AI")
		}
		defer res.Body.Close()
		err = json.NewDecoder(io.LimitReader(res.Body, 256<<10)).Decode(&result)
		switch {
		case res.StatusCode == http.StatusUnauthorized:
			return 0, 0, result, errors.New("your session expired; sign in again to use Compile AI credits")
		case res.StatusCode != http.StatusOK && res.StatusCode != http.StatusAccepted:
			if err == nil && result.Error != "" && len(result.Error) <= 300 {
				return 0, 0, result, errors.New(result.Error)
			}
			return 0, 0, result, errors.New("Compile-hosted AI is temporarily unavailable")
		case err != nil:
			return 0, 0, result, errors.New("Compile-hosted AI returned an invalid response")
		}
		seconds, _ := strconv.Atoi(res.Header.Get("Retry-After"))
		return res.StatusCode, time.Duration(min(max(seconds, 1), 5)) * time.Second, result, nil
	}

	data := message{Action: "generate", RequestID: id, Prompt: prompt, WorkspaceStep: workspaceStep, QueueOnly: true}
	queueCtx, stopQueue := context.WithTimeout(ctx, 300*time.Second)
	defer stopQueue()
	queued := false
	generated := false
	defer func() {
		if queued {
			report("clear")
		}
		if queued || (owner != "" && !generated) {
			cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_, _, _, _ = request(cleanup, message{Action: "cancel_queue", RequestID: id})
		}
	}()
	var result reply
	for {
		pollCtx, cancel := context.WithTimeout(queueCtx, 130*time.Second)
		status, retry, response, err := request(pollCtx, data)
		cancel()
		if err != nil {
			return err
		}
		if status == http.StatusOK {
			result = response
			break
		}
		if response.Status != "queued" {
			return errors.New("Compile-hosted AI returned an invalid queue response")
		}
		if !queued {
			queued = true
			report("queued")
		}
		data.Prompt = ""
		timer := time.NewTimer(retry)
		select {
		case <-queueCtx.Done():
			timer.Stop()
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return errors.New("timed out waiting for Compile-hosted AI. Try again shortly")
		case <-timer.C:
		}
	}
	if result.Status == "admitted" {
		queued = false
		report("clear")
		data.QueueOnly = false
		data.Prompt = prompt
		generation, cancel := context.WithTimeout(ctx, 130*time.Second)
		defer cancel()
		status, _, response, err := request(generation, data)
		if err != nil {
			return err
		}
		if status != http.StatusOK {
			return errors.New("Compile-hosted AI returned an invalid generation response")
		}
		result = response
	}
	if result.Text == "" {
		return errors.New("Compile-hosted AI returned an invalid response")
	}
	generated = true
	emit(result.Text)
	return nil
}
