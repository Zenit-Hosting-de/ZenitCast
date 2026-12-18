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
	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/sessions"
)

// clientMessage is a message from the browser on a session socket.
type clientMessage struct {
	Type string `json:"type"` // "input" or "cancel"
	Text string `json:"text"`
}

// wsRecheckInterval bounds how long a session socket outlives the login
// session or admin role of its user (deactivation, demotion, password
// change, deletion, logout, expiry). 5 seconds keeps a revoked admin's
// terminal short-lived at the cost of one session lookup per open socket;
// sockets are few (admins only), so it is not configurable.
const wsRecheckInterval = 5 * time.Second

// socketAuthorized reports whether the login session behind a socket still
// belongs to an active admin. Only a definite revocation returns false;
// lookup errors are logged and do not close the socket.
func (s *Server) socketAuthorized(ctx context.Context, token string) bool {
	p, err := s.opts.Auth.Authenticate(ctx, token)
	if errors.Is(err, auth.ErrUnauthenticated) {
		return false
	}
	if err != nil {
		if ctx.Err() == nil {
			s.log.Warn("session socket auth check", "err", err)
		}
		return true
	}
	return p.HasRole(domain.RoleAdmin)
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
	conn.SetReadLimit(64 << 10)

	s.bgMu.Lock()
	if s.bgClosed {
		s.bgMu.Unlock()
		_ = conn.Close(websocket.StatusGoingAway, "server shutting down")
		return
	}
	s.bg.Add(1)
	s.bgMu.Unlock()

	// Derive from s.bgCtx so server shutdown cancels the socket, and cancel
	// when the HTTP request context ends as well.
	ctx, cancel := context.WithCancel(s.bgCtx)
	stopReq := context.AfterFunc(r.Context(), cancel)
	readerDone := make(chan struct{})
	readerStarted := false
	defer func() {
		stopReq()
		cancel()
		_ = conn.CloseNow()
		if readerStarted {
			<-readerDone
		}
		s.bg.Done()
	}()
	actor := auth.Actor(r.Context())
	token := s.opts.Auth.SessionToken(r)
	// revoked closes the socket once the user lost access: the role is
	// only checked on the handshake, so re-check while the socket is open.
	revoked := func() {
		s.log.Info("session socket closed: access revoked", "session", id, "actor", actor)
		_ = conn.Close(websocket.StatusPolicyViolation, "access revoked")
		cancel()
	}

	events, err := s.opts.Sessions.Subscribe(ctx, id)
	if err != nil {
		_ = conn.Close(websocket.StatusPolicyViolation, "unknown session")
		return
	}

	// Reader: client input.
	readerStarted = true
	go func() {
		defer close(readerDone)
		defer cancel()
		for {
			var m clientMessage
			if err := wsjson.Read(ctx, conn, &m); err != nil {
				return
			}
			if (m.Type == "input" || m.Type == "cancel") && !s.socketAuthorized(ctx, token) {
				revoked()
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
	recheck := time.NewTicker(s.wsRecheck)
	defer recheck.Stop()
	for {
		select {
		case <-ctx.Done():
			_ = conn.Close(websocket.StatusNormalClosure, "")
			return
		case <-recheck.C:
			if !s.socketAuthorized(ctx, token) {
				revoked()
				return
			}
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
