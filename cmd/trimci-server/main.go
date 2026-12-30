package main

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/trimci/trimci/internal/analyzer"
	"github.com/trimci/trimci/internal/assist"
	"github.com/trimci/trimci/internal/benchmark"
	"github.com/trimci/trimci/internal/domain"
	"github.com/trimci/trimci/internal/ghapp"
	"github.com/trimci/trimci/internal/janitor"
	"github.com/trimci/trimci/internal/obs"
	"github.com/trimci/trimci/internal/patcher"
	"github.com/trimci/trimci/internal/queue"
	"github.com/trimci/trimci/internal/ratelimit"
	"github.com/trimci/trimci/internal/store"
	"github.com/trimci/trimci/internal/web"
)

func main() {
	logger := obs.NewJSONLogger(os.Stdout, slog.LevelInfo)
	obs.SetDefaultLogger(logger)

	rootCtx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	bootCtx, bootSpan := obs.StartSpan(rootCtx, "server.Bootstrap")

	port := strings.TrimSpace(os.Getenv("PORT"))
	if port == "" {
		port = "8080"
	}

	var st store.Store
	var jq queue.Queue
	var pgStore *store.PostgresStore

	dbURL := strings.TrimSpace(os.Getenv("DATABASE_URL"))
	if dbURL != "" {
		ps, err := store.NewPostgresStore(bootCtx, dbURL)
		if err != nil {
			bootSpan.End(&err)
			os.Exit(1)
		}
		pgStore = ps
		defer pgStore.Close()
		st = ps
		jq = queue.NewPostgresQueue(ps.Pool())
		logger.Info("storage initialized", slog.String("mode", "postgresql_16_partitioned"))
	} else {
		st = store.NewMemoryStore()
		jq = queue.NewMemoryQueue()
		logger.Info("storage initialized", slog.String("mode", "in_memory_zero_dep"))
	}

	appID, _ := strconv.ParseInt(strings.TrimSpace(os.Getenv("GITHUB_APP_ID")), 10, 64)
	privKey := loadPrivateKey()

	rl := ratelimit.NewTracker(ratelimit.DefaultBackgroundReserve)
	gw := ghapp.NewLiveGitHubGateway(ghapp.LiveGatewayConfig{
		BaseAPIURL:    strings.TrimSpace(os.Getenv("GITHUB_ENTERPRISE_API_URL")),
		AppID:         appID,
		PrivateKeyPEM: privKey,
		PersonalToken: strings.TrimSpace(os.Getenv("GITHUB_TOKEN")),
		RateLimiter:   rl,
	})

	ae := analyzer.NewDefaultEngine()
	pe := patcher.NewEngine(ae)
	ct := benchmark.NewConfidenceTracker()
	orch := ghapp.NewOrchestrator(st, gw, ae, pe, ct)
	orch.SetReviewer(assist.Client{APIKey: os.Getenv("OPENAI_API_KEY"), BaseURL: os.Getenv("OPENAI_BASE_URL"), Model: os.Getenv("OPENAI_MODEL")})

	// Register durable async queue worker handlers
	wp := queue.NewWorkerPool(jq, 250*time.Millisecond)
	wp.Register(queue.JobRepoBackfillAndAudit, func(ctx context.Context, job *queue.Job) error {
		var p web.BackfillJobPayload
		if err := json.Unmarshal(job.Payload, &p); err != nil {
			return err
		}
		if inst, iErr := st.GetInstallation(ctx, p.InstallationID); iErr == nil && inst.SuspendedAt != nil {
			return nil
		}
		result, err := orch.SyncAndAuditRepository(ctx, p.InstallationID, p.Owner, p.Repo, false)
		if err != nil {
			return err
		}
		return orch.RecomputeRealizedSavings(ctx, result.Repo.ID)
	})
	wp.Register(queue.JobBenchmarkEval, func(ctx context.Context, job *queue.Job) error {
		var p web.BenchmarkJobPayload
		if err := json.Unmarshal(job.Payload, &p); err != nil {
			return err
		}
		_, err := orch.HandleBenchmarkRunCompleted(ctx, p.RepoID, p.BranchName, p.RunID, p.Conclusion, p.DurationSec, p.BilledMinutes, false, "", nil)
		return err
	})
	wp.Register(queue.JobCheckboxAction, func(ctx context.Context, job *queue.Job) error {
		var p web.CheckboxJobPayload
		if err := json.Unmarshal(job.Payload, &p); err != nil {
			return err
		}
		if p.PRNumber > 0 {
			return orch.HandlePRCheckboxEdit(ctx, p.RepoID, p.PRNumber, p.BeforeBody, p.AfterBody)
		}
		_, err := orch.HandleIssueCheckboxEdit(ctx, p.RepoID, p.IssueNumber, p.BeforeBody, p.AfterBody)
		return err
	})
	wp.Register(queue.JobSavingsRecompute, func(ctx context.Context, job *queue.Job) error {
		var p struct {
			RepoID   int64     `json:"repo_id"`
			RunID    int64     `json:"run_id"`
			PRNumber int       `json:"pr_number"`
			MergedAt time.Time `json:"merged_at"`
		}
		if err := json.Unmarshal(job.Payload, &p); err != nil {
			return err
		}
		if p.PRNumber > 0 {
			return orch.HandleMergedOptimizationPR(ctx, p.RepoID, p.PRNumber, p.MergedAt)
		}
		if p.RunID > 0 {
			repo, err := st.GetRepository(ctx, p.RepoID)
			if err != nil {
				return err
			}
			if !repo.IsEnabled || repo.InstallationID != job.InstallationID {
				return nil
			}
			run, jobs, err := gw.FetchCompletedRun(ctx, repo, p.RunID)
			if err != nil {
				return err
			}
			if run.ID == 0 {
				return nil
			}
			if err := st.RecordWorkflowRuns(ctx, []domain.WorkflowRun{run}); err != nil {
				return err
			}
			if err := st.RecordWorkflowJobs(ctx, jobs); err != nil {
				return err
			}
		}
		return orch.RecomputeRealizedSavings(ctx, p.RepoID)
	})
	wp.Register(queue.JobPRCostCheck, func(ctx context.Context, job *queue.Job) error {
		var p struct {
			RepoID   int64  `json:"repo_id"`
			PRNumber int    `json:"pr_number"`
			BaseRef  string `json:"base_ref"`
			HeadRef  string `json:"head_ref"`
		}
		if err := json.Unmarshal(job.Payload, &p); err != nil {
			return err
		}
		return orch.HandleWorkflowCostCheck(ctx, p.RepoID, p.PRNumber, p.BaseRef, p.HeadRef)
	})

	appCfgPath := strings.TrimSpace(os.Getenv("TRIMCI_APP_CONFIG_PATH"))
	if appCfgPath == "" {
		appCfgPath = ".trimci-app.json"
	}

	webSrv, wErr := web.NewServer(web.ServerConfig{
		GitHubWebhookSecret: os.Getenv("GITHUB_WEBHOOK_SECRET"),
		StripeWebhookSecret: os.Getenv("STRIPE_WEBHOOK_SECRET"),
		GitHubClientID:      os.Getenv("GITHUB_CLIENT_ID"),
		GitHubClientSecret:  os.Getenv("GITHUB_CLIENT_SECRET"),
		GitHubAppSlug:       os.Getenv("GITHUB_APP_SLUG"),
		AppConfigPath:       appCfgPath,
		SessionSecret:       os.Getenv("SESSION_SECRET"),
		StripeSecretKey:     os.Getenv("STRIPE_SECRET_KEY"),
		StripePricePro:      os.Getenv("STRIPE_PRICE_PRO"),
		StripePriceTeam:     os.Getenv("STRIPE_PRICE_TEAM"),
		PublicBaseURL:       os.Getenv("PUBLIC_BASE_URL"),
		OpenAIAPIKey:        os.Getenv("OPENAI_API_KEY"),
		OpenAIBaseURL:       os.Getenv("OPENAI_BASE_URL"),
		OpenAIModel:         os.Getenv("OPENAI_MODEL"),
		Store:               st,
		Queue:               jq,
		Analyzer:            ae,
		Patcher:             pe,
		GitHub:              gw,
	})
	if wErr != nil {
		bootSpan.End(&wErr)
		os.Exit(1)
	}
	if dbURL == "" && !strings.EqualFold(strings.TrimSpace(os.Getenv("TRIMCI_EMPTY_START")), "true") {
		_ = webSrv.SeedDemoWorkspace(bootCtx)
	}
	if dbURL == "" {
		webSrv.RestoreSelectedRepositories(bootCtx)
	}

	httpServer := &http.Server{
		Addr:              ":" + port,
		Handler:           webSrv.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	bootSpan.End(nil)

	go wp.Run(rootCtx, 4)

	// Periodic self-healing janitor: wakes expired 30-day snoozes, expires zombie Draft PRs, and reaps stuck queue jobs.
	go func() {
		ticker := time.NewTicker(5 * time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-rootCtx.Done():
				return
			case now := <-ticker.C:
				_, _ = janitor.RunMaintenanceSweep(rootCtx, st, jq, now.UTC())
			}
		}
	}()

	go func() {
		ticker := time.NewTicker(6 * time.Hour)
		defer ticker.Stop()
		for {
			select {
			case <-rootCtx.Done():
				return
			case <-ticker.C:
				repos, err := st.ListRepositories(rootCtx)
				if err != nil {
					continue
				}
				for _, repo := range repos {
					if !repo.IsEnabled || repo.InstallationID == 0 {
						continue
					}
					if inst, iErr := st.GetInstallation(rootCtx, repo.InstallationID); iErr == nil && inst.SuspendedAt != nil {
						continue
					}
					parts := strings.SplitN(repo.FullName, "/", 2)
					if len(parts) != 2 {
						continue
					}
					_, _ = jq.Enqueue(rootCtx, queue.JobRepoBackfillAndAudit, repo.InstallationID, web.BackfillJobPayload{
						InstallationID: repo.InstallationID,
						Owner:          parts[0],
						Repo:           parts[1],
					}, 0)
				}
			}
		}
	}()

	go func() {
		logger.Info("trimci-server listening", slog.String("addr", httpServer.Addr))
		if err := httpServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Error("http server crashed", slog.String("error", err.Error()))
			stop()
		}
	}()

	<-rootCtx.Done()
	logger.Info("shutting down gracefully")

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = httpServer.Shutdown(shutdownCtx)
}

func loadPrivateKey() []byte {
	if raw := strings.TrimSpace(os.Getenv("GITHUB_APP_PRIVATE_KEY_PEM")); raw != "" {
		return []byte(strings.ReplaceAll(raw, `\n`, "\n"))
	}
	if p := strings.TrimSpace(os.Getenv("GITHUB_APP_PRIVATE_KEY_PATH")); p != "" {
		b, _ := os.ReadFile(p)
		return b
	}
	return nil
}
