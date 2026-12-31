package assist

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/trimci/trimci/internal/domain"
	"github.com/trimci/trimci/prompts"
)

func TestFindingPromptSeparatesFactsFromInstructions(t *testing.T) {
	const token = "ghp_1234567890abcdefghijklmnopqrstuvwx"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Messages []message `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || len(body.Messages) != 2 {
			t.Error("missing messages")
			return
		}
		sys, data := body.Messages[0], body.Messages[1]
		if sys.Role != "system" || !strings.Contains(sys.Content, prompts.Finding) || strings.Contains(sys.Content, "diff-canary") || data.Role != "user" || strings.Contains(data.Content, token) {
			t.Error("bad prompt boundary")
		}
		var fields map[string]any
		if !json.Valid([]byte(data.Content)) || json.Unmarshal([]byte(data.Content), &fields) != nil || fields["estimated_usd_per_month"] != nil || fields["sampled_runs"] != float64(0) || !strings.Contains(data.Content, "required-check") {
			t.Error("missing context or fabricated price")
		}
		if fields["developer_question"] == nil && !strings.Contains(sys.Content, prompts.Explain) || fields["developer_question"] != nil && !strings.Contains(sys.Content, prompts.Chat) {
			t.Error("wrong task")
		}
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"ok"}}]}`))
	}))
	defer server.Close()
	c := Client{BaseURL: server.URL, APIKey: "test"}
	f := domain.Finding{UnifiedDiffPreview: "diff-canary " + token}
	rc := &RepoContext{FullName: "org/repo", RequiredChecks: []string{"required-check"}}
	if _, err := c.ExplainWithContext(t.Context(), f, rc); err != nil {
		t.Fatal(err)
	}
	if _, err := c.ChatWithContext(t.Context(), f, rc, "What should I verify?"); err != nil {
		t.Fatal(err)
	}
}
