package firewall_test

import (
	"context"
	"strings"
	"testing"

	"github.com/trimci/trimci/internal/domain"
	"github.com/trimci/trimci/internal/firewall"
)

const baseWorkflow = `name: Build
on: pull_request
jobs:
  build:
    runs-on: ubuntu-latest
    steps:
      - run: npm ci
`

func TestCompareRunnerCosts(t *testing.T) {
	ctx := context.Background()
	repo := domain.Repository{Config: domain.DefaultRepoConfig(), IsPrivate: true}
	mac := strings.Replace(baseWorkflow, "ubuntu-latest", "macos-latest", 1)
	for _, tc := range []struct {
		name, before, after string
		public, partial     bool
		old, next, delta    float64
	}{
		{"decrease", mac, baseWorkflow, false, false, 124, 12, -112},
		{"increase", baseWorkflow, mac, false, false, 12, 124, 112},
		{"public", baseWorkflow, mac, true, false, 0, 0, 0},
		{"new workflow", "", baseWorkflow, false, false, 0, 12, 12},
		{"matrix", baseWorkflow, strings.Replace(baseWorkflow, "    steps:", "    strategy:\n      matrix:\n        version: [20, 22, 24]\n        target: [a, b]\n    steps:", 1), false, false, 12, 72, 60},
		{"unknown platform pool", baseWorkflow, strings.Replace(baseWorkflow, "ubuntu-latest", "ubuntu-my-pool", 1), false, true, 12, 0, 0},
		{"self-hosted", baseWorkflow, strings.Replace(baseWorkflow, "ubuntu-latest", "self-hosted", 1), false, true, 12, 0, 0},
		{"dynamic", baseWorkflow, strings.Replace(baseWorkflow, "ubuntu-latest", "${{ matrix.os }}", 1), false, true, 12, 0, 0},
		{"complex matrix", baseWorkflow, strings.Replace(baseWorkflow, "    steps:", "    strategy:\n      matrix:\n        version: [20, 22]\n        exclude:\n          - version: 20\n    steps:", 1), false, true, 12, 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := firewall.Compare(ctx, repo, "ci.yml", []byte(tc.before), []byte(tc.after), firewall.Scenario{MonthlyRuns: 500, MinutesPerJob: 4, Public: tc.public})
			if err != nil {
				t.Fatal(err)
			}
			if got.Before.MonthlyUSD != tc.old || got.After.MonthlyUSD != tc.next || got.MonthlyDeltaUSD != tc.delta || got.HasCostIncrease != (tc.delta > 0) || got.After.Partial != tc.partial {
				t.Fatalf("unexpected comparison %+v", got)
			}
		})
	}
}

func TestCompareTriggerChangesAndBadInputs(t *testing.T) {
	repo := domain.Repository{Config: domain.DefaultRepoConfig(), IsPrivate: true}
	withCancel := "concurrency:\n  group: ci\n  cancel-in-progress: true\n" + baseWorkflow
	after := strings.Replace(baseWorkflow, "on: pull_request", "on: [push, pull_request]", 1)
	res, err := firewall.Compare(context.Background(), repo, "ci.yml", []byte(withCancel), []byte(after), firewall.Scenario{})
	if err != nil || res.MonthlyDeltaUSD != 0 || res.HasCostIncrease || len(res.Regressions) != 2 || !strings.Contains(res.MarkdownComment, "200 runs/month") {
		t.Fatalf("unpriced trigger risks: %+v, %v", res, err)
	}
	if _, err := firewall.Compare(context.Background(), repo, "ci.yml", []byte("bad: ["), []byte(after), firewall.Scenario{}); err == nil {
		t.Fatal("invalid baseline silently priced")
	}
	for _, s := range []firewall.Scenario{{MonthlyRuns: -1}, {MonthlyRuns: 1000001}, {MinutesPerJob: 1441}} {
		if err := s.Normalize(); err == nil {
			t.Fatalf("accepted invalid scenario %+v", s)
		}
	}
}
