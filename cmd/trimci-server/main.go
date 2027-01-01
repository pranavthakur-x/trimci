package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/trimci/trimci/internal/analyzer"
	"github.com/trimci/trimci/internal/apperr"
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
	"github.com/trimci/trimci/internal/teams"
	"github.com/trimci/trimci/internal/web"
)

func main() {
	port := strings.TrimSpace(os.Getenv("PORT"))
	if port == "" {
		port = "8080"
	}
	if len(os.Args) > 1 && (os.Args[1] == "-healthcheck" || os.Args[1] == "--healthcheck") {
		client := &http.Client{Timeout: 3 * time.Second}
		resp, err := client.Get("http://127.0.0.1:" + port + "/readyz")
		if err != nil {
			os.Exit(1)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			os.Exit(1)
		}
		os.Exit(0)
	}

	logger := obs.NewJSONLogger(os.Stdout, slog.LevelInfo)
	obs.SetDefaultLogger(logger)

	rootCtx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	bootCtx, bootSpan := obs.StartSpan(rootCtx, "server.Bootstrap")

	var st interface {
		store.Store
		store.EvidenceStore
	}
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

	alerts := obs.NewAlertNotifier(os.Getenv("TRIMCI_ALERT_WEBHOOK_URL"), os.Getenv("TRIMCI_ENV"), 5*time.Minute)

	teamService := teams.New(st)
	evidenceWorkspaces := workspaceSet(os.Getenv("TRIMCI_EVIDENCE_WORKSPACES"))
	var collector *ghapp.AttemptCollector
	if producers := workspaceSet(os.Getenv("TRIMCI_EVIDENCE_COLLECT_WORKSPACES")); len(producers) > 0 {
		collector = &ghapp.AttemptCollector{Queue: jq, Workspaces: producers, Grants: teamService, Store: st}
	}
	// Register durable async queue worker handlers
	wp := queue.NewWorkerPool(jq, 250*time.Millisecond)
	wp.SetAlertNotifier(alerts)
	wp.Register(queue.JobRepoBackfillAndAudit, func(ctx context.Context, job *queue.Job) (retErr error) {
		var p web.BackfillJobPayload
		if err := json.Unmarshal(job.Payload, &p); err != nil {
			return err
		}
		if p.WorkspaceID == "" || p.RepoID <= 0 || p.ChargeKey == "" || p.InstallationID != job.InstallationID {
			return nil
		}
		claimed, claimErr := teamService.HasScanClaim(ctx, p.WorkspaceID, p.RepoID, p.ChargeKey)
		if claimErr != nil {
			return claimErr
		}
		if !claimed {
			return teamService.ClearOrphanScanStatus(ctx, p.WorkspaceID, p.RepoID)
		}
		refund := func() {
			c := context.WithoutCancel(ctx)
			if repo, e := st.GetRepository(c, p.RepoID); e == nil && repo.BackfillStatus == "scanning" {
				repo.BackfillStatus = "failed"
				_ = st.UpsertRepository(c, repo)
			}
			_ = teamService.FinishScan(c, p.WorkspaceID, p.RepoID, p.ChargeKey, true)
		}
		defer func() {
			if recovered := recover(); recovered != nil {
				retErr = apperr.New(apperr.CodeInternal, "scan.worker", "scan worker failed")
			}
			if retErr != nil && (job.Attempt >= job.MaxAttempts || !apperr.CodeOf(retErr).IsRetryable()) {
				refund()
			}
		}()
		workspace, e := teamService.WorkspaceForRepo(ctx, p.RepoID)
		if e != nil {
			return e
		}
		repo, e := st.GetRepository(ctx, p.RepoID)
		inst, ie := st.GetInstallation(ctx, p.InstallationID)
		if e == nil && repo.BackfillStatus == "completed" {
			return teamService.FinishScan(ctx, p.WorkspaceID, p.RepoID, p.ChargeKey, false)
		}
		if workspace != p.WorkspaceID || e != nil || !repo.IsEnabled || repo.BackfillStatus != "scanning" || repo.InstallationID != p.InstallationID || !strings.EqualFold(repo.FullName, p.Owner+"/"+p.Repo) || ie != nil || inst.SuspendedAt != nil {
			refund()
			return nil
		}
		scanOrch := ghapp.NewOrchestrator(st, ghapp.WithRepositoryIdentity(gw, p.RepoID), ae, pe, ct)
		result, err := scanOrch.SyncAndAuditRepository(ctx, p.InstallationID, p.Owner, p.Repo, true)
		if err != nil && (job.Attempt >= job.MaxAttempts || !apperr.CodeOf(err).IsRetryable()) {
			refund()
		}
		if err == nil {
			collector.ObserveHistory(ctx, gw, result.Repo, result.RunHints)
			_ = teamService.FinishScan(context.WithoutCancel(ctx), p.WorkspaceID, p.RepoID, p.ChargeKey, false)
		}
		return err

	})
	wp.Register(queue.JobBenchmarkEval, func(ctx context.Context, job *queue.Job) error {
		var p web.BenchmarkJobPayload
		if err := json.Unmarshal(job.Payload, &p); err != nil {
			return err
		}
		_, err := orch.HandleBenchmarkDelivery(ctx, p.RepoID, p.BranchName, p.RunID, p.Attempt, p.HeadSHA)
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
	var webSrv *web.Server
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
			collector.Observe(ctx, gw, repo, []domain.WorkflowRun{run})
			if err := webSrv.ScheduleInstalledAI(ctx, run); err != nil {
				return err
			}
		}
		return orch.RecomputeRealizedSavings(ctx, p.RepoID)
	})
	wp.Register(queue.JobPRCostCheck, func(ctx context.Context, job *queue.Job) (retErr error) {
		var p struct {
			WorkspaceID string `json:"workspace_id"`
			RepoID      int64  `json:"repo_id"`
			PRNumber    int    `json:"pr_number"`
			BaseRef     string `json:"base_ref"`
			HeadRef     string `json:"head_ref"`
		}
		if e := json.Unmarshal(job.Payload, &p); e != nil {
			return e
		}
		if p.WorkspaceID == "" || p.RepoID <= 0 || p.PRNumber <= 0 || p.HeadRef == "" {
			return nil
		}
		owner, e := teamService.WorkspaceForRepo(ctx, p.RepoID)
		if e != nil {
			return e
		}
		repo, e := st.GetRepository(ctx, p.RepoID)
		if e != nil || owner != p.WorkspaceID || !repo.IsEnabled || repo.InstallationID != job.InstallationID {
			return nil
		}
		inst, e := st.GetInstallation(ctx, job.InstallationID)
		if e != nil || inst.SuspendedAt != nil {
			return nil
		}
		key := fmt.Sprintf("pr:%d:%d:%s", p.RepoID, p.PRNumber, p.HeadRef)
		reserved := false
		skip := errors.New("PR already processed")
		defer func() {
			if recovered := recover(); recovered != nil {
				retErr = apperr.New(apperr.CodeInternal, "guardrail.worker", "guardrail worker failed")
			}
			if reserved && retErr != nil && (job.Attempt >= job.MaxAttempts || !apperr.CodeOf(retErr).IsRetryable()) {
				_ = teamService.FinishPR(context.WithoutCancel(ctx), p.WorkspaceID, key, job.ID, true)
			}
		}()

		produced, e := orch.HandleWorkflowCostCheckResult(ctx, p.RepoID, p.PRNumber, p.BaseRef, p.HeadRef, func() error {
			ok, err := teamService.ReservePR(ctx, p.WorkspaceID, key, job.ID)
			if err != nil {
				return err
			}
			if !ok {
				return skip
			}
			reserved = true
			return nil
		})
		if errors.Is(e, teams.ErrInsufficientCredits) || errors.Is(e, skip) {
			return nil
		}
		if reserved && (e == nil || job.Attempt >= job.MaxAttempts || !apperr.CodeOf(e).IsRetryable()) {
			if finishErr := teamService.FinishPR(context.WithoutCancel(ctx), p.WorkspaceID, key, job.ID, e != nil || !produced); finishErr != nil {
				return finishErr
			}
		}
		return e
	})

	appCfgPath := strings.TrimSpace(os.Getenv("TRIMCI_APP_CONFIG_PATH"))
	if appCfgPath == "" {
		appCfgPath = ".trimci-app.json"
	}

	webSrv, wErr := web.NewServer(web.ServerConfig{
		EvidenceWorkspaces:    evidenceWorkspaces,
		EvidenceCollector:     collector,
		GitHubWebhookSecret:   os.Getenv("GITHUB_WEBHOOK_SECRET"),
		StripeWebhookSecret:   os.Getenv("STRIPE_WEBHOOK_SECRET"),
		GitHubClientID:        os.Getenv("GITHUB_CLIENT_ID"),
		GitHubClientSecret:    os.Getenv("GITHUB_CLIENT_SECRET"),
		GitHubAppSlug:         os.Getenv("GITHUB_APP_SLUG"),
		AppConfigPath:         appCfgPath,
		SessionSecret:         os.Getenv("SESSION_SECRET"),
		StripeSecretKey:       os.Getenv("STRIPE_SECRET_KEY"),
		StripePriceCredits:    os.Getenv("STRIPE_PRICE_CREDITS"),
		PublicBaseURL:         os.Getenv("PUBLIC_BASE_URL"),
		MetricsToken:          os.Getenv("TRIMCI_METRICS_TOKEN"),
		Alerts:                alerts,
		OpenAIAPIKey:          os.Getenv("OPENAI_API_KEY"),
		OpenAIBaseURL:         os.Getenv("OPENAI_BASE_URL"),
		OpenAIModel:           os.Getenv("OPENAI_MODEL"),
		OpenAIReasoningEffort: os.Getenv("OPENAI_REASONING_EFFORT"),
		OnAIConfigChange:      orch.SetReviewer,
		Teams:                 teamService,
		Store:                 st,
		Queue:                 jq,
		Analyzer:              ae,
		Patcher:               pe,
		GitHub:                gw,
	})
	if wErr != nil {
		bootSpan.End(&wErr)
		os.Exit(1)
	}
	wp.Register(queue.JobEvidenceHistory, collector.HistoryHandler(gw, st))
	wp.Register(queue.JobInstalledAI, webSrv.RunInstalledAI)
	orch.SetReviewer(webSrv.AssistClient())

	httpServer := &http.Server{
		Addr:              ":" + port,
		Handler:           webSrv.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      65 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	bootSpan.End(nil)

	go wp.Run(rootCtx, 4)
	go orch.MonitorRegressions(rootCtx)
	go orch.RecoverDrafts(rootCtx)
	go webSrv.RunPublicScans(rootCtx)

	// Periodic self-healing janitor: wakes expired 30-day snoozes, expires zombie Draft PRs, prunes expired sessions, and reaps stuck queue jobs.
	go func() {
		ticker := time.NewTicker(5 * time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-rootCtx.Done():
				return
			case now := <-ticker.C:
				_, _ = janitor.RunMaintenanceSweep(rootCtx, st, jq, now.UTC())
				webSrv.PruneExpiredSessions(rootCtx)
				webSrv.PurgePublicScans(rootCtx)
				if _, err := teamService.ReconcileOrphanScans(rootCtx, now.UTC().Add(-15*time.Minute)); err != nil {
					logger.Error("scan reconciliation failed", slog.Any("error", err))
					alerts.Notify(rootCtx, obs.AlertCritical, "scan_reconcile_failed", "scan_reconcile_failed", "Orphan scan credit reconciliation failed", err.Error())
				}
				if sp, ok := jq.(queue.StatsProvider); ok {
					if qs, err := sp.Stats(rootCtx); err == nil {
						obs.DefaultMetrics().SetQueueDeadCurrent(qs.Dead)
						if qs.Dead > 0 {
							alerts.Notify(rootCtx, obs.AlertWarning, "queue_dead_jobs", "queue_dead_jobs",
								"Dead-letter background jobs present",
								fmt.Sprintf("dead=%d available=%d running=%d", qs.Dead, qs.Available, qs.Running))
						}
					}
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

func workspaceSet(raw string) map[string]bool {
	ids := map[string]bool{}
	for id := range strings.SplitSeq(raw, ",") {
		if id = strings.TrimSpace(id); id != "" {
			ids[id] = true
		}
	}
	return ids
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
