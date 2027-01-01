package store

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/trimci/trimci/internal/apperr"
	"github.com/trimci/trimci/internal/domain"
	"github.com/trimci/trimci/internal/investigation/evidence"
	"github.com/trimci/trimci/internal/obs"
)

const scopeWhere = `workspace=$1 AND installation_id=$2 AND repo_id=$3 AND grant_epoch=$4 AND repo_epoch=$5`
const epochQuery = `SELECT r.evidence_epoch FROM repositories r JOIN installations i ON i.id=r.installation_id
 WHERE r.id=$1 AND r.installation_id=$2 AND r.is_enabled AND i.suspended_at IS NULL`

func scopeArgs(sc evidence.Scope) []any {
	return []any{sc.Workspace, sc.InstallationID, sc.RepoID, sc.GrantEpoch, sc.RepoEpoch}
}

func (p *PostgresStore) EvidenceEpoch(ctx context.Context, repo, install int64) (epoch int64, err error) {
	_, span := obs.StartSpan(ctx, "store.PostgresStore.EvidenceEpoch")
	defer span.End(&err)
	err = p.pool.QueryRow(ctx, epochQuery, repo, install).Scan(&epoch)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, denied()
	}
	return epoch, evidenceError(err)
}

func (p *PostgresStore) scoped(ctx context.Context, sc evidence.Scope, write bool, fn func(pgx.Tx) error) error {
	if !sc.Valid() {
		return denied()
	}
	opts := pgx.TxOptions{AccessMode: pgx.ReadOnly, IsoLevel: pgx.RepeatableRead}
	query := epochQuery
	if write {
		opts = pgx.TxOptions{}
		query += " FOR UPDATE OF r"
	}
	return evidenceError(pgx.BeginTxFunc(ctx, p.pool, opts, func(tx pgx.Tx) error {
		var epoch int64
		err := tx.QueryRow(ctx, query, sc.RepoID, sc.InstallationID).Scan(&epoch)
		if errors.Is(err, pgx.ErrNoRows) {
			return denied()
		}
		if err != nil {
			return err
		}
		if epoch != sc.RepoEpoch {
			return denied()
		}
		return fn(tx)
	}))
}

func (p *PostgresStore) PublishAttempt(ctx context.Context, sc evidence.Scope, a evidence.Attempt) (err error) {
	_, span := obs.StartSpan(ctx, "store.PostgresStore.PublishAttempt")
	defer span.End(&err)
	next, err := prepare(a)
	if err != nil {
		return err
	}
	return p.scoped(ctx, sc, true, func(tx pgx.Tx) error {
		args := append(scopeArgs(sc), a.WorkflowID, a.Run, a.Number)
		var old publication
		err := tx.QueryRow(ctx, `SELECT digest,source_blob,collection FROM evidence_attempts WHERE `+scopeWhere+`
   AND workflow_id=$6 AND run_id=$7 AND attempt=$8 ORDER BY version DESC LIMIT 1`, args...).Scan(&old.digest, &old.blob, &old.state)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if !next.supersedes(old) {
			return nil
		}
		_, err = tx.Exec(ctx, `INSERT INTO evidence_attempts
   (workspace,installation_id,repo_id,grant_epoch,repo_epoch,workflow_id,run_id,attempt,created_at,collection,digest,source_blob,facts)
   VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13)`, append(args, a.Created, next.state, next.digest, next.blob, next.raw)...)
		return err
	})
}

func (p *PostgresStore) EvidenceWorkflows(ctx context.Context, sc evidence.Scope, since time.Time) (out []evidence.Workflow, err error) {
	_, span := obs.StartSpan(ctx, "store.PostgresStore.EvidenceWorkflows")
	defer span.End(&err)
	ids := map[int64]string{}
	err = p.scoped(ctx, sc, false, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT workflow_id,max(path) FROM (
   SELECT workflow_id,'' AS path FROM evidence_attempts WHERE `+scopeWhere+` AND created_at >= $6
   UNION ALL SELECT r.workflow_id, coalesce(f.path,'') FROM workflow_runs r LEFT JOIN workflow_files f
    ON f.repo_id=r.repo_id AND f.path=r.workflow_path WHERE $7 AND r.repo_id=$3 AND r.created_at >= $6
   UNION ALL SELECT github_workflow_id,path FROM workflow_files WHERE repo_id=$3
   ) AS choices WHERE workflow_id>0 GROUP BY workflow_id`, append(scopeArgs(sc), since, legacyAllowed(sc))...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id int64
			var path string
			if err := rows.Scan(&id, &path); err != nil {
				return err
			}
			ids[id] = path
		}
		return rows.Err()
	})
	return workflowList(ids), err
}

func (p *PostgresStore) ReadEvidence(ctx context.Context, sc evidence.Scope, w evidence.Window) (s evidence.Snapshot, err error) {
	_, span := obs.StartSpan(ctx, "store.PostgresStore.ReadEvidence")
	defer span.End(&err)
	if !w.Valid() {
		return s, badEvidence()
	}
	s.Window = w
	err = p.scoped(ctx, sc, false, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `SELECT coalesce(max(content_sha),'') FROM workflow_files f WHERE repo_id=$1 AND
    (github_workflow_id=$2 OR ($5 AND EXISTS (SELECT 1 FROM workflow_runs r WHERE r.repo_id=f.repo_id AND r.workflow_id=$2
     AND r.created_at >= $3 AND r.created_at < $4 AND r.workflow_path=f.path)))`, sc.RepoID, w.WorkflowID, w.Start, w.End, legacyAllowed(sc)).Scan(&s.CurrentBlob)
		if err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `SELECT facts,collection FROM (
    SELECT DISTINCT ON (run_id,attempt) run_id,attempt,created_at,collection,facts
    FROM evidence_attempts WHERE `+scopeWhere+` AND workflow_id=$6 AND created_at >= $7 AND created_at < $8
    ORDER BY run_id,attempt,version DESC
   ) latest ORDER BY created_at DESC,run_id DESC,attempt DESC LIMIT $9`, append(scopeArgs(sc), w.WorkflowID, w.Start, w.End, evidence.MaxAttempts+1)...)
		if err != nil {
			return err
		}
		remaining := evidence.MaxJobs
		for rows.Next() {
			if len(s.Attempts) == evidence.MaxAttempts || remaining == 0 {
				s.Truncated = true
				break
			}
			var v publication
			if err := rows.Scan(&v.raw, &v.state); err != nil {
				rows.Close()
				return err
			}
			if err := appendPublication(&s, v, &remaining); err != nil {
				rows.Close()
				return err
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		if len(s.Attempts) == 0 && legacyAllowed(sc) {
			return readLegacy(ctx, tx, sc.RepoID, &s)
		}
		return nil
	})
	return s, err
}

// Use the run creation window for membership. Filtering jobs on their start
// would lose skipped jobs, clock anomalies and inherited retry intervals.
func readLegacy(ctx context.Context, tx pgx.Tx, repo int64, s *evidence.Snapshot) error {
	w := s.Window
	rows, err := tx.Query(ctx, `SELECT id,run_attempt,max(created_at),max(status),max(conclusion),bool_or(coalesce(jobs_incomplete,false)),count(*)
  FROM workflow_runs WHERE repo_id=$1 AND workflow_id=$2 AND created_at >= $3 AND created_at < $4 AND run_attempt>0
  GROUP BY id,run_attempt ORDER BY max(created_at) DESC,id DESC,run_attempt DESC LIMIT $5`, repo, w.WorkflowID, w.Start, w.End, evidence.MaxAttempts+1)
	if err != nil {
		return err
	}
	var runs []int64
	var attempts []int32
	byKey := map[evidence.Key]int{}
	for rows.Next() {
		if len(s.Attempts) == evidence.MaxAttempts {
			s.Truncated = true
			break
		}
		r := domain.WorkflowRun{WorkflowID: w.WorkflowID}
		var count int
		if err := rows.Scan(&r.ID, &r.RunAttempt, &r.CreatedAt, &r.Status, &r.Conclusion, &r.JobsIncomplete, &count); err != nil {
			rows.Close()
			return err
		}
		a := newLegacy(r)
		if count > 1 {
			a.Collection = evidence.Conflicting
		}
		byKey[a.Key] = len(s.Attempts)
		s.Attempts = append(s.Attempts, a)
		if count == 1 {
			runs = append(runs, r.ID)
			attempts = append(attempts, int32(r.RunAttempt))
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil || len(runs) == 0 {
		return err
	}
	rows, err = tx.Query(ctx, `SELECT j.run_id,j.run_attempt,j.id,j.status,j.conclusion,j.started_at,j.completed_at
  FROM workflow_jobs j JOIN unnest($3::bigint[],$4::integer[]) a(run_id,attempt)
   ON a.run_id=j.run_id AND a.attempt=j.run_attempt
  WHERE j.repo_id=$1 AND j.workflow_id=$2 ORDER BY j.run_id DESC,j.run_attempt DESC,j.id,j.started_at LIMIT $5`,
		repo, w.WorkflowID, runs, attempts, evidence.MaxJobs+1)
	if err != nil {
		return err
	}
	defer rows.Close()
	count := 0
	for rows.Next() {
		if count == evidence.MaxJobs {
			s.Truncated = true
			break
		}
		var j domain.WorkflowJob
		if err := rows.Scan(&j.RunID, &j.RunAttempt, &j.ID, &j.Status, &j.Conclusion, &j.StartedAt, &j.CompletedAt); err != nil {
			return err
		}
		a := &s.Attempts[byKey[evidence.Key{Run: j.RunID, Number: j.RunAttempt}]]
		a.Jobs = append(a.Jobs, legacyJob(j))
		count++
	}
	return rows.Err()
}

func (p *PostgresStore) Feedback(ctx context.Context, d Disposition) (reason string, err error) {
	_, span := obs.StartSpan(ctx, "store.PostgresStore.Feedback")
	defer span.End(&err)
	err = p.scoped(ctx, d.Scope, false, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `SELECT reason FROM evidence_feedback WHERE `+scopeWhere+` AND snapshot_id=$6 AND actor_id=$7 AND goal=$8`,
			append(scopeArgs(d.Scope), d.Snapshot, d.Actor, d.Goal)...).Scan(&reason)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		return err
	})
	return reason, err
}
func (p *PostgresStore) SaveFeedback(ctx context.Context, d Disposition, reason string) (err error) {
	_, span := obs.StartSpan(ctx, "store.PostgresStore.SaveFeedback")
	defer span.End(&err)
	return p.scoped(ctx, d.Scope, true, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `INSERT INTO evidence_feedback
   (workspace,installation_id,repo_id,grant_epoch,repo_epoch,snapshot_id,actor_id,goal,reason)
   VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9) ON CONFLICT DO NOTHING`, append(scopeArgs(d.Scope), d.Snapshot, d.Actor, d.Goal, reason)...)
		if err == nil && tag.RowsAffected() == 0 {
			return apperr.New(apperr.CodeConflict, "store.SaveFeedback", "decision already recorded")
		}
		return err
	})
}
