package web

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"hash/crc32"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/audit"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/auth"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/crypto"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/jobs/jobstest"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish/meta"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish/publishtest"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/settings"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store/storetest"
)

type fakeMetaDiscoverOAuth struct {
	*publishtest.Fake
	pages       []meta.Page
	discoverErr error
	lastRereq   bool
	lastCode    string
	completeRes publish.OAuthResult
}

func (f *fakeMetaDiscoverOAuth) AuthorizeURLWithOptions(clientID, redirectURI, state string, rerequest bool) string {
	f.lastRereq = rerequest
	q := url.Values{
		"client_id":    {clientID},
		"redirect_uri": {redirectURI},
		"state":        {state},
	}
	if rerequest {
		q.Set("auth_type", "rerequest")
	}
	return "https://www.facebook.com/v24.0/dialog/oauth?" + q.Encode()
}

func (f *fakeMetaDiscoverOAuth) DiscoverPages(_ context.Context, _, code string) ([]meta.Page, error) {
	f.lastCode = code
	if f.discoverErr != nil {
		return nil, f.discoverErr
	}
	return f.pages, nil
}

func (f *fakeMetaDiscoverOAuth) BeginOAuth(_ context.Context, st json.RawMessage, redirectURI, state string) (publish.OAuthBegin, error) {
	return publish.OAuthBegin{
		AuthorizeURL: f.AuthorizeURLWithOptions("app-id", redirectURI, state, false),
		Settings:     st,
	}, nil
}

func (f *fakeMetaDiscoverOAuth) CompleteOAuth(_ context.Context, st, _ json.RawMessage, _, _ string) (publish.OAuthResult, error) {
	if len(f.completeRes.Credentials) > 0 {
		return f.completeRes, nil
	}
	return publish.OAuthResult{
		Credentials: json.RawMessage(`{"pageAccessToken":"legacy-page-tok"}`),
		Settings:    st,
		DisplayName: "Legacy Meta Page",
	}, nil
}

type igTestEnv struct {
	*testEnv
	metaConn *fakeMetaDiscoverOAuth
	mediaSvc *fakeMediaService
	now      time.Time
}

func newIGTestEnv(t *testing.T, publicURL string) *igTestEnv {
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
	mc := &fakeMetaDiscoverOAuth{Fake: publishtest.New(domain.PlatformMeta)}
	mc.Caps = publish.Capabilities{DisplayName: "Facebook/Instagram", OAuth: true, Auth: publish.AuthOAuth}
	hook := publishtest.New("hook")
	hook.Caps = publish.Capabilities{DisplayName: "Hook", Auth: publish.AuthWebhook}
	mediaSvc := &fakeMediaService{}
	fixedNow := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)

	e := &testEnv{t: t, st: st, auth: as}
	ts := httptest.NewUnstartedServer(nil)
	ts.Start()
	t.Cleanup(ts.Close)
	if publicURL == "" {
		publicURL = ts.URL
	}
	srv, err := New(Options{
		Store:                 st,
		Redis:                 rdb,
		Prefix:                prefix,
		Auth:                  as,
		Settings:              cfg,
		Keyring:               kr,
		Audit:                 al,
		Registry:              publish.NewRegistry(mc, hook),
		Media:                 mediaSvc,
		PublicURL:             publicURL,
		DisableMediaRateLimit: true,
		Now:                   func() time.Time { return fixedNow },
	})
	if err != nil {
		t.Fatal(err)
	}
	ts.Config.Handler = srv.Handler()
	t.Cleanup(srv.Close)
	e.srv, e.ts, e.vault = srv, ts, srv.vault

	_, ns, err := as.CompleteSetup(ctx, auth.SetupInput{
		SetupKey: "setup-key-for-tests", Username: "admin",
		DisplayName: "Admin", Password: "admin-passwort-123",
	}, auth.ClientInfo{IP: "127.0.0.1"})
	if err != nil {
		t.Fatal(err)
	}
	e.cookie, e.csrf = ns.Token, ns.CSRFToken
	return &igTestEnv{testEnv: e, metaConn: mc, mediaSvc: mediaSvc, now: fixedNow}
}

func sampleMetaPages() []meta.Page {
	p1 := meta.Page{
		ID:          "1001",
		Name:        "Zenit Brand Page",
		AccessToken: "secret-page-tok-1",
	}
	p1.InstagramBusinessAccount = &struct {
		ID                string `json:"id"`
		Username          string `json:"username"`
		Name              string `json:"name,omitempty"`
		ProfilePictureURL string `json:"profile_picture_url,omitempty"`
		FollowersCount    int    `json:"followers_count,omitempty"`
		MediaCount        int    `json:"media_count,omitempty"`
	}{
		ID:                "9001",
		Username:          "zenitbrand",
		Name:              "Zenit Brand IG",
		ProfilePictureURL: "https://cdn.example.org/avatar1.jpg",
		FollowersCount:    12500,
		MediaCount:        84,
	}
	p2 := meta.Page{
		ID:          "1002",
		Name:        "Zenit Studio Page",
		AccessToken: "secret-page-tok-2",
	}
	p2.InstagramBusinessAccount = &struct {
		ID                string `json:"id"`
		Username          string `json:"username"`
		Name              string `json:"name,omitempty"`
		ProfilePictureURL string `json:"profile_picture_url,omitempty"`
		FollowersCount    int    `json:"followers_count,omitempty"`
		MediaCount        int    `json:"media_count,omitempty"`
	}{
		ID:                "9002",
		Username:          "zenitstudio",
		Name:              "Zenit Studio IG",
		ProfilePictureURL: "https://cdn.example.org/avatar2.jpg",
		FollowersCount:    420,
		MediaCount:        15,
	}
	p3 := meta.Page{
		ID:          "1003",
		Name:        "FB Only Page",
		AccessToken: "secret-page-tok-3",
	}
	return []meta.Page{p1, p2, p3}
}

func (e *igTestEnv) configureMetaApp() {
	e.t.Helper()
	if err := e.vault.SetOAuthClient(context.Background(), domain.PlatformMeta, OAuthClient{
		ClientID:     "meta-app-123",
		ClientSecret: "meta-secret-xyz",
	}); err != nil {
		e.t.Fatal(err)
	}
}

func TestMetaInstagramStatus(t *testing.T) {
	// Unconfigured + HTTP public URL -> publicMediaReady false.
	e := newIGTestEnv(t, "http://127.0.0.1:8080")
	c, raw, _ := e.req("GET", "/api/meta/instagram/status", nil, false)
	if c != http.StatusOK {
		t.Fatalf("status: %d %s", c, raw)
	}
	var st instagramOneClickStatusDTO
	if err := json.Unmarshal(raw, &st); err != nil {
		t.Fatal(err)
	}
	if st.AppConfigured || st.PublicMediaReady || st.ConnectedInstagramCount != 0 || st.ConnectedFacebookCount != 0 {
		t.Fatalf("unexpected unconfigured status: %+v", st)
	}
	if st.Accounts == nil || len(st.Accounts) != 0 {
		t.Fatalf("expected empty accounts slice, got %#v", st.Accounts)
	}

	// Configured + HTTPS public URL + connected IG & Page accounts.
	e2 := newIGTestEnv(t, "https://cast.example.org")
	e2.configureMetaApp()
	ctx := context.Background()
	igAcc := &domain.PlatformAccount{
		Platform:    domain.PlatformMeta,
		DisplayName: "@zenitbrand",
		Settings:    json.RawMessage(`{"target":"instagram","pageId":"1001","pageName":"Zenit Brand Page","instagramUserId":"9001","instagramUsername":"zenitbrand","imageUrl":"https://cdn.example.org/default.jpg"}`),
	}
	fbAcc := &domain.PlatformAccount{
		Platform:    domain.PlatformMeta,
		DisplayName: "FB Only Page",
		Settings:    json.RawMessage(`{"target":"page","pageId":"1003","pageName":"FB Only Page"}`),
	}
	if err := e2.vault.CreateAccount(ctx, igAcc, json.RawMessage(`{"pageAccessToken":"super-secret-ig-tok"}`)); err != nil {
		t.Fatal(err)
	}
	if err := e2.vault.CreateAccount(ctx, fbAcc, json.RawMessage(`{"pageAccessToken":"super-secret-fb-tok"}`)); err != nil {
		t.Fatal(err)
	}

	// Editor (non-admin) can read status without leaking secrets/tokens.
	edTok, _, _ := e2.loginAs("editor1", domain.RoleEditor)
	c, raw, _ = e2.reqAs(edTok, "", "GET", "/api/meta/instagram/status", nil, false)
	if c != http.StatusOK {
		t.Fatalf("editor status: %d %s", c, raw)
	}
	for _, secret := range []string{"meta-secret-xyz", "super-secret-ig-tok", "super-secret-fb-tok", "pageAccessToken"} {
		if bytes.Contains(raw, []byte(secret)) {
			t.Fatalf("status leaked %q: %s", secret, raw)
		}
	}
	if err := json.Unmarshal(raw, &st); err != nil {
		t.Fatal(err)
	}
	if !st.AppConfigured || st.AppID != "meta-app-123" || !st.PublicMediaReady {
		t.Fatalf("configured status mismatch: %+v", st)
	}
	if st.RedirectURI != "https://cast.example.org/api/oauth/meta/callback" {
		t.Fatalf("redirectUri = %q", st.RedirectURI)
	}
	if st.ConnectedInstagramCount != 1 || st.ConnectedFacebookCount != 1 || len(st.Accounts) != 2 {
		t.Fatalf("counts mismatch: %+v", st)
	}
}

func TestMetaInstagramDiscoverStartAndCallback(t *testing.T) {
	e := newIGTestEnv(t, "https://cast.example.org")
	ctx := context.Background()

	// Unconfigured app returns 422.
	c, raw, _ := e.req("POST", "/api/meta/instagram/discover/start", map[string]any{"autoConnectSingle": true}, true)
	if c != http.StatusUnprocessableEntity {
		t.Fatalf("unconfigured start: %d %s", c, raw)
	}

	e.configureMetaApp()

	// Unknown JSON field rejected.
	c, raw, _ = e.req("POST", "/api/meta/instagram/discover/start", map[string]any{"unknown": true}, true)
	if c != http.StatusBadRequest {
		t.Fatalf("unknown field start: %d %s", c, raw)
	}

	// Empty body allowed.
	c, raw, _ = e.req("POST", "/api/meta/instagram/discover/start", nil, true)
	if c != http.StatusOK {
		t.Fatalf("empty body start: %d %s", c, raw)
	}
	var startResp struct {
		AuthorizeURL string `json:"authorizeUrl"`
	}
	if err := json.Unmarshal(raw, &startResp); err != nil {
		t.Fatal(err)
	}
	if !e.metaConn.lastRereq || !strings.Contains(startResp.AuthorizeURL, "auth_type=rerequest") {
		t.Fatalf("expected rerequest in authorizeUrl: %s", startResp.AuthorizeURL)
	}

	startFlow := func(autoSingle bool) string {
		t.Helper()
		c, raw, _ := e.req("POST", "/api/meta/instagram/discover/start", map[string]any{"autoConnectSingle": autoSingle}, true)
		if c != http.StatusOK {
			t.Fatalf("startFlow: %d %s", c, raw)
		}
		var out struct {
			AuthorizeURL string `json:"authorizeUrl"`
		}
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatal(err)
		}
		u, err := url.Parse(out.AuthorizeURL)
		if err != nil {
			t.Fatal(err)
		}
		return u.Query().Get("state")
	}

	// Single IG page + autoConnectSingle=true -> auto-creates account & redirects to ?connected=instagram&account=...
	allPages := sampleMetaPages()
	e.metaConn.pages = []meta.Page{allPages[0], allPages[2]} // only p1 has IG
	state := startFlow(true)
	c, _, hdr := e.reqAs(e.cookie, "", "GET", "/api/oauth/meta/callback?state="+url.QueryEscape(state)+"&code=cb-code-1", nil, false)
	if c != http.StatusSeeOther {
		t.Fatalf("auto-connect callback: %d %s", c, hdr.Get("Location"))
	}
	loc, _ := url.Parse(hdr.Get("Location"))
	if loc.Query().Get("connected") != "instagram" || loc.Query().Get("account") == "" {
		t.Fatalf("unexpected auto-connect redirect: %s", hdr.Get("Location"))
	}
	accs, err := e.st.ListPlatformAccounts(ctx, domain.PlatformMeta)
	if err != nil || len(accs) != 1 || accs[0].ID.String() != loc.Query().Get("account") {
		t.Fatalf("expected 1 auto-connected account, got %+v err=%v", accs, err)
	}

	// Two IG pages where p1 is ALREADY connected + autoConnectSingle=true -> auto-connects p2 (the single remaining unconnected IG)!
	e.metaConn.pages = allPages
	state = startFlow(true)
	c, _, hdr = e.reqAs(e.cookie, "", "GET", "/api/oauth/meta/callback?state="+url.QueryEscape(state)+"&code=cb-code-2", nil, false)
	if c != http.StatusSeeOther {
		t.Fatalf("remaining single auto-connect callback: %d %s", c, hdr.Get("Location"))
	}
	loc, _ = url.Parse(hdr.Get("Location"))
	if loc.Query().Get("connected") != "instagram" || loc.Query().Get("account") == "" {
		t.Fatalf("expected auto-connect for single remaining IG, got %s", hdr.Get("Location"))
	}

	// Existing non-discover Meta OAuth callback still works 100% unchanged!
	c, raw, _ = e.req("POST", "/api/accounts/oauth/meta/start", map[string]any{"displayName": "Legacy"}, true)
	if c != http.StatusOK {
		t.Fatalf("legacy meta start: %d %s", c, raw)
	}
	var legacyStart struct {
		AuthorizeURL string `json:"authorizeUrl"`
	}
	_ = json.Unmarshal(raw, &legacyStart)
	u, _ := url.Parse(legacyStart.AuthorizeURL)
	c, _, hdr = e.reqAs(e.cookie, "", "GET", "/api/oauth/meta/callback?state="+url.QueryEscape(u.Query().Get("state"))+"&code=legacy-code", nil, false)
	if c != http.StatusSeeOther || !strings.HasSuffix(hdr.Get("Location"), "/accounts?connected=meta") {
		t.Fatalf("legacy meta callback: %d %s", c, hdr.Get("Location"))
	}
}

func TestMetaDiscoveryGetAndConnectAndPatch(t *testing.T) {
	e := newIGTestEnv(t, "https://cast.example.org")
	e.configureMetaApp()
	e.metaConn.pages = sampleMetaPages()
	otherAdmin, _, _ := e.loginAs("admin2", domain.RoleAdmin)

	// Start discover with autoConnectSingle=false -> returns igDiscovery token even with multiple pages.
	c, raw, _ := e.req("POST", "/api/meta/instagram/discover/start", map[string]any{"autoConnectSingle": true}, true)
	if c != http.StatusOK {
		t.Fatalf("discover start: %d %s", c, raw)
	}
	var startResp struct {
		AuthorizeURL string `json:"authorizeUrl"`
	}
	_ = json.Unmarshal(raw, &startResp)
	u, _ := url.Parse(startResp.AuthorizeURL)
	state := u.Query().Get("state")

	c, _, hdr := e.reqAs(e.cookie, "", "GET", "/api/oauth/meta/callback?state="+url.QueryEscape(state)+"&code=multi-code", nil, false)
	if c != http.StatusSeeOther {
		t.Fatalf("multi-page callback: %d %s", c, hdr.Get("Location"))
	}
	loc, _ := url.Parse(hdr.Get("Location"))
	discToken := loc.Query().Get("igDiscovery")
	if discToken == "" {
		t.Fatalf("expected igDiscovery token in redirect: %s", hdr.Get("Location"))
	}

	// Verify Redis payload is encrypted (no plaintext access tokens in Redis).
	redisRaw, err := e.srv.opts.Redis.Get(context.Background(), e.srv.metaDiscoveryKey(discToken)).Bytes()
	if err != nil {
		t.Fatalf("redis discovery entry missing: %v", err)
	}
	for _, secret := range []string{"secret-page-tok-1", "secret-page-tok-2", "secret-page-tok-3"} {
		if bytes.Contains(redisRaw, []byte(secret)) {
			t.Fatalf("redis discovery entry leaked plaintext token %q", secret)
		}
	}

	// Cross-session admin gets 403.
	c, raw, _ = e.reqAs(otherAdmin, "", "GET", "/api/meta/instagram/discover/"+url.PathEscape(discToken), nil, false)
	if c != http.StatusForbidden {
		t.Fatalf("cross-session discover get: %d %s", c, raw)
	}

	// Missing token gets 404.
	c, raw, _ = e.req("GET", "/api/meta/instagram/discover/does-not-exist", nil, false)
	if c != http.StatusNotFound {
		t.Fatalf("missing discover get: %d %s", c, raw)
	}

	// Owner admin gets pages with 0 access tokens leaked.
	c, raw, _ = e.req("GET", "/api/meta/instagram/discover/"+url.PathEscape(discToken), nil, false)
	if c != http.StatusOK {
		t.Fatalf("discover get: %d %s", c, raw)
	}
	for _, secret := range []string{"secret-page-tok-1", "secret-page-tok-2", "secret-page-tok-3", "access_token", "accessToken"} {
		if bytes.Contains(raw, []byte(secret)) {
			t.Fatalf("discover get leaked %q: %s", secret, raw)
		}
	}
	var disc instagramDiscoverySessionDTO
	if err := json.Unmarshal(raw, &disc); err != nil {
		t.Fatal(err)
	}
	if len(disc.Pages) != 3 || !disc.Pages[0].HasInstagram || disc.Pages[0].FollowersCount != 12500 || disc.Pages[2].HasInstagram {
		t.Fatalf("unexpected discovery pages: %+v", disc.Pages)
	}

	// Connect validation errors.
	c, raw, _ = e.req("POST", "/api/meta/instagram/connect", map[string]any{
		"discoveryToken": discToken,
		"items":          []any{},
	}, true)
	if c != http.StatusUnprocessableEntity {
		t.Fatalf("empty items: %d %s", c, raw)
	}
	c, raw, _ = e.req("POST", "/api/meta/instagram/connect", map[string]any{
		"discoveryToken": discToken,
		"items":          []map[string]any{{"pageId": "1001", "target": "threads"}},
	}, true)
	if c != http.StatusUnprocessableEntity {
		t.Fatalf("invalid target: %d %s", c, raw)
	}
	c, raw, _ = e.req("POST", "/api/meta/instagram/connect", map[string]any{
		"discoveryToken": discToken,
		"items":          []map[string]any{{"pageId": "1001", "target": "instagram", "imageUrl": "http://insecure.example.org/x.jpg"}},
	}, true)
	if c != http.StatusUnprocessableEntity {
		t.Fatalf("http imageUrl: %d %s", c, raw)
	}

	// Cross-session connect rejected with 403.
	c, raw, _ = e.reqAs(otherAdmin, "", "POST", "/api/meta/instagram/connect", map[string]any{
		"discoveryToken": discToken,
		"items":          []map[string]any{{"pageId": "1001", "target": "instagram"}},
	}, false)
	if c != http.StatusForbidden {
		t.Fatalf("cross-session connect: %d %s", c, raw)
	}

	// Connect IG p1 + dup IG p1 + FB-only p3 as IG (skipped) + unknown page (skipped) + FB p3 as page.
	c, raw, _ = e.req("POST", "/api/meta/instagram/connect", map[string]any{
		"discoveryToken": discToken,
		"items": []map[string]any{
			{"pageId": "1001", "target": "instagram", "imageUrl": "https://cdn.example.org/brand.jpg"},
			{"pageId": "1001", "target": "instagram"},
			{"pageId": "1003", "target": "instagram"},
			{"pageId": "9999", "target": "page"},
			{"pageId": "1003", "target": "page", "displayName": "Custom FB Page"},
		},
	}, true)
	if c != http.StatusCreated {
		t.Fatalf("connect: %d %s", c, raw)
	}
	for _, secret := range []string{"secret-page-tok-1", "secret-page-tok-2", "secret-page-tok-3", "pageAccessToken"} {
		if bytes.Contains(raw, []byte(secret)) {
			t.Fatalf("connect response leaked %q: %s", secret, raw)
		}
	}
	var connRes instagramConnectResultDTO
	if err := json.Unmarshal(raw, &connRes); err != nil {
		t.Fatal(err)
	}
	if len(connRes.Accounts) != 2 || len(connRes.Skipped) != 3 {
		t.Fatalf("connect counts: accounts=%d skipped=%d body=%s", len(connRes.Accounts), len(connRes.Skipped), raw)
	}

	// Discovery token stays alive so admin can add p2 in a second call.
	c, raw, _ = e.req("POST", "/api/meta/instagram/connect", map[string]any{
		"discoveryToken": discToken,
		"items":          []map[string]any{{"pageId": "1002", "target": "instagram"}},
	}, true)
	if c != http.StatusCreated {
		t.Fatalf("second connect: %d %s", c, raw)
	}
	var connRes2 instagramConnectResultDTO
	_ = json.Unmarshal(raw, &connRes2)
	if len(connRes2.Accounts) != 1 || len(connRes2.Skipped) != 0 {
		t.Fatalf("second connect mismatch: %s", raw)
	}

	// Verify alreadyConnectedInstagram is now true in GET /discover/{token}.
	c, raw, _ = e.req("GET", "/api/meta/instagram/discover/"+url.PathEscape(discToken), nil, false)
	if c != http.StatusOK {
		t.Fatalf("discover re-get: %d %s", c, raw)
	}
	_ = json.Unmarshal(raw, &disc)
	if !disc.Pages[0].AlreadyConnectedInstagram || !disc.Pages[1].AlreadyConnectedInstagram || !disc.Pages[2].AlreadyConnectedPage {
		t.Fatalf("alreadyConnected flags mismatch: %+v", disc.Pages)
	}

	// PATCH /api/meta/accounts/{id}.
	targetID := connRes.Accounts[0].ID
	c, raw, _ = e.req("PATCH", "/api/meta/accounts/"+targetID.String(), map[string]any{
		"displayName": "Updated IG Name",
		"imageUrl":    "https://cdn.example.org/new.jpg",
	}, true)
	if c != http.StatusOK {
		t.Fatalf("patch meta account: %d %s", c, raw)
	}
	var patched domain.PlatformAccount
	_ = json.Unmarshal(raw, &patched)
	var patchedSt meta.Settings
	_ = json.Unmarshal(patched.Settings, &patchedSt)
	if patched.DisplayName != "Updated IG Name" || patchedSt.ImageURL != "https://cdn.example.org/new.jpg" {
		t.Fatalf("patched account mismatch: %+v settings=%s", patched, patched.Settings)
	}

	// Clear imageUrl to empty string.
	c, raw, _ = e.req("PATCH", "/api/meta/accounts/"+targetID.String(), map[string]any{"imageUrl": ""}, true)
	if c != http.StatusOK {
		t.Fatalf("clear imageUrl: %d %s", c, raw)
	}

	// Reject http imageUrl and non-meta account.
	c, raw, _ = e.req("PATCH", "/api/meta/accounts/"+targetID.String(), map[string]any{"imageUrl": "http://bad.example.org/a.jpg"}, true)
	if c != http.StatusUnprocessableEntity {
		t.Fatalf("http imageUrl patch: %d %s", c, raw)
	}
	c, raw, _ = e.req("PATCH", "/api/meta/accounts/"+targetID.String(), map[string]any{"displayName": "   "}, true)
	if c != http.StatusUnprocessableEntity {
		t.Fatalf("empty displayName patch: %d %s", c, raw)
	}
	hookAcc := &domain.PlatformAccount{Platform: "hook", DisplayName: "Hook"}
	if err := e.vault.CreateAccount(context.Background(), hookAcc, json.RawMessage(`{"webhookUrl":"https://hooks.example.org/1"}`)); err != nil {
		t.Fatal(err)
	}
	c, raw, _ = e.req("PATCH", "/api/meta/accounts/"+hookAcc.ID.String(), map[string]any{"displayName": "Nope"}, true)
	if c != http.StatusNotFound {
		t.Fatalf("non-meta patch: %d %s", c, raw)
	}
}

func makeTestPNGWithAlpha(t *testing.T) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, 8, 8))
	for y := 0; y < 8; y++ {
		for x := 0; x < 8; x++ {
			if x < 4 {
				img.SetNRGBA(x, y, color.NRGBA{R: 0, G: 0, B: 0, A: 0}) // transparent
			} else {
				img.SetNRGBA(x, y, color.NRGBA{R: 20, G: 120, B: 220, A: 255}) // opaque blue
			}
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func makeTestGIFWithAlpha(t *testing.T) []byte {
	t.Helper()
	palette := color.Palette{
		color.NRGBA{R: 0, G: 0, B: 0, A: 0},
		color.NRGBA{R: 200, G: 40, B: 40, A: 255},
	}
	img := image.NewPaletted(image.Rect(0, 0, 8, 8), palette)
	for y := 0; y < 8; y++ {
		for x := 0; x < 8; x++ {
			if x < 4 {
				img.SetColorIndex(x, y, 0)
			} else {
				img.SetColorIndex(x, y, 1)
			}
		}
	}
	var buf bytes.Buffer
	if err := gif.Encode(&buf, img, nil); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func makeTestJPEG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 8, 8))
	for y := 0; y < 8; y++ {
		for x := 0; x < 8; x++ {
			img.SetRGBA(x, y, color.RGBA{R: 30, G: 160, B: 90, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 90}); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestServePublicMedia(t *testing.T) {
	e := newIGTestEnv(t, "https://cast.example.org")
	assetID := uuid.New()
	kr := e.srv.opts.Keyring
	exp := e.now.Add(15 * time.Minute)
	jpegBytes := makeTestJPEG(t)

	signedURL := func(id string, format string, expiry time.Time, sig string) string {
		if sig == "" {
			sig = kr.SignMediaToken(id, format, expiry)
		}
		return fmt.Sprintf("/api/media/public/%s?exp=%d&sig=%s&fmt=%s", id, expiry.Unix(), sig, format)
	}

	// Valid orig JPEG (no session cookie!).
	e.mediaSvc.openAsset = &domain.MediaAsset{ID: assetID, Status: domain.MediaStatusReady, MIMEType: "image/jpeg", UpdatedAt: e.now}
	e.mediaSvc.openBytes = jpegBytes
	c, raw, hdr := e.reqAs("", "", "GET", signedURL(assetID.String(), "orig", exp, ""), nil, false)
	if c != http.StatusOK || !bytes.Equal(raw, jpegBytes) {
		t.Fatalf("valid orig jpeg: %d len=%d", c, len(raw))
	}
	if hdr.Get("X-Content-Type-Options") != "nosniff" || hdr.Get("Cache-Control") != "private, max-age=300" {
		t.Fatalf("unexpected headers: %+v", hdr)
	}

	// Valid HEAD request.
	c, raw, hdr = e.reqAs("", "", "HEAD", signedURL(assetID.String(), "orig", exp, ""), nil, false)
	if c != http.StatusOK || len(raw) != 0 || hdr.Get("Content-Length") != fmt.Sprintf("%d", len(jpegBytes)) {
		t.Fatalf("valid HEAD orig: %d len=%d cl=%q", c, len(raw), hdr.Get("Content-Length"))
	}

	// Expired signature -> 403.
	expired := e.now.Add(-time.Minute)
	c, _, _ = e.reqAs("", "", "GET", signedURL(assetID.String(), "orig", expired, ""), nil, false)
	if c != http.StatusForbidden {
		t.Fatalf("expired token: %d", c)
	}

	// Tampered signature / downgraded format -> 403.
	sigJPEG := kr.SignMediaToken(assetID.String(), "jpeg", exp)
	c, _, _ = e.reqAs("", "", "GET", signedURL(assetID.String(), "orig", exp, sigJPEG), nil, false)
	if c != http.StatusForbidden {
		t.Fatalf("downgraded fmt: %d", c)
	}
	c, _, _ = e.reqAs("", "", "GET", fmt.Sprintf("/api/media/public/%s?exp=%d&sig=%s", assetID.String(), exp.Unix(), sigJPEG), nil, false)
	if c != http.StatusForbidden {
		t.Fatalf("missing fmt: %d", c)
	}
	c, _, _ = e.reqAs("", "", "GET", signedURL("not-a-uuid", "orig", exp, ""), nil, false)
	if c != http.StatusNotFound {
		t.Fatalf("invalid uuid: %d", c)
	}

	// Non-ready asset -> 404.
	e.mediaSvc.openAsset = &domain.MediaAsset{ID: assetID, Status: domain.MediaStatusQueued, MIMEType: "image/jpeg", UpdatedAt: e.now}
	c, _, _ = e.reqAs("", "", "GET", signedURL(assetID.String(), "orig", exp, ""), nil, false)
	if c != http.StatusNotFound {
		t.Fatalf("non-ready asset: %d", c)
	}

	// Non-image/video MIME -> 404.
	e.mediaSvc.openAsset = &domain.MediaAsset{ID: assetID, Status: domain.MediaStatusReady, MIMEType: "audio/mpeg", UpdatedAt: e.now}
	c, _, _ = e.reqAs("", "", "GET", signedURL(assetID.String(), "orig", exp, ""), nil, false)
	if c != http.StatusNotFound {
		t.Fatalf("audio asset: %d", c)
	}

	// PNG with alpha + fmt=jpeg -> flattened onto white background!
	e.mediaSvc.openAsset = &domain.MediaAsset{ID: assetID, Status: domain.MediaStatusReady, MIMEType: "image/png", UpdatedAt: e.now}
	e.mediaSvc.openBytes = makeTestPNGWithAlpha(t)
	c, raw, hdr = e.reqAs("", "", "GET", signedURL(assetID.String(), "jpeg", exp, ""), nil, false)
	if c != http.StatusOK || hdr.Get("Content-Type") != "image/jpeg" {
		t.Fatalf("png->jpeg: %d ct=%q", c, hdr.Get("Content-Type"))
	}
	decoded, err := jpeg.Decode(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("decode transcoded png jpeg: %v", err)
	}
	r, g, b, _ := decoded.At(1, 1).RGBA()
	if r>>8 < 245 || g>>8 < 245 || b>>8 < 245 {
		t.Fatalf("expected white background for transparent pixel, got rgb=(%d,%d,%d)", r>>8, g>>8, b>>8)
	}

	// HEAD on PNG fmt=jpeg skips transcoding (returns 200 image/jpeg with empty body).
	c, raw, hdr = e.reqAs("", "", "HEAD", signedURL(assetID.String(), "jpeg", exp, ""), nil, false)
	if c != http.StatusOK || len(raw) != 0 || hdr.Get("Content-Type") != "image/jpeg" {
		t.Fatalf("HEAD png->jpeg: %d len=%d ct=%q cl=%q", c, len(raw), hdr.Get("Content-Type"), hdr.Get("Content-Length"))
	}

	// GIF with transparency + fmt=jpeg -> valid white-backed JPEG!
	e.mediaSvc.openAsset = &domain.MediaAsset{ID: assetID, Status: domain.MediaStatusReady, MIMEType: "image/gif", UpdatedAt: e.now}
	e.mediaSvc.openBytes = makeTestGIFWithAlpha(t)
	c, raw, hdr = e.reqAs("", "", "GET", signedURL(assetID.String(), "jpeg", exp, ""), nil, false)
	if c != http.StatusOK || hdr.Get("Content-Type") != "image/jpeg" {
		t.Fatalf("gif->jpeg: %d ct=%q", c, hdr.Get("Content-Type"))
	}
	decodedGIF, err := jpeg.Decode(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("decode transcoded gif jpeg: %v", err)
	}
	r, g, b, _ = decodedGIF.At(1, 1).RGBA()
	if r>>8 < 245 || g>>8 < 245 || b>>8 < 245 {
		t.Fatalf("expected white background for transparent gif pixel, got rgb=(%d,%d,%d)", r>>8, g>>8, b>>8)
	}

	// JPEG with fmt=jpeg passes through as image/jpeg.
	e.mediaSvc.openAsset = &domain.MediaAsset{ID: assetID, Status: domain.MediaStatusReady, MIMEType: "image/jpeg", UpdatedAt: e.now}
	e.mediaSvc.openBytes = jpegBytes
	c, raw, hdr = e.reqAs("", "", "GET", signedURL(assetID.String(), "jpeg", exp, ""), nil, false)
	if c != http.StatusOK || hdr.Get("Content-Type") != "image/jpeg" || !bytes.Equal(raw, jpegBytes) {
		t.Fatalf("jpeg->jpeg: %d ct=%q", c, hdr.Get("Content-Type"))
	}

	// Video with fmt=orig succeeds, fmt=jpeg returns 415.
	e.mediaSvc.openAsset = &domain.MediaAsset{ID: assetID, Status: domain.MediaStatusReady, MIMEType: "video/mp4", UpdatedAt: e.now}
	e.mediaSvc.openBytes = []byte("fake-mp4-stream")
	c, raw, hdr = e.reqAs("", "", "GET", signedURL(assetID.String(), "orig", exp, ""), nil, false)
	if c != http.StatusOK || hdr.Get("Content-Type") != "video/mp4" || string(raw) != "fake-mp4-stream" {
		t.Fatalf("video orig: %d ct=%q", c, hdr.Get("Content-Type"))
	}
	c, _, _ = e.reqAs("", "", "GET", signedURL(assetID.String(), "jpeg", exp, ""), nil, false)
	if c != http.StatusUnsupportedMediaType {
		t.Fatalf("video jpeg: %d", c)
	}

	// Rate limiter enforces 429 when burst is exceeded.
	e.srv.opts.DisableMediaRateLimit = false
	e.srv.publicMediaLimiter = newMediaLimiter(60, 2, time.Minute, 100)
	e.mediaSvc.openAsset = &domain.MediaAsset{ID: assetID, Status: domain.MediaStatusReady, MIMEType: "image/jpeg", UpdatedAt: e.now}
	e.mediaSvc.openBytes = jpegBytes
	target := signedURL(assetID.String(), "orig", exp, "")
	for i := 0; i < 2; i++ {
		if c, _, _ := e.reqAs("", "", "GET", target, nil, false); c != http.StatusOK {
			t.Fatalf("burst req %d: %d", i, c)
		}
	}
	if c, _, hdr := e.reqAs("", "", "GET", target, nil, false); c != http.StatusTooManyRequests || hdr.Get("Retry-After") == "" {
		t.Fatalf("expected 429 with Retry-After, got %d %v", c, hdr)
	}
}

func TestInstagramHelpersAndTranscodeUnit(t *testing.T) {
	// normalizeMetaImageURL
	for _, tc := range []struct {
		in      string
		want    string
		wantErr bool
	}{
		{"", "", false},
		{"   ", "", false},
		{"https://cdn.example.org/a.jpg", "https://cdn.example.org/a.jpg", false},
		{"HTTPS://cdn.example.org/a.jpg", "HTTPS://cdn.example.org/a.jpg", false},
		{"http://cdn.example.org/a.jpg", "", true},
		{"https://", "", true},
		{"https://:443/a.jpg", "", true},
		{"https://user:pass@cdn.example.org/a.jpg", "", true},
		{"https://cdn.example.org/" + strings.Repeat("a", maxMetaImageURLLen), "", true},
		{"https://cdn.example.org/a\n.jpg", "", true},
	} {
		got, err := normalizeMetaImageURL(tc.in)
		if (err != nil) != tc.wantErr || got != tc.want {
			t.Errorf("normalizeMetaImageURL(%q) = (%q, %v), want (%q, err=%v)", tc.in, got, err, tc.want, tc.wantErr)
		}
	}

	// PNG with alpha flattens to white background JPEG.
	pngJPEG, err := transcodeToJPEG(bytes.NewReader(makeTestPNGWithAlpha(t)))
	if err != nil {
		t.Fatalf("transcode png: %v", err)
	}
	imgPNG, err := jpeg.Decode(bytes.NewReader(pngJPEG))
	if err != nil {
		t.Fatalf("decode png jpeg: %v", err)
	}
	r, g, b, _ := imgPNG.At(1, 1).RGBA()
	if r>>8 < 245 || g>>8 < 245 || b>>8 < 245 {
		t.Fatalf("png transparent pixel expected white, got (%d,%d,%d)", r>>8, g>>8, b>>8)
	}
	r, g, b, _ = imgPNG.At(6, 1).RGBA()
	if b>>8 < 180 {
		t.Fatalf("png opaque blue pixel corrupted: (%d,%d,%d)", r>>8, g>>8, b>>8)
	}

	// GIF with transparency flattens to white background JPEG.
	gifJPEG, err := transcodeToJPEG(bytes.NewReader(makeTestGIFWithAlpha(t)))
	if err != nil {
		t.Fatalf("transcode gif: %v", err)
	}
	imgGIF, err := jpeg.Decode(bytes.NewReader(gifJPEG))
	if err != nil {
		t.Fatalf("decode gif jpeg: %v", err)
	}
	r, g, b, _ = imgGIF.At(1, 1).RGBA()
	if r>>8 < 245 || g>>8 < 245 || b>>8 < 245 {
		t.Fatalf("gif transparent pixel expected white, got (%d,%d,%d)", r>>8, g>>8, b>>8)
	}

	// Image-bomb guard rejects headers exceeding maxPublicImageDim (without allocating pixels).
	var bomb bytes.Buffer
	bomb.Write([]byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'})
	ihdr := []byte{'I', 'H', 'D', 'R', 0, 0, 0x4e, 0x20, 0, 0, 0, 1, 8, 6, 0, 0, 0}
	_ = binary.Write(&bomb, binary.BigEndian, uint32(13))
	bomb.Write(ihdr)
	_ = binary.Write(&bomb, binary.BigEndian, crc32.ChecksumIEEE(ihdr))
	if _, err := transcodeToJPEG(bytes.NewReader(bomb.Bytes())); err != errImageBomb {
		t.Fatalf("expected errImageBomb for 20000x1 PNG, got %v", err)
	}
}

func TestServePublicMediaUnit(t *testing.T) {
	key, _ := crypto.RandomBytes(32)
	kr, err := crypto.NewKeyring(key, nil)
	if err != nil {
		t.Fatal(err)
	}
	fixedNow := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)
	exp := fixedNow.Add(15 * time.Minute)
	assetID := uuid.New()
	mediaSvc := &fakeMediaService{}
	srv := &Server{
		opts: Options{
			Keyring:               kr,
			Media:                 mediaSvc,
			PublicURL:             "https://cast.example.org",
			DisableMediaRateLimit: true,
			Now:                   func() time.Time { return fixedNow },
		},
		mux: http.NewServeMux(),
	}
	srv.routes()

	call := func(method, target string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, target, nil)
		rec := httptest.NewRecorder()
		srv.mux.ServeHTTP(rec, req)
		return rec
	}

	// PNG -> JPEG GET & HEAD without session cookie.
	mediaSvc.openAsset = &domain.MediaAsset{ID: assetID, Status: domain.MediaStatusReady, MIMEType: "image/png", UpdatedAt: fixedNow}
	mediaSvc.openBytes = makeTestPNGWithAlpha(t)
	sigJPEG := kr.SignMediaToken(assetID.String(), "jpeg", exp)
	u := fmt.Sprintf("/api/media/public/%s?exp=%d&sig=%s&fmt=jpeg", assetID.String(), exp.Unix(), sigJPEG)
	rec := call(http.MethodGet, u)
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "image/jpeg" ||
		rec.Header().Get("X-Content-Type-Options") != "nosniff" ||
		rec.Header().Get("Cache-Control") != "private, max-age=300" {
		t.Fatalf("GET png->jpeg: %d hdr=%v", rec.Code, rec.Header())
	}
	recHead := call(http.MethodHead, u)
	if recHead.Code != http.StatusOK || recHead.Body.Len() != 0 || recHead.Header().Get("Content-Type") != "image/jpeg" {
		t.Fatalf("HEAD png->jpeg: %d len=%d hdr=%v", recHead.Code, recHead.Body.Len(), recHead.Header())
	}

	// Downgraded fmt rejected with 403.
	if rec := call(http.MethodGet, fmt.Sprintf("/api/media/public/%s?exp=%d&sig=%s&fmt=orig", assetID.String(), exp.Unix(), sigJPEG)); rec.Code != http.StatusForbidden {
		t.Fatalf("downgraded fmt: %d", rec.Code)
	}
	// Expired token rejected with 403.
	expPast := fixedNow.Add(-time.Second)
	sigPast := kr.SignMediaToken(assetID.String(), "jpeg", expPast)
	if rec := call(http.MethodGet, fmt.Sprintf("/api/media/public/%s?exp=%d&sig=%s&fmt=jpeg", assetID.String(), expPast.Unix(), sigPast)); rec.Code != http.StatusForbidden {
		t.Fatalf("expired token: %d", rec.Code)
	}
	// Non-ready asset -> 404.
	mediaSvc.openAsset = &domain.MediaAsset{ID: assetID, Status: domain.MediaStatusQueued, MIMEType: "image/png", UpdatedAt: fixedNow}
	if rec := call(http.MethodGet, u); rec.Code != http.StatusNotFound {
		t.Fatalf("non-ready: %d", rec.Code)
	}
	// Audio asset -> 404.
	mediaSvc.openAsset = &domain.MediaAsset{ID: assetID, Status: domain.MediaStatusReady, MIMEType: "audio/mpeg", UpdatedAt: fixedNow}
	sigOrig := kr.SignMediaToken(assetID.String(), "orig", exp)
	if rec := call(http.MethodGet, fmt.Sprintf("/api/media/public/%s?exp=%d&sig=%s&fmt=orig", assetID.String(), exp.Unix(), sigOrig)); rec.Code != http.StatusNotFound {
		t.Fatalf("audio: %d", rec.Code)
	}
	// Video orig -> 200, video jpeg -> 415.
	mediaSvc.openAsset = &domain.MediaAsset{ID: assetID, Status: domain.MediaStatusReady, MIMEType: "video/mp4", UpdatedAt: fixedNow}
	mediaSvc.openBytes = []byte("mp4-bytes")
	if rec := call(http.MethodGet, fmt.Sprintf("/api/media/public/%s?exp=%d&sig=%s&fmt=orig", assetID.String(), exp.Unix(), sigOrig)); rec.Code != http.StatusOK || rec.Body.String() != "mp4-bytes" {
		t.Fatalf("video orig: %d %q", rec.Code, rec.Body.String())
	}
	if rec := call(http.MethodGet, u); rec.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("video jpeg: %d", rec.Code)
	}
	// Rate limiter enforces 429.
	srv.opts.DisableMediaRateLimit = false
	srv.publicMediaLimiter = newMediaLimiter(60, 1, time.Minute, 100)
	mediaSvc.openAsset = &domain.MediaAsset{ID: assetID, Status: domain.MediaStatusReady, MIMEType: "video/mp4", UpdatedAt: fixedNow}
	origURL := fmt.Sprintf("/api/media/public/%s?exp=%d&sig=%s&fmt=orig", assetID.String(), exp.Unix(), sigOrig)
	if rec := call(http.MethodGet, origURL); rec.Code != http.StatusOK {
		t.Fatalf("rate limit first: %d", rec.Code)
	}
	if rec := call(http.MethodGet, origURL); rec.Code != http.StatusTooManyRequests || rec.Header().Get("Retry-After") == "" {
		t.Fatalf("rate limit second: %d hdr=%v", rec.Code, rec.Header())
	}
}

var _ io.Reader = (*bytes.Reader)(nil)
