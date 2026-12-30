package apperr_test

import (
	"errors"
	"io"
	"net/http"
	"testing"

	"github.com/trimci/trimci/internal/apperr"
)

func TestAppErr_TaxonomyAndWrapping(t *testing.T) {
	t.Parallel()

	root := io.ErrUnexpectedEOF
	err := apperr.Wrap(apperr.CodeStreamLimitExceeded, "logparser.ReadZip", "log exceeded 10MB cap", root).
		WithMeta("limit_bytes", 10485760)

	if !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("expected errors.Is to match wrapped io.ErrUnexpectedEOF")
	}
	if !apperr.IsCode(err, apperr.CodeStreamLimitExceeded) {
		t.Fatalf("expected CodeStreamLimitExceeded, got %s", apperr.CodeOf(err))
	}
	if err.Code.HTTPStatus() != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected 413 status, got %d", err.Code.HTTPStatus())
	}
	if err.Code.IsRetryable() {
		t.Fatalf("stream limit exceeded must not be retryable")
	}
	if err.Meta["limit_bytes"] != 10485760 {
		t.Fatalf("expected metadata preserved")
	}
}

func TestAppErr_EdgeCases(t *testing.T) {
	t.Parallel()

	// Edge case 1: Unknown/invalid error code falls back safely to CodeInternal.
	unknown := apperr.New(apperr.Code("made_up_code"), "pkg.Fn", "bad code")
	if unknown.Code != apperr.CodeInternal {
		t.Fatalf("expected fallback to CodeInternal, got %s", unknown.Code)
	}
	if unknown.Code.HTTPStatus() != http.StatusInternalServerError {
		t.Fatalf("expected 500, got %d", unknown.Code.HTTPStatus())
	}
	if !unknown.Code.IsRetryable() {
		t.Fatalf("expected CodeInternal to be retryable")
	}

	// Edge case 2: Nil error safety.
	if got := apperr.CodeOf(nil); got != "" {
		t.Fatalf("expected empty code for nil error, got %q", got)
	}
	var nilErr *apperr.Error
	if nilErr.Error() != "" || nilErr.Unwrap() != nil || nilErr.WithMeta("k", "v") != nil {
		t.Fatalf("expected nil *apperr.Error methods to be nil-safe")
	}

	// Edge case 3: Plain stdlib error defaults to CodeInternal.
	plain := errors.New("socket reset")
	if apperr.CodeOf(plain) != apperr.CodeInternal {
		t.Fatalf("expected CodeInternal for plain error, got %s", apperr.CodeOf(plain))
	}

	// Edge case 4: HTTP status & retryability table across codes.
	cases := []struct {
		code      apperr.Code
		status    int
		retryable bool
	}{
		{apperr.CodeInvalidInput, http.StatusBadRequest, false},
		{apperr.CodeUnauthorized, http.StatusUnauthorized, false},
		{apperr.CodeForbidden, http.StatusForbidden, false},
		{apperr.CodeSecurityRegression, http.StatusForbidden, false},
		{apperr.CodeNotFound, http.StatusNotFound, false},
		{apperr.CodeConflict, http.StatusConflict, false},
		{apperr.CodeInvalidStateTransition, http.StatusConflict, false},
		{apperr.CodeGone, http.StatusGone, false},
		{apperr.CodeRateLimited, http.StatusTooManyRequests, true},
		{apperr.CodeUpstreamGitHub, http.StatusBadGateway, true},
	}
	for _, tc := range cases {
		if !tc.code.IsValid() {
			t.Errorf("expected code %s to be valid", tc.code)
		}
		if got := tc.code.HTTPStatus(); got != tc.status {
			t.Errorf("code %s: expected status %d, got %d", tc.code, tc.status, got)
		}
		if got := tc.code.IsRetryable(); got != tc.retryable {
			t.Errorf("code %s: expected retryable=%v, got %v", tc.code, tc.retryable, got)
		}
	}
}
