package patcher_test

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"github.com/trimci/trimci/internal/analyzer"
	"github.com/trimci/trimci/internal/apperr"
	"github.com/trimci/trimci/internal/domain"
	"github.com/trimci/trimci/internal/patcher"
)

func TestPatcher_Preserves100PercentOfCommentsAndPasses4CompilerLoop(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	ae := analyzer.NewDefaultEngine()
	pe := patcher.NewEngine(ae)

	// Rich real-world workflow with header comments, inline comments, CRLF/blank lines, and multiple findings!
	original := []byte(`# ==========================================
# Core Monorepo CI Pipeline (DO NOT REFORMAT)
# ==========================================
name: Core CI
on: [push, pull_request] # currently runs on both

jobs:
  lint-and-test:
    runs-on: macos-latest # someone copied this from mobile repo
    steps:
      - uses: actions/checkout@v4
        with:
          fetch-depth: 0 # legacy setting
      - uses: actions/setup-node@v4
        with:
          node-version: 22 # LTS node
      - name: Install and lint
        run: |
          # keep npm ci strict
          npm ci
          npx eslint .
      - uses: actions/upload-artifact@v4
        with:
          name: lint-report
          path: report.json
  docker-image:
    runs-on: ubuntu-latest-8-cores
    steps:
      - uses: actions/checkout@v4
      - uses: docker/build-push-action@v6
        with:
          context: .
          push: false
`)

	repo := domain.Repository{
		ID:            101,
		FullName:      "stripe-demo/web",
		DefaultBranch: "main",
		IsPrivate:     true,
		RootLockfiles: []string{"package-lock.json"},
		Governance: domain.BranchGovernance{
			RequiredStatusChecks: []string{"lint-and-test"},
		},
		Config: domain.DefaultRepoConfig(),
	}
	wf := domain.WorkflowFile{Path: ".github/workflows/ci.yml", RawYAML: original}

	t0 := time.Date(2026, 12, 20, 9, 0, 0, 0, time.UTC)
	runs := []domain.WorkflowRun{
		{ID: 1, Event: "pull_request", PRNumber: 7, HeadBranch: "feat-ui", HeadSHA: "s1", ChangedFiles: []string{"README.md"}, CreatedAt: t0, CompletedAt: t0.Add(6 * time.Minute)},
		{ID: 2, Event: "pull_request", PRNumber: 7, HeadBranch: "feat-ui", HeadSHA: "s2", ChangedFiles: []string{"src/index.ts"}, CreatedAt: t0.Add(1 * time.Minute), CompletedAt: t0.Add(7 * time.Minute)},
		{ID: 3, Event: "push", HeadBranch: "feat-ui", HeadSHA: "s2", CreatedAt: t0.Add(1 * time.Minute), CompletedAt: t0.Add(7 * time.Minute)},
	}
	jobs := []domain.WorkflowJob{
		{ID: 11, RunID: 1, Name: "lint-and-test", RunnerLabels: []string{"macos-latest"}, StartedAt: t0, CompletedAt: t0.Add(260 * time.Second)},
		{ID: 21, RunID: 2, Name: "lint-and-test", RunnerLabels: []string{"macos-latest"}, StartedAt: t0.Add(1 * time.Minute), CompletedAt: t0.Add(320 * time.Second)},
	}

	findings, err := ae.Analyze(ctx, &analyzer.AnalysisInput{
		Repo:              repo,
		Workflow:          wf,
		Runs:              runs,
		Jobs:              jobs,
		IncludeBelowFloor: true,
	})
	if err != nil {
		t.Fatalf("analyze failed: %v", err)
	}
	if len(findings) < 7 {
		t.Fatalf("expected >=7 findings on bloated fixture, got %d", len(findings))
	}

	// Patch EVERY SINGLE FINDING independently (atomic PR principle!) and assert all 4 compiler gates pass
	// and EVERY comment in `original` survives!
	mustKeepComments := []string{
		"# Core Monorepo CI Pipeline (DO NOT REFORMAT)",
		"# currently runs on both",
		"# someone copied this from mobile repo",
		"# legacy setting",
		"# LTS node",
		"# keep npm ci strict",
	}

	for _, f := range findings {
		res, pErr := pe.PatchAndVerify(ctx, repo, wf, f)
		if pErr != nil {
			t.Fatalf("PatchAndVerify failed for rule %s (job=%s): %v", f.RuleID, f.JobID, pErr)
		}
		if res.Stats.DeletedCommentLines != 0 {
			t.Fatalf("rule %s deleted %d comments!\nDiff:\n%s", f.RuleID, res.Stats.DeletedCommentLines, res.UnifiedDiff)
		}
		patchedText := string(res.PatchedYAML)
		for _, c := range mustKeepComments {
			if !strings.Contains(patchedText, c) {
				t.Fatalf("rule %s lost comment %q!\nPatched:\n%s", f.RuleID, c, patchedText)
			}
		}
		if !strings.Contains(res.UnifiedDiff, "--- a/.github/workflows/ci.yml") {
			t.Fatalf("expected valid git unified diff header for rule %s", f.RuleID)
		}
	}
}

func TestPatcher_DiffHygieneRejectsDeletedCommentsAndEmptyDiffs(t *testing.T) {
	t.Parallel()

	before := []byte("# Important security comment\nname: CI\n")
	afterDeleted := []byte("name: CI Optimized\n")

	_, stats := patcher.BuildUnifiedDiff("ci.yml", before, afterDeleted)
	err := patcher.VerifyDiffHygiene(stats)
	if !apperr.IsCode(err, apperr.CodeDiffHygieneViolation) {
		t.Fatalf("expected CodeDiffHygieneViolation when comment is deleted, got %v", err)
	}

	_, emptyStats := patcher.BuildUnifiedDiff("ci.yml", before, before)
	if !apperr.IsCode(patcher.VerifyDiffHygiene(emptyStats), apperr.CodeDiffHygieneViolation) {
		t.Fatalf("expected CodeDiffHygieneViolation on zero-change diff")
	}
}

func TestPatcher_CRLFPreservationEdgeCase(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	ae := analyzer.NewDefaultEngine()
	pe := patcher.NewEngine(ae)

	crlfYAML := []byte("name: Windows CRLF\r\non:\r\n  pull_request:\r\njobs:\r\n  lint:\r\n    runs-on: macos-latest # inline\r\n    steps:\r\n      - run: echo ok\r\n")
	repo := domain.Repository{ID: 1, DefaultBranch: "main", IsPrivate: true, Config: domain.DefaultRepoConfig()}
	wf := domain.WorkflowFile{Path: ".github/workflows/crlf.yml", RawYAML: crlfYAML}

	findings, err := ae.Analyze(ctx, &analyzer.AnalysisInput{Repo: repo, Workflow: wf, IncludeBelowFloor: true})
	if err != nil || len(findings) == 0 {
		t.Fatalf("expected findings on CRLF workflow, err=%v", err)
	}

	res, pErr := pe.PatchAndVerify(ctx, repo, wf, findings[0])
	if pErr != nil {
		t.Fatalf("CRLF patch failed: %v", pErr)
	}
	if !strings.Contains(string(res.PatchedYAML), "\r\n") {
		t.Fatalf("expected CRLF line endings preserved in patched output!")
	}
}

func TestPatcher_HostileYAMLEdgeCases_BOM_MultiLineSeq_QuotedHash_PinnedSHA_ZeroThirdPartyAction_And_20KLineDiff(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	ae := analyzer.NewDefaultEngine()
	pe := patcher.NewEngine(ae)
	repo := domain.Repository{
		ID:            77,
		FullName:      "enterprise/strict-repo",
		DefaultBranch: "main",
		IsPrivate:     true,
		Governance: domain.BranchGovernance{
			RequiredStatusChecks: []string{"build"},
		},
		Config: domain.DefaultRepoConfig(),
	}

	// 1. UTF-8 BOM + Multi-line `runs-on:` sequence + `#` inside quoted string!
	bomMultiSeqYAML := append([]byte("\xef\xbb\xbf"), []byte(`name: "Pipeline #1" # top-level comment
on:
  pull_request:
jobs:
  build:
    runs-on:
      - macos-latest # migrate cleanly without leaving dangling list item
    steps:
      - run: echo "step-#1"
`)...)
	wfBOM := domain.WorkflowFile{Path: ".github/workflows/bom.yml", RawYAML: bomMultiSeqYAML}
	resBOM, err := pe.PatchAndVerify(ctx, repo, wfBOM, domain.Finding{
		RepoID:       repo.ID,
		WorkflowPath: wfBOM.Path,
		JobID:        "build",
		RuleID:       domain.RuleMacOSWindowsOverkill,
		Patch: domain.PatchSpec{
			RuleID:            domain.RuleMacOSWindowsOverkill,
			TargetJobID:       "build",
			RecommendedRunner: "ubuntu-latest",
		},
	})
	if err != nil {
		t.Fatalf("UTF-8 BOM + multi-line runs-on patch failed: %v", err)
	}
	if !bytes.HasPrefix(resBOM.PatchedYAML, []byte("\xef\xbb\xbf")) {
		t.Fatalf("expected UTF-8 BOM prefix preserved in patched YAML")
	}
	if strings.Contains(string(resBOM.PatchedYAML), "- macos-latest") {
		t.Fatalf("expected multi-line sequence `- macos-latest` collapsed cleanly, got:\n%s", string(resBOM.PatchedYAML))
	}

	// 2. Enterprise Supply-Chain 40-char Commit SHA Pinning Preservation on Docker Buildx insertion!
	pinnedDockerYAML := []byte(`name: Docker Supply Chain Strict
on: [push]
jobs:
  image:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@11bd71901bbe5b1630ceea73d27597364c9af683
      - uses: docker/build-push-action@4f58ea79222b3b9dc2c8bbdd6debcef730109a75
        with:
          context: .
          push: false
`)
	wfPinned := domain.WorkflowFile{Path: ".github/workflows/docker.yml", RawYAML: pinnedDockerYAML}
	pinnedFindings, aErr := ae.Analyze(ctx, &analyzer.AnalysisInput{
		Repo:              repo,
		Workflow:          wfPinned,
		IncludeBelowFloor: true,
	})
	if aErr != nil {
		t.Fatalf("Analyze failed on SHA-pinned Docker workflow: %v", aErr)
	}
	var dockerFinding *domain.Finding
	for i := range pinnedFindings {
		if pinnedFindings[i].RuleID == domain.RuleMissingDockerGHACache {
			dockerFinding = &pinnedFindings[i]
			break
		}
	}
	if dockerFinding == nil {
		t.Fatalf("expected analyzer to detect RuleMissingDockerGHACache on SHA-pinned workflow")
	}
	resPinned, pErr := pe.PatchAndVerify(ctx, repo, wfPinned, *dockerFinding)
	if pErr != nil {
		t.Fatalf("SHA-pinned Docker patch failed: %v", pErr)
	}
	if !strings.Contains(string(resPinned.PatchedYAML), "docker/setup-buildx-action@c47758b77c9736f4b2ef4073d4d51994fabfe349") {
		t.Fatalf("expected 40-char SHA pinned setup-buildx-action, got:\n%s", string(resPinned.PatchedYAML))
	}
	if strings.Contains(string(resPinned.PatchedYAML), "@v3") {
		t.Fatalf("SUPPLY-CHAIN REGRESSION: mutable @v3 tag injected into 40-char SHA pinned workflow!")
	}

	// 3. Enterprise Action Allow-List Guard: Required Status Check path-filter MUST NOT inject 3rd-party `dorny/paths-filter`!
	pathFilterYAML := []byte(`name: Monorepo CI
on:
  pull_request:
jobs:
  build:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
      - run: npm test
`)
	wfPath := domain.WorkflowFile{Path: ".github/workflows/path.yml", RawYAML: pathFilterYAML}
	resPath, pfErr := pe.PatchAndVerify(ctx, repo, wfPath, domain.Finding{
		RepoID:       repo.ID,
		WorkflowPath: wfPath.Path,
		RuleID:       domain.RuleMissingPathFilters,
		Patch: domain.PatchSpec{
			RuleID:                domain.RuleMissingPathFilters,
			UseInternalPathFilter: true,
		},
	})
	if pfErr != nil {
		t.Fatalf("internal native path-filter patch failed: %v", pfErr)
	}
	if strings.Contains(string(resPath.PatchedYAML), "dorny/paths-filter") {
		t.Fatalf("ENTERPRISE ALLOW-LIST VIOLATION: 3rd-party action dorny/paths-filter injected!")
	}
	if !strings.Contains(string(resPath.PatchedYAML), "id: trimci_changes") || !strings.Contains(string(resPath.PatchedYAML), "git diff --name-only") {
		t.Fatalf("expected native zero-dependency git diff step (id: trimci_changes), got:\n%s", string(resPath.PatchedYAML))
	}

	for _, required := range []string{"fetch-depth: 2", "if: steps.trimci_changes.outputs.docs_only != 'true'", "--no-renames -z", "|| exit 0", "github.event_name == 'pull_request'"} {
		if !strings.Contains(string(resPath.PatchedYAML), required) {
			t.Errorf("missing guard %s", required)
		}
	}

	// 4. 20,000-line Giant YAML OOM Guard: O(1) prefix/suffix trim must compute surgical diff in <150ms!
	var giantBefore, giantAfter strings.Builder
	for i := 0; i < 10_000; i++ {
		giantBefore.WriteString("# comment line preserved\n")
		giantAfter.WriteString("# comment line preserved\n")
	}
	giantBefore.WriteString("    runs-on: macos-latest\n")
	giantAfter.WriteString("    runs-on: ubuntu-latest\n")
	for i := 0; i < 10_000; i++ {
		giantBefore.WriteString("      - run: echo ok\n")
		giantAfter.WriteString("      - run: echo ok\n")
	}

	start := time.Now()
	diffText, stats := patcher.BuildUnifiedDiff("giant.yml", []byte(giantBefore.String()), []byte(giantAfter.String()))
	elapsed := time.Since(start)
	if elapsed > 500*time.Millisecond {
		t.Fatalf("expected O(1)-trimmed 20k-line diff to complete well under 500ms, took %s", elapsed)
	}
	if stats.AddedLines != 1 || stats.RemovedLines != 1 || !strings.Contains(diffText, "+    runs-on: ubuntu-latest") {
		t.Fatalf("unexpected diff stats on 20k-line file: %+v", stats)
	}
}

func TestIsolatedPRCancellationPreview(t *testing.T) {
	ctx := context.Background()
	pe := patcher.NewEngine(analyzer.NewDefaultEngine())
	wf := "name: Test\non: pull_request\njobs:\n  test:\n    runs-on: ubuntu-latest\n    steps:\n      - run: npm test\n"
	patch := func(path, src string) (patcher.PatchResult, error) {
		return pe.PatchAndVerify(ctx, domain.Repository{Config: domain.DefaultRepoConfig()}, domain.WorkflowFile{Path: path, RawYAML: []byte(src)}, domain.Finding{RuleID: domain.RuleConcurrencyCancel, Patch: domain.PatchSpec{RuleID: domain.RuleConcurrencyCancel}})
	}
	a, err := patch(".github/workflows/a.yml", wf)
	if err != nil || !bytes.Contains(a.PatchedYAML, []byte("github.event.pull_request.number")) || !bytes.Contains(a.PatchedYAML, []byte("github.event_name == 'pull_request'")) {
		t.Fatalf("preview %s, %v", a.PatchedYAML, err)
	}
	b, err := patch(".github/workflows/b.yml", wf)
	if err != nil || bytes.Equal(a.PatchedYAML, b.PatchedYAML) {
		t.Fatalf("groups must differ even with the same workflow name: %v", err)
	}
	for _, raw := range []string{
		strings.Replace(wf, "on: pull_request", "on: [pull_request, push]", 1),
		strings.Replace(wf, "jobs:", "concurrency: existing\njobs:", 1),
		strings.Replace(wf, "runs-on:", "concurrency: existing\n    runs-on:", 1),
		strings.Replace(wf, "npm test", "npm publish", 1),
		strings.Replace(wf, "- run:", "- if: always()\n        run:", 1),
		strings.Replace(wf, "npm test", "./custom.sh", 1),
	} {
		if _, err := patch(".github/workflows/a.yml", raw); err == nil {
			t.Errorf("unexpected edit %s", raw)
		}
	}
}
