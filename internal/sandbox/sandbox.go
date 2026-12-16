package sandbox

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io" // [ADDED] needed for WorkspaceExporter interface & io.Discard(it will accept only the forward slashes)
	"log"
	"net/http"
	"path" // [ADDED] needed for sanitizeRelativePath
	"sort"
	"strings"
	"time"

	"github.com/containerd/errdefs"
	"github.com/moby/moby/api/pkg/stdcopy"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"
)

const (
	maxCodeBytes         = 64 << 10 // 64 KB max single-file payload
	maxWorkspaceBytes    = 16 << 20 // [ADDED] 16 MB max archived workspace size
	maxOutputBytes       = 64 << 10 // 64 KB cap per stream (stdout / stderr)
	execTimeout          = 10 * time.Second
	workspaceExecTimeout = 15 * time.Second // [ADDED] longer timeout for multi-file builds
	maxConcurrentRuns    = 4
)

// [M4 MODIFIED] exported sentinel errors so Wails services and HTTP handlers can inspect exact failure causes
var (
	ErrImageNotPulled      = errors.New("runtime docker image not installed locally")
	ErrUnsupportedLanguage = errors.New("unsupported language")
	ErrBrowserPreviewOnly  = errors.New("html and css must be rendered in the client preview iframe")
	ErrInvalidEntryPath    = errors.New("invalid entry path")
	ErrPayloadTooLarge     = errors.New("code payload exceeds 64 KB limit")
	ErrDockerUnavailable   = errors.New("docker daemon is not running")
)

// [ADDED] interface so internal/sandbox does not tightly import internal/fs
type WorkspaceExporter interface {
	// this is responsible for decoupling internal/sandbox from internal/fs also asks for specific things only
	ExportTar(w io.Writer, maxBytes int64) error
}

type runtimeSpec struct {
	image        string
	filename     string
	runCmd       string
	workspaceCmd string // [ADDED] multi-file command receiving cleaned entry path as "$1"
	env          []string
	memoryMB     int64
	pidsLimit    int64
}

var runtimes = map[string]runtimeSpec{
	"c": {
		image:        "gcc:14-bookworm",
		filename:     "main.c",
		runCmd:       "gcc -O2 -Wall main.c -o /workspace/app && /workspace/app",
		workspaceCmd: `gcc -O2 -Wall "$1" -o /workspace/app && /workspace/app`, // [ADDED]
		// this reads the entry filename from the positional shell args "$1"
		// $0 = script name, $1-$n = positional arguments, $@ = all arguments, $# = total number of arguments
		memoryMB:  512,
		pidsLimit: 128,
	},
	"cpp": {
		image:        "gcc:14-bookworm",
		filename:     "main.cpp",
		runCmd:       "g++ -std=c++20 -O2 -Wall main.cpp -o /workspace/app && /workspace/app",
		workspaceCmd: `g++ -std=c++20 -O2 -Wall "$1" -o /workspace/app && /workspace/app`, // [ADDED]
		memoryMB:     512,
		pidsLimit:    128,
	},
	"js": {
		image:        "node:22-alpine",
		filename:     "main.js",
		runCmd:       "node main.js",
		workspaceCmd: `node "$1"`, // [ADDED]
		memoryMB:     256,
		pidsLimit:    64,
	},
	"ts": {
		image:        "node:22-alpine",
		filename:     "main.ts",
		runCmd:       "node --experimental-strip-types main.ts",
		workspaceCmd: `node --experimental-strip-types "$1"`, // [ADDED]
		memoryMB:     256,
		pidsLimit:    64,
	},
	"go": {
		image:    "golang:1.26-alpine",
		filename: "main.go",
		// [MODIFIED] moved GO111MODULE=off here so workspace mode can support go.mod projects
		runCmd:       "GO111MODULE=off go build -o /workspace/app main.go && /workspace/app",
		workspaceCmd: `if [ -f go.mod ]; then go build -o /workspace/app . && /workspace/app; else GO111MODULE=off go build -o /workspace/app "$1" && /workspace/app; fi`, // [ADDED]
		env: []string{
			"GOCACHE=/tmp/go-cache",
			"GOPATH=/tmp/go",
			// [MODIFIED] removed global GO111MODULE=off from env
		},
		memoryMB:  512,
		pidsLimit: 128,
	},
	"rust": {
		image:        "rust:1.85-alpine",
		filename:     "main.rs",
		runCmd:       "rustc -O main.rs -o /workspace/app && /workspace/app",
		workspaceCmd: `rustc -O "$1" -o /workspace/app && /workspace/app`, // [ADDED]
		memoryMB:     512,
		pidsLimit:    128,
	},
	"java": {
		image:        "eclipse-temurin:21-jdk-alpine",
		filename:     "Main.java",
		runCmd:       "javac -d /workspace Main.java && java -cp /workspace -Xmx128m -XX:ActiveProcessorCount=1 Main",
		workspaceCmd: `javac -d /workspace "$1" && cls=$(basename "$1" .java) && java -cp /workspace -Xmx128m -XX:ActiveProcessorCount=1 "$cls"`, // [ADDED]
		memoryMB:     512,
		pidsLimit:    128,
	},
	"python": {
		image:        "python:3.12-alpine",
		filename:     "main.py",
		runCmd:       "python3 main.py",
		workspaceCmd: `python3 "$1"`, // [ADDED]
		env:          []string{"PYTHONDONTWRITEBYTECODE=1"},
		memoryMB:     256,
		pidsLimit:    64,
	},
	"csharp": {
		image:        "mono:6.12-slim",
		filename:     "Main.cs",
		runCmd:       "mcs Main.cs -out:/workspace/app.exe && mono /workspace/app.exe",
		workspaceCmd: `mcs "$1" -out:/workspace/app.exe && mono /workspace/app.exe`, // [ADDED]
		memoryMB:     512,
		pidsLimit:    128,
	},
	"swift": {
		image:        "swift:6.0-slim",
		filename:     "main.swift",
		runCmd:       "swiftc main.swift -o /workspace/app && /workspace/app",
		workspaceCmd: `swiftc "$1" -o /workspace/app && /workspace/app`, // [ADDED]
		memoryMB:     512,
		pidsLimit:    128,
	},
	"dart": {
		image:        "dart:stable",
		filename:     "main.dart",
		runCmd:       "dart run main.dart",
		workspaceCmd: `dart run "$1"`, // [ADDED]
		env:          []string{"PUB_CACHE=/tmp/pub-cache"},
		memoryMB:     512,
		pidsLimit:    128,
	},
	"r": {
		image:        "r-base:4.4.2",
		filename:     "main.R",
		runCmd:       "Rscript main.R",
		workspaceCmd: `Rscript "$1"`, // [ADDED]
		memoryMB:     512,
		pidsLimit:    64,
	},
	"php": {
		image:        "php:8.3-cli-alpine",
		filename:     "main.php",
		runCmd:       "php main.php",
		workspaceCmd: `php "$1"`, // [ADDED]
		memoryMB:     256,
		pidsLimit:    64,
	},
	"ruby": {
		image:        "ruby:3.3-alpine",
		filename:     "main.rb",
		runCmd:       "ruby main.rb",
		workspaceCmd: `ruby "$1"`, // [ADDED]
		memoryMB:     256,
		pidsLimit:    64,
	},
	"perl": {
		image:        "perl:5.40-alpine",
		filename:     "main.pl",
		runCmd:       "perl main.pl",
		workspaceCmd: `perl "$1"`, // [ADDED]
		memoryMB:     256,
		pidsLimit:    64,
	},
	"bash": {
		image:        "alpine:3.21",
		filename:     "main.sh",
		runCmd:       "sh main.sh",
		workspaceCmd: `sh "$1"`, // [ADDED]
		memoryMB:     128,
		pidsLimit:    64,
	},
}

var languageAliases = map[string]string{
	"c++":        "cpp",
	"javascript": "js",
	"typescript": "ts",
	"golang":     "go",
	"rs":         "rust",
	"py":         "python",
	"cs":         "csharp",
	"c#":         "csharp",
	"sh":         "bash",
	"rb":         "ruby",
	"pl":         "perl",
}

type Handler struct {
	cli      *client.Client
	exporter WorkspaceExporter // [ADDED] injected from fs.Handler in main.go
	sem      chan struct{}
}

type RunRequest struct {
	Language string `json:"language"`
	Code     string `json:"code"`
	Stdin    string `json:"stdin"`
}

// >>> [ADDED] request schema for multi-file workspace execution
type RunWorkspaceRequest struct {
	Language string `json:"language"`
	Entry    string `json:"entry"`   // optional relative file path (defaults to spec.filename)
	Command  string `json:"command"` // optional custom shell command (e.g. "pytest" or "go test ./...")
	Stdin    string `json:"stdin"`
}

// <<< [END ADDED]

type RunResponse struct {
	Stdout   string `json:"stdout"`
	Stderr   string `json:"stderr"`
	ExitCode int64  `json:"exitCode"`
	TimedOut bool   `json:"timedOut"`
}

type RuntimeInfo struct {
	Language string `json:"language"`
	Mode     string `json:"mode"`
	Image    string `json:"image,omitempty"`
}

// [MODIFIED] accept WorkspaceExporter parameter
func NewHandler(exporter WorkspaceExporter) (*Handler, error) {
	cli, err := client.New(client.FromEnv)
	if err != nil {
		return nil, err
	}
	return &Handler{
		cli:      cli,
		exporter: exporter, // [ADDED]
		sem:      make(chan struct{}, maxConcurrentRuns),
	}, nil
}

// [M4 MODIFIED] nil-safe close in case Docker client was never initialized
func (h *Handler) Close() error {
	if h.cli == nil {
		return nil
	}
	return h.cli.Close()
}

// >>> [M4 ADDED] Pure domain methods (used directly by Wails SandboxService AND reused by HTTP handlers below)

// DockerAvailable performs a quick 2-second ping against the Docker daemon so the UI
// can gracefully show an offline indicator instead of crashing the editor when Docker is stopped.
func (h *Handler) DockerAvailable(ctx context.Context) bool {
	if h.cli == nil {
		return false
	}
	pingCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	_, err := h.cli.Ping(pingCtx, client.PingOptions{})
	return err == nil
}

// Runtimes returns the sorted catalog of Docker languages plus browser-preview languages (html/css).
func (h *Handler) Runtimes() []RuntimeInfo {
	keys := make([]string, 0, len(runtimes))
	for k := range runtimes {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	list := make([]RuntimeInfo, 0, len(keys)+2)
	for _, k := range keys {
		list = append(list, RuntimeInfo{
			Language: k,
			Mode:     "docker",
			Image:    runtimes[k].image,
		})
	}
	list = append(list,
		RuntimeInfo{Language: "html", Mode: "browser-preview"},
		RuntimeInfo{Language: "css", Mode: "browser-preview"},
	)
	return list
}

// Run executes a single scratch file via the fast Base64 startup-decode path.
func (h *Handler) Run(ctx context.Context, req RunRequest) (RunResponse, error) {
	if h.cli == nil {
		return RunResponse{}, ErrDockerUnavailable
	}
	// Enforce the 64 KB cap directly in Go since Wails IPC does not pass through http.MaxBytesReader.
	if len(req.Code) > maxCodeBytes || len(req.Stdin) > maxCodeBytes {
		return RunResponse{}, ErrPayloadTooLarge
	}

	// [MODIFIED] extracted alias normalization + html/css guard into shared resolveLanguage helper
	_, spec, err := resolveLanguage(req.Language)
	if err != nil {
		return RunResponse{}, err
	}

	select {
	case h.sem <- struct{}{}:
		defer func() { <-h.sem }()
	case <-ctx.Done():
		return RunResponse{}, ctx.Err()
	}

	runCtx, cancel := context.WithTimeout(ctx, execTimeout)
	defer cancel()

	// [MODIFIED] renamed execute -> executeSingle to distinguish from executeWorkspace
	return h.executeSingle(runCtx, spec, []byte(req.Code), []byte(req.Stdin))
}

// RunWorkspace packages the jailed workspace via ExportTar and executes it via the 2-Exec sleeper pattern.
func (h *Handler) RunWorkspace(ctx context.Context, req RunWorkspaceRequest) (RunResponse, error) {
	if h.cli == nil {
		return RunResponse{}, ErrDockerUnavailable
	}
	if h.exporter == nil {
		return RunResponse{}, errors.New("workspace exporter not configured")
	}
	if len(req.Command) > maxCodeBytes || len(req.Stdin) > maxCodeBytes {
		return RunResponse{}, ErrPayloadTooLarge
	}

	_, spec, err := resolveLanguage(req.Language)
	if err != nil {
		return RunResponse{}, err
	}

	var execCmd []string
	customCmd := strings.TrimSpace(req.Command)
	if customCmd != "" {
		execCmd = []string{"sh", "-c", customCmd}
	} else {
		entry := strings.TrimSpace(req.Entry)
		if entry == "" {
			entry = spec.filename
		}
		cleanEntry, valid := sanitizeRelativePath(entry)
		if !valid {
			return RunResponse{}, ErrInvalidEntryPath
		}
		// Pass entry as positional argument $1 to prevent shell injection.
		execCmd = []string{"sh", "-c", spec.workspaceCmd, "_", cleanEntry}
	}

	select {
	case h.sem <- struct{}{}:
		defer func() { <-h.sem }()
	case <-ctx.Done():
		return RunResponse{}, ctx.Err()
	}

	var tarBuf bytes.Buffer
	if err := h.exporter.ExportTar(&tarBuf, maxWorkspaceBytes); err != nil {
		return RunResponse{}, err
	}

	runCtx, cancel := context.WithTimeout(ctx, workspaceExecTimeout)
	defer cancel()

	return h.executeWorkspace(runCtx, spec, tarBuf.Bytes(), execCmd, []byte(req.Stdin))
}

// <<< [END M4 ADDED]

// --- HTTP Handlers (thin wrappers kept so cmd/sidecar continues working) ---

// GET /sandbox/runtimes
// [M4 MODIFIED] delegates directly to h.Runtimes()
func (h *Handler) HandleRuntimes(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(h.Runtimes())
}

// POST /sandbox/run (fast single-file execution via base64 startup decode)
// [M4 MODIFIED] delegates directly to h.Run() and maps domain errors to HTTP status codes
func (h *Handler) HandleRun(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxCodeBytes)

	var req RunRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid or oversized request payload", http.StatusBadRequest)
		return
	}

	res, err := h.Run(r.Context(), req)
	if err != nil {
		writeSandboxHTTPError(w, req.Language, err)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(res)
}

// >>> [ADDED] POST /sandbox/run-workspace (multi-file workspace execution via 2-Exec tar hydration)
// [M4 MODIFIED] delegates directly to h.RunWorkspace() and maps domain errors to HTTP status codes
func (h *Handler) HandleRunWorkspace(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxCodeBytes)

	var req RunWorkspaceRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid or oversized request payload", http.StatusBadRequest)
		return
	}

	res, err := h.RunWorkspace(r.Context(), req)
	if err != nil {
		writeSandboxHTTPError(w, req.Language, err)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(res)
}

// <<< [END ADDED]

// >>> [M4 ADDED] central HTTP status code mapper for legacy cmd/sidecar routes
func writeSandboxHTTPError(w http.ResponseWriter, lang string, err error) {
	switch {
	case errors.Is(err, ErrBrowserPreviewOnly),
		errors.Is(err, ErrUnsupportedLanguage),
		errors.Is(err, ErrInvalidEntryPath),
		errors.Is(err, ErrPayloadTooLarge):
		http.Error(w, err.Error(), http.StatusBadRequest)
	case errors.Is(err, ErrImageNotPulled):
		http.Error(w, err.Error(), http.StatusUnprocessableEntity)
	case strings.Contains(err.Error(), "exceeds"):
		http.Error(w, err.Error(), http.StatusRequestEntityTooLarge)
	case errors.Is(err, context.Canceled):
		http.Error(w, "request canceled", http.StatusRequestTimeout)
	default:
		log.Printf("[sandbox] execution error (%s): %v", lang, err)
		http.Error(w, "sandbox execution failed", http.StatusInternalServerError)
	}
}

// <<< [END M4 ADDED]

// [MODIFIED] renamed from execute -> executeSingle and reused shared HostConfig/cleanup helpers
func (h *Handler) executeSingle(ctx context.Context, spec runtimeSpec, code, stdin []byte) (RunResponse, error) {
	hasStdin := len(stdin) > 0
	codeB64 := base64.StdEncoding.EncodeToString(code)

	env := make([]string, 0, len(spec.env)+2)
	env = append(env, "HOME=/tmp", "CODE_B64="+codeB64)
	env = append(env, spec.env...)

	bootstrap := fmt.Sprintf(
		"printf '%%s' \"$CODE_B64\" | base64 -d > /workspace/%s && unset CODE_B64 && %s",
		spec.filename,
		spec.runCmd,
	)

	created, err := h.cli.ContainerCreate(ctx, client.ContainerCreateOptions{
		Config: &container.Config{
			Image:       spec.image,
			Cmd:         []string{"sh", "-c", bootstrap},
			Env:         env,
			WorkingDir:  "/workspace",
			User:        "1000:1000",
			AttachStdin: hasStdin,
			OpenStdin:   hasStdin,
			StdinOnce:   hasStdin,
		},
		HostConfig: hardenedHostConfig(spec),
	})
	if err != nil {
		if errdefs.IsNotFound(err) {
			// [M4 MODIFIED] updated errImageNotPulled -> exported ErrImageNotPulled
			return RunResponse{}, fmt.Errorf("%w: run `docker pull %s`", ErrImageNotPulled, spec.image)
		}
		return RunResponse{}, err
	}

	defer h.forceRemoveContainer(created.ID) // [MODIFIED] moved inline defer cleanup into shared helper

	attachResp, err := h.cli.ContainerAttach(ctx, created.ID, client.ContainerAttachOptions{
		Stream: true,
		Stdin:  hasStdin,
		Stdout: true,
		Stderr: true,
	})
	if err != nil {
		return RunResponse{}, err
	}
	defer attachResp.Close()

	if _, err := h.cli.ContainerStart(ctx, created.ID, client.ContainerStartOptions{}); err != nil {
		return RunResponse{}, err
	}

	if hasStdin {
		go func() {
			_, _ = attachResp.Conn.Write(stdin)
			_ = attachResp.CloseWrite()
		}()
	}

	stdout := &cappedBuffer{max: maxOutputBytes}
	stderr := &cappedBuffer{max: maxOutputBytes}

	copyDone := make(chan error, 1)
	go func() {
		_, copyErr := stdcopy.StdCopy(stdout, stderr, attachResp.Reader)
		copyDone <- copyErr
	}()

	wait := h.cli.ContainerWait(ctx, created.ID, client.ContainerWaitOptions{})

	var exitCode int64
	var timedOut bool

	select {
	case waitErr := <-wait.Error:
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			timedOut = true
			exitCode = -1
			h.killContainer(created.ID) // [MODIFIED] moved inline ContainerKill into shared helper
			attachResp.Close()
		} else {
			return RunResponse{}, waitErr
		}
	case waitRes := <-wait.Result:
		exitCode = waitRes.StatusCode
	}

	<-copyDone

	return RunResponse{
		Stdout:   stdout.buf.String(),
		Stderr:   stderr.buf.String(),
		ExitCode: exitCode,
		TimedOut: timedOut,
	}, nil
}

// >>> [ADDED] executeWorkspace runs the 2-Exec pattern (sleeper -> tar extract -> run user cmd)
func (h *Handler) executeWorkspace(ctx context.Context, spec runtimeSpec, tarArchive []byte, execCmd []string, stdin []byte) (RunResponse, error) {
	env := make([]string, 0, len(spec.env)+1)
	env = append(env, "HOME=/tmp")
	env = append(env, spec.env...)

	// Boot a locked-down sleeper so /workspace tmpfs is mounted before tar extraction.
	created, err := h.cli.ContainerCreate(ctx, client.ContainerCreateOptions{
		Config: &container.Config{
			Image:      spec.image,
			Cmd:        []string{"sleep", "30"},
			Env:        env,
			WorkingDir: "/workspace",
			User:       "1000:1000",
		},
		HostConfig: hardenedHostConfig(spec),
	})
	if err != nil {
		if errdefs.IsNotFound(err) {
			// [M4 MODIFIED] updated errImageNotPulled -> exported ErrImageNotPulled
			return RunResponse{}, fmt.Errorf("%w: run `docker pull %s`", ErrImageNotPulled, spec.image)
		}
		return RunResponse{}, err
	}
	defer h.forceRemoveContainer(created.ID)

	if _, err := h.cli.ContainerStart(ctx, created.ID, client.ContainerStartOptions{}); err != nil {
		return RunResponse{}, err
	}

	// Exec 1: Stream the jailed workspace tar directly into RAM-backed /workspace.
	hydrateExec, err := h.cli.ExecCreate(ctx, created.ID, client.ExecCreateOptions{
		User:         "1000:1000",
		WorkingDir:   "/workspace",
		AttachStdin:  true,
		AttachStdout: true,
		AttachStderr: true,
		Cmd:          []string{"tar", "-xf", "-", "-C", "/workspace"},
	})
	if err != nil {
		return RunResponse{}, fmt.Errorf("create hydrate exec: %w", err)
	}

	hydrateResp, err := h.cli.ExecAttach(ctx, hydrateExec.ID, client.ExecAttachOptions{})
	if err != nil {
		return RunResponse{}, fmt.Errorf("attach hydrate exec: %w", err)
	}

	go func() {
		_, _ = hydrateResp.Conn.Write(tarArchive)
		_ = hydrateResp.CloseWrite()
	}()

	tarStderr := &cappedBuffer{max: maxOutputBytes}
	stopOnCancel := context.AfterFunc(ctx, hydrateResp.Close)
	_, copyErr := stdcopy.StdCopy(io.Discard, tarStderr, hydrateResp.Reader)
	stopOnCancel()
	hydrateResp.Close()
	if ctx.Err() != nil {
		return RunResponse{}, ctx.Err()
	}
	if copyErr != nil {
		return RunResponse{}, fmt.Errorf("hydrate stream failed: %w", copyErr)
	}

	hydrateCode, err := h.waitExecExitCode(hydrateExec.ID)
	if err != nil {
		return RunResponse{}, fmt.Errorf("inspect hydrate exec: %w", err)
	}
	if hydrateCode != 0 {
		return RunResponse{}, fmt.Errorf("workspace extraction failed (exit %d): %s", hydrateCode, strings.TrimSpace(tarStderr.buf.String()))
	}

	// Exec 2: Compile and run user code inside the hydrated /workspace.
	hasStdin := len(stdin) > 0
	runExec, err := h.cli.ExecCreate(ctx, created.ID, client.ExecCreateOptions{
		User:         "1000:1000",
		WorkingDir:   "/workspace",
		Env:          env,
		AttachStdin:  hasStdin,
		AttachStdout: true,
		AttachStderr: true,
		Cmd:          execCmd,
	})
	if err != nil {
		return RunResponse{}, fmt.Errorf("create run exec: %w", err)
	}

	runResp, err := h.cli.ExecAttach(ctx, runExec.ID, client.ExecAttachOptions{})
	if err != nil {
		return RunResponse{}, fmt.Errorf("attach run exec: %w", err)
	}
	defer runResp.Close()

	if hasStdin {
		go func() {
			_, _ = runResp.Conn.Write(stdin)
			_ = runResp.CloseWrite()
		}()
	}

	stdout := &cappedBuffer{max: maxOutputBytes}
	stderr := &cappedBuffer{max: maxOutputBytes}

	copyDone := make(chan error, 1)
	go func() {
		_, err := stdcopy.StdCopy(stdout, stderr, runResp.Reader)
		copyDone <- err
	}()

	var exitCode int64
	var timedOut bool

	select {
	case <-copyDone:
		code, err := h.waitExecExitCode(runExec.ID)
		if err != nil {
			return RunResponse{}, err
		}
		exitCode = code
	case <-ctx.Done():
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			timedOut = true
			exitCode = -1
			h.killContainer(created.ID)
			runResp.Close()
			<-copyDone
		} else {
			h.killContainer(created.ID)
			runResp.Close()
			<-copyDone
			return RunResponse{}, ctx.Err()
		}
	}

	return RunResponse{
		Stdout:   stdout.buf.String(),
		Stderr:   stderr.buf.String(),
		ExitCode: exitCode,
		TimedOut: timedOut,
	}, nil
}

// Shared hardened container HostConfig extracted from executeSingle.
func hardenedHostConfig(spec runtimeSpec) *container.HostConfig {
	memLimit := spec.memoryMB * 1024 * 1024
	pidsLimit := spec.pidsLimit

	return &container.HostConfig{
		NetworkMode:    "none",
		ReadonlyRootfs: true,
		LogConfig:      container.LogConfig{Type: "none"},
		CapDrop:        []string{"ALL"},
		SecurityOpt:    []string{"no-new-privileges:true"},
		Tmpfs: map[string]string{
			"/workspace": "rw,exec,nosuid,nodev,uid=1000,gid=1000,size=64m",
			"/tmp":       "rw,noexec,nosuid,nodev,uid=1000,gid=1000,size=64m",
		},
		Resources: container.Resources{
			Memory:     memLimit,
			MemorySwap: memLimit,
			NanoCPUs:   1_000_000_000,
			PidsLimit:  &pidsLimit,
		},
	}
}

func (h *Handler) waitExecExitCode(execID string) (int64, error) {
	inspectCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	for i := 0; i < 10; i++ {
		inspect, err := h.cli.ExecInspect(inspectCtx, execID, client.ExecInspectOptions{})
		if err != nil {
			return -1, err
		}
		if !inspect.Running {
			return int64(inspect.ExitCode), nil
		}
		time.Sleep(50 * time.Millisecond)
	}
	return -1, errors.New("exec process did not report final exit code")
}

func (h *Handler) killContainer(id string) {
	killCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_, _ = h.cli.ContainerKill(killCtx, id, client.ContainerKillOptions{Signal: "SIGKILL"})
}

func (h *Handler) forceRemoveContainer(id string) {
	cleanCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, _ = h.cli.ContainerRemove(cleanCtx, id, client.ContainerRemoveOptions{Force: true})
}

// [M4 MODIFIED] removed http.ResponseWriter dependency; returns typed sentinel error instead
func resolveLanguage(raw string) (string, runtimeSpec, error) {
	lang := strings.ToLower(strings.TrimSpace(raw))
	if canonical, aliased := languageAliases[lang]; aliased {
		lang = canonical
	}
	if lang == "html" || lang == "css" {
		return "", runtimeSpec{}, ErrBrowserPreviewOnly
	}
	spec, ok := runtimes[lang]
	if !ok {
		return "", runtimeSpec{}, ErrUnsupportedLanguage
	}
	return lang, spec, nil
}

// Strict forward-slash relative path check for Linux container execution.
// (Paths coming from io/fs.WalkDir / TreeEntry.Path are always forward-slash separated.)
func sanitizeRelativePath(p string) (string, bool) {
	if strings.ContainsRune(p, '\x00') || strings.Contains(p, `\`) {
		return "", false
	}
	cleaned := path.Clean(p)
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "/") || strings.HasPrefix(cleaned, "../") {
		return "", false
	}
	return cleaned, true
}

// <<< [END ADDED]

type cappedBuffer struct {
	buf bytes.Buffer
	max int
}

func (c *cappedBuffer) Write(p []byte) (int, error) {
	remaining := c.max - c.buf.Len()
	if remaining > 0 {
		if len(p) > remaining {
			c.buf.Write(p[:remaining])
		} else {
			c.buf.Write(p)
		}
	}
	return len(p), nil
}
