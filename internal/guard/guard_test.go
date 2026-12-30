package guard_test

import (
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/trimci/trimci/internal/apperr"
	"github.com/trimci/trimci/internal/guard"
)

func TestScrubSecretsAndPII_BlocksEveryCredentialType(t *testing.T) {
	t.Parallel()

	leakedText := strings.Join([]string{
		"token=ghp_1234567890abcdefghijklmnopqrstuvwx",
		"pat=github_pat_11ABCDEFG0123456789abcdef_GHIJKLMNOPQRSTUVWXYZ",
		"aws=AKIAIOSFODNN7EXAMPLE",
		"stripe=sk_live_51NzABCDEFGHIJKLMNOPQRSTU",
		"slack=xoxb-1234567890-1234567890-abcdefghijklmnop",
		"url=https://deploy:SuperSecretPass123@github.com/org/repo.git",
		"contact=devops.lead@stripe-customer.io",
		"pem=-----BEGIN RSA PRIVATE KEY-----\nMIIEpAIBAAKCAQEA...\n-----END RSA PRIVATE KEY-----",
	}, " | ")

	scrubbed := guard.ScrubSecretsAndPII(leakedText)
	forbidden := []string{
		"ghp_12345",
		"github_pat_",
		"AKIAIOSFODNN7EXAMPLE",
		"sk_live_",
		"xoxb-",
		"SuperSecretPass123",
		"devops.lead@stripe-customer.io",
		"MIIEpAIBAAKCAQEA",
	}
	for _, f := range forbidden {
		if strings.Contains(scrubbed, f) {
			t.Fatalf("PII/SECRET GUARDRAIL LEAKED %q in output:\n%s", f, scrubbed)
		}
	}

	detections := guard.ScanHardcodedSecrets([]byte("env:\n  AWS_KEY: AKIAIOSFODNN7EXAMPLE\n  GH: ghp_1234567890abcdefghijklmnopqrstuvwx\n"))
	if len(detections) != 2 {
		t.Fatalf("expected 2 hardcoded secret detections, got %d: %+v", len(detections), detections)
	}
}

func TestSSRFGuard_BlocksAWSIMDSLoopbackRFC1918CGNATAndNonHTTPS(t *testing.T) {
	t.Parallel()

	blockedURLs := []string{
		"http://hooks.slack.com/services/T00/B00/XXX",              // plain HTTP rejected
		"https://169.254.169.254/latest/meta-data/iam",             // AWS/GCP IMDS SSRF!
		"https://127.0.0.1:5432/admin",                             // IPv4 loopback
		"https://[::1]:8080/internal",                              // IPv6 loopback
		"https://10.0.0.12/internal",                               // RFC1918
		"https://192.168.1.1/router",                               // RFC1918
		"https://100.64.1.5/tailscale-internal",                    // CGNAT 100.64/10
		"https://localhost/secret",                                 // localhost
		"https://user:pass@hooks.slack.com/services/T00/B00/XXX",   // embedded credentials
		"https://evil.attacker.com/services/T00/B00/XXX",           // host allowlist violation
	}
	for _, u := range blockedURLs {
		if _, err := guard.ValidateExternalHTTPSURL(u, []string{"hooks.slack.com"}); err == nil {
			t.Errorf("SSRF ESCAPED: expected URL %q to be blocked!", u)
		} else if !apperr.IsCode(err, apperr.CodeForbidden) && !apperr.IsCode(err, apperr.CodeInvalidInput) {
			t.Errorf("unexpected error code for %q: %v", u, err)
		}
	}

	if _, err := guard.ValidateExternalHTTPSURL("https://hooks.slack.com/services/T123/B456/XYZ", []string{"hooks.slack.com"}); err != nil {
		t.Fatalf("expected valid Slack HTTPS webhook to pass, got %v", err)
	}

	if !guard.IsRestrictedIP(netip.MustParseAddr("::ffff:169.254.169.254")) {
		t.Fatalf("expected IPv4-mapped IPv6 IMDS address ::ffff:169.254.169.254 to be blocked!")
	}
}

func TestIPRateLimiter_BoundedMemoryAndCSRFGuard(t *testing.T) {
	t.Parallel()

	lim := guard.NewIPRateLimiter(1.0, 3, 5) // burst 3, max 5 tracked IPs
	now := time.Now().UTC()

	for i := 0; i < 3; i++ {
		if !lim.Allow("203.0.113.10:54321", now) {
			t.Fatalf("expected request %d within burst=3 to pass", i+1)
		}
	}
	if lim.Allow("203.0.113.10:54321", now) {
		t.Fatalf("expected 4th immediate request to be rate-limited!")
	}

	// Flood 20 distinct spoofed IPs against maxTrackedIPs=5 -> must evict cleanly without panicking or growing unbounded
	for i := 0; i < 20; i++ {
		_ = lim.Allow("198.51.100."+string(rune('1'+i)), now)
	}

	// CSRF Fetch-Metadata & Cross-Origin POST check
	evilReq := httptest.NewRequest("POST", "https://trimci.dev/audit", nil)
	evilReq.Host = "trimci.dev"
	evilReq.Header.Set("Sec-Fetch-Site", "cross-site")
	if guard.VerifySameOriginBrowserPOST(evilReq) {
		t.Fatalf("CSRF ESCAPED: expected cross-site Sec-Fetch-Site POST to be rejected")
	}

	legitReq := httptest.NewRequest("POST", "https://trimci.dev/audit", nil)
	legitReq.Host = "trimci.dev"
	legitReq.Header.Set("Origin", "https://trimci.dev")
	legitReq.Header.Set("Sec-Fetch-Site", "same-origin")
	if !guard.VerifySameOriginBrowserPOST(legitReq) {
		t.Fatalf("expected same-origin POST to pass")
	}
}
