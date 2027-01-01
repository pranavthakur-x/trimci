package web

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/trimci/trimci/internal/ghapp"
	"github.com/trimci/trimci/internal/guard"
	"github.com/trimci/trimci/internal/investigation/evidence"
	"github.com/trimci/trimci/internal/obs"
	"github.com/trimci/trimci/internal/scans"
	"github.com/trimci/trimci/internal/strictjson"
	"github.com/trimci/trimci/internal/teams"
)

var scanKey = regexp.MustCompile(`^[a-zA-Z0-9_-]{16,128}$`)

func (s *Server) registerPublicScans() {
	s.publicReader = ghapp.NewPublicReader(s.cfg.GitHubAPIBaseURL)
	s.scans = &scans.Memory{}
	if db, ok := s.activeStore().(interface{ Pool() *pgxpool.Pool }); ok {
		s.scans = scans.Postgres{Pool: db.Pool()}
	}
	s.mux.HandleFunc("POST /api/v2/scans", s.startPublicScan)
	s.mux.HandleFunc("POST /api/v1/github/repositories/public", s.startPublicScan)
	s.mux.HandleFunc("GET /api/v2/scans/{id}/workflows/{workflow}/history", s.scanHistory)
	s.mux.HandleFunc("GET /api/v2/scans/{id}/workflows/{workflow}/{goal}/ai", s.scanAI)
	s.mux.HandleFunc("POST /api/v2/scans/{id}/workflows/{workflow}/{goal}/ai", s.scanAI)
	s.mux.HandleFunc("GET /api/v2/scans", s.publicScan)
	s.mux.HandleFunc("GET /api/v2/scans/{id}", s.publicScan)
	s.mux.HandleFunc("POST /api/v2/scans/{id}/revalidate", s.revalidateScan)
	s.mux.HandleFunc("POST /api/v2/scans/{id}/cancel", s.publicScan)
}

func (s *Server) RunPublicScans(ctx context.Context) {
	worker := scans.Worker{Store: s.scans, Reader: s.publicReader, Authorized: func(ctx context.Context, scan scans.Scan) bool {
		a, err := s.teams.Access(ctx, scan.Workspace, teams.Identity{ID: scan.Actor})
		return err == nil && (a.Role == "owner" || a.Role == "admin")
	}}
	go s.runAutomaticAI(ctx)
	worker.Run(ctx)
}

func scanError(w http.ResponseWriter, err error) {
	code, msg := 503, "Scan storage unavailable. Retry shortly."
	switch {
	case errors.Is(err, scans.ErrConflict):
		code, msg = 409, "This request key belongs to another scan configuration."
	case errors.Is(err, scans.ErrMissing):
		code, msg = 404, "Scan unavailable or expired."
	case errors.Is(err, scans.ErrBusy):
		code, msg = 429, "Too many active scans. Wait for a scan to finish."
	}
	writeJSON(w, code, map[string]string{"message": msg})
}

func (s *Server) startPublicScan(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	i, ok := s.teamPost(w, r)
	if !ok {
		return
	}
	a, err := s.teamAccess(r)
	if err != nil || a.Role != "owner" && a.Role != "admin" {
		teamError(w, teams.ErrForbidden)
		return
	}
	var repo, source string
	var goal evidence.Goal
	body := http.MaxBytesReader(w, r.Body, 2048)
	if !strictjson.Object(body, map[string]any{"repo": &repo, "source": &source, "auto_goal": &goal}) || source != "" && source != "public" || goal != "" && !goal.IsValid() {
		teamError(w, teams.ErrInvalid)
		return
	}
	owner, name, valid := parsePublicRepoSlug(repo)
	if !valid {
		writeJSON(w, 400, map[string]string{"message": "Enter a GitHub owner/repo or repository URL."})
		return
	}
	key := r.Header.Get("Idempotency-Key")
	if key == "" && r.URL.Path == "/api/v1/github/repositories/public" {
		key = obs.NewID("req")
	}
	if !scanKey.MatchString(key) {
		teamError(w, teams.ErrInvalid)
		return
	}
	request := scans.New(a.ID, i.ID, strings.ToLower(owner+"/"+name))
	request.AutoGoal = goal
	scan, err := s.scans.Admit(r.Context(), request, key)
	if err != nil {
		scanError(w, err)
		return
	}
	w.Header().Set("Location", "/api/v2/scans/"+scan.ID)
	w.Header().Set("Retry-After", "2")
	writeJSON(w, 202, map[string]any{"scan_id": scan.ID, "state": scan.State, "repository": scan.Repository})
}

func (s *Server) publicScan(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	a, err := s.teamAccess(r)
	if err != nil {
		teamError(w, err)
		return
	}
	ctx, id := r.Context(), r.PathValue("id")
	if id == "" {
		recent, err := s.scans.List(ctx, a.ID)
		if err != nil {
			scanError(w, err)
			return
		}
		writeJSON(w, 200, recent)
		return
	}
	if r.Method == http.MethodPost {
		if !guard.VerifySameOriginBrowserPOST(r) || a.Role != "owner" && a.Role != "admin" {
			teamError(w, teams.ErrForbidden)
			return
		}
		if err = s.scans.Cancel(ctx, a.ID, id); err != nil {
			scanError(w, err)
			return
		}
	}
	scan, err := s.scans.Get(ctx, a.ID, id)
	if err != nil {
		scanError(w, err)
		return
	}
	if scan.State == scans.Running || scan.State == scans.Queued {
		w.Header().Set("Retry-After", "2")
	}
	if len(scan.Workflows) > 0 && !freshScan(scan, 5*time.Minute) {
		scan.Progress = scans.Progress{RetryAt: scan.Progress.RetryAt, Stage: "verification_required", Message: "Verify that the repository is still public to view these results."}
	}
	writeJSON(w, 200, scan)
}

func (s *Server) PurgePublicScans(ctx context.Context) {
	if db, ok := s.scans.(scans.Postgres); ok {
		ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		if _, err := db.Pool.Exec(ctx, "DELETE FROM public_scans WHERE created_at<now()-interval '24 hours'"); err != nil {
			obs.Logger(ctx).Error("public scan cleanup failed")
		}
	}
}
