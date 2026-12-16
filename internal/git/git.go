package git

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	localGitTimeout  = 15 * time.Second
	remoteGitTimeout = 60 * time.Second
)

type StatusResult struct {
	Status string `json:"status,omitempty"`
	Error  string `json:"error,omitempty"`
}

type ActionResult struct {
	Success bool   `json:"success"`
	Stdout  string `json:"stdout,omitempty"`
	Stderr  string `json:"stderr,omitempty"`
	Error   string `json:"error,omitempty"`
}

type Handler struct{}

func NewHandler() *Handler {
	return &Handler{}
}

func (h *Handler) Status(ctx context.Context, cwd string) StatusResult {
	cwd = strings.TrimSpace(cwd)
	if cwd == "" {
		return StatusResult{Error: "No workspace directory provided"}
	}
	if _, err := os.Stat(filepath.Join(cwd, ".git")); err != nil {
		return StatusResult{Error: "Not a git repository"}
	}

	stdout, _, err := runGit(ctx, cwd, localGitTimeout, "-c", "core.fsmonitor=false", "status", "--porcelain")
	if err != nil {
		return StatusResult{Error: err.Error()}
	}
	return StatusResult{Status: stdout}
}

func (h *Handler) Action(ctx context.Context, cwd, action string, args []string) ActionResult {
	cwd = strings.TrimSpace(cwd)
	if cwd == "" {
		return ActionResult{Error: "No workspace directory provided"}
	}

	timeout := localGitTimeout
	var gitArgs []string

	switch action {
	case "add":
		if len(args) < 1 || args[0] == "" {
			return ActionResult{Error: "Missing file path for git add"}
		}
		gitArgs = []string{"add", "--", args[0]}

	case "unstage":
		if len(args) < 1 || args[0] == "" {
			return ActionResult{Error: "Missing file path for git unstage"}
		}
		gitArgs = []string{"restore", "--staged", "--", args[0]}

	case "commit":
		if len(args) < 1 || strings.TrimSpace(args[0]) == "" {
			return ActionResult{Error: "Missing commit message"}
		}
		gitArgs = []string{"commit", "-m", args[0]}

	case "push":
		timeout = remoteGitTimeout
		gitArgs = []string{"push"}

	case "pull":
		timeout = remoteGitTimeout
		gitArgs = []string{"pull"}

	case "show-head":
		if len(args) < 1 || args[0] == "" {
			return ActionResult{Error: "Missing file path for git show-head"}
		}
		relPath := strings.ReplaceAll(args[0], "\\", "/")
		gitArgs = []string{"show", "HEAD:" + relPath}

	case "blame":
		if len(args) < 2 || args[0] == "" {
			return ActionResult{Error: "Missing file path or line number for git blame"}
		}
		line, err := strconv.Atoi(args[1])
		if err != nil || line < 1 {
			return ActionResult{Error: "Invalid line number for git blame"}
		}
		relPath := strings.ReplaceAll(args[0], "\\", "/")
		rangeSpec := fmt.Sprintf("%d,%d", line, line)
		gitArgs = []string{"blame", "-L", rangeSpec, "--porcelain", "--", relPath}

	case "log":
		gitArgs = []string{"log", "--graph", "--pretty=format:%h|||%an|||%ar|||%s", "--all", "-n", "100"}

	default:
		return ActionResult{Error: "Unknown action"}
	}

	stdout, stderr, err := runGit(ctx, cwd, timeout, gitArgs...)
	if err != nil {
		msg := strings.TrimSpace(stderr)
		if msg == "" {
			msg = err.Error()
		}
		return ActionResult{Error: msg}
	}
	return ActionResult{Success: true, Stdout: stdout, Stderr: stderr}
}

func runGit(ctx context.Context, cwd string, timeout time.Duration, args ...string) (string, string, error) {
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	cmd := exec.CommandContext(runCtx, "git", args...)
	cmd.Dir = cwd
	configureCmd(cmd)

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	err := cmd.Run()
	return stdout.String(), stderr.String(), err
}
