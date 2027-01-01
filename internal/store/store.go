package store

import (
	"context"
	_ "embed"
	"time"

	"github.com/trimci/trimci/internal/domain"
)

//go:embed migrations/001_init.sql
var InitialMigrationSQL string

// Store defines the Hexagonal persistence port for TrimCI.
// Both PostgresStore (production ACID + partitioned tables) and MemoryStore (zero-DB local & integration tests)
// implement this exact contract.
type Store interface {
	ReceiptStore
	ReserveDraft(context.Context, DraftIntent) (bool, error)
	Ping(ctx context.Context) error

	// Webhook Idempotency
	ClaimWebhookDelivery(ctx context.Context, deliveryID, eventType string) (firstTime bool, err error)
	ReleaseWebhookDelivery(ctx context.Context, deliveryID string) error

	// Organizations & Installations
	UpsertOrganization(ctx context.Context, org domain.Organization) error
	GetOrganizationByLogin(ctx context.Context, login string) (domain.Organization, error)
	UpdateOrganizationPlan(ctx context.Context, stripeCustomerID, login string, plan domain.PlanTier) error
	UpsertInstallation(ctx context.Context, inst domain.Installation) error
	GetInstallation(ctx context.Context, installationID int64) (domain.Installation, error)
	SetInstallationSuspended(ctx context.Context, installationID int64, suspendedAt *time.Time) error
	SetRepositoriesEnabledForInstallation(ctx context.Context, installationID int64, enabled bool) error
	UpdateOrganizationSlackWebhook(ctx context.Context, login, webhookURL string) error

	// Repositories & Workflow Files
	UpsertRepository(ctx context.Context, repo domain.Repository) error
	GetRepository(ctx context.Context, repoID int64) (domain.Repository, error)
	ListRepositories(ctx context.Context) ([]domain.Repository, error)
	UpsertWorkflowFile(ctx context.Context, wf domain.WorkflowFile) error
	ReplaceWorkflowFiles(ctx context.Context, repoID int64, files []domain.WorkflowFile) error
	ListWorkflowFiles(ctx context.Context, repoID int64) ([]domain.WorkflowFile, error)

	// Telemetry & Cache Intelligence
	RecordWorkflowRuns(ctx context.Context, runs []domain.WorkflowRun) error
	ListWorkflowRuns(ctx context.Context, repoID int64, since time.Time) ([]domain.WorkflowRun, error)
	RecordWorkflowJobs(ctx context.Context, jobs []domain.WorkflowJob) error
	ListWorkflowJobs(ctx context.Context, repoID int64, since time.Time) ([]domain.WorkflowJob, error)
	RecordCacheEvents(ctx context.Context, events []domain.CacheEvent) error
	ListCacheEvents(ctx context.Context, repoID int64, since time.Time) ([]domain.CacheEvent, error)
	SaveCacheSnapshot(ctx context.Context, snap domain.CacheSnapshot) error
	LatestCacheSnapshot(ctx context.Context, repoID int64) (domain.CacheSnapshot, bool, error)

	// Findings, Auto-PRs, Benchmarks & Realized ROI Ledger
	UpsertFinding(ctx context.Context, f domain.Finding) (domain.Finding, error)
	ReconcileCancellationFindings(ctx context.Context, repoID int64, currentIDs []string) error
	GetFinding(ctx context.Context, findingID string) (domain.Finding, error)
	ListFindings(ctx context.Context, repoID int64) ([]domain.Finding, error)
	ListAllFindings(ctx context.Context) ([]domain.Finding, error)
	UpdateFindingStatus(ctx context.Context, findingID string, status domain.FindingStatus, snoozeUntil *time.Time) error

	UpsertOptimizationPR(ctx context.Context, pr domain.OptimizationPR) error
	GetOptimizationPRByBranch(ctx context.Context, repoID int64, branchName string) (domain.OptimizationPR, bool, error)
	GetOptimizationPRByNumber(ctx context.Context, repoID int64, prNumber int) (domain.OptimizationPR, bool, error)
	ListOptimizationPRs(ctx context.Context, repoID int64) ([]domain.OptimizationPR, error)
	ListAllOptimizationPRs(ctx context.Context) ([]domain.OptimizationPR, error)

	RecordBenchmark(ctx context.Context, bm domain.PRBenchmark) error
	ListBenchmarksForPR(ctx context.Context, prID string) ([]domain.PRBenchmark, error)

	RecordRealizedSavings(ctx context.Context, rs domain.RealizedSavings) error
	ListRealizedSavings(ctx context.Context) ([]domain.RealizedSavings, error)
}
