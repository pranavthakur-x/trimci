package pricing_test

import (
	"context"
	"testing"

	"github.com/trimci/trimci/internal/domain"
	"github.com/trimci/trimci/internal/pricing"
)

func TestUnknownRunnerRates(t *testing.T) {
	for _, labels := range [][]string{nil, {"my-runner"}, {"ubuntu-custom-gpu"}, {"ubuntu-99.99"}, {"ubuntu-latest", "custom-pool"}, {"windows-whatever"}, {"macos-custom"}, {"blacksmith-4vcpu"}, {"self-hosted", "linux"}} {
		for _, private := range []bool{true, false} {
			spec := pricing.ResolveRunnerSpec(context.Background(), labels, private, nil)
			if spec.RateKnown || spec.RatePerMinUSD != 0 {
				t.Errorf("%v private=%v: unexpected known rate %+v", labels, private, spec)
			}
		}
	}
	for _, tc := range []struct {
		label string
		rate  float64
	}{{"custom-free", 0}, {"custom-paid", .02}} {
		spec := pricing.ResolveRunnerSpec(context.Background(), []string{tc.label}, true, map[string]float64{tc.label: tc.rate})
		if !spec.RateKnown || spec.RatePerMinUSD != tc.rate {
			t.Errorf("override: %+v", spec)
		}
	}
	spec := pricing.ResolveRunnerSpec(context.Background(), []string{"ubuntu-latest"}, false, nil)
	if !spec.RateKnown || spec.RatePerMinUSD != 0 {
		t.Errorf("public hosted: %+v", spec)
	}
}

func TestHostedLargerCoreTiers(t *testing.T) {
	for _, tc := range []struct {
		label string
		vcpu  int
		rate  float64
	}{{"ubuntu-latest-4-cores", 4, .012}, {"ubuntu-24.04-arm-8-cores", 8, .014}, {"windows-2022-16-cores", 16, .082}} {
		s := pricing.ResolveRunnerSpec(context.Background(), []string{tc.label}, true, nil)
		if !s.RateKnown || s.VCPU != tc.vcpu || s.RatePerMinUSD != tc.rate {
			t.Errorf("%s: %+v", tc.label, s)
		}
	}
}

func TestResolveJobRatesPreservesExplicitUnlabeledPrice(t *testing.T) {
	jobs := []domain.WorkflowJob{{RateKnown: true, RatePerMinUSD: .02, BilledMinutes: 10}}
	pricing.ResolveJobRates(context.Background(), domain.Repository{}, jobs)
	if !jobs[0].RateKnown || jobs[0].EstimatedCostUSD != .2 {
		t.Fatalf("explicit rate: %+v", jobs[0])
	}
}

func TestDocumentedStandardRunnerLabels(t *testing.T) {
	for _, tc := range []struct {
		label string
		os    domain.RunnerOS
		arch  domain.RunnerArch
		rate  float64
	}{
		{"ubuntu-26.04", domain.OSLinux, domain.ArchX64, .006},
		{"ubuntu-26.04-arm", domain.OSLinux, domain.ArchARM64, .005},
		{"windows-2025-vs2026", domain.OSWindows, domain.ArchX64, .010},
		{"windows-11-arm", domain.OSWindows, domain.ArchARM64, .010},
		{"windows-11-vs2026-arm", domain.OSWindows, domain.ArchARM64, .010},
		{"xcode-27", domain.OSMacOS, domain.ArchARM64, .062},
		{"macos-15-intel", domain.OSMacOS, domain.ArchX64, .062},
		{"macos-26-intel", domain.OSMacOS, domain.ArchX64, .062},
	} {
		s := pricing.ResolveRunnerSpec(context.Background(), []string{tc.label}, true, nil)
		if !s.RateKnown || s.OS != tc.os || s.Arch != tc.arch || s.RatePerMinUSD != tc.rate {
			t.Errorf("%s: %+v", tc.label, s)
		}
		public := pricing.ResolveRunnerSpec(context.Background(), []string{tc.label}, false, nil)
		if !public.RateKnown || public.RatePerMinUSD != 0 {
			t.Errorf("public %s: %+v", tc.label, public)
		}
	}
	for _, label := range []string{"windows-2025-vs2026-gpu", "windows-11-vs2026", "ubuntu-26.04-invented", "xcode-28"} {
		if s := pricing.ResolveRunnerSpec(context.Background(), []string{label}, true, nil); s.RateKnown {
			t.Errorf("%s unexpectedly known: %+v", label, s)
		}
	}
}
