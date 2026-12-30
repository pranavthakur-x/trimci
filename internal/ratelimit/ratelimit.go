package ratelimit

import (
	"sync"
	"time"
)

// DefaultBackgroundReserve keeps 400 GitHub REST requests/hour reserved for live user/PR actions
// so background 14-day backfills and log samplers never starve interactive operations.
const DefaultBackgroundReserve = 400

type bucket struct {
	remaining  int
	resetAt    time.Time
	blockedTil time.Time // populated when HTTP 429 / 403 secondary Retry-After fires
}

// Tracker maintains thread-safe per-installation GitHub API primary & secondary rate-limit state.
type Tracker struct {
	mu      sync.RWMutex
	reserve int
	buckets map[int64]*bucket
}

// NewTracker constructs a rate-limit Tracker with the given background safety reserve.
func NewTracker(backgroundReserve int) *Tracker {
	if backgroundReserve <= 0 {
		backgroundReserve = DefaultBackgroundReserve
	}
	return &Tracker{
		reserve: backgroundReserve,
		buckets: make(map[int64]*bucket),
	}
}

// UpdateFromGitHubHeaders records `x-ratelimit-remaining` and `x-ratelimit-reset` from an API response.
func (t *Tracker) UpdateFromGitHubHeaders(installationID int64, remaining int, resetAt time.Time) {
	t.mu.Lock()
	defer t.mu.Unlock()

	b := t.getOrCreate(installationID)
	b.remaining = remaining
	b.resetAt = resetAt
}

// RecordSecondaryAbuseCooldown enforces GitHub's HTTP 429 / 403 secondary abuse `Retry-After` window.
func (t *Tracker) RecordSecondaryAbuseCooldown(installationID int64, retryAfter time.Duration, now time.Time) {
	if retryAfter <= 0 {
		retryAfter = 60 * time.Second
	}
	t.mu.Lock()
	defer t.mu.Unlock()

	b := t.getOrCreate(installationID)
	until := now.Add(retryAfter)
	if until.After(b.blockedTil) {
		b.blockedTil = until
	}
}

// AllowBackgroundWork checks whether a non-urgent background task (backfill or log sample) may run now.
// Returns (true, 0) when allowed, or (false, waitDuration) when throttled.
func (t *Tracker) AllowBackgroundWork(installationID int64, now time.Time) (allowed bool, retryAfter time.Duration) {
	t.mu.RLock()
	defer t.mu.RUnlock()

	b, exists := t.buckets[installationID]
	if !exists {
		return true, 0
	}
	if now.Before(b.blockedTil) {
		return false, b.blockedTil.Sub(now)
	}
	if !b.resetAt.IsZero() && now.Before(b.resetAt) && b.remaining < t.reserve {
		return false, b.resetAt.Sub(now)
	}
	return true, 0
}

// AllowCriticalWork checks whether live PR creation / promotion / checkbox updates may run now.
func (t *Tracker) AllowCriticalWork(installationID int64, now time.Time) (allowed bool, retryAfter time.Duration) {
	t.mu.RLock()
	defer t.mu.RUnlock()

	b, exists := t.buckets[installationID]
	if !exists {
		return true, 0
	}
	if now.Before(b.blockedTil) {
		return false, b.blockedTil.Sub(now)
	}
	if !b.resetAt.IsZero() && now.Before(b.resetAt) && b.remaining <= 5 {
		return false, b.resetAt.Sub(now)
	}
	return true, 0
}

func (t *Tracker) getOrCreate(installationID int64) *bucket {
	b := t.buckets[installationID]
	if b == nil {
		b = &bucket{remaining: 5000}
		t.buckets[installationID] = b
	}
	return b
}
