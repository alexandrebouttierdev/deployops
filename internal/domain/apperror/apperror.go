// Package apperror defines the error vocabulary shared by the domain and use
// cases. An *Error carries a Kind that delivery layers translate into a
// transport-level status, and a Message that is safe to expose to clients.
// The wrapped cause is for logs only and must never be exposed.
package apperror

import (
	"errors"
	"time"
)

// Kind classifies an error independently of any transport.
type Kind string

const (
	KindValidation   Kind = "validation"
	KindNotFound     Kind = "not_found"
	KindConflict     Kind = "conflict"
	KindUnauthorized Kind = "unauthorized"
	KindForbidden    Kind = "forbidden"
	KindUnavailable  Kind = "unavailable"
	KindRateLimited  Kind = "rate_limited"
)

// Detail describes one precise problem, typically an invalid input field.
type Detail struct {
	Field   string
	Message string
}

// Error is an error whose Kind and Message may be shown to clients.
type Error struct {
	Kind    Kind
	Message string
	Details []Detail
	// RetryAfter tells the client when to retry, for KindRateLimited.
	RetryAfter time.Duration
	cause      error
}

// New returns an error of the given kind with a client-safe message.
func New(kind Kind, message string, details ...Detail) *Error {
	return &Error{Kind: kind, Message: message, Details: details}
}

// Wrap returns an error of the given kind that keeps cause for logging and
// errors.Is/As, without exposing it in Message.
func Wrap(kind Kind, message string, cause error) *Error {
	return &Error{Kind: kind, Message: message, cause: cause}
}

// RateLimited returns a KindRateLimited error advising to retry after d.
func RateLimited(message string, d time.Duration) *Error {
	return &Error{Kind: KindRateLimited, Message: message, RetryAfter: d}
}

func (e *Error) Error() string {
	if e.cause != nil {
		return e.Message + ": " + e.cause.Error()
	}
	return e.Message
}

func (e *Error) Unwrap() error { return e.cause }

// As reports whether err's chain contains an *Error and returns it.
func As(err error) (*Error, bool) {
	var appErr *Error
	if errors.As(err, &appErr) {
		return appErr, true
	}
	return nil, false
}
