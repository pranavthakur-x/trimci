package web

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/trimci/trimci/internal/domain"
	"github.com/trimci/trimci/internal/investigation"
	"github.com/trimci/trimci/internal/store"
	"github.com/trimci/trimci/internal/teams"
)

func TestInvestigationStateRoundTrip(t *testing.T) {
	ctx := context.Background()
	s, err := NewServer(ServerConfig{Store: store.NewMemoryStore()})
	if err != nil {
		t.Fatal(err)
	}
	if err = s.reviewUpdate(ctx, "one", 7, func(r *reviewRecord) error { r.ID = "review"; r.Decisions = map[int]string{0: "accept"}; return nil }); err != nil {
		t.Fatal(err)
	}
	if err = s.reviewUpdate(ctx, "one", 7, func(r *reviewRecord) error {
		if r.ID != "review" || r.Decisions[0] != "accept" {
			t.Fatal("lost state")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err = s.reviewUpdate(ctx, "two", 7, func(r *reviewRecord) error {
		if r.ID != "" {
			t.Fatal("workspace leaked")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
func TestInvestigationPostgresPersistence(t *testing.T) {
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	st, e := store.NewPostgresStore(ctx, url)
	if e != nil {
		t.Fatal(e)
	}
	defer st.Close()
	workspace := "test-" + reviewID()
	repo := time.Now().UnixNano()
	defer st.Pool().Exec(ctx, `DELETE FROM trimci_investigations WHERE workspace=$1`, workspace)
	defer st.Pool().Exec(ctx, `DELETE FROM workflow_jobs WHERE repo_id=$1`, repo)
	s, e := NewServer(ServerConfig{Store: st})
	if e != nil {
		t.Fatal(e)
	}
	if e = s.reviewUpdate(ctx, workspace, repo, func(r *reviewRecord) error { r.ID = "persisted"; return nil }); e != nil {
		t.Fatal(e)
	}
	s2, e := NewServer(ServerConfig{Store: st})
	if e != nil {
		t.Fatal(e)
	}
	if e = s2.reviewUpdate(ctx, workspace, repo, func(r *reviewRecord) error {
		if r.ID != "persisted" {
			t.Fatal("state not persisted")
		}
		return nil
	}); e != nil {
		t.Fatal(e)
	}
	now := time.Now().UTC()
	j := domain.WorkflowJob{ID: repo, RunID: repo, RepoID: repo, WorkflowID: 1, Name: "test", StartedAt: now, CompletedAt: now, Signals: []domain.LogSignals{{Category: "test_failure", Test: "TestThing", Line: 42}}}
	if e = st.RecordWorkflowJobs(ctx, []domain.WorkflowJob{j}); e != nil {
		t.Fatal(e)
	}
	j.Signals = nil
	if e = st.RecordWorkflowJobs(ctx, []domain.WorkflowJob{j}); e != nil {
		t.Fatal(e)
	}
	jobs, e := st.ListWorkflowJobs(ctx, repo, time.Time{})
	if e != nil || len(jobs) != 1 || len(jobs[0].Signals) != 1 || jobs[0].Signals[0].Test != "TestThing" {
		t.Fatalf("jobs=%+v err=%v", jobs, e)
	}
}

func TestInvestigationReviewAndRevision(t *testing.T) {
	s, cookies, a := signedFixture(t)
	ctx := context.Background()
	if e := s.teams.Bind(ctx, a.ID, 99); e != nil {
		t.Fatal(e)
	}
	if e := s.activeStore().UpsertRepository(ctx, domain.Repository{ID: 99, FullName: "owner/repo", IsEnabled: true}); e != nil {
		t.Fatal(e)
	}
	_ = s.activeStore().UpsertWorkflowFile(ctx, domain.WorkflowFile{ID: "wf", RepoID: 99, Path: ".github/workflows/ci.yml", RawYAML: []byte("name: CI\non: push\njobs:\n  test:\n    runs-on: ubuntu-latest\n    steps:\n      - run: go test ./...\n")})
	calls := 0
	fail := false
	seenDecision := false
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		if strings.Contains(string(raw), `\"decision\":\"reject\"`) {
			seenDecision = true
		}
		calls++
		if fail {
			w.WriteHeader(503)
			return
		}
		if calls%2 == 1 {
			fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","tool_calls":[{"id":"1","type":"function","function":{"name":"inspect_job","arguments":"{\"workflow\":\".github/workflows/ci.yml\",\"job\":\"test\"}"}}]}}]}`)
			return
		}
		fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"{\"notes\":[{\"workflow\":\".github/workflows/ci.yml\",\"job\":\"test\",\"step\":0,\"title\":\"Inspect test runtime\",\"reason\":\"The test job runs on every push\",\"check\":\"Compare runs\",\"edit\":{\"kind\":\"none\",\"value\":0}}]}"}}]}`)
	}))
	defer provider.Close()
	s.cfg.OpenAIAPIKey = "test"
	s.cfg.OpenAIBaseURL = provider.URL
	type response struct {
		ReviewID string `json:"review_id"`
	}
	post := func(body string) *httptest.ResponseRecorder {
		return callFixture(s, cookies, "POST", "/api/v1/investigation", body)
	}
	w := post(`{"repo_id":99,"request":"Review CI"}`)
	var first response
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &first) != nil || first.ReviewID == "" {
		t.Fatalf("initial %d %s", w.Code, w.Body.String())
	}
	w = callFixture(s, cookies, "POST", "/api/v1/investigation/decision", fmt.Sprintf(`{"repo_id":99,"review_id":%q,"note":0,"decision":"reject"}`, first.ReviewID))
	if w.Code != 200 {
		t.Fatalf("decision %d %s", w.Code, w.Body.String())
	}
	w = post(fmt.Sprintf(`{"repo_id":99,"review_id":%q,"request":"Reconsider runtime"}`, first.ReviewID))
	var second response
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &second) != nil || second.ReviewID == first.ReviewID || !seenDecision {
		t.Fatalf("revision %d %s context=%v", w.Code, w.Body.String(), seenDecision)
	}
	if w = post(fmt.Sprintf(`{"repo_id":99,"review_id":%q,"request":"stale"}`, first.ReviewID)); w.Code != 409 {
		t.Fatalf("stale: %d", w.Code)
	}
	before, _ := s.teams.Balance(ctx, a.ID)
	fail = true
	w = post(fmt.Sprintf(`{"repo_id":99,"review_id":%q,"request":"retry"}`, second.ReviewID))
	after, _ := s.teams.Balance(ctx, a.ID)
	if w.Code != 200 || before != after {
		t.Fatalf("refund %d %d %d", w.Code, before, after)
	}
	w = callFixture(s, nil, "POST", "/api/v1/investigation", `{"repo_id":99,"request":"unauthorized"}`)
	if w.Code == 200 {
		t.Fatal("unauthorized review allowed")
	}
}

func TestInvestigationFindingContextAndPermissions(t *testing.T) {
	s, cookies, a := signedFixture(t)
	ctx := context.Background()
	_ = s.teams.Bind(ctx, a.ID, 99)
	_ = s.activeStore().UpsertRepository(ctx, domain.Repository{ID: 99, FullName: "owner/repo", IsEnabled: true})
	_ = s.activeStore().UpsertWorkflowFile(ctx, domain.WorkflowFile{ID: "wf-context", RepoID: 99, Path: ".github/workflows/ci.yml", RawYAML: []byte("name: CI\non: push\njobs:\n  test:\n    runs-on: ubuntu-latest\n    steps:\n      - run: echo private-workflow-command\n")})
	now := time.Now().UTC()
	_ = s.activeStore().RecordWorkflowRuns(ctx, []domain.WorkflowRun{{ID: 55, RepoID: 99, WorkflowPath: ".github/workflows/ci.yml", RunAttempt: 1, HeadSHA: "same", StartedAt: now}})
	_ = s.activeStore().RecordWorkflowJobs(ctx, []domain.WorkflowJob{{ID: 56, RepoID: 99, RunID: 55, RunAttempt: 1, Name: "test", Conclusion: "failure", StartedAt: now, Steps: []domain.JobStep{{Name: "test", Conclusion: "failure"}}, Signals: []domain.LogSignals{{Category: "test_failure", Test: "TestPrivateLogName"}}}})
	f, e := s.activeStore().UpsertFinding(ctx, domain.Finding{RepoID: 99, WorkflowPath: ".github/workflows/ci.yml", JobID: "test", RuleID: domain.RuleMissingJobTimeout, Title: "private-finding-content", Patch: domain.PatchSpec{RuleID: domain.RuleMissingJobTimeout, RecommendedTimeoutMin: 45}})
	if e != nil {
		t.Fatal(e)
	}
	f2, e := s.activeStore().UpsertFinding(ctx, domain.Finding{RepoID: 99, WorkflowPath: ".github/workflows/ci.yml", JobID: "test", RuleID: domain.RuleArtifactRetentionBloat, Title: "other", Patch: domain.PatchSpec{RuleID: domain.RuleArtifactRetentionBloat, RecommendedRetention: 7}})
	if e != nil {
		t.Fatal(e)
	}
	_ = s.activeStore().UpsertOptimizationPR(ctx, domain.OptimizationPR{ID: "prctx", RepoID: 99, FindingID: f.ID, GitHubPRNumber: 19, State: domain.PRStateDraft, BenchmarkStatus: domain.BenchBenchmarking})
	var payloads []string
	calls := 0
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		payloads = append(payloads, string(b))
		calls++
		if calls%2 == 1 {
			fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","tool_calls":[{"id":"1","type":"function","function":{"name":"inspect_job","arguments":"{\"workflow\":\".github/workflows/ci.yml\",\"job\":\"test\"}"}}]}}]}`)
			return
		}
		fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"{\"notes\":[{\"workflow\":\".github/workflows/ci.yml\",\"job\":\"test\",\"step\":0,\"title\":\"Review timeout\",\"reason\":\"Check job duration\",\"check\":\"Check run\",\"edit\":{\"kind\":\"none\",\"value\":0}}]}"}}]}`)
	}))
	defer provider.Close()
	s.cfg.OpenAIAPIKey = "test"
	s.cfg.OpenAIBaseURL = provider.URL
	post := func(body string) *httptest.ResponseRecorder {
		return callFixture(s, cookies, "POST", "/api/v1/investigation", body)
	}
	var one struct {
		ReviewID  string `json:"review_id"`
		FindingID string `json:"finding_id"`
	}
	w := post(fmt.Sprintf(`{"repo_id":99,"request":%q,"finding_id":%q}`, "Review CI’s job ‘build’ (PR #123)\nकृपया जाँचें", f.ID))
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &one) != nil || one.FindingID != f.ID || one.ReviewID == "" {
		t.Fatalf("first %d %s", w.Code, w.Body.String())
	}
	if !strings.Contains(payloads[0], `MISSING_JOB_TIMEOUT`) || !strings.Contains(payloads[0], `timeout_minutes`) || !strings.Contains(payloads[0], `19`) || strings.Contains(strings.Join(payloads, ""), "private-workflow-command") || strings.Contains(strings.Join(payloads, ""), "private-finding-content") || strings.Contains(strings.Join(payloads, ""), "TestPrivateLogName") {
		t.Fatalf("unsafe/missing context %s", payloads[0])
	}
	w = callFixture(s, cookies, "POST", "/api/v1/investigation/decision", fmt.Sprintf(`{"repo_id":99,"review_id":%q,"note":0,"decision":"reject"}`, one.ReviewID))
	if w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	_ = s.reviewUpdate(ctx, a.ID, 99, func(r *reviewRecord) error {
		r.Patches[0] = &domain.Finding{Patch: domain.PatchSpec{RuleID: domain.RuleMissingJobTimeout, RecommendedTimeoutMin: 90}}
		return nil
	})
	var two struct {
		ReviewID  string `json:"review_id"`
		FindingID string `json:"finding_id"`
	}
	w = post(fmt.Sprintf(`{"repo_id":99,"review_id":%q,"request":"Reconsider this"}`, one.ReviewID))
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &two) != nil || two.FindingID != f.ID || !strings.Contains(payloads[2], `reject`) || !strings.Contains(payloads[2], `90`) {
		t.Fatalf("revision %d %s", w.Code, w.Body.String())
	}
	w = post(fmt.Sprintf(`{"repo_id":99,"review_id":%q,"request":"Review other finding","finding_id":%q}`, two.ReviewID, f2.ID))
	if w.Code != 200 || strings.Contains(payloads[4], `reject`) || strings.Contains(payloads[4], `MISSING_JOB_TIMEOUT`) {
		t.Fatalf("context switch %d %s %s", w.Code, w.Body.String(), payloads[4])
	}
	before, _ := s.teams.Balance(ctx, a.ID)
	w = post(`{"repo_id":99,"request":"hello","finding_id":"other-team"}`)
	after, _ := s.teams.Balance(ctx, a.ID)
	if w.Code == 200 || before != after {
		t.Fatalf("invalid finding charged %d", w.Code)
	}
	_ = s.activeStore().UpsertRepository(ctx, domain.Repository{ID: 99, FullName: "owner/repo", IsEnabled: false})
	w = callFixture(s, cookies, "GET", "/api/v1/investigation?repo_id=99", "")
	if w.Code == 200 {
		t.Fatal("disabled repository readable")
	}
}

func TestInvestigationInvalidOutputAndMissingEvidenceRefund(t *testing.T) {
	s, cookies, a := signedFixture(t)
	ctx := context.Background()
	_ = s.teams.Bind(ctx, a.ID, 88)
	_ = s.activeStore().UpsertRepository(ctx, domain.Repository{ID: 88, FullName: "owner/repo", IsEnabled: true})
	s.cfg.OpenAIAPIKey = "test"
	before, _ := s.teams.Balance(ctx, a.ID)
	w := callFixture(s, cookies, "POST", "/api/v1/investigation", `{"repo_id":88,"request":"Review CI"}`)
	after, _ := s.teams.Balance(ctx, a.ID)
	if w.Code != 400 || before != after {
		t.Fatalf("missing evidence charged: %d %d %d", w.Code, before, after)
	}
	_ = s.activeStore().UpsertWorkflowFile(ctx, domain.WorkflowFile{ID: "wf-invalid", RepoID: 88, Path: ".github/workflows/ci.yml", RawYAML: []byte("name: CI\non: push\njobs:\n  test:\n    runs-on: ubuntu-latest\n    steps:\n      - run: go test ./...\n")})
	calls := 0
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls == 1 {
			fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","tool_calls":[{"id":"1","type":"function","function":{"name":"inspect_job","arguments":"{\"workflow\":\".github/workflows/ci.yml\",\"job\":\"test\"}"}}]}}]}`)
			return
		}
		fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"{\"notes\":[{\"workflow\":\".github/workflows/ci.yml\",\"job\":\"test\",\"step\":0,\"title\":\"Timeout\",\"reason\":\"Reduce runtime\",\"check\":\"Check CI\",\"edit\":{\"kind\":\"timeout\",\"value\":1}}]}"}}]}`)
	}))
	defer provider.Close()
	s.cfg.OpenAIBaseURL = provider.URL
	w = callFixture(s, cookies, "POST", "/api/v1/investigation", `{"repo_id":88,"request":"Review CI"}`)
	after, _ = s.teams.Balance(ctx, a.ID)
	if w.Code != 200 || before != after || !strings.Contains(w.Body.String(), "invalid investigation") {
		t.Fatalf("invalid model note charged: %d %d %d %s", w.Code, before, after, w.Body.String())
	}
	w = callFixture(s, cookies, "POST", "/api/v1/investigation/decision", `{"repo_id":88,"review_id":"invalid","note":9,"decision":"accept"}`)
	final, _ := s.teams.Balance(ctx, a.ID)
	if w.Code == 200 || final != before {
		t.Fatal("invalid decision accepted or charged")
	}
}

func TestInvestigationNaturalLanguageRequestValidation(t *testing.T) {
	valid := []string{
		"Review this finding (PR #123)",
		"What's wrong with the `build-and-test` job?",
		"Can we investigate a secret token that wasn't injected?",
		"कृपया इस जॉब की जाँच करें।\nयह बदलाव सही है?",
		"Pourquoi l’étape « compilation » échoue-t-elle ?",
	}
	for _, v := range valid {
		if !safeInvestigationRequest(v) {
			t.Errorf("rejected natural text %q", v)
		}
	}
	invalid := []string{
		"", strings.Repeat("x", 2001), "inspect\x00this", "hidden\u202einput",
		"token=supersecretvalue", "ghp_" + strings.Repeat("a", 30),
		"```bash\ncurl https://example.org\n```", "Please inspect\nrun: echo hardcoded", "#!/bin/sh\necho hello", "$(cat /etc/passwd)",
	}
	for _, v := range invalid {
		if safeInvestigationRequest(v) {
			t.Errorf("accepted unsafe input %q", v)
		}
	}
	s, cookies, a := signedFixture(t)
	ctx := context.Background()
	_ = s.teams.Bind(ctx, a.ID, 88)
	_ = s.activeStore().UpsertRepository(ctx, domain.Repository{ID: 88, FullName: "owner/repo", IsEnabled: true})
	s.cfg.OpenAIAPIKey = "test"
	before, _ := s.teams.Balance(ctx, a.ID)
	w := callFixture(s, cookies, "POST", "/api/v1/investigation", `{"repo_id":88,"request":"token=supersecretvalue"}`)
	after, _ := s.teams.Balance(ctx, a.ID)
	if w.Code != 400 || !strings.Contains(w.Body.String(), "request") || !strings.Contains(w.Body.String(), "credentials") || before != after {
		t.Fatalf("bad validation response: %d %s", w.Code, w.Body.String())
	}
}

func TestFailedContextSwitchClearsLinkedReview(t *testing.T) {
	s, cookies, a := signedFixture(t)
	ctx := context.Background()
	_ = s.teams.Bind(ctx, a.ID, 99)
	_ = s.activeStore().UpsertRepository(ctx, domain.Repository{ID: 99, FullName: "owner/repo", IsEnabled: true})
	_ = s.activeStore().UpsertWorkflowFile(ctx, domain.WorkflowFile{ID: "wf-reset", RepoID: 99, Path: ".github/workflows/ci.yml", RawYAML: []byte("name: CI\non: push\njobs:\n  test:\n    runs-on: ubuntu-latest\n    steps:\n      - run: echo test\n")})
	_ = s.reviewUpdate(ctx, a.ID, 99, func(r *reviewRecord) error {
		r.ID = "old-review"
		r.FindingID = "old-finding"
		r.Report.Notes = []investigation.Note{{Workflow: ".github/workflows/ci.yml", Job: "test", Title: "Old finding note"}}
		r.Decisions = map[int]string{0: "reject"}
		r.Requests = []string{"Old request"}
		return nil
	})
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(503) }))
	defer provider.Close()
	s.cfg.OpenAIAPIKey = "test"
	s.cfg.OpenAIBaseURL = provider.URL
	before, _ := s.teams.Balance(ctx, a.ID)
	w := callFixture(s, cookies, "POST", "/api/v1/investigation", `{"repo_id":99,"review_id":"old-review","finding_id":"","request":"Review the whole repository"}`)
	after, _ := s.teams.Balance(ctx, a.ID)
	var response struct {
		ReviewID  string               `json:"review_id"`
		FindingID string               `json:"finding_id"`
		Feedback  []reviewFeedback     `json:"feedback"`
		Requests  []string             `json:"requests"`
		Report    investigation.Report `json:"report"`
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &response) != nil || response.ReviewID == "old-review" || response.ReviewID == "" || response.FindingID != "" || len(response.Feedback) != 0 || len(response.Requests) != 0 || len(response.Report.Notes) != 0 || before != after {
		t.Fatalf("stale context or charge: %d %s", w.Code, w.Body.String())
	}
	rec, err := s.reviewRead(ctx, a.ID, 99)
	if err != nil || rec.ID != response.ReviewID || rec.FindingID != "" || len(rec.Report.Notes) != 0 || len(rec.Decisions) != 0 {
		t.Fatalf("reset not persisted: %+v %v", rec, err)
	}
}

func TestInvestigationBillingImportRolesReconciliationAndPreservation(t *testing.T) {
	s, _, a := signedFixture(t)
	ctx := context.Background()
	owner := teams.Identity{ID: 7, Login: "alice", Emails: []string{"alice@example.com"}}
	_ = s.teams.Bind(ctx, a.ID, 99)
	_ = s.activeStore().UpsertRepository(ctx, domain.Repository{ID: 99, FullName: "owner/repo", IsEnabled: true})
	memberCookies := func(id int64, role string) []*http.Cookie {
		t.Helper()
		login := fmt.Sprintf("user%d", id)
		email := login + "@example.com"
		i := teams.Identity{ID: id, Login: login, Emails: []string{email}}
		token, e := s.teams.Invite(ctx, a.ID, owner, email, role)
		if e != nil {
			t.Fatal(e)
		}
		if _, e = s.teams.Join(ctx, i, token); e != nil {
			t.Fatal(e)
		}
		user := sessionUser{SID: login, GitHubID: id, Login: login, Emails: i.Emails}
		s.saveUserToken(user.SID, user.Login, "oauth-token")
		w := httptest.NewRecorder()
		r := httptest.NewRequest("GET", "http://example.com/", nil)
		s.writeSession(w, r, user)
		return append(w.Result().Cookies(), &http.Cookie{Name: teamCookie, Value: a.ID})
	}
	admin := memberCookies(8, "admin")
	member := memberCookies(9, "member")
	day := time.Now().UTC().Add(-24 * time.Hour)
	d := day.Format("2006-01-02")
	otherDay := day.Add(-24 * time.Hour).Format("2006-01-02")
	start := time.Date(day.Year(), day.Month(), day.Day(), 23, 15, 0, 0, time.UTC).In(time.FixedZone("UTC+530", 19800))
	if err := s.activeStore().RecordWorkflowJobs(ctx, []domain.WorkflowJob{{ID: 77, RepoID: 99, RunID: 1, StartedAt: start, EstimatedCostUSD: 1.4}}); err != nil {
		t.Fatal(err)
	}
	item := func(date, repo, quantity, gross, discount, net string) string {
		return fmt.Sprintf(`{"date":%q,"product":"Actions","unitType":"minutes","organizationName":"owner","repositoryName":%q,%s"pricePerUnit":0.01,"grossAmount":%s,"discountAmount":%s,"netAmount":%s}`, date, repo, quantity, gross, discount, net)
	}
	matched := item(d, "repo", `"quantity":120,`, "1.20", "0.30", "0.90")
	unmatched := item(otherDay, "repo", `"quantity":100,`, "1", "0", "1")
	otherRepo := item(d, "different", `"quantity":900,`, "9", "0", "9")
	post := func(c []*http.Cookie, rows ...string) *httptest.ResponseRecorder {
		return callFixture(s, c, "POST", "/api/v1/investigation/billing?repo_id=99", `{"usageItems":[`+strings.Join(rows, ",")+`]}`)
	}
	before, _ := s.teams.Balance(ctx, a.ID)
	w := post(admin, matched, unmatched, otherRepo)
	var response struct {
		Billing billingSummary `json:"billing"`
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &response) != nil {
		t.Fatalf("admin import: %d %s", w.Code, w.Body.String())
	}
	b := response.Billing
	if b.From != d || b.To != d || b.MatchedDays != 1 || b.ImportedDays != 2 || math.Abs(b.Actual-.9) > 1e-9 || math.Abs(b.Gross-1.2) > 1e-9 || math.Abs(b.Discount-.3) > 1e-9 || math.Abs(b.Estimated-1.4) > 1e-9 || b.Minutes != 120 {
		t.Fatalf("incorrect UTC reconciliation: %+v", b)
	}
	for _, bad := range []string{unmatched, item(d, "repo", "", "1", "0", "1"), item(d, "repo", `"quantity":100,`, "1", "0.4", "1"), item(d, "repo", `"quantity":100,`, "2", "0", "2")} {
		w = post(admin, bad)
		if w.Code != 400 {
			t.Fatalf("invalid import: %d %s", w.Code, w.Body.String())
		}
		rec, e := s.reviewRead(ctx, a.ID, 99)
		if e != nil || rec.Billing == nil || rec.Billing.Actual != b.Actual || rec.Billing.ImportedAt != b.ImportedAt {
			t.Fatalf("prior billing erased: %+v %v", rec.Billing, e)
		}
	}
	// An unknown-rate job makes the entire day ineligible for reconciliation.
	if err := s.activeStore().RecordWorkflowJobs(ctx, []domain.WorkflowJob{{ID: 78, RepoID: 99, RunID: 2, StartedAt: start, RunnerLabels: []string{"private-pool"}, BilledMinutes: 10, RatePerMinUSD: .006, EstimatedCostUSD: .06}}); err != nil {
		t.Fatal(err)
	}
	if w = post(admin, matched); w.Code != 400 {
		t.Fatalf("incomplete day accepted: %d %s", w.Code, w.Body.String())
	}
	if rec, e := s.reviewRead(ctx, a.ID, 99); e != nil || rec.Billing == nil || rec.Billing.Estimated != b.Estimated {
		t.Fatalf("prior billing changed: %+v %v", rec.Billing, e)
	}
	if w = post(member, matched); w.Code != 403 {
		t.Fatalf("member import: %d %s", w.Code, w.Body.String())
	}
	after, _ := s.teams.Balance(ctx, a.ID)
	if before != after {
		t.Fatalf("billing consumed credits: %d -> %d", before, after)
	}
}

func TestStepProfileAccessAndCredits(t *testing.T) {
	s, cookies, a := signedFixture(t)
	ctx := t.Context()
	repo := domain.Repository{ID: 99, FullName: "team/repo", IsEnabled: true}
	if err := s.teams.Bind(ctx, a.ID, 99); err != nil {
		t.Fatal(err)
	}
	st := s.activeStore()
	if err := st.UpsertRepository(ctx, repo); err != nil {
		t.Fatal(err)
	}
	file := domain.WorkflowFile{ID: "steps", RepoID: 99, Path: "ci.yml", GitHubWorkflowID: 51, RawYAML: []byte("on: push\njobs:\n  test:\n    runs-on: ubuntu-latest\n    steps:\n      - run: npm ci\n")}
	if err := st.UpsertWorkflowFile(ctx, file); err != nil {
		t.Fatal(err)
	}
	start := time.Now().UTC().Add(-time.Hour)
	r := domain.WorkflowRun{ID: 8000001, RepoID: 99, WorkflowID: 51, RunAttempt: 1, Event: "push", CreatedAt: start, Conclusion: "success"}
	if err := st.RecordWorkflowRuns(ctx, []domain.WorkflowRun{r}); err != nil {
		t.Fatal(err)
	}
	job := domain.WorkflowJob{ID: 8000002, RepoID: 99, RunID: r.ID, WorkflowID: 51, RunAttempt: 1, RunnerLabels: []string{"ubuntu-latest"}, Name: "test", Conclusion: "success", StartedAt: start, CompletedAt: start.Add(120 * time.Second), Steps: []domain.JobStep{{Number: 2, Name: "Run npm ci", Conclusion: "success", DurationSeconds: 42}}}
	if err := st.RecordWorkflowJobs(ctx, []domain.WorkflowJob{job}); err != nil {
		t.Fatal(err)
	}
	path := "/api/v1/investigation?repo_id=99"
	before, _ := s.teams.Balance(ctx, a.ID)
	w := callFixture(s, cookies, "GET", path, "")
	after, _ := s.teams.Balance(ctx, a.ID)
	if w.Code != 200 || before != after || !strings.Contains(w.Body.String(), `"share":35`) || !strings.Contains(w.Body.String(), "8000002") {
		t.Fatalf("profile read status=%d balance=%d/%d body=%s", w.Code, before, after, w.Body.String())
	}
	for _, disabled := range []bool{true, false} {
		repo.IsEnabled = !disabled
		if err := st.UpsertRepository(ctx, repo); err != nil {
			t.Fatal(err)
		}
		if !disabled {
			if err := s.teams.Unbind(ctx, a.ID, 99); err != nil {
				t.Fatal(err)
			}
			other, err := s.teams.Create(ctx, teams.Identity{ID: 8, Login: "bob", Emails: []string{"bob@example.com"}}, "Second")
			if err != nil {
				t.Fatal(err)
			}
			if err = s.teams.Bind(ctx, other.ID, 99); err != nil {
				t.Fatal(err)
			}
		}
		w = callFixture(s, cookies, "GET", path, "")
		if w.Code == 200 || strings.Contains(w.Body.String(), "8000002") || strings.Contains(w.Body.String(), "profile") {
			t.Fatalf("leak after access change %s", w.Body.String())
		}
	}
}
