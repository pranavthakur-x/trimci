package domain

import (
	"path/filepath"
	"strings"

	"github.com/goccy/go-yaml"
	"github.com/trimci/trimci/internal/apperr"
)

// RepoConfig represents optional `.trimci.yml` repository configuration merged with safe defaults.
type RepoConfig struct {
	Version                 int                   `yaml:"version" json:"version"`
	Mode                    PermissionMode        `yaml:"mode" json:"mode"`
	Objective               OptimizationObjective `yaml:"objective" json:"objective"`
	MaxOpenPRs              int                   `yaml:"maxOpenPrs" json:"max_open_prs"`
	MinMonthlySavingsUSD    float64               `yaml:"minMonthlySavingsUsd" json:"min_monthly_savings_usd"`
	OpenAsDraftFirst        bool                  `yaml:"openAsDraftFirst" json:"open_as_draft_first"`
	EnableAIReview          bool                  `yaml:"enableAIReview" json:"enable_ai_review"`
	EnablePRCostGuardrail   bool                  `yaml:"enablePrCostGuardrail" json:"enable_pr_cost_guardrail"`
	EnableCacheAutoCleaner  bool                  `yaml:"enableCacheAutoCleaner" json:"enable_cache_auto_cleaner"`
	IgnoreWorkflows         []string              `yaml:"ignoreWorkflows" json:"ignore_workflows,omitempty"`
	IgnoreRules             []RuleID              `yaml:"ignoreRules" json:"ignore_rules,omitempty"`
	CustomRunnerRatesPerMin map[string]float64    `yaml:"customRunnerRatesPerMin" json:"custom_runner_rates_per_min,omitempty"`
}

// DefaultRepoConfig returns zero-config defaults tuned for high trust and zero PR spam.
func DefaultRepoConfig() RepoConfig {
	return RepoConfig{
		Version:                1,
		Mode:                   ModeReadOnly,
		Objective:              ObjectiveCostFirst,
		MaxOpenPRs:             1,
		MinMonthlySavingsUSD:   25.0,
		OpenAsDraftFirst:       true,
		EnablePRCostGuardrail:  true,
		EnableCacheAutoCleaner: false,
	}
}

// ParseRepoConfig parses `.trimci.yml` bytes onto DefaultRepoConfig and validates all fields.
func ParseRepoConfig(raw []byte) (RepoConfig, error) {
	cfg := DefaultRepoConfig()
	if len(strings.TrimSpace(string(raw))) == 0 {
		return cfg, nil
	}
	if len(raw) > 64*1024 {
		return RepoConfig{}, apperr.New(apperr.CodeStreamLimitExceeded, "domain.ParseRepoConfig", ".trimci.yml exceeds 64KB limit")
	}
	if err := yaml.UnmarshalWithOptions(raw, &cfg, yaml.Strict()); err != nil {
		return RepoConfig{}, apperr.Wrap(apperr.CodeInvalidInput, "domain.ParseRepoConfig", "invalid .trimci.yml syntax", err)
	}
	if err := cfg.Validate(); err != nil {
		return RepoConfig{}, err
	}
	return cfg, nil
}

// Validate enforces invariants on RepoConfig.
func (c *RepoConfig) Validate() error {
	const op = "domain.RepoConfig.Validate"
	if c.Version != 1 {
		return apperr.New(apperr.CodeInvalidInput, op, "unsupported .trimci.yml version; expected 1").WithMeta("version", c.Version)
	}
	if err := ValidateEnum(op, "mode", c.Mode); err != nil {
		return err
	}
	if err := ValidateEnum(op, "objective", c.Objective); err != nil {
		return err
	}
	if c.MaxOpenPRs < 0 || c.MaxOpenPRs > 20 {
		return apperr.New(apperr.CodeInvalidInput, op, "maxOpenPrs must be between 0 and 20")
	}
	if c.MinMonthlySavingsUSD < 0 {
		return apperr.New(apperr.CodeInvalidInput, op, "minMonthlySavingsUsd cannot be negative")
	}
	for _, r := range c.IgnoreRules {
		if !r.IsValid() {
			return apperr.New(apperr.CodeInvalidInput, op, "unknown rule ID in ignoreRules: "+string(r))
		}
	}
	for label, rate := range c.CustomRunnerRatesPerMin {
		if strings.TrimSpace(label) == "" || rate < 0 || rate > 50.0 {
			return apperr.New(apperr.CodeInvalidInput, op, "customRunnerRatesPerMin rate must be in [0, 50.0] USD/min")
		}
	}
	return nil
}

// IsRuleIgnored reports whether ruleID is suppressed by repo config.
func (c RepoConfig) IsRuleIgnored(ruleID RuleID) bool {
	for _, ignored := range c.IgnoreRules {
		if ignored == ruleID {
			return true
		}
	}
	return false
}

// IsWorkflowIgnored checks whether workflowPath matches any ignoreWorkflows glob pattern.
func (c RepoConfig) IsWorkflowIgnored(workflowPath string) bool {
	base := filepath.Base(workflowPath)
	for _, pattern := range c.IgnoreWorkflows {
		if matched, _ := filepath.Match(pattern, base); matched {
			return true
		}
		if matched, _ := filepath.Match(pattern, workflowPath); matched {
			return true
		}
	}
	return false
}
