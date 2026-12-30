package web

import (
	"context"
	"crypto/sha256"
	"embed"
	"encoding/binary"
	"encoding/json"
	"html/template"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/trimci/trimci/internal/analyzer"
	"github.com/trimci/trimci/internal/apperr"
	"github.com/trimci/trimci/internal/domain"
	"github.com/trimci/trimci/internal/ghapp"
	"github.com/trimci/trimci/internal/guard"
	"github.com/trimci/trimci/internal/obs"
	"github.com/trimci/trimci/internal/patcher"
	"github.com/trimci/trimci/internal/queue"
	"github.com/trimci/trimci/internal/store"
)

//go:embed templates/portal.html static/*
var templateFS embed.FS

// ServerConfig holds secrets and dependencies for the single-binary HTTP + Webhook + Embedded Web UI server.
type ServerConfig struct {
	GitHubWebhookSecret string
	StripeWebhookSecret string
	GitHubClientID      string
	GitHubClientSecret  string
	SessionSecret       string
	StripeSecretKey     string
	StripePricePro      string
	StripePriceTeam     string
	PublicBaseURL       string
	OpenAIAPIKey        string
	OpenAIBaseURL       string
	OpenAIModel         string
	PublicRatePerSec    float64
	PublicBurst         int
	Store               store.Store
	Queue               queue.Queue
	Analyzer            *analyzer.Engine
	Patcher             *patcher.Engine
	GitHub              ghapp.GitHubGateway
}

// Server serves GitHub webhooks, Stripe webhooks, health probes, JSON APIs, and the embedded 5-pane Web Control Plane.
type Server struct {
	cfg           ServerConfig
	tmpl          *template.Template
	mux           *http.ServeMux
	ipLimiter     *guard.IPRateLimiter
	fallbackStore store.Store
}

// NewServer constructs and wires all routes and Stripe-grade canonical logging middlewares.
func NewServer(cfg ServerConfig) (*Server, error) {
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
	tmpl, err := template.ParseFS(templateFS, "templates/portal.html")
	if err != nil {
		return nil, apperr.Wrap(apperr.CodeInternal, "web.NewServer", "failed parsing embedded portal.html", err)
	}

	s := &Server{
		cfg:           cfg,
		tmpl:          tmpl,
		mux:           http.NewServeMux(),
		ipLimiter:     guard.NewIPRateLimiter(rate, burst, 10_000),
		fallbackStore: store.NewMemoryStore(),
	}
	s.registerRoutes()
	return s, nil
}

// Handler returns the root `http.Handler` wrapped with panic recovery, security headers, and Request-ID canonical logging.
func (s *Server) Handler() http.Handler {
	return s.canonicalRequestMiddleware(s.mux)
}

func (s *Server) registerRoutes() {
	staticFS := http.FileServerFS(templateFS)
	s.mux.Handle("GET /static/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store, must-revalidate")
		staticFS.ServeHTTP(w, r)
	}))
	s.mux.HandleFunc("GET /healthz", s.handleHealthz)
	s.mux.HandleFunc("GET /readyz", s.handleReadyz)
	s.mux.HandleFunc("GET /", s.handleLedgerScreen)
	s.mux.HandleFunc("GET /audit", s.handleAuditScreen)
	s.mux.HandleFunc("POST /audit", s.handleAuditSubmit)
	s.mux.HandleFunc("GET /settings", s.handleSettingsScreen)
	s.mux.HandleFunc("GET /api/v1/dashboard", s.handleAPIDashboard)
	s.mux.HandleFunc("POST /api/v1/demo/seed", s.handleAPIDemoSeed)
	s.mux.HandleFunc("POST /api/v1/findings/action", s.handleAPIFindingAction)
	s.mux.HandleFunc("POST /api/v1/audit-github", s.handleAPIAuditGitHub)
	s.mux.HandleFunc("POST /api/v1/firewall/evaluate", s.handleAPIFirewallEvaluate)
	s.mux.HandleFunc("POST /api/v1/analyze-yaml", s.handleAPIAnalyzeYAML)
	s.mux.HandleFunc("GET /auth/github", s.handleAuthGitHub)
	s.mux.HandleFunc("GET /auth/github/callback", s.handleAuthCallback)
	s.mux.HandleFunc("GET /auth/logout", s.handleAuthLogout)
	s.mux.HandleFunc("GET /api/v1/session", s.handleAPISession)
	s.mux.HandleFunc("POST /api/v1/billing/checkout", s.handleBillingCheckout)
	s.mux.HandleFunc("POST /api/v1/findings/explain", s.handleAPIExplain)
	s.mux.HandleFunc("POST /api/v1/chat", s.handleAPIChat)
	s.mux.HandleFunc("POST /api/v1/settings/slack", s.handleAPISlackSettings)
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

type portalViewData struct {
	ActiveTab      string
	SampleYAML     string
	AuditFindings  []domain.Finding
	SecretWarnings []guard.SecretDetection
	AuditError     string
}

const defaultPlaygroundYAML = `name: Web App CI
on: [push, pull_request]

jobs:
  lint-and-build:
    runs-on: macos-latest
    steps:
      - uses: actions/checkout@v4
      - uses: actions/setup-node@v4
        with:
          node-version: 22
      - run: |
          npm ci
          npm run build
`

func (s *Server) handleLedgerScreen(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	data := portalViewData{
		ActiveTab:  "home",
		SampleYAML: defaultPlaygroundYAML,
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store, must-revalidate")
	_ = s.tmpl.Execute(w, data)
}

func (s *Server) handleAuditScreen(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store, must-revalidate")
	_ = s.tmpl.Execute(w, portalViewData{
		ActiveTab:  "audit",
		SampleYAML: defaultPlaygroundYAML,
	})
}

func (s *Server) handleAuditSubmit(w http.ResponseWriter, r *http.Request) {
	if !guard.VerifySameOriginBrowserPOST(r) {
		writeAppError(w, apperr.New(apperr.CodeForbidden, "web.handleAuditSubmit", "cross-origin browser POST rejected by CSRF guard"))
		return
	}
	if !s.ipLimiter.Allow(guard.ExtractClientIP(r), time.Now().UTC()) {
		w.Header().Set("Retry-After", "1")
		writeAppError(w, apperr.New(apperr.CodeRateLimited, "web.handleAuditSubmit", "per-IP audit rate limit exceeded"))
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, 2*1024*1024)
	_ = r.ParseForm()
	rawYAML := r.FormValue("yaml")

	data := portalViewData{
		ActiveTab:      "audit",
		SampleYAML:     guard.ScrubSecrets(rawYAML),
		SecretWarnings: guard.ScanHardcodedSecrets([]byte(rawYAML)),
	}

	findings, err := s.analyzeAndPatchRawYAML(r.Context(), ".github/workflows/ci.yml", []byte(rawYAML))
	if err != nil {
		data.AuditError = guard.ScrubSecretsAndPII(err.Error())
	} else {
		data.AuditFindings = findings
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store, must-revalidate")
	_ = s.tmpl.Execute(w, data)
}

func (s *Server) handleSettingsScreen(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store, must-revalidate")
	_ = s.tmpl.Execute(w, portalViewData{
		ActiveTab:  "settings",
		SampleYAML: defaultPlaygroundYAML,
	})
}

func (s *Server) handleAPIAnalyzeYAML(w http.ResponseWriter, r *http.Request) {
	if !s.ipLimiter.Allow(guard.ExtractClientIP(r), time.Now().UTC()) {
		w.Header().Set("Retry-After", "1")
		writeAppError(w, apperr.New(apperr.CodeRateLimited, "web.handleAPIAnalyzeYAML", "per-IP analyze rate limit exceeded"))
		return
	}

	var req struct {
		Path string `json:"path"`
		YAML string `json:"yaml"`
	}
	raw, rErr := io.ReadAll(io.LimitReader(r.Body, 2*1024*1024))
	if rErr != nil || json.Unmarshal(raw, &req) != nil {
		writeAppError(w, apperr.New(apperr.CodeInvalidInput, "web.handleAPIAnalyzeYAML", "invalid JSON request body"))
		return
	}
	if strings.TrimSpace(req.Path) == "" {
		req.Path = ".github/workflows/ci.yml"
	}

	secretWarnings := guard.ScanHardcodedSecrets([]byte(req.YAML))
	findings, err := s.analyzeAndPatchRawYAML(r.Context(), req.Path, []byte(req.YAML))
	if err != nil {
		writeAppError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"request_id":      obs.RequestID(r.Context()),
		"findings":        findings,
		"secret_warnings": secretWarnings,
	})
}

func (s *Server) analyzeAndPatchRawYAML(ctx context.Context, path string, rawYAML []byte) ([]domain.Finding, error) {
	repo := domain.Repository{
		ID:            1,
		FullName:      "preview/repo",
		DefaultBranch: "main",
		IsPrivate:     true,
		Config:        domain.DefaultRepoConfig(),
	}
	wf := domain.WorkflowFile{Path: path, RawYAML: rawYAML}
	findings, err := s.cfg.Analyzer.Analyze(ctx, &analyzer.AnalysisInput{
		Repo:              repo,
		Workflow:          wf,
		IncludeBelowFloor: true,
	})
	if err != nil {
		return nil, err
	}
	var verified []domain.Finding
	for _, f := range findings {
		if pRes, pErr := s.cfg.Patcher.PatchAndVerify(ctx, repo, wf, f); pErr == nil {
			f.UnifiedDiffPreview = guard.ScrubSecrets(pRes.UnifiedDiff)
			verified = append(verified, f)
		}
	}
	return verified, nil
}

// BackfillJobPayload is enqueued when an installation or push webhook arrives.
type BackfillJobPayload struct {
	InstallationID int64  `json:"installation_id"`
	Owner          string `json:"owner"`
	Repo           string `json:"repo"`
}

// BenchmarkJobPayload is enqueued when a workflow_run completes on a `trimci/opt-*` branch.
type BenchmarkJobPayload struct {
	RepoID        int64  `json:"repo_id"`
	BranchName    string `json:"branch_name"`
	RunID         int64  `json:"run_id"`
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
	if sErr := ghapp.VerifyWebhookSignature([]byte(s.cfg.GitHubWebhookSecret), r.Header.Get("X-Hub-Signature-256"), rawBody); sErr != nil {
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

	instID := envelope.Installation.ID
	if s.cfg.Queue != nil {
		switch eventType {
		case "installation":
			if envelope.Action == "deleted" || envelope.Action == "suspend" {
				_ = ghapp.DisableInstallation(ctx, s.cfg.Store, instID, true)
			}
			if envelope.Action == "unsuspend" {
				_ = ghapp.DisableInstallation(ctx, s.cfg.Store, instID, false)
			}
			fallthrough
		case "installation_repositories":
			repos := envelope.Repositories
			if eventType == "installation_repositories" {
				repos = envelope.RepositoriesAdded
			}
			if envelope.Action == "created" || envelope.Action == "added" {
				login := envelope.Installation.Account.Login
				if login == "" && len(repos) > 0 {
					if parts := strings.SplitN(repos[0].FullName, "/", 2); len(parts) == 2 {
						login = parts[0]
					}
				}
				if s.cfg.Store != nil && instID != 0 && login != "" {
					_ = ghapp.EnsureOrgAndInstallation(ctx, s.cfg.Store, instID, envelope.Installation.Account.ID, login, domain.ModeReadOnly)
				}
				for _, rp := range repos {
					parts := strings.SplitN(rp.FullName, "/", 2)
					if len(parts) == 2 {
						_, _ = s.cfg.Queue.Enqueue(ctx, queue.JobRepoBackfillAndAudit, instID, BackfillJobPayload{
							InstallationID: instID,
							Owner:          parts[0],
							Repo:           parts[1],
						}, 0)
					}
				}
			}
			if envelope.Action == "removed" && s.cfg.Store != nil {
				removed := make(map[string]bool, len(envelope.RepositoriesRemoved))
				for _, rp := range envelope.RepositoriesRemoved {
					removed[strings.ToLower(rp.FullName)] = true
				}
				if repos, lErr := s.cfg.Store.ListRepositories(ctx); lErr == nil {
					for _, repo := range repos {
						if removed[strings.ToLower(repo.FullName)] {
							repo.IsEnabled = false
							_ = s.cfg.Store.UpsertRepository(ctx, repo)
						}
					}
				}
			}
		case "workflow_run":
			if envelope.Action == "completed" {
				_, _ = s.cfg.Queue.Enqueue(ctx, queue.JobSavingsRecompute, instID, map[string]int64{"repo_id": envelope.Repository.ID}, 0)
			}
			if envelope.Action == "completed" && ghapp.IsTrimCIBotBranch(envelope.WorkflowRun.HeadBranch) {
				dur := int(envelope.WorkflowRun.UpdatedAt.Sub(envelope.WorkflowRun.RunStarted).Seconds())
				if dur < 0 {
					dur = 0
				}
				_, _ = s.cfg.Queue.Enqueue(ctx, queue.JobBenchmarkEval, instID, BenchmarkJobPayload{
					RepoID:        envelope.Repository.ID,
					BranchName:    envelope.WorkflowRun.HeadBranch,
					RunID:         envelope.WorkflowRun.ID,
					Conclusion:    envelope.WorkflowRun.Conclusion,
					DurationSec:   dur,
					BilledMinutes: (dur + 59) / 60,
				}, 0)
			}
		case "issues":
			if envelope.Action == "edited" && envelope.Changes.Body.From != "" {
				_, _ = s.cfg.Queue.Enqueue(ctx, queue.JobCheckboxAction, instID, CheckboxJobPayload{
					RepoID:      envelope.Repository.ID,
					IssueNumber: envelope.Issue.Number,
					BeforeBody:  envelope.Changes.Body.From,
					AfterBody:   envelope.Issue.Body,
				}, 0)
			}
		case "pull_request":
			if envelope.Action == "edited" && envelope.Changes.Body.From != "" {
				_, _ = s.cfg.Queue.Enqueue(ctx, queue.JobCheckboxAction, instID, CheckboxJobPayload{
					RepoID:     envelope.Repository.ID,
					PRNumber:   envelope.PullRequest.Number,
					BeforeBody: envelope.Changes.Body.From,
					AfterBody:  envelope.PullRequest.Body,
				}, 0)
			}
			if envelope.Action == "closed" && envelope.PullRequest.Merged {
				_, _ = s.cfg.Queue.Enqueue(ctx, queue.JobSavingsRecompute, instID, map[string]any{
					"repo_id":   envelope.Repository.ID,
					"pr_number": envelope.PullRequest.Number,
					"merged_at": envelope.PullRequest.MergedAt,
				}, 0)
			}
			if envelope.Action == "opened" || envelope.Action == "synchronize" {
				_, _ = s.cfg.Queue.Enqueue(ctx, queue.JobPRCostCheck, instID, map[string]any{
					"repo_id":   envelope.Repository.ID,
					"pr_number": envelope.PullRequest.Number,
					"base_ref":  envelope.PullRequest.Base.Ref,
					"head_ref":  envelope.PullRequest.Head.SHA,
				}, 0)
			}
		}
	}

	writeJSON(w, http.StatusAccepted, map[string]string{
		"status":     "queued",
		"request_id": obs.RequestID(ctx),
	})
}

func (s *Server) handleStripeWebhook(w http.ResponseWriter, r *http.Request) {
	rawBody, err := io.ReadAll(io.LimitReader(r.Body, 1024*1024))
	if err != nil {
		writeAppError(w, apperr.New(apperr.CodeInvalidInput, "web.handleStripeWebhook", "failed reading body"))
		return
	}
	if vErr := VerifyStripeSignature(s.cfg.StripeWebhookSecret, r.Header.Get("Stripe-Signature"), rawBody, time.Now().UTC()); vErr != nil {
		writeAppError(w, vErr)
		return
	}

	var event struct {
		Type string `json:"type"`
		Data struct {
			Object struct {
				Customer string `json:"customer"`
				Metadata struct {
					GitHubOrgLogin string `json:"github_org_login"`
					PlanTier       string `json:"plan_tier"`
				} `json:"metadata"`
			} `json:"object"`
		} `json:"data"`
	}
	if jErr := json.Unmarshal(rawBody, &event); jErr != nil {
		writeAppError(w, apperr.Wrap(apperr.CodeInvalidInput, "web.handleStripeWebhook", "invalid stripe JSON", jErr))
		return
	}

	if s.cfg.Store != nil {
		switch event.Type {
		case "checkout.session.completed", "customer.subscription.updated":
			tier := domain.PlanTier(event.Data.Object.Metadata.PlanTier)
			if !tier.IsValid() {
				tier = domain.PlanPro
			}
			login := event.Data.Object.Metadata.GitHubOrgLogin
			if uErr := s.cfg.Store.UpdateOrganizationPlan(r.Context(), event.Data.Object.Customer, login, tier); uErr != nil && login != "" {
				_ = s.cfg.Store.UpsertOrganization(r.Context(), domain.Organization{
					Login:            login,
					GitHubOrgID:      stripeOrgID(login),
					Plan:             tier,
					StripeCustomerID: event.Data.Object.Customer,
					DefaultObjective: domain.ObjectiveCostFirst,
				})
			}
		case "customer.subscription.deleted":
			_ = s.cfg.Store.UpdateOrganizationPlan(r.Context(), event.Data.Object.Customer, event.Data.Object.Metadata.GitHubOrgLogin, domain.PlanFree)
		}
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "processed"})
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
