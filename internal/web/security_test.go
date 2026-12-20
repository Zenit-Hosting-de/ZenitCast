package web

import (
	"crypto/sha256"
	"encoding/base64"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/auth"
)

func TestSPACSP(t *testing.T) {
	inline := `(function(){document.documentElement.setAttribute('data-theme','dark')})()`
	index := []byte(`<!doctype html><html><head><script>` + inline + `</script>
<script src="main-ABCDEFGH.js" type="module"></script></head><body></body></html>`)
	sum := sha256.Sum256([]byte(inline))
	hash := "'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'"

	csp := spaCSP(index, "https://zc.example.org")
	for _, want := range []string{
		"default-src 'self'", "script-src 'self' " + hash + ";", "object-src 'none'", "base-uri 'self'",
		"frame-ancestors 'none'", "form-action 'self'", "connect-src 'self' wss://zc.example.org",
	} {
		if !strings.Contains(csp, want) {
			t.Errorf("CSP lacks %q: %s", want, csp)
		}
	}
	if strings.Count(csp, "'sha256-") != 1 {
		t.Errorf("external scripts must not be hashed: %s", csp)
	}
	scriptSrc := strings.Split(strings.SplitN(csp, "script-src ", 2)[1], ";")[0]
	if strings.Contains(scriptSrc, "unsafe") {
		t.Errorf("script-src must not allow unsafe sources: %s", scriptSrc)
	}
	if got := spaCSP(nil, "http://localhost:8080"); !strings.Contains(got, "connect-src 'self' ws://localhost:8080;") ||
		!strings.Contains(got, "script-src 'self';") {
		t.Errorf("http/no build: %s", got)
	}
	if got := spaCSP(nil, ""); !strings.Contains(got, "connect-src 'self';") {
		t.Errorf("no public URL: %s", got)
	}
}

func TestSecurityHeadersUnit(t *testing.T) {
	ok := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {})
	get := func(s *Server, path string) http.Header {
		rec := httptest.NewRecorder()
		s.securityHeaders(ok).ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		return rec.Header()
	}
	https := &Server{origin: publicOrigin("https://zc.example.org/"), spaCSP: "spa-policy"}
	https.hsts = strings.HasPrefix(https.origin, "https://")
	h := get(https, "/review/1")
	if h.Get("Strict-Transport-Security") == "" || h.Get("Content-Security-Policy") != "spa-policy" ||
		h.Get("Cache-Control") != "" || h.Get("X-Content-Type-Options") != "nosniff" ||
		h.Get("Permissions-Policy") == "" || h.Get("X-Frame-Options") != "DENY" ||
		h.Get("Cross-Origin-Opener-Policy") != "same-origin" ||
		h.Get("Cross-Origin-Resource-Policy") != "same-origin" {
		t.Fatalf("https frontend headers: %v", h)
	}
	for _, p := range []string{"/api", "/api/drafts", "/healthz", "/readyz", "/metrics"} {
		h := get(https, p)
		if h.Get("Cache-Control") != "no-store" || h.Get("Content-Security-Policy") != apiCSP ||
			h.Get("Cross-Origin-Opener-Policy") != "same-origin" ||
			h.Get("Cross-Origin-Resource-Policy") != "same-origin" {
			t.Fatalf("%s: %v", p, h)
		}
	}
	plain := &Server{origin: publicOrigin("http://localhost:8080"), spaCSP: "spa-policy"}
	if h := get(plain, "/"); h.Get("Strict-Transport-Security") != "" {
		t.Fatalf("HSTS over http: %v", h)
	}
}

func TestAllowedOrigin(t *testing.T) {
	s := &Server{origin: publicOrigin("https://zc.example.org"), originHost: publicOriginHost("https://zc.example.org")}
	r := httptest.NewRequest("POST", "http://internal:8080/api/auth/login", nil)
	for origin, want := range map[string]bool{
		"https://zc.example.org":        true,
		"HTTPS://ZC.example.org":        true,
		"http://zc.example.org":         false, // scheme differs
		"https://zc.example.org:8443":   false,
		"https://evil.example":          false,
		"https://zc.example.org.evil.x": false,
		"http://internal:8080":          true, // same host as the request
		"null":                          false,
		"file://":                       false,
		"%%":                            false,
	} {
		if got := s.allowedOrigin(r, origin); got != want {
			t.Errorf("allowedOrigin(%q) = %v, want %v", origin, got, want)
		}
	}

	// Scheme downgrade must be rejected even if the reverse proxy forwards r.Host == originHost.
	rSameHost := httptest.NewRequest("POST", "http://zc.example.org/api/auth/login", nil)
	if s.allowedOrigin(rSameHost, "http://zc.example.org") {
		t.Error("expected http downgrade to originHost to be rejected")
	}
	if !s.allowedOrigin(rSameHost, "https://zc.example.org") {
		t.Error("expected exact https origin to be allowed")
	}

	// When HSTS is enabled (https public URL), all non-https origins are rejected.
	sHSTS := &Server{origin: publicOrigin("https://zc.example.org"), originHost: publicOriginHost("https://zc.example.org"), hsts: true}
	if sHSTS.allowedOrigin(r, "http://internal:8080") {
		t.Error("expected http origin to be rejected when hsts is enabled")
	}
	if !sHSTS.allowedOrigin(r, "https://zc.example.org") {
		t.Error("expected https origin to be allowed when hsts is enabled")
	}
}

func TestLimitBody(t *testing.T) {
	s := &Server{opts: Options{MaxUploadBytes: 16}}
	h := s.limitBody(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, err := io.ReadAll(r.Body); err != nil {
			w.WriteHeader(http.StatusRequestEntityTooLarge)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	do := func(body string, chunked bool) int {
		req := httptest.NewRequest("POST", "/api/x", strings.NewReader(body))
		if chunked {
			req.ContentLength = -1
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Code
	}
	if c := do("small", false); c != http.StatusNoContent {
		t.Fatalf("small: %d", c)
	}
	if c := do(strings.Repeat("x", 17), false); c != http.StatusRequestEntityTooLarge {
		t.Fatalf("declared too large: %d", c)
	}
	if c := do(strings.Repeat("x", 17), true); c != http.StatusRequestEntityTooLarge {
		t.Fatalf("chunked too large: %d", c)
	}

	// Credential archive upload route allows multipart overhead above MaxUploadBytes.
	doPath := func(method, path string, size int) int {
		req := httptest.NewRequest(method, path, strings.NewReader(strings.Repeat("x", size)))
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Code
	}
	const uploadPath = "/api/llm/adapters/claude/credentials"
	if c := doPath("POST", uploadPath, 16+256); c != http.StatusNoContent {
		t.Fatalf("upload with multipart overhead rejected: %d", c)
	}
	if c := doPath("POST", uploadPath, 16+uploadMultipartOverhead+1); c != http.StatusRequestEntityTooLarge {
		t.Fatalf("upload above overhead allowed: %d", c)
	}
	if c := doPath("PUT", uploadPath, 17); c != http.StatusRequestEntityTooLarge {
		t.Fatalf("non-POST upload path got overhead: %d", c)
	}
}

func TestLimitBodyWithMedia(t *testing.T) {
	s := &Server{opts: Options{MaxUploadBytes: 16, MaxMediaUploadBytes: 128}}
	h := s.limitBodyWithMedia(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, err := io.ReadAll(r.Body); err != nil {
			w.WriteHeader(http.StatusRequestEntityTooLarge)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	do := func(method, path string, size int, chunked bool) int {
		req := httptest.NewRequest(method, path, strings.NewReader(strings.Repeat("x", size)))
		if chunked {
			req.ContentLength = -1
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Code
	}
	const mediaPath = "/api/drafts/00000000-0000-0000-0000-000000000001/media/upload"
	if c := do(http.MethodPost, mediaPath, 128+1024, false); c != http.StatusNoContent {
		t.Fatalf("media upload within limit+overhead rejected: %d", c)
	}
	if c := do(http.MethodPost, mediaPath, 128+uploadMultipartOverhead+1, false); c != http.StatusRequestEntityTooLarge {
		t.Fatalf("media upload exceeding declared limit allowed: %d", c)
	}
	if c := do(http.MethodPost, mediaPath, 128+uploadMultipartOverhead+1, true); c != http.StatusRequestEntityTooLarge {
		t.Fatalf("chunked media upload exceeding limit allowed: %d", c)
	}
	// Non-media routes remain capped at MaxUploadBytes.
	if c := do(http.MethodPost, "/api/campaigns", 17, false); c != http.StatusRequestEntityTooLarge {
		t.Fatalf("non-media route allowed >MaxUploadBytes: %d", c)
	}
	if c := do(http.MethodPut, mediaPath, 17, false); c != http.StatusRequestEntityTooLarge {
		t.Fatalf("non-POST media upload route got media limit: %d", c)
	}
}

func TestHTTPServerTimeouts(t *testing.T) {
	srv := newHTTPServer(":0", http.NotFoundHandler(), slog.Default())
	if srv.ReadHeaderTimeout <= 0 || srv.ReadTimeout <= 0 || srv.IdleTimeout <= 0 || srv.MaxHeaderBytes <= 0 {
		t.Fatalf("missing limits: %+v", srv)
	}
}

// rawReq sends a request with extra headers (optionally as the admin).
func (e *testEnv) rawReq(method, path, body string, asAdmin bool, hdr map[string]string) (int, string, http.Header) {
	e.t.Helper()
	req, _ := http.NewRequest(method, e.ts.URL+path, strings.NewReader(body))
	if asAdmin {
		req.AddCookie(&http.Cookie{Name: e.auth.CookieName(), Value: e.cookie})
		req.Header.Set(auth.CSRFHeader, e.csrf)
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(out), resp.Header
}

func TestSecurityHeadersAndOriginChecks(t *testing.T) {
	e := newEnv(t)
	login := `{"username":"admin","password":"falsches-passwort"}`

	// Headers on API and frontend answers; no HSTS for an http public URL.
	_, _, h := e.rawReq("GET", "/api/auth/me", "", true, nil)
	if h.Get("Content-Security-Policy") != apiCSP || h.Get("Cache-Control") != "no-store" ||
		h.Get("X-Content-Type-Options") != "nosniff" || h.Get("Strict-Transport-Security") != "" {
		t.Fatalf("api headers: %v", h)
	}
	_, _, h = e.rawReq("GET", "/", "", false, nil)
	if csp := h.Get("Content-Security-Policy"); !strings.Contains(csp, "script-src 'self'") || !strings.Contains(csp, "frame-ancestors 'none'") {
		t.Fatalf("frontend CSP: %q", csp)
	}

	// Login CSRF: cross-site logins are rejected before the credentials are
	// checked; same-origin and header-less clients reach the handler.
	for name, hdr := range map[string]map[string]string{
		"foreign origin":   {"Origin": "https://evil.example"},
		"null origin":      {"Origin": "null"},
		"cross-site fetch": {"Sec-Fetch-Site": "cross-site"},
		"foreign on setup": {"Origin": "https://evil.example", "X-Path": "/api/setup"},
	} {
		path := "/api/auth/login"
		if p := hdr["X-Path"]; p != "" {
			path = p
		}
		c, body, _ := e.rawReq("POST", path, login, false, hdr)
		if c != http.StatusForbidden || !strings.Contains(body, `"code":"csrf"`) {
			t.Fatalf("%s: %d %s", name, c, body)
		}
	}
	if c, body, _ := e.rawReq("POST", "/api/auth/login", login, false, map[string]string{"Origin": e.ts.URL, "Sec-Fetch-Site": "same-origin"}); c != http.StatusUnauthorized {
		t.Fatalf("same origin login: %d %s", c, body)
	}
	if c, body, _ := e.rawReq("POST", "/api/auth/login", login, false, nil); c != http.StatusUnauthorized {
		t.Fatalf("header-less login: %d %s", c, body)
	}
	// Authenticated writes from a foreign origin fail even with the token.
	if c, body, _ := e.rawReq("POST", "/api/campaigns", `{"slug":"x-1","name":"X"}`, true, map[string]string{"Origin": "https://evil.example"}); c != http.StatusForbidden {
		t.Fatalf("foreign write: %d %s", c, body)
	}
	// GET stays unaffected by the origin check.
	if c, body, _ := e.rawReq("GET", "/api/auth/me", "", true, map[string]string{"Sec-Fetch-Site": "cross-site"}); c != http.StatusOK {
		t.Fatalf("cross-site GET: %d %s", c, body)
	}

	// WebSocket: foreign origins are rejected before anything else (no
	// session hub configured here: same origin gets 503).
	ws := map[string]string{"Connection": "Upgrade", "Upgrade": "websocket", "Sec-WebSocket-Version": "13", "Sec-WebSocket-Key": "dGhlIHNhbXBsZSBub25jZQ=="}
	ws["Origin"] = "https://evil.example"
	if c, body, _ := e.rawReq("GET", "/api/ws/sessions/abc", "", true, ws); c != http.StatusForbidden {
		t.Fatalf("foreign websocket: %d %s", c, body)
	}
	ws["Origin"] = e.ts.URL
	if c, body, _ := e.rawReq("GET", "/api/ws/sessions/abc", "", true, ws); c != http.StatusServiceUnavailable {
		t.Fatalf("same-origin websocket: %d %s", c, body)
	}
}

func TestCSRFExemptStrictness(t *testing.T) {
	checked := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	})
	plain := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	h := csrfExempt(checked, plain)
	cases := []struct {
		method string
		path   string
		exempt bool
	}{
		{http.MethodPost, "/api/auth/login", true},
		{http.MethodPost, "/api/setup", true},
		{http.MethodPost, "/api/discord/interactions", true},
		{http.MethodGet, "/api/auth/login", false},
		{http.MethodPut, "/api/auth/login", false},
		{http.MethodPost, "/api/auth/login/", false},
		{http.MethodPost, "/api/setup/", false},
		{http.MethodGet, "/api/discord/interactions", false},
		{http.MethodPost, "/api/discord/interactions/", false},
		{http.MethodPost, "/api/auth/logout", false},
		{http.MethodPost, "/api/auth/password", false},
		{http.MethodPut, "/api/discord/bot/config", false},
		{http.MethodPost, "/api/discord/bot/test", false},
	}
	for _, tc := range cases {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(tc.method, tc.path, nil))
		want := http.StatusForbidden
		if tc.exempt {
			want = http.StatusOK
		}
		if rec.Code != want {
			t.Errorf("%s %s: got %d, want %d (exempt=%v)", tc.method, tc.path, rec.Code, want, tc.exempt)
		}
	}
}

func TestWorkerHandlerSecurityHeaders(t *testing.T) {
	h := WorkerHandler(nil, nil)
	for _, path := range []string{"/healthz", "/unknown"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		hdr := rec.Header()
		if hdr.Get("X-Content-Type-Options") != "nosniff" ||
			hdr.Get("X-Frame-Options") != "DENY" ||
			hdr.Get("Referrer-Policy") != "same-origin" ||
			hdr.Get("Permissions-Policy") != permissionsPolicy ||
			hdr.Get("Content-Security-Policy") != apiCSP ||
			hdr.Get("Cache-Control") != "no-store" {
			t.Fatalf("%s missing security headers: %v", path, hdr)
		}
	}
}
