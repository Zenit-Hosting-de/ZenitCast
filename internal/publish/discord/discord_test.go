package discord

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
)

const token = "webhook-token-SECRET"

func setup(t *testing.T, h http.HandlerFunc) (*Connector, publish.Account) {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	creds, _ := json.Marshal(Credentials{WebhookURL: srv.URL + "/api/webhooks/123/" + token})
	return New(Options{AllowAnyHost: true}), publish.Account{Platform: "discord", Credentials: creds, Settings: json.RawMessage(`{"username":"Bot"}`)}
}

func TestPublishSuccess(t *testing.T) {
	var (
		mu  sync.Mutex
		got map[string]any
	)
	c, acc := setup(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/api/webhooks/123/"+token || r.URL.Query().Get("wait") != "true" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
		}
		if ct := r.Header.Get("Content-Type"); ct != "application/json" {
			t.Errorf("content type %q", ct)
		}
		b, _ := io.ReadAll(r.Body)
		var decoded map[string]any
		_ = json.Unmarshal(b, &decoded)
		mu.Lock()
		got = decoded
		mu.Unlock()
		_, _ = w.Write([]byte(`{"id":"999","channel_id":"55","guild_id":"77"}`))
	})
	res, err := c.Publish(context.Background(), acc, publish.PostContent{Text: "Hallo {{link}}", LinkURL: "https://ex.com", Hashtags: []string{"go"}}, "key")
	if err != nil {
		t.Fatal(err)
	}
	if res.ExternalID != "999" || res.URL != "https://discord.com/channels/77/55/999" {
		t.Fatalf("result %+v", res)
	}
	mu.Lock()
	defer mu.Unlock()
	if got["content"] != "Hallo https://ex.com\n\n#go" || got["username"] != "Bot" {
		t.Fatalf("body %v", got)
	}
	am, _ := got["allowed_mentions"].(map[string]any)
	if p, ok := am["parse"].([]any); !ok || len(p) != 0 {
		t.Fatalf("allowed_mentions %v", got["allowed_mentions"])
	}
}

func TestPublishLinkUsesWebhookGuild(t *testing.T) {
	// The execute-webhook response is a REST message object without guild_id.
	c, acc := setup(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost:
			_, _ = w.Write([]byte(`{"id":"999","channel_id":"55","webhook_id":"123"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/webhooks/123/"+token && r.URL.RawQuery == "":
			_, _ = w.Write([]byte(`{"id":"123","name":"Hook","channel_id":"55","guild_id":"77"}`))
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusNotFound)
		}
	})
	res, err := c.Publish(context.Background(), acc, publish.PostContent{Text: "Hallo"}, "key")
	if err != nil {
		t.Fatal(err)
	}
	if res.ExternalID != "999" || res.URL != "https://discord.com/channels/77/55/999" {
		t.Fatalf("result %+v", res)
	}
}

func TestPublishErrors(t *testing.T) {
	tests := []struct {
		name      string
		status    int
		header    string
		body      string
		transient bool
		code      string
	}{
		{"400", 400, "", `{"message":"Cannot send an empty message","code":50006}`, false, publish.CodeRejected},
		{"404 deleted webhook", 404, "", `{"message":"Unknown Webhook","code":10015}`, false, publish.CodeNotFound},
		{"429", 429, "4", `{"message":"You are being rate limited.","retry_after":4}`, true, publish.CodeRateLimit},
		{"502", 502, "", "<html>bad gateway</html>", true, publish.CodeServer},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, acc := setup(t, func(w http.ResponseWriter, r *http.Request) {
				if tt.header != "" {
					w.Header().Set("Retry-After", tt.header)
				}
				w.WriteHeader(tt.status)
				_, _ = w.Write([]byte(tt.body))
			})
			_, err := c.Publish(context.Background(), acc, publish.PostContent{Text: "x"}, "k")
			if err == nil || publish.IsTransient(err) != tt.transient || publish.ErrorCode(err) != tt.code {
				t.Fatalf("got %v (transient=%v code=%s)", err, publish.IsTransient(err), publish.ErrorCode(err))
			}
			if tt.status == 429 {
				if d, ok := publish.RetryAfter(err); !ok || d.Seconds() != 4 {
					t.Fatalf("retry after %v", d)
				}
			}
			if strings.Contains(err.Error(), token) {
				t.Fatalf("token leaked: %v", err)
			}
		})
	}
}

func TestPublishTooLongIsRejectedLocally(t *testing.T) {
	var called atomic.Bool
	c, acc := setup(t, func(w http.ResponseWriter, r *http.Request) { called.Store(true) })
	_, err := c.Publish(context.Background(), acc, publish.PostContent{Text: strings.Repeat("a", MaxLength+1)}, "k")
	if publish.ErrorCode(err) != publish.CodeInvalidContent || called.Load() {
		t.Fatalf("err=%v called=%v", err, called.Load())
	}
}

func TestValidate(t *testing.T) {
	c := New(Options{})
	if is := c.Validate(publish.PostContent{Text: strings.Repeat("a", MaxLength)}); len(is) != 0 {
		t.Fatalf("issues %v", is)
	}
	// Links count with their full length on Discord.
	is := c.Validate(publish.PostContent{Text: strings.Repeat("a", MaxLength-10), LinkURL: "https://example.com/abc"})
	if len(is) != 1 || is[0].Code != publish.IssueTooLong {
		t.Fatalf("issues %v", is)
	}
}

func TestValidateWebhookURL(t *testing.T) {
	ok := []string{
		"https://discord.com/api/webhooks/123/abc",
		"https://discordapp.com/api/webhooks/123/abc",
		"https://canary.discord.com/api/v10/webhooks/123/abc",
	}
	for _, u := range ok {
		if err := ValidateWebhookURL(u); err != nil {
			t.Errorf("%s: %v", u, err)
		}
	}
	bad := []string{
		"http://discord.com/api/webhooks/123/abc",
		"https://evil.com/api/webhooks/123/abc",
		"https://discord.com.evil.com/api/webhooks/123/abc",
		"https://discord.com:8443/api/webhooks/123/abc",
		"https://discord.com/channels/1/2",
		"https://discord.com/api/webhooks/123/",
		"https://discord.com/api/webhooks//abc",
		"https://user:pass@discord.com/api/webhooks/123/abc",
		"https://discord.com/api/webhooks/123/abc#frag",
		"not a url",
	}
	for _, u := range bad {
		if err := ValidateWebhookURL(u); err == nil {
			t.Errorf("%s accepted", u)
		}
	}
	// Userinfo and fragment must also be rejected when anyHost is true.
	for _, u := range []string{"http://user:pass@127.0.0.1/api/webhooks/1/x", "http://127.0.0.1/api/webhooks/1/x#frag"} {
		if err := validateWebhookURL(u, true); err == nil {
			t.Errorf("anyHost accepted %s", u)
		}
	}
	// Without AllowAnyHost a non-Discord webhook is refused before any request.
	creds, _ := json.Marshal(Credentials{WebhookURL: "https://127.0.0.1/api/webhooks/1/x"})
	_, err := New(Options{}).Publish(context.Background(), publish.Account{Credentials: creds}, publish.PostContent{Text: "x"}, "")
	if publish.ErrorCode(err) != publish.CodeInvalidAccount {
		t.Fatalf("got %v", err)
	}
}

func TestCodeUncertainMatchesPublish(t *testing.T) {
	if CodeUncertain != publish.CodeUncertain {
		t.Fatalf("CodeUncertain=%q, want %q", CodeUncertain, publish.CodeUncertain)
	}
}

func TestWebhookTokenRedactedInPublishAndTestConnection(t *testing.T) {
	c, acc := setup(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"message":"bad isolated token ` + token + `"}`))
	})
	_, err := c.Publish(context.Background(), acc, publish.PostContent{Text: "hi"}, "k")
	if err == nil || strings.Contains(err.Error(), token) {
		t.Fatalf("Publish leaked token: %v", err)
	}
	_, err = c.TestConnection(context.Background(), acc)
	if err == nil || strings.Contains(err.Error(), token) {
		t.Fatalf("TestConnection leaked token: %v", err)
	}
}

func TestMissingCredentials(t *testing.T) {
	_, err := New(Options{}).Publish(context.Background(), publish.Account{}, publish.PostContent{Text: "x"}, "")
	if publish.ErrorCode(err) != publish.CodeInvalidAccount || publish.IsTransient(err) {
		t.Fatalf("got %v", err)
	}
}

func TestFetchMetricsUnsupported(t *testing.T) {
	creds, _ := json.Marshal(Credentials{WebhookURL: "https://discord.com/api/webhooks/1/x"})
	m, err := New(Options{}).FetchMetrics(context.Background(), publish.Account{Credentials: creds}, "1")
	if m != nil || err != nil {
		t.Fatalf("got %v %v", m, err)
	}
}

func TestTestConnection(t *testing.T) {
	c, acc := setup(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("method %s", r.Method)
		}
		_, _ = w.Write([]byte(`{"name":"News","channel_id":"1"}`))
	})
	msg, err := c.TestConnection(context.Background(), acc)
	if err != nil || !strings.Contains(msg, "News") {
		t.Fatalf("msg=%q err=%v", msg, err)
	}
}

const botToken = "bot-token-SECRET-123"

const (
	testGuildID   = "100000000000000001"
	testChannelID = "200000000000000002"
	testBotUserID = "300000000000000003"
	testMsgID     = "400000000000000004"
)

func setupBot(t *testing.T, st Settings, h http.HandlerFunc) (*Connector, publish.Account) {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	creds, _ := json.Marshal(Credentials{Mode: ModeBot, BotToken: botToken})
	rawSt, _ := json.Marshal(st)
	return New(Options{AllowAnyHost: true, APIBaseURL: srv.URL}), publish.Account{
		Platform:    "discord",
		Credentials: creds,
		Settings:    rawSt,
	}
}

func TestCapabilitiesIncludesMetrics(t *testing.T) {
	caps := New(Options{}).Capabilities()
	if !caps.Metrics {
		t.Fatalf("expected Capabilities().Metrics to be true, got %+v", caps)
	}
	if caps.Auth != publish.AuthWebhook || caps.MaxLength != MaxLength || !caps.Media || caps.MaxMedia != MaxMedia {
		t.Fatalf("unexpected capabilities %+v", caps)
	}
}

func TestEmbedHelpers(t *testing.T) {
	// parseEmbedColor
	if got := parseEmbedColor("#ff00aa"); got != 0xff00aa {
		t.Fatalf("got %#x", got)
	}
	if got := parseEmbedColor("00FF00"); got != 0x00ff00 {
		t.Fatalf("got %#x", got)
	}
	if got := parseEmbedColor(""); got != defaultEmbedColor {
		t.Fatalf("empty got %#x", got)
	}
	if got := parseEmbedColor("not-hex"); got != defaultEmbedColor {
		t.Fatalf("invalid got %#x", got)
	}
	if got := parseEmbedColor("#000000"); got != defaultEmbedColor {
		t.Fatalf("#000000 got %#x, want %#x", got, defaultEmbedColor)
	}
	if got := parseEmbedColor("000000"); got != defaultEmbedColor {
		t.Fatalf("000000 got %#x, want %#x", got, defaultEmbedColor)
	}

	// buildAllowedMentions
	if am := buildAllowedMentions(false); am == nil || am.Parse == nil || len(am.Parse) != 0 {
		t.Fatalf("default allowed_mentions=%+v", am)
	}
	if am := buildAllowedMentions(true); am == nil || len(am.Parse) != 1 || am.Parse[0] != "everyone" {
		t.Fatalf("everyone allowed_mentions=%+v", am)
	}

	// buildRichEmbed with multi-line text, link, custom color, and image attachment
	emb := buildRichEmbed(publish.PostContent{
		Text:    "Titelzeile\n\nHier steht der Inhalt.",
		LinkURL: "https://example.com/post",
		Media: []publish.MediaAttachment{
			{Kind: "video", MIMEType: "video/mp4"},
			{Kind: "image", MIMEType: "image/png", AltText: "Vorschaubild"},
		},
	}, Settings{EmbedColor: "#112233"})
	if emb.Title != "Titelzeile" || !strings.Contains(emb.Description, "Hier steht der Inhalt.") {
		t.Fatalf("unexpected embed title/desc: %+v", emb)
	}
	if emb.Color != 0x112233 || emb.URL != "https://example.com/post" {
		t.Fatalf("unexpected embed color/url: %+v", emb)
	}
	if emb.Footer == nil || emb.Footer.Text != "ZenitCast" {
		t.Fatalf("unexpected footer: %+v", emb.Footer)
	}
	if ts, err := time.Parse(time.RFC3339, emb.Timestamp); err != nil || !strings.HasSuffix(emb.Timestamp, "Z") || ts.IsZero() {
		t.Fatalf("expected valid RFC3339 UTC timestamp, got %q (err=%v)", emb.Timestamp, err)
	}
	if emb.Image == nil || emb.Image.URL != "attachment://media-1.png" {
		t.Fatalf("expected first image attachment media-1.png, got %+v", emb.Image)
	}

	// Embed truncation
	longEmbed := buildRichEmbed(publish.PostContent{
		Text: strings.Repeat("T", 400) + "\n" + strings.Repeat("B", 5000),
	}, Settings{})
	if len([]rune(longEmbed.Title)) > maxEmbedTitle || len([]rune(longEmbed.Description)) > maxEmbedDescription {
		t.Fatalf("truncation failed: title=%d desc=%d", len([]rune(longEmbed.Title)), len([]rune(longEmbed.Description)))
	}

	// buildCTAComponents
	cta := buildCTAComponents(publish.PostContent{LinkURL: "https://example.com"}, Settings{CTALabel: strings.Repeat("X", 100)})
	if len(cta) != 1 || cta[0].Type != 1 || len(cta[0].Components) != 1 {
		t.Fatalf("unexpected cta %+v", cta)
	}
	btn := cta[0].Components[0]
	if btn.Type != 2 || btn.Style != 5 || len([]rune(btn.Label)) != maxButtonLabel || btn.URL != "https://example.com" {
		t.Fatalf("unexpected button %+v", btn)
	}
	if got := buildCTAComponents(publish.PostContent{LinkURL: "javascript:alert(1)"}, Settings{CTALabel: "Klick"}); got != nil {
		t.Fatalf("expected non-http URL rejected, got %+v", got)
	}
	if got := buildCTAComponents(publish.PostContent{LinkURL: "https://example.com"}, Settings{}); got != nil {
		t.Fatalf("expected empty label rejected, got %+v", got)
	}

	// buildThreadName
	if got := buildThreadName(publish.PostContent{Text: "Erste Zeile\nZweite"}, Settings{ThreadNameTemplate: "Diskussion: {{title}} ({{date}})"}); !strings.HasPrefix(got, "Diskussion: Erste Zeile (") || !strings.HasSuffix(got, ")") {
		t.Fatalf("template thread name=%q", got)
	}
	if got := buildThreadName(publish.PostContent{}, Settings{}); got != defaultThreadName {
		t.Fatalf("empty fallback=%q", got)
	}
	if got := buildThreadName(publish.PostContent{Text: strings.Repeat("ä", 150)}, Settings{}); len([]rune(got)) != maxThreadName {
		t.Fatalf("clamped rune len=%d", len([]rune(got)))
	}
}

func TestPublishBotEmbedCTAAndAltText(t *testing.T) {
	var (
		mu         sync.Mutex
		gotPayload map[string]any
	)
	c, acc := setupBot(t, Settings{
		GuildID:     testGuildID,
		ChannelID:   testChannelID,
		ChannelType: ChannelTypeText,
		UseEmbed:    true,
		EmbedColor:  "#00aaff",
		CTALabel:    "Mehr lesen",
	}, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bot "+botToken {
			t.Errorf("missing auth header: %q", r.Header.Get("Authorization"))
		}
		if r.Method != http.MethodPost || r.URL.Path != "/channels/"+testChannelID+"/messages" {
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		}
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			t.Fatalf("parse multipart: %v", err)
		}
		var pl map[string]any
		if err := json.Unmarshal([]byte(r.FormValue("payload_json")), &pl); err != nil {
			t.Fatalf("payload_json: %v", err)
		}
		mu.Lock()
		gotPayload = pl
		mu.Unlock()
		_, _ = w.Write([]byte(`{"id":"` + testMsgID + `","channel_id":"` + testChannelID + `"}`))
	})

	res, err := c.Publish(context.Background(), acc, publish.PostContent{
		Text:    "Launch-Post\n\nAlle Details hier.",
		LinkURL: "https://zenit.example/launch",
		Media:   []publish.MediaAttachment{{Kind: "image", MIMEType: "image/png", AltText: "Hero-Banner", Data: []byte("PNG")}},
	}, "k")
	if err != nil {
		t.Fatal(err)
	}
	wantURL := "https://discord.com/channels/" + testGuildID + "/" + testChannelID + "/" + testMsgID
	if res.ExternalID != testMsgID || res.URL != wantURL {
		t.Fatalf("res=%+v wantURL=%s", res, wantURL)
	}
	mu.Lock()
	defer mu.Unlock()
	if gotPayload["content"] != nil && gotPayload["content"] != "" {
		t.Fatalf("expected empty content when UseEmbed=true, got %v", gotPayload["content"])
	}
	embeds, _ := gotPayload["embeds"].([]any)
	if len(embeds) != 1 {
		t.Fatalf("embeds=%v", gotPayload["embeds"])
	}
	emb := embeds[0].(map[string]any)
	if emb["title"] != "Launch-Post" || int(emb["color"].(float64)) != 0x00aaff || emb["url"] != "https://zenit.example/launch" {
		t.Fatalf("embed=%v", emb)
	}
	if emb["description"] != "Alle Details hier." {
		t.Fatalf("expected trailing link omitted when CTA active, got description=%q", emb["description"])
	}
	if rawTS, _ := emb["timestamp"].(string); rawTS == "" || !strings.HasSuffix(rawTS, "Z") {
		t.Fatalf("expected UTC RFC3339 timestamp, got %v", emb["timestamp"])
	} else if _, err := time.Parse(time.RFC3339, rawTS); err != nil {
		t.Fatalf("invalid RFC3339 timestamp %q: %v", rawTS, err)
	}
	comps, _ := gotPayload["components"].([]any)
	if len(comps) != 1 {
		t.Fatalf("components=%v", gotPayload["components"])
	}
	atts, _ := gotPayload["attachments"].([]any)
	if len(atts) != 1 || atts[0].(map[string]any)["description"] != "Hero-Banner" {
		t.Fatalf("attachments=%v", gotPayload["attachments"])
	}
	am := gotPayload["allowed_mentions"].(map[string]any)
	if p, ok := am["parse"].([]any); !ok || len(p) != 0 {
		t.Fatalf("allowed_mentions=%v", gotPayload["allowed_mentions"])
	}
}

func TestPublishBotAllowEveryoneMentionsAndPlainText(t *testing.T) {
	var (
		mu         sync.Mutex
		gotPayload map[string]any
	)
	c, acc := setupBot(t, Settings{
		GuildID:               testGuildID,
		ChannelID:             testChannelID,
		ChannelType:           ChannelTypeText,
		UseEmbed:              false,
		AllowEveryoneMentions: true,
	}, func(w http.ResponseWriter, r *http.Request) {
		var pl map[string]any
		_ = json.NewDecoder(r.Body).Decode(&pl)
		mu.Lock()
		gotPayload = pl
		mu.Unlock()
		_, _ = w.Write([]byte(`{"id":"` + testMsgID + `","channel_id":"` + testChannelID + `"}`))
	})
	if _, err := c.Publish(context.Background(), acc, publish.PostContent{Text: "@everyone Update!"}, "k"); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if gotPayload["content"] != "@everyone Update!" {
		t.Fatalf("content=%v", gotPayload["content"])
	}
	am := gotPayload["allowed_mentions"].(map[string]any)
	p := am["parse"].([]any)
	if len(p) != 1 || p[0] != "everyone" {
		t.Fatalf("allowed_mentions=%v", gotPayload["allowed_mentions"])
	}
}

func TestPublishBotForumThreadWithTags(t *testing.T) {
	var (
		mu  sync.Mutex
		got map[string]any
	)
	c, acc := setupBot(t, Settings{
		GuildID:            testGuildID,
		ChannelID:          testChannelID,
		ChannelType:        ChannelTypeForum,
		UseEmbed:           true,
		ThreadNameTemplate: "[News] {{title}}",
		ForumTagIDs:        []string{"500000000000000001", " ", "500000000000000002"},
	}, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/channels/"+testChannelID+"/threads" {
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		}
		var decoded map[string]any
		_ = json.NewDecoder(r.Body).Decode(&decoded)
		mu.Lock()
		got = decoded
		mu.Unlock()
		_, _ = w.Write([]byte(`{"id":"` + testMsgID + `","channel_id":"600000000000000006"}`))
	})
	res, err := c.Publish(context.Background(), acc, publish.PostContent{Text: "Release 3.0\n\nChangelog inside"}, "k")
	if err != nil {
		t.Fatal(err)
	}
	if res.ExternalID != "600000000000000006:"+testMsgID {
		t.Fatalf("unexpected ExternalID %q, want %q", res.ExternalID, "600000000000000006:"+testMsgID)
	}
	if res.URL != "https://discord.com/channels/"+testGuildID+"/600000000000000006/"+testMsgID {
		t.Fatalf("unexpected url %q", res.URL)
	}
	mu.Lock()
	defer mu.Unlock()
	if got["name"] != "[News] Release 3.0" {
		t.Fatalf("name=%v", got["name"])
	}
	tags, _ := got["applied_tags"].([]any)
	if len(tags) != 2 || tags[0] != "500000000000000001" || tags[1] != "500000000000000002" {
		t.Fatalf("applied_tags=%v", got["applied_tags"])
	}

	// When forum starter message ID equals thread ID, ExternalID stays plain msgID.
	cSame, accSame := setupBot(t, Settings{
		GuildID:     testGuildID,
		ChannelID:   testChannelID,
		ChannelType: ChannelTypeForum,
	}, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"id":"` + testMsgID + `","channel_id":"` + testMsgID + `"}`))
	})
	resSame, err := cSame.Publish(context.Background(), accSame, publish.PostContent{Text: "Same ID"}, "k")
	if err != nil {
		t.Fatal(err)
	}
	if resSame.ExternalID != testMsgID {
		t.Fatalf("unexpected ExternalID %q, want %q", resSame.ExternalID, testMsgID)
	}
}

func TestPublishBotAnnouncementAutoCrosspost(t *testing.T) {
	for _, tc := range []struct {
		name          string
		crosspostCode int
	}{
		{"success", http.StatusOK},
		{"non-fatal failure", http.StatusForbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var crossposted atomic.Bool
			c, acc := setupBot(t, Settings{
				GuildID:       testGuildID,
				ChannelID:     testChannelID,
				ChannelType:   ChannelTypeAnnouncement,
				AutoCrosspost: true,
			}, func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/channels/" + testChannelID + "/messages":
					_, _ = w.Write([]byte(`{"id":"` + testMsgID + `","channel_id":"` + testChannelID + `"}`))
				case "/channels/" + testChannelID + "/messages/" + testMsgID + "/crosspost":
					crossposted.Store(true)
					w.WriteHeader(tc.crosspostCode)
					_, _ = w.Write([]byte(`{}`))
				default:
					t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
					w.WriteHeader(http.StatusNotFound)
				}
			})
			res, err := c.Publish(context.Background(), acc, publish.PostContent{Text: "Ankündigung"}, "k")
			if err != nil || res.ExternalID != testMsgID || !crossposted.Load() {
				t.Fatalf("res=%+v err=%v crossposted=%v", res, err, crossposted.Load())
			}
		})
	}
}

func TestPublishBotAutoThread(t *testing.T) {
	for _, tc := range []struct {
		name       string
		threadCode int
	}{
		{"success", http.StatusCreated},
		{"non-fatal failure", http.StatusInternalServerError},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var (
				mu         sync.Mutex
				threaded   bool
				threadBody map[string]any
			)
			c, acc := setupBot(t, Settings{
				GuildID:     testGuildID,
				ChannelID:   testChannelID,
				ChannelType: ChannelTypeText,
				AutoThread:  true,
			}, func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/channels/" + testChannelID + "/messages":
					_, _ = w.Write([]byte(`{"id":"` + testMsgID + `","channel_id":"` + testChannelID + `"}`))
				case "/channels/" + testChannelID + "/messages/" + testMsgID + "/threads":
					var decoded map[string]any
					_ = json.NewDecoder(r.Body).Decode(&decoded)
					mu.Lock()
					threaded = true
					threadBody = decoded
					mu.Unlock()
					w.WriteHeader(tc.threadCode)
					_, _ = w.Write([]byte(`{"id":"700000000000000007"}`))
				default:
					t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
					w.WriteHeader(http.StatusNotFound)
				}
			})
			res, err := c.Publish(context.Background(), acc, publish.PostContent{Text: "Thread-Start\nDetails"}, "k")
			mu.Lock()
			gotThreaded, gotBody := threaded, threadBody
			mu.Unlock()
			if err != nil || res.ExternalID != testMsgID || !gotThreaded || gotBody["name"] != "Thread-Start" {
				t.Fatalf("res=%+v err=%v threaded=%v body=%v", res, err, gotThreaded, gotBody)
			}
		})
	}
}

func TestPublishBotGlobalTokenAndValidation(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bot global-SECRET" {
			t.Errorf("auth=%q", r.Header.Get("Authorization"))
		}
		_, _ = w.Write([]byte(`{"id":"` + testMsgID + `","channel_id":"` + testChannelID + `"}`))
	}))
	t.Cleanup(srv.Close)

	c := New(Options{
		AllowAnyHost: true,
		APIBaseURL:   srv.URL,
		GlobalBotToken: func(context.Context) (string, error) {
			return "global-SECRET", nil
		},
	})
	creds, _ := json.Marshal(Credentials{Mode: ModeBot, UseGlobalBot: true})
	st, _ := json.Marshal(Settings{GuildID: testGuildID, ChannelID: testChannelID})
	res, err := c.Publish(context.Background(), publish.Account{Credentials: creds, Settings: st}, publish.PostContent{Text: "Global"}, "k")
	if err != nil || res.ExternalID != testMsgID {
		t.Fatalf("res=%+v err=%v", res, err)
	}

	// Missing channelId rejected locally.
	stEmpty, _ := json.Marshal(Settings{})
	_, err = c.Publish(context.Background(), publish.Account{Credentials: creds, Settings: stEmpty}, publish.PostContent{Text: "x"}, "k")
	if publish.ErrorCode(err) != publish.CodeInvalidAccount {
		t.Fatalf("missing channelId: %v", err)
	}

	// Missing token when no global resolver configured.
	noTok := New(Options{AllowAnyHost: true, APIBaseURL: srv.URL})
	_, err = noTok.Publish(context.Background(), publish.Account{Credentials: creds, Settings: st}, publish.PostContent{Text: "x"}, "k")
	if publish.ErrorCode(err) != publish.CodeInvalidAccount {
		t.Fatalf("missing token: %v", err)
	}
}

func TestPublishWebhookUseEmbedOmitsComponents(t *testing.T) {
	var (
		mu  sync.Mutex
		got map[string]any
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var decoded map[string]any
		_ = json.NewDecoder(r.Body).Decode(&decoded)
		mu.Lock()
		got = decoded
		mu.Unlock()
		_, _ = w.Write([]byte(`{"id":"999","channel_id":"55","guild_id":"77"}`))
	}))
	t.Cleanup(srv.Close)
	creds, _ := json.Marshal(Credentials{WebhookURL: srv.URL + "/api/webhooks/123/" + token})
	st, _ := json.Marshal(Settings{UseEmbed: true, EmbedColor: "#336699", CTALabel: "Ignoriert", Username: "Hook"})
	c := New(Options{AllowAnyHost: true})
	if _, err := c.Publish(context.Background(), publish.Account{Credentials: creds, Settings: st}, publish.PostContent{
		Text:    "Embed Hook\n\nBody",
		LinkURL: "https://example.com",
	}, "k"); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if _, hasComponents := got["components"]; hasComponents {
		t.Fatalf("webhook must not send components: %v", got)
	}
	embeds, _ := got["embeds"].([]any)
	if len(embeds) != 1 || got["username"] != "Hook" {
		t.Fatalf("body=%v", got)
	}
	emb := embeds[0].(map[string]any)
	if desc, _ := emb["description"].(string); !strings.Contains(desc, "https://example.com") {
		t.Fatalf("webhook mode without CTA button must keep full rendered link, got %q", desc)
	}
}

func TestTestConnectionBot(t *testing.T) {
	t.Run("connected with permissions", func(t *testing.T) {
		c, acc := setupBot(t, Settings{GuildID: testGuildID, ChannelID: testChannelID}, func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/users/@me":
				_, _ = w.Write([]byte(`{"id":"` + testBotUserID + `","username":"ZenitBot"}`))
			case "/channels/" + testChannelID:
				_, _ = w.Write([]byte(`{"id":"` + testChannelID + `","guild_id":"` + testGuildID + `","name":"news","type":0}`))
			case "/guilds/" + testGuildID + "/roles":
				// VIEW_CHANNEL (1<<10=1024) | SEND_MESSAGES (1<<11=2048) = 3072
				_, _ = w.Write([]byte(`[{"id":"` + testGuildID + `","name":"@everyone","permissions":"3072"}]`))
			case "/guilds/" + testGuildID + "/members/" + testBotUserID:
				_, _ = w.Write([]byte(`{"roles":[]}`))
			default:
				t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
				w.WriteHeader(http.StatusNotFound)
			}
		})
		msg, err := c.TestConnection(context.Background(), acc)
		if err != nil || msg != "Bot „ZenitBot“ verbunden mit #news" {
			t.Fatalf("msg=%q err=%v", msg, err)
		}
	})

	t.Run("missing send permission", func(t *testing.T) {
		c, acc := setupBot(t, Settings{GuildID: testGuildID, ChannelID: testChannelID}, func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/users/@me":
				_, _ = w.Write([]byte(`{"id":"` + testBotUserID + `","username":"ZenitBot"}`))
			case "/channels/" + testChannelID:
				_, _ = w.Write([]byte(`{"id":"` + testChannelID + `","guild_id":"` + testGuildID + `","name":"locked","type":0}`))
			case "/guilds/" + testGuildID + "/roles":
				// Only VIEW_CHANNEL, no SEND_MESSAGES
				_, _ = w.Write([]byte(`[{"id":"` + testGuildID + `","name":"@everyone","permissions":"1024"}]`))
			case "/guilds/" + testGuildID + "/members/" + testBotUserID:
				_, _ = w.Write([]byte(`{"roles":[]}`))
			}
		})
		_, err := c.TestConnection(context.Background(), acc)
		if publish.ErrorCode(err) != publish.CodeAuth || !strings.Contains(err.Error(), "#locked") {
			t.Fatalf("err=%v", err)
		}
	})

	t.Run("token redacted on error", func(t *testing.T) {
		c, acc := setupBot(t, Settings{GuildID: testGuildID, ChannelID: testChannelID}, func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"message":"bad token ` + botToken + `"}`))
		})
		_, err := c.TestConnection(context.Background(), acc)
		if err == nil || strings.Contains(err.Error(), botToken) {
			t.Fatalf("bot token leaked: %v", err)
		}
	})
}

func TestAccountValidator(t *testing.T) {
	c := New(Options{})
	var _ publish.AccountValidator = c
	ctx := context.Background()

	mkAcc := func(st Settings) publish.Account {
		b, _ := json.Marshal(st)
		return publish.Account{Platform: "discord", Settings: b}
	}

	// CapabilitiesFor matches static Capabilities unchanged.
	acc := mkAcc(Settings{ChannelType: ChannelTypeForum, UseEmbed: true})
	if got := publish.CapabilitiesFor(ctx, c, &acc); got != c.Capabilities() {
		t.Fatalf("CapabilitiesFor=%+v, want %+v", got, c.Capabilities())
	}

	// Valid text and forum posts (<=5 tags, ignoring blank entries) have zero issues.
	forumOK := mkAcc(Settings{
		ChannelID:   testChannelID,
		ChannelType: ChannelTypeForum,
		UseEmbed:    true,
		ForumTagIDs: []string{"1", "2", "3", "4", "5", "  "},
	})
	pcOK := publish.PostContent{Text: "Release Notes\n\nAlles bereit.", LinkURL: "https://example.com/release"}
	if is := publish.ValidateFor(ctx, c, &forumOK, pcOK); len(is) != 0 {
		t.Fatalf("valid forum post produced warnings: %+v", is)
	}

	// Invalid settings JSON falls back cleanly to static Validate.
	badAcc := publish.Account{Platform: "discord", Settings: json.RawMessage(`{invalid`)}
	if is := c.ValidateFor(ctx, badAcc, pcOK); len(is) != 0 {
		t.Fatalf("invalid settings JSON produced unexpected warnings: %+v", is)
	}

	// >5 forum tags emits non-blocking warning in ValidateFor only (not Validate).
	forumTooMany := mkAcc(Settings{
		ChannelID:   testChannelID,
		ChannelType: ChannelTypeForum,
		ForumTagIDs: []string{"1", "2", "3", "4", "5", "6"},
	})
	is := c.ValidateFor(ctx, forumTooMany, pcOK)
	if len(is) != 1 || is[0].Code != IssueForumTooManyTags {
		t.Fatalf("expected %s, got %+v", IssueForumTooManyTags, is)
	}
	if static := c.Validate(pcOK); len(static) != 0 {
		t.Fatalf("static Validate must stay free of account warnings, got %+v", static)
	}

	// AutoCrosspost on non-announcement channel warns; empty/announcement stays silent.
	crosspostText := mkAcc(Settings{ChannelID: testChannelID, ChannelType: ChannelTypeText, AutoCrosspost: true})
	if is := c.ValidateFor(ctx, crosspostText, pcOK); len(is) != 1 || is[0].Code != IssueCrosspostChannel {
		t.Fatalf("expected %s, got %+v", IssueCrosspostChannel, is)
	}
	crosspostAnn := mkAcc(Settings{ChannelID: testChannelID, ChannelType: ChannelTypeAnnouncement, AutoCrosspost: true})
	if is := c.ValidateFor(ctx, crosspostAnn, pcOK); len(is) != 0 {
		t.Fatalf("announcement auto-crosspost should not warn: %+v", is)
	}
	crosspostWebhook := mkAcc(Settings{AutoCrosspost: true})
	if is := c.ValidateFor(ctx, crosspostWebhook, pcOK); len(is) != 0 {
		t.Fatalf("empty channelType should not warn on crosspost: %+v", is)
	}

	// Embed title > 256 runes warns when multi-line (after heading strip).
	embedAcc := mkAcc(Settings{ChannelID: testChannelID, ChannelType: ChannelTypeText, UseEmbed: true})
	longTitlePC := publish.PostContent{Text: "# " + strings.Repeat("T", maxEmbedTitle+1) + "\n\nBody"}
	if is := c.ValidateFor(ctx, embedAcc, longTitlePC); len(is) != 1 || is[0].Code != IssueEmbedTitleTruncated {
		t.Fatalf("expected %s, got %+v", IssueEmbedTitleTruncated, is)
	}
	// Exactly maxEmbedTitle runes after stripping heading does not warn.
	exactTitlePC := publish.PostContent{Text: "## " + strings.Repeat("T", maxEmbedTitle) + "\n\nBody"}
	if is := c.ValidateFor(ctx, embedAcc, exactTitlePC); len(is) != 0 {
		t.Fatalf("exact maxEmbedTitle should not warn: %+v", is)
	}

	// Invalid LinkURL warns with publish.IssueLink.
	badLinkPC := publish.PostContent{Text: "Hallo", LinkURL: "javascript:alert(1)"}
	if is := c.ValidateFor(ctx, embedAcc, badLinkPC); len(is) != 1 || is[0].Code != publish.IssueLink {
		t.Fatalf("expected %s, got %+v", publish.IssueLink, is)
	}
}

func TestPublishBotMultiMediaPreservesAllAttachments(t *testing.T) {
	var (
		mu            sync.Mutex
		gotPayload    MessagePayload
		uploaded      = map[string]string{}
		uploadedNames = map[string]string{}
	)
	c, acc := setupBot(t, Settings{
		GuildID:     testGuildID,
		ChannelID:   testChannelID,
		ChannelType: ChannelTypeText,
		UseEmbed:    true,
	}, func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseMultipartForm(4 << 20); err != nil {
			t.Fatalf("parse multipart: %v", err)
		}
		var pl MessagePayload
		if err := json.Unmarshal([]byte(r.FormValue("payload_json")), &pl); err != nil {
			t.Fatalf("payload_json: %v", err)
		}
		files := map[string]string{}
		names := map[string]string{}
		for _, field := range []string{"files[0]", "files[1]", "files[2]"} {
			f, hdr, err := r.FormFile(field)
			if err != nil {
				t.Fatalf("missing %s: %v", field, err)
			}
			b, _ := io.ReadAll(f)
			_ = f.Close()
			files[field] = string(b)
			names[field] = hdr.Filename
		}
		mu.Lock()
		gotPayload = pl
		uploaded = files
		uploadedNames = names
		mu.Unlock()
		_, _ = w.Write([]byte(`{"id":"` + testMsgID + `","channel_id":"` + testChannelID + `"}`))
	})

	longAlt := strings.Repeat("ä", maxAttachmentDescription+25)
	media := []publish.MediaAttachment{
		{Kind: "video", MIMEType: "video/mp4", AltText: "   ", Data: []byte("MP4")},
		{Kind: "image", MIMEType: "image/png", AltText: "Erstes Bild", Data: []byte("PNG1")},
		{Kind: "image", MIMEType: "image/jpeg", AltText: longAlt, Data: []byte("JPG2")},
	}
	if _, err := c.Publish(context.Background(), acc, publish.PostContent{Text: "Galerie\n\nAlle Medien", Media: media}, "k"); err != nil {
		t.Fatal(err)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(gotPayload.Attachments) != 3 {
		t.Fatalf("expected 3 attachments, got %+v", gotPayload.Attachments)
	}
	if gotPayload.Attachments[0].ID != 0 || gotPayload.Attachments[0].Description != "" || uploadedNames["files[0]"] != gotPayload.Attachments[0].Filename || uploaded["files[0]"] != "MP4" {
		t.Fatalf("attachment 0 mismatch: %+v file=%q data=%q", gotPayload.Attachments[0], uploadedNames["files[0]"], uploaded["files[0]"])
	}
	if gotPayload.Attachments[1].ID != 1 || gotPayload.Attachments[1].Description != "Erstes Bild" || uploadedNames["files[1]"] != gotPayload.Attachments[1].Filename || uploaded["files[1]"] != "PNG1" {
		t.Fatalf("attachment 1 mismatch: %+v file=%q data=%q", gotPayload.Attachments[1], uploadedNames["files[1]"], uploaded["files[1]"])
	}
	if gotPayload.Attachments[2].ID != 2 || len([]rune(gotPayload.Attachments[2].Description)) != maxAttachmentDescription || uploadedNames["files[2]"] != gotPayload.Attachments[2].Filename || uploaded["files[2]"] != "JPG2" {
		t.Fatalf("attachment 2 mismatch: %+v len=%d file=%q data=%q", gotPayload.Attachments[2], len([]rune(gotPayload.Attachments[2].Description)), uploadedNames["files[2]"], uploaded["files[2]"])
	}
	if len(gotPayload.Embeds) != 1 || gotPayload.Embeds[0].Image == nil || gotPayload.Embeds[0].Image.URL != "attachment://"+gotPayload.Attachments[1].Filename {
		t.Fatalf("expected embed.Image pointing to first image attachment://%s, got %+v", gotPayload.Attachments[1].Filename, gotPayload.Embeds)
	}
}

func TestResolveBotHonorsUseGlobalBotOverStaleToken(t *testing.T) {
	c := New(Options{
		GlobalBotToken: func(context.Context) (string, error) {
			return "global-fresh-token", nil
		},
	})
	creds, _ := json.Marshal(Credentials{
		Mode:         ModeBot,
		BotToken:     "stale-account-token",
		UseGlobalBot: true,
	})
	tok, _, isBot, err := c.resolveBot(context.Background(), publish.Account{Credentials: creds})
	if err != nil || !isBot || tok != "global-fresh-token" {
		t.Fatalf("got tok=%q isBot=%v err=%v, want global-fresh-token", tok, isBot, err)
	}

	// When UseGlobalBot is true and no resolver is configured, stale BotToken must NOT be used.
	noResolver := New(Options{})
	if _, _, _, err := noResolver.resolveBot(context.Background(), publish.Account{Credentials: creds}); publish.ErrorCode(err) != publish.CodeInvalidAccount {
		t.Fatalf("expected CodeInvalidAccount when UseGlobalBot=true without resolver, got %v", err)
	}

	// Resolver errors are classified as *publish.Error without leaking secrets or raw internal errors.
	errResolver := New(Options{
		GlobalBotToken: func(context.Context) (string, error) {
			return "", errors.New("vault decrypt failed: Bot SUPER-SECRET-RAW-TOKEN")
		},
	})
	for _, tc := range []struct {
		name  string
		creds Credentials
	}{
		{"UseGlobalBot true", Credentials{Mode: ModeBot, UseGlobalBot: true}},
		{"empty BotToken fallback", Credentials{Mode: ModeBot}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw, _ := json.Marshal(tc.creds)
			_, _, _, err := errResolver.resolveBot(context.Background(), publish.Account{Credentials: raw})
			var pe *publish.Error
			if !errors.As(err, &pe) || pe.Code != publish.CodeServer || !publish.IsTransient(err) {
				t.Fatalf("got err=%v, want transient *publish.Error with CodeServer", err)
			}
			if strings.Contains(err.Error(), "SUPER-SECRET-RAW-TOKEN") || strings.Contains(err.Error(), "vault decrypt") {
				t.Fatalf("raw resolver error leaked: %v", err)
			}
		})
	}
}

func TestNormalizeForumTagIDsAndEmbedHelpers(t *testing.T) {
	got := normalizeForumTagIDs([]string{
		" 111 ", "bad-id", "222", "111", "333", "", "444", "555", "666",
	})
	want := []string{"111", "222", "333", "444", "555"}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got[%d]=%q, want %q", i, got[i], want[i])
		}
	}

	// Long CTA URL (> 512 chars) omits button and keeps link in embed text.
	longURL := "https://example.com/" + strings.Repeat("a", maxButtonURL)
	pc := publish.PostContent{Text: "Titel\n\nBody", LinkURL: longURL}
	st := Settings{UseEmbed: true, CTALabel: "Mehr"}
	if comps := buildCTAComponents(pc, st); comps != nil {
		t.Fatalf("expected nil CTA button for URL > %d chars, got %+v", maxButtonURL, comps)
	}
	embed := buildRichEmbedWithCTA(pc, st, true)
	if !strings.Contains(embed.Description, longURL) && !strings.Contains(embed.Title, longURL) {
		t.Fatalf("expected long URL preserved in embed text when button omitted, got title=%q desc=%q", embed.Title, embed.Description)
	}

	// Single-pass template replacement prevents {{date}} inside post title from expanding.
	name := buildThreadName(publish.PostContent{Text: "Literal {{date}} post"}, Settings{ThreadNameTemplate: "{{title}} - {{date}}"})
	if !strings.Contains(name, "Literal {{date}} post") {
		t.Fatalf("expected literal {{date}} in title preserved, got %q", name)
	}
}
