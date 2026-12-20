package web

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/auth"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/jobs"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/sessions"
)

// TestSessionSocketRevoked: an open CLI session socket is closed once its
// user loses admin access (the role is only checked on the handshake).
func TestSessionSocketRevoked(t *testing.T) {
	demote := domain.RoleEditor
	inactive := false
	newPW := "ganz-neues-passwort-456"
	cases := map[string]func(ctx context.Context, e *testEnv, id uuid.UUID) error{
		"deactivated": func(ctx context.Context, e *testEnv, id uuid.UUID) error {
			_, err := e.auth.UpdateUser(ctx, "admin", id, auth.UserUpdate{Active: &inactive})
			return err
		},
		"demoted": func(ctx context.Context, e *testEnv, id uuid.UUID) error {
			_, err := e.auth.UpdateUser(ctx, "admin", id, auth.UserUpdate{Role: &demote})
			return err
		},
		"password changed": func(ctx context.Context, e *testEnv, id uuid.UUID) error {
			_, err := e.auth.UpdateUser(ctx, "admin", id, auth.UserUpdate{Password: &newPW})
			return err
		},
		"deleted": func(ctx context.Context, e *testEnv, id uuid.UUID) error {
			return e.auth.DeleteUser(ctx, "admin", id)
		},
	}
	for name, revoke := range cases {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			ctx := context.Background()
			q := jobs.NewQueue(e.srv.opts.Redis, e.srv.opts.Prefix)
			opts := e.srv.opts
			opts.Sessions = sessions.New(sessions.Options{Queue: q})
			opts.Metrics = nil
			srv, err := New(opts)
			if err != nil {
				t.Fatal(err)
			}
			srv.wsRecheck = 50 * time.Millisecond
			e.ts.Config.Handler = srv.Handler()

			u, err := e.auth.CreateUser(ctx, "admin", auth.UserInput{Username: "second", DisplayName: "Second",
				Password: "second-passwort-123", Role: domain.RoleAdmin})
			if err != nil {
				t.Fatal(err)
			}
			_, ns, err := e.auth.Login(ctx, "second", "second-passwort-123", auth.ClientInfo{IP: "127.0.0.1"})
			if err != nil {
				t.Fatal(err)
			}
			sid := uuid.NewString()
			if err := q.SaveSessionMeta(ctx, jobs.SessionMeta{ID: sid, Adapter: "fake", Kind: sessions.KindLogin,
				Actor: "second", StartedAt: time.Now()}); err != nil {
				t.Fatal(err)
			}
			if err := q.AppendSessionEvent(ctx, sid, jobs.SessionEvent{Type: "output", Text: "hello"}); err != nil {
				t.Fatal(err)
			}

			h := http.Header{}
			h.Set("Origin", e.ts.URL)
			h.Set("Cookie", "zc_session="+ns.Token)
			dctx, dcancel := context.WithTimeout(ctx, 10*time.Second)
			defer dcancel()
			conn, _, err := websocket.Dial(dctx, "ws"+strings.TrimPrefix(e.ts.URL, "http")+"/api/ws/sessions/"+sid,
				&websocket.DialOptions{HTTPHeader: h})
			if err != nil {
				t.Fatal(err)
			}
			defer conn.CloseNow()
			var ev jobs.SessionEvent
			if err := wsjson.Read(dctx, conn, &ev); err != nil || ev.Text != "hello" {
				t.Fatalf("first event: %+v %v", ev, err)
			}
			if err := revoke(ctx, e, u.ID); err != nil {
				t.Fatal(err)
			}
			time.Sleep(300 * time.Millisecond)
			if err := q.AppendSessionEvent(ctx, sid, jobs.SessionEvent{Type: "output", Text: "secret-token"}); err != nil {
				t.Fatal(err)
			}
			for {
				err := wsjson.Read(dctx, conn, &ev)
				if err != nil {
					var ce websocket.CloseError
					if !errors.As(err, &ce) || ce.Code != websocket.StatusPolicyViolation {
						t.Fatalf("want policy violation close, got %v", err)
					}
					return
				}
				if ev.Text == "secret-token" {
					t.Fatal("revoked user received output")
				}
			}
		})
	}
}

func TestSessionSocketLogoutRevocation(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	q := jobs.NewQueue(e.srv.opts.Redis, e.srv.opts.Prefix)
	opts := e.srv.opts
	opts.Sessions = sessions.New(sessions.Options{Queue: q})
	opts.Metrics = nil
	srv, err := New(opts)
	if err != nil {
		t.Fatal(err)
	}
	srv.wsRecheck = 50 * time.Millisecond
	e.ts.Config.Handler = srv.Handler()

	_, err = e.auth.CreateUser(ctx, "admin", auth.UserInput{Username: "logout-admin", DisplayName: "Logout Admin",
		Password: "logout-passwort-123", Role: domain.RoleAdmin})
	if err != nil {
		t.Fatal(err)
	}
	_, ns, err := e.auth.Login(ctx, "logout-admin", "logout-passwort-123", auth.ClientInfo{IP: "127.0.0.1"})
	if err != nil {
		t.Fatal(err)
	}
	sid := uuid.NewString()
	if err := q.SaveSessionMeta(ctx, jobs.SessionMeta{ID: sid, Adapter: "fake", Kind: sessions.KindLogin,
		Actor: "logout-admin", StartedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if err := q.AppendSessionEvent(ctx, sid, jobs.SessionEvent{Type: "output", Text: "welcome"}); err != nil {
		t.Fatal(err)
	}

	h := http.Header{}
	h.Set("Origin", e.ts.URL)
	h.Set("Cookie", "zc_session="+ns.Token)
	dctx, dcancel := context.WithTimeout(ctx, 10*time.Second)
	defer dcancel()
	conn, _, err := websocket.Dial(dctx, "ws"+strings.TrimPrefix(e.ts.URL, "http")+"/api/ws/sessions/"+sid,
		&websocket.DialOptions{HTTPHeader: h})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.CloseNow()
	var ev jobs.SessionEvent
	if err := wsjson.Read(dctx, conn, &ev); err != nil || ev.Text != "welcome" {
		t.Fatalf("first event: %+v %v", ev, err)
	}

	if err := e.auth.Logout(ctx, ns.Token); err != nil {
		t.Fatal(err)
	}
	// Sending an input command immediately after logout must close the socket right away.
	if err := wsjson.Write(dctx, conn, clientMessage{Type: "input", Text: "ls"}); err != nil {
		t.Fatal(err)
	}
	err = wsjson.Read(dctx, conn, &ev)
	var ce websocket.CloseError
	if !errors.As(err, &ce) || ce.Code != websocket.StatusPolicyViolation {
		t.Fatalf("want policy violation close after logout + input, got %v", err)
	}
}

func TestSessionSocketImmediateMessageAuthGuardAndFailClosed(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	q := jobs.NewQueue(e.srv.opts.Redis, e.srv.opts.Prefix)
	opts := e.srv.opts
	opts.Sessions = sessions.New(sessions.Options{Queue: q})
	opts.Metrics = nil
	srv, err := New(opts)
	if err != nil {
		t.Fatal(err)
	}
	// Long recheck interval proves the close came from the immediate per-message auth guard.
	srv.wsRecheck = time.Hour
	e.ts.Config.Handler = srv.Handler()

	// Strict mode must fail closed on canceled/lookup-error contexts.
	cancelledCtx, cancel := context.WithCancel(ctx)
	cancel()
	if srv.socketAuthorizedStrict(cancelledCtx, "any-token") {
		t.Fatal("expected socketAuthorizedStrict to fail closed on context error")
	}

	u, err := e.auth.CreateUser(ctx, "admin", auth.UserInput{Username: "guard-admin", DisplayName: "Guard Admin",
		Password: "guard-passwort-123", Role: domain.RoleAdmin})
	if err != nil {
		t.Fatal(err)
	}
	_, ns, err := e.auth.Login(ctx, "guard-admin", "guard-passwort-123", auth.ClientInfo{IP: "127.0.0.1"})
	if err != nil {
		t.Fatal(err)
	}
	sid := uuid.NewString()
	if err := q.SaveSessionMeta(ctx, jobs.SessionMeta{ID: sid, Adapter: "fake", Kind: sessions.KindLogin,
		Actor: "guard-admin", StartedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	h := http.Header{}
	h.Set("Origin", e.ts.URL)
	h.Set("Cookie", "zc_session="+ns.Token)
	dctx, dcancel := context.WithTimeout(ctx, 5*time.Second)
	defer dcancel()
	conn, _, err := websocket.Dial(dctx, "ws"+strings.TrimPrefix(e.ts.URL, "http")+"/api/ws/sessions/"+sid,
		&websocket.DialOptions{HTTPHeader: h})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.CloseNow()

	demote := domain.RoleEditor
	if _, err := e.auth.UpdateUser(ctx, "admin", u.ID, auth.UserUpdate{Role: &demote}); err != nil {
		t.Fatal(err)
	}
	if err := wsjson.Write(dctx, conn, clientMessage{Type: "cancel"}); err != nil {
		t.Fatal(err)
	}
	var ev jobs.SessionEvent
	err = wsjson.Read(dctx, conn, &ev)
	var ce websocket.CloseError
	if !errors.As(err, &ce) || ce.Code != websocket.StatusPolicyViolation {
		t.Fatalf("want immediate policy violation close on cancel frame, got %v", err)
	}
}

func TestSessionSocketRejectsNonAdminHandshake(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	q := jobs.NewQueue(e.srv.opts.Redis, e.srv.opts.Prefix)
	opts := e.srv.opts
	opts.Sessions = sessions.New(sessions.Options{Queue: q})
	opts.Metrics = nil
	srv, err := New(opts)
	if err != nil {
		t.Fatal(err)
	}
	e.ts.Config.Handler = srv.Handler()

	sid := uuid.NewString()
	if err := q.SaveSessionMeta(ctx, jobs.SessionMeta{ID: sid, Adapter: "fake", Kind: sessions.KindLogin,
		Actor: "admin", StartedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	for _, role := range []domain.Role{domain.RoleEditor, domain.RoleReviewer} {
		tok, _, _ := e.loginAs("ws-"+string(role), role)
		h := http.Header{}
		h.Set("Origin", e.ts.URL)
		h.Set("Cookie", "zc_session="+tok)
		dctx, dcancel := context.WithTimeout(ctx, 5*time.Second)
		conn, resp, err := websocket.Dial(dctx, "ws"+strings.TrimPrefix(e.ts.URL, "http")+"/api/ws/sessions/"+sid,
			&websocket.DialOptions{HTTPHeader: h})
		dcancel()
		if err == nil {
			_ = conn.CloseNow()
			t.Fatalf("%s unexpectedly allowed to open session socket", role)
		}
		if resp == nil || resp.StatusCode != http.StatusForbidden {
			t.Fatalf("%s handshake status = %v, err = %v, want 403", role, resp, err)
		}
	}
}

func TestSessionSocketHardening(t *testing.T) {
	newWSServer := func(t *testing.T, publicURL string) (*testEnv, *Server, *jobs.Queue, string, string) {
		t.Helper()
		e := newEnv(t)
		ctx := context.Background()
		q := jobs.NewQueue(e.srv.opts.Redis, e.srv.opts.Prefix)
		opts := e.srv.opts
		opts.Sessions = sessions.New(sessions.Options{Queue: q})
		opts.Metrics = nil
		if publicURL != "" {
			opts.PublicURL = publicURL
		}
		srv, err := New(opts)
		if err != nil {
			t.Fatal(err)
		}
		srv.wsRecheck = time.Hour
		e.ts.Config.Handler = srv.Handler()
		sid := uuid.NewString()
		if err := q.SaveSessionMeta(ctx, jobs.SessionMeta{ID: sid, Adapter: "fake", Kind: sessions.KindLogin,
			Actor: "admin", StartedAt: time.Now()}); err != nil {
			t.Fatal(err)
		}
		tok, _, _ := e.loginAs("ws-hard-admin", domain.RoleAdmin)
		return e, srv, q, sid, tok
	}

	t.Run("disallowed_and_downgraded_origin", func(t *testing.T) {
		e, _, _, sid, tok := newWSServer(t, "https://studio.example.test")
		for _, origin := range []string{"https://evil.example.test", "http://studio.example.test"} {
			h := http.Header{}
			h.Set("Origin", origin)
			h.Set("Cookie", "zc_session="+tok)
			dctx, dcancel := context.WithTimeout(context.Background(), 5*time.Second)
			conn, resp, err := websocket.Dial(dctx, "ws"+strings.TrimPrefix(e.ts.URL, "http")+"/api/ws/sessions/"+sid,
				&websocket.DialOptions{HTTPHeader: h})
			dcancel()
			if err == nil {
				_ = conn.CloseNow()
				t.Fatalf("origin %q unexpectedly allowed", origin)
			}
			if resp == nil || resp.StatusCode != http.StatusForbidden {
				t.Fatalf("origin %q status = %v err = %v, want 403", origin, resp, err)
			}
		}
	})

	t.Run("max_open_sockets_and_release", func(t *testing.T) {
		e, srv, _, sid, tok := newWSServer(t, "")
		h := http.Header{}
		h.Set("Origin", e.ts.URL)
		h.Set("Cookie", "zc_session="+tok)
		conns := make([]*websocket.Conn, 0, wsMaxOpenSockets)
		for i := range wsMaxOpenSockets {
			dctx, dcancel := context.WithTimeout(context.Background(), 5*time.Second)
			conn, _, err := websocket.Dial(dctx, "ws"+strings.TrimPrefix(e.ts.URL, "http")+"/api/ws/sessions/"+sid,
				&websocket.DialOptions{HTTPHeader: h})
			dcancel()
			if err != nil {
				t.Fatalf("dial %d: %v", i, err)
			}
			conns = append(conns, conn)
		}

		// 17th socket must be rejected with 429.
		dctx, dcancel := context.WithTimeout(context.Background(), 5*time.Second)
		conn17, resp, err := websocket.Dial(dctx, "ws"+strings.TrimPrefix(e.ts.URL, "http")+"/api/ws/sessions/"+sid,
			&websocket.DialOptions{HTTPHeader: h})
		dcancel()
		if err == nil {
			_ = conn17.CloseNow()
			t.Fatal("17th socket unexpectedly accepted")
		}
		if resp == nil || resp.StatusCode != http.StatusTooManyRequests {
			t.Fatalf("17th socket status = %v err = %v, want 429", resp, err)
		}

		// Closing one socket releases its slot.
		_ = conns[0].Close(websocket.StatusNormalClosure, "done")
		conns = conns[1:]
		deadline := time.Now().Add(3 * time.Second)
		for {
			srv.bgMu.Lock()
			open := srv.wsOpen
			srv.bgMu.Unlock()
			if open < wsMaxOpenSockets || time.Now().After(deadline) {
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
		dctx, dcancel = context.WithTimeout(context.Background(), 5*time.Second)
		reopened, _, err := websocket.Dial(dctx, "ws"+strings.TrimPrefix(e.ts.URL, "http")+"/api/ws/sessions/"+sid,
			&websocket.DialOptions{HTTPHeader: h})
		dcancel()
		if err != nil {
			t.Fatalf("socket after release failed: %v", err)
		}
		conns = append(conns, reopened)
		for _, c := range conns {
			_ = c.CloseNow()
		}
	})

	t.Run("cmd_limiter_and_oversized_input", func(t *testing.T) {
		e, srv, q, sid, tok := newWSServer(t, "")
		now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
		srv.opts.Now = func() time.Time { return now }

		h := http.Header{}
		h.Set("Origin", e.ts.URL)
		h.Set("Cookie", "zc_session="+tok)
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		conn, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(e.ts.URL, "http")+"/api/ws/sessions/"+sid,
			&websocket.DialOptions{HTTPHeader: h})
		if err != nil {
			t.Fatal(err)
		}
		defer conn.CloseNow()

		// Oversized input (>4096 bytes) is dropped (consumes one limiter token).
		if err := wsjson.Write(ctx, conn, clientMessage{Type: "input", Text: strings.Repeat("x", 4097)}); err != nil {
			t.Fatal(err)
		}
		// Send more than wsCmdBurst frames at frozen clock; only wsCmdBurst-1 valid frames should be forwarded.
		wantForwarded := int64(wsCmdBurst - 1)
		total := wsCmdBurst + 15
		for range total {
			if err := wsjson.Write(ctx, conn, clientMessage{Type: "input", Text: "a"}); err != nil {
				t.Fatal(err)
			}
		}
		deadline := time.Now().Add(3 * time.Second)
		var count int64
		for time.Now().Before(deadline) {
			count, err = e.srv.opts.Redis.XLen(ctx, q.Keys().Control()).Result()
			if err != nil {
				t.Fatal(err)
			}
			if count >= wantForwarded {
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
		// Wait briefly to ensure excess frames are not queued asynchronously.
		time.Sleep(150 * time.Millisecond)
		count, err = e.srv.opts.Redis.XLen(ctx, q.Keys().Control()).Result()
		if err != nil {
			t.Fatal(err)
		}
		if count != wantForwarded {
			t.Fatalf("forwarded command count = %d, want %d (oversized and excess frames must be dropped)", count, wantForwarded)
		}
	})
}
