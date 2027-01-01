package experiment

import (
	"errors"
	"math"
	"strings"
)

// BillingExport represents an independently exported, isolated invoice scope.
// Each source row must map to exactly one arm or one overhead item.
type BillingExport struct {
	Currency string   `json:"currency"`
	Total    *int64   `json:"invoice_cents"`
	Rows     []Charge `json:"rows"`
}
type Charge struct {
	ID     string `json:"line_id"`
	Block  string `json:"block"`
	Kind   string `json:"kind"`
	Amount *int64 `json:"cents"`
}
type Reconciled struct {
	Baseline  int64 `json:"baseline_cents"`
	Candidate int64 `json:"candidate_cents"`
	Overhead  int64 `json:"overhead_cents"`
	Net       int64 `json:"net_cents"`
}

func Reconcile(t Trial, b BillingExport) (Reconciled, error) {
	invalid := errors.New("billing scope incomplete, duplicated or inconsistent")
	if b.Currency != "USD" || b.Total == nil || *b.Total < 0 || len(t.Pairs) == 0 {
		return Reconciled{}, invalid
	}
	outcome, err := Evaluate(t)
	if err != nil || t.Spend == nil || outcome.Verdict == "stopped" || !t.IndependentRandomized || outcome.Blocks != t.Plan.Blocks {
		return Reconciled{}, invalid
	}
	expected := map[string]int{}
	for _, pair := range t.Pairs {
		if !pair.Matched || pair.Parity != "passed" || pair.Baseline == nil || pair.Candidate == nil || !workloadID.MatchString(pair.Block) {
			return Reconciled{}, invalid
		}
		expected[pair.Block] = 0
	}
	seen := map[string]bool{}
	var r Reconciled
	var total int64
	for _, row := range b.Rows {
		if row.ID == "" || strings.TrimSpace(row.ID) != row.ID || seen[row.ID] || row.Amount == nil || *row.Amount < 0 || *row.Amount > math.MaxInt64-total {
			return Reconciled{}, invalid
		}
		seen[row.ID] = true
		total += *row.Amount
		if _, ok := expected[row.Block]; !ok && row.Block != "" {
			return Reconciled{}, invalid
		}
		switch row.Kind {
		case "baseline", "candidate":
			if row.Block == "" {
				return Reconciled{}, invalid
			}
			if row.Kind == "baseline" {
				r.Baseline += *row.Amount
				expected[row.Block] |= 1
			} else {
				r.Candidate += *row.Amount
				expected[row.Block] |= 2
			}
		case "model", "extra_ci":
			r.Overhead += *row.Amount
		default:
			return Reconciled{}, invalid
		}
	}
	if total != *b.Total || total > t.Plan.CapCents {
		return Reconciled{}, invalid
	}
	for _, mask := range expected {
		if mask != 3 {
			return Reconciled{}, invalid
		}
	}
	r.Net = r.Baseline - r.Candidate - r.Overhead
	return r, nil
}
