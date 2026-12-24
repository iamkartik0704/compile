package cirepro

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"

	"compile-sidecar/internal/process"
)

type WorkspaceTestResult struct {
	Executed int       `json:"executed"`
	Failures []Failure `json:"failures"`
}

// WorkspaceTest runs the chosen built-in suite against a tar snapshot from the
// editor. The test process receives no host mounts and cannot use the network.
func WorkspaceTest(ctx context.Context, archive io.Reader, runner, projectDir string) (WorkspaceTestResult, error) {
	config := runConfig{Runner: runner, ProjectDir: projectDir}
	config.Image = config.defaultImage()
	if config.runnerName() == "ctest" {
		config.BuildType = "Debug"
	}
	if err := config.validate(); err != nil {
		return WorkspaceTestResult{}, err
	}
	target, err := getLocalDocker(ctx)
	if err != nil {
		return WorkspaceTestResult{}, err
	}
	result, err := runArchiveSuite(ctx, archive, config, "", target)
	if err != nil {
		return WorkspaceTestResult{}, err
	}
	executed := 0
	for _, ran := range result.tests {
		if ran {
			executed++
		}
	}
	return WorkspaceTestResult{Executed: executed, Failures: result.failures}, nil
}

type localDocker struct {
	host string
}

func getLocalDocker(ctx context.Context) (*localDocker, error) {
	host := os.Getenv("DOCKER_HOST")
	if host == "" || os.Getenv("DOCKER_CONTEXT") != "" {
		raw, err := process.BackgroundCommand(ctx, "docker", "context", "inspect", "--format", "{{.Endpoints.docker.Host}}").Output()
		if err != nil {
			return nil, fmt.Errorf("start Docker Desktop or configure a local Docker engine: %w", err)
		}
		host = strings.TrimSpace(string(raw))
	}
	if !strings.HasPrefix(host, "unix:///") && !strings.HasPrefix(host, "npipe:////./pipe/") {
		return nil, errors.New("workspace tests require a local Docker Unix socket or Windows named pipe")
	}
	return &localDocker{host: host}, nil
}

func (target *localDocker) command(ctx context.Context, args ...string) *exec.Cmd {
	if target == nil {
		return exec.CommandContext(ctx, "docker", args...)
	}
	cmd := process.BackgroundCommand(ctx, "docker", append([]string{"--host", target.host}, args...)...)
	for _, entry := range os.Environ() {
		name, _, _ := strings.Cut(entry, "=")
		if !strings.EqualFold(name, "DOCKER_CONTEXT") {
			cmd.Env = append(cmd.Env, entry)
		}
	}
	return cmd
}
