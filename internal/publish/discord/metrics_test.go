package discord

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
)

func setupBotMetrics(t *testing.T, h http.HandlerFunc, settings Settings) (*Connector, publish.Account, string) {
	t.Helper()
	const botToken = "bot-token-SUPER-SECRET-123"
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	creds, _ := json.Marshal(Credentials{
		Mode:     ModeBot,
		BotToken: botToken,
	})
	st, _ := json.Marshal(settings)
	conn := New(Options{
		AllowAnyHost: true,
		APIBaseURL:   srv.URL,
	})
	acc := publish.Account{
		Platform:    "discord",
		Credentials: creds,
		Settings:    st,
	}
	return conn, acc, botToken
}

func TestFetchMetricsBotFull(t *testing.T) {
	const (
		channelID = "123456789012345678"
		messageID = "987654321098765432"
	)
	var (
		mu      sync.Mutex
		gotAuth string
	)
	conn, acc, botToken := setupBotMetrics(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/channels/"+channelID+"/messages/"+messageID {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		mu.Lock()
		gotAuth = r.Header.Get("Authorization")
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"id":"` + messageID + `",
			"channel_id":"` + channelID + `",
			"flags":1,
			"reactions":[{"count":3},{"count":5},{"count":2}],
			"thread":{"id":"555555555555555555","message_count":7}
		}`))
	}, Settings{ChannelID: channelID})

	if !conn.Capabilities().Metrics {
		t.Fatal("expected Capabilities().Metrics == true")
	}

	m, err := conn.FetchMetrics(context.Background(), acc, messageID)
	if err != nil {
		t.Fatalf("FetchMetrics failed: %v", err)
	}
	mu.Lock()
	auth := gotAuth
	mu.Unlock()
	if auth != "Bot "+botToken {
		t.Fatalf("Authorization = %q, want %q", auth, "Bot "+botToken)
	}
	if m == nil {
		t.Fatal("expected non-nil metrics")
	}
	if m.Likes == nil || *m.Likes != 10 {
		t.Fatalf("Likes = %v, want 10", m.Likes)
	}
	if m.Comments == nil || *m.Comments != 7 {
		t.Fatalf("Comments = %v, want 7", m.Comments)
	}
	var raw map[string]any
	if err := json.Unmarshal(m.Raw, &raw); err != nil {
		t.Fatalf("unmarshal Raw: %v", err)
	}
	if raw["reactions"] != float64(10) || raw["crossposted"] != true || raw["thread_messages"] != float64(7) {
		t.Fatalf("unexpected Raw: %v", raw)
	}
}

func TestFetchMetricsBotZeroReactionsNoThread(t *testing.T) {
	const (
		channelID = "123456789012345678"
		messageID = "987654321098765432"
	)
	conn, acc, _ := setupBotMetrics(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"id":"` + messageID + `",
			"channel_id":"` + channelID + `",
			"flags":0,
			"reactions":[]
		}`))
	}, Settings{ChannelID: channelID})

	m, err := conn.FetchMetrics(context.Background(), acc, messageID)
	if err != nil {
		t.Fatalf("FetchMetrics failed: %v", err)
	}
	if m == nil {
		t.Fatal("expected non-nil metrics")
	}
	if m.Likes == nil || *m.Likes != 0 {
		t.Fatalf("Likes = %v, want 0", m.Likes)
	}
	if m.Comments != nil {
		t.Fatalf("Comments = %v, want nil", m.Comments)
	}
	var raw map[string]any
	if err := json.Unmarshal(m.Raw, &raw); err != nil {
		t.Fatalf("unmarshal Raw: %v", err)
	}
	if raw["reactions"] != float64(0) || raw["crossposted"] != false {
		t.Fatalf("unexpected Raw: %v", raw)
	}
	if _, exists := raw["thread_messages"]; exists {
		t.Fatalf("expected thread_messages omitted, got %v", raw)
	}
}

func TestFetchMetricsBotNotFound(t *testing.T) {
	conn, acc, _ := setupBotMetrics(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"message":"Unknown Message","code":10008}`))
	}, Settings{ChannelID: "123456789012345678"})

	m, err := conn.FetchMetrics(context.Background(), acc, "987654321098765432")
	if m != nil {
		t.Fatalf("expected nil metrics, got %+v", m)
	}
	if err == nil || publish.IsTransient(err) || publish.ErrorCode(err) != publish.CodeNotFound {
		t.Fatalf("got err=%v (transient=%v code=%s), want permanent %s",
			err, publish.IsTransient(err), publish.ErrorCode(err), publish.CodeNotFound)
	}
}

func TestFetchMetricsBotRateLimit(t *testing.T) {
	t.Run("long Retry-After returns transient error immediately", func(t *testing.T) {
		var calls atomic.Int32
		conn, acc, _ := setupBotMetrics(t, func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Retry-After", "12")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"message":"You are being rate limited.","retry_after":12}`))
		}, Settings{ChannelID: "123456789012345678"})

		m, err := conn.FetchMetrics(context.Background(), acc, "987654321098765432")
		if m != nil {
			t.Fatalf("expected nil metrics, got %+v", m)
		}
		if err == nil || !publish.IsTransient(err) || publish.ErrorCode(err) != publish.CodeRateLimit {
			t.Fatalf("got err=%v (transient=%v code=%s), want transient %s",
				err, publish.IsTransient(err), publish.ErrorCode(err), publish.CodeRateLimit)
		}
		if d, ok := publish.RetryAfter(err); !ok || d.Seconds() != 12 {
			t.Fatalf("RetryAfter = (%v, %v), want (12s, true)", d, ok)
		}
		if calls.Load() != 1 {
			t.Fatalf("expected 1 HTTP call (no inline sleep > 10s), got %d", calls.Load())
		}
	})

	t.Run("short retry_after retries GET and succeeds", func(t *testing.T) {
		var calls atomic.Int32
		conn, acc, _ := setupBotMetrics(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			if calls.Add(1) == 1 {
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = w.Write([]byte(`{"message":"You are being rate limited.","retry_after":0.01}`))
				return
			}
			_, _ = w.Write([]byte(`{"id":"987654321098765432","channel_id":"123456789012345678","reactions":[{"count":4}]}`))
		}, Settings{ChannelID: "123456789012345678"})

		m, err := conn.FetchMetrics(context.Background(), acc, "987654321098765432")
		if err != nil {
			t.Fatalf("FetchMetrics failed after retry: %v", err)
		}
		if calls.Load() != 2 {
			t.Fatalf("expected 2 HTTP calls, got %d", calls.Load())
		}
		if m == nil || m.Likes == nil || *m.Likes != 4 {
			t.Fatalf("unexpected metrics: %+v", m)
		}
	})
}

func TestFetchMetricsWebhookSkips(t *testing.T) {
	for _, mode := range []string{"", ModeWebhook} {
		name := mode
		if name == "" {
			name = "empty"
		}
		t.Run(name, func(t *testing.T) {
			var calls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				w.WriteHeader(http.StatusInternalServerError)
			}))
			t.Cleanup(srv.Close)

			creds, _ := json.Marshal(Credentials{
				Mode:       mode,
				WebhookURL: srv.URL + "/api/webhooks/123/secret",
			})
			conn := New(Options{AllowAnyHost: true, APIBaseURL: srv.URL})
			acc := publish.Account{Platform: "discord", Credentials: creds}

			m, err := conn.FetchMetrics(context.Background(), acc, "987654321098765432")
			if m != nil || err != nil {
				t.Fatalf("got (%+v, %v), want (nil, nil)", m, err)
			}
			if calls.Load() != 0 {
				t.Fatalf("expected 0 HTTP calls for webhook mode %q, got %d", mode, calls.Load())
			}
		})
	}
}

func TestFetchMetricsBotMissingChannelOrExternalID(t *testing.T) {
	t.Run("missing channelId", func(t *testing.T) {
		var calls atomic.Int32
		conn, acc, _ := setupBotMetrics(t, func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
		}, Settings{ChannelID: "   "})

		m, err := conn.FetchMetrics(context.Background(), acc, "987654321098765432")
		if m != nil || err != nil {
			t.Fatalf("got (%+v, %v), want (nil, nil)", m, err)
		}
		if calls.Load() != 0 {
			t.Fatalf("expected 0 HTTP calls, got %d", calls.Load())
		}
	})

	t.Run("missing externalID", func(t *testing.T) {
		var calls atomic.Int32
		conn, acc, _ := setupBotMetrics(t, func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
		}, Settings{ChannelID: "123456789012345678"})

		m, err := conn.FetchMetrics(context.Background(), acc, "   ")
		if m != nil || err != nil {
			t.Fatalf("got (%+v, %v), want (nil, nil)", m, err)
		}
		if calls.Load() != 0 {
			t.Fatalf("expected 0 HTTP calls, got %d", calls.Load())
		}
	})
}

func TestFetchMetricsBotSecretRedaction(t *testing.T) {
	tests := []struct {
		name   string
		status int
		code   string
	}{
		{"401 unauthorized", http.StatusUnauthorized, publish.CodeAuth},
		{"500 server error", http.StatusInternalServerError, publish.CodeServer},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			const secretToken = "bot-token-SUPER-SECRET-123"
			conn, acc, botToken := setupBotMetrics(t, func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tt.status)
				_, _ = w.Write([]byte(`{"message":"leaked Bot ` + secretToken + ` and raw ` + secretToken + `"}`))
			}, Settings{ChannelID: "123456789012345678"})

			_, err := conn.FetchMetrics(context.Background(), acc, "987654321098765432")
			if err == nil {
				t.Fatalf("expected error for HTTP %d", tt.status)
			}
			if publish.ErrorCode(err) != tt.code {
				t.Fatalf("code = %q, want %q (err=%v)", publish.ErrorCode(err), tt.code, err)
			}
			if strings.Contains(err.Error(), botToken) {
				t.Fatalf("bot token leaked in error: %v", err)
			}
		})
	}
}

func TestFetchMetricsReturnsDecodeError(t *testing.T) {
	conn := New(Options{})
	acc := publish.Account{Platform: "discord", Credentials: json.RawMessage(`{invalid-json`)}
	m, err := conn.FetchMetrics(context.Background(), acc, "987654321098765432")
	if m != nil || err == nil {
		t.Fatalf("expected decode error from FetchMetrics, got m=%+v err=%v", m, err)
	}
}

func TestFetchMetricsBotForumUsesThreadChannel(t *testing.T) {
	const (
		forumID   = "111111111111111111"
		threadID  = "222222222222222222"
		messageID = "333333333333333333"
	)
	tests := []struct {
		name        string
		settings    Settings
		externalID  string
		wantPath    string
		wantNil     bool
		wantNoCalls bool
	}{
		{
			name:       "plain messageID uses messageID as thread channel",
			settings:   Settings{ChannelID: forumID, ChannelType: ChannelTypeForum},
			externalID: messageID,
			wantPath:   "/channels/" + messageID + "/messages/" + messageID,
		},
		{
			name:       "composite threadID:messageID splits correctly",
			settings:   Settings{ChannelID: forumID, ChannelType: "  FORUM  "},
			externalID: threadID + ":" + messageID,
			wantPath:   "/channels/" + threadID + "/messages/" + messageID,
		},
		{
			name:       "empty parent channelID still resolves thread from externalID",
			settings:   Settings{ChannelID: "", ChannelType: ChannelTypeForum},
			externalID: threadID,
			wantPath:   "/channels/" + threadID + "/messages/" + threadID,
		},
		{
			name:        "malformed composite with empty threadID skips call",
			settings:    Settings{ChannelID: forumID, ChannelType: ChannelTypeForum},
			externalID:  "  :" + messageID,
			wantNil:     true,
			wantNoCalls: true,
		},
		{
			name:        "malformed composite with empty messageID skips call",
			settings:    Settings{ChannelID: forumID, ChannelType: ChannelTypeForum},
			externalID:  threadID + ":  ",
			wantNil:     true,
			wantNoCalls: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var calls atomic.Int32
			var gotPath string
			var mu sync.Mutex
			conn, acc, _ := setupBotMetrics(t, func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				mu.Lock()
				gotPath = r.URL.Path
				mu.Unlock()
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"id":"` + messageID + `","channel_id":"` + threadID + `","reactions":[{"count":6}]}`))
			}, tt.settings)

			m, err := conn.FetchMetrics(context.Background(), acc, tt.externalID)
			if err != nil {
				t.Fatalf("FetchMetrics failed: %v", err)
			}
			if tt.wantNoCalls {
				if calls.Load() != 0 {
					t.Fatalf("expected 0 HTTP calls, got %d", calls.Load())
				}
				if tt.wantNil && m != nil {
					t.Fatalf("expected nil metrics, got %+v", m)
				}
				return
			}
			mu.Lock()
			path := gotPath
			mu.Unlock()
			if path != tt.wantPath {
				t.Fatalf("request path = %q, want %q", path, tt.wantPath)
			}
			if m == nil || m.Likes == nil || *m.Likes != 6 {
				t.Fatalf("unexpected metrics: %+v", m)
			}
		})
	}
}

func TestFetchMetricsBotCorruptExternalIDReturnsNotFound(t *testing.T) {
	const channelID = "123456789012345678"
	cases := []struct {
		name       string
		settings   Settings
		externalID string
	}{
		{"text non-numeric", Settings{ChannelID: channelID, ChannelType: ChannelTypeText}, "not-a-snowflake"},
		{"text path traversal", Settings{ChannelID: channelID, ChannelType: ChannelTypeText}, "../users/@me"},
		{"text composite", Settings{ChannelID: channelID, ChannelType: ChannelTypeText}, "111:222"},
		{"forum invalid single snowflake", Settings{ChannelID: channelID, ChannelType: ChannelTypeForum}, "bad-thread"},
		{"forum invalid thread snowflake", Settings{ChannelID: channelID, ChannelType: ChannelTypeForum}, "bad:333333333333333333"},
		{"forum invalid message snowflake", Settings{ChannelID: channelID, ChannelType: ChannelTypeForum}, "222222222222222222:bad"},
		{"forum extra colon", Settings{ChannelID: channelID, ChannelType: ChannelTypeForum}, "111:222:333"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			conn, acc, _ := setupBotMetrics(t, func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				w.WriteHeader(http.StatusInternalServerError)
			}, tc.settings)

			m, err := conn.FetchMetrics(context.Background(), acc, tc.externalID)
			if m != nil {
				t.Fatalf("expected nil metrics, got %+v", m)
			}
			if publish.ErrorCode(err) != publish.CodeNotFound || publish.IsTransient(err) {
				t.Fatalf("externalID=%q: got err=%v (code=%s transient=%v), want permanent CodeNotFound",
					tc.externalID, err, publish.ErrorCode(err), publish.IsTransient(err))
			}
			if calls.Load() != 0 {
				t.Fatalf("expected 0 HTTP calls for corrupt externalID %q, got %d", tc.externalID, calls.Load())
			}
		})
	}
}
