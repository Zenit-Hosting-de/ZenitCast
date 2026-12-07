package main

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"slices"
	"testing"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/llm"
)

func TestTokenProber(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	worker := "w/1"
	var probed []string
	var probeEnv []map[string]string
	probeErr := error(nil)
	p := &tokenProber{
		workerID: func(context.Context) (string, error) { return worker, nil },
		probe: func(_ context.Context, id string, env map[string]string) error {
			probed = append(probed, id)
			probeEnv = append(probeEnv, env)
			return probeErr
		},
		config: func() llm.Config {
			return llm.Config{Adapters: map[string]llm.AdapterConfig{
				"claude": {Preset: "claude", Enabled: true},
				"plain":  {Preset: "claude", Enabled: true}, // no token
				"off":    {Preset: "claude", Enabled: false},
			}}
		},
		secrets: func(_ context.Context, id string) (map[string]string, error) {
			if id == "claude" || id == "off" {
				return map[string]string{"CLAUDE_CODE_OAUTH_TOKEN": "tok-" + id}, nil
			}
			return nil, nil
		},
		refresh: 30 * time.Minute,
		log:     slog.New(slog.NewTextHandler(io.Discard, nil)),
		now:     func() time.Time { return now },
	}
	ctx := context.Background()

	// First sight of a worker: only enabled adapters with a token.
	if n := p.once(ctx); n != 1 || !slices.Equal(probed, []string{"claude"}) ||
		probeEnv[0]["CLAUDE_CODE_OAUTH_TOKEN"] != "tok-claude" {
		t.Fatalf("first: n=%d probed=%v env=%v", n, probed, probeEnv)
	}
	// Same worker, within the refresh interval: nothing.
	now = now.Add(time.Minute)
	if n := p.once(ctx); n != 0 || len(probed) != 1 {
		t.Fatalf("unchanged worker probed again: %v", probed)
	}
	// Worker restarted: tokens are sent again right away.
	worker = "w/2"
	if n := p.once(ctx); n != 1 || len(probed) != 2 {
		t.Fatalf("restart: n=%d probed=%v", n, probed)
	}
	// Refresh interval passed.
	now = now.Add(31 * time.Minute)
	if n := p.once(ctx); n != 1 {
		t.Fatalf("refresh: n=%d", n)
	}
	// No worker: nothing.
	worker = ""
	now = now.Add(time.Hour)
	if n := p.once(ctx); n != 0 {
		t.Fatal("probed without a worker")
	}
	// A failing probe is retried after the back-off, not on every tick.
	worker, probeErr = "w/3", errors.New("sessions: busy")
	p.once(ctx)
	before := len(probed)
	now = now.Add(10 * time.Second)
	p.once(ctx)
	if len(probed) != before {
		t.Fatal("retried before the back-off")
	}
	probeErr = nil
	now = now.Add(time.Minute)
	if n := p.once(ctx); n != 1 || p.synced != "w/3" {
		t.Fatalf("retry: n=%d synced=%q", n, p.synced)
	}
}
