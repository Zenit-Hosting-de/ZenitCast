package mastodon

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
)

const accessToken = "access-token-SECRET"

func setup(t *testing.T, h http.HandlerFunc) (*Connector, publish.Account, string) {
	t.Helper()
	// Instance metadata is not part of these tests: answer 404 so the
	// connector falls back to the stock limits.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v2/instance" || r.URL.Path == "/api/v1/instance" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		h(w, r)
	}))
	t.Cleanup(srv.Close)
	settings, _ := json.Marshal(Settings{InstanceURL: srv.URL + "/", Visibility: "unlisted", Language: "de"})
	creds, _ := json.Marshal(Credentials{AccessToken: accessToken})
	return New(Options{AllowInsecureHTTP: true}), publish.Account{Platform: "mastodon", Settings: settings, Credentials: creds}, srv.URL
}

func TestPublishSuccess(t *testing.T) {
	var mu sync.Mutex
	var body statusBody
	c, acc, _ := setup(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/api/v1/statuses" {
			t.Errorf("unexpected %s %s", r.Method, r.URL)
		}
		if got := r.Header.Get("Idempotency-Key"); got != "pub-123" {
			t.Errorf("Idempotency-Key = %q", got)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer "+accessToken {
			t.Errorf("Authorization = %q", got)
		}
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		_ = json.Unmarshal(b, &body)
		mu.Unlock()
		_, _ = w.Write([]byte(`{"id":"1101","url":"https://social.example/@me/1101","uri":"https://social.example/users/me/statuses/1101"}`))
	})
	res, err := c.Publish(context.Background(), acc, publish.PostContent{Text: "Neu", LinkURL: "https://ex.com", Hashtags: []string{"news"}}, "pub-123")
	if err != nil {
		t.Fatal(err)
	}
	if res.ExternalID != "1101" || res.URL != "https://social.example/@me/1101" {
		t.Fatalf("res %+v", res)
	}
	mu.Lock()
	gotBody := body
	mu.Unlock()
	if gotBody.Status != "Neu\n\nhttps://ex.com\n\n#news" || gotBody.Visibility != "unlisted" || gotBody.Language != "de" {
		t.Fatalf("body %+v", gotBody)
	}
}

func TestPublishErrors(t *testing.T) {
	tests := []struct {
		name      string
		status    int
		header    map[string]string
		body      string
		transient bool
		code      string
	}{
		{"401", 401, nil, `{"error":"The access token is invalid"}`, false, publish.CodeAuth},
		{"422", 422, nil, `{"error":"Validation failed: Text character limit of 500 exceeded"}`, false, publish.CodeRejected},
		{"429", 429, map[string]string{"Retry-After": "30"}, `{"error":"Too many requests"}`, true, publish.CodeRateLimit},
		{"500", 500, nil, `{"error":"boom"}`, true, publish.CodeServer},
		{"503", 503, nil, ``, true, publish.CodeServer},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, acc, _ := setup(t, func(w http.ResponseWriter, r *http.Request) {
				for k, v := range tt.header {
					w.Header().Set(k, v)
				}
				w.WriteHeader(tt.status)
				_, _ = w.Write([]byte(tt.body))
			})
			_, err := c.Publish(context.Background(), acc, publish.PostContent{Text: "x"}, "k")
			if err == nil || publish.IsTransient(err) != tt.transient || publish.ErrorCode(err) != tt.code {
				t.Fatalf("got %v transient=%v code=%s", err, publish.IsTransient(err), publish.ErrorCode(err))
			}
			if tt.status == 429 {
				if d, ok := publish.RetryAfter(err); !ok || d.Seconds() != 30 {
					t.Fatalf("retry after %v", d)
				}
			}
			if strings.Contains(err.Error(), accessToken) {
				t.Fatalf("token leaked: %v", err)
			}
		})
	}
}

func TestIdempotentRetry(t *testing.T) {
	// Emulates the instance: same key returns the same status.
	var mu sync.Mutex
	seen := map[string]string{}
	n := 0
	c, acc, _ := setup(t, func(w http.ResponseWriter, r *http.Request) {
		key := r.Header.Get("Idempotency-Key")
		mu.Lock()
		id, ok := seen[key]
		if !ok {
			n++
			id = string(rune('0' + n))
			seen[key] = id
		}
		mu.Unlock()
		_, _ = w.Write([]byte(`{"id":"` + id + `"}`))
	})
	a, _ := c.Publish(context.Background(), acc, publish.PostContent{Text: "x"}, "same")
	b, _ := c.Publish(context.Background(), acc, publish.PostContent{Text: "x"}, "same")
	mu.Lock()
	gotN := n
	mu.Unlock()
	if a.ExternalID != b.ExternalID || gotN != 1 {
		t.Fatalf("a=%v b=%v n=%d", a, b, gotN)
	}
}

func TestValidate(t *testing.T) {
	c := New(Options{})
	long := "https://example.com/" + strings.Repeat("x", 300)
	// 470 chars + "\n\n" + link(23) = 495 ≤ 500 although the URL is long.
	if is := c.Validate(publish.PostContent{Text: strings.Repeat("a", 470), LinkURL: long}); len(is) != 0 {
		t.Fatalf("issues %v", is)
	}
	is := c.Validate(publish.PostContent{Text: strings.Repeat("a", 480), LinkURL: long})
	if len(is) != 1 || is[0].Code != publish.IssueTooLong {
		t.Fatalf("issues %v", is)
	}
	is = c.Validate(publish.PostContent{Text: "a", LinkURL: "javascript:alert(1)"})
	if len(is) != 1 || is[0].Code != publish.IssueLink {
		t.Fatalf("issues %v", is)
	}
}

func TestPublishTooLongIsRejectedLocally(t *testing.T) {
	var called atomic.Bool
	c, acc, _ := setup(t, func(http.ResponseWriter, *http.Request) { called.Store(true) })
	_, err := c.Publish(context.Background(), acc, publish.PostContent{Text: strings.Repeat("a", 501)}, "k")
	if publish.ErrorCode(err) != publish.CodeInvalidContent || called.Load() {
		t.Fatalf("err=%v called=%v", err, called.Load())
	}
}

func TestFetchMetrics(t *testing.T) {
	c, acc, _ := setup(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/statuses/1101":
			_, _ = w.Write([]byte(`{"id":"1101","favourites_count":5,"reblogs_count":2,"replies_count":1}`))
		default:
			w.WriteHeader(404)
			_, _ = w.Write([]byte(`{"error":"Record not found"}`))
		}
	})
	m, err := c.FetchMetrics(context.Background(), acc, "1101")
	if err != nil {
		t.Fatal(err)
	}
	if *m.Likes != 5 || *m.Shares != 2 || *m.Comments != 1 || m.Impressions != nil {
		t.Fatalf("metrics %+v", m)
	}
	if _, err := c.FetchMetrics(context.Background(), acc, "404"); publish.ErrorCode(err) != publish.CodeNotFound {
		t.Fatalf("got %v", err)
	}
	if _, err := c.FetchMetrics(context.Background(), acc, "../x"); err == nil {
		t.Fatal("path traversal accepted")
	}
}

func TestNormalizeInstanceURL(t *testing.T) {
	tests := map[string]string{
		"mastodon.social":               "https://mastodon.social",
		"https://Mastodon.Social/":      "https://mastodon.social",
		"https://mastodon.social/@me":   "https://mastodon.social",
		" https://host.example:8443/x ": "https://host.example:8443",
	}
	for in, want := range tests {
		got, err := NormalizeInstanceURL(in, false)
		if err != nil || got != want {
			t.Errorf("%q: got %q %v", in, got, err)
		}
	}
	for _, in := range []string{"", "http://mastodon.social", "ftp://x", "https://user:pw@host"} {
		if _, err := NormalizeInstanceURL(in, false); err == nil {
			t.Errorf("%q accepted", in)
		}
	}
	if _, err := NormalizeInstanceURL("http://localhost:3000", true); err != nil {
		t.Errorf("allowHTTP: %v", err)
	}
}

func TestOAuthFlow(t *testing.T) {
	const redirect = "https://zc.example/api/oauth/mastodon/callback"
	c, _, base := setup(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/apps":
			_ = r.ParseForm()
			if r.PostForm.Get("redirect_uris") != redirect || r.PostForm.Get("scopes") != DefaultScopes || r.PostForm.Get("client_name") != "ZenitCast" {
				t.Errorf("apps form %v", r.PostForm)
			}
			_, _ = w.Write([]byte(`{"client_id":"cid","client_secret":"csecret"}`))
		case "/oauth/token":
			_ = r.ParseForm()
			f := r.PostForm
			if f.Get("grant_type") != "authorization_code" || f.Get("code") != "the-code" || f.Get("client_secret") != "csecret" || f.Get("redirect_uri") != redirect {
				t.Errorf("token form %v", f)
			}
			_, _ = w.Write([]byte(`{"access_token":"newtoken","token_type":"Bearer","scope":"read","created_at":1}`))
		case "/api/v1/accounts/verify_credentials":
			if r.Header.Get("Authorization") != "Bearer newtoken" {
				t.Errorf("auth %q", r.Header.Get("Authorization"))
			}
			_, _ = w.Write([]byte(`{"id":"42","username":"zenit","acct":"zenit","display_name":"Zenit"}`))
		default:
			w.WriteHeader(404)
		}
	})
	settings, _ := json.Marshal(Settings{InstanceURL: base})
	begin, err := c.BeginOAuth(context.Background(), settings, redirect, "st4te")
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(begin.AuthorizeURL)
	q := u.Query()
	if u.Path != "/oauth/authorize" || q.Get("client_id") != "cid" || q.Get("state") != "st4te" || q.Get("redirect_uri") != redirect || q.Get("response_type") != "code" {
		t.Fatalf("authorize url %s", begin.AuthorizeURL)
	}
	if strings.Contains(begin.AuthorizeURL, "csecret") {
		t.Fatal("client secret in authorize URL")
	}

	res, err := c.CompleteOAuth(context.Background(), begin.Settings, begin.Pending, redirect, "the-code")
	if err != nil {
		t.Fatal(err)
	}
	var creds Credentials
	_ = json.Unmarshal(res.Credentials, &creds)
	var st Settings
	_ = json.Unmarshal(res.Settings, &st)
	host := strings.TrimPrefix(base, "http://")
	if creds.AccessToken != "newtoken" || creds.ClientID != "cid" || st.AccountID != "42" || res.DisplayName != "@zenit@"+host || res.ExpiresAt != nil {
		t.Fatalf("res %+v creds %+v st %+v", res, creds, st)
	}

	// The connected account works for a connection test.
	acc := publish.Account{Settings: res.Settings, Credentials: res.Credentials}
	msg, err := c.TestConnection(context.Background(), acc)
	if err != nil || msg != "Verbunden als @zenit@"+host {
		t.Fatalf("msg=%q err=%v", msg, err)
	}
}

func TestOAuthExchangeFailureRedactsCode(t *testing.T) {
	c, _, base := setup(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(400)
		_, _ = w.Write([]byte(`{"error":"invalid_grant","error_description":"code the-code-SECRET is invalid"}`))
	})
	_, err := c.ExchangeCode(context.Background(), base, App{ClientID: "cid", ClientSecret: "csecret"}, "https://r", "the-code-SECRET")
	if err == nil || publish.IsTransient(err) || strings.Contains(err.Error(), "the-code-SECRET") {
		t.Fatalf("got %v", err)
	}
}

func TestTestConnectionUnauthorized(t *testing.T) {
	c, acc, _ := setup(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(401)
		_, _ = w.Write([]byte(`{"error":"The access token was revoked"}`))
	})
	_, err := c.TestConnection(context.Background(), acc)
	if publish.ErrorCode(err) != publish.CodeAuth {
		t.Fatalf("got %v", err)
	}
}
