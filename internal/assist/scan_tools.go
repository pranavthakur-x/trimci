package assist

import (
	"context"
	"encoding/json"
	"regexp"
	"strings"
	"time"

	"github.com/trimci/trimci/internal/strictjson"
)

// The model sees only one immutable, anonymous target. Tool results never
// contain provider text, repository identifiers or arbitrary file content.
var scanTools = []struct{ name, arg string }{
	{"compare_runs", "candidate_id"}, {"get_slice", "candidate_id"}, {"trace_gate", "candidate_id"}, {"inspect_build", "target_id"},
	{"get_consumers", "target_id"}, {"get_outcomes", "pattern_id"},
}
var callID = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,128}$`)

func toolSchemas() []any {
	var tools []any
	for _, tool := range scanTools {
		schema := map[string]any{"type": "object", "additionalProperties": false, "required": []string{tool.arg},
			"properties": map[string]any{tool.arg: map[string]any{"type": "string", "enum": []string{"current"}}}}
		tools = append(tools, map[string]any{"type": "function", "function": map[string]any{"name": tool.name, "parameters": schema}})
	}
	return tools
}

func (input Case) inspect(call toolCall) (string, error) {
	for _, tool := range scanTools {
		if tool.name != call.Function.Name {
			continue
		}
		var target string
		if call.Type != "function" || !callID.MatchString(call.ID) || !strictjson.Object(strings.NewReader(call.Function.Arguments), map[string]any{tool.arg: &target}) || target != "current" {
			return "", errDecision
		}
		var value any
		switch tool.name {
		case "compare_runs":
			comparisons := map[int]*Comparison{}
			for _, s := range input.Samples {
				if s.Comparison != nil {
					comparisons[s.Index] = s.Comparison
				}
			}
			value = comparisons
		case "get_slice":
			value = input.Samples
		case "trace_gate":
			value = map[string]any{"required_checks_known": false, "last_observed_inputs": input.LastInputs, "simulation": input.Scenario}
		case "inspect_build":
			value = map[string]any{"resolved_attempts": input.Resolved, "matrix_jobs": input.Matrix, "source_commands_available": false}
		case "get_consumers":
			value = map[string]any{"default_branch_reusable_calls": input.Calls, "downstream_coverage": "unknown"}
		case "get_outcomes":
			value = map[string]any{"recovered_changes": input.Recovered, "verified_intervention": "unknown"}
		}
		raw, err := json.Marshal(value)
		if err != nil || len(raw) > 16384 {
			return "", errDecision
		}
		return string(raw), nil
	}
	return "", errDecision
}

const scanPrompt = "Investigate the supplied job slice for the chosen goal. The only issued handle for any tool is current. The slice and available feedback simulation are already included. Inspect additional facts as needed. A missing fact is unknown. Consider a competing explanation. Never infer required checks, causality or savings. Return only JSON with probe (a listed option key) and sample (one supporting index). Use a failed sample for failure and a sample with step_test and multiple steps for steps. Reject gate when a sample finished earlier at least twice and never last. Weigh supporting, contradictory and unresolved runs before selecting a hypothesis. Use probe abstain and sample 0 if unsupported."

// Each provider turn and local tool read must still be authorized. Rebuild
// assistant messages from accepted tool calls, discarding free-form content.
func (c Client) investigateScan(ctx context.Context, input Case, authorize func(context.Context) bool) (message, error) {
	data, err := json.Marshal(input)
	if err != nil || len(data) > 16384 {
		return message{}, errDecision
	}
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	msgs := []message{{Role: "system", Content: scanPrompt}, {Role: "user", Content: string(data)}}
	seen := map[string]bool{}
	limits := requestLimits{remaining: 64 << 10, reply: 12 << 10}
	for turn := 0; turn < 3; turn++ {
		if ctx.Err() != nil || !authorize(ctx) {
			return message{}, errDecision
		}
		body := map[string]any{"messages": msgs, c.tokenLimitKey(): 900}
		if turn < 2 {
			body["tools"] = toolSchemas()
		}
		if input.BeforeSend != nil && input.BeforeSend(ctx, turn+1) != nil {
			return message{}, errDecision
		}
		answer, err := c.requestLimited(ctx, body, &limits)
		if err != nil {
			return message{}, errDecision
		}
		if len(answer.ToolCalls) == 0 {
			return answer, nil
		}
		if turn == 2 || len(answer.ToolCalls) > 3 {
			return message{}, errDecision
		}
		msgs = append(msgs, message{Role: "assistant", ToolCalls: answer.ToolCalls})
		for _, call := range answer.ToolCalls {
			if seen[call.ID] || !authorize(ctx) {
				return message{}, errDecision
			}
			seen[call.ID] = true
			result, err := input.inspect(call)
			if err != nil {
				return message{}, err
			}
			msgs = append(msgs, message{Role: "tool", CallID: call.ID, Content: result})
		}
	}
	return message{}, errDecision
}
