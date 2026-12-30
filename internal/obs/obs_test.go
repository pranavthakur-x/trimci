package obs_test

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"

	"github.com/trimci/trimci/internal/apperr"
	"github.com/trimci/trimci/internal/obs"
)

func TestObs_RequestIDAndParentChildSpans(t *testing.T) {
	t.Parallel()

	var buf bytes.Buffer
	logger := obs.NewJSONLogger(&buf, slog.LevelDebug)

	ctx := obs.WithLogger(context.Background(), logger)
	ctx = obs.WithRequestID(ctx, "req_custom_12345")
	ctx = obs.WithInstallationID(ctx, 998877)
	ctx = obs.WithRepo(ctx, "stripe/payments-ci")

	// Outer function span
	outerCtx, outerSpan := obs.StartSpan(ctx, "service.OuterOp", slog.String("workflow", "ci.yml"))
	// Inner function span must inherit req_custom_12345 and record outerSpan as parent_span_id
	var innerErr error
	func(c context.Context) {
		_, innerSpan := obs.StartSpan(c, "repo.InnerQuery")
		defer innerSpan.End(&innerErr)
		innerErr = apperr.New(apperr.CodeRateLimited, "repo.InnerQuery", "github quota low")
	}(outerCtx)

	var outerErr error
	outerSpan.AddAttr(slog.Int("findings", 3))
	outerSpan.End(&outerErr)
	// Calling End a second time must be a safe no-op.
	outerSpan.End(&outerErr)

	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	if len(lines) != 4 { // 2 fn_enter + 2 canonical_fn_call
		t.Fatalf("expected 4 log lines (2 enter, 2 exit), got %d:\n%s", len(lines), buf.String())
	}

	var parsed []map[string]any
	for _, line := range lines {
		var m map[string]any
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			t.Fatalf("invalid json log line: %v", err)
		}
		if m["request_id"] != "req_custom_12345" {
			t.Fatalf("expected request_id=req_custom_12345 on every line, got %v", m["request_id"])
		}
		parsed = append(parsed, m)
	}

	// Verify inner exit canonical log line has parent_span_id and err_code.
	innerExit := parsed[2]
	if innerExit["fn"] != "repo.InnerQuery" || innerExit["status"] != "error" || innerExit["err_code"] != "rate_limited" {
		t.Fatalf("unexpected inner exit record: %+v", innerExit)
	}
	outerEnterSpanID := parsed[0]["span_id"]
	if innerExit["parent_span_id"] != outerEnterSpanID {
		t.Fatalf("expected parent_span_id=%v, got %v", outerEnterSpanID, innerExit["parent_span_id"])
	}

	// Verify outer exit canonical log line has installation_id, repo, status=ok.
	outerExit := parsed[3]
	if outerExit["fn"] != "service.OuterOp" || outerExit["status"] != "ok" || outerExit["repo"] != "stripe/payments-ci" {
		t.Fatalf("unexpected outer exit record: %+v", outerExit)
	}
}

func TestObs_SecretRedactionAndNilContextEdgeCases(t *testing.T) {
	t.Parallel()

	var buf bytes.Buffer
	logger := obs.NewJSONLogger(&buf, slog.LevelInfo)

	// Nil context must auto-mint a req_... ID without panicking.
	//nolint:staticcheck // intentionally testing nil context resilience
	ctx, span := obs.StartSpan(obs.WithLogger(nil, logger), "auth.MintToken",
		slog.String("github_token", "ghs_SUPER_SECRET_VALUE"),
		slog.String("webhook_signature", "sha256=deadbeef"),
		slog.Group("nested", slog.String("private_key_pem", "-----BEGIN RSA PRIVATE KEY-----")),
		slog.String("safe_field", "ubuntu-latest"),
	)
	if !strings.HasPrefix(obs.RequestID(ctx), "req_") {
		t.Fatalf("expected auto-minted req_ ID, got %q", obs.RequestID(ctx))
	}
	span.End(nil)

	raw := buf.String()
	if strings.Contains(raw, "ghs_SUPER_SECRET_VALUE") ||
		strings.Contains(raw, "deadbeef") ||
		strings.Contains(raw, "BEGIN RSA PRIVATE KEY") {
		t.Fatalf("SECRET LEAKED IN LOGS: %s", raw)
	}
	if !strings.Contains(raw, "[REDACTED]") || !strings.Contains(raw, "ubuntu-latest") {
		t.Fatalf("expected [REDACTED] and safe_field preserved, got: %s", raw)
	}
}
