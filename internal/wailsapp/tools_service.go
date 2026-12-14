package wailsapp

import (
	"context"
	"encoding/base64"
	"os"

	"compile-sidecar/internal/tools"

	"github.com/wailsapp/wails/v3/pkg/application"
)

type WasmContentResult struct {
	Success       bool   `json:"success"`
	ContentBase64 string `json:"contentBase64,omitempty"`
	Error         string `json:"error,omitempty"`
}

type ToolsService struct {
	liveServer *tools.LiveServer
	dsaRunner  *tools.DSARunner
	getApp     func() *application.App
}

func NewToolsService(configDir string, getApp func() *application.App) *ToolsService {
	return &ToolsService{
		liveServer: tools.NewLiveServer(),
		dsaRunner:  tools.NewDSARunner(configDir),
		getApp:     getApp,
	}
}

func (s *ToolsService) ServiceShutdown() error {
	s.liveServer.Stop()
	return nil
}

func (s *ToolsService) GetWasmContent(filePath string) WasmContentResult {
	raw, err := os.ReadFile(filePath)
	if err != nil {
		return WasmContentResult{Success: false, Error: err.Error()}
	}
	return WasmContentResult{
		Success:       true,
		ContentBase64: base64.StdEncoding.EncodeToString(raw),
	}
}

func (s *ToolsService) StartLiveServer(rootPath, openPath string) tools.LiveServerResult {
	return s.liveServer.Start(rootPath, openPath, func(targetURL string) {
		if app := s.getApp(); app != nil {
			_ = app.Browser.OpenURL(targetURL)
		}
	})
}

func (s *ToolsService) StopLiveServer() tools.StopResult {
	return s.liveServer.Stop()
}

func (s *ToolsService) PostmanRequest(ctx context.Context, rawURL string, opts tools.PostmanOptions) tools.PostmanResponse {
	return tools.DoPostmanRequest(ctx, rawURL, opts)
}

func (s *ToolsService) RunInstrumentedCode(ctx context.Context, req tools.DSARequest) tools.DSAResult {
	return s.dsaRunner.Run(ctx, req)
}


func (s *ToolsService) RunCommand(ctx context.Context, command, cwd string) tools.CommandResult {
	return tools.RunShellCommand(ctx, command, cwd)
}