package wailsapp

import (
	"compile-sidecar/internal/fs"
	"compile-sidecar/internal/pty"

	"github.com/wailsapp/wails/v3/pkg/application"
)

type PTYService struct {
	manager   *pty.Manager
	fsHandler *fs.Handler
}

func NewPTYService(fsHandler *fs.Handler, getApp func() *application.App) *PTYService {
	mgr := pty.NewManager(
		func(ev pty.DataEvent) {
			if app := getApp(); app != nil {
				app.Event.Emit("terminal:data", ev)
			}
		},
		func(ev pty.ExitEvent) {
			if app := getApp(); app != nil {
				app.Event.Emit("terminal:exit", ev)
			}
		},
	)
	return &PTYService{
		manager:   mgr,
		fsHandler: fsHandler,
	}
}

func (s *PTYService) ServiceShutdown() error {
	return s.manager.KillAll()
}

func (s *PTYService) Create(opts pty.CreateOptions) (int, error) {
	fallbackCwd := ""
	if s.fsHandler != nil {
		fallbackCwd = s.fsHandler.WorkspaceDir()
	}
	return s.manager.Create(opts, fallbackCwd)
}

func (s *PTYService) Resize(id, cols, rows int) error {
	return s.manager.Resize(id, cols, rows)
}

func (s *PTYService) Write(id int, data string) error {
	return s.manager.Write(id, data)
}

func (s *PTYService) Kill(id int) error {
	return s.manager.Kill(id)
}
