package wailsapp

import (
	"sync"

	"compile-sidecar/internal/lsp"
	"github.com/wailsapp/wails/v3/pkg/application"
)

type SetCompilerResult struct {
	Success bool   `json:"success"`
	Error   string `json:"error,omitempty"`
}

type LSPService struct {
	manager       *lsp.Manager
	toolchain     *lsp.Toolchain
	getApp        func() *application.App
	restartingMu  sync.Mutex
	restartingCpp bool
}

func NewLSPService(configDir string, getApp func() *application.App) *LSPService {
	tc := lsp.NewToolchain(configDir)
	mgr := lsp.NewManager(lsp.Callbacks{
		OnServerMessage: func(ev lsp.ServerMessageEvent) {
			if app := getApp(); app != nil {
				app.Event.Emit("lsp-server-message", ev)
			}
		},
		OnDiagnostics: func(ev lsp.DiagnosticsEvent) {
			if app := getApp(); app != nil {
				app.Event.Emit("lsp:diagnostics", ev)
			}
		},
		OnStatusChange: func(ev lsp.StatusChangeEvent) {
			if app := getApp(); app != nil {
				app.Event.Emit("lsp-status-change", ev)
			}
		},
		OnServerReset: func(language string) {
			if app := getApp(); app != nil {
				app.Event.Emit("lsp-server-reset", map[string]string{"language": language})
			}
		},
		OnToast: func(ev lsp.ToastEvent) {
			if app := getApp(); app != nil {
				app.Event.Emit("show-toast", ev)
			}
		},
		OnMissingToolchain: func(val lsp.ToolchainValidation) {
			if app := getApp(); app != nil {
				app.Event.Emit("show-missing-toolchain-modal", val)
			}
		},
	})
	mgr.SetToolchain(tc)

	return &LSPService{
		manager:   mgr,
		toolchain: tc,
		getApp:    getApp,
	}
}

func (s *LSPService) ServiceShutdown() error {
	return s.manager.KillAll()
}

func (s *LSPService) StartLanguageServer(language, rootURI string) lsp.StartResult {
	return s.manager.Start(language, rootURI)
}

func (s *LSPService) SendMessage(language, rawJSON string) bool {
	return s.manager.SendRawMessage(language, rawJSON)
}

func (s *LSPService) DocumentOpen(filePath, text, languageID string) {
	s.manager.OpenDoc(filePath, text, languageID)
}

func (s *LSPService) DocumentChange(filePath, text, languageID string) {
	s.manager.ChangeDoc(filePath, text, languageID)
}

func (s *LSPService) DocumentClose(filePath, languageID string) {
	s.manager.CloseDoc(filePath, languageID)
}

func (s *LSPService) GetStatus(language string) string {
	return s.manager.GetStatus(language)
}

func (s *LSPService) GetCachedDiagnostics(filePath string) []any {
	return s.manager.GetCachedDiagnostics(filePath)
}

func (s *LSPService) ListAvailableLSP() map[string]lsp.ServerInfo {
	return s.manager.ListAvailable()
}

func (s *LSPService) KillLanguageServer(language string) bool {
	return s.manager.Kill(language)
}

// --- Phase 5.4B: C/C++ Toolchain & Compilation Database ---

func (s *LSPService) GetCppCompilers() lsp.CompilersResponse {
	return lsp.CompilersResponse{
		Compilers: s.toolchain.DetectCppCompilers(),
		Config:    s.toolchain.GetCompilerConfig(),
	}
}

func (s *LSPService) SetCppCompiler(configUpdate map[string]any) SetCompilerResult {
	s.restartingMu.Lock()
	if s.restartingCpp {
		s.restartingMu.Unlock()
		return SetCompilerResult{Success: false, Error: "Already restarting"}
	}
	s.restartingCpp = true
	s.restartingMu.Unlock()

	defer func() {
		s.restartingMu.Lock()
		s.restartingCpp = false
		s.restartingMu.Unlock()
	}()

	cfg := s.toolchain.GetCompilerConfig()
	if rawOverride, ok := configUpdate["manualOverride"]; ok {
		if str, ok := rawOverride.(string); ok {
			cfg.ManualOverride = str
		} else if rawOverride == nil {
			cfg.ManualOverride = ""
		}
	}
	if rawSel, ok := configUpdate["selectedCompiler"]; ok {
		if rawSel == nil {
			cfg.SelectedCompiler = nil
		} else if m, ok := rawSel.(map[string]any); ok {
			sel := &lsp.CompilerInfo{}
			if v, ok := m["label"].(string); ok {
				sel.Label = v
			}
			if v, ok := m["binDir"].(string); ok {
				sel.BinDir = v
			}
			if v, ok := m["isClang"].(bool); ok {
				sel.IsClang = v
			}
			cfg.SelectedCompiler = sel
		}
	}

	if err := s.toolchain.SaveCompilerConfig(cfg); err != nil {
		return SetCompilerResult{Success: false, Error: err.Error()}
	}

	s.toolchain.ClearCache()
	s.manager.ResetAndRestart("cpp")
	s.manager.ResetAndRestart("c")

	return SetCompilerResult{Success: true}
}

func (s *LSPService) EnsureCompilationDB(filePath, workspaceRoot string) lsp.CompilationDBResult {
	return s.toolchain.EnsureCompilationDB(filePath, workspaceRoot)
}

func (s *LSPService) RecheckToolchainStatus(language string) lsp.ToolchainValidation {
	s.toolchain.ClearCache()
	validation := s.toolchain.ValidateHostToolchain()
	if validation.Success {
		if language == "c" || language == "cpp" || language == "" {
			s.manager.Start("c", "")
			s.manager.Start("cpp", "")
		} else {
			s.manager.Start(language, "")
		}
	}
	return validation
}