package store_test

import (
	"context"
	"testing"
	"time"

	"github.com/trimci/trimci/internal/domain"
	"github.com/trimci/trimci/internal/store"
)

func checkCancellationReconciliation(t *testing.T, st store.Store, repoID int64) {
	t.Helper()
	ctx := t.Context()
	add := func(path string, rule domain.RuleID) domain.Finding {
		t.Helper()
		minutes := 8
		f, err := st.UpsertFinding(ctx, domain.Finding{RepoID: repoID, WorkflowPath: path, RuleID: rule, Status: domain.FindingOpen, UnifiedDiffPreview: "old diff", EstMonthlyMinsSaved: 12, EstMonthlySavingsUSD: 3, EstPRLatencySavedSec: 10, Evidence: domain.Evidence{Replay: &domain.ConcurrencyReplay{Seconds: 480, RoundedMinutes: &minutes, Pairs: []domain.Overlap{{OlderID: 1, NewerID: 2}}}}})
		if err != nil {
			t.Fatal(err)
		}
		return f
	}
	old := add("old.yml", domain.RuleConcurrencyCancel)
	kept := add("current.yml", domain.RuleConcurrencyCancel)
	ignored := add("ignored.yml", domain.RuleConcurrencyCancel)
	snoozed := add("snoozed.yml", domain.RuleConcurrencyCancel)
	pr := add("pr.yml", domain.RuleConcurrencyCancel)
	referenced := add("referenced.yml", domain.RuleConcurrencyCancel)
	if err := st.UpsertOptimizationPR(ctx, domain.OptimizationPR{ID: "pr-" + referenced.ID, FindingID: referenced.ID, RepoID: repoID, WorkflowPath: referenced.WorkflowPath, RuleID: domain.RuleConcurrencyCancel, GitHubPRNumber: 987654}); err != nil {
		t.Fatal(err)
	}
	other := add("other.yml", domain.RuleMissingDepCache)
	until := time.Now().UTC().Add(time.Hour).Truncate(time.Microsecond)
	for _, decision := range []struct {
		f      domain.Finding
		status domain.FindingStatus
		until  *time.Time
	}{{ignored, domain.FindingIgnored, nil}, {snoozed, domain.FindingSnoozed, &until}, {pr, domain.FindingPRCreated, nil}} {
		if err := st.UpdateFindingStatus(ctx, decision.f.ID, decision.status, decision.until); err != nil {
			t.Fatal(err)
		}
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if err := st.ReconcileCancellationFindings(cancelled, repoID, nil); err == nil {
		t.Fatal("cancelled reconciliation succeeded")
	}
	if _, err := st.GetFinding(ctx, old.ID); err != nil {
		t.Fatal("cancelled reconciliation removed finding")
	}
	if err := st.ReconcileCancellationFindings(ctx, repoID, []string{kept.ID}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.GetFinding(ctx, old.ID); err == nil {
		t.Fatal("obsolete open finding survived")
	}
	for _, decision := range []struct {
		f      domain.Finding
		status domain.FindingStatus
	}{{ignored, domain.FindingIgnored}, {snoozed, domain.FindingSnoozed}, {pr, domain.FindingPRCreated}, {referenced, domain.FindingPRCreated}} {
		f, err := st.GetFinding(ctx, decision.f.ID)
		if err != nil || f.Status != decision.status || f.UnifiedDiffPreview != "" || f.Evidence.Replay != nil || f.EstMonthlyMinsSaved != 0 || f.EstMonthlySavingsUSD != 0 || f.EstPRLatencySavedSec != 0 {
			t.Fatalf("decision lost or stale preview: %+v, %v", f, err)
		}
	}
	if savedPR, ok, err := st.GetOptimizationPRByNumber(ctx, repoID, 987654); err != nil || !ok || savedPR.FindingID != referenced.ID {
		t.Fatalf("linked PR lost: %+v %v %v", savedPR, ok, err)
	}
	if f, err := st.GetFinding(ctx, snoozed.ID); err != nil || f.SnoozedUntil == nil || !f.SnoozedUntil.Equal(until) {
		t.Fatalf("snooze changed: %+v, %v", f, err)
	}
	if err := st.UpdateFindingStatus(ctx, snoozed.ID, domain.FindingOpen, nil); err != nil {
		t.Fatal(err)
	}
	if f, err := st.GetFinding(ctx, snoozed.ID); err != nil || f.Evidence.Replay != nil || f.EstMonthlyMinsSaved != 0 || f.UnifiedDiffPreview != "" {
		t.Fatalf("restored stale observation: %+v, %v", f, err)
	}
	for _, expected := range []domain.Finding{kept, other} {
		f, err := st.GetFinding(ctx, expected.ID)
		if err != nil || f.UnifiedDiffPreview != "old diff" {
			t.Fatalf("unrelated/current finding changed: %+v, %v", f, err)
		}
	}
	again := add("old.yml", domain.RuleConcurrencyCancel)
	if again.Status != domain.FindingOpen {
		t.Fatalf("new overlap did not reopen: %+v", again)
	}
}

func TestCancellationReconciliationDoesNotAffectOtherRepository(t *testing.T) {
	ctx := t.Context()
	st := store.NewMemoryStore()
	f, err := st.UpsertFinding(ctx, domain.Finding{RepoID: 99, WorkflowPath: "ci.yml", RuleID: domain.RuleConcurrencyCancel, UnifiedDiffPreview: "diff"})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.ReconcileCancellationFindings(ctx, 100, nil); err != nil {
		t.Fatal(err)
	}
	got, err := st.GetFinding(ctx, f.ID)
	if err != nil || got.UnifiedDiffPreview != "diff" {
		t.Fatalf("other repository changed: %+v, %v", got, err)
	}
}
