package cirepro

import (
	"context"
	"errors"
	"sync"
)

type Inspection struct {
	Commit     string    `json:"commit"`
	Platform   string    `json:"platform"`
	Runner     string    `json:"runner"`
	Image      string    `json:"image"`
	ProjectDir string    `json:"projectDir"`
	BuildType  string    `json:"buildType,omitempty"`
	NeedsImage bool      `json:"needsImage"`
	Failures   []Failure `json:"failures"`
}

type Session struct {
	repo       string
	metadata   manifest
	replayLock sync.Mutex
}

func OpenSession(repo, bundle string) (*Session, error) {
	if repo == "" {
		return nil, errors.New("open a Git workspace to use CI replay")
	}
	metadata, err := readManifest(bundle)
	if err != nil {
		return nil, err
	}
	return &Session{repo: repo, metadata: metadata}, nil
}

func (s *Session) CheckImage(image string) error {
	return checkReplayImage(s.metadata, image)
}

func (s *Session) Inspect(test string, includeOutput bool) (Inspection, error) {
	m := s.metadata
	result := Inspection{
		Commit: m.Commit, Platform: m.Platform, Runner: m.Config.runnerName(), Image: m.Config.Image,
		ProjectDir: m.Config.ProjectDir, BuildType: m.Config.BuildType, NeedsImage: m.Config.Image != m.Config.defaultImage(),
	}
	for _, failed := range m.Failures {
		if test != "" && failed.Name != test {
			continue
		}
		if !includeOutput || test == "" {
			failed.Detail = ""
		}
		result.Failures = append(result.Failures, failed)
	}
	if len(result.Failures) == 0 {
		return Inspection{}, errors.New("choose a failed selection listed in the bundle")
	}
	return result, nil
}

func (s *Session) Replay(ctx context.Context, test, image string, includeOutput bool) (ReplayOutcome, error) {
	if err := s.CheckImage(image); err != nil {
		return ReplayOutcome{}, err
	}
	selected, err := selectFailure(s.metadata, test)
	if err != nil {
		return ReplayOutcome{}, err
	}
	if !s.replayLock.TryLock() {
		return ReplayOutcome{}, errors.New("a replay is already running")
	}
	defer s.replayLock.Unlock()
	outcome, err := runReplay(ctx, s.repo, s.metadata, selected)
	if err != nil {
		if ctx.Err() != nil {
			return ReplayOutcome{}, ctx.Err()
		}
		if !includeOutput {
			return ReplayOutcome{}, errors.New("replay could not complete; verify Docker and the recorded Git commit, or enable diagnostics for more detail")
		}
		return ReplayOutcome{}, err
	}
	if !includeOutput {
		outcome.Detail = ""
	}
	return outcome, nil
}
