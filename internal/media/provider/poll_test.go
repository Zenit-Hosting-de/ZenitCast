package provider

import (
	"context"
	"errors"
	"math"
	"strings"
	"testing"
	"time"
)

func TestProgressCallbackNilAndMissing(t *testing.T) {
	// EmitProgress with nil context or missing callback must not panic.
	//lint:ignore SA1012 explicitly verifying EmitProgress ignores a nil context
	EmitProgress(nil, ProgressUpdate{Stage: "polling", Message: "noop"})
	EmitProgress(context.Background(), ProgressUpdate{Stage: "polling", Message: "noop"})

	// WithProgressCallback with nil listener returns the original context.
	base := context.Background()
	if got := WithProgressCallback(base, nil); got != base {
		t.Fatalf("expected WithProgressCallback(ctx, nil) to return original ctx")
	}

	// Valid listener receives the update.
	var received []ProgressUpdate
	ctx := WithProgressCallback(base, func(u ProgressUpdate) {
		received = append(received, u)
	})
	want := ProgressUpdate{
		Stage:       "polling",
		Message:     "Generierung läuft (Versuch 1/3)",
		ProgressPct: 10,
		Attempt:     1,
		MaxAttempts: 3,
		Elapsed:     25 * time.Millisecond,
	}
	EmitProgress(ctx, want)
	if len(received) != 1 || received[0] != want {
		t.Fatalf("got updates %+v, want [%+v]", received, want)
	}
}

func TestPollOperationEmitsProgress(t *testing.T) {
	var updates []ProgressUpdate
	ctx := WithProgressCallback(context.Background(), func(u ProgressUpdate) {
		updates = append(updates, u)
	})

	cfg := PollConfig{
		InitialInterval: 1 * time.Millisecond,
		MaxInterval:     2 * time.Millisecond,
		Factor:          1.5,
		MaxAttempts:     5,
		MaxElapsed:      2 * time.Second,
	}

	attempts := 0
	got, err := pollOperation(ctx, cfg, func(ctx context.Context) (string, bool, error) {
		attempts++
		if attempts == 4 {
			return "done", true, nil
		}
		return "", false, nil
	})
	if err != nil {
		t.Fatalf("pollOperation returned unexpected error: %v", err)
	}
	if got != "done" || attempts != 4 {
		t.Fatalf("got val=%q attempts=%d, want val=\"done\" attempts=4", got, attempts)
	}
	if len(updates) != 4 {
		t.Fatalf("got %d progress updates, want 4", len(updates))
	}

	prevPct := 0
	prevElapsed := time.Duration(0)
	for i, u := range updates {
		wantAttempt := i + 1
		if u.Attempt != wantAttempt {
			t.Errorf("update[%d].Attempt = %d, want %d", i, u.Attempt, wantAttempt)
		}
		if u.MaxAttempts != cfg.MaxAttempts {
			t.Errorf("update[%d].MaxAttempts = %d, want %d", i, u.MaxAttempts, cfg.MaxAttempts)
		}
		if u.Stage != "polling" {
			t.Errorf("update[%d].Stage = %q, want \"polling\"", i, u.Stage)
		}
		if strings.TrimSpace(u.Message) == "" {
			t.Errorf("update[%d].Message is empty", i)
		}
		if u.ProgressPct < 10 || u.ProgressPct > 95 {
			t.Errorf("update[%d].ProgressPct = %d, want in [10, 95]", i, u.ProgressPct)
		}
		if i > 0 && u.ProgressPct <= prevPct {
			t.Errorf("update[%d].ProgressPct = %d did not increase over %d", i, u.ProgressPct, prevPct)
		}
		if u.Elapsed < 0 {
			t.Errorf("update[%d].Elapsed = %s, want >= 0", i, u.Elapsed)
		}
		if i > 0 && u.Elapsed < prevElapsed {
			t.Errorf("update[%d].Elapsed = %s decreased from %s", i, u.Elapsed, prevElapsed)
		}
		prevPct = u.ProgressPct
		prevElapsed = u.Elapsed
	}
}

func TestPollOperationCancelStopsCleanly(t *testing.T) {
	t.Run("pre-cancelled", func(t *testing.T) {
		var updates []ProgressUpdate
		ctx, cancel := context.WithCancel(context.Background())
		ctx = WithProgressCallback(ctx, func(u ProgressUpdate) {
			updates = append(updates, u)
		})
		cancel()

		calls := 0
		_, err := pollOperation(ctx, fastPoll(), func(ctx context.Context) (string, bool, error) {
			calls++
			return "", false, nil
		})
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v", err)
		}
		if calls != 0 || len(updates) != 0 {
			t.Fatalf("expected 0 calls and 0 updates, got calls=%d updates=%d", calls, len(updates))
		}
	})

	t.Run("cancelled-during-wait", func(t *testing.T) {
		var updates []ProgressUpdate
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		ctx = WithProgressCallback(ctx, func(u ProgressUpdate) {
			updates = append(updates, u)
		})

		cfg := PollConfig{
			InitialInterval: 500 * time.Millisecond,
			MaxInterval:     500 * time.Millisecond,
			Factor:          1,
			MaxAttempts:     5,
			MaxElapsed:      5 * time.Second,
		}

		calls := 0
		_, err := pollOperation(ctx, cfg, func(ctx context.Context) (string, bool, error) {
			calls++
			go func() {
				time.Sleep(15 * time.Millisecond)
				cancel()
			}()
			return "", false, nil
		})
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v", err)
		}
		if calls != 1 || len(updates) != 1 {
			t.Fatalf("expected 1 call and 1 update, got calls=%d updates=%d", calls, len(updates))
		}
	})
}

func TestPollOperationMaxAttemptsAndFailureNoSecretLeak(t *testing.T) {
	const secret = "sk-very-secret-test-key-999"

	t.Run("max-attempts", func(t *testing.T) {
		var updates []ProgressUpdate
		ctx := WithProgressCallback(context.Background(), func(u ProgressUpdate) {
			updates = append(updates, u)
		})

		cfg := PollConfig{
			InitialInterval: 1 * time.Millisecond,
			MaxInterval:     1 * time.Millisecond,
			Factor:          1,
			MaxAttempts:     3,
			MaxElapsed:      2 * time.Second,
		}

		_, err := pollOperation(ctx, cfg, func(ctx context.Context) (string, bool, error) {
			return secret, false, nil
		})
		if err == nil {
			t.Fatal("expected max attempts error, got nil")
		}
		if !strings.Contains(err.Error(), "exceeded max attempts (3)") {
			t.Fatalf("unexpected error: %v", err)
		}
		if strings.Contains(err.Error(), secret) {
			t.Fatalf("error leaked secret: %v", err)
		}
		if len(updates) != 3 {
			t.Fatalf("got %d updates, want 3", len(updates))
		}
		if updates[2].ProgressPct != 95 {
			t.Fatalf("final ProgressPct = %d, want 95", updates[2].ProgressPct)
		}
		for i, u := range updates {
			if strings.Contains(u.Message, secret) || strings.Contains(u.Stage, secret) {
				t.Fatalf("update[%d] leaked secret: %+v", i, u)
			}
		}
	})

	t.Run("fn-error-stops-immediately", func(t *testing.T) {
		var updates []ProgressUpdate
		ctx := WithProgressCallback(context.Background(), func(u ProgressUpdate) {
			updates = append(updates, u)
		})
		wantErr := errors.New(redact("upstream failed: Authorization: Bearer "+secret, secret))

		calls := 0
		_, err := pollOperation(ctx, fastPoll(), func(ctx context.Context) (string, bool, error) {
			calls++
			return "", false, wantErr
		})
		if !errors.Is(err, wantErr) {
			t.Fatalf("got err=%v, want %v", err, wantErr)
		}
		if strings.Contains(err.Error(), secret) {
			t.Fatalf("error leaked secret: %v", err)
		}
		if calls != 1 || len(updates) != 1 {
			t.Fatalf("expected 1 call and 1 update, got calls=%d updates=%d", calls, len(updates))
		}
	})
}

func TestPollProgressPctBounds(t *testing.T) {
	if got := pollProgressPct(1, 0); got != 10 {
		t.Fatalf("maxAttempts=0: got %d, want 10", got)
	}
	if got := pollProgressPct(1, 1); got != 10 {
		t.Fatalf("maxAttempts=1: got %d, want 10", got)
	}
	prev := 0
	for attempt := 1; attempt <= 120; attempt++ {
		got := pollProgressPct(attempt, 120)
		if got < 10 || got > 95 {
			t.Fatalf("attempt=%d: got %d out of [10, 95]", attempt, got)
		}
		if attempt > 1 && got < prev {
			t.Fatalf("attempt=%d: %d decreased from %d", attempt, got, prev)
		}
		prev = got
	}
	if prev != 95 {
		t.Fatalf("final attempt pct=%d, want 95", prev)
	}
}

func TestPollConfigFactorSanitizationAndOverflowClamp(t *testing.T) {
	for _, bad := range []float64{math.NaN(), math.Inf(1), math.Inf(-1), 0.5, -2} {
		n := PollConfig{Factor: bad}.normalized()
		if n.Factor != 1.5 {
			t.Fatalf("Factor=%v normalized to %v, want 1.5", bad, n.Factor)
		}
	}

	// Huge finite factor would overflow int64 duration if not clamped before conversion.
	// Wait between attempt 2 and 3 must clamp to MaxInterval (25ms), not reset to InitialInterval (1ms).
	cfg := PollConfig{
		InitialInterval: 1 * time.Millisecond,
		MaxInterval:     25 * time.Millisecond,
		Factor:          1e20,
		MaxAttempts:     3,
		MaxElapsed:      2 * time.Second,
	}
	var times []time.Time
	_, err := pollOperation(context.Background(), cfg, func(ctx context.Context) (string, bool, error) {
		times = append(times, time.Now())
		if len(times) == 3 {
			return "ok", true, nil
		}
		return "", false, nil
	})
	if err != nil {
		t.Fatalf("pollOperation failed: %v", err)
	}
	if len(times) != 3 {
		t.Fatalf("expected 3 attempts, got %d", len(times))
	}
	secondGap := times[2].Sub(times[1])
	if secondGap < 15*time.Millisecond {
		t.Fatalf("expected second backoff gap clamped near MaxInterval (25ms), got %s", secondGap)
	}
}
