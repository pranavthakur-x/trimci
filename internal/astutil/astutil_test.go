package astutil_test

import (
	"context"
	"testing"

	"github.com/trimci/trimci/internal/apperr"
	"github.com/trimci/trimci/internal/astutil"
)

func TestParseWorkflow_ShellASTIgnoresCommentsAndHandlesGHAExpressions(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	yamlSrc := []byte(`
name: CI
on:
  pull_request:
  merge_group:

jobs:
  test:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
      - name: Run tests
        run: |
          # terraform apply -auto-approve (commented out - MUST NOT be parsed as command!)
          echo "xcodebuild is just a string argument to echo"
          npm ci
          npx jest --changedSince=origin/${{ github.base_ref }}
`)

	pw, err := astutil.ParseWorkflow(ctx, ".github/workflows/ci.yml", yamlSrc)
	if err != nil {
		t.Fatalf("unexpected parse error: %v", err)
	}
	if !pw.HasEvent("pull_request") || !pw.HasEvent("merge_group") || pw.HasEvent("schedule") {
		t.Fatalf("unexpected event detection")
	}
	if pw.HasAnchorsOrAliases {
		t.Fatalf("expected HasAnchorsOrAliases=false")
	}

	cmds := pw.JobShellCommands["test"][1]
	if len(cmds) != 3 {
		t.Fatalf("expected 3 real shell commands (echo, npm, npx), got %d: %+v", len(cmds), cmds)
	}
	for _, c := range cmds {
		if c.Name == "terraform" || c.Name == "xcodebuild" {
			t.Fatalf("FALSE POSITIVE: parsed comment or string literal as command %q", c.Name)
		}
	}
	if cmds[1].Name != "npm" || cmds[2].Name != "npx" {
		t.Fatalf("expected npm and npx commands, got %+v", cmds)
	}
}

func TestASTUtil_AnchorsAndSecurityRegressionGuard(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	anchorYAML := []byte(`
name: Anchored
on: push
jobs:
  a: &base_job
    runs-on: ubuntu-latest
    steps:
      - run: echo hi
  b:
    <<: *base_job
`)
	pwAnchor, err := astutil.ParseWorkflow(ctx, ".github/workflows/anchor.yml", anchorYAML)
	if err != nil {
		t.Fatalf("unexpected error parsing anchored YAML: %v", err)
	}
	if !pwAnchor.HasAnchorsOrAliases {
		t.Fatalf("expected HasAnchorsOrAliases=true")
	}

	// Security regression test: introducing template injection MUST be rejected with CodeSecurityRegression!
	safeYAML := []byte(`
name: Safe
on: pull_request
jobs:
  check:
    runs-on: ubuntu-latest
    steps:
      - run: echo "checking PR"
`)
	unsafeYAML := []byte(`
name: Safe
on: pull_request
jobs:
  check:
    runs-on: ubuntu-latest
    steps:
      - run: echo "PR title is ${{ github.event.pull_request.title }}"
`)
	before, _ := astutil.ParseWorkflow(ctx, "ci.yml", safeYAML)
	after, _ := astutil.ParseWorkflow(ctx, "ci.yml", unsafeYAML)

	secErr := astutil.VerifyNoSecurityRegression(before, after)
	if !apperr.IsCode(secErr, apperr.CodeSecurityRegression) {
		t.Fatalf("expected CodeSecurityRegression on template injection, got %v", secErr)
	}

	// Invalid YAML input edge cases
	if _, err := astutil.ParseWorkflow(ctx, "empty.yml", []byte("   ")); !apperr.IsCode(err, apperr.CodeInvalidInput) {
		t.Fatalf("expected CodeInvalidInput on empty YAML, got %v", err)
	}
	if _, err := astutil.ParseWorkflow(ctx, "broken.yml", []byte(":::bad:\n\t- [unclosed")); !apperr.IsCode(err, apperr.CodeValidationFailed) {
		t.Fatalf("expected CodeValidationFailed on malformed YAML, got %v", err)
	}
}
