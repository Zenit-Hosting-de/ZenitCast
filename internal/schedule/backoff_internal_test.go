package schedule

import (
	"math"
	"testing"
	"time"
)

func TestRetryPolicyBackoff(t *testing.T) {
	p := RetryPolicy{MaxAttempts: 5, InitialBackoff: 30 * time.Second, Multiplier: 2, MaxBackoff: 5 * time.Minute}
	cases := []struct {
		name    string
		p       RetryPolicy
		attempt int
		want    time.Duration
	}{
		{"attempt 0 behaves like the first", p, 0, 30 * time.Second},
		{"first attempt", p, 1, 30 * time.Second},
		{"second attempt doubles", p, 2, time.Minute},
		{"fourth attempt", p, 4, 4 * time.Minute},
		{"capped at max", p, 5, 5 * time.Minute},
		{"far beyond max stays capped", p, 1000, 5 * time.Minute},
		{"initial above max is capped", RetryPolicy{InitialBackoff: time.Hour, Multiplier: 2, MaxBackoff: time.Minute}, 1, time.Minute},
		{"multiplier 1 is constant", RetryPolicy{InitialBackoff: time.Minute, Multiplier: 1, MaxBackoff: time.Hour}, 50, time.Minute},
		{"fractional multiplier", RetryPolicy{InitialBackoff: time.Minute, Multiplier: 1.5, MaxBackoff: time.Hour}, 3, 135 * time.Second},
		{"maxInt64 cap never wraps negative", RetryPolicy{InitialBackoff: 30 * time.Second, Multiplier: 2, MaxBackoff: time.Duration(math.MaxInt64)}, 100, time.Duration(math.MaxInt64)},
		{"huge multiplier caps at max", RetryPolicy{InitialBackoff: time.Second, Multiplier: 1e20, MaxBackoff: 5 * time.Minute}, 2, 5 * time.Minute},
		{"inf multiplier caps at max", RetryPolicy{InitialBackoff: time.Second, Multiplier: math.Inf(1), MaxBackoff: 5 * time.Minute}, 2, 5 * time.Minute},
		{"nan multiplier keeps initial", RetryPolicy{InitialBackoff: time.Second, Multiplier: math.NaN(), MaxBackoff: 5 * time.Minute}, 3, time.Second},
		{"negative initial returns zero", RetryPolicy{InitialBackoff: -time.Second, Multiplier: 2, MaxBackoff: time.Minute}, 2, 0},
		{"non-positive max returns zero", RetryPolicy{InitialBackoff: time.Second, Multiplier: 2, MaxBackoff: 0}, 2, 0},
	}
	for _, c := range cases {
		if got := c.p.Backoff(c.attempt); got != c.want {
			t.Errorf("%s: Backoff(%d) = %s, want %s", c.name, c.attempt, got, c.want)
		}
	}
}

func TestConfigDefaults(t *testing.T) {
	var c Config
	c.defaults()
	if c.Prefix != "zc:" || c.Clock == nil || c.Logger == nil || c.Tick != 15*time.Second ||
		c.ClaimBatch != 10 || c.Workers != 4 || c.PastTolerance != time.Minute || c.StuckAfter != 2*time.Minute {
		t.Fatalf("defaults: %+v", c)
	}
	if c.Retry != (RetryPolicy{MaxAttempts: 5, InitialBackoff: 30 * time.Second, Multiplier: 2, MaxBackoff: 30 * time.Minute}) {
		t.Fatalf("retry defaults: %+v", c.Retry)
	}
	// Explicit values are kept; a multiplier below 1 would shrink the
	// backoff and is replaced.
	c = Config{Prefix: "x:", ClaimBatch: 3, Retry: RetryPolicy{MaxAttempts: 2, Multiplier: 0.5, InitialBackoff: time.Second}}
	c.defaults()
	if c.Prefix != "x:" || c.ClaimBatch != 3 || c.Retry.MaxAttempts != 2 || c.Retry.Multiplier != 2 ||
		c.Retry.InitialBackoff != time.Second {
		t.Fatalf("explicit values: %+v", c)
	}
}
