package domain

import "time"

// ConcurrencyReplay describes observed overlapping work and an optional
// immediate-stop simulation. No monthly extrapolation is made from this sample.
type ConcurrencyReplay struct {
	// ObservedJobNames is transient input to the safety review; it is never persisted or exposed.
	ObservedJobNames []string  `json:"-"`
	HistoryChecked   bool      `json:"history_checked,omitempty"`
	EligibleRuns     int       `json:"eligible_runs"`
	Overlaps         int       `json:"overlaps"`
	Seconds          int       `json:"seconds"`
	RoundedMinutes   *int      `json:"rounded_minutes,omitempty"`
	ReviewReason     string    `json:"review_reason,omitempty"`
	Pairs            []Overlap `json:"pairs,omitempty"`
}

type Overlap struct {
	PR          int       `json:"pr"`
	OlderID     int64     `json:"older_id"`
	NewerID     int64     `json:"newer_id"`
	CreatedAt   time.Time `json:"created_at"`
	ReplacedAt  time.Time `json:"replaced_at"`
	CompletedAt time.Time `json:"completed_at"`
	Jobs        int       `json:"jobs"`
	Seconds     int       `json:"seconds"`
	// Keep the largest affected jobs for inspection. Totals include all jobs.
	Examples []OverlapJob `json:"examples"`
}

type OverlapJob struct {
	ID          int64     `json:"id"`
	StartedAt   time.Time `json:"started_at"`
	CompletedAt time.Time `json:"completed_at"`
	Seconds     int       `json:"seconds"`
}
