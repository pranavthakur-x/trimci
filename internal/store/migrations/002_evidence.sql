-- The team grant generation is stored with the existing team binding.
-- Rotate the independent repository generation even on disable + re-enable.
ALTER TABLE workflow_runs ADD COLUMN jobs_incomplete boolean;
ALTER TABLE repositories ADD COLUMN evidence_epoch bigint NOT NULL DEFAULT 1 CHECK (evidence_epoch > 0);
CREATE FUNCTION rotate_repository_evidence() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF (NEW.installation_id, NEW.is_enabled, NEW.is_private, NEW.full_name)
        IS DISTINCT FROM (OLD.installation_id, OLD.is_enabled, OLD.is_private, OLD.full_name) THEN
        NEW.evidence_epoch := OLD.evidence_epoch + 1;
    END IF;
    RETURN NEW;
END $$;
CREATE TRIGGER repository_evidence_changed BEFORE UPDATE ON repositories
    FOR EACH ROW EXECUTE FUNCTION rotate_repository_evidence();

CREATE FUNCTION suspend_repository_evidence() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    UPDATE repositories SET evidence_epoch = evidence_epoch + 1 WHERE installation_id = NEW.id;
    RETURN NEW;
END $$;
CREATE TRIGGER installation_evidence_changed AFTER UPDATE OF suspended_at ON installations
    FOR EACH ROW WHEN (OLD.suspended_at IS DISTINCT FROM NEW.suspended_at)
    EXECUTE FUNCTION suspend_repository_evidence();

-- A bounded attempt and its page receipts are published together. The pilot
-- never writes a building row or copies the entire window for a new delivery.
CREATE TABLE evidence_attempts (
    workspace text NOT NULL,
    installation_id bigint NOT NULL,
    repo_id bigint NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
    grant_epoch bigint NOT NULL CHECK (grant_epoch > 0),
    repo_epoch bigint NOT NULL CHECK (repo_epoch > 0),
    workflow_id bigint NOT NULL CHECK (workflow_id > 0),
    run_id bigint NOT NULL CHECK (run_id > 0),
    attempt integer NOT NULL CHECK (attempt > 0),
    created_at timestamptz NOT NULL,
    version bigint GENERATED ALWAYS AS IDENTITY,
    collection text NOT NULL CHECK (collection IN ('complete', 'partial', 'conflict')),
    digest text NOT NULL,
    source_blob text NOT NULL,
    facts jsonb NOT NULL CHECK (jsonb_typeof(facts->'Jobs') = 'array'),
    PRIMARY KEY (workspace, installation_id, repo_id, grant_epoch, repo_epoch, workflow_id, run_id, attempt, version)
);
CREATE INDEX evidence_window ON evidence_attempts
    (workspace, installation_id, repo_id, grant_epoch, repo_epoch, workflow_id, created_at DESC, run_id DESC, attempt DESC, version DESC);

CREATE TABLE evidence_feedback (
    workspace text NOT NULL,
    installation_id bigint NOT NULL,
    repo_id bigint NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
    grant_epoch bigint NOT NULL,
    repo_epoch bigint NOT NULL,
    snapshot_id text NOT NULL,
    actor_id bigint NOT NULL,
    goal text NOT NULL CHECK (goal IN ('feedback', 'compute', 'failure')),
    reason text NOT NULL CHECK (reason IN ('intentional', 'wrong_target', 'missing_context')),
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (workspace, installation_id, repo_id, grant_epoch, repo_epoch, snapshot_id, actor_id, goal)
);
