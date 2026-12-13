package dap

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

var wsURLRe = regexp.MustCompile(`ws://[^\s]+`)

type cdpReply struct {
	result json.RawMessage
	err    error
}

type NodeAdapter struct {
	filePath string
	cb       Callbacks

	cmd *exec.Cmd
	ws  *wsConn

	seq          atomic.Int64
	mu           sync.Mutex
	pending      map[int64]chan cdpReply
	scopeID      string
	callFrameID  string
	firstPauseCh chan struct{}
	firstPaused  atomic.Bool
	exitOnce     sync.Once
}

func NewNodeAdapter(filePath string, cb Callbacks) *NodeAdapter {
	return &NodeAdapter{
		filePath:     filePath,
		cb:           cb,
		pending:      make(map[int64]chan cdpReply),
		firstPauseCh: make(chan struct{}, 1),
	}
}

func (a *NodeAdapter) Start(breakpoints []int) error {
	cmd := exec.Command("node", "--inspect-brk=0", a.filePath)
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
		return fmt.Errorf("failed to start node: %w", err)
	}
	a.cmd = cmd

	// Drain stdout (console.log output arrives via Runtime.consoleAPICalled)
	go io.Copy(io.Discard, stdout)

	wsURLCh := make(chan string, 1)
	var stderrBuf strings.Builder
	var stderrMu sync.Mutex

	go func() {
		scanner := bufio.NewScanner(stderr)
		for scanner.Scan() {
			line := scanner.Text()
			stderrMu.Lock()
			stderrBuf.WriteString(line + "\n")
			stderrMu.Unlock()
			if m := wsURLRe.FindString(line); m != "" {
				select {
				case wsURLCh <- m:
				default:
				}
			}
		}
	}()

	procDone := make(chan error, 1)
	go func() {
		waitErr := cmd.Wait()
		procDone <- waitErr
		a.failAllPending(errors.New("node process exited"))
		code := 0
		if waitErr != nil {
			var exitErr *exec.ExitError
			if errors.As(waitErr, &exitErr) {
				code = exitErr.ExitCode()
			} else {
				code = -1
			}
		}
		if a.cb.OnOutput != nil {
			a.cb.OnOutput(fmt.Sprintf("Node exited with code %d\n", code))
		}
		a.emitExit()
	}()

	var wsURL string
	select {
	case wsURL = <-wsURLCh:
	case <-procDone:
		stderrMu.Lock()
		msg := strings.TrimSpace(stderrBuf.String())
		stderrMu.Unlock()
		return fmt.Errorf("node exited before debugger could attach: %s", msg)
	case <-time.After(10 * time.Second):
		a.Stop()
		return errors.New("timed out waiting for Node.js inspector WebSocket URL")
	}

	ws, err := dialWS(wsURL, 5*time.Second)
	if err != nil {
		a.Stop()
		return fmt.Errorf("failed to connect to node inspector: %w", err)
	}
	a.ws = ws

	go a.readLoop()

	if _, err := a.sendCDP("Runtime.enable", nil); err != nil {
		a.Stop()
		return err
	}
	if _, err := a.sendCDP("Debugger.enable", nil); err != nil {
		a.Stop()
		return err
	}
	if _, err := a.sendCDP("Runtime.runIfWaitingForDebugger", nil); err != nil {
		a.Stop()
		return err
	}

	// Set user breakpoints
	urlRegex := ".*" + regexp.QuoteMeta(filepath.Base(a.filePath))
	for _, line := range breakpoints {
		if line < 1 {
			continue
		}
		_, _ = a.sendCDP("Debugger.setBreakpointByUrl", map[string]any{
			"urlRegex":   urlRegex,
			"lineNumber": line - 1,
		})
	}

	// Wait for initial --inspect-brk pause, then resume so execution runs to first breakpoint
	select {
	case <-a.firstPauseCh:
	case <-time.After(5 * time.Second):
	}
	return a.Continue()
}

func (a *NodeAdapter) readLoop() {
	for {
		raw, err := a.ws.ReadText()
		if err != nil {
			a.failAllPending(err)
			return
		}

		var envelope struct {
			ID     int64           `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
			Result json.RawMessage `json:"result"`
			Error  *struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		if err := json.Unmarshal(raw, &envelope); err != nil {
			continue
		}

		if envelope.ID != 0 {
			a.mu.Lock()
			ch, ok := a.pending[envelope.ID]
			if ok {
				delete(a.pending, envelope.ID)
			}
			a.mu.Unlock()
			if ok {
				if envelope.Error != nil {
					ch <- cdpReply{err: errors.New(envelope.Error.Message)}
				} else {
					ch <- cdpReply{result: envelope.Result}
				}
			}
			continue
		}

		switch envelope.Method {
		case "Debugger.paused":
			a.handlePaused(envelope.Params)
		case "Runtime.consoleAPICalled":
			a.handleConsole(envelope.Params)
		}
	}
}

func (a *NodeAdapter) handlePaused(raw json.RawMessage) {
	var params struct {
		CallFrames []struct {
			CallFrameID  string `json:"callFrameId"`
			FunctionName string `json:"functionName"`
			Location     struct {
				LineNumber int `json:"lineNumber"`
			} `json:"location"`
			ScopeChain []struct {
				Type   string `json:"type"`
				Object struct {
					ObjectID string `json:"objectId"`
				} `json:"object"`
			} `json:"scopeChain"`
		} `json:"callFrames"`
	}
	if err := json.Unmarshal(raw, &params); err != nil || len(params.CallFrames) == 0 {
		return
	}

	frames := make([]CallFrame, 0, len(params.CallFrames))
	for _, f := range params.CallFrames {
		name := f.FunctionName
		if name == "" {
			name = "(anonymous)"
		}
		frames = append(frames, CallFrame{
			Name: name,
			Line: f.Location.LineNumber + 1,
			ID:   f.CallFrameID,
		})
	}

	top := params.CallFrames[0]
	localScopeID := ""
	for _, sc := range top.ScopeChain {
		if sc.Type == "local" && sc.Object.ObjectID != "" {
			localScopeID = sc.Object.ObjectID
			break
		}
	}

	a.mu.Lock()
	a.callFrameID = top.CallFrameID
	a.scopeID = localScopeID
	a.mu.Unlock()

	if a.firstPaused.CompareAndSwap(false, true) {
		select {
		case a.firstPauseCh <- struct{}{}:
		default:
		}
		return // Suppress the synthetic --inspect-brk pause before auto-resume
	}

	if a.cb.OnPaused != nil {
		a.cb.OnPaused(PausedEvent{
			Line:       top.Location.LineNumber + 1,
			CallFrames: frames,
		})
	}
}

func (a *NodeAdapter) handleConsole(raw json.RawMessage) {
	if a.cb.OnOutput == nil {
		return
	}
	var params struct {
		Args []struct {
			Value       any    `json:"value"`
			Description string `json:"description"`
		} `json:"args"`
	}
	if err := json.Unmarshal(raw, &params); err != nil {
		return
	}
	parts := make([]string, 0, len(params.Args))
	for _, arg := range params.Args {
		if arg.Value != nil {
			parts = append(parts, fmt.Sprint(arg.Value))
		} else if arg.Description != "" {
			parts = append(parts, arg.Description)
		}
	}
	a.cb.OnOutput(strings.Join(parts, " ") + "\n")
}

func (a *NodeAdapter) sendCDP(method string, params map[string]any) (json.RawMessage, error) {
	if a.ws == nil {
		return nil, errors.New("websocket not connected")
	}
	if params == nil {
		params = map[string]any{}
	}

	id := a.seq.Add(1)
	ch := make(chan cdpReply, 1)

	a.mu.Lock()
	a.pending[id] = ch
	a.mu.Unlock()

	payload, err := json.Marshal(map[string]any{
		"id":     id,
		"method": method,
		"params": params,
	})
	if err != nil {
		a.mu.Lock()
		delete(a.pending, id)
		a.mu.Unlock()
		return nil, err
	}

	if err := a.ws.WriteText(payload); err != nil {
		a.mu.Lock()
		delete(a.pending, id)
		a.mu.Unlock()
		return nil, err
	}

	select {
	case rep := <-ch:
		return rep.result, rep.err
	case <-time.After(10 * time.Second):
		a.mu.Lock()
		delete(a.pending, id)
		a.mu.Unlock()
		return nil, fmt.Errorf("CDP timeout for %s", method)
	}
}

func (a *NodeAdapter) Continue() error {
	_, err := a.sendCDP("Debugger.resume", nil)
	return err
}

func (a *NodeAdapter) StepOver() error {
	_, err := a.sendCDP("Debugger.stepOver", nil)
	return err
}

func (a *NodeAdapter) StepIn() error {
	_, err := a.sendCDP("Debugger.stepInto", nil)
	return err
}

func (a *NodeAdapter) StepOut() error {
	_, err := a.sendCDP("Debugger.stepOut", nil)
	return err
}

func (a *NodeAdapter) Evaluate(expression string) (string, error) {
	a.mu.Lock()
	frameID := a.callFrameID
	a.mu.Unlock()
	if frameID == "" {
		return "error: no frame", nil
	}

	raw, err := a.sendCDP("Debugger.evaluateOnCallFrame", map[string]any{
		"callFrameId":   frameID,
		"expression":    expression,
		"returnByValue": true,
	})
	if err != nil {
		return err.Error(), nil
	}

	var res struct {
		Result struct {
			Type        string `json:"type"`
			Value       any    `json:"value"`
			Description string `json:"description"`
		} `json:"result"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return "error", nil
	}
	if res.Result.Value != nil {
		return fmt.Sprint(res.Result.Value), nil
	}
	if res.Result.Description != "" {
		return res.Result.Description, nil
	}
	if res.Result.Type != "" {
		return res.Result.Type, nil
	}
	return "undefined", nil
}

func (a *NodeAdapter) GetVariables() ([]Variable, error) {
	a.mu.Lock()
	scopeID := a.scopeID
	a.mu.Unlock()
	if scopeID == "" {
		return []Variable{}, nil
	}

	raw, err := a.sendCDP("Runtime.getProperties", map[string]any{
		"objectId":      scopeID,
		"ownProperties": true,
	})
	if err != nil {
		return []Variable{}, err
	}

	var props struct {
		Result []struct {
			Name  string `json:"name"`
			Value *struct {
				Type        string `json:"type"`
				Value       any    `json:"value"`
				Description string `json:"description"`
			} `json:"value"`
		} `json:"result"`
	}
	if err := json.Unmarshal(raw, &props); err != nil {
		return []Variable{}, err
	}

	vars := make([]Variable, 0, len(props.Result))
	for _, p := range props.Result {
		valStr := "undefined"
		typeStr := "undefined"
		if p.Value != nil {
			typeStr = p.Value.Type
			if p.Value.Description != "" {
				valStr = p.Value.Description
			} else if p.Value.Value != nil {
				valStr = fmt.Sprint(p.Value.Value)
			}
		}
		vars = append(vars, Variable{Name: p.Name, Value: valStr, Type: typeStr})
	}
	return vars, nil
}

func (a *NodeAdapter) Stop() {
	if a.ws != nil {
		_ = a.ws.Close()
	}
	if a.cmd != nil && a.cmd.Process != nil {
		_ = a.cmd.Process.Kill()
	}
	a.failAllPending(errors.New("debugger stopped"))
}

func (a *NodeAdapter) failAllPending(err error) {
	a.mu.Lock()
	for id, ch := range a.pending {
		select {
		case ch <- cdpReply{err: err}:
		default:
		}
		delete(a.pending, id)
	}
	a.mu.Unlock()
}

func (a *NodeAdapter) emitExit() {
	a.exitOnce.Do(func() {
		if a.cb.OnExit != nil {
			a.cb.OnExit()
		}
	})
}
