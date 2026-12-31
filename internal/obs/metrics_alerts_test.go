package obs

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestMetricsRenderPrometheus(t *testing.T) {
	m := NewMetrics()
	m.RecordHTTP("get", 200, 12*time.Millisecond)
	m.RecordHTTP("post", 503, 50*time.Millisecond)
	m.RecordHTTP("SCANNER_BOGUS_VERB", 405, 2*time.Millisecond)
	m.RecordStripeWebhook("checkout.session.completed", "processed")
	m.RecordStripeWebhook("charge.refunded", "processed")
	m.RecordCreditsGranted(100)
	m.RecordCreditsDebited(7)
	m.RecordCreditsRefunded(25)
	m.RecordQueueJob("repo_backfill_and_audit", "completed")
	m.RecordQueueJob("pr_cost_check", "dead")
	m.RecordAlert("critical", "stripe_dispute")
	m.SetActiveSessions(4)
	m.SetQueueDeadCurrent(1)
	m.SetDBUp(true)

	out := m.RenderPrometheus()
	wantSnippets := []string{
		`trimci_database_up 1`,
		`trimci_active_sessions 4`,
		`trimci_queue_dead_current 1`,
		`trimci_http_requests_total{method="GET",status_class="2xx"} 1`,
		`trimci_http_requests_total{method="POST",status_class="5xx"} 1`,
		`trimci_http_requests_total{method="OTHER",status_class="4xx"} 1`,
		`trimci_http_errors_5xx_total 1`,
		`trimci_stripe_webhooks_total{event_type="checkout.session.completed",outcome="processed"} 1`,
		`trimci_stripe_webhooks_total{event_type="charge.refunded",outcome="processed"} 1`,
		`trimci_credits_granted_total 100`,
		`trimci_credits_debited_total 7`,
		`trimci_credits_refunded_total 25`,
		`trimci_queue_jobs_completed_total{kind="repo_backfill_and_audit"} 1`,
		`trimci_queue_jobs_dead_total{kind="pr_cost_check"} 1`,
		`trimci_alerts_sent_total{severity="critical",kind="stripe_dispute"} 1`,
	}
	for _, want := range wantSnippets {
		if !strings.Contains(out, want) {
			t.Errorf("prometheus output missing %q\nfull output:\n%s", want, out)
		}
	}
}

func TestAlertNotifierDeliveryCooldownAndSSRF(t *testing.T) {
	var received atomic.Int32
	var last AlertEvent
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		received.Add(1)
		_ = json.NewDecoder(r.Body).Decode(&last)
		w.WriteHeader(http.StatusOK)
	}))
	defer ts.Close()

	// Loopback URL is blocked by SSRF guard by default.
	guarded := NewAlertNotifier(ts.URL, "staging", time.Minute)
	if guarded.Notify(context.Background(), AlertCritical, "db_unready", "k1", "DB down", "timeout") {
		t.Fatalf("expected SSRF guard to block loopback alert webhook")
	}
	if received.Load() != 0 {
		t.Fatalf("expected 0 deliveries when blocked by SSRF guard, got %d", received.Load())
	}

	// With test override, delivery succeeds and cooldown deduplicates repeat calls.
	n := NewAlertNotifier(ts.URL, "staging", time.Minute)
	n.skipSSRF = true
	if !n.Notify(context.Background(), AlertCritical, "stripe_dispute", "dedup-1", "Dispute", "workspace=ws1") {
		t.Fatalf("expected first alert to succeed")
	}
	if n.Notify(context.Background(), AlertCritical, "stripe_dispute", "dedup-1", "Dispute", "workspace=ws1") {
		t.Fatalf("expected second identical alert inside cooldown to be deduplicated")
	}
	if received.Load() != 1 {
		t.Fatalf("expected exactly 1 webhook call, got %d", received.Load())
	}
	if last.Environment != "staging" || last.Severity != AlertCritical || !strings.Contains(last.Text, "[CRITICAL][staging]") {
		t.Fatalf("unexpected alert payload: %+v", last)
	}
}
