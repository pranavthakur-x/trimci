package ghapp

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/trimci/trimci/internal/apperr"
	"github.com/trimci/trimci/internal/assist"
	"github.com/trimci/trimci/internal/astutil"
	"github.com/trimci/trimci/internal/domain"
	"github.com/trimci/trimci/internal/firewall"
	"github.com/trimci/trimci/internal/guard"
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
	if strings.HasPrefix(pr.BranchName, TrimCIBranchPrefix+"rollback-") {
		return nil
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
	var candidates []domain.OptimizationPR
	for _, pr := range prs {
		if measurementDue(pr, time.Now()) {
			candidates = append(candidates, pr)
		}
	}
	if len(candidates) == 0 {
		return nil
	}
	existing, err := o.store.ListRealizedSavings(ctx)
	if err != nil {
		return err
	}
	seen := make(map[string]bool, len(existing))
	for _, rs := range existing {
		seen[rs.PRID] = true
	}
	return o.measureWindow(ctx, repoID, candidates, seen, true)
}

func (o *Orchestrator) measureWindow(ctx context.Context, repoID int64, candidates []domain.OptimizationPR, seen map[string]bool, notify bool) error {
	var earliest time.Time
	for _, pr := range candidates {
		start := pr.MergedAt.AddDate(0, 0, -ledger.DefaultObservationWindowDays)
		if !seen[pr.ID] && (earliest.IsZero() || start.Before(earliest)) {
			earliest = start
		}
	}
	if earliest.IsZero() {
		return nil
	}
	runs, err := o.store.ListWorkflowRuns(ctx, repoID, earliest)
	if err != nil {
		return err
	}
	byRun := map[int64]domain.WorkflowRun{}
	for _, r := range runs {
		if !r.IsForkPR && r.Conclusion == "success" && r.RunAttempt >= byRun[r.ID].RunAttempt {
			byRun[r.ID] = r
		}
	}
	jobs, err := o.store.ListWorkflowJobs(ctx, repoID, earliest)
	if err != nil {
		return err
	}
	for _, pr := range candidates {
		if seen[pr.ID] {
			continue
		}
		var pre, post []domain.WorkflowJob
		windowEnd := pr.MergedAt.AddDate(0, 0, ledger.DefaultObservationWindowDays)
		start := pr.MergedAt.AddDate(0, 0, -ledger.DefaultObservationWindowDays)
		for _, job := range jobs {
			r, ok := byRun[job.RunID]
			if !ok || r.RunAttempt != job.RunAttempt || r.WorkflowPath != pr.WorkflowPath || r.StartedAt.Before(start) || !r.StartedAt.Before(windowEnd) {
				continue
			}
			if r.StartedAt.Before(*pr.MergedAt) {
				pre = append(pre, job)
			} else {
				post = append(post, job)
			}
		}
		rs, ok := ledger.ComputePostMergeRealizedSavings(ctx, pr, pre, post, ledger.DefaultObservationWindowDays)
		if !ok {
			continue
		}
		if err := o.store.RecordRealizedSavings(ctx, rs); err != nil {
			return err
		}
		if !notify {
			continue
		}
		if repo, rErr := o.store.GetRepository(ctx, repoID); rErr == nil {
			if parts := strings.SplitN(repo.FullName, "/", 2); len(parts) == 2 {
				if org, oErr := o.store.GetOrganizationByLogin(ctx, parts[0]); oErr == nil && strings.TrimSpace(org.SlackWebhookURL) != "" {
					all, _ := ledger.OrganizationSavings(ctx, o.store, org.Login)
					msg := ledger.RenderSlackMonthlyDigest(org.Login, org.Plan, 0, all, 0, 0)
					_ = ledger.SendSlackDigest(ctx, org.SlackWebhookURL, msg, nil)
				}
			}
		}
	}
	return nil
}

// SetReviewer enables or updates optional read-only model inspection dynamically. Repositories must also opt in.
func (o *Orchestrator) SetReviewer(client assist.Client) {
	o.reviewerMu.Lock()
	o.reviewer = client
	o.reviewerMu.Unlock()
}

func (o *Orchestrator) currentReviewer() assist.Client {
	o.reviewerMu.RLock()
	c := o.reviewer
	o.reviewerMu.RUnlock()
	return c
}

// HandleWorkflowCostCheck combines all workflow changes into a single advisory comment.
func (o *Orchestrator) HandleWorkflowCostCheck(ctx context.Context, repoID int64, prNumber int, baseRef, headRef string) error {
	_, err := o.HandleWorkflowCostCheckResult(ctx, repoID, prNumber, baseRef, headRef, nil)
	return err
}

// HandleWorkflowCostCheckResult calls beforeWork only for an eligible workflow change.
func (o *Orchestrator) HandleWorkflowCostCheckResult(ctx context.Context, repoID int64, prNumber int, baseRef, headRef string, beforeWork func() error) (bool, error) {
	if o.store == nil || o.gh == nil {
		return false, nil
	}
	repo, err := o.store.GetRepository(ctx, repoID)
	if err != nil {
		return false, err
	}
	if !repo.IsEnabled || repo.Config.Mode == domain.ModeReadOnly || !repo.Config.EnablePRCostGuardrail || headRef == "" {
		return false, nil
	}
	parts := strings.SplitN(repo.FullName, "/", 2)
	if len(parts) != 2 {
		return false, nil
	}
	files, err := o.gh.ListPullRequestFiles(ctx, repo.InstallationID, parts[0], parts[1], prNumber)
	if err != nil {
		return false, err
	}
	if baseRef == "" {
		baseRef = repo.DefaultBranch
	}
	var sections []string
	aiBudget := 3
	reserved := false
	for _, path := range files {
		if !strings.HasPrefix(path, ".github/workflows/") || (!strings.HasSuffix(path, ".yml") && !strings.HasSuffix(path, ".yaml")) || repo.Config.IsWorkflowIgnored(path) {
			continue
		}
		before, bErr := o.gh.FetchFileAtRef(ctx, repo.InstallationID, parts[0], parts[1], path, baseRef)
		if bErr != nil && !apperr.IsCode(bErr, apperr.CodeNotFound) {
			return false, bErr
		}
		after, aErr := o.gh.FetchFileAtRef(ctx, repo.InstallationID, parts[0], parts[1], path, headRef)
		if aErr != nil {
			if apperr.IsCode(aErr, apperr.CodeNotFound) {
				continue
			}
			return false, aErr
		}
		if len(after) == 0 {
			continue
		}
		if !reserved && beforeWork != nil {
			if e := beforeWork(); e != nil {
				return false, e
			}
			reserved = true
		}
		rep, gErr := firewall.EvaluateWorkflowPRDiff(ctx, repo, path, before, after, 0)
		if gErr != nil {
			continue
		}
		comment := rep.MarkdownComment
		if aiBudget > 0 && repo.Config.EnableAIReview && o.currentReviewer().Enabled() && len(guard.ScanHardcodedSecrets(after)) == 0 && len(guard.ScanHardcodedSecrets(before)) == 0 {
			aiBudget--
			review := o.reviewChange(ctx, path, before, after)
			if review != "" {
				comment += "\n" + review
			}
		}
		if strings.TrimSpace(comment) != "" {
			sections = append(sections, strings.TrimSpace(comment))
		}
	}
	if len(sections) == 0 {
		return false, nil
	}
	return true, o.gh.CreatePRComment(ctx, repo.InstallationID, parts[0], parts[1], prNumber, guard.ScrubSecretsAndPII(strings.Join(sections, "\n\n")))
}

func (o *Orchestrator) reviewChange(ctx context.Context, path string, before, after []byte) string {
	pw, err := firewall.ParseScenarioWorkflow(ctx, path, after)
	if err != nil {
		return ""
	}
	var original *astutil.ParsedWorkflow
	if len(before) > 0 {
		original, err = firewall.ParseScenarioWorkflow(ctx, path, before)
		if err != nil {
			return ""
		}
	}
	result, err := o.currentReviewer().ReviewWorkflow(ctx, pw, original, nil)
	if err != nil || len(result.Notes) == 0 {
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, "### TrimCI · AI review of `%s`\n", strings.NewReplacer("`", "", "\n", " ", "\r", " ").Replace(path))
	for _, n := range result.Notes {
		fmt.Fprintf(&b, "\n- `%s` (line %d) — **%s**. %s Check: %s\n", n.Job, n.Line, n.Title, n.Reason, n.Check)
	}
	return b.String()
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
