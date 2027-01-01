package store

import (
	"context"

	"github.com/trimci/trimci/internal/domain"
)

type DraftIntent struct {
	RollbackOf                            string
	RepoID                                int64
	Branch, SourceBlob, PatchDigest, Path string
	Limit                                 int
}

// ReserveDraft serializes admission across workers. A missing remote receipt
// holds the slot indefinitely. Never retry an ambiguous create by branch name.
func (m *MemoryStore) ReserveDraft(ctx context.Context, d DraftIntent) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return false, err
	}
	repo, ok := m.repos[d.RepoID]
	if !ok || !repo.IsEnabled || m.installs[repo.InstallationID].SuspendedAt != nil {
		return false, nil
	}
	if m.drafts == nil {
		m.drafts = map[int64]map[string]bool{}
	}
	if m.drafts[d.RepoID] == nil {
		m.drafts[d.RepoID] = map[string]bool{}
	}
	pending := m.drafts[d.RepoID]
	if pending[d.Branch] {
		return false, nil
	}
	var regression, rollbackMatch bool
	active := 0
	seen := map[string]bool{}
	for _, pr := range m.prs {
		if pr.RepoID != d.RepoID {
			continue
		}
		if pr.BranchName == d.Branch {
			return false, nil
		}
		seen[pr.BranchName] = true
		if pr.State == domain.PRStateDraft || pr.State == domain.PRStateOpenReady {
			active++
		}
		if pr.WorkflowPath == d.Path {
			for _, rs := range m.realized {
				if rs.PRID == pr.ID && rs.PostMergeCostPerRun > rs.BaselineCostPerRun {
					regression = true
					if d.RollbackOf == pr.ID && pr.State == domain.PRStateMerged {
						rollbackMatch = true
					}
				}
			}
		}
	}
	if d.RollbackOf != "" && !rollbackMatch || d.RollbackOf == "" && regression {
		return false, nil
	}
	for branch := range pending {
		if !seen[branch] {
			active++
		}
	}
	if active >= d.Limit {
		return false, nil
	}
	pending[d.Branch] = true
	return true, nil
}

func (p *PostgresStore) ReserveDraft(ctx context.Context, d DraftIntent) (bool, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx)
	var enabled bool
	if err = tx.QueryRow(ctx, "SELECT r.is_enabled AND i.suspended_at IS NULL FROM repositories r JOIN installations i ON r.installation_id=i.id WHERE r.id=$1 FOR UPDATE OF r,i", d.RepoID).Scan(&enabled); err != nil || !enabled {
		return false, err
	}
	tag, err := tx.Exec(ctx, `INSERT INTO draft_intents(repo_id,branch,source_blob,patch_digest)
 SELECT $1,$2,$3,$4 WHERE
 NOT EXISTS (SELECT 1 FROM optimization_prs WHERE repo_id=$1 AND branch_name=$2)
 AND (($7::text <> '') = EXISTS (SELECT 1 FROM optimization_prs p JOIN realized_savings r ON r.pr_id=p.id
 WHERE p.repo_id=$1 AND p.workflow_path=$5 AND r.post_merge_cost_per_run>r.baseline_cost_per_run
 AND ($7='' OR (p.id=$7 AND p.state='merged'))))
 AND (SELECT count(*) FROM optimization_prs WHERE repo_id=$1 AND state IN ('draft','open_ready'))+
 (SELECT count(*) FROM draft_intents d WHERE d.repo_id=$1 AND NOT EXISTS
 (SELECT 1 FROM optimization_prs p WHERE p.repo_id=d.repo_id AND p.branch_name=d.branch)) < $6
 ON CONFLICT DO NOTHING`, d.RepoID, d.Branch, d.SourceBlob, d.PatchDigest, d.Path, d.Limit, d.RollbackOf)
	if err != nil || tag.RowsAffected() != 1 {
		return false, err
	}
	return true, tx.Commit(ctx)
}
