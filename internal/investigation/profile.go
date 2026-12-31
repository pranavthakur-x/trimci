package investigation

import (
	"cmp"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/trimci/trimci/internal/domain"
	"github.com/trimci/trimci/internal/pricing"
)

// StepProfile is built only for the authenticated, read-only investigation.
// The UI receives bounded examples, never the raw job steps or script bodies.
type StepProfile struct {
	Runs  int         `json:"runs"`
	Jobs  int         `json:"jobs"`
	From  *time.Time  `json:"from,omitempty"`
	To    *time.Time  `json:"to,omitempty"`
	Steps []StepStats `json:"steps"`
}

type StepStats struct {
	Workflow     string            `json:"workflow"`
	Job          string            `json:"job"`
	Event        string            `json:"event"`
	Runner       string            `json:"runner"`
	Number       int               `json:"number"`
	Name         string            `json:"name"`
	Count        int               `json:"count"`
	TotalSeconds int               `json:"total_seconds"`
	JobSeconds   int               `json:"job_seconds"`
	Share        float64           `json:"share"`
	Median       *float64          `json:"median_seconds,omitempty"`
	Samples      []StepMeasurement `json:"samples"`
}
type StepMeasurement struct {
	RunID      int64     `json:"run_id"`
	JobID      int64     `json:"job_id"`
	At         time.Time `json:"at"`
	Seconds    int       `json:"seconds"`
	JobSeconds int       `json:"job_seconds"`
}

type sampleGroup struct {
	row     StepStats
	seconds []int
}

var labelText = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9 /():._-]{0,69}$`)
var hosted = regexp.MustCompile(`^(ubuntu|macos|windows)-(latest|[0-9.]+)(-[a-z0-9-]+)?$`)

// GitHub auto-generates "Run <script>" labels. Only show explicitly named,
// scrubbed steps or fixed, known command names without arbitrary arguments.
func displayStep(e entry, s domain.JobStep) string {
	switch strings.TrimPrefix(s.Name, "Run ") {
	case "Set up job", "Complete job", "npm ci", "npm test", "go test ./...", "pytest", "cargo test", "pnpm install", "yarn install":
		return strings.TrimPrefix(s.Name, "Run ")
	}
	if name, _, ok := strings.Cut(strings.TrimPrefix(s.Name, "Run "), "@"); ok && strings.HasPrefix(s.Name, "Run ") {
		switch name {
		case "actions/checkout", "actions/setup-node", "actions/setup-go", "actions/setup-python", "actions/cache", "actions/upload-artifact":
			return name
		}
	}
	if labelText.MatchString(s.Name) && safe(s.Name, 70) && !strings.HasPrefix(s.Name, "Run ") {
		for _, step := range e.parsed.Workflow.Jobs[e.summary.ID].Steps {
			if step != nil && step.Name != nil && step.Name.Value == s.Name {
				return s.Name
			}
		}
	}
	return fmt.Sprintf("Step %d", s.Number)
}

// Exclude ambiguous aliases, including collisions between a display name and
// another job's ID. Matrix display names cannot reliably identify their axes.
func jobAliases(entries map[string]entry) map[string]entry {
	byName := map[string]entry{}
	for _, e := range entries {
		for _, alias := range []string{e.summary.ID, e.summary.Name} {
			k := e.file.Path + "\x00" + alias
			if prev, exists := byName[k]; exists && prev.summary.ID != e.summary.ID {
				byName[k] = entry{}
			} else {
				byName[k] = e
			}
		}
	}
	return byName
}

func buildProfile(in Input, entries map[string]entry) *StepProfile {
	p := &StepProfile{Steps: []StepStats{}}
	aliases := jobAliases(entries)
	from := in.ProfileAt.Add(-14 * 24 * time.Hour)
	runs := map[int64]domain.WorkflowRun{}
	paths := map[int64]string{}
	for _, f := range in.Files {
		if f.GitHubWorkflowID > 0 {
			paths[f.GitHubWorkflowID] = f.Path
		}
	}
	for _, r := range in.Runs {
		if r.RepoID != in.Repo.ID || r.ID <= 0 || r.RunAttempt != 1 || r.IsForkPR || r.Conclusion != "success" || !safeID(r.Event) ||
			r.CreatedAt.Before(from) || r.CreatedAt.After(in.ProfileAt) {
			continue
		}
		if r.WorkflowPath == "" {
			r.WorkflowPath = paths[r.WorkflowID]
		}
		if safe(r.WorkflowPath, 260) && !in.Repo.Config.IsWorkflowIgnored(r.WorkflowPath) {
			runs[r.ID] = r
		}
	}
	type jobKey struct {
		run  int64
		name string
	}
	unique := map[jobKey]int64{}
	for _, j := range in.Jobs {
		if _, ok := runs[j.RunID]; !ok || j.RepoID != in.Repo.ID || j.IsForkPR || j.RunAttempt != 1 || j.ID <= 0 {
			continue
		}
		k := jobKey{j.RunID, j.Name}
		if id, seen := unique[k]; seen && id != j.ID {
			unique[k] = 0
		} else {
			unique[k] = j.ID
		}
	}
	type groupKey struct {
		workflow, job, event, runner, sequence string
		number                                 int
	}
	groups := map[groupKey]*sampleGroup{}
	seenJobs := map[int64]bool{}
	seenRuns := map[int64]bool{}
	for _, j := range in.Jobs {
		r, ok := runs[j.RunID]
		if !ok || j.RepoID != in.Repo.ID || j.IsForkPR || j.RunAttempt != 1 || j.ID <= 0 || seenJobs[j.ID] || j.Conclusion != "success" ||
			j.WorkflowID != r.WorkflowID || unique[jobKey{j.RunID, j.Name}] != j.ID {
			continue
		}
		e := aliases[r.WorkflowPath+"\x00"+j.Name]
		if e.parsed == nil || !safeID(e.summary.ID) || (e.file.GitHubWorkflowID != 0 && e.file.GitHubWorkflowID != r.WorkflowID) {
			continue
		}
		job := e.parsed.Workflow.Jobs[e.summary.ID]
		if job == nil || job.WorkflowCall != nil || (job.Strategy != nil && job.Strategy.Matrix != nil) {
			continue
		}
		duration := pricing.SafeDurationSeconds(j.StartedAt, j.CompletedAt)
		if duration <= 0 || j.StartedAt.Before(r.CreatedAt) || j.CompletedAt.After(in.ProfileAt) || len(j.RunnerLabels) == 0 {
			continue
		}
		labels := slices.Clone(j.RunnerLabels)
		slices.Sort(labels)
		runner := "Custom runner"
		if len(labels) == 1 && hosted.MatchString(labels[0]) {
			runner = labels[0]
		}
		// Keep the sequence in memory only. A rename or inserted step splits the cohort.
		var sequence strings.Builder
		last := 0
		for _, s := range j.Steps {
			if s.Number <= last {
				last = -1
				break
			}
			fmt.Fprintf(&sequence, "%d:%d:%s", s.Number, len(s.Name), s.Name)
			last = s.Number
		}
		if last <= 0 {
			continue
		}
		key := groupKey{workflow: r.WorkflowPath, job: e.summary.ID, event: r.Event, runner: strings.Join(labels, "\x00") + fmt.Sprint("/", j.OS, "/", j.Arch), sequence: sequence.String()}
		for _, s := range j.Steps {
			if s.Conclusion != "success" || s.DurationSeconds <= 0 || s.DurationSeconds > duration {
				continue
			}
			key.number = s.Number
			g := groups[key]
			if g == nil {
				g = &sampleGroup{row: StepStats{Workflow: key.workflow, Job: key.job, Event: key.event, Runner: runner, Number: s.Number, Name: displayStep(e, s)}}
				groups[key] = g
			}
			g.seconds = append(g.seconds, s.DurationSeconds)
			g.row.TotalSeconds += s.DurationSeconds
			g.row.JobSeconds += duration
			g.row.Samples = append(g.row.Samples, StepMeasurement{r.ID, j.ID, j.StartedAt, s.DurationSeconds, duration})
			seenJobs[j.ID] = true
			seenRuns[r.ID] = true
			if p.From == nil || j.StartedAt.Before(*p.From) {
				p.From = &j.StartedAt
			}
			if p.To == nil || j.StartedAt.After(*p.To) {
				p.To = &j.StartedAt
			}
		}
	}
	p.Jobs, p.Runs = len(seenJobs), len(seenRuns)
	for _, g := range groups {
		row := g.row
		n := len(g.seconds)
		row.Count = n
		row.Share = math.Round(1000*float64(row.TotalSeconds)/float64(row.JobSeconds)) / 10
		if n >= 5 {
			slices.Sort(g.seconds)
			m := float64(g.seconds[(n-1)/2]+g.seconds[n/2]) / 2
			row.Median = &m
		}
		slices.SortFunc(row.Samples, func(a, b StepMeasurement) int { return cmp.Or(b.At.Compare(a.At), cmp.Compare(b.JobID, a.JobID)) })
		row.Samples = row.Samples[:min(n, 5)]
		p.Steps = append(p.Steps, row)
	}
	slices.SortFunc(p.Steps, func(a, b StepStats) int {
		return cmp.Or(cmp.Compare(b.TotalSeconds, a.TotalSeconds), cmp.Compare(a.Samples[0].JobID, b.Samples[0].JobID), cmp.Compare(a.Number, b.Number))
	})
	p.Steps = p.Steps[:min(5, len(p.Steps))]
	return p
}
