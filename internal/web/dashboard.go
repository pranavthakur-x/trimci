package web

import (
	"encoding/json"
	"io"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/trimci/trimci/internal/apperr"
	"github.com/trimci/trimci/internal/domain"
	"github.com/trimci/trimci/internal/firewall"
	"github.com/trimci/trimci/internal/guard"
	"github.com/trimci/trimci/internal/obs"
	"github.com/trimci/trimci/internal/store"
	"github.com/trimci/trimci/internal/validation"
)

type usageDay struct {
	Date            string  `json:"date"`
	JobCount        int     `json:"job_count"`
	Minutes         int     `json:"minutes"`
	Cost            float64 `json:"cost"`
	UnknownRateJobs int     `json:"unknown_rate_jobs"`
}

func recentUsage(now time.Time, jobs []domain.WorkflowJob) []usageDay {
	start := now.UTC().Truncate(24*time.Hour).AddDate(0, 0, -13)
	days := make([]usageDay, 14)
	for i := range days {
		days[i].Date = start.AddDate(0, 0, i).Format(time.DateOnly)
	}
	for _, job := range jobs {
		if job.StartedAt.Before(start) || job.StartedAt.After(now) || job.BilledMinutes <= 0 {
			continue
		}
		day := &days[int(job.StartedAt.Sub(start).Hours()/24)]
		day.JobCount++
		day.Minutes += job.BilledMinutes
		if job.RateKnown {
			day.Cost += job.EstimatedCostUSD
		} else {
			day.UnknownRateJobs++
		}
	}
	for i := range days {
		days[i].Cost = math.Round(days[i].Cost*1000) / 1000
	}
	return days
}

// repoSnapshotView enriches a Repository with its latest 10 GB cache cliff telemetry for the UI.
type repoSnapshotView struct {
	EvidenceRepoID   string            `json:"evidence_repo_id,omitempty"`
	WorkflowCount    *int              `json:"workflow_count,omitempty"`
	Usage            []usageDay        `json:"usage"`
	Repository       domain.Repository `json:"repository"`
	CacheActiveGB    float64           `json:"cache_active_gb"`
	CacheUsagePct    float64           `json:"cache_usage_pct"`
	CacheEntryCount  int               `json:"cache_entry_count"`
	NearTenGBCliff   bool              `json:"near_ten_gb_cliff"`
	DetectedStacks   []string          `json:"detected_stacks,omitempty"`
	ValidationChecks []validationCheck `json:"validation_checks,omitempty"`
}

// dashboardResponse is the rich JSON state consumed by the interactive Control Plane UI.
type dashboardResponse struct {
	SharedDependencies []validation.Shared      `json:"shared_dependencies,omitempty"`
	RequestID          string                   `json:"request_id"`
	RealizedMonthlyUSD float64                  `json:"realized_monthly_usd"`
	PendingMonthlyUSD  float64                  `json:"pending_monthly_usd"`
	PendingMinsSaved   int                      `json:"pending_mins_saved"`
	RepoCount          int                      `json:"repo_count"`
	DraftPRCount       int                      `json:"draft_pr_count"`
	ReadyPRCount       int                      `json:"ready_pr_count"`
	MergedPRCount      int                      `json:"merged_pr_count"`
	Repositories       []repoSnapshotView       `json:"repositories"`
	Findings           []domain.Finding         `json:"findings"`
	PRs                []domain.OptimizationPR  `json:"prs"`
	RealizedSavings    []domain.RealizedSavings `json:"realized_savings"`
	SlackDigestPreview string                   `json:"slack_digest_preview"`
}

func (s *Server) buildDashboardSnapshot(r *http.Request) dashboardResponse {
	ctx := r.Context()
	st := s.activeStore()
	active, activeErr := s.teamAccess(r)
	resp := dashboardResponse{
		RequestID:       obs.RequestID(ctx),
		Repositories:    []repoSnapshotView{},
		Findings:        []domain.Finding{},
		PRs:             []domain.OptimizationPR{},
		RealizedSavings: []domain.RealizedSavings{},
	}

	repos, _ := st.ListRepositories(ctx)
	visible := make(map[int64]bool, len(repos))
	filtered := repos[:0]
	for _, repo := range repos {
		if activeErr != nil || !repo.IsEnabled || !s.repoInTeam(ctx, active.ID, repo.ID) {
			continue
		}
		filtered = append(filtered, repo)
		visible[repo.ID] = true
	}
	repos = filtered
	resp.RepoCount = len(repos)
	references := make(map[int64][]validation.Reference, len(repos))
	const tenGB = 10.0 * 1024 * 1024 * 1024
	now := time.Now().UTC()
	for _, r := range repos {
		rv := repoSnapshotView{Repository: r}
		if s.cfg.EvidenceWorkspaces[active.ID] && r.InstallationID > 0 {
			rv.EvidenceRepoID = strconv.FormatInt(r.ID, 10)
		}
		if files, err := st.ListWorkflowFiles(ctx, r.ID); err == nil {
			count := len(files)
			rv.WorkflowCount = &count
			report := validation.Repository(ctx, r, files)
			rv.DetectedStacks, rv.ValidationChecks = report.Stacks, report.Checks
			if r.BackfillStatus != "scanning" {
				references[r.ID] = report.References
			}
		}
		if jobs, err := st.ListWorkflowJobs(ctx, r.ID, now.AddDate(0, 0, -14)); err == nil {
			rv.Usage = recentUsage(now, jobs)
		}
		if snap, ok, _ := st.LatestCacheSnapshot(ctx, r.ID); ok {
			rv.CacheActiveGB = math.Round((float64(snap.ActiveSizeBytes)/(1024*1024*1024))*100) / 100
			rv.CacheUsagePct = math.Min(100, math.Round((float64(snap.ActiveSizeBytes)/tenGB)*1000)/10)
			rv.CacheEntryCount = snap.ActiveCount
			rv.NearTenGBCliff = snap.NearTenGBCliff()
		}
		resp.Repositories = append(resp.Repositories, rv)
	}

	resp.SharedDependencies = validation.Compare(references)
	findings, _ := st.ListAllFindings(ctx)
	for _, f := range findings {
		if visible[f.RepoID] {
			resp.Findings = append(resp.Findings, reviewFinding(f))
		}
	}
	for _, f := range resp.Findings {
		if f.Status == domain.FindingOpen || f.Status == domain.FindingPRCreated {
			resp.PendingMonthlyUSD += f.EstMonthlySavingsUSD
			resp.PendingMinsSaved += f.EstMonthlyMinsSaved
		}
	}
	resp.PendingMonthlyUSD = math.Round(resp.PendingMonthlyUSD*100) / 100

	prs, _ := st.ListAllOptimizationPRs(ctx)
	for _, pr := range prs {
		if visible[pr.RepoID] {
			resp.PRs = append(resp.PRs, pr)
		}
	}
	for _, pr := range resp.PRs {
		switch pr.State {
		case domain.PRStateDraft:
			resp.DraftPRCount++
		case domain.PRStateOpenReady:
			resp.ReadyPRCount++
		case domain.PRStateMerged:
			resp.MergedPRCount++
		}
	}

	realized, _ := st.ListRealizedSavings(ctx)
	for _, rs := range realized {
		if visible[rs.RepoID] {
			resp.RealizedSavings = append(resp.RealizedSavings, rs)
		}
	}
	for _, rs := range resp.RealizedSavings {
		resp.RealizedMonthlyUSD += rs.RealizedMonthlyUSD
	}
	resp.RealizedMonthlyUSD = math.Round(resp.RealizedMonthlyUSD*100) / 100

	return resp
}

func (s *Server) activeStore() store.Store {
	if s.cfg.Store != nil {
		return s.cfg.Store
	}
	return s.fallbackStore
}

// Old cancellation forecasts counted events that the PR edit cannot stop.
// Never pass those numbers, stale diffs or historical advice to the UI or model.
func reviewFinding(f domain.Finding) domain.Finding {
	if f.RuleID != domain.RuleConcurrencyCancel {
		return f
	}
	f.EstMonthlySavingsUSD, f.EstMonthlyMinsSaved, f.EstPRLatencySavedSec = 0, 0, 0
	if f.Evidence.Replay == nil {
		f.Evidence = domain.Evidence{Summary: "Run another audit to check for overlapping pull requests."}
		f.Title = "Review overlapping PR runs"
		f.Rationale = f.Evidence.Summary
		f.UnifiedDiffPreview = ""
	} else {
		// Copy before redacting: memory-store findings may share this pointer.
		replay := *f.Evidence.Replay
		f.Evidence.Replay = &replay
		if replay.Overlaps > 0 && !replay.HistoryChecked {
			if replay.ReviewReason != "" {
				replay.ReviewReason += " "
			}
			replay.ReviewReason += "Run another audit to review the historical jobs before considering cancellation."
		}
		if replay.ReviewReason != "" || (f.RepoID > 0 && replay.Overlaps == 0) {
			replay.RoundedMinutes = nil
			f.UnifiedDiffPreview = ""
		}
	}
	return f
}

func (s *Server) handleAPIDashboard(w http.ResponseWriter, r *http.Request) {
	if _, err := s.teamAccess(r); err != nil {
		teamError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, s.buildDashboardSnapshot(r))
}

func (s *Server) handleAPIFindingAction(w http.ResponseWriter, r *http.Request) {
	if !guard.VerifySameOriginBrowserPOST(r) {
		writeAppError(w, apperr.New(apperr.CodeForbidden, "web.handleAPIFindingAction", "cross-origin POST rejected"))
		return
	}
	active, ok := s.teamProcessing(w, r)
	if !ok {
		return
	}
	var req struct {
		FindingID string `json:"finding_id"`
		Action    string `json:"action"`
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, 64*1024))
	if err != nil || json.Unmarshal(raw, &req) != nil || strings.TrimSpace(req.FindingID) == "" {
		writeAppError(w, apperr.New(apperr.CodeInvalidInput, "web.handleAPIFindingAction", "invalid action payload"))
		return
	}

	ctx := r.Context()
	st := s.activeStore()
	f, fErr := st.GetFinding(ctx, req.FindingID)
	if fErr != nil {
		writeAppError(w, fErr)
		return
	}

	repo, repoErr := st.GetRepository(ctx, f.RepoID)
	if repoErr != nil || !repo.IsEnabled || !s.repoInTeam(ctx, active.ID, repo.ID) {
		writeAppError(w, apperr.New(apperr.CodeForbidden, "web.handleAPIFindingAction", "you cannot change that repository"))
		return
	}
	now := time.Now().UTC()
	switch req.Action {
	case "snooze_30d":
		until := now.Add(30 * 24 * time.Hour)
		_ = st.UpdateFindingStatus(ctx, f.ID, domain.FindingSnoozed, &until)

	case "ignore":
		_ = st.UpdateFindingStatus(ctx, f.ID, domain.FindingIgnored, nil)

	case "reopen":
		_ = st.UpdateFindingStatus(ctx, f.ID, domain.FindingOpen, nil)

	default:
		writeAppError(w, apperr.New(apperr.CodeInvalidInput, "web.handleAPIFindingAction", "unsupported action: "+req.Action))
		return
	}

	writeJSON(w, http.StatusOK, s.buildDashboardSnapshot(r))
}

// handleAPIFirewallEvaluate runs Shift-Left PR Cost Guardrail (`firewall.EvaluateWorkflowPRDiff`) interactively.
func (s *Server) handleAPIFirewallEvaluate(w http.ResponseWriter, r *http.Request) {
	if !guard.VerifySameOriginBrowserPOST(r) {
		writeAppError(w, apperr.New(apperr.CodeForbidden, "web.compare", "Cross-origin request rejected."))
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	if !s.ipLimiter.Allow(guard.ExtractClientIP(r), time.Now().UTC()) {
		w.Header().Set("Retry-After", "1")
		writeAppError(w, apperr.New(apperr.CodeRateLimited, "web.handleAPIFirewallEvaluate", "per-IP rate limit exceeded"))
		return
	}
	var req struct {
		BeforeYAML string `json:"before_yaml"`
		AfterYAML  string `json:"after_yaml"`
		firewall.Scenario
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, 2*1024*1024))
	if err != nil || json.Unmarshal(raw, &req) != nil {
		writeAppError(w, apperr.New(apperr.CodeInvalidInput, "web.handleAPIFirewallEvaluate", "invalid JSON body"))
		return
	}
	active, ok := s.teamProcessing(w, r)
	if !ok {
		return
	}
	if _, err := firewall.ParseScenarioWorkflow(r.Context(), ".github/workflows/ci.yml", []byte(req.AfterYAML)); err != nil {
		writeAppError(w, err)
		return
	}
	if strings.TrimSpace(req.BeforeYAML) != "" {
		if _, err := firewall.ParseScenarioWorkflow(r.Context(), ".github/workflows/ci.yml", []byte(req.BeforeYAML)); err != nil {
			writeAppError(w, err)
			return
		}
	}
	if err := req.Normalize(); err != nil {
		writeAppError(w, err)
		return
	}
	refund, ok := s.chargeTeam(w, r, active, 1)
	if !ok {
		return
	}
	repo := domain.Repository{
		ID:        1,
		FullName:  "preview/pr-guardrail",
		IsPrivate: true,
		Config:    domain.DefaultRepoConfig(),
	}
	rep, gErr := firewall.Compare(r.Context(), repo, ".github/workflows/ci.yml", []byte(req.BeforeYAML), []byte(req.AfterYAML), req.Scenario)
	if gErr != nil {
		if refund != nil {
			refund()
		}
		writeAppError(w, gErr)
		return
	}
	writeJSON(w, http.StatusOK, rep)
}
