package wailsapp

import (
	"compile-sidecar/internal/watcher"
	"github.com/wailsapp/wails/v3/pkg/application"
)

type WatcherService struct {
	watcher *watcher.Watcher
}

func NewWatcherService(getApp func() *application.App) *WatcherService {
	w := watcher.New(func(ev watcher.Event) {
		if app := getApp(); app != nil {
			app.Event.Emit("fs-changed", ev)
		}
	})
	return &WatcherService{watcher: w}
}

func (s *WatcherService) ServiceShutdown() error {
	return s.watcher.Stop()
}

func (s *WatcherService) WatchProject(rootPath string) error {
	return s.watcher.Watch(rootPath)
}

func (s *WatcherService) StopWatching() error {
	return s.watcher.Stop()
}