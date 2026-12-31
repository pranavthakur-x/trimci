package ledger

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/trimci/trimci/internal/apperr"
	"github.com/trimci/trimci/internal/domain"
	"github.com/trimci/trimci/internal/guard"
	"github.com/trimci/trimci/internal/obs"
)

// DefaultObservationWindowDays is the standard post-merge CFO verification window.
const DefaultObservationWindowDays = 14

// ComputePostMergeRealizedSavings compares pre-merge baseline run costs against 14-day post-merge run costs
// to produce audit-grade realized monthly savings (Anti-Churn Lock #3).
//
// Edge cases handled:
//   - Unmerged PRs or nil MergedAt timestamps return ok=false.
//   - Holiday/quiet weeks with 0 completed post-merge or pre-merge runs return ok=false (zero NaN/Inf).
//   - Fork PR runs and sub-5s aborted/infrastructure-cancelled runs are excluded from run-cost medians.
//   - Uses P50 median per-run cost so a single hung pre-merge outlier never inflates realized ROI claims.
//   - Negative post-merge variance (e.g., team added new E2E suites) clamps RealizedMonthlyUSD to 0.00.
func ComputePostMergeRealizedSavings(
	ctx context.Context,
	pr domain.OptimizationPR,
	preMergeJobs []domain.WorkflowJob,
	postMergeJobs []domain.WorkflowJob,
	windowDays int,
) (domain.RealizedSavings, bool) {
	_, span := obs.StartSpan(ctx, "ledger.ComputePostMergeRealizedSavings",
		slog.String("pr_id", pr.ID),
		slog.Int64("repo_id", pr.RepoID),
	)
	defer span.End(nil)

	if pr.State != domain.PRStateMerged || pr.MergedAt == nil {
		return domain.RealizedSavings{}, false
	}
	if windowDays <= 0 {
		windowDays = DefaultObservationWindowDays
	}

	preRunCosts := aggregateValidRunCosts(preMergeJobs)
	postRunCosts := aggregateValidRunCosts(postMergeJobs)
	if len(preRunCosts) == 0 || len(postRunCosts) == 0 {
		return domain.RealizedSavings{}, false
	}

	baselinePerRun := medianFloat64(preRunCosts)
	postMergePerRun := medianFloat64(postRunCosts)

	deltaPerRun := baselinePerRun - postMergePerRun
	var realizedMonthly float64
	if deltaPerRun > 0 {
		monthlyRunCadence := (float64(len(postRunCosts)) / float64(windowDays)) * 30.0
		realizedMonthly = roundCents(deltaPerRun * monthlyRunCadence)
	}

	winStart := pr.MergedAt.UTC()
	winEnd := winStart.Add(time.Duration(windowDays) * 24 * time.Hour)

	return domain.RealizedSavings{
		// A stable primary key prevents two workers recording the same observation.
		ID:                  "sav_" + pr.ID,
		PRID:                pr.ID,
		RepoID:              pr.RepoID,
		BaselineCostPerRun:  roundMillicents(baselinePerRun),
		PostMergeCostPerRun: roundMillicents(postMergePerRun),
		PostMergeRunsCount:  len(postRunCosts),
		RealizedMonthlyUSD:  realizedMonthly,
		WindowStart:         winStart,
		WindowEnd:           winEnd,
		ComputedAt:          time.Now().UTC(),
	}, true
}

func aggregateValidRunCosts(jobs []domain.WorkflowJob) []float64 {
	byRun := make(map[int64]float64)
	validRuns := make(map[int64]bool)
	incompleteRuns := make(map[int64]bool)
	for _, j := range jobs {
		if j.RunID == 0 || j.IsForkPR {
			continue
		}
		// Exclude cancelled or sub-5s aborted jobs that never executed real workload steps.
		if strings.EqualFold(j.Conclusion, "cancelled") || strings.EqualFold(j.Conclusion, "skipped") {
			continue
		}
		if j.DurationSeconds < 5 && !strings.EqualFold(j.Conclusion, "success") {
			continue
		}
		if !j.RateKnown && !(j.RatePerMinUSD == 0 && j.EstimatedCostUSD > 0) {
			incompleteRuns[j.RunID] = true
			continue
		}
		if math.IsNaN(j.EstimatedCostUSD) || math.IsInf(j.EstimatedCostUSD, 0) || j.EstimatedCostUSD < 0 {
			continue
		}
		byRun[j.RunID] += j.EstimatedCostUSD
		validRuns[j.RunID] = true
	}

	costs := make([]float64, 0, len(validRuns))
	for runID := range validRuns {
		if !incompleteRuns[runID] {
			costs = append(costs, byRun[runID])
		}
	}
	return costs
}

func medianFloat64(vals []float64) float64 {
	if len(vals) == 0 {
		return 0
	}
	cp := append([]float64(nil), vals...)
	sort.Float64s(cp)
	mid := len(cp) / 2
	if len(cp)%2 == 1 {
		return cp[mid]
	}
	return (cp[mid-1] + cp[mid]) / 2.0
}

func roundCents(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	return math.Round(v*100) / 100
}

func roundMillicents(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	return math.Round(v*10000) / 10000
}

// RenderSlackMonthlyDigest renders the executive monthly FinOps ROI digest (Anti-Churn Lock #3).
func RenderSlackMonthlyDigest(
	orgLogin string,
	plan domain.PlanTier,
	subscriptionMonthlyUSD float64,
	realized []domain.RealizedSavings,
	blockedRegressions int,
	evictedCacheGB float64,
) string {
	cleanOrg := strings.TrimSpace(guard.ScrubSecretsAndPII(orgLogin))
	if cleanOrg == "" {
		cleanOrg = "your-org"
	}

	var totalSaved float64
	var totalPostRuns int
	for _, rs := range realized {
		if rs.RealizedMonthlyUSD > 0 {
			totalSaved += rs.RealizedMonthlyUSD
		}
		totalPostRuns += rs.PostMergeRunsCount
	}
	totalSaved = roundCents(totalSaved)

	roiPhrase := fmt.Sprintf("on the `%s` plan", plan)
	if subscriptionMonthlyUSD > 0 && totalSaved > 0 {
		mult := totalSaved / subscriptionMonthlyUSD
		roiPhrase = fmt.Sprintf("*%.1fx ROI* on your `$%.0f/mo` `%s` plan", mult, subscriptionMonthlyUSD, plan)
	}

	return fmt.Sprintf(
		"*TrimCI Monthly CI FinOps Proof — @%s*\n"+
			"• *Verified Realized Savings:* `$%.2f/mo` across *%d* merged optimization PR(s) (%d post-merge CI runs audited — %s)\n"+
			"• *PR Cost Regressions Blocked:* *%d* workflow PR(s) flagged before merge\n"+
			"• *10 GB Cache Cliff Protection:* *%.2f GB* of stale closed-PR caches garbage-collected",
		cleanOrg,
		totalSaved,
		len(realized),
		totalPostRuns,
		roiPhrase,
		max(0, blockedRegressions),
		math.Max(0, evictedCacheGB),
	)
}

// SendSlackDigest delivers a scrubbed ROI digest to an organization's Slack incoming webhook URL,
// enforcing strict HTTPS allowlisting (`hooks.slack.com` / `hooks.slack-gov.com`) and DNS-rebinding SSRF protection.
func SendSlackDigest(ctx context.Context, webhookURL, message string, customClient *http.Client) (err error) {
	ctx, span := obs.StartSpan(ctx, "ledger.SendSlackDigest")
	defer span.End(&err)

	const op = "ledger.SendSlackDigest"
	if _, vErr := guard.ValidateExternalHTTPSURL(webhookURL, []string{"hooks.slack.com", "hooks.slack-gov.com"}); vErr != nil {
		return vErr
	}
	if strings.TrimSpace(message) == "" {
		return apperr.New(apperr.CodeInvalidInput, op, "empty Slack digest message")
	}

	payload, mErr := json.Marshal(map[string]string{
		"text": guard.ScrubSecrets(message),
	})
	if mErr != nil {
		return apperr.Wrap(apperr.CodeInternal, op, "failed marshaling Slack payload", mErr)
	}

	hc := customClient
	if hc == nil {
		hc = guard.NewSSRFSafeHTTPClient(10 * time.Second)
	}

	req, rErr := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimSpace(webhookURL), bytes.NewReader(payload))
	if rErr != nil {
		return apperr.Wrap(apperr.CodeInvalidInput, op, "failed building Slack HTTP request", rErr)
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")

	resp, doErr := hc.Do(req)
	if doErr != nil {
		return apperr.Wrap(apperr.CodeInternal, op, "Slack webhook delivery failed", doErr)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return apperr.New(apperr.CodeInternal, op, fmt.Sprintf("Slack webhook returned HTTP %d", resp.StatusCode))
	}
	return nil
}

// OrganizationSavings filters shared storage before constructing an external digest.
func OrganizationSavings(ctx context.Context, st interface {
	ListRepositories(context.Context) ([]domain.Repository, error)
	ListRealizedSavings(context.Context) ([]domain.RealizedSavings, error)
}, login string) ([]domain.RealizedSavings, error) {
	repos, err := st.ListRepositories(ctx)
	if err != nil {
		return nil, err
	}
	visible := map[int64]bool{}
	for _, repo := range repos {
		owner, _, ok := strings.Cut(repo.FullName, "/")
		if ok && repo.IsEnabled && strings.EqualFold(owner, login) {
			visible[repo.ID] = true
		}
	}
	all, err := st.ListRealizedSavings(ctx)
	if err != nil {
		return nil, err
	}
	var rows []domain.RealizedSavings
	for _, rs := range all {
		if visible[rs.RepoID] {
			rows = append(rows, rs)
		}
	}
	return rows, nil
}
