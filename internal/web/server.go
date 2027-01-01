package web

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/trimci/trimci/internal/analyzer"
	"github.com/trimci/trimci/internal/apperr"
	"github.com/trimci/trimci/internal/assist"
	"github.com/trimci/trimci/internal/domain"
	"github.com/trimci/trimci/internal/ghapp"
	"github.com/trimci/trimci/internal/guard"
	"github.com/trimci/trimci/internal/obs"
	"github.com/trimci/trimci/internal/patcher"
	"github.com/trimci/trimci/internal/queue"
	"github.com/trimci/trimci/internal/scans"
	"github.com/trimci/trimci/internal/store"
	"github.com/trimci/trimci/internal/teams"
)

// ServerConfig holds secrets and dependencies for the single-binary HTTP + Webhook + Embedded Web UI server.
type ServerConfig struct {
	EvidenceWorkspaces    map[string]bool
	EvidenceCollector     *ghapp.AttemptCollector
	GitHubWebhookSecret   string
	StripeWebhookSecret   string
	GitHubClientID        string
	GitHubClientSecret    string
	GitHubAppSlug         string
	AppConfigPath         string
	GitHubAPIBaseURL      string
	GitHubWebBaseURL      string
	SessionSecret         string
	StripeSecretKey       string
	StripePriceCredits    string
	StripeAPIBaseURL      string
	PublicBaseURL         string
	MetricsToken          string
	OpenAIAPIKey          string
	OpenAIBaseURL         string
	OpenAIModel           string
	OpenAIMaxTokens       int
	OpenAIReasoningEffort string
	OnAIConfigChange      func(assist.Client)
	PublicRatePerSec      float64
	PublicBurst           int
	Teams                 *teams.Service
	Store                 store.Store
	SessionStore          SessionStore
	Metrics               *obs.Metrics
	Alerts                *obs.AlertNotifier
	Queue                 queue.Queue
	Analyzer              *analyzer.Engine
	Patcher               *patcher.Engine
	GitHub                ghapp.GitHubGateway
}

// Server serves GitHub webhooks, Stripe webhooks, health probes, JSON APIs, and the embedded 5-pane Web Control Plane.
type Server struct {
	scans         scans.Store
	publicReader  *ghapp.PublicReader
	cfg           ServerConfig
	mux           *http.ServeMux
	ipLimiter     *guard.IPRateLimiter
	aiLimiter     *guard.IPRateLimiter
	fallbackStore store.Store
	sessionStore  SessionStore
	metrics       *obs.Metrics
	alerts        *obs.AlertNotifier
	teams         *teams.Service
	reviews       reviewState

	authMu    sync.RWMutex
	authState dynamicAuthConfig

	aiMu         sync.RWMutex
	aiState      persistedAIConfig
	aiDynamicSet bool

	aiModelsMu       sync.Mutex
	aiModelsCache    []string
	aiModelsCachedAt time.Time
	aiModelsBaseURL  string

	tokenMu    sync.RWMutex
	userTokens map[string]storedUserToken
}

// NewServer constructs and wires all routes and Stripe-grade canonical logging middlewares.
func NewServer(cfg ServerConfig) (*Server, error) {
	if (cfg.GitHubClientID == "") != (cfg.GitHubClientSecret == "") || (cfg.GitHubClientID != "" && strings.TrimSpace(cfg.SessionSecret) == "") {
		return nil, apperr.New(apperr.CodeInvalidInput, "web.NewServer", "GitHub OAuth requires a client ID, client secret and SESSION_SECRET.")
	}
	if cfg.Analyzer == nil {
		cfg.Analyzer = analyzer.NewDefaultEngine()
	}
	if cfg.Patcher == nil {
		cfg.Patcher = patcher.NewEngine(cfg.Analyzer)
	}
	rate := cfg.PublicRatePerSec
	if rate <= 0 {
		rate = 10.0
	}
	burst := cfg.PublicBurst
	if burst <= 0 {
		burst = 20
	}

	s := &Server{
		cfg:           cfg,
		mux:           http.NewServeMux(),
		ipLimiter:     guard.NewIPRateLimiter(rate, burst, 10_000),
		aiLimiter:     guard.NewIPRateLimiter(1.0/12, 5, 10000),
		fallbackStore: store.NewMemoryStore(),
		sessionStore:  cfg.SessionStore,
		metrics:       cfg.Metrics,
		alerts:        cfg.Alerts,
		authState: dynamicAuthConfig{
			clientID:      strings.TrimSpace(cfg.GitHubClientID),
			clientSecret:  strings.TrimSpace(cfg.GitHubClientSecret),
			webhookSecret: strings.TrimSpace(cfg.GitHubWebhookSecret),
			sessionSecret: strings.TrimSpace(cfg.SessionSecret),
			appSlug:       strings.TrimSpace(cfg.GitHubAppSlug),
		},
		userTokens: make(map[string]storedUserToken),
	}
	if s.metrics == nil {
		s.metrics = obs.DefaultMetrics()
	}
	if s.sessionStore == nil {
		if p, ok := s.activeStore().(interface{ Pool() *pgxpool.Pool }); ok && p.Pool() != nil {
			s.sessionStore = NewPostgresSessionStore(p.Pool())
		}
	}
	s.teams = cfg.Teams
	if s.teams == nil {
		s.teams = teams.New(s.activeStore())
	}
	s.loadPersistedGitHubAppConfig()
	s.registerRoutes()
	return s, nil
}

// Handler returns the root `http.Handler` wrapped with panic recovery, security headers, and Request-ID canonical logging.
func (s *Server) Handler() http.Handler {
	return s.canonicalRequestMiddleware(s.mux)
}

func (s *Server) registerRoutes() {
	s.registerTeamRoutes()
	s.registerInvestigationRoutes()

	s.mux.HandleFunc("GET /healthz", s.handleHealthz)
	s.mux.HandleFunc("GET /readyz", s.handleReadyz)
	s.mux.HandleFunc("GET /metrics", s.handleMetrics)
	s.mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) { http.NotFound(w, r) })
	s.mux.HandleFunc("GET /api/v1/dashboard", s.handleAPIDashboard)
	s.mux.HandleFunc("POST /api/v1/findings/action", s.handleAPIFindingAction)
	s.mux.HandleFunc("POST /api/v1/firewall/evaluate", s.handleAPIFirewallEvaluate)
	s.mux.HandleFunc("POST /api/v1/analyze-yaml", s.handleAPIAnalyzeYAML)
	s.mux.HandleFunc("GET /auth/github", s.handleAuthGitHub)
	s.mux.HandleFunc("GET /auth/github/callback", s.handleAuthCallback)
	s.mux.HandleFunc("GET /auth/github/install", s.handleAuthGitHubInstall)
	s.mux.HandleFunc("GET /auth/github/setup", s.handleAuthGitHubSetup)
	s.mux.HandleFunc("POST /auth/logout", s.handleAuthLogout)
	s.mux.HandleFunc("GET /api/v1/session", s.handleAPISession)
	s.mux.HandleFunc("GET /api/v1/github/repositories", s.handleAPIGitHubRepositories)
	s.mux.HandleFunc("POST /api/v1/github/repositories/selection", s.handleAPIGitHubRepositorySelection)
	s.registerPublicScans()
	s.mux.HandleFunc("POST /api/v1/billing/checkout", s.handleBillingCheckout)
	s.mux.HandleFunc("GET /api/v1/billing/ledger", s.handleBillingLedger)
	s.mux.HandleFunc("POST /api/v1/findings/explain", s.handleAPIExplain)
	s.mux.HandleFunc("POST /api/v1/chat", s.handleAPIChat)
	s.mux.HandleFunc("GET /api/v1/ai/models", s.handleGetAIModels)
	s.mux.HandleFunc("GET /api/v1/settings/ai", s.handleGetAISettings)
	s.mux.HandleFunc("POST /api/v1/settings/ai", s.handleSaveAISettings)
	s.mux.HandleFunc("POST /api/v1/settings/ai/test", s.handleTestAISettings)
	s.mux.HandleFunc("POST /api/v1/settings/ai/models", s.handleListAIModels)
	s.mux.HandleFunc("POST /webhooks/github", s.handleGitHubWebhook)
	s.mux.HandleFunc("POST /webhooks/stripe", s.handleStripeWebhook)
}

func (s *Server) canonicalRequestMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reqID := strings.TrimSpace(r.Header.Get("X-Request-Id"))
		ctx := obs.WithRequestID(r.Context(), reqID)
		reqID = obs.RequestID(ctx)

		w.Header().Set("X-Request-Id", reqID)
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; connect-src 'self'; frame-ancestors 'none'; base-uri 'self'; form-action 'self'")

		ctx, span := obs.StartSpan(ctx, "web.HTTPRequest",
			slog.String("http_method", r.Method),
			slog.String("http_path", r.URL.Path),
		)
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}

		started := time.Now()
		var handlerErr error
		defer func() {
			if recPanic := recover(); recPanic != nil {
				rec.status = http.StatusInternalServerError
				handlerErr = apperr.New(apperr.CodeInternal, "web.panicRecovery", "recovered HTTP panic")
				if s.alerts != nil {
					s.alerts.Notify(ctx, obs.AlertCritical, "http_panic", "panic:"+r.URL.Path,
						"Recovered HTTP panic",
						fmt.Sprintf("method=%s path=%s panic=%v", r.Method, r.URL.Path, recPanic))
				}
				http.Error(rec, "internal server error", http.StatusInternalServerError)
			}
			if s.metrics != nil {
				s.metrics.RecordHTTP(r.Method, rec.status, time.Since(started))
			}
			span.AddAttr(slog.Int("http_status", rec.status))
			span.End(&handlerErr)
		}()

		next.ServeHTTP(rec, r.WithContext(ctx))
		if rec.status >= 400 {
			handlerErr = apperr.New(apperr.CodeInvalidInput, "web.HTTPRequest", "http error response")
		}
	})
}

func (s *Server) handleHealthz(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *Server) handleReadyz(w http.ResponseWriter, r *http.Request) {
	storageMode := "memory"
	if _, ok := s.activeStore().(interface{ Pool() *pgxpool.Pool }); ok {
		storageMode = "postgres"
	}
	resp := map[string]any{
		"status":              "ready",
		"storage":             storageMode,
		"persistent_sessions": s.sessionStore != nil,
	}
	if s.cfg.Store != nil {
		pingStart := time.Now()
		if err := s.cfg.Store.Ping(r.Context()); err != nil {
			if s.metrics != nil {
				s.metrics.SetDBUp(false)
			}
			if s.alerts != nil {
				s.alerts.Notify(r.Context(), obs.AlertCritical, "db_unready", "db_unready", "Database readiness check failed", err.Error())
			}
			writeJSON(w, http.StatusServiceUnavailable, map[string]any{
				"status":  "unready",
				"storage": storageMode,
				"error":   err.Error(),
			})
			return
		}
		if s.metrics != nil {
			s.metrics.SetDBUp(true)
		}
		resp["database_latency_ms"] = time.Since(pingStart).Milliseconds()
	}
	if sp, ok := s.cfg.Queue.(queue.StatsProvider); ok {
		if qs, err := sp.Stats(r.Context()); err == nil {
			if s.metrics != nil {
				s.metrics.SetQueueDeadCurrent(qs.Dead)
			}
			resp["queue_available"] = qs.Available
			resp["queue_running"] = qs.Running
			resp["queue_dead"] = qs.Dead
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleMetrics(w http.ResponseWriter, r *http.Request) {
	token := strings.TrimSpace(s.cfg.MetricsToken)
	if token != "" {
		auth := strings.TrimSpace(r.Header.Get("Authorization"))
		const bearer = "Bearer "
		if !strings.HasPrefix(auth, bearer) || subtle.ConstantTimeCompare([]byte(strings.TrimPrefix(auth, bearer)), []byte(token)) != 1 {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
	} else if !isLoopbackRequest(r) {
		http.Error(w, "metrics endpoint restricted to loopback unless TRIMCI_METRICS_TOKEN is set", http.StatusForbidden)
		return
	}
	if sp, ok := s.cfg.Queue.(queue.StatsProvider); ok {
		if qs, err := sp.Stats(r.Context()); err == nil && s.metrics != nil {
			s.metrics.SetQueueDeadCurrent(qs.Dead)
		}
	}
	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(w, s.metrics.RenderPrometheus())
}

func isLoopbackRequest(r *http.Request) bool {
	// Reject requests routed through a local reverse proxy (Nginx/Caddy/Cloudflare) so external
	// callers cannot spoof loopback access when TRIMCI_METRICS_TOKEN is unset.
	if strings.TrimSpace(r.Header.Get("X-Forwarded-For")) != "" ||
		strings.TrimSpace(r.Header.Get("Forwarded")) != "" ||
		strings.TrimSpace(r.Header.Get("X-Real-IP")) != "" {
		return false
	}
	host := strings.TrimSpace(r.RemoteAddr)
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// BackfillJobPayload is enqueued when an installation or push webhook arrives.
type BackfillJobPayload struct {
	InstallationID int64  `json:"installation_id"`
	WorkspaceID    string `json:"workspace_id"`
	RepoID         int64  `json:"repo_id"`
	ChargeKey      string `json:"charge_key"`
	Owner          string `json:"owner"`
	Repo           string `json:"repo"`
}

// BenchmarkJobPayload is enqueued when a workflow_run completes on a `trimci/opt-*` branch.
type BenchmarkJobPayload struct {
	RepoID        int64  `json:"repo_id"`
	BranchName    string `json:"branch_name"`
	RunID         int64  `json:"run_id"`
	Attempt       int    `json:"attempt"`
	HeadSHA       string `json:"head_sha"`
	Conclusion    string `json:"conclusion"`
	DurationSec   int    `json:"duration_sec"`
	BilledMinutes int    `json:"billed_minutes"`
}

// CheckboxJobPayload is enqueued when a user ticks a checkbox inside the Control Center Issue or PR.
type CheckboxJobPayload struct {
	RepoID      int64  `json:"repo_id"`
	IssueNumber int    `json:"issue_number,omitempty"`
	PRNumber    int    `json:"pr_number,omitempty"`
	BeforeBody  string `json:"before_body"`
	AfterBody   string `json:"after_body"`
}

func (s *Server) handleGitHubWebhook(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	rawBody, err := io.ReadAll(io.LimitReader(r.Body, ghapp.MaxWebhookPayloadBytes+1))
	if err != nil {
		writeAppError(w, apperr.New(apperr.CodeInvalidInput, "web.handleGitHubWebhook", "failed reading body"))
		return
	}
	if sErr := ghapp.VerifyWebhookSignature([]byte(s.webhookSecret()), r.Header.Get("X-Hub-Signature-256"), rawBody); sErr != nil {
		writeAppError(w, sErr)
		return
	}

	deliveryID := strings.TrimSpace(r.Header.Get("X-GitHub-Delivery"))
	eventType := strings.TrimSpace(r.Header.Get("X-GitHub-Event"))
	if deliveryID == "" || eventType == "" {
		writeAppError(w, apperr.New(apperr.CodeInvalidInput, "web.handleGitHubWebhook", "missing X-GitHub-Delivery or X-GitHub-Event"))
		return
	}

	if s.cfg.Store != nil {
		first, cErr := s.cfg.Store.ClaimWebhookDelivery(ctx, deliveryID, eventType)
		if cErr != nil {
			writeAppError(w, cErr)
			return
		}
		if !first {
			writeJSON(w, http.StatusOK, map[string]string{"status": "duplicate_ignored"})
			return
		}
	}

	var enqueueErr error
	defer func() {
		if enqueueErr != nil && s.cfg.Store != nil {
			if releaseErr := s.cfg.Store.ReleaseWebhookDelivery(context.WithoutCancel(ctx), deliveryID); releaseErr != nil {
				slog.Error("failed to release webhook delivery", slog.String("delivery", deliveryID), slog.Any("error", releaseErr))
			}
		}
	}()

	var envelope struct {
		Action string `json:"action"`
		Sender struct {
			Login string `json:"login"`
		} `json:"sender"`
		Installation struct {
			ID      int64 `json:"id"`
			Account struct {
				ID    int64  `json:"id"`
				Login string `json:"login"`
			} `json:"account"`
		} `json:"installation"`
		Repository struct {
			ID       int64  `json:"id"`
			Name     string `json:"name"`
			FullName string `json:"full_name"`
			Owner    struct {
				Login string `json:"login"`
			} `json:"owner"`
		} `json:"repository"`
		Repositories []struct {
			Name     string `json:"name"`
			FullName string `json:"full_name"`
		} `json:"repositories"`
		RepositoriesAdded []struct {
			Name     string `json:"name"`
			FullName string `json:"full_name"`
		} `json:"repositories_added"`
		RepositoriesRemoved []struct {
			Name     string `json:"name"`
			FullName string `json:"full_name"`
		} `json:"repositories_removed"`
		WorkflowRun struct {
			ID         int64     `json:"id"`
			HeadBranch string    `json:"head_branch"`
			HeadSHA    string    `json:"head_sha"`
			Attempt    int       `json:"run_attempt"`
			Conclusion string    `json:"conclusion"`
			RunStarted time.Time `json:"run_started_at"`
			UpdatedAt  time.Time `json:"updated_at"`
		} `json:"workflow_run"`
		Issue struct {
			Number int    `json:"number"`
			Body   string `json:"body"`
		} `json:"issue"`
		PullRequest struct {
			Number   int       `json:"number"`
			Body     string    `json:"body"`
			Merged   bool      `json:"merged"`
			MergedAt time.Time `json:"merged_at"`
			Base     struct {
				Ref string `json:"ref"`
			} `json:"base"`
			Head struct {
				Ref string `json:"ref"`
				SHA string `json:"sha"`
			} `json:"head"`
		} `json:"pull_request"`
		Changes struct {
			Body struct {
				From string `json:"from"`
			} `json:"body"`
		} `json:"changes"`
	}
	if jErr := json.Unmarshal(rawBody, &envelope); jErr != nil {
		writeAppError(w, apperr.Wrap(apperr.CodeInvalidInput, "web.handleGitHubWebhook", "invalid JSON webhook payload", jErr))
		return
	}

	// Loop prevention: ignore issue/PR edits made by `trimci[bot]` itself!
	if (eventType == "issues" || eventType == "pull_request") && ghapp.IsTrimCIBotActor(envelope.Sender.Login) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "bot_self_event_ignored"})
		return
	}

	if eventType == "installation" && (envelope.Action == "deleted" || envelope.Action == "suspend") && s.cfg.Store != nil {
		_ = ghapp.DisableInstallation(ctx, s.cfg.Store, envelope.Installation.ID, true)
	}
	if eventType == "installation_repositories" && envelope.Action == "removed" && s.cfg.Store != nil {
		removed := map[string]bool{}
		for _, rp := range envelope.RepositoriesRemoved {
			removed[strings.ToLower(rp.FullName)] = true
		}
		repos, _ := s.cfg.Store.ListRepositories(ctx)
		for _, repo := range repos {
			if repo.InstallationID == envelope.Installation.ID && removed[strings.ToLower(repo.FullName)] {
				repo.IsEnabled = false
				_ = s.cfg.Store.UpsertRepository(ctx, repo)
			}
		}
	}
	if s.cfg.Queue != nil && envelope.Repository.ID > 0 && (eventType == "workflow_run" || eventType == "pull_request") {
		workspace, e := s.teams.WorkspaceForRepo(ctx, envelope.Repository.ID)
		if e != nil {
			teamError(w, e)
			return
		}
		repo, e := s.activeStore().GetRepository(ctx, envelope.Repository.ID)
		valid := e == nil && workspace != "" && repo.IsEnabled && repo.InstallationID == envelope.Installation.ID
		if valid {
			balance, e := s.teams.Balance(ctx, workspace)
			if e != nil {
				teamError(w, e)
				return
			}
			if balance > 0 || (eventType == "workflow_run" && ghapp.IsTrimCIBotBranch(envelope.WorkflowRun.HeadBranch)) {
				if eventType == "workflow_run" && envelope.Action == "completed" {
					if ghapp.IsTrimCIBotBranch(envelope.WorkflowRun.HeadBranch) {
						duration := int(envelope.WorkflowRun.UpdatedAt.Sub(envelope.WorkflowRun.RunStarted).Seconds())
						if duration < 0 {
							duration = 0
						}
						_, enqueueErr = s.cfg.Queue.Enqueue(ctx, queue.JobBenchmarkEval, envelope.Installation.ID, BenchmarkJobPayload{RepoID: envelope.Repository.ID, BranchName: envelope.WorkflowRun.HeadBranch, RunID: envelope.WorkflowRun.ID, Conclusion: envelope.WorkflowRun.Conclusion, DurationSec: duration, BilledMinutes: (duration + 59) / 60, Attempt: envelope.WorkflowRun.Attempt, HeadSHA: envelope.WorkflowRun.HeadSHA}, 0)
					} else {
						_, enqueueErr = s.cfg.Queue.Enqueue(ctx, queue.JobSavingsRecompute, envelope.Installation.ID, map[string]int64{"repo_id": envelope.Repository.ID, "run_id": envelope.WorkflowRun.ID}, 0)
					}
				}
				if eventType == "pull_request" && envelope.Action == "closed" && envelope.PullRequest.Merged {
					_, enqueueErr = s.cfg.Queue.Enqueue(ctx, queue.JobSavingsRecompute, envelope.Installation.ID, map[string]any{"repo_id": envelope.Repository.ID, "pr_number": envelope.PullRequest.Number, "merged_at": envelope.PullRequest.MergedAt}, 0)
				}
			}
		}
	}
	if enqueueErr != nil {
		teamError(w, enqueueErr)
		return
	}
	if s.cfg.Queue != nil && eventType == "pull_request" && (envelope.Action == "opened" || envelope.Action == "synchronize") {
		if envelope.PullRequest.Number <= 0 || envelope.PullRequest.Head.SHA == "" || envelope.PullRequest.Base.Ref == "" || ghapp.IsTrimCIBotBranch(envelope.PullRequest.Head.Ref) {
			writeJSON(w, 200, map[string]string{"status": "ignored"})
			return
		}

		workspace, e := s.teams.WorkspaceForRepo(ctx, envelope.Repository.ID)
		if e != nil {
			teamError(w, e)
			return
		}
		if workspace == "" {
			writeJSON(w, 200, map[string]string{"status": "unconnected"})
			return
		}
		repo, e := s.activeStore().GetRepository(ctx, envelope.Repository.ID)
		if e != nil || !repo.IsEnabled || repo.InstallationID != envelope.Installation.ID {
			writeJSON(w, 200, map[string]string{"status": "unconnected"})
			return
		}
		if repo.Config.Mode == domain.ModeReadOnly || !repo.Config.EnablePRCostGuardrail {
			writeJSON(w, 200, map[string]string{"status": "ignored"})
			return
		}
		if _, e = s.cfg.Queue.Enqueue(ctx, queue.JobPRCostCheck, envelope.Installation.ID, map[string]any{"workspace_id": workspace, "repo_id": envelope.Repository.ID, "pr_number": envelope.PullRequest.Number, "base_ref": envelope.PullRequest.Base.Ref, "head_ref": envelope.PullRequest.Head.SHA}, 0); e != nil {
			enqueueErr = e
			teamError(w, e)
			return
		}

	}

	writeJSON(w, http.StatusAccepted, map[string]string{
		"status":     "queued",
		"request_id": obs.RequestID(ctx),
	})
}

func (s *Server) handleStripeWebhook(w http.ResponseWriter, r *http.Request) {
	raw, err := io.ReadAll(io.LimitReader(r.Body, 1024*1024))
	if err != nil {
		teamError(w, teams.ErrInvalid)
		return
	}
	if err = VerifyStripeSignature(s.cfg.StripeWebhookSecret, r.Header.Get("Stripe-Signature"), raw, time.Now().UTC()); err != nil {
		if s.metrics != nil {
			s.metrics.RecordStripeWebhook("unknown", "invalid_signature")
		}
		writeAppError(w, err)
		return
	}
	var event struct {
		ID   string `json:"id"`
		Type string `json:"type"`
		Data struct {
			Object struct {
				ID             string `json:"id"`
				Mode           string `json:"mode"`
				PaymentStatus  string `json:"payment_status"`
				PaymentIntent  string `json:"payment_intent"`
				Charge         string `json:"charge"`
				AmountTotal    int64  `json:"amount_total"`
				Amount         int64  `json:"amount"`
				AmountRefunded int64  `json:"amount_refunded"`
				Metadata       struct {
					Workspace string `json:"workspace_id"`
					Credits   string `json:"credits"`
					Signature string `json:"signature"`
				} `json:"metadata"`
			} `json:"object"`
		} `json:"data"`
	}
	if json.Unmarshal(raw, &event) != nil {
		teamError(w, teams.ErrInvalid)
		return
	}

	o := event.Data.Object
	switch event.Type {
	case "checkout.session.completed", "checkout.session.async_payment_succeeded":
		if o.PaymentStatus != "paid" {
			if s.metrics != nil {
				s.metrics.RecordStripeWebhook(event.Type, "unpaid")
			}
			writeJSON(w, http.StatusOK, map[string]string{"status": "unpaid"})
			return
		}
		n, e := strconv.ParseInt(o.Metadata.Credits, 10, 64)
		if e != nil || n <= 0 || o.ID == "" || o.Mode != "payment" || !hmac.Equal([]byte(o.Metadata.Signature), []byte(s.creditMetadata(o.Metadata.Workspace, n))) {
			if s.metrics != nil {
				s.metrics.RecordStripeWebhook(event.Type, "invalid_metadata")
			}
			teamError(w, teams.ErrInvalid)
			return
		}
		dup, e := s.teams.RecordStripeGrant(r.Context(), o.Metadata.Workspace, n, o.ID, o.PaymentIntent, o.AmountTotal)
		if e != nil {
			if s.metrics != nil {
				s.metrics.RecordStripeWebhook(event.Type, "error")
			}
			teamError(w, e)
			return
		}
		outcome := "processed"
		if dup {
			outcome = "duplicate"
		}
		if s.metrics != nil {
			s.metrics.RecordStripeWebhook(event.Type, outcome)
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": outcome})
		return

	case "charge.refunded", "charge.dispute.created":
		isDispute := event.Type == "charge.dispute.created"
		var wsHint string
		var creditsHint int64
		if o.Metadata.Workspace != "" || o.Metadata.Credits != "" || o.Metadata.Signature != "" {
			n, e := strconv.ParseInt(o.Metadata.Credits, 10, 64)
			if e != nil || n <= 0 || o.Metadata.Workspace == "" || !hmac.Equal([]byte(o.Metadata.Signature), []byte(s.creditMetadata(o.Metadata.Workspace, n))) {
				if s.metrics != nil {
					s.metrics.RecordStripeWebhook(event.Type, "invalid_metadata")
				}
				teamError(w, teams.ErrInvalid)
				return
			}
			wsHint = o.Metadata.Workspace
			creditsHint = n
		}
		chargeID := o.ID
		if isDispute && o.Charge != "" {
			chargeID = o.Charge
		}
		eventKey := strings.TrimSpace(event.ID)
		if eventKey == "" {
			eventKey = fmt.Sprintf("%s:%d", chargeID, o.AmountRefunded)
		}
		refundedCents := o.AmountRefunded
		totalCents := o.Amount
		if isDispute {
			refundedCents = o.Amount
		}
		res, e := s.teams.RefundStripePayment(r.Context(), o.PaymentIntent, chargeID, eventKey, refundedCents, totalCents, wsHint, creditsHint, isDispute)
		if e != nil {
			// If a refund arrives for a non-TrimCI charge on a shared Stripe account (no TrimCI metadata and unknown PaymentIntent),
			// acknowledge with 200 so Stripe does not enter a 72-hour retry loop.
			if errors.Is(e, teams.ErrNotFound) && wsHint == "" {
				if s.metrics != nil {
					s.metrics.RecordStripeWebhook(event.Type, "unattributed_ignored")
				}
				writeJSON(w, http.StatusOK, map[string]string{"status": "unattributed_ignored"})
				return
			}
			if s.metrics != nil {
				s.metrics.RecordStripeWebhook(event.Type, "error")
			}
			if s.alerts != nil {
				s.alerts.Notify(r.Context(), obs.AlertCritical, "stripe_refund_error", "stripe-refund:"+eventKey,
					"Stripe refund/dispute reconciliation failed",
					fmt.Sprintf("event=%s type=%s pi=%s err=%s", eventKey, event.Type, o.PaymentIntent, e.Error()))
			}
			teamError(w, e)
			return
		}
		outcome := "processed"
		if res.Duplicate {
			outcome = "duplicate"
		}
		if s.metrics != nil {
			s.metrics.RecordStripeWebhook(event.Type, outcome)
		}
		if isDispute && !res.Duplicate && s.alerts != nil {
			s.alerts.Notify(r.Context(), obs.AlertCritical, "stripe_dispute", "dispute:"+eventKey,
				"Stripe charge dispute received",
				fmt.Sprintf("workspace=%s deducted=%d unrecovered=%d pi=%s", res.WorkspaceID, res.CreditsDeducted, res.UnrecoveredCredits, o.PaymentIntent))
		} else if res.UnrecoveredCredits > 0 && s.alerts != nil {
			s.alerts.Notify(r.Context(), obs.AlertWarning, "stripe_refund_deficit", "refund-deficit:"+eventKey,
				"Stripe refund exceeded remaining workspace credits",
				fmt.Sprintf("workspace=%s deducted=%d unrecovered=%d pi=%s", res.WorkspaceID, res.CreditsDeducted, res.UnrecoveredCredits, o.PaymentIntent))
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"status":              outcome,
			"credits_deducted":    res.CreditsDeducted,
			"unrecovered_credits": res.UnrecoveredCredits,
		})
		return

	default:
		if s.metrics != nil {
			s.metrics.RecordStripeWebhook("other", "ignored")
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "ignored"})
	}
}

func stripeOrgID(login string) int64 {
	sum := sha256.Sum256([]byte(strings.ToLower(strings.TrimSpace(login))))
	id := int64(binary.BigEndian.Uint64(sum[:8]) >> 1)
	if id == 0 {
		return 1
	}
	return id
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

func writeAppError(w http.ResponseWriter, err error) {
	code := apperr.CodeOf(err)
	writeJSON(w, code.HTTPStatus(), map[string]string{
		"error_code": string(code),
		"message":    guard.ScrubSecretsAndPII(err.Error()),
	})
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (sr *statusRecorder) WriteHeader(code int) {
	sr.status = code
	sr.ResponseWriter.WriteHeader(code)
}
