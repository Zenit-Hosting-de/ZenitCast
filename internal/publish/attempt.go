package publish

import (
	"context"
	"encoding/json"
	"time"
)

// Attempt describes the publication attempt a Connector.Publish call belongs
// to. The scheduler attaches it to the context (WithAttempt) so that
// connectors without a platform idempotency key can tell a first attempt
// from a retry across processes.
type Attempt struct {
	// Number is 1 for the first attempt of an idempotency key and grows
	// with every retry.
	Number int
	// FirstAttemptAt is when the first attempt of the idempotency key
	// started (zero if unknown). Anything an earlier attempt posted was
	// created after it, so connectors that look for an earlier attempt's
	// post can ignore older posts (e.g. of an earlier repetition of a
	// recurring draft).
	FirstAttemptAt time.Time
	// State is what an earlier attempt of the idempotency key stored with
	// SaveState (nil if nothing), e.g. the createdAt of a record that may
	// exist although the attempt failed.
	State json.RawMessage
	// SaveState persists connector state for later attempts of the
	// idempotency key, which may run on another instance or after a
	// restart. Nil when the caller cannot persist state.
	SaveState func(ctx context.Context, state json.RawMessage) error
}

type attemptKey struct{}

// WithAttempt returns a context carrying a.
func WithAttempt(ctx context.Context, a Attempt) context.Context {
	return context.WithValue(ctx, attemptKey{}, a)
}

// AttemptFrom returns the attempt attached with WithAttempt.
func AttemptFrom(ctx context.Context) (Attempt, bool) {
	a, ok := ctx.Value(attemptKey{}).(Attempt)
	return a, ok
}
