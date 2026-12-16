package tools

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"compile-sidecar/internal/lsp"
)

const (
	maxTraceFrames    = 200
	dsaCompileTimeout = 15 * time.Second
	dsaExecTimeout    = 10 * time.Second
	javaMainClass     = "DsaTrace"
	maxStderrBytes    = 8000
)

var missingToolRe = regexp.MustCompile(`(?i)executable file not found|ENOENT|is not recognized|command not found|No such file`)

type DSARequest struct {
	Language string `json:"language"`
	Code     string `json:"code"`
}

type DSAResult struct {
	Success   bool   `json:"success"`
	Trace     []any  `json:"trace,omitempty"`
	Truncated bool   `json:"truncated,omitempty"`
	ExitCode  int    `json:"exitCode,omitempty"`
	Stderr    string `json:"stderr,omitempty"`
	Stdout    string `json:"stdout,omitempty"`
	Note      string `json:"note,omitempty"`
	Stage     string `json:"stage,omitempty"`
	Error     string `json:"error,omitempty"`
}

type DSARunner struct {
	toolchain *lsp.Toolchain
	inFlight  atomic.Bool
}

func NewDSARunner(configDir string) *DSARunner {
	return &DSARunner{
		toolchain: lsp.NewToolchain(configDir),
	}
}

func (r *DSARunner) Run(ctx context.Context, req DSARequest) DSAResult {
	lang := strings.TrimSpace(strings.ToLower(req.Language))
	if lang == "" || req.Code == "" {
		return DSAResult{Success: false, Error: "Missing language or code"}
	}

	switch lang {
	case "javascript", "python", "cpp", "java":
	default:
		return DSAResult{Success: false, Error: fmt.Sprintf("Unsupported language: %s", lang)}
	}

	if !r.inFlight.CompareAndSwap(false, true) {
		return DSAResult{Success: false, Error: "A DSA run is already in progress for this window."}
	}
	defer r.inFlight.Store(false)

	switch lang {
	case "javascript":
		return r.runJavaScript(ctx, req.Code)
	case "python":
		return r.runPython(ctx, req.Code)
	case "cpp":
		return r.runCpp(ctx, req.Code)
	case "java":
		return r.runJava(ctx, req.Code)
	default:
		return DSAResult{Success: false, Error: fmt.Sprintf("Unsupported language: %s", lang)}
	}
}

func (r *DSARunner) runJavaScript(ctx context.Context, code string) DSAResult {
	tmpDir := os.TempDir()
	scriptPath := filepath.Join(tmpDir, fmt.Sprintf("dsa-explainer-%s.js", randHex(6)))
	if err := os.WriteFile(scriptPath, []byte(code), 0o600); err != nil {
		return DSAResult{Success: false, Error: "Failed to write temp file: " + err.Error()}
	}
	defer os.Remove(scriptPath)

	return captureTrace(ctx, "node", []string{"--no-warnings", scriptPath}, tmpDir)
}

func (r *DSARunner) runPython(ctx context.Context, code string) DSAResult {
	tmpDir := os.TempDir()
	scriptPath := filepath.Join(tmpDir, fmt.Sprintf("dsa-explainer-%s.py", randHex(6)))
	if err := os.WriteFile(scriptPath, []byte(code), 0o600); err != nil {
		return DSAResult{Success: false, Error: "Failed to write temp file: " + err.Error()}
	}
	defer os.Remove(scriptPath)

	pyCmd := "python"
	if _, err := exec.LookPath("python"); err != nil {
		if _, err3 := exec.LookPath("python3"); err3 == nil {
			pyCmd = "python3"
		}
	}
	return captureTrace(ctx, pyCmd, []string{"-u", scriptPath}, tmpDir)
}

func (r *DSARunner) runCpp(ctx context.Context, code string) DSAResult {
	tmpDir := os.TempDir()
	suffix := randHex(6)
	srcPath := filepath.Join(tmpDir, fmt.Sprintf("dsa-explainer-%s.cpp", suffix))
	binName := fmt.Sprintf("dsa-explainer-%s", suffix)
	if runtime.GOOS == "windows" {
		binName += ".exe"
	}
	binPath := filepath.Join(tmpDir, binName)

	if err := os.WriteFile(srcPath, []byte(code), 0o600); err != nil {
		return DSAResult{Success: false, Error: "Failed to write temp file: " + err.Error()}
	}
	defer os.Remove(srcPath)
	defer os.Remove(binPath)

	compilerPath := r.resolveCppCompiler()
	compileArgs := []string{"-std=c++17", "-O0", "-w", srcPath, "-o", binPath}
	if runtime.GOOS == "windows" && !strings.Contains(strings.ToLower(compilerPath), "clang") {
		compileArgs = append(compileArgs, "-static", "-static-libgcc", "-static-libstdc++")
	}

	ok, _, stderr := runCompiler(ctx, compilerPath, compileArgs, tmpDir)
	if !ok {
		if strings.TrimSpace(stderr) == "" {
			stderr = "(no stderr)"
		}
		return DSAResult{
			Success: false,
			Error:   "C++ compilation failed",
			Stage:   "compile",
			Stderr:  stderr,
		}
	}

	return captureTrace(ctx, binPath, nil, tmpDir)
}

func (r *DSARunner) runJava(ctx context.Context, code string) DSAResult {
	runDir := filepath.Join(os.TempDir(), fmt.Sprintf("dsa-java-%s", randHex(6)))
	if err := os.MkdirAll(runDir, 0o700); err != nil {
		return DSAResult{Success: false, Error: "Failed to create tmp dir: " + err.Error()}
	}
	defer os.RemoveAll(runDir)

	srcPath := filepath.Join(runDir, javaMainClass+".java")
	if err := os.WriteFile(srcPath, []byte(code), 0o600); err != nil {
		return DSAResult{Success: false, Error: "Failed to write temp file: " + err.Error()}
	}

	javacPath := resolveJDKTool("javac")
	ok, exitCode, stderr := runCompiler(ctx, javacPath, []string{srcPath}, runDir)
	if !ok {
		if missingToolRe.MatchString(stderr) || (exitCode != 0 && strings.TrimSpace(stderr) == "") {
			return DSAResult{
				Success: false,
				Error:   "Java compiler (javac) not found",
				Stage:   "compile",
				Stderr:  "javac could not be located. Install a JDK (Adoptium Temurin, Zulu, or Oracle JDK) and either set JAVA_HOME or add the JDK bin folder to your PATH. Then restart the IDE.",
			}
		}
		return DSAResult{
			Success: false,
			Error:   "Java compilation failed",
			Stage:   "compile",
			Stderr:  stderr,
		}
	}

	javaPath := resolveJDKTool("java")
	return captureTrace(ctx, javaPath, []string{"-cp", runDir, javaMainClass}, runDir)
}

func (r *DSARunner) resolveCppCompiler() string {
	if r.toolchain != nil {
		if p := r.toolchain.GetCompilerPathForLanguage("cpp"); p != "" {
			return filepath.FromSlash(p)
		}
	}
	for _, candidate := range []string{"g++", "clang++"} {
		if p, err := exec.LookPath(candidate); err == nil {
			return p
		}
	}
	return "g++"
}

func resolveJDKTool(name string) string {
	exe := name
	if runtime.GOOS == "windows" {
		exe += ".exe"
	}

	// 1. JAVA_HOME wins if valid
	if javaHome := strings.TrimSpace(os.Getenv("JAVA_HOME")); javaHome != "" {
		candidate := filepath.Join(javaHome, "bin", exe)
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			return candidate
		}
	}

	// 2. PATH lookup
	if p, err := exec.LookPath(exe); err == nil {
		return p
	}

	// 3. Common JDK installation roots
	if runtime.GOOS == "windows" {
		patterns := []string{
			`C:\Program Files\Java\jdk*\bin\` + exe,
			`C:\Program Files\Eclipse Adoptium\jdk*\bin\` + exe,
			`C:\Program Files\Microsoft\jdk*\bin\` + exe,
			`C:\Program Files\Zulu\zulu*\bin\` + exe,
		}
		for _, pat := range patterns {
			if matches, err := filepath.Glob(pat); err == nil && len(matches) > 0 {
				return matches[len(matches)-1]
			}
		}
	}
	return exe
}

func runCompiler(parentCtx context.Context, name string, args []string, cwd string) (bool, int, string) {
	ctx, cancel := context.WithTimeout(parentCtx, dsaCompileTimeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = cwd
	configureCmd(cmd)

	var stderr bytes.Buffer
	cmd.Stderr = &stderr

	err := cmd.Run()
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return false, -1, stderr.String() + "\n[compilation timed out]"
	}
	if err != nil {
		exitCode := -1
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			exitCode = exitErr.ExitCode()
		}
		msg := stderr.String()
		if strings.TrimSpace(msg) == "" {
			msg = err.Error()
		}
		return false, exitCode, msg
	}
	return true, 0, stderr.String()
}

func captureTrace(parentCtx context.Context, name string, args []string, cwd string) DSAResult {
	timeoutCtx, timeoutCancel := context.WithTimeout(parentCtx, dsaExecTimeout)
	defer timeoutCancel()

	runCtx, runCancel := context.WithCancel(timeoutCtx)
	defer runCancel()

	cmd := exec.CommandContext(runCtx, name, args...)
	cmd.Dir = cwd
	cmd.Env = os.Environ()
	configureCmd(cmd)

	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		return DSAResult{Success: false, Error: err.Error(), Trace: []any{}}
	}
	stderrPipe, err := cmd.StderrPipe()
	if err != nil {
		return DSAResult{Success: false, Error: err.Error(), Trace: []any{}}
	}

	if err := cmd.Start(); err != nil {
		return DSAResult{Success: false, Error: err.Error(), Trace: []any{}}
	}

	var (
		trace       = make([]any, 0)
		truncated   bool
		finalOutput strings.Builder
		stderrBuf   string
		wg          sync.WaitGroup
	)

	// Read stderr concurrently (keep last 8 KB)
	wg.Add(1)
	go func() {
		defer wg.Done()
		raw, _ := io.ReadAll(io.LimitReader(stderrPipe, 64*1024))
		if len(raw) > maxStderrBytes {
			raw = raw[len(raw)-maxStderrBytes:]
		}
		stderrBuf = string(raw)
	}()

	// Read stdout line-by-line and parse __DSA__ snapshots
	scanner := bufio.NewScanner(stdoutPipe)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for scanner.Scan() {
		line := strings.TrimSuffix(scanner.Text(), "\r")
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "__DSA__") {
			jsonPart := line[7:]
			var snap any
			if err := json.Unmarshal([]byte(jsonPart), &snap); err == nil {
				if len(trace) < maxTraceFrames {
					trace = append(trace, snap)
				} else {
					truncated = true
					runCancel()
					break
				}
			} else if len(trace) < maxTraceFrames {
				trace = append(trace, map[string]any{
					"stepIndex": len(trace),
					"line":      -1,
					"event":     "AI JSON Formatting Error",
					"variables": map[string]any{
						"error":      err.Error(),
						"raw_string": jsonPart,
					},
					"dataStructureState": nil,
					"callStack":          []any{},
				})
			}
		} else {
			finalOutput.WriteString(line)
			finalOutput.WriteByte('\n')
		}
	}

	wg.Wait()
	waitErr := cmd.Wait()

	if errors.Is(timeoutCtx.Err(), context.DeadlineExceeded) {
		return DSAResult{
			Success:   true,
			Trace:     trace,
			Truncated: true,
			Stderr:    stderrBuf,
			Note:      "Execution timed out — partial trace returned",
		}
	}

	exitCode := 0
	if waitErr != nil && !truncated {
		var exitErr *exec.ExitError
		if errors.As(waitErr, &exitErr) {
			exitCode = exitErr.ExitCode()
		} else {
			exitCode = -1
		}
	}

	return DSAResult{
		Success:   true,
		Trace:     trace,
		Truncated: truncated,
		ExitCode:  exitCode,
		Stderr:    stderrBuf,
		Stdout:    strings.TrimSpace(finalOutput.String()),
	}
}

func randHex(nBytes int) string {
	b := make([]byte, nBytes)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
