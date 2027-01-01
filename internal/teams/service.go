package teams

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/big"
	"net/mail"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/trimci/trimci/internal/obs"
	"github.com/trimci/trimci/internal/store"
)

var ErrForbidden = errors.New("permission denied")
var ErrNotFound = errors.New("workspace or invitation not found")
var ErrInvalid = errors.New("invalid request")
var ErrInsufficientCredits = errors.New("insufficient credits")
var ErrConflict = errors.New("conflict")

type Identity struct {
	ID     int64
	Login  string
	Emails []string
}
type Access struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Role    string `json:"role"`
	Credits int64  `json:"credits"`
}
type Member struct {
	ID    int64  `json:"id"`
	Login string `json:"login"`
	Role  string `json:"role"`
}
type Invite struct {
	ID        string    `json:"id"`
	Email     string    `json:"email"`
	Role      string    `json:"role"`
	ExpiresAt time.Time `json:"expires_at"`
	Status    string    `json:"status"`
	Hash      string    `json:"hash,omitempty"`
}

// CreditEntry is an immutable audit-ledger record for every workspace credit mutation.
type CreditEntry struct {
	Key          string    `json:"key"`
	Kind         string    `json:"kind"` // initial | grant | stripe_grant | debit | refund | stripe_refund | stripe_dispute
	Delta        int64     `json:"delta"`
	BalanceAfter int64     `json:"balance_after"`
	Ref          string    `json:"ref,omitempty"`
	Note         string    `json:"note,omitempty"`
	CreatedAt    time.Time `json:"created_at"`
}

// StripePayment tracks an attributed Stripe Checkout purchase so full/partial refunds and
// charge disputes reconcile credits accurately and idempotently.
type StripePayment struct {
	SessionID          string    `json:"session_id"`
	PaymentIntentID    string    `json:"payment_intent_id,omitempty"`
	ChargeID           string    `json:"charge_id,omitempty"`
	WorkspaceID        string    `json:"workspace_id"`
	Credits            int64     `json:"credits"`
	AmountCents        int64     `json:"amount_cents"`
	RefundedCents      int64     `json:"refunded_cents"`
	RefundedCredits    int64     `json:"refunded_credits"`
	UnrecoveredCredits int64     `json:"unrecovered_credits,omitempty"`
	Disputed           bool      `json:"disputed,omitempty"`
	CreatedAt          time.Time `json:"created_at"`
	UpdatedAt          time.Time `json:"updated_at"`
}

// RefundOutcome reports the exact credit accounting effect of a Stripe refund or dispute webhook.
type RefundOutcome struct {
	WorkspaceID        string `json:"workspace_id"`
	CreditsDeducted    int64  `json:"credits_deducted"`
	UnrecoveredCredits int64  `json:"unrecovered_credits"`
	Duplicate          bool   `json:"duplicate"`
}

type workspace struct {
	InstalledPolicies map[int64]InstalledPolicy
	AutoDays          map[int64]string
	Decisions         map[string]ScanDecision
	ID                string
	Name              string
	Credits           int64
	Members           map[int64]Member
	Invites           map[string]Invite
	Transactions      map[string]int64
	Ledger            []CreditEntry
	ScanClaims        map[int64]string
	ScanClaimedAt     map[int64]time.Time
	PRClaims          map[string]string
}
type state struct {
	Workspaces  map[string]*workspace
	Repos       map[int64]string
	GrantEpochs map[int64]int64
	Payments    map[string]*StripePayment
}

func appendLedger(w *workspace, key, kind string, delta int64, ref, note string) {
	// If migrating a pre-ledger workspace, seed its opening balance BEFORE the new delta was applied.
	if len(w.Ledger) == 0 {
		priorBalance := w.Credits - delta
		if priorBalance != 0 {
			w.Ledger = append(w.Ledger, CreditEntry{
				Key:          "opening_balance:" + w.ID,
				Kind:         "opening_balance",
				Delta:        priorBalance,
				BalanceAfter: priorBalance,
				Ref:          w.ID,
				Note:         "migrated pre-ledger workspace balance",
				CreatedAt:    time.Now().UTC(),
			})
		}
	}
	w.Ledger = append(w.Ledger, CreditEntry{
		Key:          key,
		Kind:         kind,
		Delta:        delta,
		BalanceAfter: w.Credits,
		Ref:          ref,
		Note:         note,
		CreatedAt:    time.Now().UTC(),
	})
}

func ceilProportionalCredits(totalCredits, refundedCents, totalCents int64) int64 {
	if totalCredits <= 0 || refundedCents <= 0 || totalCents <= 0 {
		return 0
	}
	if refundedCents >= totalCents {
		return totalCredits
	}
	// Overflow-safe ceil((totalCredits * refundedCents) / totalCents) using arbitrary-precision big.Int.
	num := new(big.Int).Mul(big.NewInt(totalCredits), big.NewInt(refundedCents))
	den := big.NewInt(totalCents)
	num.Add(num, new(big.Int).Sub(den, big.NewInt(1)))
	quo := new(big.Int).Quo(num, den)
	if !quo.IsInt64() || quo.Int64() > totalCredits {
		return totalCredits
	}
	return quo.Int64()
}

type Service struct {
	mu      sync.Mutex
	data    state
	pool    *pgxpool.Pool
	initial int64
}

func New(st store.Store) *Service {
	n, _ := strconv.ParseInt(os.Getenv("TRIMCI_INITIAL_CREDITS"), 10, 64)
	if n < 0 {
		n = 0
	}
	s := &Service{data: state{Workspaces: map[string]*workspace{}, Repos: map[int64]string{}, Payments: map[string]*StripePayment{}}, initial: n}
	if p, ok := st.(interface{ Pool() *pgxpool.Pool }); ok {
		s.pool = p.Pool()
	}
	return s
}
func randomID() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}
func tokenHash(t string) string { h := sha256.Sum256([]byte(t)); return hex.EncodeToString(h[:]) }
func (s *Service) update(ctx context.Context, f func(*state) error) error {
	if s.pool == nil {
		s.mu.Lock()
		defer s.mu.Unlock()
		return f(&s.data)
	}
	// All state transitions take the same database row lock, including repository bindings.
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var raw []byte
	if err = tx.QueryRow(ctx, `SELECT data FROM trimci_teams_state WHERE id=1 FOR UPDATE`).Scan(&raw); err != nil {
		return err
	}
	var d state
	if err = json.Unmarshal(raw, &d); err != nil {
		return err
	}
	if d.Workspaces == nil {
		d.Workspaces = map[string]*workspace{}
	}
	if d.Repos == nil {
		d.Repos = map[int64]string{}
	}
	if d.Payments == nil {
		d.Payments = map[string]*StripePayment{}
	}
	if err = f(&d); err != nil {
		return err
	}
	raw, err = json.Marshal(d)
	if err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, `UPDATE trimci_teams_state SET data=$1 WHERE id=1`, raw); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
func (s *Service) read(ctx context.Context, f func(*state) error) error {
	if s.pool == nil {
		s.mu.Lock()
		defer s.mu.Unlock()
		return f(&s.data)
	}
	var raw []byte
	if err := s.pool.QueryRow(ctx, `SELECT data FROM trimci_teams_state WHERE id=1`).Scan(&raw); err != nil {
		return err
	}
	var d state
	if err := json.Unmarshal(raw, &d); err != nil {
		return err
	}
	return f(&d)
}

func validUser(i Identity) bool { return i.ID > 0 && strings.TrimSpace(i.Login) != "" }
func access(w *workspace, id int64) (Access, error) {
	if w == nil {
		return Access{}, ErrNotFound
	}
	m, ok := w.Members[id]
	if !ok {
		return Access{}, ErrForbidden
	}
	return Access{w.ID, w.Name, m.Role, w.Credits}, nil
}
func (s *Service) Create(ctx context.Context, i Identity, name string) (Access, error) {
	name = strings.TrimSpace(name)
	if !validUser(i) || name == "" || len(name) > 100 {
		return Access{}, ErrInvalid
	}
	id, err := randomID()
	if err != nil {
		return Access{}, err
	}
	var out Access
	err = s.update(ctx, func(d *state) error {
		w := &workspace{ID: id, Name: name, Credits: s.initial, Members: map[int64]Member{i.ID: {i.ID, i.Login, "owner"}}, Invites: map[string]Invite{}, Transactions: map[string]int64{}}
		if s.initial > 0 {
			appendLedger(w, "initial:"+id, "initial", s.initial, id, "workspace initial credits")
		}
		d.Workspaces[id] = w
		out, _ = access(w, i.ID)
		return nil
	})
	return out, err
}
func (s *Service) Access(ctx context.Context, id string, i Identity) (Access, error) {
	var a Access
	err := s.read(ctx, func(d *state) error { var e error; a, e = access(d.Workspaces[id], i.ID); return e })
	return a, err
}
func (s *Service) List(ctx context.Context, i Identity) ([]Access, error) {
	out := []Access{}
	if !validUser(i) {
		return out, ErrForbidden
	}
	err := s.read(ctx, func(d *state) error {
		for _, w := range d.Workspaces {
			if a, e := access(w, i.ID); e == nil {
				out = append(out, a)
			}
		}
		sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
		return nil
	})
	return out, err
}
func manager(w *workspace, i Identity) (string, error) {
	a, e := access(w, i.ID)
	if e != nil {
		return "", e
	}
	if a.Role != "owner" && a.Role != "admin" {
		return "", ErrForbidden
	}
	return a.Role, nil
}
func (s *Service) Manage(ctx context.Context, id string, i Identity) ([]Member, []Invite, error) {
	ms := []Member{}
	invs := []Invite{}
	err := s.read(ctx, func(d *state) error {
		w := d.Workspaces[id]
		if _, e := manager(w, i); e != nil {
			return e
		}
		for _, m := range w.Members {
			ms = append(ms, m)
		}
		for _, v := range w.Invites {
			v.Hash = ""
			if v.Status == "pending" && !time.Now().Before(v.ExpiresAt) {
				v.Status = "expired"
			}
			invs = append(invs, v)
		}
		sort.Slice(ms, func(a, b int) bool { return ms[a].ID < ms[b].ID })
		sort.Slice(invs, func(a, b int) bool { return invs[a].ID < invs[b].ID })
		return nil
	})
	return ms, invs, err
}
func canInvite(actor, role string) bool {
	return role == "member" || role == "viewer" || role == "admin" && actor == "owner"
}
func (s *Service) Invite(ctx context.Context, id string, i Identity, email, role string) (string, error) {
	email = strings.ToLower(strings.TrimSpace(email))
	addr, e := mail.ParseAddress(email)
	if e != nil || addr.Address != email || len(email) > 254 {
		return "", ErrInvalid
	}
	token, e := randomID()
	if e != nil {
		return "", e
	}
	iid, e := randomID()
	if e != nil {
		return "", e
	}
	e = s.update(ctx, func(d *state) error {
		w := d.Workspaces[id]
		actor, e := manager(w, i)
		if e != nil {
			return e
		}
		if !canInvite(actor, role) {
			return ErrForbidden
		}
		for _, v := range w.Invites {
			if v.Email == email && v.Status == "pending" && time.Now().Before(v.ExpiresAt) {
				return ErrConflict
			}
		}
		for oldID, v := range w.Invites {
			if v.Email == email && v.Status == "pending" {
				v.Status = "revoked"
				v.Hash = ""
				w.Invites[oldID] = v
			}
		}
		w.Invites[iid] = Invite{ID: iid, Email: email, Role: role, ExpiresAt: time.Now().UTC().Add(72 * time.Hour), Status: "pending", Hash: tokenHash(token)}
		return nil
	})
	return token, e
}
func (s *Service) Resend(ctx context.Context, id string, i Identity, inviteID string) (string, string, error) {
	token, e := randomID()
	if e != nil {
		return "", "", e
	}
	var email string
	e = s.update(ctx, func(d *state) error {
		w := d.Workspaces[id]
		actor, e := manager(w, i)
		if e != nil {
			return e
		}
		v, ok := w.Invites[inviteID]
		if !ok {
			return ErrNotFound
		}
		if !canInvite(actor, v.Role) {
			return ErrForbidden
		}
		if v.Status != "pending" {
			return ErrConflict
		}
		v.Hash = tokenHash(token)
		v.ExpiresAt = time.Now().UTC().Add(72 * time.Hour)
		w.Invites[inviteID] = v
		email = v.Email
		return nil
	})
	return token, email, e
}
func (s *Service) Revoke(ctx context.Context, id string, i Identity, inviteID string) error {
	return s.update(ctx, func(d *state) error {
		w := d.Workspaces[id]
		actor, e := manager(w, i)
		if e != nil {
			return e
		}
		v, ok := w.Invites[inviteID]
		if !ok {
			return ErrNotFound
		}
		if !canInvite(actor, v.Role) {
			return ErrForbidden
		}
		v.Status = "revoked"
		v.Hash = ""
		w.Invites[inviteID] = v
		return nil
	})
}
func (s *Service) Member(ctx context.Context, id string, i Identity, memberID int64, role string) error {
	return s.update(ctx, func(d *state) error {
		w := d.Workspaces[id]
		actor, e := manager(w, i)
		if e != nil {
			return e
		}
		m, ok := w.Members[memberID]
		if !ok {
			return ErrNotFound
		}
		if m.Role == "owner" || actor != "owner" && (m.Role == "admin" || role == "admin") {
			return ErrForbidden
		}
		if role == "remove" {
			delete(w.Members, memberID)
			return nil
		}
		if !canInvite(actor, role) {
			return ErrForbidden
		}
		m.Role = role
		w.Members[memberID] = m
		return nil
	})
}
func (s *Service) Join(ctx context.Context, i Identity, token string) (Access, error) {
	if !validUser(i) || len(token) != 64 {
		return Access{}, ErrInvalid
	}
	h := tokenHash(token)
	var out Access
	err := s.update(ctx, func(d *state) error {
		for _, w := range d.Workspaces {
			for id, v := range w.Invites {
				if v.Hash != h || v.Status != "pending" {
					continue
				}
				if !time.Now().Before(v.ExpiresAt) {
					return ErrNotFound
				}
				match := false
				for _, email := range i.Emails {
					if strings.EqualFold(strings.TrimSpace(email), v.Email) {
						match = true
						break
					}
				}
				if !match {
					return ErrForbidden
				}
				if _, ok := w.Members[i.ID]; !ok {
					w.Members[i.ID] = Member{i.ID, i.Login, v.Role}
				}
				v.Status = "accepted"
				v.Hash = ""
				w.Invites[id] = v
				out, _ = access(w, i.ID)
				return nil
			}
		}
		return ErrNotFound
	})
	return out, err
}
func (s *Service) credit(ctx context.Context, id string, amount int64, key string, debit bool) error {
	if amount <= 0 || strings.TrimSpace(key) == "" {
		return ErrInvalid
	}
	return s.update(ctx, func(d *state) error {
		w := d.Workspaces[id]
		if w == nil {
			return ErrNotFound
		}
		if w.Transactions == nil {
			w.Transactions = map[string]int64{}
		}
		delta := amount
		if debit {
			delta = -amount
		}
		if old, ok := w.Transactions[key]; ok {
			if old != delta {
				return ErrConflict
			}
			return nil
		}
		if debit && w.spendable() < amount {
			return ErrInsufficientCredits
		}
		if !debit && w.Credits > math.MaxInt64-amount {
			return ErrInvalid
		}
		w.Credits += delta
		w.Transactions[key] = delta
		kind := "grant"
		if debit {
			kind = "debit"
			obs.DefaultMetrics().RecordCreditsDebited(amount)
		} else {
			if strings.HasPrefix(key, "stripe:") {
				kind = "stripe_grant"
				obs.DefaultMetrics().RecordCreditsGranted(amount)
			} else if strings.Contains(key, "refund") {
				kind = "refund"
				obs.DefaultMetrics().RecordCreditsRefunded(amount)
			} else {
				obs.DefaultMetrics().RecordCreditsGranted(amount)
			}
		}
		appendLedger(w, key, kind, delta, key, "")
		return nil
	})
}
func (s *Service) Debit(ctx context.Context, id string, amount int64, key string) error {
	return s.credit(ctx, id, amount, key, true)
}
func (s *Service) Grant(ctx context.Context, id string, amount int64, key string) error {
	return s.credit(ctx, id, amount, key, false)
}
func (s *Service) Bind(ctx context.Context, id string, repo int64) error {
	if repo <= 0 {
		return ErrInvalid
	}
	return s.update(ctx, func(d *state) error {
		if d.Workspaces[id] == nil {
			return ErrNotFound
		}
		if owner := d.Repos[repo]; owner != "" && owner != id {
			return ErrConflict
		}
		d.Repos[repo] = id
		return nil
	})
}
func (s *Service) Unbind(ctx context.Context, id string, repo int64) error {
	return s.update(ctx, func(d *state) error {
		if d.Workspaces[id] == nil {
			return ErrNotFound
		}
		if owner := d.Repos[repo]; owner != "" && owner != id {
			return ErrForbidden
		}
		if d.Repos[repo] != "" {
			if d.GrantEpochs == nil {
				d.GrantEpochs = make(map[int64]int64)
			}
			d.GrantEpochs[repo] = max(1, d.GrantEpochs[repo]) + 1
			delete(d.Repos, repo)
		}
		return nil
	})
}

// RepositoryGrant reads the binding and its generation under the same lock.
func (s *Service) RepositoryGrant(ctx context.Context, repo int64) (workspace string, epoch int64, err error) {
	err = s.read(ctx, func(d *state) error {
		workspace = d.Repos[repo]
		if workspace == "" {
			return ErrNotFound
		}
		epoch = max(1, d.GrantEpochs[repo])
		return nil
	})
	return
}

func (s *Service) WorkspaceForRepo(ctx context.Context, repo int64) (string, error) {
	var id string
	err := s.read(ctx, func(d *state) error { id = d.Repos[repo]; return nil })
	return id, err
}

// Balance returns the current balance for a workspace.
func (s *Service) Balance(ctx context.Context, id string) (int64, error) {
	var amount int64
	err := s.read(ctx, func(d *state) error {
		w := d.Workspaces[id]
		if w == nil {
			return ErrNotFound
		}
		amount = w.Credits
		return nil
	})
	return amount, err
}

// BindAndDebit atomically claims repositories and pays for their initial scans.
func (s *Service) BindAndDebit(ctx context.Context, id string, repos []int64, scans []int64, amount int64, key string) error {
	if amount < 0 || int64(len(scans)) != amount || key == "" {
		return ErrInvalid
	}
	return s.update(ctx, func(d *state) error {
		w := d.Workspaces[id]
		if w == nil {
			return ErrNotFound
		}
		if w.Transactions == nil {
			w.Transactions = map[string]int64{}
		}
		for _, repo := range repos {
			if repo <= 0 {
				return ErrInvalid
			}
			if owner := d.Repos[repo]; owner != "" && owner != id {
				return ErrConflict
			}
		}
		if old, ok := w.Transactions[key]; ok {
			if old != -amount {
				return ErrConflict
			}
			return nil
		}
		if w.ScanClaims == nil {
			w.ScanClaims = map[int64]string{}
		}
		for _, repo := range scans {
			if repo <= 0 {
				return ErrInvalid
			}
			if owner := d.Repos[repo]; owner != "" && owner != id {
				return ErrConflict
			}
			if w.ScanClaims[repo] != "" {
				return ErrConflict
			}
		}
		if w.spendable() < amount {
			return ErrInsufficientCredits
		}
		if w.ScanClaimedAt == nil {
			w.ScanClaimedAt = map[int64]time.Time{}
		}
		for _, repo := range scans {
			w.ScanClaims[repo] = key
			w.ScanClaimedAt[repo] = time.Now().UTC()
		}
		for _, repo := range repos {
			d.Repos[repo] = id
		}
		w.Credits -= amount
		w.Transactions[key] = -amount
		if amount > 0 {
			obs.DefaultMetrics().RecordCreditsDebited(amount)
			appendLedger(w, key, "debit", -amount, key, "repository initial scan")
		}
		return nil
	})
}

// FinishScan releases the claim and refunds a failed scan exactly once.
func (s *Service) FinishScan(ctx context.Context, id string, repo int64, key string, refund bool) error {
	return s.update(ctx, func(d *state) error {
		w := d.Workspaces[id]
		if w == nil {
			return ErrNotFound
		}
		if w.ScanClaims[repo] != key {
			return nil
		}
		if refund && w.Credits == math.MaxInt64 {
			return ErrInvalid
		}
		delete(w.ScanClaims, repo)
		delete(w.ScanClaimedAt, repo)
		if refund {
			w.Credits++
			if w.Transactions == nil {
				w.Transactions = map[string]int64{}
			}
			rKey := fmt.Sprintf("scan-refund:%s:%d", key, repo)
			w.Transactions[rKey] = 1
			obs.DefaultMetrics().RecordCreditsRefunded(1)
			appendLedger(w, rKey, "refund", 1, key, "failed scan automatic refund")
		}
		return nil
	})
}

func (s *Service) HasScanClaim(ctx context.Context, id string, repo int64, key string) (bool, error) {
	if s.pool == nil {
		var found bool
		err := s.read(ctx, func(d *state) error {
			w := d.Workspaces[id]
			if w == nil {
				return ErrNotFound
			}
			found = w.ScanClaims[repo] == key && key != ""
			return nil
		})
		return found, err
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx)
	var raw []byte
	if err = tx.QueryRow(ctx, `SELECT data FROM trimci_teams_state WHERE id=1 FOR UPDATE`).Scan(&raw); err != nil {
		return false, err
	}
	var d state
	if err = json.Unmarshal(raw, &d); err != nil {
		return false, err
	}
	w := d.Workspaces[id]
	if w == nil {
		return false, ErrNotFound
	}
	found := key != "" && w.ScanClaims[repo] == key
	if err = tx.Commit(ctx); err != nil {
		return false, err
	}
	return found, nil
}

// ClearOrphanScanStatus restores retryability after a delayed, already-refunded job.
func (s *Service) ClearOrphanScanStatus(ctx context.Context, id string, repo int64) error {
	if s.pool == nil {
		return nil
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var raw []byte
	if err = tx.QueryRow(ctx, `SELECT data FROM trimci_teams_state WHERE id=1 FOR UPDATE`).Scan(&raw); err != nil {
		return err
	}
	var d state
	if err = json.Unmarshal(raw, &d); err != nil {
		return err
	}
	w := d.Workspaces[id]
	if w != nil && d.Repos[repo] == id && w.ScanClaims[repo] == "" {
		if _, err = tx.Exec(ctx, `UPDATE repositories SET backfill_status='failed' WHERE id=$1 AND backfill_status='scanning'`, repo); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

// ReservePR charges a logical PR/head once and assigns its job as the sole worker.
func (s *Service) ReservePR(ctx context.Context, id, key, job string) (bool, error) {
	var process bool
	err := s.update(ctx, func(d *state) error {
		w := d.Workspaces[id]
		if w == nil {
			return ErrNotFound
		}
		if w.PRClaims == nil {
			w.PRClaims = map[string]string{}
		}
		if owner, ok := w.PRClaims[key]; ok {
			process = owner == job
			return nil
		}
		if w.spendable() < 1 {
			return ErrInsufficientCredits
		}
		w.Credits--
		w.PRClaims[key] = job
		if w.Transactions == nil {
			w.Transactions = map[string]int64{}
		}
		w.Transactions["pr-debit:"+key] = -1
		obs.DefaultMetrics().RecordCreditsDebited(1)
		appendLedger(w, "pr-debit:"+key, "debit", -1, key, "PR cost check")
		process = true
		return nil
	})
	return process, err
}
func (s *Service) FinishPR(ctx context.Context, id, key, job string, refund bool) error {
	return s.update(ctx, func(d *state) error {
		w := d.Workspaces[id]
		if w == nil {
			return ErrNotFound
		}
		if w.PRClaims[key] != job {
			return nil
		}
		if refund {
			if w.Credits == math.MaxInt64 {
				return ErrInvalid
			}
			w.Credits++
			if w.Transactions == nil {
				w.Transactions = map[string]int64{}
			}
			rKey := "pr-refund:" + key
			w.Transactions[rKey] = 1
			obs.DefaultMetrics().RecordCreditsRefunded(1)
			appendLedger(w, rKey, "refund", 1, key, "PR check automatic refund")
		}
		w.PRClaims[key] = "complete"
		return nil
	})
}

// ReconcileOrphanScans refunds old PostgreSQL claims only when no queue row for
// that specific workspace, repository and charge exists in any state. The team
// row lock serializes the refund with claim creation and the worker's check.
func (s *Service) ReconcileOrphanScans(ctx context.Context, cutoff time.Time) (int, error) {
	if s.pool == nil {
		return 0, nil
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback(ctx)
	var raw []byte
	if err = tx.QueryRow(ctx, `SELECT data FROM trimci_teams_state WHERE id=1 FOR UPDATE`).Scan(&raw); err != nil {
		return 0, err
	}
	var d state
	if err = json.Unmarshal(raw, &d); err != nil {
		return 0, err
	}
	count := 0
	changed := false
	for _, w := range d.Workspaces {
		if w.ScanClaimedAt == nil {
			w.ScanClaimedAt = map[int64]time.Time{}
		}
		for repo, key := range w.ScanClaims {
			claimedAt := w.ScanClaimedAt[repo]
			if claimedAt.IsZero() {
				w.ScanClaimedAt[repo] = time.Now().UTC()
				changed = true
				continue
			}
			if !claimedAt.Before(cutoff) {
				continue
			}
			var exists bool
			err = tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM job_queue WHERE kind='repo_backfill_and_audit' AND payload_json->>'workspace_id'=$1 AND payload_json->>'repo_id'=$2 AND payload_json->>'charge_key'=$3)`, w.ID, strconv.FormatInt(repo, 10), key).Scan(&exists)
			if err != nil {
				return 0, err
			}
			if exists {
				continue
			}
			if w.Credits == math.MaxInt64 {
				return 0, ErrInvalid
			}
			w.Credits++
			delete(w.ScanClaims, repo)
			delete(w.ScanClaimedAt, repo)
			if w.Transactions == nil {
				w.Transactions = map[string]int64{}
			}
			rKey := fmt.Sprintf("scan-refund:%s:%d", key, repo)
			w.Transactions[rKey] = 1
			obs.DefaultMetrics().RecordCreditsRefunded(1)
			appendLedger(w, rKey, "refund", 1, key, "orphan scan reconciliation refund")
			if _, err = tx.Exec(ctx, `UPDATE repositories SET backfill_status='failed' WHERE id=$1 AND backfill_status='scanning'`, repo); err != nil {
				return 0, err
			}
			count++
			changed = true
		}
	}
	if changed {
		raw, err = json.Marshal(d)
		if err != nil {
			return 0, err
		}
		if _, err = tx.Exec(ctx, `UPDATE trimci_teams_state SET data=$1 WHERE id=1`, raw); err != nil {
			return 0, err
		}
	}
	if err = tx.Commit(ctx); err != nil {
		return 0, err
	}
	return count, nil
}

// RecordStripeGrant idempotently grants credits for a verified Stripe Checkout Session and
// records the PaymentIntent attribution so future partial/full refunds or disputes reconcile accurately.
func (s *Service) RecordStripeGrant(ctx context.Context, workspaceID string, credits int64, sessionID, paymentIntentID string, amountCents int64) (duplicate bool, err error) {
	if credits <= 0 || strings.TrimSpace(sessionID) == "" || strings.TrimSpace(workspaceID) == "" {
		return false, ErrInvalid
	}
	txKey := "stripe:" + sessionID
	err = s.update(ctx, func(d *state) error {
		w := d.Workspaces[workspaceID]
		if w == nil {
			return ErrNotFound
		}
		if w.Transactions == nil {
			w.Transactions = map[string]int64{}
		}
		if d.Payments == nil {
			d.Payments = map[string]*StripePayment{}
		}
		if old, ok := w.Transactions[txKey]; ok {
			if old != credits {
				return ErrConflict
			}
			duplicate = true
			if paymentIntentID != "" {
				if p := d.Payments[paymentIntentID]; p == nil {
					now := time.Now().UTC()
					d.Payments[paymentIntentID] = &StripePayment{
						SessionID:       sessionID,
						PaymentIntentID: paymentIntentID,
						WorkspaceID:     workspaceID,
						Credits:         credits,
						AmountCents:     amountCents,
						CreatedAt:       now,
						UpdatedAt:       now,
					}
				}
			}
			return nil
		}
		if w.Credits > math.MaxInt64-credits {
			return ErrInvalid
		}
		w.Credits += credits
		w.Transactions[txKey] = credits
		obs.DefaultMetrics().RecordCreditsGranted(credits)
		appendLedger(w, txKey, "stripe_grant", credits, sessionID, "Stripe checkout credit pack")

		now := time.Now().UTC()
		rec := &StripePayment{
			SessionID:       sessionID,
			PaymentIntentID: paymentIntentID,
			WorkspaceID:     workspaceID,
			Credits:         credits,
			AmountCents:     amountCents,
			CreatedAt:       now,
			UpdatedAt:       now,
		}
		payKey := paymentIntentID
		if payKey == "" {
			payKey = sessionID
		}
		d.Payments[payKey] = rec
		return nil
	})
	return duplicate, err
}

// RefundStripePayment idempotently reconciles a Stripe charge.refunded (full or partial) or
// charge.dispute.created event against the attributed workspace's credit balance and ledger.
func (s *Service) RefundStripePayment(ctx context.Context, paymentIntentID, chargeID, eventKey string, refundedCents, totalCents int64, workspaceHint string, creditsHint int64, isDispute bool) (RefundOutcome, error) {
	if strings.TrimSpace(eventKey) == "" {
		return RefundOutcome{}, ErrInvalid
	}
	var out RefundOutcome
	err := s.update(ctx, func(d *state) error {
		if d.Payments == nil {
			d.Payments = map[string]*StripePayment{}
		}
		var rec *StripePayment
		if paymentIntentID != "" {
			rec = d.Payments[paymentIntentID]
		}
		if rec == nil && chargeID != "" {
			for _, candidate := range d.Payments {
				if candidate.ChargeID == chargeID {
					rec = candidate
					break
				}
			}
		}
		if rec == nil {
			if workspaceHint == "" || creditsHint <= 0 {
				return ErrNotFound
			}
			now := time.Now().UTC()
			rec = &StripePayment{
				PaymentIntentID: paymentIntentID,
				ChargeID:        chargeID,
				WorkspaceID:     workspaceHint,
				Credits:         creditsHint,
				AmountCents:     totalCents,
				CreatedAt:       now,
				UpdatedAt:       now,
			}
			key := paymentIntentID
			if key == "" {
				key = chargeID
			}
			if key == "" {
				key = eventKey
			}
			d.Payments[key] = rec
		}
		if chargeID != "" && rec.ChargeID == "" {
			rec.ChargeID = chargeID
		}
		if totalCents > 0 && rec.AmountCents <= 0 {
			rec.AmountCents = totalCents
		}

		w := d.Workspaces[rec.WorkspaceID]
		if w == nil {
			return ErrNotFound
		}
		if w.Transactions == nil {
			w.Transactions = map[string]int64{}
		}
		out.WorkspaceID = w.ID

		prefix := "stripe-refund:"
		kind := "stripe_refund"
		note := "Stripe charge refund"
		if isDispute {
			prefix = "stripe-dispute:"
			kind = "stripe_dispute"
			note = "Stripe charge dispute clawback"
		}
		txKey := prefix + eventKey
		if _, exists := w.Transactions[txKey]; exists {
			out.Duplicate = true
			return nil
		}

		effectiveTotal := rec.AmountCents
		if totalCents > 0 {
			effectiveTotal = totalCents
		}
		targetRefundedCredits := rec.Credits
		if !isDispute && effectiveTotal > 0 && refundedCents >= 0 && refundedCents < effectiveTotal {
			targetRefundedCredits = ceilProportionalCredits(rec.Credits, refundedCents, effectiveTotal)
		}
		if !isDispute && refundedCents <= 0 && effectiveTotal > 0 {
			targetRefundedCredits = 0
		}

		incremental := targetRefundedCredits - rec.RefundedCredits
		if incremental <= 0 {
			w.Transactions[txKey] = 0
			out.Duplicate = true
			return nil
		}

		deducted := incremental
		unrecovered := int64(0)
		if w.Credits < deducted {
			unrecovered = deducted - w.Credits
			deducted = w.Credits
		}
		w.Credits -= deducted
		w.Transactions[txKey] = -deducted

		if refundedCents > rec.RefundedCents {
			rec.RefundedCents = refundedCents
		}
		rec.RefundedCredits += incremental
		rec.UnrecoveredCredits += unrecovered
		if isDispute {
			rec.Disputed = true
		}
		rec.UpdatedAt = time.Now().UTC()

		if unrecovered > 0 {
			note = fmt.Sprintf("%s (requested=%d, deducted=%d, unrecovered=%d)", note, incremental, deducted, unrecovered)
		}
		ref := paymentIntentID
		if ref == "" {
			ref = chargeID
		}
		appendLedger(w, txKey, kind, -deducted, ref, note)
		if deducted > 0 {
			obs.DefaultMetrics().RecordCreditsRefunded(deducted)
		}
		out.CreditsDeducted = deducted
		out.UnrecoveredCredits = unrecovered
		return nil
	})
	return out, err
}

// Ledger returns the chronological credit audit trail and current balance for a workspace.
func (s *Service) Ledger(ctx context.Context, workspaceID string) ([]CreditEntry, int64, error) {
	var entries []CreditEntry
	var balance int64
	err := s.read(ctx, func(d *state) error {
		w := d.Workspaces[workspaceID]
		if w == nil {
			return ErrNotFound
		}
		balance = w.Credits
		if len(w.Ledger) == 0 && w.Credits != 0 {
			entries = []CreditEntry{{
				Key:          "opening_balance:" + w.ID,
				Kind:         "opening_balance",
				Delta:        w.Credits,
				BalanceAfter: w.Credits,
				Ref:          w.ID,
				Note:         "migrated pre-ledger workspace balance",
			}}
			return nil
		}
		entries = make([]CreditEntry, len(w.Ledger))
		copy(entries, w.Ledger)
		return nil
	})
	return entries, balance, err
}

// VerifyAccounting validates that the sum of all ledger deltas equals the workspace's live balance.
func (s *Service) VerifyAccounting(ctx context.Context, workspaceID string) (balance int64, ledgerSum int64, balanced bool, err error) {
	err = s.read(ctx, func(d *state) error {
		w := d.Workspaces[workspaceID]
		if w == nil {
			return ErrNotFound
		}
		balance = w.Credits
		if len(w.Ledger) == 0 && w.Credits != 0 {
			ledgerSum = w.Credits
			balanced = true
			return nil
		}
		for _, e := range w.Ledger {
			ledgerSum += e.Delta
		}
		balanced = balance == ledgerSum
		return nil
	})
	return balance, ledgerSum, balanced, err
}
