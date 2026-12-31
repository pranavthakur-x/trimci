package analyzer_test

import (
	"context"
	"testing"
	"time"

	"github.com/trimci/trimci/internal/analyzer"
	"github.com/trimci/trimci/internal/domain"
)

func TestAnalyzer_HappyPathsAcrossWave1AndWave2Rules(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	eng := analyzer.NewDefaultEngine()

	// Workflow exhibiting:
	// 1. Missing concurrency cancellation (with real superseded PR runs)
	// 2. Duplicate push + pull_request trigger (with real duplicate SHA runs)
	// 3. Missing path filters on docs-only PRs (WITH Required Status Check -> must trigger UseInternalPathFilter=true!)
	// 4. Uncached setup-node npm ci
	// 5. Broken volatile cache key (`github.sha`) + matrix collision
	// 6. Uncached docker/build-push-action (with >6GB cache snapshot -> must pick mode=min!)
	// 7. macOS overkill on OS-agnostic lint job
	// 8. Larger 8-core x64 ARM64 arbitrage + Tier-2 probe underutilization right-size
	bloatedYAML := []byte(`
name: Full Pipeline
on:
  push:
  pull_request:

jobs:
  lint:
    runs-on: macos-latest
    steps:
      - uses: actions/checkout@v4
      - uses: actions/setup-node@v4
        with:
          node-version: 22
      - run: |
          npm ci
          npx eslint .

  matrix-test:
    runs-on: ubuntu-latest-8-cores
    strategy:
      matrix:
        node: [20, 22]
    steps:
      - uses: actions/checkout@v4
      - uses: actions/cache@v4
        with:
          path: ~/.npm
          key: npm-${{ github.sha }}
      - run: npm test

  container:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
      - uses: docker/build-push-action@v6
        with:
          context: .
          push: false
`)

	t0 := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	runs := []domain.WorkflowRun{
		// Superseded PR #10 runs + docs-only run + duplicate push/PR on sha-dup
		{ID: 1, Event: "pull_request", PRNumber: 10, HeadBranch: "feat-1", HeadSHA: "sha-1", ChangedFiles: []string{"README.md", "docs/guide.md"}, CreatedAt: t0, CompletedAt: t0.Add(8 * time.Minute)},
		{ID: 2, Event: "pull_request", PRNumber: 10, HeadBranch: "feat-1", HeadSHA: "sha-dup", ChangedFiles: []string{"src/app.ts"}, CreatedAt: t0.Add(2 * time.Minute), CompletedAt: t0.Add(10 * time.Minute)},
		{ID: 3, Event: "push", HeadBranch: "feat-1", HeadSHA: "sha-dup", CreatedAt: t0.Add(2 * time.Minute), CompletedAt: t0.Add(10 * time.Minute)},
	}

	for i := range runs {
		runs[i].RepoID = 777
		runs[i].RunAttempt = 1
		runs[i].WorkflowID = 33
	}
	probeLow := &domain.ProbeMetrics{PeakCPUPct: 15.0, P95CPUPct: 11.0, PeakRAMMB: 1400, TotalRAMMB: 32768}
	jobs := []domain.WorkflowJob{
		{ID: 11, RunID: 1, Name: "lint", RunnerLabels: []string{"macos-latest"}, StartedAt: t0, CompletedAt: t0.Add(5 * time.Minute)},
		{ID: 12, RunID: 1, Name: "matrix-test (20)", RunnerLabels: []string{"ubuntu-latest-8-cores"}, StartedAt: t0, CompletedAt: t0.Add(8 * time.Minute), Probe: probeLow},
		{ID: 21, RunID: 2, Name: "lint", RunnerLabels: []string{"macos-latest"}, StartedAt: t0.Add(2 * time.Minute), CompletedAt: t0.Add(7 * time.Minute)},
		{ID: 22, RunID: 2, Name: "matrix-test (20)", RunnerLabels: []string{"ubuntu-latest-8-cores"}, StartedAt: t0.Add(2 * time.Minute), CompletedAt: t0.Add(10 * time.Minute), Probe: probeLow},
		{ID: 31, RunID: 3, Name: "lint", RunnerLabels: []string{"macos-latest"}, StartedAt: t0.Add(2 * time.Minute), CompletedAt: t0.Add(7 * time.Minute)},
		{ID: 32, RunID: 3, Name: "matrix-test (20)", RunnerLabels: []string{"ubuntu-latest-8-cores"}, StartedAt: t0.Add(2 * time.Minute), CompletedAt: t0.Add(10 * time.Minute), Probe: probeLow},
		{ID: 33, RunID: 3, Name: "container", RunnerLabels: []string{"ubuntu-latest"}, StartedAt: t0.Add(2 * time.Minute), CompletedAt: t0.Add(9 * time.Minute)},
	}

	for i := range jobs {
		jobs[i].RepoID = 777
		jobs[i].RunAttempt = 1
		jobs[i].WorkflowID = 33
	}
	in := &analyzer.AnalysisInput{
		Repo: domain.Repository{
			ID:            777,
			FullName:      "acme/monorepo",
			DefaultBranch: "main",
			IsPrivate:     true,
			RootLockfiles: []string{"package-lock.json"},
			Governance: domain.BranchGovernance{
				RequiredStatusChecks: []string{"lint"}, // Triggers Edge Case #1 guard!
				MergeQueueEnabled:    true,
			},
			Config: domain.DefaultRepoConfig(),
		},
		Workflow: domain.WorkflowFile{
			Path:    ".github/workflows/ci.yml",
			RawYAML: bloatedYAML,
		},
		Runs: runs,
		Jobs: jobs,
		CacheSnap: domain.CacheSnapshot{
			ActiveSizeBytes: 8_900_000_000, // 8.9 GB -> near 10 GB cliff!
		},
		ObservationDays:   14,
		IncludeBelowFloor: true,
	}

	findings, err := eng.Analyze(ctx, in)
	if err != nil {
		t.Fatalf("unexpected analyze error: %v", err)
	}

	byRule := make(map[domain.RuleID]domain.Finding)
	for _, f := range findings {
		byRule[f.RuleID] = f
	}

	wantRules := []domain.RuleID{
		domain.RuleConcurrencyCancel,
		domain.RuleDuplicatePushPRTrigger,
		domain.RuleMissingPathFilters,
		domain.RuleMissingDepCache,
		domain.RuleBrokenOrThrashingCache,
		domain.RuleMissingDockerGHACache,
		domain.RuleMacOSWindowsOverkill,
		domain.RuleARM64RunnerArbitrage,
		domain.RuleOversizedRunnerRightsize,
	}
	for _, r := range wantRules {
		if _, ok := byRule[r]; !ok {
			t.Errorf("expected rule %s to fire, but it was missing; fired=%v", r, keysOf(byRule))
		}
	}

	if r := byRule[domain.RuleConcurrencyCancel].Evidence.Replay; r == nil || r.ReviewReason == "" || r.RoundedMinutes != nil || r.Overlaps != 1 {
		t.Fatalf("mixed triggers require manual review: %+v", r)
	}
	// Verify Edge Case #1 Guard: Required status check "lint" forced UseInternalPathFilter = true!
	if !byRule[domain.RuleMissingPathFilters].Patch.UseInternalPathFilter {
		t.Fatalf("EDGE CASE #1 FAILED: expected UseInternalPathFilter=true when job is a Required Status Check")
	}

	// Verify Edge Case #6 Guard: 8.9 GB cache snapshot forced Docker cache mode=min and Read-Only PR cache!
	if byRule[domain.RuleMissingDockerGHACache].Patch.Params["cache_mode"] != "min" {
		t.Fatalf("EDGE CASE #6 FAILED: expected Docker cache mode=min near 10GB cliff")
	}
	if !byRule[domain.RuleBrokenOrThrashingCache].Patch.UseReadOnlyPRCache {
		t.Fatalf("EDGE CASE #6 FAILED: expected UseReadOnlyPRCache=true near 10GB cliff")
	}
}

func TestAnalyzer_AllCriticalSafetyEdgeCaseGuardsBlockFalsePositives(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	eng := analyzer.NewDefaultEngine()

	// Guard Test 1: Terraform deploy workflow MUST NEVER get concurrency cancel-in-progress!
	tfYAML := []byte(`
name: Terraform Prod
on:
  pull_request:
jobs:
  apply:
    runs-on: ubuntu-latest
    environment: production
    steps:
      - uses: actions/checkout@v4
      - run: terraform apply -auto-approve
`)
	f1, err := eng.Analyze(ctx, &analyzer.AnalysisInput{
		Repo:              domain.Repository{ID: 1, IsPrivate: true, Config: domain.DefaultRepoConfig()},
		Workflow:          domain.WorkflowFile{Path: ".github/workflows/tf.yml", RawYAML: tfYAML},
		IncludeBelowFloor: true,
	})
	if err != nil {
		t.Fatalf("tf analyze error: %v", err)
	}
	for _, f := range f1 {
		if f.RuleID == domain.RuleConcurrencyCancel {
			t.Fatalf("EDGE CASE #3 FAILED: proposed concurrency cancel on Terraform deploy workflow!")
		}
	}

	// Guard Test 2: pull_request_target + pnpm installed AFTER setup-node + TURBO_TOKEN + macOS running real xcodebuild!
	guardedYAML := []byte(`
name: Complex Guarded
on:
  pull_request_target:
env:
  TURBO_TOKEN: ${{ secrets.TURBO_TOKEN }}
jobs:
  ios:
    runs-on: macos-latest
    steps:
      - uses: actions/checkout@v4
      - run: xcodebuild -scheme MyApp build
  bad-pnpm-order:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
      - uses: actions/setup-node@v4
        with:
          node-version: 22
      - uses: pnpm/action-setup@v4
      - run: pnpm install
`)
	f2, err := eng.Analyze(ctx, &analyzer.AnalysisInput{
		Repo:              domain.Repository{ID: 2, IsPrivate: true, RootLockfiles: []string{"pnpm-lock.yaml"}, Config: domain.DefaultRepoConfig()},
		Workflow:          domain.WorkflowFile{Path: ".github/workflows/ios.yml", RawYAML: guardedYAML},
		IncludeBelowFloor: true,
	})
	if err != nil {
		t.Fatalf("guarded analyze error: %v", err)
	}
	for _, f := range f2 {
		if f.RuleID == domain.RuleMissingDepCache || f.RuleID == domain.RuleMacOSWindowsOverkill {
			t.Fatalf("SAFETY GUARD FAILED: unexpectedly triggered %s on pull_request_target / xcodebuild / bad pnpm order", f.RuleID)
		}
	}

	// Guard Test 3: Fork PR cache misses MUST be excluded from cache hit-rate penalties!
	cleanCacheYAML := []byte(`
name: OSS CI
on:
  push:
    branches: [main]
  pull_request:
jobs:
  test:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
      - uses: actions/cache@v4
        with:
          path: ~/.npm
          key: ${{ runner.os }}-npm-${{ hashFiles('**/package-lock.json') }}
          restore-keys: |
            ${{ runner.os }}-npm-
      - run: npm test
`)
	t0 := time.Now().Add(-24 * time.Hour)
	runs := []domain.WorkflowRun{
		{ID: 500, Event: "pull_request", IsForkPR: true, CreatedAt: t0, CompletedAt: t0.Add(3 * time.Minute)},
	}
	jobs := []domain.WorkflowJob{
		{ID: 501, RunID: 500, Name: "test", IsForkPR: true, RunnerLabels: []string{"ubuntu-latest"}, StartedAt: t0, CompletedAt: t0.Add(3 * time.Minute)},
	}
	// 10 cache misses all belonging to Fork Job 501 -> must be ignored!
	var forkCacheEvents []domain.CacheEvent
	for i := 0; i < 10; i++ {
		forkCacheEvents = append(forkCacheEvents, domain.CacheEvent{JobID: 501, Outcome: domain.CacheMiss})
	}
	f3, err := eng.Analyze(ctx, &analyzer.AnalysisInput{
		Repo:              domain.Repository{ID: 3, IsPrivate: false, Config: domain.DefaultRepoConfig()},
		Workflow:          domain.WorkflowFile{Path: ".github/workflows/oss.yml", RawYAML: cleanCacheYAML},
		Runs:              runs,
		Jobs:              jobs,
		CacheEvents:       forkCacheEvents,
		IncludeBelowFloor: true,
	})
	if err != nil {
		t.Fatalf("fork test error: %v", err)
	}
	for _, f := range f3 {
		if f.RuleID == domain.RuleBrokenOrThrashingCache {
			t.Fatalf("EDGE CASE #16 FAILED: fork PR cache misses falsely penalized repo cache hit rate!")
		}
	}
}

func TestBoundObservationWindow_UsesActualSpan(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	runs := []domain.WorkflowRun{
		{ID: 1, CreatedAt: now.Add(-2 * 24 * time.Hour)},
		{ID: 2, CreatedAt: now.Add(-40 * 24 * time.Hour)},
	}
	jobs := []domain.WorkflowJob{{ID: 11, RunID: 1}, {ID: 22, RunID: 2}}
	keptRuns, keptJobs, days := analyzer.BoundObservationWindow(runs, jobs, now, 14)
	if len(keptRuns) != 1 || keptRuns[0].ID != 1 {
		t.Fatalf("expected only the recent run, got %+v", keptRuns)
	}
	if len(keptJobs) != 1 || keptJobs[0].RunID != 1 {
		t.Fatalf("expected jobs for kept runs only, got %+v", keptJobs)
	}
	if days != 3 {
		t.Fatalf("expected a 3-day span for a run 2 days ago, got %d", days)
	}
}

func keysOf(m map[domain.RuleID]domain.Finding) []domain.RuleID {
	var out []domain.RuleID
	for k := range m {
		out = append(out, k)
	}
	return out
}

func TestSetupGoDefaultCacheDoesNotGenerateSavings(t *testing.T) {
	for _, input := range []string{"", "        with:\n          cache: false\n"} {
		raw := "on: pull_request\njobs:\n  test:\n    runs-on: ubuntu-latest\n    steps:\n      - uses: actions/setup-go@v5\n" + input + "      - run: go test ./...\n"
		findings, err := analyzer.NewDefaultEngine().Analyze(t.Context(), &analyzer.AnalysisInput{Workflow: domain.WorkflowFile{Path: "ci.yml", RawYAML: []byte(raw)}, IncludeBelowFloor: true})
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range findings {
			if f.RuleID == domain.RuleMissingDepCache {
				t.Fatalf("redundant patch %+v", f)
			}
		}
	}
}
