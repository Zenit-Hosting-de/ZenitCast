package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/crypto"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/env"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/jobs/jobstest"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish/discord"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store/storetest"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/web"
)

const testSetupKey = "e2e-setup-key-0123456789"

// instance is a running app+worker process (role all) for a test.
type instance struct {
	t    *testing.T
	base string
}

func startInstance(t *testing.T) *instance {
	t.Helper()
	return startInstanceWith(t, nil)
}

// startInstanceWith starts an instance; setup may change the configuration
// and options before Run (and prepare the database at cfg.DatabaseURL).
func startInstanceWith(t *testing.T, setup func(cfg *env.Config, o *Options)) *instance {
	t.Helper()
	_ = storetest.URL(t) // skips without database
	_, dbURL := storetest.NewUnmigrated(t)
	_, prefix := jobstest.Redis(t)
	key, err := crypto.RandomBytes(32)
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	base := "http://" + ln.Addr().String()
	cfg := &env.Config{
		Role: env.RoleAll, RedisURL: os.Getenv(jobstest.EnvRedisURL), RedisPrefix: prefix, DatabaseURL: dbURL,
		EncryptionKey: key, SetupKey: testSetupKey, PublicURL: base, ListenAddr: ln.Addr().String(),
		DataDir: t.TempDir(), AllowCustomCommands: true, LogLevel: "info", LogFormat: "text",
	}
	level := slog.LevelWarn
	if testing.Verbose() {
		level = slog.LevelInfo
	}
	log := slog.New(slog.NewTextHandler(testWriter{t}, &slog.HandlerOptions{Level: level}))

	ctx, cancel := context.WithCancel(context.Background())
	ready := make(chan string, 1)
	done := make(chan error, 1)
	opts := Options{
		Config: cfg, Logger: log, Listener: ln, Ready: func(addr string) { ready <- addr },
		Registry: func(*web.Vault, *env.Config) *publish.Registry {
			return publish.NewRegistry(discord.New(discord.Options{AllowAnyHost: true}))
		},
		AllowAnyWebhookHost: true, SchedulerTick: 200 * time.Millisecond, PollerTick: time.Hour,
		WorkerProbeTick: -1, WorkerName: "e2e-worker",
	}
	if setup != nil {
		setup(cfg, &opts)
	}
	go func() { done <- Run(ctx, opts) }()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("Run returned error: %v", err)
			}
		case <-time.After(30 * time.Second):
			buf := make([]byte, 1<<20)
			t.Errorf("Run did not stop within 30s; goroutines:\n%s", buf[:runtime.Stack(buf, true)])
		}
	})
	select {
	case <-ready:
	case err := <-done:
		t.Fatalf("Run stopped early: %v", err)
	case <-time.After(60 * time.Second):
		t.Fatal("instance did not become ready")
	}
	return &instance{t: t, base: base}
}

type testWriter struct{ t *testing.T }

func (w testWriter) Write(p []byte) (int, error) {
	w.t.Log(strings.TrimRight(string(p), "\n"))
	return len(p), nil
}

// client is a browser-like API client with cookies and CSRF token.
type client struct {
	t    *testing.T
	base string
	http *http.Client
	csrf string
}

func (in *instance) client() *client {
	jar, _ := cookiejar.New(nil)
	return &client{t: in.t, base: in.base, http: &http.Client{Jar: jar, Timeout: 30 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

// do sends a request; withCSRF controls the X-CSRF-Token header.
func (c *client) do(method, path string, body any, withCSRF bool) (int, []byte) {
	c.t.Helper()
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			c.t.Fatal(err)
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, c.base+path, rd)
	if err != nil {
		c.t.Fatal(err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if withCSRF && c.csrf != "" {
		req.Header.Set("X-CSRF-Token", c.csrf)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		c.t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, out
}

// call sends a request with CSRF token and expects status want; the answer
// is decoded into out (if non-nil).
func (c *client) call(method, path string, body any, want int, out any) {
	c.t.Helper()
	code, raw := c.do(method, path, body, true)
	if code != want {
		c.t.Fatalf("%s %s: status %d, want %d: %s", method, path, code, want, raw)
	}
	if out != nil {
		if err := json.Unmarshal(raw, out); err != nil {
			c.t.Fatalf("%s %s: decode %s: %v", method, path, raw, err)
		}
	}
}

func (c *client) login(user, password string) {
	c.t.Helper()
	var res struct {
		CSRFToken string `json:"csrfToken"`
	}
	c.call("POST", "/api/auth/login", map[string]string{"username": user, "password": password}, 200, &res)
	if res.CSRFToken == "" {
		c.t.Fatal("login returned no csrf token")
	}
	c.csrf = res.CSRFToken
}

func errorCode(t *testing.T, raw []byte) string {
	t.Helper()
	var e web.ErrorBody
	if err := json.Unmarshal(raw, &e); err != nil {
		t.Fatalf("not an error body: %s", raw)
	}
	return e.Error.Code
}

func waitFor(t *testing.T, what string, timeout time.Duration, fn func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if fn() {
			return
		}
		time.Sleep(200 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

// webhook is a fake Discord webhook endpoint.
type webhook struct {
	mu       sync.Mutex
	messages []string
}

func (h *webhook) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Content string `json:"content"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	h.mu.Lock()
	h.messages = append(h.messages, body.Content)
	n := len(h.messages)
	h.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	fmt.Fprintf(w, `{"id":"msg-%d","channel_id":"chan-1","guild_id":"guild-1"}`, n)
}

func (h *webhook) received() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]string(nil), h.messages...)
}

func fakeLLMConfig(fakecli string) map[string]any {
	answer := `{"text":"ZenitCast plant jetzt deine Posts. Schau dir an, wie es geht.","hashtags":["zenitcast"]}`
	return map[string]any{
		"queue": map[string]any{"maxParallel": 1, "retry": map[string]any{
			"maxAttempts": 1, "initialBackoffSeconds": 0, "multiplier": 1, "maxBackoffSeconds": 0}},
		"adapters": map[string]any{
			"fake": map[string]any{
				"preset": "", "enabled": true, "timeoutSeconds": 30,
				"override": map[string]any{
					"displayName": "Fake CLI",
					"install":     map[string]any{"versionCommand": []string{fakecli, "--version"}},
					"login": map[string]any{"mode": "pty", "command": []string{"sh", "-c",
						`printf 'Code: '; read code; echo "Danke $code"; exit 3`}},
					"invoke": map[string]any{
						"command": fakecli, "promptVia": "stdin", "parser": "plain-text",
						"env": map[string]string{"FAKECLI_MODE": "text", "FAKECLI_OUTPUT": answer},
					},
				},
			},
		},
		"routing": map[string]any{
			"default": map[string]any{"strategy": "primary-fallback", "adapters": []string{"fake"}},
			"tasks":   map[string]any{},
		},
	}
}

func TestEndToEnd(t *testing.T) {
	in := startInstance(t)
	fakecli := jobstest.FakeCLI(t)
	hook := &webhook{}
	hookSrv := httptest.NewServer(hook)
	defer hookSrv.Close()

	admin := in.client()

	// Health endpoints.
	if code, _ := admin.do("GET", "/healthz", nil, false); code != 200 {
		t.Fatalf("healthz: %d", code)
	}
	if code, raw := admin.do("GET", "/readyz", nil, false); code != 200 {
		t.Fatalf("readyz: %d %s", code, raw)
	}

	// Setup: wrong key, right key, then never again.
	var status struct {
		SetupRequired bool `json:"setupRequired"`
	}
	admin.call("GET", "/api/setup/status", nil, 200, &status)
	if !status.SetupRequired {
		t.Fatal("setup should be required on a fresh instance")
	}
	setup := map[string]string{"setupKey": "wrong-key", "username": "admin", "displayName": "Admin", "password": "sehr-geheimes-passwort"}
	if code, raw := admin.do("POST", "/api/setup", setup, false); code != 401 {
		t.Fatalf("setup with wrong key: %d %s", code, raw)
	}
	setup["setupKey"] = testSetupKey
	admin.call("POST", "/api/setup", setup, 204, nil)
	setup["username"] = "admin2"
	if code, raw := in.client().do("POST", "/api/setup", setup, false); code != 409 {
		t.Fatalf("second setup: status %d, want 409: %s", code, raw)
	}
	admin.call("GET", "/api/setup/status", nil, 200, &status)
	if status.SetupRequired {
		t.Fatal("setup still required after completion")
	}

	admin.login("admin", "sehr-geheimes-passwort")

	// CSRF is required for state-changing requests of a session.
	code, raw := admin.do("POST", "/api/campaigns", map[string]any{"slug": "x", "name": "X"}, false)
	if code != 403 || errorCode(t, raw) != "csrf" {
		t.Fatalf("POST without CSRF: %d %s", code, raw)
	}

	// Point the LLM routing at the fake CLI.
	var llmDoc struct {
		Version int `json:"version"`
	}
	admin.call("GET", "/api/config/llm", nil, 200, &llmDoc)
	admin.call("PUT", "/api/config/llm", map[string]any{"data": fakeLLMConfig(fakecli), "version": llmDoc.Version,
		"comment": "e2e"}, 200, &llmDoc)

	// Interactive login session over the WebSocket bridge.
	testLoginSession(t, in, admin)

	// A reviewer may not change the configuration.
	admin.call("POST", "/api/users", map[string]string{"username": "rita", "displayName": "Rita",
		"password": "rita-passwort-123", "role": "REVIEWER"}, 201, nil)
	rev := in.client()
	rev.login("rita", "rita-passwort-123")
	if code, raw := rev.do("PUT", "/api/config/llm", map[string]any{"data": fakeLLMConfig(fakecli), "version": llmDoc.Version}, true); code != 403 {
		t.Fatalf("reviewer config change: %d %s", code, raw)
	}
	if code, _ := rev.do("GET", "/api/config", nil, true); code != 403 {
		t.Fatalf("reviewer config read: %d", code)
	}

	// Discord account pointing at the fake webhook.
	var acc struct {
		ID       string `json:"id"`
		Platform string `json:"platform"`
	}
	admin.call("POST", "/api/accounts", map[string]any{
		"platform": "discord", "displayName": "Test-Discord",
		"credentials": map[string]string{"webhookUrl": hookSrv.URL + "/api/webhooks/1/token"},
	}, 201, &acc)
	code, raw = admin.do("GET", "/api/accounts", nil, true)
	if code != 200 || bytes.Contains(raw, []byte("webhooks/1/token")) {
		t.Fatalf("accounts list leaks credentials or failed: %d %s", code, raw)
	}

	// Manual idea, accepted for Discord.
	var idea struct {
		ID     string `json:"id"`
		Status string `json:"status"`
	}
	admin.call("POST", "/api/ideas", map[string]any{"title": "ZenitCast stellt sich vor", "angle": "Was ZenitCast kann",
		"notes": "kurz halten", "targetUrl": "https://example.org/zenitcast", "platforms": []string{"discord"}}, 201, &idea)
	if idea.Status != "ACCEPTED" {
		t.Fatalf("manual idea status %q", idea.Status)
	}

	// The worker runs the job; the draft shows up IN_REVIEW.
	type draftItem struct {
		ID       string `json:"id"`
		Status   string `json:"status"`
		Text     string `json:"text"`
		Platform string `json:"platform"`
		Version  int    `json:"version"`
	}
	var draft draftItem
	waitFor(t, "draft in review", 60*time.Second, func() bool {
		var list []draftItem
		admin.call("GET", "/api/drafts?status=IN_REVIEW&platform=discord", nil, 200, &list)
		if len(list) > 0 {
			draft = list[0]
			return true
		}
		return false
	})
	if !strings.Contains(draft.Text, "ZenitCast plant") {
		t.Fatalf("draft text %q", draft.Text)
	}

	// Reviewer approves and schedules for now.
	rev.call("POST", "/api/drafts/"+draft.ID+"/approve", map[string]string{"comment": "passt"}, 200, nil)
	var entries []struct {
		ID string `json:"id"`
	}
	rev.call("POST", "/api/drafts/"+draft.ID+"/schedule", map[string]any{"plannedAt": time.Now().UTC().Format(time.RFC3339)}, 200, &entries)
	if len(entries) != 1 {
		t.Fatalf("schedule returned %d entries", len(entries))
	}

	// The scheduler publishes via the webhook.
	waitFor(t, "webhook message", 60*time.Second, func() bool { return len(hook.received()) > 0 })
	if msg := hook.received()[0]; !strings.Contains(msg, "ZenitCast plant") {
		t.Fatalf("webhook content %q", msg)
	}
	waitFor(t, "publication PUBLISHED", 30*time.Second, func() bool {
		var list []struct {
			ID          string `json:"id"`
			Status      string `json:"status"`
			Publication *struct {
				Status         string `json:"status"`
				ExternalPostID string `json:"externalPostId"`
			} `json:"publication"`
		}
		admin.call("GET", "/api/schedule?draftId="+draft.ID, nil, 200, &list)
		return len(list) == 1 && list[0].Publication != nil && list[0].Publication.Status == "PUBLISHED" &&
			list[0].Publication.ExternalPostID != ""
	})
	// The scheduler stores the publication as PUBLISHED before it moves the
	// draft from PUBLISHING to PUBLISHED in a second step (so a crash in
	// between cannot post twice); wait for that step as well.
	var detail struct {
		Draft  draftItem `json:"draft"`
		Events []struct {
			Action string `json:"action"`
		} `json:"events"`
	}
	waitFor(t, "draft PUBLISHED", 30*time.Second, func() bool {
		admin.call("GET", "/api/drafts/"+draft.ID, nil, 200, &detail)
		switch detail.Draft.Status {
		case "PUBLISHED":
			return true
		case "PUBLISHING":
			return false
		}
		t.Fatalf("draft status %s, want PUBLISHED", detail.Draft.Status)
		return false
	})
	if len(hook.received()) != 1 {
		t.Fatalf("webhook received %d messages, want exactly 1", len(hook.received()))
	}

	// Dashboard, stats and metrics reflect the run.
	var dash struct {
		RecentPublications []json.RawMessage `json:"recentPublications"`
	}
	admin.call("GET", "/api/dashboard", nil, 200, &dash)
	if len(dash.RecentPublications) != 1 {
		t.Fatalf("dashboard recent publications: %d", len(dash.RecentPublications))
	}
	code, raw = admin.do("GET", "/metrics", nil, false)
	if code != 200 || !bytes.Contains(raw, []byte("zenitcast_llm_calls_total")) || !bytes.Contains(raw, []byte("zenitcast_http_requests_total")) {
		t.Fatalf("metrics: %d, missing counters", code)
	}

	// Logout ends the session.
	admin.call("POST", "/api/auth/logout", nil, 204, nil)
	if code, _ := admin.do("GET", "/api/auth/me", nil, true); code != 401 {
		t.Fatalf("me after logout: %d", code)
	}
}

// TestZenitHostingFeedToPublishE2E tests the full-stack Zenit-Hosting flow:
// JSON-v1 context feed with Bearer auth -> RSS-2.0 fallback without token leak ->
// cross-format deduplication & syncHealth -> automatic campaign suggestions &
// template campaign -> draft with media -> review approval -> webhook publish
// (with transient retry) -> Prometheus /metrics.
func TestZenitHostingFeedToPublishE2E(t *testing.T) {
	const bearerKey = "e2e-zenit-bearer-key-777"
	var primaryFail atomic.Bool
	primaryDoc := `{
	  "version": 1,
	  "items": [
	    {
	      "id": "e2e-gs-1",
	      "title": "Minecraft GameServer Launch auf Ryzen 9950X",
	      "text": "Sofortiges Deployment mit NVMe und DDoS-Schutz.",
	      "url": "https://zenit-hosting.de/news/mc-launch",
	      "publishedAt": "2026-12-10T09:00:00Z",
	      "tags": ["gameserver", "launch"]
	    }
	  ],
	  "context": [
	    {"id": "ctx-1", "title": "Nodes", "text": "Ryzen 9950X in Frankfurt."}
	  ]
	}`
	primarySrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+bearerKey {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if primaryFail.Load() {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		_, _ = w.Write([]byte(primaryDoc))
	}))
	defer primarySrv.Close()

	var fallbackSawAuth atomic.Bool
	fallbackRSS := `<?xml version="1.0" encoding="UTF-8"?>
	<rss version="2.0"><channel><title>Zenit-Hosting</title>
	  <item>
	    <guid>rss-e2e-gs-1</guid>
	    <title>Minecraft GameServer Launch auf Ryzen 9950X</title>
	    <link>https://zenit-hosting.de/news/mc-launch?utm_source=rss</link>
	    <description>Sofortiges Deployment mit NVMe und DDoS-Schutz.</description>
	    <category>GameServer</category>
	    <pubDate>Thu, 10 Dec 2026 09:00:00 GMT</pubDate>
	  </item>
	  <item>
	    <guid>rss-e2e-uptime-2</guid>
	    <title>99,99% Uptime im Rechenzentrum Frankfurt</title>
	    <link>https://zenit-hosting.de/news/uptime-frankfurt</link>
	    <description>Kein Ausfall im gesamten Monat dank DDoS-Schutz.</description>
	    <category>Uptime</category>
	    <pubDate>Fri, 11 Dec 2026 10:00:00 GMT</pubDate>
	  </item>
	</channel></rss>`
	fallbackSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			fallbackSawAuth.Store(true)
		}
		_, _ = w.Write([]byte(fallbackRSS))
	}))
	defer fallbackSrv.Close()

	in := startInstanceWith(t, func(_ *env.Config, o *Options) {
		o.SourceHTTPClient = primarySrv.Client()
	})
	fakecli := jobstest.FakeCLI(t)
	hook := &webhook{}
	hookSrv := httptest.NewServer(hook)
	defer hookSrv.Close()

	admin := in.client()
	admin.call("POST", "/api/setup", map[string]string{
		"setupKey": testSetupKey, "username": "admin", "displayName": "Admin", "password": "sehr-geheimes-passwort",
	}, 204, nil)
	admin.login("admin", "sehr-geheimes-passwort")

	// Configure fake LLM CLI and Discord webhook account.
	var llmDoc struct {
		Version int `json:"version"`
	}
	admin.call("GET", "/api/config/llm", nil, 200, &llmDoc)
	admin.call("PUT", "/api/config/llm", map[string]any{"data": fakeLLMConfig(fakecli), "version": llmDoc.Version, "comment": "e2e-feed"}, 200, &llmDoc)
	admin.call("POST", "/api/accounts", map[string]any{
		"platform": "discord", "displayName": "Zenit-Discord",
		"credentials": map[string]string{"webhookUrl": hookSrv.URL + "/api/webhooks/1/token"},
	}, 201, nil)

	// 1. Verify all 5 Zenit-Hosting campaign templates are available.
	var templates []struct {
		ID string `json:"id"`
	}
	admin.call("GET", "/api/campaigns/templates", nil, 200, &templates)
	if len(templates) != 5 {
		t.Fatalf("templates = %d, want 5", len(templates))
	}

	// 2. Create Zenit-Hosting context source with Bearer key and fallbackRssUrl.
	var createdSrc struct {
		ID           string `json:"id"`
		AccessKeySet bool   `json:"accessKeySet"`
		SyncHealth   *struct {
			Status string `json:"status"`
		} `json:"syncHealth"`
	}
	admin.call("POST", "/api/sources", map[string]any{
		"type":              "context",
		"name":              "Zenit-Hosting Feed",
		"enabled":           true,
		"autoGenerateIdeas": false,
		"config": map[string]any{
			"url":                  primarySrv.URL,
			"fallbackRssUrl":       fallbackSrv.URL,
			"autoSuggestCampaigns": true,
			"initialItems":         10,
		},
		"accessKey": bearerKey,
	}, 201, &createdSrc)
	if !createdSrc.AccessKeySet || createdSrc.SyncHealth == nil || createdSrc.SyncHealth.Status != "idle" {
		t.Fatalf("created source = %+v", createdSrc)
	}

	// 3. Poll 1 (primary JSON-v1) -> 1 item, healthy, 1 automatic suggestion.
	var pollRes struct {
		NewItems int `json:"newItems"`
	}
	admin.call("POST", "/api/sources/"+createdSrc.ID+"/poll", nil, 200, &pollRes)
	if pollRes.NewItems != 1 {
		t.Fatalf("poll 1 newItems = %d, want 1", pollRes.NewItems)
	}

	// 4. Poll 2 (primary 500 -> RSS-2.0 fallback) -> 1 deduplicated, 1 new item, degraded health.
	primaryFail.Store(true)
	admin.call("POST", "/api/sources/"+createdSrc.ID+"/poll", nil, 200, &pollRes)
	if pollRes.NewItems != 1 {
		t.Fatalf("poll 2 (fallback) newItems = %d, want 1", pollRes.NewItems)
	}
	if fallbackSawAuth.Load() {
		t.Fatal("Bearer token leaked to RSS fallback")
	}
	var srcDetail struct {
		SyncHealth *struct {
			Status             string `json:"status"`
			UsingFallback      bool   `json:"usingFallback"`
			TotalFallbackSyncs int    `json:"totalFallbackSyncs"`
			TotalDeduplicated  int    `json:"totalDeduplicated"`
		} `json:"syncHealth"`
	}
	admin.call("GET", "/api/sources/"+createdSrc.ID, nil, 200, &srcDetail)
	if srcDetail.SyncHealth == nil || srcDetail.SyncHealth.Status != "degraded" || !srcDetail.SyncHealth.UsingFallback ||
		srcDetail.SyncHealth.TotalFallbackSyncs != 1 || srcDetail.SyncHealth.TotalDeduplicated < 1 {
		t.Fatalf("syncHealth after fallback = %+v", srcDetail.SyncHealth)
	}

	// 5. Accept automatic campaign suggestion -> creates campaign.
	var suggestions []struct {
		ID         string `json:"id"`
		TemplateID string `json:"templateId"`
	}
	admin.call("GET", "/api/campaigns/suggestions", nil, 200, &suggestions)
	if len(suggestions) != 2 {
		t.Fatalf("pending suggestions = %d, want 2", len(suggestions))
	}
	var accepted struct {
		Campaign struct {
			ID   string `json:"id"`
			Slug string `json:"slug"`
		} `json:"campaign"`
	}
	admin.call("POST", "/api/campaigns/suggestions/"+suggestions[0].ID+"/accept", nil, 201, &accepted)
	if accepted.Campaign.ID == "" || accepted.Campaign.Slug == "" {
		t.Fatalf("accepted campaign = %+v", accepted)
	}

	// 6. Create idea tied to the campaign, wait for draft, attach Media metadata, approve & publish.
	admin.call("POST", "/api/ideas", map[string]any{
		"title":      "Zenit-Hosting Launch",
		"angle":      "Neue Ryzen-Nodes",
		"campaignId": accepted.Campaign.ID,
		"targetUrl":  "https://zenit-hosting.de/news/mc-launch",
		"platforms":  []string{"discord"},
	}, 201, nil)

	var draft struct {
		ID      string `json:"id"`
		Version int    `json:"version"`
		Status  string `json:"status"`
	}
	waitFor(t, "draft in review", 60*time.Second, func() bool {
		var list []struct {
			ID      string `json:"id"`
			Version int    `json:"version"`
			Status  string `json:"status"`
		}
		admin.call("GET", "/api/drafts?status=IN_REVIEW&platform=discord", nil, 200, &list)
		if len(list) > 0 {
			draft = list[0]
			return true
		}
		return false
	})
	admin.call("PATCH", "/api/drafts/"+draft.ID, map[string]any{
		"version": draft.Version,
		"media":   []map[string]string{{"type": "image", "assetId": "banner-ryzen-01", "alt": "Zenit-Hosting Banner"}},
	}, 200, &draft)
	admin.call("POST", "/api/drafts/"+draft.ID+"/approve", map[string]string{"comment": "Freigegeben"}, 200, nil)
	admin.call("POST", "/api/drafts/"+draft.ID+"/schedule", map[string]any{"plannedAt": time.Now().UTC().Format(time.RFC3339)}, 200, nil)

	waitFor(t, "webhook publish", 60*time.Second, func() bool { return len(hook.received()) == 1 })

	// 7. Verify Prometheus /metrics includes feed sync health & counters.
	code, raw := admin.do("GET", "/metrics", nil, false)
	if code != 200 || !bytes.Contains(raw, []byte("zenitcast_feed_sync_total")) || !bytes.Contains(raw, []byte("zenitcast_feed_sync_healthy")) {
		t.Fatalf("/metrics missing feed sync metrics: status=%d", code)
	}
}

func testLoginSession(t *testing.T, in *instance, admin *client) {
	t.Helper()
	var started struct {
		SessionID string `json:"sessionId"`
	}
	waitFor(t, "worker heartbeat", 30*time.Second, func() bool {
		code, raw := admin.do("POST", "/api/llm/adapters/fake/login", nil, true)
		if code == 503 {
			return false
		}
		if code != 200 {
			t.Fatalf("login session: %d %s", code, raw)
		}
		return json.Unmarshal(raw, &started) == nil
	})
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	wsURL := "ws" + strings.TrimPrefix(in.base, "http") + "/api/ws/sessions/" + started.SessionID
	hdr := http.Header{}
	u, _ := url.Parse(in.base)
	for _, c := range admin.http.Jar.Cookies(u) {
		hdr.Add("Cookie", c.Name+"="+c.Value)
	}
	conn, _, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{HTTPHeader: hdr})
	if err != nil {
		t.Fatalf("websocket dial: %v", err)
	}
	defer conn.CloseNow()
	var output strings.Builder
	sent := false
	for {
		var ev struct {
			Type string `json:"type"`
			Text string `json:"text"`
			Code int    `json:"code"`
		}
		if err := wsjson.Read(ctx, conn, &ev); err != nil {
			t.Fatalf("websocket read (output so far %q): %v", output.String(), err)
		}
		if ev.Type == "output" {
			output.WriteString(ev.Text)
			if !sent && strings.Contains(output.String(), "Code:") {
				if err := wsjson.Write(ctx, conn, map[string]string{"type": "input", "text": "abc123"}); err != nil {
					t.Fatal(err)
				}
				sent = true
			}
		}
		if ev.Type == "exit" {
			if ev.Code != 3 || !strings.Contains(output.String(), "Danke abc123") {
				t.Fatalf("session exit %d, output %q", ev.Code, output.String())
			}
			return
		}
	}
}
