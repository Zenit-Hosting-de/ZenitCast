package schedule

import (
	"errors"
	"testing"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
)

func TestNextAttempt(t *testing.T) {
	now := time.Date(2026, 12, 7, 9, 0, 0, 0, time.UTC)
	backoff := time.Minute
	withAt := func(at time.Time) error {
		e := publish.Transient(publish.CodeRateLimit, "rate limited", nil)
		e.RetryAt = at
		return e
	}
	withAfter := func(d time.Duration) error {
		e := publish.Transient(publish.CodeRateLimit, "rate limited", nil)
		e.RetryAfter = d
		return e
	}
	cases := []struct {
		name string
		err  error
		want time.Time
	}{
		{"plain transient uses backoff", publish.Transient(publish.CodeServer, "x", nil), now.Add(backoff)},
		{"foreign error uses backoff", errors.New("boom"), now.Add(backoff)},
		{"retry-at later than backoff", withAt(now.Add(time.Hour)), now.Add(time.Hour)},
		{"retry-at earlier than backoff", withAt(now.Add(10 * time.Second)), now.Add(backoff)},
		{"retry-at in the past", withAt(now.Add(-time.Hour)), now.Add(backoff)},
		{"retry-after resolved against now", withAfter(5 * time.Minute), now.Add(5 * time.Minute)},
		{"retry-at wins over retry-after", func() error {
			e := withAt(now.Add(2 * time.Hour)).(*publish.Error)
			e.RetryAfter = 5 * time.Minute
			return e
		}(), now.Add(2 * time.Hour)},
	}
	for _, c := range cases {
		if got := nextAttempt(now, backoff, c.err); !got.Equal(c.want) {
			t.Errorf("%s: got %s, want %s", c.name, got, c.want)
		}
	}
}
