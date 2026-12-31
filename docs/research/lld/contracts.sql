-- Isolated design prototype for PostgreSQL 16. Invoke through verify.sql on a disposable DB.
-- Not a migration. No production code loads this file.
CREATE SCHEMA ci_design;

CREATE TABLE ci_design.snapshot (
  workspace text NOT NULL,
  repo_id bigint NOT NULL REFERENCES public.repositories(id) ON DELETE CASCADE,
  snapshot_id text NOT NULL,
  installation_id bigint NOT NULL,
  grant_epoch bigint NOT NULL CHECK (grant_epoch > 0),
  as_of timestamptz NOT NULL,
  window_start timestamptz NOT NULL,
  expires_at timestamptz NOT NULL,
  state text NOT NULL CHECK (state IN ('building','partial','sealed','invalid')),
  algorithm text NOT NULL,
  PRIMARY KEY (workspace, repo_id, snapshot_id),
  CHECK (window_start < as_of AND as_of < expires_at)
);
CREATE INDEX snapshot_recent ON ci_design.snapshot(workspace,repo_id,as_of DESC);

CREATE TABLE ci_design.attempt (
  workspace text NOT NULL, repo_id bigint NOT NULL, snapshot_id text NOT NULL,
  run_id bigint NOT NULL, attempt integer NOT NULL CHECK (attempt > 0),
  workflow_id bigint NOT NULL, event_name text NOT NULL,
  outcome text NOT NULL,
  origin text NOT NULL CHECK (origin IN ('same','external','unknown')),
  boundary timestamptz,
  source_commit text, workflow_blob text,
  collection text NOT NULL CHECK (collection IN ('unknown','partial','complete','conflict')),
  expected_count integer CHECK (expected_count >= 0),
  PRIMARY KEY (workspace, repo_id, snapshot_id, run_id, attempt),
  FOREIGN KEY (workspace,repo_id,snapshot_id)
    REFERENCES ci_design.snapshot ON DELETE CASCADE,
  CHECK (collection <> 'complete' OR expected_count IS NOT NULL)
);

CREATE TABLE ci_design.job_observation (
  workspace text NOT NULL, repo_id bigint NOT NULL, snapshot_id text NOT NULL,
  run_id bigint NOT NULL, attempt integer NOT NULL, job_id bigint NOT NULL,
  job_result text NOT NULL, started_at timestamptz, ended_at timestamptz,
  time_class text NOT NULL CHECK (time_class IN
    ('observed','earlier_interval','ambiguous','unknown_boundary','cancelled_span',
     'invalid','skipped','in_progress','conflict')),
  identity_class text NOT NULL CHECK (identity_class IN ('unresolved','family','exact')),
  role_id text,
  PRIMARY KEY (workspace,repo_id,snapshot_id,run_id,attempt,job_id),
  FOREIGN KEY (workspace,repo_id,snapshot_id,run_id,attempt)
    REFERENCES ci_design.attempt ON DELETE CASCADE,
  CHECK ((identity_class='unresolved')=(role_id IS NULL)),
  CHECK (time_class NOT IN ('observed','cancelled_span','earlier_interval')
      OR (started_at IS NOT NULL AND ended_at IS NOT NULL AND started_at < ended_at)),
  CHECK ((job_result='skipped') = (time_class='skipped') OR time_class='conflict'),
  CHECK (time_class <> 'observed' OR job_result IN ('success','failure','timed_out')),
  CHECK (time_class <> 'cancelled_span' OR job_result='cancelled'),
  CHECK (time_class NOT IN ('earlier_interval','unknown_boundary') OR attempt > 1)
);
-- Candidate source for aggregating. The caller MUST supply the whole authorized scope.
-- A nominally complete attempt with missing rows or conflicting metadata fails closed.
CREATE VIEW ci_design.integrity AS
SELECT a.workspace,a.repo_id,a.snapshot_id,a.run_id,a.attempt,
       count(j.job_id) AS observed_count,
       a.collection='complete' AND a.expected_count=count(j.job_id)
       AND count(*) FILTER (WHERE j.time_class='conflict')=0 AS reconciled,
       count(*) FILTER (WHERE j.time_class IN ('invalid','ambiguous','unknown_boundary','conflict','in_progress')
        OR (j.time_class='observed' AND a.attempt>1
            AND (a.boundary IS NULL OR j.started_at<a.boundary))
        OR (j.time_class='earlier_interval'
            AND (a.boundary IS NULL OR j.ended_at>a.boundary))) AS timing_issues
FROM ci_design.attempt a LEFT JOIN ci_design.job_observation j
 USING(workspace,repo_id,snapshot_id,run_id,attempt)
GROUP BY a.workspace,a.repo_id,a.snapshot_id,a.run_id,a.attempt;

-- Later-phase sketch for an approved external operation. The outbox is not authorization.
CREATE TABLE ci_design.effect (
  workspace text NOT NULL, repo_id bigint NOT NULL, snapshot_id text NOT NULL,
  effect_id text NOT NULL, operation text NOT NULL CHECK (operation IN ('draft','probe')),
  base_commit text NOT NULL, plan_version text NOT NULL, target_digest text NOT NULL,
  policy_version text NOT NULL, approval_id text NOT NULL,
  state text NOT NULL CHECK (state IN
    ('pending','claimed','sending','unknown','observed','blocked','expired')),
  lease_epoch bigint NOT NULL DEFAULT 0 CHECK (lease_epoch >= 0),
  lease_until timestamptz, remote_id text,
  PRIMARY KEY (workspace,repo_id,effect_id),
  UNIQUE (workspace,repo_id,operation,base_commit,target_digest,plan_version),
  FOREIGN KEY (workspace,repo_id,snapshot_id)
    REFERENCES ci_design.snapshot ON DELETE RESTRICT,
  CHECK ((state IN ('claimed','sending')) = (lease_until IS NOT NULL)),
  CHECK ((state='observed') = (remote_id IS NOT NULL))
);
-- An unresolved remote action survives plan re-generation and branch movement.
CREATE UNIQUE INDEX one_active_change ON ci_design.effect(workspace,repo_id,operation)
 WHERE state IN ('pending','claimed','sending','unknown');
CREATE INDEX effect_pending ON ci_design.effect(workspace,repo_id,state,lease_until)
 WHERE state IN ('pending','claimed','sending','unknown');
