package x

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
)

const (
	accessToken  = "access-TOKEN-secret-1"
	refreshToken = "refresh-TOKEN-secret-1"
	clientSecret = "client-SECRET-value"
)

var fixedNow = time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)

type fixture struct {
	srv     *httptest.Server
	c       *Connector
	saved   []publish.OAuthResult
	savedMu sync.Mutex
}

func newFixture(t *testing.T, h http.HandlerFunc) *fixture {
	t.Helper()
	f := &fixture{}
	f.srv = httptest.NewServer(h)
	t.Cleanup(f.srv.Close)
	f.c = New(Options{
		HTTP:         publish.NewHTTP(publish.HTTPOptions{Now: func() time.Time { return fixedNow }}),
		ClientID:     "client-id",
		ClientSecret: clientSecret,
		APIBaseURL:   f.srv.URL,
		AuthBaseURL:  f.srv.URL,
		Now:          func() time.Time { return fixedNow },
		OnRefresh: func(_ context.Context, _ publish.Account, res publish.OAuthResult) error {
			f.savedMu.Lock()
			defer f.savedMu.Unlock()
			f.saved = append(f.saved, res)
			return nil
		},
	})
	return f
}

func account(t *testing.T, creds Credentials) publish.Account {
	t.Helper()
	cb, _ := json.Marshal(creds)
	return publish.Account{
		ID:          uuid.New(),
		Platform:    "x",
		DisplayName: "@zenit",
		Settings:    json.RawMessage(`{"userId":"42","username":"zenit"}`),
		Credentials: cb,
	}
}

func validCreds() Credentials {
	exp := fixedNow.Add(time.Hour)
	return Credentials{AccessToken: accessToken, ExpiresAt: &exp, RefreshToken: refreshToken}
}

func checkAuth(t *testing.T, r *http.Request, token string) {
	t.Helper()
	if got := r.Header.Get("Authorization"); got != "Bearer "+token {
		t.Errorf("authorization %q", got)
	}
}

func noSecrets(t *testing.T, err error) {
	t.Helper()
	if err == nil {
		return
	}
	for _, s := range []string{accessToken, refreshToken, clientSecret} {
		if strings.Contains(err.Error(), s) {
			t.Fatalf("secret leaked in error: %v", err)
		}
	}
}

func TestCapabilitiesAndPlatform(t *testing.T) {
	c := New(Options{})
	caps := c.Capabilities()
	if c.Platform() != "x" || caps.MaxLength != 280 || caps.LinkLength != 23 || !caps.OAuth || caps.Auth != publish.AuthOAuth || !caps.Metrics {
		t.Fatalf("caps %+v", caps)
	}
}

func TestValidate(t *testing.T) {
	c := New(Options{})
	if is := c.Validate(publish.PostContent{Text: "Hallo Welt", LinkURL: "https://example.com/" + strings.Repeat("a", 300)}); len(is) != 0 {
		t.Fatalf("long URL counts 23: %v", is)
	}
	is := c.Validate(publish.PostContent{Text: strings.Repeat("a", 281)})
	if len(is) != 1 || is[0].Code != publish.IssueTooLong || !strings.Contains(is[0].Message, "um 1 Zeichen") {
		t.Fatalf("too long: %v", is)
	}
	if is := c.Validate(publish.PostContent{Text: strings.Repeat("a", 280)}); len(is) != 0 {
		t.Fatalf("280 ok: %v", is)
	}
	// 141 CJK characters weigh 282.
	if is := c.Validate(publish.PostContent{Text: strings.Repeat("日", 141)}); len(is) != 1 || is[0].Code != publish.IssueTooLong {
		t.Fatalf("cjk: %v", is)
	}
	if is := c.Validate(publish.PostContent{Text: strings.Repeat("日", 140)}); len(is) != 0 {
		t.Fatalf("cjk 140: %v", is)
	}
	if is := c.Validate(publish.PostContent{Text: "  "}); len(is) != 1 || is[0].Code != publish.IssueEmpty {
		t.Fatalf("empty: %v", is)
	}
	if is := c.Validate(publish.PostContent{Text: "x", LinkURL: "ftp://a"}); len(is) != 1 || is[0].Code != publish.IssueLink {
		t.Fatalf("link: %v", is)
	}
}

func TestWeightedLength(t *testing.T) {
	cases := []struct {
		in   string
		want int
	}{
		{"", 0},
		{"hello", 5},
		{"Grüße äöü", 9},
		{"日本語", 6},
		{"한국어", 6},
		{"see https://example.com/a/very/long/path?with=query", 4 + 23},
		{"(see https://example.com/x).", 5 + 23 + 2},
		{"https://a.de, https://b.de", 23 + 2 + 23},
		{"visit example.com now", 6 + 23 + 4},
		{"mail me@example.com", 19},
		{"😀", 2},
		{"👍🏽", 2},
		{"👨‍👩‍👧", 2},
		{"🇩🇪", 2},
		{"❤️", 2},
		{"a—b “q”", 7},
	}
	for _, tc := range cases {
		if got := WeightedLength(tc.in); got != tc.want {
			t.Errorf("WeightedLength(%q) = %d, want %d", tc.in, got, tc.want)
		}
	}
}

func TestPublishSuccess(t *testing.T) {
	var calls int32
	f := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		if r.Method != http.MethodPost || r.URL.Path != "/2/tweets" {
			t.Errorf("unexpected %s %s", r.Method, r.URL)
		}
		checkAuth(t, r, accessToken)
		if ct := r.Header.Get("Content-Type"); ct != "application/json" {
			t.Errorf("content type %q", ct)
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body["text"] != "Neu im Blog\n\nhttps://zenit.example/p?utm_source=x\n\n#go" || len(body) != 1 {
			t.Errorf("body %v", body)
		}
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"data":{"id":"1866000000000000001","text":"Neu im Blog"}}`))
	})
	res, err := f.c.Publish(context.Background(), account(t, validCreds()),
		publish.PostContent{Text: "Neu im Blog", LinkURL: "https://zenit.example/p?utm_source=x", Hashtags: []string{"go"}}, "idem")
	if err != nil {
		t.Fatal(err)
	}
	if res.ExternalID != "1866000000000000001" || res.URL != "https://x.com/zenit/status/1866000000000000001" {
		t.Fatalf("result %+v", res)
	}
	if got := atomic.LoadInt32(&calls); got != 1 {
		t.Fatalf("calls %d", got)
	}
}

func TestPublishTooLongNoRequest(t *testing.T) {
	f := newFixture(t, func(w http.ResponseWriter, r *http.Request) { t.Errorf("unexpected request") })
	_, err := f.c.Publish(context.Background(), account(t, validCreds()), publish.PostContent{Text: strings.Repeat("日", 141)}, "")
	if publish.ErrorCode(err) != publish.CodeInvalidContent || publish.IsTransient(err) {
		t.Fatalf("err %v", err)
	}
	_, err = f.c.Publish(context.Background(), account(t, validCreds()), publish.PostContent{Text: "a", LinkURL: "javascript:x"}, "")
	if publish.ErrorCode(err) != publish.CodeInvalidContent {
		t.Fatalf("err %v", err)
	}
}

func TestPublishErrors(t *testing.T) {
	cases := []struct {
		name      string
		status    int
		header    map[string]string
		body      string
		code      string
		transient bool
		retry     time.Duration
	}{
		{"bad request", 400, nil, `{"title":"Invalid Request","detail":"One or more parameters to your request was invalid.","type":"https://api.twitter.com/2/problems/invalid-request"}`, publish.CodeRejected, false, 0},
		{"forbidden", 403, nil, `{"title":"Forbidden","detail":"You are not permitted to perform this action.","status":403}`, publish.CodeAuth, false, 0},
		{"rate limit retry-after", 429, map[string]string{"Retry-After": "120"}, `{"title":"Too Many Requests"}`, publish.CodeRateLimit, true, 120 * time.Second},
		{"rate limit no hint", 429, nil, `{"title":"Too Many Requests"}`, publish.CodeRateLimit, true, DefaultRateLimitWait},
		{"server", 503, nil, `{"title":"Service Unavailable"}`, publish.CodeServer, true, 0},
		{"server 500", 500, nil, ``, publish.CodeServer, true, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
				for k, v := range tc.header {
					w.Header().Set(k, v)
				}
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			})
			_, err := f.c.Publish(context.Background(), account(t, validCreds()), publish.PostContent{Text: "hi"}, "")
			if publish.ErrorCode(err) != tc.code || publish.IsTransient(err) != tc.transient {
				t.Fatalf("err %v code %q", err, publish.ErrorCode(err))
			}
			if d, _ := publish.RetryAfter(err); d != tc.retry {
				t.Fatalf("retry after %v", d)
			}
			noSecrets(t, err)
		})
	}
}

func TestPublishDuplicateResolved(t *testing.T) {
	f := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
		checkAuth(t, r, accessToken)
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/2/tweets":
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"detail":"You are not allowed to create a Tweet with duplicate content.","type":"about:blank","title":"Forbidden","status":403}`))
		case r.Method == http.MethodGet && r.URL.Path == "/2/users/42/tweets":
			if r.URL.Query().Get("tweet.fields") != "entities,created_at" {
				t.Errorf("query %q", r.URL.RawQuery)
			}
			_, _ = w.Write([]byte(`{"data":[
				{"id":"100","text":"other"},
				{"id":"200","text":"Tom &amp; Jerry https://t.co/abc","entities":{"urls":[{"url":"https://t.co/abc","expanded_url":"https://zenit.example/p"}]}}
			]}`))
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL)
		}
	})
	res, err := f.c.Publish(context.Background(), account(t, validCreds()),
		publish.PostContent{Text: "Tom & Jerry", LinkURL: "https://zenit.example/p"}, "")
	if err != nil {
		t.Fatal(err)
	}
	if res.ExternalID != "200" || res.URL != "https://x.com/zenit/status/200" {
		t.Fatalf("res %+v", res)
	}
}

// duplicateFixture rejects every post as duplicate content and lists an
// earlier post with the same text (created at old) and, if recent is set, a
// newer one (id 300).
func duplicateFixture(t *testing.T, old time.Time, recent *time.Time) *fixture {
	t.Helper()
	return newFixture(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/2/tweets":
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"detail":"You are not allowed to create a Tweet with duplicate content.","status":403}`))
		case r.Method == http.MethodGet && r.URL.Path == "/2/users/42/tweets":
			data := `{"id":"200","text":"Guten Morgen!","created_at":"` + old.Format(time.RFC3339) + `"}`
			if recent != nil {
				data = `{"id":"300","text":"Guten Morgen!","created_at":"` + recent.Format(time.RFC3339) + `"},` + data
			}
			_, _ = w.Write([]byte(`{"data":[` + data + `]}`))
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL)
		}
	})
}

func TestPublishDuplicateFirstAttemptRejected(t *testing.T) {
	first := time.Now()
	f := duplicateFixture(t, first.Add(-24*time.Hour), nil)
	ctx := publish.WithAttempt(context.Background(), publish.Attempt{Number: 1, FirstAttemptAt: first})
	_, err := f.c.Publish(ctx, account(t, validCreds()), publish.PostContent{Text: "Guten Morgen!"}, "k")
	if publish.ErrorCode(err) != publish.CodeRejected || publish.IsTransient(err) || !strings.Contains(err.Error(), "Duplikat") {
		t.Fatalf("err %v", err)
	}
}

func TestPublishDuplicateRetryIgnoresOlderPost(t *testing.T) {
	first := time.Now().Add(-time.Hour)
	f := duplicateFixture(t, first.Add(-24*time.Hour), nil)
	ctx := publish.WithAttempt(context.Background(), publish.Attempt{Number: 2, FirstAttemptAt: first})
	_, err := f.c.Publish(ctx, account(t, validCreds()), publish.PostContent{Text: "Guten Morgen!"}, "k")
	if publish.ErrorCode(err) != publish.CodeRejected || !strings.Contains(err.Error(), "Duplikat") {
		t.Fatalf("err %v", err)
	}
}

func TestPublishDuplicateRetryResolvesOwnPost(t *testing.T) {
	first := time.Now().Add(-time.Hour)
	recent := first.Add(10 * time.Second)
	f := duplicateFixture(t, first.Add(-24*time.Hour), &recent)
	ctx := publish.WithAttempt(context.Background(), publish.Attempt{Number: 2, FirstAttemptAt: first})
	res, err := f.c.Publish(ctx, account(t, validCreds()), publish.PostContent{Text: "Guten Morgen!"}, "k")
	if err != nil {
		t.Fatal(err)
	}
	if res.ExternalID != "300" {
		t.Fatalf("res %+v", res)
	}
}

func TestPublishDuplicateUnresolved(t *testing.T) {
	f := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"detail":"You are not allowed to create a Tweet with duplicate content.","status":403}`))
			return
		}
		w.WriteHeader(http.StatusForbidden) // tier cannot read timelines
	})
	_, err := f.c.Publish(context.Background(), account(t, validCreds()), publish.PostContent{Text: "hi"}, "")
	if publish.ErrorCode(err) != publish.CodeRejected || publish.IsTransient(err) || !strings.Contains(err.Error(), "Duplikat") {
		t.Fatalf("err %v", err)
	}
}

func TestPublishRefreshOn401(t *testing.T) {
	var posts int32
	f := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/2/tweets":
			n := atomic.AddInt32(&posts, 1)
			if n == 1 {
				checkAuth(t, r, accessToken)
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(`{"title":"Unauthorized","detail":"Unauthorized","status":401}`))
				return
			}
			checkAuth(t, r, "access-new")
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"data":{"id":"7","text":"hi"}}`))
		case "/2/oauth2/token":
			checkTokenAuth(t, r)
			if r.Form.Get("grant_type") != "refresh_token" || r.Form.Get("refresh_token") != refreshToken {
				t.Errorf("form %v", r.Form)
			}
			_, _ = w.Write([]byte(`{"token_type":"bearer","access_token":"access-new","expires_in":7200,"refresh_token":"refresh-new","scope":"tweet.read tweet.write users.read offline.access"}`))
		default:
			t.Errorf("unexpected %s", r.URL)
		}
	})
	res, err := f.c.Publish(context.Background(), account(t, validCreds()), publish.PostContent{Text: "hi"}, "")
	if err != nil || res.ExternalID != "7" {
		t.Fatalf("res %+v err %v", res, err)
	}
	if len(f.saved) != 1 {
		t.Fatalf("saved %d", len(f.saved))
	}
	var nc Credentials
	_ = json.Unmarshal(f.saved[0].Credentials, &nc)
	if nc.AccessToken != "access-new" || nc.RefreshToken != "refresh-new" || nc.ExpiresAt == nil || !nc.ExpiresAt.Equal(fixedNow.Add(2*time.Hour)) {
		t.Fatalf("new creds %+v", nc)
	}
	if string(f.saved[0].Settings) != `{"userId":"42","username":"zenit"}` {
		t.Fatalf("settings %s", f.saved[0].Settings)
	}
}

func TestPublishRefreshesExpiredToken(t *testing.T) {
	var tokenCalls int32
	f := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/2/oauth2/token":
			atomic.AddInt32(&tokenCalls, 1)
			_ = r.ParseForm()
			_, _ = w.Write([]byte(`{"access_token":"access-new","expires_in":7200,"refresh_token":"refresh-new"}`))
		case "/2/tweets":
			checkAuth(t, r, "access-new")
			_, _ = w.Write([]byte(`{"data":{"id":"8"}}`))
		}
	})
	creds := validCreds()
	exp := fixedNow.Add(time.Minute) // within the refresh leeway
	creds.ExpiresAt = &exp
	acc := account(t, creds)
	if _, err := f.c.Publish(context.Background(), acc, publish.PostContent{Text: "a"}, ""); err != nil {
		t.Fatal(err)
	}
	// A second call with the stale stored credentials (caller did not save
	// yet) reuses the rotated tokens instead of spending the old refresh
	// token again.
	if _, err := f.c.Publish(context.Background(), acc, publish.PostContent{Text: "b"}, ""); err != nil {
		t.Fatal(err)
	}
	if got := atomic.LoadInt32(&tokenCalls); got != 1 {
		t.Fatalf("token calls %d", got)
	}
}

func TestRefreshRejected(t *testing.T) {
	f := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/2/oauth2/token" {
			t.Errorf("unexpected %s", r.URL)
		}
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":"invalid_request","error_description":"Value passed for the token was invalid."}`))
	})
	creds := validCreds()
	creds.ExpiresAt = &fixedNow
	_, err := f.c.Publish(context.Background(), account(t, creds), publish.PostContent{Text: "a"}, "")
	if publish.ErrorCode(err) != publish.CodeAuth || publish.IsTransient(err) {
		t.Fatalf("err %v", err)
	}
	noSecrets(t, err)
}

func TestExpiredWithoutRefreshToken(t *testing.T) {
	f := newFixture(t, func(w http.ResponseWriter, r *http.Request) { t.Errorf("unexpected request") })
	creds := Credentials{AccessToken: accessToken, ExpiresAt: &fixedNow}
	_, err := f.c.Publish(context.Background(), account(t, creds), publish.PostContent{Text: "a"}, "")
	if publish.ErrorCode(err) != publish.CodeAuth {
		t.Fatalf("err %v", err)
	}
	_, err = f.c.Publish(context.Background(), publish.Account{}, publish.PostContent{Text: "a"}, "")
	if publish.ErrorCode(err) != publish.CodeInvalidAccount {
		t.Fatalf("err %v", err)
	}
}

func TestRefreshCredentials(t *testing.T) {
	f := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
		checkTokenAuth(t, r)
		_, _ = w.Write([]byte(`{"access_token":"access-new","expires_in":7200}`))
	})
	res, err := f.c.RefreshCredentials(context.Background(), account(t, validCreds()))
	if err != nil {
		t.Fatal(err)
	}
	var nc Credentials
	_ = json.Unmarshal(res.Credentials, &nc)
	if nc.AccessToken != "access-new" || nc.RefreshToken != refreshToken || res.ExpiresAt == nil || res.DisplayName != "@zenit" {
		t.Fatalf("res %+v creds %+v", res, nc)
	}
}

func TestFetchMetrics(t *testing.T) {
	f := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
		checkAuth(t, r, accessToken)
		if r.URL.Path != "/2/tweets/123" || r.URL.Query().Get("tweet.fields") != "public_metrics" {
			t.Errorf("unexpected %s", r.URL)
		}
		_, _ = w.Write([]byte(`{"data":{"id":"123","text":"hi","public_metrics":{"retweet_count":3,"reply_count":2,"like_count":10,"quote_count":1,"bookmark_count":4,"impression_count":500}}}`))
	})
	m, err := f.c.FetchMetrics(context.Background(), account(t, validCreds()), "123")
	if err != nil {
		t.Fatal(err)
	}
	if *m.Likes != 10 || *m.Shares != 4 || *m.Comments != 2 || *m.Impressions != 500 || m.Reach != nil || m.Clicks != nil {
		t.Fatalf("metrics %+v", m)
	}
	if !strings.Contains(string(m.Raw), `"bookmark_count":4`) {
		t.Fatalf("raw %s", m.Raw)
	}
}

func TestFetchMetricsWithoutImpressions(t *testing.T) {
	f := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"data":{"id":"123","public_metrics":{"retweet_count":0,"reply_count":0,"like_count":1,"quote_count":0}}}`))
	})
	m, err := f.c.FetchMetrics(context.Background(), account(t, validCreds()), "123")
	if err != nil || m == nil || m.Impressions != nil || *m.Likes != 1 || *m.Shares != 0 {
		t.Fatalf("m %+v err %v", m, err)
	}
}

func TestFetchMetricsGracefulNil(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		body   string
	}{
		{"forbidden tier", 403, `{"title":"Client Forbidden","reason":"client-not-enrolled","type":"https://api.twitter.com/2/problems/client-forbidden"}`},
		{"payment required", 402, `{"title":"CreditsDepleted"}`},
		{"no metrics", 200, `{"data":{"id":"123","text":"hi"}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			})
			m, err := f.c.FetchMetrics(context.Background(), account(t, validCreds()), "123")
			if m != nil || err != nil {
				t.Fatalf("m %+v err %v", m, err)
			}
		})
	}
}

func TestFetchMetricsErrors(t *testing.T) {
	f := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"errors":[{"value":"123","detail":"Could not find tweet with id: [123].","title":"Not Found Error","type":"https://api.twitter.com/2/problems/resource-not-found"}]}`))
	})
	if _, err := f.c.FetchMetrics(context.Background(), account(t, validCreds()), "123"); publish.ErrorCode(err) != publish.CodeNotFound {
		t.Fatalf("err %v", err)
	}
	if _, err := f.c.FetchMetrics(context.Background(), account(t, validCreds()), "../users/me"); publish.ErrorCode(err) != publish.CodeNotFound {
		t.Fatalf("err %v", err)
	}

	f = newFixture(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "30")
		w.WriteHeader(http.StatusTooManyRequests)
	})
	_, err := f.c.FetchMetrics(context.Background(), account(t, validCreds()), "123")
	if d, _ := publish.RetryAfter(err); publish.ErrorCode(err) != publish.CodeRateLimit || d != 30*time.Second {
		t.Fatalf("err %v", err)
	}
}

func TestTestConnection(t *testing.T) {
	f := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
		checkAuth(t, r, accessToken)
		if r.URL.Path != "/2/users/me" {
			t.Errorf("unexpected %s", r.URL)
		}
		_, _ = w.Write([]byte(`{"data":{"id":"42","name":"Zenit","username":"zenit"}}`))
	})
	msg, err := f.c.TestConnection(context.Background(), account(t, validCreds()))
	if err != nil || msg != "Verbunden als @zenit" {
		t.Fatalf("msg %q err %v", msg, err)
	}
}

func TestTestConnectionUnauthorizedAfterRefresh(t *testing.T) {
	var meCalls int32
	f := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/2/users/me":
			atomic.AddInt32(&meCalls, 1)
			w.WriteHeader(http.StatusUnauthorized)
		case "/2/oauth2/token":
			_, _ = w.Write([]byte(`{"access_token":"access-new","expires_in":7200,"refresh_token":"refresh-new"}`))
		}
	})
	_, err := f.c.TestConnection(context.Background(), account(t, validCreds()))
	if got := atomic.LoadInt32(&meCalls); publish.ErrorCode(err) != publish.CodeAuth || got != 2 {
		t.Fatalf("err %v calls %d", err, got)
	}
}

func TestRateLimitTransport(t *testing.T) {
	reset := fixedNow.Add(90 * time.Second).Unix()
	daily := fixedNow.Add(5 * time.Hour).Unix()
	for _, tc := range []struct {
		name   string
		header map[string]string
		want   time.Duration
	}{
		{"window reset", map[string]string{"X-Rate-Limit-Reset": strconv.FormatInt(reset, 10)}, 90 * time.Second},
		{"daily cap", map[string]string{"X-Rate-Limit-Reset": strconv.FormatInt(reset, 10),
			"X-User-Limit-24hour-Remaining": "0", "X-User-Limit-24hour-Reset": strconv.FormatInt(daily, 10)}, 5 * time.Hour},
		{"retry-after wins", map[string]string{"Retry-After": "7", "X-Rate-Limit-Reset": strconv.FormatInt(reset, 10)}, 7 * time.Second},
		{"past reset", map[string]string{"X-Rate-Limit-Reset": strconv.FormatInt(fixedNow.Add(-time.Minute).Unix(), 10)}, time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				for k, v := range tc.header {
					w.Header().Set(k, v)
				}
				w.WriteHeader(http.StatusTooManyRequests)
			}))
			defer srv.Close()
			now := func() time.Time { return fixedNow }
			c := New(Options{
				HTTP:       publish.NewHTTP(publish.HTTPOptions{Now: now, Transport: &RateLimitTransport{Now: now}}),
				APIBaseURL: srv.URL,
				Now:        now,
			})
			_, err := c.Publish(context.Background(), account(t, validCreds()), publish.PostContent{Text: "hi"}, "")
			if d, _ := publish.RetryAfter(err); d != tc.want || publish.ErrorCode(err) != publish.CodeRateLimit {
				t.Fatalf("retry %v err %v", d, err)
			}
		})
	}
}

func TestRateLimitTransportPassesOtherResponses(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Rate-Limit-Reset", "2000000000")
		_, _ = w.Write([]byte("ok"))
	}))
	defer srv.Close()
	req, _ := http.NewRequest(http.MethodGet, srv.URL, nil)
	resp, err := (&RateLimitTransport{}).RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.Header.Get("Retry-After") != "" {
		t.Fatalf("retry-after added to 200")
	}
	if _, err := (&RateLimitTransport{Base: errTransport{}}).RoundTrip(req); err == nil {
		t.Fatal("expected error")
	}
}

type errTransport struct{}

func (errTransport) RoundTrip(*http.Request) (*http.Response, error) { return nil, errors.New("boom") }

func TestPostURL(t *testing.T) {
	if PostURL("", "5") != "https://x.com/i/web/status/5" || PostURL("a_b", "5") != "https://x.com/a_b/status/5" {
		t.Fatal("post url")
	}
}

func TestDefaultConstruction(t *testing.T) {
	c := New(Options{})
	if c.apiBase != DefaultAPIBaseURL || c.authBase != DefaultAuthBaseURL || c.scopes != DefaultScopes || c.http == nil {
		t.Fatalf("defaults %+v", c)
	}
}

// Two app instances refresh the same expired account: the second one spends
// the already rotated refresh token, X rejects it, and the instance must
// pick up the tokens the first one stored instead of failing permanently.
func TestRefreshRotatedByOtherInstance(t *testing.T) {
	var mu sync.Mutex
	valid := map[string]bool{refreshToken: true}
	n := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/2/oauth2/token":
			_ = r.ParseForm()
			mu.Lock()
			defer mu.Unlock()
			rt := r.PostForm.Get("refresh_token")
			if !valid[rt] {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":"invalid_request"}`))
				return
			}
			delete(valid, rt)
			n++
			next := "refresh-" + strconv.Itoa(n)
			valid[next] = true
			_, _ = w.Write([]byte(`{"access_token":"access-` + strconv.Itoa(n) + `","expires_in":7200,"refresh_token":"` + next + `"}`))
		case "/2/tweets":
			_, _ = w.Write([]byte(`{"data":{"id":"8"}}`))
		}
	}))
	t.Cleanup(srv.Close)
	creds := validCreds()
	creds.ExpiresAt = &fixedNow
	acc := account(t, creds)
	var storeMu sync.Mutex
	stored := acc
	instance := func() *Connector {
		return New(Options{
			HTTP:     publish.NewHTTP(publish.HTTPOptions{Now: func() time.Time { return fixedNow }}),
			ClientID: "client-id", ClientSecret: clientSecret,
			APIBaseURL: srv.URL, AuthBaseURL: srv.URL,
			Now: func() time.Time { return fixedNow },
			OnRefresh: func(_ context.Context, a publish.Account, res publish.OAuthResult) error {
				storeMu.Lock()
				defer storeMu.Unlock()
				stored.Credentials = res.Credentials
				return nil
			},
			Reload: func(context.Context, publish.Account) (publish.Account, error) {
				storeMu.Lock()
				defer storeMu.Unlock()
				return stored, nil
			},
		})
	}
	a, b := instance(), instance()
	if _, err := a.Publish(context.Background(), acc, publish.PostContent{Text: "a"}, ""); err != nil {
		t.Fatal(err)
	}
	// b loaded the account before a stored the rotated tokens.
	if _, err := b.Publish(context.Background(), acc, publish.PostContent{Text: "b"}, ""); err != nil {
		t.Fatalf("second instance: %v", err)
	}
	mu.Lock()
	gotN := n
	mu.Unlock()
	if gotN != 1 {
		t.Fatalf("refreshes %d", gotN)
	}
}
