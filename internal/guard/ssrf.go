package guard

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"syscall"
	"time"

	"github.com/trimci/trimci/internal/apperr"
)

// ValidateExternalHTTPSURL validates user-supplied outbound webhook/API URLs (e.g. Slack webhooks, GHE base URLs)
// rejecting non-HTTPS schemes, embedded credentials, localhost, and private/metadata literal IPs.
func ValidateExternalHTTPSURL(rawURL string, allowedHostSuffixes []string) (*url.URL, error) {
	const op = "guard.ValidateExternalHTTPSURL"
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return nil, apperr.New(apperr.CodeInvalidInput, op, "empty outbound URL")
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Host == "" {
		return nil, apperr.New(apperr.CodeInvalidInput, op, "malformed outbound URL")
	}
	if !strings.EqualFold(parsed.Scheme, "https") {
		return nil, apperr.New(apperr.CodeForbidden, op, "outbound URL must use https:// scheme")
	}
	if parsed.User != nil {
		return nil, apperr.New(apperr.CodeForbidden, op, "outbound URL must not embed userinfo credentials")
	}

	host := strings.ToLower(parsed.Hostname())
	if host == "localhost" || strings.HasSuffix(host, ".localhost") || strings.HasSuffix(host, ".internal") || strings.HasSuffix(host, ".local") {
		return nil, apperr.New(apperr.CodeForbidden, op, "outbound URL points to restricted internal hostname")
	}
	if ip, parseIPErr := netip.ParseAddr(host); parseIPErr == nil {
		if IsRestrictedIP(ip) {
			return nil, apperr.New(apperr.CodeForbidden, op, "outbound URL points to private, loopback, or cloud-metadata IP")
		}
	}

	if len(allowedHostSuffixes) > 0 {
		matched := false
		for _, suffix := range allowedHostSuffixes {
			s := strings.ToLower(strings.TrimSpace(suffix))
			if host == s || strings.HasSuffix(host, "."+strings.TrimPrefix(s, ".")) {
				matched = true
				break
			}
		}
		if !matched {
			return nil, apperr.New(apperr.CodeForbidden, op, "outbound URL host is not in allowlist")
		}
	}
	return parsed, nil
}

// IsRestrictedIP returns true for loopback, RFC1918 private, CGNAT (100.64.0.0/10),
// link-local / AWS/GCP/Azure cloud metadata (169.254.169.254 / fe80::/10), multicast, and unspecified IPs.
func IsRestrictedIP(addr netip.Addr) bool {
	addr = addr.Unmap()
	if !addr.IsValid() ||
		addr.IsLoopback() ||
		addr.IsPrivate() ||
		addr.IsLinkLocalUnicast() ||
		addr.IsLinkLocalMulticast() ||
		addr.IsMulticast() ||
		addr.IsUnspecified() {
		return true
	}
	// Block Carrier-Grade NAT (100.64.0.0/10 — used by Alibaba/Tailscale/cloud internal networks)
	cgnat := netip.MustParsePrefix("100.64.0.0/10")
	if cgnat.Contains(addr) {
		return true
	}
	return false
}

// NewSSRFSafeHTTPClient constructs an *http.Client that inspects resolved socket peer IPs inside
// `net.Dialer.Control` AFTER DNS resolution — defeating both direct private-IP SSRF and DNS-rebinding attacks!
func NewSSRFSafeHTTPClient(timeout time.Duration) *http.Client {
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	dialer := &net.Dialer{
		Timeout:   8 * time.Second,
		KeepAlive: 30 * time.Second,
		Control: func(_, address string, _ syscall.RawConn) error {
			host, _, err := net.SplitHostPort(address)
			if err != nil {
				return apperr.Wrap(apperr.CodeForbidden, "guard.SSRFDialControl", "invalid dial address", err)
			}
			ip, err := netip.ParseAddr(host)
			if err != nil {
				return apperr.Wrap(apperr.CodeForbidden, "guard.SSRFDialControl", "unparseable resolved IP", err)
			}
			if IsRestrictedIP(ip) {
				return apperr.New(apperr.CodeForbidden, "guard.SSRFDialControl",
					fmt.Sprintf("blocked SSRF connection to restricted IP %s", ip.String()))
			}
			return nil
		},
	}

	transport := &http.Transport{
		DialContext:           dialer.DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          32,
		IdleConnTimeout:       60 * time.Second,
		TLSHandshakeTimeout:   8 * time.Second,
		ResponseHeaderTimeout: 10 * time.Second,
	}

	return &http.Client{
		Transport: transport,
		Timeout:   timeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 3 {
				return apperr.New(apperr.CodeForbidden, "guard.CheckRedirect", "too many HTTP redirects")
			}
			if !strings.EqualFold(req.URL.Scheme, "https") {
				return apperr.New(apperr.CodeForbidden, "guard.CheckRedirect", "refusing redirect to non-HTTPS URL")
			}
			return nil
		},
	}
}

var _ = context.Background
