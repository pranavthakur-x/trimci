package teams

import (
	"context"
	"testing"

	"github.com/trimci/trimci/internal/store"
)

func TestLegacyWorkspaceLedgerMigrationAndOverflowSafeRefund(t *testing.T) {
	s := New(store.NewMemoryStore())
	// Simulate a pre-upgrade workspace loaded from JSONB with existing credits and empty Ledger.
	s.data.Workspaces["ws-legacy"] = &workspace{
		ID:           "ws-legacy",
		Name:         "Legacy Org",
		Credits:      85,
		Members:      map[int64]Member{1: {ID: 1, Login: "alice", Role: "owner"}},
		Transactions: map[string]int64{"stripe:cs_old": 100, "scan:1": -15},
	}

	bal, sum, ok, err := s.VerifyAccounting(context.Background(), "ws-legacy")
	if err != nil || !ok || bal != 85 || sum != 85 {
		t.Fatalf("legacy workspace before mutation must balance: bal=%d sum=%d ok=%v err=%v", bal, sum, ok, err)
	}

	if err := s.Debit(context.Background(), "ws-legacy", 5, "scan:2"); err != nil {
		t.Fatalf("Debit on legacy workspace: %v", err)
	}
	entries, bal, err := s.Ledger(context.Background(), "ws-legacy")
	if err != nil || bal != 80 || len(entries) != 2 || entries[0].Kind != "opening_balance" || entries[0].Delta != 85 {
		t.Fatalf("expected opening_balance + debit entries, got bal=%d entries=%+v err=%v", bal, entries, err)
	}
	if _, sum, ok, err := s.VerifyAccounting(context.Background(), "ws-legacy"); err != nil || !ok || sum != 80 {
		t.Fatalf("legacy workspace after mutation must balance: sum=%d ok=%v err=%v", sum, ok, err)
	}

	// Verify overflow-safe proportional credit math on values whose product exceeds MaxInt64.
	got := ceilProportionalCredits(1_000_000_000_000, 25_000_000_000, 100_000_000_000)
	if got != 250_000_000_000 {
		t.Fatalf("ceilProportionalCredits large int64 = %d, want 250000000000", got)
	}
}
