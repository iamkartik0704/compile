package wailsapp

import (
	"context"
	"crypto/rand"
	"errors"
	"sync"

	"compile-sidecar/internal/cirepro"

	"github.com/wailsapp/wails/v3/pkg/application"
)

type CIReplayAttachment struct {
	ID     string             `json:"id"`
	Report cirepro.Inspection `json:"report"`
}

type CIReplayEvidence struct {
	Report cirepro.Inspection    `json:"report"`
	Replay cirepro.ReplayOutcome `json:"replay"`
}

type CIReplayService struct {
	workspace func() string
	getApp    func() *application.App
	mu        sync.Mutex
	id        string
	root      string
	session   *cirepro.Session
}

func NewCIReplayService(workspace func() string, getApp func() *application.App) *CIReplayService {
	return &CIReplayService{workspace: workspace, getApp: getApp}
}

// ChooseBundle scopes the agent to a manifest explicitly selected in a native dialog.
func (s *CIReplayService) ChooseBundle() (*CIReplayAttachment, error) {
	repo := s.workspace()
	if repo == "" {
		return nil, errors.New("open a Git workspace before attaching a CI replay")
	}
	app := s.getApp()
	if app == nil {
		return nil, errors.New("application not initialized")
	}
	path, err := app.Dialog.OpenFile().
		SetTitle("Choose a CI replay manifest").
		CanChooseFiles(true).
		AddFilter("CI replay JSON", "*.json").
		PromptForSingleSelection()
	if err != nil || path == "" {
		return nil, err
	}
	session, err := cirepro.OpenSession(repo, path)
	if err != nil {
		return nil, err
	}
	inspection, err := session.Inspect("", false)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.id, s.root, s.session = rand.Text(), repo, session
	return &CIReplayAttachment{ID: s.id, Report: inspection}, nil
}

// Investigate reruns only a selection recorded in the chosen bundle.
func (s *CIReplayService) Investigate(ctx context.Context, id, selection, image string, includeOutput bool) (CIReplayEvidence, error) {
	s.mu.Lock()
	if s.session == nil || id != s.id || s.root != s.workspace() {
		s.mu.Unlock()
		return CIReplayEvidence{}, errors.New("attach the CI replay again in the active workspace")
	}
	session := s.session
	s.mu.Unlock()

	report, err := session.Inspect(selection, includeOutput)
	if err != nil {
		return CIReplayEvidence{}, err
	}
	replay, err := session.Replay(ctx, selection, image, includeOutput)
	if err != nil {
		return CIReplayEvidence{}, err
	}
	return CIReplayEvidence{Report: report, Replay: replay}, nil
}
