package discord

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
)

func newTestBotClient(t *testing.T, handler http.HandlerFunc, token string) (*BotClient, *httptest.Server) {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	client := NewBotClient(BotClientOptions{
		Token:        token,
		BaseURL:      srv.URL,
		AllowAnyHost: true,
		HTTP:         publish.NewHTTP(publish.HTTPOptions{AllowInternalAddresses: true}),
	})
	return client, srv
}

func TestBotClient_BuildInviteURL(t *testing.T) {
	noCross := BuildInviteURL("1234567890", false)
	if !strings.HasPrefix(noCross, "https://discord.com/oauth2/authorize?client_id=1234567890&scope=bot%20applications.commands&permissions=") {
		t.Fatalf("unexpected invite URL: %q", noCross)
	}
	uNo, err := url.Parse(noCross)
	if err != nil {
		t.Fatal(err)
	}
	if uNo.Query().Get("permissions") != "309237763136" {
		t.Fatalf("unexpected permissions without crosspost: %s", uNo.Query().Get("permissions"))
	}

	withCross := BuildInviteURL("1234567890", true)
	uWith, err := url.Parse(withCross)
	if err != nil {
		t.Fatal(err)
	}
	if uWith.Query().Get("permissions") != "309237771328" {
		t.Fatalf("unexpected permissions with crosspost: %s", uWith.Query().Get("permissions"))
	}
}

func TestBotClient_HostAllowlistAndSnowflakeValidation(t *testing.T) {
	evil := NewBotClient(BotClientOptions{
		Token:   "super-secret-bot-token",
		BaseURL: "https://evil.example.com/api/v10",
	})
	_, err := evil.GetCurrentUser(context.Background())
	if err == nil {
		t.Fatal("expected error for untrusted host")
	}
	if publish.ErrorCode(err) != publish.CodeInvalidAccount {
		t.Fatalf("expected CodeInvalidAccount, got %q (%v)", publish.ErrorCode(err), err)
	}

	httpScheme := NewBotClient(BotClientOptions{
		Token:   "super-secret-bot-token",
		BaseURL: "http://discord.com/api/v10",
	})
	if _, err := httpScheme.GetCurrentUser(context.Background()); err == nil {
		t.Fatal("expected error for non-https Discord URL")
	}

	var called atomic.Int32
	c, _ := newTestBotClient(t, func(w http.ResponseWriter, r *http.Request) {
		called.Add(1)
		w.WriteHeader(http.StatusOK)
	}, "tok-secret")

	for _, badID := range []string{"", "../users/@me", "123/456", "abc", "123?x=1"} {
		if _, err := c.GetChannel(context.Background(), badID); publish.ErrorCode(err) != publish.CodeInvalidAccount {
			t.Fatalf("expected invalid snowflake error for %q, got %v", badID, err)
		}
		if _, err := c.ListGuildChannels(context.Background(), badID); err == nil {
			t.Fatalf("expected error for guildID %q", badID)
		}
		if _, err := c.GetGuildMember(context.Background(), "123", badID); err == nil {
			t.Fatalf("expected error for userID %q", badID)
		}
	}
	if called.Load() != 0 {
		t.Fatalf("expected 0 HTTP requests on invalid IDs, got %d", called.Load())
	}
}

func TestBotClient_SecretRedaction(t *testing.T) {
	const secretToken = "MTAxMjM0NTY3ODkwMTIzNDU2.Gabcde.SecretTokenXYZ98765"
	c, _ := newTestBotClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"message":"bad token: Bot ` + secretToken + ` and ` + secretToken + `"}`))
	}, secretToken)

	_, err := c.GetCurrentUser(context.Background())
	if err == nil {
		t.Fatal("expected 401 error")
	}
	if strings.Contains(err.Error(), secretToken) {
		t.Fatalf("secret token leaked in error: %s", err.Error())
	}
	if publish.ErrorCode(err) != publish.CodeAuth {
		t.Fatalf("expected CodeAuth, got %q", publish.ErrorCode(err))
	}
}

func TestBotClient_GetUserAndListGuildsAndChannelsWithPermissions(t *testing.T) {
	const token = "bot-token-123456"
	const guildID = "100000000000000001"
	const botID = "200000000000000002"
	const catID = "300000000000000003"
	const rolePub = "400000000000000004"

	c, _ := newTestBotClient(t, func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "Bot "+token {
			t.Errorf("unexpected Authorization header: %q", got)
		}
		switch r.Method + " " + r.URL.Path {
		case "GET /users/@me":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":          botID,
				"username":    "ZenitBot",
				"global_name": "ZenitCast Bot",
				"avatar":      "avhash",
			})
		case "GET /users/@me/guilds":
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{"id": guildID, "name": "Zenit Guild", "icon": "iconhash", "owner": true, "permissions": "8"},
			})
		case "GET /guilds/" + guildID + "/channels":
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{"id": catID, "name": "Publishing", "type": 4},
				{"id": "11", "name": "voice", "type": 2, "parent_id": catID},
				{"id": "12", "name": "general", "type": 0, "parent_id": catID, "topic": "Chat"},
				{"id": "13", "name": "news", "type": 5, "parent_id": catID},
				{
					"id": "14", "name": "updates", "type": 15, "parent_id": catID,
					"available_tags": []map[string]any{{"id": "99", "name": "Release", "emoji_name": "🚀"}},
				},
			})
		case "GET /guilds/" + guildID + "/roles":
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{"id": guildID, "name": "@everyone", "permissions": permStr(PermViewChannel | PermSendMessages)},
				{"id": rolePub, "name": "Bot", "permissions": permStr(PermEmbedLinks | PermAttachFiles | PermManageMessages)},
			})
		case "GET /guilds/" + guildID + "/members/" + botID:
			_ = json.NewEncoder(w).Encode(map[string]any{
				"roles": []string{rolePub},
			})
		default:
			http.NotFound(w, r)
		}
	}, token)

	user, err := c.GetCurrentUser(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if user.AvatarURL != "https://cdn.discordapp.com/avatars/"+botID+"/avhash.png" {
		t.Fatalf("unexpected avatar URL: %q", user.AvatarURL)
	}
	if user.GlobalName != "ZenitCast Bot" {
		t.Fatalf("unexpected global name: %q", user.GlobalName)
	}

	guilds, err := c.ListGuilds(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(guilds) != 1 || guilds[0].IconURL != "https://cdn.discordapp.com/icons/"+guildID+"/iconhash.png" {
		t.Fatalf("unexpected guilds: %+v", guilds)
	}

	channels, err := c.ListGuildChannelsWithPermissions(context.Background(), guildID, botID)
	if err != nil {
		t.Fatal(err)
	}
	if len(channels) != 3 {
		t.Fatalf("expected 3 filtered channels (text/announcement/forum), got %d: %+v", len(channels), channels)
	}
	if channels[0].Type != "text" || channels[0].ParentName != "Publishing" || channels[0].Topic != "Chat" || !channels[0].CanSend || channels[0].CanCrosspost {
		t.Fatalf("unexpected text channel info: %+v", channels[0])
	}
	if channels[1].Type != "announcement" || !channels[1].CanCrosspost {
		t.Fatalf("unexpected announcement channel info: %+v", channels[1])
	}
	if channels[2].Type != "forum" || !channels[2].CanCreateThreads || len(channels[2].AvailableTags) != 1 || channels[2].AvailableTags[0].Name != "Release" {
		t.Fatalf("unexpected forum channel info: %+v", channels[2])
	}
}

func TestBotClient_MessagesMultipartForumAndLifecycle(t *testing.T) {
	const token = "bot-token-lifecycle"
	const chID = "500000000000000005"
	const msgID = "600000000000000006"
	const forumID = "700000000000000007"
	const appID = "800000000000000008"
	const guildID = "900000000000000009"

	c, _ := newTestBotClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "POST /channels/" + chID + "/messages":
			ct := r.Header.Get("Content-Type")
			if strings.HasPrefix(ct, "multipart/form-data") {
				_, params, err := mime.ParseMediaType(ct)
				if err != nil {
					t.Fatalf("parse media type: %v", err)
				}
				mr := multipart.NewReader(r.Body, params["boundary"])
				var sawPayload, sawFile bool
				for {
					p, err := mr.NextPart()
					if errors.Is(err, io.EOF) {
						break
					}
					if err != nil {
						t.Fatalf("next part: %v", err)
					}
					data, _ := io.ReadAll(p)
					switch p.FormName() {
					case "payload_json":
						sawPayload = true
						if !strings.Contains(string(data), `"allowed_mentions":{"parse":[]}`) {
							t.Errorf("expected empty allowed_mentions parse array in payload_json: %s", data)
						}
					case "files[0]":
						sawFile = true
						if p.FileName() != "hello.png" {
							t.Errorf("unexpected filename: %q", p.FileName())
						}
						if string(data) != "png-bytes" {
							t.Errorf("unexpected file data: %q", string(data))
						}
					}
				}
				if !sawPayload || !sawFile {
					t.Fatalf("multipart missing parts: payload=%v file=%v", sawPayload, sawFile)
				}
			} else {
				raw, _ := io.ReadAll(r.Body)
				if !strings.Contains(string(raw), `"allowed_mentions":{"parse":[]}`) {
					t.Errorf("expected empty allowed_mentions parse array: %s", raw)
				}
			}
			_ = json.NewEncoder(w).Encode(Message{ID: msgID, ChannelID: chID, GuildID: guildID})

		case "POST /channels/" + forumID + "/threads":
			_, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
			if err != nil {
				t.Fatalf("parse forum multipart: %v", err)
			}
			mr := multipart.NewReader(r.Body, params["boundary"])
			var payloadRaw string
			for {
				p, err := mr.NextPart()
				if errors.Is(err, io.EOF) {
					break
				}
				if err != nil {
					t.Fatal(err)
				}
				if p.FormName() == "payload_json" {
					b, _ := io.ReadAll(p)
					payloadRaw = string(b)
				}
			}
			var decoded map[string]any
			if err := json.Unmarshal([]byte(payloadRaw), &decoded); err != nil {
				t.Fatalf("decode forum payload_json: %v", err)
			}
			if decoded["name"] != "Release 1.0" {
				t.Errorf("unexpected forum thread name: %v", decoded["name"])
			}
			if _, ok := decoded["applied_tags"]; !ok {
				t.Errorf("expected applied_tags in forum payload")
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":       "777",
				"guild_id": guildID,
				"message":  map[string]any{"id": "888", "channel_id": "777", "guild_id": guildID},
			})

		case "POST /channels/" + chID + "/messages/" + msgID + "/crosspost":
			w.WriteHeader(http.StatusOK)

		case "POST /channels/" + chID + "/messages/" + msgID + "/threads":
			var body struct {
				Name string `json:"name"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body.Name != "Discussion" {
				t.Errorf("unexpected thread name: %q", body.Name)
			}
			_ = json.NewEncoder(w).Encode(ThreadInfo{ID: "555", MessageCount: 1})

		case "PATCH /channels/" + chID + "/messages/" + msgID:
			_ = json.NewEncoder(w).Encode(Message{ID: msgID, ChannelID: chID, Content: "edited"})

		case "GET /channels/" + chID + "/messages/" + msgID:
			_ = json.NewEncoder(w).Encode(Message{
				ID:        msgID,
				ChannelID: chID,
				Reactions: []Reaction{{Count: 4}},
				Thread:    &ThreadInfo{ID: "555", MessageCount: 7},
			})

		case "DELETE /channels/" + chID + "/messages/" + msgID:
			w.WriteHeader(http.StatusNoContent)

		case "PUT /applications/" + appID + "/commands":
			_ = json.NewEncoder(w).Encode([]map[string]any{{"id": "1", "name": "status"}})

		case "PUT /applications/" + appID + "/guilds/" + guildID + "/commands":
			_ = json.NewEncoder(w).Encode([]map[string]any{{"id": "2", "name": "draft"}})

		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}, token)

	ctx := context.Background()

	// JSON message with AllowedMentions{Parse: []string{}}
	msg, err := c.CreateChannelMessage(ctx, chID, MessagePayload{
		Content:         "Hello",
		AllowedMentions: &AllowedMentions{Parse: []string{}},
	}, nil)
	if err != nil || msg.ID != msgID {
		t.Fatalf("CreateChannelMessage JSON failed: msg=%+v err=%v", msg, err)
	}

	// Multipart message with sanitized filename
	msg, err = c.CreateChannelMessage(ctx, chID, MessagePayload{
		Content:         "With file",
		Attachments:     []MessageAttachment{{ID: 0, Filename: "hello.png", Description: "alt"}},
		AllowedMentions: &AllowedMentions{Parse: []string{}},
	}, []UploadFile{{Filename: "../evil/hello.png", ContentType: "image/png", Data: []byte("png-bytes")}})
	if err != nil || msg.ID != msgID {
		t.Fatalf("CreateChannelMessage multipart failed: msg=%+v err=%v", msg, err)
	}

	// Forum thread with tags and file
	forumMsg, err := c.CreateForumThread(ctx, forumID, "Release 1.0", []string{"tag1"}, MessagePayload{
		Content: "Release notes",
	}, []UploadFile{{Filename: "cover.png", ContentType: "image/png", Data: []byte("cover")}})
	if err != nil || forumMsg.ID != "888" || forumMsg.ChannelID != "777" || forumMsg.Thread == nil || forumMsg.Thread.ID != "777" {
		t.Fatalf("CreateForumThread failed: msg=%+v err=%v", forumMsg, err)
	}

	if err := c.CrosspostMessage(ctx, chID, msgID); err != nil {
		t.Fatalf("CrosspostMessage failed: %v", err)
	}

	th, err := c.StartThreadFromMessage(ctx, chID, msgID, "Discussion")
	if err != nil || th.ID != "555" {
		t.Fatalf("StartThreadFromMessage failed: th=%+v err=%v", th, err)
	}

	edited, err := c.EditMessage(ctx, chID, msgID, MessagePayload{Content: "edited"})
	if err != nil || edited.Content != "edited" {
		t.Fatalf("EditMessage failed: msg=%+v err=%v", edited, err)
	}

	fetched, err := c.GetMessage(ctx, chID, msgID)
	if err != nil || len(fetched.Reactions) != 1 || fetched.Reactions[0].Count != 4 || fetched.Thread.MessageCount != 7 {
		t.Fatalf("GetMessage failed: msg=%+v err=%v", fetched, err)
	}

	if err := c.DeleteMessage(ctx, chID, msgID); err != nil {
		t.Fatalf("DeleteMessage failed: %v", err)
	}

	globalCmds, err := c.PutGlobalCommands(ctx, appID, []map[string]any{{"name": "status"}})
	if err != nil || len(globalCmds) != 1 {
		t.Fatalf("PutGlobalCommands failed: %v %v", globalCmds, err)
	}

	guildCmds, err := c.PutGuildCommands(ctx, appID, guildID, []map[string]any{{"name": "draft"}})
	if err != nil || len(guildCmds) != 1 {
		t.Fatalf("PutGuildCommands failed: %v %v", guildCmds, err)
	}
}

func TestBotClient_RateLimitRetryPolicy(t *testing.T) {
	const token = "bot-token-ratelimit"
	const chID = "500000000000000005"

	var getAttempts, putAttempts, deleteAttempts, postAttempts atomic.Int32
	c, _ := newTestBotClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			if getAttempts.Add(1) == 1 {
				w.Header().Set("Retry-After", "0.01")
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = w.Write([]byte(`{"message":"rate limited"}`))
				return
			}
			_ = json.NewEncoder(w).Encode(BotUser{ID: "1", Username: "ok"})
		case http.MethodPut:
			if putAttempts.Add(1) == 1 {
				w.Header().Set("X-RateLimit-Reset-After", "0.01")
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = w.Write([]byte(`{"message":"rate limited"}`))
				return
			}
			// Ensure body is replayed intact on retry.
			raw, _ := io.ReadAll(r.Body)
			if !strings.Contains(string(raw), `"ping"`) {
				t.Errorf("PUT retry lost request body: %s", raw)
			}
			_ = json.NewEncoder(w).Encode([]map[string]any{{"name": "ping"}})
		case http.MethodDelete:
			if deleteAttempts.Add(1) == 1 {
				w.Header().Set("Retry-After", "0.01")
				w.WriteHeader(http.StatusTooManyRequests)
				return
			}
			w.WriteHeader(http.StatusNoContent)
		case http.MethodPost:
			postAttempts.Add(1)
			w.Header().Set("Retry-After", "1.5")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"message":"rate limited","retry_after":1.5}`))
		}
	}, token)

	ctx := context.Background()

	if _, err := c.GetCurrentUser(ctx); err != nil {
		t.Fatalf("expected GET to retry and succeed, got %v", err)
	}
	if getAttempts.Load() != 2 {
		t.Fatalf("expected 2 GET attempts, got %d", getAttempts.Load())
	}

	if _, err := c.PutGlobalCommands(ctx, "123", []map[string]any{{"name": "ping"}}); err != nil {
		t.Fatalf("expected PUT to retry and succeed, got %v", err)
	}
	if putAttempts.Load() != 2 {
		t.Fatalf("expected 2 PUT attempts, got %d", putAttempts.Load())
	}

	if err := c.DeleteMessage(ctx, chID, "999"); err != nil {
		t.Fatalf("expected DELETE to retry and succeed, got %v", err)
	}
	if deleteAttempts.Load() != 2 {
		t.Fatalf("expected 2 DELETE attempts, got %d", deleteAttempts.Load())
	}

	// Non-idempotent POST must NEVER be retried automatically.
	_, err := c.CreateChannelMessage(ctx, chID, MessagePayload{Content: "once"}, nil)
	if err == nil {
		t.Fatal("expected 429 error from POST")
	}
	if postAttempts.Load() != 1 {
		t.Fatalf("POST must not be retried automatically, got %d attempts", postAttempts.Load())
	}
	wait, ok := publish.RetryAfter(err)
	if !ok || wait != 1500*time.Millisecond {
		t.Fatalf("expected RetryAfter 1.5s on POST 429, got %v (ok=%v)", wait, ok)
	}
}

func TestBotClient_RateLimitRespectsContextCancel(t *testing.T) {
	c, _ := newTestBotClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "5")
		w.WriteHeader(http.StatusTooManyRequests)
	}, "bot-token-cancel")

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	_, err := c.GetCurrentUser(ctx)
	if err == nil {
		t.Fatal("expected cancellation error")
	}
	if publish.ErrorCode(err) != publish.CodeNetwork {
		t.Fatalf("expected CodeNetwork on cancelled retry wait, got %q (%v)", publish.ErrorCode(err), err)
	}
}
