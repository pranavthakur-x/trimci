// Package evidence evaluates bounded, immutable workflow facts without network,
// billing or model dependencies. Only Report and Workflow are public HTTP DTOs.
package evidence

import (
	"crypto/sha256"
	"encoding/hex"
	"strconv"
	"time"
)

const (
	MaxDays        = 14
	MaxAttempts    = 200
	MaxJobs        = 20000
	MaxSourceBytes = 256 << 10
	Version        = "ci-evidence-v1"
)

type Goal string

const (
	Feedback Goal = "feedback"
	Compute  Goal = "compute"
	Failure  Goal = "failure"
)

func (g Goal) IsValid() bool { return g == Feedback || g == Compute || g == Failure }

type Origin string

const (
	Same     Origin = "same"
	External Origin = "external"
	Unknown  Origin = "unknown"
)

type Collection string

const (
	Legacy      Collection = "unknown"
	Partial     Collection = "partial"
	Complete    Collection = "complete"
	Conflicting Collection = "conflict"
)

type Scope struct {
	Workspace                                     string
	RepoID, InstallationID, GrantEpoch, RepoEpoch int64
}

func (s Scope) Valid() bool {
	return s.Workspace != "" && s.RepoID > 0 && s.InstallationID > 0 && s.GrantEpoch > 0 && s.RepoEpoch > 0
}

type Window struct {
	WorkflowID int64
	Start, End time.Time
}

func (w Window) Valid() bool {
	return w.WorkflowID > 0 && !w.Start.IsZero() && w.Start.Before(w.End) && w.End.Sub(w.Start) <= MaxDays*24*time.Hour
}

type Workflow struct {
	ID   string `json:"id"`
	Path string `json:"path"`
}
type Snapshot struct {
	Window      Window
	Attempts    []Attempt
	CurrentBlob string
	Truncated   bool
}

type Key struct {
	Run    int64
	Number int
}
type RuntimeCall struct{ Target, Commit string }

type Attempt struct {
	References []RuntimeCall `json:",omitempty"`
	Key
	WorkflowID                    int64
	Created, Boundary             time.Time
	Origin                        Origin
	Event, Result, Status, Change string
	Collection                    Collection
	Expected                      *int
	Pages                         []Page
	Definition                    *Definition
	Jobs                          []Job
}
type Page struct {
	Number, Next, Count int
	Digest              string
}
type Job struct {
	ID                  int64
	Status, Result      string
	Start, End, Created time.Time
	// Only digests of runner labels and display names are retained.
	NameKey, Runner string
	Assigned        bool
	Steps           []Step
}
type Step struct {
	Number       int
	Role, Result string
	Seconds      int64
}

func Digest(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

func decimal(id int64) string { return strconv.FormatInt(id, 10) }

type Report struct {
	Schema        string      `json:"schema"`
	SnapshotID    string      `json:"snapshot_id"`
	Goal          Goal        `json:"goal"`
	State         string      `json:"state"`
	AsOf          time.Time   `json:"as_of"`
	Start         time.Time   `json:"window_start"`
	WorkflowID    string      `json:"workflow_id"`
	Coverage      Coverage    `json:"coverage"`
	Endpoint      *Endpoint   `json:"endpoint,omitempty"`
	Candidate     *Candidate  `json:"candidate,omitempty"`
	Alternatives  []Candidate `json:"alternatives,omitempty"`
	Executions    []Execution `json:"executions"`
	Next          string      `json:"next_measurement"`
	Reason        string      `json:"missing_reason,omitempty"`
	NetSavings    *float64    `json:"net_savings_usd"`
	WriteEligible bool        `json:"write_eligible"`
}

type Coverage struct {
	Runs            int                         `json:"selected_runs"`
	Attempts        int                         `json:"attempts"`
	Trusted         int                         `json:"trusted_attempts"`
	JobRows         int                         `json:"job_rows"`
	Matrix          int                         `json:"matrix_rows"`
	Unresolved      int                         `json:"unresolved"`
	Duplicates      int                         `json:"duplicates"`
	MissingAttempts int                         `json:"missing_attempts"`
	MissingPages    int                         `json:"incomplete_attempts"`
	UnknownPages    int                         `json:"unknown_attempts"`
	Resolved        int                         `json:"resolved_attempts"`
	UnknownRunner   int                         `json:"unknown_runner_jobs"`
	TimingIssues    int                         `json:"timing_issues"`
	Truncated       bool                        `json:"truncated"`
	WindowComplete  bool                        `json:"window_complete"`
	Governance      string                      `json:"governance"`
	Rates           string                      `json:"rates"`
	Classes         map[Class]Bucket            `json:"classes"`
	Origins         map[Origin]map[Class]Bucket `json:"origins"`
	Diagnostics     map[string]int              `json:"diagnostics"`
}
type Bucket struct {
	Count   int   `json:"count"`
	Seconds int64 `json:"seconds"`
}
type Endpoint struct {
	Kind  string `json:"kind"`
	Label string `json:"label"`
}
type Execution struct {
	RunID      string     `json:"run_id"`
	Attempt    int        `json:"attempt"`
	Result     string     `json:"result"`
	Span       *int64     `json:"span_seconds,omitempty"`
	Observed   int64      `json:"observed_seconds"`
	Jobs       int        `json:"jobs"`
	Collection Collection `json:"collection"`
}
type Citation struct {
	RunID       string `json:"run_id"`
	Attempt     int    `json:"attempt"`
	JobID       string `json:"job_id"`
	Step        int    `json:"step,omitempty"`
	Seconds     int64  `json:"seconds"`
	StepSeconds *int64 `json:"step_seconds,omitempty"`
	Effect      *int64 `json:"effect_seconds,omitempty"`
}
type Candidate struct {
	Target       string     `json:"target"`
	Outcome      string     `json:"outcome,omitempty"`
	Event        string     `json:"event"`
	Revision     string     `json:"definition"`
	Endpoint     string     `json:"endpoint,omitempty"`
	Samples      int        `json:"samples"`
	LastInput    int        `json:"last_input_runs,omitempty"`
	Observed     int64      `json:"observed_seconds"`
	Scenario     *Scenario  `json:"scenario,omitempty"`
	Recovered    int        `json:"recovered_changes,omitempty"`
	FirstFailure *float64   `json:"median_first_failure_seconds,omitempty"`
	Evidence     []Citation `json:"evidence"`
}
type Scenario struct {
	Kind   string  `json:"kind"`
	Input  int64   `json:"input_seconds"`
	Median float64 `json:"median_effect_seconds"`
	Zeros  int     `json:"zero_effect_runs"`
}
