package discord

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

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
	var got map[string]any
	c, acc := setup(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/api/webhooks/123/"+token || r.URL.Query().Get("wait") != "true" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
		}
		if ct := r.Header.Get("Content-Type"); ct != "application/json" {
			t.Errorf("content type %q", ct)
		}
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &got)
		_, _ = w.Write([]byte(`{"id":"999","channel_id":"55","guild_id":"77"}`))
	})
	res, err := c.Publish(context.Background(), acc, publish.PostContent{Text: "Hallo {{link}}", LinkURL: "https://ex.com", Hashtags: []string{"go"}}, "key")
	if err != nil {
		t.Fatal(err)
	}
	if res.ExternalID != "999" || res.URL != "https://discord.com/channels/77/55/999" {
		t.Fatalf("result %+v", res)
	}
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
	called := false
	c, acc := setup(t, func(w http.ResponseWriter, r *http.Request) { called = true })
	_, err := c.Publish(context.Background(), acc, publish.PostContent{Text: strings.Repeat("a", MaxLength+1)}, "k")
	if publish.ErrorCode(err) != publish.CodeInvalidContent || called {
		t.Fatalf("err=%v called=%v", err, called)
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
	m, err := New(Options{}).FetchMetrics(context.Background(), publish.Account{}, "1")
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
