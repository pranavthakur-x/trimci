package assist

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/rhysd/actionlint"
	"github.com/trimci/trimci/internal/astutil"
	"github.com/trimci/trimci/internal/domain"
	"github.com/trimci/trimci/internal/guard"
	"github.com/trimci/trimci/prompts"
)

type message struct {
	Role      string     `json:"role"`
	Content   string     `json:"content,omitempty"`
	ToolCalls []toolCall `json:"tool_calls,omitempty"`
	CallID    string     `json:"tool_call_id,omitempty"`
}
type toolCall struct {
	ID       string `json:"id"`
	Type     string `json:"type"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

type Advice struct {
	Job    string `json:"job"`
	Step   int    `json:"step"`
	Line   int    `json:"line"`
	Title  string `json:"title"`
	Reason string `json:"reason"`
	Check  string `json:"check"`
}

type Review struct {
	Inspected []string `json:"inspected"`
	Notes     []Advice `json:"notes"`
}

var (
	errReview = errors.New("no valid workflow review returned")
	idRE      = regexp.MustCompile("^[a-zA-Z_][a-zA-Z0-9_-]{0,99}$")
	actionRE  = regexp.MustCompile("^[a-zA-Z0-9_.-]+/[a-zA-Z0-9_./-]+$")
	// Restrict command details to known operations. Never include shell arguments or environment values.
	commandRE  = regexp.MustCompile("^(npm|pnpm|yarn|bun|go|rustup|cargo|pip|pip3|python|python3|pytest|docker|make|git|gradle|mvn|dotnet|eslint|terraform|kubectl|helm|xcodebuild|swift|brew|curl|bash|sh)$")
	verbRE     = regexp.MustCompile("^(install|ci|restore|test|build|run|lint|check|publish|deploy|vet|push|checkout|fetch|clone|upload|download|apply|plan|release|generate|fmt|typecheck)$")
	unsafeText = regexp.MustCompile("(?i)([<>@`$%]|https?://|\\b(usd|dollars?|eur)\\b|[\\x00-\\x1f])")
)

func (c Client) Enabled() bool { return c.enabled() }

// ReviewWorkflow runs a two-turn, read-only review. The model chooses jobs from a
// bounded manifest, inspects their step summaries and returns source-anchored notes.
// There is no file/network/command tool and no model-generated patch or price.
func (c Client) ReviewWorkflow(ctx context.Context, pw, before *astutil.ParsedWorkflow, findings []domain.Finding, detected ...string) (Review, error) {
	if !c.enabled() || pw == nil || len(pw.Workflow.Jobs) > 64 {
		return Review{}, errReview
	}
	ctx, cancel := context.WithTimeout(ctx, 18*time.Second)
	defer cancel()
	manifest := map[string]any{"workflow": outline(pw)}
	if before != nil {
		manifest["original"] = outline(before)
	}
	var known []string
	for _, f := range findings {
		known = append(known, string(f.RuleID))
	}
	manifest["already_detected"] = append(known, detected...)
	index, _ := json.Marshal(manifest)
	if len(index) > 32768 {
		return Review{}, errReview
	}
	messages := []message{
		{Role: "system", Content: prompts.Review},
		{Role: "user", Content: guard.ScrubSecretsAndPII(string(index))},
	}
	tool := map[string]any{"type": "function", "function": map[string]any{
		"name": "inspect_jobs", "description": "Read ordered steps in 1 to 6 jobs in this workflow, including their original versions if provided.",
		"parameters": map[string]any{"type": "object", "properties": map[string]any{"jobs": map[string]any{"type": "array", "items": map[string]string{"type": "string"}, "minItems": 1, "maxItems": 6}}, "required": []string{"jobs"}, "additionalProperties": false},
	}}
	m, err := c.request(ctx, map[string]any{"messages": messages, "tools": []any{tool}, "tool_choice": map[string]any{"type": "function", "function": map[string]string{"name": "inspect_jobs"}}, "parallel_tool_calls": false, c.tokenLimitKey(): 500})
	if err != nil || len(m.ToolCalls) != 1 {
		return Review{}, errReview
	}
	call := m.ToolCalls[0]
	var selection struct {
		Jobs []string `json:"jobs"`
	}
	if call.Type != "function" || call.Function.Name != "inspect_jobs" || call.ID == "" || json.Unmarshal([]byte(call.Function.Arguments), &selection) != nil || len(selection.Jobs) < 1 || len(selection.Jobs) > 6 {
		return Review{}, errReview
	}
	results := map[string]any{}
	for _, id := range selection.Jobs {
		if !idRE.MatchString(id) || pw.Workflow.Jobs[id] == nil || results[id] != nil {
			return Review{}, errReview
		}
		data := map[string]any{"steps": inspect(pw, id)}
		if before != nil && before.Workflow.Jobs[id] != nil {
			data["original_steps"] = inspect(before, id)
		}
		results[id] = data
	}
	details, _ := json.Marshal(results)
	if len(details) > 32768 {
		return Review{}, errReview
	}
	messages = append(messages, message{Role: "assistant", ToolCalls: []toolCall{call}}, message{Role: "tool", CallID: call.ID, Content: guard.ScrubSecretsAndPII(string(details))}, message{Role: "user", Content: prompts.ReviewOutput})
	answer, err := c.request(ctx, map[string]any{"messages": messages, "response_format": map[string]string{"type": "json_object"}, c.tokenLimitKey(): 1100})
	var out Review
	if err != nil || json.Unmarshal([]byte(answer.Content), &out) != nil || out.Notes == nil || len(out.Notes) > 3 {
		return Review{}, errReview
	}
	out.Inspected = selection.Jobs
	for i := range out.Notes {
		n := &out.Notes[i]
		job := pw.Workflow.Jobs[n.Job]
		if !slices.Contains(selection.Jobs, n.Job) || job == nil || n.Step < 0 || n.Step > min(60, len(job.Steps)) || !validText(n.Title, 120) || !validText(n.Reason, 500) || !validText(n.Check, 360) {
			return Review{}, errReview
		}
		pos := job.Pos
		if n.Step > 0 {
			if job.Steps[n.Step-1] == nil {
				return Review{}, errReview
			}
			pos = job.Steps[n.Step-1].Pos
		}
		if pos == nil {
			return Review{}, errReview
		}
		n.Line = pos.Line
	}
	return out, nil
}

func validText(s string, limit int) bool {
	return len(strings.TrimSpace(s)) > 0 && len(s) <= limit && !unsafeText.MatchString(s) && guard.ScrubSecretsAndPII(s) == s
}

func outline(pw *astutil.ParsedWorkflow) map[string]any {
	jobs := map[string]any{}
	var events []string
	for _, event := range pw.Workflow.On {
		if event != nil {
			events = append(events, event.EventName())
		}
	}
	for id, j := range pw.Workflow.Jobs {
		if j == nil || !idRE.MatchString(id) {
			continue
		}
		var needs []string
		for _, v := range j.Needs {
			if v != nil && idRE.MatchString(v.Value) {
				needs = append(needs, v.Value)
			}
		}
		runner := "custom or dynamic"
		if j.RunsOn != nil && len(j.RunsOn.Labels) == 1 && j.RunsOn.Labels[0] != nil {
			v := j.RunsOn.Labels[0].Value
			if idRE.MatchString(v) && (strings.HasPrefix(v, "ubuntu-") || strings.HasPrefix(v, "macos-") || strings.HasPrefix(v, "windows-")) {
				runner = v
			}
		}
		axes := map[string]int{}
		if j.Strategy != nil && j.Strategy.Matrix != nil {
			for name, row := range j.Strategy.Matrix.Rows {
				if row != nil && idRE.MatchString(name) {
					axes[name] = len(row.Values)
				}
			}
		}
		data := map[string]any{"permissions": astutil.PermissionLevel(j.Permissions), "needs": needs, "steps": len(j.Steps), "runner": runner, "matrix_sizes": axes, "conditional": j.If != nil, "has_timeout": j.TimeoutMinutes != nil, "environment": j.Environment != nil, "outputs": len(j.Outputs)}
		if call := j.WorkflowCall; call != nil && call.Uses != nil {
			name, _, pinned := astutil.RemoteReference(call.Uses.Value)
			data["reusable_workflow"] = true
			data["inherits_secrets"] = call.InheritSecrets
			if name != "" {
				data["remote_workflow_sha_pinned"] = pinned
			}
		}
		jobs[id] = data
	}
	return map[string]any{"permissions": astutil.PermissionLevel(pw.Workflow.Permissions), "events": events, "has_concurrency": pw.Workflow.Concurrency != nil, "jobs": jobs}
}

func inspect(pw *astutil.ParsedWorkflow, id string) []map[string]any {
	var steps []map[string]any
	for i, s := range pw.Workflow.Jobs[id].Steps {
		if i >= 60 {
			break
		}
		d := map[string]any{"step": i + 1}
		steps = append(steps, d)
		if s == nil {
			continue
		}
		d["conditional"] = s.If != nil
		if act, ok := s.Exec.(*actionlint.ExecAction); ok && act.Uses != nil {
			name, _, _ := strings.Cut(act.Uses.Value, "@")
			if actionRE.MatchString(name) && len(name) < 100 {
				d["action"] = name
				if remote, _, pinned := astutil.RemoteReference(act.Uses.Value); remote != "" {
					d["sha_pinned"] = pinned
				}
				if strings.EqualFold(name, "actions/checkout") {
					d["credential_persistence_disabled"] = astutil.ActionInput(act, "persist-credentials") == "false"
				}
				if _, ok := act.Inputs["cache"]; ok {
					d["cache_disabled"] = astutil.ActionInput(act, "cache") == "false"
				}
			}
			for _, key := range []string{"cache", "cache-from", "cache-to", "fetch-depth", "restore-keys", "cache-dependency-path", "key"} {
				if _, ok := act.Inputs[key]; ok {
					d[key+"_configured"] = true
				}
			}
			continue
		}
		var ops []string
		for _, cmd := range pw.JobShellCommands[id][i] {
			if !commandRE.MatchString(cmd.Name) {
				continue
			}
			op := cmd.Name
			for _, v := range cmd.Args[:min(2, len(cmd.Args))] {
				if !verbRE.MatchString(v) {
					break
				}
				op += " " + v
			}
			ops = append(ops, op)
			if len(ops) == 10 {
				break
			}
		}
		d["operations"] = ops
	}
	return steps
}
