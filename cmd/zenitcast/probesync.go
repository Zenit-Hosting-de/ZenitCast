package main

import (
	"context"
	"log/slog"
	"sort"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/llm"
)

// Defaults of the token prober.
const (
	DefaultTokenProbeTick    = 15 * time.Second
	DefaultTokenProbeRefresh = 30 * time.Minute
	tokenProbeRetry          = time.Minute
)

// tokenProber keeps the worker's view of stored adapter tokens current.
// The worker holds injected secrets only in memory, so after a restart its
// own health probes would run without the token and report token-based
// adapters as NOT_LOGGED_IN. Whenever a new worker instance appears (its
// heartbeat identity changes) and every refresh interval, the prober sends
// a health probe carrying the decrypted token (the same secrets the jobs
// carry) for every enabled adapter that has one.
type tokenProber struct {
	workerID func(ctx context.Context) (string, error)
	probe    func(ctx context.Context, adapterID string, env map[string]string) error
	config   func() llm.Config
	secrets  func(ctx context.Context, adapterID string) (map[string]string, error)
	tick     time.Duration
	refresh  time.Duration
	log      *slog.Logger
	now      func() time.Time

	synced   string    // worker identity the tokens were sent to
	syncedAt time.Time // when
	retryID  string    // worker identity the retry back-off applies to
	retryAt  time.Time // earliest next attempt after a failure
}

func (p *tokenProber) run(ctx context.Context) {
	if p.tick <= 0 {
		p.tick = DefaultTokenProbeTick
	}
	t := time.NewTicker(p.tick)
	defer t.Stop()
	for {
		p.once(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// once sends the probes if the worker changed or the refresh interval
// passed. It returns the number of probes sent.
func (p *tokenProber) once(ctx context.Context) int {
	if p.now == nil {
		p.now = time.Now
	}
	if p.refresh <= 0 {
		p.refresh = DefaultTokenProbeRefresh
	}
	now := p.now()
	id, err := p.workerID(ctx)
	if err != nil {
		if ctx.Err() == nil {
			p.log.Warn("token probe: worker heartbeat", "err", err)
		}
		return 0
	}
	if id == "" || (id == p.retryID && now.Before(p.retryAt)) || (id == p.synced && now.Sub(p.syncedAt) < p.refresh) {
		return 0
	}
	cfg := p.config()
	ids := make([]string, 0, len(cfg.Adapters))
	for aid, ac := range cfg.Adapters {
		if ac.Enabled {
			ids = append(ids, aid)
		}
	}
	sort.Strings(ids)
	sent, failed := 0, false
	for _, aid := range ids {
		env, err := p.secrets(ctx, aid)
		if err != nil {
			if ctx.Err() != nil {
				return sent
			}
			p.log.Warn("token probe: load adapter token", "adapter", aid, "err", err)
			failed = true
			continue
		}
		if len(env) == 0 {
			continue
		}
		if err := p.probe(ctx, aid, env); err != nil {
			if ctx.Err() != nil {
				return sent
			}
			p.log.Warn("token probe", "adapter", aid, "err", err)
			failed = true
			continue
		}
		sent++
	}
	if failed {
		p.retryID, p.retryAt = id, now.Add(tokenProbeRetry)
		return sent
	}
	p.synced, p.syncedAt = id, now
	p.retryID, p.retryAt = "", time.Time{}
	if sent > 0 {
		p.log.Info("adapter tokens sent to worker", "worker", id, "adapters", sent)
	}
	return sent
}
