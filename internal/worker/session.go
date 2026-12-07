package worker

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/creack/pty"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/jobs"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/llm"
)

// session is a running install/uninstall/login process.
type session struct {
	id     string
	kind   jobs.SessionKind
	cancel context.CancelFunc

	mu    sync.Mutex
	stdin chan string // input lines for the PTY writer of login sessions, nil otherwise
}

// inputQueue is how many input lines a login session buffers while its
// CLI does not read the terminal.
const inputQueue = 64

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

// runSession runs an install, uninstall or login session to completion.
func (w *Worker) runSession(ctx context.Context, cmd jobs.Command) {
	id := cmd.SessionID
	if id == "" || !cmd.Kind.Valid() {
		w.log.Warn("invalid session command", "session", id, "kind", cmd.Kind)
		w.sessionError(ctx, id, "Ungültiger Sitzungsbefehl.")
		return
	}
	log := w.log.With("session", id, "kind", cmd.Kind, "adapter", cmd.Adapter, "actor", cmd.Actor)
	ac, ok := w.opts.Config().Adapters[cmd.Adapter]
	if !ok {
		w.sessionError(ctx, id, fmt.Sprintf("Unbekannter Adapter %q.", cmd.Adapter))
		return
	}
	p, err := w.resolve(cmd.Adapter, ac)
	if err != nil {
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
		w.sessionError(ctx, id, fmt.Sprintf("Das Preset %q hat keinen %s-Befehl.", p.ID, cmd.Kind))
		return
	}
	if err := llm.CheckCommand(argv); err != nil {
		w.sessionError(ctx, id, "Befehl abgelehnt: "+err.Error())
		return
	}

	sctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	s := &session{id: id, kind: cmd.Kind, cancel: cancel}
	w.sessMu.Lock()
	if _, dup := w.sessions[id]; dup {
		w.sessMu.Unlock()
		return
	}
	w.sessions[id] = s
	w.sessMu.Unlock()
	if err := w.q.AddRunningSession(ctx, id); err != nil {
		log.Warn("record running session", "err", err)
	}
	defer func() {
		w.sessMu.Lock()
		delete(w.sessions, id)
		w.sessMu.Unlock()
		_ = w.q.RemoveRunningSession(context.WithoutCancel(ctx), id)
	}()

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

// runStreaming runs argv in its own process group with output (stdout and
// stderr merged) streamed to out. On ctx end the group gets SIGTERM, then
// SIGKILL after 5 seconds.
func runStreaming(ctx context.Context, argv, env []string, dir string, out io.Writer) (int, error) {
	path, err := llm.LookPath(argv[0], envLookup(env, "PATH"))
	if err != nil {
		return -1, fmt.Errorf("%s: %w", argv[0], err)
	}
	c := exec.CommandContext(ctx, path, argv[1:]...)
	c.Args[0] = argv[0]
	c.Env, c.Dir = env, dir
	c.Stdout, c.Stderr = out, out
	c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	c.Cancel = func() error { return syscall.Kill(-c.Process.Pid, syscall.SIGTERM) }
	c.WaitDelay = 5 * time.Second
	if err := c.Start(); err != nil {
		return -1, err
	}
	err = c.Wait()
	_ = syscall.Kill(-c.Process.Pid, syscall.SIGKILL)
	return exitCode(c.ProcessState, err), nil
}

// runPTY runs argv in a pseudo terminal; input lines go to the terminal.
func (w *Worker) runPTY(ctx context.Context, s *session, argv, env []string, out io.Writer) (int, error) {
	path, err := llm.LookPath(argv[0], envLookup(env, "PATH"))
	if err != nil {
		return -1, fmt.Errorf("%s: %w", argv[0], err)
	}
	c := exec.Command(path, argv[1:]...)
	c.Args[0] = argv[0]
	c.Env, c.Dir = env, llm.CLIHomeDir(w.opts.DataDir)
	tty, err := pty.StartWithSize(c, &pty.Winsize{Rows: 40, Cols: 120})
	if err != nil {
		return -1, err
	}
	ptmx, err := pollable(tty)
	if err != nil {
		_ = syscall.Kill(-c.Process.Pid, syscall.SIGKILL)
		_ = c.Wait()
		return -1, err
	}
	defer ptmx.Close()

	// Input is written by its own goroutine: a write blocks while the CLI
	// does not read its terminal, and only closing ptmx ends it then.
	in := make(chan string, inputQueue)
	writeDone := make(chan struct{})
	go func() {
		defer close(writeDone)
		for text := range in {
			if _, err := io.WriteString(ptmx, text); err != nil {
				return
			}
		}
	}()
	s.mu.Lock()
	s.stdin = in
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.stdin = nil
		close(in)
		s.mu.Unlock()
		_ = ptmx.Close()
		<-writeDone
	}()

	readDone := make(chan struct{})
	go func() {
		defer close(readDone)
		_, _ = io.Copy(out, ptmx) // ends with EIO when the process exits
	}()
	waitDone := make(chan error, 1)
	go func() { waitDone <- c.Wait() }()

	pid := c.Process.Pid // session leader = process group leader (Setsid)
	var werr error
	select {
	case werr = <-waitDone:
	case <-ctx.Done():
		_ = syscall.Kill(-pid, syscall.SIGTERM)
		select {
		case werr = <-waitDone:
		case <-time.After(3 * time.Second):
			_ = syscall.Kill(-pid, syscall.SIGKILL)
			werr = <-waitDone
		}
	}
	_ = syscall.Kill(-pid, syscall.SIGKILL)
	select {
	case <-readDone:
	case <-time.After(2 * time.Second):
		_ = ptmx.Close()
		<-readDone
	}
	return exitCode(c.ProcessState, werr), nil
}

// pollable returns the PTY master as a non-blocking file on Go's poller
// and closes f. Close then ends pending reads and writes; on the blocking
// file creack/pty returns, a write the CLI never reads stays blocked.
func pollable(f *os.File) (*os.File, error) {
	defer f.Close()
	fd, err := syscall.Dup(int(f.Fd()))
	if err != nil {
		return nil, err
	}
	syscall.CloseOnExec(fd)
	if err := syscall.SetNonblock(fd, true); err != nil {
		_ = syscall.Close(fd)
		return nil, err
	}
	return os.NewFile(uintptr(fd), f.Name()), nil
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
