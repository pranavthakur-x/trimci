package apperr

import (
	"errors"
	"fmt"
	"net/http"
)

// Code represents a machine-readable Stripe-style error taxonomy code.
type Code string

const (
	CodeInvalidInput           Code = "invalid_input"
	CodeNotFound               Code = "not_found"
	CodeConflict               Code = "conflict"
	CodeInvalidStateTransition Code = "invalid_state_transition"
	CodeRateLimited            Code = "rate_limited"
	CodeUnauthorized           Code = "unauthorized"
	CodeForbidden              Code = "forbidden"
	CodeValidationFailed       Code = "validation_failed"
	CodeSecurityRegression     Code = "security_regression"
	CodeDiffHygieneViolation   Code = "diff_hygiene_violation"
	CodeUpstreamGitHub         Code = "upstream_github_error"
	CodeGone                   Code = "resource_gone"
	CodeStreamLimitExceeded    Code = "stream_limit_exceeded"
	CodeInternal               Code = "internal_error"
)

// IsValid checks whether the error code belongs to the registered taxonomy.
func (c Code) IsValid() bool {
	switch c {
	case CodeInvalidInput,
		CodeNotFound,
		CodeConflict,
		CodeInvalidStateTransition,
		CodeRateLimited,
		CodeUnauthorized,
		CodeForbidden,
		CodeValidationFailed,
		CodeSecurityRegression,
		CodeDiffHygieneViolation,
		CodeUpstreamGitHub,
		CodeGone,
		CodeStreamLimitExceeded,
		CodeInternal:
		return true
	default:
		return false
	}
}

// HTTPStatus maps domain error codes deterministically to HTTP response codes.
func (c Code) HTTPStatus() int {
	switch c {
	case CodeInvalidInput, CodeValidationFailed, CodeDiffHygieneViolation:
		return http.StatusBadRequest
	case CodeUnauthorized:
		return http.StatusUnauthorized
	case CodeForbidden, CodeSecurityRegression:
		return http.StatusForbidden
	case CodeNotFound:
		return http.StatusNotFound
	case CodeConflict, CodeInvalidStateTransition:
		return http.StatusConflict
	case CodeGone:
		return http.StatusGone
	case CodeStreamLimitExceeded:
		return http.StatusRequestEntityTooLarge
	case CodeRateLimited:
		return http.StatusTooManyRequests
	case CodeUpstreamGitHub:
		return http.StatusBadGateway
	default:
		return http.StatusInternalServerError
	}
}

// IsRetryable reports whether background workers should retry jobs failing with this code.
func (c Code) IsRetryable() bool {
	switch c {
	case CodeRateLimited, CodeUpstreamGitHub, CodeInternal:
		return true
	default:
		return false
	}
}

// Error is the canonical structured domain error used across TrimCI.
type Error struct {
	Code    Code
	Op      string
	Message string
	Meta    map[string]any
	Cause   error
}

// New constructs a new typed Error without an underlying cause.
func New(code Code, op, message string) *Error {
	if !code.IsValid() {
		code = CodeInternal
	}
	return &Error{
		Code:    code,
		Op:      op,
		Message: message,
	}
}

// Wrap constructs a typed Error wrapping an underlying root cause.
func Wrap(code Code, op, message string, cause error) *Error {
	if !code.IsValid() {
		code = CodeInternal
	}
	return &Error{
		Code:    code,
		Op:      op,
		Message: message,
		Cause:   cause,
	}
}

// WithMeta attaches structured diagnostic key-values to the Error.
func (e *Error) WithMeta(key string, val any) *Error {
	if e == nil {
		return nil
	}
	if e.Meta == nil {
		e.Meta = make(map[string]any, 2)
	}
	e.Meta[key] = val
	return e
}

// Error implements the standard Go error interface.
func (e *Error) Error() string {
	if e == nil {
		return ""
	}
	if e.Cause != nil {
		return fmt.Sprintf("[%s] %s: %s: %v", e.Code, e.Op, e.Message, e.Cause)
	}
	return fmt.Sprintf("[%s] %s: %s", e.Code, e.Op, e.Message)
}

// Unwrap supports standard library errors.Is and errors.As traversal.
func (e *Error) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Cause
}

// CodeOf extracts the typed apperr.Code from any error chain, defaulting to CodeInternal.
func CodeOf(err error) Code {
	if err == nil {
		return ""
	}
	var target *Error
	if errors.As(err, &target) && target != nil {
		return target.Code
	}
	return CodeInternal
}

// IsCode reports whether err or any error in its chain has the given apperr.Code.
func IsCode(err error, code Code) bool {
	return CodeOf(err) == code
}
