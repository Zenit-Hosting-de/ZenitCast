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
