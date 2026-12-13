package dap

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"

	"compile-sidecar/internal/lsp"
)

type Manager struct {
	mu        sync.Mutex
	adapter   Adapter
	toolchain *lsp.Toolchain
	cb        Callbacks
}

func NewManager(configDir string, cb Callbacks) *Manager {
	return &Manager{
		toolchain: lsp.NewToolchain(configDir),
		cb:        cb,
	}
}

func (m *Manager) Start(filePath, language string, breakpoints []int) StartResult {
	filePath = strings.TrimSpace(filePath)
	language = strings.TrimSpace(strings.ToLower(language))
	if filePath == "" {
		return StartResult{Success: false, Error: "File path is required"}
	}
	if _, err := os.Stat(filePath); err != nil {
		return StartResult{Success: false, Error: fmt.Sprintf("File not found: %s", filePath)}
	}

	m.Stop()

	var adapter Adapter
	switch language {
	case "javascript":
		adapter = NewNodeAdapter(filePath, m.cb)
	case "python":
		adapter = NewPythonAdapter(filePath, m.cb)
	case "cpp", "c":
		adapter = NewGdbAdapter(filePath, language, m.toolchain, m.cb)
	default:
		return StartResult{
			Success: false,
			Error:   fmt.Sprintf("Debugger backend for %s not supported yet.", language),
		}
	}

	m.mu.Lock()
	m.adapter = adapter
	m.mu.Unlock()

	if err := adapter.Start(breakpoints); err != nil {
		m.Stop()
		return StartResult{Success: false, Error: err.Error()}
	}

	return StartResult{Success: true}
}

func (m *Manager) Stop() {
	m.mu.Lock()
	adapter := m.adapter
	m.adapter = nil
	m.mu.Unlock()

	if adapter != nil {
		adapter.Stop()
	}
}

func (m *Manager) active() (Adapter, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.adapter == nil {
		return nil, errors.New("debugger not running")
	}
	return m.adapter, nil
}

func (m *Manager) Continue() bool {
	a, err := m.active()
	if err != nil {
		return false
	}
	return a.Continue() == nil
}

func (m *Manager) StepOver() bool {
	a, err := m.active()
	if err != nil {
		return false
	}
	return a.StepOver() == nil
}

func (m *Manager) StepIn() bool {
	a, err := m.active()
	if err != nil {
		return false
	}
	return a.StepIn() == nil
}

func (m *Manager) StepOut() bool {
	a, err := m.active()
	if err != nil {
		return false
	}
	return a.StepOut() == nil
}

func (m *Manager) Evaluate(expression string) string {
	a, err := m.active()
	if err != nil {
		return "error"
	}
	res, err := a.Evaluate(expression)
	if err != nil && res == "" {
		return "error"
	}
	return res
}

func (m *Manager) GetVariables() []Variable {
	a, err := m.active()
	if err != nil {
		return []Variable{}
	}
	vars, err := a.GetVariables()
	if err != nil || vars == nil {
		return []Variable{}
	}
	return vars
}
