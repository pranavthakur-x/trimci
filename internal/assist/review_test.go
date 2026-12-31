package assist

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/trimci/trimci/internal/astutil"
	"github.com/trimci/trimci/internal/domain"
)

func TestReviewWorkflowInspectsOnlySelectedSteps(t *testing.T) {
	ctx := context.Background()
	wf, err := astutil.ParseWorkflow(ctx, "ci.yml", []byte(`name: CI
on: push
env:
  SENSITIVE: env-canary
jobs:
  build:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
      - run: npm ci --registry=https://private.test/argument-canary
  other:
    runs-on: ubuntu-latest
    steps:
      - uses: private/unselected@v2
`))
	if err != nil {
		t.Fatal(err)
	}
	const good = `{"notes":[{"job":"build","step":2,"line":900,"title":"Check dependency reuse","reason":"The install follows checkout.","check":"Compare cold and warm runs."}]}`
	for _, tc := range []struct {
		name, selection, reply string
		calls                  int32
		valid                  bool
	}{
		{"valid", "build", good, 2, true},
		{"unknown job", "outside", good, 1, false},
		{"job outside inspection", "build", strings.Replace(good, "build", "other", 1), 2, false},
		{"invented line", "build", strings.Replace(good, "step\":2", "step\":3", 1), 2, false},
		{"unsupported price", "build", strings.Replace(good, "Check dependency reuse", "Save $200", 1), 2, false},
		{"broken JSON", "build", "broken", 2, false},
		{"no evidence", "build", `{"notes":[]}`, 2, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var count atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				step := count.Add(1)
				raw, _ := io.ReadAll(r.Body)
				if r.URL.Path != "/chat/completions" || r.Header.Get("Authorization") != "Bearer test" {
					t.Error("bad model request")
				}
				for _, v := range []string{"env-canary", "argument-canary", "private.test", "private/unselected", "--registry", "@v4"} {
					if strings.Contains(string(raw), v) {
						t.Errorf("exposed workflow literal %q", v)
					}
				}
				var reply message
				if step == 1 {
					if !strings.Contains(string(raw), "inspect_jobs") || !strings.Contains(string(raw), "original") || !strings.Contains(string(raw), "RULE_ID") {
						t.Error("missing inspection context")
					}
					call := toolCall{ID: "job-1", Type: "function"}
					call.Function.Name = "inspect_jobs"
					call.Function.Arguments = `{"jobs":["` + tc.selection + `"]}`
					reply.ToolCalls = []toolCall{call}
				} else {
					for _, v := range []string{"actions/checkout", "npm ci", "original_steps", "job-1", "sha_pinned", "credential_persistence_disabled", "permissions"} {
						if !strings.Contains(string(raw), v) {
							t.Errorf("missing job detail %q", v)
						}
					}
					reply.Content = tc.reply
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": reply}}})
			}))
			defer server.Close()
			review, err := (Client{BaseURL: server.URL, APIKey: "test"}).ReviewWorkflow(ctx, wf, wf, []domain.Finding{{RuleID: "RULE_ID"}})
			if (err == nil) != tc.valid || count.Load() != tc.calls {
				t.Fatalf("review %+v, calls %d, err %v", review, count.Load(), err)
			}
			if tc.valid && tc.reply == good && (len(review.Notes) != 1 || review.Notes[0].Line != 10 || len(review.Inspected) != 1 || review.Inspected[0] != "build") {
				t.Fatalf("wrong source anchor: %+v", review)
			}
		})
	}
}

func TestDynamicProviderClientAndModelDiscovery(t *testing.T) {
	ctx := context.Background()
	if got := NormalizeBaseURL("https://octopusx.ai/v1/chat/completions/"); got != "https://octopusx.ai/v1" {
		t.Fatalf("NormalizeBaseURL got %q", got)
	}

	var sawMaxTokens, sawEffort, sawStreamFalse atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/models":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": []map[string]any{
					{"id": "gpt-6-astra"},
					{"id": "deepseek-v4.1-flash-1017"},
				},
			})
		case "/v1/chat/completions":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["max_tokens"] != nil {
				sawMaxTokens.Store(true)
			}
			if body["reasoning_effort"] == "low" {
				sawEffort.Store(true)
			}
			if s, ok := body["stream"].(bool); ok && !s {
				sawStreamFalse.Store(true)
			}
			if body["model"] == "disabled-model" {
				w.WriteHeader(http.StatusForbidden)
				_ = json.NewEncoder(w).Encode(map[string]any{
					"error": map[string]any{
						"code":    "token_model_disabled",
						"message": "Model disabled-model is not enabled for this token",
					},
				})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"choices": []map[string]any{
					{"message": map[string]any{"role": "assistant", "content": "OK"}},
				},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	c := Client{
		Provider:        "octopusx",
		BaseURL:         server.URL + "/v1/chat/completions",
		APIKey:          "test-token",
		Model:           "deepseek-v4.1-flash-1017",
		MaxTokens:       5120,
		ReasoningEffort: "low",
	}
	res, err := c.TestConnection(ctx)
	if err != nil || !res.OK || res.Reply != "OK" || len(res.AvailableModels) != 2 {
		t.Fatalf("unexpected TestConnection result: %+v err=%v", res, err)
	}
	if !sawMaxTokens.Load() || !sawEffort.Load() || !sawStreamFalse.Load() {
		t.Fatalf("expected max_tokens=%v reasoning_effort=%v stream=false=%v", sawMaxTokens.Load(), sawEffort.Load(), sawStreamFalse.Load())
	}

	c.Model = "disabled-model"
	failRes, failErr := c.TestConnection(ctx)
	if failErr == nil || failRes.OK || !strings.Contains(failRes.Error, "not enabled for this token") || !strings.Contains(failRes.Error, "gpt-6-astra") {
		t.Fatalf("expected helpful token routing diagnostic, got %+v err=%v", failRes, failErr)
	}
}
