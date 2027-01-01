package ghapp

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/trimci/trimci/internal/domain"
	"github.com/trimci/trimci/internal/firewall"
	"github.com/trimci/trimci/internal/guard"
	"github.com/trimci/trimci/internal/obs"
	"github.com/trimci/trimci/internal/patcher"
	"github.com/trimci/trimci/internal/store"
)

// Rollback reconstructs only a verified one-file, single-parent intervention.
// A changed file or a moved base invalidates the review. Never reset a branch.
func (o *Orchestrator) Rollback(ctx context.Context, repo domain.Repository, number int, scope, approval string, authorized func() bool) (DraftReview, int, error) {
	review := DraftReview{}
	g, ok := o.gh.(*LiveGitHubGateway)
	if !ok || !g.AppConfigured() || !repo.IsEnabled || repo.InstallationID <= 0 || !repo.Config.Mode.IsValid() || repo.Config.Mode == domain.ModeReadOnly || repo.Config.MaxOpenPRs <= 0 {
		return review, 0, ErrDraftChanged
	}
	original, ok, err := o.store.GetOptimizationPRByNumber(ctx, repo.ID, number)
	if err != nil || !ok || original.State != domain.PRStateMerged || !workflowPath.MatchString(original.WorkflowPath) || !gitObject.MatchString(original.HeadSHA) || !strings.HasPrefix(original.BranchName, TrimCIBranchPrefix) || strings.HasPrefix(original.BranchName, TrimCIBranchPrefix+"rollback-") {
		return review, 0, ErrDraftChanged
	}
	records, err := o.store.ListRealizedSavings(ctx)
	if err != nil {
		return review, 0, err
	}
	regressed := false
	for _, r := range records {
		if r.RepoID == repo.ID && r.PRID == original.ID && r.PostMergeCostPerRun > r.BaselineCostPerRun {
			regressed = true
			break
		}
	}
	owner, name, ok := strings.Cut(repo.FullName, "/")
	if !regressed || !ok {
		return review, 0, ErrDraftChanged
	}
	gh, _, err := g.clientFor(repo.InstallationID)
	if err != nil {
		return review, 0, err
	}
	currentRepo, _, err := gh.Repositories.Get(ctx, owner, name)
	if err != nil || currentRepo.GetID() != repo.ID || currentRepo.GetDefaultBranch() != repo.DefaultBranch || !strings.EqualFold(currentRepo.GetFullName(), repo.FullName) {
		return review, 0, ErrDraftChanged
	}
	remote, _, err := gh.PullRequests.Get(ctx, owner, name, number)
	if err != nil || !remote.GetMerged() || remote.GetUser().GetType() != "Bot" || remote.GetUser().GetID() <= 0 || remote.GetHead().GetRepo().GetID() != repo.ID || remote.GetChangedFiles() != 1 || remote.GetCommits() != 1 || remote.GetBase().GetRepo().GetID() != repo.ID || remote.GetBase().GetRef() != repo.DefaultBranch || remote.GetHead().GetSHA() != original.HeadSHA || remote.GetHead().GetRef() != original.BranchName {
		return review, 0, ErrDraftChanged
	}
	commit, _, err := gh.Repositories.GetCommit(ctx, owner, name, original.HeadSHA, nil)
	if err != nil || commit.GetSHA() != original.HeadSHA || commit.GetAuthor().GetID() != remote.GetUser().GetID() || len(commit.Parents) != 1 || len(commit.Files) != 1 || commit.Files[0].GetFilename() != original.WorkflowPath || commit.Files[0].GetStatus() != "modified" || !commit.GetCommit().GetVerification().GetVerified() {
		return review, 0, ErrDraftChanged
	}
	parent := commit.Parents[0].GetSHA()
	if !gitObject.MatchString(parent) {
		return review, 0, ErrDraftChanged
	}
	current, _, err := gh.Git.GetRef(ctx, owner, name, "refs/heads/"+repo.DefaultBranch)
	if err != nil || !gitObject.MatchString(current.GetObject().GetSHA()) {
		return review, 0, ErrDraftChanged
	}
	review.Base = current.GetObject().GetSHA()
	review.Path = original.WorkflowPath
	before, source, err := fetchRawRepoFile(ctx, gh, owner, name, review.Path, parent)
	if err != nil {
		return review, 0, err
	}
	applied, blob, err := fetchRawRepoFile(ctx, gh, owner, name, review.Path, review.Base)
	if err != nil || blob != commit.Files[0].GetSHA() || !gitObject.MatchString(source) || bytes.Equal(before, applied) {
		return review, 0, ErrDraftChanged
	}
	marker := draftIdentity(review.Path, source, applied)
	if original.BranchName != TrimCIBranchPrefix+marker[:24] || !strings.Contains(remote.GetBody(), "<!-- trimci:intent:"+marker+" -->") {
		return review, 0, ErrDraftChanged
	}
	if _, err := firewall.ParseScenarioWorkflow(ctx, review.Path, before); err != nil || len(guard.ScanHardcodedSecrets(before)) != 0 {
		return review, 0, ErrDraftChanged
	}
	review.Blob = blob
	review.Diff, _ = patcher.BuildUnifiedDiff(review.Path, applied, before)
	if review.Diff == "" || guard.ScrubSecretsAndPII(review.Diff) != review.Diff {
		return DraftReview{}, 0, ErrDraftChanged
	}
	raw, err := json.Marshal([]any{scope, repo.ID, repo.InstallationID, repo.FullName, repo.Config, repo.DefaultBranch, original.ID, review, source})
	if err != nil || !authorized() {
		return DraftReview{}, 0, ErrDraftChanged
	}
	review.Digest = fmt.Sprintf("%x", sha256.Sum256(raw))
	if approval == "" {
		return review, 0, nil
	}
	if approval != review.Digest {
		return DraftReview{}, 0, ErrDraftChanged
	}
	branch := TrimCIBranchPrefix + "rollback-" + marker[:24]
	reserved, err := o.store.ReserveDraft(ctx, store.DraftIntent{RepoID: repo.ID, Branch: branch, SourceBlob: blob, PatchDigest: fmt.Sprintf("%x", sha256.Sum256(before)), Path: review.Path, Limit: repo.Config.MaxOpenPRs, RollbackOf: original.ID})
	if err != nil || !reserved || !authorized() {
		return DraftReview{}, 0, ErrDraftChanged
	}
	title := fmt.Sprintf("ci(trimci): review reversal of #%d", number)
	receipt := domain.OptimizationPR{ID: obs.NewID(obs.PrefixPR), RepoID: repo.ID, FindingID: original.FindingID, RuleID: original.RuleID, WorkflowPath: original.WorkflowPath, BranchName: branch, State: domain.PRStateDraft, BenchmarkStatus: domain.BenchPending}
	created, err := o.sendDraft(ctx, repo, receipt, blob, review.Base, before, title, "Review this inverse change against the observed cost increase. Verify all required checks before merging.\n<!-- trimci:rollback:"+approval+" -->", true, authorized)
	if err != nil {
		return DraftReview{}, 0, err
	}
	return review, created.GitHubPRNumber, nil
}
