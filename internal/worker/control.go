package worker

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/jobs"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/llm"
)

const maxConcurrentControl = 16

func (w *Worker) controlLoop(ctx context.Context) {
	sem := make(chan struct{}, maxConcurrentControl)
	for ctx.Err() == nil {
		ds, err := w.q.ConsumeCommands(ctx, w.opts.ConsumerName, 2*time.Second)
		if err != nil {
			if ctx.Err() == nil {
				w.log.Warn("read control commands", "err", err)
			}
			if len(ds) == 0 {
				if ctx.Err() == nil {
					sleep(ctx, 2*time.Second)
				}
				continue
			}
		}
		for _, d := range ds {
			if d.Err != nil {
				w.log.Error("drop malformed control command", "err", d.Err)
				continue
			}
			cmd := d.Command
			// Input and cancel are quick and must keep their order.
			if cmd.Type == jobs.CmdInput || cmd.Type == jobs.CmdCancel {
				w.dispatch(ctx, cmd)
				continue
			}
			select {
			case sem <- struct{}{}:
			default:
				w.log.Warn("control command concurrency limit reached, rejecting command",
					"command", cmd.Type, "adapter", cmd.Adapter, "session", cmd.SessionID)
				w.rejectOverloadedCommand(ctx, cmd)
				continue
			}
			var preReg *session
			if cmd.Type == jobs.CmdSession && cmd.SessionID != "" && cmd.Kind.Valid() && !w.isStaleCommand(cmd) {
				preReg = w.reserveSession(ctx, cmd.SessionID, cmd.Kind)
				if preReg == nil {
					<-sem
					continue
				}
			}
			w.wg.Add(1)
			go func() {
				defer w.wg.Done()
				defer func() { <-sem }()
				if preReg != nil {
					w.runSessionWith(ctx, cmd, preReg)
					return
				}
				w.dispatch(ctx, cmd)
			}()
		}
	}
	w.stopSessions()
}

func (w *Worker) isStaleCommand(cmd jobs.Command) bool {
	return !cmd.SentAt.IsZero() && time.Since(cmd.SentAt) > w.opts.CommandMaxAge
}

func (w *Worker) rejectOverloadedCommand(ctx context.Context, cmd jobs.Command) {
	switch cmd.Type {
	case jobs.CmdSession:
		w.sessionError(ctx, cmd.SessionID, "Der Worker ist ausgelastet; bitte später erneut versuchen.")
	case jobs.CmdProbe, jobs.CmdImport, jobs.CmdMediaImage:
		if cmd.ID != "" {
			_ = w.q.Reply(ctx, cmd.ID, jobs.Reply{Error: "worker busy: control command limit reached"})
		}
	}
}

// dispatch executes one control command.
func (w *Worker) dispatch(ctx context.Context, cmd jobs.Command) {
	log := w.log.With("command", cmd.Type, "adapter", cmd.Adapter, "session", cmd.SessionID)
	stale := w.isStaleCommand(cmd)
	switch cmd.Type {
	case jobs.CmdSession:
		if stale {
			w.sessionError(ctx, cmd.SessionID, "Der Befehl ist abgelaufen, bevor der Worker ihn annehmen konnte.")
			return
		}
		w.runSession(ctx, cmd)
	case jobs.CmdInput:
		if s := w.session(cmd.SessionID); s != nil {
			if err := s.input(cmd.Text); err != nil {
				// Never drop input silently: the terminal in the UI shows
				// that the line did not reach the program.
				log.Warn("session input dropped", "err", err)
				_ = w.q.AppendSessionEvent(ctx, cmd.SessionID, jobs.SessionEvent{Type: jobs.EventOutput, Text: inputDroppedMessage + "\n"})
			}
		}
	case jobs.CmdCancel:
		if s := w.session(cmd.SessionID); s != nil {
			s.cancel()
		}
	case jobs.CmdProbe:
		if stale {
			return
		}
		// The app always sends the stored token; none means it was deleted.
		if ac, ok := w.opts.Config().Adapters[cmd.Adapter]; ok && ac.Enabled {
			w.setEnvAt(cmd.Adapter, cmd.Env, cmd.SentAt)
		}
		u, err := w.Probe(ctx, cmd.Adapter)
		r := jobs.Reply{OK: err == nil, State: u}
		if err != nil {
			r.Error = err.Error()
		}
		if err := w.q.Reply(ctx, cmd.ID, r); err != nil {
			log.Warn("reply", "err", err)
		}
	case jobs.CmdImport:
		if stale {
			return
		}
		if _, ok := w.opts.Config().Adapters[cmd.Adapter]; !ok {
			r := jobs.Reply{Error: fmt.Sprintf("unbekannter Adapter %q", cmd.Adapter)}
			log.Warn("credential import failed", "err", r.Error)
			if err := w.q.Reply(ctx, cmd.ID, r); err != nil {
				log.Warn("reply", "err", err)
			}
			return
		}
		mu := w.importLock(cmd.Adapter)
		mu.Lock()
		r := jobs.Reply{OK: true}
		if err := w.importCredentials(cmd); err != nil {
			r = jobs.Reply{Error: err.Error()}
			log.Warn("credential import failed", "err", err)
		} else {
			log.Info("credential archive imported", "actor", cmd.Actor)
			u, _ := w.Probe(ctx, cmd.Adapter)
			r.State = u
		}
		mu.Unlock()
		if err := w.q.Reply(ctx, cmd.ID, r); err != nil {
			log.Warn("reply", "err", err)
		}
	case jobs.CmdMediaImage:
		w.handleMediaImage(ctx, cmd)
	default:
		log.Warn("unknown control command")
	}
}

func (w *Worker) importCredentials(cmd jobs.Command) error {
	ac, ok := w.opts.Config().Adapters[cmd.Adapter]
	if !ok {
		return fmt.Errorf("unbekannter Adapter %q", cmd.Adapter)
	}
	p, err := w.resolve(cmd.Adapter, ac)
	if err != nil {
		return err
	}
	if len(cmd.Data) == 0 {
		return errors.New("leeres Archiv")
	}
	if len(cmd.Data) > w.opts.MaxArchiveBytes {
		return fmt.Errorf("%w: archive larger than %d bytes", ErrUnsafeArchive, w.opts.MaxArchiveBytes)
	}
	limits := w.opts.ArchiveLimits
	limits.AllowCommandConfig = w.opts.AllowCustomCommands
	return ImportArchive(w.opts.DataDir, cmd.Adapter, p.Credentials.Dir, cmd.Data, limits)
}

// probeLoop runs health probes when they are due (per preset interval,
// default 60 minutes), starting with all adapters after ProbeStartDelay
// (adapters the app probed in the meantime are not due).
func (w *Worker) probeLoop(ctx context.Context) {
	if w.opts.ProbeStartDelay > 0 {
		sleep(ctx, w.opts.ProbeStartDelay)
	}
	t := time.NewTicker(w.opts.ProbeTick)
	defer t.Stop()
	for {
		w.probeDue(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// configLoop follows the "llm" configuration and probes adapters that a
// change added or enabled right away, so their state is known without
// waiting for the app's probe to reach a worker that already knows them.
func (w *Worker) configLoop(ctx context.Context) {
	prev := w.opts.Config()
	t := time.NewTicker(w.opts.ConfigPoll)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		cur := w.opts.Config()
		w.pruneEnv(cur)
		ids := llm.NewlyEnabled(prev, cur)
		prev = cur
		for _, id := range ids {
			w.goLoop(func() {
				if _, err := w.Probe(ctx, id); err != nil && ctx.Err() == nil {
					w.log.Info("probe after configuration change", "adapter", id, "err", err)
				}
			})
		}
	}
}

func (w *Worker) probeDue(ctx context.Context) {
	cfg := w.opts.Config()
	ids := make([]string, 0, len(cfg.Adapters))
	for id := range cfg.Adapters {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		interval := time.Hour
		if p, err := w.resolve(id, cfg.Adapters[id]); err == nil && p.HealthProbe.IntervalMinutes > 0 {
			interval = time.Duration(p.HealthProbe.IntervalMinutes) * time.Minute
		}
		w.probeMu.Lock()
		due := time.Since(w.lastProbe[id]) >= interval
		w.probeMu.Unlock()
		if !due || ctx.Err() != nil {
			continue
		}
		if _, err := w.Probe(ctx, id); err != nil && ctx.Err() == nil {
			w.log.Warn("health probe", "adapter", id, "err", err)
		}
	}
}

// Probe checks one adapter now, updates the Redis state and publishes the
// state for the app. A paused adapter is not called (the pause is
// reported); a disabled one is reported as DISABLED.
func (w *Worker) Probe(ctx context.Context, id string) (*jobs.AdapterStateUpdate, error) {
	w.probeMu.Lock()
	if w.probing[id] {
		w.probeMu.Unlock()
		return nil, errors.New("probe already running")
	}
	w.probing[id] = true
	w.probeMu.Unlock()
	recordLast := false
	defer func() {
		w.probeMu.Lock()
		delete(w.probing, id)
		if recordLast {
			w.lastProbe[id] = time.Now()
		}
		w.probeMu.Unlock()
	}()

	ac, ok := w.opts.Config().Adapters[id]
	if !ok {
		return nil, fmt.Errorf("unbekannter Adapter %q", id)
	}
	now := time.Now().UTC()
	u := jobs.AdapterStateUpdate{Adapter: id, ProbedAt: &now}
	switch until, reason, err := w.state.PauseInfo(ctx, id); {
	case err != nil:
		return nil, err
	case !ac.Enabled:
		u.Health = domain.HealthDisabled
	case !until.IsZero():
		u.Health, u.Reason = domain.HealthPaused, reason
		t := until.UTC()
		u.PausedUntil = &t
		u.ProbedAt = nil
	default:
		a, err := w.newCLIAdapter(id, ac, w.getEnv(id))
		if err != nil {
			u.Health, u.Message = domain.HealthUnreachable, err.Error()
			break
		}
		h := a.Health(ctx)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		u.Health, u.Version, u.Message = h.Status, h.Version, h.Message
		switch h.Status {
		case domain.HealthPaused:
			until := h.PausedUntil
			if !until.After(time.Now()) {
				until = time.Now().Add(llm.DefaultPause)
			}
			until = until.UTC()
			u.PausedUntil, u.Reason = &until, "health probe: "+h.Message
			_ = w.state.Pause(ctx, id, until, u.Reason)
		case domain.HealthNotInstalled:
			u.ClearVersion = true
		}
	}
	recordLast = true
	if u.Health != domain.HealthDisabled && u.Health != domain.HealthPaused {
		if err := w.state.SetHealth(ctx, id, u.Health); err != nil {
			w.log.Warn("store health", "adapter", id, "err", err)
		}
	}
	if err := w.q.PublishMessage(ctx, jobs.Message{Kind: jobs.KindState, States: []jobs.AdapterStateUpdate{u}}); err != nil {
		return &u, err
	}
	w.log.Info("adapter probed", "adapter", id, "health", u.Health, "version", u.Version)
	return &u, nil
}
