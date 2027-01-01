// Package experiment evaluates predeclared, independent paired CI workloads.
// Assertions about the harness and billing must come from the operator.
package experiment

import (
	"errors"
	"math"
	"sort"
)

type Plan struct {
	Blocks        int     `json:"blocks"`
	Margin        float64 `json:"margin"`
	ToleratedLoss float64 `json:"tolerated_loss"`
	CapCents      int64   `json:"cap_cents"`
}
type Pair struct {
	Block     string   `json:"block"`
	Baseline  *float64 `json:"baseline"`
	Candidate *float64 `json:"candidate"`
	Parity    string   `json:"parity"`
	Matched   bool     `json:"matched"`
	Secondary string   `json:"secondary"`
}
type Trial struct {
	Plan                  Plan   `json:"plan"`
	Pairs                 []Pair `json:"pairs"`
	IndependentRandomized bool   `json:"independent_randomized"`
	Stopped               bool   `json:"stopped"`
	Spend                 *int64 `json:"spend_cents"`
	// A signed reconciled billing difference excluding trial and model spend.
	Gross *int64 `json:"reconciled_gross_cents,omitempty"`
}
type Interval struct {
	Lower  float64 `json:"lower"`
	Median float64 `json:"median"`
	Upper  float64 `json:"upper"`
}
type Outcome struct {
	Verdict string    `json:"verdict"`
	Reason  string    `json:"reason"`
	Blocks  int       `json:"blocks"`
	Pairs   int       `json:"pairs"`
	Change  *Interval `json:"paired_delta_95,omitempty"`
	Net     *int64    `json:"net_cents"`
	Freeze  bool      `json:"freeze"`
}

func finite(x float64) bool { return !math.IsNaN(x) && !math.IsInf(x, 0) && x >= 0 && x <= 1e12 }
func median(v []float64) float64 {
	sort.Float64s(v)
	return (v[(len(v)-1)/2] + v[len(v)/2]) / 2
}

// Exact sign-test interval. Bound n so 2^-n never underflows.
func interval(v []float64) *Interval {
	n := len(v)
	if n < 6 || n > 1000 {
		return nil
	}
	probability := math.Ldexp(1, -n)
	tail := 0.0
	k := 0
	for i := 0; i < n/2; i++ {
		tail += probability
		if 2*tail > 0.05 {
			break
		}
		k++
		probability *= float64(n-i) / float64(i+1)
	}
	if k == 0 {
		return nil
	}
	mid := median(v)
	return &Interval{v[k-1], mid, v[n-k]}
}

func Evaluate(t Trial) (Outcome, error) {
	p := t.Plan
	var out Outcome
	if p.Blocks < 1 || p.Blocks > 1000 || len(t.Pairs) > 10000 || p.CapCents <= 0 || p.Margin <= 0 || !finite(p.Margin) || !finite(p.ToleratedLoss) {
		return out, errors.New("invalid trial limits")
	}
	out.Pairs = len(t.Pairs)
	out.Verdict = "inconclusive"
	out.Reason = "missing controls, observation or independent workload blocks"
	incomplete := !t.IndependentRandomized || t.Spend == nil
	unsafe := t.Stopped
	if t.Spend != nil {
		if *t.Spend < 0 {
			return Outcome{}, errors.New("negative spend")
		}
		unsafe = unsafe || *t.Spend > p.CapCents
		if t.Gross != nil {
			if *t.Gross < math.MinInt64+*t.Spend {
				return Outcome{}, errors.New("billing overflow")
			}
			net := *t.Gross - *t.Spend
			out.Net = &net
		}
	}
	groups := map[string][]float64{}
	regression := false
	for _, pair := range t.Pairs {
		if pair.Parity == "failed" {
			unsafe = true
		}
		if pair.Secondary == "regressed" {
			regression = true
		}
		if pair.Block == "" || !pair.Matched || pair.Parity != "passed" || pair.Secondary != "passed" && pair.Secondary != "regressed" || pair.Baseline == nil || pair.Candidate == nil {
			incomplete = true
			continue
		}
		if !finite(*pair.Baseline) || !finite(*pair.Candidate) {
			return Outcome{}, errors.New("invalid endpoint")
		}
		groups[pair.Block] = append(groups[pair.Block], *pair.Baseline-*pair.Candidate)
	}
	out.Blocks = len(groups)
	if unsafe {
		out.Verdict, out.Reason, out.Freeze = "stopped", "parity violation, stop signal or budget exceeded", true
		return out, nil
	}
	if incomplete || out.Blocks != p.Blocks {
		return out, nil
	}
	values := make([]float64, 0, len(groups))
	for _, group := range groups {
		values = append(values, median(group))
	}
	out.Change = interval(values)
	switch {
	case out.Change == nil:
		out.Reason = "too few independent blocks for a 95% interval"
	case regression || out.Change.Upper < -p.ToleratedLoss:
		out.Verdict, out.Reason, out.Freeze = "regressed", "primary loss or secondary regression", true
	case out.Change.Lower > p.Margin:
		out.Verdict, out.Reason = "improved", "lower bound exceeds declared margin"
	default:
		out.Reason = "interval does not establish a material change"
	}
	return out, nil
}
