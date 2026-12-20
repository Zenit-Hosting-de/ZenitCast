package worker

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/jobs"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/llm"
)

// session is a running install/uninstall/login process.
type session struct {
	id     string
	kind   jobs.SessionKind
	ctx    context.Context
	cancel context.CancelFunc

	mu    sync.Mutex
	stdin chan string // input lines for the PTY writer of login sessions, nil otherwise
}

// inputDroppedMessage is written to the session output when an input line
// could not be queued (the program does not read its terminal, or the
// session does not take input).
const inputDroppedMessage = "Eingabe verworfen: Das Programm nimmt gerade keine Eingaben an. Warte, bis es nach einer Eingabe fragt, und sende sie dann erneut."

// input queues a line for the session's terminal. It never blocks: the
// control loop that calls it also handles Cancel, and a CLI that does not
// read its terminal would block a PTY write once the input buffer is full.
func (s *session) input(text string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stdin == nil {
		return errors.New("session does not accept input")
	}
	// "\r" is what a terminal sends for Enter; in cooked mode the line
	// discipline turns it into "\n".
	select {
	case s.stdin <- strings.TrimRight(text, "\r\n") + "\r":
		return nil
	default:
		return errors.New("session input buffer full; the program does not read its terminal")
	}
}

func (w *Worker) session(id string) *session {
	w.sessMu.Lock()
	defer w.sessMu.Unlock()
	return w.sessions[id]
}

func (w *Worker) stopSessions() {
	w.sessMu.Lock()
	defer w.sessMu.Unlock()
	for _, s := range w.sessions {
		s.cancel()
	}
}

// sessionOutput writes stripped process output to the session stream.
type sessionOutput struct {
	ctx context.Context
	w   *Worker
	id  string
	mu  sync.Mutex
	st  ansiStripper
	n   int // output events written
}

// truncationNoticeEvery is how many output events a session writes before
// it adds a notice that older output is dropped: the session stream keeps
// only about jobs.SessionMaxLen events, so a terminal that (re)connects
// later would otherwise miss the beginning without knowing it. Repeating
// the notice keeps one in every window of that size.
var truncationNoticeEvery = jobs.SessionMaxLen - 1

// truncationNotice is the text of that notice.
const truncationNotice = "\n[Hinweis: Die Ausgabe ist sehr lang. Nur die letzten rund 5000 Abschnitte bleiben erhalten; ältere Ausgabe wird nicht mehr angezeigt.]\n"

func (o *sessionOutput) Write(p []byte) (int, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if text := o.st.Strip(p); text != "" {
		o.emit(text)
	}
	return len(p), nil
}

func (o *sessionOutput) emit(text string) {
	o.append(text)
	o.n++
	if truncationNoticeEvery > 0 && o.n%truncationNoticeEvery == 0 {
		o.append(truncationNotice)
	}
}

func (o *sessionOutput) append(text string) {
	if err := o.w.q.AppendSessionEvent(o.ctx, o.id, jobs.SessionEvent{Type: jobs.EventOutput, Text: text}); err != nil {
		o.w.log.Warn("write session output", "session", o.id, "err", err)
	}
}

func (o *sessionOutput) line(text string) { o.Write([]byte(text + "\n")) }

func (o *sessionOutput) flush() {
	o.mu.Lock()
	defer o.mu.Unlock()
	if text := o.st.Flush(); text != "" {
		o.emit(text)
	}
}

func (w *Worker) sessionError(ctx context.Context, id, msg string) {
	if id == "" {
		return
	}
	_ = w.q.AppendSessionEvent(ctx, id, jobs.SessionEvent{Type: jobs.EventOutput, Text: msg + "\n"})
	_ = w.q.AppendSessionEvent(ctx, id, jobs.SessionEvent{Type: jobs.EventExit, Code: -1})
}

// endOrphanedSessions ends the sessions a previous worker was running when
// it was killed: no exit event was written for them, so their web
// terminals would wait until the session expires. It runs at start, before
// any command is read; there is only one worker.
func (w *Worker) endOrphanedSessions(ctx context.Context) {
	ids, err := w.q.RunningSessions(ctx)
	if err != nil {
		w.log.Warn("list running sessions", "err", err)
		return
	}
	for _, id := range ids {
		w.log.Warn("ending session of a stopped worker", "session", id)
		w.sessionError(ctx, id, "Der Worker wurde neu gestartet; die Sitzung wurde abgebrochen.")
		_ = w.q.RemoveRunningSession(ctx, id)
	}
}

// reserveSession synchronously registers a session placeholder before
// spawning the session goroutine so immediate CmdCancel/CmdInput commands see
// it. Returns nil when a session with id is already registered.
func (w *Worker) reserveSession(ctx context.Context, id string, kind jobs.SessionKind) *session {
	baseCtx, cancel := context.WithCancel(ctx)
	s := &session{id: id, kind: kind, ctx: baseCtx, cancel: cancel}
	w.sessMu.Lock()
	if _, dup := w.sessions[id]; dup {
		w.sessMu.Unlock()
		cancel()
		return nil
	}
	w.sessions[id] = s
	w.sessMu.Unlock()
	return s
}

func (w *Worker) releaseSession(ctx context.Context, id string, s *session) {
	s.cancel()
	w.sessMu.Lock()
	if w.sessions[id] == s {
		delete(w.sessions, id)
	}
	w.sessMu.Unlock()
	_ = w.q.RemoveRunningSession(context.WithoutCancel(ctx), id)
}

// runSession runs an install, uninstall or login session to completion.
func (w *Worker) runSession(ctx context.Context, cmd jobs.Command) {
	w.runSessionWith(ctx, cmd, nil)
}

// runSessionWith runs an install, uninstall or login session, optionally
// taking ownership of a placeholder session registered by reserveSession.
func (w *Worker) runSessionWith(ctx context.Context, cmd jobs.Command, s *session) {
	id := cmd.SessionID
	cleanup := func() {
		if s != nil {
			w.releaseSession(ctx, id, s)
		}
	}
	if id == "" || !cmd.Kind.Valid() {
		cleanup()
		w.log.Warn("invalid session command", "session", id, "kind", cmd.Kind)
		w.sessionError(ctx, id, "Ungültiger Sitzungsbefehl.")
		return
	}
	log := w.log.With("session", id, "kind", cmd.Kind, "adapter", cmd.Adapter, "actor", cmd.Actor)
	ac, ok := w.opts.Config().Adapters[cmd.Adapter]
	if !ok {
		cleanup()
		w.sessionError(ctx, id, fmt.Sprintf("Unbekannter Adapter %q.", cmd.Adapter))
		return
	}
	p, err := w.resolve(cmd.Adapter, ac)
	if err != nil {
		cleanup()
		w.sessionError(ctx, id, "Preset kann nicht geladen werden: "+err.Error())
		return
	}
	var argv []string
	var extraEnv map[string]string
	timeout := w.opts.InstallTimeout
	switch cmd.Kind {
	case jobs.SessionInstall:
		argv, extraEnv = p.Install.Command, p.Install.Env
	case jobs.SessionUninstall:
		argv, extraEnv = p.Uninstall.Command, p.Uninstall.Env
	case jobs.SessionLogin:
		argv, timeout = p.Login.Command, w.opts.LoginTimeout
	}
	if len(argv) == 0 {
		cleanup()
		w.sessionError(ctx, id, fmt.Sprintf("Das Preset %q hat keinen %s-Befehl.", p.ID, cmd.Kind))
		return
	}
	if err := llm.CheckCommand(argv); err != nil {
		cleanup()
		w.sessionError(ctx, id, "Befehl abgelehnt: "+err.Error())
		return
	}

	if s == nil {
		s = w.reserveSession(ctx, id, cmd.Kind)
		if s == nil {
			return
		}
	}
	defer cleanup()
	sctx, cancel := context.WithTimeout(s.ctx, timeout)
	defer cancel()
	if err := w.q.AddRunningSession(ctx, id); err != nil {
		log.Warn("record running session", "err", err)
	}

	// Output must still be written after the session context ended.
	out := &sessionOutput{ctx: context.WithoutCancel(ctx), w: w, id: id}
	log.Info("session started", "command", argv[0])
	var code int
	if cmd.Kind == jobs.SessionLogin {
		env := llm.BuildEnv(w.opts.DataDir, w.getEnv(cmd.Adapter), map[string]string{"TERM": "xterm-256color"})
		code, err = w.runPTY(sctx, s, argv, env, out)
	} else {
		env := llm.InstallEnv(w.opts.DataDir, extraEnv)
		code, err = runStreaming(sctx, argv, env, llm.CLIHomeDir(w.opts.DataDir), out)
	}
	out.flush()
	switch {
	case errors.Is(sctx.Err(), context.DeadlineExceeded):
		out.line(fmt.Sprintf("Sitzung nach %s beendet (Zeitlimit).", timeout.Round(time.Second)))
	case sctx.Err() != nil && ctx.Err() == nil:
		out.line("Sitzung abgebrochen.")
	case err != nil:
		out.line("Fehler: " + err.Error())
	}
	log.Info("session finished", "exitCode", code, "err", err)

	// Refresh the adapter state after the session.
	if ctx.Err() == nil {
		if cmd.Kind == jobs.SessionUninstall && code == 0 {
			_ = w.state.SetHealth(ctx, cmd.Adapter, domain.HealthNotInstalled)
			_ = w.q.PublishMessage(ctx, jobs.Message{Kind: jobs.KindState, States: []jobs.AdapterStateUpdate{{
				Adapter: cmd.Adapter, Health: domain.HealthNotInstalled, ClearVersion: true,
			}}})
		} else if u, err := w.Probe(ctx, cmd.Adapter); err == nil && u != nil {
			msg := "Status: " + string(u.Health)
			if u.Version != "" {
				msg += ", Version " + u.Version
			}
			out.line(msg)
		}
	}
	_ = w.q.AppendSessionEvent(context.WithoutCancel(ctx), id, jobs.SessionEvent{Type: jobs.EventExit, Code: code})
}

func exitCode(ps *os.ProcessState, err error) int {
	if ps != nil {
		if code := ps.ExitCode(); code >= 0 {
			return code
		}
		return -1
	}
	if err != nil {
		return -1
	}
	return 0
}

func envLookup(env []string, key string) string {
	for i := len(env) - 1; i >= 0; i-- {
		if v, ok := strings.CutPrefix(env[i], key+"="); ok {
			return v
		}
	}
	return ""
}
