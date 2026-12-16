package wailsapp

import (
	"context"
	"os"

	"compile-sidecar/internal/dist"
	"github.com/wailsapp/wails/v3/pkg/application"
)

type DistributionService struct {
	manager *dist.Manager
}

func NewDistributionService(configDir string, getApp func() *application.App) *DistributionService {
	mgr := dist.NewManager(configDir, dist.Callbacks{
		OnProgress: func(ev dist.ProgressEvent) {
			if app := getApp(); app != nil {
				app.Event.Emit("toolchain-download-progress", ev)
			}
		},
		OnError: func(msg string) {
			if app := getApp(); app != nil {
				app.Event.Emit("toolchain-download-error", map[string]string{"error": msg})
			}
		},
		OnUpdateAvailable: func(url string) {
			if app := getApp(); app != nil {
				app.Event.Emit("update-available", url)
			}
		},
	})

	return &DistributionService{
		manager: mgr,
	}
}

func (s *DistributionService) ServiceShutdown() error {
	s.manager.CancelToolchainDownload()
	return nil
}

func (s *DistributionService) GetAppVersion() string {
	return s.manager.GetAppVersion()
}

func (s *DistributionService) CheckForUpdates(ctx context.Context) dist.UpdateCheckResult {
	return s.manager.CheckForUpdates(ctx)
}

func (s *DistributionService) StartToolchainDownload() dist.DownloadResult {
	return s.manager.StartToolchainDownload()
}

func (s *DistributionService) CancelToolchainDownload() dist.DownloadResult {
	return s.manager.CancelToolchainDownload()
}

func (s *DistributionService) GetStartupWorkspace() string {
	return dist.ResolveWorkspaceArg(os.Args[1:])
}

// InstallUpdate preserves the existing binding for desktop clients. Download
// and installation now run through the browser and the OS package flow.
func (s *DistributionService) InstallUpdate() bool { return false }
