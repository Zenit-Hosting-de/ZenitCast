package web

import (
	"bufio"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"runtime/debug"
	"strings"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/auth"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
)

// statusRecorder captures the status code and size of a response. It keeps
// http.Hijacker and http.Flusher working (WebSocket, streaming).
type statusRecorder struct {
	http.ResponseWriter
	status int
	bytes  int64
	hijack bool
}

func (r *statusRecorder) WriteHeader(code int) {
	if r.status == 0 {
		r.status = code
	}
	r.ResponseWriter.WriteHeader(code)
}

func (r *statusRecorder) Write(b []byte) (int, error) {
	if r.status == 0 {
		r.status = http.StatusOK
	}
	n, err := r.ResponseWriter.Write(b)
	r.bytes += int64(n)
	return n, err
}

func (r *statusRecorder) Flush() {
	if f, ok := r.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (r *statusRecorder) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	h, ok := r.ResponseWriter.(http.Hijacker)
	if !ok {
		return nil, nil, errors.New("web: response writer does not support hijacking")
	}
	r.hijack = true
	if r.status == 0 {
		r.status = http.StatusSwitchingProtocols
	}
	return h.Hijack()
}

func (r *statusRecorder) Unwrap() http.ResponseWriter { return r.ResponseWriter }

func (r *statusRecorder) code() int {
	if r.status == 0 {
		return http.StatusOK
	}
	return r.status
}

func recorderOf(w http.ResponseWriter) *statusRecorder {
	if rec, ok := w.(*statusRecorder); ok {
		return rec
	}
	return &statusRecorder{ResponseWriter: w}
}

// logRequests logs one line per request. Health and metrics probes are
// logged at debug level only. Query strings are not logged (OAuth codes).
func (s *Server) logRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := recorderOf(w)
		next.ServeHTTP(rec, r)
		level := slog.LevelInfo
		switch {
		case r.URL.Path == "/healthz" || r.URL.Path == "/readyz" || r.URL.Path == "/metrics":
			level = slog.LevelDebug
		case !strings.HasPrefix(r.URL.Path, "/api/"):
			level = slog.LevelDebug
		case rec.code() >= 500:
			level = slog.LevelError
		}
		s.log.Log(r.Context(), level, "http request",
			"method", r.Method, "path", r.URL.Path, "status", rec.code(), "bytes", rec.bytes,
			"duration_ms", time.Since(start).Milliseconds(), "ip", s.opts.Auth.ClientIP(r))
	})
}

// recoverer turns panics into a 500 answer and logs the stack.
func (s *Server) recoverer(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec := recorderOf(w)
		defer func() {
			if v := recover(); v != nil {
				if v == http.ErrAbortHandler {
					panic(v)
				}
				s.log.Error("panic in handler", "method", r.Method, "path", r.URL.Path,
					"panic", publish.Redact(fmt.Sprint(v)), "stack", publish.Redact(string(debug.Stack())))
				if rec.status == 0 && !rec.hijack {
					writeErr(rec, http.StatusInternalServerError, "internal", "Interner Fehler.", nil)
				}
			}
		}()
		next.ServeHTTP(rec, r)
	})
}

// Security header values. The SPA policy is completed per build with the
// hashes of the inline scripts of index.html (see spaCSP).
const (
	// apiCSP applies to everything that is not the frontend (JSON, health,
	// metrics): nothing may be loaded, framed or executed.
	apiCSP            = "default-src 'none'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'"
	permissionsPolicy = "camera=(), microphone=(), geolocation=(), payment=(), usb=()"
	hstsValue         = "max-age=63072000"
)

// noStorePath reports whether responses for path must never be cached
// (API answers, probes and metrics).
func noStorePath(p string) bool {
	return strings.HasPrefix(p, "/api/") || p == "/api" || p == "/healthz" || p == "/readyz" || p == "/metrics"
}

// securityHeaders sets conservative headers on every response: a strict
// Content Security Policy (the SPA policy for frontend paths, a deny-all
// policy for the API), nosniff, framing and referrer rules, a Permissions
// Policy, HSTS when the public URL uses HTTPS and no-store for API answers.
func (s *Server) securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "same-origin")
		h.Set("Permissions-Policy", permissionsPolicy)
		h.Set("Cross-Origin-Opener-Policy", "same-origin")
		h.Set("Cross-Origin-Resource-Policy", "same-origin")
		if s.hsts {
			h.Set("Strict-Transport-Security", hstsValue)
		}
		if noStorePath(r.URL.Path) {
			h.Set("Content-Security-Policy", apiCSP)
			h.Set("Cache-Control", "no-store")
		} else {
			h.Set("Content-Security-Policy", s.spaCSP)
		}
		next.ServeHTTP(w, r)
	})
}

// inlineScriptRe matches <script> elements; group 1 holds the attributes,
// group 2 the content.
var inlineScriptRe = regexp.MustCompile(`(?is)<script\b([^>]*)>(.*?)</script\s*>`)
var srcAttrRe = regexp.MustCompile(`(?i)\bsrc\s*=`)

// spaCSP builds the Content Security Policy of the frontend. Scripts may
// only come from the own origin plus the inline scripts of index (the
// zenit-ui theme init script), allowed by their SHA-256 hash. Styles allow
// 'unsafe-inline' because Angular injects component styles as <style>
// elements and zenit-ui templates use style attributes. connect-src adds
// the WebSocket origin of publicURL for browsers that do not map 'self' to
// ws(s).
func spaCSP(index []byte, publicURL string) string {
	scripts := []string{"'self'"}
	for _, m := range inlineScriptRe.FindAllSubmatch(index, -1) {
		if srcAttrRe.Match(m[1]) {
			continue
		}
		sum := sha256.Sum256(m[2])
		scripts = append(scripts, "'sha256-"+base64.StdEncoding.EncodeToString(sum[:])+"'")
	}
	connect := []string{"'self'"}
	if u, err := url.Parse(publicURL); err == nil && u.Host != "" {
		switch u.Scheme {
		case "https":
			connect = append(connect, "wss://"+u.Host)
		case "http":
			connect = append(connect, "ws://"+u.Host)
		}
	}
	return strings.Join([]string{
		"default-src 'self'",
		"script-src " + strings.Join(scripts, " "),
		"style-src 'self' 'unsafe-inline'",
		"img-src 'self' data: blob:",
		"media-src 'self' blob:",
		"font-src 'self' data:",
		"connect-src " + strings.Join(connect, " "),
		"object-src 'none'",
		"base-uri 'self'",
		"form-action 'self'",
		"frame-ancestors 'none'",
	}, "; ")
}

// publicOrigin returns scheme://host of a public URL ("" when invalid).
func publicOrigin(publicURL string) string {
	u, err := url.Parse(publicURL)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return ""
	}
	return strings.ToLower(u.Scheme + "://" + u.Host)
}

// publicOriginHost returns the lowercase host of a public URL ("" when invalid).
func publicOriginHost(publicURL string) string {
	u, err := url.Parse(publicURL)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return ""
	}
	return strings.ToLower(u.Host)
}

// allowedOrigin reports whether a browser Origin header names this
// instance: the origin of ZENITCAST_PUBLIC_URL or the origin the request
// was sent to (same Host). "null", unparsable origins, and HTTP downgrades
// when the configured public origin uses HTTPS are rejected.
func (s *Server) allowedOrigin(r *http.Request, origin string) bool {
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return false
	}
	if s.hsts && u.Scheme != "https" {
		return false
	}
	if s.origin != "" {
		if strings.EqualFold(u.Scheme+"://"+u.Host, s.origin) {
			return true
		}
		originHost := s.originHost
		if originHost == "" {
			originHost = publicOriginHost(s.origin)
		}
		if originHost != "" && strings.EqualFold(u.Host, originHost) {
			return false
		}
	}
	return strings.EqualFold(u.Host, r.Host)
}

// checkOrigin rejects state-changing requests that a browser sent from
// another site: Sec-Fetch-Site "cross-site" or an Origin header that does
// not name this instance. It complements the CSRF token (which login and
// setup cannot have) and protects those endpoints against login CSRF.
// Requests without these headers (non-browser clients) pass; they still
// need the CSRF token when they carry a session.
func (s *Server) checkOrigin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !auth.IsSafeMethod(r.Method) {
			origin := r.Header.Get("Origin")
			if r.Header.Get("Sec-Fetch-Site") == "cross-site" || (origin != "" && !s.allowedOrigin(r, origin)) {
				writeErr(w, http.StatusForbidden, "csrf", "Die Anfrage kommt von einer fremden Website und wurde abgelehnt.", nil)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// uploadMultipartOverhead allows for multipart boundaries and form headers
// around a file upload of MaxUploadBytes.
const uploadMultipartOverhead = 64 << 10

func isUploadPath(method, path string) bool {
	if method != http.MethodPost {
		return false
	}
	rest, ok := strings.CutPrefix(path, "/api/llm/adapters/")
	if !ok {
		return false
	}
	id, ok := strings.CutSuffix(rest, "/credentials")
	return ok && id != "" && !strings.Contains(id, "/")
}

// limitBody caps every request body at the upload limit (plus multipart
// overhead for the credential archive upload route). Handlers apply their
// own, smaller limits on top (JSON bodies).
func (s *Server) limitBody(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		limit := s.opts.MaxUploadBytes
		if isUploadPath(r.Method, r.URL.Path) {
			limit += uploadMultipartOverhead
		}
		if r.ContentLength > limit {
			writeErr(w, http.StatusRequestEntityTooLarge, "too_large", "Die Anfrage ist zu groß.", nil)
			return
		}
		if r.Body != nil && r.Body != http.NoBody {
			r.Body = http.MaxBytesReader(w, r.Body, limit)
		}
		next.ServeHTTP(w, r)
	})
}
