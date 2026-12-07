package publish

import (
	"context"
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
