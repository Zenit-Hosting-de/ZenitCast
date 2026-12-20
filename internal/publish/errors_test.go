package publish

import (
	"errors"
	"testing"
	"time"
)

func TestRetryAfter(t *testing.T) {
	if d, ok := RetryAfter(nil); ok || d != 0 {
		t.Fatalf("nil: got (%v, %v), want (0, false)", d, ok)
	}
	if d, ok := RetryAfter(errors.New("plain")); ok || d != 0 {
		t.Fatalf("plain: got (%v, %v), want (0, false)", d, ok)
	}

	// Explicit RetryAfter takes precedence.
	err := &Error{
		Kind:       KindTransient,
		Code:       CodeRateLimit,
		RetryAfter: 15 * time.Second,
		RetryAt:    time.Now().Add(time.Hour),
	}
	if d, ok := RetryAfter(err); !ok || d != 15*time.Second {
		t.Fatalf("explicit RetryAfter: got (%v, %v), want (15s, true)", d, ok)
	}

	// Falls back to time.Until(RetryAt) when RetryAfter <= 0 and RetryAt is in the future.
	futureErr := &Error{
		Kind:    KindTransient,
		Code:    CodeRateLimit,
		RetryAt: time.Now().Add(2 * time.Second),
	}
	if d, ok := RetryAfter(futureErr); !ok || d <= 0 || d > 2*time.Second+100*time.Millisecond {
		t.Fatalf("future RetryAt fallback: got (%v, %v)", d, ok)
	}

	// Past RetryAt returns (0, false).
	pastErr := &Error{
		Kind:    KindTransient,
		Code:    CodeRateLimit,
		RetryAt: time.Now().Add(-time.Second),
	}
	if d, ok := RetryAfter(pastErr); ok || d != 0 {
		t.Fatalf("past RetryAt: got (%v, %v), want (0, false)", d, ok)
	}
}
