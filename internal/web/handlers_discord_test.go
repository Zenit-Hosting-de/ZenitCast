package web

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/discordbot"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish/discord"
)

type fakeDiscordAPI struct {
	srv             *httptest.Server
	mu              sync.Mutex
	failAuth        bool
	lastMsgBody     map[string]any
	lastSyncURI     string
	lastMethod      string
	lastDeletedPath string
	msgPosted       chan map[string]any
}

func newFakeDiscordAPI(t *testing.T, expectedToken string) *fakeDiscordAPI {
	t.Helper()
	f := &fakeDiscordAPI{
		msgPosted: make(chan map[string]any, 4),
	}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		f.mu.Lock()
		failAuth := f.failAuth
		f.mu.Unlock()
		if r.Header.Get("Authorization") != "Bot "+expectedToken || failAuth {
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
			f.mu.Lock()
			f.lastSyncURI = r.URL.Path
			f.lastMethod = r.Method
			f.mu.Unlock()
			_, _ = w.Write([]byte(`[{"id":"5001","name":"zenitcast"}]`))
		case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/channels/") && strings.HasSuffix(r.URL.Path, "/messages"):
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			f.mu.Lock()
			f.lastMsgBody = body
			f.mu.Unlock()
			select {
			case f.msgPosted <- body:
			default:
			}
			_, _ = w.Write([]byte(`{"id":"777777777777777777","channel_id":"200000000000000002"}`))
		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/channels/") && strings.Contains(r.URL.Path, "/messages/"):
			f.mu.Lock()
			f.lastDeletedPath = r.URL.Path
			f.mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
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
		{"DELETE", "/api/discord/bot/channels/200000000000000002/messages/777777777777777777"},
		{"POST", "/api/discord/bot/review/test"},
		{"PATCH", "/api/discord/bot/accounts/00000000-0000-0000-0000-000000000001"},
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
	api.mu.Lock()
	api.failAuth = true
	api.mu.Unlock()
	c, raw, _ = e.req("POST", "/api/discord/bot/test", nil, true)
	api.mu.Lock()
	api.failAuth = false
	api.mu.Unlock()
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
	if !bytes.Contains(raw, []byte(`"missingPermissions":[]`)) {
		t.Fatalf("expected missingPermissions serialized as empty array [], got: %s", raw)
	}
	var foundForum bool
	for _, ch := range chResp.Channels {
		if ch.MissingPermissions == nil {
			t.Fatalf("expected non-nil MissingPermissions slice for channel %s", ch.ID)
		}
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
		storedAcc, err := e.st.GetPlatformAccount(ctx, acc.ID)
		if err != nil {
			t.Fatal(err)
		}
		rawCreds, err := e.vault.Credentials(storedAcc)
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
	var dupResp struct {
		Accounts []domain.PlatformAccount   `json:"accounts"`
		Skipped  []discordSkippedChannelDTO `json:"skipped"`
	}
	if err := json.Unmarshal(raw, &dupResp); err != nil {
		t.Fatal(err)
	}
	if len(dupResp.Accounts) != 0 || len(dupResp.Skipped) != 1 || dupResp.Skipped[0].ChannelID != "200000000000000002" {
		t.Fatalf("expected 1 skipped duplicate: %+v", dupResp)
	}

	// Sync commands (global with empty body).
	c, raw, _ = e.req("POST", "/api/discord/bot/commands/sync", nil, true)
	if c != http.StatusOK || !bytes.Contains(raw, []byte(`"scope":"global"`)) || !bytes.Contains(raw, []byte(`"commandCount":1`)) {
		t.Fatalf("sync global: %d %s", c, raw)
	}
	api.mu.Lock()
	lastSyncURI := api.lastSyncURI
	api.mu.Unlock()
	if lastSyncURI != "/applications/999999999999999999/commands" {
		t.Fatalf("unexpected sync URI: %s", lastSyncURI)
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
	api.mu.Lock()
	lastMsgBody := api.lastMsgBody
	api.mu.Unlock()
	if am, ok := lastMsgBody["allowed_mentions"].(map[string]any); !ok || len(am["parse"].([]any)) != 0 {
		t.Fatalf("expected empty allowed_mentions.parse, got %#v", lastMsgBody["allowed_mentions"])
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

func TestSubmitDraftTriggersDiscordReviewNotification(t *testing.T) {
	const token = "secret-bot-token-notify-101"
	e, api, pub, _ := newDiscordTestEnv(t, token)
	pubHex := hex.EncodeToString(pub)
	edCookie, edCSRF, _ := e.loginAs("editor-notify", domain.RoleEditor)

	c, raw, _ := e.req("PUT", "/api/discord/bot/config", map[string]any{
		"applicationId":     "999999999999999999",
		"botToken":          token,
		"publicKey":         pubHex,
		"reviewGuildId":     "111111111111111111",
		"reviewChannelId":   "200000000000000002",
		"defaultEmbedColor": "#112233",
	}, true)
	if c != http.StatusOK {
		t.Fatalf("PUT config: %d %s", c, raw)
	}

	d := e.newDraft("discord")
	c, raw, _ = e.reqAs(edCookie, edCSRF, "POST", "/api/drafts/"+d.ID.String()+"/submit", nil, true)
	if c != http.StatusOK {
		t.Fatalf("submit draft: %d %s", c, raw)
	}

	var body map[string]any
	select {
	case body = <-api.msgPosted:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for Discord review notification")
	}
	e.srv.waitBackground()

	wantStudioURL := e.ts.URL + "/review/" + d.ID.String()
	embeds, ok := body["embeds"].([]any)
	if !ok || len(embeds) != 1 {
		t.Fatalf("expected 1 embed, got %#v", body["embeds"])
	}
	embed := embeds[0].(map[string]any)
	if embed["title"] != "Idee" || embed["description"] != "Hallo Welt" || embed["url"] != wantStudioURL {
		t.Fatalf("unexpected embed: %#v", embed)
	}
	rows, ok := body["components"].([]any)
	if !ok || len(rows) != 1 {
		t.Fatalf("expected 1 action row, got %#v", body["components"])
	}
	buttons := rows[0].(map[string]any)["components"].([]any)
	if len(buttons) != 3 {
		t.Fatalf("expected 3 buttons, got %d: %#v", len(buttons), buttons)
	}
	if b0 := buttons[0].(map[string]any); b0["custom_id"] != "zc_review:approve:"+d.ID.String() {
		t.Fatalf("unexpected approve button: %#v", b0)
	}
	if b1 := buttons[1].(map[string]any); b1["custom_id"] != "zc_review:reject:"+d.ID.String() {
		t.Fatalf("unexpected reject button: %#v", b1)
	}
	if b2 := buttons[2].(map[string]any); b2["url"] != wantStudioURL || int(b2["style"].(float64)) != 5 {
		t.Fatalf("unexpected studio link button: %#v", b2)
	}
	if am, ok := body["allowed_mentions"].(map[string]any); !ok || len(am["parse"].([]any)) != 0 {
		t.Fatalf("expected empty allowed_mentions.parse, got %#v", body["allowed_mentions"])
	}
}

func TestDiscordReviewTestAndDeleteMessage(t *testing.T) {
	const token = "secret-bot-token-review-test-202"
	e, api, pub, _ := newDiscordTestEnv(t, token)
	pubHex := hex.EncodeToString(pub)
	edCookie, edCSRF, _ := e.loginAs("editor-rt", domain.RoleEditor)

	// Missing reviewChannelId -> 422.
	c, raw, _ := e.req("PUT", "/api/discord/bot/config", map[string]any{
		"applicationId": "999999999999999999",
		"botToken":      token,
		"publicKey":     pubHex,
	}, true)
	if c != http.StatusOK {
		t.Fatalf("PUT config without reviewChannelId: %d %s", c, raw)
	}
	c, raw, _ = e.req("POST", "/api/discord/bot/review/test", nil, true)
	if c != http.StatusUnprocessableEntity || !bytes.Contains(raw, []byte("reviewChannelId")) {
		t.Fatalf("review test missing channel: expected 422, got %d %s", c, raw)
	}

	// Configure reviewChannelId and reviewGuildId.
	c, raw, _ = e.req("PUT", "/api/discord/bot/config", map[string]any{
		"applicationId":     "999999999999999999",
		"botToken":          token,
		"publicKey":         pubHex,
		"reviewGuildId":     "111111111111111111",
		"reviewChannelId":   "200000000000000002",
		"defaultEmbedColor": "#223344",
	}, true)
	if c != http.StatusOK {
		t.Fatalf("PUT config with reviewChannelId: %d %s", c, raw)
	}

	// Editor -> 403.
	if c, _, _ := e.reqAs(edCookie, edCSRF, "POST", "/api/discord/bot/review/test", nil, true); c != http.StatusForbidden {
		t.Fatalf("editor review test: got %d", c)
	}
	if c, _, _ := e.reqAs(edCookie, edCSRF, "DELETE", "/api/discord/bot/channels/200000000000000002/messages/777777777777777777", nil, true); c != http.StatusForbidden {
		t.Fatalf("editor delete message: got %d", c)
	}

	// Review test happy path -> 200.
	c, raw, _ = e.req("POST", "/api/discord/bot/review/test", nil, true)
	if c != http.StatusOK {
		t.Fatalf("review test ok: %d %s", c, raw)
	}
	if bytes.Contains(raw, []byte(token)) {
		t.Fatalf("review test leaks token: %s", raw)
	}
	var res discordChannelTestResultDTO
	if err := json.Unmarshal(raw, &res); err != nil {
		t.Fatal(err)
	}
	if !res.OK || res.MessageID != "777777777777777777" ||
		res.URL != "https://discord.com/channels/111111111111111111/200000000000000002/777777777777777777" {
		t.Fatalf("unexpected review test result: %+v", res)
	}
	api.mu.Lock()
	body := api.lastMsgBody
	api.mu.Unlock()
	if am, ok := body["allowed_mentions"].(map[string]any); !ok || len(am["parse"].([]any)) != 0 {
		t.Fatalf("expected empty allowed_mentions.parse, got %#v", body["allowed_mentions"])
	}
	embeds := body["embeds"].([]any)
	embed := embeds[0].(map[string]any)
	if embed["timestamp"] == "" || embed["title"] != "Test-Review-Karte" {
		t.Fatalf("unexpected review test embed: %#v", embed)
	}
	rows := body["components"].([]any)
	buttons := rows[0].(map[string]any)["components"].([]any)
	if len(buttons) != 3 {
		t.Fatalf("expected 3 interactive buttons, got %d: %#v", len(buttons), buttons)
	}
	if auditRows := e.auditRows(auditActionDiscordReviewTest); len(auditRows) != 1 {
		t.Fatalf("expected 1 review test audit row, got %d", len(auditRows))
	} else if bytes.Contains(auditRows[0].Details, []byte(token)) {
		t.Fatalf("audit leaks token: %s", auditRows[0].Details)
	}

	// Delete message invalid snowflakes -> 422.
	if c, raw, _ := e.req("DELETE", "/api/discord/bot/channels/not-digits/messages/777777777777777777", nil, true); c != http.StatusUnprocessableEntity || !bytes.Contains(raw, []byte("channelId")) {
		t.Fatalf("delete bad channelId: %d %s", c, raw)
	}
	if c, raw, _ := e.req("DELETE", "/api/discord/bot/channels/200000000000000002/messages/not-digits", nil, true); c != http.StatusUnprocessableEntity || !bytes.Contains(raw, []byte("messageId")) {
		t.Fatalf("delete bad messageId: %d %s", c, raw)
	}

	// Delete message happy path -> 204.
	if c, raw, _ := e.req("DELETE", "/api/discord/bot/channels/200000000000000002/messages/777777777777777777", nil, true); c != http.StatusNoContent {
		t.Fatalf("delete message ok: %d %s", c, raw)
	}
	api.mu.Lock()
	deletedPath := api.lastDeletedPath
	api.mu.Unlock()
	if deletedPath != "/channels/200000000000000002/messages/777777777777777777" {
		t.Fatalf("unexpected deleted path: %q", deletedPath)
	}
	if auditRows := e.auditRows(auditActionDiscordTestMsgDelete); len(auditRows) != 1 {
		t.Fatalf("expected 1 delete audit row, got %d", len(auditRows))
	}
}

func TestPatchDiscordAccountSettings(t *testing.T) {
	const token = "secret-bot-token-patch-303"
	e, _, pub, _ := newDiscordTestEnv(t, token)
	pubHex := hex.EncodeToString(pub)
	edCookie, edCSRF, _ := e.loginAs("editor-pa", domain.RoleEditor)
	ctx := context.Background()

	c, raw, _ := e.req("PUT", "/api/discord/bot/config", map[string]any{
		"applicationId": "999999999999999999",
		"botToken":      token,
		"publicKey":     pubHex,
	}, true)
	if c != http.StatusOK {
		t.Fatalf("PUT config: %d %s", c, raw)
	}

	// Create Discord bot account.
	c, raw, _ = e.req("POST", "/api/accounts", map[string]any{
		"platform":    "discord",
		"displayName": "#news (Zenit Guild)",
		"settings": map[string]any{
			"guildId":       "111111111111111111",
			"guildName":     "Zenit Guild",
			"channelId":     "200000000000000002",
			"channelName":   "news",
			"channelType":   "announcement",
			"useEmbed":      true,
			"autoCrosspost": true,
			"ctaLabel":      "Original",
		},
		"credentials": map[string]any{"mode": "bot", "useGlobalBot": true},
	}, true)
	if c != http.StatusCreated {
		t.Fatalf("create discord account: %d %s", c, raw)
	}
	var acc domain.PlatformAccount
	if err := json.Unmarshal(raw, &acc); err != nil {
		t.Fatal(err)
	}

	// Non-discord account -> 422.
	hookAcc := &domain.PlatformAccount{Platform: "hook", DisplayName: "Hook"}
	if err := e.st.CreatePlatformAccount(ctx, hookAcc); err != nil {
		t.Fatal(err)
	}
	if c, raw, _ := e.req("PATCH", "/api/discord/bot/accounts/"+hookAcc.ID.String(), map[string]any{"ctaLabel": "Test"}, true); c != http.StatusUnprocessableEntity {
		t.Fatalf("patch non-discord account: expected 422, got %d %s", c, raw)
	}
	// Unknown account -> 404.
	if c, raw, _ := e.req("PATCH", "/api/discord/bot/accounts/"+uuid.New().String(), map[string]any{"ctaLabel": "Test"}, true); c != http.StatusNotFound {
		t.Fatalf("patch unknown account: expected 404, got %d %s", c, raw)
	}

	// Editor -> 403.
	if c, _, _ := e.reqAs(edCookie, edCSRF, "PATCH", "/api/discord/bot/accounts/"+acc.ID.String(), map[string]any{"ctaLabel": "No"}, true); c != http.StatusForbidden {
		t.Fatalf("editor patch account: got %d", c)
	}

	// Validation errors -> 422.
	badCases := []struct {
		name string
		body map[string]any
		want string
	}{
		{"invalid color", map[string]any{"embedColor": "not-hex"}, "embedColor"},
		{"cta too long", map[string]any{"ctaLabel": strings.Repeat("a", 81)}, "ctaLabel"},
		{"template too long", map[string]any{"threadNameTemplate": strings.Repeat("t", 101)}, "threadNameTemplate"},
		{"empty displayName", map[string]any{"displayName": "   "}, "displayName"},
		{"bad forumTagIds", map[string]any{"forumTagIds": []string{"abc"}}, "forumTagIds"},
	}
	for _, tc := range badCases {
		c, raw, _ := e.req("PATCH", "/api/discord/bot/accounts/"+acc.ID.String(), tc.body, true)
		if c != http.StatusUnprocessableEntity || !bytes.Contains(raw, []byte(tc.want)) {
			t.Fatalf("%s: expected 422 (%s), got %d %s", tc.name, tc.want, c, raw)
		}
	}

	// Partial merge preserves untouched settings.
	c, raw, _ = e.req("PATCH", "/api/discord/bot/accounts/"+acc.ID.String(), map[string]any{
		"ctaLabel":              "Mehr lesen",
		"embedColor":            "abcdef",
		"autoThread":            true,
		"threadNameTemplate":    "Diskussion: {title}",
		"forumTagIds":           []string{"3001"},
		"allowEveryoneMentions": true,
	}, true)
	if c != http.StatusOK {
		t.Fatalf("patch account ok: %d %s", c, raw)
	}
	var updated domain.PlatformAccount
	if err := json.Unmarshal(raw, &updated); err != nil {
		t.Fatal(err)
	}
	if updated.DisplayName != "#news (Zenit Guild)" {
		t.Fatalf("displayName unexpectedly changed: %q", updated.DisplayName)
	}
	var st discord.Settings
	if err := json.Unmarshal(updated.Settings, &st); err != nil {
		t.Fatal(err)
	}
	if st.GuildID != "111111111111111111" || st.GuildName != "Zenit Guild" ||
		st.ChannelID != "200000000000000002" || st.ChannelName != "news" ||
		st.ChannelType != "announcement" || !st.UseEmbed || !st.AutoCrosspost {
		t.Fatalf("existing settings were not preserved: %+v", st)
	}
	if st.CTALabel != "Mehr lesen" || st.EmbedColor != "#ABCDEF" || !st.AutoThread ||
		st.ThreadNameTemplate != "Diskussion: {title}" || len(st.ForumTagIDs) != 1 || st.ForumTagIDs[0] != "3001" ||
		!st.AllowEveryoneMentions {
		t.Fatalf("patched settings mismatch: %+v", st)
	}
	if auditRows := e.auditRows(auditActionAccountSettingsUpdate); len(auditRows) != 1 {
		t.Fatalf("expected 1 settings update audit row, got %d", len(auditRows))
	}
}

func TestDiscordFailRedactsSecretsAndRateLimits(t *testing.T) {
	const secret = "super-secret-discord-tok-xyz"
	var logs bytes.Buffer
	s := &Server{log: slog.New(slog.NewTextHandler(&logs, nil))}

	// Rate-limit -> 429 rate_limited with Retry-After and redacted secret.
	rec := httptest.NewRecorder()
	rlErr := &publish.Error{
		Kind:       publish.KindTransient,
		Code:       publish.CodeRateLimit,
		Message:    "Rate limit hit using Bot " + secret,
		RetryAfter: 5 * time.Second,
	}
	s.discordFail(rec, httptest.NewRequest(http.MethodPost, "/api/discord/bot/test", nil), rlErr, secret)
	if rec.Code != http.StatusTooManyRequests || rec.Header().Get("Retry-After") != "5" {
		t.Fatalf("rate limit status=%d Retry-After=%q body=%s", rec.Code, rec.Header().Get("Retry-After"), rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"code":"rate_limited"`) || strings.Contains(rec.Body.String(), secret) {
		t.Fatalf("rate limit body bad or leaked secret: %s", rec.Body.String())
	}

	// Non-rate-limit publish error -> 502 platform_error with redacted secret.
	rec = httptest.NewRecorder()
	pe := publish.Permanent(publish.CodeAuth, "bad token "+secret, nil)
	s.discordFail(rec, httptest.NewRequest(http.MethodGet, "/api/discord/bot/guilds", nil), pe, secret)
	if rec.Code != http.StatusBadGateway || !strings.Contains(rec.Body.String(), `"code":"platform_error"`) || strings.Contains(rec.Body.String(), secret) {
		t.Fatalf("platform error bad or leaked secret: %d %s", rec.Code, rec.Body.String())
	}

	// Unknown error -> 500 internal and server log must redact secret.
	rec = httptest.NewRecorder()
	s.discordFail(rec, httptest.NewRequest(http.MethodGet, "/api/discord/bot/guilds", nil), errors.New("boom "+secret), secret)
	if rec.Code != http.StatusInternalServerError || !strings.Contains(rec.Body.String(), `"code":"internal"`) {
		t.Fatalf("internal error: %d %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), secret) || strings.Contains(logs.String(), secret) {
		t.Fatalf("secret leaked in response=%q or logs=%q", rec.Body.String(), logs.String())
	}

	// Well-known secret patterns must be redacted even when explicit secret is empty.
	rec = httptest.NewRecorder()
	logs.Reset()
	s.discordFail(rec, httptest.NewRequest(http.MethodGet, "/api/discord/bot/guilds", nil),
		errors.New("failed https://discord.com/api/webhooks/123456/fakehookvalue and ?token=dummytokval"), "")
	if strings.Contains(logs.String(), "fakehookvalue") || strings.Contains(logs.String(), "dummytokval") {
		t.Fatalf("secret pattern leaked in logs: %s", logs.String())
	}
}

func TestDiscordBotConfigAndConnectValidationHardening(t *testing.T) {
	const token = "secret-bot-token-val-888"
	e, _, pub, _ := newDiscordTestEnv(t, token)
	pubHex := hex.EncodeToString(pub)

	// Control char in botToken -> 422.
	c, raw, _ := e.req("PUT", "/api/discord/bot/config", map[string]any{
		"applicationId": "999999999999999999",
		"botToken":      token + "\r\nX-Injected: 1",
		"publicKey":     pubHex,
	}, true)
	if c != http.StatusUnprocessableEntity || !bytes.Contains(raw, []byte("botToken")) {
		t.Fatalf("ctrl char botToken: expected 422, got %d %s", c, raw)
	}

	// Valid bot config.
	if c, raw, _ := e.req("PUT", "/api/discord/bot/config", map[string]any{
		"applicationId": "999999999999999999",
		"botToken":      token,
		"publicKey":     pubHex,
	}, true); c != http.StatusOK {
		t.Fatalf("PUT config: %d %s", c, raw)
	}

	// Control char in createAccount bot mode credentials.botToken -> 422.
	c, raw, _ = e.req("POST", "/api/accounts", map[string]any{
		"platform":    "discord",
		"displayName": "Bad Bot Token",
		"settings":    map[string]any{"guildId": "111111111111111111", "channelId": "200000000000000002"},
		"credentials": map[string]any{"mode": "bot", "botToken": "tok\nline2"},
	}, true)
	if c != http.StatusUnprocessableEntity || !bytes.Contains(raw, []byte("credentials.botToken")) {
		t.Fatalf("ctrl char account botToken: expected 422, got %d %s", c, raw)
	}

	// Oversized botToken -> 422.
	c, raw, _ = e.req("PUT", "/api/discord/bot/config", map[string]any{
		"applicationId": "999999999999999999",
		"botToken":      strings.Repeat("a", maxMediaSecretLen+1),
		"publicKey":     pubHex,
	}, true)
	if c != http.StatusUnprocessableEntity || !bytes.Contains(raw, []byte("botToken")) {
		t.Fatalf("oversized botToken: expected 422, got %d %s", c, raw)
	}

	// Too many channels in one connect-channels request -> 422.
	tooMany := make([]map[string]any, discordMaxConnectChannels+1)
	for i := range tooMany {
		tooMany[i] = map[string]any{"channelId": "200000000000000002"}
	}
	c, raw, _ = e.req("POST", "/api/discord/bot/connect-channels", map[string]any{
		"guildId":  "111111111111111111",
		"channels": tooMany,
	}, true)
	if c != http.StatusUnprocessableEntity || !bytes.Contains(raw, []byte("channels")) {
		t.Fatalf("too many channels: expected 422, got %d %s", c, raw)
	}

	// connect-channels rejects invalid forumTagIds, long threadNameTemplate, long ctaLabel, control chars.
	badChannels := []struct {
		name string
		ch   map[string]any
		want string
	}{
		{"bad forumTagIds", map[string]any{"channelId": "200000000000000002", "forumTagIds": []string{"not-digits"}}, "forumTagIds"},
		{"template too long", map[string]any{"channelId": "200000000000000002", "threadNameTemplate": strings.Repeat("x", 101)}, "threadNameTemplate"},
		{"cta too long", map[string]any{"channelId": "200000000000000002", "ctaLabel": strings.Repeat("y", 81)}, "ctaLabel"},
		{"channelName ctrl", map[string]any{"channelId": "200000000000000002", "channelName": "news\n2"}, "channelName"},
	}
	for _, tc := range badChannels {
		c, raw, _ := e.req("POST", "/api/discord/bot/connect-channels", map[string]any{
			"guildId":  "111111111111111111",
			"channels": []map[string]any{tc.ch},
		}, true)
		if c != http.StatusUnprocessableEntity || !bytes.Contains(raw, []byte(tc.want)) {
			t.Fatalf("%s: expected 422 (%s), got %d %s", tc.name, tc.want, c, raw)
		}
	}
}

type stubDiscordQueueLister struct {
	items []discordbot.PendingReviewItem
}

func (s stubDiscordQueueLister) ListPendingReview(context.Context, int) ([]discordbot.PendingReviewItem, error) {
	return s.items, nil
}

func TestNewDiscordBotServiceQueueEmitsStudioLinks(t *testing.T) {
	const token = "bot-token-queue-links"
	e, _, pub, priv := newDiscordTestEnv(t, token)
	draftID := uuid.New()
	publicURL := "https://studio.example.org/zenitcast"
	e.srv.opts.DiscordBot = NewDiscordBotService(DiscordBotServiceDeps{
		Store:    e.st,
		Vault:    e.vault,
		Settings: e.srv.opts.Settings,
		Review:   e.srv.review,
		Audit:    e.srv.opts.Audit,
		QueueLister: stubDiscordQueueLister{
			items: []discordbot.PendingReviewItem{
				{DraftID: draftID, Platform: "bluesky", Preview: "Launch Post"},
			},
		},
		PublicURL: publicURL,
		AllowAny:  true,
	})
	if _, err := e.vault.SaveDiscordBot(context.Background(), DiscordBotConfig{
		ApplicationID:   "123456789012345678",
		BotToken:        token,
		PublicKey:       hex.EncodeToString(pub),
		ReviewGuildID:   "111111111111111111",
		ReviewChannelID: "200000000000000002",
		AllowedUserIDs:  []string{"999999999999999999"},
	}); err != nil {
		t.Fatal(err)
	}

	payload := []byte(`{"id":"1","type":2,"guild_id":"111111111111111111","channel_id":"200000000000000002","member":{"user":{"id":"999999999999999999"}},"data":{"name":"zenitcast","options":[{"name":"queue","type":1}]}}`)
	ts := strconv.FormatInt(time.Now().Unix(), 10)
	sig := ed25519.Sign(priv, append([]byte(ts), payload...))
	req := httptest.NewRequest(http.MethodPost, "/api/discord/interactions", bytes.NewReader(payload))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Signature-Ed25519", hex.EncodeToString(sig))
	req.Header.Set("X-Signature-Timestamp", ts)
	rec := httptest.NewRecorder()
	e.srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("interactions queue: %d %s", rec.Code, rec.Body.String())
	}
	wantLink := publicURL + "/review/" + draftID.String()
	if !strings.Contains(rec.Body.String(), wantLink) {
		t.Fatalf("expected queue embed to contain Studio link %q, got: %s", wantLink, rec.Body.String())
	}
}

func TestConnectDiscordChannelsPreValidatesWholeBatch(t *testing.T) {
	const token = "bot-token-batch-atomic"
	e, _, _, _ := newDiscordTestEnv(t, token)
	if _, err := e.vault.SaveDiscordBot(context.Background(), DiscordBotConfig{
		ApplicationID: "123456789012345678",
		BotToken:      token,
	}); err != nil {
		t.Fatal(err)
	}
	c, raw, _ := e.req("POST", "/api/discord/bot/connect-channels", map[string]any{
		"guildId":   "111111111111111111",
		"guildName": "Zenit Guild",
		"channels": []map[string]any{
			{"channelId": "200000000000000001", "channelName": "valid-first", "channelType": "text"},
			{"channelId": "not-a-snowflake", "channelName": "bad-second", "channelType": "text"},
		},
	}, true)
	if c != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422, got %d %s", c, raw)
	}
	accounts, err := e.st.ListPlatformAccounts(context.Background(), domain.PlatformDiscord)
	if err != nil {
		t.Fatal(err)
	}
	if len(accounts) != 0 {
		t.Fatalf("expected zero accounts created on partial invalid batch, got %d", len(accounts))
	}
}

func TestDiscordStatusCacheGenerationPreventsStaleOverwrite(t *testing.T) {
	s := &Server{
		opts: Options{
			Now: time.Now,
		},
	}
	gen := s.discordStatusCacheGen()
	s.invalidateDiscordStatusCache()
	s.setDiscordStatusCache(gen, &discordBotUserDTO{ID: "1", Username: "stale-bot"}, 3, "")
	if _, ok := s.getDiscordStatusCached(); ok {
		t.Fatal("stale probe result overwrote invalidated cache")
	}

	freshGen := s.discordStatusCacheGen()
	s.setDiscordStatusCache(freshGen, &discordBotUserDTO{ID: "2", Username: "fresh-bot"}, 5, "")
	got, ok := s.getDiscordStatusCached()
	if !ok || got.botUser == nil || got.botUser.Username != "fresh-bot" || got.guildCount != 5 {
		t.Fatalf("expected fresh cache entry, got ok=%v cache=%+v", ok, got)
	}
}
