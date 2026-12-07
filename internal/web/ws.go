package web

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/auth"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/sessions"
)

// clientMessage is a message from the browser on a session socket.
type clientMessage struct {
	Type string `json:"type"` // "input" or "cancel"
	Text string `json:"text"`
}

// sessionSocket bridges /api/ws/sessions/{id} to the session hub: every
// session event is sent as {"type":"output","text"} or {"type":"exit",
// "code"}; {"type":"input","text"} from the client is written to the login
// PTY, {"type":"cancel"} ends the session.
func (s *Server) sessionSocket(w http.ResponseWriter, r *http.Request) {
	// Cross-site WebSocket hijacking: browsers always send Origin on the
	// handshake, and the session cookie would be attached.
	if origin := r.Header.Get("Origin"); origin != "" && !s.allowedOrigin(r, origin) {
		writeErr(w, http.StatusForbidden, "csrf", "Die Verbindung kommt von einer fremden Website und wurde abgelehnt.", nil)
		return
	}
	if s.opts.Sessions == nil {
		s.fail(w, r, errUnavailable)
		return
	}
	id := r.PathValue("id")
	if _, err := s.opts.Sessions.Meta(r.Context(), id); err != nil {
		s.fail(w, r, err)
		return
	}
	opts := &websocket.AcceptOptions{}
	if u, err := url.Parse(s.opts.PublicURL); err == nil && u.Host != "" {
		opts.OriginPatterns = []string{u.Host}
	}
	conn, err := websocket.Accept(w, r, opts)
	if err != nil {
		return // Accept has written the answer.
	}
	defer conn.CloseNow()
	conn.SetReadLimit(64 << 10)

	// The request context ends with the handler; use our own for the bridge.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	actor := auth.Actor(r.Context())

	events, err := s.opts.Sessions.Subscribe(ctx, id)
	if err != nil {
		_ = conn.Close(websocket.StatusPolicyViolation, "unknown session")
		return
	}

	// Reader: client input.
	go func() {
		defer cancel()
		for {
			var m clientMessage
			if err := wsjson.Read(ctx, conn, &m); err != nil {
				return
			}
			switch m.Type {
			case "input":
				if len(m.Text) > 4096 {
					continue
				}
				if err := s.opts.Sessions.SendInput(ctx, id, m.Text); err != nil && !errors.Is(err, sessions.ErrNotInteractive) {
					s.log.Warn("session input", "session", id, "err", err)
				}
			case "cancel":
				if err := s.opts.Sessions.Cancel(ctx, id); err != nil {
					s.log.Warn("session cancel", "session", id, "err", err)
				}
				s.log.Info("session cancelled", "session", id, "actor", actor)
			}
		}
	}()

	ping := time.NewTicker(30 * time.Second)
	defer ping.Stop()
	for {
		select {
		case <-ctx.Done():
			_ = conn.Close(websocket.StatusNormalClosure, "")
			return
		case <-ping.C:
			pctx, pcancel := context.WithTimeout(ctx, 10*time.Second)
			err := conn.Ping(pctx)
			pcancel()
			if err != nil {
				return
			}
		case ev, ok := <-events:
			if !ok {
				_ = conn.Close(websocket.StatusNormalClosure, "session ended")
				return
			}
			wctx, wcancel := context.WithTimeout(ctx, 10*time.Second)
			err := wsjson.Write(wctx, conn, ev)
			wcancel()
			if err != nil {
				return
			}
		}
	}
}
