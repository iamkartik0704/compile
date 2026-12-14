package wailsapp

import (
	"errors"
	"io"
	stdfs "io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"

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


func (s *FSService) SaveFileDialog(_ string, defaultPath string) (string, error) {
	app := s.getApp()
	if app == nil {
		return "", errors.New("application not initialized")
	}
	dlg := app.Dialog.SaveFile()
	if defaultPath != "" {
		dir := filepath.Dir(defaultPath)
		base := filepath.Base(defaultPath)
		if dir != "" && dir != "." {
			dlg.SetDirectory(dir)
		}
		if base != "" && base != "." {
			dlg.SetFilename(base)
		}
	}
	return dlg.PromptForSingleSelection()
}

func (s *FSService) RevealInExplorer(itemPath string) error {
	if itemPath == "" {
		return errors.New("empty path")
	}
	clean := filepath.Clean(itemPath)
	switch runtime.GOOS {
	case "windows":
		return exec.Command("explorer.exe", "/select,", clean).Start()
	case "darwin":
		return exec.Command("open", "-R", clean).Start()
	default:
		info, err := os.Stat(clean)
		target := clean
		if err == nil && !info.IsDir() {
			target = filepath.Dir(clean)
		}
		return exec.Command("xdg-open", target).Start()
	}
}

func (s *FSService) CopyOrMoveItem(srcPath, destPath, mode string) error {
	if mode == "cut" {
		return os.Rename(srcPath, destPath)
	}
	return copyRecursive(srcPath, destPath)
}

func copyRecursive(src, dst string) error {
	info, err := os.Stat(src)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		in, err := os.Open(src)
		if err != nil {
			return err
		}
		defer in.Close()

		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return err
		}
		out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, info.Mode())
		if err != nil {
			return err
		}
		defer out.Close()

		_, err = io.Copy(out, in)
		return err
	}

	return filepath.WalkDir(src, func(p string, d stdfs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		return copyRecursive(p, target)
	})
}