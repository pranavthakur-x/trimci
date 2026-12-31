package assist

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/trimci/trimci/internal/guard"
	"github.com/trimci/trimci/prompts"
)

// Investigate lets the model select bounded server-provided job summaries. The callback
// is the only tool: it cannot read files, execute commands, or access the network.
func (c Client) Investigate(ctx context.Context, manifest any, inspect func(string, string) (any, bool)) ([]byte, [][2]string, error) {
	if !c.enabled() {
		return nil, nil, errors.New("AI unavailable")
	}
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	b, err := json.Marshal(manifest)
	if err != nil || len(b) > 32768 {
		return nil, nil, errors.New("invalid manifest")
	}
	msgs := []message{{Role: "system", Content: prompts.Investigate}, {Role: "user", Content: guard.ScrubSecretsAndPII(string(b))}}
	tool := map[string]any{"type": "function", "function": map[string]any{"name": "inspect_job", "description": "Inspect one job's safe structure and correlated execution evidence.", "parameters": map[string]any{"type": "object", "properties": map[string]any{"workflow": map[string]string{"type": "string"}, "job": map[string]string{"type": "string"}}, "required": []string{"workflow", "job"}, "additionalProperties": false}}}
	selected := [][2]string{}
	for turn := 0; turn < 4; turn++ {
		body := map[string]any{"messages": msgs, "tools": []any{tool}, "parallel_tool_calls": false, c.tokenLimitKey(): 1400}
		if turn == 3 {
			delete(body, "tools")
			delete(body, "parallel_tool_calls")
		}
		if turn == 0 {
			body["tool_choice"] = map[string]any{"type": "function", "function": map[string]string{"name": "inspect_job"}}
		}
		m, e := c.request(ctx, body)
		if e != nil {
			return nil, nil, e
		}
		if len(m.ToolCalls) == 0 {
			if len(selected) == 0 || len(m.Content) > 12000 {
				return nil, nil, errors.New("invalid investigation response")
			}
			return []byte(m.Content), selected, nil
		}
		if len(m.ToolCalls) != 1 {
			return nil, nil, errors.New("invalid tool call")
		}
		call := m.ToolCalls[0]
		var arg struct {
			Workflow string `json:"workflow"`
			Job      string `json:"job"`
		}
		if call.Type != "function" || call.Function.Name != "inspect_job" || call.ID == "" || json.Unmarshal([]byte(call.Function.Arguments), &arg) != nil {
			return nil, nil, errors.New("invalid tool call")
		}
		value, ok := inspect(arg.Workflow, arg.Job)
		if !ok {
			return nil, nil, errors.New("unknown job")
		}
		selected = append(selected, [2]string{arg.Workflow, arg.Job})
		detail, e := json.Marshal(value)
		if e != nil || len(detail) > 16000 {
			return nil, nil, errors.New("invalid tool result")
		}
		msgs = append(msgs, message{Role: "assistant", ToolCalls: []toolCall{call}}, message{Role: "tool", CallID: call.ID, Content: guard.ScrubSecretsAndPII(string(detail))}, message{Role: "user", Content: prompts.InvestigateOutput})
	}
	return nil, nil, errors.New("investigation exceeded tool limit")
}
