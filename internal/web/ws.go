package web

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"sync/atomic"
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
const (
	wsRecheckInterval = 5 * time.Second
	wsCommandTimeout  = 5 * time.Second
	wsMaxOpenSockets  = 16
	wsCmdRatePerMin   = 1200 // 20 commands/sec sustained
	wsCmdBurst        = 40
)

// socketAuthorized reports whether the login session behind a socket still
// belongs to an active admin. Only a definite revocation returns false;
// lookup errors are logged and do not close the socket.
func (s *Server) socketAuthorized(ctx context.Context, token string) bool {
	return s.socketAuthorizedMode(ctx, token, false)
}

// socketAuthorizedStrict reports whether the login session behind a socket
// still belongs to an active admin, failing closed on any lookup error.
func (s *Server) socketAuthorizedStrict(ctx context.Context, token string) bool {
	return s.socketAuthorizedMode(ctx, token, true)
}

func (s *Server) socketAuthorizedMode(ctx context.Context, token string, failClosed bool) bool {
	actx, cancel := context.WithTimeout(ctx, wsCommandTimeout)
	defer cancel()
	p, err := s.opts.Auth.Authenticate(actx, token)
	if errors.Is(err, auth.ErrUnauthenticated) {
		return false
	}
	if err != nil {
		if ctx.Err() == nil {
			s.log.Warn("session socket auth check", "err", err)
		}
		return !failClosed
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
	s.bgMu.Lock()
	if s.bgClosed {
		s.bgMu.Unlock()
		writeErr(w, http.StatusServiceUnavailable, "unavailable", "Der Server fährt gerade herunter.", nil)
		return
	}
	if s.wsOpen >= wsMaxOpenSockets {
		s.bgMu.Unlock()
		writeErr(w, http.StatusTooManyRequests, "too_many_connections", "Es sind zu viele Sitzungsverbindungen geöffnet.", nil)
		return
	}
	s.wsOpen++
	s.bgMu.Unlock()
	released := false
	releaseSocket := func() {
		if released {
			return
		}
		released = true
		s.bgMu.Lock()
		if s.wsOpen > 0 {
			s.wsOpen--
		}
		s.bgMu.Unlock()
	}
	defer releaseSocket()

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
	// revoked marks the socket as revoked and cancels its context so the main
	// loop (single owner of conn.Close) sends StatusPolicyViolation.
	var revokedFlag atomic.Bool
	revoked := func() {
		if revokedFlag.CompareAndSwap(false, true) {
			s.log.Info("session socket closed: access revoked", "session", id, "actor", actor)
		}
		cancel()
	}

	events, err := s.opts.Sessions.Subscribe(ctx, id)
	if err != nil {
		_ = conn.Close(websocket.StatusPolicyViolation, "unknown session")
		return
	}

	// Reader: client input.
	cmdLimiter := newMediaLimiter(wsCmdRatePerMin, wsCmdBurst, mediaLimiterTTL, 1)
	readerStarted = true
	go func() {
		defer close(readerDone)
		defer cancel()
		for {
			var m clientMessage
			if err := wsjson.Read(ctx, conn, &m); err != nil {
				return
			}
			if m.Type != "input" && m.Type != "cancel" {
				continue
			}
			if ok, _ := cmdLimiter.allow("ws", s.now()); !ok {
				continue
			}
			if !s.socketAuthorizedStrict(ctx, token) {
				revoked()
				return
			}
			switch m.Type {
			case "input":
				if len(m.Text) > 4096 {
					continue
				}
				cctx, ccancel := context.WithTimeout(ctx, wsCommandTimeout)
				err := s.opts.Sessions.SendInput(cctx, id, m.Text)
				ccancel()
				if err != nil && !errors.Is(err, sessions.ErrNotInteractive) {
					s.log.Warn("session input", "session", id, "err", err)
				}
			case "cancel":
				cctx, ccancel := context.WithTimeout(ctx, wsCommandTimeout)
				err := s.opts.Sessions.Cancel(cctx, id)
				ccancel()
				if err != nil {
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
			if revokedFlag.Load() {
				_ = conn.Close(websocket.StatusPolicyViolation, "access revoked")
			} else {
				_ = conn.Close(websocket.StatusNormalClosure, "")
			}
			return
		case <-recheck.C:
			if !s.socketAuthorized(ctx, token) {
				if revokedFlag.CompareAndSwap(false, true) {
					s.log.Info("session socket closed: access revoked", "session", id, "actor", actor)
				}
				_ = conn.Close(websocket.StatusPolicyViolation, "access revoked")
				cancel()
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
