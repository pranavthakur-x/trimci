package web

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/trimci/trimci/internal/apperr"
)

const stripeReplayTolerance = 5 * time.Minute

// VerifyStripeSignature validates Stripe's `Stripe-Signature` header (`t=<ts>,v1=<hex>`)
// with constant-time HMAC comparison and a strict 5-minute replay-attack window.
func VerifyStripeSignature(webhookSecret string, sigHeader string, payload []byte, now time.Time) error {
	const op = "web.VerifyStripeSignature"
	if strings.TrimSpace(webhookSecret) == "" {
		return apperr.New(apperr.CodeUnauthorized, op, "stripe webhook secret is not configured")
	}
	if strings.TrimSpace(sigHeader) == "" {
		return apperr.New(apperr.CodeUnauthorized, op, "missing Stripe-Signature header")
	}

	var timestampStr string
	var v1Sigs []string
	for _, part := range strings.Split(sigHeader, ",") {
		kv := strings.SplitN(strings.TrimSpace(part), "=", 2)
		if len(kv) != 2 {
			continue
		}
		switch kv[0] {
		case "t":
			timestampStr = kv[1]
		case "v1":
			v1Sigs = append(v1Sigs, kv[1])
		}
	}

	if timestampStr == "" || len(v1Sigs) == 0 {
		return apperr.New(apperr.CodeUnauthorized, op, "malformed Stripe-Signature header")
	}

	tsUnix, err := strconv.ParseInt(timestampStr, 10, 64)
	if err != nil {
		return apperr.New(apperr.CodeUnauthorized, op, "invalid Stripe-Signature timestamp")
	}
	sigTime := time.Unix(tsUnix, 0).UTC()
	diff := now.UTC().Sub(sigTime)
	if diff < 0 {
		diff = -diff
	}
	if diff > stripeReplayTolerance {
		return apperr.New(apperr.CodeUnauthorized, op, "stripe webhook timestamp outside 5m replay window")
	}

	signedPayload := fmt.Sprintf("%s.%s", timestampStr, string(payload))
	mac := hmac.New(sha256.New, []byte(webhookSecret))
	_, _ = mac.Write([]byte(signedPayload))
	expected := mac.Sum(nil)

	for _, candHex := range v1Sigs {
		candBytes, hexErr := hex.DecodeString(candHex)
		if hexErr == nil && hmac.Equal(candBytes, expected) {
			return nil
		}
	}
	return apperr.New(apperr.CodeUnauthorized, op, "stripe HMAC-SHA256 signature mismatch")
}

// ComputeStripeSignature builds a valid `t=<unix>,v1=<hex>` header for deterministic unit tests.
func ComputeStripeSignature(secret string, payload []byte, ts time.Time) string {
	tStr := strconv.FormatInt(ts.UTC().Unix(), 10)
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(tStr + "." + string(payload)))
	return "t=" + tStr + ",v1=" + hex.EncodeToString(mac.Sum(nil))
}
