package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/trimci/trimci/internal/analyzer"
	"github.com/trimci/trimci/internal/astutil"
	"github.com/trimci/trimci/internal/domain"
	"github.com/trimci/trimci/internal/firewall"
	"github.com/trimci/trimci/internal/ghapp"
	"github.com/trimci/trimci/internal/guard"
	"github.com/trimci/trimci/internal/obs"
	"github.com/trimci/trimci/internal/patcher"
	"github.com/trimci/trimci/internal/probe"
	"github.com/trimci/trimci/internal/validation"
)

func main() {
	var traceLogs bool

	rootCmd := &cobra.Command{
		Use:   "trimci",
		Short: "TrimCI — Autonomous GitHub Actions FinOps & Surgical YAML Optimizer",
		PersistentPreRun: func(_ *cobra.Command, _ []string) {
			if traceLogs {
				obs.SetDefaultLogger(obs.NewJSONLogger(os.Stderr, slog.LevelDebug))
			} else {
				obs.SetDefaultLogger(obs.NewJSONLogger(os.Stderr, slog.LevelError))
			}
		},
	}
	rootCmd.PersistentFlags().BoolVar(&traceLogs, "trace-logs", false, "Emit Stripe-style JSON canonical function span logs to stderr")

	rootCmd.AddCommand(
		newAuditDirCmd(),
		newAuditGitHubCmd(),
		newGuardrailCmd(),
		newVerifyCmd(),
		newProbeSnippetCmd(),
		newFieldTrialCmd(),
		newEvalCmd(), newTrialCmd(), newReconcileCmd(), newMeasureCmd(), newRollbackCmd(),
	)

	if err := rootCmd.Execute(); err != nil {
		os.Exit(1)
	}
}

func newAuditDirCmd() *cobra.Command {
	var jsonOut bool
	var patchOutDir string

	cmd := &cobra.Command{
		Use:   "audit-dir [repo-path]",
		Short: "Audit a local repository's .github/workflows directory and generate verified YAML diffs",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			targetDir := "."
			if len(args) == 1 {
				targetDir = args[0]
			}
			ctx, reqID := obs.EnsureRequestID(cmd.Context())
			ctx, span := obs.StartSpan(ctx, "cli.auditDir", slog.String("dir", targetDir))
			var runErr error
			defer span.End(&runErr)

			repo, workflows, err := loadLocalRepository(targetDir)
			if err != nil {
				runErr = err
				return err
			}
			if len(workflows) == 0 {
				fmt.Fprintf(cmd.OutOrStdout(), "No .github/workflows/*.yml files found in %s\n", targetDir)
				return nil
			}

			ae := analyzer.NewDefaultEngine()
			pe := patcher.NewEngine(ae)
			var allFindings []domain.Finding

			for _, wf := range workflows {
				found, aErr := ae.Analyze(ctx, &analyzer.AnalysisInput{
					Repo:              repo,
					Workflow:          wf,
					IncludeBelowFloor: true,
				})
				if aErr != nil {
					fmt.Fprintf(cmd.ErrOrStderr(), "Warning: skipping %s (%v)\n", wf.Path, aErr)
					continue
				}
				for _, f := range found {
					pRes, pErr := pe.PatchAndVerify(ctx, repo, wf, f)
					if pErr != nil {
						continue
					}
					f.UnifiedDiffPreview = guard.ScrubSecrets(pRes.UnifiedDiff)
					f.PatchedYAML = pRes.PatchedYAML
					allFindings = append(allFindings, f)

					if patchOutDir != "" {
						_ = os.MkdirAll(patchOutDir, 0o755)
						patchName := fmt.Sprintf("%s_%s.patch", strings.TrimSuffix(filepath.Base(wf.Path), filepath.Ext(wf.Path)), strings.ToLower(string(f.RuleID)))
						_ = os.WriteFile(filepath.Join(patchOutDir, patchName), []byte(pRes.UnifiedDiff), 0o644)
					}
				}
			}

			renderAuditOutput(cmd, reqID, repo.FullName, len(workflows), 0, allFindings, validation.Repository(ctx, repo, workflows).Checks, jsonOut)
			return nil
		},
	}

	cmd.Flags().BoolVar(&jsonOut, "json", false, "Output structured JSON report")
	cmd.Flags().StringVar(&patchOutDir, "patch-out-dir", "", "Optional directory to write standalone .patch files for git apply")
	return cmd
}

func newAuditGitHubCmd() *cobra.Command {
	var token string
	var jsonOut bool

	cmd := &cobra.Command{
		Use:   "audit-github <owner/repo>",
		Short: "Run a live 14-day runtime-telemetry & workflow audit against any GitHub repository",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			parts := strings.SplitN(strings.TrimSpace(args[0]), "/", 2)
			if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
				return fmt.Errorf("expected <owner/repo>, got %q", args[0])
			}
			if token == "" {
				token = os.Getenv("GITHUB_TOKEN")
			}

			ctx, reqID := obs.EnsureRequestID(cmd.Context())
			ctx, span := obs.StartSpan(ctx, "cli.auditGitHub", slog.String("repo", args[0]))
			var runErr error
			defer span.End(&runErr)

			gw := ghapp.NewLiveGitHubGateway(ghapp.LiveGatewayConfig{
				PersonalToken: token,
			})
			orch := ghapp.NewOrchestrator(nil, gw, nil, nil, nil)
			res, err := orch.SyncAndAuditRepository(ctx, 0, parts[0], parts[1], true)
			if err != nil {
				runErr = err
				return err
			}

			renderAuditOutput(cmd, reqID, res.Repo.FullName, -1, 14, res.Findings, res.Checks, jsonOut)
			return nil
		},
	}

	cmd.Flags().StringVar(&token, "token", "", "GitHub Personal Access Token (defaults to $GITHUB_TOKEN; optional for public repos)")
	cmd.Flags().BoolVar(&jsonOut, "json", false, "Output structured JSON report")
	return cmd
}

func newGuardrailCmd() *cobra.Command {
	var monthlyRuns float64
	var failOnIncrease bool

	cmd := &cobra.Command{
		Use:   "guardrail <before.yml> <after.yml>",
		Short: "Compare two workflow revisions and detect monthly CI cost regressions",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, _ := obs.EnsureRequestID(cmd.Context())
			beforeBytes, err := os.ReadFile(args[0])
			if err != nil {
				return err
			}
			afterBytes, err := os.ReadFile(args[1])
			if err != nil {
				return err
			}

			repo := domain.Repository{FullName: "local/repo", IsPrivate: true, Config: domain.DefaultRepoConfig()}
			rep, gErr := firewall.EvaluateWorkflowPRDiff(ctx, repo, args[1], beforeBytes, afterBytes, monthlyRuns)
			if gErr != nil {
				return gErr
			}
			if rep.Before.Partial || rep.After.Partial {
				fmt.Fprintln(cmd.OutOrStdout(), rep.MarkdownComment)
				fmt.Fprintln(cmd.OutOrStdout(), "Monthly cost impact unknown.")
				return nil
			}
			if !rep.HasCostIncrease {
				fmt.Fprintf(cmd.OutOrStdout(), "No projected increase ($%.2f/month at %d runs and %d minutes per job).\n", rep.MonthlyDeltaUSD, rep.Scenario.MonthlyRuns, rep.Scenario.MinutesPerJob)
				return nil
			}
			fmt.Fprintln(cmd.OutOrStdout(), rep.MarkdownComment)
			if failOnIncrease {
				return fmt.Errorf("cost guardrail blocked PR (+$%.2f/mo)", rep.MonthlyDeltaUSD)
			}
			return nil
		},
	}

	cmd.Flags().Float64Var(&monthlyRuns, "monthly-runs", 0, "Expected monthly workflow runs for cost projection")
	cmd.Flags().BoolVar(&failOnIncrease, "fail-on-increase", false, "Exit non-zero if monthly CI spend increases")
	return cmd
}

func newVerifyCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "verify <workflow.yml>",
		Short: "Run actionlint schema/expression check, mvdan/sh Bash AST parse, and security audit",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, _ := obs.EnsureRequestID(cmd.Context())
			raw, err := os.ReadFile(args[0])
			if err != nil {
				return err
			}
			pw, pErr := astutil.ParseWorkflow(ctx, args[0], raw)
			if pErr != nil {
				return pErr
			}
			sec := astutil.ScanSecurityFindings(pw)
			secrets := guard.ScanHardcodedSecrets(raw)
			if len(pw.LintErrors) == 0 && len(sec) == 0 && len(secrets) == 0 {
				fmt.Fprintf(cmd.OutOrStdout(), "✅ %s passed actionlint, mvdan/sh AST, and security/secret checks (0 issues)\n", args[0])
				return nil
			}
			for _, le := range pw.LintErrors {
				fmt.Fprintf(cmd.OutOrStdout(), "❌ [lint:%s] line %d: %s\n", le.Kind, le.Line, le.Message)
			}
			for _, sf := range sec {
				fmt.Fprintf(cmd.OutOrStdout(), "🛡️ [security:%s] job %q: %s\n", sf.Rule, sf.JobID, sf.Detail)
			}
			for _, sd := range secrets {
				fmt.Fprintf(cmd.OutOrStdout(), "🔑 [secret:%s] line %d: hardcoded credential detected (value redacted)\n", sd.Kind, sd.Line)
			}
			return fmt.Errorf("verification found %d lint, %d security, and %d secret issues", len(pw.LintErrors), len(sec), len(secrets))
		},
	}
}

func newProbeSnippetCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "probe-snippet",
		Short: "Generate the opt-in Tier-2 zero-egress runner CPU/RAM telemetry YAML steps",
		Args:  cobra.NoArgs,
		Run: func(cmd *cobra.Command, _ []string) {
			fmt.Fprint(cmd.OutOrStdout(), probe.GenerateZeroEgressProbeStepsYAML())
		},
	}
}

func loadLocalRepository(rootDir string) (domain.Repository, []domain.WorkflowFile, error) {
	absRoot, err := filepath.Abs(rootDir)
	if err != nil {
		return domain.Repository{}, nil, err
	}
	repo := domain.Repository{
		ID:            1,
		FullName:      "local/" + filepath.Base(absRoot),
		DefaultBranch: "main",
		IsPrivate:     true,
		Config:        domain.DefaultRepoConfig(),
	}

	lockCandidates := []string{
		"package-lock.json", "npm-shrinkwrap.json", "pnpm-lock.yaml", "yarn.lock", "bun.lock",
		"requirements.txt", "poetry.lock", "uv.lock", "go.sum", "Cargo.lock",
	}
	for _, lf := range lockCandidates {
		if _, stErr := os.Stat(filepath.Join(absRoot, lf)); stErr == nil {
			repo.RootLockfiles = append(repo.RootLockfiles, lf)
		}
	}
	if info, stErr := os.Stat(filepath.Join(absRoot, ".yarn", "cache")); stErr == nil && info.IsDir() {
		repo.HasYarnZeroInstall = true
	}
	if rawCfg, cErr := os.ReadFile(filepath.Join(absRoot, ".trimci.yml")); cErr == nil {
		if parsed, pErr := domain.ParseRepoConfig(rawCfg); pErr == nil {
			repo.Config = parsed
		}
	}

	wfDir := filepath.Join(absRoot, ".github", "workflows")
	entries, dErr := os.ReadDir(wfDir)
	if dErr != nil {
		if os.IsNotExist(dErr) {
			return repo, nil, nil
		}
		return domain.Repository{}, nil, dErr
	}

	var workflows []domain.WorkflowFile
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		ext := strings.ToLower(filepath.Ext(e.Name()))
		if ext != ".yml" && ext != ".yaml" {
			continue
		}
		raw, rErr := os.ReadFile(filepath.Join(wfDir, e.Name()))
		if rErr != nil {
			continue
		}
		workflows = append(workflows, domain.WorkflowFile{
			ID:      obs.NewID("wf"),
			RepoID:  repo.ID,
			Path:    filepath.ToSlash(filepath.Join(".github", "workflows", e.Name())),
			RawYAML: raw,
		})
	}
	if raw, err := os.ReadFile(filepath.Join(wfDir, "actions.lock")); err == nil {
		ghapp.AttachActionLocks(workflows, raw)
	}
	return repo, workflows, nil
}

func renderAuditOutput(cmd *cobra.Command, reqID, repoName string, wfCount, obsDays int, findings []domain.Finding, checks []validation.Check, asJSON bool) {
	var totalUSD float64
	var totalMins int
	for _, f := range findings {
		totalUSD += f.EstMonthlySavingsUSD
		totalMins += f.EstMonthlyMinsSaved
	}

	if asJSON {
		enc := json.NewEncoder(cmd.OutOrStdout())
		enc.SetIndent("", "  ")
		_ = enc.Encode(map[string]any{
			"request_id":                reqID,
			"repository":                repoName,
			"total_monthly_savings_usd": totalUSD,
			"total_monthly_mins_saved":  totalMins,
			"validation_checks":         checks,
			"findings_count":            len(findings),
			"findings":                  findings,
		})
		return
	}

	out := cmd.OutOrStdout()
	fmt.Fprintf(out, "========================================================================\n")
	fmt.Fprintf(out, "⚡ TrimCI Audit Report — %s (Request ID: %s)\n", repoName, reqID)
	if wfCount >= 0 {
		fmt.Fprintf(out, "   Scanned %d workflow file(s) · Found %d checked patch(es)\n", wfCount, len(findings))
	} else {
		fmt.Fprintf(out, "   Scanned up to %d days of sampled GitHub Actions runs · Found %d finding(s)\n", obsDays, len(findings))
	}
	if obsDays == 0 {
		fmt.Fprintln(out, "   Static review. Run history is needed to estimate monthly savings.")
	} else {
		fmt.Fprintf(out, "   Estimated savings $%.2f/mo (%d billed mins/mo). Estimates may overlap.\n", totalUSD, totalMins)
	}
	fmt.Fprintf(out, "========================================================================\n\n")

	for _, check := range checks {
		if check.Status == "pass" {
			continue
		}
		fmt.Fprintf(out, "[%s] %s\n", check.Status, check.Title)
		for _, loc := range check.Locations {
			fmt.Fprintf(out, "    %s", loc.Path)
			if loc.Line > 0 {
				fmt.Fprintf(out, ":%d", loc.Line)
			}
			fmt.Fprintln(out, " "+loc.Job)
		}
		fmt.Fprintf(out, "    %s\n    %s\n\n", check.Detail, check.Verify)
	}
	if len(findings) == 0 {
		fmt.Fprintln(out, "No patch passed the checks for the available workflows and run history.")
		return
	}

	for idx, f := range findings {
		impact := "unpriced"
		if f.EstMonthlySavingsUSD > 0 || f.EstMonthlyMinsSaved > 0 {
			impact = fmt.Sprintf("estimated $%.2f/mo, %d min/mo", f.EstMonthlySavingsUSD, f.EstMonthlyMinsSaved)
		}
		fmt.Fprintf(out, "[%d] %s  (%s, %s confidence)\n", idx+1, f.Title, impact, f.Confidence)
		fmt.Fprintf(out, "    Rule:     %s\n", f.RuleID)
		fmt.Fprintf(out, "    Workflow: %s\n", f.WorkflowPath)
		fmt.Fprintf(out, "    Why:      %s\n", f.Rationale)
		if replay := f.Evidence.Replay; replay != nil && replay.Overlaps > 0 {
			fmt.Fprintf(out, "    %d overlapping runs in %d PR samples, %d seconds of observed runner overlap.\n", replay.Overlaps, replay.EligibleRuns, replay.Seconds)
			if replay.RoundedMinutes != nil {
				fmt.Fprintf(out, "    Immediate cancellation could avoid up to %d rounded minutes in this sample.\n", *replay.RoundedMinutes)
			} else {
				fmt.Fprintln(out, "    Manual review required.", replay.ReviewReason)
			}
		}
		if f.UnifiedDiffPreview != "" {
			fmt.Fprintln(out, "    Proposed diff after static checks")
			for _, line := range strings.Split(strings.TrimSuffix(f.UnifiedDiffPreview, "\n"), "\n") {
				fmt.Fprintf(out, "      %s\n", line)
			}
		}
		fmt.Fprintln(out)
	}
}

var _ = context.Background
