package fieldtrial

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/trimci/trimci/internal/analyzer"
	"github.com/trimci/trimci/internal/domain"
	"github.com/trimci/trimci/internal/ghapp"
	"github.com/trimci/trimci/internal/guard"
	"github.com/trimci/trimci/internal/patcher"
)

// CorpusSpec describes a local multi-repository validation corpus (known cases + negative controls + telemetry).
type CorpusSpec struct {
	Name             string             `json:"name"`
	ReferenceTime    *time.Time         `json:"reference_time,omitempty"`
	Repositories     []CorpusRepoSpec   `json:"repositories"`
	KnownCases       []KnownCase        `json:"known_cases"`
	NegativeControls []NegativeControl  `json:"negative_controls"`
}

// CorpusRepoSpec describes one repository directory inside a local validation corpus.
type CorpusRepoSpec struct {
	Name          string               `json:"name"`
	Dir           string               `json:"dir"`
	SourceSHA     string               `json:"source_sha"`
	IsPrivate     bool                 `json:"is_private"`
	DefaultBranch string               `json:"default_branch"`
	RequiredChecks []string            `json:"required_checks,omitempty"`
	Runs          []domain.WorkflowRun `json:"runs,omitempty"`
	Jobs          []domain.WorkflowJob `json:"jobs,omitempty"`
	CacheEvents   []domain.CacheEvent  `json:"cache_events,omitempty"`
	CacheSnap     domain.CacheSnapshot `json:"cache_snapshot,omitempty"`
	ObservationDays int                `json:"observation_days,omitempty"`
}

// RunOptions configures read-only field trial sampling.
type RunOptions struct {
	Stage      CohortStage
	TopPerRepo int
	MaxRepos   int
}

// ExpectedRiskForRule maps a rule to its default operational risk rating for maintainer review.
func ExpectedRiskForRule(ruleID domain.RuleID) RiskLevel {
	switch ruleID {
	case domain.RuleMissingJobTimeout, domain.RuleArtifactRetentionBloat, domain.RuleMissingDepCache, domain.RuleMissingDockerGHACache:
		return RiskLow
	case domain.RuleConcurrencyCancel, domain.RuleDuplicatePushPRTrigger, domain.RuleMissingPathFilters, domain.RuleBrokenOrThrashingCache, domain.RuleShallowCheckoutOpt, domain.RuleCriticalPathParallelShard:
		return RiskMedium
	case domain.RuleMicroJobRoundingTax, domain.RuleMacOSWindowsOverkill, domain.RuleARM64RunnerArbitrage, domain.RuleOversizedRunnerRightsize:
		return RiskHigh
	default:
		return RiskMedium
	}
}

// ClassifyExcludedRuns identifies historical runs excluded from replay/evidence along with explicit reasons.
func ClassifyExcludedRuns(runs []domain.WorkflowRun, repoFullName string, now time.Time) []ExcludedRun {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	cutoff := now.Add(-14 * 24 * time.Hour)
	var out []ExcludedRun
	for _, r := range runs {
		var reason string
		switch {
		case r.IsForkPR:
			reason = "fork pull request excluded from cache/replay evidence"
		case r.RunAttempt > 1:
			reason = fmt.Sprintf("rerun attempt %d excluded to prevent skew", r.RunAttempt)
		case !r.CreatedAt.IsZero() && r.CreatedAt.Before(cutoff):
			reason = "outside 14-day observation window"
		case strings.EqualFold(r.Conclusion, "cancelled") && r.Event != "pull_request":
			reason = "cancelled non-PR run excluded"
		}
		if reason != "" {
			url := ""
			if repoFullName != "" && r.ID > 0 {
				url = fmt.Sprintf("https://github.com/%s/actions/runs/%d", repoFullName, r.ID)
			}
			out = append(out, ExcludedRun{
				RunID:  r.ID,
				Event:  r.Event,
				Reason: reason,
				URL:    url,
			})
		}
	}
	return out
}

// RunLocalCorpus executes a strictly read-only field trial over a CorpusSpec directory,
// evaluates every KnownCase and NegativeControl, and returns a frozen TrialManifest.
func RunLocalCorpus(ctx context.Context, corpusDir string, opts RunOptions) (*TrialManifest, error) {
	specPath := filepath.Join(corpusDir, "corpus.json")
	raw, err := os.ReadFile(specPath)
	if err != nil {
		return nil, fmt.Errorf("read corpus spec %s: %w", specPath, err)
	}
	var spec CorpusSpec
	if err := json.Unmarshal(raw, &spec); err != nil {
		return nil, fmt.Errorf("parse corpus spec: %w", err)
	}

	if opts.TopPerRepo <= 0 {
		opts.TopPerRepo = 5
	}
	stage := opts.Stage
	if stage == "" {
		switch {
		case len(spec.Repositories) <= 1:
			stage = StageSingle
		case len(spec.Repositories) <= 3:
			stage = StageThree
		default:
			stage = StageBroad
		}
	}

	ae := analyzer.NewDefaultEngine()
	pe := patcher.NewEngine(ae)
	now := resolveCorpusReferenceTime(&spec)

	manifest := &TrialManifest{
		RuleSetVersion: DefaultRuleSetVersion,
		RuleVersions:   FrozenRuleVersions(),
		Criteria:       FrozenScoringCriteria(),
		CohortStage:    stage,
		ReadOnly:       true,
		CreatedAt:      time.Now().UTC(),
	}
	manifest.CriteriaFreezeHash = manifest.ComputeFreezeHash()

	type detectedKey struct {
		repo     string
		workflow string
		rule     domain.RuleID
		jobID    string
	}
	detectedByKey := make(map[detectedKey]FindingRecord)
	detectedByRepoWorkflow := make(map[string][]domain.RuleID)

	repos := spec.Repositories
	if opts.MaxRepos > 0 && opts.MaxRepos < len(repos) {
		repos = repos[:opts.MaxRepos]
	}

	for idx, rSpec := range repos {
		repoDir := rSpec.Dir
		if !filepath.IsAbs(repoDir) {
			repoDir = filepath.Join(corpusDir, repoDir)
		}
		workflows, err := loadWorkflowsFromDir(repoDir)
		if err != nil {
			return nil, fmt.Errorf("load workflows for %s: %w", rSpec.Name, err)
		}
		defBranch := rSpec.DefaultBranch
		if defBranch == "" {
			defBranch = "main"
		}
		sha := rSpec.SourceSHA
		if sha == "" {
			sha = detectGitHEAD(repoDir)
		}
		if sha == "" {
			sha = fmt.Sprintf("fixture-%02d", idx+1)
		}
		obsDays := rSpec.ObservationDays
		if obsDays <= 0 {
			obsDays = 14
		}

		repoModel := domain.Repository{
			ID:            int64(idx + 1),
			FullName:      rSpec.Name,
			DefaultBranch: defBranch,
			IsPrivate:     rSpec.IsPrivate,
			RootLockfiles: detectRootLockfiles(repoDir),
			Config:        domain.DefaultRepoConfig(),
			Governance: domain.BranchGovernance{
				RequiredStatusChecks: rSpec.RequiredChecks,
			},
		}
		repoModel.Config.Mode = domain.ModeReadOnly

		excluded := ClassifyExcludedRuns(rSpec.Runs, rSpec.Name, now)
		var repoFindings []FindingRecord

		for _, wf := range workflows {
			wfRuns := filterRunsForWorkflow(rSpec.Runs, wf.Path)
			wfJobs := filterJobsForRuns(rSpec.Jobs, wfRuns)
			wfExcluded := ClassifyExcludedRuns(wfRuns, rSpec.Name, now)
			wfObsDays := obsDays
			if len(wfRuns) > 0 {
				var boundedDays int
				wfRuns, wfJobs, boundedDays = analyzer.BoundObservationWindow(wfRuns, wfJobs, now, wfObsDays)
				if boundedDays > 0 {
					wfObsDays = boundedDays
				}
			}

			found, aErr := ae.Analyze(ctx, &analyzer.AnalysisInput{
				Repo:              repoModel,
				Workflow:          wf,
				Runs:              wfRuns,
				Jobs:              wfJobs,
				CacheEvents:       rSpec.CacheEvents,
				CacheSnap:         rSpec.CacheSnap,
				ObservationDays:   wfObsDays,
				IncludeBelowFloor: true,
			})
			if aErr != nil {
				return nil, fmt.Errorf("analyze %s %s: %w", rSpec.Name, wf.Path, aErr)
			}

			for _, f := range found {
				pRes, pErr := pe.PatchAndVerify(ctx, repoModel, wf, f)
				hasDiff := pErr == nil && strings.TrimSpace(pRes.UnifiedDiff) != ""
				diffStr := ""
				if hasDiff {
					diffStr = guard.ScrubSecrets(pRes.UnifiedDiff)
				}
				links := buildEvidenceLinks(rSpec.Name, sha, wf.Path, f.Evidence.EvidenceRunIDs)
				rec := FindingRecord{
					ID:                   f.ID,
					Repository:           rSpec.Name,
					SourceSHA:            sha,
					WorkflowPath:         wf.Path,
					JobID:                f.JobID,
					RuleID:               f.RuleID,
					RuleVersion:          manifest.RuleVersions[f.RuleID],
					Title:                f.Title,
					EstMonthlySavingsUSD: f.EstMonthlySavingsUSD,
					EstMonthlyMinsSaved:  f.EstMonthlyMinsSaved,
					HasCheckedDiff:       hasDiff,
					UnifiedDiff:          diffStr,
					EvidenceLinks:        links,
					ExcludedRuns:         wfExcluded,
					ExpectedRisk:         ExpectedRiskForRule(f.RuleID),
					Verdict:              VerdictPending,
				}
				repoFindings = append(repoFindings, rec)

				// Index both exact (repo, workflow, rule, jobID) and workflow-level (jobID="") keys.
				exactKey := detectedKey{repo: rSpec.Name, workflow: wf.Path, rule: f.RuleID, jobID: strings.ToLower(strings.TrimSpace(f.JobID))}
				if _, exists := detectedByKey[exactKey]; !exists {
					detectedByKey[exactKey] = rec
				}
				anyJobKey := detectedKey{repo: rSpec.Name, workflow: wf.Path, rule: f.RuleID, jobID: ""}
				if _, exists := detectedByKey[anyJobKey]; !exists {
					detectedByKey[anyJobKey] = rec
				}
				if hasDiff {
					rwKey := rSpec.Name + "|" + wf.Path
					detectedByRepoWorkflow[rwKey] = append(detectedByRepoWorkflow[rwKey], f.RuleID)
				}
			}
		}

		sortFindingsForSampling(repoFindings)
		sampled := repoFindings
		if len(sampled) > opts.TopPerRepo {
			sampled = sampled[:opts.TopPerRepo]
		}
		for rank := range sampled {
			sampled[rank].RankInRepo = rank + 1
			manifest.Findings = append(manifest.Findings, sampled[rank])
		}

		manifest.Repositories = append(manifest.Repositories, RepoSample{
			Repository:      rSpec.Name,
			SourceSHA:       sha,
			WorkflowsTotal:  len(workflows),
			FindingsTotal:   len(repoFindings),
			FindingsSampled: len(sampled),
			ExcludedRuns:    excluded,
		})
	}

	// Evaluate KnownCases (separate missed-detection cohort, honoring JobID when specified).
	for _, kc := range spec.KnownCases {
		dk := detectedKey{
			repo:     kc.Repository,
			workflow: kc.WorkflowPath,
			rule:     kc.ExpectedRule,
			jobID:    strings.ToLower(strings.TrimSpace(kc.JobID)),
		}
		if rec, ok := detectedByKey[dk]; ok {
			kc.Detected = true
			kc.DetectedFindingID = rec.ID
			kc.HasCheckedDiff = rec.HasCheckedDiff
			if kc.SourceSHA == "" {
				kc.SourceSHA = rec.SourceSHA
			}
		}
		manifest.KnownCases = append(manifest.KnownCases, kc)
	}

	// Evaluate NegativeControls (workflows that must receive zero patches).
	for _, nc := range spec.NegativeControls {
		rwKey := nc.Repository + "|" + nc.WorkflowPath
		unexpected := detectedByRepoWorkflow[rwKey]
		nc.UnexpectedRules = unexpected
		nc.Passed = len(unexpected) == 0
		manifest.NegativeControls = append(manifest.NegativeControls, nc)
	}

	return manifest, nil
}

// RunGitHubRepos runs a strictly read-only field trial across 1 -> 3 -> 10-20 live GitHub repositories.
// It never writes branches, commits, issues, or PRs to GitHub.
func RunGitHubRepos(ctx context.Context, gw ghapp.GitHubGateway, repos []string, opts RunOptions) (*TrialManifest, error) {
	if opts.TopPerRepo <= 0 {
		opts.TopPerRepo = 5
	}
	stage := opts.Stage
	if stage == "" {
		switch {
		case len(repos) <= 1:
			stage = StageSingle
		case len(repos) <= 3:
			stage = StageThree
		default:
			stage = StageBroad
		}
	}
	ae := analyzer.NewDefaultEngine()
	pe := patcher.NewEngine(ae)
	now := time.Now().UTC()

	manifest := &TrialManifest{
		RuleSetVersion: DefaultRuleSetVersion,
		RuleVersions:   FrozenRuleVersions(),
		Criteria:       FrozenScoringCriteria(),
		CohortStage:    stage,
		ReadOnly:       true,
		CreatedAt:      now,
	}
	manifest.CriteriaFreezeHash = manifest.ComputeFreezeHash()

	for _, fullName := range repos {
		parts := strings.SplitN(strings.TrimSpace(fullName), "/", 2)
		if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
			return nil, fmt.Errorf("invalid repository slug %q (expected owner/repo)", fullName)
		}
		repo, workflows, err := gw.FetchRepositorySnapshot(ctx, 0, parts[0], parts[1])
		if err != nil {
			return nil, fmt.Errorf("fetch repo snapshot %s: %w", fullName, err)
		}
		repo.Config = domain.DefaultRepoConfig()
		repo.Config.Mode = domain.ModeReadOnly

		runs, jobs, cacheEvents, cacheSnap, _, err := gw.FetchRecentTelemetry(ctx, 0, repo, 35)
		if err != nil {
			return nil, fmt.Errorf("fetch telemetry %s: %w", fullName, err)
		}
		excluded := ClassifyExcludedRuns(runs, repo.FullName, now)
		boundedRuns, boundedJobs, obsDays := analyzer.BoundObservationWindow(runs, jobs, now, 14)

		sourceSHA := ""
		if len(workflows) > 0 && workflows[0].ContentSHA != "" {
			sourceSHA = workflows[0].ContentSHA
		}
		if sourceSHA == "" && len(boundedRuns) > 0 {
			sourceSHA = boundedRuns[0].HeadSHA
		}

		var repoFindings []FindingRecord
		for _, wf := range workflows {
			wfAllRuns := filterRunsForWorkflow(runs, wf.Path)
			wfExcluded := ClassifyExcludedRuns(wfAllRuns, repo.FullName, now)
			wfRuns := filterRunsForWorkflow(boundedRuns, wf.Path)
			wfJobs := filterJobsForRuns(boundedJobs, wfRuns)
			found, aErr := ae.Analyze(ctx, &analyzer.AnalysisInput{
				Repo:              repo,
				Workflow:          wf,
				Runs:              wfRuns,
				Jobs:              wfJobs,
				CacheEvents:       cacheEvents,
				CacheSnap:         cacheSnap,
				ObservationDays:   obsDays,
				IncludeBelowFloor: true,
			})
			if aErr != nil {
				continue
			}
			for _, f := range found {
				pRes, pErr := pe.PatchAndVerify(ctx, repo, wf, f)
				hasDiff := pErr == nil && strings.TrimSpace(pRes.UnifiedDiff) != ""
				diffStr := ""
				if hasDiff {
					diffStr = guard.ScrubSecrets(pRes.UnifiedDiff)
				}
				sha := wf.ContentSHA
				if sha == "" {
					sha = sourceSHA
				}
				repoFindings = append(repoFindings, FindingRecord{
					ID:                   f.ID,
					Repository:           repo.FullName,
					SourceSHA:            sha,
					WorkflowPath:         wf.Path,
					JobID:                f.JobID,
					RuleID:               f.RuleID,
					RuleVersion:          manifest.RuleVersions[f.RuleID],
					Title:                f.Title,
					EstMonthlySavingsUSD: f.EstMonthlySavingsUSD,
					EstMonthlyMinsSaved:  f.EstMonthlyMinsSaved,
					HasCheckedDiff:       hasDiff,
					UnifiedDiff:          diffStr,
					EvidenceLinks:        buildEvidenceLinks(repo.FullName, sha, wf.Path, f.Evidence.EvidenceRunIDs),
					ExcludedRuns:         wfExcluded,
					ExpectedRisk:         ExpectedRiskForRule(f.RuleID),
					Verdict:              VerdictPending,
				})
			}
		}

		sortFindingsForSampling(repoFindings)
		sampled := repoFindings
		if len(sampled) > opts.TopPerRepo {
			sampled = sampled[:opts.TopPerRepo]
		}
		for rank := range sampled {
			sampled[rank].RankInRepo = rank + 1
			manifest.Findings = append(manifest.Findings, sampled[rank])
		}
		manifest.Repositories = append(manifest.Repositories, RepoSample{
			Repository:      repo.FullName,
			SourceSHA:       sourceSHA,
			WorkflowsTotal:  len(workflows),
			FindingsTotal:   len(repoFindings),
			FindingsSampled: len(sampled),
			ExcludedRuns:    excluded,
		})
	}
	return manifest, nil
}

func resolveCorpusReferenceTime(spec *CorpusSpec) time.Time {
	if spec != nil && spec.ReferenceTime != nil && !spec.ReferenceTime.IsZero() {
		return spec.ReferenceTime.UTC()
	}
	var latest time.Time
	if spec != nil {
		for _, r := range spec.Repositories {
			for _, run := range r.Runs {
				ts := run.CompletedAt
				if ts.IsZero() {
					ts = run.CreatedAt
				}
				if ts.After(latest) {
					latest = ts
				}
			}
		}
	}
	if !latest.IsZero() {
		return latest.UTC().Add(time.Hour)
	}
	return time.Now().UTC()
}

func sortFindingsForSampling(findings []FindingRecord) {
	sort.SliceStable(findings, func(i, j int) bool {
		if findings[i].EstMonthlySavingsUSD != findings[j].EstMonthlySavingsUSD {
			return findings[i].EstMonthlySavingsUSD > findings[j].EstMonthlySavingsUSD
		}
		if findings[i].EstMonthlyMinsSaved != findings[j].EstMonthlyMinsSaved {
			return findings[i].EstMonthlyMinsSaved > findings[j].EstMonthlyMinsSaved
		}
		if findings[i].HasCheckedDiff != findings[j].HasCheckedDiff {
			return findings[i].HasCheckedDiff
		}
		if findings[i].WorkflowPath != findings[j].WorkflowPath {
			return findings[i].WorkflowPath < findings[j].WorkflowPath
		}
		if findings[i].RuleID != findings[j].RuleID {
			return findings[i].RuleID < findings[j].RuleID
		}
		return findings[i].JobID < findings[j].JobID
	})
}

func filterRunsForWorkflow(runs []domain.WorkflowRun, wfPath string) []domain.WorkflowRun {
	var out []domain.WorkflowRun
	for _, r := range runs {
		if r.WorkflowPath == "" || r.WorkflowPath == wfPath {
			out = append(out, r)
		}
	}
	return out
}

func filterJobsForRuns(jobs []domain.WorkflowJob, runs []domain.WorkflowRun) []domain.WorkflowJob {
	keep := make(map[int64]bool, len(runs))
	for _, r := range runs {
		keep[r.ID] = true
	}
	var out []domain.WorkflowJob
	for _, j := range jobs {
		if keep[j.RunID] {
			out = append(out, j)
		}
	}
	return out
}

func loadWorkflowsFromDir(repoDir string) ([]domain.WorkflowFile, error) {
	wfDir := filepath.Join(repoDir, ".github", "workflows")
	entries, err := os.ReadDir(wfDir)
	if err != nil {
		return nil, err
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	var out []domain.WorkflowFile
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		low := strings.ToLower(e.Name())
		if !strings.HasSuffix(low, ".yml") && !strings.HasSuffix(low, ".yaml") {
			continue
		}
		raw, rErr := os.ReadFile(filepath.Join(wfDir, e.Name()))
		if rErr != nil {
			return nil, rErr
		}
		out = append(out, domain.WorkflowFile{
			Path:    ".github/workflows/" + e.Name(),
			RawYAML: raw,
		})
	}
	return out, nil
}

func detectRootLockfiles(repoDir string) []string {
	candidates := []string{
		"package-lock.json", "pnpm-lock.yaml", "yarn.lock",
		"requirements.txt", "poetry.lock", "go.sum",
		"pom.xml", "build.gradle", "build.gradle.kts", "Cargo.lock",
	}
	var found []string
	for _, name := range candidates {
		if _, err := os.Stat(filepath.Join(repoDir, name)); err == nil {
			found = append(found, name)
		}
	}
	return found
}

func detectGitHEAD(dir string) string {
	cmd := exec.Command("git", "-C", dir, "rev-parse", "HEAD")
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func buildEvidenceLinks(repoFullName, sha, workflowPath string, runIDs []int64) []string {
	var links []string
	if repoFullName != "" && workflowPath != "" {
		ref := sha
		if ref == "" {
			ref = "HEAD"
		}
		links = append(links, fmt.Sprintf("https://github.com/%s/blob/%s/%s", repoFullName, ref, strings.TrimPrefix(workflowPath, "/")))
	}
	for _, id := range runIDs {
		if id > 0 && repoFullName != "" {
			links = append(links, fmt.Sprintf("https://github.com/%s/actions/runs/%d", repoFullName, id))
		}
	}
	return links
}
