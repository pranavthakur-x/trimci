-- Unmatched reservations count against the cap until remote reconciliation.
CREATE TABLE draft_intents (
 repo_id bigint NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
 branch text NOT NULL,
 source_blob text NOT NULL,
 patch_digest text NOT NULL,
 created_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY(repo_id,branch)
);
