package discord

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
)

func assertNoSecretInErrChain(t *testing.T, label string, err error, secrets ...string) {
	t.Helper()
	if err == nil {
		t.Fatalf("%s: expected error, got nil", label)
	}
	for cur := err; cur != nil; cur = errors.Unwrap(cur) {
		msg := cur.Error()
		for _, sec := range secrets {
			if sec != "" && strings.Contains(msg, sec) {
				t.Fatalf("%s: secret %q leaked in error chain: %q", label, sec, msg)
			}
		}
	}
}

func TestConcurrentPublishMetricsAndChannels(t *testing.T) {
	const (
		token     = "conc-bot-token-SECRET-987654"
		whSecret  = "conc-webhook-SECRET-987654"
		guildID   = "100000000000000010"
		botUserID = "200000000000000020"
		textChID  = "300000000000000030"
		annChID   = "300000000000000031"
		forumChID = "300000000000000032"
		catID     = "400000000000000040"
		roleID    = "500000000000000050"
	)

	var (
		mu              sync.Mutex
		nextMsgID       int64 = 700000000000000000
		createdTextMsgs []string
		crosspostedIDs  []string
		forumNames      []string
		webhookPosts    int
		metricsAttempts = map[string]int{}
		rolesAttempts   atomic.Int32
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/channels/"+textChID+"/messages":
			mu.Lock()
			nextMsgID++
			id := fmt.Sprintf("%d", nextMsgID)
			createdTextMsgs = append(createdTextMsgs, id)
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(Message{ID: id, ChannelID: textChID, GuildID: guildID})

		case r.Method == http.MethodPost && r.URL.Path == "/channels/"+annChID+"/messages":
			mu.Lock()
			nextMsgID++
			id := fmt.Sprintf("%d", nextMsgID)
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(Message{ID: id, ChannelID: annChID, GuildID: guildID})

		case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/channels/"+annChID+"/messages/") && strings.HasSuffix(r.URL.Path, "/crosspost"):
			trimmed := strings.TrimPrefix(r.URL.Path, "/channels/"+annChID+"/messages/")
			id := strings.TrimSuffix(trimmed, "/crosspost")
			mu.Lock()
			crosspostedIDs = append(crosspostedIDs, id)
			mu.Unlock()
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{}`))

		case r.Method == http.MethodPost && r.URL.Path == "/channels/"+forumChID+"/threads":
			ct := r.Header.Get("Content-Type")
			var payloadJSON string
			if strings.HasPrefix(ct, "multipart/form-data") {
				_, params, err := mime.ParseMediaType(ct)
				if err != nil {
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				mr := multipart.NewReader(r.Body, params["boundary"])
				for {
					p, err := mr.NextPart()
					if errors.Is(err, io.EOF) {
						break
					}
					if err != nil {
						w.WriteHeader(http.StatusBadRequest)
						return
					}
					if p.FormName() == "payload_json" {
						b, _ := io.ReadAll(p)
						payloadJSON = string(b)
					}
					_ = p.Close()
				}
			} else {
				b, _ := io.ReadAll(r.Body)
				payloadJSON = string(b)
			}
			var decoded struct {
				Name string `json:"name"`
			}
			_ = json.Unmarshal([]byte(payloadJSON), &decoded)
			mu.Lock()
			nextMsgID++
			id := fmt.Sprintf("%d", nextMsgID)
			forumNames = append(forumNames, decoded.Name)
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":       id,
				"guild_id": guildID,
				"message":  map[string]any{"id": id, "channel_id": id, "guild_id": guildID},
			})

		case r.Method == http.MethodPost && r.URL.Path == "/api/webhooks/123/"+whSecret:
			mu.Lock()
			nextMsgID++
			id := fmt.Sprintf("%d", nextMsgID)
			webhookPosts++
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(Message{ID: id, ChannelID: textChID, GuildID: guildID})

		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/channels/"+textChID+"/messages/"):
			id := strings.TrimPrefix(r.URL.Path, "/channels/"+textChID+"/messages/")
			mu.Lock()
			metricsAttempts[id]++
			attempt := metricsAttempts[id]
			mu.Unlock()
			if attempt == 1 && strings.HasSuffix(id, "0") {
				w.Header().Set("Retry-After", "0.005")
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = w.Write([]byte(`{"message":"rate limited","retry_after":0.005}`))
				return
			}
			_ = json.NewEncoder(w).Encode(Message{
				ID:        id,
				ChannelID: textChID,
				Reactions: []Reaction{{Count: 3}, {Count: 2}},
				Thread:    &ThreadInfo{ID: "99", MessageCount: 4},
			})

		case r.Method == http.MethodGet && r.URL.Path == "/guilds/"+guildID+"/channels":
			_ = json.NewEncoder(w).Encode([]RawChannel{
				{ID: catID, Name: "Cat", Type: discordChannelTypeCategory},
				{ID: textChID, Name: "general", Type: discordChannelTypeText, ParentID: catID},
				{ID: annChID, Name: "news", Type: discordChannelTypeAnnouncement, ParentID: catID},
				{ID: forumChID, Name: "forum", Type: discordChannelTypeForum, ParentID: catID},
				{ID: "999", Name: "voice", Type: 2, ParentID: catID},
			})

		case r.Method == http.MethodGet && r.URL.Path == "/guilds/"+guildID+"/roles":
			if rolesAttempts.Add(1)%5 == 1 {
				w.Header().Set("Retry-After", "0.005")
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = w.Write([]byte(`{"message":"rate limited","retry_after":0.005}`))
				return
			}
			_ = json.NewEncoder(w).Encode([]GuildRole{
				{ID: guildID, Name: "@everyone", Permissions: permStr(PermViewChannel | PermSendMessages)},
				{ID: roleID, Name: "Pub", Permissions: permStr(PermEmbedLinks | PermAttachFiles | PermManageMessages)},
			})

		case r.Method == http.MethodGet && r.URL.Path == "/guilds/"+guildID+"/members/"+botUserID:
			_ = json.NewEncoder(w).Encode(GuildMember{Roles: []string{roleID}})

		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)

	conn := New(Options{
		AllowAnyHost: true,
		APIBaseURL:   srv.URL,
	})
	botClient := NewBotClient(BotClientOptions{
		Token:        token,
		BaseURL:      srv.URL,
		AllowAnyHost: true,
	})

	mkBotAcc := func(st Settings) publish.Account {
		creds, _ := json.Marshal(Credentials{Mode: ModeBot, BotToken: token})
		rawSt, _ := json.Marshal(st)
		return publish.Account{Platform: "discord", Credentials: creds, Settings: rawSt}
	}
	textAcc := mkBotAcc(Settings{GuildID: guildID, ChannelID: textChID, ChannelType: ChannelTypeText, UseEmbed: true})
	annAcc := mkBotAcc(Settings{GuildID: guildID, ChannelID: annChID, ChannelType: ChannelTypeAnnouncement, AutoCrosspost: true})
	forumAcc := mkBotAcc(Settings{GuildID: guildID, ChannelID: forumChID, ChannelType: ChannelTypeForum, UseEmbed: true})
	whCreds, _ := json.Marshal(Credentials{WebhookURL: srv.URL + "/api/webhooks/123/" + whSecret})
	whAcc := publish.Account{Platform: "discord", Credentials: whCreds, Settings: json.RawMessage(`{"username":"ConcBot"}`)}

	const workers = 12
	errCh := make(chan error, workers*6)
	var wg sync.WaitGroup
	start := make(chan struct{})
	ctx := context.Background()

	for i := 0; i < workers; i++ {
		i := i
		wg.Add(6)

		// 1. Bot text publish
		go func() {
			defer wg.Done()
			<-start
			res, err := conn.Publish(ctx, textAcc, publish.PostContent{Text: fmt.Sprintf("Text %d\nBody", i)}, "")
			if err != nil {
				errCh <- fmt.Errorf("bot text %d: %w", i, err)
				return
			}
			if res.ExternalID == "" || !strings.Contains(res.URL, res.ExternalID) {
				errCh <- fmt.Errorf("bot text %d bad result: %+v", i, res)
			}
		}()

		// 2. Bot announcement publish with auto-crosspost
		go func() {
			defer wg.Done()
			<-start
			res, err := conn.Publish(ctx, annAcc, publish.PostContent{Text: fmt.Sprintf("Ann %d", i)}, "")
			if err != nil {
				errCh <- fmt.Errorf("bot ann %d: %w", i, err)
				return
			}
			if res.ExternalID == "" {
				errCh <- fmt.Errorf("bot ann %d empty id", i)
			}
		}()

		// 3. Bot forum publish with media & oversized alt-text
		go func() {
			defer wg.Done()
			<-start
			res, err := conn.Publish(ctx, forumAcc, publish.PostContent{
				Text: strings.Repeat("ä", 140) + "\nBody",
				Media: []publish.MediaAttachment{{
					Kind:     "image",
					MIMEType: "image/png",
					AltText:  strings.Repeat("ö", maxAttachmentDescription+50),
					Data:     []byte("PNG"),
				}},
			}, "")
			if err != nil {
				errCh <- fmt.Errorf("bot forum %d: %w", i, err)
				return
			}
			if res.ExternalID == "" {
				errCh <- fmt.Errorf("bot forum %d empty id", i)
			}
		}()

		// 4. Webhook publish
		go func() {
			defer wg.Done()
			<-start
			res, err := conn.Publish(ctx, whAcc, publish.PostContent{Text: fmt.Sprintf("Hook %d", i)}, "")
			if err != nil {
				errCh <- fmt.Errorf("webhook %d: %w", i, err)
				return
			}
			if res.ExternalID == "" {
				errCh <- fmt.Errorf("webhook %d empty id", i)
			}
		}()

		// 5. FetchMetrics (triggers 429 inline retries on IDs ending in 0)
		go func() {
			defer wg.Done()
			<-start
			msgID := fmt.Sprintf("800000000000000%03d", i)
			m, err := conn.FetchMetrics(ctx, textAcc, msgID)
			if err != nil {
				errCh <- fmt.Errorf("metrics %d: %w", i, err)
				return
			}
			if m == nil || m.Likes == nil || *m.Likes != 5 || m.Comments == nil || *m.Comments != 4 {
				errCh <- fmt.Errorf("metrics %d unexpected: %+v", i, m)
			}
		}()

		// 6. ListGuildChannelsWithPermissions (triggers 429 inline retries)
		go func() {
			defer wg.Done()
			<-start
			chs, err := botClient.ListGuildChannelsWithPermissions(ctx, guildID, botUserID)
			if err != nil {
				errCh <- fmt.Errorf("channels %d: %w", i, err)
				return
			}
			if len(chs) != 3 {
				errCh <- fmt.Errorf("channels %d got %d, want 3", i, len(chs))
				return
			}
			if chs[0].ParentName != "Cat" || !chs[0].CanSend || !chs[1].CanCrosspost || !chs[2].CanCreateThreads {
				errCh <- fmt.Errorf("channels %d unexpected perms: %+v", i, chs)
			}
		}()
	}

	close(start)
	wg.Wait()
	close(errCh)

	for err := range errCh {
		t.Error(err)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(createdTextMsgs) != workers || len(crosspostedIDs) != workers || len(forumNames) != workers || webhookPosts != workers {
		t.Fatalf("counts mismatch: text=%d crosspost=%d forum=%d webhook=%d (want %d each)",
			len(createdTextMsgs), len(crosspostedIDs), len(forumNames), webhookPosts, workers)
	}
	for _, n := range forumNames {
		if utf8.RuneCountInString(n) != maxThreadName {
			t.Fatalf("expected forum thread name clamped to %d runes, got %d (%q)", maxThreadName, utf8.RuneCountInString(n), n)
		}
	}
}

func TestZeroSecretLeaksAcrossErrorPaths(t *testing.T) {
	const (
		secretBot = "MTAxMjM0NTY3ODkw.GSECRET.BotTokenLeakCheck98765"
		secretWH  = "WebhookSecretTokenLeakCheck98765"
		guildID   = "100000000000000001"
		chID      = "200000000000000002"
		msgID     = "300000000000000003"
		botUserID = "400000000000000004"
		appID     = "500000000000000005"
	)

	modes := []struct {
		name string
		fn   func(w http.ResponseWriter, r *http.Request)
	}{
		{"400 json", func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"message":"bad: ` + secretBot + ` Bot ` + secretBot + ` ` + secretWH + `"}`))
		}},
		{"401 json", func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"message":"invalid auth Bot ` + secretBot + ` ` + secretWH + `"}`))
		}},
		{"403 error_description", func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"error_description":"forbidden for ` + secretBot + ` and ` + secretWH + `"}`))
		}},
		{"404 plain text", func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte("not found token=" + secretBot + " wh=" + secretWH))
		}},
		{"429 long retry", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Retry-After", "30")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"message":"slow down ` + secretBot + ` ` + secretWH + `","retry_after":30}`))
		}},
		{"500 plain text", func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte("crash: Bot " + secretBot + " wh=" + secretWH))
		}},
		{"502 json", func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write([]byte(`{"detail":"upstream ` + secretBot + ` ` + secretWH + `"}`))
		}},
		{"503 json", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Retry-After", "20")
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"error":"down ` + secretBot + ` ` + secretWH + `"}`))
		}},
		{"200 malformed json", func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`{invalid ` + secretBot + ` ` + secretWH))
		}},
		{"200 oversized body", func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(secretBot + secretWH + strings.Repeat("x", 1<<20+64)))
		}},
		{"hijacked connection", func(w http.ResponseWriter, r *http.Request) {
			conn, _, err := w.(http.Hijacker).Hijack()
			if err == nil {
				_ = conn.Close()
			}
		}},
	}

	for _, mode := range modes {
		mode := mode
		t.Run(mode.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(mode.fn))
			t.Cleanup(srv.Close)
			ctx := context.Background()

			bc := NewBotClient(BotClientOptions{
				Token:        secretBot,
				BaseURL:      srv.URL,
				AllowAnyHost: true,
			})
			botCalls := []struct {
				name       string
				ignores200 bool
				fn         func() error
			}{
				{"GetCurrentUser", false, func() error { _, err := bc.GetCurrentUser(ctx); return err }},
				{"ListGuilds", false, func() error { _, err := bc.ListGuilds(ctx); return err }},
				{"ListGuildChannels", false, func() error { _, err := bc.ListGuildChannels(ctx, guildID); return err }},
				{"ListGuildRoles", false, func() error { _, err := bc.ListGuildRoles(ctx, guildID); return err }},
				{"GetGuildMember", false, func() error { _, err := bc.GetGuildMember(ctx, guildID, botUserID); return err }},
				{"ListGuildChannelsWithPermissions", false, func() error { _, err := bc.ListGuildChannelsWithPermissions(ctx, guildID, botUserID); return err }},
				{"GetChannel", false, func() error { _, err := bc.GetChannel(ctx, chID); return err }},
				{"CreateChannelMessage", false, func() error {
					_, err := bc.CreateChannelMessage(ctx, chID, MessagePayload{Content: "hi"}, nil)
					return err
				}},
				{"CreateForumThread", false, func() error {
					_, err := bc.CreateForumThread(ctx, chID, "title", nil, MessagePayload{Content: "hi"}, nil)
					return err
				}},
				{"CrosspostMessage", true, func() error { return bc.CrosspostMessage(ctx, chID, msgID) }},
				{"StartThreadFromMessage", false, func() error { _, err := bc.StartThreadFromMessage(ctx, chID, msgID, "t"); return err }},
				{"EditMessage", false, func() error { _, err := bc.EditMessage(ctx, chID, msgID, MessagePayload{Content: "e"}); return err }},
				{"DeleteMessage", true, func() error { return bc.DeleteMessage(ctx, chID, msgID) }},
				{"GetMessage", false, func() error { _, err := bc.GetMessage(ctx, chID, msgID); return err }},
				{"PutGlobalCommands", false, func() error { _, err := bc.PutGlobalCommands(ctx, appID, []map[string]any{}); return err }},
				{"PutGuildCommands", false, func() error { _, err := bc.PutGuildCommands(ctx, appID, guildID, []map[string]any{}); return err }},
			}
			for _, call := range botCalls {
				err := call.fn()
				if call.ignores200 && mode.name == "200 malformed json" {
					if err != nil {
						assertNoSecretInErrChain(t, call.name, err, secretBot, "Bot "+secretBot)
					}
					continue
				}
				assertNoSecretInErrChain(t, call.name, err, secretBot, "Bot "+secretBot)
			}

			conn := New(Options{AllowAnyHost: true, APIBaseURL: srv.URL})
			botCreds, _ := json.Marshal(Credentials{Mode: ModeBot, BotToken: secretBot})
			botSt, _ := json.Marshal(Settings{GuildID: guildID, ChannelID: chID, ChannelType: ChannelTypeText})
			botAcc := publish.Account{Platform: "discord", Credentials: botCreds, Settings: botSt}

			whURL := srv.URL + "/api/webhooks/123/" + secretWH
			whCreds, _ := json.Marshal(Credentials{WebhookURL: whURL})
			whAcc := publish.Account{Platform: "discord", Credentials: whCreds}

			_, err := conn.Publish(ctx, botAcc, publish.PostContent{Text: "hi"}, "k")
			assertNoSecretInErrChain(t, "Connector.Publish(bot)", err, secretBot, "Bot "+secretBot)

			_, err = conn.TestConnection(ctx, botAcc)
			assertNoSecretInErrChain(t, "Connector.TestConnection(bot)", err, secretBot, "Bot "+secretBot)

			_, err = conn.FetchMetrics(ctx, botAcc, msgID)
			assertNoSecretInErrChain(t, "Connector.FetchMetrics(bot)", err, secretBot, "Bot "+secretBot)

			_, err = conn.Publish(ctx, whAcc, publish.PostContent{Text: "hi"}, "k")
			assertNoSecretInErrChain(t, "Connector.Publish(webhook)", err, secretWH, whURL)

			_, err = conn.TestConnection(ctx, whAcc)
			assertNoSecretInErrChain(t, "Connector.TestConnection(webhook)", err, secretWH, whURL)
		})
	}

	// BaseURL validation must never echo query/userinfo/fragment secrets.
	for _, badBase := range []string{
		"https://discord.com/api/v10?token=" + secretBot,
		"https://user:" + secretBot + "@discord.com/api/v10",
		"https://discord.com/api/v10#" + secretBot,
		"https://evil.example.com/" + secretBot,
	} {
		bc := NewBotClient(BotClientOptions{Token: secretBot, BaseURL: badBase})
		_, err := bc.GetCurrentUser(context.Background())
		assertNoSecretInErrChain(t, "bad BaseURL", err, secretBot)
	}
}

func TestPermissionsNilAndEmptyEdgeCases(t *testing.T) {
	// Empty guildID must NOT match a malformed role with empty ID.
	got := ComputeChannelPermissions("", "200", nil, []GuildRole{
		{ID: "", Name: "bad", Permissions: permStr(PermAdministrator)},
	}, RawChannel{ID: "300", Type: discordChannelTypeText})
	if got.CanSend || got.CanEmbed || got.CanAttachFiles || got.CanCreateThreads || got.CanCrosspost {
		t.Fatalf("empty guildID matched empty role.ID: %+v", got)
	}

	// Empty roles with member overwrite granting VIEW_CHANNEL | SEND_MESSAGES still works.
	got = ComputeChannelPermissions("100", "200", nil, nil, RawChannel{
		ID:   "300",
		Type: discordChannelTypeText,
		PermissionOverwrites: []PermissionOverwrite{
			{ID: "200", Type: 1, Allow: permStr(PermViewChannel | PermSendMessages)},
		},
	})
	if !got.CanSend || got.CanEmbed || got.CanAttachFiles || got.CanCreateThreads || got.CanCrosspost {
		t.Fatalf("empty roles with member overwrite got %+v", got)
	}

	// Empty botUserID must NOT match a malformed member overwrite with empty ID.
	got = ComputeChannelPermissions("100", "", []string{"", ""}, []GuildRole{
		{ID: "100", Permissions: permStr(PermViewChannel | PermSendMessages)},
	}, RawChannel{
		ID:   "300",
		Type: discordChannelTypeText,
		PermissionOverwrites: []PermissionOverwrite{
			{ID: "", Type: 1, Deny: permStr(PermViewChannel | PermSendMessages)},
		},
	})
	if !got.CanSend {
		t.Fatalf("empty botUserID matched empty overwrite ID: %+v", got)
	}

	// Nil slices and empty channel produce zero permissions.
	got = ComputeChannelPermissions("100", "200", nil, nil, RawChannel{})
	if got != (ChannelPermissions{}) {
		t.Fatalf("expected zero permissions, got %+v", got)
	}
}

func TestListGuildChannelsWithPermissionsEdgeCases(t *testing.T) {
	const guildID = "100000000000000001"
	const botID = "200000000000000002"

	var calls atomic.Int32
	c, _ := newTestBotClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		switch r.URL.Path {
		case "/guilds/" + guildID + "/channels":
			_, _ = w.Write([]byte(`null`))
		case "/guilds/" + guildID + "/roles":
			_, _ = w.Write([]byte(`null`))
		case "/guilds/" + guildID + "/members/" + botID:
			_, _ = w.Write([]byte(`{"roles":null}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}, "tok-edge-12345")

	// Invalid botUserID fails locally BEFORE any HTTP call.
	if _, err := c.ListGuildChannelsWithPermissions(context.Background(), guildID, "bad-id"); publish.ErrorCode(err) != publish.CodeInvalidAccount {
		t.Fatalf("invalid botUserID: %v", err)
	}
	if _, err := c.ListGuildChannelsWithPermissions(context.Background(), "bad-id", botID); publish.ErrorCode(err) != publish.CodeInvalidAccount {
		t.Fatalf("invalid guildID: %v", err)
	}
	if calls.Load() != 0 {
		t.Fatalf("expected 0 HTTP calls on invalid IDs, got %d", calls.Load())
	}

	// Null JSON arrays yield non-nil empty slice without panic.
	out, err := c.ListGuildChannelsWithPermissions(context.Background(), guildID, botID)
	if err != nil {
		t.Fatalf("unexpected error on null JSON lists: %v", err)
	}
	if out == nil || len(out) != 0 {
		t.Fatalf("expected empty non-nil slice, got %#v", out)
	}
}

func TestOversizedAltTextThreadNamesAndCRLFContentType(t *testing.T) {
	const (
		chID    = "500000000000000005"
		forumID = "600000000000000006"
		msgID   = "700000000000000007"
	)

	var (
		mu            sync.Mutex
		gotMsgDesc    string
		gotEditDesc   string
		gotForumName  string
		gotForumDesc  string
		gotForumTags  bool
		gotThreadName string
		gotPartCT     string
	)
	var called atomic.Int32
	c, _ := newTestBotClient(t, func(w http.ResponseWriter, r *http.Request) {
		called.Add(1)
		switch r.Method + " " + r.URL.Path {
		case "POST /channels/" + chID + "/messages":
			ct := r.Header.Get("Content-Type")
			_, params, err := mime.ParseMediaType(ct)
			if err != nil {
				t.Errorf("parse multipart: %v", err)
				return
			}
			mr := multipart.NewReader(r.Body, params["boundary"])
			for {
				p, err := mr.NextPart()
				if errors.Is(err, io.EOF) {
					break
				}
				if err != nil {
					t.Errorf("next part: %v", err)
					return
				}
				b, _ := io.ReadAll(p)
				switch p.FormName() {
				case "payload_json":
					var pl MessagePayload
					_ = json.Unmarshal(b, &pl)
					if len(pl.Attachments) > 0 {
						mu.Lock()
						gotMsgDesc = pl.Attachments[0].Description
						mu.Unlock()
					}
				case "files[0]":
					mu.Lock()
					gotPartCT = p.Header.Get("Content-Type")
					mu.Unlock()
				}
				_ = p.Close()
			}
			_ = json.NewEncoder(w).Encode(Message{ID: msgID, ChannelID: chID})

		case "PATCH /channels/" + chID + "/messages/" + msgID:
			var pl MessagePayload
			_ = json.NewDecoder(r.Body).Decode(&pl)
			if len(pl.Attachments) > 0 {
				mu.Lock()
				gotEditDesc = pl.Attachments[0].Description
				mu.Unlock()
			}
			_ = json.NewEncoder(w).Encode(Message{ID: msgID, ChannelID: chID})

		case "POST /channels/" + forumID + "/threads":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			fn, _ := body["name"].(string)
			_, ft := body["applied_tags"]
			var fd string
			if m, ok := body["message"].(map[string]any); ok {
				if atts, ok := m["attachments"].([]any); ok && len(atts) > 0 {
					if att, ok := atts[0].(map[string]any); ok {
						fd, _ = att["description"].(string)
					}
				}
			}
			mu.Lock()
			gotForumName = fn
			gotForumTags = ft
			gotForumDesc = fd
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(Message{ID: msgID, ChannelID: forumID})

		case "POST /channels/" + chID + "/messages/" + msgID + "/threads":
			var body struct {
				Name string `json:"name"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			mu.Lock()
			gotThreadName = body.Name
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(ThreadInfo{ID: "999"})
		}
	}, "tok-clamp-123456")

	ctx := context.Background()

	// Blank thread names rejected locally before HTTP call.
	if _, err := c.CreateForumThread(ctx, forumID, "   ", nil, MessagePayload{Content: "x"}, nil); publish.ErrorCode(err) != publish.CodeInvalidContent {
		t.Fatalf("blank forum thread name: %v", err)
	}
	if _, err := c.StartThreadFromMessage(ctx, chID, msgID, "\t\n "); publish.ErrorCode(err) != publish.CodeInvalidContent {
		t.Fatalf("blank thread name: %v", err)
	}
	if called.Load() != 0 {
		t.Fatalf("expected 0 HTTP calls for blank thread names, got %d", called.Load())
	}

	origAlt := "  " + strings.Repeat("ü", maxAttachmentDescription+40) + "  "
	origAtts := []MessageAttachment{{ID: 0, Filename: "a.png", Description: origAlt}}
	payload := MessagePayload{Content: "Hi", Attachments: origAtts}

	// CreateChannelMessage clamps description without mutating caller slice & strips CRLF from Content-Type.
	if _, err := c.CreateChannelMessage(ctx, chID, payload, []UploadFile{
		{Filename: "a.png", ContentType: "image/png\r\nX-Injected: evil", Data: []byte("PNG")},
	}); err != nil {
		t.Fatal(err)
	}
	if origAtts[0].Description != origAlt {
		t.Fatal("CreateChannelMessage mutated caller attachment slice")
	}
	mu.Lock()
	msgDesc, partCT := gotMsgDesc, gotPartCT
	mu.Unlock()
	if utf8.RuneCountInString(msgDesc) != maxAttachmentDescription || !utf8.ValidString(msgDesc) {
		t.Fatalf("expected msg alt-text clamped to %d valid runes, got %d", maxAttachmentDescription, utf8.RuneCountInString(msgDesc))
	}
	if strings.ContainsAny(partCT, "\r\n") {
		t.Fatalf("CRLF leaked into Content-Type header: %q", partCT)
	}

	// EditMessage clamps description.
	if _, err := c.EditMessage(ctx, chID, msgID, payload); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	editDesc := gotEditDesc
	mu.Unlock()
	if utf8.RuneCountInString(editDesc) != maxAttachmentDescription {
		t.Fatalf("expected edit alt-text clamped to %d runes, got %d", maxAttachmentDescription, utf8.RuneCountInString(editDesc))
	}

	// CreateForumThread clamps name & description and omits blank tags.
	longName := "  " + strings.Repeat("ä", maxThreadName+30) + "  "
	if _, err := c.CreateForumThread(ctx, forumID, longName, []string{"", "  "}, payload, nil); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	forumName, forumDesc, forumTags := gotForumName, gotForumDesc, gotForumTags
	mu.Unlock()
	if utf8.RuneCountInString(forumName) != maxThreadName {
		t.Fatalf("expected forum name clamped to %d runes, got %d", maxThreadName, utf8.RuneCountInString(forumName))
	}
	if utf8.RuneCountInString(forumDesc) != maxAttachmentDescription {
		t.Fatalf("expected forum alt-text clamped to %d runes, got %d", maxAttachmentDescription, utf8.RuneCountInString(forumDesc))
	}
	if forumTags {
		t.Fatal("expected applied_tags omitted when only blank tags were given")
	}

	// StartThreadFromMessage clamps name.
	if _, err := c.StartThreadFromMessage(ctx, chID, msgID, longName); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	threadName := gotThreadName
	mu.Unlock()
	if utf8.RuneCountInString(threadName) != maxThreadName {
		t.Fatalf("expected thread name clamped to %d runes, got %d", maxThreadName, utf8.RuneCountInString(threadName))
	}
}

func TestPublishBotInvalidSnowflakeBeforeAttemptGuard(t *testing.T) {
	var httpCalls, saveCalls atomic.Int32
	c, acc := setupBot(t, Settings{GuildID: testGuildID, ChannelID: "not-a-snowflake"}, func(w http.ResponseWriter, r *http.Request) {
		httpCalls.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	})
	ctx := publish.WithAttempt(context.Background(), publish.Attempt{
		Number:         1,
		FirstAttemptAt: time.Now(),
		SaveState: func(context.Context, json.RawMessage) error {
			saveCalls.Add(1)
			return nil
		},
	})
	_, err := c.Publish(ctx, acc, publish.PostContent{Text: "Hallo"}, "k")
	if publish.ErrorCode(err) != publish.CodeInvalidAccount {
		t.Fatalf("expected CodeInvalidAccount, got %v", err)
	}
	if httpCalls.Load() != 0 || saveCalls.Load() != 0 {
		t.Fatalf("expected 0 HTTP and 0 SaveState calls, got http=%d save=%d", httpCalls.Load(), saveCalls.Load())
	}
}

func TestFetchMetricsClampsNegativeCounts(t *testing.T) {
	const (
		channelID = "123456789012345678"
		messageID = "987654321098765432"
	)
	conn, acc, _ := setupBotMetrics(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{
			"id":"` + messageID + `",
			"channel_id":"` + channelID + `",
			"reactions":[{"count":-5},{"count":3}],
			"thread":{"id":"555","message_count":-2}
		}`))
	}, Settings{ChannelID: channelID})

	m, err := conn.FetchMetrics(context.Background(), acc, messageID)
	if err != nil {
		t.Fatal(err)
	}
	if m == nil || m.Likes == nil || *m.Likes != 3 || m.Comments == nil || *m.Comments != 0 {
		t.Fatalf("expected Likes=3 Comments=0, got %+v", m)
	}
}

func TestBotClient_RateLimitExhaustionAndPreCancelledContext(t *testing.T) {
	const secret = "exhaust-secret-TOKEN-12345"
	var attempts atomic.Int32
	c, _ := newTestBotClient(t, func(w http.ResponseWriter, r *http.Request) {
		attempts.Add(1)
		w.Header().Set("Retry-After", "0.005")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"message":"rate limit ` + secret + `"}`))
	}, secret)

	_, err := c.GetCurrentUser(context.Background())
	if publish.ErrorCode(err) != publish.CodeRateLimit || !publish.IsTransient(err) {
		t.Fatalf("expected transient CodeRateLimit, got %v", err)
	}
	if attempts.Load() != 1+maxRateLimitRetries {
		t.Fatalf("expected %d attempts, got %d", 1+maxRateLimitRetries, attempts.Load())
	}
	assertNoSecretInErrChain(t, "rate limit exhausted", err, secret, "Bot "+secret)

	// Pre-cancelled context fails deterministically without sleeping.
	cancelledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = c.GetCurrentUser(cancelledCtx)
	if publish.ErrorCode(err) != publish.CodeNetwork {
		t.Fatalf("expected CodeNetwork for pre-cancelled context, got %v", err)
	}
}

func TestRound3SecurityHardening(t *testing.T) {
	t.Run("ValidateWebhookURL rejects traversal, nested paths, and percent-encoded paths", func(t *testing.T) {
		badURLs := []string{
			"https://discord.com/api/webhooks/../users/@me",
			"https://discord.com/api/webhooks/not-a-snowflake/abc",
			"https://discord.com/api/webhooks/123/..",
			"https://discord.com/api/webhooks/123/.",
			"https://discord.com/api/extra/webhooks/123/abc",
			"https://discord.com/api/vfoo/webhooks/123/abc",
			"https://discord.com/api/webhooks/123/tok%2f..%2f..",
		}
		for _, raw := range badURLs {
			if err := ValidateWebhookURL(raw); err == nil {
				t.Errorf("expected ValidateWebhookURL(%q) to fail", raw)
			}
		}
	})

	t.Run("BotClient enforces default allowed_mentions parse empty on message endpoints", func(t *testing.T) {
		const chID = "500000000000000005"
		const msgID = "600000000000000006"
		const forumID = "700000000000000007"
		var sawCreate, sawForum, sawEdit atomic.Bool

		c, _ := newTestBotClient(t, func(w http.ResponseWriter, r *http.Request) {
			raw, _ := io.ReadAll(r.Body)
			switch r.Method + " " + r.URL.Path {
			case "POST /channels/" + chID + "/messages":
				sawCreate.Store(true)
				if !strings.Contains(string(raw), `"allowed_mentions":{"parse":[]}`) {
					t.Errorf("CreateChannelMessage missing empty allowed_mentions: %s", raw)
				}
				_ = json.NewEncoder(w).Encode(Message{ID: msgID, ChannelID: chID})
			case "POST /channels/" + forumID + "/threads":
				sawForum.Store(true)
				if !strings.Contains(string(raw), `"allowed_mentions":{"parse":[]}`) {
					t.Errorf("CreateForumThread missing empty allowed_mentions: %s", raw)
				}
				_ = json.NewEncoder(w).Encode(Message{ID: msgID, ChannelID: forumID})
			case "PATCH /channels/" + chID + "/messages/" + msgID:
				sawEdit.Store(true)
				if !strings.Contains(string(raw), `"allowed_mentions":{"parse":[]}`) {
					t.Errorf("EditMessage missing empty allowed_mentions: %s", raw)
				}
				_ = json.NewEncoder(w).Encode(Message{ID: msgID, ChannelID: chID})
			default:
				t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
			}
		}, "test-bot-tok-r3")

		ctx := context.Background()
		if _, err := c.CreateChannelMessage(ctx, chID, MessagePayload{Content: "@everyone"}, nil); err != nil {
			t.Fatal(err)
		}
		origAM := &AllowedMentions{Parse: nil}
		if _, err := c.CreateForumThread(ctx, forumID, "Topic", nil, MessagePayload{Content: "@here", AllowedMentions: origAM}, nil); err != nil {
			t.Fatal(err)
		}
		if origAM.Parse != nil {
			t.Fatalf("CreateForumThread mutated caller AllowedMentions pointer")
		}
		if _, err := c.EditMessage(ctx, chID, msgID, MessagePayload{Content: "@everyone"}); err != nil {
			t.Fatal(err)
		}
		if !sawCreate.Load() || !sawForum.Load() || !sawEdit.Load() {
			t.Fatalf("expected all 3 endpoints hit: create=%v forum=%v edit=%v", sawCreate.Load(), sawForum.Load(), sawEdit.Load())
		}
	})

	t.Run("sanitizeFilename and sanitizeContentType strip control chars and clamp length", func(t *testing.T) {
		longName := strings.Repeat("a", 200) + "\x00;evil.png"
		got := sanitizeFilename(longName, 0)
		if utf8.RuneCountInString(got) > maxAttachmentFilename {
			t.Fatalf("filename exceeded max length: %d", utf8.RuneCountInString(got))
		}
		if !strings.HasSuffix(got, ".png") || strings.ContainsAny(got, "\x00;\r\n\"\\/") {
			t.Fatalf("unexpected sanitized filename: %q", got)
		}
		ct := sanitizeContentType("image/png\r\n\x00\x1f\x7f")
		if ct != "image/png" {
			t.Fatalf("unexpected sanitized Content-Type: %q", ct)
		}
	})

	t.Run("GetCurrentUser and ListGuilds guard CDN URL construction", func(t *testing.T) {
		c, _ := newTestBotClient(t, func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/users/@me":
				_, _ = w.Write([]byte(`{"id":"123","username":"bot","avatar":"../../evil"}`))
			case "/users/@me/guilds":
				_, _ = w.Write([]byte(`[{"id":"../bad","name":"g","icon":"abc"}]`))
			}
		}, "test-bot-tok-cdn")

		u, err := c.GetCurrentUser(context.Background())
		if err != nil || u.AvatarURL != "" {
			t.Fatalf("expected empty AvatarURL for unsafe hash, got u=%+v err=%v", u, err)
		}
		gs, err := c.ListGuilds(context.Background())
		if err != nil || len(gs) != 1 || gs[0].IconURL != "" {
			t.Fatalf("expected empty IconURL for unsafe guild ID, got gs=%+v err=%v", gs, err)
		}
	})

	t.Run("testBotConnection validates channel snowflake before calling GetCurrentUser", func(t *testing.T) {
		var calls atomic.Int32
		c, acc := setupBot(t, Settings{GuildID: testGuildID, ChannelID: "../bad"}, func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			w.WriteHeader(http.StatusOK)
		})
		_, err := c.TestConnection(context.Background(), acc)
		if publish.ErrorCode(err) != publish.CodeInvalidAccount {
			t.Fatalf("expected CodeInvalidAccount, got %v", err)
		}
		if calls.Load() != 0 {
			t.Fatalf("expected 0 HTTP calls on invalid channelID, got %d", calls.Load())
		}
	})
}
