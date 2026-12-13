package wailsapp

import (
	"context"
	"strings"

	"compile-sidecar/internal/fs"
	"compile-sidecar/internal/git"
)

type GitService struct {
	handler   *git.Handler
	fsHandler *fs.Handler
}

func NewGitService(fsHandler *fs.Handler) *GitService {
	return &GitService{
		handler:   git.NewHandler(),
		fsHandler: fsHandler,
	}
}

func (s *GitService) resolveCwd(cwd string) string {
	if strings.TrimSpace(cwd) != "" {
		return cwd
	}
	if s.fsHandler != nil {
		return s.fsHandler.WorkspaceDir()
	}
	return ""
}

func (s *GitService) Status(ctx context.Context, cwd string) git.StatusResult {
	return s.handler.Status(ctx, s.resolveCwd(cwd))
}

func (s *GitService) Action(ctx context.Context, cwd, action string, args []string) git.ActionResult {
	return s.handler.Action(ctx, s.resolveCwd(cwd), action, args)
}