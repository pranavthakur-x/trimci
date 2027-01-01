package web

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/trimci/trimci/internal/investigation/evidence"
	"github.com/trimci/trimci/internal/scans"
)

func TestAutomaticDecisionAndManualReplay(t *testing.T) {
	s, cookies, a := signedFixture(t)
	var calls atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			fmt.Fprint(w, `{"choices":[{"message":{"tool_calls":[{"id":"first","type":"function","function":{"name":"get_slice","arguments":"{\"candidate_id\":\"current\"}"}}]}}]}`)
			return
		}
		fmt.Fprint(w, `{"choices":[{"message":{"content":"{\"probe\":\"context\",\"sample\":1}"}}]}`)
	}))
	defer provider.Close()
	s.cfg.OpenAIAPIKey = "fixture"
	s.cfg.OpenAIBaseURL = provider.URL
	ctx := t.Context()
	result := callFixture(s, cookies, "POST", "/api/v1/github/repositories/public", `{"repo":"fastapi/fastapi","auto_goal":"compute"}`)
	if result.Code != 202 {
		t.Fatal(result.Code, result.Body)
	}
	scan, err := s.scans.Claim(ctx)
	if err != nil {
		t.Fatal(err)
	}
	elapsed := int64(42)
	scan.State = scans.Partial
	scan.Verified = time.Now()
	scan.RepositoryID = 8
	scan.Workflows = []scans.Workflow{{ID: 3, Path: ".github/workflows/test.yml", Reports: map[evidence.Goal]evidence.Report{evidence.Compute: {}}, Jobs: []evidence.JobRow{{Class: evidence.Observed, Seconds: &elapsed}}}}
	if err := s.scans.Save(ctx, scan); err != nil {
		t.Fatal(err)
	}
	claimed, err := s.scans.ClaimAI(ctx)
	if err != nil {
		t.Fatal(err)
	}
	status := s.automaticAI(ctx, claimed)
	if status != "completed" {
		t.Fatal(status)
	}
	if err := s.scans.FinishAI(ctx, claimed, status); err != nil {
		t.Fatal(err)
	}
	replay := callFixture(s, cookies, "POST", result.Header().Get("Location")+"/workflows/0/compute/ai", "")
	if replay.Code != 200 || !strings.Contains(replay.Body.String(), `"turns":2`) || !strings.Contains(replay.Body.String(), `"protocol"`) {
		t.Fatal(replay.Code, replay.Body)
	}
	if balance, err := s.teams.Balance(ctx, a.ID); err != nil || balance != 29 || calls.Load() != 2 {
		t.Fatal(balance, calls.Load(), err)
	}
}

func TestScanHistoryVerifiedConsumersOnly(t *testing.T) {
	s, cookies, a := signedFixture(t)
	ctx := t.Context()
	put := func(repo string, id int64, age time.Duration) string {
		if _, err := s.scans.Admit(ctx, scans.New(a.ID, 7, repo), repo); err != nil {
			t.Fatal(err)
		}
		scan, err := s.scans.Claim(ctx)
		if err != nil {
			t.Fatal(err)
		}
		scan.State = scans.Partial
		scan.RepositoryID = id
		scan.Verified = time.Now().Add(-age)
		scan.Workflows = []scans.Workflow{{ID: 1, Path: ".github/workflows/check.yml", Dependencies: []scans.Dependency{{Name: "team/shared/.github/workflows/check.yml", Ref: "v1"}}}}
		if err = s.scans.Save(ctx, scan); err != nil {
			t.Fatal(err)
		}
		return scan.ID
	}
	target := put("team/shared", 1, 0)
	put("team/visible", 2, 0)
	put("team/expired", 3, time.Hour)
	result := callFixture(s, cookies, "GET", "/api/v2/scans/"+target+"/workflows/0/history", "")
	if result.Code != 200 || !strings.Contains(result.Body.String(), "team/visible") || strings.Contains(result.Body.String(), "team/expired") {
		t.Fatal(result.Code, result.Body)
	}
}
