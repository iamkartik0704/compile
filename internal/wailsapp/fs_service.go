package wailsapp

import (
	"errors"

	"compile-sidecar/internal/fs"
	"github.com/wailsapp/wails/v3/pkg/application"
)

type FSService struct {
	getApp  func() *application.App
	handler *fs.Handler
}

func NewFSService(handler *fs.Handler, getApp func() *application.App) *FSService {
	return &FSService{
		handler: handler,
		getApp:  getApp,
	}
}

func (s *FSService) ServiceShutdown() error {
	if s.handler == nil {
		return nil
	}
	return s.handler.Close()
}

func (s *FSService) GetWorkspaceDir() string {
	return s.handler.WorkspaceDir()
}

func (s *FSService) OpenWorkspace(dir string) (string, error) {
	if err := s.handler.SetWorkspace(dir); err != nil {
		return "", err
	}
	return s.handler.WorkspaceDir(), nil
}

func (s *FSService) SelectFolder() (string, error) {
	app := s.getApp()
	if app == nil {
		return "", errors.New("application not initialized")
	}
	path, err := app.Dialog.OpenFile().
		SetTitle("Open Workspace Folder").
		CanChooseDirectories(true).
		CanChooseFiles(false).
		PromptForSingleSelection()
	if err != nil || path == "" {
		return "", err
	}
	return s.OpenWorkspace(path)
}

func (s *FSService) SelectFile() (string, error) {
	app := s.getApp()
	if app == nil {
		return "", errors.New("application not initialized")
	}
	return app.Dialog.OpenFile().
		SetTitle("Open File").
		CanChooseFiles(true).
		CanChooseDirectories(false).
		PromptForSingleSelection()
}

func (s *FSService) GetTree() ([]fs.TreeEntry, error) {
	return s.handler.Tree()
}

func (s *FSService) ReadDir(relPath string) ([]fs.TreeEntry, error) {
	return s.handler.ReadDir(relPath)
}

func (s *FSService) ReadFile(filePath string) (string, error) {
	data, err := s.handler.ReadFile(filePath)
	if err != nil {
		return "", err
	}
	return string(data), nil
}

func (s *FSService) WriteFile(filePath, content string) error {
	return s.handler.WriteFile(filePath, []byte(content))
}

func (s *FSService) CreateFile(filePath string) error {
	return s.handler.WriteFile(filePath, []byte{})
}

func (s *FSService) CreateFolder(folderPath string) error {
	return s.handler.CreateDir(folderPath)
}

func (s *FSService) RenameItem(oldPath, newPath string) error {
	return s.handler.Rename(oldPath, newPath)
}

func (s *FSService) DeleteItem(itemPath string) error {
	return s.handler.Delete(itemPath)
}