package obs

import (
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

// Metrics provides zero-dependency Prometheus text-format exposition metrics for production observability.
type Metrics struct {
	mu        sync.RWMutex
	startedAt time.Time

	httpRequests     map[string]uint64
	httpErrors5xx    uint64
	httpDurationSum  float64
	httpDurationCnt  uint64
	stripeWebhooks   map[string]uint64
	creditsGranted   uint64
	creditsDebited   uint64
	creditsRefunded  uint64
	queueCompleted   map[string]uint64
	queueFailed      map[string]uint64
	queueDead        map[string]uint64
	alertsSent       map[string]uint64
	activeSessions   int64
	queueDeadCurrent int64
	dbUp             int64
}

var defaultMetrics = NewMetrics()

// DefaultMetrics returns the process-wide metrics registry.
func DefaultMetrics() *Metrics {
	return defaultMetrics
}

// NewMetrics initializes an isolated metrics registry (useful for unit tests).
func NewMetrics() *Metrics {
	return &Metrics{
		startedAt:      time.Now().UTC(),
		httpRequests:   make(map[string]uint64),
		stripeWebhooks: make(map[string]uint64),
		queueCompleted: make(map[string]uint64),
		queueFailed:    make(map[string]uint64),
		queueDead:      make(map[string]uint64),
		alertsSent:     make(map[string]uint64),
		dbUp:           1,
	}
}

// RecordHTTP records one completed HTTP request.
func (m *Metrics) RecordHTTP(method string, status int, dur time.Duration) {
	if m == nil {
		return
	}
	class := fmt.Sprintf("%dxx", status/100)
	if status < 100 || status >= 600 {
		class = "other"
	}
	normMethod := normalizeHTTPMethod(method)
	key := normMethod + "|" + class
	m.mu.Lock()
	m.httpRequests[key]++
	if status >= 500 {
		m.httpErrors5xx++
	}
	m.httpDurationSum += dur.Seconds()
	m.httpDurationCnt++
	m.mu.Unlock()
}

func normalizeHTTPMethod(method string) string {
	switch strings.ToUpper(strings.TrimSpace(method)) {
	case "GET", "POST", "PUT", "DELETE", "PATCH", "HEAD", "OPTIONS":
		return strings.ToUpper(strings.TrimSpace(method))
	default:
		return "OTHER"
	}
}

// RecordStripeWebhook increments the Stripe webhook outcome counter.
func (m *Metrics) RecordStripeWebhook(eventType, outcome string) {
	if m == nil {
		return
	}
	key := sanitizeLabel(eventType) + "|" + sanitizeLabel(outcome)
	m.mu.Lock()
	m.stripeWebhooks[key]++
	m.mu.Unlock()
}

// RecordCreditsGranted adds granted credits to the monotonic counter.
func (m *Metrics) RecordCreditsGranted(n int64) {
	if m == nil || n <= 0 {
		return
	}
	m.mu.Lock()
	m.creditsGranted += uint64(n)
	m.mu.Unlock()
}

// RecordCreditsDebited adds debited credits to the monotonic counter.
func (m *Metrics) RecordCreditsDebited(n int64) {
	if m == nil || n <= 0 {
		return
	}
	m.mu.Lock()
	m.creditsDebited += uint64(n)
	m.mu.Unlock()
}

// RecordCreditsRefunded adds refunded or clawed-back credits to the monotonic counter.
func (m *Metrics) RecordCreditsRefunded(n int64) {
	if m == nil || n <= 0 {
		return
	}
	m.mu.Lock()
	m.creditsRefunded += uint64(n)
	m.mu.Unlock()
}

// RecordQueueJob records completion, retryable failure, or dead-letter transition of a queue job.
func (m *Metrics) RecordQueueJob(kind, outcome string) {
	if m == nil {
		return
	}
	k := sanitizeLabel(kind)
	m.mu.Lock()
	switch outcome {
	case "completed":
		m.queueCompleted[k]++
	case "dead":
		m.queueDead[k]++
	default:
		m.queueFailed[k]++
	}
	m.mu.Unlock()
}

// RecordAlert increments the operational alert counter.
func (m *Metrics) RecordAlert(severity, kind string) {
	if m == nil {
		return
	}
	key := sanitizeLabel(severity) + "|" + sanitizeLabel(kind)
	m.mu.Lock()
	m.alertsSent[key]++
	m.mu.Unlock()
}

// SetActiveSessions updates the active session gauge.
func (m *Metrics) SetActiveSessions(n int64) {
	if m == nil {
		return
	}
	if n < 0 {
		n = 0
	}
	m.mu.Lock()
	m.activeSessions = n
	m.mu.Unlock()
}

// SetQueueDeadCurrent updates the current dead-letter queue size gauge.
func (m *Metrics) SetQueueDeadCurrent(n int64) {
	if m == nil {
		return
	}
	if n < 0 {
		n = 0
	}
	m.mu.Lock()
	m.queueDeadCurrent = n
	m.mu.Unlock()
}

// SetDBUp updates the database health gauge (1=up, 0=down).
func (m *Metrics) SetDBUp(up bool) {
	if m == nil {
		return
	}
	var v int64
	if up {
		v = 1
	}
	m.mu.Lock()
	m.dbUp = v
	m.mu.Unlock()
}

// RenderPrometheus renders all metrics in Prometheus text exposition format 0.0.4.
func (m *Metrics) RenderPrometheus() string {
	if m == nil {
		return ""
	}
	m.mu.RLock()
	defer m.mu.RUnlock()

	var b strings.Builder
	uptime := time.Since(m.startedAt).Seconds()
	if uptime < 0 {
		uptime = 0
	}

	b.WriteString("# HELP trimci_uptime_seconds Process uptime in seconds.\n")
	b.WriteString("# TYPE trimci_uptime_seconds gauge\n")
	fmt.Fprintf(&b, "trimci_uptime_seconds %.3f\n", uptime)

	b.WriteString("# HELP trimci_database_up Database reachability (1=up, 0=down).\n")
	b.WriteString("# TYPE trimci_database_up gauge\n")
	fmt.Fprintf(&b, "trimci_database_up %d\n", m.dbUp)

	b.WriteString("# HELP trimci_active_sessions Number of active cached user sessions.\n")
	b.WriteString("# TYPE trimci_active_sessions gauge\n")
	fmt.Fprintf(&b, "trimci_active_sessions %d\n", m.activeSessions)

	b.WriteString("# HELP trimci_queue_dead_current Current number of dead-letter background jobs.\n")
	b.WriteString("# TYPE trimci_queue_dead_current gauge\n")
	fmt.Fprintf(&b, "trimci_queue_dead_current %d\n", m.queueDeadCurrent)

	b.WriteString("# HELP trimci_http_requests_total Total HTTP requests by method and status class.\n")
	b.WriteString("# TYPE trimci_http_requests_total counter\n")
	for _, k := range sortedKeys(m.httpRequests) {
		parts := strings.SplitN(k, "|", 2)
		fmt.Fprintf(&b, "trimci_http_requests_total{method=%q,status_class=%q} %d\n", parts[0], parts[1], m.httpRequests[k])
	}

	b.WriteString("# HELP trimci_http_errors_5xx_total Total HTTP 5xx error responses.\n")
	b.WriteString("# TYPE trimci_http_errors_5xx_total counter\n")
	fmt.Fprintf(&b, "trimci_http_errors_5xx_total %d\n", m.httpErrors5xx)

	b.WriteString("# HELP trimci_http_request_duration_seconds_sum Cumulative HTTP request duration in seconds.\n")
	b.WriteString("# TYPE trimci_http_request_duration_seconds_sum counter\n")
	fmt.Fprintf(&b, "trimci_http_request_duration_seconds_sum %.6f\n", m.httpDurationSum)
	b.WriteString("# HELP trimci_http_request_duration_seconds_count Total timed HTTP requests.\n")
	b.WriteString("# TYPE trimci_http_request_duration_seconds_count counter\n")
	fmt.Fprintf(&b, "trimci_http_request_duration_seconds_count %d\n", m.httpDurationCnt)

	b.WriteString("# HELP trimci_stripe_webhooks_total Total Stripe webhooks processed by event type and outcome.\n")
	b.WriteString("# TYPE trimci_stripe_webhooks_total counter\n")
	for _, k := range sortedKeys(m.stripeWebhooks) {
		parts := strings.SplitN(k, "|", 2)
		fmt.Fprintf(&b, "trimci_stripe_webhooks_total{event_type=%q,outcome=%q} %d\n", parts[0], parts[1], m.stripeWebhooks[k])
	}

	b.WriteString("# HELP trimci_credits_granted_total Cumulative credits granted.\n")
	b.WriteString("# TYPE trimci_credits_granted_total counter\n")
	fmt.Fprintf(&b, "trimci_credits_granted_total %d\n", m.creditsGranted)

	b.WriteString("# HELP trimci_credits_debited_total Cumulative credits debited.\n")
	b.WriteString("# TYPE trimci_credits_debited_total counter\n")
	fmt.Fprintf(&b, "trimci_credits_debited_total %d\n", m.creditsDebited)

	b.WriteString("# HELP trimci_credits_refunded_total Cumulative credits refunded or clawed back.\n")
	b.WriteString("# TYPE trimci_credits_refunded_total counter\n")
	fmt.Fprintf(&b, "trimci_credits_refunded_total %d\n", m.creditsRefunded)

	b.WriteString("# HELP trimci_queue_jobs_completed_total Completed background jobs by kind.\n")
	b.WriteString("# TYPE trimci_queue_jobs_completed_total counter\n")
	for _, k := range sortedKeys(m.queueCompleted) {
		fmt.Fprintf(&b, "trimci_queue_jobs_completed_total{kind=%q} %d\n", k, m.queueCompleted[k])
	}

	b.WriteString("# HELP trimci_queue_jobs_failed_total Failed retryable background jobs by kind.\n")
	b.WriteString("# TYPE trimci_queue_jobs_failed_total counter\n")
	for _, k := range sortedKeys(m.queueFailed) {
		fmt.Fprintf(&b, "trimci_queue_jobs_failed_total{kind=%q} %d\n", k, m.queueFailed[k])
	}

	b.WriteString("# HELP trimci_queue_jobs_dead_total Dead-lettered background jobs by kind.\n")
	b.WriteString("# TYPE trimci_queue_jobs_dead_total counter\n")
	for _, k := range sortedKeys(m.queueDead) {
		fmt.Fprintf(&b, "trimci_queue_jobs_dead_total{kind=%q} %d\n", k, m.queueDead[k])
	}

	b.WriteString("# HELP trimci_alerts_sent_total Operational alerts emitted by severity and kind.\n")
	b.WriteString("# TYPE trimci_alerts_sent_total counter\n")
	for _, k := range sortedKeys(m.alertsSent) {
		parts := strings.SplitN(k, "|", 2)
		fmt.Fprintf(&b, "trimci_alerts_sent_total{severity=%q,kind=%q} %d\n", parts[0], parts[1], m.alertsSent[k])
	}

	return b.String()
}

func sortedKeys(m map[string]uint64) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func sanitizeLabel(v string) string {
	v = strings.TrimSpace(v)
	if v == "" {
		return "unknown"
	}
	v = strings.ReplaceAll(v, "|", "_")
	if len(v) > 64 {
		v = v[:64]
	}
	return v
}
