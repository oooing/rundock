package api

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/launcher-sidecar/internal/diagnostics"
	"github.com/launcher-sidecar/internal/publisher"
	"github.com/launcher-sidecar/internal/store"
)

// Stream a complete worktree at a time so the dashboard can render early.
func (s *Server) handleGitSummaries(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var body struct {
		IDs []string `json:"ids"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	if err := readJSON(r, &body); err != nil || len(body.IDs) == 0 {
		writeError(w, http.StatusBadRequest, "project IDs required")
		return
	}
	w.Header().Set("Content-Type", "application/x-ndjson")
	w.Header().Set("Cache-Control", "no-store")
	encoder := json.NewEncoder(w)
	started := false
	err := s.Publisher.DashboardGit(r.Context(), body.IDs, func(result map[string]publisher.CardGit) error {
		started = true
		if err := encoder.Encode(result); err != nil {
			return err
		}
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		return nil
	})
	if err != nil && !started && r.Context().Err() == nil {
		writeError(w, http.StatusInternalServerError, "无法读取项目版本")
	}
}

func writePublisherError(w http.ResponseWriter, err error) {
	if pe, ok := err.(*publisher.Error); ok {
		status := http.StatusBadRequest
		if pe.Code == "app_not_found" || pe.Code == "release_not_found" {
			status = http.StatusNotFound
		} else if pe.Code == "status_changed" || pe.Code == "release_in_progress" || pe.Code == "tag_exists" || pe.Code == "staged_changes" || pe.Code == "version_plan_changed" || pe.Code == "candidate_stale" {
			status = http.StatusConflict
		}
		body := map[string]any{"error": pe.Message, "code": pe.Code}
		if pe.MergeReview != nil {
			body["mergeReview"] = pe.MergeReview
		}
		if pe.Preflight != nil {
			body["preflight"] = pe.Preflight
		}
		writeJSON(w, status, body)
		return
	}
	writeError(w, http.StatusInternalServerError, err.Error())
}

func (s *Server) handleReleasePreflight(w http.ResponseWriter, r *http.Request, appID string) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	started := time.Now()
	var pf *publisher.Preflight
	var err error
	if r.URL.Query().Get("remote") == "true" {
		pf, err = s.Publisher.Preflight(r.Context(), appID)
	} else {
		pf, err = s.Publisher.PreflightLocal(r.Context(), appID)
	}
	if err != nil {
		s.recordPublisherFailure(appID, "release.preflight", err, time.Since(started))
		writePublisherError(w, err)
		return
	}
	if s.Diagnostics != nil {
		s.Diagnostics.Record(diagnostics.Event{
			AppID: appID, Kind: "performance", Severity: "info", Source: "release",
			Operation: "release.preflight", Status: "succeeded", DurationMS: time.Since(started).Milliseconds(),
			Message: "发布检查完成",
		})
	}
	writeJSON(w, http.StatusOK, pf)
}

func (s *Server) handleReleaseBranchSync(w http.ResponseWriter, r *http.Request, appID string) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if !s.allowLocalOperation(w, r) {
		return
	}
	var body publisher.BranchSyncRequest
	r.Body = http.MaxBytesReader(w, r.Body, 128<<10)
	if err := readJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid body")
		return
	}
	result, err := s.Publisher.SyncBranch(r.Context(), appID, body)
	if err != nil {
		writePublisherError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (s *Server) handleReleaseUnstage(w http.ResponseWriter, r *http.Request, appID string) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var body struct {
		StatusFingerprint string `json:"statusFingerprint"`
	}
	if err := readJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid body")
		return
	}
	pf, err := s.Publisher.Unstage(r.Context(), appID, body.StatusFingerprint)
	if err != nil {
		writePublisherError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, pf)
}

func (s *Server) handleReleaseNotesDraft(w http.ResponseWriter, r *http.Request, appID string) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var body publisher.NotesDraftRequest
	if err := readJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid body: "+err.Error())
		return
	}
	started := time.Now()
	draft, err := s.Publisher.DraftReleaseNotes(r.Context(), appID, body)
	if err != nil {
		s.recordPublisherFailure(appID, "release.notes_draft", err, time.Since(started))
		writePublisherError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, draft)
}

func (s *Server) handleReleaseProfile(w http.ResponseWriter, r *http.Request, appID string) {
	if a, _ := s.Store.GetApp(appID); a == nil {
		writeError(w, http.StatusNotFound, "app not found")
		return
	}
	switch r.Method {
	case http.MethodGet:
		p, err := s.Store.GetReleaseProfile(appID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, p)
	case http.MethodPatch:
		p, profileErr := s.Store.GetReleaseProfile(appID)
		if profileErr != nil {
			writePublisherError(w, profileErr)
			return
		}
		if err := readJSON(r, p); err != nil {
			writeError(w, http.StatusBadRequest, "invalid body: "+err.Error())
			return
		}
		p.AppID = appID
		if err := s.Publisher.SaveProfile(p); err != nil {
			writePublisherError(w, err)
			return
		}
		updated, _ := s.Store.GetReleaseProfile(appID)
		writeJSON(w, http.StatusOK, updated)
	default:
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (s *Server) handleAppReleases(w http.ResponseWriter, r *http.Request, appID string) {
	switch r.Method {
	case http.MethodGet:
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		runs, err := s.Store.ListReleaseRuns(appID, limit)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		if runs == nil {
			runs = []*store.ReleaseRun{}
		}
		// Pure local builds have their own origin-restricted history endpoint.
		// Never expose their source paths through this legacy public release list.
		formalRuns := make([]*store.ReleaseRun, 0, len(runs))
		for _, run := range runs {
			if !publisher.IsLocalBuild(run) {
				formalRuns = append(formalRuns, run)
			}
		}
		writeJSON(w, http.StatusOK, formalRuns)
	case http.MethodPost:
		started := time.Now()
		var body publisher.CreateRequest
		if err := readJSON(r, &body); err != nil {
			writeError(w, http.StatusBadRequest, "invalid body: "+err.Error())
			return
		}
		if body.BuildMode == "" {
			profile, err := s.Store.GetReleaseProfile(appID)
			if err != nil {
				writePublisherError(w, err)
				return
			}
			body.BuildMode = profile.BuildMode
			if body.BuildMode == "" {
				body.BuildMode = "github"
			}
		}
		run, err := s.Publisher.Start(r.Context(), appID, body)
		if err != nil {
			_ = s.Store.RejectReleasePreparation(appID, body.CandidateID)
			s.recordPublisherFailure(appID, "release.create", err, time.Since(started))
			writePublisherError(w, err)
			return
		}
		writeJSON(w, http.StatusAccepted, run)
	default:
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (s *Server) recordPublisherFailure(appID, operation string, err error, duration time.Duration) {
	if s.Diagnostics == nil || err == nil {
		return
	}
	code := "release_error"
	message := err.Error()
	if typed, ok := err.(*publisher.Error); ok {
		code = typed.Code
		message = typed.Message
	}
	s.Diagnostics.Record(diagnostics.Event{
		AppID: appID, Kind: "error", Severity: "error", Source: "release",
		Operation: operation, Status: "failed", DurationMS: duration.Milliseconds(),
		ErrorCode: code, Message: message,
	})
}

func (s *Server) handleAppReleasePrep(w http.ResponseWriter, r *http.Request) {
	appID, rest := pathTail("/api/apps/", r.URL.Path)
	switch {
	case rest == "release/preparations":
		s.handleReleasePreparations(w, r, appID)
	case rest == "release/candidate" || strings.HasPrefix(rest, "release/candidate/"):
		s.handleReleaseCandidate(w, r, appID, strings.TrimPrefix(rest, "release/candidate"))
	default:
		s.handleAppDetail(w, r)
	}
}

func (s *Server) handleReleaseCandidate(w http.ResponseWriter, r *http.Request, appID, rest string) {
	rest = strings.TrimPrefix(rest, "/")
	switch {
	case rest != "" && r.Method == http.MethodGet:
		view, err := s.Publisher.GetCandidate(appID, rest)
		if err != nil {
			writePublisherError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, view)
	case rest == "" && r.Method == http.MethodPost:
		var body publisher.CandidateRequest
		if err := readJSON(r, &body); err != nil {
			writeError(w, http.StatusBadRequest, "invalid body: "+err.Error())
			return
		}
		view, err := s.Publisher.PrepareCandidate(r.Context(), appID, body)
		if err != nil {
			writePublisherError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, view)
	case rest == "review" && r.Method == http.MethodPost:
		var body struct {
			CandidateID string                         `json:"candidateId"`
			Exceptions  []publisher.SensitiveException `json:"sensitiveExceptions"`
		}
		if err := readJSON(r, &body); err != nil {
			writeError(w, http.StatusBadRequest, "invalid body")
			return
		}
		view, err := s.Publisher.ReviewCandidate(r.Context(), appID, body.CandidateID, body.Exceptions)
		if err != nil {
			writePublisherError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, view)
	case rest == "check" && r.Method == http.MethodPost:
		var body struct {
			CandidateID string `json:"candidateId"`
		}
		if err := readJSON(r, &body); err != nil {
			writeError(w, http.StatusBadRequest, "invalid body: "+err.Error())
			return
		}
		view, err := s.Publisher.RunCandidateChecks(r.Context(), appID, body.CandidateID)
		if err != nil {
			writePublisherError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, view)
	case rest == "cancel" && r.Method == http.MethodPost:
		var body struct {
			CandidateID string `json:"candidateId"`
		}
		if err := readJSON(r, &body); err != nil {
			writeError(w, http.StatusBadRequest, "invalid body: "+err.Error())
			return
		}
		view, err := s.Publisher.CancelCandidate(appID, body.CandidateID)
		if err != nil {
			writePublisherError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, view)
	default:
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (s *Server) handleReleaseDetail(w http.ResponseWriter, r *http.Request) {
	runID, rest := pathTail("/api/releases/", r.URL.Path)
	if runID == "" {
		writeError(w, http.StatusNotFound, "release id required")
		return
	}
	if strings.HasPrefix(rest, "artifacts/") || rest == "open-artifact-dir" || rest == "saved-artifacts" {
		s.handleReleaseSavedArtifact(w, r, runID, rest)
		return
	}
	// Stable legacy release URLs remain valid, but do not inherit the old CORS
	// authority for new local-only runs. Gate every suffix before GET, cancel,
	// sync or retry can inspect or mutate a standalone build.
	run, lookupErr := s.Store.GetReleaseRun(runID)
	if lookupErr != nil {
		writeError(w, http.StatusInternalServerError, "无法读取发布任务")
		return
	}
	if publisher.IsLocalBuild(run) && !s.allowLocalOperation(w, r) {
		return
	}
	if rest == "cancel" || rest == "sync" {
		if r.Method != http.MethodPost {
			writeError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		var err error
		if rest == "cancel" {
			err = s.Publisher.Cancel(runID)
		} else {
			err = s.Publisher.RetrySync(r.Context(), runID)
		}
		if err != nil {
			writePublisherError(w, err)
			return
		}
		view, err := s.Publisher.GetRun(runID, 0)
		if err != nil {
			writePublisherError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, view)
		return
	}
	if rest == "retry" {
		if r.Method != http.MethodPost {
			writeError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		var body publisher.RetryRequest
		if err := readJSON(r, &body); err != nil && !errors.Is(err, io.EOF) {
			writeError(w, http.StatusBadRequest, "invalid body: "+err.Error())
			return
		}
		run, err := s.Publisher.Retry(runID, body)
		if err != nil {
			writePublisherError(w, err)
			return
		}
		writeJSON(w, http.StatusAccepted, run)
		return
	}
	if rest != "" || r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	since, _ := strconv.ParseInt(r.URL.Query().Get("sinceLogId"), 10, 64)
	view, err := s.Publisher.RunView(run, since)
	if err != nil {
		writePublisherError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}
