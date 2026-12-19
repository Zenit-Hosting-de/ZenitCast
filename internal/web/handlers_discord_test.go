package web

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish/discord"
)

type fakeDiscordAPI struct {
	srv         *httptest.Server
	failAuth    bool
	lastMsgBody map[string]any
	lastSyncURI string
	lastMethod  string
}

func newFakeDiscordAPI(t *testing.T, expectedToken string) *fakeDiscordAPI {
	t.Helper()
	f := &fakeDiscordAPI{}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Header.Get("Authorization") != "Bot "+expectedToken || f.failAuth {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"message":"401: Unauthorized ` + expectedToken + `"}`))
			return
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/users/@me":
			_, _ = w.Write([]byte(`{"id":"999999999999999999","username":"ZenitBot","global_name":"Zenit Cast Bot","avatar":"abc123"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/users/@me/guilds":
			_, _ = w.Write([]byte(`[{"id":"111111111111111111","name":"Zenit Guild","icon":"icon1","owner":true,"permissions":"8"}]`))
		case r.Method == http.MethodGet && r.URL.Path == "/guilds/111111111111111111/channels":
			_, _ = w.Write([]byte(`[
				{"id":"200000000000000001","guild_id":"111111111111111111","name":"Ankündigungen","type":4},
				{"id":"200000000000000002","guild_id":"111111111111111111","name":"news","parent_id":"200000000000000001","topic":"News","type":5},
				{"id":"200000000000000003","guild_id":"111111111111111111","name":"forum-feed","type":15,"available_tags":[{"id":"3001","name":"Release","emoji_name":"🚀"},{"id":"3002","name":"Dev","emoji_id":"4002"}]}
			]`))
		case r.Method == http.MethodGet && r.URL.Path == "/guilds/111111111111111111/roles":
			_, _ = w.Write([]byte(`[{"id":"111111111111111111","name":"@everyone","permissions":"8"}]`))
		case r.Method == http.MethodGet && r.URL.Path == "/guilds/111111111111111111/members/999999999999999999":
			_, _ = w.Write([]byte(`{"roles":[]}`))
		case r.Method == http.MethodPut && strings.HasPrefix(r.URL.Path, "/applications/") && strings.HasSuffix(r.URL.Path, "/commands"):
			f.lastSyncURI = r.URL.Path
			f.lastMethod = r.Method
			_, _ = w.Write([]byte(`[{"id":"5001","name":"zenitcast"}]`))
		case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/channels/") && strings.HasSuffix(r.URL.Path, "/messages"):
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			f.lastMsgBody = body
			_, _ = w.Write([]byte(`{"id":"777777777777777777","channel_id":"200000000000000002"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/channels/200000000000000002":
			_, _ = w.Write([]byte(`{"id":"200000000000000002","guild_id":"111111111111111111","name":"news","type":5}`))
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"message":"not found"}`))
		}
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func newDiscordTestEnv(t *testing.T, botToken string) (*testEnv, *fakeDiscordAPI, ed25519.PublicKey, ed25519.PrivateKey) {
	t.Helper()
	e := newEnv(t)
	api := newFakeDiscordAPI(t, botToken)
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	e.srv.opts.DiscordAPIBaseURL = api.srv.URL
	e.srv.opts.AllowAnyDiscordHost = true
	e.srv.opts.AllowAnyWebhookHost = true
	e.srv.opts.DiscordBot = NewDiscordBotService(DiscordBotServiceDeps{
		Store:     e.st,
		Vault:     e.vault,
		Settings:  e.srv.opts.Settings,
		Review:    e.srv.review,
		Audit:     e.srv.opts.Audit,
		PublicURL: e.ts.URL,
		BaseURL:   api.srv.URL,
		AllowAny:  true,
	})
	if err := e.srv.opts.Registry.Register(discord.New(discord.Options{
		APIBaseURL:     api.srv.URL,
		AllowAnyHost:   true,
		GlobalBotToken: e.vault.GlobalBotToken,
	})); err != nil {
		t.Fatal(err)
	}
	return e, api, pub, priv
}

func TestDiscordBotRBACAndNoSecrets(t *testing.T) {
	const token = "super-secret-discord-bot-token-12345"
	e, _, pub, _ := newDiscordTestEnv(t, token)
	pubHex := hex.EncodeToString(pub)
	edCookie, edCSRF, _ := e.loginAs("editor1", domain.RoleEditor)

	// Unauthenticated -> 401 on status and admin endpoints.
	if c, _, _ := e.reqAs("", "", "GET", "/api/discord/bot/status", nil, false); c != http.StatusUnauthorized {
		t.Fatalf("unauth status: got %d", c)
	}
	adminRoutes := []struct{ method, path string }{
		{"PUT", "/api/discord/bot/config"},
		{"DELETE", "/api/discord/bot/config"},
		{"POST", "/api/discord/bot/test"},
		{"GET", "/api/discord/bot/guilds"},
		{"GET", "/api/discord/bot/guilds/111111111111111111/channels"},
		{"POST", "/api/discord/bot/connect-channels"},
		{"POST", "/api/discord/bot/commands/sync"},
		{"POST", "/api/discord/bot/channels/200000000000000002/test-message"},
	}
	for _, rt := range adminRoutes {
		if c, _, _ := e.reqAs("", "", rt.method, rt.path, nil, false); c != http.StatusUnauthorized {
			t.Fatalf("unauth %s %s: got %d", rt.method, rt.path, c)
		}
		if c, _, _ := e.reqAs(edCookie, edCSRF, rt.method, rt.path, nil, true); c != http.StatusForbidden {
			t.Fatalf("editor %s %s: got %d", rt.method, rt.path, c)
		}
	}

	// Admin configures bot.
	c, raw, _ := e.req("PUT", "/api/discord/bot/config", map[string]any{
		"applicationId": "999999999999999999",
		"botToken":      token,
		"publicKey":     pubHex,
	}, true)
	if c != http.StatusOK {
		t.Fatalf("PUT config: %d %s", c, raw)
	}
	if bytes.Contains(raw, []byte(token)) || bytes.Contains(raw, []byte(pubHex)) {
		t.Fatalf("PUT config leaks secret: %s", raw)
	}

	// Editor can GET status, without secrets.
	c, raw, _ = e.reqAs(edCookie, edCSRF, "GET", "/api/discord/bot/status", nil, false)
	if c != http.StatusOK {
		t.Fatalf("editor status: %d %s", c, raw)
	}
	if bytes.Contains(raw, []byte(token)) || bytes.Contains(raw, []byte(pubHex)) ||
		bytes.Contains(raw, []byte(`"botToken"`)) || bytes.Contains(raw, []byte(`"publicKey"`)) {
		t.Fatalf("editor status leaks secret: %s", raw)
	}
	var status discordBotStatusDTO
	if err := json.Unmarshal(raw, &status); err != nil {
		t.Fatal(err)
	}
	if !status.Configured || !status.InteractionsConfigured || status.BotUser == nil || status.BotUser.Username != "ZenitBot" {
		t.Fatalf("unexpected status: %+v", status)
	}
}

func TestDiscordBotConfigLifecycleAndValidation(t *testing.T) {
	const token = "secret-bot-token-lifecycle-999"
	e, api, pub, _ := newDiscordTestEnv(t, token)
	pubHex := hex.EncodeToString(pub)
	ctx := context.Background()

	// Validation errors -> 422.
	cases := []struct {
		name string
		body map[string]any
		want string
	}{
		{"invalid appId", map[string]any{"applicationId": "not-digits", "botToken": token}, "applicationId"},
		{"missing token on create", map[string]any{"applicationId": "123456789012345678"}, "botToken"},
		{"invalid publicKey", map[string]any{"applicationId": "123456789012345678", "botToken": token, "publicKey": "abcd"}, "publicKey"},
		{"invalid color", map[string]any{"applicationId": "123456789012345678", "botToken": token, "defaultEmbedColor": "blue"}, "defaultEmbedColor"},
		{"invalid reviewGuildId", map[string]any{"applicationId": "123456789012345678", "botToken": token, "reviewGuildId": "abc"}, "reviewGuildId"},
		{"invalid reviewChannelId", map[string]any{"applicationId": "123456789012345678", "botToken": token, "reviewChannelId": "xyz"}, "reviewChannelId"},
		{"invalid roleId", map[string]any{"applicationId": "123456789012345678", "botToken": token, "allowedDiscordRoleIds": []string{"123", "bad"}}, "allowedDiscordRoleIds"},
		{"invalid userId", map[string]any{"applicationId": "123456789012345678", "botToken": token, "allowedDiscordUserIds": []string{"bad"}}, "allowedDiscordUserIds"},
	}
	for _, tc := range cases {
		c, raw, _ := e.req("PUT", "/api/discord/bot/config", tc.body, true)
		if c != http.StatusUnprocessableEntity || !bytes.Contains(raw, []byte(tc.want)) {
			t.Fatalf("%s: expected 422 (%s), got %d %s", tc.name, tc.want, c, raw)
		}
	}

	// Create valid config.
	c, raw, _ := e.req("PUT", "/api/discord/bot/config", map[string]any{
		"applicationId":         "999999999999999999",
		"botToken":              token,
		"publicKey":             pubHex,
		"reviewGuildId":         "111111111111111111",
		"reviewChannelId":       "200000000000000002",
		"allowedDiscordRoleIds": []string{"333333333333333333"},
		"allowedDiscordUserIds": []string{"444444444444444444"},
		"defaultEmbedColor":     "5865f2",
		"allowEveryoneMentions": true,
	}, true)
	if c != http.StatusOK {
		t.Fatalf("PUT create: %d %s", c, raw)
	}
	var status discordBotStatusDTO
	_ = json.Unmarshal(raw, &status)
	if !status.Configured || !status.InteractionsConfigured || status.DefaultEmbedColor != "#5865F2" ||
		status.GuildCount == nil || *status.GuildCount != 1 || status.BotUser == nil || status.InviteURL == "" {
		t.Fatalf("unexpected create status: %+v", status)
	}

	// Write-only update preserves token and publicKey.
	c, raw, _ = e.req("PUT", "/api/discord/bot/config", map[string]any{
		"applicationId":         "999999999999999999",
		"defaultEmbedColor":     "#112233",
		"allowEveryoneMentions": false,
	}, true)
	if c != http.StatusOK {
		t.Fatalf("PUT update: %d %s", c, raw)
	}
	stored, err := e.vault.LoadDiscordBot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if stored.BotToken != token || stored.PublicKey != pubHex || stored.DefaultEmbedColor != "#112233" {
		t.Fatalf("secret preservation failed: got color=%q hasToken=%v hasPub=%v", stored.DefaultEmbedColor, stored.BotToken == token, stored.PublicKey == pubHex)
	}

	// Audit log contains no secrets.
	entries := e.auditRows(auditActionDiscordBotConfig)
	if len(entries) < 2 {
		t.Fatalf("expected audit entries: %+v", entries)
	}
	for _, ae := range entries {
		if bytes.Contains(ae.Details, []byte(token)) || bytes.Contains(ae.Details, []byte(pubHex)) {
			t.Fatalf("audit entry leaks secret: %s", ae.Details)
		}
	}

	// Test endpoint success and auth-failure without leaking token.
	c, raw, _ = e.req("POST", "/api/discord/bot/test", nil, true)
	if c != http.StatusOK || !bytes.Contains(raw, []byte(`"ok":true`)) || !bytes.Contains(raw, []byte(`"guildCount":1`)) {
		t.Fatalf("test ok: %d %s", c, raw)
	}
	api.failAuth = true
	c, raw, _ = e.req("POST", "/api/discord/bot/test", nil, true)
	api.failAuth = false
	if c != http.StatusOK || !bytes.Contains(raw, []byte(`"ok":false`)) || bytes.Contains(raw, []byte(token)) {
		t.Fatalf("test fail: %d %s", c, raw)
	}

	// Delete config -> 204.
	c, raw, _ = e.req("DELETE", "/api/discord/bot/config", nil, true)
	if c != http.StatusNoContent {
		t.Fatalf("DELETE config: %d %s", c, raw)
	}
	c, raw, _ = e.req("GET", "/api/discord/bot/status", nil, false)
	if c != http.StatusOK || !bytes.Contains(raw, []byte(`"configured":false`)) {
		t.Fatalf("status after delete: %d %s", c, raw)
	}
}

func TestDiscordBotGuildsChannelsConnectSyncAndTestMessage(t *testing.T) {
	const token = "secret-bot-token-ops-777"
	e, api, pub, _ := newDiscordTestEnv(t, token)
	pubHex := hex.EncodeToString(pub)
	ctx := context.Background()

	c, raw, _ := e.req("PUT", "/api/discord/bot/config", map[string]any{
		"applicationId": "999999999999999999",
		"botToken":      token,
		"publicKey":     pubHex,
	}, true)
	if c != http.StatusOK {
		t.Fatalf("PUT config: %d %s", c, raw)
	}

	// List guilds.
	c, raw, _ = e.req("GET", "/api/discord/bot/guilds", nil, false)
	if c != http.StatusOK || !bytes.Contains(raw, []byte("Zenit Guild")) {
		t.Fatalf("guilds: %d %s", c, raw)
	}

	// List channels with permissions and forum tags.
	c, raw, _ = e.req("GET", "/api/discord/bot/guilds/111111111111111111/channels", nil, false)
	if c != http.StatusOK {
		t.Fatalf("channels: %d %s", c, raw)
	}
	var chResp struct {
		Channels []discordChannelDTO `json:"channels"`
	}
	if err := json.Unmarshal(raw, &chResp); err != nil {
		t.Fatal(err)
	}
	if len(chResp.Channels) != 2 {
		t.Fatalf("expected 2 publishable channels, got %d: %s", len(chResp.Channels), raw)
	}
	var foundForum bool
	for _, ch := range chResp.Channels {
		if ch.Type == "announcement" && (!ch.CanSend || !ch.CanCrosspost || ch.ParentName != "Ankündigungen") {
			t.Fatalf("unexpected announcement channel: %+v", ch)
		}
		if ch.Type == "forum" {
			foundForum = true
			if len(ch.AvailableTags) != 2 || ch.AvailableTags[0].Emoji != "🚀" || ch.AvailableTags[1].Emoji != "4002" {
				t.Fatalf("unexpected forum tags: %+v", ch.AvailableTags)
			}
		}
	}
	if !foundForum {
		t.Fatalf("forum channel missing: %+v", chResp.Channels)
	}

	// Connect 2 channels.
	c, raw, _ = e.req("POST", "/api/discord/bot/connect-channels", map[string]any{
		"guildId":   "111111111111111111",
		"guildName": "Zenit Guild",
		"channels": []map[string]any{
			{"channelId": "200000000000000002", "channelName": "news", "channelType": "announcement", "autoCrosspost": true},
			{"channelId": "200000000000000003", "channelName": "forum-feed", "channelType": "forum", "forumTagIds": []string{"3001"}},
		},
	}, true)
	if c != http.StatusCreated {
		t.Fatalf("connect channels: %d %s", c, raw)
	}
	var connResp struct {
		Accounts []domain.PlatformAccount   `json:"accounts"`
		Skipped  []discordSkippedChannelDTO `json:"skipped"`
	}
	if err := json.Unmarshal(raw, &connResp); err != nil {
		t.Fatal(err)
	}
	if len(connResp.Accounts) != 2 || len(connResp.Skipped) != 0 {
		t.Fatalf("unexpected connect result: %+v", connResp)
	}
	for _, acc := range connResp.Accounts {
		rawCreds, err := e.vault.Credentials(&acc)
		if err != nil {
			t.Fatal(err)
		}
		var dc discord.Credentials
		if err := json.Unmarshal(rawCreds, &dc); err != nil || dc.Mode != discord.ModeBot || !dc.UseGlobalBot {
			t.Fatalf("bad bot account creds: %s", rawCreds)
		}
	}

	// Reconnect with one duplicate and one new channel -> skip duplicate.
	c, raw, _ = e.req("POST", "/api/discord/bot/connect-channels", map[string]any{
		"guildId":   "111111111111111111",
		"guildName": "Zenit Guild",
		"channels": []map[string]any{
			{"channelId": "200000000000000002", "channelName": "news", "channelType": "announcement"},
		},
	}, true)
	if c != http.StatusCreated {
		t.Fatalf("connect dup: %d %s", c, raw)
	}
	_ = json.Unmarshal(raw, &connResp)
	if len(connResp.Accounts) != 0 || len(connResp.Skipped) != 1 || connResp.Skipped[0].ChannelID != "200000000000000002" {
		t.Fatalf("expected 1 skipped duplicate: %+v", connResp)
	}

	// Sync commands (global with empty body).
	c, raw, _ = e.req("POST", "/api/discord/bot/commands/sync", nil, true)
	if c != http.StatusOK || !bytes.Contains(raw, []byte(`"scope":"global"`)) || !bytes.Contains(raw, []byte(`"commandCount":1`)) {
		t.Fatalf("sync global: %d %s", c, raw)
	}
	if api.lastSyncURI != "/applications/999999999999999999/commands" {
		t.Fatalf("unexpected sync URI: %s", api.lastSyncURI)
	}
	// Sync commands (guild).
	c, raw, _ = e.req("POST", "/api/discord/bot/commands/sync", map[string]any{"guildId": "111111111111111111"}, true)
	if c != http.StatusOK || !bytes.Contains(raw, []byte(`"scope":"guild"`)) {
		t.Fatalf("sync guild: %d %s", c, raw)
	}
	if stored, _ := e.vault.LoadDiscordBot(ctx); stored.CommandsSyncedAt == "" {
		t.Fatal("expected commandsSyncedAt to be stored")
	}

	// Test message.
	c, raw, _ = e.req("POST", "/api/discord/bot/channels/200000000000000002/test-message", nil, true)
	if c != http.StatusOK {
		t.Fatalf("test message: %d %s", c, raw)
	}
	if !bytes.Contains(raw, []byte("https://discord.com/channels/111111111111111111/200000000000000002/777777777777777777")) {
		t.Fatalf("missing message url: %s", raw)
	}
	if am, ok := api.lastMsgBody["allowed_mentions"].(map[string]any); !ok || len(am["parse"].([]any)) != 0 {
		t.Fatalf("expected empty allowed_mentions.parse, got %#v", api.lastMsgBody["allowed_mentions"])
	}
}

func TestDiscordInteractionsEndpoint(t *testing.T) {
	const token = "secret-bot-token-ix-555"
	e, _, pub, priv := newDiscordTestEnv(t, token)
	pubHex := hex.EncodeToString(pub)

	c, raw, _ := e.req("PUT", "/api/discord/bot/config", map[string]any{
		"applicationId": "999999999999999999",
		"botToken":      token,
		"publicKey":     pubHex,
	}, true)
	if c != http.StatusOK {
		t.Fatalf("PUT config: %d %s", c, raw)
	}

	sendSigned := func(cookie, sigHex, ts string, body []byte) (int, []byte) {
		req, _ := http.NewRequest(http.MethodPost, e.ts.URL+"/api/discord/interactions", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Signature-Ed25519", sigHex)
		req.Header.Set("X-Signature-Timestamp", ts)
		if cookie != "" {
			req.AddCookie(&http.Cookie{Name: "zc_session", Value: cookie})
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		out, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, out
	}

	pingBody := []byte(`{"type":1}`)
	nowTS := strconv.FormatInt(time.Now().Unix(), 10)
	validSig := hex.EncodeToString(ed25519.Sign(priv, append([]byte(nowTS), pingBody...)))

	// Valid signature without auth or CSRF -> 200 PONG.
	c, raw = sendSigned("", validSig, nowTS, pingBody)
	if c != http.StatusOK || !bytes.Contains(raw, []byte(`"type":1`)) {
		t.Fatalf("valid ping: %d %s", c, raw)
	}
	// CSRF-exempt even when a session cookie is present without CSRF token.
	c, raw = sendSigned(e.cookie, validSig, nowTS, pingBody)
	if c != http.StatusOK || !bytes.Contains(raw, []byte(`"type":1`)) {
		t.Fatalf("valid ping with cookie (csrf-exempt): %d %s", c, raw)
	}
	// Invalid signature -> 401.
	c, raw = sendSigned("", strings.Repeat("00", ed25519.SignatureSize), nowTS, pingBody)
	if c != http.StatusUnauthorized {
		t.Fatalf("invalid sig: %d %s", c, raw)
	}
	// Stale timestamp -> 401.
	staleTS := strconv.FormatInt(time.Now().Add(-10*time.Minute).Unix(), 10)
	staleSig := hex.EncodeToString(ed25519.Sign(priv, append([]byte(staleTS), pingBody...)))
	c, raw = sendSigned("", staleSig, staleTS, pingBody)
	if c != http.StatusUnauthorized {
		t.Fatalf("stale ts: %d %s", c, raw)
	}
}

func TestDiscordCreateAccountDualMode(t *testing.T) {
	const token = "secret-bot-token-acc-333"
	e, _, pub, _ := newDiscordTestEnv(t, token)
	pubHex := hex.EncodeToString(pub)

	// Webhook mode unchanged.
	c, raw, _ := e.req("POST", "/api/accounts", map[string]any{
		"platform":    "discord",
		"displayName": "Legacy Hook",
		"credentials": map[string]any{"webhookUrl": "http://127.0.0.1:9999/api/webhooks/1/abc"},
	}, true)
	if c != http.StatusCreated {
		t.Fatalf("webhook create: %d %s", c, raw)
	}

	// Bot mode without global bot and without botToken -> 422.
	c, raw, _ = e.req("POST", "/api/accounts", map[string]any{
		"platform":    "discord",
		"displayName": "No Global Bot",
		"settings":    map[string]any{"guildId": "111111111111111111", "channelId": "200000000000000002"},
		"credentials": map[string]any{"mode": "bot", "useGlobalBot": true},
	}, true)
	if c != http.StatusUnprocessableEntity || !bytes.Contains(raw, []byte("credentials.botToken")) {
		t.Fatalf("bot mode without global bot: %d %s", c, raw)
	}

	// Bot mode with invalid snowflake -> 422.
	c, raw, _ = e.req("POST", "/api/accounts", map[string]any{
		"platform":    "discord",
		"displayName": "Bad Snowflake",
		"settings":    map[string]any{"guildId": "bad", "channelId": "200000000000000002"},
		"credentials": map[string]any{"mode": "bot", "botToken": token},
	}, true)
	if c != http.StatusUnprocessableEntity || !bytes.Contains(raw, []byte("settings.guildId")) {
		t.Fatalf("bot mode bad guildId: %d %s", c, raw)
	}

	// Configure global bot -> bot mode with useGlobalBot succeeds.
	c, raw, _ = e.req("PUT", "/api/discord/bot/config", map[string]any{
		"applicationId": "999999999999999999",
		"botToken":      token,
		"publicKey":     pubHex,
	}, true)
	if c != http.StatusOK {
		t.Fatalf("PUT config: %d %s", c, raw)
	}
	c, raw, _ = e.req("POST", "/api/accounts", map[string]any{
		"platform":    "discord",
		"displayName": "Bot Channel",
		"settings":    map[string]any{"guildId": "111111111111111111", "channelId": "200000000000000002", "channelType": "announcement"},
		"credentials": map[string]any{"mode": "bot", "useGlobalBot": true},
	}, true)
	if c != http.StatusCreated {
		t.Fatalf("bot mode with global bot: %d %s", c, raw)
	}
}
