package dap

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type dapReply struct {
	body json.RawMessage
	err  error
}

type PythonAdapter struct {
	filePath string
	cb       Callbacks

	cmd  *exec.Cmd
	conn net.Conn

	seq          atomic.Int64
	writeMu      sync.Mutex
	mu           sync.Mutex
	pending      map[int64]chan dapReply
	lastThreadID int
	lastFrameID  int
	exitOnce     sync.Once
}

func NewPythonAdapter(filePath string, cb Callbacks) *PythonAdapter {
	return &PythonAdapter{
		filePath:     filePath,
		cb:           cb,
		pending:      make(map[int64]chan dapReply),
		lastThreadID: 1,
	}
}

func (a *PythonAdapter) Start(breakpoints []int) error {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()

	pyCmd := "python"
	if _, err := exec.LookPath("python"); err != nil {
		if _, err3 := exec.LookPath("python3"); err3 == nil {
			pyCmd = "python3"
		}
	}

	addr := fmt.Sprintf("127.0.0.1:%d", port)
	cmd := exec.Command(pyCmd, "-m", "debugpy", "--listen", addr, "--wait-for-client", a.filePath)
	cmd.Dir = filepath.Dir(a.filePath)
	configureCmd(cmd)

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return err
	}

	if err := cmd.Start(); err != nil {
		return fmt.Errorf("failed to start python debugpy: %w", err)
	}
	a.cmd = cmd

	var errBuf strings.Builder
	var errMu sync.Mutex
	go a.pipeOutput(stdout, nil, nil)
	go a.pipeOutput(stderr, &errBuf, &errMu)

	procDone := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(procDone)
		a.failAllPending(errors.New("python debugpy exited"))
		a.emitExit()
	}()

	// Poll TCP until debugpy accepts connections or exits early (e.g. missing debugpy)
	var conn net.Conn
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case <-procDone:
			errMu.Lock()
			msg := strings.TrimSpace(errBuf.String())
			errMu.Unlock()
			if msg == "" {
				msg = "ensure debugpy is installed (pip install debugpy)"
			}
			return fmt.Errorf("python debugger exited early: %s", msg)
		default:
		}

		c, dialErr := net.DialTimeout("tcp", addr, 250*time.Millisecond)
		if dialErr == nil {
			conn = c
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if conn == nil {
		a.Stop()
		return errors.New("timed out connecting to python debugpy")
	}
	a.conn = conn

	go a.readLoop()

	if _, err := a.sendRequest("initialize", map[string]any{
		"adapterID":       "python",
		"linesStartAt1":   true,
		"columnsStartAt1": true,
		"pathFormat":      "path",
	}); err != nil {
		a.Stop()
		return err
	}

	if _, err := a.sendRequest("attach", map[string]any{
		"justMyCode": true,
	}); err != nil {
		a.Stop()
		return err
	}

	if len(breakpoints) > 0 {
		bps := make([]map[string]any, 0, len(breakpoints))
		for _, line := range breakpoints {
			if line > 0 {
				bps = append(bps, map[string]any{"line": line})
			}
		}
		_, _ = a.sendRequest("setBreakpoints", map[string]any{
			"source":      map[string]any{"path": a.filePath},
			"breakpoints": bps,
		})
	}

	_, err = a.sendRequest("configurationDone", map[string]any{})
	return err
}

func (a *PythonAdapter) pipeOutput(r io.Reader, capture *strings.Builder, mu *sync.Mutex) {
	buf := make([]byte, 4096)
	for {
		n, err := r.Read(buf)
		if n > 0 {
			chunk := string(buf[:n])
			if capture != nil && mu != nil {
				mu.Lock()
				capture.WriteString(chunk)
				mu.Unlock()
			}
			if a.cb.OnOutput != nil {
				a.cb.OnOutput(chunk)
			}
		}
		if err != nil {
			return
		}
	}
}

func (a *PythonAdapter) readLoop() {
	reader := bufio.NewReaderSize(a.conn, 64*1024)
	for {
		contentLen := -1
		for {
			line, err := reader.ReadString('\n')
			if err != nil {
				a.failAllPending(err)
				return
			}
			trimmed := strings.TrimSpace(line)
			if trimmed == "" {
				break
			}
			if idx := strings.IndexByte(trimmed, ':'); idx > 0 {
				if strings.EqualFold(strings.TrimSpace(trimmed[:idx]), "content-length") {
					if n, parseErr := strconv.Atoi(strings.TrimSpace(trimmed[idx+1:])); parseErr == nil {
						contentLen = n
					}
				}
			}
		}
		if contentLen <= 0 {
			continue
		}

		body := make([]byte, contentLen)
		if _, err := io.ReadFull(reader, body); err != nil {
			a.failAllPending(err)
			return
		}

		var msg struct {
			Type       string          `json:"type"`
			RequestSeq int64           `json:"request_seq"`
			Success    bool            `json:"success"`
			Message    string          `json:"message"`
			Event      string          `json:"event"`
			Body       json.RawMessage `json:"body"`
		}
		if err := json.Unmarshal(body, &msg); err != nil {
			continue
		}

		switch msg.Type {
		case "response":
			a.mu.Lock()
			ch, ok := a.pending[msg.RequestSeq]
			if ok {
				delete(a.pending, msg.RequestSeq)
			}
			a.mu.Unlock()
			if ok {
				if !msg.Success && msg.Message != "" {
					ch <- dapReply{err: errors.New(msg.Message)}
				} else {
					ch <- dapReply{body: msg.Body}
				}
			}

		case "event":
			switch msg.Event {
			case "stopped":
				var ev struct {
					ThreadID int `json:"threadId"`
				}
				_ = json.Unmarshal(msg.Body, &ev)
				if ev.ThreadID == 0 {
					ev.ThreadID = 1
				}
				a.mu.Lock()
				a.lastThreadID = ev.ThreadID
				a.mu.Unlock()
				go a.emitPausedWithStack(ev.ThreadID)

			case "output":
				var ev struct {
					Output string `json:"output"`
				}
				if json.Unmarshal(msg.Body, &ev) == nil && ev.Output != "" && a.cb.OnOutput != nil {
					a.cb.OnOutput(ev.Output)
				}

			case "terminated", "exited":
				a.emitExit()
			}
		}
	}
}

func (a *PythonAdapter) emitPausedWithStack(threadID int) {
	line := 1
	var frames []CallFrame

	raw, err := a.sendRequest("stackTrace", map[string]any{"threadId": threadID})
	if err == nil {
		var st struct {
			StackFrames []struct {
				ID   int    `json:"id"`
				Name string `json:"name"`
				Line int    `json:"line"`
			} `json:"stackFrames"`
		}
		if json.Unmarshal(raw, &st) == nil && len(st.StackFrames) > 0 {
			line = st.StackFrames[0].Line
			a.mu.Lock()
			a.lastFrameID = st.StackFrames[0].ID
			a.mu.Unlock()
			for _, f := range st.StackFrames {
				frames = append(frames, CallFrame{
					Name: f.Name,
					Line: f.Line,
					ID:   strconv.Itoa(f.ID),
				})
			}
		}
	}

	if a.cb.OnPaused != nil {
		a.cb.OnPaused(PausedEvent{Line: line, CallFrames: frames})
	}
}

func (a *PythonAdapter) sendRequest(command string, args map[string]any) (json.RawMessage, error) {
	if a.conn == nil {
		return nil, errors.New("python debugger socket not connected")
	}
	seq := a.seq.Add(1)
	ch := make(chan dapReply, 1)

	a.mu.Lock()
	a.pending[seq] = ch
	a.mu.Unlock()

	payload, err := json.Marshal(map[string]any{
		"seq":       seq,
		"type":      "request",
		"command":   command,
		"arguments": args,
	})
	if err != nil {
		a.mu.Lock()
		delete(a.pending, seq)
		a.mu.Unlock()
		return nil, err
	}

	frame := fmt.Sprintf("Content-Length: %d\r\n\r\n%s", len(payload), payload)
	a.writeMu.Lock()
	_, writeErr := io.WriteString(a.conn, frame)
	a.writeMu.Unlock()
	if writeErr != nil {
		a.mu.Lock()
		delete(a.pending, seq)
		a.mu.Unlock()
		return nil, writeErr
	}

	select {
	case rep := <-ch:
		return rep.body, rep.err
	case <-time.After(10 * time.Second):
		a.mu.Lock()
		delete(a.pending, seq)
		a.mu.Unlock()
		return nil, fmt.Errorf("DAP timeout for %s", command)
	}
}

func (a *PythonAdapter) threadID() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.lastThreadID == 0 {
		return 1
	}
	return a.lastThreadID
}

func (a *PythonAdapter) Continue() error {
	_, err := a.sendRequest("continue", map[string]any{"threadId": a.threadID()})
	return err
}

func (a *PythonAdapter) StepOver() error {
	_, err := a.sendRequest("next", map[string]any{"threadId": a.threadID()})
	return err
}

func (a *PythonAdapter) StepIn() error {
	_, err := a.sendRequest("stepIn", map[string]any{"threadId": a.threadID()})
	return err
}

func (a *PythonAdapter) StepOut() error {
	_, err := a.sendRequest("stepOut", map[string]any{"threadId": a.threadID()})
	return err
}

func (a *PythonAdapter) Evaluate(expression string) (string, error) {
	a.mu.Lock()
	frameID := a.lastFrameID
	a.mu.Unlock()

	args := map[string]any{
		"expression": expression,
		"context":    "watch",
	}
	if frameID != 0 {
		args["frameId"] = frameID
	}

	raw, err := a.sendRequest("evaluate", args)
	if err != nil {
		return err.Error(), nil
	}
	var res struct {
		Result string `json:"result"`
	}
	if json.Unmarshal(raw, &res) == nil {
		return res.Result, nil
	}
	return "error", nil
}

func (a *PythonAdapter) GetVariables() ([]Variable, error) {
	rawStack, err := a.sendRequest("stackTrace", map[string]any{"threadId": a.threadID()})
	if err != nil {
		return []Variable{}, err
	}
	var st struct {
		StackFrames []struct {
			ID int `json:"id"`
		} `json:"stackFrames"`
	}
	if json.Unmarshal(rawStack, &st) != nil || len(st.StackFrames) == 0 {
		return []Variable{}, nil
	}

	frameID := st.StackFrames[0].ID
	rawScopes, err := a.sendRequest("scopes", map[string]any{"frameId": frameID})
	if err != nil {
		return []Variable{}, err
	}
	var sc struct {
		Scopes []struct {
			Name               string `json:"name"`
			VariablesReference int    `json:"variablesReference"`
		} `json:"scopes"`
	}
	if json.Unmarshal(rawScopes, &sc) != nil || len(sc.Scopes) == 0 {
		return []Variable{}, nil
	}

	varRef := sc.Scopes[0].VariablesReference
	for _, s := range sc.Scopes {
		if strings.EqualFold(s.Name, "Locals") {
			varRef = s.VariablesReference
			break
		}
	}

	rawVars, err := a.sendRequest("variables", map[string]any{"variablesReference": varRef})
	if err != nil {
		return []Variable{}, err
	}
	var vr struct {
		Variables []Variable `json:"variables"`
	}
	if json.Unmarshal(rawVars, &vr) != nil || vr.Variables == nil {
		return []Variable{}, nil
	}
	return vr.Variables, nil
}

func (a *PythonAdapter) Stop() {
	if a.conn != nil {
		_ = a.conn.Close()
	}
	if a.cmd != nil && a.cmd.Process != nil {
		_ = a.cmd.Process.Kill()
	}
	a.failAllPending(errors.New("debugger stopped"))
}

func (a *PythonAdapter) failAllPending(err error) {
	a.mu.Lock()
	for id, ch := range a.pending {
		select {
		case ch <- dapReply{err: err}:
		default:
		}
		delete(a.pending, id)
	}
	a.mu.Unlock()
}

func (a *PythonAdapter) emitExit() {
	a.exitOnce.Do(func() {
		if a.cb.OnExit != nil {
			a.cb.OnExit()
		}
	})
}
