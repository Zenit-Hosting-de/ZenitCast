package discord

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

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
			lookups := 0
			c, acc := setup(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodPost {
					_, _ = w.Write([]byte(`{"id":"999","channel_id":"55"}`))
					return
				}
				lookups++
				tc.lookup(w)
			})
			res, err := c.Publish(context.Background(), acc, publish.PostContent{Text: "Hallo"}, "key")
			if err != nil || res.ExternalID != "999" || res.URL != "" || lookups != 1 {
				t.Fatalf("res %+v err %v lookups %d", res, err, lookups)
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
	limited := true
	c, acc := setup(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			return
		}
		if limited {
			limited = false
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
