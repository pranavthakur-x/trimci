package web

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/trimci/trimci/internal/obs"
)

// SessionStore persists encrypted OAuth session records across server restarts and horizontal replicas.
type SessionStore interface {
	PutSession(ctx context.Context, sid, login string, ciphertext []byte, expiresAt time.Time) error
	GetSession(ctx context.Context, sid string) (login string, ciphertext []byte, expiresAt time.Time, ok bool, err error)
	DeleteSession(ctx context.Context, sid string) error
	PruneExpiredSessions(ctx context.Context, now time.Time) (int64, error)
}

// PostgresSessionStore persists AES-256-GCM encrypted OAuth tokens in the trimci_sessions table.
type PostgresSessionStore struct {
	pool *pgxpool.Pool
}

// NewPostgresSessionStore creates a Postgres-backed persistent session store.
func NewPostgresSessionStore(pool *pgxpool.Pool) *PostgresSessionStore {
	if pool == nil {
		return nil
	}
	return &PostgresSessionStore{pool: pool}
}

func (p *PostgresSessionStore) PutSession(ctx context.Context, sid, login string, ciphertext []byte, expiresAt time.Time) error {
	_, err := p.pool.Exec(ctx, `
		INSERT INTO trimci_sessions (sid, login, token_ciphertext, expires_at, updated_at)
		VALUES ($1, $2, $3, $4, now())
		ON CONFLICT (sid) DO UPDATE SET
			login = EXCLUDED.login,
			token_ciphertext = EXCLUDED.token_ciphertext,
			expires_at = EXCLUDED.expires_at,
			updated_at = now()
	`, sid, login, ciphertext, expiresAt.UTC())
	return err
}

func (p *PostgresSessionStore) GetSession(ctx context.Context, sid string) (string, []byte, time.Time, bool, error) {
	var login string
	var ciphertext []byte
	var expiresAt time.Time
	err := p.pool.QueryRow(ctx, `
		SELECT login, token_ciphertext, expires_at
		FROM trimci_sessions
		WHERE sid = $1
	`, sid).Scan(&login, &ciphertext, &expiresAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return "", nil, time.Time{}, false, nil
		}
		return "", nil, time.Time{}, false, err
	}
	return login, ciphertext, expiresAt, true, nil
}

func (p *PostgresSessionStore) DeleteSession(ctx context.Context, sid string) error {
	_, err := p.pool.Exec(ctx, `DELETE FROM trimci_sessions WHERE sid = $1`, sid)
	return err
}

func (p *PostgresSessionStore) PruneExpiredSessions(ctx context.Context, now time.Time) (int64, error) {
	tag, err := p.pool.Exec(ctx, `DELETE FROM trimci_sessions WHERE expires_at <= $1`, now.UTC())
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

// MemorySessionStore is an encrypted in-memory SessionStore used in tests to simulate
// server restarts sharing a persistent session backend.
type MemorySessionStore struct {
	mu   sync.RWMutex
	rows map[string]memorySessionRow
}

type memorySessionRow struct {
	login      string
	ciphertext []byte
	expiresAt  time.Time
}

// NewMemorySessionStore constructs a shared in-memory SessionStore.
func NewMemorySessionStore() *MemorySessionStore {
	return &MemorySessionStore{rows: make(map[string]memorySessionRow)}
}

func (m *MemorySessionStore) PutSession(_ context.Context, sid, login string, ciphertext []byte, expiresAt time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	cp := make([]byte, len(ciphertext))
	copy(cp, ciphertext)
	m.rows[sid] = memorySessionRow{login: login, ciphertext: cp, expiresAt: expiresAt.UTC()}
	return nil
}

func (m *MemorySessionStore) GetSession(_ context.Context, sid string) (string, []byte, time.Time, bool, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	row, ok := m.rows[sid]
	if !ok {
		return "", nil, time.Time{}, false, nil
	}
	cp := make([]byte, len(row.ciphertext))
	copy(cp, row.ciphertext)
	return row.login, cp, row.expiresAt, true, nil
}

func (m *MemorySessionStore) DeleteSession(_ context.Context, sid string) error {
	m.mu.Lock()
	delete(m.rows, sid)
	m.mu.Unlock()
	return nil
}

func (m *MemorySessionStore) PruneExpiredSessions(_ context.Context, now time.Time) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var n int64
	for sid, row := range m.rows {
		if !now.UTC().Before(row.expiresAt) {
			delete(m.rows, sid)
			n++
		}
	}
	return n, nil
}

func deriveSessionCipherKey(secret []byte) []byte {
	sum := sha256.Sum256(append([]byte("trimci-session-token-v1:"), secret...))
	return sum[:]
}

func encryptSessionToken(secret []byte, sid, login, plaintext string) ([]byte, error) {
	if len(secret) == 0 {
		return nil, errors.New("missing session secret")
	}
	block, err := aes.NewCipher(deriveSessionCipherKey(secret))
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, err
	}
	aad := []byte(sid + ":" + strings.ToLower(strings.TrimSpace(login)))
	return gcm.Seal(nonce, nonce, []byte(plaintext), aad), nil
}

func decryptSessionToken(secret []byte, sid, login string, ciphertext []byte) (string, error) {
	if len(secret) == 0 {
		return "", errors.New("missing session secret")
	}
	block, err := aes.NewCipher(deriveSessionCipherKey(secret))
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	if len(ciphertext) < gcm.NonceSize() {
		return "", errors.New("truncated session ciphertext")
	}
	nonce, sealed := ciphertext[:gcm.NonceSize()], ciphertext[gcm.NonceSize():]
	aad := []byte(sid + ":" + strings.ToLower(strings.TrimSpace(login)))
	plain, err := gcm.Open(nil, nonce, sealed, aad)
	if err != nil {
		return "", err
	}
	return string(plain), nil
}

// PruneExpiredSessions removes expired OAuth sessions from both memory and the persistent session store.
func (s *Server) PruneExpiredSessions(ctx context.Context) int64 {
	now := time.Now().UTC()
	var removed int64

	s.tokenMu.Lock()
	for k, v := range s.userTokens {
		if now.After(v.ExpiresAt) {
			delete(s.userTokens, k)
			removed++
		}
	}
	active := int64(len(s.userTokens))
	s.tokenMu.Unlock()

	if s.metrics != nil {
		s.metrics.SetActiveSessions(active)
	}
	if s.sessionStore != nil {
		if dbRemoved, err := s.sessionStore.PruneExpiredSessions(ctx, now); err == nil {
			removed += dbRemoved
		}
	}
	return removed
}

func (s *Server) persistUserToken(sid, login, token string, expiresAt time.Time) {
	if s.sessionStore == nil {
		return
	}
	secret := s.sessionSecret()
	if len(secret) == 0 {
		return
	}
	ct, err := encryptSessionToken(secret, sid, login, token)
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := s.sessionStore.PutSession(ctx, sid, login, ct, expiresAt); err != nil {
		obs.Logger(ctx).Warn("failed persisting encrypted session", "error", err.Error())
	}
}

func (s *Server) deletePersistedUserToken(sid string) {
	if s.sessionStore == nil || sid == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_ = s.sessionStore.DeleteSession(ctx, sid)
}

func (s *Server) loadPersistedUserToken(user sessionUser) string {
	if s.sessionStore == nil || user.SID == "" {
		return ""
	}
	secret := s.sessionSecret()
	if len(secret) == 0 {
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	login, ct, expiresAt, ok, err := s.sessionStore.GetSession(ctx, user.SID)
	if err != nil || !ok {
		return ""
	}
	now := time.Now().UTC()
	if now.After(expiresAt) || !strings.EqualFold(login, user.Login) {
		if now.After(expiresAt) {
			_ = s.sessionStore.DeleteSession(ctx, user.SID)
		}
		return ""
	}
	token, err := decryptSessionToken(secret, user.SID, login, ct)
	if err != nil || token == "" {
		return ""
	}
	s.tokenMu.Lock()
	s.userTokens[user.SID] = storedUserToken{
		Token:     token,
		Login:     login,
		ExpiresAt: expiresAt,
	}
	active := int64(len(s.userTokens))
	s.tokenMu.Unlock()
	if s.metrics != nil {
		s.metrics.SetActiveSessions(active)
	}
	return token
}
