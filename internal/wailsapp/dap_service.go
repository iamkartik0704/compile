package wailsapp

import (
	"compile-sidecar/internal/dap"

	"github.com/wailsapp/wails/v3/pkg/application"
)

type DAPService struct {
	manager *dap.Manager
}

func NewDAPService(configDir string, getApp func() *application.App) *DAPService {
	mgr := dap.NewManager(configDir, dap.Callbacks{
		OnPaused: func(ev dap.PausedEvent) {
			if app := getApp(); app != nil {
				app.Event.Emit("dap-paused", ev)
			}
		},
		OnOutput: func(text string) {
			if app := getApp(); app != nil {
				app.Event.Emit("dap-output", text)
			}
		},
		OnError: func(msg string) {
			if app := getApp(); app != nil {
				app.Event.Emit("dap-error", msg)
			}
		},
		OnExit: func() {
			if app := getApp(); app != nil {
				app.Event.Emit("dap-exit", nil)
			}
		},
	})

	return &DAPService{manager: mgr}
}

func (s *DAPService) ServiceShutdown() error {
	s.manager.Stop()
	return nil
}

func (s *DAPService) Start(filePath, language string, breakpoints []int) dap.StartResult {
	return s.manager.Start(filePath, language, breakpoints)
}

func (s *DAPService) Stop() bool {
	s.manager.Stop()
	return true
}

func (s *DAPService) Step() bool {
	return s.manager.StepOver()
}

func (s *DAPService) StepIn() bool {
	return s.manager.StepIn()
}

func (s *DAPService) StepOut() bool {
	return s.manager.StepOut()
}

func (s *DAPService) Continue() bool {
	return s.manager.Continue()
}

func (s *DAPService) Evaluate(expression string) string {
	return s.manager.Evaluate(expression)
}

func (s *DAPService) GetVariables() []dap.Variable {
	return s.manager.GetVariables()
}
