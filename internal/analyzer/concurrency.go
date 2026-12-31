package analyzer

import (
	"context"
	"fmt"
	"regexp"
	"strings"

	"github.com/rhysd/actionlint"
	"github.com/trimci/trimci/internal/astutil"
	"github.com/trimci/trimci/internal/domain"
	"github.com/trimci/trimci/internal/pricing"
)

type concurrencyCancelRule struct{}

func (*concurrencyCancelRule) ID() domain.RuleID { return domain.RuleConcurrencyCancel }

// ConcurrencyReviewReason is shared by the detector and the final patch gate.
// Only plain PR checks are eligible. A condition on cancel-in-progress alone
// does not isolate non-PR pending runs that share a group.
func ConcurrencyReviewReason(pw *astutil.ParsedWorkflow) string {
	wf := pw.Workflow
	if !pw.HasEvent("pull_request") || len(wf.On) != 1 {
		return "This workflow has other triggers. Check how they share pending runs before configuring cancellation."
	}
	if wf.Concurrency != nil {
		return "Review the existing workflow concurrency policy before changing its group or cancellation behavior."
	}
	if workflowHasStatefulDeploy(pw) || isReleaseOrAuditWorkflow(pw.Path, pw) || sensitiveWork.Match(pw.Raw) {
		return "Deployment, publishing or cleanup work may need to finish even after another push."
	}
	if pw.HasAnchorsOrAliases || len(wf.Jobs) == 0 || len(pw.SyntaxErrors) > 0 {
		return "The workflow structure needs manual review."
	}
	for _, id := range sortedJobIDs(wf) {
		job := wf.Jobs[id]
		if job == nil || job.WorkflowCall != nil || job.Environment != nil || job.Services != nil || job.Container != nil || job.If != nil || job.Concurrency != nil || len(job.Steps) == 0 {
			return "Review job conditions, side effects and existing concurrency policies before interrupting this workflow."
		}
		for _, step := range job.Steps {
			if step == nil || step.If != nil || !simpleCIStep(step) {
				return "Check custom actions, scripts and cleanup steps for work that must finish before enabling cancellation."
			}
		}
	}
	return ""
}

var sensitiveWork = regexp.MustCompile(`(?i)\b(deploy\w*|publish\w*|release\w*|cleanup|teardown|migrat\w*|terraform|kubectl|always|cancelled|write|write-all|self-hosted)\b`)
var testCommand = regexp.MustCompile(`^(go (test|vet)|npm (ci|test|run (test|lint|typecheck))|pnpm (install|test|lint)|yarn (install|test|lint)|pytest|python -m pytest|cargo (test|check|clippy)|ruff check|npx (eslint|tsc))([ \t]+[a-zA-Z0-9_./=:@,-]+)*$`)

func simpleCIStep(s *actionlint.Step) bool {
	switch a := s.Exec.(type) {
	case *actionlint.ExecAction:
		if a.Uses == nil {
			return false
		}
		name, _, ok := strings.Cut(strings.ToLower(a.Uses.Value), "@")
		if !ok {
			return false
		}
		switch name {
		case "actions/checkout", "actions/setup-go", "actions/setup-node", "actions/setup-python", "actions/setup-java", "actions/cache", "pnpm/action-setup":
			return true
		}
	case *actionlint.ExecRun:
		if a.Run == nil || a.Shell != nil {
			return false
		}
		for _, line := range strings.Split(strings.TrimSpace(a.Run.Value), "\n") {
			if !testCommand.MatchString(strings.TrimSpace(line)) {
				return false
			}
		}
		return true
	}
	return false
}

func (*concurrencyCancelRule) Detect(ctx context.Context, in *AnalysisInput) ([]domain.Finding, error) {
	pw := in.Parsed
	if !pw.HasEvent("pull_request") {
		return nil, nil
	}

	replay := pricing.SimulateConcurrencyCancellation(ctx, in.Runs, in.JobsByRun)
	review := ConcurrencyReviewReason(pw)
	if review == "" {
		review = replay.ReviewReason
	}
	historyReview := historicalConcurrencyReviewReason(pw, replay.ObservedJobNames)
	if review == "" {
		review = historyReview
	}
	replay.HistoryChecked = replay.Overlaps > 0
	replay.ObservedJobNames = nil
	if replay.Overlaps == 0 && (len(in.Runs) > 0 || in.Workflow.RepoID > 0 || review != "") {
		return nil, nil
	}
	summary := "No run history. Check for overlapping PR runs before enabling cancellation."
	if replay.Overlaps > 0 {
		summary = fmt.Sprintf("%d older runs continued after a newer revision arrived on the same PR.", replay.Overlaps)
	}
	title := "Review cancellation of older PR runs"
	if review != "" {
		title = "Inspect overlapping PR runs"
		replay.ReviewReason = review
		replay.RoundedMinutes = nil
	}
	evidence := domain.Evidence{Summary: summary, Replay: &replay, ObservationDays: in.ObservationDays, SampledRunsCount: replay.EligibleRuns, SupersededRunsCount: replay.Overlaps}
	for _, pair := range replay.Pairs {
		evidence.EvidenceRunIDs = append(evidence.EvidenceRunIDs, pair.OlderID)
	}
	return []domain.Finding{{
		Confidence: domain.ConfidenceMedium, Title: title,
		Rationale: "A newer commit can make an older PR check unnecessary. Review what can safely stop. Cancellation takes time and may leave cleanup running.",
		Evidence:  evidence, Patch: domain.PatchSpec{RuleID: domain.RuleConcurrencyCancel},
	}}, nil
}

// Recorded job names are GitHub's display names, which may differ from job IDs.
// A unique literal match is required; matrix and expression names cannot be
// reliably mapped back to the current workflow. Step labels can expose hazards
// in older revisions even when the current workflow is simple.
func historicalConcurrencyReviewReason(pw *astutil.ParsedWorkflow, jobNames []string) string {
	names := map[string]int{}
	for id, job := range pw.Workflow.Jobs {
		if job == nil || job.Strategy != nil {
			continue
		}
		name := id
		if job.Name != nil {
			name = job.Name.Value
		}
		if strings.Contains(name, "${{") {
			continue
		}
		names[strings.TrimSpace(name)]++
	}
	for _, jobName := range jobNames {
		if strings.TrimSpace(jobName) == "" || names[strings.TrimSpace(jobName)] != 1 {
			return "A recorded job cannot be uniquely matched to the current workflow; review the historical run before cancellation."
		}
	}
	return ""
}
