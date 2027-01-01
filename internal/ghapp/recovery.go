package ghapp

import (
	"context"
	"crypto/sha256"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/trimci/trimci/internal/domain"
	"github.com/trimci/trimci/internal/obs"
	"github.com/trimci/trimci/internal/store"
)

type BeforeDraftSend func(base, head string) error

func bodyDigest(body string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(strings.TrimSpace(body))))
}

// A crash after stage and before the HTTP response must never cause a second POST.
func (o *Orchestrator) sendDraft(ctx context.Context, repo domain.Repository, pr domain.OptimizationPR, blob, expectedBase string, patch []byte, title, body string, rollback bool, authorized func() bool) (domain.OptimizationPR, error) {
	st, ok := o.store.(store.EvidenceStore)
	if !ok {
		return pr, ErrDraftChanged
	}
	epoch, err := st.EvidenceEpoch(ctx, repo.ID, repo.InstallationID)
	if err != nil {
		return pr, err
	}
	t := store.ReceiptTarget{PR: pr, Installation: repo.InstallationID, Epoch: epoch, Repository: repo.FullName, DefaultBranch: repo.DefaultBranch, BodyDigest: bodyDigest(body), Rollback: rollback}
	stage := func(base, head string) error {
		if authorized != nil && !authorized() {
			return ErrDraftChanged
		}
		t.Base = base
		t.PR.HeadSHA = head
		return o.store.StageReceipt(ctx, t)
	}
	created, err := o.gh.OpenSignedDraftPR(ctx, repo.InstallationID, repo, pr.BranchName, pr.WorkflowPath, blob, expectedBase, patch, title, title, body, stage)
	if err != nil {
		return pr, err
	}
	if created.HeadSHA != t.PR.HeadSHA || created.BranchName != pr.BranchName {
		return pr, ErrDraftChanged
	}
	if err := o.store.FinishReceipt(ctx, t, created.Number); err != nil {
		return pr, err
	}
	pr.HeadSHA = created.HeadSHA
	pr.GitHubPRNumber = created.Number
	return pr, nil
}

func (o *Orchestrator) recoverDraft(ctx context.Context, g *LiveGitHubGateway, t store.ReceiptTarget) error {
	repo, err := o.store.GetRepository(ctx, t.PR.RepoID)
	if err != nil {
		return err
	}
	owner, name, ok := strings.Cut(t.Repository, "/")
	if !ok || !repo.IsEnabled || repo.FullName != t.Repository || repo.DefaultBranch != t.DefaultBranch || repo.InstallationID != t.Installation || !gitObject.MatchString(t.PR.HeadSHA) || !gitObject.MatchString(t.Base) {
		return ErrDraftChanged
	}
	gh, _, err := g.clientFor(t.Installation)
	if err != nil {
		return err
	}
	pr, err := reconcileReceipt(ctx, gh, owner, name, repo.ID, t.PR.BranchName, t.PR.HeadSHA, t.Base, t.BodyDigest)
	if err != nil {
		return err
	}
	if pr.GetBase().GetRef() != t.DefaultBranch {
		return ErrDraftChanged
	}
	return o.store.FinishReceipt(ctx, t, pr.GetNumber())
}

func (o *Orchestrator) RecoverDrafts(ctx context.Context) {
	g, ok := o.gh.(*LiveGitHubGateway)
	if !ok {
		return
	}
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		if g.AppConfigured() {
			batch, err := o.store.ClaimReceipts(ctx, time.Now().UTC())
			if err != nil && ctx.Err() == nil {
				obs.Logger(ctx).Warn("draft recovery claim failed")
			}
			for _, t := range batch {
				if ctx.Err() != nil {
					return
				}
				bounded, cancel := context.WithTimeout(ctx, 15*time.Second)
				err := o.recoverDraft(bounded, g, t)
				cancel()
				log := obs.Logger(ctx).With(slog.Int64("repo_id", t.PR.RepoID), slog.String("intent_id", t.PR.ID))
				if err != nil {
					log.Warn("draft receipt unresolved, reservation retained")
				} else {
					log.Info("draft recovered")
				}
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
