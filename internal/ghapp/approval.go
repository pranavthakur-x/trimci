package ghapp

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/trimci/trimci/internal/domain"
	"github.com/trimci/trimci/internal/guard"
)

var ErrDraftChanged = errors.New("draft approval unavailable or stale")

type DraftReview struct {
	Base   string `json:"base"`
	Blob   string `json:"blob"`
	Path   string `json:"path"`
	Diff   string `json:"diff"`
	Digest string `json:"digest"`
}

// ReviewDraft verifies the exact local change against the current remote
// default branch. Approval cannot move to another actor, grant or revision.
func (o *Orchestrator) ReviewDraft(ctx context.Context, repo domain.Repository, f domain.Finding, scope string) (DraftReview, domain.WorkflowFile, error) {
	var empty domain.WorkflowFile
	g, ok := o.gh.(*LiveGitHubGateway)
	if !ok || !g.AppConfigured() || !repo.IsEnabled || repo.InstallationID <= 0 || repo.Config.MaxOpenPRs <= 0 || !repo.Config.Mode.IsValid() || repo.Config.Mode == domain.ModeReadOnly || f.RepoID != repo.ID || f.Status != domain.FindingOpen || f.RuleID == domain.RuleConcurrencyCancel || f.Evidence.SampledRunsCount < 1 || !workflowPath.MatchString(f.WorkflowPath) {
		return DraftReview{}, empty, ErrDraftChanged
	}
	files, err := o.store.ListWorkflowFiles(ctx, repo.ID)
	if err != nil {
		return DraftReview{}, empty, err
	}
	for _, file := range files {
		if file.Path != f.WorkflowPath || !gitObject.MatchString(file.ContentSHA) {
			continue
		}
		verified, err := o.patcher.PatchAndVerify(ctx, repo, file, f)
		if err != nil || verified.UnifiedDiff == "" || verified.UnifiedDiff != f.UnifiedDiffPreview || guard.ScrubSecretsAndPII(verified.UnifiedDiff) != verified.UnifiedDiff || len(guard.ScanHardcodedSecrets(verified.PatchedYAML)) != 0 {
			return DraftReview{}, empty, ErrDraftChanged
		}
		owner, name, ok := strings.Cut(repo.FullName, "/")
		if !ok {
			return DraftReview{}, empty, ErrDraftChanged
		}
		gh, _, err := g.clientFor(repo.InstallationID)
		if err != nil {
			return DraftReview{}, empty, err
		}
		remote, _, err := gh.Repositories.Get(ctx, owner, name)
		if err != nil || remote.GetID() != repo.ID || remote.GetDefaultBranch() != repo.DefaultBranch || !strings.EqualFold(remote.GetFullName(), repo.FullName) {
			return DraftReview{}, empty, ErrDraftChanged
		}
		head, _, err := gh.Git.GetRef(ctx, owner, name, "refs/heads/"+repo.DefaultBranch)
		if err != nil || !gitObject.MatchString(head.GetObject().GetSHA()) {
			return DraftReview{}, empty, ErrDraftChanged
		}
		base := head.GetObject().GetSHA()
		_, blob, err := fetchRawRepoFile(ctx, gh, owner, name, file.Path, base)
		if err != nil || file.ContentSHA != blob {
			return DraftReview{}, empty, ErrDraftChanged
		}
		review := DraftReview{Base: base, Blob: blob, Path: file.Path, Diff: verified.UnifiedDiff}
		raw, err := json.Marshal([]any{scope, repo.ID, repo.FullName, repo.DefaultBranch, repo.Config, repo.InstallationID, f.ID, f.RuleID, review, sha256.Sum256(verified.PatchedYAML)})
		if err != nil {
			return DraftReview{}, empty, err
		}
		review.Digest = fmt.Sprintf("%x", sha256.Sum256(raw))
		return review, file, nil
	}
	return DraftReview{}, empty, ErrDraftChanged
}

func (o *Orchestrator) DeliverApproved(ctx context.Context, repo domain.Repository, f domain.Finding, scope, digest string, authorized func() bool) (domain.OptimizationPR, error) {
	review, file, err := o.ReviewDraft(ctx, repo, f, scope)
	if err != nil || review.Digest != digest || !authorized() {
		return domain.OptimizationPR{}, ErrDraftChanged
	}
	return o.openDraft(ctx, repo, file, f, review.Base, authorized)
}
