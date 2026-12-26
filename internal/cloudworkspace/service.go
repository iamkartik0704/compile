package cloudworkspace

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"compile-sidecar/internal/ai"
	"compile-sidecar/internal/workspaceagent"
)

const (
	maxUploads  = 4
	maxPending  = 8
	maxRecords  = 128
	maxOutcome  = 2 << 20
	retention   = 24 * time.Hour
	maxQueueAge = 15 * time.Minute
)

type Submission struct {
	ID       string                 `json:"id"`
	Label    string                 `json:"label"`
	Request  workspaceagent.Request `json:"request"`
	Snapshot []byte                 `json:"snapshot"`
	BYOK     *BYOKRequest           `json:"byok,omitempty"`
}

type Job struct {
	ID      string                    `json:"id"`
	Label   string                    `json:"label"`
	Task    string                    `json:"task"`
	Status  string                    `json:"status"`
	Created time.Time                 `json:"created"`
	Steps   []workspaceagent.Progress `json:"steps,omitempty"`
	Result  *workspaceagent.Result    `json:"result,omitempty"`
	Error   string                    `json:"error,omitempty"`
	Funding string                    `json:"funding,omitempty"`
}

type record struct {
	Job
	Owner        string                 `json:"owner"`
	Request      workspaceagent.Request `json:"request"`
	SnapshotHash [32]byte               `json:"snapshotHash"`
}

func (j Job) active() bool {
	return j.Status == "queued" || j.Status == "running" || j.Status == "waiting-for-ai" || j.Status == "canceling"
}

type Service struct {
	dir           string
	auth          ai.HostedConfig
	backgroundKey string
	byok          *byokService
	allowed       []string
	runSuite      workspaceagent.TestRunner
	complete      func(context.Context, string, string, func(string)) (string, error)
	mu            sync.Mutex
	jobs          map[string]record
	cancel        map[string]context.CancelFunc
	wake          chan struct{}
	uploads       chan struct{}
}

func NewService(dir string, auth ai.HostedConfig, creditKey string, allowed []string, runner workspaceagent.TestRunner) (*Service, error) {
	creditProject, err := ParseOrigin(auth.ProjectURL)
	_, keyErr := hex.DecodeString(creditKey)
	if err != nil || (creditProject.Scheme == "https" && !strings.HasSuffix(creditProject.Hostname(), ".supabase.co")) ||
		auth.PublishableKey == "" || len(creditKey) != 64 || keyErr != nil ||
		creditKey != strings.ToLower(creditKey) || len(allowed) == 0 || runner == nil {
		return nil, errors.New("cloud workspace service configuration is incomplete")
	}
	allowed = slices.Clone(allowed)
	for i, id := range allowed {
		allowed[i] = strings.TrimSpace(id)
		if !uuid.MatchString(allowed[i]) {
			return nil, errors.New("invalid cloud workspace pilot account ID")
		}
	}
	auth.ProjectURL = creditProject.String()
	s := &Service{
		dir: dir, auth: auth, backgroundKey: creditKey, allowed: allowed, runSuite: runner,
		jobs: make(map[string]record), cancel: make(map[string]context.CancelFunc),
		wake: make(chan struct{}, 1), uploads: make(chan struct{}, maxUploads),
	}
	s.complete = func(ctx context.Context, owner, prompt string, report func(string)) (string, error) {
		return ai.CompleteBackgroundStep(ctx, auth, owner, creditKey, prompt, report)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	for _, entry := range entries {
		name, ok := strings.CutSuffix(entry.Name(), ".json")
		if !ok || !uuid.MatchString(name) || !entry.Type().IsRegular() {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, entry.Name()))
		if err != nil {
			return nil, err
		}
		var saved record
		if err := json.Unmarshal(raw, &saved); err != nil || saved.ID != name || !uuid.MatchString(saved.Owner) {
			return nil, fmt.Errorf("could not read a stored cloud task %s", name)
		}
		if saved.active() && (saved.Status != "queued" || saved.Funding == byokFunding) {
			if saved.Status == "canceling" {
				saved.Status = "canceled"
			} else {
				saved.Status = "failed"
				saved.Error = "The cloud worker restarted during this task. Start a new task to retry."
			}
			if err := s.save(saved); err != nil {
				return nil, err
			}
		}
		if !saved.active() {
			_ = os.Remove(s.snapshotPath(name))
		}
		s.jobs[name] = saved
	}
	// A crash between writing the snapshot and publishing its job can leave an
	// orphan that would otherwise keep private source on disk indefinitely.
	for _, entry := range entries {
		id, ok := strings.CutSuffix(entry.Name(), ".tar")
		if _, exists := s.jobs[id]; ok && uuid.MatchString(id) && !exists {
			_ = os.Remove(s.snapshotPath(id))
		}
		if strings.HasPrefix(entry.Name(), ".job-") && entry.Type().IsRegular() {
			_ = os.Remove(filepath.Join(dir, entry.Name()))
		}
	}
	return s, nil
}

func ParseOrigin(raw string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawPath != "" || u.ForceQuery ||
		u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return nil, errors.New("invalid cloud workspace service URL")
	}
	if u.Scheme != "https" && !(u.Scheme == "http" && (u.Hostname() == "localhost" || u.Hostname() == "127.0.0.1")) {
		return nil, errors.New("cloud workspace tasks require HTTPS")
	}
	u.Path = ""
	return u, nil
}

func newID() string {
	var data [16]byte
	_, _ = rand.Read(data[:])
	data[6] = (data[6] & 0x0f) | 0x40
	data[8] = (data[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", data[:4], data[4:6], data[6:8], data[8:10], data[10:])
}

func (s *Service) snapshotPath(id string) string { return filepath.Join(s.dir, id+".tar") }

func (s *Service) save(r record) error {
	data, err := json.Marshal(r)
	if err != nil {
		return err
	}
	return writeAtomic(s.dir, filepath.Join(s.dir, r.ID+".json"), data)
}

func writeAtomic(dir, destination string, data []byte) error {
	f, err := os.CreateTemp(dir, ".job-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	err = errors.Join(err, f.Close())
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), destination)
}

func (s *Service) notify() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

func (s *Service) Run(ctx context.Context) {
	timer := time.NewTicker(time.Minute)
	defer timer.Stop()
	for ctx.Err() == nil {
		r, jobCtx, ok := s.claim(ctx)
		if ok {
			s.execute(jobCtx, r)
			continue
		}
		select {
		case <-s.wake:
		case <-timer.C:
		case <-ctx.Done():
			return
		}
	}
}

func (s *Service) claim(ctx context.Context) (record, context.Context, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	var next record
	for id, r := range s.jobs {
		if !r.active() {
			_ = os.Remove(s.snapshotPath(id))
		}
		if !r.active() && now.Sub(r.Created) >= retention {
			if err := os.Remove(filepath.Join(s.dir, id+".json")); err == nil {
				delete(s.jobs, id)
			}
			continue
		}
		if r.Status != "queued" {
			continue
		}
		if now.Sub(r.Created) >= maxQueueAge {
			r.Status, r.Error = "failed", "The task expired waiting for the cloud worker."
			s.finish(r)
			continue
		}
		if next.ID == "" || r.Created.Before(next.Created) {
			next = r
		}
	}
	if next.ID == "" || ctx.Err() != nil {
		return record{}, nil, false
	}
	next.Status = "running"
	if err := s.save(next); err != nil {
		slog.Error("could not claim cloud workspace job")
		return record{}, nil, false
	}
	jobCtx, cancel := context.WithCancel(ctx)
	s.jobs[next.ID], s.cancel[next.ID] = next, cancel
	return next, jobCtx, true
}

func (s *Service) execute(ctx context.Context, r record) {
	update := func(status string, step *workspaceagent.Progress) {
		s.mu.Lock()
		defer s.mu.Unlock()
		current := s.jobs[r.ID]
		if current.Status == "canceling" {
			return
		}
		current.Status = status
		if step != nil {
			current.Steps = append(slices.Clone(current.Steps), *step)
		}
		if err := s.save(current); err != nil {
			slog.Error("could not save cloud workspace progress")
			return
		}
		s.jobs[r.ID] = current
	}
	var result workspaceagent.Result
	source, err := os.ReadFile(s.snapshotPath(r.ID))
	if err == nil && sha256.Sum256(source) != r.SnapshotHash {
		err = errors.New("task snapshot changed")
	}
	complete := workspaceagent.Completer(func(ctx context.Context, prompt string) (string, error) {
		return s.complete(ctx, r.Owner, prompt, func(state string) {
			if state == "queued" {
				update("waiting-for-ai", nil)
			} else {
				update("running", nil)
			}
		})
	})
	if err == nil && r.Funding == byokFunding {
		complete, err = s.startBYOK(ctx, r)
	}
	if err == nil {
		result, err = workspaceagent.RunCloudSnapshot(ctx, source, r.Request, complete,
			func(step workspaceagent.Progress) { update("running", &step) }, s.runSuite)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	current := s.jobs[r.ID]
	s.cancel[r.ID]()
	delete(s.cancel, r.ID)
	switch {
	case current.Status == "canceling":
		current.Status = "canceled"
	case errors.Is(err, errBYOKPass):
		current.Status, current.Error = "failed", errBYOKPass.Error()
	case err != nil:
		current.Status, current.Error = "failed", "The cloud task could not complete. Start a new task to retry."
	case result.Notice != "" && len(result.Edits) == 0:
		current.Status, current.Error, current.Result = "failed", result.Notice, &result
	default:
		current.Status, current.Result = "ready", &result
	}
	if outcome, encodeErr := json.Marshal(current); encodeErr != nil || len(outcome) > maxOutcome {
		current.Status, current.Error, current.Result = "failed", "The proposed changes exceeded the cloud review size limit.", nil
	}
	s.finish(current)
}

// finish runs under the service lock. Failed disk writes keep the last durable
// state and never cause a model call to be replayed.
func (s *Service) finish(r record) bool {
	if s.byok != nil {
		delete(s.byok.keys, r.ID)
	}
	if err := s.save(r); err != nil {
		slog.Error("could not save cloud workspace outcome")
		return false
	}
	s.jobs[r.ID] = r
	if err := os.Remove(s.snapshotPath(r.ID)); err != nil && !errors.Is(err, os.ErrNotExist) {
		slog.Error("could not remove a finished cloud workspace snapshot")
	}
	return true
}

func (s *Service) supabase(ctx context.Context, method, path, token string, body io.Reader) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, s.auth.ProjectURL+path, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("apikey", s.auth.PublishableKey)
	req.Header.Set("Authorization", token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	return networkClient.Do(req)
}

func (s *Service) verifiedAccount(ctx context.Context, token string) (string, int) {
	if !strings.HasPrefix(token, "Bearer ") || len(token) > 8192 {
		return "", http.StatusUnauthorized
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	res, err := s.supabase(ctx, http.MethodGet, "/auth/v1/user", token, nil)
	if err != nil {
		return "", http.StatusServiceUnavailable
	}
	if res.StatusCode == 401 || res.StatusCode == 403 {
		res.Body.Close()
		return "", http.StatusUnauthorized
	}
	var user struct {
		ID             string `json:"id"`
		EmailConfirmed string `json:"email_confirmed_at"`
		Anonymous      bool   `json:"is_anonymous"`
	}
	if err := decodeResponse(res, &user, 128<<10); err != nil {
		return "", http.StatusServiceUnavailable
	}
	if !uuid.MatchString(user.ID) || user.Anonymous || user.EmailConfirmed == "" || !slices.Contains(s.allowed, user.ID) {
		return "", http.StatusForbidden
	}
	return user.ID, http.StatusOK
}

func (s *Service) hasCredits(ctx context.Context, token string) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	res, err := s.supabase(ctx, http.MethodPost, "/functions/v1/ai-credits", token, bytes.NewBufferString(`{"action":"balance"}`))
	if err != nil {
		return false, err
	}
	var balance struct{ Available int }
	err = decodeResponse(res, &balance, 32<<10)
	return balance.Available > 0, err
}
