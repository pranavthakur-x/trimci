-- 001_init.sql: Production PostgreSQL 16 Schema for TrimCI (Partitioned Telemetry + Transactional Queue)

CREATE TABLE IF NOT EXISTS organizations (
    id                 TEXT PRIMARY KEY,
    github_org_id      BIGINT UNIQUE NOT NULL,
    login              TEXT NOT NULL,
    plan_tier          TEXT NOT NULL DEFAULT 'free',
    stripe_customer_id TEXT NOT NULL DEFAULT '',
    stripe_sub_id      TEXT NOT NULL DEFAULT '',
    default_objective  TEXT NOT NULL DEFAULT 'cost-first',
    slack_webhook_url  TEXT NOT NULL DEFAULT '',
    created_at         TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS installations (
    id                  BIGINT PRIMARY KEY,
    org_id              TEXT NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    permission_mode     TEXT NOT NULL DEFAULT 'draft-pr',
    has_workflow_write  BOOLEAN NOT NULL DEFAULT false,
    suspended_at        TIMESTAMPTZ,
    rate_limit_rem      INT NOT NULL DEFAULT 5000,
    rate_limit_reset_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    created_at          TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS repositories (
    id                       BIGINT PRIMARY KEY,
    installation_id          BIGINT NOT NULL REFERENCES installations(id) ON DELETE CASCADE,
    full_name                TEXT NOT NULL,
    default_branch           TEXT NOT NULL DEFAULT 'main',
    is_private               BOOLEAN NOT NULL DEFAULT true,
    is_enabled               BOOLEAN NOT NULL DEFAULT true,
    root_lockfiles_json      JSONB NOT NULL DEFAULT '[]',
    has_yarn_zero_install    BOOLEAN NOT NULL DEFAULT false,
    control_center_issue_num INT NOT NULL DEFAULT 0,
    backfill_status          TEXT NOT NULL DEFAULT 'pending',
    governance_json          JSONB NOT NULL DEFAULT '{}',
    config_json              JSONB NOT NULL DEFAULT '{}',
    created_at               TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS workflow_files (
    id                 TEXT PRIMARY KEY,
    repo_id            BIGINT NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
    path               TEXT NOT NULL,
    github_workflow_id BIGINT NOT NULL DEFAULT 0,
    content_sha        TEXT NOT NULL,
    raw_yaml           BYTEA NOT NULL,
    last_synced_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (repo_id, path)
);

ALTER TABLE workflow_files ADD COLUMN IF NOT EXISTS action_locks JSONB;

-- Monthly Range-Partitioned Telemetry Tables (with DEFAULT partition so arbitrary backfill dates never fail!)
CREATE TABLE IF NOT EXISTS workflow_runs (
    id                 BIGINT NOT NULL,
    repo_id            BIGINT NOT NULL,
    workflow_id        BIGINT NOT NULL,
    workflow_path      TEXT NOT NULL DEFAULT '',
    event              TEXT NOT NULL,
    head_branch        TEXT NOT NULL DEFAULT '',
    head_sha           TEXT NOT NULL,
    pr_number          INT NOT NULL DEFAULT 0,
    is_fork_pr         BOOLEAN NOT NULL DEFAULT false,
    author_login       TEXT NOT NULL DEFAULT '',
    changed_files_json JSONB NOT NULL DEFAULT '[]',
    run_attempt        INT NOT NULL DEFAULT 1,
    status             TEXT NOT NULL,
    conclusion         TEXT NOT NULL DEFAULT '',
    created_at         TIMESTAMPTZ NOT NULL,
    started_at         TIMESTAMPTZ NOT NULL,
    completed_at       TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (id, run_attempt, created_at)
) PARTITION BY RANGE (created_at);

CREATE TABLE IF NOT EXISTS workflow_runs_default PARTITION OF workflow_runs DEFAULT;
CREATE INDEX IF NOT EXISTS idx_runs_repo_time ON workflow_runs (repo_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_runs_repo_sha  ON workflow_runs (repo_id, workflow_id, head_sha);

CREATE TABLE IF NOT EXISTS workflow_jobs (
    id                 BIGINT NOT NULL,
    run_id             BIGINT NOT NULL,
    run_attempt        INT NOT NULL DEFAULT 1,
    repo_id            BIGINT NOT NULL,
    workflow_id        BIGINT NOT NULL,
    name               TEXT NOT NULL,
    runner_labels_json JSONB NOT NULL DEFAULT '[]',
    runner_name        TEXT NOT NULL DEFAULT '',
    os_family          TEXT NOT NULL,
    arch               TEXT NOT NULL DEFAULT 'x64',
    vcpu_estimate      INT NOT NULL DEFAULT 2,
    is_fork_pr         BOOLEAN NOT NULL DEFAULT false,
    status             TEXT NOT NULL,
    conclusion         TEXT NOT NULL DEFAULT '',
    queue_seconds      INT NOT NULL DEFAULT 0,
    duration_seconds   INT NOT NULL DEFAULT 0,
    billed_minutes     INT NOT NULL DEFAULT 0,
    rate_per_min_usd   NUMERIC(10,6) NOT NULL DEFAULT 0,
    estimated_cost_usd NUMERIC(12,6) NOT NULL DEFAULT 0,
    steps_json         JSONB NOT NULL DEFAULT '[]',
    probe_json         JSONB,
    started_at         TIMESTAMPTZ NOT NULL,
    completed_at       TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (id, started_at)
) PARTITION BY RANGE (started_at);

CREATE TABLE IF NOT EXISTS workflow_jobs_default PARTITION OF workflow_jobs DEFAULT;
CREATE INDEX IF NOT EXISTS idx_jobs_repo_time ON workflow_jobs (repo_id, started_at DESC);
CREATE INDEX IF NOT EXISTS idx_jobs_run_id    ON workflow_jobs (run_id);

CREATE TABLE IF NOT EXISTS cache_events (
    id                 BIGSERIAL PRIMARY KEY,
    repo_id            BIGINT NOT NULL,
    workflow_id        BIGINT NOT NULL,
    job_id             BIGINT NOT NULL,
    job_name           TEXT NOT NULL DEFAULT '',
    step_name          TEXT NOT NULL,
    outcome            TEXT NOT NULL,
    primary_key_prefix TEXT NOT NULL DEFAULT '',
    cache_size_mb      INT NOT NULL DEFAULT 0,
    observed_at        TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_cache_events_repo ON cache_events (repo_id, observed_at DESC);

CREATE TABLE IF NOT EXISTS cache_snapshots (
    id                BIGSERIAL PRIMARY KEY,
    repo_id           BIGINT NOT NULL,
    active_count      INT NOT NULL,
    active_size_bytes BIGINT NOT NULL,
    entries_json      JSONB NOT NULL DEFAULT '[]',
    captured_at       TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS findings (
    id                      TEXT PRIMARY KEY,
    repo_id                 BIGINT NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
    workflow_path           TEXT NOT NULL,
    job_id                  TEXT NOT NULL DEFAULT '',
    rule_id                 TEXT NOT NULL,
    fingerprint             TEXT NOT NULL,
    status                  TEXT NOT NULL DEFAULT 'open',
    confidence              TEXT NOT NULL,
    est_monthly_savings_usd NUMERIC(10,2) NOT NULL,
    est_monthly_mins_saved  INT NOT NULL,
    est_pr_latency_saved_s  INT NOT NULL DEFAULT 0,
    title                   TEXT NOT NULL,
    rationale               TEXT NOT NULL,
    evidence_json           JSONB NOT NULL DEFAULT '{}',
    patch_spec_json         JSONB NOT NULL DEFAULT '{}',
    unified_diff_preview    TEXT NOT NULL DEFAULT '',
    snoozed_until           TIMESTAMPTZ,
    created_at              TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at              TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (repo_id, fingerprint)
);

CREATE TABLE IF NOT EXISTS optimization_prs (
    id                   TEXT PRIMARY KEY,
    finding_id           TEXT NOT NULL REFERENCES findings(id) ON DELETE CASCADE,
    repo_id              BIGINT NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
    workflow_path        TEXT NOT NULL,
    rule_id              TEXT NOT NULL,
    github_pr_number     INT NOT NULL,
    branch_name          TEXT NOT NULL,
    head_sha             TEXT NOT NULL,
    state                TEXT NOT NULL,
    benchmark_status     TEXT NOT NULL DEFAULT 'pending',
    verified_delta_pct   NUMERIC(6,2) NOT NULL DEFAULT 0,
    verified_monthly_usd NUMERIC(10,2) NOT NULL DEFAULT 0,
    failure_reason       TEXT NOT NULL DEFAULT '',
    merged_at            TIMESTAMPTZ,
    created_at           TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at           TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (repo_id, github_pr_number)
);

CREATE TABLE IF NOT EXISTS pr_benchmarks (
    id                   TEXT PRIMARY KEY,
    pr_id                TEXT NOT NULL REFERENCES optimization_prs(id) ON DELETE CASCADE,
    run_id               BIGINT NOT NULL,
    pass_number          INT NOT NULL DEFAULT 1,
    baseline_p50_sec     INT NOT NULL,
    measured_sec         INT NOT NULL,
    baseline_billed_mins INT NOT NULL,
    measured_billed_mins INT NOT NULL,
    cache_verified       BOOLEAN NOT NULL DEFAULT false,
    failed_step_name     TEXT NOT NULL DEFAULT '',
    conclusion           TEXT NOT NULL,
    captured_at          TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS realized_savings (
    id                      TEXT PRIMARY KEY,
    pr_id                   TEXT NOT NULL REFERENCES optimization_prs(id) ON DELETE CASCADE,
    repo_id                 BIGINT NOT NULL,
    baseline_cost_per_run   NUMERIC(10,6) NOT NULL,
    post_merge_cost_per_run NUMERIC(10,6) NOT NULL,
    post_merge_runs_count   INT NOT NULL,
    realized_monthly_usd    NUMERIC(10,2) NOT NULL,
    window_start            TIMESTAMPTZ NOT NULL,
    window_end              TIMESTAMPTZ NOT NULL,
    computed_at             TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- Idempotent GitHub Webhook Delivery Guard (replaces Redis SETNX!)
CREATE TABLE IF NOT EXISTS webhook_deliveries (
    delivery_id TEXT PRIMARY KEY,
    event_type  TEXT NOT NULL,
    received_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- Transactional Postgres Job Queue (`FOR UPDATE SKIP LOCKED` — eliminates Redis!)
CREATE TABLE IF NOT EXISTS job_queue (
    id             TEXT PRIMARY KEY,
    kind           TEXT NOT NULL,
    request_id     TEXT NOT NULL,
    installation_id BIGINT NOT NULL DEFAULT 0,
    payload_json   JSONB NOT NULL,
    state          TEXT NOT NULL DEFAULT 'available', -- available | running | completed | dead
    attempt        INT NOT NULL DEFAULT 0,
    max_attempts   INT NOT NULL DEFAULT 5,
    last_error     TEXT NOT NULL DEFAULT '',
    run_at         TIMESTAMPTZ NOT NULL DEFAULT now(),
    created_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at     TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_job_queue_poll ON job_queue (state, run_at ASC);

-- Sanitized derived log evidence; raw job logs are never stored.
ALTER TABLE workflow_jobs ADD COLUMN IF NOT EXISTS signals_json JSONB;

-- Team workspaces, invitations, repository bindings, and credit transactions.
CREATE TABLE IF NOT EXISTS trimci_teams_state (
    id INTEGER PRIMARY KEY CHECK (id = 1),
    data JSONB NOT NULL
);
INSERT INTO trimci_teams_state (id, data)
VALUES (1, '{"Workspaces":{},"Repos":{}}'::jsonb)
ON CONFLICT DO NOTHING;

CREATE TABLE IF NOT EXISTS trimci_investigations (workspace text NOT NULL, repo_id bigint NOT NULL, data jsonb NOT NULL, PRIMARY KEY(workspace,repo_id));

-- Encrypted persistent OAuth sessions (survives restarts and multi-replica deploys).
CREATE TABLE IF NOT EXISTS trimci_sessions (
    sid              TEXT PRIMARY KEY,
    login            TEXT NOT NULL,
    token_ciphertext BYTEA NOT NULL,
    expires_at       TIMESTAMPTZ NOT NULL,
    created_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at       TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_trimci_sessions_expires_at ON trimci_sessions (expires_at);
