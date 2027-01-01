ALTER TABLE public_scans
 ADD COLUMN auto_goal text NOT NULL DEFAULT '' CHECK (auto_goal IN ('','feedback','compute','failure')),
 ADD COLUMN auto_state text NOT NULL DEFAULT '' CHECK (auto_state IN ('','running','completed','skipped','failed')),
 ADD COLUMN auto_lease timestamptz;
CREATE INDEX public_scans_ai_pending ON public_scans(created_at)
 WHERE auto_goal <> '' AND auto_state IN ('','running') AND state IN ('complete','partial');
