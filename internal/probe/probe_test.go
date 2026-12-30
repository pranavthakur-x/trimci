package probe_test

import (
	"context"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"testing"

	"github.com/trimci/trimci/internal/astutil"
	"github.com/trimci/trimci/internal/logparser"
	"github.com/trimci/trimci/internal/probe"
)

func TestZeroEgressProbeYAML_PassesActionlintBashASTAndSecurityGate(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	fullWorkflow := "name: Probe Verification\non: [push]\njobs:\n  build:\n    runs-on: ubuntu-latest\n    steps:\n      - uses: actions/checkout@v4\n" +
		probe.GenerateZeroEgressProbeStepsYAML()

	pw, err := astutil.ParseWorkflow(ctx, ".github/workflows/probe.yml", []byte(fullWorkflow))
	if err != nil {
		t.Fatalf("ParseWorkflow failed on generated probe YAML: %v", err)
	}
	if len(pw.LintErrors) > 0 {
		t.Fatalf("expected 0 actionlint/mvdan-sh errors on probe snippet, got %+v", pw.LintErrors)
	}
	sec := astutil.ScanSecurityFindings(pw)
	if len(sec) > 0 {
		t.Fatalf("expected 0 security findings on probe snippet, got %+v", sec)
	}
	if strings.Contains(fullWorkflow, "curl") || strings.Contains(fullWorkflow, "wget") || strings.Contains(fullWorkflow, "http") {
		t.Fatalf("expected strictly zero network egress commands in probe snippet")
	}
}

func TestZeroEgressProbe_LiveExecutionProducesLogParserCompatibleMetrics(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "linux" {
		t.Skip("live /proc sampler test runs on Linux")
	}

	tmpDir := t.TempDir()
	// Run sampler for ~1.2s and emit summary, verifying real stdout parses into domain.ProbeMetrics!
	combinedScript := probe.StartSamplerScript + "\nsleep 1.3\n" + probe.EmitSummaryScript
	cmd := exec.Command("bash", "-c", combinedScript)
	cmd.Env = append(os.Environ(), "RUNNER_TEMP="+tmpDir)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("probe bash execution failed: %v (out=%s)", err, string(out))
	}

	parsed, pErr := logparser.ParseRawLogStream(context.Background(), strings.NewReader(string(out)), logparser.LogContext{
		RepoID:  1,
		JobID:   99,
		JobName: "build",
	})
	if pErr != nil {
		t.Fatalf("logparser failed parsing probe output: %v", pErr)
	}
	if parsed.Probe == nil || parsed.Probe.TotalRAMMB <= 0 {
		t.Fatalf("expected valid parsed ProbeMetrics with TotalRAMMB > 0, got %+v (raw=%s)", parsed.Probe, string(out))
	}
}
