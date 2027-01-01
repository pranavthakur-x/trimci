package experiment

import (
	"context"
	"crypto/rand"
	"errors"
	"math/big"
	"regexp"
	"time"
)

// Schedule is reviewed independently of the model. Probe selects a closed
// protocol, never an executable name, shell command, or environment variable.
type Schedule struct {
	Probe          string   `json:"probe"`
	Plan           Plan     `json:"plan"`
	Workloads      []string `json:"workloads"`
	ArmCap         int64    `json:"arm_cap_cents"`
	TimeoutSeconds int      `json:"timeout_seconds"`
}
type Arm struct {
	Endpoint        *float64 `json:"endpoint"`
	Spend           *int64   `json:"spend_cents"`
	Context         string   `json:"context_digest"`
	Outputs         string   `json:"outputs_digest"`
	Tests           string   `json:"tests_digest"`
	NegativeControl bool     `json:"negative_control_failed"`
	Secondary       string   `json:"secondary"`
}
type Harness func(ctx context.Context, probe, workload, arm string) (Arm, error)
type Record struct {
	Trial   Trial    `json:"trial"`
	Order   []string `json:"first_arms"`
	Verdict Outcome  `json:"outcome"`
}

var workloadID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,99}$`)
var digest = regexp.MustCompile(`^[0-9a-f]{64}$`)

func (s Schedule) Validate() error {
	if _, ok := Design(s.Probe); !ok {
		return errors.New("unsupported probe")
	}
	if _, err := Evaluate(Trial{Plan: s.Plan}); err != nil {
		return err
	}
	if len(s.Workloads) != s.Plan.Blocks || s.ArmCap < 1 || s.ArmCap > s.Plan.CapCents/int64(2*s.Plan.Blocks) || s.TimeoutSeconds < 1 || s.TimeoutSeconds > 1800 {
		return errors.New("invalid schedule, timeout or budget")
	}
	seen := map[string]bool{}
	for _, id := range s.Workloads {
		if !workloadID.MatchString(id) || seen[id] {
			return errors.New("invalid or repeated workload")
		}
		seen[id] = true
	}
	return nil
}

// Execute stops on any unverifiable output. Unknown spend stays unknown.
func Execute(ctx context.Context, s Schedule, run Harness) (Record, error) {
	var record Record
	if err := s.Validate(); err != nil {
		return record, err
	}
	var spend int64
	trial := &record.Trial
	trial.Plan = s.Plan
	trial.IndependentRandomized = true
	trial.Spend = &spend
	stop := func(err error) (Record, error) {
		trial.Stopped = true
		record.Verdict, _ = Evaluate(*trial)
		return record, err
	}
	for _, id := range s.Workloads {
		coin, err := rand.Int(rand.Reader, big.NewInt(2))
		if err != nil {
			return stop(err)
		}
		labels := [2]string{"baseline", "candidate"}
		first := int(coin.Int64())
		record.Order = append(record.Order, labels[first])
		var arms [2]Arm
		for _, i := range []int{first, 1 - first} {
			if err := ctx.Err(); err != nil {
				return stop(err)
			}
			bounded, cancel := context.WithTimeout(ctx, time.Duration(s.TimeoutSeconds)*time.Second)
			result, err := run(bounded, s.Probe, id, labels[i])
			timeout := bounded.Err()
			cancel()
			if err != nil || timeout != nil || result.Spend == nil || *result.Spend < 0 || *result.Spend > s.ArmCap {
				trial.Spend = nil
				return stop(errors.New("arm failed, exceeded budget or had unknown spend"))
			}
			spend += *result.Spend
			if result.Endpoint == nil || !finite(*result.Endpoint) || !result.NegativeControl || !digest.MatchString(result.Tests) || !digest.MatchString(result.Outputs) || !digest.MatchString(result.Context) || result.Secondary != "passed" {
				return stop(errors.New("incomplete validation, missing negative control or secondary regression"))
			}
			arms[i] = result
		}
		base, next := arms[0], arms[1]
		pair := Pair{Block: id, Baseline: base.Endpoint, Candidate: next.Endpoint, Parity: "passed", Matched: base.Context == next.Context, Secondary: "passed"}
		if base.Tests != next.Tests || base.Outputs != next.Outputs {
			pair.Parity = "failed"
		}
		trial.Pairs = append(trial.Pairs, pair)
		if !pair.Matched || pair.Parity != "passed" {
			return stop(errors.New("workload or behavior changed"))
		}
	}
	verdict, err := Evaluate(*trial)
	record.Verdict = verdict
	return record, err
}
