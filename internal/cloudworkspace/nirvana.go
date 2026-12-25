package cloudworkspace

import (
	"bytes"
	"context"
	_ "embed"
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

	"compile-sidecar/internal/cirepro"
)

//go:embed sandbox.cjs
var sandboxScript string

//go:embed runner/isolated-runner.c
var isolationSource string

const nirvanaAPI = "https://api.nirvanalabs.io"
const nirvanaNodeImage = "node@sha256:6d0f2491e51b4048eed896495be5b492622e469ccfd8f232ca01304ad639c40c"
const isolatedRunnerVersion = "compile-seccomp-amd64-v1"

var uuid = regexp.MustCompile(`^[a-f0-9]{8}(-[a-f0-9]{4}){3}-[a-f0-9]{12}$`)
var signedSandboxPath = regexp.MustCompile(`^/v1/sandbox_vm_endpoints/[a-f0-9-]+/8080/[0-9]+/[A-Za-z0-9_.~-]+$`)

type Nirvana struct {
	apiKey    string
	sandboxVM string
	client    *http.Client
}

func NewNirvana(key, sandboxVM string) (Nirvana, error) {
	if strings.TrimSpace(key) == "" || !uuid.MatchString(sandboxVM) {
		return Nirvana{}, errors.New("set a project-scoped Nirvana key and an Agent Sandbox VM ID")
	}
	return Nirvana{apiKey: key, sandboxVM: sandboxVM, client: networkClient}, nil
}

func (n Nirvana) api(ctx context.Context, method, path, idempotency string, body io.Reader) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, nirvanaAPI+"/v1/sandboxes"+path, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("OPEN-SANDBOX-API-KEY", n.apiKey)
	req.Header.Set("User-Agent", "compile-cloud-workspace/1.0")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Idempotency-Key", idempotency)
	}
	return n.client.Do(req)
}

func (n Nirvana) Test(ctx context.Context, archive io.Reader, runner, dir string) (cirepro.WorkspaceTestResult, error) {
	var result cirepro.WorkspaceTestResult
	if runner != "node" {
		return result, errors.New("the Nirvana runner requires Node.js")
	}
	payload, err := json.Marshal(map[string]any{
		"image":          map[string]string{"uri": nirvanaNodeImage},
		"entrypoint":     []string{"node", "-e", sandboxScript, isolationSource, cirepro.NodeWorkspaceAdapter(), dir},
		"resourceLimits": map[string]string{"cpu": "1", "memory": "2Gi"},
		"extensions":     map[string]string{"nirvana.sandbox_vm_id": n.sandboxVM},
		"timeout":        240,
	})
	if err != nil {
		return result, err
	}
	res, err := n.api(ctx, http.MethodPost, "", newID(), bytes.NewReader(payload))
	if err != nil {
		return result, errors.New("could not contact Nirvana to create a test sandbox")
	}
	var resource struct {
		ID string `json:"id"`
	}
	if err = decodeResponse(res, &resource, 1<<20); err != nil || !uuid.MatchString(resource.ID) {
		return result, errors.New("Nirvana could not create a test sandbox")
	}
	defer func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer cancel()
		if res, err := n.api(cleanup, http.MethodDelete, "/"+resource.ID, "", nil); err == nil {
			res.Body.Close()
		}
	}()
	for {
		if ctx.Err() != nil {
			return result, ctx.Err()
		}
		res, err := n.api(ctx, http.MethodGet, "/"+resource.ID, "", nil)
		if err != nil {
			return result, errors.New("could not read the Nirvana sandbox status")
		}
		var state struct {
			Status struct{ State string }
		}
		if err := decodeResponse(res, &state, 1<<20); err != nil {
			return result, errors.New("could not read the Nirvana sandbox status")
		}
		if state.Status.State == "Running" {
			break
		}
		if state.Status.State != "Pending" && state.Status.State != "Creating" {
			return result, errors.New("the Nirvana sandbox stopped before tests could run")
		}
		if !sleep(ctx, time.Second) {
			return result, ctx.Err()
		}
	}
	res, err = n.api(ctx, http.MethodGet, "/"+resource.ID+"/endpoints/8080?expires="+strconv.FormatInt(time.Now().Add(3*time.Minute).Unix(), 10), "", nil)
	if err != nil {
		return result, errors.New("could not obtain a signed Nirvana sandbox endpoint")
	}
	var endpoint struct{ Endpoint string }
	if err := decodeResponse(res, &endpoint, 64<<10); err != nil {
		return result, errors.New("could not obtain a signed Nirvana sandbox endpoint")
	}
	if !strings.Contains(endpoint.Endpoint, "://") {
		endpoint.Endpoint = "https://" + endpoint.Endpoint
	}
	signed, err := url.Parse(endpoint.Endpoint)
	if err != nil || signed.Scheme != "https" || signed.Host != "api.nirvanalabs.io" ||
		signed.User != nil || signed.RawQuery != "" || signed.ForceQuery || signed.Fragment != "" ||
		signed.RawPath != "" || !signedSandboxPath.MatchString(signed.Path) ||
		!strings.HasPrefix(signed.Path, "/v1/sandbox_vm_endpoints/"+resource.ID+"/") {
		return result, errors.New("Nirvana returned an invalid signed sandbox endpoint")
	}
	for attempt := 0; ; attempt++ {
		probeCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
		probe, err := http.NewRequestWithContext(probeCtx, http.MethodGet, signed.String()+"/health", nil)
		if err == nil {
			resp, probeErr := n.client.Do(probe)
			if probeErr == nil {
				resp.Body.Close()
				if resp.StatusCode == http.StatusOK {
					cancel()
					if resp.Header.Get("X-Compile-Isolation") != isolatedRunnerVersion {
						return result, errors.New("the Nirvana test runner did not confirm outbound isolation")
					}
					break
				}
			}
		}
		cancel()
		if attempt >= 12 || !sleep(ctx, time.Second) {
			return result, errors.New("the Nirvana test runner did not confirm outbound isolation")
		}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, signed.String()+"/test", archive)
	if err != nil {
		return result, errors.New("could not prepare the sandbox upload")
	}
	req.Header.Set("Content-Type", "application/x-tar")
	res, err = n.client.Do(req)
	if err != nil {
		return result, errors.New("could not run tests in the Nirvana sandbox")
	}
	var output struct {
		ExitCode *int
		Output   string
	}
	if err := decodeResponse(res, &output, 16<<20); err != nil || output.ExitCode == nil {
		return result, errors.New("the Nirvana sandbox did not return a test result")
	}
	return cirepro.ParseNodeWorkspaceResult([]byte(output.Output), *output.ExitCode)
}

var networkClient = &http.Client{
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

func decodeResponse(res *http.Response, out any, limit int64) error {
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return fmt.Errorf("HTTP %d", res.StatusCode)
	}
	lr := io.LimitReader(res.Body, limit+1)
	data, err := io.ReadAll(lr)
	if err != nil || int64(len(data)) > limit {
		return errors.New("invalid response size")
	}
	return json.Unmarshal(data, out)
}

func sleep(ctx context.Context, duration time.Duration) bool {
	timer := time.NewTimer(duration)
	defer timer.Stop()
	select {
	case <-timer.C:
		return true
	case <-ctx.Done():
		return false
	}
}
