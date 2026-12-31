-- Run only on an isolated, disposable PostgreSQL 16 database with 001_init.sql loaded.
-- All prototype DDL and fixture changes roll back, including on psql disconnect.
\set ON_ERROR_STOP on
BEGIN;
\ir contracts.sql
INSERT INTO public.organizations(id,github_org_id,login) VALUES('lld-fixture',-771,'lld-fixture');
INSERT INTO public.installations(id,org_id) VALUES(-771,'lld-fixture');
INSERT INTO public.repositories(id,installation_id,full_name) VALUES(-771,-771,'example/lld');
-- Reproduce the legacy completion predicate on a synthetic second claim.
-- This documents the observed risk in this working tree. It is not a patch.
INSERT INTO public.job_queue(id,kind,request_id,payload_json,state,attempt)
VALUES('lld-reclaimed','test','req','{}','running',2);
UPDATE public.job_queue SET state='completed',updated_at=now() WHERE id='lld-reclaimed';
DO $$
BEGIN
 IF NOT EXISTS (SELECT 1 FROM public.job_queue WHERE id='lld-reclaimed' AND state='completed' AND attempt=2)
 THEN RAISE EXCEPTION 'recheck the legacy completion predicate'; END IF;
END $$;
INSERT INTO ci_design.snapshot VALUES
 ('a',-771,'s',-771,1,now(),now()-interval '14 days',now()+interval '1 day','building','ref1');
INSERT INTO ci_design.attempt VALUES
 ('a',-771,'s',9,1,2,'pull_request','success','same',now()-interval '2 hours','c','b','complete',2),
 ('a',-771,'s',9,2,2,'pull_request','success','same',now()-interval '1 hour','c','b','complete',1);
INSERT INTO ci_design.job_observation VALUES
 ('a',-771,'s',9,1,70,'success',now()-interval '2 hours',now()-interval '119 minutes','observed','exact','test'),
 ('a',-771,'s',9,2,72,'success',now()-interval '2 hours',now()-interval '119 minutes','earlier_interval','exact','test');
DO $$
BEGIN
 IF (SELECT reconciled FROM ci_design.integrity WHERE attempt=1) IS DISTINCT FROM false
 THEN RAISE EXCEPTION 'partial page looked complete'; END IF;
 BEGIN
  INSERT INTO ci_design.job_observation SELECT * FROM ci_design.job_observation WHERE attempt=1;
  RAISE EXCEPTION 'accepted duplicate';
 EXCEPTION WHEN unique_violation THEN NULL; END;
 BEGIN
  UPDATE ci_design.job_observation SET workspace='b' WHERE attempt=1;
  RAISE EXCEPTION 'accepted parent from different workspace';
 EXCEPTION WHEN foreign_key_violation THEN NULL; END;
 BEGIN
  UPDATE ci_design.job_observation SET ended_at=NULL WHERE attempt=1;
  RAISE EXCEPTION 'accepted missing end as observed';
 EXCEPTION WHEN check_violation THEN NULL; END;
END $$;
-- Equal timestamps are allowed for separate simultaneous jobs.
INSERT INTO ci_design.job_observation VALUES
 ('a',-771,'s',9,1,71,'success',now()-interval '2 hours',now()-interval '119 minutes','observed','exact','lint');
DO $$
BEGIN
 IF (SELECT count(*) FROM ci_design.integrity WHERE reconciled) <> 2
 THEN RAISE EXCEPTION 'two complete attempts expected'; END IF;
 IF (SELECT sum(extract(epoch FROM ended_at-started_at)) FROM ci_design.job_observation
     WHERE time_class='observed') IS DISTINCT FROM 120
 THEN RAISE EXCEPTION 'must count parallel jobs, exclude earlier intervals'; END IF;
END $$;
-- Same IDs, same count, false attribution. Counts alone would accept this attempt.
UPDATE ci_design.job_observation SET time_class='observed' WHERE attempt=2;
DO $$
BEGIN
 IF (SELECT timing_issues FROM ci_design.integrity WHERE attempt=2 AND reconciled)
    IS DISTINCT FROM 1 THEN RAISE EXCEPTION 'pre-boundary retry mislabeled as fresh'; END IF;
END $$;
UPDATE ci_design.job_observation SET time_class='earlier_interval' WHERE attempt=2;
UPDATE ci_design.snapshot SET state='sealed' WHERE NOT EXISTS
 (SELECT 1 FROM ci_design.integrity WHERE NOT reconciled OR timing_issues > 0);
DO $$
BEGIN
 IF (SELECT state FROM ci_design.snapshot) IS DISTINCT FROM 'sealed'
 THEN RAISE EXCEPTION 'corrected attempt did not seal'; END IF;
END $$;
INSERT INTO ci_design.effect(workspace,repo_id,snapshot_id,effect_id,operation,base_commit,
 plan_version,target_digest,policy_version,approval_id,state)
 VALUES('a',-771,'s','e','draft','c','v1','d','frozen1','ap1','pending');
DO $$
BEGIN
 BEGIN
  INSERT INTO ci_design.effect(workspace,repo_id,snapshot_id,effect_id,operation,base_commit,
   plan_version,target_digest,policy_version,approval_id,state)
   VALUES('a',-771,'s','other','draft','c','v1','d','frozen2','ap2','pending');
  RAISE EXCEPTION 'same intent was duplicated';
 EXCEPTION WHEN unique_violation THEN NULL; END;
 -- Worker A expires before sending. B takes a newer generation.
 UPDATE ci_design.effect SET state='claimed',lease_epoch=1,lease_until=now()-interval '1 minute';
 UPDATE ci_design.effect SET lease_epoch=lease_epoch+1,lease_until=now()+interval '1 minute'
 WHERE state='claimed' AND lease_until<now();
 UPDATE ci_design.effect SET state='sending' WHERE lease_epoch=1 AND state='claimed' AND lease_until>now();
 IF FOUND THEN RAISE EXCEPTION 'stale worker acquired send right'; END IF;
 UPDATE ci_design.effect SET state='sending' WHERE lease_epoch=2 AND state='claimed' AND lease_until>now();
 IF NOT FOUND THEN RAISE EXCEPTION 'current worker failed to claim'; END IF;
 -- Process died after marking sending. Unknown must never be an automatic retry.
 UPDATE ci_design.effect SET lease_until=now()-interval '1 minute' WHERE state='sending';
 UPDATE ci_design.effect SET state='unknown',lease_until=NULL,lease_epoch=lease_epoch+1
 WHERE state='sending' AND lease_until<now();
 IF (SELECT state FROM ci_design.effect) IS DISTINCT FROM 'unknown'
 THEN RAISE EXCEPTION 'ambiguous send was lost'; END IF;
 UPDATE ci_design.effect SET state='observed',lease_until=NULL,remote_id='stale'
 WHERE lease_epoch=2 AND state='sending' AND lease_until>now();
 IF FOUND THEN RAISE EXCEPTION 'stale send completed'; END IF;
 -- A new plan version and base cannot bypass a send awaiting reconciliation.
 BEGIN
  INSERT INTO ci_design.effect(workspace,repo_id,snapshot_id,effect_id,operation,base_commit,
   plan_version,target_digest,policy_version,approval_id,state)
   VALUES('a',-771,'s','third','draft','new-base','v2','d','frozen2','ap3','pending');
  RAISE EXCEPTION 'pending copy during unknown send';
 EXCEPTION WHEN unique_violation THEN NULL; END;
 -- Reconciler has independently correlated the existing remote result.
 UPDATE ci_design.effect SET state='observed',remote_id='pr-8' WHERE state='unknown' AND lease_epoch=3;
 IF NOT FOUND THEN RAISE EXCEPTION 'reconciliation failed'; END IF;
END $$;
ROLLBACK;
SELECT 'PASS: snapshot counts, identity, intervals, foreign keys, outbox intent, lease and reconciliation' AS prototype;
