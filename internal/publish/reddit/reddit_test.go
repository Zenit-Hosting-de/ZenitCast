package reddit

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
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
	newToken     = "access-TOKEN-secret-2"
	refreshToken = "refresh-TOKEN-secret"
	clientSecret = "client-SECRET-value"
	userAgent    = "web:de.example.zenitcast:1.0 (by /u/zenit)"
	redirect     = "https://zc.example/api/oauth/reddit/callback"
)

var t0 = time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)

type fixture struct {
	srv       *httptest.Server
	c         *Connector
	now       time.Time
	mu        sync.Mutex
	refreshed []publish.OAuthResult
}

func newFixture(t *testing.T, h http.HandlerFunc) *fixture {
	t.Helper()
	f := &fixture{now: t0}
	f.srv = httptest.NewServer(h)
	t.Cleanup(f.srv.Close)
	f.c = New(Options{
		ClientID:     "client-id",
		ClientSecret: clientSecret,
		APIBaseURL:   f.srv.URL,
		AuthBaseURL:  f.srv.URL + "/auth",
		Now: func() time.Time {
			f.mu.Lock()
			defer f.mu.Unlock()
			return f.now
		},
		OnRefresh: func(_ context.Context, _ publish.Account, res publish.OAuthResult) error {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.refreshed = append(f.refreshed, res)
			return nil
		},
	})
	return f
}

func (f *fixture) advance(d time.Duration) {
	f.mu.Lock()
	f.now = f.now.Add(d)
	f.mu.Unlock()
}

func account(t *testing.T, st Settings, creds Credentials) publish.Account {
	t.Helper()
	sj, _ := json.Marshal(st)
	cj, _ := json.Marshal(creds)
	return publish.Account{ID: uuid.New(), Platform: "reddit", DisplayName: "u/zenit", Settings: sj, Credentials: cj}
}

func defaultAccount(t *testing.T) publish.Account {
	exp := t0.Add(time.Hour)
	return account(t, Settings{Subreddit: "r/zenit", UserAgent: userAgent, Username: "zenit"},
		Credentials{AccessToken: accessToken, ExpiresAt: &exp, RefreshToken: refreshToken, Scope: "identity read submit"})
}

func checkAPIHeaders(t *testing.T, r *http.Request, token string) {
	t.Helper()
	if got := r.Header.Get("Authorization"); got != "bearer "+token {
		t.Errorf("authorization %q", got)
	}
	if got := r.Header.Get("User-Agent"); got != userAgent {
		t.Errorf("user agent %q", got)
	}
}

func assertNoSecret(t *testing.T, err error) {
	t.Helper()
	if err == nil {
		return
	}
	for _, s := range []string{accessToken, newToken, refreshToken, clientSecret} {
		if strings.Contains(err.Error(), s) {
			t.Fatalf("secret leaked in error: %v", err)
		}
	}
}

func TestCapabilitiesAndPlatform(t *testing.T) {
	c := New(Options{})
	if c.Platform() != "reddit" {
		t.Fatal(c.Platform())
	}
	caps := c.Capabilities()
	if !caps.OAuth || caps.Auth != publish.AuthOAuth || !caps.Metrics || caps.MaxLength != MaxBodyLength || caps.DisplayName != "Reddit" {
		t.Fatalf("caps %+v", caps)
	}
}

func TestComposeAndRender(t *testing.T) {
	c := New(Options{})
	tests := []struct {
		name string
		st   Settings
		pc   publish.PostContent
		want post
	}{
		{"self with body", Settings{},
			publish.PostContent{Text: "Big news\nWe launched.\n#neu ist da", LinkURL: "https://ex.com/a", Hashtags: []string{"go"}},
			post{Kind: KindSelf, Title: "Big news", Body: "We launched.\n\\#neu ist da\n\nhttps://ex.com/a"}},
		{"auto link", Settings{},
			publish.PostContent{Text: "Read this", LinkURL: "https://ex.com/a"},
			post{Kind: KindLink, Title: "Read this", URL: "https://ex.com/a"}},
		{"auto link with placeholder", Settings{},
			publish.PostContent{Text: "Read this\n{{link}}", LinkURL: "https://ex.com/a"},
			post{Kind: KindLink, Title: "Read this", URL: "https://ex.com/a"}},
		{"forced self", Settings{Kind: "self"},
			publish.PostContent{Text: "Read this", LinkURL: "https://ex.com/a"},
			post{Kind: KindSelf, Title: "Read this", Body: "https://ex.com/a"}},
		{"forced link drops body", Settings{Kind: "link"},
			publish.PostContent{Text: "Title\nbody text", LinkURL: "https://ex.com/a"},
			post{Kind: KindLink, Title: "Title", URL: "https://ex.com/a"}},
		{"link missing", Settings{Kind: "link"},
			publish.PostContent{Text: "Title"},
			post{Kind: KindLink, Title: "Title", MissingLink: true}},
		{"first sentence", Settings{TitleSource: TitleFirstSentence},
			publish.PostContent{Text: "Hello world! More here.\nSecond line"},
			post{Kind: KindSelf, Title: "Hello world!", Body: "More here.\nSecond line"}},
		{"keep title", Settings{KeepTitleInBody: true},
			publish.PostContent{Text: "# Heading\nBody"},
			post{Kind: KindSelf, Title: "Heading", Body: "# Heading\nBody"}},
		{"leading blank lines", Settings{},
			publish.PostContent{Text: "\n\n  Spaced   title  \nx"},
			post{Kind: KindSelf, Title: "Spaced title", Body: "x"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := compose(tt.pc, tt.st)
			if got != tt.want {
				t.Fatalf("got %+v\nwant %+v", got, tt.want)
			}
		})
	}
	if got := c.Render(publish.PostContent{Text: "Read this", LinkURL: "https://ex.com/a"}); got != "Read this\n\nhttps://ex.com/a" {
		t.Fatalf("render %q", got)
	}
	if got := c.Render(publish.PostContent{Text: "T\nB", Hashtags: []string{"x"}}); got != "T\n\nB" {
		t.Fatalf("render %q", got)
	}
}

func TestValidate(t *testing.T) {
	c := New(Options{})
	if is := c.Validate(publish.PostContent{Text: "Title\nbody"}); len(is) != 0 {
		t.Fatalf("issues %v", is)
	}
	is := c.Validate(publish.PostContent{Text: "  "})
	if len(is) != 1 || is[0].Code != publish.IssueEmpty {
		t.Fatalf("issues %v", is)
	}
	is = c.Validate(publish.PostContent{Text: strings.Repeat("a", MaxTitleLength+1)})
	if len(is) != 1 || is[0].Code != publish.IssueTooLong || !strings.Contains(is[0].Message, "301") {
		t.Fatalf("issues %v", is)
	}
	if is := c.Validate(publish.PostContent{Text: strings.Repeat("a", MaxTitleLength)}); len(is) != 0 {
		t.Fatalf("exact title limit: %v", is)
	}
	is = c.Validate(publish.PostContent{Text: "T\n" + strings.Repeat("ä", MaxBodyLength+1)})
	if len(is) != 1 || is[0].Code != publish.IssueTooLong {
		t.Fatalf("issues %v", is)
	}
	if is := c.Validate(publish.PostContent{Text: "T\n" + strings.Repeat("ä", MaxBodyLength)}); len(is) != 0 {
		t.Fatalf("exact body limit: %v", is)
	}
	is = c.Validate(publish.PostContent{Text: "T", LinkURL: "ftp://x"})
	if len(is) != 1 || is[0].Code != publish.IssueLink {
		t.Fatalf("issues %v", is)
	}
	acc := account(t, Settings{Kind: KindLink}, Credentials{})
	is = c.ValidateFor(context.Background(), acc, publish.PostContent{Text: "T"})
	if len(is) != 1 || is[0].Code != publish.IssueLink {
		t.Fatalf("issues %v", is)
	}
	if got := publish.ValidateFor(context.Background(), c, &acc, publish.PostContent{Text: "T", LinkURL: "https://x.y"}); len(got) != 0 {
		t.Fatalf("issues %v", got)
	}
	if c.CapabilitiesFor(context.Background(), acc) != c.Capabilities() {
		t.Fatal("caps for")
	}
}

func TestNormalize(t *testing.T) {
	for in, want := range map[string]string{
		"zenit": "zenit", "r/zenit": "zenit", "/r/zenit/": "zenit", "https://www.reddit.com/r/Zenit_Hosting/": "Zenit_Hosting",
		"u/zenit": "u_zenit", "u_zenit": "u_zenit",
	} {
		got, err := NormalizeSubreddit(in)
		if err != nil || got != want {
			t.Errorf("%q: %q %v", in, got, err)
		}
	}
	for _, in := range []string{"", "a", "has space", "r/", "x/../y", strings.Repeat("a", 22)} {
		if _, err := NormalizeSubreddit(in); publish.ErrorCode(err) != publish.CodeInvalidAccount {
			t.Errorf("%q accepted", in)
		}
	}
	if got, _ := NormalizeFullname("abc123"); got != "t3_abc123" {
		t.Fatal(got)
	}
	if got, _ := NormalizeFullname("t3_ABC"); got != "t3_abc" {
		t.Fatal(got)
	}
	for _, in := range []string{"", "t1_abc", "abc/def", "t3_"} {
		if _, err := NormalizeFullname(in); publish.ErrorCode(err) != publish.CodeNotFound {
			t.Errorf("%q accepted", in)
		}
	}
}

func TestPublishSelf(t *testing.T) {
	var calls atomic.Int32
	f := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		checkAPIHeaders(t, r, accessToken)
		switch r.URL.Path {
		case "/r/zenit/new":
			_, _ = w.Write([]byte(`{"data":{"children":[
				{"kind":"t3","data":{"name":"t3_old","id":"old","author":"zenit","title":"Big news","created_utc":` +
				jsonNum(t0.Add(-48*time.Hour).Unix()) + `}},
				{"kind":"t3","data":{"name":"t3_oth","id":"oth","author":"other","title":"Big news","created_utc":` +
				jsonNum(t0.Unix()) + `}}]}}`))
		case "/api/submit":
			if r.Method != http.MethodPost || r.Header.Get("Content-Type") != "application/x-www-form-urlencoded" {
				t.Errorf("method %s ct %s", r.Method, r.Header.Get("Content-Type"))
			}
			_ = r.ParseForm()
			want := url.Values{
				"api_type": {"json"}, "sr": {"zenit"}, "kind": {"self"}, "title": {"Big news"},
				"text": {"We launched.\n\nhttps://ex.com/a"}, "resubmit": {"true"}, "sendreplies": {"false"},
				"raw_json": {"1"}, "nsfw": {"true"}, "flair_id": {"fl-1"},
			}
			for k, v := range want {
				if r.PostForm.Get(k) != v[0] {
					t.Errorf("form %s = %q, want %q", k, r.PostForm.Get(k), v[0])
				}
			}
			if r.PostForm.Has("url") || r.PostForm.Has("spoiler") {
				t.Errorf("unexpected fields %v", r.PostForm)
			}
			w.Header().Set("X-Ratelimit-Remaining", "99.0")
			w.Header().Set("X-Ratelimit-Reset", "300")
			_, _ = w.Write([]byte(`{"json":{"errors":[],"data":{"url":"https://www.reddit.com/r/zenit/comments/abc/big_news/","id":"abc","name":"t3_abc"}}}`))
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL)
		}
	})
	exp := t0.Add(time.Hour)
	acc := account(t, Settings{Subreddit: "zenit", UserAgent: userAgent, Username: "zenit", NSFW: true, FlairID: "fl-1", DisableReplies: true},
		Credentials{AccessToken: accessToken, ExpiresAt: &exp, RefreshToken: refreshToken})
	res, err := f.c.Publish(context.Background(), acc, publish.PostContent{Text: "Big news\nWe launched.", LinkURL: "https://ex.com/a"}, "idem-1")
	if err != nil {
		t.Fatal(err)
	}
	if res.ExternalID != "t3_abc" || res.URL != "https://www.reddit.com/r/zenit/comments/abc/big_news/" {
		t.Fatalf("res %+v", res)
	}
	if calls.Load() != 2 {
		t.Fatalf("calls %d", calls.Load())
	}
}

func jsonNum(n int64) string { b, _ := json.Marshal(n); return string(b) }

func TestPublishLinkWithoutIdempotencyKey(t *testing.T) {
	f := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/submit" {
			t.Errorf("unexpected %s", r.URL)
			return
		}
		_ = r.ParseForm()
		if r.PostForm.Get("kind") != "link" || r.PostForm.Get("url") != "https://ex.com/a" || r.PostForm.Has("text") ||
			r.PostForm.Get("sendreplies") != "true" {
			t.Errorf("form %v", r.PostForm)
		}
		_, _ = w.Write([]byte(`{"json":{"errors":[],"data":{"url":"https://ex.com/a","id":"xyz","name":"t3_xyz"}}}`))
	})
	res, err := f.c.Publish(context.Background(), defaultAccount(t), publish.PostContent{Text: "Read this", LinkURL: "https://ex.com/a"}, "")
	if err != nil {
		t.Fatal(err)
	}
	if res.ExternalID != "t3_xyz" || res.URL != "https://www.reddit.com/comments/xyz/" {
		t.Fatalf("res %+v", res)
	}
}

func TestPublishDuplicateFound(t *testing.T) {
	f := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/submit" {
			t.Errorf("must not submit a duplicate")
		}
		_, _ = w.Write([]byte(`{"data":{"children":[{"kind":"t3","data":{"name":"t3_dup","id":"dup","author":"Zenit","title":"Big news",
			"permalink":"/r/zenit/comments/dup/big_news/","created_utc":` + jsonNum(t0.Add(-time.Minute).Unix()) + `}}]}}`))
	})
	res, err := f.c.Publish(context.Background(), defaultAccount(t), publish.PostContent{Text: "Big news\nbody"}, "idem")
	if err != nil {
		t.Fatal(err)
	}
	if res.ExternalID != "t3_dup" || res.URL != "https://www.reddit.com/r/zenit/comments/dup/big_news/" {
		t.Fatalf("res %+v", res)
	}
}

func TestPublishDuplicateCheckFailureIsIgnored(t *testing.T) {
	f := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/r/zenit/new" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		_, _ = w.Write([]byte(`{"json":{"errors":[],"data":{"url":"u","id":"n1","name":"t3_n1"}}}`))
	})
	res, err := f.c.Publish(context.Background(), defaultAccount(t), publish.PostContent{Text: "T\nb"}, "idem")
	if err != nil || res.ExternalID != "t3_n1" {
		t.Fatalf("%+v %v", res, err)
	}
}

// A recurring draft posts the same title again: the first attempt of a new
// schedule entry must not return the earlier repetition's post; a retry
// still finds a post of an earlier attempt.
func TestPublishDuplicateCheckOnlyOnRetry(t *testing.T) {
	var submits atomic.Int32
	f := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/submit" {
			submits.Add(1)
			_, _ = w.Write([]byte(`{"json":{"errors":[],"data":{"url":"u","id":"n1","name":"t3_n1"}}}`))
			return
		}
		_, _ = w.Write([]byte(`{"data":{"children":[{"kind":"t3","data":{"name":"t3_old","id":"old","author":"Zenit","title":"Big news",
			"permalink":"/r/zenit/comments/old/big_news/","created_utc":` + jsonNum(t0.Add(-8*time.Hour).Unix()) + `}}]}}`))
	})
	pc := publish.PostContent{Text: "Big news\nbody"}
	ctx := publish.WithAttempt(context.Background(), publish.Attempt{Number: 1})
	res, err := f.c.Publish(ctx, defaultAccount(t), pc, "idem")
	if err != nil || res.ExternalID != "t3_n1" || submits.Load() != 1 {
		t.Fatalf("first attempt: %+v %v submits %d", res, err, submits.Load())
	}
	ctx = publish.WithAttempt(context.Background(), publish.Attempt{Number: 2})
	res, err = f.c.Publish(ctx, defaultAccount(t), pc, "idem")
	if err != nil || res.ExternalID != "t3_old" || submits.Load() != 1 {
		t.Fatalf("retry: %+v %v submits %d", res, err, submits.Load())
	}
}

func TestPublishInvalidContent(t *testing.T) {
	f := newFixture(t, func(w http.ResponseWriter, r *http.Request) { t.Errorf("unexpected request") })
	_, err := f.c.Publish(context.Background(), defaultAccount(t), publish.PostContent{Text: strings.Repeat("x", 400)}, "")
	if publish.ErrorCode(err) != publish.CodeInvalidContent || publish.IsTransient(err) {
		t.Fatalf("err %v", err)
	}
}

func TestPublishAccountErrors(t *testing.T) {
	f := newFixture(t, func(w http.ResponseWriter, r *http.Request) { t.Errorf("unexpected request") })
	ctx := context.Background()
	pc := publish.PostContent{Text: "T"}
	exp := t0.Add(time.Hour)
	cases := map[string]publish.Account{
		"no ua":       account(t, Settings{Subreddit: "zenit"}, Credentials{AccessToken: accessToken, ExpiresAt: &exp}),
		"bad ua":      account(t, Settings{Subreddit: "zenit", UserAgent: "a\nb"}, Credentials{AccessToken: accessToken, ExpiresAt: &exp}),
		"no sr":       account(t, Settings{UserAgent: userAgent}, Credentials{AccessToken: accessToken, ExpiresAt: &exp}),
		"no creds":    {ID: uuid.New(), Settings: json.RawMessage(`{"subreddit":"zenit","userAgent":"x"}`)},
		"bad setting": {ID: uuid.New(), Settings: json.RawMessage(`{"subreddit":1}`), Credentials: json.RawMessage(`{}`)},
	}
	for name, acc := range cases {
		if _, err := f.c.Publish(ctx, acc, pc, ""); publish.ErrorCode(err) != publish.CodeInvalidAccount {
			t.Errorf("%s: %v", name, err)
		}
	}
	expired := t0.Add(-time.Hour)
	acc := account(t, Settings{Subreddit: "zenit", UserAgent: userAgent}, Credentials{AccessToken: accessToken, ExpiresAt: &expired})
	if _, err := f.c.Publish(ctx, acc, pc, ""); publish.ErrorCode(err) != publish.CodeAuth {
		t.Errorf("expired without refresh: %v", err)
	}
}

func TestDefaultUserAgentOption(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("User-Agent") != "fallback:ua:1 (by /u/x)" {
			t.Errorf("ua %q", r.Header.Get("User-Agent"))
		}
		_, _ = w.Write([]byte(`{"name":"zenit"}`))
	}))
	defer srv.Close()
	c := New(Options{APIBaseURL: srv.URL, UserAgent: "fallback:ua:1 (by /u/x)"})
	acc := account(t, Settings{Subreddit: "zenit"}, Credentials{AccessToken: accessToken})
	msg, err := c.TestConnection(context.Background(), acc)
	if err != nil || msg != "Verbunden als u/zenit (r/zenit)" {
		t.Fatalf("%q %v", msg, err)
	}
}

func TestPublishSubmitErrors(t *testing.T) {
	tests := []struct {
		name      string
		body      string
		code      string
		transient bool
		retry     time.Duration
	}{
		{"ratelimit field", `{"json":{"ratelimit":42.5,"errors":[["RATELIMIT","you are doing that too much. try again in 1 minute.","ratelimit"]]}}`,
			publish.CodeRateLimit, true, 42500 * time.Millisecond},
		{"ratelimit message", `{"json":{"errors":[["RATELIMIT","Looks like you've been doing that a lot. Take a break for 9 minutes before trying again.","ratelimit"]]}}`,
			publish.CodeRateLimit, true, 9 * time.Minute},
		{"no subreddit", `{"json":{"errors":[["SUBREDDIT_NOEXIST","that subreddit doesn't exist","sr"]]}}`, publish.CodeRejected, false, 0},
		{"no selfs", `{"json":{"errors":[["NO_SELFS","this subreddit doesn't allow text posts","sr"]]}}`, publish.CodeRejected, false, 0},
		{"user required", `{"json":{"errors":[["USER_REQUIRED","please login to do that",null]]}}`, publish.CodeAuth, false, 0},
		{"no id", `{"json":{"errors":[],"data":{}}}`, publish.CodeInvalidResponse, false, 0},
		{"not json", `<html>`, publish.CodeInvalidResponse, false, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t, func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(tt.body)) })
			_, err := f.c.Publish(context.Background(), defaultAccount(t), publish.PostContent{Text: "T\nb"}, "")
			if publish.ErrorCode(err) != tt.code || publish.IsTransient(err) != tt.transient {
				t.Fatalf("err %v code %s", err, publish.ErrorCode(err))
			}
			if d, _ := publish.RetryAfter(err); d != tt.retry {
				t.Fatalf("retry %v", d)
			}
		})
	}
}

func TestHTTPErrors(t *testing.T) {
	tests := []struct {
		name      string
		status    int
		hdr       map[string]string
		code      string
		transient bool
		retry     time.Duration
	}{
		{"400", 400, nil, publish.CodeRejected, false, 0},
		{"403", 403, nil, publish.CodeAuth, false, 0},
		{"404", 404, nil, publish.CodeNotFound, false, 0},
		{"429 retry-after", 429, map[string]string{"Retry-After": "17"}, publish.CodeRateLimit, true, 17 * time.Second},
		{"429 reset header", 429, map[string]string{"X-Ratelimit-Remaining": "0", "X-Ratelimit-Reset": "120"}, publish.CodeRateLimit, true, 120 * time.Second},
		{"429 bare", 429, nil, publish.CodeRateLimit, true, defaultRateLimitWait},
		{"500", 500, nil, publish.CodeServer, true, 0},
		{"503", 503, map[string]string{"Retry-After": "5"}, publish.CodeServer, true, 5 * time.Second},
		{"400 exhausted", 400, map[string]string{"X-Ratelimit-Remaining": "0.0", "X-Ratelimit-Reset": "30"}, publish.CodeRateLimit, true, 30 * time.Second},
		{"403 exhausted", 403, map[string]string{"X-Ratelimit-Remaining": "0.0", "X-Ratelimit-Reset": "30"}, publish.CodeAuth, false, 0},
		{"404 exhausted", 404, map[string]string{"X-Ratelimit-Remaining": "0", "X-Ratelimit-Reset": "30"}, publish.CodeNotFound, false, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
				for k, v := range tt.hdr {
					w.Header().Set(k, v)
				}
				w.WriteHeader(tt.status)
				_, _ = w.Write([]byte(`{"message":"bad ` + accessToken + `"}`))
			})
			_, err := f.c.Publish(context.Background(), defaultAccount(t), publish.PostContent{Text: "T\nb"}, "")
			if publish.ErrorCode(err) != tt.code || publish.IsTransient(err) != tt.transient {
				t.Fatalf("err %v code %s", err, publish.ErrorCode(err))
			}
			if d, _ := publish.RetryAfter(err); d != tt.retry {
				t.Fatalf("retry %v", d)
			}
			assertNoSecret(t, err)
		})
	}
}

func TestRateLimitWindowBlocksUntilReset(t *testing.T) {
	var calls atomic.Int32
	f := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("X-Ratelimit-Remaining", "0")
		w.Header().Set("X-Ratelimit-Reset", "60")
		_, _ = w.Write([]byte(`{"json":{"errors":[],"data":{"id":"a","name":"t3_a"}}}`))
	})
	acc := defaultAccount(t)
	ctx := context.Background()
	if _, err := f.c.Publish(ctx, acc, publish.PostContent{Text: "T\nb"}, ""); err != nil {
		t.Fatal(err)
	}
	f.advance(20 * time.Second)
	_, err := f.c.Publish(ctx, acc, publish.PostContent{Text: "T\nb"}, "")
	if publish.ErrorCode(err) != publish.CodeRateLimit || !publish.IsTransient(err) {
		t.Fatalf("err %v", err)
	}
	if d, _ := publish.RetryAfter(err); d != 40*time.Second {
		t.Fatalf("retry %v", d)
	}
	if calls.Load() != 1 {
		t.Fatalf("calls %d", calls.Load())
	}
	// Other accounts are not affected.
	if _, err := f.c.Publish(ctx, defaultAccount(t), publish.PostContent{Text: "T\nb"}, ""); err != nil {
		t.Fatal(err)
	}
	f.advance(41 * time.Second)
	if _, err := f.c.Publish(ctx, acc, publish.PostContent{Text: "T\nb"}, ""); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 3 {
		t.Fatalf("calls %d", calls.Load())
	}
}

func TestSubmitRatelimitBlocksAccount(t *testing.T) {
	var calls atomic.Int32
	f := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		_, _ = w.Write([]byte(`{"json":{"errors":[["RATELIMIT","try again in 30 seconds","ratelimit"]]}}`))
	})
	acc := defaultAccount(t)
	for i := 0; i < 2; i++ {
		_, err := f.c.Publish(context.Background(), acc, publish.PostContent{Text: "T\nb"}, "")
		if publish.ErrorCode(err) != publish.CodeRateLimit {
			t.Fatalf("err %v", err)
		}
	}
	if calls.Load() != 1 {
		t.Fatalf("calls %d", calls.Load())
	}
}

func TestRefreshOn401(t *testing.T) {
	var submits atomic.Int32
	f := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/auth/api/v1/access_token":
			checkTokenRequest(t, r)
			_ = r.ParseForm()
			if r.PostForm.Get("grant_type") != "refresh_token" || r.PostForm.Get("refresh_token") != refreshToken {
				t.Errorf("form %v", r.PostForm)
			}
			_, _ = w.Write([]byte(`{"access_token":"` + newToken + `","token_type":"bearer","expires_in":86400,"scope":"identity read submit"}`))
		case "/api/submit":
			submits.Add(1)
			if r.Header.Get("Authorization") == "bearer "+accessToken {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			checkAPIHeaders(t, r, newToken)
			_, _ = w.Write([]byte(`{"json":{"errors":[],"data":{"id":"a","name":"t3_a"}}}`))
		default:
			t.Errorf("unexpected %s", r.URL)
		}
	})
	res, err := f.c.Publish(context.Background(), defaultAccount(t), publish.PostContent{Text: "T\nb"}, "")
	if err != nil || res.ExternalID != "t3_a" {
		t.Fatalf("%+v %v", res, err)
	}
	if submits.Load() != 2 || len(f.refreshed) != 1 {
		t.Fatalf("submits %d refreshed %d", submits.Load(), len(f.refreshed))
	}
	var creds Credentials
	_ = json.Unmarshal(f.refreshed[0].Credentials, &creds)
	if creds.AccessToken != newToken || creds.RefreshToken != refreshToken || creds.ExpiresAt == nil || !creds.ExpiresAt.Equal(t0.Add(24*time.Hour)) {
		t.Fatalf("creds %+v", creds)
	}
}

func checkTokenRequest(t *testing.T, r *http.Request) {
	t.Helper()
	id, sec, ok := r.BasicAuth()
	if !ok || id != "client-id" || sec != clientSecret {
		t.Errorf("basic auth %q %v", id, ok)
	}
	if r.Header.Get("User-Agent") != userAgent {
		t.Errorf("token ua %q", r.Header.Get("User-Agent"))
	}
	if r.Method != http.MethodPost {
		t.Errorf("method %s", r.Method)
	}
}

func TestRefreshBeforeExpiry(t *testing.T) {
	f := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/auth/api/v1/access_token":
			checkTokenRequest(t, r)
			_, _ = w.Write([]byte(`{"access_token":"` + newToken + `","expires_in":3600,"refresh_token":"rotated-refresh"}`))
		case "/api/info":
			checkAPIHeaders(t, r, newToken)
			_, _ = w.Write([]byte(`{"data":{"children":[{"kind":"t3","data":{"name":"t3_abc","score":5,"num_comments":1,"upvote_ratio":1}}]}}`))
		default:
			t.Errorf("unexpected %s", r.URL)
		}
	})
	exp := t0.Add(time.Minute) // within the leeway
	acc := account(t, Settings{Subreddit: "zenit", UserAgent: userAgent}, Credentials{AccessToken: accessToken, ExpiresAt: &exp, RefreshToken: refreshToken})
	if _, err := f.c.FetchMetrics(context.Background(), acc, "t3_abc"); err != nil {
		t.Fatal(err)
	}
	var creds Credentials
	_ = json.Unmarshal(f.refreshed[0].Credentials, &creds)
	if creds.RefreshToken != "rotated-refresh" || creds.AccessToken != newToken {
		t.Fatalf("creds %+v", creds)
	}
}

func TestRefreshRejected(t *testing.T) {
	for name, h := range map[string]http.HandlerFunc{
		"400": func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(400) },
		"200 invalid_grant": func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`{"error":"invalid_grant"}`))
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, h)
			acc := account(t, Settings{Subreddit: "zenit", UserAgent: userAgent}, Credentials{RefreshToken: refreshToken})
			_, err := f.c.TestConnection(context.Background(), acc)
			if publish.ErrorCode(err) != publish.CodeAuth || publish.IsTransient(err) {
				t.Fatalf("err %v", err)
			}
			assertNoSecret(t, err)
		})
	}
	f := newFixture(t, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(502) })
	acc := account(t, Settings{Subreddit: "zenit", UserAgent: userAgent}, Credentials{RefreshToken: refreshToken})
	if _, err := f.c.TestConnection(context.Background(), acc); publish.ErrorCode(err) != publish.CodeServer || !publish.IsTransient(err) {
		t.Fatalf("err %v", err)
	}
}

func TestRefreshOnlyOnce(t *testing.T) {
	var tokens atomic.Int32
	f := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/auth/api/v1/access_token" {
			tokens.Add(1)
			_, _ = w.Write([]byte(`{"access_token":"` + newToken + `","expires_in":3600}`))
			return
		}
		w.WriteHeader(http.StatusUnauthorized)
	})
	_, err := f.c.TestConnection(context.Background(), defaultAccount(t))
	if publish.ErrorCode(err) != publish.CodeAuth || tokens.Load() != 1 {
		t.Fatalf("err %v tokens %d", err, tokens.Load())
	}
}

func TestRefreshCredentials(t *testing.T) {
	f := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
		checkTokenRequest(t, r)
		_, _ = w.Write([]byte(`{"access_token":"` + newToken + `","expires_in":3600}`))
	})
	res, err := f.c.RefreshCredentials(context.Background(), defaultAccount(t))
	if err != nil {
		t.Fatal(err)
	}
	if res.ExpiresAt == nil || !res.ExpiresAt.Equal(t0.Add(time.Hour)) || !strings.Contains(string(res.Credentials), newToken) {
		t.Fatalf("res %+v", res)
	}
}

func TestFetchMetrics(t *testing.T) {
	f := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
		checkAPIHeaders(t, r, accessToken)
		if r.URL.Path != "/api/info" || r.URL.Query().Get("id") != "t3_abc" {
			t.Errorf("unexpected %s", r.URL)
		}
		_, _ = w.Write([]byte(`{"kind":"Listing","data":{"children":[{"kind":"t3","data":{"name":"t3_abc","score":42,"ups":45,"num_comments":7,"upvote_ratio":0.93}}]}}`))
	})
	m, err := f.c.FetchMetrics(context.Background(), defaultAccount(t), "abc")
	if err != nil {
		t.Fatal(err)
	}
	if m.Likes == nil || *m.Likes != 42 || m.Comments == nil || *m.Comments != 7 || m.Shares != nil {
		t.Fatalf("metrics %+v", m)
	}
	var raw map[string]float64
	_ = json.Unmarshal(m.Raw, &raw)
	if raw["upvote_ratio"] != 0.93 || raw["score"] != 42 || raw["num_comments"] != 7 || raw["ups"] != 45 {
		t.Fatalf("raw %s", m.Raw)
	}
}

func TestFetchMetricsErrors(t *testing.T) {
	f := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"data":{"children":[]}}`))
	})
	if _, err := f.c.FetchMetrics(context.Background(), defaultAccount(t), "t3_gone"); publish.ErrorCode(err) != publish.CodeNotFound {
		t.Fatalf("err %v", err)
	}
	if _, err := f.c.FetchMetrics(context.Background(), defaultAccount(t), "../x"); publish.ErrorCode(err) != publish.CodeNotFound {
		t.Fatalf("err %v", err)
	}
	f2 := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "3")
		w.WriteHeader(429)
	})
	_, err := f2.c.FetchMetrics(context.Background(), defaultAccount(t), "t3_abc")
	if d, _ := publish.RetryAfter(err); publish.ErrorCode(err) != publish.CodeRateLimit || d != 3*time.Second {
		t.Fatalf("err %v", err)
	}
}

func TestNetworkError(t *testing.T) {
	f := newFixture(t, func(w http.ResponseWriter, r *http.Request) {})
	f.srv.Close()
	_, err := f.c.Publish(context.Background(), defaultAccount(t), publish.PostContent{Text: "T"}, "")
	if publish.ErrorCode(err) != publish.CodeNetwork || !publish.IsTransient(err) {
		t.Fatalf("err %v", err)
	}
	assertNoSecret(t, err)
}

// A retry must only return posts created after the publication's first
// attempt: a post of an earlier repetition of a recurring draft (same
// title, within DuplicateWindow) is not the result of this publication.
func TestPublishDuplicateCheckIgnoresPostsBeforeFirstAttempt(t *testing.T) {
	var submits atomic.Int32
	var created atomic.Int64
	f := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/submit" {
			submits.Add(1)
			_, _ = w.Write([]byte(`{"json":{"errors":[],"data":{"url":"u","id":"n1","name":"t3_n1"}}}`))
			return
		}
		_, _ = w.Write([]byte(`{"data":{"children":[{"kind":"t3","data":{"name":"t3_old","id":"old","author":"Zenit","title":"Big news",
			"permalink":"/r/zenit/comments/old/big_news/","created_utc":` + jsonNum(created.Load()) + `}}]}}`))
	})
	pc := publish.PostContent{Text: "Big news\nbody"}
	first := t0.Add(-time.Hour)
	ctx := publish.WithAttempt(context.Background(), publish.Attempt{Number: 2, FirstAttemptAt: first})

	// Earlier repetition, 8h ago: within DuplicateWindow but before the
	// first attempt of this publication.
	created.Store(t0.Add(-8 * time.Hour).Unix())
	res, err := f.c.Publish(ctx, defaultAccount(t), pc, "idem")
	if err != nil || res.ExternalID != "t3_n1" || submits.Load() != 1 {
		t.Fatalf("earlier repetition matched: %+v %v submits %d", res, err, submits.Load())
	}

	// Post of the first attempt (created right after it started).
	created.Store(first.Add(time.Second).Unix())
	res, err = f.c.Publish(ctx, defaultAccount(t), pc, "idem")
	if err != nil || res.ExternalID != "t3_old" || submits.Load() != 1 {
		t.Fatalf("first attempt's post not found: %+v %v submits %d", res, err, submits.Load())
	}

	// A manual retry days later still finds the first attempt's post: the
	// first attempt time replaces the DuplicateWindow bound.
	f.advance(72 * time.Hour)
	exp := t0.Add(100 * time.Hour)
	acc := account(t, Settings{Subreddit: "r/zenit", UserAgent: userAgent, Username: "zenit"},
		Credentials{AccessToken: accessToken, ExpiresAt: &exp, RefreshToken: refreshToken, Scope: "identity read submit"})
	res, err = f.c.Publish(ctx, acc, pc, "idem")
	if err != nil || res.ExternalID != "t3_old" || submits.Load() != 1 {
		t.Fatalf("late retry: %+v %v submits %d", res, err, submits.Load())
	}
}

func TestSplitTitleEllipsis(t *testing.T) {
	title, rest := splitTitle("Warten…\nZweite Zeile", TitleFirstSentence)
	if title != "Warten…" || rest != "Zweite Zeile" {
		t.Fatalf("end-of-line ellipsis: title=%q rest=%q", title, rest)
	}
	title, rest = splitTitle("Warten… Weiter geht es\nZweite Zeile", TitleFirstSentence)
	if title != "Warten…" || rest != "Weiter geht es\nZweite Zeile" {
		t.Fatalf("mid-line ellipsis: title=%q rest=%q", title, rest)
	}
}

func TestPublishFindExistingTransientErrorAborts(t *testing.T) {
	var submits atomic.Int32
	f := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/r/zenit/new" {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		submits.Add(1)
		_, _ = w.Write([]byte(`{"json":{"errors":[],"data":{"url":"u","id":"n1","name":"t3_n1"}}}`))
	})
	ctx := publish.WithAttempt(context.Background(), publish.Attempt{Number: 2, FirstAttemptAt: t0.Add(-time.Minute)})
	_, err := f.c.Publish(ctx, defaultAccount(t), publish.PostContent{Text: "Big news\nbody"}, "idem")
	if err == nil || !publish.IsTransient(err) || publish.ErrorCode(err) != publish.CodeServer {
		t.Fatalf("err = %v, want transient CodeServer", err)
	}
	if submits.Load() != 0 {
		t.Fatalf("submit called %d times after transient findExisting error", submits.Load())
	}
}

func TestSubmitErrorClampingRedactionAndRetryAt(t *testing.T) {
	now := t0
	floatPtr := func(v float64) *float64 { return &v }
	makeResp := func(r *float64, msg string) submitResponse {
		var resp submitResponse
		resp.JSON.Ratelimit = r
		resp.JSON.Errors = [][]any{{"RATELIMIT", msg}}
		return resp
	}

	// Huge float clamps to MaxRetryWait and sets RetryAt.
	err := submitError(makeResp(floatPtr(1e30), "slow down"), now, accessToken, refreshToken)
	if err == nil {
		t.Fatal("expected error")
	}
	pe := err.(*publish.Error)
	if pe.RetryAfter != publish.MaxRetryWait || !pe.RetryAt.Equal(now.Add(publish.MaxRetryWait)) {
		t.Fatalf("huge float: RetryAfter=%v RetryAt=%v", pe.RetryAfter, pe.RetryAt)
	}

	// NaN / +Inf / -Inf do not panic or set bogus RetryAfter.
	for _, bad := range []float64{math.NaN(), math.Inf(1), math.Inf(-1), -5} {
		pe = submitError(makeResp(floatPtr(bad), "no digit"), now).(*publish.Error)
		if pe.RetryAfter != 0 || !pe.RetryAt.IsZero() {
			t.Fatalf("float %v: RetryAfter=%v RetryAt=%v", bad, pe.RetryAfter, pe.RetryAt)
		}
	}

	// Huge regex duration clamps to MaxRetryWait (no int64 overflow).
	pe = submitError(makeResp(nil, "try again in 999999999999999999999 hours"), now).(*publish.Error)
	if pe.RetryAfter != publish.MaxRetryWait || !pe.RetryAt.Equal(now.Add(publish.MaxRetryWait)) {
		t.Fatalf("regex overflow: RetryAfter=%v RetryAt=%v", pe.RetryAfter, pe.RetryAt)
	}

	// Account tokens are redacted from submitError messages.
	err = submitError(makeResp(floatPtr(10), "bad "+accessToken+" and "+refreshToken), now, accessToken, refreshToken)
	assertNoSecret(t, err)
	pe = err.(*publish.Error)
	if pe.RetryAfter != 10*time.Second || !pe.RetryAt.Equal(now.Add(10*time.Second)) {
		t.Fatalf("normal float: RetryAfter=%v RetryAt=%v", pe.RetryAfter, pe.RetryAt)
	}
}

func TestNormalizeSubredditHardening(t *testing.T) {
	valid := map[string]string{
		"de":                                     "de",
		"R/zenit":                                "zenit",
		"U/zenit":                                "u_zenit",
		"u/my-user":                              "u_my-user",
		"u_" + strings.Repeat("a", 20):           "u_" + strings.Repeat("a", 20),
		"reddit.com/r/Zenit_Hosting/":            "Zenit_Hosting",
		"http://old.reddit.com/r/zenit":          "zenit",
		"https://m.reddit.com/r/zenit/?sort=top": "zenit",
		"https://sh.reddit.com/r/zenit/":         "zenit",
		"https://WWW.REDDIT.COM/R/Zenit/":        "Zenit",
		"https://www.reddit.com/u/zenit/":        "u_zenit",
		"https://www.reddit.com/user/my-user/":   "u_my-user",
		"https://www.reddit.com/r/u_my-user/":    "u_my-user",
	}
	for in, want := range valid {
		got, err := NormalizeSubreddit(in)
		if err != nil || got != want {
			t.Errorf("NormalizeSubreddit(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	invalid := []string{
		"https://evil.com/?q=reddit.com/r/zenit",
		"https://evil.com/reddit.com/r/zenit",
		"https://reddit.com.evil.com/r/zenit",
		"https://reddit.com@evil.com/r/zenit",
		"javascript:reddit.com/r/zenit",
		"ftp://www.reddit.com/r/zenit",
		"https://www.reddit.com/r/zenit/comments/abc/title/",
		"https://www.reddit.com/r/zenit%2F..%2Fother/",
		"https://www.reddit.com/r/zenit%0a/",
		"https://www.reddit.com/r/zenit\nfoo",
		"https://www.reddit.com/about/",
		"zenit\nfoo",
		"r/r/zenit",
		"u_",
		"u_a",
		"u_" + strings.Repeat("a", 21),
		"u_bad!name",
		"https://www.reddit.com/r/",
	}
	for _, in := range invalid {
		if got, err := NormalizeSubreddit(in); publish.ErrorCode(err) != publish.CodeInvalidAccount {
			t.Errorf("NormalizeSubreddit(%q) = %q, %v; want CodeInvalidAccount", in, got, err)
		}
	}
}

func TestFlairValidation(t *testing.T) {
	// Valid flair settings pass validation.
	for _, st := range []Settings{
		{},
		{FlairID: "fl-1"},
		{FlairID: "550e8400-e29b-41d4-a716-446655440000", FlairText: "Ankündigung 🇩🇪"},
		{FlairID: strings.Repeat("a", MaxFlairIDLength), FlairText: strings.Repeat("ü", MaxFlairTextLength)},
	} {
		if err := validateFlair(st); err != nil {
			t.Errorf("validateFlair(%+v) unexpected error: %v", st, err)
		}
	}
	// Invalid flair settings are rejected in validateFlair and Publish without API calls.
	invalid := []Settings{
		{FlairID: "bad id"},
		{FlairID: "a/b"},
		{FlairID: "a\nb"},
		{FlairID: strings.Repeat("a", MaxFlairIDLength+1)},
		{FlairText: strings.Repeat("ü", MaxFlairTextLength+1)},
		{FlairText: "line1\nline2"},
		{FlairText: "bad\x00text"},
		{FlairText: "bad\ttext"},
	}
	f := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("unexpected API call: %s %s", r.Method, r.URL)
	})
	exp := t0.Add(time.Hour)
	for _, st := range invalid {
		st.Subreddit = "zenit"
		st.UserAgent = userAgent
		acc := account(t, st, Credentials{AccessToken: accessToken, ExpiresAt: &exp, RefreshToken: refreshToken})
		if _, err := f.c.Publish(context.Background(), acc, publish.PostContent{Text: "Title\nBody"}, ""); publish.ErrorCode(err) != publish.CodeInvalidAccount {
			t.Errorf("Publish with flair (%q, %q): err = %v, want CodeInvalidAccount", st.FlairID, st.FlairText, err)
		}
	}
}

func TestUserAgentHardening(t *testing.T) {
	// DefaultUserAgent stays within MaxUserAgentLength even for huge inputs.
	hugeHost := "https://" + strings.Repeat("a", 300) + ".example.org"
	hugeVersion := strings.Repeat("1", 200)
	ua := DefaultUserAgent(hugeHost, hugeVersion)
	if len(ua) > MaxUserAgentLength {
		t.Fatalf("DefaultUserAgent len = %d, want <= %d", len(ua), MaxUserAgentLength)
	}
	if _, err := validateUserAgent(ua); err != nil {
		t.Fatalf("DefaultUserAgent produced invalid UA %q: %v", ua, err)
	}
	for _, bad := range []string{
		"",
		"   ",
		"a\rb",
		"a\nb",
		"a\tb",
		"a\x00b",
		"a\x7fb",
		"app/1 (ü)",
		strings.Repeat("x", MaxUserAgentLength+1),
	} {
		if _, err := validateUserAgent(bad); publish.ErrorCode(err) != publish.CodeInvalidAccount {
			t.Errorf("validateUserAgent(%q): err = %v, want CodeInvalidAccount", bad, err)
		}
	}
}

func TestSanitizeErrorDetailAndPermalinkURL(t *testing.T) {
	huge := "err\r\n" + accessToken + " " + strings.Repeat("ä", 400)
	got := sanitizeErrorDetail(huge, accessToken)
	if strings.Contains(got, accessToken) {
		t.Fatalf("secret leaked: %q", got)
	}
	if strings.ContainsAny(got, "\r\n") {
		t.Fatalf("control chars remained: %q", got)
	}
	if !strings.HasSuffix(got, "…") || len([]rune(got)) != maxErrorDetailRunes+1 {
		t.Fatalf("unexpected truncated detail len=%d: %q", len([]rune(got)), got)
	}
	if got := permalinkURL("/r/zenit/comments/abc/title/"); got != "https://www.reddit.com/r/zenit/comments/abc/title/" {
		t.Fatalf("valid permalink = %q", got)
	}
	for _, bad := range []string{"", "//evil.com/x", "@evil.com/x", "https://evil.com/x"} {
		if got := permalinkURL(bad); got != "" {
			t.Errorf("permalinkURL(%q) = %q, want empty", bad, got)
		}
	}
}

func TestResponseEdgeCasesAndSecretRedaction(t *testing.T) {
	cases := []struct {
		name      string
		status    int
		headers   map[string]string
		body      string
		wantCode  string
		transient bool
		wantWait  time.Duration
	}{
		{name: "empty 200", status: http.StatusOK, body: "", wantCode: publish.CodeInvalidResponse},
		{name: "truncated JSON 200", status: http.StatusOK, body: `{"json":{"data":{"name":"t3_a`, wantCode: publish.CodeInvalidResponse},
		{name: "HTML 502", status: http.StatusBadGateway, body: `<html><body>Bad Gateway ` + accessToken + `</body></html>`, wantCode: publish.CodeServer, transient: true},
		{name: "HTML 503 with Retry-After", status: http.StatusServiceUnavailable, headers: map[string]string{"Retry-After": "16"}, body: `<html><body>Unavailable ` + accessToken + `</body></html>`, wantCode: publish.CodeServer, transient: true, wantWait: 16 * time.Second},
		{name: "empty 429 with Retry-After", status: http.StatusTooManyRequests, headers: map[string]string{"Retry-After": "33"}, body: "", wantCode: publish.CodeRateLimit, transient: true, wantWait: 33 * time.Second},
		{name: "empty 429 defaults wait", status: http.StatusTooManyRequests, body: "", wantCode: publish.CodeRateLimit, transient: true, wantWait: defaultRateLimitWait},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
				for k, v := range tc.headers {
					w.Header().Set(k, v)
				}
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			})
			_, err := f.c.Publish(context.Background(), defaultAccount(t), publish.PostContent{Text: "edge"}, "")
			if publish.ErrorCode(err) != tc.wantCode || publish.IsTransient(err) != tc.transient {
				t.Fatalf("err=%v code=%s transient=%v, want code=%s transient=%v",
					err, publish.ErrorCode(err), publish.IsTransient(err), tc.wantCode, tc.transient)
			}
			if strings.Contains(err.Error(), accessToken) || strings.Contains(err.Error(), "<html>") {
				t.Fatalf("leaked sensitive or HTML content: %v", err)
			}
			if tc.wantWait > 0 {
				if d, ok := publish.RetryAfter(err); !ok || d != tc.wantWait {
					t.Fatalf("RetryAfter=(%v, %v), want %v", d, ok, tc.wantWait)
				}
			}
		})
	}

	// Old access token must still be redacted when a 401 refresh retry fails.
	var submits atomic.Int32
	fRefresh := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/auth/api/v1/access_token":
			_, _ = w.Write([]byte(`{"access_token":"` + newToken + `","expires_in":3600}`))
		case "/api/submit":
			if submits.Add(1) == 1 {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"message":"old=` + accessToken + ` new=` + newToken + `"}`))
		}
	})
	_, err := fRefresh.c.Publish(context.Background(), defaultAccount(t), publish.PostContent{Text: "hi"}, "")
	if publish.ErrorCode(err) != publish.CodeServer || !publish.IsTransient(err) {
		t.Fatalf("refresh retry err=%v, want transient CodeServer", err)
	}
	if strings.Contains(err.Error(), accessToken) || strings.Contains(err.Error(), newToken) {
		t.Fatalf("token leaked after 401 refresh retry: %v", err)
	}

	// ExchangeCode redacts URL-encoded code and client_secret.
	specialSecret := "reddit-sec-a+b/c=d"
	specialCode := "reddit-code-x+y/z=1"
	encSecret := url.QueryEscape(specialSecret)
	encCode := url.QueryEscape(specialCode)
	fTok := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":"invalid_grant","error_description":"` + specialSecret + ` ` + encSecret + ` ` + specialCode + ` ` + encCode + `"}`))
	})
	fTok.c.client = func(context.Context) (ClientConfig, error) {
		return ClientConfig{ClientID: "cid", ClientSecret: specialSecret}, nil
	}
	_, err = fTok.c.ExchangeCode(context.Background(), userAgent, redirect, specialCode)
	if publish.ErrorCode(err) != publish.CodeRejected {
		t.Fatalf("ExchangeCode err=%v, want CodeRejected", err)
	}
	for _, s := range []string{specialSecret, encSecret, specialCode, encCode} {
		if strings.Contains(err.Error(), s) {
			t.Fatalf("secret %q leaked in ExchangeCode error: %v", s, err)
		}
	}
}

func TestPublishRejectsNonHTTPSReturnedURL(t *testing.T) {
	for _, bad := range []string{"javascript:alert(1)", "http://example.com/post", "u", ""} {
		f := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`{"json":{"errors":[],"data":{"url":"` + bad + `","id":"n1","name":"t3_n1"}}}`))
		})
		res, err := f.c.Publish(context.Background(), defaultAccount(t), publish.PostContent{Text: "Title\nBody"}, "")
		if err != nil {
			t.Fatalf("bad=%q: unexpected err %v", bad, err)
		}
		if want := "https://www.reddit.com/comments/n1/"; res.URL != want {
			t.Fatalf("bad=%q: URL = %q, want %q", bad, res.URL, want)
		}
	}
}
