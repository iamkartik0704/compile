package wailsapp

import (
	"errors"

	"github.com/wailsapp/wails/v3/pkg/application"
)

type WindowService struct {
	getApp func() *application.App
	getWin func() *application.WebviewWindow
}

func NewWindowService(getApp func() *application.App, getWin func() *application.WebviewWindow) *WindowService {
	return &WindowService{
		getApp: getApp,
		getWin: getWin,
	}
}

func (s *WindowService) GetAppVersion() string { return "1.1.17" }

func (s *WindowService) Minimise() {
	if win := s.getWin(); win != nil {
		win.Minimise()
	}
}

func (s *WindowService) ToggleMaximise() {
	if win := s.getWin(); win != nil {
		win.ToggleMaximise()
	}
}

func (s *WindowService) Close() {
	if win := s.getWin(); win != nil {
		win.Close()
	}
}

func (s *WindowService) ToggleDevTools() {
	if win := s.getWin(); win != nil {
		win.OpenDevTools()
	}
}

func (s *WindowService) OpenURL(rawURL string) error {
	app := s.getApp()
	if app == nil {
		return errors.New("application not initialized")
	}
	return app.Browser.OpenURL(rawURL)
}