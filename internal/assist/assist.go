package assist

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/trimci/trimci/internal/domain"
	"github.com/trimci/trimci/internal/guard"
)

// Client answers questions about a finding. It uses a model when configured and a local explanation otherwise.
type Client struct {
	APIKey  string
	BaseURL string
	Model   string
	HTTP    *http.Client
}

func (c Client) enabled() bool {
	return strings.TrimSpace(c.APIKey) != ""
}

// Explain returns a plain-language explanation of one finding.
func (c Client) Explain(ctx context.Context, finding domain.Finding) (string, error) {
	fallback := localExplanation(finding)
	if !c.enabled() {
		return fallback, nil
	}
	prompt := fmt.Sprintf("Explain this CI change in plain language for a developer. Do not invent savings numbers. Finding: %s. Why: %s. Diff:\n%s",
		finding.Title, finding.Rationale, finding.UnifiedDiffPreview)
	answer, err := c.complete(ctx, prompt)
	if err != nil || strings.TrimSpace(answer) == "" {
		return fallback, nil
	}
	return answer, nil
}

// Chat answers a user question about a finding. It never merges or opens a pull request.
func (c Client) Chat(ctx context.Context, finding domain.Finding, question string) (string, error) {
	question = strings.TrimSpace(question)
	if question == "" {
		return "", fmt.Errorf("question is required")
	}
	fallback := localExplanation(finding) + " I can explain this change. I cannot merge it."
	if !c.enabled() {
		return fallback, nil
	}
	prompt := fmt.Sprintf("You help a developer understand one CI change. Never say you merged or will merge anything. Finding: %s. Why: %s. Diff:\n%s\nQuestion: %s",
		finding.Title, finding.Rationale, finding.UnifiedDiffPreview, question)
	answer, err := c.complete(ctx, prompt)
	if err != nil || strings.TrimSpace(answer) == "" {
		return fallback, nil
	}
	return answer, nil
}

func localExplanation(finding domain.Finding) string {
	parts := []string{strings.TrimSpace(finding.Title), strings.TrimSpace(finding.Rationale)}
	if finding.EstMonthlySavingsUSD > 0 {
		parts = append(parts, fmt.Sprintf("Estimated savings are $%.2f per month.", finding.EstMonthlySavingsUSD))
	}
	return strings.TrimSpace(strings.Join(parts, " "))
}

func (c Client) complete(ctx context.Context, prompt string) (string, error) {
	base := strings.TrimRight(strings.TrimSpace(c.BaseURL), "/")
	if base == "" {
		base = "https://api.openai.com/v1"
	}
	model := strings.TrimSpace(c.Model)
	if model == "" {
		model = "gpt-4o-mini"
	}
	payload, err := json.Marshal(map[string]any{
		"model": model,
		"messages": []map[string]string{
			{"role": "system", "content": "Explain CI changes clearly. Do not invent measurements."},
			{"role": "user", "content": guard.ScrubSecrets(prompt)},
		},
	})
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/chat/completions", bytes.NewReader(payload))
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(c.APIKey))
	req.Header.Set("Content-Type", "application/json")
	hc := c.HTTP
	if hc == nil {
		hc = &http.Client{Timeout: 20 * time.Second}
	}
	resp, err := hc.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode >= 300 {
		return "", fmt.Errorf("model request failed")
	}
	var out struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(raw, &out); err != nil || len(out.Choices) == 0 {
		return "", fmt.Errorf("model response was empty")
	}
	return strings.TrimSpace(out.Choices[0].Message.Content), nil
}
