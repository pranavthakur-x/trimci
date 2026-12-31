package web

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/trimci/trimci/internal/analyzer"
	"github.com/trimci/trimci/internal/apperr"
	"github.com/trimci/trimci/internal/assist"
	"github.com/trimci/trimci/internal/domain"
	"github.com/trimci/trimci/internal/ghapp"
	"github.com/trimci/trimci/internal/guard"
	"github.com/trimci/trimci/internal/obs"
	"github.com/trimci/trimci/internal/patcher"
	"github.com/trimci/trimci/internal/queue"
	"github.com/trimci/trimci/internal/store"
	"github.com/trimci/trimci/internal/teams"
)

// ServerConfig holds secrets and dependencies for the single-binary HTTP + Webhook + Embedded Web UI server.
type ServerConfig struct {
	GitHubWebhookSecret string
	StripeWebhookSecret string
	GitHubClientID      string
	GitHubClientSecret  string
	GitHubAppSlug       string
	AppConfigPath       string
	GitHubAPIBaseURL    string
	GitHubWebBaseURL    string
	SessionSecret       string
	StripeSecretKey     string
	StripePriceCredits  string
	PublicBaseURL       string
	OpenAIAPIKey          string
	OpenAIBaseURL         string
	OpenAIModel           string
	OpenAIMaxTokens       int
	OpenAIReasoningEffort string
	OnAIConfigChange      func(assist.Client)
	PublicRatePerSec      float64
	PublicBurst         int
	Teams               *teams.Service
	Store               store.Store
	Queue               queue.Queue
	Analyzer            *analyzer.Engine
	Patcher             *patcher.Engine
	GitHub              ghapp.GitHubGateway
}

// Server serves GitHub webhooks, Stripe webhooks, health probes, JSON APIs, and the embedded 5-pane Web Control Plane.
type Server struct {
	cfg           ServerConfig
	mux           *http.ServeMux
	ipLimiter     *guard.IPRateLimiter
	aiLimiter     *guard.IPRateLimiter
	fallbackStore store.Store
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
		authState: dynamicAuthConfig{
			clientID:      strings.TrimSpace(cfg.GitHubClientID),
			clientSecret:  strings.TrimSpace(cfg.GitHubClientSecret),
			webhookSecret: strings.TrimSpace(cfg.GitHubWebhookSecret),
			sessionSecret: strings.TrimSpace(cfg.SessionSecret),
			appSlug:       strings.TrimSpace(cfg.GitHubAppSlug),
		},
		userTokens: make(map[string]storedUserToken),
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
	s.mux.HandleFunc("POST /api/v1/billing/checkout", s.handleBillingCheckout)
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

		var handlerErr error
		defer func() {
			if recPanic := recover(); recPanic != nil {
				rec.status = http.StatusInternalServerError
				handlerErr = apperr.New(apperr.CodeInternal, "web.panicRecovery", "recovered HTTP panic")
				http.Error(rec, "internal server error", http.StatusInternalServerError)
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
	if s.cfg.Store != nil {
		if err := s.cfg.Store.Ping(r.Context()); err != nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"status": "unready", "error": err.Error()})
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ready"})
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
		writeAppError(w, err)
		return
	}
	var event struct {
		Type string `json:"type"`
		Data struct {
			Object struct {
				ID            string `json:"id"`
				Mode          string `json:"mode"`
				PaymentStatus string `json:"payment_status"`
				Metadata      struct {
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
	if event.Type != "checkout.session.completed" && event.Type != "checkout.session.async_payment_succeeded" {
		writeJSON(w, 200, map[string]string{"status": "ignored"})
		return
	}
	o := event.Data.Object
	if o.PaymentStatus != "paid" {
		writeJSON(w, 200, map[string]string{"status": "unpaid"})
		return
	}
	n, e := strconv.ParseInt(o.Metadata.Credits, 10, 64)
	if e != nil || n <= 0 || o.ID == "" || o.Mode != "payment" || o.PaymentStatus != "paid" || !hmac.Equal([]byte(o.Metadata.Signature), []byte(s.creditMetadata(o.Metadata.Workspace, n))) {
		teamError(w, teams.ErrInvalid)
		return
	}
	if e = s.teams.Grant(r.Context(), o.Metadata.Workspace, n, "stripe:"+o.ID); e != nil {
		teamError(w, e)
		return
	}
	writeJSON(w, 200, map[string]string{"status": "processed"})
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
