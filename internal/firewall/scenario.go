package firewall

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strings"

	"github.com/rhysd/actionlint"
	"github.com/trimci/trimci/internal/apperr"
	"github.com/trimci/trimci/internal/astutil"
	"github.com/trimci/trimci/internal/domain"
	"github.com/trimci/trimci/internal/pricing"
)

// Scenario is an explicit list-price calculation, independent of any billing plan allowance.
type Scenario struct {
	MonthlyRuns   int  `json:"monthly_runs"`
	MinutesPerJob int  `json:"minutes_per_job"`
	Public        bool `json:"public"`
}

func (s *Scenario) Normalize() error {
	if s.MonthlyRuns == 0 {
		s.MonthlyRuns = 200
	}
	if s.MinutesPerJob == 0 {
		s.MinutesPerJob = 4
	}
	if s.MonthlyRuns < 1 || s.MonthlyRuns > 1000000 || s.MinutesPerJob < 1 || s.MinutesPerJob > 1440 {
		return apperr.New(apperr.CodeInvalidInput, "firewall.Scenario", "Use 1–1,000,000 runs per month and 1–1,440 billed minutes per job.")
	}
	return nil
}

type JobCost struct {
	Job        string  `json:"job"`
	Runner     string  `json:"runner"`
	Copies     int     `json:"copies"`
	Rate       float64 `json:"rate"`
	MonthlyUSD float64 `json:"monthly_usd"`
	Excluded   string  `json:"excluded,omitempty"`
}

type Projection struct {
	Jobs       []JobCost `json:"jobs"`
	MonthlyUSD float64   `json:"monthly_usd"`
	Partial    bool      `json:"partial"`
}

// ParseScenarioWorkflow rejects malformed baselines instead of pricing them as empty workflows.
func ParseScenarioWorkflow(ctx context.Context, path string, raw []byte) (*astutil.ParsedWorkflow, error) {
	pw, err := astutil.ParseWorkflow(ctx, path, raw)
	if err != nil {
		return nil, err
	}
	if len(pw.SyntaxErrors) > 0 {
		return nil, apperr.New(apperr.CodeValidationFailed, "firewall.ParseScenarioWorkflow", pw.SyntaxErrors[0].Error())
	}
	if len(pw.Workflow.Jobs) == 0 || len(pw.Workflow.Jobs) > 256 {
		return nil, apperr.New(apperr.CodeInvalidInput, "firewall.ParseScenarioWorkflow", "Provide a GitHub Actions workflow with 1–256 jobs.")
	}
	return pw, nil
}

func Project(ctx context.Context, pw *astutil.ParsedWorkflow, cfg domain.RepoConfig, s Scenario) Projection {
	var p Projection
	if pw == nil {
		return p
	}
	ids := make([]string, 0, len(pw.Workflow.Jobs))
	for id := range pw.Workflow.Jobs {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		job := pw.Workflow.Jobs[id]
		j := JobCost{Job: id, Copies: 1}
		switch {
		case job == nil || job.WorkflowCall != nil:
			j.Excluded = "Reusable workflow"
		case job.RunsOn == nil || job.RunsOn.LabelsExpr != nil || len(job.RunsOn.Labels) != 1 || job.RunsOn.Labels[0] == nil || job.RunsOn.Labels[0].ContainsExpression():
			j.Excluded = "Dynamic or grouped runner"
		default:
			j.Runner = job.RunsOn.Labels[0].Value
			j.Copies = matrixCopies(job)
			spec := pricing.ResolveRunnerSpec(ctx, []string{j.Runner}, !s.Public, cfg.CustomRunnerRatesPerMin)
			switch {
			case j.Copies == 0:
				j.Excluded = "Dynamic or complex matrix"
			case !spec.RateKnown:
				j.Excluded = "Unknown runner rate"
			default:
				j.Rate = spec.RatePerMinUSD
				j.MonthlyUSD = cents(float64(j.Copies*s.MinutesPerJob) * float64(s.MonthlyRuns) * j.Rate)
			}
		}
		p.Partial = p.Partial || j.Excluded != ""
		p.MonthlyUSD += j.MonthlyUSD
		p.Jobs = append(p.Jobs, j)
	}
	p.MonthlyUSD = cents(p.MonthlyUSD)
	return p
}

func cents(v float64) float64 { return math.Round(v*100) / 100 }

func matrixCopies(job *actionlint.Job) int {
	if job.Strategy == nil || job.Strategy.Matrix == nil {
		return 1
	}
	m := job.Strategy.Matrix
	if m.Expression != nil || m.Include != nil || m.Exclude != nil || len(m.Rows) == 0 {
		return 0
	}
	count := 1
	for _, axis := range m.Rows {
		if axis == nil || axis.Expression != nil || len(axis.Values) == 0 || len(axis.Values) > 256/count {
			return 0
		}
		count *= len(axis.Values)
	}
	return count
}

// PriceRunnerChange holds runtime constant. Other fixes need run history to price.
func (p Projection) PriceRunnerChange(ctx context.Context, s Scenario, f domain.Finding) float64 {
	if f.Patch.RecommendedRunner == "" {
		return 0
	}
	for _, j := range p.Jobs {
		if j.Job == f.JobID && j.Excluded == "" && j.Runner == f.Patch.CurrentRunner {
			next := pricing.ResolveRunnerSpec(ctx, []string{f.Patch.RecommendedRunner}, !s.Public, nil)
			if !next.RateKnown {
				return 0
			}
			return max(0, cents(float64(j.Copies*s.MinutesPerJob)*float64(s.MonthlyRuns)*(j.Rate-next.RatePerMinUSD)))
		}
	}
	return 0
}

type GuardrailReport struct {
	WorkflowPath    string     `json:"workflow_path"`
	HasCostIncrease bool       `json:"has_cost_increase"`
	MonthlyDeltaUSD float64    `json:"monthly_delta_usd"`
	Regressions     []string   `json:"regressions"`
	MarkdownComment string     `json:"markdown_comment"`
	Scenario        Scenario   `json:"scenario"`
	Before          Projection `json:"before"`
	After           Projection `json:"after"`
}

func EvaluateWorkflowPRDiff(ctx context.Context, repo domain.Repository, path string, beforeYAML, afterYAML []byte, monthlyRuns float64) (GuardrailReport, error) {
	if monthlyRuns == 0 {
		return compare(ctx, repo, path, beforeYAML, afterYAML, Scenario{Public: !repo.IsPrivate})
	}
	if math.IsNaN(monthlyRuns) || monthlyRuns < 1 || monthlyRuns > 1_000_000 {
		return GuardrailReport{}, apperr.New(apperr.CodeInvalidInput, "firewall.EvaluateWorkflowPRDiff", "Invalid monthly run count")
	}
	return Compare(ctx, repo, path, beforeYAML, afterYAML, Scenario{MonthlyRuns: int(math.Round(monthlyRuns)), Public: !repo.IsPrivate})
}

func Compare(ctx context.Context, repo domain.Repository, path string, beforeYAML, afterYAML []byte, s Scenario) (GuardrailReport, error) {
	if err := s.Normalize(); err != nil {
		return GuardrailReport{}, err
	}
	return compare(ctx, repo, path, beforeYAML, afterYAML, s)
}

// compare accepts an empty scenario for live PRs where cadence and duration are unknown.
func compare(ctx context.Context, repo domain.Repository, path string, beforeYAML, afterYAML []byte, s Scenario) (GuardrailReport, error) {
	after, err := ParseScenarioWorkflow(ctx, path, afterYAML)
	if err != nil {
		return GuardrailReport{}, apperr.Wrap(apperr.CodeInvalidInput, "firewall.Compare", "Check the proposed workflow", err)
	}
	var before *astutil.ParsedWorkflow
	if len(strings.TrimSpace(string(beforeYAML))) > 0 {
		before, err = ParseScenarioWorkflow(ctx, path, beforeYAML)
		if err != nil {
			return GuardrailReport{}, apperr.Wrap(apperr.CodeInvalidInput, "firewall.Compare", "Check the original workflow", err)
		}
	}
	rep := GuardrailReport{WorkflowPath: path, Scenario: s, Before: Project(ctx, before, repo.Config, s), After: Project(ctx, after, repo.Config, s)}
	if before != nil {
		if cancels(before.Workflow.Concurrency) && !cancels(after.Workflow.Concurrency) {
			rep.Regressions = append(rep.Regressions, "Removed concurrency cancellation. Superseded runs may continue.")
		}
		for _, event := range []string{"pull_request", "push"} {
			b, a := before.FindWebhookEvent(event), after.FindWebhookEvent(event)
			if b != nil && a != nil && hasFilter(b) && !hasFilter(a) {
				rep.Regressions = append(rep.Regressions, fmt.Sprintf("Removed paths filters on %s. More changes may trigger CI.", event))
			}
		}
		if !before.HasEvent("push") && after.HasEvent("push") && after.HasEvent("pull_request") {
			rep.Regressions = append(rep.Regressions, "Added push alongside pull_request. Check for duplicate builds on the same commit.")
		}
	}
	// Changes to triggers can affect cadence, but YAML alone cannot quantify by how much.
	if s.MonthlyRuns == 0 {
		rep.Before.Partial, rep.After.Partial = true, true
		rep.Regressions = append(rep.Regressions, jobChanges(rep.Before, rep.After)...)
	} else if !rep.Before.Partial && !rep.After.Partial {
		rep.MonthlyDeltaUSD = cents(rep.After.MonthlyUSD - rep.Before.MonthlyUSD)
		rep.HasCostIncrease = rep.MonthlyDeltaUSD > 0
		if rep.HasCostIncrease {
			rep.Regressions = append(rep.Regressions, fmt.Sprintf("Estimated runner cost increases from $%.2f to $%.2f per month.", rep.Before.MonthlyUSD, rep.After.MonthlyUSD))
		}
	}
	if len(rep.Regressions) > 0 {
		var b strings.Builder
		fmt.Fprintf(&b, "### TrimCI Cost Guardrail · %s\n\n", inlineCode(path))
		for _, risk := range rep.Regressions {
			fmt.Fprintf(&b, "- %s\n", risk)
		}
		if s.MonthlyRuns == 0 {
			b.WriteString("\nMonthly impact unknown. Measure run frequency and billed duration per job before estimating a cost change.\n")
		} else {
			if rep.Before.Partial || rep.After.Partial {
				b.WriteString("\nSome jobs could not be priced. No total is available.\n")
			}
			fmt.Fprintf(&b, "\n_Assumes %d runs/month and %d billed minutes per job, before allowances. Trigger changes are unpriced._\n", s.MonthlyRuns, s.MinutesPerJob)
		}
		rep.MarkdownComment = b.String()
	}
	return rep, nil
}

func inlineCode(path string) string {
	return "`" + strings.NewReplacer("`", "", "\n", " ", "\r", " ").Replace(path) + "`"
}
func cancels(c *actionlint.Concurrency) bool {
	return c != nil && c.CancelInProgress != nil && (c.CancelInProgress.Value || c.CancelInProgress.Expression != nil)
}
func hasFilter(e *actionlint.WebhookEvent) bool {
	return (e.Paths != nil && !e.Paths.IsEmpty()) || (e.PathsIgnore != nil && !e.PathsIgnore.IsEmpty())
}
