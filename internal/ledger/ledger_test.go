package ledger_test

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/trimci/trimci/internal/apperr"
	"github.com/trimci/trimci/internal/domain"
	"github.com/trimci/trimci/internal/ledger"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestComputePostMergeRealizedSavings_HappyAndEdgeCases(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	mergedAt := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)

	pr := domain.OptimizationPR{
		ID:       "pr_merged_1",
		RepoID:   42,
		State:    domain.PRStateMerged,
		MergedAt: &mergedAt,
	}

	// Pre-merge: median cost/run = $0.80 (with one hung outlier at $25.00 that P50 ignores!)
	preJobs := []domain.WorkflowJob{
		{ID: 1, RunID: 101, Conclusion: "success", DurationSeconds: 300, EstimatedCostUSD: 0.80},
		{ID: 2, RunID: 102, Conclusion: "success", DurationSeconds: 305, EstimatedCostUSD: 0.80},
		{ID: 3, RunID: 103, Conclusion: "failure", DurationSeconds: 3600, EstimatedCostUSD: 25.00}, // outlier
		{ID: 4, RunID: 104, Conclusion: "cancelled", DurationSeconds: 2, EstimatedCostUSD: 0.01},   // ignored cancelled
	}

	// Post-merge (14 days, 28 valid runs = 60 runs/month): cost/run dropped from $0.80 -> $0.30 (-$0.50/run => $30.00/mo)
	var postJobs []domain.WorkflowJob
	for i := 0; i < 28; i++ {
		postJobs = append(postJobs, domain.WorkflowJob{
			ID:               int64(200 + i),
			RunID:            int64(500 + i),
			Conclusion:       "success",
			DurationSeconds:  110,
			EstimatedCostUSD: 0.30,
		})
	}
	// Fork PR run must be excluded
	postJobs = append(postJobs, domain.WorkflowJob{
		ID: 999, RunID: 999, IsForkPR: true, Conclusion: "success", DurationSeconds: 100, EstimatedCostUSD: 0.01,
	})

	rs, ok := ledger.ComputePostMergeRealizedSavings(ctx, pr, preJobs, postJobs, 14)
	if !ok {
		t.Fatalf("expected realized savings computation to succeed")
	}
	if rs.PostMergeRunsCount != 28 {
		t.Fatalf("expected 28 non-fork post-merge runs, got %d", rs.PostMergeRunsCount)
	}
	if rs.RealizedMonthlyUSD != 30.00 {
		t.Fatalf("expected $30.00/mo realized savings (median insulated from $25 outlier), got %.2f", rs.RealizedMonthlyUSD)
	}

	// Edge Case 1: Holiday freeze week (0 post-merge runs) -> returns ok=false, zero NaN!
	if _, okZero := ledger.ComputePostMergeRealizedSavings(ctx, pr, preJobs, nil, 14); okZero {
		t.Fatalf("expected 0 post-merge runs to return ok=false")
	}

	// Edge Case 2: Unmerged Draft PR -> returns ok=false
	unmerged := pr
	unmerged.State = domain.PRStateDraft
	if _, okDraft := ledger.ComputePostMergeRealizedSavings(ctx, unmerged, preJobs, postJobs, 14); okDraft {
		t.Fatalf("expected unmerged PR to return ok=false")
	}

	// Edge Case 3: Post-merge workload expanded (cost higher than baseline) -> clamps realized savings to $0.00
	heavierPost := []domain.WorkflowJob{
		{ID: 701, RunID: 701, Conclusion: "success", DurationSeconds: 600, EstimatedCostUSD: 1.40},
	}
	rsClamp, okClamp := ledger.ComputePostMergeRealizedSavings(ctx, pr, preJobs, heavierPost, 14)
	if !okClamp || rsClamp.RealizedMonthlyUSD != 0 {
		t.Fatalf("expected negative variance to clamp RealizedMonthlyUSD to 0.00, got ok=%v val=%v", okClamp, rsClamp.RealizedMonthlyUSD)
	}
}

func TestRenderAndSendSlackDigest_SSRFSafetyAndSecretScrubbing(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	msg := ledger.RenderSlackMonthlyDigest(
		"acme-corp",
		domain.PlanPro,
		99.0,
		[]domain.RealizedSavings{{RealizedMonthlyUSD: 640.00, PostMergeRunsCount: 120}},
		3,
		4.25,
	)
	if !strings.Contains(msg, "$640.00/mo") || !strings.Contains(msg, "6.5x ROI") {
		t.Fatalf("unexpected Slack digest formatting:\n%s", msg)
	}

	// Hostile Edge Case 1: SSRF attempt via non-Slack webhook URL (AWS IMDS & arbitrary domain)
	errIMDS := ledger.SendSlackDigest(ctx, "https://169.254.169.254/latest/meta-data", msg, nil)
	if !apperr.IsCode(errIMDS, apperr.CodeForbidden) {
		t.Fatalf("expected AWS IMDS webhook URL rejected with CodeForbidden, got %v", errIMDS)
	}
	errEvil := ledger.SendSlackDigest(ctx, "https://evil.example.com/services/T00/B00/XXX", msg, nil)
	if !apperr.IsCode(errEvil, apperr.CodeForbidden) {
		t.Fatalf("expected non-Slack host rejected by allowlist, got %v", errEvil)
	}

	// Happy Path + Secret Scrubbing verification on valid hooks.slack.com URL
	var capturedBody string
	mockClient := &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			raw, _ := io.ReadAll(req.Body)
			capturedBody = string(raw)
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader("ok")),
				Header:     make(http.Header),
			}, nil
		}),
	}

	leakedMsg := msg + " accidental token ghp_1234567890abcdefghijklmnopqrstuvwx"
	if err := ledger.SendSlackDigest(ctx, "https://hooks.slack.com/services/T123/B456/XYZ", leakedMsg, mockClient); err != nil {
		t.Fatalf("expected valid Slack digest delivery to succeed, got %v", err)
	}
	if strings.Contains(capturedBody, "ghp_1234567890") || !strings.Contains(capturedBody, "[REDACTED_GITHUB_TOKEN]") {
		t.Fatalf("expected outbound Slack payload to scrub accidental token, got %s", capturedBody)
	}
}
