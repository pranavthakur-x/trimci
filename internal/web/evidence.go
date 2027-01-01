package web

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/trimci/trimci/internal/apperr"
	"github.com/trimci/trimci/internal/guard"
	"github.com/trimci/trimci/internal/investigation/evidence"
	"github.com/trimci/trimci/internal/obs"
	"github.com/trimci/trimci/internal/store"
	"github.com/trimci/trimci/internal/teams"
)

type evidenceAccess struct {
	evidence.Scope
	actor int64
	role  string
}

type evidenceResponse struct {
	Graph *dependencyGraph `json:"dependencies,omitempty"`
	Calls []observedCall   `json:"runtime_calls,omitempty"`
	evidence.Report
	Feedback   string `json:"feedback,omitempty"`
	CanRespond bool   `json:"can_respond"`
}

func hidden() error { return apperr.New(apperr.CodeNotFound, "web.evidence", "Evidence unavailable.") }
func invalidQuery() error {
	return apperr.New(apperr.CodeInvalidInput, "web.evidence", "Invalid evidence request.")
}
func unavailable() error {
	return apperr.New(apperr.CodeInternal, "web.evidence", "Evidence storage is unavailable.")
}
func stale() error {
	return apperr.New(apperr.CodeConflict, "web.evidence", "The evidence changed. Reload the investigation.")
}

func accessError(err error) error {
	if errors.Is(err, teams.ErrNotFound) || errors.Is(err, teams.ErrForbidden) || apperr.IsCode(err, apperr.CodeNotFound) {
		return hidden()
	}
	return unavailable()
}

// Resolve membership, installation and both grant generations from current
// server state. Neither a workspace nor an epoch is accepted in the query.
func (s *Server) evidenceAccess(r *http.Request, st store.EvidenceStore, repoID int64) (evidenceAccess, error) {
	var access evidenceAccess
	identity, err := s.teamIdentity(r)
	if err != nil {
		return access, apperr.New(apperr.CodeUnauthorized, "web.evidence", "Sign in to view evidence.")
	}
	cookie, err := r.Cookie(teamCookie)
	if err != nil || !s.cfg.EvidenceWorkspaces[cookie.Value] {
		return access, hidden()
	}
	a, err := s.teams.Access(r.Context(), cookie.Value, identity)
	if err != nil {
		return access, accessError(err)
	}
	workspace, grant, err := s.teams.RepositoryGrant(r.Context(), repoID)
	if err != nil {
		return access, accessError(err)
	}
	if workspace != a.ID {
		return access, hidden()
	}
	repo, err := s.activeStore().GetRepository(r.Context(), repoID)
	if err != nil {
		return access, accessError(err)
	}
	if !repo.IsEnabled || repo.InstallationID <= 0 {
		return access, hidden()
	}
	epoch, err := st.EvidenceEpoch(r.Context(), repoID, repo.InstallationID)
	if err != nil {
		return access, accessError(err)
	}
	access.Scope = evidence.Scope{Workspace: a.ID, RepoID: repoID, InstallationID: repo.InstallationID, GrantEpoch: grant, RepoEpoch: epoch}
	access.actor = identity.ID
	access.role = a.Role
	return access, nil
}

type evidenceQuery struct {
	repo       int64
	window     evidence.Window
	goal       evidence.Goal
	snapshot   string
	list, jobs bool
	cursor     string
}

func positive(v string) int64 {
	if len(v) == 0 || len(v) > 19 || v[0] < '1' || v[0] > '9' {
		return 0
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil {
		return 0
	}
	return n
}

func parseEvidence(r *http.Request, now time.Time) (q evidenceQuery, err error) {
	if len(r.URL.RawQuery) > 512 {
		return q, invalidQuery()
	}
	values, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return q, invalidQuery()
	}
	q.list = strings.HasSuffix(r.URL.Path, "/workflows")
	q.jobs = strings.HasSuffix(r.URL.Path, "/jobs")
	for k, v := range values {
		if len(v) != 1 || v[0] == "" {
			return q, invalidQuery()
		}
		switch k {
		case "repo_id", "days":
		case "cursor":
			if !q.jobs || len(v[0]) != 64 {
				return q, invalidQuery()
			}
			q.cursor = v[0]
		case "workflow_id", "goal", "snapshot_id":
			if q.list {
				return q, invalidQuery()
			}
		default:
			return q, invalidQuery()
		}
	}
	days := int64(evidence.MaxDays)
	if values.Has("days") {
		days = positive(values.Get("days"))
	}
	q.repo = positive(values.Get("repo_id"))
	if days < 1 || days > evidence.MaxDays || q.repo == 0 {
		return q, invalidQuery()
	}
	q.window = evidence.Window{Start: now.AddDate(0, 0, -int(days)), End: now, WorkflowID: positive(values.Get("workflow_id"))}
	q.goal = evidence.Goal(values.Get("goal"))
	q.snapshot = values.Get("snapshot_id")
	if !q.list && (!q.window.Valid() || !q.goal.IsValid() || ((q.snapshot != "" || r.Method == "POST" || q.jobs) && len(q.snapshot) != 64)) {
		return q, invalidQuery()
	}
	return q, nil
}

func (s *Server) handleEvidence(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	if len(s.cfg.EvidenceWorkspaces) == 0 {
		http.NotFound(w, r)
		return
	}
	if !s.ipLimiter.Allow(guard.ExtractClientIP(r), time.Now()) {
		w.Header().Set("Retry-After", "1")
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"message": "Too many evidence requests. Try again shortly."})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	data, err := s.evidenceResult(r.WithContext(ctx))
	if err != nil {
		status := apperr.CodeOf(err).HTTPStatus()
		msg := "Evidence is temporarily unavailable."
		if status >= 500 {
			status = http.StatusServiceUnavailable
		} else {
			var app *apperr.Error
			if errors.As(err, &app) {
				msg = app.Message
			}
		}
		writeJSON(w, status, map[string]string{"message": msg})
		return
	}
	writeJSON(w, http.StatusOK, data)
}

func (s *Server) evidenceResult(r *http.Request) (data any, err error) {
	ctx, span := obs.StartSpan(r.Context(), "web.evidenceResult")
	defer span.End(&err)
	r = r.WithContext(ctx)
	q, err := parseEvidence(r, time.Now().UTC())
	if err != nil {
		return nil, err
	}
	st, ok := s.activeStore().(store.EvidenceStore)
	if !ok {
		return nil, unavailable()
	}
	access, err := s.evidenceAccess(r, st, q.repo)
	if err != nil {
		return nil, err
	}
	recheck := func() error {
		latest, err := s.evidenceAccess(r, st, q.repo)
		if err != nil {
			return err
		}
		if latest != access {
			return hidden()
		}
		return nil
	}
	if q.list {
		list, err := st.EvidenceWorkflows(ctx, access.Scope, q.window.Start)
		if err != nil {
			return nil, accessError(err)
		}
		if err := recheck(); err != nil {
			return nil, err
		}
		return map[string]any{"workflows": list}, nil
	}
	snapshot, err := st.ReadEvidence(ctx, access.Scope, q.window)
	if err != nil {
		return nil, accessError(err)
	}
	id, err := evidence.SnapshotID(access.Scope, snapshot, access.actor)
	if err != nil {
		return nil, unavailable()
	}
	if q.snapshot != "" && id != q.snapshot {
		return nil, stale()
	}
	if strings.HasSuffix(r.URL.Path, "/ai") {
		if q.snapshot == "" || q.window.End.Sub(q.window.Start) != evidence.MaxDays*24*time.Hour {
			return nil, invalidQuery()
		}
		data, err := s.installedAIView(r, access, q, snapshot)
		if err != nil {
			return nil, err
		}
		if err := recheck(); err != nil {
			return nil, err
		}
		return data, nil
	}
	if q.jobs {
		page, err := evidence.Jobs(ctx, snapshot, id, q.cursor)
		if err != nil {
			if apperr.IsCode(err, apperr.CodeConflict) {
				return nil, stale()
			}
			return nil, unavailable()
		}
		if err := recheck(); err != nil {
			return nil, err
		}
		return page, nil
	}
	report, err := evidence.Evaluate(ctx, snapshot, q.goal)
	if err != nil {
		return nil, unavailable()
	}
	report.SnapshotID = id
	span.AddAttr(slog.String("goal", string(q.goal)), slog.String("state", report.State))
	d := store.Disposition{Scope: access.Scope, Actor: access.actor, Goal: q.goal, Snapshot: id}
	canRespond := access.role != "viewer" && report.Candidate != nil
	if r.Method == http.MethodPost {
		if !canRespond || !guard.VerifySameOriginBrowserPOST(r) {
			return nil, hidden()
		}
		var body struct {
			Reason string `json:"reason"`
		}
		payload, err := io.ReadAll(io.LimitReader(r.Body, 257))
		if err != nil || len(payload) > 256 {
			return nil, invalidQuery()
		}
		dec := json.NewDecoder(bytes.NewReader(payload))
		dec.DisallowUnknownFields()
		if dec.Decode(&body) != nil || dec.Decode(new(any)) != io.EOF {
			return nil, invalidQuery()
		}
		switch body.Reason {
		case "intentional", "wrong_target", "missing_context":
		default:
			return nil, invalidQuery()
		}
		if err := recheck(); err != nil {
			return nil, err
		}
		if err := st.SaveFeedback(ctx, d, body.Reason); err != nil {
			if apperr.IsCode(err, apperr.CodeConflict) {
				return nil, stale()
			}
			return nil, accessError(err)
		}
		return map[string]any{"feedback": body.Reason}, nil
	}
	reason, err := st.Feedback(ctx, d)
	if err != nil {
		return nil, accessError(err)
	}
	calls, graph := s.observedCalls(r, st, access, snapshot)
	if err := recheck(); err != nil {
		return nil, err
	}
	return evidenceResponse{Graph: graph, Calls: calls, Report: report, Feedback: reason, CanRespond: canRespond && reason == ""}, nil
}
