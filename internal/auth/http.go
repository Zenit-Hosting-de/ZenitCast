package auth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/crypto"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
)

// CSRFHeader is the request header carrying the CSRF token.
const CSRFHeader = "X-CSRF-Token"

type ctxKey struct{}

// WithPrincipal returns a context carrying p (for tests and internal calls).
func WithPrincipal(ctx context.Context, p *Principal) context.Context {
	return context.WithValue(ctx, ctxKey{}, p)
}

// PrincipalFrom returns the authenticated principal of a request context.
func PrincipalFrom(ctx context.Context) (*Principal, bool) {
	p, ok := ctx.Value(ctxKey{}).(*Principal)
	return p, ok && p != nil
}

// UserFrom returns the authenticated user of a request context.
func UserFrom(ctx context.Context) (*domain.User, bool) {
	p, ok := PrincipalFrom(ctx)
	if !ok {
		return nil, false
	}
	return &p.User, true
}

// Actor returns the username for audit entries ("anonymous" without user).
func Actor(ctx context.Context) string {
	if u, ok := UserFrom(ctx); ok {
		return u.Username
	}
	return "anonymous"
}

// CookieName returns the session cookie name.
func (s *Service) CookieName() string { return s.cookieName }

// SessionToken returns the session token from the request cookie.
func (s *Service) SessionToken(r *http.Request) string {
	c, err := r.Cookie(s.cookieName)
	if err != nil {
		return ""
	}
	return c.Value
}

// SetSessionCookie writes the session cookie (HttpOnly, SameSite=Lax,
// Secure when configured).
func (s *Service) SetSessionCookie(w http.ResponseWriter, ns *NewSession) {
	maxAge := int(math.Ceil(ns.ExpiresAt.Sub(s.now()).Seconds()))
	if maxAge <= 0 {
		maxAge = -1
	}
	http.SetCookie(w, &http.Cookie{
		Name: s.cookieName, Value: ns.Token, Path: "/", Expires: ns.ExpiresAt,
		MaxAge:   maxAge,
		HttpOnly: true, Secure: s.secure, SameSite: http.SameSiteLaxMode,
	})
}

// ClearSessionCookie removes the session cookie.
func (s *Service) ClearSessionCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name: s.cookieName, Value: "", Path: "/", MaxAge: -1,
		HttpOnly: true, Secure: s.secure, SameSite: http.SameSiteLaxMode,
	})
}

// Middleware authenticates the session cookie, if present, and stores the
// principal in the request context. It never rejects a request: invalid
// cookies are cleared, and the route decides via RequireUser/RequireRole.
// Extended sessions get a refreshed cookie.
func (s *Service) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token := s.SessionToken(r)
		if token == "" {
			next.ServeHTTP(w, r)
			return
		}
		p, err := s.Authenticate(r.Context(), token)
		switch {
		case errors.Is(err, ErrUnauthenticated):
			s.ClearSessionCookie(w)
		case err != nil:
			s.log.Error("session lookup failed", "err", err)
			WriteError(w, http.StatusInternalServerError, "internal", "Interner Fehler.")
			return
		default:
			if p.Extended {
				s.SetSessionCookie(w, &NewSession{Token: token, ExpiresAt: p.ExpiresAt})
			}
			r = r.WithContext(WithPrincipal(r.Context(), p))
		}
		next.ServeHTTP(w, r)
	})
}

// RequireUser rejects requests without an authenticated user (401).
func RequireUser(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, ok := PrincipalFrom(r.Context()); !ok {
			WriteError(w, http.StatusUnauthorized, "unauthorized", "Melde dich an.")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// RequireRole rejects requests without a user (401) or whose user has none
// of roles (403). Admins pass every role check.
func RequireRole(roles ...domain.Role) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			p, ok := PrincipalFrom(r.Context())
			if !ok {
				WriteError(w, http.StatusUnauthorized, "unauthorized", "Melde dich an.")
				return
			}
			if !p.HasRole(roles...) {
				WriteError(w, http.StatusForbidden, "forbidden", "Dafür fehlen dir die Rechte.")
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// IsSafeMethod reports whether a method does not change state (GET, HEAD,
// OPTIONS, TRACE).
func IsSafeMethod(m string) bool {
	switch m {
	case http.MethodGet, http.MethodHead, http.MethodOptions, http.MethodTrace:
		return true
	}
	return false
}

// RequireCSRF checks, for every non-safe request of an authenticated user,
// that the X-CSRF-Token header equals the session's CSRF token (constant
// time); otherwise 403 with code "csrf". Requests without a session pass
// through (public endpoints such as login and setup are protected by
// SameSite=Lax and contain no session to abuse).
func RequireCSRF(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !IsSafeMethod(r.Method) {
			if p, ok := PrincipalFrom(r.Context()); ok {
				h := r.Header.Get(CSRFHeader)
				if p.CSRFToken == "" || h == "" || !crypto.Equal(h, p.CSRFToken) {
					WriteError(w, http.StatusForbidden, "csrf", "Ungültiges oder fehlendes CSRF-Token. Lade die Seite neu.")
					return
				}
			}
		}
		next.ServeHTTP(w, r)
	})
}

// errorBody is the API error shape.
type errorBody struct {
	Error struct {
		Code    string       `json:"code"`
		Message string       `json:"message"`
		Details []FieldError `json:"details,omitempty"`
	} `json:"error"`
}

// WriteError writes {"error":{"code","message"}} with status.
func WriteError(w http.ResponseWriter, status int, code, message string) {
	writeErrorDetails(w, status, code, message, nil)
}

func writeErrorDetails(w http.ResponseWriter, status int, code, message string, details []FieldError) {
	var b errorBody
	b.Error.Code, b.Error.Message, b.Error.Details = code, message, details
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(b)
}

// WriteServiceError maps an error of this package to an HTTP response and
// reports whether it did (false: unknown error, nothing written).
func WriteServiceError(w http.ResponseWriter, err error) bool {
	var rl *RateLimitError
	var ve *ValidationError
	switch {
	case errors.As(err, &rl):
		secs := int(math.Ceil(rl.RetryAfter.Seconds()))
		if secs < 1 {
			secs = 1
		}
		w.Header().Set("Retry-After", strconv.Itoa(secs))
		WriteError(w, http.StatusTooManyRequests, "rate_limited",
			fmt.Sprintf("Zu viele Versuche. Warte %d Sekunden.", secs))
	case errors.As(err, &ve):
		writeErrorDetails(w, http.StatusUnprocessableEntity, "invalid", "Prüfe deine Eingaben.", ve.Fields)
	case errors.Is(err, ErrInvalidCredentials):
		WriteError(w, http.StatusUnauthorized, "invalid_credentials", "Benutzername oder Passwort ist falsch.")
	case errors.Is(err, ErrInvalidPassword):
		writeErrorDetails(w, http.StatusUnprocessableEntity, "invalid_password", "Das aktuelle Passwort stimmt nicht.",
			[]FieldError{{Path: "currentPassword", Message: "Das aktuelle Passwort stimmt nicht."}})
	case errors.Is(err, ErrInvalidSetupKey):
		WriteError(w, http.StatusUnauthorized, "invalid_setup_key", "Der Setup-Key ist falsch. Kopiere ihn ohne Leerzeichen; Groß-/Kleinschreibung zählt.")
	case errors.Is(err, ErrUnauthenticated):
		WriteError(w, http.StatusUnauthorized, "unauthorized", "Melde dich an.")
	case errors.Is(err, ErrSetupNotRequired):
		WriteError(w, http.StatusConflict, "setup_completed", "Die Einrichtung ist bereits abgeschlossen.")
	case errors.Is(err, ErrUserExists):
		WriteError(w, http.StatusConflict, "conflict", "Dieser Benutzername ist bereits vergeben.")
	case errors.Is(err, ErrLastAdmin):
		WriteError(w, http.StatusConflict, "last_admin", "Der letzte aktive Admin kann nicht entfernt, herabgestuft oder deaktiviert werden.")
	case errors.Is(err, ErrNotFound):
		WriteError(w, http.StatusNotFound, "not_found", "Benutzer nicht gefunden.")
	default:
		return false
	}
	return true
}

// --- client IP ----------------------------------------------------------------

type proxyList []netip.Prefix

func parseProxies(cidrs []string) (proxyList, error) {
	var out proxyList
	for _, c := range cidrs {
		c = strings.TrimSpace(c)
		if c == "" {
			continue
		}
		if !strings.Contains(c, "/") {
			a, err := netip.ParseAddr(c)
			if err != nil {
				return nil, fmt.Errorf("auth: trusted proxy %q: %w", c, err)
			}
			a = a.WithZone("").Unmap()
			out = append(out, netip.PrefixFrom(a, a.BitLen()))
			continue
		}
		p, err := netip.ParsePrefix(c)
		if err != nil {
			return nil, fmt.Errorf("auth: trusted proxy %q: %w", c, err)
		}
		if p.Addr().Is4In6() && p.Bits() >= 96 {
			p = netip.PrefixFrom(p.Addr().Unmap(), p.Bits()-96)
		}
		out = append(out, p.Masked())
	}
	return out, nil
}

func (pl proxyList) trusted(a netip.Addr) bool {
	a = a.Unmap()
	for _, p := range pl {
		if p.Contains(a) {
			return true
		}
	}
	return false
}

// ClientIP returns the client address of r. X-Forwarded-For is only used
// when the direct peer is a trusted proxy; then the right-most address that
// is not a trusted proxy wins.
func (s *Service) ClientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	peer, err := netip.ParseAddr(host)
	if err != nil {
		return host
	}
	peer = peer.WithZone("").Unmap()
	if len(s.proxies) == 0 || !s.proxies.trusted(peer) {
		return peer.String()
	}
	hops := strings.Split(strings.Join(r.Header.Values("X-Forwarded-For"), ","), ",")
	for i := len(hops) - 1; i >= 0; i-- {
		a, err := parseHop(strings.TrimSpace(hops[i]))
		if err != nil {
			break
		}
		a = a.WithZone("").Unmap()
		if !s.proxies.trusted(a) {
			return a.String()
		}
	}
	return peer.String()
}

// parseHop parses one X-Forwarded-For entry. Some proxies append the
// client port ("203.0.113.5:51234", "[2001:db8::1]:443"); it is dropped.
func parseHop(h string) (netip.Addr, error) {
	a, err := netip.ParseAddr(h)
	if err == nil {
		return a, nil
	}
	ap, perr := netip.ParseAddrPort(h)
	if perr != nil {
		return netip.Addr{}, err
	}
	return ap.Addr(), nil
}

// Client returns IP and user agent of r.
func (s *Service) Client(r *http.Request) ClientInfo {
	return ClientInfo{IP: s.ClientIP(r), UserAgent: r.UserAgent()}
}
