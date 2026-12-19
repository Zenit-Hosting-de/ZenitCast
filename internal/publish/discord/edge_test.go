package discord

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
)

// The message exists once the webhook call succeeded: a failing guild lookup
// must only drop the URL, never turn the publication into an error (a retry
// would post twice).
func TestPublishGuildLookupFailureKeepsResult(t *testing.T) {
	for _, tc := range []struct {
		name   string
		lookup func(w http.ResponseWriter)
	}{
		{"server error", func(w http.ResponseWriter) { w.WriteHeader(http.StatusBadGateway) }},
		{"webhook deleted", func(w http.ResponseWriter) { w.WriteHeader(http.StatusNotFound) }},
		{"invalid json", func(w http.ResponseWriter) { _, _ = w.Write([]byte(`{"guild_id":`)) }},
		{"no guild", func(w http.ResponseWriter) { _, _ = w.Write([]byte(`{"id":"123"}`)) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var lookups atomic.Int32
			c, acc := setup(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodPost {
					_, _ = w.Write([]byte(`{"id":"999","channel_id":"55"}`))
					return
				}
				lookups.Add(1)
				tc.lookup(w)
			})
			res, err := c.Publish(context.Background(), acc, publish.PostContent{Text: "Hallo"}, "key")
			if err != nil || res.ExternalID != "999" || res.URL != "" || lookups.Load() != 1 {
				t.Fatalf("res %+v err %v lookups %d", res, err, lookups.Load())
			}
		})
	}
}

func TestPublishWithoutChannelSkipsGuildLookup(t *testing.T) {
	c, acc := setup(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("unexpected %s", r.Method)
		}
		_, _ = w.Write([]byte(`{"id":"999"}`))
	})
	res, err := c.Publish(context.Background(), acc, publish.PostContent{Text: "Hallo"}, "key")
	if err != nil || res.ExternalID != "999" || res.URL != "" {
		t.Fatalf("res %+v err %v", res, err)
	}
}

func TestTestConnectionErrors(t *testing.T) {
	tests := []struct {
		name      string
		status    int
		body      string
		wantMsg   string
		code      string
		transient bool
	}{
		{name: "nameless webhook", status: 200, body: `{"channel_id":"1"}`, wantMsg: "Webhook erreichbar"},
		{name: "deleted webhook", status: 404, body: `{"message":"Unknown Webhook","code":10015}`, code: publish.CodeNotFound},
		{name: "invalid token", status: 401, body: `{"message":"Invalid Webhook Token","code":50027}`, code: publish.CodeAuth},
		{name: "rate limited", status: 429, body: `{"retry_after":1.5}`, code: publish.CodeRateLimit, transient: true},
		{name: "outage", status: 503, code: publish.CodeServer, transient: true},
		{name: "garbage body", status: 200, body: `<html>`, code: publish.CodeInvalidResponse},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, acc := setup(t, func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tt.status)
				_, _ = w.Write([]byte(tt.body))
			})
			msg, err := c.TestConnection(context.Background(), acc)
			if tt.code == "" {
				if err != nil || msg != tt.wantMsg {
					t.Fatalf("msg %q err %v", msg, err)
				}
				return
			}
			if publish.ErrorCode(err) != tt.code || publish.IsTransient(err) != tt.transient {
				t.Fatalf("err %v, want %s transient %v", err, tt.code, tt.transient)
			}
			if strings.Contains(err.Error(), token) {
				t.Fatalf("token leaked: %v", err)
			}
		})
	}
	if _, err := New(Options{}).TestConnection(context.Background(), publish.Account{}); publish.ErrorCode(err) != publish.CodeInvalidAccount {
		t.Fatalf("missing credentials: %v", err)
	}
}

// recorder keeps what Publish stores with Attempt.SaveState.
type recorder struct{ state json.RawMessage }

func (r *recorder) attempt(n int, state json.RawMessage) publish.Attempt {
	return publish.Attempt{Number: n, FirstAttemptAt: time.Now(), State: state,
		SaveState: func(_ context.Context, s json.RawMessage) error { r.state = s; return nil }}
}

func publishAttempt(c *Connector, acc publish.Account, a publish.Attempt) (publish.PublishResult, error) {
	ctx := publish.WithAttempt(context.Background(), a)
	return c.Publish(ctx, acc, publish.PostContent{Text: "Hallo"}, "key")
}

func hasSentAt(state json.RawMessage) bool {
	var st struct {
		SentAt string `json:"sentAt"`
	}
	return len(state) > 0 && json.Unmarshal(state, &st) == nil && st.SentAt != ""
}

// Discord created the message but the answer was lost: the automatic retry
// must not post again and asks the user to check the channel instead.
func TestPublishLostAnswerIsNotRetried(t *testing.T) {
	var posts atomic.Int32
	c, acc := setup(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			return
		}
		posts.Add(1)
		conn, _, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		_ = conn.Close()
	})
	rec := &recorder{}
	_, err := publishAttempt(c, acc, rec.attempt(1, nil))
	if !publish.IsTransient(err) || posts.Load() != 1 {
		t.Fatalf("first attempt: err %v posts %d", err, posts.Load())
	}
	if !hasSentAt(rec.state) {
		t.Fatalf("state %s", rec.state)
	}

	_, err = publishAttempt(c, acc, rec.attempt(2, rec.state))
	var e *publish.Error
	if !errors.As(err, &e) || e.Code != CodeUncertain || publish.IsTransient(err) ||
		!strings.Contains(e.Message, "möglicherweise bereits gesendet") {
		t.Fatalf("retry: err %#v", err)
	}
	if posts.Load() != 1 {
		t.Fatalf("retry posted again: %d posts", posts.Load())
	}

	// A manual resend starts again at attempt 1 and posts.
	_, _ = publishAttempt(c, acc, rec.attempt(1, rec.state))
	if posts.Load() != 2 {
		t.Fatalf("manual resend: %d posts", posts.Load())
	}
}

// A request that never left the client (dial failure) or that Discord
// refused (429) is safe to retry: the retry posts exactly once.
func TestPublishRetryAfterUnsentRequest(t *testing.T) {
	var posts atomic.Int32
	var limited atomic.Bool
	limited.Store(true)
	c, acc := setup(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			return
		}
		if limited.CompareAndSwap(true, false) {
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"retry_after":1}`))
			return
		}
		posts.Add(1)
		_, _ = w.Write([]byte(`{"id":"999"}`))
	})
	var dials atomic.Int32
	tr := &http.Transport{DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
		if dials.Add(1) == 1 {
			return nil, errors.New("dial tcp: connection refused")
		}
		return (&net.Dialer{}).DialContext(ctx, network, addr)
	}}
	c.http = publish.NewHTTP(publish.HTTPOptions{Transport: tr})

	rec := &recorder{}
	if _, err := publishAttempt(c, acc, rec.attempt(1, nil)); !publish.IsTransient(err) || publish.ErrorCode(err) != publish.CodeNetwork {
		t.Fatalf("dial failure: %v", err)
	}
	if hasSentAt(rec.state) {
		t.Fatalf("dial failure kept sentAt: %s", rec.state)
	}
	if _, err := publishAttempt(c, acc, rec.attempt(2, rec.state)); publish.ErrorCode(err) != publish.CodeRateLimit {
		t.Fatalf("rate limit: %v", err)
	}
	if hasSentAt(rec.state) {
		t.Fatalf("429 kept sentAt: %s", rec.state)
	}
	res, err := publishAttempt(c, acc, rec.attempt(3, rec.state))
	if err != nil || res.ExternalID != "999" || posts.Load() != 1 {
		t.Fatalf("retry: res %+v err %v posts %d", res, err, posts.Load())
	}
}

// Without a way to store state (SaveState nil) Publish still posts.
func TestPublishWithoutSaveState(t *testing.T) {
	c, acc := setup(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"id":"999"}`))
	})
	res, err := publishAttempt(c, acc, publish.Attempt{Number: 1})
	if err != nil || res.ExternalID != "999" {
		t.Fatalf("res %+v err %v", res, err)
	}
	if _, err := publishAttempt(c, acc, publish.Attempt{Number: 1}); err != nil {
		t.Fatal(err)
	}
	bad := &recorder{}
	a := bad.attempt(1, nil)
	a.SaveState = func(context.Context, json.RawMessage) error { return errors.New("db down") }
	if _, err := publishAttempt(c, acc, a); !publish.IsTransient(err) {
		t.Fatalf("SaveState failure: %v", err)
	}
}

func TestPublishBotLostAnswerIsNotRetried(t *testing.T) {
	var posts atomic.Int32
	c, acc := setupBot(t, Settings{GuildID: testGuildID, ChannelID: testChannelID}, func(w http.ResponseWriter, r *http.Request) {
		posts.Add(1)
		conn, _, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		_ = conn.Close()
	})
	rec := &recorder{}
	_, err := publishAttempt(c, acc, rec.attempt(1, nil))
	if !publish.IsTransient(err) || posts.Load() != 1 || !hasSentAt(rec.state) {
		t.Fatalf("first bot attempt: err=%v posts=%d state=%s", err, posts.Load(), rec.state)
	}
	_, err = publishAttempt(c, acc, rec.attempt(2, rec.state))
	var e *publish.Error
	if !errors.As(err, &e) || e.Code != CodeUncertain || publish.IsTransient(err) {
		t.Fatalf("bot retry: err=%#v", err)
	}
	if posts.Load() != 1 {
		t.Fatalf("bot retry posted again: %d posts", posts.Load())
	}
}

func TestStripMarkdownHeadingAndEmbedTitle(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"# Title", "Title"},
		{"## Title", "Title"},
		{"### Title", "Title"},
		{"###### Title", "Title"},
		{"###   Padded Title   ", "Padded Title"},
		{"####### Too Many Hashes", "####### Too Many Hashes"},
		{"#notheading", "#notheading"},
		{"###   ", "###   "},
		{"###", "###"},
		{"Plain Title", "Plain Title"},
	}
	for _, tc := range cases {
		if got := stripMarkdownHeading(tc.in); got != tc.want {
			t.Errorf("stripMarkdownHeading(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	emb := buildRichEmbed(publish.PostContent{Text: "## Release Notes\n\nNew features!"}, Settings{})
	if emb.Title != "Release Notes" || emb.Description != "New features!" {
		t.Fatalf("multi-line heading embed = %+v", emb)
	}

	emptyHeading := buildRichEmbed(publish.PostContent{Text: "###   \n\nBody text"}, Settings{})
	if emptyHeading.Title != "###" || emptyHeading.Description != "Body text" {
		t.Fatalf("empty heading fallback embed = %+v", emptyHeading)
	}

	singleLine := buildRichEmbedWithCTA(publish.PostContent{
		Text:    "# Single Heading",
		LinkURL: "https://example.com/article",
	}, Settings{CTALabel: "Lesen"}, true)
	if singleLine.Title != "Single Heading" || singleLine.Description != "" || singleLine.URL != "https://example.com/article" {
		t.Fatalf("single-line heading with CTA embed = %+v", singleLine)
	}
}

func TestEmbedZeroColorAndTimestampSerialization(t *testing.T) {
	for _, raw := range []string{"#000000", "000000", " #000000 "} {
		emb := buildRichEmbed(publish.PostContent{Text: "Dark"}, Settings{EmbedColor: raw})
		if emb.Color != defaultEmbedColor {
			t.Fatalf("color %q produced %#x, want %#x", raw, emb.Color, defaultEmbedColor)
		}
		b, err := json.Marshal(emb)
		if err != nil {
			t.Fatal(err)
		}
		var m map[string]any
		if err := json.Unmarshal(b, &m); err != nil {
			t.Fatal(err)
		}
		if got, ok := m["color"].(float64); !ok || int(got) != defaultEmbedColor {
			t.Fatalf("serialized color for %q = %v, want %d", raw, m["color"], defaultEmbedColor)
		}
		tsStr, ok := m["timestamp"].(string)
		if !ok || !strings.HasSuffix(tsStr, "Z") {
			t.Fatalf("serialized timestamp = %v", m["timestamp"])
		}
		if _, err := time.Parse(time.RFC3339, tsStr); err != nil {
			t.Fatalf("invalid RFC3339 timestamp %q: %v", tsStr, err)
		}
	}
}

func TestBuildMessagePayloadCTALinkDeduplication(t *testing.T) {
	link := "https://example.com/post"
	basePC := publish.PostContent{
		Text:     "Titel\n\nBeschreibung",
		LinkURL:  link,
		Hashtags: []string{"news"},
	}

	// Rich Embed + allowCTA + valid LinkURL + CTALabel omits duplicate trailing raw URL, preserves hashtags.
	p := buildMessagePayload(basePC, Settings{UseEmbed: true, CTALabel: "Mehr lesen"}, true, true)
	if len(p.Embeds) != 1 || p.Embeds[0].URL != link {
		t.Fatalf("expected embed with URL %q, got %+v", link, p.Embeds)
	}
	if strings.Contains(p.Embeds[0].Description, link) || p.Embeds[0].Description != "Beschreibung\n\n#news" {
		t.Fatalf("unexpected embed description %q", p.Embeds[0].Description)
	}

	// Explicit {{link}} placeholder is preserved even when CTA button is active.
	inlinePC := publish.PostContent{
		Text:    "Titel\n\nSiehe {{link}} für Details.",
		LinkURL: link,
	}
	pInline := buildMessagePayload(inlinePC, Settings{UseEmbed: true, CTALabel: "Mehr lesen"}, true, true)
	if pInline.Embeds[0].Description != "Siehe "+link+" für Details." {
		t.Fatalf("inline {{link}} must be preserved, got %q", pInline.Embeds[0].Description)
	}

	// URL already present inline in text is preserved.
	presentPC := publish.PostContent{
		Text:    "Titel\n\nDirekt unter " + link + " ansehen.",
		LinkURL: link,
	}
	pPresent := buildMessagePayload(presentPC, Settings{UseEmbed: true, CTALabel: "Mehr lesen"}, true, true)
	if pPresent.Embeds[0].Description != "Direkt unter "+link+" ansehen." {
		t.Fatalf("existing inline URL must be preserved, got %q", pPresent.Embeds[0].Description)
	}

	// Empty text with only LinkURL falls back to pc.Render() so embed isn't blank.
	emptyTextPC := publish.PostContent{LinkURL: link}
	pEmpty := buildMessagePayload(emptyTextPC, Settings{UseEmbed: true, CTALabel: "Mehr lesen"}, true, true)
	if pEmpty.Embeds[0].Title != link && pEmpty.Embeds[0].Description != link {
		t.Fatalf("empty text fallback embed = %+v", pEmpty.Embeds[0])
	}

	// Empty CTALabel keeps full pc.Render().
	pNoLabel := buildMessagePayload(basePC, Settings{UseEmbed: true}, true, true)
	if !strings.Contains(pNoLabel.Embeds[0].Description, link) {
		t.Fatalf("empty CTALabel must keep trailing URL, got %q", pNoLabel.Embeds[0].Description)
	}

	// Webhook mode (allowCTA=false) keeps full pc.Render() even if CTALabel is set.
	pWebhook := buildMessagePayload(basePC, Settings{UseEmbed: true, CTALabel: "Ignoriert"}, true, false)
	if !strings.Contains(pWebhook.Embeds[0].Description, link) {
		t.Fatalf("webhook mode must keep trailing URL, got %q", pWebhook.Embeds[0].Description)
	}

	// Plain-text mode (UseEmbed=false) keeps full pc.Render().
	pPlain := buildMessagePayload(basePC, Settings{UseEmbed: false, CTALabel: "Mehr lesen"}, true, true)
	if pPlain.Content != basePC.Render() || len(pPlain.Embeds) != 0 {
		t.Fatalf("plain-text payload = %+v, want content %q", pPlain, basePC.Render())
	}

	// Non-HTTP LinkURL keeps pc.Render() and does not set embed URL.
	jsPC := publish.PostContent{Text: "Titel\n\nBody", LinkURL: "javascript:alert(1)"}
	pJS := buildMessagePayload(jsPC, Settings{UseEmbed: true, CTALabel: "Klick"}, true, true)
	if pJS.Embeds[0].URL != "" || !strings.Contains(pJS.Embeds[0].Description, "javascript:alert(1)") {
		t.Fatalf("non-http link embed = %+v", pJS.Embeds[0])
	}
}

func TestDiscordWhitespaceAndEmptyGuildChannelEdgeCases(t *testing.T) {
	// Blank WebURL defaults to https://discord.com.
	if got := New(Options{WebURL: "   "}).webURL; got != "https://discord.com" {
		t.Fatalf("blank WebURL got %q", got)
	}

	// Whitespace-only ChannelID fails locally in bot mode.
	cBlank, accBlank := setupBot(t, Settings{ChannelID: "   "}, func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
	})
	if _, err := cBlank.Publish(context.Background(), accBlank, publish.PostContent{Text: "x"}, "k"); publish.ErrorCode(err) != publish.CodeInvalidAccount {
		t.Fatalf("whitespace channelId: %v", err)
	}

	// Padded IDs in settings and response are trimmed for the resulting URL.
	cTrim, accTrim := setupBot(t, Settings{GuildID: "  " + testGuildID + "  ", ChannelID: "  " + testChannelID + "  "}, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/channels/"+testChannelID+"/messages" {
			t.Errorf("untrimmed path %q", r.URL.Path)
		}
		_, _ = w.Write([]byte(`{"id":" ` + testMsgID + ` ","channel_id":"   ","guild_id":"   "}`))
	})
	res, err := cTrim.Publish(context.Background(), accTrim, publish.PostContent{Text: "Hi"}, "k")
	wantURL := "https://discord.com/channels/" + testGuildID + "/" + testChannelID + "/" + testMsgID
	if err != nil || res.ExternalID != testMsgID || res.URL != wantURL {
		t.Fatalf("res=%+v err=%v wantURL=%q", res, err, wantURL)
	}

	// Empty GuildID succeeds without URL.
	cNoGuild, accNoGuild := setupBot(t, Settings{ChannelID: testChannelID}, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"id":"` + testMsgID + `","channel_id":"` + testChannelID + `"}`))
	})
	res, err = cNoGuild.Publish(context.Background(), accNoGuild, publish.PostContent{Text: "Hi"}, "k")
	if err != nil || res.ExternalID != testMsgID || res.URL != "" {
		t.Fatalf("no guild: res=%+v err=%v", res, err)
	}

	// TestConnectionBot with whitespace-only ch.GuildID falls back to trimmed st.GuildID.
	var sawRoles, sawMember atomic.Bool
	cTest, accTest := setupBot(t, Settings{GuildID: " " + testGuildID + " ", ChannelID: " " + testChannelID + " "}, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/users/@me":
			_, _ = w.Write([]byte(`{"id":" ` + testBotUserID + ` ","username":" ZenitBot "}`))
		case "/channels/" + testChannelID:
			_, _ = w.Write([]byte(`{"id":"` + testChannelID + `","guild_id":"   ","name":" news ","type":0}`))
		case "/guilds/" + testGuildID + "/roles":
			sawRoles.Store(true)
			_, _ = w.Write([]byte(`[{"id":"` + testGuildID + `","name":"@everyone","permissions":"3072"}]`))
		case "/guilds/" + testGuildID + "/members/" + testBotUserID:
			sawMember.Store(true)
			_, _ = w.Write([]byte(`{"roles":[]}`))
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	})
	msg, err := cTest.TestConnection(context.Background(), accTest)
	if err != nil || !sawRoles.Load() || !sawMember.Load() || msg != "Bot „ZenitBot“ verbunden mit #news" {
		t.Fatalf("msg=%q err=%v roles=%v member=%v", msg, err, sawRoles.Load(), sawMember.Load())
	}

	// Webhook multi-image upload keeps sanitized filenames, alt-text, and trimmed username/avatarUrl.
	var (
		mu        sync.Mutex
		whPayload webhookExecuteBody
		whFiles   = map[string]string{}
		whNames   = map[string]string{}
	)
	cWH, accWH := setup(t, func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseMultipartForm(4 << 20); err != nil {
			t.Fatalf("parse multipart: %v", err)
		}
		var pl webhookExecuteBody
		if err := json.Unmarshal([]byte(r.FormValue("payload_json")), &pl); err != nil {
			t.Fatalf("payload_json: %v", err)
		}
		files := map[string]string{}
		names := map[string]string{}
		for _, field := range []string{"files[0]", "files[1]"} {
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
		whPayload = pl
		whFiles = files
		whNames = names
		mu.Unlock()
		_, _ = w.Write([]byte(`{"id":" 999 ","channel_id":" 55 ","guild_id":" 77 "}`))
	})
	accWH.Settings = json.RawMessage(`{"username":"  Bot  ","avatarUrl":"  https://example.com/a.png  ","useEmbed":true}`)
	res, err = cWH.Publish(context.Background(), accWH, publish.PostContent{
		Text: "Multi\n\nHook",
		Media: []publish.MediaAttachment{
			{Kind: "image", MIMEType: "image/png", AltText: "Bild 1", Data: []byte("IMG1")},
			{Kind: "image", MIMEType: "image/webp", AltText: "Bild 2", Data: []byte("IMG2")},
		},
	}, "k")
	if err != nil || res.ExternalID != "999" || res.URL != "https://discord.com/channels/77/55/999" {
		t.Fatalf("webhook res=%+v err=%v", res, err)
	}
	mu.Lock()
	defer mu.Unlock()
	if whPayload.Username != "Bot" || whPayload.AvatarURL != "https://example.com/a.png" {
		t.Fatalf("expected trimmed webhook metadata, got %+v", whPayload)
	}
	if len(whPayload.Attachments) != 2 || whNames["files[0]"] != whPayload.Attachments[0].Filename || whNames["files[1]"] != whPayload.Attachments[1].Filename {
		t.Fatalf("webhook attachments/files mismatch: %+v names=%v", whPayload.Attachments, whNames)
	}
	if len(whPayload.Embeds) != 1 || whPayload.Embeds[0].Image == nil || whPayload.Embeds[0].Image.URL != "attachment://"+whPayload.Attachments[0].Filename {
		t.Fatalf("webhook embed.Image mismatch: %+v", whPayload.Embeds)
	}
	if whFiles["files[0]"] != "IMG1" || whFiles["files[1]"] != "IMG2" {
		t.Fatalf("webhook file contents mismatch: %v", whFiles)
	}
}

func TestSmartForumAutoTitleExtraction(t *testing.T) {
	cases := []struct {
		name string
		pc   publish.PostContent
		st   Settings
		want string
	}{
		{
			name: "strips ATX heading and collapses whitespace",
			pc:   publish.PostContent{Text: "  ##   Neues\t\tRelease   v2.0  \n\nMehr Details"},
			st:   Settings{ChannelType: ChannelTypeForum},
			want: "Neues Release v2.0",
		},
		{
			name: "strips bullet prefixes and picks first sentence",
			pc:   publish.PostContent{Text: "- Erster wichtiger Punkt! Zweiter Satz folgt.\nNoch mehr"},
			st:   Settings{ChannelType: ChannelTypeForum},
			want: "Erster wichtiger Punkt!",
		},
		{
			name: "strips unicode bullet and nested markdown prefixes",
			pc:   publish.PostContent{Text: "\n###\n---\n•   > #   Launch   Tag\nBody"},
			st:   Settings{ChannelType: ChannelTypeForum},
			want: "Launch Tag",
		},
		{
			name: "strips star plus en-dash em-dash and ordered list markers",
			pc:   publish.PostContent{Text: "1.   Update bereit. Zweiter Satz."},
			st:   Settings{ChannelType: ChannelTypeForum},
			want: "Update bereit.",
		},
		{
			name: "strips numbered paren list marker",
			pc:   publish.PostContent{Text: "12)   Wartungsfenster heute\nDetails"},
			st:   Settings{ChannelType: ChannelTypeForum},
			want: "Wartungsfenster heute",
		},
		{
			name: "does not split on ordinal date or abbreviations or URL",
			pc:   publish.PostContent{Text: "Am 1. Mai erklärt Dr. Müller z. B. alles zu v2.0 unter https://zenit.example/news. Mehr folgt."},
			st:   Settings{ChannelType: ChannelTypeForum},
			want: "Am 1. Mai erklärt Dr. Müller z. B. alles zu v2.0 unter https://zenit.example/news.",
		},
		{
			name: "preserves bold hashtags negative numbers and decimals",
			pc:   publish.PostContent{Text: "**Bold** Start\nBody"},
			st:   Settings{ChannelType: ChannelTypeForum},
			want: "**Bold** Start",
		},
		{
			name: "preserves hashtag without space",
			pc:   publish.PostContent{Text: "#release ist live"},
			st:   Settings{ChannelType: ChannelTypeForum},
			want: "#release ist live",
		},
		{
			name: "preserves minus number without space",
			pc:   publish.PostContent{Text: "-10% Rabatt heute"},
			st:   Settings{ChannelType: ChannelTypeForum},
			want: "-10% Rabatt heute",
		},
		{
			name: "preserves plus phone prefix without space",
			pc:   publish.PostContent{Text: "+49 Support-Hotline"},
			st:   Settings{ChannelType: ChannelTypeForum},
			want: "+49 Support-Hotline",
		},
		{
			name: "falls back to Render when text only has placeholder",
			pc:   publish.PostContent{Text: "   {{link}}   ", LinkURL: "https://zenit.example/post"},
			st:   Settings{ChannelType: ChannelTypeForum},
			want: "https://zenit.example/post",
		},
		{
			name: "falls back to defaultThreadName when empty",
			pc:   publish.PostContent{Text: "\n###\n***\n-   "},
			st:   Settings{ChannelType: ChannelTypeForum},
			want: defaultThreadName,
		},
		{
			name: "keeps explicit ThreadNameTemplate untouched",
			pc:   publish.PostContent{Text: "## Headline\nBody"},
			st:   Settings{ChannelType: ChannelTypeForum, ThreadNameTemplate: "[News] {{title}}"},
			want: "[News] ## Headline",
		},
		{
			name: "strips dash bullet after blank lines",
			pc:   publish.PostContent{Text: "   \n*  Feature   A\nFeature B"},
			st:   Settings{ChannelType: ChannelTypeForum},
			want: "Feature A",
		},
		{
			name: "strips plus bullet",
			pc:   publish.PostContent{Text: "+   Plus Punkt"},
			st:   Settings{ChannelType: ChannelTypeForum},
			want: "Plus Punkt",
		},
		{
			name: "strips en-dash bullet",
			pc:   publish.PostContent{Text: "–   Gedankenstrich Punkt"},
			st:   Settings{ChannelType: ChannelTypeForum},
			want: "Gedankenstrich Punkt",
		},
		{
			name: "strips em-dash bullet",
			pc:   publish.PostContent{Text: "—   Langer Strich Punkt"},
			st:   Settings{ChannelType: ChannelTypeForum},
			want: "Langer Strich Punkt",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := buildThreadName(tc.pc, tc.st); got != tc.want {
				t.Fatalf("buildThreadName() = %q, want %q", got, tc.want)
			}
		})
	}

	// Long multi-byte/emoji headline clamps to <=100 valid UTF-8 runes without trailing space before ellipsis.
	longText := "# " + strings.Repeat("🚀", 98) + " " + strings.Repeat("ä", 30)
	gotLong := buildThreadName(publish.PostContent{Text: longText}, Settings{ChannelType: ChannelTypeForum})
	if !utf8.ValidString(gotLong) || utf8.RuneCountInString(gotLong) > maxThreadName {
		t.Fatalf("invalid truncated forum title: len=%d valid=%v got=%q", utf8.RuneCountInString(gotLong), utf8.ValidString(gotLong), gotLong)
	}
	if !strings.HasSuffix(gotLong, "…") || strings.HasSuffix(gotLong, " …") {
		t.Fatalf("expected clean ellipsis without trailing space, got %q", gotLong)
	}

	// End-to-end forum Publish without ThreadNameTemplate sends the extracted smart title.
	var (
		mu       sync.Mutex
		gotTitle string
	)
	c, acc := setupBot(t, Settings{
		GuildID:     testGuildID,
		ChannelID:   testChannelID,
		ChannelType: ChannelTypeForum,
	}, func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Name string `json:"name"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		mu.Lock()
		gotTitle = body.Name
		mu.Unlock()
		_, _ = w.Write([]byte(`{"id":"` + testMsgID + `","channel_id":"600000000000000006"}`))
	})
	if _, err := c.Publish(context.Background(), acc, publish.PostContent{
		Text: "\n---\n##   Release   4.0!   Alle Neuerungen hier.\n\nAbsatz zwei.",
	}, "k"); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if gotTitle != "Release 4.0!" {
		t.Fatalf("forum Publish sent thread name %q, want %q", gotTitle, "Release 4.0!")
	}
}

func TestTruncateRunesPreservingLink(t *testing.T) {
	t.Run("plain content exceeding 2000 runes preserves trailing paragraph link", func(t *testing.T) {
		link := "https://zenit.example/release?utm_source=discord"
		pc := publish.PostContent{
			Text:    strings.Repeat("🚀", 2100),
			LinkURL: link,
		}
		p := buildMessagePayload(pc, Settings{}, false, false)
		if !utf8.ValidString(p.Content) {
			t.Fatal("truncated plain content is invalid UTF-8")
		}
		if n := utf8.RuneCountInString(p.Content); n > MaxLength {
			t.Fatalf("plain content length %d exceeds MaxLength %d", n, MaxLength)
		}
		if !strings.HasSuffix(p.Content, "\n\n"+link) {
			t.Fatalf("expected trailing link %q preserved, got tail %q", link, p.Content[len(p.Content)-64:])
		}
		if !strings.Contains(p.Content, "…\n\n"+link) {
			t.Fatalf("expected ellipsis before separator and link")
		}
	})

	t.Run("plain content preserves space-separated trailing link", func(t *testing.T) {
		link := "https://zenit.example/short"
		in := strings.Repeat("ä", 2050) + " " + link
		got := truncateRunesPreservingLink(in, MaxLength)
		if !utf8.ValidString(got) || utf8.RuneCountInString(got) > MaxLength {
			t.Fatalf("invalid result: len=%d valid=%v", utf8.RuneCountInString(got), utf8.ValidString(got))
		}
		if !strings.HasSuffix(got, " "+link) {
			t.Fatalf("expected trailing link preserved, got %q", got[len(got)-40:])
		}
	})

	t.Run("embed description exceeding 4096 runes preserves trailing link", func(t *testing.T) {
		link := "https://zenit.example/deep/article?ref=bot"
		pc := publish.PostContent{
			Text:    "# Titel\n\n" + strings.Repeat("ü", 4300),
			LinkURL: link,
		}
		emb := buildRichEmbed(pc, Settings{})
		if !utf8.ValidString(emb.Description) {
			t.Fatal("truncated embed description is invalid UTF-8")
		}
		if n := utf8.RuneCountInString(emb.Description); n > maxEmbedDescription {
			t.Fatalf("embed description length %d exceeds %d", n, maxEmbedDescription)
		}
		if !strings.HasSuffix(emb.Description, "\n\n"+link) {
			t.Fatalf("expected trailing link %q preserved in embed description", link)
		}

		// Single-line embed (no title split) also preserves trailing link.
		single := buildRichEmbed(publish.PostContent{
			Text: strings.Repeat("a", 4200) + " " + link,
		}, Settings{})
		if !utf8.ValidString(single.Description) || utf8.RuneCountInString(single.Description) > maxEmbedDescription {
			t.Fatalf("single-line embed invalid: len=%d", utf8.RuneCountInString(single.Description))
		}
		if !strings.HasSuffix(single.Description, " "+link) {
			t.Fatalf("expected trailing link preserved in single-line embed description")
		}
	})

	t.Run("inline URL at cut boundary is never sliced in half", func(t *testing.T) {
		inlineURL := "https://zenit.example/very-long-url-that-crosses-the-boundary"
		in := strings.Repeat("a", 1980) + " " + inlineURL + " tail text that pushes past limit"
		got := truncateRunesPreservingLink(in, MaxLength)
		if !utf8.ValidString(got) || utf8.RuneCountInString(got) > MaxLength {
			t.Fatalf("invalid result: len=%d valid=%v", utf8.RuneCountInString(got), utf8.ValidString(got))
		}
		if strings.Contains(got, "https://") {
			t.Fatalf("expected boundary URL backed up completely, got tail %q", got[len(got)-40:])
		}
		if !strings.HasSuffix(got, "…") {
			t.Fatalf("expected ellipsis suffix, got %q", got[len(got)-10:])
		}
	})

	t.Run("edge cases: exact-max link, oversized link, trailing whitespace, CRLF", func(t *testing.T) {
		exactLink := "https://ex.de/" + strings.Repeat("p", MaxLength-len("https://ex.de/"))
		if got := truncateRunesPreservingLink("intro "+exactLink, MaxLength); got != exactLink {
			t.Fatalf("exact-max link: got len=%d, want exact link", utf8.RuneCountInString(got))
		}

		oversizedLink := "https://ex.de/" + strings.Repeat("p", MaxLength+50)
		gotOver := truncateRunesPreservingLink("Kurztext\n\n"+oversizedLink, MaxLength)
		if gotOver != "Kurztext" || strings.Contains(gotOver, "https://") {
			t.Fatalf("oversized link should drop un-fittable URL cleanly, got %q", gotOver)
		}

		padded := strings.Repeat("a", MaxLength-5) + strings.Repeat(" ", 20)
		if got := truncateRunesPreservingLink(padded, MaxLength); got != strings.Repeat("a", MaxLength-5) {
			t.Fatalf("trailing whitespace should trim without ellipsis, got len=%d", utf8.RuneCountInString(got))
		}

		link := "https://zenit.example/crlf"
		crlfIn := strings.Repeat("x", 2050) + "\r\n\r\n" + link
		gotCRLF := truncateRunesPreservingLink(crlfIn, MaxLength)
		if utf8.RuneCountInString(gotCRLF) > MaxLength || !strings.HasSuffix(gotCRLF, "\n\n"+link) {
			t.Fatalf("CRLF separator not preserved: len=%d", utf8.RuneCountInString(gotCRLF))
		}
	})
}
