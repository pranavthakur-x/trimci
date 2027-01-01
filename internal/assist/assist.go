package assist

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/trimci/trimci/internal/domain"
	"github.com/trimci/trimci/internal/guard"
	"github.com/trimci/trimci/prompts"
)

// Client answers questions and reviews workflows using any OpenAI-compatible chat completions provider.
type Client struct {
	Provider        string
	APIKey          string
	BaseURL         string
	Model           string
	MaxTokens       int
	ReasoningEffort string
	HTTP            *http.Client
}

// TestResult summarizes a live connectivity and model routing check against the configured AI provider.
type TestResult struct {
	OK              bool     `json:"ok"`
	BaseURL         string   `json:"base_url"`
	Model           string   `json:"model"`
	Reply           string   `json:"reply,omitempty"`
	LatencyMS       int64    `json:"latency_ms"`
	AvailableModels []string `json:"available_models,omitempty"`
	Error           string   `json:"error,omitempty"`
}

// NormalizeBaseURL normalizes an OpenAI-compatible base URL (accepting either .../v1 or .../v1/chat/completions).
func NormalizeBaseURL(raw string) string {
	base := strings.TrimSpace(raw)
	for strings.HasSuffix(base, "/") {
		base = strings.TrimSuffix(base, "/")
	}
	lower := strings.ToLower(base)
	if strings.HasSuffix(lower, "/chat/completions") {
		base = base[:len(base)-len("/chat/completions")]
		for strings.HasSuffix(base, "/") {
			base = strings.TrimSuffix(base, "/")
		}
	}
	if base == "" {
		return "https://api.openai.com/v1"
	}
	return base
}

// EffectiveModel returns the configured model ID or the default fallback model.
func (c Client) EffectiveModel() string {
	m := strings.TrimSpace(c.Model)
	if m == "" {
		return "gpt-4o-mini"
	}
	return m
}

func (c Client) tokenLimitKey() string {
	base := strings.ToLower(NormalizeBaseURL(c.BaseURL))
	model := strings.ToLower(c.EffectiveModel())
	if strings.Contains(base, "api.openai.com") &&
		(strings.HasPrefix(model, "o1") || strings.HasPrefix(model, "o3") || strings.HasPrefix(model, "o4") || strings.HasPrefix(model, "gpt-5")) {
		return "max_completion_tokens"
	}
	return "max_tokens"
}

func (c Client) enabled() bool {
	return strings.TrimSpace(c.APIKey) != ""
}

func (c Client) httpClient(base string, timeout time.Duration) *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	if strings.HasPrefix(strings.ToLower(base), "https://") {
		return guard.NewSSRFSafeHTTPClient(timeout)
	}
	return &http.Client{Timeout: timeout}
}

// RepoContext gives the finding assistant factual repository metadata so replies stay grounded and repo-specific.
type RepoContext struct {
	FullName        string   `json:"name"`
	IsPrivate       bool     `json:"private"`
	Stacks          []string `json:"stacks,omitempty"`
	RequiredChecks  []string `json:"known_required_checks,omitempty"`
	MergeQueue      bool     `json:"merge_queue_enabled,omitempty"`
	Recommendations []string `json:"static_recommendations,omitempty"`
}

func formatFindingPromptContext(f domain.Finding, rc *RepoContext, question string) string {
	// Only selected fields cross the provider boundary. Zero estimates are unknown.
	data := map[string]any{
		"finding": f.Title, "rule": f.RuleID, "workflow": f.WorkflowPath, "job": f.JobID,
		"rationale": f.Rationale, "proposed_diff": f.UnifiedDiffPreview, "repository": rc,
		"sampled_runs": f.Evidence.SampledRunsCount,
	}
	if f.Evidence.SampledRunsCount > 0 {
		data["observation_days"] = f.Evidence.ObservationDays
		data["sample_summary"] = f.Evidence.Summary
	}
	if f.EstMonthlySavingsUSD > 0 {
		data["estimated_usd_per_month"] = f.EstMonthlySavingsUSD
	}
	if f.EstMonthlyMinsSaved > 0 {
		data["estimated_runner_minutes_saved_per_month"] = f.EstMonthlyMinsSaved
	}
	if f.EstPRLatencySavedSec > 0 {
		data["estimated_pr_seconds_saved"] = f.EstPRLatencySavedSec
	}
	if question != "" {
		data["developer_question"] = question
	}
	raw, _ := json.Marshal(data)
	return string(raw)
}

// Explain returns a plain-language explanation of one finding.
func (c Client) Explain(ctx context.Context, finding domain.Finding) (string, error) {
	fallback := localExplanation(finding)
	if !c.enabled() {
		return fallback, nil
	}
	answer, err := c.ExplainStrict(ctx, finding)
	if err != nil || strings.TrimSpace(answer) == "" {
		return "AI is unavailable. Local summary — " + fallback, nil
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
	answer, err := c.ChatStrict(ctx, finding, question)
	if err != nil || strings.TrimSpace(answer) == "" {
		return "AI is unavailable. Local summary — " + fallback, nil
	}
	return answer, nil
}

// ExplainStrict requires a successful, non-empty model response.
func (c Client) ExplainStrict(ctx context.Context, finding domain.Finding) (string, error) {
	return c.ExplainWithContext(ctx, finding, nil)
}

// ExplainWithContext explains a finding with repository stack, visibility, and industry-standard context.
func (c Client) ExplainWithContext(ctx context.Context, finding domain.Finding, rc *RepoContext) (string, error) {
	if !c.enabled() {
		return "", fmt.Errorf("AI is not configured")
	}
	return c.completeStrict(ctx, prompts.Explain, formatFindingPromptContext(finding, rc, ""))
}

// ChatStrict requires a successful, non-empty model response.
func (c Client) ChatStrict(ctx context.Context, finding domain.Finding, question string) (string, error) {
	return c.ChatWithContext(ctx, finding, nil, question)
}

// ChatWithContext answers a question or revision request grounded in the finding and repository context.
func (c Client) ChatWithContext(ctx context.Context, finding domain.Finding, rc *RepoContext, question string) (string, error) {
	question = strings.TrimSpace(question)
	if question == "" {
		return "", fmt.Errorf("question is required")
	}
	if !c.enabled() {
		return "", fmt.Errorf("AI is not configured")
	}
	return c.completeStrict(ctx, prompts.Chat, formatFindingPromptContext(finding, rc, question))
}

// ListModels queries GET {BaseURL}/models for OpenAI-compatible providers that expose enabled model IDs.
func (c Client) ListModels(ctx context.Context) ([]string, error) {
	if !c.enabled() {
		return nil, fmt.Errorf("API key is required")
	}
	base := NormalizeBaseURL(c.BaseURL)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/models", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(c.APIKey))
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "TrimCI/1.0")

	resp, err := c.httpClient(base, 12*time.Second).Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode >= 300 {
		return nil, parseUpstreamError(resp.StatusCode, raw)
	}
	var parsed struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, fmt.Errorf("could not parse /models response")
	}
	seen := make(map[string]bool, len(parsed.Data))
	models := make([]string, 0, min(len(parsed.Data), 100))
	for _, item := range parsed.Data {
		id := strings.TrimSpace(guard.ScrubSecrets(item.ID))
		if id == "" || len(id) > 120 || seen[id] {
			continue
		}
		seen[id] = true
		models = append(models, id)
		if len(models) >= 100 {
			break
		}
	}
	sort.Strings(models)
	return models, nil
}

// TestConnection verifies chat completion against the configured provider & model and discovers enabled token models.
func (c Client) TestConnection(ctx context.Context) (TestResult, error) {
	base := NormalizeBaseURL(c.BaseURL)
	model := c.EffectiveModel()
	res := TestResult{
		BaseURL: base,
		Model:   model,
	}
	if !c.enabled() {
		res.Error = "API key is required"
		return res, fmt.Errorf("API key is required")
	}

	modelsCtx, cancelModels := context.WithTimeout(ctx, 6*time.Second)
	models, _ := c.ListModels(modelsCtx)
	cancelModels()
	res.AvailableModels = models

	start := time.Now()
	testCtx, cancelTest := context.WithTimeout(ctx, 20*time.Second)
	defer cancelTest()
	msg, err := c.request(testCtx, map[string]any{
		"messages":        []message{{Role: "user", Content: "Reply with the single word OK."}},
		c.tokenLimitKey(): 64,
		"stream":          false,
	})
	res.LatencyMS = time.Since(start).Milliseconds()
	if err != nil {
		errMsg := guard.ScrubSecrets(err.Error())
		if len(models) > 0 {
			errMsg += fmt.Sprintf(" (Token authenticated; models enabled on this token: %s)", strings.Join(models[:min(len(models), 8)], ", "))
		}
		res.Error = errMsg
		return res, fmt.Errorf("%s", errMsg)
	}
	reply := strings.TrimSpace(guard.ScrubSecrets(msg.Content))
	if len(reply) > 160 {
		reply = reply[:160] + "…"
	}
	res.OK = true
	res.Reply = reply
	return res, nil
}

func (c Client) completeStrict(ctx context.Context, task, data string) (string, error) {
	m, err := c.request(ctx, map[string]any{
		"messages": []message{
			{Role: "system", Content: prompts.Finding + "\n" + task},
			{Role: "user", Content: guard.ScrubSecretsAndPII(data)},
		},
	})
	if err != nil {
		return "", err
	}
	answer := strings.TrimSpace(guard.ScrubSecrets(m.Content))
	if answer == "" {
		return "", fmt.Errorf("model response was empty")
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

type requestLimits struct{ remaining, reply int }

func (c Client) request(ctx context.Context, body map[string]any) (message, error) {
	return c.requestLimited(ctx, body, nil)
}

func (c Client) requestLimited(ctx context.Context, body map[string]any, limits *requestLimits) (message, error) {
	base := NormalizeBaseURL(c.BaseURL)
	body["model"] = c.EffectiveModel()
	if _, hasStream := body["stream"]; !hasStream {
		body["stream"] = false
	}
	if c.MaxTokens > 0 {
		if _, hasMax := body["max_tokens"]; !hasMax {
			if _, hasComp := body["max_completion_tokens"]; !hasComp {
				body[c.tokenLimitKey()] = c.MaxTokens
			}
		}
	}
	if eff := strings.TrimSpace(c.ReasoningEffort); eff != "" {
		if _, hasEff := body["reasoning_effort"]; !hasEff {
			body["reasoning_effort"] = eff
		}
	}
	payload, err := json.Marshal(body)
	if err != nil {
		return message{}, err
	}
	maxReply := 1 << 20
	if limits != nil {
		limits.remaining -= len(payload)
		if limits.remaining < 0 {
			return message{}, errDecision
		}
		maxReply = limits.reply
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/chat/completions", bytes.NewReader(payload))
	if err != nil {
		return message{}, err
	}
	req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(c.APIKey))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "TrimCI/1.0")

	client := *c.httpClient(base, 25*time.Second)
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := client.Do(req)
	if err != nil {
		return message{}, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, int64(maxReply)+1))
	if err != nil || len(raw) > maxReply {
		return message{}, fmt.Errorf("invalid provider response size")
	}
	if resp.StatusCode >= 300 {
		return message{}, parseUpstreamError(resp.StatusCode, raw)
	}
	var out struct {
		Choices []struct {
			Message message `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(raw, &out); err != nil || len(out.Choices) != 1 {
		return message{}, fmt.Errorf("model response was empty")
	}
	return out.Choices[0].Message, nil
}

func parseUpstreamError(status int, raw []byte) error {
	var envelope struct {
		Error   json.RawMessage `json:"error"`
		Message string          `json:"message"`
	}
	var detail string
	if json.Unmarshal(raw, &envelope) == nil {
		if len(envelope.Error) > 0 {
			var errObj struct {
				Message string `json:"message"`
				Code    string `json:"code"`
			}
			var errStr string
			if json.Unmarshal(envelope.Error, &errObj) == nil && strings.TrimSpace(errObj.Message) != "" {
				detail = strings.TrimSpace(errObj.Message)
			} else if json.Unmarshal(envelope.Error, &errStr) == nil && strings.TrimSpace(errStr) != "" {
				detail = strings.TrimSpace(errStr)
			}
		}
		if detail == "" && strings.TrimSpace(envelope.Message) != "" {
			detail = strings.TrimSpace(envelope.Message)
		}
	}
	detail = strings.TrimSpace(guard.ScrubSecrets(detail))
	if len(detail) > 260 {
		detail = detail[:260] + "…"
	}
	if detail != "" {
		return fmt.Errorf("HTTP %d: %s", status, detail)
	}
	return fmt.Errorf("model request failed (HTTP %d)", status)
}
