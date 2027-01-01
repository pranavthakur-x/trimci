package store

import (
	"context"
	"maps"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/trimci/trimci/internal/apperr"
	"github.com/trimci/trimci/internal/domain"
	"github.com/trimci/trimci/internal/obs"
	"github.com/trimci/trimci/internal/pricing"
)

// MemoryStore is a concurrency-safe, race-free in-memory implementation of Store
// used for zero-dependency local demos, CLI servers, and high-speed integration test suites.
type MemoryStore struct {
	drafts       map[int64]map[string]bool
	receipts     map[int64]map[string]scheduledReceipt
	mu           sync.RWMutex
	evidenceData pilotData
	deliveries   map[string]time.Time
	orgs         map[string]domain.Organization
	installs     map[int64]domain.Installation
	repos        map[int64]domain.Repository
	workflows    map[string]domain.WorkflowFile // "<repoID>|<path>"
	runs         map[int64][]domain.WorkflowRun // repoID -> runs
	jobs         map[int64][]domain.WorkflowJob // repoID -> jobs
	cacheEvents  map[int64][]domain.CacheEvent
	cacheSnaps   map[int64]domain.CacheSnapshot
	findings     map[string]domain.Finding // findingID -> Finding
	fingerprints map[string]string         // "<repoID>|<fp>" -> findingID
	prs          map[string]domain.OptimizationPR
	benchmarks   map[string][]domain.PRBenchmark
	realized     []domain.RealizedSavings
}

// NewMemoryStore initializes an empty thread-safe MemoryStore.
func NewMemoryStore() *MemoryStore {
	return &MemoryStore{
		deliveries:   make(map[string]time.Time),
		orgs:         make(map[string]domain.Organization),
		installs:     make(map[int64]domain.Installation),
		repos:        make(map[int64]domain.Repository),
		workflows:    make(map[string]domain.WorkflowFile),
		runs:         make(map[int64][]domain.WorkflowRun),
		jobs:         make(map[int64][]domain.WorkflowJob),
		cacheEvents:  make(map[int64][]domain.CacheEvent),
		cacheSnaps:   make(map[int64]domain.CacheSnapshot),
		findings:     make(map[string]domain.Finding),
		fingerprints: make(map[string]string),
		prs:          make(map[string]domain.OptimizationPR),
		benchmarks:   make(map[string][]domain.PRBenchmark),
	}
}

func (m *MemoryStore) Ping(_ context.Context) error { return nil }

// DeleteRepositoryData removes one repository and every record keyed to it,
// including findings, fingerprints, pull requests, benchmarks, savings, workflows,
// runs, jobs, cache events, and cache snapshots.
func (m *MemoryStore) DeleteRepositoryData(repoID int64) {
	m.mu.Lock()
	defer m.mu.Unlock()

	delete(m.repos, repoID)
	delete(m.drafts, repoID)
	delete(m.receipts, repoID)
	m.evidenceData.remove(repoID)
	prefix := int64Key(repoID) + "|"
	for k := range m.workflows {
		if strings.HasPrefix(k, prefix) {
			delete(m.workflows, k)
		}
	}
	delete(m.runs, repoID)
	delete(m.jobs, repoID)
	delete(m.cacheEvents, repoID)
	delete(m.cacheSnaps, repoID)

	for id, f := range m.findings {
		if f.RepoID == repoID {
			delete(m.findings, id)
		}
	}
	for k := range m.fingerprints {
		if strings.HasPrefix(k, prefix) {
			delete(m.fingerprints, k)
		}
	}
	for id, pr := range m.prs {
		if pr.RepoID == repoID {
			delete(m.benchmarks, pr.ID)
			delete(m.prs, id)
		}
	}
	kept := make([]domain.RealizedSavings, 0, len(m.realized))
	for _, rs := range m.realized {
		if rs.RepoID != repoID {
			kept = append(kept, rs)
		}
	}
	m.realized = kept
}

func (m *MemoryStore) ClaimWebhookDelivery(ctx context.Context, deliveryID, _ string) (bool, error) {
	_, span := obs.StartSpan(ctx, "store.MemoryStore.ClaimWebhookDelivery")
	defer span.End(nil)

	if strings.TrimSpace(deliveryID) == "" {
		return false, apperr.New(apperr.CodeInvalidInput, "store.ClaimWebhookDelivery", "empty delivery_id")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, seen := m.deliveries[deliveryID]; seen {
		return false, nil
	}
	m.deliveries[deliveryID] = time.Now().UTC()
	return true, nil
}

// ReleaseWebhookDelivery permits GitHub to retry a failed enqueue.
func (m *MemoryStore) ReleaseWebhookDelivery(ctx context.Context, id string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.deliveries, id)
	return nil
}

func (m *MemoryStore) UpsertOrganization(ctx context.Context, org domain.Organization) error {
	_, span := obs.StartSpan(ctx, "store.MemoryStore.UpsertOrganization")
	defer span.End(nil)

	if org.ID == "" {
		org.ID = obs.NewID(obs.PrefixOrg)
	}
	if org.CreatedAt.IsZero() {
		org.CreatedAt = time.Now().UTC()
	}
	m.mu.Lock()
	m.orgs[org.ID] = org
	m.mu.Unlock()
	return nil
}

func (m *MemoryStore) GetOrganizationByLogin(ctx context.Context, login string) (domain.Organization, error) {
	_, span := obs.StartSpan(ctx, "store.MemoryStore.GetOrganizationByLogin")
	defer span.End(nil)

	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, o := range m.orgs {
		if strings.EqualFold(o.Login, login) {
			return o, nil
		}
	}
	return domain.Organization{}, apperr.New(apperr.CodeNotFound, "store.GetOrganizationByLogin", "organization not found: "+login)
}

func (m *MemoryStore) UpdateOrganizationPlan(ctx context.Context, stripeCustomerID, login string, plan domain.PlanTier) error {
	_, span := obs.StartSpan(ctx, "store.MemoryStore.UpdateOrganizationPlan")
	defer span.End(nil)

	if !plan.IsValid() {
		return apperr.New(apperr.CodeInvalidInput, "store.UpdateOrganizationPlan", "invalid plan tier")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for id, o := range m.orgs {
		if (stripeCustomerID != "" && o.StripeCustomerID == stripeCustomerID) || (login != "" && strings.EqualFold(o.Login, login)) {
			o.Plan = plan
			if stripeCustomerID != "" {
				o.StripeCustomerID = stripeCustomerID
			}
			m.orgs[id] = o
			return nil
		}
	}
	return apperr.New(apperr.CodeNotFound, "store.UpdateOrganizationPlan", "matching organization not found")
}

func (m *MemoryStore) UpsertInstallation(ctx context.Context, inst domain.Installation) error {
	_, span := obs.StartSpan(ctx, "store.MemoryStore.UpsertInstallation")
	defer span.End(nil)

	m.mu.Lock()
	if old, ok := m.installs[inst.ID]; ok && !sameSuspension(old.SuspendedAt, inst.SuspendedAt) {
		m.rotateInstallation(inst.ID)
	}
	m.installs[inst.ID] = inst
	m.mu.Unlock()
	return nil
}

func (m *MemoryStore) SetInstallationSuspended(ctx context.Context, installationID int64, suspendedAt *time.Time) error {
	_, span := obs.StartSpan(ctx, "store.MemoryStore.SetInstallationSuspended")
	defer span.End(nil)

	m.mu.Lock()
	defer m.mu.Unlock()
	inst, ok := m.installs[installationID]
	if !ok {
		return apperr.New(apperr.CodeNotFound, "store.SetInstallationSuspended", "installation not found")
	}
	if !sameSuspension(inst.SuspendedAt, suspendedAt) {
		m.rotateInstallation(inst.ID)
	}
	inst.SuspendedAt = suspendedAt
	m.installs[installationID] = inst
	return nil
}

func (m *MemoryStore) SetRepositoriesEnabledForInstallation(ctx context.Context, installationID int64, enabled bool) error {
	_, span := obs.StartSpan(ctx, "store.MemoryStore.SetRepositoriesEnabledForInstallation")
	defer span.End(nil)

	m.mu.Lock()
	defer m.mu.Unlock()
	for id, repo := range m.repos {
		if repo.InstallationID == installationID {
			if repo.IsEnabled != enabled {
				m.evidenceData.rotate(id)
			}
			repo.IsEnabled = enabled
			m.repos[id] = repo
		}
	}
	return nil
}

func (m *MemoryStore) UpdateOrganizationSlackWebhook(ctx context.Context, login, webhookURL string) error {
	_, span := obs.StartSpan(ctx, "store.MemoryStore.UpdateOrganizationSlackWebhook")
	defer span.End(nil)

	m.mu.Lock()
	defer m.mu.Unlock()
	for id, org := range m.orgs {
		if strings.EqualFold(org.Login, login) {
			org.SlackWebhookURL = webhookURL
			m.orgs[id] = org
			return nil
		}
	}
	return apperr.New(apperr.CodeNotFound, "store.UpdateOrganizationSlackWebhook", "organization not found")
}

func (m *MemoryStore) GetInstallation(ctx context.Context, installationID int64) (domain.Installation, error) {
	_, span := obs.StartSpan(ctx, "store.MemoryStore.GetInstallation")
	defer span.End(nil)

	m.mu.RLock()
	inst, ok := m.installs[installationID]
	m.mu.RUnlock()
	if !ok {
		return domain.Installation{}, apperr.New(apperr.CodeNotFound, "store.GetInstallation", "installation not found")
	}
	return inst, nil
}

func (m *MemoryStore) UpsertRepository(ctx context.Context, repo domain.Repository) error {
	_, span := obs.StartSpan(ctx, "store.MemoryStore.UpsertRepository")
	defer span.End(nil)

	if repo.Config.Version == 0 {
		repo.Config = domain.DefaultRepoConfig()
	}
	if repo.DefaultBranch == "" {
		repo.DefaultBranch = "main"
	}
	m.mu.Lock()
	if old, ok := m.repos[repo.ID]; ok && (old.IsPrivate != repo.IsPrivate || old.InstallationID != repo.InstallationID || old.IsEnabled != repo.IsEnabled || old.FullName != repo.FullName) {
		m.evidenceData.rotate(repo.ID)
	}
	m.repos[repo.ID] = repo
	m.mu.Unlock()
	return nil
}

func (m *MemoryStore) GetRepository(ctx context.Context, repoID int64) (domain.Repository, error) {
	_, span := obs.StartSpan(ctx, "store.MemoryStore.GetRepository")
	defer span.End(nil)

	m.mu.RLock()
	r, ok := m.repos[repoID]
	m.mu.RUnlock()
	if !ok {
		return domain.Repository{}, apperr.New(apperr.CodeNotFound, "store.GetRepository", "repository not found")
	}
	return r, nil
}

func (m *MemoryStore) ListRepositories(ctx context.Context) ([]domain.Repository, error) {
	_, span := obs.StartSpan(ctx, "store.MemoryStore.ListRepositories")
	defer span.End(nil)

	m.mu.RLock()
	out := make([]domain.Repository, 0, len(m.repos))
	for _, r := range m.repos {
		out = append(out, r)
	}
	m.mu.RUnlock()
	sort.Slice(out, func(i, j int) bool { return out[i].FullName < out[j].FullName })
	return out, nil
}

func (m *MemoryStore) UpsertWorkflowFile(ctx context.Context, wf domain.WorkflowFile) error {
	_, span := obs.StartSpan(ctx, "store.MemoryStore.UpsertWorkflowFile")
	defer span.End(nil)

	m.mu.Lock()
	defer m.mu.Unlock()
	m.putWorkflow(wf)
	return nil
}

func (m *MemoryStore) putWorkflow(wf domain.WorkflowFile) {
	if wf.ID == "" {
		wf.ID = obs.NewID("wf")
	}
	wf.ActionLocks = maps.Clone(wf.ActionLocks)
	wf.RawYAML = append([]byte(nil), wf.RawYAML...)
	wf.LastSyncedAt = time.Now().UTC()
	m.workflows[int64Key(wf.RepoID)+"|"+wf.Path] = wf
}

// ReplaceWorkflowFiles publishes a complete snapshot, including removals, in one operation.
func (m *MemoryStore) ReplaceWorkflowFiles(ctx context.Context, repoID int64, files []domain.WorkflowFile) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	for k, wf := range m.workflows {
		if wf.RepoID == repoID {
			delete(m.workflows, k)
		}
	}
	for _, wf := range files {
		wf.RepoID = repoID
		m.putWorkflow(wf)
	}
	return nil
}

func (m *MemoryStore) ListWorkflowFiles(ctx context.Context, repoID int64) ([]domain.WorkflowFile, error) {
	_, span := obs.StartSpan(ctx, "store.MemoryStore.ListWorkflowFiles")
	defer span.End(nil)

	prefix := int64Key(repoID) + "|"
	m.mu.RLock()
	var out []domain.WorkflowFile
	for k, wf := range m.workflows {
		if strings.HasPrefix(k, prefix) {
			cp := wf
			cp.ActionLocks = maps.Clone(wf.ActionLocks)
			cp.RawYAML = append([]byte(nil), wf.RawYAML...)
			out = append(out, cp)
		}
	}
	m.mu.RUnlock()
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out, nil
}

func (m *MemoryStore) RecordWorkflowRuns(ctx context.Context, runs []domain.WorkflowRun) error {
	_, span := obs.StartSpan(ctx, "store.MemoryStore.RecordWorkflowRuns")
	defer span.End(nil)

	m.mu.Lock()
	defer m.mu.Unlock()
	for _, r := range runs {
		if r.RunAttempt <= 0 {
			r.RunAttempt = 1
		}
		existing := m.runs[r.RepoID]
		replaced := false
		for i := range existing {
			if existing[i].ID == r.ID && existing[i].RunAttempt == r.RunAttempt {
				existing[i] = r
				replaced = true
				break
			}
		}
		if !replaced {
			m.runs[r.RepoID] = append(existing, r)
		}
	}
	return nil
}

func (m *MemoryStore) ListWorkflowRuns(ctx context.Context, repoID int64, since time.Time) ([]domain.WorkflowRun, error) {
	_, span := obs.StartSpan(ctx, "store.MemoryStore.ListWorkflowRuns")
	defer span.End(nil)

	m.mu.RLock()
	var out []domain.WorkflowRun
	for _, r := range m.runs[repoID] {
		if since.IsZero() || !r.CreatedAt.Before(since) {
			out = append(out, r)
		}
	}
	m.mu.RUnlock()
	return out, nil
}

func (m *MemoryStore) RecordWorkflowJobs(ctx context.Context, jobs []domain.WorkflowJob) error {
	_, span := obs.StartSpan(ctx, "store.MemoryStore.RecordWorkflowJobs")
	defer span.End(nil)

	m.mu.Lock()
	defer m.mu.Unlock()
	for _, j := range jobs {
		existing := m.jobs[j.RepoID]
		replaced := false
		for i := range existing {
			if existing[i].ID == j.ID && existing[i].RunID == j.RunID && existing[i].RunAttempt == j.RunAttempt {
				if len(j.Steps) == 0 {
					j.Steps = existing[i].Steps
				}
				if len(j.Signals) == 0 {
					j.Signals = existing[i].Signals
				}
				existing[i] = j
				replaced = true
				break
			}
		}
		if !replaced {
			m.jobs[j.RepoID] = append(existing, j)
		}
	}
	return nil
}

func (m *MemoryStore) ListWorkflowJobs(ctx context.Context, repoID int64, since time.Time) ([]domain.WorkflowJob, error) {
	_, span := obs.StartSpan(ctx, "store.MemoryStore.ListWorkflowJobs")
	defer span.End(nil)

	m.mu.RLock()
	var out []domain.WorkflowJob
	for _, j := range m.jobs[repoID] {
		if since.IsZero() || !j.StartedAt.Before(since) {
			out = append(out, j)
		}
	}
	repo, exists := m.repos[repoID]
	m.mu.RUnlock()
	if exists {
		pricing.ResolveJobRates(ctx, repo, out)
	} else {
		invalidateUnverifiedRates(ctx, out)
	}
	return out, nil
}

func (m *MemoryStore) RecordCacheEvents(ctx context.Context, events []domain.CacheEvent) error {
	_, span := obs.StartSpan(ctx, "store.MemoryStore.RecordCacheEvents")
	defer span.End(nil)

	m.mu.Lock()
	for _, ev := range events {
		m.cacheEvents[ev.RepoID] = append(m.cacheEvents[ev.RepoID], ev)
	}
	m.mu.Unlock()
	return nil
}

func (m *MemoryStore) ListCacheEvents(ctx context.Context, repoID int64, since time.Time) ([]domain.CacheEvent, error) {
	_, span := obs.StartSpan(ctx, "store.MemoryStore.ListCacheEvents")
	defer span.End(nil)

	m.mu.RLock()
	var out []domain.CacheEvent
	for _, ev := range m.cacheEvents[repoID] {
		if since.IsZero() || !ev.ObservedAt.Before(since) {
			out = append(out, ev)
		}
	}
	m.mu.RUnlock()
	return out, nil
}

func (m *MemoryStore) SaveCacheSnapshot(ctx context.Context, snap domain.CacheSnapshot) error {
	_, span := obs.StartSpan(ctx, "store.MemoryStore.SaveCacheSnapshot")
	defer span.End(nil)

	m.mu.Lock()
	m.cacheSnaps[snap.RepoID] = snap
	m.mu.Unlock()
	return nil
}

func (m *MemoryStore) LatestCacheSnapshot(ctx context.Context, repoID int64) (domain.CacheSnapshot, bool, error) {
	_, span := obs.StartSpan(ctx, "store.MemoryStore.LatestCacheSnapshot")
	defer span.End(nil)

	m.mu.RLock()
	s, ok := m.cacheSnaps[repoID]
	m.mu.RUnlock()
	return s, ok, nil
}

func (m *MemoryStore) UpsertFinding(ctx context.Context, f domain.Finding) (domain.Finding, error) {
	_, span := obs.StartSpan(ctx, "store.MemoryStore.UpsertFinding")
	defer span.End(nil)

	if f.Fingerprint == "" {
		f.Fingerprint = domain.ComputeFingerprint(f.RepoID, f.WorkflowPath, f.RuleID, f.JobID)
	}
	fpKey := int64Key(f.RepoID) + "|" + f.Fingerprint

	m.mu.Lock()
	defer m.mu.Unlock()

	if existingID, ok := m.fingerprints[fpKey]; ok {
		prev := m.findings[existingID]
		// Preserve user snooze / ignore / PR state across re-audits!
		f.ID = prev.ID
		if prev.Status == domain.FindingIgnored || prev.Status == domain.FindingPRCreated || prev.Status == domain.FindingResolved {
			f.Status = prev.Status
		} else if prev.Status == domain.FindingSnoozed && prev.SnoozedUntil != nil && prev.SnoozedUntil.After(time.Now().UTC()) {
			f.Status = domain.FindingSnoozed
			f.SnoozedUntil = prev.SnoozedUntil
		}
		f.CreatedAt = prev.CreatedAt
		f.UpdatedAt = time.Now().UTC()
		m.findings[f.ID] = f
		return f, nil
	}

	if f.ID == "" {
		f.ID = obs.NewID(obs.PrefixFinding)
	}
	if f.Status == "" {
		f.Status = domain.FindingOpen
	}
	now := time.Now().UTC()
	if f.CreatedAt.IsZero() {
		f.CreatedAt = now
	}
	f.UpdatedAt = now
	m.findings[f.ID] = f
	m.fingerprints[fpKey] = f.ID
	return f, nil
}

// ReconcileCancellationFindings removes obsolete open observations and strips stale
// previews from findings carrying a user decision.
func (m *MemoryStore) ReconcileCancellationFindings(ctx context.Context, repoID int64, currentIDs []string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	current := make(map[string]bool, len(currentIDs))
	for _, id := range currentIDs {
		current[id] = true
	}
	for id, f := range m.findings {
		if f.RepoID != repoID || f.RuleID != domain.RuleConcurrencyCancel || current[id] {
			continue
		}
		if f.Status == domain.FindingOpen {
			for _, pr := range m.prs {
				if pr.FindingID == id {
					f.Status = domain.FindingPRCreated
					break
				}
			}
		}
		if f.Status == domain.FindingOpen {
			delete(m.findings, id)
			delete(m.fingerprints, int64Key(repoID)+"|"+f.Fingerprint)
		} else {
			f.UnifiedDiffPreview = ""
			f.PatchedYAML = nil
			f.Evidence = domain.Evidence{}
			f.Patch = domain.PatchSpec{}
			f.EstMonthlySavingsUSD = 0
			f.EstMonthlyMinsSaved = 0
			f.EstPRLatencySavedSec = 0
			m.findings[id] = f
		}
	}
	return nil
}

func (m *MemoryStore) GetFinding(ctx context.Context, findingID string) (domain.Finding, error) {
	_, span := obs.StartSpan(ctx, "store.MemoryStore.GetFinding")
	defer span.End(nil)

	m.mu.RLock()
	f, ok := m.findings[findingID]
	m.mu.RUnlock()
	if !ok {
		return domain.Finding{}, apperr.New(apperr.CodeNotFound, "store.GetFinding", "finding not found: "+findingID)
	}
	return f, nil
}

func (m *MemoryStore) ListFindings(ctx context.Context, repoID int64) ([]domain.Finding, error) {
	_, span := obs.StartSpan(ctx, "store.MemoryStore.ListFindings")
	defer span.End(nil)

	m.mu.RLock()
	var out []domain.Finding
	for _, f := range m.findings {
		if f.RepoID == repoID {
			out = append(out, f)
		}
	}
	m.mu.RUnlock()
	sortFindings(out)
	return out, nil
}

func (m *MemoryStore) ListAllFindings(ctx context.Context) ([]domain.Finding, error) {
	_, span := obs.StartSpan(ctx, "store.MemoryStore.ListAllFindings")
	defer span.End(nil)

	m.mu.RLock()
	out := make([]domain.Finding, 0, len(m.findings))
	for _, f := range m.findings {
		out = append(out, f)
	}
	m.mu.RUnlock()
	sortFindings(out)
	return out, nil
}

func sortFindings(out []domain.Finding) {
	sort.Slice(out, func(i, j int) bool {
		if out[i].EstMonthlySavingsUSD != out[j].EstMonthlySavingsUSD {
			return out[i].EstMonthlySavingsUSD > out[j].EstMonthlySavingsUSD
		}
		return out[i].ID < out[j].ID
	})
}

func (m *MemoryStore) UpdateFindingStatus(ctx context.Context, findingID string, status domain.FindingStatus, snoozeUntil *time.Time) error {
	_, span := obs.StartSpan(ctx, "store.MemoryStore.UpdateFindingStatus")
	defer span.End(nil)

	if !status.IsValid() {
		return apperr.New(apperr.CodeInvalidInput, "store.UpdateFindingStatus", "invalid FindingStatus")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	f, ok := m.findings[findingID]
	if !ok {
		return apperr.New(apperr.CodeNotFound, "store.UpdateFindingStatus", "finding not found")
	}
	f.Status = status
	f.SnoozedUntil = snoozeUntil
	f.UpdatedAt = time.Now().UTC()
	m.findings[findingID] = f
	return nil
}

func (m *MemoryStore) UpsertOptimizationPR(ctx context.Context, pr domain.OptimizationPR) error {
	_, span := obs.StartSpan(ctx, "store.MemoryStore.UpsertOptimizationPR")
	defer span.End(nil)

	if pr.ID == "" {
		pr.ID = obs.NewID(obs.PrefixPR)
	}
	if pr.CreatedAt.IsZero() {
		pr.CreatedAt = time.Now().UTC()
	}
	pr.UpdatedAt = time.Now().UTC()
	m.mu.Lock()
	m.prs[pr.ID] = pr
	m.mu.Unlock()
	return nil
}

func (m *MemoryStore) GetOptimizationPRByBranch(ctx context.Context, repoID int64, branchName string) (domain.OptimizationPR, bool, error) {
	_, span := obs.StartSpan(ctx, "store.MemoryStore.GetOptimizationPRByBranch")
	defer span.End(nil)

	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, pr := range m.prs {
		if pr.RepoID == repoID && pr.BranchName == branchName {
			return pr, true, nil
		}
	}
	return domain.OptimizationPR{}, false, nil
}

func (m *MemoryStore) GetOptimizationPRByNumber(ctx context.Context, repoID int64, prNumber int) (domain.OptimizationPR, bool, error) {
	_, span := obs.StartSpan(ctx, "store.MemoryStore.GetOptimizationPRByNumber")
	defer span.End(nil)

	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, pr := range m.prs {
		if pr.RepoID == repoID && pr.GitHubPRNumber == prNumber {
			return pr, true, nil
		}
	}
	return domain.OptimizationPR{}, false, nil
}

func (m *MemoryStore) ListOptimizationPRs(ctx context.Context, repoID int64) ([]domain.OptimizationPR, error) {
	_, span := obs.StartSpan(ctx, "store.MemoryStore.ListOptimizationPRs")
	defer span.End(nil)

	m.mu.RLock()
	var out []domain.OptimizationPR
	for _, pr := range m.prs {
		if pr.RepoID == repoID {
			out = append(out, pr)
		}
	}
	m.mu.RUnlock()
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out, nil
}

func (m *MemoryStore) ListAllOptimizationPRs(ctx context.Context) ([]domain.OptimizationPR, error) {
	_, span := obs.StartSpan(ctx, "store.MemoryStore.ListAllOptimizationPRs")
	defer span.End(nil)

	m.mu.RLock()
	out := make([]domain.OptimizationPR, 0, len(m.prs))
	for _, pr := range m.prs {
		out = append(out, pr)
	}
	m.mu.RUnlock()
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out, nil
}

func (m *MemoryStore) RecordBenchmark(ctx context.Context, bm domain.PRBenchmark) error {
	_, span := obs.StartSpan(ctx, "store.MemoryStore.RecordBenchmark")
	defer span.End(nil)

	if bm.ID == "" {
		bm.ID = obs.NewID(obs.PrefixBenchmark)
	}
	if bm.CapturedAt.IsZero() {
		bm.CapturedAt = time.Now().UTC()
	}
	m.mu.Lock()
	m.benchmarks[bm.PRID] = append(m.benchmarks[bm.PRID], bm)
	m.mu.Unlock()
	return nil
}

func (m *MemoryStore) ListBenchmarksForPR(ctx context.Context, prID string) ([]domain.PRBenchmark, error) {
	_, span := obs.StartSpan(ctx, "store.MemoryStore.ListBenchmarksForPR")
	defer span.End(nil)

	m.mu.RLock()
	out := append([]domain.PRBenchmark(nil), m.benchmarks[prID]...)
	m.mu.RUnlock()
	return out, nil
}

func (m *MemoryStore) RecordRealizedSavings(ctx context.Context, rs domain.RealizedSavings) error {
	_, span := obs.StartSpan(ctx, "store.MemoryStore.RecordRealizedSavings")
	defer span.End(nil)

	if rs.ID == "" {
		rs.ID = obs.NewID("sav")
	}
	m.mu.Lock()
	for _, prev := range m.realized {
		if rs.PRID != "" && prev.PRID == rs.PRID {
			m.mu.Unlock()
			return nil
		}
	}
	m.realized = append(m.realized, rs)
	m.mu.Unlock()
	return nil
}

func (m *MemoryStore) ListRealizedSavings(ctx context.Context) ([]domain.RealizedSavings, error) {
	_, span := obs.StartSpan(ctx, "store.MemoryStore.ListRealizedSavings")
	defer span.End(nil)

	m.mu.RLock()
	out := append([]domain.RealizedSavings(nil), m.realized...)
	m.mu.RUnlock()
	return out, nil
}

func int64Key(v int64) string {
	if v == 0 {
		return "0"
	}
	neg := v < 0
	if neg {
		v = -v
	}
	var b [20]byte
	i := len(b)
	for v > 0 {
		i--
		b[i] = byte('0' + v%10)
		v /= 10
	}
	if neg {
		i--
		b[i] = '-'
	}
	return string(b[i:])
}
