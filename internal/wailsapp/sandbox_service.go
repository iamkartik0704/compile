package wailsapp

import (
	"context"
	"log"

	"compile-sidecar/internal/sandbox"
)

type SandboxService struct {
	handler *sandbox.Handler
}

func NewSandboxService(exporter sandbox.WorkspaceExporter) *SandboxService {
	h, err := sandbox.NewHandler(exporter)
	if err != nil {
		// Degrade gracefully so the editor still boots even if Docker isn't ready.
		log.Printf("[wails] docker client init failed (sandbox offline): %v", err)
	}
	return &SandboxService{handler: h}
}

func (s *SandboxService) ServiceShutdown() error {
	if s.handler == nil {
		return nil
	}
	return s.handler.Close()
}

func (s *SandboxService) IsDockerAvailable(ctx context.Context) bool {
	if s.handler == nil {
		return false
	}
	return s.handler.DockerAvailable(ctx)
}

func (s *SandboxService) GetRuntimes() []sandbox.RuntimeInfo {
	if s.handler == nil {
		return nil
	}
	return s.handler.Runtimes()
}

func (s *SandboxService) Run(ctx context.Context, req sandbox.RunRequest) (sandbox.RunResponse, error) {
	if s.handler == nil {
		return sandbox.RunResponse{}, sandbox.ErrDockerUnavailable
	}
	return s.handler.Run(ctx, req)
}

func (s *SandboxService) RunWorkspace(ctx context.Context, req sandbox.RunWorkspaceRequest) (sandbox.RunResponse, error) {
	if s.handler == nil {
		return sandbox.RunResponse{}, sandbox.ErrDockerUnavailable
	}
	return s.handler.RunWorkspace(ctx, req)
}
