// Package apperr defines the single error type that maps to the API error envelope.
package apperr

import (
	"errors"
	"fmt"
	"net/http"
)

type Error struct {
	Status     int
	Code       string
	Message    string
	Details    any
	RetryAfter int // seconds; sets Retry-After when > 0
	cause      error
}

func (e *Error) Error() string {
	if e.cause != nil {
		return fmt.Sprintf("%s: %s: %v", e.Code, e.Message, e.cause)
	}
	return e.Code + ": " + e.Message
}

func (e *Error) Unwrap() error { return e.cause }

func New(status int, code, message string) *Error {
	return &Error{Status: status, Code: code, Message: message}
}

func (e *Error) WithDetails(d any) *Error      { c := *e; c.Details = d; return &c }
func (e *Error) WithCause(err error) *Error    { c := *e; c.cause = err; return &c }
func (e *Error) WithRetryAfter(sec int) *Error { c := *e; c.RetryAfter = sec; return &c }

func BadRequest(msg string) *Error   { return New(http.StatusBadRequest, "bad_request", msg) }
func Unauthorized(msg string) *Error { return New(http.StatusUnauthorized, "unauthorized", msg) }
func Forbidden(msg string) *Error    { return New(http.StatusForbidden, "forbidden", msg) }
func NotFound(what string) *Error    { return New(http.StatusNotFound, "not_found", what+" not found") }
func Conflict(code, msg string) *Error {
	return New(http.StatusConflict, code, msg)
}
func Internal(err error) *Error {
	return New(http.StatusInternalServerError, "internal", "internal server error").WithCause(err)
}
func Unavailable(code, msg string) *Error {
	return New(http.StatusServiceUnavailable, code, msg)
}
func NotImplemented(msg string) *Error {
	return New(http.StatusNotImplemented, "not_implemented", msg)
}
func TooMany(msg string, retryAfter int) *Error {
	return New(http.StatusTooManyRequests, "rate_limited", msg).WithRetryAfter(retryAfter)
}

// Validation builds a 422 with per-field messages.
func Validation(fields map[string]string) *Error {
	return New(http.StatusUnprocessableEntity, "validation_failed", "validation failed").WithDetails(fields)
}

// MissingPermission is the 403 returned by permission guards.
func MissingPermission(perm string) *Error {
	return New(http.StatusForbidden, "forbidden", "missing permission: "+perm).
		WithDetails(map[string]string{"permission": perm})
}

// From converts any error into *Error (unknown errors become 500).
func From(err error) *Error {
	var ae *Error
	if errors.As(err, &ae) {
		return ae
	}
	return Internal(err)
}

func Is(err error, code string) bool {
	var ae *Error
	return errors.As(err, &ae) && ae.Code == code
}
