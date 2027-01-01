-- Isolated PostgreSQL 16 design model, run through verify_db.py only.
-- No application migration reads this file. This schema covers selected invariants.
CREATE SCHEMA investigator_lld;

CREATE TABLE investigator_lld.binding (
    workspace text NOT NULL,
    binding text NOT NULL,
    host text NOT NULL,
    repo bigint NOT NULL CHECK (repo > 0),
    mode text NOT NULL CHECK (mode IN ('public', 'installed')),
    PRIMARY KEY (workspace, binding),
    UNIQUE (workspace, host, repo, mode),
    UNIQUE (workspace, binding, host, repo, mode)
);

CREATE TABLE investigator_lld.grant_version (
    workspace text NOT NULL,
    binding text NOT NULL,
    epoch bigint NOT NULL CHECK (epoch > 0),
    host text NOT NULL,
    repo bigint NOT NULL,
    mode text NOT NULL,
    installation bigint CHECK (installation > 0),
    revoked_at timestamptz,
    PRIMARY KEY (workspace, binding, epoch),
    UNIQUE (workspace, binding, epoch, host, repo, mode),
    FOREIGN KEY (workspace, binding, host, repo, mode)
        REFERENCES investigator_lld.binding (workspace, binding, host, repo, mode),
    CHECK ((mode = 'public') = (installation IS NULL))
);
CREATE UNIQUE INDEX current_epoch ON investigator_lld.grant_version (workspace, binding)
    WHERE revoked_at IS NULL;
CREATE UNIQUE INDEX installed_control ON investigator_lld.grant_version (host, repo)
    WHERE mode = 'installed' AND revoked_at IS NULL;

CREATE TABLE investigator_lld.report (
    workspace text NOT NULL,
    binding text NOT NULL,
    epoch bigint NOT NULL,
    report text NOT NULL,
    PRIMARY KEY (workspace, binding, epoch, report),
    FOREIGN KEY (workspace, binding, epoch)
        REFERENCES investigator_lld.grant_version
);
CREATE TABLE investigator_lld.report_input (
    workspace text NOT NULL,
    binding text NOT NULL,
    epoch bigint NOT NULL,
    report text NOT NULL,
    source_binding text NOT NULL,
    source_epoch bigint NOT NULL,
    PRIMARY KEY (workspace, binding, epoch, report, source_binding, source_epoch),
    FOREIGN KEY (workspace, binding, epoch, report) REFERENCES investigator_lld.report,
    FOREIGN KEY (workspace, source_binding, source_epoch)
        REFERENCES investigator_lld.grant_version
);
-- A precondition for serving a report, in addition to live actor authorization.
CREATE VIEW investigator_lld.current_inputs AS
SELECT r.* FROM investigator_lld.report r
JOIN investigator_lld.grant_version g USING (workspace, binding, epoch)
WHERE g.revoked_at IS NULL
AND NOT EXISTS (
    SELECT 1 FROM investigator_lld.report_input i
    JOIN investigator_lld.grant_version s
      ON (s.workspace, s.binding, s.epoch) = (i.workspace, i.source_binding, i.source_epoch)
    WHERE (i.workspace, i.binding, i.epoch, i.report) = (r.workspace, r.binding, r.epoch, r.report)
      AND s.revoked_at IS NOT NULL
);

CREATE TABLE investigator_lld.account (
    workspace text PRIMARY KEY,
    balance bigint NOT NULL CHECK (balance >= 0),
    held bigint NOT NULL DEFAULT 0 CHECK (held >= 0 AND held <= balance)
);
CREATE TABLE investigator_lld.hold (
    workspace text NOT NULL REFERENCES investigator_lld.account,
    operation text NOT NULL,
    state text NOT NULL CHECK (state IN ('reserved', 'captured', 'released')),
    PRIMARY KEY (workspace, operation)
);

-- One-credit example only. Provider exposure is a separate budget in the full design.
CREATE FUNCTION investigator_lld.reserve(w text, op text) RETURNS boolean
LANGUAGE plpgsql AS $$
BEGIN
    PERFORM 1 FROM investigator_lld.account WHERE workspace = w FOR UPDATE;
    IF EXISTS (SELECT 1 FROM investigator_lld.hold WHERE workspace = w AND operation = op)
        THEN RETURN false; END IF;
    UPDATE investigator_lld.account SET held = held + 1
        WHERE workspace = w AND balance > held;
    IF NOT FOUND THEN RETURN false; END IF;
    INSERT INTO investigator_lld.hold VALUES (w, op, 'reserved');
    RETURN true;
END $$;

CREATE FUNCTION investigator_lld.settle(w text, op text, capture boolean) RETURNS boolean
LANGUAGE plpgsql AS $$
BEGIN
    PERFORM 1 FROM investigator_lld.account WHERE workspace = w FOR UPDATE;
    UPDATE investigator_lld.hold SET state = CASE WHEN capture THEN 'captured' ELSE 'released' END
        WHERE workspace = w AND operation = op AND state = 'reserved';
    IF NOT FOUND THEN RETURN false; END IF;
    UPDATE investigator_lld.account SET held = held - 1,
        balance = balance - CASE WHEN capture THEN 1 ELSE 0 END WHERE workspace = w;
    RETURN true;
END $$;

-- One logical externally visible step per row in this exercise.
CREATE TABLE investigator_lld.effect (
    workspace text NOT NULL,
    binding text NOT NULL,
    epoch bigint NOT NULL,
    host text NOT NULL,
    repo bigint NOT NULL,
    mode text NOT NULL DEFAULT 'installed' CHECK (mode = 'installed'),
    family text NOT NULL,
    intent text NOT NULL,
    state text NOT NULL CHECK (state IN
        ('pending','claimed','sending','unknown','operator_hold','open','closed','blocked')),
    lease_epoch bigint NOT NULL DEFAULT 0,
    worker text,
    expires timestamptz,
    PRIMARY KEY (workspace, intent),
    FOREIGN KEY (workspace, binding, epoch, host, repo, mode)
        REFERENCES investigator_lld.grant_version (workspace, binding, epoch, host, repo, mode)
);
-- A new plan, grant or workspace cannot sidestep an unresolved physical effect.
CREATE UNIQUE INDEX busy_repository ON investigator_lld.effect (host, repo, family)
    WHERE state IN ('pending','claimed','sending','unknown','operator_hold','open');

-- This models the database fence, not the full approval and policy evaluator.
CREATE FUNCTION investigator_lld.begin_send(w text, op text, owner_id text, generation bigint)
RETURNS boolean LANGUAGE plpgsql AS $$
BEGIN
    PERFORM 1 FROM investigator_lld.grant_version g
    JOIN investigator_lld.effect e USING (workspace, binding, epoch)
    WHERE e.workspace = w AND e.intent = op AND g.revoked_at IS NULL
    FOR UPDATE OF g;
    IF NOT FOUND THEN RETURN false; END IF;
    UPDATE investigator_lld.effect SET state = 'sending'
      WHERE workspace = w AND intent = op AND state = 'claimed'
      AND worker = owner_id AND lease_epoch = generation AND expires > clock_timestamp();
    RETURN FOUND;
END $$;
