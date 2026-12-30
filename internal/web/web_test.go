package web_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/trimci/trimci/internal/domain"
	"github.com/trimci/trimci/internal/ghapp"
	"github.com/trimci/trimci/internal/queue"
	"github.com/trimci/trimci/internal/store"
	"github.com/trimci/trimci/internal/web"
)

func TestWebServer_GitHubAndStripeWebhooksPortalAndAnalyzeAPI(t *testing.T) {
	t.Parallel()

	st := store.NewMemoryStore()
	_ = st.UpsertOrganization(context.Background(), domain.Organization{
		ID:          "org_1",
		GitHubOrgID: 123,
		Login:       "stripe-customer-org",
		Plan:        domain.PlanFree,
	})
	mq := queue.NewMemoryQueue()

	ghSecret := "gh_secret_123"
	stripeSecret := "whsec_stripe_456"

	srv, err := web.NewServer(web.ServerConfig{
		GitHubWebhookSecret: ghSecret,
		StripeWebhookSecret: stripeSecret,
		Store:               st,
		Queue:               mq,
	})
	if err != nil {
		t.Fatalf("NewServer error: %v", err)
	}
	h := srv.Handler()

	// 1. Health & Security Headers + X-Request-Id canonical header echo
	reqH := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	reqH.Header.Set("X-Request-Id", "req_test_ping")
	recH := httptest.NewRecorder()
	h.ServeHTTP(recH, reqH)
	if recH.Code != http.StatusOK || recH.Header().Get("X-Request-Id") != "req_test_ping" || recH.Header().Get("X-Frame-Options") != "DENY" {
		t.Fatalf("unexpected healthz response or missing security headers: code=%d headers=%v", recH.Code, recH.Header())
	}

	// 2. Embedded 3-Screen Portal HTML render (`/`, `/audit`, `/settings`)
	for _, route := range []string{"/", "/audit", "/settings"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, route, nil))
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Trim") {
			t.Fatalf("expected 200 HTML on %s, got %d", route, rec.Code)
		}
	}

	// 3. Instant JSON Analyze & Surgical Patch API (`/api/v1/analyze-yaml`)
	apiBody, _ := json.Marshal(map[string]string{
		"path": ".github/workflows/ci.yml",
		"yaml": "name: CI\non: [push, pull_request]\njobs:\n  lint:\n    runs-on: macos-latest\n    steps:\n      - run: echo ok\n",
	})
	recAPI := httptest.NewRecorder()
	h.ServeHTTP(recAPI, httptest.NewRequest(http.MethodPost, "/api/v1/analyze-yaml", bytes.NewReader(apiBody)))
	if recAPI.Code != http.StatusOK || !strings.Contains(recAPI.Body.String(), "MACOS_WINDOWS_OVERKILL") {
		t.Fatalf("expected MACOS_WINDOWS_OVERKILL finding from API, got %d: %s", recAPI.Code, recAPI.Body.String())
	}

	// 4. GitHub Webhook HMAC + Idempotency Deduplication + Async Queue Enqueue
	ghPayload := []byte(`{"action":"created","installation":{"id":99},"repositories":[{"name":"api","full_name":"acme/api"}]}`)
	ghSig := ghapp.ComputeWebhookSignature([]byte(ghSecret), ghPayload)

	sendGH := func(sig, deliv string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, "/webhooks/github", bytes.NewReader(ghPayload))
		r.Header.Set("X-Hub-Signature-256", sig)
		r.Header.Set("X-GitHub-Delivery", deliv)
		r.Header.Set("X-GitHub-Event", "installation")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}

	if bad := sendGH("sha256=deadbeef", "d-1"); bad.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on bad GitHub HMAC, got %d", bad.Code)
	}
	if ok1 := sendGH(ghSig, "d-1"); ok1.Code != http.StatusAccepted {
		t.Fatalf("expected 202 Accepted on valid GitHub webhook, got %d: %s", ok1.Code, ok1.Body.String())
	}
	// Exact same X-GitHub-Delivery sent twice must return 200 duplicate_ignored without double-queuing!
	if dup := sendGH(ghSig, "d-1"); dup.Code != http.StatusOK || !strings.Contains(dup.Body.String(), "duplicate_ignored") {
		t.Fatalf("expected duplicate_ignored on replay delivery d-1, got %d: %s", dup.Code, dup.Body.String())
	}

	// 5. Stripe Webhook Signature + Replay Attack Defense + Plan Upgrade
	stripePayload := []byte(`{"type":"checkout.session.completed","data":{"object":{"customer":"cus_999","metadata":{"github_org_login":"stripe-customer-org","plan_tier":"team"}}}}`)

	// Expired timestamp (10 mins old > 5m replay window) MUST be rejected!
	oldStripeSig := web.ComputeStripeSignature(stripeSecret, stripePayload, time.Now().UTC().Add(-10*time.Minute))
	reqOld := httptest.NewRequest(http.MethodPost, "/webhooks/stripe", bytes.NewReader(stripePayload))
	reqOld.Header.Set("Stripe-Signature", oldStripeSig)
	recOld := httptest.NewRecorder()
	h.ServeHTTP(recOld, reqOld)
	if recOld.Code != http.StatusUnauthorized {
		t.Fatalf("REPLAY ATTACK ESCAPED: expected 401 on 10m old Stripe webhook, got %d", recOld.Code)
	}

	// Fresh valid Stripe signature upgrades org plan to `team`!
	freshSig := web.ComputeStripeSignature(stripeSecret, stripePayload, time.Now().UTC())
	reqFresh := httptest.NewRequest(http.MethodPost, "/webhooks/stripe", bytes.NewReader(stripePayload))
	reqFresh.Header.Set("Stripe-Signature", freshSig)
	recFresh := httptest.NewRecorder()
	h.ServeHTTP(recFresh, reqFresh)
	if recFresh.Code != http.StatusOK {
		t.Fatalf("expected 200 on valid Stripe webhook, got %d: %s", recFresh.Code, recFresh.Body.String())
	}

	org, err := st.GetOrganizationByLogin(context.Background(), "stripe-customer-org")
	if err != nil || org.Plan != domain.PlanTeam {
		t.Fatalf("expected org upgraded to PlanTeam, got %+v err=%v", org, err)
	}
}

func TestWebServer_CSRFGuardPerIPRateLimiterAndSecretRedaction(t *testing.T) {
	t.Parallel()

	srv, err := web.NewServer(web.ServerConfig{
		PublicRatePerSec: 1.0,
		PublicBurst:      2,
	})
	if err != nil {
		t.Fatalf("NewServer error: %v", err)
	}
	h := srv.Handler()

	// 1. Cross-Origin Browser Form POST to /audit MUST be blocked with 403 Forbidden (CSRF defense)
	csrfReq := httptest.NewRequest(http.MethodPost, "/audit", strings.NewReader("yaml=name:+CI"))
	csrfReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	csrfReq.Header.Set("Sec-Fetch-Site", "cross-site")
	csrfRec := httptest.NewRecorder()
	h.ServeHTTP(csrfRec, csrfReq)
	if csrfRec.Code != http.StatusForbidden {
		t.Fatalf("CSRF ESCAPED: expected 403 Forbidden on cross-site POST /audit, got %d", csrfRec.Code)
	}

	// 2. Hardcoded GitHub PAT pasted into /api/v1/analyze-yaml triggers secret_warnings & CSP header is present
	secretYAML := "name: CI\non: [push]\njobs:\n  build:\n    runs-on: macos-latest\n    steps:\n      - run: |\n          curl -H 'Authorization: token ghp_1234567890abcdefghijklmnopqrstuvwx' https://api.github.com\n"
	bodyBytes, _ := json.Marshal(map[string]string{"yaml": secretYAML})

	req1 := httptest.NewRequest(http.MethodPost, "/api/v1/analyze-yaml", bytes.NewReader(bodyBytes))
	req1.RemoteAddr = "198.51.100.42:50001"
	rec1 := httptest.NewRecorder()
	h.ServeHTTP(rec1, req1)
	if rec1.Code != http.StatusOK {
		t.Fatalf("expected 200 on first request, got %d: %s", rec1.Code, rec1.Body.String())
	}
	if rec1.Header().Get("Content-Security-Policy") == "" {
		t.Fatalf("expected Content-Security-Policy header set on responses")
	}
	if !strings.Contains(rec1.Body.String(), `"github_token"`) || strings.Contains(rec1.Body.String(), "ghp_1234567890abcdefghijklmnopqrstuvwx") {
		t.Fatalf("expected github_token warning AND zero raw secret reflection in diff, got:\n%s", rec1.Body.String())
	}

	// 3. Exhaust burst=2 from 198.51.100.42; 3rd immediate call MUST return 429 Too Many Requests + Retry-After!
	req2 := httptest.NewRequest(http.MethodPost, "/api/v1/analyze-yaml", bytes.NewReader(bodyBytes))
	req2.RemoteAddr = "198.51.100.42:50002"
	h.ServeHTTP(httptest.NewRecorder(), req2)

	req3 := httptest.NewRequest(http.MethodPost, "/api/v1/analyze-yaml", bytes.NewReader(bodyBytes))
	req3.RemoteAddr = "198.51.100.42:50003"
	rec3 := httptest.NewRecorder()
	h.ServeHTTP(rec3, req3)
	if rec3.Code != http.StatusTooManyRequests || rec3.Header().Get("Retry-After") != "1" {
		t.Fatalf("expected 429 Too Many Requests with Retry-After=1 on burst exhaustion, got code=%d headers=%v", rec3.Code, rec3.Header())
	}

	// Independent IP 203.0.113.99 must still succeed unimpeded!
	reqOther := httptest.NewRequest(http.MethodPost, "/api/v1/analyze-yaml", bytes.NewReader(bodyBytes))
	reqOther.RemoteAddr = "203.0.113.99:40000"
	recOther := httptest.NewRecorder()
	h.ServeHTTP(recOther, reqOther)
	if recOther.Code != http.StatusOK {
		t.Fatalf("expected independent IP 203.0.113.99 to succeed, got %d", recOther.Code)
	}
}

func TestWebServer_InteractiveControlPlaneAssetsDemoSeedPRLifecycleAndFirewallAPI(t *testing.T) {
	t.Parallel()

	srv, err := web.NewServer(web.ServerConfig{})
	if err != nil {
		t.Fatalf("NewServer error: %v", err)
	}
	h := srv.Handler()

	// 1. Embedded static CSS & JS bundles must serve cleanly with 200 OK under strict CSP
	for _, asset := range []string{"/static/app.css", "/static/app.js"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, asset, nil))
		if rec.Code != http.StatusOK || rec.Body.Len() < 500 {
			t.Fatalf("expected embedded asset %s served (200 OK), got code=%d len=%d", asset, rec.Code, rec.Body.Len())
		}
	}

	// 2. Seed interactive demo workspace & inspect /api/v1/dashboard
	recSeed := httptest.NewRecorder()
	h.ServeHTTP(recSeed, httptest.NewRequest(http.MethodPost, "/api/v1/demo/seed", nil))
	if recSeed.Code != http.StatusOK {
		t.Fatalf("expected /api/v1/demo/seed 200 OK, got %d: %s", recSeed.Code, recSeed.Body.String())
	}

	var dash struct {
		RepoCount          int              `json:"repo_count"`
		RealizedMonthlyUSD float64          `json:"realized_monthly_usd"`
		Findings           []domain.Finding `json:"findings"`
	}
	if jErr := json.Unmarshal(recSeed.Body.Bytes(), &dash); jErr != nil {
		t.Fatalf("failed decoding dashboard JSON: %v", jErr)
	}
	if dash.RepoCount < 2 || len(dash.Findings) < 4 || dash.RealizedMonthlyUSD <= 0 {
		t.Fatalf("expected seeded repos/findings/realized savings, got repos=%d findings=%d realized=%.2f",
			dash.RepoCount, len(dash.Findings), dash.RealizedMonthlyUSD)
	}

	// 3. Drive an open finding through Silent Draft PR -> Live CI Benchmark Pass -> Merge into Realized Savings!
	var openFindingID string
	for _, f := range dash.Findings {
		if f.Status == domain.FindingOpen {
			openFindingID = f.ID
			break
		}
	}
	if openFindingID == "" {
		t.Fatalf("expected at least one open finding in seeded workspace")
	}

	for _, action := range []string{"open_draft_pr", "simulate_ci_pass", "simulate_ci_pass", "merge_pr"} {
		actBody, _ := json.Marshal(map[string]string{"finding_id": openFindingID, "action": action})
		recAct := httptest.NewRecorder()
		h.ServeHTTP(recAct, httptest.NewRequest(http.MethodPost, "/api/v1/findings/action", bytes.NewReader(actBody)))
		if recAct.Code != http.StatusOK {
			t.Fatalf("action %s failed with %d: %s", action, recAct.Code, recAct.Body.String())
		}
	}

	recAfter := httptest.NewRecorder()
	h.ServeHTTP(recAfter, httptest.NewRequest(http.MethodGet, "/api/v1/dashboard", nil))
	var dashAfter struct {
		RealizedMonthlyUSD float64 `json:"realized_monthly_usd"`
	}
	_ = json.Unmarshal(recAfter.Body.Bytes(), &dashAfter)
	if dashAfter.RealizedMonthlyUSD <= dash.RealizedMonthlyUSD {
		t.Fatalf("expected merging PR to increase RealizedMonthlyUSD (before=%.2f after=%.2f)",
			dash.RealizedMonthlyUSD, dashAfter.RealizedMonthlyUSD)
	}

	// 4. Shift-Left PR Cost Firewall API catches ubuntu -> macOS regression
	fwBody, _ := json.Marshal(map[string]any{
		"before_yaml":  "name: CI\non: [pull_request]\njobs:\n  test:\n    runs-on: ubuntu-latest\n    steps:\n      - run: go test ./...\n",
		"after_yaml":   "name: CI\non: [push, pull_request]\njobs:\n  test:\n    runs-on: macos-latest\n    steps:\n      - run: go test ./...\n",
		"monthly_runs": 150,
	})
	recFW := httptest.NewRecorder()
	h.ServeHTTP(recFW, httptest.NewRequest(http.MethodPost, "/api/v1/firewall/evaluate", bytes.NewReader(fwBody)))
	if recFW.Code != http.StatusOK || !strings.Contains(recFW.Body.String(), `"has_cost_increase":true`) {
		t.Fatalf("expected firewall API to flag cost increase, got %d: %s", recFW.Code, recFW.Body.String())
	}

	// 5. Reject malformed / path-traversal owner/repo slugs on /api/v1/audit-github
	badRepo, _ := json.Marshal(map[string]string{"repo": "../../etc/passwd"})
	recBad := httptest.NewRecorder()
	h.ServeHTTP(recBad, httptest.NewRequest(http.MethodPost, "/api/v1/audit-github", bytes.NewReader(badRepo)))
	if recBad.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 Bad Request on invalid owner/repo slug, got %d", recBad.Code)
	}
}

func TestDashboardMarksSampleRepositories(t *testing.T) {
	t.Parallel()

	srv, err := web.NewServer(web.ServerConfig{})
	if err != nil {
		t.Fatalf("NewServer error: %v", err)
	}
	h := srv.Handler()

	recSeed := httptest.NewRecorder()
	h.ServeHTTP(recSeed, httptest.NewRequest(http.MethodPost, "/api/v1/demo/seed", nil))
	if recSeed.Code != http.StatusOK {
		t.Fatalf("seed failed: %d %s", recSeed.Code, recSeed.Body.String())
	}

	var dash struct {
		Repositories []struct {
			Repository struct {
				ID       int64  `json:"id"`
				FullName string `json:"full_name"`
			} `json:"repository"`
			IsSample bool `json:"is_sample"`
		} `json:"repositories"`
	}
	if err := json.Unmarshal(recSeed.Body.Bytes(), &dash); err != nil {
		t.Fatalf("decode dashboard: %v", err)
	}
	if len(dash.Repositories) < 2 {
		t.Fatalf("expected sample repositories, got %d", len(dash.Repositories))
	}
	seen := map[int64]bool{}
	for _, rv := range dash.Repositories {
		if rv.Repository.ID == 101 || rv.Repository.ID == 102 {
			if !rv.IsSample {
				t.Fatalf("expected is_sample true for %s", rv.Repository.FullName)
			}
			seen[rv.Repository.ID] = true
		} else if rv.IsSample {
			t.Fatalf("unexpected is_sample for %s", rv.Repository.FullName)
		}
	}
	if !seen[101] || !seen[102] {
		t.Fatalf("expected both sample repos in dashboard, got %+v", seen)
	}
}

func TestSimulatedFindingActionsRejectedForNonSampleRepo(t *testing.T) {
	t.Parallel()

	st := store.NewMemoryStore()
	ctx := context.Background()
	srv, err := web.NewServer(web.ServerConfig{Store: st})
	if err != nil {
		t.Fatalf("NewServer error: %v", err)
	}
	h := srv.Handler()

	userRepo := domain.Repository{
		ID:            555,
		FullName:      "cli/cli",
		DefaultBranch: "main",
		IsPrivate:     false,
		IsEnabled:     true,
		Config:        domain.DefaultRepoConfig(),
	}
	if err := st.UpsertRepository(ctx, userRepo); err != nil {
		t.Fatalf("upsert user repo: %v", err)
	}
	finding, err := st.UpsertFinding(ctx, domain.Finding{
		ID:                   "fnd_user_1",
		RepoID:               userRepo.ID,
		WorkflowPath:         ".github/workflows/ci.yml",
		RuleID:               domain.RuleMacOSWindowsOverkill,
		Status:               domain.FindingOpen,
		EstMonthlySavingsUSD: 12.5,
		Title:                "Use Linux runners",
	})
	if err != nil {
		t.Fatalf("upsert finding: %v", err)
	}

	for _, action := range []string{"open_draft_pr", "simulate_ci_pass", "merge_pr"} {
		body, _ := json.Marshal(map[string]string{"finding_id": finding.ID, "action": action})
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/findings/action", bytes.NewReader(body)))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("action %s: expected 400, got %d: %s", action, rec.Code, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), `"error_code":"invalid_input"`) {
			t.Fatalf("action %s: expected invalid_input, got %s", action, rec.Body.String())
		}
	}

	got, err := st.GetFinding(ctx, finding.ID)
	if err != nil {
		t.Fatalf("get finding: %v", err)
	}
	if got.Status != domain.FindingOpen {
		t.Fatalf("expected finding to stay open, got %s", got.Status)
	}
	prs, _ := st.ListOptimizationPRs(ctx, userRepo.ID)
	if len(prs) != 0 {
		t.Fatalf("expected no pull requests after rejected actions, got %d", len(prs))
	}
	savings, _ := st.ListRealizedSavings(ctx)
	if len(savings) != 0 {
		t.Fatalf("expected no savings after rejected actions, got %d", len(savings))
	}

	snoozeBody, _ := json.Marshal(map[string]string{"finding_id": finding.ID, "action": "snooze_30d"})
	recSnooze := httptest.NewRecorder()
	h.ServeHTTP(recSnooze, httptest.NewRequest(http.MethodPost, "/api/v1/findings/action", bytes.NewReader(snoozeBody)))
	if recSnooze.Code != http.StatusOK {
		t.Fatalf("snooze should stay allowed, got %d: %s", recSnooze.Code, recSnooze.Body.String())
	}
}

func TestResetSampleDataPreservesUserRepoAndDoesNotDuplicateSavings(t *testing.T) {
	t.Parallel()

	st := store.NewMemoryStore()
	ctx := context.Background()
	srv, err := web.NewServer(web.ServerConfig{Store: st})
	if err != nil {
		t.Fatalf("NewServer error: %v", err)
	}
	h := srv.Handler()

	recSeed := httptest.NewRecorder()
	h.ServeHTTP(recSeed, httptest.NewRequest(http.MethodPost, "/api/v1/demo/seed", nil))
	if recSeed.Code != http.StatusOK {
		t.Fatalf("seed failed: %d %s", recSeed.Code, recSeed.Body.String())
	}

	userRepo := domain.Repository{
		ID:            777,
		FullName:      "acme/widgets",
		DefaultBranch: "main",
		IsEnabled:     true,
		Config:        domain.DefaultRepoConfig(),
	}
	if err := st.UpsertRepository(ctx, userRepo); err != nil {
		t.Fatalf("upsert user repo: %v", err)
	}
	if err := st.UpsertWorkflowFile(ctx, domain.WorkflowFile{
		ID:      "wf_user",
		RepoID:  userRepo.ID,
		Path:    ".github/workflows/ci.yml",
		RawYAML: []byte("name: CI\n"),
	}); err != nil {
		t.Fatalf("upsert workflow: %v", err)
	}
	if err := st.RecordWorkflowRuns(ctx, []domain.WorkflowRun{{
		ID: 9001, RepoID: userRepo.ID, WorkflowPath: ".github/workflows/ci.yml", Event: "push", Status: "completed", Conclusion: "success",
	}}); err != nil {
		t.Fatalf("record run: %v", err)
	}
	if err := st.RecordWorkflowJobs(ctx, []domain.WorkflowJob{{
		ID: 90011, RunID: 9001, RepoID: userRepo.ID, Name: "test", Conclusion: "success", DurationSeconds: 40, BilledMinutes: 1,
	}}); err != nil {
		t.Fatalf("record job: %v", err)
	}
	if err := st.SaveCacheSnapshot(ctx, domain.CacheSnapshot{RepoID: userRepo.ID, ActiveCount: 3, ActiveSizeBytes: 1024}); err != nil {
		t.Fatalf("save cache: %v", err)
	}
	finding, err := st.UpsertFinding(ctx, domain.Finding{
		ID: "fnd_user_keep", RepoID: userRepo.ID, WorkflowPath: ".github/workflows/ci.yml",
		RuleID: domain.RuleMissingJobTimeout, Status: domain.FindingOpen, Title: "Add a time limit",
	})
	if err != nil {
		t.Fatalf("upsert finding: %v", err)
	}
	if err := st.UpsertOptimizationPR(ctx, domain.OptimizationPR{
		ID: "pr_user_keep", FindingID: finding.ID, RepoID: userRepo.ID, GitHubPRNumber: 12, State: domain.PRStateDraft,
	}); err != nil {
		t.Fatalf("upsert pr: %v", err)
	}
	if err := st.RecordBenchmark(ctx, domain.PRBenchmark{ID: "bm_user", PRID: "pr_user_keep", PassNumber: 1, Conclusion: "success"}); err != nil {
		t.Fatalf("record benchmark: %v", err)
	}
	if err := st.RecordRealizedSavings(ctx, domain.RealizedSavings{
		ID: "sav_user", PRID: "pr_user_keep", RepoID: userRepo.ID, RealizedMonthlyUSD: 9.5, PostMergeRunsCount: 10,
	}); err != nil {
		t.Fatalf("record savings: %v", err)
	}

	reset := func() {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/demo/seed", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("reset failed: %d %s", rec.Code, rec.Body.String())
		}
	}
	reset()
	reset()

	if _, err := st.GetRepository(ctx, userRepo.ID); err != nil {
		t.Fatalf("user repo missing after reset: %v", err)
	}
	wfs, _ := st.ListWorkflowFiles(ctx, userRepo.ID)
	if len(wfs) != 1 {
		t.Fatalf("expected user workflow preserved, got %d", len(wfs))
	}
	runs, _ := st.ListWorkflowRuns(ctx, userRepo.ID, time.Time{})
	if len(runs) != 1 {
		t.Fatalf("expected user run preserved, got %d", len(runs))
	}
	jobs, _ := st.ListWorkflowJobs(ctx, userRepo.ID, time.Time{})
	if len(jobs) != 1 {
		t.Fatalf("expected user job preserved, got %d", len(jobs))
	}
	if _, ok, _ := st.LatestCacheSnapshot(ctx, userRepo.ID); !ok {
		t.Fatalf("expected user cache snapshot preserved")
	}
	if _, err := st.GetFinding(ctx, finding.ID); err != nil {
		t.Fatalf("user finding missing after reset: %v", err)
	}
	prs, _ := st.ListOptimizationPRs(ctx, userRepo.ID)
	if len(prs) != 1 || prs[0].ID != "pr_user_keep" {
		t.Fatalf("expected user PR preserved, got %+v", prs)
	}
	bms, _ := st.ListBenchmarksForPR(ctx, "pr_user_keep")
	if len(bms) != 1 {
		t.Fatalf("expected user benchmark preserved, got %d", len(bms))
	}

	allSavings, _ := st.ListRealizedSavings(ctx)
	userSavings := 0
	sampleSavings := 0
	for _, rs := range allSavings {
		if rs.RepoID == userRepo.ID {
			userSavings++
		}
		if rs.RepoID == 101 || rs.RepoID == 102 {
			sampleSavings++
		}
	}
	if userSavings != 1 {
		t.Fatalf("expected user savings preserved once, got %d", userSavings)
	}
	if sampleSavings != 1 {
		t.Fatalf("expected one sample savings row after repeated resets, got %d", sampleSavings)
	}

	samplePRs := 0
	allPRs, _ := st.ListAllOptimizationPRs(ctx)
	for _, pr := range allPRs {
		if pr.RepoID == 101 || pr.RepoID == 102 {
			samplePRs++
		}
	}
	if samplePRs != 3 {
		t.Fatalf("expected 3 sample pull requests after repeated resets, got %d", samplePRs)
	}
}

func TestSampleSavingsReconcileWithLedgerFormula(t *testing.T) {
	t.Parallel()

	srv, err := web.NewServer(web.ServerConfig{})
	if err != nil {
		t.Fatalf("NewServer error: %v", err)
	}
	h := srv.Handler()

	recSeed := httptest.NewRecorder()
	h.ServeHTTP(recSeed, httptest.NewRequest(http.MethodPost, "/api/v1/demo/seed", nil))
	if recSeed.Code != http.StatusOK {
		t.Fatalf("seed failed: %d %s", recSeed.Code, recSeed.Body.String())
	}

	var dash struct {
		Findings []domain.Finding        `json:"findings"`
		PRs      []domain.OptimizationPR `json:"prs"`
		Realized []struct {
			PRID                string  `json:"pr_id"`
			RepoID              int64   `json:"repo_id"`
			BaselineCostPerRun  float64 `json:"baseline_cost_per_run"`
			PostMergeCostPerRun float64 `json:"post_merge_cost_per_run"`
			PostMergeRunsCount  int     `json:"post_merge_runs_count"`
			RealizedMonthlyUSD  float64 `json:"realized_monthly_usd"`
		} `json:"realized_savings"`
	}
	if err := json.Unmarshal(recSeed.Body.Bytes(), &dash); err != nil {
		t.Fatalf("decode dashboard: %v", err)
	}
	if len(dash.Realized) == 0 {
		t.Fatalf("expected seeded realized savings")
	}

	findingsByID := map[string]domain.Finding{}
	for _, f := range dash.Findings {
		findingsByID[f.ID] = f
	}
	prsByID := map[string]domain.OptimizationPR{}
	for _, pr := range dash.PRs {
		prsByID[pr.ID] = pr
	}

	for _, rs := range dash.Realized {
		want := (rs.BaselineCostPerRun - rs.PostMergeCostPerRun) * float64(rs.PostMergeRunsCount) / 14.0 * 30.0
		want = float64(int(want*100+0.5)) / 100
		if diff := rs.RealizedMonthlyUSD - want; diff > 0.011 || diff < -0.011 {
			t.Fatalf("savings %.2f does not match formula %.2f (before=%.3f after=%.3f runs=%d)",
				rs.RealizedMonthlyUSD, want, rs.BaselineCostPerRun, rs.PostMergeCostPerRun, rs.PostMergeRunsCount)
		}
		pr, ok := prsByID[rs.PRID]
		if !ok {
			t.Fatalf("missing PR %s for savings", rs.PRID)
		}
		f, ok := findingsByID[pr.FindingID]
		if !ok {
			t.Fatalf("missing finding %s for PR %s", pr.FindingID, pr.ID)
		}
		delta := rs.RealizedMonthlyUSD - f.EstMonthlySavingsUSD
		if delta < 0 {
			delta = -delta
		}
		if delta > 1.0 {
			t.Fatalf("realized %.2f is not close to finding estimate %.2f", rs.RealizedMonthlyUSD, f.EstMonthlySavingsUSD)
		}
	}
}

func TestStripeWebhookCreatesMissingOrganization(t *testing.T) {
	t.Parallel()
	st := store.NewMemoryStore()
	secret := "whsec_stripe_456"
	srv, err := web.NewServer(web.ServerConfig{StripeWebhookSecret: secret, Store: st})
	if err != nil {
		t.Fatal(err)
	}
	payload := []byte(`{"type":"checkout.session.completed","data":{"object":{"customer":"cus_new","metadata":{"github_org_login":"new-paying-org","plan_tier":"team"}}}}`)
	req := httptest.NewRequest(http.MethodPost, "/webhooks/stripe", bytes.NewReader(payload))
	req.Header.Set("Stripe-Signature", web.ComputeStripeSignature(secret, payload, time.Now().UTC()))
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	org, err := st.GetOrganizationByLogin(context.Background(), "new-paying-org")
	if err != nil || org.Plan != domain.PlanTeam {
		t.Fatalf("expected missing org to be created on team plan, got %+v err=%v", org, err)
	}
}

func TestInstallationWebhookRecordsOrganization(t *testing.T) {
	t.Parallel()
	st := store.NewMemoryStore()
	secret := "gh_secret_123"
	srv, err := web.NewServer(web.ServerConfig{GitHubWebhookSecret: secret, Store: st, Queue: queue.NewMemoryQueue()})
	if err != nil {
		t.Fatal(err)
	}
	payload := []byte(`{"action":"created","installation":{"id":77,"account":{"id":9,"login":"acme"}},"repositories":[{"name":"api","full_name":"acme/api"}]}`)
	req := httptest.NewRequest(http.MethodPost, "/webhooks/github", bytes.NewReader(payload))
	req.Header.Set("X-Hub-Signature-256", ghapp.ComputeWebhookSignature([]byte(secret), payload))
	req.Header.Set("X-GitHub-Delivery", "install-1")
	req.Header.Set("X-GitHub-Event", "installation")
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("expected 202, got %d: %s", rec.Code, rec.Body.String())
	}
	if _, err := st.GetOrganizationByLogin(context.Background(), "acme"); err != nil {
		t.Fatalf("expected install webhook to create organization: %v", err)
	}
	if _, err := st.GetInstallation(context.Background(), 77); err != nil {
		t.Fatalf("expected install webhook to create installation: %v", err)
	}
}

func TestOAuthRequiredDashboardAndLocalExplain(t *testing.T) {
	t.Parallel()

	st := store.NewMemoryStore()
	srv, err := web.NewServer(web.ServerConfig{
		GitHubClientID:     "client",
		GitHubClientSecret: "secret",
		SessionSecret:      "test-session",
		Store:              st,
	})
	if err != nil {
		t.Fatal(err)
	}
	h := srv.Handler()

	recDash := httptest.NewRecorder()
	h.ServeHTTP(recDash, httptest.NewRequest(http.MethodGet, "/api/v1/dashboard", nil))
	if recDash.Code != http.StatusUnauthorized {
		t.Fatalf("expected unsigned dashboard to require sign-in, got %d", recDash.Code)
	}

	recSeed := httptest.NewRecorder()
	h.ServeHTTP(recSeed, httptest.NewRequest(http.MethodPost, "/api/v1/demo/seed", nil))
	if recSeed.Code != http.StatusForbidden {
		t.Fatalf("expected sample seed to be blocked when sign-in is required, got %d", recSeed.Code)
	}

	local, err := web.NewServer(web.ServerConfig{Store: store.NewMemoryStore()})
	if err != nil {
		t.Fatal(err)
	}
	lh := local.Handler()
	seed := httptest.NewRecorder()
	lh.ServeHTTP(seed, httptest.NewRequest(http.MethodPost, "/api/v1/demo/seed", nil))
	if seed.Code != http.StatusOK {
		t.Fatalf("seed failed: %d %s", seed.Code, seed.Body.String())
	}
	var dash struct {
		Findings []domain.Finding `json:"findings"`
	}
	if err := json.Unmarshal(seed.Body.Bytes(), &dash); err != nil || len(dash.Findings) == 0 {
		t.Fatalf("expected seeded findings")
	}
	body, _ := json.Marshal(map[string]string{"finding_id": dash.Findings[0].ID})
	recExplain := httptest.NewRecorder()
	lh.ServeHTTP(recExplain, httptest.NewRequest(http.MethodPost, "/api/v1/findings/explain", bytes.NewReader(body)))
	if recExplain.Code != http.StatusOK || !strings.Contains(recExplain.Body.String(), "answer") {
		t.Fatalf("expected local explanation, got %d %s", recExplain.Code, recExplain.Body.String())
	}

	chatBody, _ := json.Marshal(map[string]string{"finding_id": dash.Findings[0].ID, "question": "What does this change do?"})
	recChat := httptest.NewRecorder()
	lh.ServeHTTP(recChat, httptest.NewRequest(http.MethodPost, "/api/v1/chat", bytes.NewReader(chatBody)))
	if recChat.Code != http.StatusOK || !strings.Contains(recChat.Body.String(), "answer") {
		t.Fatalf("expected local chat answer, got %d %s", recChat.Code, recChat.Body.String())
	}
}

func TestUninstallWebhookHidesRepositoriesAndMergeEnqueuesSavings(t *testing.T) {
	t.Parallel()

	st := store.NewMemoryStore()
	ctx := context.Background()
	_ = st.UpsertOrganization(ctx, domain.Organization{ID: "org_acme", GitHubOrgID: 9, Login: "acme", Plan: domain.PlanFree})
	_ = st.UpsertInstallation(ctx, domain.Installation{ID: 77, OrgID: "org_acme"})
	_ = st.UpsertRepository(ctx, domain.Repository{ID: 501, InstallationID: 77, FullName: "acme/api", IsEnabled: true, IsPrivate: true})
	mq := queue.NewMemoryQueue()
	secret := "gh_secret_123"
	srv, err := web.NewServer(web.ServerConfig{GitHubWebhookSecret: secret, Store: st, Queue: mq})
	if err != nil {
		t.Fatal(err)
	}

	deleted := []byte(`{"action":"deleted","installation":{"id":77,"account":{"id":9,"login":"acme"}}}`)
	req := httptest.NewRequest(http.MethodPost, "/webhooks/github", bytes.NewReader(deleted))
	req.Header.Set("X-Hub-Signature-256", ghapp.ComputeWebhookSignature([]byte(secret), deleted))
	req.Header.Set("X-GitHub-Delivery", "uninstall-1")
	req.Header.Set("X-GitHub-Event", "installation")
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("expected 202, got %d: %s", rec.Code, rec.Body.String())
	}
	repo, err := st.GetRepository(ctx, 501)
	if err != nil || repo.IsEnabled {
		t.Fatalf("expected uninstall to disable repository, got %+v err=%v", repo, err)
	}

	merged := []byte(`{"action":"closed","installation":{"id":77},"repository":{"id":501,"full_name":"acme/api"},"pull_request":{"number":12,"merged":true,"merged_at":"2026-12-30T10:00:00Z"}}`)
	reqM := httptest.NewRequest(http.MethodPost, "/webhooks/github", bytes.NewReader(merged))
	reqM.Header.Set("X-Hub-Signature-256", ghapp.ComputeWebhookSignature([]byte(secret), merged))
	reqM.Header.Set("X-GitHub-Delivery", "merge-1")
	reqM.Header.Set("X-GitHub-Event", "pull_request")
	recM := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recM, reqM)
	if recM.Code != http.StatusAccepted {
		t.Fatalf("expected merge webhook 202, got %d: %s", recM.Code, recM.Body.String())
	}
	job, ok, err := mq.ClaimNext(ctx, time.Now().UTC())
	if err != nil || !ok || job == nil || job.Kind != queue.JobSavingsRecompute {
		t.Fatalf("expected merge to enqueue savings recompute, got %+v ok=%v err=%v", job, ok, err)
	}
}

func TestBillingCheckoutRequiresConfiguration(t *testing.T) {
	t.Parallel()
	srv, err := web.NewServer(web.ServerConfig{})
	if err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(map[string]string{"plan": "pro"})
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/billing/checkout", bytes.NewReader(body)))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected billing checkout to fail when Stripe is unset, got %d %s", rec.Code, rec.Body.String())
	}
}
