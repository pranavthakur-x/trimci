package validation

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/trimci/trimci/internal/domain"
)

func workflow(name, src string) domain.WorkflowFile {
	return domain.WorkflowFile{Path: ".github/workflows/" + name, RawYAML: []byte(src)}
}

func checks(t *testing.T, report Result) map[string]Check {
	t.Helper()
	result := map[string]Check{}
	for _, c := range report.Checks {
		if _, exists := result[c.ID]; exists {
			t.Errorf("duplicate check %s", c.ID)
		}
		if c.Status != "pass" && c.Verify == "" {
			t.Errorf("no verification for %s", c.ID)
		}
		result[c.ID] = c
	}
	return result
}

func TestNoFalsePassesOrShellSubstringMatches(t *testing.T) {
	r := Repository(t.Context(), domain.Repository{}, []domain.WorkflowFile{workflow("release.yml", `on: pull_request_target
permissions: write-all
jobs:
  triage:
    runs-on: ubuntu-latest
    steps:
      - run: |
          # go test -race ./...
          echo "npm ci && npm test && eslint"
          echo "github.event.pull_request.head.sha"
          echo "gh release create"
      - uses: actions/setup-go@v5
        with:
          cache: false
      - uses: sigstore/cosign-installer@v3
`)})
	by := checks(t, r)
	if by["least_privilege_permissions"].Status != "warn" || by["automated_tests"].Status != "missing" || by["static_lint_vet"].Status != "missing" {
		t.Fatalf("unexpected checks %+v", by)
	}
	if !slices.Equal(r.Stacks, []string{"Go"}) {
		t.Fatalf("phantom stack %v", r.Stacks)
	}
	for _, id := range []string{"checkout_persist_credentials", "release_attestations", "dependency_cache", "go_race_detector", "script_injection_guard", "privileged_checkout"} {
		if c, ok := by[id]; ok {
			t.Errorf("false positive %+v", c)
		}
	}
}

func TestSecurityLocationsAndRemedies(t *testing.T) {
	r := Repository(t.Context(), domain.Repository{}, []domain.WorkflowFile{workflow("triage.yml", `on: pull_request_target
permissions:
  contents: read
jobs:
  label:
    permissions: write-all
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@main
        with:
          ref: ${{ github.event.pull_request.head.sha }}
      - run: echo "${{ github.event.pull_request.title }}"
`)})
	by := checks(t, r)
	for id, line := range map[string]int{"privileged_checkout": 9, "script_injection_guard": 12, "least_privilege_permissions": 5, "sha_pinned_actions": 9} {
		c := by[id]
		if c.Status != "warn" || len(c.Locations) != 1 || c.Locations[0].Line != line || c.Locations[0].Job != "label" {
			t.Errorf("wrong location for %s %+v", id, c)
		}
	}
	if by["privileged_checkout"].YAMLSnippet != "" || !strings.Contains(by["script_injection_guard"].YAMLSnippet, "PR_TITLE") {
		t.Fatal("wrong remedy")
	}
}

func TestProvenanceIsScopedToPublishingJob(t *testing.T) {
	good := workflow("ship.yml", `on: push
jobs:
  ship:
    environment: production
    runs-on: ubuntu-latest
    permissions:
      id-token: write
      attestations: write
      contents: write
    steps:
      - uses: actions/attest@v4
        with:
          subject-path: dist/app
      - run: gh release upload v1 dist/app
`)
	bad := workflow("other.yml", `on: push
jobs:
  unrelated:
    runs-on: ubuntu-latest
    environment: staging
    steps:
      - uses: actions/attest-build-provenance@v2
  publish:
    runs-on: ubuntu-latest
    steps:
      - uses: sigstore/cosign-installer@v3
      - run: npm publish
`)
	by := checks(t, Repository(t.Context(), domain.Repository{}, []domain.WorkflowFile{good}))
	if by["release_attestations"].Status != "pass" || by["release_environment"].Status != "review" || by["least_privilege_permissions"].Status != "pass" {
		t.Fatalf("unexpected checks %+v", by)
	}
	by = checks(t, Repository(t.Context(), domain.Repository{}, []domain.WorkflowFile{good, bad}))
	for _, id := range []string{"release_attestations", "release_environment"} {
		c := by[id]
		if c.Status == "pass" || len(c.Locations) != 1 || c.Locations[0].Job != "publish" {
			t.Fatalf("missing publish evidence %+v", c)
		}
	}
}

func TestIncompleteCoverageAndToolchainDefaults(t *testing.T) {
	valid := workflow("test.yml", `on: pull_request
jobs:
  check:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/setup-go@v5
      - run: |
          npm install -g typescript
          npm install some-tool
          npm install
          go test ./...
          echo "-race"
          python -m pytest
          cargo clippy
`)
	invalid := workflow("invalid.yml", "on: [")
	ignored := workflow("skip.yml", "invalid")
	repo := domain.Repository{Config: domain.RepoConfig{IgnoreWorkflows: []string{"skip.yml"}}}
	report := Repository(t.Context(), repo, []domain.WorkflowFile{invalid, ignored, valid})
	by := checks(t, report)
	if by["workflow_coverage"].Count != 1 || by["dependency_cache"].Status != "pass" || by["node_frozen_lockfile"].Count != 1 || by["node_frozen_lockfile"].YAMLSnippet != "" || by["go_race_detector"].Status != "missing" || by["security_scanning"].ID != "" {
		t.Fatalf("wrong partial audit %+v", by)
	}
	if !slices.Equal(report.Stacks, []string{"Go", "Node.js", "Python", "Rust"}) {
		t.Fatal(report.Stacks)
	}
	repo.RootLockfiles = []string{"package-lock.json"}
	by = checks(t, Repository(t.Context(), repo, []domain.WorkflowFile{valid}))
	if by["node_frozen_lockfile"].YAMLSnippet != "- run: npm ci" {
		t.Fatalf("no frozen install %+v", by)
	}
}

func TestSharedWorkflowAndActionRefs(t *testing.T) {
	const src = `on: push
jobs:
  checks:
    uses: Example/CI/.github/workflows/test.yml@main
    secrets: inherit
  local:
    uses: ./.github/workflows/test.yml
  test:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
      - uses: actions/checkout@v4
      - uses: docker://alpine@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa
      - uses: ./local
`
	one := Repository(t.Context(), domain.Repository{}, []domain.WorkflowFile{workflow("ci.yml", src)})
	if one.Checks == nil || len(one.References) != 3 || checks(t, one)["inherited_secrets"].Status != "warn" || checks(t, one)["automated_tests"].ID != "" {
		t.Fatalf("wrong delegated signals %+v", one)
	}
	two := Repository(t.Context(), domain.Repository{}, []domain.WorkflowFile{workflow("pr.yml", strings.ReplaceAll(strings.ReplaceAll(src, "Example/CI", "example/ci"), "@main", "@"+strings.Repeat("a", 40)))})
	single := map[int64][]Reference{1: one.References}
	if len(Compare(single)) != 0 {
		t.Fatal("same-repo duplication counted as shared")
	}
	both := map[int64][]Reference{1: one.References, 2: two.References}
	got := Compare(both)
	if len(got) != 2 || !got[0].Workflow || got[0].Repos != 2 || got[0].Versions != 2 || got[0].Unpinned != 1 || got[0].Inheriting != 2 || got[1].Total != 4 || got[1].Unpinned != 2 {
		t.Fatalf("unexpected comparison %+v", got)
	}
	if !reflect.DeepEqual(Compare(both), got) {
		t.Fatal("unstable order")
	}
}
