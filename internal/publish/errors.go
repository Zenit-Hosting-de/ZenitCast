package publish

import (
	"context"
	"errors"
	"net"
	"strings"
	"time"
)

// Kind classifies a connector error for the scheduler.
type Kind int

const (
	// KindPermanent errors must not be retried (FAILED with message in UI).
	KindPermanent Kind = iota
	// KindTransient errors may be retried, after RetryAfter if set.
	KindTransient
)

func (k Kind) String() string {
	if k == KindTransient {
		return "transient"
	}
	return "permanent"
}

// Error codes. They let callers react without parsing messages, e.g. mark an
// account "expired" on CodeAuth.
const (
	CodeNetwork          = "network"           // connection failed or timed out
	CodeRateLimit        = "rate-limit"        // HTTP 429
	CodeServer           = "server"            // HTTP 5xx, 408
	CodeAuth             = "auth"              // HTTP 401/403: credentials invalid or revoked
	CodeNotFound         = "not-found"         // HTTP 404/410: e.g. post or webhook deleted
	CodeRejected         = "rejected"          // other HTTP 4xx: content refused
	CodeInvalidResponse  = "invalid-response"  // 2xx with an unreadable body
	CodeInvalidAccount   = "invalid-account"   // missing or malformed credentials/settings
	CodeInvalidContent   = "invalid-content"   // content failed local validation
	CodePlatformDisabled = "platform-disabled" // platform turned off in the platforms document
	CodeMissed           = "missed"            // planned time lies too far back (downtime), not posted
	CodeUncertain        = "uncertain"         // earlier attempt may have succeeded; manual check needed
)

// Error is the error type returned by connectors. Message is safe to show in
// the UI and to log: it never contains tokens or webhook URLs.
type Error struct {
	Kind       Kind
	Code       string
	Status     int           // HTTP status, 0 if none
	RetryAfter time.Duration // suggested wait before retrying, 0 if unknown
	RetryAt    time.Time     // RetryAfter as an absolute time, zero if unknown
	Message    string
	Err        error // underlying cause, already redacted
}

func (e *Error) Error() string {
	msg := e.Message
	if e.Err != nil {
		if msg == "" {
			msg = e.Err.Error()
		} else {
			msg = strings.TrimSuffix(msg, ".") + ": " + e.Err.Error()
		}
	}
	return msg
}

func (e *Error) Unwrap() error { return e.Err }

// Transient creates a retryable error.
func Transient(code, msg string, err error) *Error {
	return &Error{Kind: KindTransient, Code: code, Message: msg, Err: err}
}

// Permanent creates a non-retryable error.
func Permanent(code, msg string, err error) *Error {
	return &Error{Kind: KindPermanent, Code: code, Message: msg, Err: err}
}

// IsTransient reports whether err may succeed when retried. Errors that are
// not *Error count as transient when they are network errors or context
// deadlines, permanent otherwise.
func IsTransient(err error) bool {
	if err == nil {
		return false
	}
	var pe *Error
	if errors.As(err, &pe) {
		return pe.Kind == KindTransient
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var ne net.Error
	return errors.As(err, &ne)
}

// RetryAfter returns the wait suggested by the platform (from Retry-After or
// rate-limit headers), if any.
func RetryAfter(err error) (time.Duration, bool) {
	var pe *Error
	if !errors.As(err, &pe) {
		return 0, false
	}
	if pe.RetryAfter > 0 {
		return pe.RetryAfter, true
	}
	if !pe.RetryAt.IsZero() {
		if d := time.Until(pe.RetryAt); d > 0 {
			return d, true
		}
	}
	return 0, false
}

// RetryAt returns the earliest time the platform allows a retry, if known.
// Errors that only carry RetryAfter are resolved against now.
func RetryAt(err error, now time.Time) (time.Time, bool) {
	var pe *Error
	if !errors.As(err, &pe) {
		return time.Time{}, false
	}
	if !pe.RetryAt.IsZero() {
		return pe.RetryAt, true
	}
	if pe.RetryAfter > 0 {
		return now.Add(pe.RetryAfter), true
	}
	return time.Time{}, false
}

// ErrorCode returns the Code of a connector error, or "" for other errors.
func ErrorCode(err error) string {
	var pe *Error
	if errors.As(err, &pe) {
		return pe.Code
	}
	return ""
}
