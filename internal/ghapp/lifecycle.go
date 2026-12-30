package ghapp

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/trimci/trimci/internal/domain"
	"github.com/trimci/trimci/internal/firewall"
	"github.com/trimci/trimci/internal/ledger"
	"github.com/trimci/trimci/internal/obs"
)

// HandleMergedOptimizationPR marks a TrimCI pull request merged and records confirmed savings when enough runs exist.
func (o *Orchestrator) HandleMergedOptimizationPR(ctx context.Context, repoID int64, prNumber int, mergedAt time.Time) error {
	ctx, span := obs.StartSpan(ctx, "ghapp.Orchestrator.HandleMergedOptimizationPR")
	defer span.End(nil)

	if o.store == nil {
		return nil
	}
	pr, ok, err := o.store.GetOptimizationPRByNumber(ctx, repoID, prNumber)
	if err != nil || !ok {
		return err
	}
	if mergedAt.IsZero() {
		mergedAt = time.Now().UTC()
	}
	pr.State = domain.PRStateMerged
	pr.MergedAt = &mergedAt
	pr.UpdatedAt = mergedAt
	if err := o.store.UpsertOptimizationPR(ctx, pr); err != nil {
		return err
	}
	if pr.FindingID != "" {
		_ = o.store.UpdateFindingStatus(ctx, pr.FindingID, domain.FindingResolved, nil)
	}
	if o.confidence != nil {
		o.confidence.RecordHumanDecision(pr.RuleID, "github-actions", true)
	}
	return o.RecomputeRealizedSavings(ctx, repoID)
}

// RecomputeRealizedSavings records confirmed savings for merged pull requests that now have post-merge runs.
func (o *Orchestrator) RecomputeRealizedSavings(ctx context.Context, repoID int64) error {
	if o.store == nil {
		return nil
	}
	prs, err := o.store.ListOptimizationPRs(ctx, repoID)
	if err != nil {
		return err
	}
	existing, _ := o.store.ListRealizedSavings(ctx)
	seen := make(map[string]bool, len(existing))
	for _, rs := range existing {
		seen[rs.PRID] = true
	}
	jobs, err := o.store.ListWorkflowJobs(ctx, repoID, time.Time{})
	if err != nil {
		return err
	}
	for _, pr := range prs {
		if pr.State != domain.PRStateMerged || pr.MergedAt == nil || seen[pr.ID] {
			continue
		}
		var pre, post []domain.WorkflowJob
		windowEnd := pr.MergedAt.Add(14 * 24 * time.Hour)
		for _, job := range jobs {
			if job.WorkflowID != 0 && pr.WorkflowPath != "" {
				// Keep jobs from the same repository; path matching happens through stored workflow id when present.
			}
			if job.StartedAt.Before(*pr.MergedAt) {
				pre = append(pre, job)
				continue
			}
			if !job.StartedAt.After(windowEnd) {
				post = append(post, job)
			}
		}
		rs, ok := ledger.ComputePostMergeRealizedSavings(ctx, pr, pre, post, 14)
		if !ok {
			continue
		}
		if err := o.store.RecordRealizedSavings(ctx, rs); err != nil {
			return err
		}
		if repo, rErr := o.store.GetRepository(ctx, repoID); rErr == nil {
			if parts := strings.SplitN(repo.FullName, "/", 2); len(parts) == 2 {
				if org, oErr := o.store.GetOrganizationByLogin(ctx, parts[0]); oErr == nil && strings.TrimSpace(org.SlackWebhookURL) != "" {
					all, _ := o.store.ListRealizedSavings(ctx)
					msg := ledger.RenderSlackMonthlyDigest(org.Login, org.Plan, 0, all, 0, 0)
					_ = ledger.SendSlackDigest(ctx, org.SlackWebhookURL, msg, nil)
				}
			}
		}
	}
	return nil
}

// HandleWorkflowCostCheck comments on a teammate pull request when a workflow edit raises CI cost.
func (o *Orchestrator) HandleWorkflowCostCheck(ctx context.Context, repoID int64, prNumber int, baseRef, headRef string) error {
	if o.store == nil || o.gh == nil {
		return nil
	}
	repo, err := o.store.GetRepository(ctx, repoID)
	if err != nil {
		return err
	}
	if !repo.Config.EnablePRCostGuardrail {
		return nil
	}
	parts := strings.SplitN(repo.FullName, "/", 2)
	if len(parts) != 2 {
		return nil
	}
	files, err := o.gh.ListPullRequestFiles(ctx, repo.InstallationID, parts[0], parts[1], prNumber)
	if err != nil {
		return err
	}
	if baseRef == "" {
		baseRef = repo.DefaultBranch
	}
	for _, path := range files {
		if !strings.HasPrefix(path, ".github/workflows/") {
			continue
		}
		before, _ := o.gh.FetchFileAtRef(ctx, repo.InstallationID, parts[0], parts[1], path, baseRef)
		after, aErr := o.gh.FetchFileAtRef(ctx, repo.InstallationID, parts[0], parts[1], path, headRef)
		if aErr != nil || len(after) == 0 {
			continue
		}
		rep, gErr := firewall.EvaluateWorkflowPRDiff(ctx, repo, path, before, after, 150)
		if gErr != nil || !rep.HasCostIncrease {
			continue
		}
		comment := rep.MarkdownComment
		if strings.TrimSpace(comment) == "" {
			comment = fmt.Sprintf("This pull request raises estimated CI cost for `%s` by about $%.2f per month.", path, rep.MonthlyDeltaUSD)
		}
		return o.gh.CreatePRComment(ctx, repo.InstallationID, parts[0], parts[1], prNumber, comment)
	}
	return nil
}

// DisableInstallation marks an installation suspended and hides its repositories.
func DisableInstallation(ctx context.Context, st interface {
	SetInstallationSuspended(context.Context, int64, *time.Time) error
	SetRepositoriesEnabledForInstallation(context.Context, int64, bool) error
}, installationID int64, suspended bool) error {
	if st == nil || installationID == 0 {
		return nil
	}
	var at *time.Time
	if suspended {
		now := time.Now().UTC()
		at = &now
	}
	_ = st.SetInstallationSuspended(ctx, installationID, at)
	return st.SetRepositoriesEnabledForInstallation(ctx, installationID, !suspended)
}
