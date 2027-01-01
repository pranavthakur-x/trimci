package web

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"reflect"
	"time"

	"github.com/trimci/trimci/internal/ghapp"
	"github.com/trimci/trimci/internal/obs"
	"github.com/trimci/trimci/internal/store"
	"github.com/trimci/trimci/internal/strictjson"
	"github.com/trimci/trimci/internal/teams"
)

// Both preview and delivery are owner-initiated. No GET may contact GitHub.
// The approval is valid only for one actor, workspace, grant and exact change.
func (s *Server) draftApproval(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	actor, ok := s.teamPost(w, r)
	if !ok {
		return
	}
	a, err := s.teamAccess(r)
	if err != nil || a.Role != "owner" {
		teamError(w, teams.ErrForbidden)
		return
	}
	var digest string
	var expires int64
	if !strictjson.Object(http.MaxBytesReader(w, r.Body, 256), map[string]any{"approve": &digest, "expires": &expires}) || digest != "" && len(digest) != 64 {
		teamError(w, teams.ErrInvalid)
		return
	}
	now := time.Now()
	if digest == "" {
		expires = now.Add(10 * time.Minute).Unix()
	} else if expires <= now.Unix() || expires > now.Add(10*time.Minute).Unix() {
		writeJSON(w, http.StatusConflict, map[string]string{"message": "Draft review expired. Review the current diff again."})
		return
	}
	ctx, cancel := context.WithDeadline(r.Context(), time.Unix(min(now.Unix()+50, expires), 0))
	defer cancel()
	id := positive(r.PathValue("repo"))
	st := s.activeStore()
	epochs, ok := st.(store.EvidenceStore)
	if !ok || id <= 0 || s.cfg.GitHub == nil {
		teamError(w, teams.ErrNotFound)
		return
	}
	workspace, grant, err := s.teams.RepositoryGrant(ctx, id)
	if err != nil || workspace != a.ID {
		teamError(w, teams.ErrForbidden)
		return
	}
	repo, err := st.GetRepository(ctx, id)
	if err != nil || !repo.IsEnabled || repo.InstallationID <= 0 {
		teamError(w, teams.ErrNotFound)
		return
	}
	epoch, err := epochs.EvidenceEpoch(ctx, id, repo.InstallationID)
	if err != nil {
		teamError(w, teams.ErrForbidden)
		return
	}
	authorized := func() bool {
		latest, e := s.teams.Access(ctx, a.ID, actor)
		if e != nil || latest.Role != "owner" {
			return false
		}
		owner, g, e := s.teams.RepositoryGrant(ctx, id)
		if e != nil || owner != workspace || grant != g {
			return false
		}
		latestRepo, e := st.GetRepository(ctx, id)
		if e != nil || !latestRepo.IsEnabled || latestRepo.InstallationID != repo.InstallationID || latestRepo.FullName != repo.FullName || latestRepo.DefaultBranch != repo.DefaultBranch || !reflect.DeepEqual(latestRepo.Config, repo.Config) {
			return false
		}
		current, e := epochs.EvidenceEpoch(ctx, id, repo.InstallationID)
		return e == nil && current == epoch
	}
	scope := fmt.Sprintf("v1/%s/%d/%d/%d/%d", workspace, actor.ID, grant, epoch, expires)
	orch := ghapp.NewOrchestrator(st, s.cfg.GitHub, s.cfg.Analyzer, s.cfg.Patcher, nil)
	if r.PathValue("number") != "" {
		n := positive(r.PathValue("number"))
		if n <= 0 || n > 2147483647 {
			teamError(w, teams.ErrInvalid)
			return
		}
		review, prNumber, err := orch.Rollback(ctx, repo, int(n), scope, digest, authorized)
		if err != nil || !authorized() {
			obs.Logger(ctx).Warn("rollback unconfirmed", slog.Int64("repo_id", id), slog.Int64("original", n))
			writeJSON(w, 409, map[string]string{"message": "Reversal unavailable or unconfirmed. Check the workflow revision, regression and GitHub drafts."})
			return
		}
		if digest == "" {
			writeJSON(w, 200, struct {
				ghapp.DraftReview
				Expires int64 `json:"expires"`
			}{review, expires})
			return
		}
		obs.Logger(ctx).Info("approved reversal recorded", slog.Int64("repo_id", id), slog.Int64("actor", actor.ID), slog.Int("number", prNumber))
		writeJSON(w, 201, map[string]int{"number": prNumber})
		return
	}
	finding, err := st.GetFinding(ctx, r.PathValue("finding"))
	if err != nil || finding.RepoID != id {
		teamError(w, teams.ErrNotFound)
		return
	}
	if digest == "" {
		review, _, err := orch.ReviewDraft(ctx, repo, finding, scope)
		if err != nil || !authorized() {
			writeJSON(w, 409, map[string]string{"message": "No current draft is eligible. Check the repository policy, installation and latest audit."})
			return
		}
		writeJSON(w, 200, struct {
			ghapp.DraftReview
			Expires int64 `json:"expires"`
		}{review, expires})
		return
	}
	pr, err := orch.DeliverApproved(ctx, repo, finding, scope, digest, authorized)
	if err != nil {
		obs.Logger(ctx).Warn("draft delivery unconfirmed", slog.Int64("repo_id", id), slog.Int64("actor", actor.ID))
		writeJSON(w, 409, map[string]string{"message": "Draft delivery could not be confirmed. Check the current base, draft cap and GitHub before retrying."})
		return
	}
	if !authorized() {
		teamError(w, teams.ErrForbidden)
		return
	}
	obs.Logger(ctx).Info("approved draft recorded", slog.Int64("repo_id", id), slog.Int64("actor", actor.ID), slog.Int("number", pr.GitHubPRNumber))
	writeJSON(w, 201, map[string]int{"number": pr.GitHubPRNumber})
}
