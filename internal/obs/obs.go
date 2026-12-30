package obs

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"io"
	"log/slog"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/trimci/trimci/internal/apperr"
	"github.com/trimci/trimci/internal/guard"
)

// Resource ID prefixes following Stripe's prefixed identifier convention.
const (
	PrefixRequest   = "req"
	PrefixSpan      = "spn"
	PrefixOrg       = "org"
	PrefixFinding   = "find"
	PrefixPR        = "pr"
	PrefixBenchmark = "bench"
	PrefixQueueJob  = "qjob"
)

type ctxKey int

const (
	keyRequestID ctxKey = iota + 1
	keySpanID
	keyInstallationID
	keyRepoFullName
	keyLogger
)

// NewID generates a time-sortable, cryptographically random Stripe-style prefixed ID
// (e.g., "req_0195f4a1c2008f3d9a1b4c2e"). Never panics; falls back to timestamp entropy if needed.
func NewID(prefix string) string {
	prefix = strings.TrimSpace(prefix)
	if prefix == "" {
		prefix = "id"
	}
	var buf [14]byte
	ms := uint64(time.Now().UTC().UnixMilli())
	// 6-byte big-endian millisecond timestamp for chronological sortability.
	buf[0] = byte(ms >> 40)
	buf[1] = byte(ms >> 32)
	buf[2] = byte(ms >> 24)
	buf[3] = byte(ms >> 16)
	buf[4] = byte(ms >> 8)
	buf[5] = byte(ms)

	if _, err := rand.Read(buf[6:]); err != nil {
		binary.BigEndian.PutUint64(buf[6:], uint64(time.Now().UnixNano()))
	}
	return prefix + "_" + hex.EncodeToString(buf[:])
}

// WithRequestID returns a context carrying reqID (minting a fresh req_... if empty).
func WithRequestID(ctx context.Context, reqID string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	reqID = strings.TrimSpace(reqID)
	if reqID == "" {
		reqID = NewID(PrefixRequest)
	}
	return context.WithValue(ctx, keyRequestID, reqID)
}

// EnsureRequestID guarantees ctx has a request_id, returning the updated context and ID.
func EnsureRequestID(ctx context.Context) (context.Context, string) {
	if ctx == nil {
		ctx = context.Background()
	}
	if existing, ok := ctx.Value(keyRequestID).(string); ok && existing != "" {
		return ctx, existing
	}
	id := NewID(PrefixRequest)
	return context.WithValue(ctx, keyRequestID, id), id
}

// RequestID extracts the request_id from ctx, returning "" if none is attached.
func RequestID(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	v, _ := ctx.Value(keyRequestID).(string)
	return v
}

// WithInstallationID attaches a GitHub installation_id to ctx for canonical logging.
func WithInstallationID(ctx context.Context, installationID int64) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, keyInstallationID, installationID)
}

// InstallationID returns the GitHub installation_id stored in ctx, or 0.
func InstallationID(ctx context.Context) int64 {
	if ctx == nil {
		return 0
	}
	v, _ := ctx.Value(keyInstallationID).(int64)
	return v
}

// WithRepo attaches a repository full_name (e.g. "acme/payments") to ctx.
func WithRepo(ctx context.Context, repoFullName string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, keyRepoFullName, repoFullName)
}

// Repo returns the repository full_name attached to ctx, or "".
func Repo(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	v, _ := ctx.Value(keyRepoFullName).(string)
	return v
}

// WithLogger attaches a custom *slog.Logger to ctx (used for per-request overrides and tests).
func WithLogger(ctx context.Context, logger *slog.Logger) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if logger == nil {
		return ctx
	}
	return context.WithValue(ctx, keyLogger, logger)
}

var (
	defaultMu     sync.RWMutex
	defaultLogger = NewJSONLogger(os.Stdout, slog.LevelInfo)
)

// SetDefaultLogger configures the process-wide structured logger safely.
func SetDefaultLogger(l *slog.Logger) {
	if l == nil {
		return
	}
	defaultMu.Lock()
	defaultLogger = l
	defaultMu.Unlock()
}

// Logger extracts a context-enriched *slog.Logger containing request_id, span_id, installation_id, and repo.
func Logger(ctx context.Context) *slog.Logger {
	base := getBaseLogger(ctx)
	if ctx == nil {
		return base
	}
	var attrs []any
	if reqID := RequestID(ctx); reqID != "" {
		attrs = append(attrs, slog.String("request_id", reqID))
	}
	if spanID, ok := ctx.Value(keySpanID).(string); ok && spanID != "" {
		attrs = append(attrs, slog.String("span_id", spanID))
	}
	if instID := InstallationID(ctx); instID != 0 {
		attrs = append(attrs, slog.Int64("installation_id", instID))
	}
	if repo := Repo(ctx); repo != "" {
		attrs = append(attrs, slog.String("repo", repo))
	}
	if len(attrs) == 0 {
		return base
	}
	return base.With(attrs...)
}

func getBaseLogger(ctx context.Context) *slog.Logger {
	if ctx != nil {
		if l, ok := ctx.Value(keyLogger).(*slog.Logger); ok && l != nil {
			return l
		}
	}
	defaultMu.RLock()
	l := defaultLogger
	defaultMu.RUnlock()
	return l
}

// Span tracks execution timing, caller hierarchy, request_id, and canonical exit status for every function call.
type Span struct {
	ctx          context.Context
	fn           string
	requestID    string
	spanID       string
	parentSpanID string
	startedAt    time.Time
	attrs        []slog.Attr
	ended        bool
	mu           sync.Mutex
}

// StartSpan begins a function-level traced span, ensuring a Stripe-style request_id exists in ctx,
// emitting a debug entry event, and returning the child context + Span.
func StartSpan(ctx context.Context, fn string, attrs ...slog.Attr) (context.Context, *Span) {
	ctx, reqID := EnsureRequestID(ctx)
	parentSpanID, _ := ctx.Value(keySpanID).(string)
	spanID := NewID(PrefixSpan)
	ctx = context.WithValue(ctx, keySpanID, spanID)

	sp := &Span{
		ctx:          ctx,
		fn:           fn,
		requestID:    reqID,
		spanID:       spanID,
		parentSpanID: parentSpanID,
		startedAt:    time.Now(),
		attrs:        attrs,
	}

	logger := getBaseLogger(ctx)
	if logger.Enabled(ctx, slog.LevelDebug) {
		logAttrs := make([]slog.Attr, 0, len(attrs)+4)
		logAttrs = append(logAttrs,
			slog.String("event", "fn_enter"),
			slog.String("request_id", reqID),
			slog.String("span_id", spanID),
			slog.String("fn", fn),
		)
		if parentSpanID != "" {
			logAttrs = append(logAttrs, slog.String("parent_span_id", parentSpanID))
		}
		logAttrs = append(logAttrs, attrs...)
		logger.LogAttrs(ctx, slog.LevelDebug, "function enter", logAttrs...)
	}

	return ctx, sp
}

// AddAttr appends structured diagnostic attributes to be emitted on the canonical exit log line.
func (s *Span) AddAttr(attrs ...slog.Attr) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.attrs = append(s.attrs, attrs...)
	s.mu.Unlock()
}

// End emits the Stripe-style Canonical Log Line for the function call. Idempotent if called twice.
func (s *Span) End(errPtr *error) {
	if s == nil {
		return
	}
	s.mu.Lock()
	if s.ended {
		s.mu.Unlock()
		return
	}
	s.ended = true
	extra := append([]slog.Attr(nil), s.attrs...)
	s.mu.Unlock()

	dur := time.Since(s.startedAt)
	var err error
	if errPtr != nil {
		err = *errPtr
	}

	logAttrs := make([]slog.Attr, 0, len(extra)+10)
	logAttrs = append(logAttrs,
		slog.String("event", "canonical_fn_call"),
		slog.String("request_id", s.requestID),
		slog.String("span_id", s.spanID),
		slog.String("fn", s.fn),
		slog.Int64("duration_us", dur.Microseconds()),
		slog.Float64("duration_ms", float64(dur.Microseconds())/1000.0),
	)
	if s.parentSpanID != "" {
		logAttrs = append(logAttrs, slog.String("parent_span_id", s.parentSpanID))
	}
	if instID := InstallationID(s.ctx); instID != 0 {
		logAttrs = append(logAttrs, slog.Int64("installation_id", instID))
	}
	if repo := Repo(s.ctx); repo != "" {
		logAttrs = append(logAttrs, slog.String("repo", repo))
	}

	level := slog.LevelInfo
	if err != nil {
		level = slog.LevelError
		logAttrs = append(logAttrs,
			slog.String("status", "error"),
			slog.String("err_code", string(apperr.CodeOf(err))),
			slog.String("error", err.Error()),
		)
	} else {
		logAttrs = append(logAttrs, slog.String("status", "ok"))
	}
	logAttrs = append(logAttrs, extra...)

	getBaseLogger(s.ctx).LogAttrs(s.ctx, level, "canonical function trace", logAttrs...)
}

// NewJSONLogger builds a production JSON logger with automatic secret redaction.
func NewJSONLogger(w io.Writer, level slog.Level) *slog.Logger {
	if w == nil {
		w = io.Discard
	}
	opts := &slog.HandlerOptions{
		Level:       level,
		ReplaceAttr: redactAttr,
	}
	return slog.New(slog.NewJSONHandler(w, opts))
}

// NewTextLogger builds a human-readable CLI/dev logger with automatic secret redaction.
func NewTextLogger(w io.Writer, level slog.Level) *slog.Logger {
	if w == nil {
		w = io.Discard
	}
	opts := &slog.HandlerOptions{
		Level:       level,
		ReplaceAttr: redactAttr,
	}
	return slog.New(slog.NewTextHandler(w, opts))
}

var sensitiveKeySubstrings = []string{
	"token",
	"secret",
	"password",
	"authorization",
	"private_key",
	"webhook_url",
	"signature",
	"api_key",
}

func redactAttr(_ []string, a slog.Attr) slog.Attr {
	keyLower := strings.ToLower(a.Key)
	for _, needle := range sensitiveKeySubstrings {
		if strings.Contains(keyLower, needle) {
			return slog.String(a.Key, "[REDACTED]")
		}
	}
	switch a.Value.Kind() {
	case slog.KindString:
		// Value-level PII & Secret Guardrail: scrub accidental inline tokens, keys, URLs, and emails!
		orig := a.Value.String()
		scrubbed := guard.ScrubSecretsAndPII(orig)
		if scrubbed != orig {
			return slog.String(a.Key, scrubbed)
		}
	case slog.KindGroup:
		groupAttrs := a.Value.Group()
		cleaned := make([]slog.Attr, len(groupAttrs))
		for i, ga := range groupAttrs {
			cleaned[i] = redactAttr(nil, ga)
		}
		return slog.Attr{Key: a.Key, Value: slog.GroupValue(cleaned...)}
	}
	return a
}
