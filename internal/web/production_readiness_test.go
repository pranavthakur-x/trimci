package web

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/trimci/trimci/internal/obs"
	"github.com/trimci/trimci/internal/queue"
	"github.com/trimci/trimci/internal/store"
	"github.com/trimci/trimci/internal/teams"
)

func signStripePayload(secret string, ts time.Time, payload []byte) string {
	tStr := fmt.Sprintf("%d", ts.Unix())
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(tStr))
	_, _ = mac.Write([]byte("."))
	_, _ = mac.Write(payload)
	return "t=" + tStr + ",v1=" + hex.EncodeToString(mac.Sum(nil))
}

func TestPersistentEncryptedSessionsSurviveRestart(t *testing.T) {
	sharedSessions := NewMemorySessionStore()
	const secret = "super-secret-production-session-key-32-bytes"
	cfg := ServerConfig{
		GitHubClientID:     "client-id",
		GitHubClientSecret: "client-secret",
		SessionSecret:      secret,
		SessionStore:       sharedSessions,
		Store:              store.NewMemoryStore(),
		Metrics:            obs.NewMetrics(),
	}

	s1, err := NewServer(cfg)
	if err != nil {
		t.Fatalf("NewServer(s1): %v", err)
	}

	user := sessionUser{SID: "sid-restart-1", Login: "alice", GitHubID: 42}
	s1.saveUserToken(user.SID, user.Login, "gho_super_secret_oauth_token_12345")

	// Verify stored bytes in SessionStore are encrypted (no plaintext leak).
	login, ct, exp, ok, err := sharedSessions.GetSession(context.Background(), user.SID)
	if err != nil || !ok {
		t.Fatalf("expected session persisted in SessionStore, ok=%v err=%v", ok, err)
	}
	if login != "alice" || !exp.After(time.Now().UTC()) {
		t.Fatalf("unexpected persisted metadata: login=%q exp=%v", login, exp)
	}
	if bytes.Contains(ct, []byte("gho_super_secret_oauth_token_12345")) {
		t.Fatalf("stored session ciphertext must not contain plaintext token")
	}

	// Verify AAD tampering (wrong login) cannot decrypt.
	if _, decErr := decryptSessionToken([]byte(secret), user.SID, "bob", ct); decErr == nil {
		t.Fatalf("expected AAD mismatch to fail decryption")
	}

	// Mint session cookie from s1, then boot a fresh s2 (empty RAM cache, same SessionStore & secret).
	rec := httptest.NewRecorder()
	s1.writeSession(rec, httptest.NewRequest(http.MethodGet, "https://app.trimci.dev/", nil), user)
	cookie := rec.Result().Cookies()[0]

	s2, err := NewServer(cfg)
	if err != nil {
		t.Fatalf("NewServer(s2): %v", err)
	}
	req := httptest.NewRequest(http.MethodGet, "https://app.trimci.dev/api/v1/session", nil)
	req.AddCookie(cookie)
	gotUser, signedIn := s2.currentUser(req)
	if !signedIn || gotUser.Login != "alice" {
		t.Fatalf("expected session to survive server restart, signedIn=%v user=%+v", signedIn, gotUser)
	}
	if tok := s2.userTokenForSession(gotUser); tok != "gho_super_secret_oauth_token_12345" {
		t.Fatalf("expected decrypted OAuth token after restart, got %q", tok)
	}

	// Logout on s2 must remove token from persistent SessionStore as well.
	s2.deleteUserToken(user.SID)
	if _, _, _, exists, _ := sharedSessions.GetSession(context.Background(), user.SID); exists {
		t.Fatalf("expected deleteUserToken to delete persisted session")
	}
	if _, stillSignedIn := s2.currentUser(req); stillSignedIn {
		t.Fatalf("expected deleted session to be rejected")
	}

	// Expired session pruning.
	_ = sharedSessions.PutSession(context.Background(), "expired-sid", "bob", ct, time.Now().UTC().Add(-time.Minute))
	if pruned := s2.PruneExpiredSessions(context.Background()); pruned == 0 {
		t.Fatalf("expected PruneExpiredSessions to remove expired row")
	}
}

func TestReadyzAndMetricsEndpointProtection(t *testing.T) {
	m := obs.NewMetrics()
	mq := queue.NewMemoryQueue()
	s, err := NewServer(ServerConfig{
		Store:        store.NewMemoryStore(),
		Queue:        mq,
		Metrics:      m,
		MetricsToken: "prom-scrape-secret",
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}

	// /readyz reports healthy storage and queue stats.
	rr := httptest.NewRecorder()
	s.Handler().ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if rr.Code != http.StatusOK {
		t.Fatalf("/readyz status = %d, want 200", rr.Code)
	}
	var ready map[string]any
	if err := json.Unmarshal(rr.Body.Bytes(), &ready); err != nil {
		t.Fatalf("decode /readyz: %v", err)
	}
	if ready["status"] != "ready" || ready["storage"] != "memory" {
		t.Fatalf("unexpected /readyz body: %+v", ready)
	}

	// /metrics requires Bearer token when MetricsToken is configured.
	mrUnauth := httptest.NewRecorder()
	s.Handler().ServeHTTP(mrUnauth, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if mrUnauth.Code != http.StatusUnauthorized {
		t.Fatalf("/metrics without token = %d, want 401", mrUnauth.Code)
	}

	mrAuth := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	req.Header.Set("Authorization", "Bearer prom-scrape-secret")
	s.Handler().ServeHTTP(mrAuth, req)
	if mrAuth.Code != http.StatusOK {
		t.Fatalf("/metrics with token = %d, want 200", mrAuth.Code)
	}
	if !strings.Contains(mrAuth.Body.String(), "trimci_http_requests_total") {
		t.Fatalf("expected Prometheus metrics payload, got: %s", mrAuth.Body.String())
	}

	// Without MetricsToken, direct loopback succeeds but reverse-proxied requests (X-Forwarded-For) are blocked.
	sLoop, err := NewServer(ServerConfig{
		Store:   store.NewMemoryStore(),
		Metrics: obs.NewMetrics(),
	})
	if err != nil {
		t.Fatalf("NewServer(loop): %v", err)
	}
	directReq := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	directReq.RemoteAddr = "127.0.0.1:54321"
	rrDirect := httptest.NewRecorder()
	sLoop.Handler().ServeHTTP(rrDirect, directReq)
	if rrDirect.Code != http.StatusOK {
		t.Fatalf("direct loopback /metrics = %d, want 200", rrDirect.Code)
	}

	proxiedReq := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	proxiedReq.RemoteAddr = "127.0.0.1:54321"
	proxiedReq.Header.Set("X-Forwarded-For", "203.0.113.9")
	rrProxied := httptest.NewRecorder()
	sLoop.Handler().ServeHTTP(rrProxied, proxiedReq)
	if rrProxied.Code != http.StatusForbidden {
		t.Fatalf("reverse-proxied /metrics without token = %d, want 403", rrProxied.Code)
	}
}

func TestStripeCheckoutVerificationRefundsDisputesAndLedger(t *testing.T) {
	const stripeSecret = "whsec_test_stripe_phase1_secret"
	var capturedForm url.Values
	fakeStripe := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		capturedForm = r.PostForm
		writeJSON(w, http.StatusOK, map[string]string{"url": "https://checkout.stripe.com/c/pay/cs_test_123"})
	}))
	defer fakeStripe.Close()

	st := store.NewMemoryStore()
	ts := teams.New(st)
	m := obs.NewMetrics()
	s, err := NewServer(ServerConfig{
		GitHubClientID:      "cid",
		GitHubClientSecret:  "csec",
		SessionSecret:       "session-secret-for-stripe-test-32bytes",
		StripeSecretKey:     "sk_test_123",
		StripeWebhookSecret: stripeSecret,
		StripePriceCredits:  "price_100_credits",
		StripeAPIBaseURL:    fakeStripe.URL,
		PublicBaseURL:       "https://app.trimci.dev",
		Store:               st,
		Teams:               ts,
		Metrics:             m,
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}

	// Create owner user and workspace.
	owner := sessionUser{SID: "owner-sid", Login: "founder", GitHubID: 101}
	s.saveUserToken(owner.SID, owner.Login, "gho_founder_token")
	acc, err := ts.Create(context.Background(), teams.Identity{ID: owner.GitHubID, Login: owner.Login}, "Acme Pilot")
	if err != nil {
		t.Fatalf("teams.Create: %v", err)
	}

	recCookie := httptest.NewRecorder()
	s.writeSession(recCookie, httptest.NewRequest(http.MethodGet, "https://app.trimci.dev/", nil), owner)
	sessionCk := recCookie.Result().Cookies()[0]

	// 1. Checkout signs both session metadata AND payment_intent_data[metadata].
	checkoutReq := httptest.NewRequest(http.MethodPost, "https://app.trimci.dev/api/v1/billing/checkout", strings.NewReader(`{"plan":"credits"}`))
	checkoutReq.Header.Set("Origin", "https://app.trimci.dev")
	checkoutReq.AddCookie(sessionCk)
	checkoutReq.AddCookie(&http.Cookie{Name: teamCookie, Value: acc.ID})
	cr := httptest.NewRecorder()
	s.Handler().ServeHTTP(cr, checkoutReq)
	if cr.Code != http.StatusOK {
		t.Fatalf("checkout status = %d body=%s", cr.Code, cr.Body.String())
	}
	expectedSig := s.creditMetadata(acc.ID, 100)
	if capturedForm.Get("metadata[signature]") != expectedSig || capturedForm.Get("payment_intent_data[metadata][signature]") != expectedSig {
		t.Fatalf("expected signed metadata on both checkout session and payment_intent_data, got form=%v", capturedForm)
	}

	postWebhook := func(payload string, tsTime time.Time) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/webhooks/stripe", strings.NewReader(payload))
		req.Header.Set("Stripe-Signature", signStripePayload(stripeSecret, tsTime, []byte(payload)))
		rr := httptest.NewRecorder()
		s.Handler().ServeHTTP(rr, req)
		return rr
	}

	now := time.Now().UTC()

	// 2. Reject stale replay (> 5 min old).
	checkoutEvent := fmt.Sprintf(`{
		"id": "evt_checkout_1",
		"type": "checkout.session.completed",
		"data": {"object": {
			"id": "cs_test_100",
			"mode": "payment",
			"payment_status": "paid",
			"payment_intent": "pi_test_100",
			"amount_total": 5000,
			"metadata": {"workspace_id": %q, "credits": "100", "signature": %q}
		}}
	}`, acc.ID, expectedSig)
	if rr := postWebhook(checkoutEvent, now.Add(-10*time.Minute)); rr.Code != http.StatusUnauthorized {
		t.Fatalf("expected stale Stripe webhook to fail with 401, got %d", rr.Code)
	}

	// 3. Reject tampered metadata signature.
	tamperedEvent := strings.Replace(checkoutEvent, expectedSig, "0000000000000000", 1)
	if rr := postWebhook(tamperedEvent, now); rr.Code != http.StatusBadRequest {
		t.Fatalf("expected tampered metadata to fail with 400, got %d", rr.Code)
	}

	// 4. Valid checkout grants 100 credits; duplicate delivery is idempotent.
	if rr := postWebhook(checkoutEvent, now); rr.Code != http.StatusOK {
		t.Fatalf("valid checkout webhook failed: %d %s", rr.Code, rr.Body.String())
	}
	if rr := postWebhook(checkoutEvent, now); rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), `"duplicate"`) {
		t.Fatalf("duplicate checkout webhook should return duplicate, got %d %s", rr.Code, rr.Body.String())
	}
	bal, _ := ts.Balance(context.Background(), acc.ID)
	if bal != 100 {
		t.Fatalf("balance after idempotent checkout = %d, want 100", bal)
	}

	// 5. Spend 10 credits on a scan, then process a 40% partial refund ($20 of $50 -> 40 credits).
	if err := ts.Debit(context.Background(), acc.ID, 10, "scan:repo1"); err != nil {
		t.Fatalf("Debit: %v", err)
	}
	partialRefund := `{
		"id": "evt_refund_partial",
		"type": "charge.refunded",
		"data": {"object": {
			"id": "ch_test_100",
			"payment_intent": "pi_test_100",
			"amount": 5000,
			"amount_refunded": 2000
		}}
	}`
	if rr := postWebhook(partialRefund, now); rr.Code != http.StatusOK {
		t.Fatalf("partial refund failed: %d %s", rr.Code, rr.Body.String())
	}
	// Duplicate partial refund delivery must not double-deduct.
	if rr := postWebhook(partialRefund, now); rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), `"duplicate"`) {
		t.Fatalf("duplicate partial refund should be idempotent, got %d %s", rr.Code, rr.Body.String())
	}
	bal, _ = ts.Balance(context.Background(), acc.ID)
	if bal != 50 {
		t.Fatalf("balance after 10 debit + 40 partial refund = %d, want 50", bal)
	}

	// 6. Process remaining 60% full refund ($50 of $50 -> 60 more credits requested, 50 available, 10 unrecovered).
	fullRefund := `{
		"id": "evt_refund_full",
		"type": "charge.refunded",
		"data": {"object": {
			"id": "ch_test_100",
			"payment_intent": "pi_test_100",
			"amount": 5000,
			"amount_refunded": 5000
		}}
	}`
	rrFull := postWebhook(fullRefund, now)
	if rrFull.Code != http.StatusOK {
		t.Fatalf("full refund failed: %d %s", rrFull.Code, rrFull.Body.String())
	}
	var fullResp struct {
		CreditsDeducted    int64 `json:"credits_deducted"`
		UnrecoveredCredits int64 `json:"unrecovered_credits"`
	}
	_ = json.Unmarshal(rrFull.Body.Bytes(), &fullResp)
	if fullResp.CreditsDeducted != 50 || fullResp.UnrecoveredCredits != 10 {
		t.Fatalf("unexpected full refund accounting: %+v", fullResp)
	}
	bal, _ = ts.Balance(context.Background(), acc.ID)
	if bal != 0 {
		t.Fatalf("balance after full refund = %d, want 0 (never negative)", bal)
	}

	// 7. Verify credit accounting ledger API and balance invariant.
	ledgerReq := httptest.NewRequest(http.MethodGet, "https://app.trimci.dev/api/v1/billing/ledger", nil)
	ledgerReq.AddCookie(sessionCk)
	ledgerReq.AddCookie(&http.Cookie{Name: teamCookie, Value: acc.ID})
	lr := httptest.NewRecorder()
	s.Handler().ServeHTTP(lr, ledgerReq)
	if lr.Code != http.StatusOK {
		t.Fatalf("ledger API status = %d body=%s", lr.Code, lr.Body.String())
	}
	var ledgerResp struct {
		Balance            int64               `json:"balance"`
		LedgerSum          int64               `json:"ledger_sum"`
		AccountingBalanced bool                `json:"accounting_balanced"`
		Entries            []teams.CreditEntry `json:"entries"`
	}
	if err := json.Unmarshal(lr.Body.Bytes(), &ledgerResp); err != nil {
		t.Fatalf("decode ledger: %v", err)
	}
	if !ledgerResp.AccountingBalanced || ledgerResp.Balance != 0 || ledgerResp.LedgerSum != 0 || len(ledgerResp.Entries) != 4 {
		t.Fatalf("unexpected ledger response: %+v", ledgerResp)
	}

	// 8. Verify dispute clawback on a second checkout.
	sig2 := s.creditMetadata(acc.ID, 100)
	checkout2 := fmt.Sprintf(`{
		"id": "evt_checkout_2",
		"type": "checkout.session.completed",
		"data": {"object": {
			"id": "cs_test_200",
			"mode": "payment",
			"payment_status": "paid",
			"payment_intent": "pi_test_200",
			"amount_total": 5000,
			"metadata": {"workspace_id": %q, "credits": "100", "signature": %q}
		}}
	}`, acc.ID, sig2)
	if rr := postWebhook(checkout2, now); rr.Code != http.StatusOK {
		t.Fatalf("checkout2 failed: %d", rr.Code)
	}
	dispute := `{
		"id": "evt_dispute_1",
		"type": "charge.dispute.created",
		"data": {"object": {
			"id": "dp_test_200",
			"charge": "ch_test_200",
			"payment_intent": "pi_test_200",
			"amount": 5000
		}}
	}`
	if rr := postWebhook(dispute, now); rr.Code != http.StatusOK {
		t.Fatalf("dispute failed: %d %s", rr.Code, rr.Body.String())
	}
	bal, _ = ts.Balance(context.Background(), acc.ID)
	if bal != 0 {
		t.Fatalf("expected 0 balance after dispute clawback, got %d", bal)
	}
	_, _, balanced, err := ts.VerifyAccounting(context.Background(), acc.ID)
	if err != nil || !balanced {
		t.Fatalf("accounting invariant failed after dispute: balanced=%v err=%v", balanced, err)
	}

	// 9. Unattributed refund on shared Stripe account (no TrimCI metadata, unknown PI) returns 200 ignored;
	// tampered metadata on charge.refunded returns 400.
	unattributedRefund := `{
		"id": "evt_other_product_refund",
		"type": "charge.refunded",
		"data": {"object": {
			"id": "ch_unrelated_999",
			"payment_intent": "pi_unrelated_999",
			"amount": 1900,
			"amount_refunded": 1900
		}}
	}`
	if rr := postWebhook(unattributedRefund, now); rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), `"unattributed_ignored"`) {
		t.Fatalf("unattributed refund = %d %s, want 200 unattributed_ignored", rr.Code, rr.Body.String())
	}

	forgedRefund := fmt.Sprintf(`{
		"id": "evt_forged_refund",
		"type": "charge.refunded",
		"data": {"object": {
			"id": "ch_forged",
			"payment_intent": "pi_forged",
			"amount": 5000,
			"amount_refunded": 5000,
			"metadata": {"workspace_id": %q, "credits": "100", "signature": "deadbeef"}
		}}
	}`, acc.ID)
	if rr := postWebhook(forgedRefund, now); rr.Code != http.StatusBadRequest {
		t.Fatalf("forged refund metadata = %d, want 400", rr.Code)
	}
}

func TestParsePublicRepoSlug(t *testing.T) {
	cases := []struct {
		in    string
		owner string
		name  string
		ok    bool
	}{
		{"pallets/flask", "pallets", "flask", true},
		{"https://github.com/cli/cli.git", "cli", "cli", true},
		{"https://github.com/fastapi/fastapi/tree/master", "fastapi", "fastapi", true},
		{"invalid", "", "", false},
		{"owner/../etc", "", "", false},
	}
	for _, tc := range cases {
		o, n, ok := parsePublicRepoSlug(tc.in)
		if ok != tc.ok || o != tc.owner || n != tc.name {
			t.Errorf("parsePublicRepoSlug(%q) = (%q,%q,%v), want (%q,%q,%v)", tc.in, o, n, ok, tc.owner, tc.name, tc.ok)
		}
	}
}
