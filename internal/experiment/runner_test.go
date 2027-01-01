package experiment

import (
	"context"
	"strings"
	"testing"
)

func TestRunnerAndBilling(t *testing.T) {
	s := Schedule{Probe: "context", Plan: Plan{6, 1, 1, 120}, Workloads: []string{"a", "b", "c", "d", "e", "f"}, ArmCap: 10, TimeoutSeconds: 1}
	total, base, next, model := int64(92), int64(9), int64(6), int64(2)
	invoice := BillingExport{Currency: "USD", Total: &total, Rows: []Charge{{"ai", "", "model", &model}}}
	changed := false
	run := func(_ context.Context, probe, id, arm string) (Arm, error) {
		measured := 100.0
		cost := &base
		if arm == "candidate" {
			measured = 90
			cost = &next
		}
		invoice.Rows = append(invoice.Rows, Charge{id + arm, id, arm, cost})
		code := strings.Repeat("a", 64)
		result := Arm{&measured, cost, code, code, code, true, "passed"}
		if changed && arm == "candidate" {
			result.Outputs = strings.Repeat("b", 64)
		}
		return result, nil
	}
	record, err := Execute(t.Context(), s, run)
	if err != nil || record.Verdict.Verdict != "improved" || len(record.Order) != 6 {
		t.Fatal(record, err)
	}
	bill, err := Reconcile(record.Trial, invoice)
	if err != nil || bill.Net != 16 {
		t.Fatal(bill, err)
	}
	invoice.Rows = append(invoice.Rows, invoice.Rows[0])
	if _, err := Reconcile(record.Trial, invoice); err == nil {
		t.Fatal("accepted duplicate")
	}
	changed = true
	bad, err := Execute(t.Context(), s, run)
	if err == nil || !bad.Verdict.Freeze || len(bad.Order) != 1 {
		t.Fatal("did not stop at first lost output")
	}
}
