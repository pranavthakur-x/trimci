package web

import (
	"github.com/trimci/trimci/internal/domain"
	"testing"
	"time"
)

func TestBilledWindows(t *testing.T) {
	merge := time.Date(2025, 1, 20, 23, 30, 0, 0, time.UTC)
	prs := []domain.OptimizationPR{{GitHubPRNumber: 7, State: domain.PRStateMerged, MergedAt: &merge}}
	net := map[string]float64{}
	for i := -14; i <= 14; i++ {
		amount := 1.0
		if i == 0 {
			amount = 1000
		} else if i > 0 {
			amount = 2
		}
		net[merge.AddDate(0, 0, i).Format(time.DateOnly)] = amount
	}
	now := merge.AddDate(0, 0, 15)
	r := billedWindows(prs, net, now)[0]
	if r.Matched != 28 || *r.Before != 14 || *r.After != 28 {
		t.Fatal(r)
	}
	if billedWindows(prs, net, now.AddDate(0, 0, -1))[0].After != nil {
		t.Fatal("included today")
	}
	delete(net, merge.AddDate(0, 0, -7).Format(time.DateOnly))
	if billedWindows(prs, net, now)[0].Before != nil {
		t.Fatal("missing day accepted")
	}
}
