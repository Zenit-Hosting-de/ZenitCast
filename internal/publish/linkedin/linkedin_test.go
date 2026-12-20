package linkedin

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
)

const (
	accessToken  = "access-token-SECRET"
	refreshToken = "refresh-token-SECRET"
	clientSecret = "client-secret-SECRET"
)

var testNow = time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)

type fixture struct {
	c         *Connector
	srv       *httptest.Server
	mu        sync.Mutex
	refreshed []publish.OAuthResult
}

func newFixture(t *testing.T, h http.HandlerFunc) *fixture {
	t.Helper()
	f := &fixture{}
	f.srv = httptest.NewServer(h)
	t.Cleanup(f.srv.Close)
	f.c = New(Options{
		ClientID:     "client-id",
		ClientSecret: clientSecret,
		APIBaseURL:   f.srv.URL,
		AuthBaseURL:  f.srv.URL + "/",
		Now:          func() time.Time { return testNow },
		OnRefresh: func(_ context.Context, _ publish.Account, res publish.OAuthResult) error {
			f.mu.Lock()
			f.refreshed = append(f.refreshed, res)
			f.mu.Unlock()
			return nil
		},
	})
	return f
}

func account(t *testing.T, creds Credentials) publish.Account {
	t.Helper()
	st, _ := json.Marshal(Settings{OrganizationID: "urn:li:organization:4242", OrganizationName: "Zenit"})
	cr, _ := json.Marshal(creds)
	return publish.Account{Platform: "linkedin", DisplayName: "Zenit", Settings: st, Credentials: cr}
}

func validCreds() Credentials {
	exp := testNow.Add(24 * time.Hour)
	return Credentials{AccessToken: accessToken, ExpiresAt: &exp}
}

func checkHeaders(t *testing.T, r *http.Request, token string) {
	t.Helper()
	if got := r.Header.Get("Authorization"); got != "Bearer "+token {
		t.Errorf("Authorization = %q", got)
	}
	if got := r.Header.Get("LinkedIn-Version"); got != DefaultAPIVersion {
		t.Errorf("LinkedIn-Version = %q", got)
	}
	if got := r.Header.Get("X-Restli-Protocol-Version"); got != "2.0.0" {
		t.Errorf("X-Restli-Protocol-Version = %q", got)
	}
}

func TestPublishSuccessWithArticle(t *testing.T) {
	var body postBody
	f := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/rest/posts" {
			t.Errorf("unexpected %s %s", r.Method, r.URL)
		}
		checkHeaders(t, r, accessToken)
		if ct := r.Header.Get("Content-Type"); ct != "application/json" {
			t.Errorf("Content-Type = %q", ct)
		}
		b, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(b, &body); err != nil {
			t.Errorf("body: %v", err)
		}
		w.Header().Set("X-RestLi-Id", "urn:li:share:7000")
		w.WriteHeader(http.StatusCreated)
	})
	pc := publish.PostContent{Text: "Neuer Artikel (Teil 1)\nMehr dazu", LinkURL: "https://ex.com/a?utm_source=li", Hashtags: []string{"hosting"}}
	res, err := f.c.Publish(context.Background(), account(t, validCreds()), pc, "key")
	if err != nil {
		t.Fatal(err)
	}
	if res.ExternalID != "urn:li:share:7000" || res.URL != "https://www.linkedin.com/feed/update/urn:li:share:7000/" {
		t.Fatalf("res %+v", res)
	}
	if body.Author != "urn:li:organization:4242" || body.Visibility != "PUBLIC" || body.LifecycleState != "PUBLISHED" ||
		body.Distribution.FeedDistribution != "MAIN_FEED" {
		t.Fatalf("body %+v", body)
	}
	want := `Neuer Artikel \(Teil 1\)` + "\nMehr dazu\n\n" + `{hashtag|\#|hosting}`
	if body.Commentary != want {
		t.Fatalf("commentary %q, want %q", body.Commentary, want)
	}
	if body.Content == nil || body.Content.Article == nil || body.Content.Article.Source != pc.LinkURL ||
		body.Content.Article.Title != "Neuer Artikel (Teil 1)" {
		t.Fatalf("content %+v", body.Content)
	}
	if len(f.refreshed) != 0 {
		t.Fatalf("unexpected refresh")
	}
}

func TestPublishWithoutLinkHasNoContent(t *testing.T) {
	var raw map[string]any
	f := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &raw)
		w.Header().Set("X-RestLi-Id", "urn:li:ugcPost:9")
		w.WriteHeader(http.StatusCreated)
	})
	res, err := f.c.Publish(context.Background(), account(t, validCreds()), publish.PostContent{Text: "Hallo"}, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := raw["content"]; ok || raw["commentary"] != "Hallo" || res.ExternalID != "urn:li:ugcPost:9" {
		t.Fatalf("raw %v res %+v", raw, res)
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
		retry     time.Duration
	}{
		{"400", 400, nil, `{"message":"Invalid commentary","status":400}`, false, publish.CodeRejected, 0},
		{"403", 403, nil, `{"message":"Not enough permissions","status":403}`, false, publish.CodeAuth, 0},
		{"422", 422, nil, `{"message":"Field author invalid","status":422}`, false, publish.CodeRejected, 0},
		{"429", 429, map[string]string{"Retry-After": "42"}, `{"message":"Resource level throttle","status":429}`, true, publish.CodeRateLimit, 42 * time.Second},
		{"500", 500, nil, `{"message":"Internal error"}`, true, publish.CodeServer, 0},
		{"503", 503, map[string]string{"Retry-After": "5"}, ``, true, publish.CodeServer, 5 * time.Second},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
				for k, v := range tt.header {
					w.Header().Set(k, v)
				}
				w.WriteHeader(tt.status)
				_, _ = w.Write([]byte(tt.body))
			})
			_, err := f.c.Publish(context.Background(), account(t, validCreds()), publish.PostContent{Text: "x"}, "k")
			if err == nil || publish.IsTransient(err) != tt.transient || publish.ErrorCode(err) != tt.code {
				t.Fatalf("err %v transient=%v code=%s", err, publish.IsTransient(err), publish.ErrorCode(err))
			}
			if d, _ := publish.RetryAfter(err); d != tt.retry {
				t.Fatalf("retry after %v, want %v", d, tt.retry)
			}
			if strings.Contains(err.Error(), accessToken) {
				t.Fatalf("token leaked: %v", err)
			}
		})
	}
}

func TestPublishDuplicateResolvesOriginal(t *testing.T) {
	f := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnprocessableEntity)
		_, _ = w.Write([]byte(`{"message":"Content is a duplicate of urn:li:share:123456","status":422}`))
	})
	// Without an explicit retry attempt in context, duplicate rejection is returned as-is.
	if _, err := f.c.Publish(context.Background(), account(t, validCreds()), publish.PostContent{Text: "x"}, "k"); publish.ErrorCode(err) != publish.CodeRejected || publish.IsTransient(err) {
		t.Fatalf("no attempt: err %v, want permanent rejection", err)
	}
	ctx := publish.WithAttempt(context.Background(), publish.Attempt{Number: 2})
	res, err := f.c.Publish(ctx, account(t, validCreds()), publish.PostContent{Text: "x"}, "k")
	if err != nil {
		t.Fatal(err)
	}
	if res.ExternalID != "urn:li:share:123456" {
		t.Fatalf("res %+v", res)
	}
}

func TestValidateAndPublishCheckEscapedLength(t *testing.T) {
	// 1600 '(' chars fit unescaped (<=3000) but expand to 3200 when escaped as '\('.
	pc := publish.PostContent{Text: strings.Repeat("(", 1600)}
	f := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("unexpected request %s %s", r.Method, r.URL)
	})
	issues := f.c.Validate(pc)
	if len(issues) != 1 || issues[0].Code != publish.IssueTooLong {
		t.Fatalf("Validate issues = %v, want single IssueTooLong", issues)
	}
	_, err := f.c.Publish(context.Background(), account(t, validCreds()), pc, "k")
	if publish.ErrorCode(err) != publish.CodeInvalidContent || publish.IsTransient(err) {
		t.Fatalf("Publish err = %v, want permanent CodeInvalidContent", err)
	}
}

// duplicateFixture rejects every post as a duplicate of urn:li:share:123456,
// which was created at created.
func duplicateFixture(t *testing.T, created time.Time) *fixture {
	t.Helper()
	return newFixture(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/rest/posts":
			w.WriteHeader(http.StatusUnprocessableEntity)
			_, _ = w.Write([]byte(`{"message":"Content is a duplicate of urn:li:share:123456","status":422}`))
		case r.Method == http.MethodGet && r.URL.EscapedPath() == "/rest/posts/urn%3Ali%3Ashare%3A123456":
			_, _ = fmt.Fprintf(w, `{"id":"urn:li:share:123456","createdAt":%d}`, created.UnixMilli())
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL)
		}
	})
}

func TestPublishDuplicateFirstAttemptRejected(t *testing.T) {
	f := duplicateFixture(t, testNow.Add(-24*time.Hour))
	ctx := publish.WithAttempt(context.Background(), publish.Attempt{Number: 1, FirstAttemptAt: testNow})
	_, err := f.c.Publish(ctx, account(t, validCreds()), publish.PostContent{Text: "x"}, "k")
	if err == nil || publish.IsTransient(err) {
		t.Fatalf("err %v", err)
	}
}

func TestPublishDuplicateRetryIgnoresOlderPost(t *testing.T) {
	first := testNow.Add(-time.Hour)
	f := duplicateFixture(t, first.Add(-24*time.Hour))
	ctx := publish.WithAttempt(context.Background(), publish.Attempt{Number: 2, FirstAttemptAt: first})
	_, err := f.c.Publish(ctx, account(t, validCreds()), publish.PostContent{Text: "x"}, "k")
	if err == nil || publish.IsTransient(err) {
		t.Fatalf("err %v", err)
	}
}

func TestPublishDuplicateRetryResolvesOwnPost(t *testing.T) {
	first := testNow.Add(-time.Hour)
	f := duplicateFixture(t, first.Add(10*time.Second))
	ctx := publish.WithAttempt(context.Background(), publish.Attempt{Number: 2, FirstAttemptAt: first})
	res, err := f.c.Publish(ctx, account(t, validCreds()), publish.PostContent{Text: "x"}, "k")
	if err != nil {
		t.Fatal(err)
	}
	if res.ExternalID != "urn:li:share:123456" {
		t.Fatalf("res %+v", res)
	}
}

func TestPublishMissingID(t *testing.T) {
	f := newFixture(t, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusCreated) })
	_, err := f.c.Publish(context.Background(), account(t, validCreds()), publish.PostContent{Text: "x"}, "k")
	if publish.ErrorCode(err) != publish.CodeInvalidResponse || publish.IsTransient(err) {
		t.Fatalf("err %v", err)
	}
}

func TestPublishRefreshesExpiredToken(t *testing.T) {
	var posts int32
	f := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/oauth/v2/accessToken":
			_ = r.ParseForm()
			if r.Form.Get("grant_type") != "refresh_token" || r.Form.Get("refresh_token") != refreshToken ||
				r.Form.Get("client_id") != "client-id" || r.Form.Get("client_secret") != clientSecret {
				t.Errorf("form %v", r.Form)
			}
			_, _ = w.Write([]byte(`{"access_token":"new-access-token","expires_in":5184000,"refresh_token":"` + refreshToken + `","refresh_token_expires_in":31000000}`))
		case "/rest/posts":
			atomic.AddInt32(&posts, 1)
			checkHeaders(t, r, "new-access-token")
			w.Header().Set("X-RestLi-Id", "urn:li:share:1")
			w.WriteHeader(http.StatusCreated)
		default:
			t.Errorf("unexpected %s", r.URL)
		}
	})
	exp := testNow.Add(time.Minute) // within the refresh leeway
	rexp := testNow.Add(30 * 24 * time.Hour)
	acc := account(t, Credentials{AccessToken: accessToken, ExpiresAt: &exp, RefreshToken: refreshToken, RefreshTokenExpiresAt: &rexp})
	if _, err := f.c.Publish(context.Background(), acc, publish.PostContent{Text: "x"}, "k"); err != nil {
		t.Fatal(err)
	}
	if p := atomic.LoadInt32(&posts); p != 1 || len(f.refreshed) != 1 {
		t.Fatalf("posts=%d refreshed=%d", p, len(f.refreshed))
	}
	var nc Credentials
	_ = json.Unmarshal(f.refreshed[0].Credentials, &nc)
	if nc.AccessToken != "new-access-token" || nc.RefreshToken != refreshToken || nc.ExpiresAt == nil ||
		!nc.ExpiresAt.Equal(testNow.Add(5184000*time.Second)) || f.refreshed[0].ExpiresAt == nil {
		t.Fatalf("new creds %+v", nc)
	}
}

func TestPublishRefreshesOn401AndRetries(t *testing.T) {
	var calls int32
	f := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/oauth/v2/accessToken":
			_, _ = w.Write([]byte(`{"access_token":"new-access-token","expires_in":3600}`))
		case "/rest/posts":
			if atomic.AddInt32(&calls, 1) == 1 {
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(`{"message":"Invalid access token","status":401}`))
				return
			}
			checkHeaders(t, r, "new-access-token")
			w.Header().Set("X-RestLi-Id", "urn:li:share:2")
			w.WriteHeader(http.StatusCreated)
		}
	})
	creds := validCreds()
	creds.RefreshToken = refreshToken
	res, err := f.c.Publish(context.Background(), account(t, creds), publish.PostContent{Text: "x"}, "k")
	if c := atomic.LoadInt32(&calls); err != nil || res.ExternalID != "urn:li:share:2" || c != 2 || len(f.refreshed) != 1 {
		t.Fatalf("err=%v res=%+v calls=%d refreshed=%d", err, res, c, len(f.refreshed))
	}
	var nc Credentials
	_ = json.Unmarshal(f.refreshed[0].Credentials, &nc)
	if nc.RefreshToken != refreshToken {
		t.Fatalf("refresh token must be kept: %+v", nc)
	}
}

func TestPublish401WithoutRefreshToken(t *testing.T) {
	f := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	})
	_, err := f.c.Publish(context.Background(), account(t, validCreds()), publish.PostContent{Text: "x"}, "k")
	if publish.ErrorCode(err) != publish.CodeAuth || publish.IsTransient(err) {
		t.Fatalf("err %v", err)
	}
}

func TestRefreshRejectedIsAuthError(t *testing.T) {
	f := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/oauth/v2/accessToken" {
			t.Errorf("must not call %s", r.URL)
		}
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":"invalid_grant","error_description":"raw=` +
			refreshToken + ` ` + accessToken + ` ` + clientSecret +
			` enc=` + url.QueryEscape(refreshToken) + ` ` + url.QueryEscape(accessToken) + ` ` + url.QueryEscape(clientSecret) + `"}`))
	})
	exp := testNow.Add(-time.Hour)
	acc := account(t, Credentials{AccessToken: accessToken, ExpiresAt: &exp, RefreshToken: refreshToken})
	_, err := f.c.Publish(context.Background(), acc, publish.PostContent{Text: "x"}, "k")
	if publish.ErrorCode(err) != publish.CodeAuth || publish.IsTransient(err) {
		t.Fatalf("err %v", err)
	}
	for _, secret := range []string{
		refreshToken, accessToken, clientSecret,
		url.QueryEscape(refreshToken), url.QueryEscape(accessToken), url.QueryEscape(clientSecret),
	} {
		if strings.Contains(err.Error(), secret) {
			t.Fatalf("secret %q leaked: %v", secret, err)
		}
	}
}

func TestExpiredWithoutRefreshToken(t *testing.T) {
	f := newFixture(t, func(w http.ResponseWriter, r *http.Request) { t.Errorf("unexpected request %s", r.URL) })
	exp := testNow.Add(-time.Hour)
	rexp := testNow.Add(-time.Minute)
	for _, creds := range []Credentials{
		{AccessToken: accessToken, ExpiresAt: &exp},
		{AccessToken: accessToken, ExpiresAt: &exp, RefreshToken: refreshToken, RefreshTokenExpiresAt: &rexp},
	} {
		_, err := f.c.Publish(context.Background(), account(t, creds), publish.PostContent{Text: "x"}, "k")
		if publish.ErrorCode(err) != publish.CodeAuth {
			t.Fatalf("err %v", err)
		}
	}
}

func TestPublishTooLongIsRejectedLocally(t *testing.T) {
	f := newFixture(t, func(w http.ResponseWriter, r *http.Request) { t.Errorf("unexpected request") })
	_, err := f.c.Publish(context.Background(), account(t, validCreds()), publish.PostContent{Text: strings.Repeat("ä", MaxLength+1)}, "k")
	if publish.ErrorCode(err) != publish.CodeInvalidContent {
		t.Fatalf("err %v", err)
	}
}

func TestValidate(t *testing.T) {
	c := New(Options{})
	if is := c.Validate(publish.PostContent{Text: strings.Repeat("a", MaxLength)}); len(is) != 0 {
		t.Fatalf("issues %v", is)
	}
	// The link is an article attachment and does not count when appended.
	long := publish.PostContent{Text: strings.Repeat("a", MaxLength-5), LinkURL: "https://example.com/" + strings.Repeat("x", 50)}
	if is := c.Validate(long); len(is) != 0 {
		t.Fatalf("issues %v", is)
	}
	is := c.Validate(publish.PostContent{Text: strings.Repeat("a", MaxLength+1)})
	if len(is) != 1 || is[0].Code != publish.IssueTooLong {
		t.Fatalf("issues %v", is)
	}
	is = c.Validate(publish.PostContent{Text: "x", LinkURL: "ftp://example.com"})
	if len(is) != 1 || is[0].Code != publish.IssueLink {
		t.Fatalf("issues %v", is)
	}
	if is := c.Validate(publish.PostContent{}); len(is) != 1 || is[0].Code != publish.IssueEmpty {
		t.Fatalf("issues %v", is)
	}
}

func TestRender(t *testing.T) {
	c := New(Options{})
	if got := c.Render(publish.PostContent{Text: "Neu", LinkURL: "https://ex.com", Hashtags: []string{"a"}}); got != "Neu\n\n#a" {
		t.Fatalf("got %q", got)
	}
	if got := c.Render(publish.PostContent{Text: "Lies {{link}}", LinkURL: "https://ex.com"}); got != "Lies https://ex.com" {
		t.Fatalf("got %q", got)
	}
	if got := publish.Render(c, publish.PostContent{Text: "Neu", LinkURL: "https://ex.com"}); got != "Neu" {
		t.Fatalf("got %q", got)
	}
	// With media attached, LinkedIn cannot also send an article card, so LinkURL must stay in the text.
	mediaPC := publish.PostContent{
		Text:    "Neu",
		LinkURL: "https://ex.com",
		Media:   []publish.MediaAttachment{{Kind: "image", MIMEType: "image/png", Data: []byte("PNG")}},
	}
	if got := c.Render(mediaPC); got != "Neu\n\nhttps://ex.com" {
		t.Fatalf("with media got %q, want %q", got, "Neu\n\nhttps://ex.com")
	}
}

func TestEscapeCommentary(t *testing.T) {
	tests := map[string]string{
		"plain text":            "plain text",
		"Hi @all (now) [x] <y>": `Hi \@all \(now\) \[x\] \<y\>`,
		`a_b*c~d|e{f}\g`:        `a\_b\*c\~d\|e\{f\}\\g`,
		"#Go und #web_dev!":     `{hashtag|\#|Go} und {hashtag|\#|web\_dev}!`,
		"https://ex.com/#top":   `https://ex.com/\#top`,
		"C# ist #1":             `C\# ist {hashtag|\#|1}`,
		"Zeile\n#tag":           "Zeile\n" + `{hashtag|\#|tag}`,
	}
	for in, want := range tests {
		if got := EscapeCommentary(in); got != want {
			t.Errorf("EscapeCommentary(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestArticleTitle(t *testing.T) {
	if got := articleTitle("  Erste   Zeile \nzweite", "https://ex.com"); got != "Erste Zeile" {
		t.Fatalf("got %q", got)
	}
	if got := articleTitle("{{link}}", "https://www.ex.com/a"); got != "www.ex.com" {
		t.Fatalf("got %q", got)
	}
	if got := articleTitle(strings.Repeat("x", 300), "https://ex.com"); len([]rune(got)) != MaxTitleLength {
		t.Fatalf("len %d", len([]rune(got)))
	}
}

func TestNormalizeOrganizationID(t *testing.T) {
	for in, want := range map[string]string{
		"4242":                                   "4242",
		" urn:li:organization:4242 ":             "4242",
		"https://www.linkedin.com/company/4242/": "4242",
		"https://www.linkedin.com/company/4242":  "4242",
		"linkedin.com/company/4242/admin/?x=1":   "4242",
	} {
		got, err := NormalizeOrganizationID(in)
		if err != nil || got != want {
			t.Errorf("%q: got %q, %v", in, got, err)
		}
	}
	for _, in := range []string{"", "zenit-hosting", "https://www.linkedin.com/company/zenit/", "urn:li:person:1", "12/34"} {
		if _, err := NormalizeOrganizationID(in); publish.ErrorCode(err) != publish.CodeInvalidAccount {
			t.Errorf("%q: err %v", in, err)
		}
	}
}

func TestFetchMetrics(t *testing.T) {
	f := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/rest/organizationalEntityShareStatistics" {
			t.Errorf("unexpected %s", r.URL)
		}
		checkHeaders(t, r, accessToken)
		wantQuery := "q=organizationalEntity&organizationalEntity=urn%3Ali%3Aorganization%3A4242&shares=List(urn%3Ali%3Ashare%3A7000)"
		if r.URL.RawQuery != wantQuery {
			t.Errorf("query %q", r.URL.RawQuery)
		}
		_, _ = w.Write([]byte(`{"elements":[{"totalShareStatistics":{"uniqueImpressionsCount":80,"shareCount":3,"engagement":0.1,"clickCount":12,"likeCount":9,"impressionCount":120,"commentCount":2},"share":"urn:li:share:7000","organizationalEntity":"urn:li:organization:4242"}]}`))
	})
	m, err := f.c.FetchMetrics(context.Background(), account(t, validCreds()), "urn:li:share:7000")
	if err != nil {
		t.Fatal(err)
	}
	if *m.Impressions != 120 || *m.Reach != 80 || *m.Likes != 9 || *m.Shares != 3 || *m.Comments != 2 || *m.Clicks != 12 {
		t.Fatalf("metrics %+v", m)
	}
	if !strings.Contains(string(m.Raw), `"impressionCount":120`) {
		t.Fatalf("raw %s", m.Raw)
	}
}

func TestFetchMetricsUGCPostAndEmpty(t *testing.T) {
	f := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
		q, _ := url.ParseQuery(r.URL.RawQuery)
		if q.Get("ugcPosts") != "List(urn:li:ugcPost:55)" {
			t.Errorf("query %q", r.URL.RawQuery)
		}
		_, _ = w.Write([]byte(`{"elements":[]}`))
	})
	m, err := f.c.FetchMetrics(context.Background(), account(t, validCreds()), "urn:li:ugcPost:55")
	if err != nil || m == nil || m.Likes != nil {
		t.Fatalf("m=%+v err=%v", m, err)
	}
}

func TestFetchMetricsForbiddenIsUnsupported(t *testing.T) {
	f := newFixture(t, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusForbidden) })
	m, err := f.c.FetchMetrics(context.Background(), account(t, validCreds()), "urn:li:share:1")
	if err != nil || m != nil {
		t.Fatalf("m=%v err=%v", m, err)
	}
}

func TestFetchMetricsErrors(t *testing.T) {
	f := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "9")
		w.WriteHeader(http.StatusTooManyRequests)
	})
	_, err := f.c.FetchMetrics(context.Background(), account(t, validCreds()), "urn:li:share:1")
	if d, _ := publish.RetryAfter(err); publish.ErrorCode(err) != publish.CodeRateLimit || d != 9*time.Second {
		t.Fatalf("err %v", err)
	}
	for _, id := range []string{"", "123", "urn:li:share:1/../x", "urn:li:organization:1"} {
		if _, err := f.c.FetchMetrics(context.Background(), account(t, validCreds()), id); publish.ErrorCode(err) != publish.CodeNotFound {
			t.Errorf("%q: err %v", id, err)
		}
	}
}

func TestTestConnection(t *testing.T) {
	f := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/rest/posts" || r.URL.Query().Get("author") != "urn:li:organization:4242" ||
			r.URL.Query().Get("q") != "author" || r.Header.Get("X-Restli-Method") != "FINDER" {
			t.Errorf("unexpected %s %v", r.URL, r.Header)
		}
		_, _ = w.Write([]byte(`{"elements":[]}`))
	})
	msg, err := f.c.TestConnection(context.Background(), account(t, validCreds()))
	if err != nil || msg != "Verbunden mit LinkedIn-Organisation Zenit" {
		t.Fatalf("msg=%q err=%v", msg, err)
	}
}

func TestTestConnectionUnauthorized(t *testing.T) {
	f := newFixture(t, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusUnauthorized) })
	_, err := f.c.TestConnection(context.Background(), account(t, validCreds()))
	if publish.ErrorCode(err) != publish.CodeAuth {
		t.Fatalf("err %v", err)
	}
}

func TestInvalidAccount(t *testing.T) {
	c := New(Options{})
	if _, err := c.Publish(context.Background(), publish.Account{}, publish.PostContent{Text: "x"}, ""); publish.ErrorCode(err) != publish.CodeInvalidAccount {
		t.Fatalf("err %v", err)
	}
	acc := account(t, validCreds())
	acc.Settings = json.RawMessage(`{"organizationId":"abc"}`)
	if _, err := c.Publish(context.Background(), acc, publish.PostContent{Text: "x"}, ""); publish.ErrorCode(err) != publish.CodeInvalidAccount {
		t.Fatalf("err %v", err)
	}
}

func TestCapabilities(t *testing.T) {
	c := New(Options{})
	caps := c.Capabilities()
	if c.Platform() != "linkedin" || caps.MaxLength != 3000 || !caps.OAuth || caps.Auth != publish.AuthOAuth || !caps.Metrics {
		t.Fatalf("caps %+v", caps)
	}
}
