package web

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/audit"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/auth"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/crypto"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/jobs/jobstest"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish/publishtest"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/settings"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store/storetest"
)

// --- unit tests without services ---------------------------------------------

func TestSPAHandler(t *testing.T) {
	fsys := fstest.MapFS{
		"index.html":          {Data: []byte("<html>app</html>")},
		"main-A1B2C3D4.js":    {Data: []byte("console.log(1)")},
		"favicon.ico":         {Data: []byte("ico")},
		"media/font-1234.ttf": {Data: []byte("font")},
	}
	h := spaHandler(fsys)
	get := func(path string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		return rec
	}
	if rec := get("/"); rec.Code != 200 || !strings.Contains(rec.Body.String(), "app") {
		t.Fatalf("/: %d %q", rec.Code, rec.Body)
	}
	if rec := get("/review/123"); rec.Code != 200 || !strings.Contains(rec.Body.String(), "app") {
		t.Fatalf("client route: %d %q", rec.Code, rec.Body)
	}
	rec := get("/main-A1B2C3D4.js")
	if rec.Code != 200 || !strings.Contains(rec.Header().Get("Cache-Control"), "immutable") {
		t.Fatalf("asset: %d %v", rec.Code, rec.Header())
	}
	if rec := get("/favicon.ico"); rec.Code != 200 || rec.Header().Get("Cache-Control") != "no-cache" {
		t.Fatalf("favicon: %d %v", rec.Code, rec.Header())
	}
	if rec := get("/missing.js"); rec.Code != 404 {
		t.Fatalf("missing asset: %d", rec.Code)
	}
	if rec := get("/.gitkeep"); rec.Code != 404 {
		t.Fatalf("dotfile: %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("POST", "/", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST: %d", rec.Code)
	}

	// Without a build: placeholder page.
	empty := spaHandler(fstest.MapFS{".gitkeep": {Data: nil}})
	rec = httptest.NewRecorder()
	empty.ServeHTTP(rec, httptest.NewRequest("GET", "/settings", nil))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "Weboberfläche ist in diesem Build nicht enthalten") {
		t.Fatalf("placeholder: %d %q", rec.Code, rec.Body)
	}
}

func TestIsHashedAsset(t *testing.T) {
	for name, want := range map[string]bool{
		"main-V625FUXU.js": true, "chunk-B0ot1NIG.js": true, "styles-3472Z35P.css": true,
		"app-a1b2c3d4.js": true, "app-deadbeef.js": false, "app-components.js": false,
		"app-component1.js": false, "app-SETTINGSS.js": false,
		"favicon.ico": false, "index.html": false, "app-1.js": false, "3rdpartylicenses.txt": false,
	} {
		if got := isHashedAsset(name); got != want {
			t.Errorf("isHashedAsset(%q) = %v, want %v", name, got, want)
		}
	}
}

func TestSPAHiddenSegments(t *testing.T) {
	h := spaHandler(fstest.MapFS{
		"index.html":          {Data: []byte("<html>ok</html>")},
		".hidden/secret.txt":  {Data: []byte("nope")},
		"assets/.env":         {Data: []byte("nope")},
		".well-known/acme":    {Data: []byte("nope")},
		"assets/public-1.css": {Data: []byte("body{}")},
	})
	for _, p := range []string{"/.hidden/secret.txt", "/assets/.env", "/.well-known/acme", "/.hidden/index.html"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, p, nil))
		if rec.Code != http.StatusNotFound {
			t.Errorf("GET %s = %d, want 404", p, rec.Code)
		}
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/assets/public-1.css", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /assets/public-1.css = %d, want 200", rec.Code)
	}
}

func TestTokenEnv(t *testing.T) {
	if TokenEnv("claude") != "CLAUDE_CODE_OAUTH_TOKEN" || TokenEnv("other") != DefaultTokenEnv {
		t.Fatal("unexpected token env mapping")
	}
}

// --- integration tests ---------------------------------------------------------

// fakeOAuth is an OAuth connector for the callback flow.
type fakeOAuth struct{ *publishtest.Fake }

func (f fakeOAuth) BeginOAuth(_ context.Context, settings json.RawMessage, redirectURI, state string) (publish.OAuthBegin, error) {
	return publish.OAuthBegin{
		AuthorizeURL: "https://auth.example.org/authorize?state=" + url.QueryEscape(state) + "&redirect_uri=" + url.QueryEscape(redirectURI),
		Settings:     settings, Pending: json.RawMessage(`{"verifier":"pkce-secret"}`),
	}, nil
}

func (f fakeOAuth) CompleteOAuth(_ context.Context, settings, pending json.RawMessage, redirectURI, code string) (publish.OAuthResult, error) {
	if code != "good-code" {
		return publish.OAuthResult{}, publish.Permanent(publish.CodeAuth, "Code ungültig", nil)
	}
	if !bytes.Contains(pending, []byte("pkce-secret")) {
		return publish.OAuthResult{}, publish.Permanent(publish.CodeAuth, "pending lost", nil)
	}
	return publish.OAuthResult{Credentials: json.RawMessage(`{"accessToken":"tok-123"}`), Settings: settings, DisplayName: "@me@example.org"}, nil
}

type testEnv struct {
	t      *testing.T
	st     *store.Store
	srv    *Server
	ts     *httptest.Server
	auth   *auth.Service
	vault  *Vault
	cookie string
	csrf   string
}

func newEnv(t *testing.T) *testEnv {
	t.Helper()
	st := storetest.New(t)
	rdb, prefix := jobstest.Redis(t)
	ctx := context.Background()
	al := audit.New(st, nil)
	cfg, err := settings.New(settings.Options{Store: st, Redis: rdb, RedisPrefix: prefix, Audit: al, RefreshInterval: -1})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cfg.Seed(ctx); err != nil {
		t.Fatal(err)
	}
	if err := cfg.Load(ctx); err != nil {
		t.Fatal(err)
	}
	as, err := auth.New(auth.Options{Store: st, Audit: al, SetupKey: "setup-key-for-tests"})
	if err != nil {
		t.Fatal(err)
	}
	key, _ := crypto.RandomBytes(32)
	kr, err := crypto.NewKeyring(key, nil)
	if err != nil {
		t.Fatal(err)
	}
	oauth := fakeOAuth{publishtest.New("fakeoauth")}
	oauth.Caps = publish.Capabilities{DisplayName: "Fake OAuth", OAuth: true, Auth: publish.AuthOAuth}
	hook := publishtest.New("hook")
	hook.Caps = publish.Capabilities{DisplayName: "Hook", Auth: publish.AuthWebhook}
	e := &testEnv{t: t, st: st, auth: as}
	ts := httptest.NewUnstartedServer(nil)
	ts.Start()
	t.Cleanup(ts.Close)
	srv, err := New(Options{Store: st, Redis: rdb, Prefix: prefix, Auth: as, Settings: cfg, Keyring: kr, Audit: al,
		Registry: publish.NewRegistry(oauth, hook), PublicURL: ts.URL})
	if err != nil {
		t.Fatal(err)
	}
	ts.Config.Handler = srv.Handler()
	t.Cleanup(srv.Close)
	e.srv, e.ts, e.vault = srv, ts, srv.vault

	_, ns, err := as.CompleteSetup(ctx, auth.SetupInput{SetupKey: "setup-key-for-tests", Username: "admin",
		DisplayName: "Admin", Password: "admin-passwort-123"}, auth.ClientInfo{IP: "127.0.0.1"})
	if err != nil {
		t.Fatal(err)
	}
	e.cookie, e.csrf = ns.Token, ns.CSRFToken
	return e
}

// req sends a request as the admin (with CSRF unless csrf is false).
func (e *testEnv) req(method, path string, body any, csrf bool) (int, []byte, http.Header) {
	e.t.Helper()
	return e.reqAs(e.cookie, e.csrf, method, path, body, csrf)
}

func (e *testEnv) reqAs(cookie, csrfToken, method, path string, body any, csrf bool) (int, []byte, http.Header) {
	e.t.Helper()
	var rd io.Reader
	if body != nil {
		if s, ok := body.(string); ok {
			rd = strings.NewReader(s)
		} else {
			b, _ := json.Marshal(body)
			rd = bytes.NewReader(b)
		}
	}
	req, _ := http.NewRequest(method, e.ts.URL+path, rd)
	if cookie != "" {
		req.AddCookie(&http.Cookie{Name: "zc_session", Value: cookie})
	}
	if csrf && csrfToken != "" {
		req.Header.Set(auth.CSRFHeader, csrfToken)
	}
	c := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := c.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, out, resp.Header
}

func code(t *testing.T, raw []byte) (string, []Detail) {
	t.Helper()
	var b ErrorBody
	if err := json.Unmarshal(raw, &b); err != nil {
		t.Fatalf("no error body: %s", raw)
	}
	return b.Error.Code, b.Error.Details
}

func TestAPIErrorsAndRoles(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()

	if c, raw, _ := e.reqAs("", "", "GET", "/api/drafts", nil, false); c != 401 {
		t.Fatalf("anonymous: %d %s", c, raw)
	}
	if c, raw, _ := e.req("GET", "/api/nope", nil, true); c != 404 {
		t.Fatalf("unknown api: %d %s", c, raw)
	} else if cd, _ := code(t, raw); cd != "not_found" {
		t.Fatalf("unknown api code %q", cd)
	}
	if c, raw, _ := e.req("POST", "/api/campaigns", "{not json", true); c != 400 {
		t.Fatalf("bad json: %d %s", c, raw)
	}
	if c, raw, _ := e.req("POST", "/api/campaigns", map[string]any{"slug": "x", "name": "X", "bogus": 1}, true); c != 400 {
		t.Fatalf("unknown field: %d %s", c, raw)
	}
	big := `{"slug":"` + strings.Repeat("a", 2<<20) + `"}`
	if c, raw, _ := e.req("POST", "/api/campaigns", big, true); c != http.StatusRequestEntityTooLarge {
		t.Fatalf("big body: %d %s", c, raw)
	}

	// Configuration: 422 with details, 409 on stale version.
	c, raw, _ := e.req("PUT", "/api/config/general", map[string]any{"data": map[string]any{"timezone": "Mars/Base"}, "version": 1}, true)
	if c != 422 {
		t.Fatalf("invalid config: %d %s", c, raw)
	}
	if cd, details := code(t, raw); cd != "invalid" || len(details) == 0 {
		t.Fatalf("invalid config body: %s", raw)
	}
	doc, _ := e.srv.opts.Settings.Get(ctx, "general")
	c, raw, _ = e.req("PUT", "/api/config/general", map[string]any{"data": doc.Data, "version": doc.Version + 5}, true)
	if c != 409 {
		t.Fatalf("stale config: %d %s", c, raw)
	}
	if c, raw, _ := e.req("GET", "/api/config/unknown", nil, true); c != 404 {
		t.Fatalf("unknown key: %d %s", c, raw)
	}
	// Import reports only the documents that got a new version.
	c, raw, _ = e.req("POST", "/api/config/import", map[string]any{"documents": map[string]any{"general": doc.Data}}, true)
	if c != 200 || strings.TrimSpace(string(raw)) != `{"changed":[]}` {
		t.Fatalf("unchanged import: %d %s", c, raw)
	}

	// Editors cannot manage users or configuration, but may create campaigns.
	if _, err := e.auth.CreateUser(ctx, "admin", auth.UserInput{Username: "eddi", DisplayName: "Eddi", Password: "eddi-passwort-123", Role: domain.RoleEditor}); err != nil {
		t.Fatal(err)
	}
	_, ns, err := e.auth.Login(ctx, "eddi", "eddi-passwort-123", auth.ClientInfo{IP: "127.0.0.2"})
	if err != nil {
		t.Fatal(err)
	}
	if c, _, _ := e.reqAs(ns.Token, ns.CSRFToken, "GET", "/api/users", nil, true); c != 403 {
		t.Fatalf("editor users: %d", c)
	}
	if c, _, _ := e.reqAs(ns.Token, ns.CSRFToken, "POST", "/api/drafts/"+"00000000-0000-0000-0000-000000000000"+"/approve", map[string]string{}, true); c != 403 {
		t.Fatalf("editor approve: %d", c)
	}
	if c, raw, _ := e.reqAs(ns.Token, ns.CSRFToken, "POST", "/api/campaigns", map[string]any{"slug": "fruehling-26", "name": "Frühling"}, true); c != 201 {
		t.Fatalf("editor campaign: %d %s", c, raw)
	}
	if c, raw, _ := e.reqAs(ns.Token, ns.CSRFToken, "POST", "/api/campaigns", map[string]any{"slug": "fruehling-26", "name": "Doppelt"}, true); c != 409 {
		t.Fatalf("duplicate campaign: %d %s", c, raw)
	}
	if c, raw, _ := e.reqAs(ns.Token, "", "POST", "/api/campaigns", map[string]any{"slug": "ohne-csrf", "name": "x"}, false); c != 403 {
		t.Fatalf("missing csrf: %d %s", c, raw)
	}

	// Health endpoints and metrics.
	if c, _, _ := e.reqAs("", "", "GET", "/healthz", nil, false); c != 200 {
		t.Fatalf("healthz %d", c)
	}
	if c, raw, _ := e.reqAs("", "", "GET", "/readyz", nil, false); c != 200 {
		t.Fatalf("readyz %d %s", c, raw)
	}
	if c, raw, _ := e.reqAs("", "", "GET", "/api/health/llm", nil, false); c != 200 || !bytes.Contains(raw, []byte(`"adapters"`)) {
		t.Fatalf("health/llm %d %s", c, raw)
	}
	if c, raw, _ := e.reqAs("", "", "GET", "/metrics", nil, false); c != 200 || !bytes.Contains(raw, []byte(`zenitcast_http_requests_total{code="201",method="POST",route="POST /api/campaigns"}`)) {
		t.Fatalf("metrics %d %s", c, raw)
	}
}

func TestAccountsAndOAuth(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()

	// Webhook-style account: credentials are stored encrypted and never returned.
	var acc domain.PlatformAccount
	c, raw, _ := e.req("POST", "/api/accounts", map[string]any{"platform": "hook", "displayName": "Hook",
		"credentials": map[string]string{"webhookUrl": "https://hooks.example.org/very-secret"}}, true)
	if c != 201 {
		t.Fatalf("create account: %d %s", c, raw)
	}
	_ = json.Unmarshal(raw, &acc)
	stored, err := e.st.GetPlatformAccount(ctx, acc.ID)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(stored.CredentialsEnc, []byte("very-secret")) {
		t.Fatal("credentials stored in plaintext")
	}
	_, raw, _ = e.req("GET", "/api/accounts", nil, true)
	if bytes.Contains(raw, []byte("very-secret")) || bytes.Contains(raw, []byte("credentials")) {
		t.Fatalf("account list leaks credentials: %s", raw)
	}
	pa, err := e.vault.ResolveAccount(ctx, "hook", nil)
	if err != nil || !bytes.Contains(pa.Credentials, []byte("very-secret")) {
		t.Fatalf("resolve: %v %s", err, pa.Credentials)
	}
	if _, err := e.vault.ResolveAccount(ctx, "fakeoauth", nil); publish.ErrorCode(err) != publish.CodeInvalidAccount {
		t.Fatalf("resolve without account: %v", err)
	}

	// OAuth: start, callback with the state, single use.
	var start struct {
		AuthorizeURL string `json:"authorizeUrl"`
	}
	c, raw, _ = e.req("POST", "/api/accounts/oauth/fakeoauth/start", map[string]any{"displayName": "", "settings": map[string]string{"instanceUrl": "https://example.org"}}, true)
	if c != 200 {
		t.Fatalf("oauth start: %d %s", c, raw)
	}
	_ = json.Unmarshal(raw, &start)
	u, _ := url.Parse(start.AuthorizeURL)
	state := u.Query().Get("state")
	if state == "" || u.Query().Get("redirect_uri") != e.ts.URL+"/api/oauth/fakeoauth/callback" {
		t.Fatalf("authorize url %s", start.AuthorizeURL)
	}
	c, _, hdr := e.reqAs(e.cookie, "", "GET", "/api/oauth/fakeoauth/callback?state="+url.QueryEscape(state)+"&code=good-code", nil, false)
	if c != http.StatusSeeOther || !strings.HasSuffix(hdr.Get("Location"), "/accounts?connected=fakeoauth") {
		t.Fatalf("callback: %d %s", c, hdr.Get("Location"))
	}
	c, _, hdr = e.reqAs(e.cookie, "", "GET", "/api/oauth/fakeoauth/callback?state="+url.QueryEscape(state)+"&code=good-code", nil, false)
	if c != http.StatusSeeOther || !strings.Contains(hdr.Get("Location"), "error=") {
		t.Fatalf("replayed callback: %d %s", c, hdr.Get("Location"))
	}
	list, _ := e.st.ListPlatformAccounts(ctx, "fakeoauth")
	if len(list) != 1 || list[0].DisplayName != "@me@example.org" {
		t.Fatalf("oauth accounts: %+v", list)
	}
	pa, err = e.vault.ResolveAccount(ctx, "fakeoauth", &list[0].ID)
	if err != nil || string(pa.Credentials) != `{"accessToken":"tok-123"}` {
		t.Fatalf("oauth credentials: %v %s", err, pa.Credentials)
	}
	if _, err := e.vault.ResolveAccount(ctx, "hook", &list[0].ID); publish.ErrorCode(err) != publish.CodeInvalidAccount {
		t.Fatalf("platform mismatch: %v", err)
	}

	// Wrong code: error redirect, no account.
	_, raw, _ = e.req("POST", "/api/accounts/oauth/fakeoauth/start", map[string]any{"displayName": "X"}, true)
	_ = json.Unmarshal(raw, &start)
	u, _ = url.Parse(start.AuthorizeURL)
	_, _, hdr = e.reqAs(e.cookie, "", "GET", "/api/oauth/fakeoauth/callback?state="+url.QueryEscape(u.Query().Get("state"))+"&code=bad", nil, false)
	if !strings.Contains(hdr.Get("Location"), "error=") {
		t.Fatalf("bad code redirect %s", hdr.Get("Location"))
	}

	// OAuth client configuration: secret is write-only.
	c, raw, _ = e.req("PUT", "/api/platforms/fakeoauth/oauth-client", map[string]string{"clientId": "cid", "clientSecret": "csecret"}, true)
	if c != 200 || bytes.Contains(raw, []byte("csecret")) {
		t.Fatalf("oauth client: %d %s", c, raw)
	}
	oc, err := e.vault.OAuthClient(ctx, "fakeoauth")
	if err != nil || oc.ClientSecret != "csecret" {
		t.Fatalf("oauth client stored: %v %+v", err, oc)
	}

	// Delete.
	if c, raw, _ := e.req("DELETE", "/api/accounts/"+acc.ID.String(), nil, true); c != 204 {
		t.Fatalf("delete: %d %s", c, raw)
	}
}

func TestAdapterToken(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	if c, raw, _ := e.req("PUT", "/api/llm/adapters/claude/token", map[string]string{"token": "sk-test-123"}, true); c != 204 {
		t.Fatalf("put token: %d %s", c, raw)
	}
	if c, _, _ := e.req("PUT", "/api/llm/adapters/nope/token", map[string]string{"token": "x"}, true); c != 404 {
		t.Fatalf("unknown adapter: %d", c)
	}
	sec, err := e.st.GetSecret(ctx, ScopeLLMToken, "claude")
	if err != nil || bytes.Contains(sec.ValueEnc, []byte("sk-test-123")) {
		t.Fatalf("token storage: %v", err)
	}
	envs, err := e.vault.AdapterEnv(e.srv.opts.Settings.LLM)(ctx, "claude")
	if err != nil || envs["CLAUDE_CODE_OAUTH_TOKEN"] != "sk-test-123" {
		t.Fatalf("adapter env: %v %v", err, envs)
	}
	c, raw, _ := e.req("GET", "/api/llm/adapters", nil, true)
	if c != 200 || bytes.Contains(raw, []byte("sk-test-123")) || !bytes.Contains(raw, []byte(`"hasToken":true`)) {
		t.Fatalf("adapters: %d %s", c, raw)
	}
	// Without a worker, sessions are unavailable.
	if c, _, _ := e.req("POST", "/api/llm/adapters/claude/login", nil, true); c != 503 {
		t.Fatalf("login without hub: %d", c)
	}
}
