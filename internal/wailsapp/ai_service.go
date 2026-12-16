package wailsapp

import (
	"context"
	"os"
	"path/filepath"

	"compile-sidecar/internal/ai"
	"compile-sidecar/internal/keyring"

	"github.com/wailsapp/wails/v3/pkg/application"
)

type SelectFilesResult struct {
	Canceled bool     `json:"canceled"`
	Files    []string `json:"files"`
}

type ExportChatResult struct {
	Success  bool   `json:"success"`
	Canceled bool   `json:"canceled,omitempty"`
	FilePath string `json:"filePath,omitempty"`
	Error    string `json:"error,omitempty"`
}

type AIService struct {
	client *ai.Client
	getApp func() *application.App
}

func NewAIService(store *keyring.Store, getApp func() *application.App) *AIService {
	client := ai.NewClient(
		store,
		func(eventName, chunk string) {
			if app := getApp(); app != nil {
				app.Event.Emit(eventName, chunk)
			}
		},
		func(model string) {
			if app := getApp(); app != nil {
				app.Event.Emit("ai-model-resolved", model)
			}
		},
	)
	return &AIService{
		client: client,
		getApp: getApp,
	}
}

func (s *AIService) SendAIPrompt(ctx context.Context, prompt string, cfg ai.PromptConfig) ai.PromptResult {
	return s.client.SendPrompt(ctx, prompt, cfg)
}

func (s *AIService) SendInlineAIPrompt(ctx context.Context, prompt string, cfg ai.PromptConfig) ai.PromptResult {
	return s.client.SendInlinePrompt(ctx, prompt, cfg)
}

func (s *AIService) GetAICompletion(ctx context.Context, prompt string, cfg ai.PromptConfig) ai.CompletionResult {
	return s.client.GetCompletion(ctx, prompt, cfg)
}

func (s *AIService) StreamAIDebugger(ctx context.Context, prompt string, cfg ai.PromptConfig) ai.DebuggerResult {
	return s.client.StreamDebugger(ctx, prompt, cfg)
}

func (s *AIService) ListProviderModels(ctx context.Context, provider string, forceRefresh bool) ([]ai.ProviderModel, error) {
	return s.client.ListProviderModels(ctx, provider, forceRefresh)
}

func (s *AIService) ListAllModels(ctx context.Context, forceRefresh bool) map[string][]ai.ProviderModel {
	return s.client.ListAllConfiguredModels(ctx, forceRefresh)
}

func (s *AIService) ExtractFileText(filePath string) ai.ExtractedFile {
	return ai.ExtractFileText(filePath)
}

func (s *AIService) ReadImageBase64(filePath string) ai.ImageBase64Result {
	return ai.ReadImageBase64(filePath)
}

func (s *AIService) SelectFilesForChat() SelectFilesResult {
	app := s.getApp()
	if app == nil {
		return SelectFilesResult{Canceled: true, Files: []string{}}
	}

	paths, err := app.Dialog.OpenFile().
		SetTitle("Attach files to chat").
		CanChooseFiles(true).
		AddFilter("Documents & Code", "*.docx;*.xlsx;*.txt;*.csv;*.json;*.md;*.py;*.js;*.ts;*.jsx;*.tsx;*.html;*.css;*.yaml;*.yml;*.sql;*.c;*.cpp;*.h;*.java;*.go;*.rs").
		AddFilter("Images", "*.png;*.jpg;*.jpeg;*.gif;*.webp;*.svg").
		AddFilter("All Files", "*.*").
		PromptForMultipleSelection()
	if err != nil || len(paths) == 0 {
		return SelectFilesResult{Canceled: true, Files: []string{}}
	}
	return SelectFilesResult{Canceled: false, Files: paths}
}

func (s *AIService) ExportChat(defaultFilename, content string) ExportChatResult {
	app := s.getApp()
	if app == nil {
		return ExportChatResult{Success: false, Error: "application not ready"}
	}
	if defaultFilename == "" {
		defaultFilename = "chat-export.md"
	}

	saveDialog := app.Dialog.SaveFile().
		SetMessage("Export Chat").
		SetFilename(defaultFilename).
		AddFilter("Markdown", "*.md")

	if home, err := os.UserHomeDir(); err == nil {
		downloads := filepath.Join(home, "Downloads")
		if info, statErr := os.Stat(downloads); statErr == nil && info.IsDir() {
			saveDialog.SetDirectory(downloads)
		}
	}

	filePath, err := saveDialog.PromptForSingleSelection()
	if err != nil || filePath == "" {
		return ExportChatResult{Success: false, Canceled: true}
	}

	if err := os.WriteFile(filePath, []byte(content), 0o644); err != nil {
		return ExportChatResult{Success: false, Error: err.Error()}
	}
	return ExportChatResult{Success: true, FilePath: filePath}
}
