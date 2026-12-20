package provider

import (
	"context"
	"fmt"
	"math"
	"time"
)

// ProgressUpdate reports intermediate polling progress without exposing secrets.
type ProgressUpdate struct {
	Stage       string
	Message     string
	ProgressPct int
	Attempt     int
	MaxAttempts int
	Elapsed     time.Duration
}

type progressCallbackKey struct{}

// WithProgressCallback attaches an optional progress listener to ctx.
func WithProgressCallback(ctx context.Context, fn func(ProgressUpdate)) context.Context {
	if fn == nil {
		return ctx
	}
	return context.WithValue(ctx, progressCallbackKey{}, fn)
}

// EmitProgress delivers u to the listener attached to ctx, if any.
func EmitProgress(ctx context.Context, u ProgressUpdate) {
	if ctx == nil {
		return
	}
	if fn, ok := ctx.Value(progressCallbackKey{}).(func(ProgressUpdate)); ok && fn != nil {
		fn(u)
	}
}

func pollProgressPct(attempt, maxAttempts int) int {
	if maxAttempts <= 1 {
		return 10
	}
	pct := 10 + (attempt-1)*85/(maxAttempts-1)
	if pct < 10 {
		return 10
	}
	if pct > 95 {
		return 95
	}
	return pct
}

// PollConfig controls exponential backoff polling for asynchronous media jobs.
type PollConfig struct {
	InitialInterval time.Duration
	MaxInterval     time.Duration
	Factor          float64
	MaxAttempts     int
	MaxElapsed      time.Duration
}

func defaultPollConfig() PollConfig {
	return PollConfig{
		InitialInterval: 1 * time.Second,
		MaxInterval:     10 * time.Second,
		Factor:          1.5,
		MaxAttempts:     60,
		MaxElapsed:      5 * time.Minute,
	}
}

func (c PollConfig) normalized() PollConfig {
	if c.InitialInterval <= 0 {
		c.InitialInterval = 1 * time.Second
	}
	if c.MaxInterval <= 0 {
		c.MaxInterval = 10 * time.Second
	}
	if c.MaxInterval < c.InitialInterval {
		c.MaxInterval = c.InitialInterval
	}
	if math.IsNaN(c.Factor) || math.IsInf(c.Factor, 0) || c.Factor < 1 {
		c.Factor = 1.5
	}
	if c.MaxAttempts <= 0 {
		c.MaxAttempts = 60
	}
	if c.MaxElapsed <= 0 {
		c.MaxElapsed = 5 * time.Minute
	}
	return c
}

// pollOperation repeatedly invokes fn until it reports done==true, returns a
// non-nil error, ctx is cancelled/expired, or MaxAttempts/MaxElapsed is reached.
func pollOperation[T any](ctx context.Context, cfg PollConfig, fn func(ctx context.Context) (T, bool, error)) (T, error) {
	cfg = cfg.normalized()
	var zero T
	start := time.Now()
	interval := cfg.InitialInterval

	for attempt := 1; attempt <= cfg.MaxAttempts; attempt++ {
		if err := ctx.Err(); err != nil {
			return zero, err
		}
		EmitProgress(ctx, ProgressUpdate{
			Stage:       "polling",
			Message:     fmt.Sprintf("Generierung läuft (Versuch %d/%d)", attempt, cfg.MaxAttempts),
			ProgressPct: pollProgressPct(attempt, cfg.MaxAttempts),
			Attempt:     attempt,
			MaxAttempts: cfg.MaxAttempts,
			Elapsed:     time.Since(start),
		})
		val, done, err := fn(ctx)
		if err != nil {
			return zero, err
		}
		if done {
			return val, nil
		}
		if attempt == cfg.MaxAttempts {
			return zero, fmt.Errorf("polling exceeded max attempts (%d)", cfg.MaxAttempts)
		}
		elapsed := time.Since(start)
		if elapsed >= cfg.MaxElapsed {
			return zero, fmt.Errorf("polling exceeded max elapsed time (%s)", cfg.MaxElapsed)
		}
		wait := interval
		if remaining := cfg.MaxElapsed - elapsed; wait > remaining {
			wait = remaining
		}
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return zero, ctx.Err()
		case <-timer.C:
		}
		nextFloat := float64(interval) * cfg.Factor
		var next time.Duration
		if math.IsNaN(nextFloat) || math.IsInf(nextFloat, 0) || nextFloat >= float64(cfg.MaxInterval) {
			next = cfg.MaxInterval
		} else {
			next = time.Duration(nextFloat)
		}
		if next <= 0 {
			next = cfg.InitialInterval
		}
		interval = next
	}
	return zero, fmt.Errorf("polling exceeded max attempts (%d)", cfg.MaxAttempts)
}
