//go:build windows

package pty

import (
	"context"
	"fmt"
	"os"
	"strings"
	"sync"

	"github.com/UserExistsError/conpty"
)

type windowsSession struct {
	cpty      *conpty.ConPty
	closeOnce sync.Once
	closeErr  error
}

func defaultShell() string {
	if comspec := strings.TrimSpace(os.Getenv("COMSPEC")); comspec != "" {
		return comspec
	}
	return "cmd.exe"
}

func startSession(shell, cwd string, cols, rows int) (ptySession, error) {
	if !conpty.IsConPtyAvailable() {
		return nil, conpty.ErrConPtyUnsupported
	}

	cmdLine := formatWindowsCommandLine(shell)
	env := append(os.Environ(), "TERM=xterm-256color")

	cpty, err := conpty.Start(
		cmdLine,
		conpty.ConPtyDimensions(cols, rows),
		conpty.ConPtyWorkDir(cwd),
		conpty.ConPtyEnv(env),
	)
	if err != nil {
		return nil, err
	}

	return &windowsSession{cpty: cpty}, nil
}

func formatWindowsCommandLine(shell string) string {
	clean := strings.TrimSpace(shell)
	lower := strings.ToLower(clean)

	quoted := clean
	if strings.ContainsAny(clean, " \t") && !strings.HasPrefix(clean, "\"") {
		quoted = fmt.Sprintf(`"%s"`, clean)
	}

	if strings.HasSuffix(lower, "cmd.exe") {
		return quoted + " /k doskey clear=cls"
	}
	return quoted
}

func (s *windowsSession) Read(p []byte) (int, error) {
	return s.cpty.Read(p)
}

func (s *windowsSession) Write(p []byte) (int, error) {
	return s.cpty.Write(p)
}

func (s *windowsSession) Resize(cols, rows int) error {
	return s.cpty.Resize(cols, rows)
}

func (s *windowsSession) Wait(ctx context.Context) int {
	code, err := s.cpty.Wait(ctx)
	if err != nil {
		return -1
	}
	return int(code)
}

func (s *windowsSession) Close() error {
	s.closeOnce.Do(func() {
		s.closeErr = s.cpty.Close()
	})
	return s.closeErr
}
