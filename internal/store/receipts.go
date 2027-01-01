package store

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/trimci/trimci/internal/domain"
)

// ReceiptTarget is immutable after the signed commit and before PR creation.
// Keep the expected body digest, never a copy of repository content.
type ReceiptTarget struct {
	PR                                          domain.OptimizationPR
	Installation, Epoch                         int64
	Repository, DefaultBranch, Base, BodyDigest string
	Rollback                                    bool
}

type ReceiptStore interface {
	StageReceipt(context.Context, ReceiptTarget) error
	ClaimReceipts(context.Context, time.Time) ([]ReceiptTarget, error)
	FinishReceipt(context.Context, ReceiptTarget, int) error
}

var ErrReceiptConflict = errors.New("draft reservation or repository identity changed")

type scheduledReceipt struct {
	target ReceiptTarget
	next   time.Time
}

func (m *MemoryStore) StageReceipt(ctx context.Context, t ReceiptTarget) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	pr := t.PR
	if !m.drafts[pr.RepoID][pr.BranchName] || t.Epoch < 1 || m.epoch(pr.RepoID, t.Installation) != t.Epoch {
		return ErrReceiptConflict
	}
	if m.receipts == nil {
		m.receipts = map[int64]map[string]scheduledReceipt{}
	}
	if m.receipts[pr.RepoID] == nil {
		m.receipts[pr.RepoID] = map[string]scheduledReceipt{}
	}
	if _, ok := m.receipts[pr.RepoID][pr.BranchName]; ok {
		return ErrReceiptConflict
	}
	m.receipts[pr.RepoID][pr.BranchName] = scheduledReceipt{t, time.Now().Add(2 * time.Minute)}
	return nil
}

func (m *MemoryStore) ClaimReceipts(ctx context.Context, now time.Time) ([]ReceiptTarget, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var out []ReceiptTarget
	for id, rows := range m.receipts {
		for branch, item := range rows {
			t := item.target
			if item.next.After(now) || m.epoch(id, t.Installation) != t.Epoch {
				continue
			}
			item.next = now.Add(30 * time.Minute)
			rows[branch] = item
			out = append(out, t)
			if len(out) == 20 {
				return out, nil
			}
		}
	}
	return out, nil
}

func (m *MemoryStore) FinishReceipt(ctx context.Context, t ReceiptTarget, number int) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	pr := t.PR
	item, ok := m.receipts[pr.RepoID][pr.BranchName]
	f, exists := m.findings[pr.FindingID]
	if !ok || !exists || f.RepoID != pr.RepoID || number <= 0 || item.target != t || m.epoch(pr.RepoID, t.Installation) != t.Epoch {
		return ErrReceiptConflict
	}
	for _, other := range m.prs {
		if other.ID == pr.ID || other.RepoID == pr.RepoID && (other.GitHubPRNumber == number || other.BranchName == pr.BranchName) {
			return ErrReceiptConflict
		}
	}
	pr.GitHubPRNumber = number
	pr.CreatedAt = time.Now().UTC()
	pr.UpdatedAt = pr.CreatedAt
	m.prs[pr.ID] = pr
	if !t.Rollback && f.Status == domain.FindingOpen {
		f.Status = domain.FindingPRCreated
		m.findings[f.ID] = f
	}
	delete(m.receipts[pr.RepoID], pr.BranchName)
	return nil
}

func (p *PostgresStore) StageReceipt(ctx context.Context, t ReceiptTarget) error {
	raw, err := json.Marshal(t)
	if err != nil {
		return err
	}
	tag, err := p.pool.Exec(ctx, `UPDATE draft_intents d SET receipt_target=$3,next_check=now()+interval '2 minutes'
 FROM repositories r JOIN installations i ON i.id=r.installation_id
 WHERE d.repo_id=$1 AND d.branch=$2 AND d.receipt_target IS NULL AND r.id=d.repo_id
 AND r.installation_id=$4 AND r.evidence_epoch=$5 AND r.is_enabled AND i.suspended_at IS NULL`, t.PR.RepoID, t.PR.BranchName, raw, t.Installation, t.Epoch)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return ErrReceiptConflict
	}
	return nil
}

func (p *PostgresStore) ClaimReceipts(ctx context.Context, now time.Time) ([]ReceiptTarget, error) {
	rows, err := p.pool.Query(ctx, `WITH due AS (
 SELECT d.repo_id,d.branch FROM draft_intents d JOIN repositories r ON r.id=d.repo_id
 JOIN installations i ON i.id=r.installation_id
 WHERE d.next_check<=$1 AND r.is_enabled AND i.suspended_at IS NULL
 AND (d.receipt_target->>'Installation')::bigint=r.installation_id
 AND (d.receipt_target->>'Epoch')::bigint=r.evidence_epoch
 ORDER BY d.next_check LIMIT 20 FOR UPDATE OF d SKIP LOCKED)
 UPDATE draft_intents d SET next_check=$1::timestamptz+interval '30 minutes'
 FROM due WHERE d.repo_id=due.repo_id AND d.branch=due.branch RETURNING d.receipt_target`, now)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ReceiptTarget
	for rows.Next() {
		var t ReceiptTarget
		if err := rows.Scan(&t); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (p *PostgresStore) FinishReceipt(ctx context.Context, t ReceiptTarget, number int) error {
	if number <= 0 {
		return ErrReceiptConflict
	}
	raw, err := json.Marshal(t)
	if err != nil {
		return err
	}
	pr := t.PR
	return pgx.BeginFunc(ctx, p.pool, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE draft_intents d SET next_check=NULL FROM repositories r JOIN installations i ON i.id=r.installation_id
 WHERE d.repo_id=$1 AND d.branch=$2 AND d.receipt_target=$3 AND d.next_check IS NOT NULL
 AND r.id=d.repo_id AND r.is_enabled AND i.suspended_at IS NULL AND r.installation_id=$4 AND r.evidence_epoch=$5`, pr.RepoID, pr.BranchName, raw, t.Installation, t.Epoch)
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			return ErrReceiptConflict
		}
		tag, err = tx.Exec(ctx, `INSERT INTO optimization_prs(id,finding_id,repo_id,workflow_path,rule_id,github_pr_number,branch_name,head_sha,state,benchmark_status)
 SELECT $1,$2,$3,$4,$5,$6,$7,$8,$9,$10 FROM findings WHERE id=$2 AND repo_id=$3
 AND NOT EXISTS(SELECT 1 FROM optimization_prs WHERE repo_id=$3 AND branch_name=$7)
 ON CONFLICT DO NOTHING`, pr.ID, pr.FindingID, pr.RepoID, pr.WorkflowPath, pr.RuleID, number, pr.BranchName, pr.HeadSHA, pr.State, pr.BenchmarkStatus)
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			return ErrReceiptConflict
		}
		if !t.Rollback {
			_, err = tx.Exec(ctx, `UPDATE findings SET status='pr_created', updated_at=now() WHERE id=$1 AND repo_id=$2 AND status='open'`, pr.FindingID, pr.RepoID)
		}
		return err
	})
}
