package web

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/trimci/trimci/internal/domain"
	"github.com/trimci/trimci/internal/teams"
)

func TestSharedReferencesAreWorkspaceScoped(t *testing.T) {
	ctx := t.Context()
	s, cookies, a := signedFixture(t)
	other, err := s.teams.Create(ctx, teams.Identity{ID: 42, Login: "other"}, "Other")
	if err != nil {
		t.Fatal(err)
	}
	for id, ref := range []string{"v4", "v5", "private-hidden", "disabled-hidden", "scanning-hidden"} {
		repoID := int64(id + 1)
		team := a.ID
		if id == 2 {
			team = other.ID
		}
		if err := s.teams.Bind(ctx, team, repoID); err != nil {
			t.Fatal(err)
		}
		repo := domain.Repository{ID: repoID, FullName: fmt.Sprintf("org/repo%d", id), IsEnabled: id != 3}
		if id == 4 {
			repo.BackfillStatus = "scanning"
		}
		if err := s.activeStore().UpsertRepository(ctx, repo); err != nil {
			t.Fatal(err)
		}
		wf := domain.WorkflowFile{Path: ".github/workflows/ci.yml", RawYAML: []byte("on: push\njobs:\n  ci:\n    runs-on: ubuntu-latest\n    steps:\n      - uses: actions/checkout@" + ref + "\n      - run: echo workflow-canary\n")}
		if err := s.activeStore().ReplaceWorkflowFiles(ctx, repoID, []domain.WorkflowFile{wf}); err != nil {
			t.Fatal(err)
		}
	}
	get := func() dashboardResponse {
		rec := callFixture(s, cookies, "GET", "/api/v1/dashboard", "")
		var dash dashboardResponse
		if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &dash) != nil || strings.Contains(rec.Body.String(), "-hidden") || strings.Contains(rec.Body.String(), "workflow-canary") {
			t.Fatalf("dashboard leaked data or failed (%d)", rec.Code)
		}
		return dash
	}
	before, _ := s.teams.Balance(ctx, a.ID)
	shared := get().SharedDependencies
	if len(shared) != 1 || shared[0].Repos != 2 || shared[0].Versions != 2 {
		t.Fatalf("unexpected shared refs %+v", shared)
	}
	if err := s.activeStore().ReplaceWorkflowFiles(ctx, 2, nil); err != nil {
		t.Fatal(err)
	}
	if len(get().SharedDependencies) != 0 {
		t.Fatal("deleted workflow remained in comparison")
	}
	after, _ := s.teams.Balance(ctx, a.ID)
	if before != after {
		t.Fatal("dashboard used credits")
	}
}

func TestPasteChecksDoNotAssumeRepositoryCoverage(t *testing.T) {
	s, cookies, _ := signedFixture(t)
	rec := callFixture(s, cookies, "POST", "/api/v1/analyze-yaml", `{"yaml":"on: push\npermissions: write-all\njobs:\n  test:\n    runs-on: ubuntu-latest\n    steps:\n      - run: npm install\n"}`)
	var report reviewReport
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &report) != nil {
		t.Fatal(rec.Body.String())
	}
	if len(report.ValidationChecks) != 2 || report.ValidationChecks[0].Status != "warn" || report.ValidationChecks[1].ID != "node_frozen_lockfile" || report.ValidationChecks[1].YAMLSnippet != "" {
		t.Fatalf("wrong single file review %+v", report.ValidationChecks)
	}
}
