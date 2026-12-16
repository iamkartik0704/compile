package pty

import (
	"context"
	"errors"
	"os"
	"strings"
	"sync"
	"unicode/utf8"
)

type CreateOptions struct {
	Shell string `json:"shell,omitempty"`
	Cols  int    `json:"cols,omitempty"`
	Rows  int    `json:"rows,omitempty"`
	Cwd   string `json:"cwd,omitempty"`
}

type DataEvent struct {
	ID   int    `json:"id"`
	Data string `json:"data"`
}

type ExitEvent struct {
	ID       int `json:"id"`
	ExitCode int `json:"exitCode"`
}

type ptySession interface {
	Read(p []byte) (int, error)
	Write(p []byte) (int, error)
	Resize(cols, rows int) error
	Wait(ctx context.Context) int
	Close() error
}

type activeTerminal struct {
	sess   ptySession
	cancel context.CancelFunc
}

type Manager struct {
	mu       sync.Mutex
	nextID   int
	sessions map[int]*activeTerminal
	onData   func(DataEvent)
	onExit   func(ExitEvent)
}

func NewManager(onData func(DataEvent), onExit func(ExitEvent)) *Manager {
	return &Manager{
		nextID:   1,
		sessions: make(map[int]*activeTerminal),
		onData:   onData,
		onExit:   onExit,
	}
}

func (m *Manager) Create(opts CreateOptions, fallbackCwd string) (int, error) {
	shell := strings.TrimSpace(opts.Shell)
	if shell == "" {
		shell = defaultShell()
	}

	cols := opts.Cols
	if cols <= 0 {
		cols = 80
	}
	rows := opts.Rows
	if rows <= 0 {
		rows = 24
	}

	cwd := resolveWorkingDir(opts.Cwd, fallbackCwd)

	sess, err := startSession(shell, cwd, cols, rows)
	if err != nil {
		return 0, err
	}

	waitCtx, cancel := context.WithCancel(context.Background())

	m.mu.Lock()
	id := m.nextID
	m.nextID++
	m.sessions[id] = &activeTerminal{sess: sess, cancel: cancel}
	m.mu.Unlock()

	readDone := make(chan struct{})
	go m.readLoop(id, sess, readDone)
	go m.waitLoop(id, sess, waitCtx, cancel, readDone)

	return id, nil
}

func (m *Manager) Resize(id, cols, rows int) error {
	if cols <= 0 || rows <= 0 {
		return nil
	}
	term := m.get(id)
	if term == nil {
		return errors.New("terminal session not found")
	}
	return term.sess.Resize(cols, rows)
}

func (m *Manager) Write(id int, data string) error {
	term := m.get(id)
	if term == nil {
		return errors.New("terminal session not found")
	}
	_, err := term.sess.Write([]byte(data))
	return err
}

func (m *Manager) Kill(id int) error {
	m.mu.Lock()
	term, ok := m.sessions[id]
	if ok {
		delete(m.sessions, id)
	}
	m.mu.Unlock()

	if !ok {
		return nil
	}
	term.cancel()
	return term.sess.Close()
}

func (m *Manager) KillAll() error {
	m.mu.Lock()
	all := make([]*activeTerminal, 0, len(m.sessions))
	for id, term := range m.sessions {
		all = append(all, term)
		delete(m.sessions, id)
	}
	m.mu.Unlock()

	var firstErr error
	for _, term := range all {
		term.cancel()
		if err := term.sess.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func (m *Manager) get(id int) *activeTerminal {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.sessions[id]
}

func (m *Manager) readLoop(id int, sess ptySession, readDone chan<- struct{}) {
	defer close(readDone)

	buf := make([]byte, 4096)
	var pending []byte

	for {
		n, err := sess.Read(buf)
		if n > 0 {
			chunk := append(pending, buf[:n]...)
			valid, remainder := splitValidUTF8(chunk)
			pending = append(pending[:0], remainder...)

			if len(valid) > 0 && m.onData != nil {
				m.onData(DataEvent{ID: id, Data: string(valid)})
			}
		}
		if err != nil {
			if len(pending) > 0 && m.onData != nil {
				m.onData(DataEvent{ID: id, Data: string(pending)})
			}
			return
		}
	}
}

func (m *Manager) waitLoop(id int, sess ptySession, ctx context.Context, cancel context.CancelFunc, readDone <-chan struct{}) {
	exitCode := sess.Wait(ctx)
	cancel()
	_ = sess.Close()
	<-readDone

	m.mu.Lock()
	delete(m.sessions, id)
	m.mu.Unlock()

	if m.onExit != nil {
		m.onExit(ExitEvent{ID: id, ExitCode: exitCode})
	}
}

// splitValidUTF8 separates any trailing incomplete UTF-8 rune (up to 3 bytes)
// so multi-byte characters split across pipe reads don't turn into U+FFFD.
func splitValidUTF8(b []byte) (valid, remainder []byte) {
	if len(b) == 0 || utf8.Valid(b) {
		return b, nil
	}
	// Check up to the last 3 bytes for an incomplete leading UTF-8 byte sequence.
	for i := 1; i <= 3 && i <= len(b); i++ {
		tail := b[len(b)-i:]
		if utf8.RuneStart(tail[0]) && !utf8.FullRune(tail) {
			return b[:len(b)-i], tail
		}
	}
	return b, nil
}

func resolveWorkingDir(requested, fallback string) string {
	candidates := []string{strings.TrimSpace(requested), strings.TrimSpace(fallback)}
	if home, err := os.UserHomeDir(); err == nil {
		candidates = append(candidates, home)
	}
	if wd, err := os.Getwd(); err == nil {
		candidates = append(candidates, wd)
	}

	for _, dir := range candidates {
		if dir == "" {
			continue
		}
		if info, err := os.Stat(dir); err == nil && info.IsDir() {
			return dir
		}
	}
	return "."
}
