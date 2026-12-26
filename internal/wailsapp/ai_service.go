package wailsapp

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"compile-sidecar/internal/ai"
	"compile-sidecar/internal/cloudworkspace"
	"compile-sidecar/internal/keyring"
	"compile-sidecar/internal/workspaceagent"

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
	client    *ai.Client
	getApp    func() *application.App
	workspace func() string
}

func NewAIService(store *keyring.Store, getApp func() *application.App, workspace func() string) *AIService {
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
		client:    client,
		getApp:    getApp,
		workspace: workspace,
	}
}

func (s *AIService) SendAIPrompt(ctx context.Context, prompt string, cfg ai.PromptConfig) ai.PromptResult {
	return s.client.SendPrompt(ctx, prompt, cfg)
}

func (s *AIService) RunWorkspaceTask(ctx context.Context, id, workspace string, request workspaceagent.Request, cfg ai.PromptConfig) (workspaceagent.Result, error) {
	root := s.workspace()
	if !sameWorkspace(workspace, root) {
		return workspaceagent.Result{}, errors.New("the active workspace changed")
	}
	if cfg.Model == "" || cfg.Model == "auto" {
		cfg.Model = s.client.ResolveAutoMode(request.Task)
	}
	complete := func(ctx context.Context, prompt string) (string, error) {
		return s.client.CompleteWorkspaceStep(ctx, prompt, cfg)
	}
	progress := func(step workspaceagent.Progress) {
		if app := s.getApp(); app != nil {
			app.Event.Emit("workspace-task-progress", id, step)
		}
	}
	return workspaceagent.Run(ctx, root, request, complete, progress)
}

func (s *AIService) ApplyWorkspaceEdit(workspace string, edit workspaceagent.Edit) error {
	root := s.workspace()
	if !sameWorkspace(workspace, root) {
		return errors.New("reopen the workspace that owns this proposal")
	}
	return workspaceagent.Apply(root, edit)
}

func (s *AIService) CloudWorkspaceTask(ctx context.Context, origin, token, action, id, workspace string, request workspaceagent.Request, byok *cloudworkspace.BYOKRequest) (cloudworkspace.Reply, error) {
	var submission *cloudworkspace.Submission
	if action == "submit" {
		if err := workspaceagent.ValidateCloudRequest(request); err != nil {
			return cloudworkspace.Reply{}, err
		}
		root := s.workspace()
		if !sameWorkspace(workspace, root) {
			return cloudworkspace.Reply{}, errors.New("the active workspace changed")
		}
		snapshot, err := workspaceagent.CaptureCloudSnapshot(ctx, root)
		if err != nil {
			return cloudworkspace.Reply{}, err
		}
		submission = &cloudworkspace.Submission{
			ID: id, Label: filepath.Base(root), Request: request, Snapshot: snapshot, BYOK: byok,
		}
	}
	return cloudworkspace.Request(ctx, origin, token, action, id, submission)
}

func sameWorkspace(requested, active string) bool {
	if requested == "" || active == "" {
		return false
	}
	requested = filepath.Clean(requested)
	if runtime.GOOS == "windows" {
		return strings.EqualFold(requested, active)
	}
	return requested == active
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
