package discord

import (
	"context"
	"net/http"
	"strings"
	"testing"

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
