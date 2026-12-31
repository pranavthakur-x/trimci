package web

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/trimci/trimci/internal/analyzer"
	"github.com/trimci/trimci/internal/apperr"
	"github.com/trimci/trimci/internal/assist"
	"github.com/trimci/trimci/internal/astutil"
	"github.com/trimci/trimci/internal/domain"
	"github.com/trimci/trimci/internal/firewall"
	"github.com/trimci/trimci/internal/guard"
	"github.com/trimci/trimci/internal/obs"
	"github.com/trimci/trimci/internal/validation"
)

type workflowRequest struct {
	IncludePatches bool   `json:"include_patches"`
	Path           string `json:"path"`
	YAML           string `json:"yaml"`
	AI             bool   `json:"ai_review"`
	Model          string `json:"model"`
	firewall.Scenario
}

var workflowName = regexp.MustCompile(`^(\.github/workflows/)?[a-zA-Z0-9_ .-]{1,180}\.ya?ml$`)

func (s *Server) handleAPIAnalyzeYAML(w http.ResponseWriter, r *http.Request) {
	if !guard.VerifySameOriginBrowserPOST(r) {
		writeAppError(w, apperr.New(apperr.CodeForbidden, "web.review", "Cross-origin request rejected."))
		return
	}
	if !s.ipLimiter.Allow(guard.ExtractClientIP(r), time.Now().UTC()) {
		w.Header().Set("Retry-After", "1")
		writeAppError(w, apperr.New(apperr.CodeRateLimited, "web.review", "Too many reviews. Try again in a moment."))
		return
	}
	var req workflowRequest
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 2<<20))
	if err != nil || json.Unmarshal(raw, &req) != nil {
		writeAppError(w, apperr.New(apperr.CodeInvalidInput, "web.review", "Provide a workflow under 2 MB."))
		return
	}
	if req.Path == "" {
		req.Path = ".github/workflows/ci.yml"
	}
	if !workflowName.MatchString(req.Path) || len(req.YAML) > 256<<10 {
		writeAppError(w, apperr.New(apperr.CodeInvalidInput, "web.review", "Choose a .yml or .yaml workflow up to 256 KB."))
		return
	}
	if err = req.Normalize(); err != nil {
		writeAppError(w, err)
		return
	}
	if req.AI {
		user, ok := s.requireUser(w, r)
		if !ok {
			return
		}
		if !s.assistClient().Enabled() {
			writeAppError(w, apperr.New(apperr.CodeInvalidInput, "web.review", "AI review is not configured."))
			return
		}
		if !s.aiLimiter.Allow(user.Login, time.Now()) {
			writeAppError(w, apperr.New(apperr.CodeRateLimited, "web.review", "AI review limit reached. Try again in a minute."))
			return
		}
	}
	active, ok := s.teamProcessing(w, r)
	if !ok {
		return
	}
	if _, err := firewall.ParseScenarioWorkflow(r.Context(), req.Path, []byte(req.YAML)); err != nil {
		writeAppError(w, err)
		return
	}
	refund, ok := s.chargeTeam(w, r, active, 1)
	if !ok {
		return
	}
	report, err := s.reviewYAML(r.Context(), req)
	if err != nil {
		if refund != nil {
			refund()
		}
		writeAppError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, report)
}

type reviewReport struct {
	ValidationChecks []validation.Check      `json:"validation_checks,omitempty"`
	DetectedStacks   []string                `json:"detected_stacks,omitempty"`
	Patches          map[string]string       `json:"patches,omitempty"`
	RequestID        string                  `json:"request_id"`
	Findings         []domain.Finding        `json:"findings"`
	SecretWarnings   []guard.SecretDetection `json:"secret_warnings"`
	Diagnostics      []string                `json:"diagnostics"`
	Projection       firewall.Projection     `json:"projection"`
	Scenario         firewall.Scenario       `json:"scenario"`
	AI               *assist.Review          `json:"ai_review,omitempty"`
	AINotice         string                  `json:"ai_notice,omitempty"`
	Withheld         int                     `json:"withheld"`
}

func (s *Server) reviewYAML(ctx context.Context, req workflowRequest) (reviewReport, error) {
	wf := domain.WorkflowFile{Path: req.Path, RawYAML: []byte(req.YAML)}
	repo := domain.Repository{ID: 1, FullName: "preview/repo", DefaultBranch: "main", IsPrivate: !req.Public, Config: domain.DefaultRepoConfig()}
	pw, err := firewall.ParseScenarioWorkflow(ctx, wf.Path, wf.RawYAML)
	if err != nil {
		return reviewReport{}, err
	}
	report := reviewReport{
		RequestID: obs.RequestID(ctx), Scenario: req.Scenario, Findings: []domain.Finding{},
		SecretWarnings: guard.ScanHardcodedSecrets(wf.RawYAML),
		Projection:     firewall.Project(ctx, pw, repo.Config, req.Scenario),
	}
	signals := validation.Workflow(pw, repo)
	report.DetectedStacks, report.ValidationChecks = signals.Stacks, signals.Checks
	hasSecrets := len(report.SecretWarnings) > 0 || guard.ScrubSecrets(req.YAML) != req.YAML
	if req.IncludePatches && !hasSecrets {
		report.Patches = make(map[string]string)
	}
	for _, e := range pw.LintErrors[:min(len(pw.LintErrors), 10)] {
		report.Diagnostics = append(report.Diagnostics, guard.ScrubSecretsAndPII(e.Error()))
	}
	for _, e := range astutil.ScanSecurityFindings(pw) {
		report.Diagnostics = append(report.Diagnostics, guard.ScrubSecretsAndPII(e.Rule+" · "+e.Detail))
	}
	findings, err := s.cfg.Analyzer.Analyze(ctx, &analyzer.AnalysisInput{Repo: repo, Workflow: wf, Parsed: pw, IncludeBelowFloor: true})
	if err != nil {
		return reviewReport{}, err
	}
	// Bound analyzer replays on the public endpoint. Report any omitted suggestions.
	for i, f := range findings {
		if i >= 24 {
			report.Withheld += len(findings) - i
			break
		}
		if ctx.Err() != nil {
			return reviewReport{}, ctx.Err()
		}
		patch, err := s.cfg.Patcher.PatchAndVerify(ctx, repo, wf, f)
		if err != nil {
			report.Withheld++
			continue
		}
		if report.Patches != nil {
			report.Patches[f.ID] = string(patch.PatchedYAML)
		}
		if !hasSecrets {
			f.UnifiedDiffPreview = guard.ScrubSecrets(patch.UnifiedDiff)
		}
		f.EstMonthlySavingsUSD = report.Projection.PriceRunnerChange(ctx, req.Scenario, f)
		f.EstMonthlyMinsSaved = 0
		f.EstPRLatencySavedSec = 0
		// A paste has neither measured runtime nor sampled run evidence.
		f.Evidence = domain.Evidence{Summary: "Static workflow analysis"}
		f.Patch = domain.PatchSpec{RuleID: f.RuleID}
		report.Findings = append(report.Findings, f)
	}
	if req.AI {
		if hasSecrets {
			report.AINotice = "AI review skipped. Remove the detected credentials and run the review again."
		} else {
			client := s.assistClient()
			if m := strings.TrimSpace(req.Model); m != "" && aiModelIDRE.MatchString(m) {
				client.Model = m
			}
			var known []string
			for _, chk := range signals.Checks {
				if chk.Status != "pass" {
					known = append(known, chk.ID)
				}
			}
			if result, err := client.ReviewWorkflow(ctx, pw, nil, report.Findings, known...); err == nil {
				report.AI = &result
			} else {
				report.AINotice = "AI review was unavailable. The findings below come from local checks."
			}
		}
	}
	// Strip credential-shaped literals from workflow-derived labels.
	for i := range report.Findings {
		f := &report.Findings[i]
		f.WorkflowPath = guard.ScrubSecrets(f.WorkflowPath)
		f.Title = guard.ScrubSecrets(f.Title)
		f.Rationale = guard.ScrubSecrets(f.Rationale)
		f.JobID = guard.ScrubSecrets(f.JobID)
	}
	for i := range report.Projection.Jobs {
		j := &report.Projection.Jobs[i]
		j.Job = guard.ScrubSecrets(j.Job)
		j.Runner = guard.ScrubSecrets(j.Runner)
	}
	return report, nil
}

func (s *Server) analyzeAndPatchRawYAML(ctx context.Context, path string, raw []byte) ([]domain.Finding, error) {
	req := workflowRequest{YAML: string(raw), Path: strings.TrimSpace(path)}
	if err := req.Normalize(); err != nil {
		return nil, err
	}
	report, err := s.reviewYAML(ctx, req)
	return report.Findings, err
}
