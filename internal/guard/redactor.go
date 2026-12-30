package guard

import (
	"regexp"
	"strings"
)

// Compiled secret & PII value patterns (modeled after GitHub Secret Scanning & Stripe PII scrubbers).
var (
	// GitHub tokens (ghp_, gho_, ghu_, ghs_, ghr_, github_pat_)
	reGitHubToken = regexp.MustCompile(`\b(?:gh[pousr]_[A-Za-z0-9_]{20,255}|github_pat_[A-Za-z0-9_]{22,255})\b`)
	// AWS Access Key IDs (AKIA / ASIA)
	reAWSAccessKey = regexp.MustCompile(`\b(?:AKIA|ASIA)[0-9A-Z]{16}\b`)
	// Stripe live & test secret/restricted keys
	reStripeKey = regexp.MustCompile(`\b(?:sk|rk)_(?:live|test)_[A-Za-z0-9]{16,128}\b`)
	// Slack bot/user/webhook tokens
	reSlackToken = regexp.MustCompile(`\bxox[baprs]-[A-Za-z0-9-]{10,128}\b`)
	// OpenAI / Anthropic style sk- keys
	reAIKey = regexp.MustCompile(`\bsk-(?:proj-|ant-)?[A-Za-z0-9_-]{20,160}\b`)
	// JSON Web Tokens (3 base64url segments starting with eyJ)
	reJWT = regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{10,}\.eyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}\b`)
	// Basic-Auth credentials embedded inside URLs (https://user:secret@host)
	reURLBasicAuth = regexp.MustCompile(`(https?://[^/\s:@]+:)([^@\s/]+)(@)`)
	// PEM Private Key blocks
	rePEMBlock = regexp.MustCompile(`(?s)-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----.*?-----END [A-Z0-9 ]*PRIVATE KEY-----`)
	// Email addresses (PII)
	reEmailPII = regexp.MustCompile(`\b[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,24}\b`)
)

// SecretDetection identifies a hardcoded credential type discovered inside workflow YAML or logs.
type SecretDetection struct {
	Kind string `json:"kind"`
	Line int    `json:"line"`
}

// ScrubSecrets masks inline credentials (GitHub PATs, AWS keys, Stripe keys, Slack tokens, AI keys, JWTs,
// URL basic-auth passwords, and PEM keys) inside arbitrary strings before logging or rendering comments.
func ScrubSecrets(input string) string {
	if input == "" {
		return ""
	}
	out := input
	if strings.Contains(out, "-----BEGIN") {
		out = rePEMBlock.ReplaceAllString(out, "[REDACTED_PRIVATE_KEY]")
	}
	out = reGitHubToken.ReplaceAllString(out, "[REDACTED_GITHUB_TOKEN]")
	out = reAWSAccessKey.ReplaceAllString(out, "[REDACTED_AWS_KEY]")
	out = reStripeKey.ReplaceAllString(out, "[REDACTED_STRIPE_KEY]")
	out = reSlackToken.ReplaceAllString(out, "[REDACTED_SLACK_TOKEN]")
	out = reAIKey.ReplaceAllString(out, "[REDACTED_API_KEY]")
	out = reJWT.ReplaceAllString(out, "[REDACTED_JWT]")
	if strings.Contains(out, "://") && strings.Contains(out, "@") {
		out = reURLBasicAuth.ReplaceAllString(out, "${1}[REDACTED_PASSWORD]${3}")
	}
	return out
}

// ScrubSecretsAndPII scrubs both credentials and personal email addresses from untrusted log/error text.
func ScrubSecretsAndPII(input string) string {
	out := ScrubSecrets(input)
	if strings.ContainsRune(out, '@') {
		out = reEmailPII.ReplaceAllString(out, "[REDACTED_EMAIL]")
	}
	return out
}

// ScanHardcodedSecrets inspects raw workflow YAML lines for accidentally hardcoded plaintext credentials
// so TrimCI can alert maintainers without echoing the secret back into PR diffs or logs.
func ScanHardcodedSecrets(rawYAML []byte) []SecretDetection {
	var findings []SecretDetection
	lines := strings.Split(strings.ReplaceAll(string(rawYAML), "\r\n", "\n"), "\n")
	for idx, line := range lines {
		lineNum := idx + 1
		switch {
		case reGitHubToken.MatchString(line):
			findings = append(findings, SecretDetection{Kind: "github_token", Line: lineNum})
		case reAWSAccessKey.MatchString(line):
			findings = append(findings, SecretDetection{Kind: "aws_access_key", Line: lineNum})
		case reStripeKey.MatchString(line):
			findings = append(findings, SecretDetection{Kind: "stripe_secret_key", Line: lineNum})
		case reSlackToken.MatchString(line):
			findings = append(findings, SecretDetection{Kind: "slack_token", Line: lineNum})
		case reJWT.MatchString(line):
			findings = append(findings, SecretDetection{Kind: "jwt", Line: lineNum})
		case reURLBasicAuth.MatchString(line):
			findings = append(findings, SecretDetection{Kind: "url_password", Line: lineNum})
		case reAIKey.MatchString(line):
			findings = append(findings, SecretDetection{Kind: "api_secret_key", Line: lineNum})
		case strings.Contains(line, "-----BEGIN") && strings.Contains(line, "PRIVATE KEY-----"):
			findings = append(findings, SecretDetection{Kind: "pem_private_key", Line: lineNum})
		}
	}
	return findings
}
