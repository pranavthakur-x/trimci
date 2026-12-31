package obs

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/trimci/trimci/internal/guard"
)

// AlertSeverity classifies operational alerts.
type AlertSeverity string

const (
	AlertWarning  AlertSeverity = "warning"
	AlertCritical AlertSeverity = "critical"
)

// AlertEvent is the structured payload emitted to logs and operational webhooks (Slack, PagerDuty, Alertmanager).
type AlertEvent struct {
	Severity    AlertSeverity `json:"severity"`
	Kind        string        `json:"kind"`
	Title       string        `json:"title"`
	Detail      string        `json:"detail"`
	Environment string        `json:"environment"`
	Text        string        `json:"text"` // Slack-compatible fallback summary
	Timestamp   time.Time     `json:"timestamp"`
}

// AlertNotifier dispatches rate-limited operational alerts with SSRF validation.
type AlertNotifier struct {
	webhookURL  string
	environment string
	cooldown    time.Duration
	client      *http.Client
	metrics     *Metrics
	skipSSRF    bool // test-only override for httptest loopback servers

	mu       sync.Mutex
	lastSent map[string]time.Time
}

// NewAlertNotifier constructs an AlertNotifier. An empty webhookURL logs alerts without outbound HTTP calls.
func NewAlertNotifier(webhookURL, environment string, cooldown time.Duration) *AlertNotifier {
	if cooldown <= 0 {
		cooldown = 5 * time.Minute
	}
	env := strings.TrimSpace(environment)
	if env == "" {
		env = "production"
	}
	return &AlertNotifier{
		webhookURL:  strings.TrimSpace(webhookURL),
		environment: env,
		cooldown:    cooldown,
		client:      &http.Client{Timeout: 5 * time.Second},
		metrics:     DefaultMetrics(),
		lastSent:    make(map[string]time.Time),
	}
}

// Notify logs the alert and, if a webhook is configured and not within cooldown for dedupKey, posts it.
func (a *AlertNotifier) Notify(ctx context.Context, severity AlertSeverity, kind, dedupKey, title, detail string) bool {
	if a == nil {
		return false
	}
	if dedupKey == "" {
		dedupKey = kind
	}
	now := time.Now().UTC()
	a.mu.Lock()
	if prev, ok := a.lastSent[dedupKey]; ok && now.Sub(prev) < a.cooldown {
		a.mu.Unlock()
		return false
	}
	a.lastSent[dedupKey] = now
	a.mu.Unlock()

	cleanDetail := guard.ScrubSecretsAndPII(strings.TrimSpace(detail))
	cleanTitle := guard.ScrubSecretsAndPII(strings.TrimSpace(title))

	Logger(ctx).Error("operational_alert",
		slog.String("severity", string(severity)),
		slog.String("alert_kind", kind),
		slog.String("title", cleanTitle),
		slog.String("detail", cleanDetail),
		slog.String("environment", a.environment),
	)
	if a.metrics != nil {
		a.metrics.RecordAlert(string(severity), kind)
	}

	if a.webhookURL == "" {
		return true
	}
	if !a.skipSSRF {
		if _, err := guard.ValidateExternalHTTPSURL(a.webhookURL, nil); err != nil {
			Logger(ctx).Warn("alert webhook blocked by SSRF guard", slog.String("error", err.Error()))
			return false
		}
	}

	ev := AlertEvent{
		Severity:    severity,
		Kind:        kind,
		Title:       cleanTitle,
		Detail:      cleanDetail,
		Environment: a.environment,
		Text:        "[" + strings.ToUpper(string(severity)) + "][" + a.environment + "] " + cleanTitle + " — " + cleanDetail,
		Timestamp:   now,
	}
	raw, err := json.Marshal(ev)
	if err != nil {
		return false
	}
	postCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(postCtx, http.MethodPost, a.webhookURL, bytes.NewReader(raw))
	if err != nil {
		return false
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "TrimCI-AlertNotifier/1.0")
	resp, err := a.client.Do(req)
	if err != nil {
		Logger(ctx).Warn("alert webhook delivery failed", slog.String("error", err.Error()))
		return false
	}
	_ = resp.Body.Close()
	return resp.StatusCode >= 200 && resp.StatusCode < 300
}
