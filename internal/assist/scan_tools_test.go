package assist

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestScanToolLoop(t *testing.T) {
	for _, mode := range []string{"valid", "unknown", "duplicate", "revoked", "loop", "oversized"} {
		t.Run(mode, func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				turn := calls.Add(1)
				var body struct {
					Messages []message `json:"messages"`
				}
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Error(err)
				}
				if turn == 2 && body.Messages[len(body.Messages)-1].Role != "tool" {
					t.Error("missing tool result")
				}
				if mode == "oversized" {
					fmt.Fprintf(w, "%13000s", "")
					return
				}
				answer := message{Role: "assistant", Content: `{"probe":"context","sample":1}`}
				if turn == 1 || mode == "loop" {
					var call toolCall
					call.Type = "function"
					call.ID = fmt.Sprint("call_", turn)
					call.Function.Name = "inspect_build"
					call.Function.Arguments = `{"target_id":"current"}`
					if mode == "unknown" {
						call.Function.Name = "read_file"
					}
					if mode == "duplicate" {
						call.Function.Arguments = `{"target_id":"current","target_id":"current"}`
					}
					answer = message{Role: "assistant", ToolCalls: []toolCall{call}}
				}
				json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": answer}}})
			}))
			defer server.Close()
			c := Client{BaseURL: server.URL, APIKey: "fixture"}
			input := Case{Samples: []Sample{{Index: 1, Duration: 12}}, Options: map[string]Probe{"context": {}}}
			got, err := c.SelectProbe(t.Context(), input, func(context.Context) bool { return mode != "revoked" || calls.Load() == 0 })
			if mode == "valid" {
				if err != nil || got != "context/1" || calls.Load() != 2 {
					t.Fatal(got, err, calls.Load())
				}
			} else if err == nil || got != "" || calls.Load() > 3 || mode == "revoked" && calls.Load() != 1 {
				t.Fatal("unsafe continuation", got, err, calls.Load())
			}
		})
	}
}
