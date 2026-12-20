package web

import (
	"context"
	"errors"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/jobs"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/llm"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/sessions"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/settings"
)

// Timing of the probes started after a change of the "llm" document. The
// first attempt waits a moment so that the worker has received the new
// configuration (it follows the document via Redis); a probe the worker
// rejects (e.g. because it does not know the adapter yet) is retried.
const (
	autoProbeDelay    = time.Second
	autoProbeRetry    = 3 * time.Second
	autoProbeAttempts = 3
	autoProbeTimeout  = 5 * time.Minute
)

// activeProbe tracks the latest running auto-probe for an adapter.
type activeProbe struct {
	gen    uint64
	cancel context.CancelFunc
}

// probeFunc runs a health probe of an adapter on the worker.
type probeFunc func(ctx context.Context, adapterID string, env map[string]string) (*jobs.AdapterStateUpdate, error)

func (s *Server) adapterEnabled(id string) bool {
	ac, ok := s.opts.Settings.LLM().Adapters[id]
	return ok && ac.Enabled
}

// startAutoProbeLocked cancels any active probe for id and starts a new one.
// Caller must hold s.bgMu and have verified s.probe != nil and !s.bgClosed.
func (s *Server) startAutoProbeLocked(id string) {
	if s.probeActive == nil {
		s.probeActive = make(map[string]activeProbe)
	}
	if prev, ok := s.probeActive[id]; ok {
		prev.cancel()
	}
	s.probeGen++
	gen := s.probeGen
	ctx, cancel := context.WithTimeout(s.bgCtx, autoProbeTimeout)
	s.probeActive[id] = activeProbe{gen: gen, cancel: cancel}
	s.bg.Add(1)
	go func() {
		defer s.bg.Done()
		s.autoProbe(ctx, cancel, id, gen)
	}()
}

// llmChanged is called after a request of this instance stored a new
// "llm" document (save, restore, import). Adapters that were added or
// enabled are probed right away with their stored token, so that the UI
// shows their real state instead of "not installed" until the worker's
// next scheduled probe.
func (s *Server) llmChanged(before llm.Config) {
	if s.probe == nil {
		return
	}
	after := s.opts.Settings.LLM()
	s.bgMu.Lock()
	defer s.bgMu.Unlock()
	if s.bgClosed {
		return
	}
	for id, active := range s.probeActive {
		if ac, ok := after.Adapters[id]; !ok || !ac.Enabled {
			active.cancel()
			delete(s.probeActive, id)
		}
	}
	for _, id := range llm.NewlyEnabled(before, after) {
		s.startAutoProbeLocked(id)
	}
}

func (s *Server) probeStillActive(id string, gen uint64) bool {
	s.bgMu.Lock()
	defer s.bgMu.Unlock()
	cur, ok := s.probeActive[id]
	return ok && cur.gen == gen
}

func (s *Server) autoProbe(ctx context.Context, cancel context.CancelFunc, id string, gen uint64) {
	defer func() {
		cancel()
		s.bgMu.Lock()
		if cur, ok := s.probeActive[id]; ok && cur.gen == gen {
			delete(s.probeActive, id)
		}
		s.bgMu.Unlock()
	}()
	log := s.log.With("adapter", id)
	delay := s.probeDelay
	for attempt := 1; ; attempt++ {
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
		if !s.probeStillActive(id, gen) || !s.adapterEnabled(id) {
			return
		}
		env, err := s.vault.AdapterEnv(s.opts.Settings.LLM)(ctx, id)
		if err != nil && (s.bgCtx.Err() != nil || ctx.Err() != nil) {
			return // shutting down or superseded
		}
		if err != nil {
			log.Warn("adapter probe after configuration change: load token", "err", err)
			return
		}
		if !s.probeStillActive(id, gen) || !s.adapterEnabled(id) {
			return
		}
		u, err := s.probe(ctx, id, env)
		if err != nil && (s.bgCtx.Err() != nil || ctx.Err() != nil) {
			return // shutting down or superseded
		}
		if err == nil {
			if !s.probeStillActive(id, gen) || !s.adapterEnabled(id) {
				return
			}
			if _, err := s.applyState(ctx, id, u); err != nil {
				log.Warn("adapter probe after configuration change: store state", "err", err)
			}
			log.Info("adapter probed after configuration change")
			return
		}
		if errors.Is(err, sessions.ErrWorkerUnavailable) {
			log.Debug("adapter probe after configuration change skipped: no worker")
			return
		}
		if attempt >= autoProbeAttempts {
			log.Warn("adapter probe after configuration change failed", "err", err)
			return
		}
		delay = s.probeRetry
	}
}

// configChanging returns the "llm" configuration before a change of key
// (for llmChanged) and whether key affects it.
func (s *Server) configChanging(key string) (llm.Config, bool) {
	if key != settings.KeyLLM {
		return llm.Config{}, false
	}
	return s.opts.Settings.LLM(), true
}

// waitBackground waits for background work started by requests (tests).
func (s *Server) waitBackground() { s.bg.Wait() }

// Close cancels background work started by requests (probes after
// configuration changes) and waits for it to end. Call it after the HTTP
// server has stopped and before the store and Redis are closed; no new
// background work starts afterwards.
func (s *Server) Close() {
	s.bgMu.Lock()
	s.bgClosed = true
	s.bgMu.Unlock()
	s.bgCancel()
	s.bg.Wait()
}
