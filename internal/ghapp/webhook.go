package ghapp

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"strings"

	"github.com/trimci/trimci/internal/apperr"
)

const (
	MaxWebhookPayloadBytes = 10 * 1024 * 1024 // 10 MiB GitHub webhook cap
	TrimCIBranchPrefix     = "trimci/opt-"
)

// VerifyWebhookSignature validates GitHub's `X-Hub-Signature-256` header (`sha256=<hex>`)
// using constant-time `hmac.Equal` to defeat timing side-channel attacks.
func VerifyWebhookSignature(secret []byte, signatureHeader string, payload []byte) error {
	const op = "ghapp.VerifyWebhookSignature"
	if len(secret) == 0 {
		return apperr.New(apperr.CodeUnauthorized, op, "webhook secret is not configured")
	}
	if len(payload) > MaxWebhookPayloadBytes {
		return apperr.New(apperr.CodeStreamLimitExceeded, op, "webhook payload exceeds 10 MiB limit")
	}
	sig := strings.TrimSpace(signatureHeader)
	if !strings.HasPrefix(sig, "sha256=") {
		return apperr.New(apperr.CodeUnauthorized, op, "missing or invalid X-Hub-Signature-256 prefix")
	}
	providedMAC, err := hex.DecodeString(strings.TrimPrefix(sig, "sha256="))
	if err != nil || len(providedMAC) != sha256.Size {
		return apperr.New(apperr.CodeUnauthorized, op, "malformed X-Hub-Signature-256 hex digest")
	}

	mac := hmac.New(sha256.New, secret)
	_, _ = mac.Write(payload)
	expectedMAC := mac.Sum(nil)

	if !hmac.Equal(providedMAC, expectedMAC) {
		return apperr.New(apperr.CodeUnauthorized, op, "webhook HMAC-SHA256 signature mismatch")
	}
	return nil
}

// ComputeWebhookSignature generates `sha256=<hex>` for testing and internal verification.
func ComputeWebhookSignature(secret, payload []byte) string {
	mac := hmac.New(sha256.New, secret)
	_, _ = mac.Write(payload)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

// IsTrimCIBotBranch reports whether a git branch belongs to TrimCI's own optimization PRs
// so waste ingestion never enters a recursive self-optimization loop.
func IsTrimCIBotBranch(branch string) bool {
	trimmed := strings.TrimPrefix(strings.TrimSpace(branch), "refs/heads/")
	return strings.HasPrefix(trimmed, TrimCIBranchPrefix)
}

// IsTrimCIBotActor reports whether a GitHub event actor is TrimCI's own bot identity.
func IsTrimCIBotActor(login string) bool {
	low := strings.ToLower(strings.TrimSpace(login))
	if low == "trimci[bot]" || low == "app/trimci" {
		return true
	}
	if strings.HasPrefix(low, "trimci-") && strings.HasSuffix(low, "[bot]") {
		return true
	}
	if strings.HasPrefix(low, "app/trimci-") {
		return true
	}
	return false
}
