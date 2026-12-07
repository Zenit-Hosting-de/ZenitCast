// Package sessions is the app-side hub for interactive worker sessions
// (CLI install, uninstall and login), credential archive imports, health
// probes and unpausing adapters. It talks to the worker over Redis only:
// commands go to the worker control stream, session output comes back on a
// per-session stream that keeps the full history (up to 5000 events, one
// hour), so late subscribers see earlier output. A longer session drops its
// oldest events; the worker then writes a notice into the stream, so a
// late subscriber knows that output is missing.
package sessions

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/jobs"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/llm/router"
)

// Event is one session event; its JSON is the WebSocket message
// {"type":"output","text":...} or {"type":"exit","code":...}.
type Event = jobs.SessionEvent

// Kind is the session kind.
type Kind = jobs.SessionKind

// Session kinds.
const (
	KindInstall   = jobs.SessionInstall
	KindUninstall = jobs.SessionUninstall
	KindLogin     = jobs.SessionLogin
)

// Errors.
var (
	// ErrWorkerUnavailable means no worker heartbeat is present.
	ErrWorkerUnavailable = errors.New("sessions: worker is not running")
	// ErrUnknownSession means the session does not exist or expired.
	ErrUnknownSession = jobs.ErrUnknownSession
	// ErrNotInteractive means the session does not accept input.
	ErrNotInteractive = errors.New("sessions: session does not accept input")
	// ErrTimeout means the worker did not answer in time.
	ErrTimeout = jobs.ErrReplyTimeout
)

// Options configure a Hub.
type Options struct {
	Queue  *jobs.Queue
	Logger *slog.Logger
	// ReplyTimeout bounds Probe and ImportCredentials (default 3 minutes;
	// a probe can take up to two minutes).
	ReplyTimeout time.Duration
	// SkipWorkerCheck disables the heartbeat check in Start (tests).
	SkipWorkerCheck bool
}

// Hub is safe for concurrent use.
type Hub struct {
	q     *jobs.Queue
	state *router.RedisState
	log   *slog.Logger
	opts  Options
}

// New returns a Hub.
func New(opts Options) *Hub {
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	if opts.ReplyTimeout <= 0 {
		opts.ReplyTimeout = 3 * time.Minute
	}
	return &Hub{
		q: opts.Queue, opts: opts, log: opts.Logger.With("component", "sessions"),
		state: router.NewRedisState(opts.Queue.Redis(), opts.Queue.Keys().Prefix),
	}
}

// WorkerAlive reports whether a worker heartbeat is present.
func (h *Hub) WorkerAlive(ctx context.Context) (bool, error) { return h.q.WorkerAlive(ctx) }

func (h *Hub) requireWorker(ctx context.Context) error {
	if h.opts.SkipWorkerCheck {
		return nil
	}
	ok, err := h.q.WorkerAlive(ctx)
	if err != nil {
		return err
	}
	if !ok {
		return ErrWorkerUnavailable
	}
	return nil
}

// Start asks the worker to run the preset's install, uninstall or login
// command for adapterID and returns the session id. Output arrives via
// Subscribe. The caller is responsible for authorization and auditing.
func (h *Hub) Start(ctx context.Context, adapterID string, kind Kind, actor string) (string, error) {
	if !kind.Valid() {
		return "", fmt.Errorf("sessions: invalid kind %q", kind)
	}
	if adapterID == "" {
		return "", errors.New("sessions: adapter id is required")
	}
	if err := h.requireWorker(ctx); err != nil {
		return "", err
	}
	id := uuid.NewString()
	meta := jobs.SessionMeta{ID: id, Adapter: adapterID, Kind: kind, Actor: actor, StartedAt: time.Now().UTC()}
	if err := h.q.SaveSessionMeta(ctx, meta); err != nil {
		return "", err
	}
	if err := h.q.SendCommand(ctx, jobs.Command{
		ID: uuid.NewString(), Type: jobs.CmdSession, Adapter: adapterID, SessionID: id, Kind: kind, Actor: actor,
	}); err != nil {
		return "", err
	}
	h.log.Info("session requested", "session", id, "adapter", adapterID, "kind", kind, "actor", actor)
	return id, nil
}

// Meta returns the metadata of a session.
func (h *Hub) Meta(ctx context.Context, sessionID string) (jobs.SessionMeta, error) {
	return h.q.SessionMeta(ctx, sessionID)
}

// Subscribe streams all events of a session from the beginning. The
// channel is closed after the exit event, when ctx ends or when the
// session expires.
func (h *Hub) Subscribe(ctx context.Context, sessionID string) (<-chan Event, error) {
	if _, err := h.q.SessionMeta(ctx, sessionID); err != nil {
		return nil, err
	}
	ch := make(chan Event, 64)
	go func() {
		defer close(ch)
		last := "0"
		for ctx.Err() == nil {
			evs, next, err := h.q.ReadSessionEvents(ctx, sessionID, last, 5*time.Second)
			if err != nil {
				if ctx.Err() != nil {
					return
				}
				h.log.Warn("read session events", "session", sessionID, "err", err)
				select {
				case <-ctx.Done():
					return
				case <-time.After(time.Second):
				}
				continue
			}
			last = next
			for _, ev := range evs {
				select {
				case ch <- ev:
				case <-ctx.Done():
					return
				}
				if ev.Type == jobs.EventExit {
					return
				}
			}
			if len(evs) == 0 {
				if _, err := h.q.SessionMeta(ctx, sessionID); errors.Is(err, jobs.ErrUnknownSession) {
					return
				}
			}
		}
	}()
	return ch, nil
}

// SendInput sends one input line to a login session.
func (h *Hub) SendInput(ctx context.Context, sessionID, text string) error {
	m, err := h.q.SessionMeta(ctx, sessionID)
	if err != nil {
		return err
	}
	if m.Kind != KindLogin {
		return ErrNotInteractive
	}
	if len(text) > 4096 || strings.ContainsRune(text, 0) {
		return errors.New("sessions: invalid input")
	}
	return h.q.SendCommand(ctx, jobs.Command{ID: uuid.NewString(), Type: jobs.CmdInput, SessionID: sessionID, Text: text})
}

// Cancel stops a running session.
func (h *Hub) Cancel(ctx context.Context, sessionID string) error {
	if _, err := h.q.SessionMeta(ctx, sessionID); err != nil {
		return err
	}
	return h.q.SendCommand(ctx, jobs.Command{ID: uuid.NewString(), Type: jobs.CmdCancel, SessionID: sessionID})
}

// Probe asks the worker for a health probe of adapterID now and waits for
// the result. env optionally injects secrets (e.g. the stored CLI token).
// The new state is also published on the results stream, where the
// ResultConsumer persists it.
func (h *Hub) Probe(ctx context.Context, adapterID string, env map[string]string) (*jobs.AdapterStateUpdate, error) {
	r, err := h.request(ctx, jobs.Command{Type: jobs.CmdProbe, Adapter: adapterID, Env: env})
	if err != nil {
		return nil, err
	}
	return r.State, nil
}

// ImportCredentials sends a tar.gz or zip archive of a CLI configuration
// directory to the worker, which extracts it into
// <dataDir>/cli-home/<adapterID>, and waits for the result.
func (h *Hub) ImportCredentials(ctx context.Context, adapterID string, archive []byte, actor string) (*jobs.AdapterStateUpdate, error) {
	r, err := h.request(ctx, jobs.Command{Type: jobs.CmdImport, Adapter: adapterID, Data: archive, Actor: actor})
	if err != nil {
		return nil, err
	}
	return r.State, nil
}

func (h *Hub) request(ctx context.Context, cmd jobs.Command) (jobs.Reply, error) {
	if err := h.requireWorker(ctx); err != nil {
		return jobs.Reply{}, err
	}
	cmd.ID = uuid.NewString()
	if err := h.q.SendCommand(ctx, cmd); err != nil {
		return jobs.Reply{}, err
	}
	r, err := h.q.WaitReply(ctx, cmd.ID, h.opts.ReplyTimeout)
	if err != nil {
		return r, err
	}
	if !r.OK {
		return r, fmt.Errorf("sessions: %s", r.Error)
	}
	return r, nil
}

// Unpause clears the Redis pause of an adapter (the router uses it again
// immediately). The caller updates the database state.
func (h *Hub) Unpause(ctx context.Context, adapterID string) error {
	return h.state.Unpause(ctx, adapterID)
}

// Health returns the router's view of an adapter: the active pause end
// (zero if none) and the last known health ("" if unknown).
func (h *Hub) Health(ctx context.Context, adapterID string) (time.Time, domain.AdapterHealth, error) {
	until, err := h.state.PausedUntil(ctx, adapterID)
	if err != nil {
		return time.Time{}, "", err
	}
	hl, err := h.state.Health(ctx, adapterID)
	return until, hl, err
}
