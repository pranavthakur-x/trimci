package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/trimci/trimci/internal/assist"
	"github.com/trimci/trimci/internal/investigation/evidence"
	"github.com/trimci/trimci/internal/scans"
)

type holdout struct {
	Goal     evidence.Goal `json:"goal"`
	Expected string        `json:"expected"`
	Jobs     []struct {
		Seconds int64   `json:"seconds"`
		Steps   []int64 `json:"steps"`
		Failed  bool    `json:"failed"`
		Cohort  int     `json:"cohort"`
	} `json:"jobs"`
}

// Convert numeric observations through the same option builder as production.
// Neither the expected label nor any free-form identifiers cross the boundary.
func (h holdout) build() (assist.Case, error) {
	invalid := errors.New("invalid holdout or unsupported label")
	if len(h.Jobs) < 1 || len(h.Jobs) > 20 || h.Goal != evidence.Compute && h.Goal != evidence.Feedback && h.Goal != evidence.Failure {
		return assist.Case{}, invalid
	}
	w := scans.Workflow{Reports: map[evidence.Goal]evidence.Report{h.Goal: {}}}
	for i, j := range h.Jobs {
		if j.Seconds <= 0 || j.Seconds > 604800 || len(j.Steps) > 16 || j.Cohort < 0 {
			return assist.Case{}, invalid
		}
		row := evidence.JobRow{Run: fmt.Sprint(i + 1), Class: evidence.Observed, Seconds: &j.Seconds, Result: "success"}
		if j.Failed {
			row.Result = "failure"
		}
		if j.Cohort > 0 {
			row.Cohort = fmt.Sprint(j.Cohort)
		}
		left := j.Seconds
		for k, s := range j.Steps {
			if s <= 0 || s > left {
				return assist.Case{}, invalid
			}
			left -= s
			row.Steps = append(row.Steps, evidence.StepTime{Number: k + 1, Seconds: s})
		}
		w.Jobs = append(w.Jobs, row)
	}
	c := assist.NewCase(w, h.Goal)
	if _, ok := c.Options[h.Expected]; !ok {
		return assist.Case{}, invalid
	}
	return c, nil
}

type caseOutcome struct {
	Index   int      `json:"index"`
	Answers []string `json:"decisions"`
	Matches int      `json:"matches"`
}

type evaluation struct {
	Repeats  int           `json:"repeats"`
	Unstable int           `json:"unstable_cases"`
	Outcomes []caseOutcome `json:"outcomes,omitempty"`

	Digest   string `json:"dataset_sha256"`
	Cases    int    `json:"cases"`
	Baseline int    `json:"baseline_correct"`
	Live     bool   `json:"live"`
	Model    string `json:"model,omitempty"`
	Calls    int    `json:"attempted_turns"`
	Correct  int    `json:"correct"`
	Invalid  int    `json:"unresolved"`
	Elapsed  int64  `json:"elapsed_ms"`
}

func newEvalCmd() *cobra.Command {
	var live bool
	var limit, repeats int
	var approved string
	cmd := &cobra.Command{Use: "eval-investigator <holdouts.json>", Short: "Validate blinded probe cases or evaluate a locked set with a live provider", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		raw, err := readBounded(args[0])
		if err != nil {
			return err
		}
		var rows []holdout
		if err = decodeOne(raw, &rows); err != nil {
			return err
		}
		if limit < 1 || limit > 500 || len(rows) == 0 || len(rows) > limit {
			return errors.New("holdout count outside configured limit")
		}
		if repeats != 1 && repeats != 3 {
			return errors.New("choose one diagnostic pass or three blinded passes")
		}
		result := evaluation{Repeats: repeats, Cases: len(rows), Digest: fmt.Sprintf("%x", sha256.Sum256(raw)), Live: live}
		cases := make([]assist.Case, len(rows))
		seen := map[[32]byte]bool{}
		for i, h := range rows {
			c, err := h.build()
			if err != nil {
				return fmt.Errorf("case %d: %w", i+1, err)
			}
			input, err := json.Marshal(c)
			if err != nil {
				return err
			}
			key := sha256.Sum256(input)
			if seen[key] {
				return errors.New("duplicate provider input")
			}
			seen[key] = true
			cases[i] = c
			baseline := "context"
			if h.Goal == evidence.Failure {
				baseline = "failure"
			}
			if h.Expected == baseline {
				result.Baseline++
			}
		}
		if live {
			client := assist.Client{APIKey: os.Getenv("OPENAI_API_KEY"), BaseURL: os.Getenv("OPENAI_BASE_URL"), Model: os.Getenv("OPENAI_MODEL"), ReasoningEffort: os.Getenv("OPENAI_REASONING_EFFORT")}
			if approved != result.Digest || strings.TrimSpace(client.APIKey) == "" || strings.TrimSpace(client.Model) == "" {
				return errors.New("live evaluation requires --approve with the exact dataset SHA-256, OPENAI_MODEL and OPENAI_API_KEY")
			}
			result.Model = client.Model
			start := time.Now()
			for i, c := range cases {
				item := caseOutcome{Index: i + 1}
				distinct := map[string]bool{}
				for range repeats {
					if err := cmd.Context().Err(); err != nil {
						return err
					}
					c.BeforeSend = func(ctx context.Context, _ int) error { result.Calls++; return ctx.Err() }
					answer, err := client.SelectProbe(cmd.Context(), c, func(ctx context.Context) bool { return ctx.Err() == nil })
					if err != nil {
						answer = "unresolved"
						result.Invalid++
					}
					probe, _, _ := strings.Cut(answer, "/")
					if probe == rows[i].Expected {
						item.Matches++
					}
					item.Answers = append(item.Answers, answer)
					distinct[answer] = true
				}
				if len(distinct) > 1 {
					result.Unstable++
				}
				if item.Matches > repeats/2 {
					result.Correct++
				}
				result.Outcomes = append(result.Outcomes, item)
			}
			result.Elapsed = time.Since(start).Milliseconds()
		}
		if err := json.NewEncoder(cmd.OutOrStdout()).Encode(result); err != nil {
			return err
		}
		if result.Invalid != 0 {
			return errors.New("evaluation has unresolved cases")
		}
		return nil
	}}
	cmd.Flags().IntVar(&repeats, "repeats", 1, "Passes per case (1 or 3), each with up to three paid provider turns")
	cmd.Flags().BoolVar(&live, "live", false, "Send numeric cases to the configured provider (up to three paid turns per pass)")
	cmd.Flags().IntVar(&limit, "max-cases", 20, "Maximum case count, up to 500")
	cmd.Flags().StringVar(&approved, "approve", "", "Dataset digest returned by offline validation")
	return cmd
}
