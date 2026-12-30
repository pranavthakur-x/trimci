package domain_test

import (
	"strings"
	"testing"

	"github.com/trimci/trimci/internal/apperr"
	"github.com/trimci/trimci/internal/domain"
)

func TestEnums_CompleteCoverageAndMetadata(t *testing.T) {
	t.Parallel()

	rules := domain.AllRules()
	if len(rules) != 14 {
		t.Fatalf("expected 14 registered rules, got %d", len(rules))
	}
	for _, r := range rules {
		if !r.IsValid() {
			t.Errorf("rule %s failed IsValid", r)
		}
		if w := r.Wave(); w != 1 && w != 2 {
			t.Errorf("rule %s invalid wave %d", r, w)
		}
		if r.Title() == "" || r.Title() == string(r) {
			t.Errorf("rule %s missing human-readable Title()", r)
		}
	}
	if domain.RuleID("NON_EXISTENT").IsValid() {
		t.Fatalf("expected unknown RuleID to be invalid")
	}
	if !domain.RuleMissingDepCache.RequiresTwoPassCacheBenchmark() || domain.RuleConcurrencyCancel.RequiresTwoPassCacheBenchmark() {
		t.Fatalf("unexpected RequiresTwoPassCacheBenchmark behavior")
	}
	if !domain.CacheExactHit.IsHit() || !domain.CacheRestoreHit.IsHit() || domain.CacheMiss.IsHit() {
		t.Fatalf("unexpected CacheOutcome.IsHit behavior")
	}
	if domain.PlanFree.MaxPrivateRepos() != 1 || domain.PlanPro.MaxPrivateRepos() != 15 || domain.PlanTeam.MaxPrivateRepos() != -1 {
		t.Fatalf("unexpected PlanTier private repo entitlements")
	}
}

func TestParseRepoConfig_HappyAndHostileEdgeCases(t *testing.T) {
	t.Parallel()

	// Happy 1: Empty bytes returns safe defaults.
	def, err := domain.ParseRepoConfig(nil)
	if err != nil {
		t.Fatalf("expected nil config to return defaults, got %v", err)
	}
	if def.MaxOpenPRs != 1 || def.MinMonthlySavingsUSD != 25.0 || !def.OpenAsDraftFirst {
		t.Fatalf("unexpected defaults: %+v", def)
	}
	if def.Mode != domain.ModeReadOnly || def.EnableCacheAutoCleaner {
		t.Fatalf("expected install defaults to stay read-only with cache cleaning off, got %+v", def)
	}

	// Happy 2: Full custom config with globs, rules, and custom rates.
	validYAML := []byte(`
version: 1
mode: auto-pr
objective: balanced
maxOpenPrs: 2
minMonthlySavingsUsd: 40
ignoreWorkflows:
  - "release-*.yml"
ignoreRules:
  - "ARM64_RUNNER_ARBITRAGE"
customRunnerRatesPerMin:
  blacksmith-4vcpu: 0.004
`)
	cfg, err := domain.ParseRepoConfig(validYAML)
	if err != nil {
		t.Fatalf("unexpected error on valid config: %v", err)
	}
	if !cfg.IsRuleIgnored(domain.RuleARM64RunnerArbitrage) || cfg.IsRuleIgnored(domain.RuleConcurrencyCancel) {
		t.Fatalf("unexpected IsRuleIgnored behavior")
	}
	if !cfg.IsWorkflowIgnored(".github/workflows/release-prod.yml") || cfg.IsWorkflowIgnored(".github/workflows/ci.yml") {
		t.Fatalf("unexpected IsWorkflowIgnored glob matching")
	}

	// Hostile Edge Cases
	invalidCases := []struct {
		name string
		raw  string
		code apperr.Code
	}{
		{
			name: "unknown_field_strict_reject",
			raw:  "version: 1\ntypoField: true\n",
			code: apperr.CodeInvalidInput,
		},
		{
			name: "unsupported_version",
			raw:  "version: 99\n",
			code: apperr.CodeInvalidInput,
		},
		{
			name: "invalid_rule_id",
			raw:  "version: 1\nignoreRules: [\"FAKE_RULE\"]\n",
			code: apperr.CodeInvalidInput,
		},
		{
			name: "negative_custom_runner_rate",
			raw:  "version: 1\ncustomRunnerRatesPerMin:\n  my-runner: -0.05\n",
			code: apperr.CodeInvalidInput,
		},
		{
			name: "excessive_max_open_prs",
			raw:  "version: 1\nmaxOpenPrs: 500\n",
			code: apperr.CodeInvalidInput,
		},
		{
			name: "oversized_65kb_payload",
			raw:  "version: 1\n# " + strings.Repeat("A", 66*1024),
			code: apperr.CodeStreamLimitExceeded,
		},
	}

	for _, tc := range invalidCases {
		_, err := domain.ParseRepoConfig([]byte(tc.raw))
		if !apperr.IsCode(err, tc.code) {
			t.Errorf("%s: expected error code %s, got %v", tc.name, tc.code, err)
		}
	}
}

func TestCacheSnapshotThresholdsAndFingerprint(t *testing.T) {
	t.Parallel()

	snap := domain.CacheSnapshot{ActiveSizeBytes: 8_700_000_000}
	if !snap.NearTenGBCliff() || !snap.AboveSixGBHeadroomThreshold() {
		t.Fatalf("expected 8.7GB to trigger both 6GB headroom and 8GB cliff guards")
	}

	fp1 := domain.ComputeFingerprint(42, ".github/workflows/ci.yml", domain.RuleMissingDepCache, "test")
	fp2 := domain.ComputeFingerprint(42, ".github/workflows/ci.yml", domain.RuleMissingDepCache, "build")
	if fp1 == "" || fp1 == fp2 {
		t.Fatalf("expected deterministic distinct fingerprints, got %s vs %s", fp1, fp2)
	}
}
