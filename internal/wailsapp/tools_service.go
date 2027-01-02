package wailsapp

import (
	"context"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"strings"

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

// ExportCppReplay saves a replay to a destination selected in the native save dialog.
func (s *ToolsService) ExportCppReplay(format, content string) (string, error) {
	var filter string
	switch format {
	case "html":
		filter = "Browser replay"
	case "json":
		filter = "Replay JSON"
	default:
		return "", errors.New("choose HTML or JSON for the replay export")
	}
	if len(content) == 0 || len(content) > 16<<20 {
		return "", errors.New("replay export is empty or exceeds 16 MiB")
	}
	app := s.getApp()
	if app == nil {
		return "", errors.New("application not initialized")
	}

	extension := "." + format
	path, err := app.Dialog.SaveFile().
		SetMessage("Export C++ Replay").
		SetFilename("compile-cpp-replay"+extension).
		AddFilter(filter, "*"+extension).
		PromptForSingleSelection()
	if err != nil || path == "" {
		return "", err
	}
	if !strings.EqualFold(filepath.Ext(path), extension) {
		return "", errors.New("use the " + extension + " extension for this replay")
	}

	if err := writeSelectedExport(path, content, ".compile-replay-*"); err != nil {
		return "", err
	}
	return path, nil
}

// ExportDiagram writes only to a destination explicitly chosen in the native save dialog.
func (s *ToolsService) ExportDiagram(format, name, content string) (string, error) {
	var extension, filter string
	switch format {
	case "svg":
		extension, filter = ".svg", "SVG diagram"
	case "project":
		extension, filter = ".json", "Canvas project"
	default:
		return "", errors.New("choose SVG or canvas project export")
	}
	if len(content) == 0 || len(content) > 2<<20 {
		return "", errors.New("diagram export is empty or exceeds 2 MiB")
	}
	app := s.getApp()
	if app == nil {
		return "", errors.New("application not initialized")
	}
	filename := "compile-diagram" + extension
	if extension == ".json" {
		filename = "canvas-project.compile-diagrams.json"
	} else if name != "" && len(name) <= 240 && !strings.ContainsAny(name, "\\/:*?\"<>|\x00") {
		filename = name + extension
	}
	path, err := app.Dialog.SaveFile().
		SetMessage("Export "+filter).
		SetFilename(filename).
		AddFilter(filter, "*"+extension).
		PromptForSingleSelection()
	if err != nil || path == "" {
		return "", err
	}
	if !strings.EqualFold(filepath.Ext(path), extension) {
		return "", errors.New("use the " + extension + " extension for this export")
	}
	if err := writeSelectedExport(path, content, ".compile-diagram-*"); err != nil {
		return "", err
	}
	return path, nil
}

// Stage the write in the chosen directory so a failure preserves an existing file.
func writeSelectedExport(path, content, pattern string) error {
	staged, err := os.CreateTemp(filepath.Dir(path), pattern)
	if err != nil {
		return err
	}
	defer os.Remove(staged.Name())
	_, writeErr := staged.WriteString(content)
	closeErr := staged.Close()
	if err := errors.Join(writeErr, closeErr); err != nil {
		return err
	}
	return os.Rename(staged.Name(), path)
}

func (s *ToolsService) RunCommand(ctx context.Context, command, cwd string) tools.CommandResult {
	return tools.RunShellCommand(ctx, command, cwd)
}
