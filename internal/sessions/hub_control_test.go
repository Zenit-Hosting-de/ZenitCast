package sessions_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/jobs"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/jobs/jobstest"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/sessions"
)

// newQueue returns a queue with its consumer groups and no worker.
func newQueue(t *testing.T) *jobs.Queue {
	t.Helper()
	rdb, prefix := jobstest.Redis(t)
	q := jobs.NewQueue(rdb, prefix)
	if err := q.EnsureGroups(context.Background()); err != nil {
		t.Fatal(err)
	}
	return q
}

// nextCommand reads the next control command, or returns false when none
// arrives within wait.
func nextCommand(t *testing.T, q *jobs.Queue, wait time.Duration) (jobs.Command, bool) {
	t.Helper()
	ds, err := q.ConsumeCommands(context.Background(), "fake-worker", wait)
	if err != nil {
		t.Fatal(err)
	}
	if len(ds) == 0 {
		return jobs.Command{}, false
	}
	if len(ds) != 1 || ds[0].Err != nil {
		t.Fatalf("deliveries %+v", ds)
	}
	return ds[0].Command, true
}

// answer plays the worker for one command: it replies with r (nil = no
// reply) and returns the command it received.
func answer(t *testing.T, q *jobs.Queue, r *jobs.Reply) <-chan jobs.Command {
	t.Helper()
	got := make(chan jobs.Command, 1)
	go func() {
		defer close(got)
		ds, err := q.ConsumeCommands(context.Background(), "fake-worker", 5*time.Second)
		if err != nil || len(ds) != 1 {
			t.Errorf("worker read %+v %v", ds, err)
			return
		}
		if r != nil {
			if err := q.Reply(context.Background(), ds[0].Command.ID, *r); err != nil {
				t.Error(err)
			}
		}
		got <- ds[0].Command
	}()
	return got
}

func TestRequestReplies(t *testing.T) {
	q := newQueue(t)
	hub := sessions.New(sessions.Options{Queue: q, ReplyTimeout: 300 * time.Millisecond, SkipWorkerCheck: true})
	ctx := context.Background()
	up := &jobs.AdapterStateUpdate{Adapter: "a", Health: domain.HealthUp, Version: "1.0"}

	tests := []struct {
		name      string
		call      func() (*jobs.AdapterStateUpdate, error)
		reply     *jobs.Reply
		wantType  jobs.CommandType
		wantState *jobs.AdapterStateUpdate
		wantErr   error
		errSubstr string
	}{
		{name: "probe ok", call: func() (*jobs.AdapterStateUpdate, error) { return hub.Probe(ctx, "a", map[string]string{"TOKEN": "t"}) },
			reply: &jobs.Reply{OK: true, State: up}, wantType: jobs.CmdProbe, wantState: up},
		{name: "probe error", call: func() (*jobs.AdapterStateUpdate, error) { return hub.Probe(ctx, "a", nil) },
			reply: &jobs.Reply{Error: "unbekannter Adapter"}, wantType: jobs.CmdProbe, errSubstr: "sessions: unbekannter Adapter"},
		{name: "probe without reply", call: func() (*jobs.AdapterStateUpdate, error) { return hub.Probe(ctx, "a", nil) },
			wantType: jobs.CmdProbe, wantErr: sessions.ErrTimeout},
		{name: "import ok", call: func() (*jobs.AdapterStateUpdate, error) {
			return hub.ImportCredentials(ctx, "a", []byte("archive"), "admin")
		}, reply: &jobs.Reply{OK: true, State: up}, wantType: jobs.CmdImport, wantState: up},
		{name: "import rejected", call: func() (*jobs.AdapterStateUpdate, error) {
			return hub.ImportCredentials(ctx, "a", []byte("archive"), "admin")
		}, reply: &jobs.Reply{Error: "unsafe archive"}, wantType: jobs.CmdImport, errSubstr: "unsafe archive"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := answer(t, q, tc.reply)
			u, err := tc.call()
			cmd := <-got
			if cmd.Type != tc.wantType || cmd.Adapter != "a" || cmd.ID == "" {
				t.Fatalf("command %+v", cmd)
			}
			switch {
			case tc.wantErr != nil:
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("err = %v, want %v", err, tc.wantErr)
				}
			case tc.errSubstr != "":
				if err == nil || !strings.Contains(err.Error(), tc.errSubstr) || u != nil {
					t.Fatalf("result %+v err %v, want error %q", u, err, tc.errSubstr)
				}
			default:
				if err != nil || u == nil || *u != *tc.wantState {
					t.Fatalf("result %+v err %v", u, err)
				}
			}
			if tc.wantType == jobs.CmdProbe && tc.name == "probe ok" && cmd.Env["TOKEN"] != "t" {
				t.Fatalf("probe env not sent: %+v", cmd.Env)
			}
			if tc.wantType == jobs.CmdImport && (string(cmd.Data) != "archive" || cmd.Actor != "admin") {
				t.Fatalf("import command %+v", cmd)
			}
		})
	}
}

// Without a worker heartbeat no command is queued: it would run whenever a
// worker starts, long after the user gave up.
func TestRequestsNeedWorker(t *testing.T) {
	q := newQueue(t)
	hub := sessions.New(sessions.Options{Queue: q, ReplyTimeout: time.Second})
	ctx := context.Background()
	calls := map[string]func() error{
		"probe":  func() error { _, err := hub.Probe(ctx, "a", nil); return err },
		"import": func() error { _, err := hub.ImportCredentials(ctx, "a", []byte("x"), "admin"); return err },
		"start":  func() error { _, err := hub.Start(ctx, "a", sessions.KindInstall, "admin"); return err },
	}
	for name, call := range calls {
		t.Run(name, func(t *testing.T) {
			if err := call(); !errors.Is(err, sessions.ErrWorkerUnavailable) {
				t.Fatalf("err = %v", err)
			}
			if cmd, ok := nextCommand(t, q, 50*time.Millisecond); ok {
				t.Fatalf("command queued without worker: %+v", cmd)
			}
		})
	}
}

func TestStartValidatesArguments(t *testing.T) {
	q := newQueue(t)
	hub := sessions.New(sessions.Options{Queue: q, SkipWorkerCheck: true})
	ctx := context.Background()
	tests := []struct {
		name    string
		adapter string
		kind    sessions.Kind
		want    string
	}{
		{"invalid kind", "a", "reboot", `invalid kind "reboot"`},
		{"empty kind", "a", "", "invalid kind"},
		{"empty adapter", "", sessions.KindLogin, "adapter id is required"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := hub.Start(ctx, tc.adapter, tc.kind, "admin"); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
			if cmd, ok := nextCommand(t, q, 50*time.Millisecond); ok {
				t.Fatalf("command queued: %+v", cmd)
			}
		})
	}

	id, err := hub.Start(ctx, "a", sessions.KindLogin, "admin")
	if err != nil {
		t.Fatal(err)
	}
	m, err := hub.Meta(ctx, id)
	if err != nil || m.ID != id || m.Adapter != "a" || m.Kind != sessions.KindLogin || m.Actor != "admin" || m.StartedAt.IsZero() {
		t.Fatalf("meta %+v %v", m, err)
	}
	cmd, ok := nextCommand(t, q, time.Second)
	if !ok || cmd.Type != jobs.CmdSession || cmd.SessionID != id || cmd.Kind != sessions.KindLogin || cmd.Actor != "admin" {
		t.Fatalf("session command %+v", cmd)
	}
}

func TestInputAndCancelCommands(t *testing.T) {
	q := newQueue(t)
	hub := sessions.New(sessions.Options{Queue: q, SkipWorkerCheck: true})
	ctx := context.Background()
	for _, m := range []jobs.SessionMeta{
		{ID: "login", Adapter: "a", Kind: sessions.KindLogin, StartedAt: time.Now()},
		{ID: "install", Adapter: "a", Kind: sessions.KindInstall, StartedAt: time.Now()},
	} {
		if err := q.SaveSessionMeta(ctx, m); err != nil {
			t.Fatal(err)
		}
	}
	tests := []struct {
		name    string
		call    func() error
		wantErr error  // errors.Is target
		errText string // or error text
		want    *jobs.Command
	}{
		{name: "input", call: func() error { return hub.SendInput(ctx, "login", "1234") },
			want: &jobs.Command{Type: jobs.CmdInput, SessionID: "login", Text: "1234"}},
		{name: "input of 4096 bytes", call: func() error { return hub.SendInput(ctx, "login", strings.Repeat("x", 4096)) },
			want: &jobs.Command{Type: jobs.CmdInput, SessionID: "login", Text: strings.Repeat("x", 4096)}},
		{name: "input too long", call: func() error { return hub.SendInput(ctx, "login", strings.Repeat("x", 4097)) },
			errText: "invalid input"},
		{name: "input with NUL", call: func() error { return hub.SendInput(ctx, "login", "a\x00b") }, errText: "invalid input"},
		{name: "input to install session", call: func() error { return hub.SendInput(ctx, "install", "y") },
			wantErr: sessions.ErrNotInteractive},
		{name: "input to unknown session", call: func() error { return hub.SendInput(ctx, "gone", "y") },
			wantErr: sessions.ErrUnknownSession},
		{name: "cancel", call: func() error { return hub.Cancel(ctx, "install") },
			want: &jobs.Command{Type: jobs.CmdCancel, SessionID: "install"}},
		{name: "cancel unknown session", call: func() error { return hub.Cancel(ctx, "gone") },
			wantErr: sessions.ErrUnknownSession},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.call()
			switch {
			case tc.wantErr != nil:
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("err = %v, want %v", err, tc.wantErr)
				}
			case tc.errText != "":
				if err == nil || !strings.Contains(err.Error(), tc.errText) {
					t.Fatalf("err = %v, want %q", err, tc.errText)
				}
			case err != nil:
				t.Fatal(err)
			}
			cmd, ok := nextCommand(t, q, 50*time.Millisecond)
			if tc.want == nil {
				if ok {
					t.Fatalf("command queued: %+v", cmd)
				}
				return
			}
			if !ok || cmd.Type != tc.want.Type || cmd.SessionID != tc.want.SessionID || cmd.Text != tc.want.Text || cmd.ID == "" {
				t.Fatalf("command %+v, want %+v", cmd, tc.want)
			}
		})
	}
}

func TestSubscribeEndsAtExitContextOrExpiry(t *testing.T) {
	q := newQueue(t)
	hub := sessions.New(sessions.Options{Queue: q, SkipWorkerCheck: true})
	ctx := context.Background()
	save := func(id string) {
		t.Helper()
		if err := q.SaveSessionMeta(ctx, jobs.SessionMeta{ID: id, Adapter: "a", Kind: sessions.KindInstall, StartedAt: time.Now()}); err != nil {
			t.Fatal(err)
		}
	}
	appendEv := func(id string, ev sessions.Event) {
		t.Helper()
		if err := q.AppendSessionEvent(ctx, id, ev); err != nil {
			t.Fatal(err)
		}
	}
	drain := func(ch <-chan sessions.Event, within time.Duration) []sessions.Event {
		t.Helper()
		var evs []sessions.Event
		timeout := time.After(within)
		for {
			select {
			case ev, ok := <-ch:
				if !ok {
					return evs
				}
				evs = append(evs, ev)
			case <-timeout:
				t.Fatalf("channel not closed within %s; got %+v", within, evs)
			}
		}
	}

	t.Run("exit ends the stream", func(t *testing.T) {
		save("done")
		appendEv("done", sessions.Event{Type: jobs.EventOutput, Text: "a"})
		appendEv("done", sessions.Event{Type: jobs.EventExit, Code: 3})
		appendEv("done", sessions.Event{Type: jobs.EventOutput, Text: "after exit"})
		ch, err := hub.Subscribe(ctx, "done")
		if err != nil {
			t.Fatal(err)
		}
		evs := drain(ch, 5*time.Second)
		if len(evs) != 2 || evs[0].Text != "a" || evs[1].Type != jobs.EventExit || evs[1].Code != 3 {
			t.Fatalf("events %+v", evs)
		}
	})

	t.Run("late events arrive", func(t *testing.T) {
		save("live")
		ch, err := hub.Subscribe(ctx, "live")
		if err != nil {
			t.Fatal(err)
		}
		time.Sleep(100 * time.Millisecond)
		appendEv("live", sessions.Event{Type: jobs.EventOutput, Text: "x"})
		appendEv("live", sessions.Event{Type: jobs.EventExit})
		if evs := drain(ch, 10*time.Second); len(evs) != 2 || evs[0].Text != "x" {
			t.Fatalf("events %+v", evs)
		}
	})

	t.Run("context end closes the channel", func(t *testing.T) {
		save("open")
		cctx, cancel := context.WithCancel(ctx)
		ch, err := hub.Subscribe(cctx, "open")
		if err != nil {
			t.Fatal(err)
		}
		cancel()
		// A blocking read already sent to Redis may run out its 5 s block.
		if evs := drain(ch, 10*time.Second); len(evs) != 0 {
			t.Fatalf("events %+v", evs)
		}
	})

	t.Run("expired session closes the channel", func(t *testing.T) {
		save("expiring")
		ch, err := hub.Subscribe(ctx, "expiring")
		if err != nil {
			t.Fatal(err)
		}
		if err := q.Redis().Del(ctx, q.Keys().SessionMeta("expiring")).Err(); err != nil {
			t.Fatal(err)
		}
		// One idle read (5 s block) passes before the expiry is noticed.
		if evs := drain(ch, 15*time.Second); len(evs) != 0 {
			t.Fatalf("events %+v", evs)
		}
	})
}
