package experiment

import (
	"strconv"
	"testing"
)

func TestVerdicts(t *testing.T) {
	spend, gross := int64(25), int64(-10)
	baseline, candidate := 12.0, 8.0
	trial := Trial{Plan: Plan{6, 2, 1, 100}, IndependentRandomized: true, Spend: &spend, Gross: &gross}
	for i := range 6 {
		trial.Pairs = append(trial.Pairs, Pair{strconv.Itoa(i), &baseline, &candidate, "passed", true, "passed"})
	}
	check := func(want string) {
		t.Helper()
		got, err := Evaluate(trial)
		if err != nil || got.Verdict != want || got.Net == nil || *got.Net != -35 || got.Freeze != (want == "regressed" || want == "stopped") {
			t.Fatal(got, err)
		}
	}
	check("improved")
	candidate = 10
	check("inconclusive")
	candidate = 15
	check("regressed")
	trial.Pairs[1].Block = "0"
	check("inconclusive")
	trial.Pairs[1].Parity = "failed"
	check("stopped")
}
