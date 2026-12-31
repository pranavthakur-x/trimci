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
	"net/mail"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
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
type workspace struct {
	ID            string
	Name          string
	Credits       int64
	Members       map[int64]Member
	Invites       map[string]Invite
	Transactions  map[string]int64
	ScanClaims    map[int64]string
	ScanClaimedAt map[int64]time.Time
	PRClaims      map[string]string
}
type state struct {
	Workspaces map[string]*workspace
	Repos      map[int64]string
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
	s := &Service{data: state{Workspaces: map[string]*workspace{}, Repos: map[int64]string{}}, initial: n}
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
		if debit && w.Credits < amount {
			return ErrInsufficientCredits
		}
		if !debit && w.Credits > math.MaxInt64-amount {
			return ErrInvalid
		}
		w.Credits += delta
		w.Transactions[key] = delta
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
		delete(d.Repos, repo)
		return nil
	})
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
		if w.Credits < amount {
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
			w.Transactions[fmt.Sprintf("scan-refund:%s:%d", key, repo)] = 1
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
		if w.Credits < 1 {
			return ErrInsufficientCredits
		}
		w.Credits--
		w.PRClaims[key] = job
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
			w.Transactions[fmt.Sprintf("scan-refund:%s:%d", key, repo)] = 1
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
