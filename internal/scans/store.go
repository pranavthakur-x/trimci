// Package scans keeps public observations isolated from installed repository state.
package scans

import (
	"context"
	"errors"
	"time"

	"github.com/trimci/trimci/internal/investigation/evidence"
	"github.com/trimci/trimci/internal/obs"
)

var (
	ErrConflict = errors.New("request key already used for another repository")
	ErrMissing  = errors.New("scan unavailable")
	ErrLease    = errors.New("scan no longer owned")
	ErrBusy     = errors.New("too many active scans")
)

type State string

const (
	Queued    State = "queued"
	Running   State = "running"
	Partial   State = "partial"
	Complete  State = "complete"
	Failed    State = "failed"
	Cancelled State = "cancelled"
)

type Workflow struct {
	ReusableCalls *int                              `json:"reusable_calls,omitempty"`
	Dependencies  []Dependency                      `json:"dependencies,omitempty"`
	ID            int64                             `json:"workflow_id,string"`
	Jobs          []evidence.JobRow                 `json:"jobs,omitempty"`
	Checks        []string                          `json:"checks,omitempty"`
	Path          string                            `json:"path"`
	Reports       map[evidence.Goal]evidence.Report `json:"reports"`
}

type Dependency struct {
	Name     string `json:"name"`
	Ref      string `json:"ref"`
	Pinned   bool   `json:"pinned"`
	Inherits bool   `json:"inherits"`
}

type Progress struct {
	RetryAt      *time.Time        `json:"retry_at,omitempty"`
	Resume       *evidence.Attempt `json:"-"`
	RepositoryID int64             `json:"repository_id,string"`
	Verified     time.Time         `json:"verified_at"`
	Stage        string            `json:"stage"`
	Message      string            `json:"message,omitempty"`
	Attempts     int               `json:"attempts"`
	Discovered   int               `json:"discovered"`
	Workflows    []Workflow        `json:"workflows,omitempty"`
}

type Scan struct {
	AutoGoal   evidence.Goal `json:"auto_goal,omitempty"`
	AutoState  string        `json:"auto_state,omitempty"`
	ID         string        `json:"scan_id"`
	Repository string        `json:"repository"`
	State      State         `json:"state"`
	Created    time.Time     `json:"created_at"`
	Workspace  string        `json:"-"`
	Actor      int64         `json:"-"`
	Generation int           `json:"-"`
	Progress
}

func New(workspace string, actor int64, repo string) Scan {
	return Scan{ID: obs.NewID("scn"), Repository: repo, Workspace: workspace, Actor: actor, Created: time.Now().UTC(), State: Queued}
}

type Store interface {
	ClaimAI(context.Context) (Scan, error)
	FinishAI(context.Context, Scan, string) error
	Admit(context.Context, Scan, string) (Scan, error)
	Claim(context.Context) (Scan, error)
	Save(context.Context, Scan) error
	Get(ctx context.Context, workspace, id string) (Scan, error)
	List(ctx context.Context, workspace string) ([]Scan, error)
	Verify(context.Context, Scan, time.Time) error
	Cancel(ctx context.Context, workspace, id string) error
}
