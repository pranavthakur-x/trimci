package assist

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/trimci/trimci/internal/investigation/evidence"
	"github.com/trimci/trimci/internal/scans"
	"github.com/trimci/trimci/internal/strictjson"
)

// Probe is server-owned. A model selects an allowed measurement but cannot
// supply user-visible text, links, metrics or a change to the repository.
type Probe struct {
	Hypothesis  string `json:"hypothesis"`
	Alternative string `json:"alternative"`
	Measurement string `json:"measurement"`
}

type Sample struct {
	Comparison *Comparison `json:"comparison,omitempty"`
	Test       *StepTest   `json:"step_test,omitempty"`
	Index      int         `json:"index"`
	Duration   int64       `json:"duration_seconds"`
	Steps      []int64     `json:"step_seconds"`
	Failed     bool        `json:"failed"`
}
type Case struct {
	BeforeSend            func(context.Context, int) error `json:"-"`
	LastInputs, Recovered *int                             `json:"-"`
	Resolved              int                              `json:"-"`
	Matrix                int                              `json:"-"`
	Calls                 *int                             `json:"-"`
	Goal                  evidence.Goal                    `json:"goal"`
	Samples               []Sample                         `json:"samples"`
	Options               map[string]Probe                 `json:"options"`
	Scenario              *evidence.Scenario               `json:"simulation,omitempty"`
}

func NewCase(workflow scans.Workflow, goal evidence.Goal) Case {
	c := Case{Goal: goal, Options: map[string]Probe{}}
	report, ok := workflow.Reports[goal]
	if !ok {
		return c
	}
	c.Resolved = report.Coverage.Resolved
	c.Matrix = report.Coverage.Matrix
	c.Calls = workflow.ReusableCalls
	if report.Candidate != nil {
		c.LastInputs = &report.Candidate.LastInput
		c.Recovered = &report.Candidate.Recovered
		c.Scenario = report.Candidate.Scenario
	}
	for _, job := range workflow.Jobs {
		if job.Class != evidence.Observed || job.Seconds == nil {
			continue
		}
		sample := Sample{Index: len(c.Samples) + 1, Duration: *job.Seconds, Failed: job.Result == "failure" || job.Result == "timed_out"}
		for _, step := range job.Steps {
			if step.Seconds > 0 && step.Seconds <= sample.Duration && len(sample.Steps) < 16 {
				sample.Steps = append(sample.Steps, step.Seconds)
			}
		}
		sample.Test = stepTest(job, workflow.Jobs)
		sample.Comparison = compareJob(job, workflow.Jobs)
		if sample.Test != nil && len(sample.Steps) > 1 && (goal != evidence.Failure || sample.Failed) {
			c.Options["steps"] = Probe{"A single step may dominate job duration.", "Time may be distributed across setup and execution.", "Compare the same numbered steps on matching runner images and revisions. Keep the existing tests and artifacts."}
		}
		if sample.Failed {
			c.Options["failure"] = Probe{"The failure may follow a specific change.", "A runner or dependency problem may explain the result.", "Compare the first failed step with a retry of the same tree and runner class. Verify the test identity before classifying a flake."}
		}
		c.Samples = append(c.Samples, sample)
		if len(c.Samples) == 20 {
			break
		}
	}
	if len(c.Samples) > 0 && goal != evidence.Failure {
		c.Options["context"] = Probe{"Different workload or runner configurations may explain the timings.", "The underlying workload may be consistent across runs.", "Record the workflow revision, runner image and workload for each run. Compare matching cohorts before changing configuration."}
		if goal == evidence.Feedback {
			c.Options["gate"] = Probe{"The measured job may delay feedback.", "A parallel check may still finish later.", "Confirm the required checks and their producer on the tested commit. Compare the last two completion times before choosing a target."}
		}
	}
	if goal == evidence.Failure {
		if _, ok := c.Options["failure"]; !ok {
			c.Options = nil
		}
	}
	return c
}

var errDecision = errors.New("invalid investigation decision")

func (c Client) SelectProbe(ctx context.Context, input Case, authorize func(context.Context) bool) (string, error) {
	if !c.enabled() || len(input.Options) == 0 {
		return "", errDecision
	}
	answer, err := c.investigateScan(ctx, input, authorize)
	if err != nil || len(answer.ToolCalls) > 0 || len(answer.Content) > 256 {
		return "", errDecision
	}
	var response struct {
		Probe  string `json:"probe"`
		Sample int    `json:"sample"`
	}
	if !strictjson.Object(strings.NewReader(answer.Content), map[string]any{"probe": &response.Probe, "sample": &response.Sample}) || response.Sample < 1 || response.Sample > len(input.Samples) {
		return "", errDecision
	}
	sample := input.Samples[response.Sample-1]
	if _, ok := input.Options[response.Probe]; !ok || input.Goal == evidence.Failure && !sample.Failed || response.Probe == "failure" && !sample.Failed || response.Probe == "steps" && (len(sample.Steps) < 2 || sample.Test == nil) {
		return "", errDecision
	}
	if response.Probe == "gate" && sample.Comparison != nil && sample.Comparison.Earlier >= 2 && sample.Comparison.Last == 0 {
		return "", errDecision
	}
	return fmt.Sprintf("%s/%d", response.Probe, response.Sample), nil
}
