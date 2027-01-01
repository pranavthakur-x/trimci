package teams

import (
	"context"
	"time"

	"github.com/trimci/trimci/internal/obs"
)

// A case is keyed by an immutable scan, workflow, and goal. Only the first
// caller can send. Uncertain sends stay blocked until the scan expires.
type ScanDecision struct {
	Policy    *InstalledPolicy `json:"policy,omitempty"`
	Turns     int              `json:"turns"`
	HoldUntil time.Time        `json:"hold_until"`
	Status    string           `json:"status"`
	Probe     string           `json:"probe,omitempty"`
	Expires   time.Time        `json:"expires"`
}

// The hold outlives the bounded provider call and settlement timeout. A
// crashed process cannot permanently tie up funds or replay an uncertain call.
func (w *workspace) spendable() int64 {
	now := time.Now()
	available := w.Credits
	for _, item := range w.Decisions {
		if item.Status == "sending" && item.HoldUntil.After(now) && item.Expires.After(now) {
			available--
		}
	}
	return max(0, available)
}

func (s *Service) StartDecision(ctx context.Context, workspace string, actor int64, key string, expires time.Time) (prior ScanDecision, err error) {
	return s.startDecision(ctx, workspace, actor, key, expires, nil)
}

func (s *Service) startDecision(ctx context.Context, workspace string, actor int64, key string, expires time.Time, policy *InstalledPolicy) (prior ScanDecision, err error) {
	err = s.update(ctx, func(d *state) error {
		w := d.Workspaces[workspace]
		a, e := access(w, actor)
		if e != nil || a.Role != "owner" && a.Role != "admin" {
			return ErrForbidden
		}
		if w.Decisions == nil {
			w.Decisions = map[string]ScanDecision{}
		}
		now := time.Now()
		for id, item := range w.Decisions {
			if !item.Expires.After(now) {
				delete(w.Decisions, id)
			}
		}
		if !expires.After(now) {
			return ErrNotFound
		}
		if existing, ok := w.Decisions[key]; ok {
			prior = existing
			return nil
		}
		if w.spendable() < 1 {
			return ErrInsufficientCredits
		}
		if policy != nil {
			if !validPolicy(d, w, *policy) {
				return ErrForbidden
			}
			if w.AutoDays == nil {
				w.AutoDays = map[int64]string{}
			}
			day := now.UTC().Format(time.DateOnly)
			if w.AutoDays[policy.Scope.RepoID] == day {
				return ErrConflict
			}
			w.AutoDays[policy.Scope.RepoID] = day
		}
		w.Decisions[key] = ScanDecision{Policy: policy, Status: "sending", HoldUntil: now.Add(time.Minute), Expires: expires}
		return nil
	})
	return
}

// Settle only a verified result. The decision and debit share one transaction.
// Failed calls never deduct credits, even when a second request races settlement.
func (s *Service) FinishDecision(ctx context.Context, workspace string, actor int64, key, probe string) error {
	var settlementErr error
	err := s.update(ctx, func(d *state) error {
		w := d.Workspaces[workspace]
		a, e := access(w, actor)
		if e != nil || a.Role != "owner" && a.Role != "admin" {
			return ErrForbidden
		}
		current, ok := w.Decisions[key]
		if !ok || current.Status != "sending" || !current.Expires.After(time.Now()) {
			return ErrConflict
		}
		current.Status = "failed"
		if current.Policy != nil && !validPolicy(d, w, *current.Policy) {
			w.Decisions[key] = current
			settlementErr = ErrForbidden
			return nil
		}
		if probe != "" {
			if !current.HoldUntil.After(time.Now()) || w.Credits < 1 {
				w.Decisions[key] = current
				settlementErr = ErrInsufficientCredits
				return nil
			}
			if w.Transactions == nil {
				w.Transactions = map[string]int64{}
			}
			if _, exists := w.Transactions[key]; exists {
				return ErrConflict
			}
			current.Status = "completed"
			current.Probe = probe
			w.Credits--
			w.Transactions[key] = -1
			appendLedger(w, key, "debit", -1, key, "")
		}
		w.Decisions[key] = current
		return nil
	})

	if err != nil {
		return err
	}
	if settlementErr == nil && probe != "" {
		obs.DefaultMetrics().RecordCreditsDebited(1)
	}
	return settlementErr
}

func (s *Service) Decision(ctx context.Context, workspace string, actor int64, key string) (ScanDecision, error) {
	var result ScanDecision
	err := s.read(ctx, func(d *state) error {
		w := d.Workspaces[workspace]
		if _, err := access(w, actor); err != nil {
			return err
		}
		item := w.Decisions[key]
		now := time.Now()
		if item.Expires.After(now) {
			result = item
			if item.Status == "sending" && !item.HoldUntil.After(now) {
				result.Status = "failed"
			}
		}
		return nil
	})
	return result, err
}

// RecordTurn fences each provider send. A crash after committing the ordinal
// must never trigger a second send with the same ordinal.
func (s *Service) RecordTurn(ctx context.Context, workspace string, actor int64, key string, ordinal int) error {
	return s.update(ctx, func(d *state) error {
		w := d.Workspaces[workspace]
		a, err := access(w, actor)
		if err != nil || a.Role != "admin" && a.Role != "owner" {
			return ErrForbidden
		}
		item := w.Decisions[key]
		now := time.Now()
		if item.Status != "sending" || !item.Expires.After(now) || !item.HoldUntil.After(now) || ordinal != item.Turns+1 || ordinal > 3 {
			return ErrConflict
		}
		if item.Policy != nil && !validPolicy(d, w, *item.Policy) {
			return ErrForbidden
		}
		item.Turns = ordinal
		w.Decisions[key] = item
		return nil
	})
}
