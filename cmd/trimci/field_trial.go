package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/trimci/trimci/internal/fieldtrial"
	"github.com/trimci/trimci/internal/ghapp"
	"github.com/trimci/trimci/internal/ratelimit"
)

func newFieldTrialCmd() *cobra.Command {
	ftCmd := &cobra.Command{
		Use:   "field-trial",
		Short: "Run, score, and verify Phase 1 read-only field trials (1 -> 3 -> 10-20 repositories)",
	}

	ftCmd.AddCommand(
		newFieldTrialRunCmd(),
		newFieldTrialScoreCmd(),
		newFieldTrialVerifyCorpusCmd(),
	)
	return ftCmd
}

func newFieldTrialRunCmd() *cobra.Command {
	var corpusDir string
	var reposCSV string
	var stage string
	var topPerRepo int
	var maxRepos int
	var outPath string

	cmd := &cobra.Command{
		Use:   "run",
		Short: "Sample consecutive top findings read-only across 1, 3, or 10-20 repositories with frozen criteria",
		RunE: func(cmd *cobra.Command, _ []string) error {
			opts := fieldtrial.RunOptions{
				TopPerRepo: topPerRepo,
				MaxRepos:   maxRepos,
			}
			switch strings.ToLower(strings.TrimSpace(stage)) {
			case "1", "single", string(fieldtrial.StageSingle):
				opts.Stage = fieldtrial.StageSingle
				if opts.MaxRepos == 0 {
					opts.MaxRepos = 1
				}
			case "3", "three", string(fieldtrial.StageThree):
				opts.Stage = fieldtrial.StageThree
				if opts.MaxRepos == 0 {
					opts.MaxRepos = 3
				}
			case "10", "20", "broad", string(fieldtrial.StageBroad):
				opts.Stage = fieldtrial.StageBroad
			}

			var manifest *fieldtrial.TrialManifest
			var err error
			if strings.TrimSpace(corpusDir) != "" {
				manifest, err = fieldtrial.RunLocalCorpus(cmd.Context(), corpusDir, opts)
			} else if strings.TrimSpace(reposCSV) != "" {
				rawSlugs := strings.Split(reposCSV, ",")
				var slugs []string
				for _, s := range rawSlugs {
					if t := strings.TrimSpace(s); t != "" {
						slugs = append(slugs, t)
					}
				}
				if opts.MaxRepos > 0 && len(slugs) > opts.MaxRepos {
					slugs = slugs[:opts.MaxRepos]
				}
				gw := ghapp.NewLiveGitHubGateway(ghapp.LiveGatewayConfig{
					BaseAPIURL:    strings.TrimSpace(os.Getenv("GITHUB_ENTERPRISE_API_URL")),
					PersonalToken: strings.TrimSpace(os.Getenv("GITHUB_TOKEN")),
					RateLimiter:   ratelimit.NewTracker(ratelimit.DefaultBackgroundReserve),
				})
				manifest, err = fieldtrial.RunGitHubRepos(cmd.Context(), gw, slugs, opts)
			} else {
				return fmt.Errorf("provide either --corpus <dir> or --repos owner/repo1,owner/repo2")
			}
			if err != nil {
				return err
			}

			encoded, err := json.MarshalIndent(manifest, "", "  ")
			if err != nil {
				return err
			}
			if outPath != "" {
				if err := os.WriteFile(outPath, encoded, 0o644); err != nil {
					return err
				}
				fmt.Fprintf(cmd.OutOrStdout(), "Wrote frozen read-only field trial manifest (%d repos, %d sampled findings, %d known cases, %d negative controls) -> %s\n",
					len(manifest.Repositories), len(manifest.Findings), len(manifest.KnownCases), len(manifest.NegativeControls), outPath)
				return nil
			}
			_, err = cmd.OutOrStdout().Write(append(encoded, '\n'))
			return err
		},
	}

	cmd.Flags().StringVar(&corpusDir, "corpus", "", "Local validation corpus directory containing corpus.json")
	cmd.Flags().StringVar(&reposCSV, "repos", "", "Comma-separated owner/repo slugs for live read-only GitHub sampling")
	cmd.Flags().StringVar(&stage, "stage", "", "Progressive rollout stage: 1 (single), 3 (three), or 20 (broad 10-20)")
	cmd.Flags().IntVar(&topPerRepo, "top", 5, "Maximum consecutive top findings sampled per repository")
	cmd.Flags().IntVar(&maxRepos, "max-repos", 0, "Optional cap on number of repositories sampled")
	cmd.Flags().StringVar(&outPath, "out", "", "Output file path for frozen JSON manifest (stdout if omitted)")
	return cmd
}

func newFieldTrialScoreCmd() *cobra.Command {
	var mdOut string
	var jsonOut string
	var strict bool

	cmd := &cobra.Command{
		Use:   "score <manifest.json>",
		Short: "Evaluate maintainer verdicts & known-case recall against frozen Phase 1 pass criteria",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			raw, err := os.ReadFile(args[0])
			if err != nil {
				return err
			}
			var manifest fieldtrial.TrialManifest
			if err := json.Unmarshal(raw, &manifest); err != nil {
				return fmt.Errorf("parse manifest: %w", err)
			}
			sc := fieldtrial.Evaluate(&manifest)
			md := fieldtrial.RenderMarkdown(sc)

			if mdOut != "" {
				if err := os.WriteFile(mdOut, []byte(md), 0o644); err != nil {
					return err
				}
			} else {
				_, _ = cmd.OutOrStdout().Write([]byte(md))
			}
			if jsonOut != "" {
				b, err := json.MarshalIndent(sc, "", "  ")
				if err != nil {
					return err
				}
				if err := os.WriteFile(jsonOut, b, 0o644); err != nil {
					return err
				}
			}
			if strict && sc.Status != fieldtrial.GatePass {
				return fmt.Errorf("field trial gate did not pass: status=%s (%s)", sc.Status, strings.Join(sc.Reasons, "; "))
			}
			return nil
		},
	}

	cmd.Flags().StringVar(&mdOut, "out", "", "Write Markdown scorecard to path (stdout if omitted)")
	cmd.Flags().StringVar(&jsonOut, "json-out", "", "Write JSON scorecard to path")
	cmd.Flags().BoolVar(&strict, "strict", false, "Exit non-zero unless gate status is PASS")
	return cmd
}

func newFieldTrialVerifyCorpusCmd() *cobra.Command {
	var reportOut string

	cmd := &cobra.Command{
		Use:   "verify-corpus <corpus-dir>",
		Short: "Verify deterministic recall (>=16/20 known eligible cases), zero negative-control patches, and checked diffs across the validation corpus",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			manifest, err := fieldtrial.RunLocalCorpus(cmd.Context(), args[0], fieldtrial.RunOptions{
				Stage:      fieldtrial.StageBroad,
				TopPerRepo: 10,
			})
			if err != nil {
				return err
			}
			sc := fieldtrial.Evaluate(manifest)
			if reportOut != "" {
				if err := os.WriteFile(reportOut, []byte(fieldtrial.RenderMarkdown(sc)), 0o644); err != nil {
					return err
				}
			}

			fmt.Fprintf(cmd.OutOrStdout(), "Corpus verification (%s): repos=%d known_detected=%d/%d negative_controls_passed=%d/%d sampled_findings=%d\n",
				manifest.RuleSetVersion, len(manifest.Repositories), sc.KnownCasesDetected, sc.KnownCasesTotal,
				sc.NegativeControlsPassed, sc.NegativeControlsTotal, sc.FindingsSampled)

			var failures []string
			if sc.KnownCasesTotal < sc.Criteria.MinKnownCases {
				failures = append(failures, fmt.Sprintf("known cases sample %d < required %d", sc.KnownCasesTotal, sc.Criteria.MinKnownCases))
			}
			if sc.KnownCasesDetected < sc.Criteria.MinKnownDetected {
				failures = append(failures, fmt.Sprintf("known cases detected %d/%d < required %d", sc.KnownCasesDetected, sc.KnownCasesTotal, sc.Criteria.MinKnownDetected))
			}
			if sc.NegativeControlFailures > 0 {
				for _, nc := range manifest.NegativeControls {
					if !nc.Passed {
						failures = append(failures, fmt.Sprintf("negative control %s (%s) received unexpected patches: %v", nc.ID, nc.Repository, nc.UnexpectedRules))
					}
				}
			}
			if len(failures) > 0 {
				return fmt.Errorf("corpus verification failed: %s", strings.Join(failures, "; "))
			}
			return nil
		},
	}

	cmd.Flags().StringVar(&reportOut, "report-out", "", "Optional Markdown scorecard output path")
	return cmd
}
