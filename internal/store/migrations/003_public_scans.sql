-- A public scan is its own durable work item. It never owns a repositories row.
CREATE TABLE public_scans (
  id text PRIMARY KEY,
  workspace text NOT NULL,
  actor bigint NOT NULL,
  request_key text NOT NULL,
  repository text NOT NULL,
  state text NOT NULL CHECK (state IN ('queued','running','partial','complete','failed','cancelled')),
  created_at timestamptz NOT NULL DEFAULT now(),
  lease_until timestamptz,
  generation integer NOT NULL DEFAULT 0,
  progress jsonb NOT NULL DEFAULT '{}',
  UNIQUE (workspace, actor, request_key)
);
CREATE INDEX public_scans_pending ON public_scans(created_at) WHERE state IN ('queued','running');
CREATE INDEX public_scans_recent ON public_scans(workspace,created_at DESC);
