package store

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/trimci/trimci/internal/apperr"
	"github.com/trimci/trimci/internal/domain"
	"github.com/trimci/trimci/internal/obs"
	"github.com/trimci/trimci/internal/pricing"
)

// PostgresStore is the production PostgreSQL 16 Store backed by jackc/pgx/v5 connection pooling.
type PostgresStore struct {
	pool *pgxpool.Pool
}

// NewPostgresStore connects to PostgreSQL, verifies health, and applies idempotent DDL migrations.
func NewPostgresStore(ctx context.Context, databaseURL string) (ps *PostgresStore, err error) {
	ctx, span := obs.StartSpan(ctx, "store.NewPostgresStore")
	defer span.End(&err)

	pool, cErr := pgxpool.New(ctx, databaseURL)
	if cErr != nil {
		return nil, apperr.Wrap(apperr.CodeInternal, "store.NewPostgresStore", "failed configuring pgxpool", cErr)
	}
	if pErr := pool.Ping(ctx); pErr != nil {
		pool.Close()
		return nil, apperr.Wrap(apperr.CodeInternal, "store.NewPostgresStore", "postgres ping failed", pErr)
	}
	if mErr := migrate(ctx, pool); mErr != nil {
		pool.Close()
		return nil, apperr.Wrap(apperr.CodeInternal, "store.NewPostgresStore", "schema migration failed", mErr)
	}
	return &PostgresStore{pool: pool}, nil
}

// Pool exposes the underlying *pgxpool.Pool for the transactional Postgres job queue.
func (p *PostgresStore) Pool() *pgxpool.Pool { return p.pool }

// Close gracefully drains active Postgres connections.
func (p *PostgresStore) Close() {
	if p != nil && p.pool != nil {
		p.pool.Close()
	}
}

func (p *PostgresStore) Ping(ctx context.Context) error {
	return p.pool.Ping(ctx)
}

func (p *PostgresStore) ClaimWebhookDelivery(ctx context.Context, deliveryID, eventType string) (first bool, err error) {
	ctx, span := obs.StartSpan(ctx, "store.PostgresStore.ClaimWebhookDelivery")
	defer span.End(&err)

	tag, qErr := p.pool.Exec(ctx,
		`INSERT INTO webhook_deliveries (delivery_id, event_type) VALUES ($1, $2) ON CONFLICT (delivery_id) DO NOTHING`,
		deliveryID, eventType,
	)
	if qErr != nil {
		return false, apperr.Wrap(apperr.CodeInternal, "store.ClaimWebhookDelivery", "db insert failed", qErr)
	}
	return tag.RowsAffected() == 1, nil
}

// ReleaseWebhookDelivery permits GitHub to retry a failed enqueue.
func (p *PostgresStore) ReleaseWebhookDelivery(ctx context.Context, id string) error {
	_, err := p.pool.Exec(ctx, `DELETE FROM webhook_deliveries WHERE delivery_id=$1`, id)
	return err
}

func (p *PostgresStore) UpsertOrganization(ctx context.Context, org domain.Organization) (err error) {
	ctx, span := obs.StartSpan(ctx, "store.PostgresStore.UpsertOrganization")
	defer span.End(&err)

	if org.ID == "" {
		org.ID = obs.NewID(obs.PrefixOrg)
	}
	_, qErr := p.pool.Exec(ctx, `
		INSERT INTO organizations (id, github_org_id, login, plan_tier, stripe_customer_id, stripe_sub_id, default_objective, slack_webhook_url)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
		ON CONFLICT (github_org_id) DO UPDATE SET
			login = EXCLUDED.login,
			plan_tier = organizations.plan_tier,
			stripe_customer_id = CASE WHEN EXCLUDED.stripe_customer_id <> '' THEN EXCLUDED.stripe_customer_id ELSE organizations.stripe_customer_id END,
			stripe_sub_id = CASE WHEN EXCLUDED.stripe_sub_id <> '' THEN EXCLUDED.stripe_sub_id ELSE organizations.stripe_sub_id END,
			default_objective = EXCLUDED.default_objective
	`, org.ID, org.GitHubOrgID, org.Login, string(org.Plan), org.StripeCustomerID, org.StripeSubID, string(org.DefaultObjective), org.SlackWebhookURL)
	if qErr != nil {
		return apperr.Wrap(apperr.CodeInternal, "store.UpsertOrganization", "upsert failed", qErr)
	}
	return nil
}

func (p *PostgresStore) GetOrganizationByLogin(ctx context.Context, login string) (org domain.Organization, err error) {
	ctx, span := obs.StartSpan(ctx, "store.PostgresStore.GetOrganizationByLogin")
	defer span.End(&err)

	row := p.pool.QueryRow(ctx, `
		SELECT id, github_org_id, login, plan_tier, stripe_customer_id, stripe_sub_id, default_objective, slack_webhook_url, created_at
		FROM organizations WHERE lower(login) = lower($1) LIMIT 1`, login)
	var plan, obj string
	if qErr := row.Scan(&org.ID, &org.GitHubOrgID, &org.Login, &plan, &org.StripeCustomerID, &org.StripeSubID, &obj, &org.SlackWebhookURL, &org.CreatedAt); qErr != nil {
		if errors.Is(qErr, pgx.ErrNoRows) {
			return domain.Organization{}, apperr.New(apperr.CodeNotFound, "store.GetOrganizationByLogin", "organization not found")
		}
		return domain.Organization{}, apperr.Wrap(apperr.CodeInternal, "store.GetOrganizationByLogin", "query failed", qErr)
	}
	org.Plan = domain.PlanTier(plan)
	org.DefaultObjective = domain.OptimizationObjective(obj)
	return org, nil
}

func (p *PostgresStore) UpdateOrganizationPlan(ctx context.Context, stripeCustomerID, login string, plan domain.PlanTier) (err error) {
	ctx, span := obs.StartSpan(ctx, "store.PostgresStore.UpdateOrganizationPlan")
	defer span.End(&err)

	tag, qErr := p.pool.Exec(ctx, `
		UPDATE organizations SET plan_tier = $1, stripe_customer_id = CASE WHEN $2 <> '' THEN $2 ELSE stripe_customer_id END
		WHERE ($2 <> '' AND stripe_customer_id = $2) OR ($3 <> '' AND lower(login) = lower($3))
	`, string(plan), stripeCustomerID, login)
	if qErr != nil {
		return apperr.Wrap(apperr.CodeInternal, "store.UpdateOrganizationPlan", "update failed", qErr)
	}
	if tag.RowsAffected() == 0 {
		return apperr.New(apperr.CodeNotFound, "store.UpdateOrganizationPlan", "organization not found")
	}
	return nil
}

func (p *PostgresStore) UpsertInstallation(ctx context.Context, inst domain.Installation) (err error) {
	ctx, span := obs.StartSpan(ctx, "store.PostgresStore.UpsertInstallation")
	defer span.End(&err)

	_, qErr := p.pool.Exec(ctx, `
		INSERT INTO installations (id, org_id, permission_mode, has_workflow_write, suspended_at, rate_limit_rem, rate_limit_reset_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
		ON CONFLICT (id) DO UPDATE SET
			permission_mode = EXCLUDED.permission_mode,
			has_workflow_write = EXCLUDED.has_workflow_write,
			suspended_at = EXCLUDED.suspended_at,
			rate_limit_rem = EXCLUDED.rate_limit_rem,
			rate_limit_reset_at = EXCLUDED.rate_limit_reset_at
	`, inst.ID, inst.OrgID, string(inst.Mode), inst.HasWorkflowWrite, inst.SuspendedAt, inst.RateLimitRem, inst.RateLimitResetAt)
	if qErr != nil {
		return apperr.Wrap(apperr.CodeInternal, "store.UpsertInstallation", "upsert failed", qErr)
	}
	return nil
}

func (p *PostgresStore) SetInstallationSuspended(ctx context.Context, installationID int64, suspendedAt *time.Time) (err error) {
	ctx, span := obs.StartSpan(ctx, "store.PostgresStore.SetInstallationSuspended")
	defer span.End(&err)

	tag, qErr := p.pool.Exec(ctx, `UPDATE installations SET suspended_at = $1 WHERE id = $2`, suspendedAt, installationID)
	if qErr != nil {
		return apperr.Wrap(apperr.CodeInternal, "store.SetInstallationSuspended", "update failed", qErr)
	}
	if tag.RowsAffected() == 0 {
		return apperr.New(apperr.CodeNotFound, "store.SetInstallationSuspended", "installation not found")
	}
	return nil
}

func (p *PostgresStore) SetRepositoriesEnabledForInstallation(ctx context.Context, installationID int64, enabled bool) (err error) {
	ctx, span := obs.StartSpan(ctx, "store.PostgresStore.SetRepositoriesEnabledForInstallation")
	defer span.End(&err)

	_, qErr := p.pool.Exec(ctx, `UPDATE repositories SET is_enabled = $1 WHERE installation_id = $2`, enabled, installationID)
	if qErr != nil {
		return apperr.Wrap(apperr.CodeInternal, "store.SetRepositoriesEnabledForInstallation", "update failed", qErr)
	}
	return nil
}

func (p *PostgresStore) UpdateOrganizationSlackWebhook(ctx context.Context, login, webhookURL string) (err error) {
	ctx, span := obs.StartSpan(ctx, "store.PostgresStore.UpdateOrganizationSlackWebhook")
	defer span.End(&err)

	tag, qErr := p.pool.Exec(ctx, `UPDATE organizations SET slack_webhook_url = $1 WHERE lower(login) = lower($2)`, webhookURL, login)
	if qErr != nil {
		return apperr.Wrap(apperr.CodeInternal, "store.UpdateOrganizationSlackWebhook", "update failed", qErr)
	}
	if tag.RowsAffected() == 0 {
		return apperr.New(apperr.CodeNotFound, "store.UpdateOrganizationSlackWebhook", "organization not found")
	}
	return nil
}

func (p *PostgresStore) GetInstallation(ctx context.Context, installationID int64) (inst domain.Installation, err error) {
	ctx, span := obs.StartSpan(ctx, "store.PostgresStore.GetInstallation")
	defer span.End(&err)

	var mode string
	qErr := p.pool.QueryRow(ctx, `
		SELECT id, org_id, permission_mode, has_workflow_write, suspended_at, rate_limit_rem, rate_limit_reset_at, created_at
		FROM installations WHERE id = $1`, installationID,
	).Scan(&inst.ID, &inst.OrgID, &mode, &inst.HasWorkflowWrite, &inst.SuspendedAt, &inst.RateLimitRem, &inst.RateLimitResetAt, &inst.CreatedAt)
	if qErr != nil {
		if errors.Is(qErr, pgx.ErrNoRows) {
			return domain.Installation{}, apperr.New(apperr.CodeNotFound, "store.GetInstallation", "installation not found")
		}
		return domain.Installation{}, apperr.Wrap(apperr.CodeInternal, "store.GetInstallation", "query failed", qErr)
	}
	inst.Mode = domain.PermissionMode(mode)
	return inst, nil
}

func (p *PostgresStore) UpsertRepository(ctx context.Context, repo domain.Repository) (err error) {
	ctx, span := obs.StartSpan(ctx, "store.PostgresStore.UpsertRepository")
	defer span.End(&err)

	if repo.Config.Version == 0 {
		repo.Config = domain.DefaultRepoConfig()
	}
	lfJSON, _ := json.Marshal(repo.RootLockfiles)
	govJSON, _ := json.Marshal(repo.Governance)
	cfgJSON, _ := json.Marshal(repo.Config)

	_, qErr := p.pool.Exec(ctx, `
		INSERT INTO repositories (
			id, installation_id, full_name, default_branch, is_private, is_enabled,
			root_lockfiles_json, has_yarn_zero_install, control_center_issue_num, backfill_status, governance_json, config_json
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12)
		ON CONFLICT (id) DO UPDATE SET
			installation_id = EXCLUDED.installation_id,
			full_name = EXCLUDED.full_name,
			default_branch = EXCLUDED.default_branch,
			is_private = EXCLUDED.is_private,
			is_enabled = EXCLUDED.is_enabled,
			root_lockfiles_json = EXCLUDED.root_lockfiles_json,
			has_yarn_zero_install = EXCLUDED.has_yarn_zero_install,
			control_center_issue_num = CASE WHEN EXCLUDED.control_center_issue_num > 0 THEN EXCLUDED.control_center_issue_num ELSE repositories.control_center_issue_num END,
			backfill_status = EXCLUDED.backfill_status,
			governance_json = EXCLUDED.governance_json,
			config_json = EXCLUDED.config_json
	`, repo.ID, repo.InstallationID, repo.FullName, repo.DefaultBranch, repo.IsPrivate, repo.IsEnabled,
		lfJSON, repo.HasYarnZeroInstall, repo.ControlCenterIssueNum, repo.BackfillStatus, govJSON, cfgJSON)
	if qErr != nil {
		return apperr.Wrap(apperr.CodeInternal, "store.UpsertRepository", "upsert failed", qErr)
	}
	return nil
}

func (p *PostgresStore) GetRepository(ctx context.Context, repoID int64) (repo domain.Repository, err error) {
	ctx, span := obs.StartSpan(ctx, "store.PostgresStore.GetRepository")
	defer span.End(&err)

	var lfJSON, govJSON, cfgJSON []byte
	qErr := p.pool.QueryRow(ctx, `
		SELECT id, installation_id, full_name, default_branch, is_private, is_enabled,
			root_lockfiles_json, has_yarn_zero_install, control_center_issue_num, backfill_status, governance_json, config_json, created_at
		FROM repositories WHERE id = $1`, repoID,
	).Scan(&repo.ID, &repo.InstallationID, &repo.FullName, &repo.DefaultBranch, &repo.IsPrivate, &repo.IsEnabled,
		&lfJSON, &repo.HasYarnZeroInstall, &repo.ControlCenterIssueNum, &repo.BackfillStatus, &govJSON, &cfgJSON, &repo.CreatedAt)
	if qErr != nil {
		if errors.Is(qErr, pgx.ErrNoRows) {
			return domain.Repository{}, apperr.New(apperr.CodeNotFound, "store.GetRepository", "repository not found")
		}
		return domain.Repository{}, apperr.Wrap(apperr.CodeInternal, "store.GetRepository", "query failed", qErr)
	}
	_ = json.Unmarshal(lfJSON, &repo.RootLockfiles)
	_ = json.Unmarshal(govJSON, &repo.Governance)
	_ = json.Unmarshal(cfgJSON, &repo.Config)
	return repo, nil
}

func (p *PostgresStore) ListRepositories(ctx context.Context) (out []domain.Repository, err error) {
	ctx, span := obs.StartSpan(ctx, "store.PostgresStore.ListRepositories")
	defer span.End(&err)

	rows, qErr := p.pool.Query(ctx, `
		SELECT id, installation_id, full_name, default_branch, is_private, is_enabled,
			root_lockfiles_json, has_yarn_zero_install, control_center_issue_num, backfill_status, governance_json, config_json, created_at
		FROM repositories ORDER BY full_name ASC`)
	if qErr != nil {
		return nil, apperr.Wrap(apperr.CodeInternal, "store.ListRepositories", "query failed", qErr)
	}
	defer rows.Close()
	for rows.Next() {
		var r domain.Repository
		var lfJSON, govJSON, cfgJSON []byte
		if sErr := rows.Scan(&r.ID, &r.InstallationID, &r.FullName, &r.DefaultBranch, &r.IsPrivate, &r.IsEnabled,
			&lfJSON, &r.HasYarnZeroInstall, &r.ControlCenterIssueNum, &r.BackfillStatus, &govJSON, &cfgJSON, &r.CreatedAt); sErr != nil {
			return nil, apperr.Wrap(apperr.CodeInternal, "store.ListRepositories", "scan failed", sErr)
		}
		_ = json.Unmarshal(lfJSON, &r.RootLockfiles)
		_ = json.Unmarshal(govJSON, &r.Governance)
		_ = json.Unmarshal(cfgJSON, &r.Config)
		out = append(out, r)
	}
	return out, nil
}

func (p *PostgresStore) UpsertWorkflowFile(ctx context.Context, wf domain.WorkflowFile) (err error) {
	ctx, span := obs.StartSpan(ctx, "store.PostgresStore.UpsertWorkflowFile")
	defer span.End(&err)

	return putWorkflow(ctx, p.pool, wf)
}

// Serialize competing full syncs and ensure dashboard readers never see a partial snapshot.
func (p *PostgresStore) ReplaceWorkflowFiles(ctx context.Context, repoID int64, files []domain.WorkflowFile) error {
	return pgx.BeginFunc(ctx, p.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SELECT id FROM repositories WHERE id=$1 FOR UPDATE", repoID); err != nil {
			return err
		}
		paths := make([]string, 0, len(files))
		for _, wf := range files {
			wf.RepoID = repoID
			if err := putWorkflow(ctx, tx, wf); err != nil {
				return err
			}
			paths = append(paths, wf.Path)
		}
		_, err := tx.Exec(ctx, "DELETE FROM workflow_files WHERE repo_id=$1 AND path <> ALL($2::text[])", repoID, paths)
		return err
	})
}

func putWorkflow(ctx context.Context, db interface {
	Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
}, wf domain.WorkflowFile) error {
	if wf.ID == "" {
		wf.ID = obs.NewID("wf")
	}
	_, qErr := db.Exec(ctx, `
		INSERT INTO workflow_files (id, repo_id, path, github_workflow_id, content_sha, raw_yaml, action_locks, last_synced_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,now())
		ON CONFLICT (repo_id, path) DO UPDATE SET
			github_workflow_id = EXCLUDED.github_workflow_id,
			content_sha = EXCLUDED.content_sha,
			raw_yaml = EXCLUDED.raw_yaml,
			action_locks = EXCLUDED.action_locks,
			last_synced_at = now()
	`, wf.ID, wf.RepoID, wf.Path, wf.GitHubWorkflowID, wf.ContentSHA, wf.RawYAML, wf.ActionLocks)
	if qErr != nil {
		return apperr.Wrap(apperr.CodeInternal, "store.UpsertWorkflowFile", "upsert failed", qErr)
	}
	return nil
}

func (p *PostgresStore) ListWorkflowFiles(ctx context.Context, repoID int64) (out []domain.WorkflowFile, err error) {
	ctx, span := obs.StartSpan(ctx, "store.PostgresStore.ListWorkflowFiles")
	defer span.End(&err)

	rows, qErr := p.pool.Query(ctx, `
		SELECT id, repo_id, path, github_workflow_id, content_sha, raw_yaml, action_locks, last_synced_at
		FROM workflow_files WHERE repo_id = $1 ORDER BY path ASC`, repoID)
	if qErr != nil {
		return nil, apperr.Wrap(apperr.CodeInternal, "store.ListWorkflowFiles", "query failed", qErr)
	}
	defer rows.Close()
	for rows.Next() {
		var wf domain.WorkflowFile
		if sErr := rows.Scan(&wf.ID, &wf.RepoID, &wf.Path, &wf.GitHubWorkflowID, &wf.ContentSHA, &wf.RawYAML, &wf.ActionLocks, &wf.LastSyncedAt); sErr != nil {
			return nil, apperr.Wrap(apperr.CodeInternal, "store.ListWorkflowFiles", "scan failed", sErr)
		}
		out = append(out, wf)
	}
	return out, rows.Err()
}

func (p *PostgresStore) RecordWorkflowRuns(ctx context.Context, runs []domain.WorkflowRun) (err error) {
	ctx, span := obs.StartSpan(ctx, "store.PostgresStore.RecordWorkflowRuns")
	defer span.End(&err)

	for _, r := range runs {
		if r.RunAttempt <= 0 {
			r.RunAttempt = 1
		}
		cfJSON, _ := json.Marshal(r.ChangedFiles)
		_, qErr := p.pool.Exec(ctx, `
			INSERT INTO workflow_runs (
				id, repo_id, workflow_id, workflow_path, event, head_branch, head_sha, pr_number,
				is_fork_pr, author_login, changed_files_json, run_attempt, status, conclusion, created_at, started_at, completed_at, jobs_incomplete
			) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18)
			ON CONFLICT (id, run_attempt, created_at) DO UPDATE SET
				status = EXCLUDED.status,
				conclusion = EXCLUDED.conclusion,
				completed_at = EXCLUDED.completed_at,
				changed_files_json = EXCLUDED.changed_files_json,
				jobs_incomplete = EXCLUDED.jobs_incomplete
		`, r.ID, r.RepoID, r.WorkflowID, r.WorkflowPath, r.Event, r.HeadBranch, r.HeadSHA, r.PRNumber,
			r.IsForkPR, r.AuthorLogin, cfJSON, r.RunAttempt, r.Status, r.Conclusion, r.CreatedAt, r.StartedAt, r.CompletedAt, r.JobsIncomplete)
		if qErr != nil {
			return apperr.Wrap(apperr.CodeInternal, "store.RecordWorkflowRuns", "insert failed", qErr)
		}
	}
	return nil
}

func (p *PostgresStore) ListWorkflowRuns(ctx context.Context, repoID int64, since time.Time) (out []domain.WorkflowRun, err error) {
	ctx, span := obs.StartSpan(ctx, "store.PostgresStore.ListWorkflowRuns")
	defer span.End(&err)

	rows, qErr := p.pool.Query(ctx, `
		SELECT id, repo_id, workflow_id, workflow_path, event, head_branch, head_sha, pr_number,
			is_fork_pr, author_login, changed_files_json, run_attempt, status, conclusion, created_at, started_at, completed_at
		FROM workflow_runs WHERE repo_id = $1 AND created_at >= $2 ORDER BY created_at DESC`, repoID, since)
	if qErr != nil {
		return nil, apperr.Wrap(apperr.CodeInternal, "store.ListWorkflowRuns", "query failed", qErr)
	}
	defer rows.Close()
	for rows.Next() {
		var r domain.WorkflowRun
		var cfJSON []byte
		if sErr := rows.Scan(&r.ID, &r.RepoID, &r.WorkflowID, &r.WorkflowPath, &r.Event, &r.HeadBranch, &r.HeadSHA, &r.PRNumber,
			&r.IsForkPR, &r.AuthorLogin, &cfJSON, &r.RunAttempt, &r.Status, &r.Conclusion, &r.CreatedAt, &r.StartedAt, &r.CompletedAt); sErr != nil {
			return nil, apperr.Wrap(apperr.CodeInternal, "store.ListWorkflowRuns", "scan failed", sErr)
		}
		_ = json.Unmarshal(cfJSON, &r.ChangedFiles)
		out = append(out, r)
	}
	return out, nil
}

func (p *PostgresStore) RecordWorkflowJobs(ctx context.Context, jobs []domain.WorkflowJob) (err error) {
	ctx, span := obs.StartSpan(ctx, "store.PostgresStore.RecordWorkflowJobs")
	defer span.End(&err)

	for _, j := range jobs {
		labelsJSON, _ := json.Marshal(j.RunnerLabels)
		stepsJSON, _ := json.Marshal(j.Steps)
		var signalsJSON []byte
		if len(j.Signals) > 0 {
			signalsJSON, _ = json.Marshal(j.Signals)
		}
		var probeJSON []byte
		if j.Probe != nil {
			probeJSON, _ = json.Marshal(j.Probe)
		}
		_, qErr := p.pool.Exec(ctx, `
			INSERT INTO workflow_jobs (
				id, run_id, run_attempt, repo_id, workflow_id, name, runner_labels_json, runner_name,
				os_family, arch, vcpu_estimate, is_fork_pr, status, conclusion, queue_seconds, duration_seconds,
				billed_minutes, rate_per_min_usd, estimated_cost_usd, steps_json, probe_json, started_at, completed_at, signals_json
			) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20,$21,$22,$23,$24)
			ON CONFLICT (id, started_at) DO UPDATE SET
				status = EXCLUDED.status,
				conclusion = EXCLUDED.conclusion,
				duration_seconds = EXCLUDED.duration_seconds,
				billed_minutes = EXCLUDED.billed_minutes,
				estimated_cost_usd = EXCLUDED.estimated_cost_usd,
				steps_json = CASE WHEN jsonb_typeof(EXCLUDED.steps_json) = 'array' AND EXCLUDED.steps_json <> '[]'::jsonb
                    THEN EXCLUDED.steps_json ELSE workflow_jobs.steps_json END,
                probe_json = COALESCE(EXCLUDED.probe_json, workflow_jobs.probe_json),
                signals_json = COALESCE(EXCLUDED.signals_json, workflow_jobs.signals_json),
				completed_at = EXCLUDED.completed_at
		`, j.ID, j.RunID, max(1, j.RunAttempt), j.RepoID, j.WorkflowID, j.Name, labelsJSON, j.RunnerName,
			string(j.OS), string(j.Arch), j.VCPUEstimate, j.IsForkPR, j.Status, j.Conclusion, j.QueueSeconds, j.DurationSeconds,
			j.BilledMinutes, j.RatePerMinUSD, j.EstimatedCostUSD, stepsJSON, probeJSON, j.StartedAt, j.CompletedAt, signalsJSON)
		if qErr != nil {
			return apperr.Wrap(apperr.CodeInternal, "store.RecordWorkflowJobs", "insert failed", qErr)
		}
	}
	return nil
}

func (p *PostgresStore) ListWorkflowJobs(ctx context.Context, repoID int64, since time.Time) (out []domain.WorkflowJob, err error) {
	ctx, span := obs.StartSpan(ctx, "store.PostgresStore.ListWorkflowJobs")
	defer span.End(&err)

	rows, qErr := p.pool.Query(ctx, `
		SELECT id, run_id, run_attempt, repo_id, workflow_id, name, runner_labels_json, runner_name,
			os_family, arch, vcpu_estimate, is_fork_pr, status, conclusion, queue_seconds, duration_seconds,
			billed_minutes, rate_per_min_usd, estimated_cost_usd, steps_json, probe_json, started_at, completed_at, signals_json
		FROM workflow_jobs WHERE repo_id = $1 AND started_at >= $2 ORDER BY started_at DESC`, repoID, since)
	if qErr != nil {
		return nil, apperr.Wrap(apperr.CodeInternal, "store.ListWorkflowJobs", "query failed", qErr)
	}
	defer rows.Close()
	for rows.Next() {
		var j domain.WorkflowJob
		var osFam, arch string
		var labelsJSON, stepsJSON, probeJSON, signalsJSON []byte
		if sErr := rows.Scan(&j.ID, &j.RunID, &j.RunAttempt, &j.RepoID, &j.WorkflowID, &j.Name, &labelsJSON, &j.RunnerName,
			&osFam, &arch, &j.VCPUEstimate, &j.IsForkPR, &j.Status, &j.Conclusion, &j.QueueSeconds, &j.DurationSeconds,
			&j.BilledMinutes, &j.RatePerMinUSD, &j.EstimatedCostUSD, &stepsJSON, &probeJSON, &j.StartedAt, &j.CompletedAt, &signalsJSON); sErr != nil {
			return nil, apperr.Wrap(apperr.CodeInternal, "store.ListWorkflowJobs", "scan failed", sErr)
		}
		j.OS = domain.RunnerOS(osFam)
		j.Arch = domain.RunnerArch(arch)
		_ = json.Unmarshal(labelsJSON, &j.RunnerLabels)
		_ = json.Unmarshal(stepsJSON, &j.Steps)
		_ = json.Unmarshal(signalsJSON, &j.Signals)
		if len(probeJSON) > 0 {
			var pm domain.ProbeMetrics
			if json.Unmarshal(probeJSON, &pm) == nil {
				j.Probe = &pm
			}
		}
		out = append(out, j)
	}
	if rows.Err() != nil {
		return nil, rows.Err()
	}
	rows.Close()
	repo, repoErr := p.GetRepository(ctx, repoID)
	if apperr.IsCode(repoErr, apperr.CodeNotFound) {
		invalidateUnverifiedRates(ctx, out)
	} else if repoErr != nil {
		return nil, repoErr
	} else {
		pricing.ResolveJobRates(ctx, repo, out)
	}
	return out, nil
}

func (p *PostgresStore) RecordCacheEvents(ctx context.Context, events []domain.CacheEvent) (err error) {
	ctx, span := obs.StartSpan(ctx, "store.PostgresStore.RecordCacheEvents")
	defer span.End(&err)

	for _, ev := range events {
		_, qErr := p.pool.Exec(ctx, `
			INSERT INTO cache_events (repo_id, workflow_id, job_id, job_name, step_name, outcome, primary_key_prefix, cache_size_mb, observed_at)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)
		`, ev.RepoID, ev.WorkflowID, ev.JobID, ev.JobName, ev.StepName, string(ev.Outcome), ev.PrimaryKeyPrefix, ev.CacheSizeMB, ev.ObservedAt)
		if qErr != nil {
			return apperr.Wrap(apperr.CodeInternal, "store.RecordCacheEvents", "insert failed", qErr)
		}
	}
	return nil
}

func (p *PostgresStore) ListCacheEvents(ctx context.Context, repoID int64, since time.Time) (out []domain.CacheEvent, err error) {
	ctx, span := obs.StartSpan(ctx, "store.PostgresStore.ListCacheEvents")
	defer span.End(&err)

	rows, qErr := p.pool.Query(ctx, `
		SELECT repo_id, workflow_id, job_id, job_name, step_name, outcome, primary_key_prefix, cache_size_mb, observed_at
		FROM cache_events WHERE repo_id = $1 AND observed_at >= $2 ORDER BY observed_at DESC`, repoID, since)
	if qErr != nil {
		return nil, apperr.Wrap(apperr.CodeInternal, "store.ListCacheEvents", "query failed", qErr)
	}
	defer rows.Close()
	for rows.Next() {
		var ev domain.CacheEvent
		var outcome string
		if sErr := rows.Scan(&ev.RepoID, &ev.WorkflowID, &ev.JobID, &ev.JobName, &ev.StepName, &outcome, &ev.PrimaryKeyPrefix, &ev.CacheSizeMB, &ev.ObservedAt); sErr != nil {
			return nil, apperr.Wrap(apperr.CodeInternal, "store.ListCacheEvents", "scan failed", sErr)
		}
		ev.Outcome = domain.CacheOutcome(outcome)
		out = append(out, ev)
	}
	return out, nil
}

func (p *PostgresStore) SaveCacheSnapshot(ctx context.Context, snap domain.CacheSnapshot) (err error) {
	ctx, span := obs.StartSpan(ctx, "store.PostgresStore.SaveCacheSnapshot")
	defer span.End(&err)

	entriesJSON, _ := json.Marshal(snap.Entries)
	_, qErr := p.pool.Exec(ctx, `
		INSERT INTO cache_snapshots (repo_id, active_count, active_size_bytes, entries_json, captured_at)
		VALUES ($1,$2,$3,$4,now())`, snap.RepoID, snap.ActiveCount, snap.ActiveSizeBytes, entriesJSON)
	if qErr != nil {
		return apperr.Wrap(apperr.CodeInternal, "store.SaveCacheSnapshot", "insert failed", qErr)
	}
	return nil
}

func (p *PostgresStore) LatestCacheSnapshot(ctx context.Context, repoID int64) (snap domain.CacheSnapshot, found bool, err error) {
	ctx, span := obs.StartSpan(ctx, "store.PostgresStore.LatestCacheSnapshot")
	defer span.End(&err)

	var entriesJSON []byte
	qErr := p.pool.QueryRow(ctx, `
		SELECT repo_id, active_count, active_size_bytes, entries_json, captured_at
		FROM cache_snapshots WHERE repo_id = $1 ORDER BY captured_at DESC LIMIT 1`, repoID,
	).Scan(&snap.RepoID, &snap.ActiveCount, &snap.ActiveSizeBytes, &entriesJSON, &snap.CapturedAt)
	if qErr != nil {
		if errors.Is(qErr, pgx.ErrNoRows) {
			return domain.CacheSnapshot{}, false, nil
		}
		return domain.CacheSnapshot{}, false, apperr.Wrap(apperr.CodeInternal, "store.LatestCacheSnapshot", "query failed", qErr)
	}
	_ = json.Unmarshal(entriesJSON, &snap.Entries)
	return snap, true, nil
}

func (p *PostgresStore) UpsertFinding(ctx context.Context, f domain.Finding) (saved domain.Finding, err error) {
	ctx, span := obs.StartSpan(ctx, "store.PostgresStore.UpsertFinding")
	defer span.End(&err)

	if f.ID == "" {
		f.ID = obs.NewID(obs.PrefixFinding)
	}
	if f.Fingerprint == "" {
		f.Fingerprint = domain.ComputeFingerprint(f.RepoID, f.WorkflowPath, f.RuleID, f.JobID)
	}
	if f.Status == "" {
		f.Status = domain.FindingOpen
	}
	evJSON, _ := json.Marshal(f.Evidence)
	psJSON, _ := json.Marshal(f.Patch)

	var statusStr, confStr, ruleStr string
	qErr := p.pool.QueryRow(ctx, `
		INSERT INTO findings (
			id, repo_id, workflow_path, job_id, rule_id, fingerprint, status, confidence,
			est_monthly_savings_usd, est_monthly_mins_saved, est_pr_latency_saved_s,
			title, rationale, evidence_json, patch_spec_json, unified_diff_preview, snoozed_until
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17)
		ON CONFLICT (repo_id, fingerprint) DO UPDATE SET
			est_monthly_savings_usd = EXCLUDED.est_monthly_savings_usd,
			est_monthly_mins_saved = EXCLUDED.est_monthly_mins_saved,
			est_pr_latency_saved_s = EXCLUDED.est_pr_latency_saved_s,
			title = EXCLUDED.title,
			rationale = EXCLUDED.rationale,
			evidence_json = EXCLUDED.evidence_json,
			patch_spec_json = EXCLUDED.patch_spec_json,
			unified_diff_preview = EXCLUDED.unified_diff_preview,
			updated_at = now()
		RETURNING id, status, confidence, rule_id, snoozed_until, created_at, updated_at
	`, f.ID, f.RepoID, f.WorkflowPath, f.JobID, string(f.RuleID), f.Fingerprint, string(f.Status), string(f.Confidence),
		f.EstMonthlySavingsUSD, f.EstMonthlyMinsSaved, f.EstPRLatencySavedSec,
		f.Title, f.Rationale, evJSON, psJSON, f.UnifiedDiffPreview, f.SnoozedUntil,
	).Scan(&f.ID, &statusStr, &confStr, &ruleStr, &f.SnoozedUntil, &f.CreatedAt, &f.UpdatedAt)
	if qErr != nil {
		return domain.Finding{}, apperr.Wrap(apperr.CodeInternal, "store.UpsertFinding", "upsert failed", qErr)
	}
	f.Status = domain.FindingStatus(statusStr)
	f.Confidence = domain.ConfidenceLevel(confStr)
	f.RuleID = domain.RuleID(ruleStr)
	return f, nil
}

// ReconcileCancellationFindings removes obsolete open observations while retaining
// decisions, whose old previews are no longer safe to present.
func (p *PostgresStore) ReconcileCancellationFindings(ctx context.Context, repoID int64, currentIDs []string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if currentIDs == nil {
		currentIDs = []string{}
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	_, err = tx.Exec(ctx, `DELETE FROM findings WHERE repo_id=$1 AND rule_id=$2 AND status=$3 AND NOT (id = ANY($4::text[])) AND NOT EXISTS (SELECT 1 FROM optimization_prs WHERE finding_id=findings.id)`, repoID, string(domain.RuleConcurrencyCancel), string(domain.FindingOpen), currentIDs)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `UPDATE findings SET unified_diff_preview='', evidence_json='{}', patch_spec_json='{}', est_monthly_savings_usd=0, est_monthly_mins_saved=0, est_pr_latency_saved_s=0, status=CASE WHEN status=$3 THEN $5 ELSE status END, updated_at=now() WHERE repo_id=$1 AND rule_id=$2 AND NOT (id = ANY($4::text[]))`, repoID, string(domain.RuleConcurrencyCancel), string(domain.FindingOpen), currentIDs, string(domain.FindingPRCreated))
	if err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (p *PostgresStore) GetFinding(ctx context.Context, findingID string) (f domain.Finding, err error) {
	ctx, span := obs.StartSpan(ctx, "store.PostgresStore.GetFinding")
	defer span.End(&err)

	rows, qErr := p.pool.Query(ctx, `
		SELECT id, repo_id, workflow_path, job_id, rule_id, fingerprint, status, confidence,
			est_monthly_savings_usd, est_monthly_mins_saved, est_pr_latency_saved_s,
			title, rationale, evidence_json, patch_spec_json, unified_diff_preview, snoozed_until, created_at, updated_at
		FROM findings WHERE id = $1`, findingID)
	if qErr != nil {
		return domain.Finding{}, apperr.Wrap(apperr.CodeInternal, "store.GetFinding", "query failed", qErr)
	}
	defer rows.Close()
	list, sErr := scanFindings(rows)
	if sErr != nil {
		return domain.Finding{}, sErr
	}
	if len(list) == 0 {
		return domain.Finding{}, apperr.New(apperr.CodeNotFound, "store.GetFinding", "finding not found")
	}
	return list[0], nil
}

func (p *PostgresStore) ListFindings(ctx context.Context, repoID int64) ([]domain.Finding, error) {
	ctx, span := obs.StartSpan(ctx, "store.PostgresStore.ListFindings")
	var err error
	defer span.End(&err)

	rows, qErr := p.pool.Query(ctx, `
		SELECT id, repo_id, workflow_path, job_id, rule_id, fingerprint, status, confidence,
			est_monthly_savings_usd, est_monthly_mins_saved, est_pr_latency_saved_s,
			title, rationale, evidence_json, patch_spec_json, unified_diff_preview, snoozed_until, created_at, updated_at
		FROM findings WHERE repo_id = $1 ORDER BY est_monthly_savings_usd DESC`, repoID)
	if qErr != nil {
		err = apperr.Wrap(apperr.CodeInternal, "store.ListFindings", "query failed", qErr)
		return nil, err
	}
	defer rows.Close()
	out, sErr := scanFindings(rows)
	err = sErr
	return out, err
}

func (p *PostgresStore) ListAllFindings(ctx context.Context) ([]domain.Finding, error) {
	ctx, span := obs.StartSpan(ctx, "store.PostgresStore.ListAllFindings")
	var err error
	defer span.End(&err)

	rows, qErr := p.pool.Query(ctx, `
		SELECT id, repo_id, workflow_path, job_id, rule_id, fingerprint, status, confidence,
			est_monthly_savings_usd, est_monthly_mins_saved, est_pr_latency_saved_s,
			title, rationale, evidence_json, patch_spec_json, unified_diff_preview, snoozed_until, created_at, updated_at
		FROM findings ORDER BY est_monthly_savings_usd DESC`)
	if qErr != nil {
		err = apperr.Wrap(apperr.CodeInternal, "store.ListAllFindings", "query failed", qErr)
		return nil, err
	}
	defer rows.Close()
	out, sErr := scanFindings(rows)
	err = sErr
	return out, err
}

func scanFindings(rows pgx.Rows) ([]domain.Finding, error) {
	var out []domain.Finding
	for rows.Next() {
		var f domain.Finding
		var ruleStr, statusStr, confStr string
		var evJSON, psJSON []byte
		if sErr := rows.Scan(&f.ID, &f.RepoID, &f.WorkflowPath, &f.JobID, &ruleStr, &f.Fingerprint, &statusStr, &confStr,
			&f.EstMonthlySavingsUSD, &f.EstMonthlyMinsSaved, &f.EstPRLatencySavedSec,
			&f.Title, &f.Rationale, &evJSON, &psJSON, &f.UnifiedDiffPreview, &f.SnoozedUntil, &f.CreatedAt, &f.UpdatedAt); sErr != nil {
			return nil, apperr.Wrap(apperr.CodeInternal, "store.scanFindings", "scan failed", sErr)
		}
		f.RuleID = domain.RuleID(ruleStr)
		f.Status = domain.FindingStatus(statusStr)
		f.Confidence = domain.ConfidenceLevel(confStr)
		_ = json.Unmarshal(evJSON, &f.Evidence)
		_ = json.Unmarshal(psJSON, &f.Patch)
		out = append(out, f)
	}
	return out, nil
}

func (p *PostgresStore) UpdateFindingStatus(ctx context.Context, findingID string, status domain.FindingStatus, snoozeUntil *time.Time) (err error) {
	ctx, span := obs.StartSpan(ctx, "store.PostgresStore.UpdateFindingStatus")
	defer span.End(&err)

	tag, qErr := p.pool.Exec(ctx,
		`UPDATE findings SET status = $1, snoozed_until = $2, updated_at = now() WHERE id = $3`,
		string(status), snoozeUntil, findingID)
	if qErr != nil {
		return apperr.Wrap(apperr.CodeInternal, "store.UpdateFindingStatus", "update failed", qErr)
	}
	if tag.RowsAffected() == 0 {
		return apperr.New(apperr.CodeNotFound, "store.UpdateFindingStatus", "finding not found")
	}
	return nil
}

func (p *PostgresStore) UpsertOptimizationPR(ctx context.Context, pr domain.OptimizationPR) (err error) {
	ctx, span := obs.StartSpan(ctx, "store.PostgresStore.UpsertOptimizationPR")
	defer span.End(&err)

	if pr.ID == "" {
		pr.ID = obs.NewID(obs.PrefixPR)
	}
	_, qErr := p.pool.Exec(ctx, `
		INSERT INTO optimization_prs (
			id, finding_id, repo_id, workflow_path, rule_id, github_pr_number, branch_name, head_sha,
			state, benchmark_status, verified_delta_pct, verified_monthly_usd, failure_reason, merged_at
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14)
		ON CONFLICT (repo_id, github_pr_number) DO UPDATE SET
			head_sha = EXCLUDED.head_sha,
			state = EXCLUDED.state,
			benchmark_status = EXCLUDED.benchmark_status,
			verified_delta_pct = EXCLUDED.verified_delta_pct,
			verified_monthly_usd = EXCLUDED.verified_monthly_usd,
			failure_reason = EXCLUDED.failure_reason,
			merged_at = EXCLUDED.merged_at,
			updated_at = now()
	`, pr.ID, pr.FindingID, pr.RepoID, pr.WorkflowPath, string(pr.RuleID), pr.GitHubPRNumber, pr.BranchName, pr.HeadSHA,
		string(pr.State), string(pr.BenchmarkStatus), pr.VerifiedDeltaPct, pr.VerifiedMonthlyUSD, pr.FailureReason, pr.MergedAt)
	if qErr != nil {
		return apperr.Wrap(apperr.CodeInternal, "store.UpsertOptimizationPR", "upsert failed", qErr)
	}
	return nil
}

func (p *PostgresStore) GetOptimizationPRByBranch(ctx context.Context, repoID int64, branchName string) (domain.OptimizationPR, bool, error) {
	rows, qErr := p.pool.Query(ctx, `
		SELECT id, finding_id, repo_id, workflow_path, rule_id, github_pr_number, branch_name, head_sha,
			state, benchmark_status, verified_delta_pct, verified_monthly_usd, failure_reason, merged_at, created_at, updated_at
		FROM optimization_prs WHERE repo_id = $1 AND branch_name = $2 LIMIT 1`, repoID, branchName)
	if qErr != nil {
		return domain.OptimizationPR{}, false, apperr.Wrap(apperr.CodeInternal, "store.GetOptimizationPRByBranch", "query failed", qErr)
	}
	defer rows.Close()
	list, sErr := scanPRs(rows)
	if sErr != nil || len(list) == 0 {
		return domain.OptimizationPR{}, false, sErr
	}
	return list[0], true, nil
}

func (p *PostgresStore) GetOptimizationPRByNumber(ctx context.Context, repoID int64, prNumber int) (domain.OptimizationPR, bool, error) {
	rows, qErr := p.pool.Query(ctx, `
		SELECT id, finding_id, repo_id, workflow_path, rule_id, github_pr_number, branch_name, head_sha,
			state, benchmark_status, verified_delta_pct, verified_monthly_usd, failure_reason, merged_at, created_at, updated_at
		FROM optimization_prs WHERE repo_id = $1 AND github_pr_number = $2 LIMIT 1`, repoID, prNumber)
	if qErr != nil {
		return domain.OptimizationPR{}, false, apperr.Wrap(apperr.CodeInternal, "store.GetOptimizationPRByNumber", "query failed", qErr)
	}
	defer rows.Close()
	list, sErr := scanPRs(rows)
	if sErr != nil || len(list) == 0 {
		return domain.OptimizationPR{}, false, sErr
	}
	return list[0], true, nil
}

func (p *PostgresStore) ListOptimizationPRs(ctx context.Context, repoID int64) ([]domain.OptimizationPR, error) {
	rows, qErr := p.pool.Query(ctx, `
		SELECT id, finding_id, repo_id, workflow_path, rule_id, github_pr_number, branch_name, head_sha,
			state, benchmark_status, verified_delta_pct, verified_monthly_usd, failure_reason, merged_at, created_at, updated_at
		FROM optimization_prs WHERE repo_id = $1 ORDER BY created_at DESC`, repoID)
	if qErr != nil {
		return nil, apperr.Wrap(apperr.CodeInternal, "store.ListOptimizationPRs", "query failed", qErr)
	}
	defer rows.Close()
	return scanPRs(rows)
}

func (p *PostgresStore) ListAllOptimizationPRs(ctx context.Context) ([]domain.OptimizationPR, error) {
	rows, qErr := p.pool.Query(ctx, `
		SELECT id, finding_id, repo_id, workflow_path, rule_id, github_pr_number, branch_name, head_sha,
			state, benchmark_status, verified_delta_pct, verified_monthly_usd, failure_reason, merged_at, created_at, updated_at
		FROM optimization_prs ORDER BY created_at DESC`)
	if qErr != nil {
		return nil, apperr.Wrap(apperr.CodeInternal, "store.ListAllOptimizationPRs", "query failed", qErr)
	}
	defer rows.Close()
	return scanPRs(rows)
}

func scanPRs(rows pgx.Rows) ([]domain.OptimizationPR, error) {
	var out []domain.OptimizationPR
	for rows.Next() {
		var pr domain.OptimizationPR
		var ruleStr, stateStr, benchStr string
		if sErr := rows.Scan(&pr.ID, &pr.FindingID, &pr.RepoID, &pr.WorkflowPath, &ruleStr, &pr.GitHubPRNumber, &pr.BranchName, &pr.HeadSHA,
			&stateStr, &benchStr, &pr.VerifiedDeltaPct, &pr.VerifiedMonthlyUSD, &pr.FailureReason, &pr.MergedAt, &pr.CreatedAt, &pr.UpdatedAt); sErr != nil {
			return nil, apperr.Wrap(apperr.CodeInternal, "store.scanPRs", "scan failed", sErr)
		}
		pr.RuleID = domain.RuleID(ruleStr)
		pr.State = domain.PRState(stateStr)
		pr.BenchmarkStatus = domain.BenchmarkStatus(benchStr)
		out = append(out, pr)
	}
	return out, nil
}

func (p *PostgresStore) RecordBenchmark(ctx context.Context, bm domain.PRBenchmark) error {
	if bm.ID == "" {
		bm.ID = obs.NewID(obs.PrefixBenchmark)
	}
	_, qErr := p.pool.Exec(ctx, `
		INSERT INTO pr_benchmarks (
			id, pr_id, run_id, pass_number, baseline_p50_sec, measured_sec,
			baseline_billed_mins, measured_billed_mins, cache_verified, failed_step_name, conclusion
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11)
	`, bm.ID, bm.PRID, bm.RunID, bm.PassNumber, bm.BaselineP50Sec, bm.MeasuredSec,
		bm.BaselineBilledMins, bm.MeasuredBilledMins, bm.CacheVerified, bm.FailedStepName, bm.Conclusion)
	if qErr != nil {
		return apperr.Wrap(apperr.CodeInternal, "store.RecordBenchmark", "insert failed", qErr)
	}
	return nil
}

func (p *PostgresStore) ListBenchmarksForPR(ctx context.Context, prID string) ([]domain.PRBenchmark, error) {
	rows, qErr := p.pool.Query(ctx, `
		SELECT id, pr_id, run_id, pass_number, baseline_p50_sec, measured_sec,
			baseline_billed_mins, measured_billed_mins, cache_verified, failed_step_name, conclusion, captured_at
		FROM pr_benchmarks WHERE pr_id = $1 ORDER BY pass_number ASC`, prID)
	if qErr != nil {
		return nil, apperr.Wrap(apperr.CodeInternal, "store.ListBenchmarksForPR", "query failed", qErr)
	}
	defer rows.Close()
	var out []domain.PRBenchmark
	for rows.Next() {
		var bm domain.PRBenchmark
		if sErr := rows.Scan(&bm.ID, &bm.PRID, &bm.RunID, &bm.PassNumber, &bm.BaselineP50Sec, &bm.MeasuredSec,
			&bm.BaselineBilledMins, &bm.MeasuredBilledMins, &bm.CacheVerified, &bm.FailedStepName, &bm.Conclusion, &bm.CapturedAt); sErr != nil {
			return nil, apperr.Wrap(apperr.CodeInternal, "store.ListBenchmarksForPR", "scan failed", sErr)
		}
		out = append(out, bm)
	}
	return out, nil
}

func (p *PostgresStore) RecordRealizedSavings(ctx context.Context, rs domain.RealizedSavings) error {
	if rs.ID == "" {
		rs.ID = obs.NewID("sav")
	}
	_, qErr := p.pool.Exec(ctx, `
		INSERT INTO realized_savings (
			id, pr_id, repo_id, baseline_cost_per_run, post_merge_cost_per_run,
			post_merge_runs_count, realized_monthly_usd, window_start, window_end
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9) ON CONFLICT (id) DO NOTHING
	`, rs.ID, rs.PRID, rs.RepoID, rs.BaselineCostPerRun, rs.PostMergeCostPerRun,
		rs.PostMergeRunsCount, rs.RealizedMonthlyUSD, rs.WindowStart, rs.WindowEnd)
	if qErr != nil {
		return apperr.Wrap(apperr.CodeInternal, "store.RecordRealizedSavings", "insert failed", qErr)
	}
	return nil
}

func (p *PostgresStore) ListRealizedSavings(ctx context.Context) ([]domain.RealizedSavings, error) {
	rows, qErr := p.pool.Query(ctx, `
		SELECT id, pr_id, repo_id, baseline_cost_per_run, post_merge_cost_per_run,
			post_merge_runs_count, realized_monthly_usd, window_start, window_end, computed_at
		FROM realized_savings ORDER BY computed_at DESC`)
	if qErr != nil {
		return nil, apperr.Wrap(apperr.CodeInternal, "store.ListRealizedSavings", "query failed", qErr)
	}
	defer rows.Close()
	var out []domain.RealizedSavings
	for rows.Next() {
		var rs domain.RealizedSavings
		if sErr := rows.Scan(&rs.ID, &rs.PRID, &rs.RepoID, &rs.BaselineCostPerRun, &rs.PostMergeCostPerRun,
			&rs.PostMergeRunsCount, &rs.RealizedMonthlyUSD, &rs.WindowStart, &rs.WindowEnd, &rs.ComputedAt); sErr != nil {
			return nil, apperr.Wrap(apperr.CodeInternal, "store.ListRealizedSavings", "scan failed", sErr)
		}
		out = append(out, rs)
	}
	return out, nil
}
