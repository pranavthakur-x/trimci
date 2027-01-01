package scans

import (
	"context"
	"sort"
	"sync"
	"time"
)

type entry struct {
	Scan
	key   string
	lease time.Time
}

type Memory struct {
	mu   sync.Mutex
	rows map[string]entry
}

func (m *Memory) Admit(_ context.Context, s Scan, key string) (Scan, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.rows == nil {
		m.rows = make(map[string]entry)
	}
	active := 0
	for id, r := range m.rows {
		if time.Since(r.Created) > 24*time.Hour {
			delete(m.rows, id)
			continue
		}
		if r.Workspace != s.Workspace {
			continue
		}
		if r.Actor == s.Actor && r.key == key {
			if r.Repository != s.Repository || r.AutoGoal != s.AutoGoal {
				return Scan{}, ErrConflict
			}
			return r.Scan, nil
		}
		if r.State == Queued || r.State == Running {
			active++
		}
	}
	if active >= 3 || len(m.rows) >= 1000 {
		return Scan{}, ErrBusy
	}
	m.rows[s.ID] = entry{Scan: s, key: key}
	return s, nil
}

func (m *Memory) Claim(_ context.Context) (Scan, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var next entry
	for _, r := range m.rows {
		if time.Since(r.Created) >= 24*time.Hour || r.State == Queued && r.RetryAt != nil && time.Now().Before(*r.RetryAt) {
			continue
		}
		if r.State != Queued && !(r.State == Running && time.Now().After(r.lease)) {
			continue
		}
		if next.ID == "" || r.Created.Before(next.Created) {
			next = r
		}
	}
	if next.ID == "" {
		return Scan{}, ErrMissing
	}
	next.Generation++
	next.State = Running
	next.lease = time.Now().Add(3 * time.Minute)
	m.rows[next.ID] = next
	return next.Scan, nil
}

func (m *Memory) Save(_ context.Context, s Scan) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	r := m.rows[s.ID]
	if r.State != Running || r.Generation != s.Generation || r.Workspace != s.Workspace || time.Now().After(r.lease) {
		return ErrLease
	}
	r.Scan = s
	m.rows[s.ID] = r
	return nil
}

func (m *Memory) Get(_ context.Context, w, id string) (Scan, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.rows[id]
	if !ok || r.Workspace != w || time.Since(r.Created) > 24*time.Hour {
		return Scan{}, ErrMissing
	}
	return r.Scan, nil
}

func (m *Memory) List(_ context.Context, w string) ([]Scan, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	result := []Scan{}
	for _, r := range m.rows {
		if r.Workspace == w && time.Since(r.Created) < 24*time.Hour {
			s := r.Scan
			s.Progress = Progress{}
			result = append(result, s)
		}
	}
	sort.Slice(result, func(i, j int) bool { return result[i].Created.After(result[j].Created) })
	return result[:min(10, len(result))], nil
}

func (m *Memory) Cancel(_ context.Context, w, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.rows[id]
	if !ok || r.Workspace != w {
		return ErrMissing
	}
	if r.State == Running || r.State == Queued {
		r.State = Cancelled
		r.Progress = Progress{}
		m.rows[id] = r
	}
	return nil
}

func (m *Memory) Verify(_ context.Context, s Scan, verified time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.rows[s.ID]
	if !ok || r.Workspace != s.Workspace || (r.State != Partial && r.State != Complete) || !r.Verified.Equal(s.Verified) || time.Since(r.Created) >= 24*time.Hour {
		return ErrMissing
	}
	r.Verified = verified
	if verified.IsZero() {
		r.State = Failed
		r.Progress = Progress{Message: "Public repository access was lost."}
	}
	m.rows[s.ID] = r
	return nil
}
