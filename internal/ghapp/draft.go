package ghapp

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"

	"github.com/trimci/trimci/internal/apperr"
	"github.com/trimci/trimci/internal/benchmark"
	"github.com/trimci/trimci/internal/domain"
	"github.com/trimci/trimci/internal/obs"
	"github.com/trimci/trimci/internal/store"
)

func (o *Orchestrator) openDraftPRForFinding(ctx context.Context, repo domain.Repository, wf domain.WorkflowFile, f domain.Finding) (domain.OptimizationPR, error) {
	return o.openDraft(ctx, repo, wf, f, "", nil)
}

func (o *Orchestrator) openDraft(ctx context.Context, repo domain.Repository, wf domain.WorkflowFile, f domain.Finding, expectedBase string, authorized func() bool) (domain.OptimizationPR, error) {
	parts := strings.SplitN(repo.FullName, "/", 2)
	if len(parts) != 2 {
		return domain.OptimizationPR{}, apperr.New(apperr.CodeInvalidInput, "ghapp.openDraftPRForFinding", "invalid repo name")
	}
	if o.store == nil || repo.InstallationID <= 0 || !repo.Config.Mode.IsValid() || repo.Config.Mode == domain.ModeReadOnly || (expectedBase == "" && repo.Config.Mode != domain.ModeAutoPR) || wf.Path != f.WorkflowPath || f.RepoID != repo.ID || f.Evidence.SampledRunsCount == 0 {
		return domain.OptimizationPR{}, errors.New("draft lacks scoped evidence")
	}
	verified, err := o.patcher.PatchAndVerify(ctx, repo, wf, f)
	if err != nil {
		return domain.OptimizationPR{}, err
	}
	patched := verified.PatchedYAML
	if len(patched) == 0 || len(f.PatchedYAML) > 0 && !bytes.Equal(patched, f.PatchedYAML) {
		return domain.OptimizationPR{}, errors.New("verified patch differs from reviewed patch")
	}
	digest := fmt.Sprintf("%x", sha256.Sum256(patched))
	identity := draftIdentity(wf.Path, wf.ContentSHA, patched)
	branchName := TrimCIBranchPrefix + identity[:24]
	intent := store.DraftIntent{RepoID: repo.ID, Branch: branchName, SourceBlob: wf.ContentSHA, PatchDigest: digest, Path: wf.Path, Limit: repo.Config.MaxOpenPRs}
	reserved, err := o.store.ReserveDraft(ctx, intent)
	if err != nil {
		return domain.OptimizationPR{}, err
	}
	if !reserved {
		return domain.OptimizationPR{}, errors.New("draft blocked by cap, prior intent or regression")
	}
	prRecord := domain.OptimizationPR{
		ID:              obs.NewID(obs.PrefixPR),
		FindingID:       f.ID,
		RepoID:          repo.ID,
		WorkflowPath:    f.WorkflowPath,
		RuleID:          f.RuleID,
		BranchName:      branchName,
		State:           domain.PRStateDraft,
		BenchmarkStatus: domain.BenchBenchmarking,
	}

	badge := o.confidence.RenderConfidenceBadge(f.RuleID, "github-actions")
	prBody := benchmark.RenderPRBody(repo.FullName, f, prRecord, nil, badge)
	prTitle := fmt.Sprintf("ci(trimci): %s (Est. -$%.0f/mo)", strings.ToLower(f.Title), f.EstMonthlySavingsUSD)

	return o.sendDraft(ctx, repo, prRecord, wf.ContentSHA, expectedBase, patched, prTitle, prBody+"\n<!-- trimci:intent:"+identity+" -->", false, authorized)
}

func draftIdentity(path, source string, patched []byte) string {
	digest := fmt.Sprintf("%x", sha256.Sum256(patched))
	return fmt.Sprintf("%x", sha256.Sum256([]byte(path+"\x00"+source+"\x00"+digest)))
}
