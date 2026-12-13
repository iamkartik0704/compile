package dap

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"compile-sidecar/internal/lsp"
)

var (
	miLineRe  = regexp.MustCompile(`line="(\d+)"`)
	miFuncRe  = regexp.MustCompile(`func="([^"]+)"`)
	miValueRe = regexp.MustCompile(`value="((?:[^"\\]|\\.)*)"`)
	miNameRe  = regexp.MustCompile(`name="((?:[^"\\]|\\.)*)"`)
)

type GdbAdapter struct {
	filePath  string
	language  string
	toolchain *lsp.Toolchain
	cb        Callbacks

	exePath string
	cmd     *exec.Cmd
	stdin   io.WriteCloser

	writeMu  sync.Mutex
	mu       sync.Mutex
	pending  []chan string
	exitOnce sync.Once
}

func NewGdbAdapter(filePath, language string, tc *lsp.Toolchain, cb Callbacks) *GdbAdapter {
	return &GdbAdapter{
		filePath:  filePath,
		language:  language,
		toolchain: tc,
		cb:        cb,
	}
}

func (a *GdbAdapter) Start(breakpoints []int) error {
	compiler := a.resolveCompiler()
	suffixBytes := make([]byte, 4)
	_, _ = rand.Read(suffixBytes)
	exeName := fmt.Sprintf("dap-gdb-%s", hex.EncodeToString(suffixBytes))
	if runtime.GOOS == "windows" {
		exeName += ".exe"
	}
	a.exePath = filepath.Join(os.TempDir(), exeName)

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	compileCmd := exec.CommandContext(ctx, compiler, "-g", a.filePath, "-o", a.exePath)
	compileCmd.Dir = filepath.Dir(a.filePath)
	configureCmd(compileCmd)

	var compileStderr bytes.Buffer
	compileCmd.Stderr = &compileStderr
	if err := compileCmd.Run(); err != nil {
		msg := strings.TrimSpace(compileStderr.String())
		if msg == "" {
			msg = err.Error()
		}
		if a.cb.OnError != nil {
			a.cb.OnError("Compilation failed: " + msg)
		}
		return fmt.Errorf("compilation failed: %s", msg)
	}

	gdbBin := a.resolveGDB(compiler)
	cmd := exec.Command(gdbBin, "-q", "--interpreter=mi", a.exePath)
	cmd.Dir = filepath.Dir(a.filePath)
	configureCmd(cmd)

	stdin, err := cmd.StdinPipe()
	if err != nil {
		a.cleanupBinary()
		return err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		a.cleanupBinary()
		return err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		a.cleanupBinary()
		return err
	}

	if err := cmd.Start(); err != nil {
		a.cleanupBinary()
		return fmt.Errorf("failed to start gdb (%s): %w", gdbBin, err)
	}
	a.cmd = cmd
	a.stdin = stdin

	go a.readStdout(stdout)
	go a.readStderr(stderr)
	go func() {
		_ = cmd.Wait()
		a.drainPending("^error,msg=\"gdb exited\"")
		a.cleanupBinary()
		a.emitExit()
	}()

	safePath := filepath.ToSlash(a.filePath)
	for _, line := range breakpoints {
		if line > 0 {
			_, _ = a.sendMI(fmt.Sprintf(`-break-insert "%s:%d"`, safePath, line))
		}
	}

	_, err = a.sendMI("-exec-run")
	return err
}

func (a *GdbAdapter) resolveCompiler() string {
	if a.toolchain != nil {
		if p := a.toolchain.GetCompilerPathForLanguage(a.language); p != "" {
			return filepath.FromSlash(p)
		}
	}
	if a.language == "c" {
		return "gcc"
	}
	return "g++"
}

func (a *GdbAdapter) resolveGDB(compilerPath string) string {
	exe := "gdb"
	if runtime.GOOS == "windows" {
		exe = "gdb.exe"
	}
	if dir := filepath.Dir(compilerPath); dir != "" && dir != "." {
		candidate := filepath.Join(dir, exe)
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			return candidate
		}
	}
	if p, err := exec.LookPath(exe); err == nil {
		return p
	}
	return exe
}

func (a *GdbAdapter) readStdout(r io.Reader) {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || line == "(gdb)" {
			continue
		}

		switch {
		case strings.HasPrefix(line, "*stopped"):
			if strings.Contains(line, `reason="exited-normally"`) || strings.Contains(line, `reason="exited"`) {
				a.emitExit()
				continue
			}
			ln := 1
			if m := miLineRe.FindStringSubmatch(line); len(m) == 2 {
				if parsed, err := strconv.Atoi(m[1]); err == nil {
					ln = parsed
				}
			}
			var frames []CallFrame
			if m := miFuncRe.FindStringSubmatch(line); len(m) == 2 {
				frames = []CallFrame{{Name: m[1], Line: ln, ID: "0"}}
			}
			if a.cb.OnPaused != nil {
				a.cb.OnPaused(PausedEvent{Line: ln, CallFrames: frames})
			}

		case strings.HasPrefix(line, "^done"), strings.HasPrefix(line, "^error"), strings.HasPrefix(line, "^running"):
			a.mu.Lock()
			if len(a.pending) > 0 {
				ch := a.pending[0]
				a.pending = a.pending[1:]
				a.mu.Unlock()
				ch <- line
			} else {
				a.mu.Unlock()
			}

		case strings.HasPrefix(line, "~"), strings.HasPrefix(line, "@"):
			if a.cb.OnOutput != nil {
				a.cb.OnOutput(unescapeMI(line[1:]))
			}
		}
	}
}

func (a *GdbAdapter) readStderr(r io.Reader) {
	buf := make([]byte, 4096)
	for {
		n, err := r.Read(buf)
		if n > 0 && a.cb.OnError != nil {
			a.cb.OnError(string(buf[:n]))
		}
		if err != nil {
			return
		}
	}
}

func (a *GdbAdapter) sendMI(command string) (string, error) {
	if a.stdin == nil {
		return "", errors.New("gdb not running")
	}

	ch := make(chan string, 1)
	a.mu.Lock()
	a.pending = append(a.pending, ch)
	a.mu.Unlock()

	a.writeMu.Lock()
	_, err := io.WriteString(a.stdin, command+"\n")
	a.writeMu.Unlock()
	if err != nil {
		return "", err
	}

	select {
	case res := <-ch:
		return res, nil
	case <-time.After(10 * time.Second):
		return "", fmt.Errorf("gdb timeout on %s", command)
	}
}

func (a *GdbAdapter) Continue() error {
	_, err := a.sendMI("-exec-continue")
	return err
}

func (a *GdbAdapter) StepOver() error {
	_, err := a.sendMI("-exec-next")
	return err
}

func (a *GdbAdapter) StepIn() error {
	_, err := a.sendMI("-exec-step")
	return err
}

func (a *GdbAdapter) StepOut() error {
	_, err := a.sendMI("-exec-finish")
	return err
}

func (a *GdbAdapter) Evaluate(expression string) (string, error) {
	expression = strings.TrimSpace(expression)
	if expression == "" {
		return "", nil
	}
	escaped := strings.ReplaceAll(expression, `"`, `\"`)
	res, err := a.sendMI(fmt.Sprintf(`-data-evaluate-expression "%s"`, escaped))
	if err != nil {
		return "error: unable to evaluate", err
	}
	if m := miValueRe.FindStringSubmatch(res); len(m) == 2 {
		return unescapeMIString(m[1]), nil
	}
	return "error: unable to evaluate", nil
}

func (a *GdbAdapter) GetVariables() ([]Variable, error) {
	res, err := a.sendMI("-stack-list-locals 1")
	if err != nil {
		return []Variable{}, err
	}

	vars := make([]Variable, 0)
	for _, item := range strings.Split(res, "{") {
		nm := miNameRe.FindStringSubmatch(item)
		vm := miValueRe.FindStringSubmatch(item)
		if len(nm) == 2 && len(vm) == 2 {
			vars = append(vars, Variable{
				Name:  unescapeMIString(nm[1]),
				Value: unescapeMIString(vm[1]),
				Type:  "any",
			})
		}
	}
	return vars, nil
}

func (a *GdbAdapter) Stop() {
	if a.stdin != nil {
		_ = a.stdin.Close()
	}
	if a.cmd != nil && a.cmd.Process != nil {
		_ = a.cmd.Process.Kill()
	}
	a.drainPending("^error,msg=\"stopped\"")
	a.cleanupBinary()
}

func (a *GdbAdapter) cleanupBinary() {
	if a.exePath != "" {
		_ = os.Remove(a.exePath)
	}
}

func (a *GdbAdapter) drainPending(msg string) {
	a.mu.Lock()
	for _, ch := range a.pending {
		select {
		case ch <- msg:
		default:
		}
	}
	a.pending = nil
	a.mu.Unlock()
}

func (a *GdbAdapter) emitExit() {
	a.exitOnce.Do(func() {
		if a.cb.OnExit != nil {
			a.cb.OnExit()
		}
	})
}

func unescapeMI(quoted string) string {
	trimmed := strings.TrimSpace(quoted)
	if len(trimmed) >= 2 && trimmed[0] == '"' && trimmed[len(trimmed)-1] == '"' {
		trimmed = trimmed[1 : len(trimmed)-1]
	}
	return unescapeMIString(trimmed)
}

func unescapeMIString(s string) string {
	r := strings.NewReplacer(`\n`, "\n", `\r`, "\r", `\t`, "\t", `\"`, `"`, `\\`, `\`)
	return r.Replace(s)
}
