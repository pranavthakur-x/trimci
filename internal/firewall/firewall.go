package firewall

import (
	"context"
	"fmt"
	"log/slog"
	"math"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/trimci/trimci/internal/astutil"
	"github.com/trimci/trimci/internal/domain"
	"github.com/trimci/trimci/internal/obs"
	"github.com/trimci/trimci/internal/pricing"
)

// ============================================================================
// Lock 1: Shift-Left PR Cost Guardrail (Blocks New CI Waste on Teammate PRs!)
// ============================================================================

// GuardrailReport summarizes the monthly dollar delta when a developer modifies `.github/workflows/*.yml`.
type GuardrailReport struct {
	WorkflowPath     string   `json:"workflow_path"`
	HasCostIncrease  bool     `json:"has_cost_increase"`
	MonthlyDeltaUSD  float64  `json:"monthly_delta_usd"`
	Regressions      []string `json:"regressions"`
	MarkdownComment  string   `json:"markdown_comment"`
}

// EvaluateWorkflowPRDiff compares a workflow before and after a developer's PR edit,
// catching runner tier inflation, removed concurrency blocks, removed path filters, and removed caches.
func EvaluateWorkflowPRDiff(
	ctx context.Context,
	repo domain.Repository,
	workflowPath string,
	beforeYAML, afterYAML []byte,
	monthlyRuns float64,
) (rep GuardrailReport, err error) {
	ctx, span := obs.StartSpan(ctx, "firewall.EvaluateWorkflowPRDiff", slog.String("workflow", workflowPath))
	defer span.End(&err)

	if monthlyRuns <= 0 {
		monthlyRuns = 150.0
	}
	afterParsed, aErr := astutil.ParseWorkflow(ctx, workflowPath, afterYAML)
	if aErr != nil {
		return GuardrailReport{}, aErr
	}

	var beforeParsed *astutil.ParsedWorkflow
	if len(strings.TrimSpace(string(beforeYAML))) > 0 {
		beforeParsed, _ = astutil.ParseWorkflow(ctx, workflowPath, beforeYAML)
	}

	beforePerRunUSD := estimatePerRunExpectedCost(ctx, repo, beforeParsed)
	afterPerRunUSD := estimatePerRunExpectedCost(ctx, repo, afterParsed)

	var regressions []string
	var extraPenaltyMonthlyUSD float64

	if beforeParsed != nil && beforeParsed.Workflow != nil && afterParsed.Workflow != nil {
		// Check 1: Removed `concurrency` cancellation
		if beforeParsed.Workflow.Concurrency != nil && afterParsed.Workflow.Concurrency == nil {
			regressions = append(regressions, "Removed `concurrency` auto-cancellation block (allows superseded PR commits to burn duplicate minutes)")
			extraPenaltyMonthlyUSD += afterPerRunUSD * monthlyRuns * 0.22
		}
		// Check 2: Removed `paths-ignore` or `paths` filter on pull_request
		bPR := beforeParsed.FindWebhookEvent("pull_request")
		aPR := afterParsed.FindWebhookEvent("pull_request")
		if bPR != nil && aPR != nil {
			hadFilter := (bPR.Paths != nil && !bPR.Paths.IsEmpty()) || (bPR.PathsIgnore != nil && !bPR.PathsIgnore.IsEmpty())
			hasFilter := (aPR.Paths != nil && !aPR.Paths.IsEmpty()) || (aPR.PathsIgnore != nil && !aPR.PathsIgnore.IsEmpty())
			if hadFilter && !hasFilter {
				regressions = append(regressions, "Removed `paths` / `paths-ignore` filter on `pull_request` (docs-only commits will trigger full CI)")
				extraPenaltyMonthlyUSD += afterPerRunUSD * monthlyRuns * 0.12
			}
		}
	}

	// Check 3: Runner tier / OS cost escalation (e.g. ubuntu-latest -> macos-latest or 16-core runner)
	if afterPerRunUSD > beforePerRunUSD+0.005 {
		regressions = append(regressions, fmt.Sprintf("Runner compute rate per run increased from `$%.3f` to `$%.3f`", beforePerRunUSD, afterPerRunUSD))
	}

	deltaMonthly := math.Round(((afterPerRunUSD-beforePerRunUSD)*monthlyRuns+extraPenaltyMonthlyUSD)*100) / 100
	rep = GuardrailReport{
		WorkflowPath:    workflowPath,
		HasCostIncrease: deltaMonthly >= 10.0 || len(regressions) > 0,
		MonthlyDeltaUSD: deltaMonthly,
		Regressions:     regressions,
	}

	if rep.HasCostIncrease {
		var md strings.Builder
		fmt.Fprintf(&md, "### 💸 TrimCI Cost Guardrail: `+$%.2f/mo` projected CI impact in `%s`\n\n", math.Max(deltaMonthly, 0), workflowPath)
		for _, r := range regressions {
			md.WriteString("- ⚠️ " + r + "\n")
		}
		fmt.Fprintf(&md, "\n*Calculated against %.0f monthly runs on `%s`.*\n", monthlyRuns, repo.FullName)
		rep.MarkdownComment = md.String()
	}

	return rep, nil
}

func estimatePerRunExpectedCost(ctx context.Context, repo domain.Repository, pw *astutil.ParsedWorkflow) float64 {
	if pw == nil || pw.Workflow == nil {
		return 0
	}
	var sum float64
	for _, job := range pw.Workflow.Jobs {
		if job == nil {
			continue
		}
		var labels []string
		if job.RunsOn != nil {
			for _, l := range job.RunsOn.Labels {
				if l != nil {
					labels = append(labels, l.Value)
				}
			}
		}
		spec := pricing.ResolveRunnerSpec(ctx, labels, true, repo.Config.CustomRunnerRatesPerMin)
		matrixMult := 1
		if job.Strategy != nil && job.Strategy.Matrix != nil {
			for _, row := range job.Strategy.Matrix.Rows {
				if row != nil && len(row.Values) > 1 {
					matrixMult *= len(row.Values)
				}
			}
		}
		// Assume conservative 4 billed minutes per job leg when comparing static PR workflow edits.
		sum += 4.0 * spec.RatePerMinUSD * float64(matrixMult)
	}
	return sum
}

// ============================================================================
// Lock 2: Active 10 GB Merged-Branch Cache Garbage Collector
// ============================================================================

const (
	CacheGCTriggerBytes = int64(7500 * 1024 * 1024) // Trigger GC above 7.5 GiB
	CacheGCTargetBytes  = int64(5500 * 1024 * 1024) // Evict closed-branch caches down to 5.5 GiB
)

// SelectEvictableCaches determines which stale closed/merged PR branch cache IDs can be safely deleted
// via `DELETE /repos/{owner}/{repo}/actions/caches/{id}` without ever touching the default branch,
// currently open PRs, or caches accessed within the last 2 hours (in-flight job guard).
func SelectEvictableCaches(
	ctx context.Context,
	snap domain.CacheSnapshot,
	defaultBranch string,
	openPRRefs map[string]bool,
	now time.Time,
) []int64 {
	_, span := obs.StartSpan(ctx, "firewall.SelectEvictableCaches",
		slog.Int64("active_bytes", snap.ActiveSizeBytes),
		slog.Int("entries", len(snap.Entries)),
	)
	defer span.End(nil)

	if snap.ActiveSizeBytes < CacheGCTriggerBytes || len(snap.Entries) == 0 {
		return nil
	}
	if defaultBranch == "" {
		defaultBranch = "main"
	}
	protectedRef1 := "refs/heads/" + defaultBranch
	inFlightCutoff := now.Add(-2 * time.Hour)

	var candidates []domain.CacheEntryMeta
	for _, entry := range snap.Entries {
		ref := strings.TrimSpace(entry.Ref)
		if ref == "" || strings.EqualFold(ref, protectedRef1) || strings.EqualFold(ref, defaultBranch) {
			continue // NEVER delete default branch shared base caches!
		}
		if openPRRefs[ref] {
			continue // NEVER delete caches belonging to currently open PRs!
		}
		if !entry.LastAccessedAt.IsZero() && entry.LastAccessedAt.After(inFlightCutoff) {
			continue // NEVER delete caches touched by an in-flight run within the last 2 hours!
		}
		candidates = append(candidates, entry)
	}

	// Evict least-recently-accessed closed-branch caches first.
	sort.Slice(candidates, func(i, j int) bool {
		return candidates[i].LastAccessedAt.Before(candidates[j].LastAccessedAt)
	})

	remainingBytes := snap.ActiveSizeBytes
	var evictIDs []int64
	for _, c := range candidates {
		if remainingBytes <= CacheGCTargetBytes {
			break
		}
		evictIDs = append(evictIDs, c.ID)
		if c.SizeInBytes > 0 {
			remainingBytes -= c.SizeInBytes
		}
	}

	span.AddAttr(slog.Int("evict_count", len(evictIDs)))
	return evictIDs
}

// ============================================================================
// Lock 3: Zombie Scheduled Cron & Flaky Retry (`run_attempt > 1`) Watchdog
// ============================================================================

// WatchdogSummary quantifies ongoing silent waste from zombie failing crons and manual flaky reruns.
type WatchdogSummary struct {
	ZombieWorkflowIDs       []int64
	ConsecutiveScheduleFail map[int64]int
	FlakyRerunAttempts      int
	FlakyRerunMonthlyUSD    float64
	TopFlakyJobs            []string
}

// AuditCronAndFlakyWaste scans recent runs & jobs to catch failing unattended `schedule` crons and flaky retry burn.
func AuditCronAndFlakyWaste(ctx context.Context, runs []domain.WorkflowRun, jobs []domain.WorkflowJob, observationDays int) WatchdogSummary {
	_, span := obs.StartSpan(ctx, "firewall.AuditCronAndFlakyWaste", slog.Int("runs", len(runs)))
	defer span.End(nil)

	if observationDays <= 0 {
		observationDays = 14
	}

	schedByWf := make(map[int64][]domain.WorkflowRun)
	for _, r := range runs {
		if r.Event == "schedule" {
			schedByWf[r.WorkflowID] = append(schedByWf[r.WorkflowID], r)
		}
	}

	out := WatchdogSummary{
		ConsecutiveScheduleFail: make(map[int64]int),
	}
	for wfID, list := range schedByWf {
		sort.Slice(list, func(i, j int) bool {
			return list[i].CreatedAt.After(list[j].CreatedAt) // newest first
		})
		streak := 0
		for _, r := range list {
			if r.Conclusion == "failure" || r.Conclusion == "timed_out" {
				streak++
			} else if r.Conclusion == "success" {
				break
			}
		}
		if streak >= 10 {
			out.ZombieWorkflowIDs = append(out.ZombieWorkflowIDs, wfID)
			out.ConsecutiveScheduleFail[wfID] = streak
		}
	}
	sort.Slice(out.ZombieWorkflowIDs, func(i, j int) bool { return out.ZombieWorkflowIDs[i] < out.ZombieWorkflowIDs[j] })

	flakyCostByJob := make(map[string]float64)
	var rerunUSD float64
	for _, j := range jobs {
		if j.RunAttempt > 1 {
			out.FlakyRerunAttempts++
			rerunUSD += j.EstimatedCostUSD
			flakyCostByJob[j.Name] += j.EstimatedCostUSD
		}
	}

	scale := 30.0 / float64(observationDays)
	out.FlakyRerunMonthlyUSD = math.Round(rerunUSD*scale*100) / 100

	type kv struct {
		name string
		usd  float64
	}
	var ranked []kv
	for k, v := range flakyCostByJob {
		ranked = append(ranked, kv{k, v})
	}
	sort.Slice(ranked, func(i, j int) bool { return ranked[i].usd > ranked[j].usd })
	for i := 0; i < len(ranked) && i < 3; i++ {
		out.TopFlakyJobs = append(out.TopFlakyJobs, ranked[i].name)
	}
	return out
}

// ============================================================================
// Lock 4: Zero-Login GitHub Issue "Savings Control Center" & Checkbox Parser
// ============================================================================

var checkboxMarkerRE = regexp.MustCompile(`^\s*-\s*\[([ xX])\]\s+.*?<!--\s*trimci:([a-zA-Z0-9_-]+):([a-zA-Z0-9_.:-]+)\s*-->`)

// CheckboxMutation represents a user toggling an interactive Markdown checkbox inside a GitHub Issue or PR.
type CheckboxMutation struct {
	Namespace string // "finding" | "setting" | "pr-action"
	Target    string // finding ID, setting key, or PR action
	Checked   bool
}

// RenderControlCenterIssue renders the pinned Zero-Login GitHub Issue Control Center for a repository.
func RenderControlCenterIssue(repo domain.Repository, findings []domain.Finding, totalRuns int, realizedMonthlyUSD float64) string {
	var totalPendingUSD float64
	var totalPendingMins int
	for _, f := range findings {
		if f.Status == domain.FindingOpen {
			totalPendingUSD += f.EstMonthlySavingsUSD
			totalPendingMins += f.EstMonthlyMinsSaved
		}
	}

	var b strings.Builder
	b.WriteString("# ⚡ TrimCI Savings Control Center\n")
	fmt.Fprintf(&b, "> Scanned `%s` (%d workflow runs) · **Available Savings: $%.2f/mo (%d billed mins/mo)**",
		repo.FullName, totalRuns, totalPendingUSD, totalPendingMins)
	if realizedMonthlyUSD > 0 {
		fmt.Fprintf(&b, " · **Verified Realized Savings: $%.2f/mo**", realizedMonthlyUSD)
	}
	b.WriteString("\n\n")

	if len(findings) == 0 {
		b.WriteString("### ✅ CI Efficiency Top 10% — Zero Waste Detected\n")
		b.WriteString("Your workflows already follow caching, concurrency, and runner sizing best practices.\n\n")
	} else {
		b.WriteString("### 🎯 Ready Optimizations *(Tick any box to open an atomic, live-benchmarked PR)*\n")
		for _, f := range findings {
			box := " "
			if f.Status == domain.FindingPRCreated || f.Status == domain.FindingResolved {
				box = "x"
			}
			fmt.Fprintf(&b, "- [%s] **`%s`** — %s · **Save ~$%.2f/mo** <!-- trimci:finding:%s -->\n",
				box, f.WorkflowPath, f.Title, f.EstMonthlySavingsUSD, f.ID)
		}
		b.WriteString("\n")
	}

	b.WriteString("### 🤖 Autopilot Settings *(Tick or untick to update — zero config file required)*\n")
	fmt.Fprintf(&b, "- [%s] Automatically open **max %d PR per week** (highest-savings first) <!-- trimci:setting:auto_pr -->\n",
		boolMark(repo.Config.Mode != domain.ModeReadOnly), max(1, repo.Config.MaxOpenPRs))
	fmt.Fprintf(&b, "- [%s] Verify PRs silently as **Draft PRs** before requesting review <!-- trimci:setting:draft_first -->\n",
		boolMark(repo.Config.OpenAsDraftFirst))
	fmt.Fprintf(&b, "- [%s] Enable **PR Cost Guardrail** comments on `.github/workflows/*` edits <!-- trimci:setting:cost_guardrail -->\n",
		boolMark(repo.Config.EnablePRCostGuardrail))
	fmt.Fprintf(&b, "- [%s] Enable **10 GB Cache Cliff Auto-Cleaner** for merged branches <!-- trimci:setting:cache_cleaner -->\n",
		boolMark(repo.Config.EnableCacheAutoCleaner))

	return b.String()
}

// ParseCheckboxDiff compares the previous and edited Markdown body of a GitHub Issue or PR,
// returning ONLY checkboxes whose state changed, while ignoring fenced code blocks (defeating Markdown injection!).
func ParseCheckboxDiff(beforeMarkdown, afterMarkdown string) []CheckboxMutation {
	beforeMap := extractCheckboxesOutsideFences(beforeMarkdown)
	afterList, afterOrder := extractOrderedCheckboxesOutsideFences(afterMarkdown)

	var diffs []CheckboxMutation
	for _, key := range afterOrder {
		cur := afterList[key]
		if prev, existed := beforeMap[key]; existed {
			if prev.Checked != cur.Checked {
				diffs = append(diffs, cur)
			}
		} else if cur.Checked {
			diffs = append(diffs, cur)
		}
	}
	return diffs
}

func extractCheckboxesOutsideFences(md string) map[string]CheckboxMutation {
	m, _ := extractOrderedCheckboxesOutsideFences(md)
	return m
}

func extractOrderedCheckboxesOutsideFences(md string) (map[string]CheckboxMutation, []string) {
	out := make(map[string]CheckboxMutation)
	var order []string
	inFence := false

	for _, rawLine := range strings.Split(strings.ReplaceAll(md, "\r\n", "\n"), "\n") {
		trimmed := strings.TrimSpace(rawLine)
		if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
			inFence = !inFence
			continue
		}
		if inFence {
			continue
		}
		m := checkboxMarkerRE.FindStringSubmatch(rawLine)
		if len(m) != 4 {
			continue
		}
		checked := m[1] == "x" || m[1] == "X"
		ns, target := m[2], m[3]
		key := ns + ":" + target
		if _, seen := out[key]; !seen {
			order = append(order, key)
		}
		out[key] = CheckboxMutation{
			Namespace: ns,
			Target:    target,
			Checked:   checked,
		}
	}
	return out, order
}

func boolMark(v bool) string {
	if v {
		return "x"
	}
	return " "
}
