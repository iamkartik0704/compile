package cloudworkspace

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"compile-sidecar/internal/workspaceagent"
)

const submissionLimit = 6 << 20

func sendJSON(w http.ResponseWriter, code int, body any) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(body)
}

func problem(w http.ResponseWriter, code int, message string) {
	sendJSON(w, code, map[string]string{"error": message})
}

func (s *Service) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("GET /jobs", s.authorize(s.list))
	mux.HandleFunc("POST /jobs", s.authorize(s.submit))
	mux.HandleFunc("GET /jobs/{id}", s.authorize(s.get))
	mux.HandleFunc("DELETE /jobs/{id}", s.authorize(s.stop))
	return mux
}

func (s *Service) authorize(handler func(http.ResponseWriter, *http.Request, string)) http.HandlerFunc {
	return func(w http.ResponseWriter, req *http.Request) {
		owner, code := s.verifiedAccount(req.Context(), req.Header.Get("Authorization"))
		if code != http.StatusOK {
			switch code {
			case http.StatusForbidden:
				problem(w, code, "Cloud workspace tasks are unavailable for this account.")
			case http.StatusUnauthorized:
				problem(w, code, "Sign in again to access your cloud workspace tasks.")
			default:
				problem(w, code, "Could not verify your Compile account.")
			}
			return
		}
		handler(w, req, owner)
	}
}

func (s *Service) list(w http.ResponseWriter, _ *http.Request, owner string) {
	s.mu.Lock()
	jobs := make([]Job, 0)
	for _, r := range s.jobs {
		if r.Owner == owner {
			j := r.Job
			j.Result, j.Steps = nil, nil
			jobs = append(jobs, j)
		}
	}
	s.mu.Unlock()
	slices.SortFunc(jobs, func(a, b Job) int { return b.Created.Compare(a.Created) })
	sendJSON(w, http.StatusOK, jobs)
}

func (s *Service) get(w http.ResponseWriter, req *http.Request, owner string) {
	s.mu.Lock()
	r := s.jobs[req.PathValue("id")]
	s.mu.Unlock()
	if r.Owner != owner {
		problem(w, http.StatusNotFound, "Cloud workspace task not found.")
		return
	}
	sendJSON(w, http.StatusOK, r.Job)
}

func (s *Service) submit(w http.ResponseWriter, req *http.Request, owner string) {
	select {
	case s.uploads <- struct{}{}:
		defer func() { <-s.uploads }()
	default:
		problem(w, http.StatusTooManyRequests, "The cloud worker is busy. Try uploading again shortly.")
		return
	}
	var input Submission
	reader := json.NewDecoder(http.MaxBytesReader(w, req.Body, submissionLimit))
	reader.DisallowUnknownFields()
	if err := reader.Decode(&input); err != nil || reader.Decode(new(any)) != io.EOF ||
		!uuid.MatchString(input.ID) || len(input.Label) > 256 || !utf8.ValidString(input.Label) ||
		strings.ContainsFunc(input.Label, unicode.IsControl) {
		problem(w, http.StatusBadRequest, "Invalid cloud workspace task or snapshot exceeds 4 MiB.")
		return
	}
	if err := workspaceagent.ValidateCloudRequest(input.Request); err != nil {
		problem(w, http.StatusBadRequest, err.Error())
		return
	}
	funding := ""
	var provider keyProvider
	var providerKey string
	if input.BYOK != nil {
		if s.byok == nil {
			problem(w, http.StatusForbidden, "Personal-key cloud tasks are unavailable.")
			return
		}
		funding = input.BYOK.Provider
		if funding == "" {
			funding = byokFunding // Older desktop builds submit OpenRouter keys without a provider.
		}
		var supported bool
		provider, supported = s.byok.provider(funding)
		if !supported {
			problem(w, http.StatusBadRequest, "This background AI provider is unavailable.")
			return
		}
		providerKey = input.BYOK.Key
		if provider.keyPattern == nil {
			if providerKey != "" {
				problem(w, http.StatusBadRequest, "Configure this provider key on your private worker.")
				return
			}
			providerKey = s.byok.privateKeys[funding]
		}
		if !input.BYOK.Consent || (provider.keyPattern != nil && !provider.keyPattern.MatchString(providerKey)) {
			problem(w, http.StatusBadRequest, "Provide a "+provider.name+" inference key and consent to use it for this task.")
			return
		}
		if strings.Contains(input.Request.Task, providerKey) ||
			strings.Contains(input.Request.ProjectDir, providerKey) ||
			strings.Contains(input.Label, providerKey) ||
			bytes.Contains(input.Snapshot, []byte(providerKey)) {
			problem(w, http.StatusBadRequest, "Remove the provider key from the task and workspace files.")
			return
		}
	}
	hash := sha256.Sum256(input.Snapshot)
	replay := func(old record) {
		if old.Owner == owner && old.SnapshotHash == hash && old.Label == input.Label &&
			old.Request == input.Request && old.Funding == funding {
			sendJSON(w, http.StatusOK, old.Job)
			return
		}
		problem(w, http.StatusConflict, "This cloud task ID has already been used.")
	}
	s.mu.Lock()
	old, exists := s.jobs[input.ID]
	s.mu.Unlock()
	if exists {
		replay(old)
		return
	}
	if err := workspaceagent.ValidateCloudSnapshot(input.Snapshot); err != nil {
		problem(w, http.StatusBadRequest, err.Error())
		return
	}
	if !s.checkFunding(w, req, providerKey, provider) {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if old, exists := s.jobs[input.ID]; exists {
		replay(old)
		return
	}
	now := time.Now()
	recent, pending := 0, 0
	for _, r := range s.jobs {
		if r.active() {
			pending++
			if r.Owner == owner {
				problem(w, http.StatusConflict, "You already have a cloud workspace task in progress.")
				return
			}
		}
		if r.Owner == owner && now.Sub(r.Created) < time.Hour {
			recent++
		}
	}
	if len(s.jobs) >= maxRecords || pending >= maxPending || recent >= 4 {
		problem(w, http.StatusTooManyRequests, "The cloud task limit has been reached. Try again later.")
		return
	}
	r := record{
		Job:   Job{ID: input.ID, Label: input.Label, Task: input.Request.Task, Status: "queued", Created: now.UTC(), Funding: funding},
		Owner: owner, Request: input.Request, SnapshotHash: hash,
	}
	if err := writeAtomic(s.dir, s.snapshotPath(r.ID), input.Snapshot); err != nil {
		problem(w, http.StatusServiceUnavailable, "Could not store the workspace snapshot.")
		return
	}
	if err := s.save(r); err != nil {
		_ = os.Remove(s.snapshotPath(r.ID))
		problem(w, http.StatusServiceUnavailable, "Could not start the cloud task.")
		return
	}
	s.jobs[r.ID] = r
	if input.BYOK != nil {
		s.byok.keys[r.ID] = providerKey
	}
	s.notify()
	sendJSON(w, http.StatusAccepted, r.Job)
}

func (s *Service) checkFunding(w http.ResponseWriter, req *http.Request, key string, provider keyProvider) bool {
	token := req.Header.Get("Authorization")
	if key == "" {
		hasCredits, err := s.hasCredits(req.Context(), token)
		if err != nil {
			problem(w, http.StatusServiceUnavailable, "Could not verify your Compile AI credit balance.")
			return false
		}
		if !hasCredits {
			problem(w, http.StatusPaymentRequired, "Add Compile AI credits before starting a cloud task.")
		}
		return hasCredits
	}
	pass, err := s.cloudPass(req.Context(), token, "", "status", "")
	if err != nil {
		problem(w, http.StatusServiceUnavailable, "Could not verify your cloud day pass.")
		return false
	}
	if pass.Status == "payment_review" {
		problem(w, http.StatusForbidden, "Your cloud day pass is paused while a payment is under review.")
		return false
	}
	if !pass.active(time.Now()) {
		problem(w, http.StatusPaymentRequired, errBYOKPass.Error())
		return false
	}
	if err := s.byok.checkKey(req.Context(), provider, key); err != nil {
		problem(w, http.StatusUnprocessableEntity, err.Error())
		return false
	}
	return true
}

func (s *Service) stop(w http.ResponseWriter, req *http.Request, owner string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r := s.jobs[req.PathValue("id")]
	if r.Owner != owner {
		problem(w, http.StatusNotFound, "Cloud workspace task not found.")
		return
	}
	switch r.Status {
	case "queued":
		r.Status = "canceled"
		if !s.finish(r) {
			problem(w, http.StatusServiceUnavailable, "Could not cancel the cloud task.")
			return
		}
	case "running", "waiting-for-ai":
		cancel, active := s.cancel[r.ID]
		if !active {
			problem(w, http.StatusServiceUnavailable, "Could not cancel the cloud task.")
			return
		}
		r.Status = "canceling"
		if err := s.save(r); err != nil {
			problem(w, http.StatusServiceUnavailable, "Could not cancel the cloud task.")
			return
		}
		s.jobs[r.ID] = r
		cancel()
	}
	sendJSON(w, http.StatusOK, r.Job)
}
