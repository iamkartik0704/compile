package cloudworkspace

import (
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
)

type transportFunc func(*http.Request) (*http.Response, error)

func (f transportFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestNirvanaRequiresIsolationBeforeUploading(t *testing.T) {
	for _, confirmed := range []bool{false, true} {
		name := "unverified runner"
		if confirmed {
			name = "verified runner"
		}
		t.Run(name, func(t *testing.T) { testNirvanaLifecycle(t, confirmed) })
	}
}

func testNirvanaLifecycle(t *testing.T, confirmed bool) {
	const vm = "30000000-0000-4000-8000-000000000001"
	const sandbox = "40000000-0000-4000-8000-000000000001"
	const endpoint = "/v1/sandbox_vm_endpoints/" + sandbox + "/8080/2000000000/signature"
	runner, err := NewNirvana("test-nirvana-key", vm)
	if err != nil {
		t.Fatal(err)
	}
	var calls []string
	runner.client = &http.Client{Transport: transportFunc(func(req *http.Request) (*http.Response, error) {
		call := req.Method + " " + req.URL.Path
		calls = append(calls, call)
		if req.URL.Scheme != "https" || req.URL.Host != "api.nirvanalabs.io" {
			t.Fatal("the client must reach Nirvana only over HTTPS")
		}
		wantKey := "test-nirvana-key"
		if strings.HasPrefix(req.URL.Path, endpoint) {
			wantKey = ""
		}
		if req.Header.Get("OPEN-SANDBOX-API-KEY") != wantKey {
			t.Fatal("a signed data request received a control-plane credential or a lifecycle request lacked one")
		}
		body := "{}"
		headers := make(http.Header)
		switch call {
		case "POST /v1/sandboxes":
			var launch struct {
				Extensions map[string]string
				Image      map[string]string
				Entrypoint []string
				Timeout    int
			}
			if err := json.NewDecoder(req.Body).Decode(&launch); err != nil {
				t.Fatal(err)
			}
			if launch.Extensions["nirvana.sandbox_vm_id"] != vm ||
				launch.Image["uri"] != nirvanaNodeImage ||
				len(launch.Entrypoint) != 6 || launch.Entrypoint[3] != isolationSource ||
				launch.Timeout != 240 || req.Header.Get("Idempotency-Key") == "" {
				t.Fatalf("unsafe sandbox launch configuration: %+v", launch)
			}
			body = `{"id":"` + sandbox + `"}`
		case "GET /v1/sandboxes/" + sandbox:
			body = `{"status":{"state":"Running"}}`
		case "GET /v1/sandboxes/" + sandbox + "/endpoints/8080":
			body = `{"endpoint":"api.nirvanalabs.io` + endpoint + `"}`
		case "POST " + endpoint + "/test":
			body = `{"exitCode":0,"output":"{\"tests\":[{\"name\":\"sum.test.cjs\",\"status\":\"passed\"}]}"}`
		case "GET " + endpoint + "/health":
			if confirmed {
				headers.Set("X-Compile-Isolation", isolatedRunnerVersion)
			}
		case "DELETE /v1/sandboxes/" + sandbox:
		default:
			t.Fatalf("unexpected request %q", call)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body)), Header: headers}, nil
	})}
	result, err := runner.Test(t.Context(), strings.NewReader("fixture archive"), "node", ".")
	want := []string{
		"POST /v1/sandboxes", "GET /v1/sandboxes/" + sandbox,
		"GET /v1/sandboxes/" + sandbox + "/endpoints/8080",
		"GET " + endpoint + "/health",
	}
	if confirmed {
		if err != nil || result.Executed != 1 || len(result.Failures) != 0 {
			t.Fatalf("sandbox verification: %+v, %v", result, err)
		}
		want = append(want, "POST "+endpoint+"/test")
	} else if err == nil || !strings.Contains(err.Error(), "did not confirm outbound isolation") {
		t.Fatalf("the runner gave no isolation proof: %v", err)
	}
	want = append(want, "DELETE /v1/sandboxes/"+sandbox)
	if !slices.Equal(calls, want) {
		t.Fatalf("sandbox lifecycle followed %v", calls)
	}
}
