package meta

import (
	"context"
	"encoding/json"
	"errors"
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
	pageToken = "page-token-SECRET-123"
	appSecret = "app-secret-SECRET-456"
	pageID    = "1111"
	igID      = "17841400000000000"
)

// fakeGraph records requests and dispatches "METHOD /path" (path without
// the version prefix) to handlers.
type fakeGraph struct {
	t        *testing.T
	mu       sync.Mutex
	handlers map[string]http.HandlerFunc
	calls    []*http.Request
	forms    []url.Values
}

func newFake(t *testing.T) (*fakeGraph, *httptest.Server) {
	f := &fakeGraph{t: t, handlers: map[string]http.HandlerFunc{}}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	return f, srv
}

func (f *fakeGraph) on(key string, h http.HandlerFunc) {
	f.mu.Lock()
	f.handlers[key] = h
	f.mu.Unlock()
}

func (f *fakeGraph) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		f.t.Errorf("parse form: %v", err)
	}
	f.mu.Lock()
	f.calls = append(f.calls, r)
	f.forms = append(f.forms, r.Form)
	path, ok := strings.CutPrefix(r.URL.Path, "/v24.0")
	h, found := f.handlers[r.Method+" "+path]
	f.mu.Unlock()
	if !ok {
		f.t.Errorf("missing version prefix: %s", r.URL.Path)
	}
	if !found {
		f.t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		w.WriteHeader(http.StatusNotFound)
		return
	}
	h(w, r)
}

func (f *fakeGraph) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

func jsonReply(body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(body))
	}
}

func graphErr(status int, body string, hdr map[string]string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		for k, v := range hdr {
			w.Header().Set(k, v)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}
}

func newConn(srv *httptest.Server, mod ...func(*Options)) *Connector {
	o := Options{
		ClientID: "app-id", ClientSecret: appSecret,
		GraphBaseURL: srv.URL, DialogBaseURL: "https://dialog.example",
		ContainerPollInterval: time.Millisecond,
		ContainerPollAttempts: 3,
	}
	for _, m := range mod {
		m(&o)
	}
	return New(o)
}

func account(st Settings) publish.Account {
	if st.PageID == "" {
		st.PageID = pageID
	}
	s, _ := json.Marshal(st)
	c, _ := json.Marshal(Credentials{PageAccessToken: pageToken})
	return publish.Account{Platform: "meta", Settings: s, Credentials: c}
}

func igAccount(img string) publish.Account {
	return account(Settings{Target: TargetInstagram, InstagramUserID: igID, InstagramUsername: "brand", ImageURL: img})
}

func checkAuth(t *testing.T, r *http.Request) {
	t.Helper()
	if got := r.Header.Get("Authorization"); got != "Bearer "+pageToken {
		t.Errorf("Authorization = %q", got)
	}
	if strings.Contains(r.URL.RawQuery, pageToken) {
		t.Errorf("token in URL: %s", r.URL.RawQuery)
	}
	if got := r.Form.Get("appsecret_proof"); got != appSecretProof(appSecret, pageToken) {
		t.Errorf("appsecret_proof = %q", got)
	}
}

func TestPublishPageSuccess(t *testing.T) {
	f, srv := newFake(t)
	var mu sync.Mutex
	var form url.Values
	f.on("POST /"+pageID+"/feed", func(w http.ResponseWriter, r *http.Request) {
		checkAuth(t, r)
		if ct := r.Header.Get("Content-Type"); ct != "application/x-www-form-urlencoded" {
			t.Errorf("content type %q", ct)
		}
		mu.Lock()
		form = r.PostForm
		mu.Unlock()
		jsonReply(`{"id":"1111_2222"}`)(w, r)
	})
	c := newConn(srv)
	res, err := c.Publish(context.Background(), account(Settings{}),
		publish.PostContent{Text: "Neu", LinkURL: "https://ex.com/a", Hashtags: []string{"news"}}, "key")
	if err != nil {
		t.Fatal(err)
	}
	if res.ExternalID != "1111_2222" || res.URL != "https://www.facebook.com/1111_2222" {
		t.Fatalf("res %+v", res)
	}
	mu.Lock()
	gotForm := form
	mu.Unlock()
	if gotForm.Get("message") != "Neu\n\nhttps://ex.com/a\n\n#news" || gotForm.Get("link") != "https://ex.com/a" {
		t.Fatalf("form %v", gotForm)
	}
}

func TestPublishPageWithoutLink(t *testing.T) {
	f, srv := newFake(t)
	f.on("POST /"+pageID+"/feed", func(w http.ResponseWriter, r *http.Request) {
		if _, ok := r.PostForm["link"]; ok {
			t.Errorf("unexpected link param")
		}
		jsonReply(`{"id":"1111_3"}`)(w, r)
	})
	if _, err := newConn(srv).Publish(context.Background(), account(Settings{}), publish.PostContent{Text: "Hallo"}, ""); err != nil {
		t.Fatal(err)
	}
}

func TestPublishErrors(t *testing.T) {
	tests := []struct {
		name      string
		status    int
		hdr       map[string]string
		body      string
		transient bool
		code      string
		retry     time.Duration
		msg       string
	}{
		{"400 invalid param", 400, nil, `{"error":{"message":"Invalid parameter","type":"OAuthException","code":100}}`,
			false, publish.CodeRejected, 0, "Invalid parameter (#100)"},
		{"400 duplicate", 400, nil, `{"error":{"message":"Duplicate status message","code":506,"error_user_msg":"Doppelter Beitrag"}}`,
			false, publish.CodeRejected, 0, "Doppelter Beitrag (#506)"},
		{"token expired", 400, nil, `{"error":{"message":"Error validating access token: Session has expired","type":"OAuthException","code":190,"error_subcode":463}}`,
			false, publish.CodeAuth, 0, "#190"},
		{"permission", 403, nil, `{"error":{"message":"(#200) Requires pages_manage_posts","code":200}}`,
			false, publish.CodeAuth, 0, "pages_manage_posts"},
		{"object missing", 400, nil, `{"error":{"message":"Object does not exist","code":100,"error_subcode":33}}`,
			false, publish.CodeNotFound, 0, ""},
		{"429 retry-after", 429, map[string]string{"Retry-After": "30"}, `{"error":{"message":"slow down"}}`,
			true, publish.CodeRateLimit, 30 * time.Second, ""},
		{"app rate limit via BUC", 400, map[string]string{"X-Business-Use-Case-Usage": `{"1111":[{"type":"pages","call_count":100,"estimated_time_to_regain_access":5}]}`},
			`{"error":{"message":"Application request limit reached","code":4}}`, true, publish.CodeRateLimit, 5 * time.Minute, "#4"},
		{"page rate limit no hint", 400, nil, `{"error":{"message":"Page request limit reached","code":32}}`,
			true, publish.CodeRateLimit, 0, ""},
		{"500", 500, nil, `{"error":{"message":"An unexpected error has occurred","code":1,"is_transient":true}}`,
			true, publish.CodeServer, 0, ""},
		{"transient flag", 400, nil, `{"error":{"message":"temporarily unavailable","code":2,"is_transient":true}}`,
			true, publish.CodeServer, 0, ""},
		{"502 html", 502, nil, `<html>bad gateway</html>`, true, publish.CodeServer, 0, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f, srv := newFake(t)
			f.on("POST /"+pageID+"/feed", graphErr(tt.status, tt.body, tt.hdr))
			_, err := newConn(srv).Publish(context.Background(), account(Settings{}), publish.PostContent{Text: "x"}, "k")
			if err == nil || publish.IsTransient(err) != tt.transient || publish.ErrorCode(err) != tt.code {
				t.Fatalf("got %v transient=%v code=%s", err, publish.IsTransient(err), publish.ErrorCode(err))
			}
			if d, _ := publish.RetryAfter(err); d != tt.retry {
				t.Fatalf("retry after %v, want %v", d, tt.retry)
			}
			if tt.msg != "" && !strings.Contains(err.Error(), tt.msg) {
				t.Fatalf("message %q lacks %q", err.Error(), tt.msg)
			}
			for _, s := range []string{pageToken, appSecret, appSecretProof(appSecret, pageToken)} {
				if strings.Contains(err.Error(), s) {
					t.Fatalf("secret leaked: %v", err)
				}
			}
		})
	}
}

func TestPublishPageTooLong(t *testing.T) {
	_, srv := newFake(t)
	c := newConn(srv)
	pc := publish.PostContent{Text: strings.Repeat("a", FacebookMaxLength+1)}
	issues := c.Validate(pc)
	if len(issues) != 1 || issues[0].Code != publish.IssueTooLong {
		t.Fatalf("issues %+v", issues)
	}
	_, err := c.Publish(context.Background(), account(Settings{}), pc, "k")
	if publish.ErrorCode(err) != publish.CodeInvalidContent || publish.IsTransient(err) {
		t.Fatalf("err %v", err)
	}
	if issues := c.Validate(publish.PostContent{Text: strings.Repeat("a", FacebookMaxLength)}); len(issues) != 0 {
		t.Fatalf("issues at limit %+v", issues)
	}
	if issues := c.Validate(publish.PostContent{Text: "x", LinkURL: "ftp://x"}); len(issues) != 1 || issues[0].Code != publish.IssueLink {
		t.Fatalf("link issues %+v", issues)
	}
	if issues := c.Validate(publish.PostContent{}); len(issues) != 1 || issues[0].Code != publish.IssueEmpty {
		t.Fatalf("empty issues %+v", issues)
	}
}

func TestInstagramValidation(t *testing.T) {
	_, srv := newFake(t)
	c := newConn(srv)
	ctx := context.Background()

	caps := c.CapabilitiesFor(ctx, igAccount(""))
	if caps.MaxLength != InstagramMaxLength || caps.DisplayName != "Instagram" {
		t.Fatalf("caps %+v", caps)
	}
	if caps := c.CapabilitiesFor(ctx, account(Settings{})); caps.MaxLength != FacebookMaxLength || caps.DisplayName != "Facebook" {
		t.Fatalf("page caps %+v", caps)
	}

	issues := c.ValidateFor(ctx, igAccount(""), publish.PostContent{Text: "Hallo"})
	if len(issues) != 1 || issues[0].Code != IssueMediaRequired {
		t.Fatalf("no image issues %+v", issues)
	}
	issues = c.ValidateFor(ctx, igAccount("http://img.example/a.jpg"), publish.PostContent{Text: "Hallo"})
	if len(issues) != 1 || issues[0].Code != IssueMediaInvalid {
		t.Fatalf("http image issues %+v", issues)
	}
	ok := igAccount("https://img.example/a.jpg")
	if issues := c.ValidateFor(ctx, ok, publish.PostContent{Text: strings.Repeat("a", InstagramMaxLength)}); len(issues) != 0 {
		t.Fatalf("at limit %+v", issues)
	}
	issues = c.ValidateFor(ctx, ok, publish.PostContent{Text: strings.Repeat("a", InstagramMaxLength+1)})
	if len(issues) != 1 || issues[0].Code != publish.IssueTooLong {
		t.Fatalf("too long %+v", issues)
	}
	tags := make([]string, InstagramMaxHashtags+1)
	for i := range tags {
		tags[i] = "t" + strings.Repeat("x", i+1)
	}
	issues = c.ValidateFor(ctx, ok, publish.PostContent{Text: "Hallo", Hashtags: tags})
	if len(issues) != 1 || issues[0].Code != IssueTooManyHashtags {
		t.Fatalf("hashtags %+v", issues)
	}
	// Facebook accounts have no image requirement.
	if issues := c.ValidateFor(ctx, account(Settings{}), publish.PostContent{Text: "Hallo"}); len(issues) != 0 {
		t.Fatalf("page issues %+v", issues)
	}
	// publish.ValidateFor dispatches to the account-aware validation.
	acc := igAccount("")
	if issues := publish.ValidateFor(ctx, c, &acc, publish.PostContent{Text: "x"}); len(issues) != 1 {
		t.Fatalf("publish.ValidateFor %+v", issues)
	}
}

func TestPublishInstagramWithoutImage(t *testing.T) {
	f, srv := newFake(t)
	_, err := newConn(srv).Publish(context.Background(), igAccount(""), publish.PostContent{Text: "Hallo"}, "k")
	if publish.ErrorCode(err) != publish.CodeInvalidContent || publish.IsTransient(err) {
		t.Fatalf("err %v", err)
	}
	if f.count() != 0 {
		t.Fatalf("made %d requests", f.count())
	}
}

func TestPublishInstagramSuccess(t *testing.T) {
	f, srv := newFake(t)
	var mu sync.Mutex
	var container url.Values
	var polls atomic.Int32
	f.on("POST /"+igID+"/media", func(w http.ResponseWriter, r *http.Request) {
		checkAuth(t, r)
		mu.Lock()
		container = r.PostForm
		mu.Unlock()
		jsonReply(`{"id":"900"}`)(w, r)
	})
	f.on("GET /900", func(w http.ResponseWriter, r *http.Request) {
		checkAuth(t, r)
		if r.Form.Get("fields") != "status_code,status" {
			t.Errorf("fields %q", r.Form.Get("fields"))
		}
		if polls.Add(1) == 1 {
			jsonReply(`{"status_code":"IN_PROGRESS","id":"900"}`)(w, r)
			return
		}
		jsonReply(`{"status_code":"FINISHED","id":"900"}`)(w, r)
	})
	f.on("POST /"+igID+"/media_publish", func(w http.ResponseWriter, r *http.Request) {
		if r.PostForm.Get("creation_id") != "900" {
			t.Errorf("creation_id %q", r.PostForm.Get("creation_id"))
		}
		jsonReply(`{"id":"901"}`)(w, r)
	})
	f.on("GET /901", jsonReply(`{"permalink":"https://www.instagram.com/p/abc/","id":"901"}`))

	var slept []time.Duration
	c := newConn(srv, func(o *Options) {
		o.Sleep = func(_ context.Context, d time.Duration) error { slept = append(slept, d); return nil }
		o.ContainerPollInterval = 7 * time.Second
	})
	res, err := c.Publish(context.Background(), igAccount("https://img.example/a.jpg"),
		publish.PostContent{Text: "Neu", LinkURL: "https://ex.com", Hashtags: []string{"news"}}, "k")
	if err != nil {
		t.Fatal(err)
	}
	if res.ExternalID != "901" || res.URL != "https://www.instagram.com/p/abc/" {
		t.Fatalf("res %+v", res)
	}
	mu.Lock()
	gotContainer := container
	mu.Unlock()
	if gotContainer.Get("image_url") != "https://img.example/a.jpg" || gotContainer.Get("caption") != "Neu\n\nhttps://ex.com\n\n#news" {
		t.Fatalf("container %v", gotContainer)
	}
	if polls.Load() != 2 || len(slept) != 1 || slept[0] != 7*time.Second {
		t.Fatalf("polls=%d slept=%v", polls.Load(), slept)
	}
}

// TestPublishInstagramRetryAfterTransientPublishError covers a media_publish
// that fails transiently although Instagram published the container: the
// retry must not create a second container (and post).
func TestPublishInstagramRetryAfterTransientPublishError(t *testing.T) {
	f, srv := newFake(t)
	first := time.Now().Add(-time.Minute)
	var containers, publishes atomic.Int32
	var published atomic.Bool
	f.on("POST /"+igID+"/media", func(w http.ResponseWriter, r *http.Request) {
		containers.Add(1)
		jsonReply(`{"id":"900"}`)(w, r)
	})
	f.on("GET /900", func(w http.ResponseWriter, r *http.Request) {
		if published.Load() {
			jsonReply(`{"status_code":"PUBLISHED"}`)(w, r)
			return
		}
		jsonReply(`{"status_code":"FINISHED"}`)(w, r)
	})
	f.on("POST /"+igID+"/media_publish", func(w http.ResponseWriter, r *http.Request) {
		publishes.Add(1)
		published.Store(true)
		graphErr(500, `{"error":{"message":"An unexpected error has occurred. Please retry your request later.","code":2,"is_transient":true}}`, nil)(w, r)
	})
	f.on("GET /"+igID+"/media", jsonReply(`{"data":[
		{"id":"905","caption":"x","timestamp":"`+first.Add(-48*time.Hour).UTC().Format("2006-01-02T15:04:05-0700")+`"},
		{"id":"901","caption":"x","timestamp":"`+first.Add(10*time.Second).UTC().Format("2006-01-02T15:04:05-0700")+`"}]}`))
	f.on("GET /901", jsonReply(`{"permalink":"https://www.instagram.com/p/abc/","id":"901"}`))

	var state json.RawMessage
	at := publish.Attempt{Number: 1, FirstAttemptAt: first, SaveState: func(_ context.Context, s json.RawMessage) error {
		state = s
		return nil
	}}
	c := newConn(srv)
	acc := igAccount("https://img.example/a.jpg")
	_, err := c.Publish(publish.WithAttempt(context.Background(), at), acc, publish.PostContent{Text: "x"}, "k")
	if !publish.IsTransient(err) {
		t.Fatalf("first attempt: %v", err)
	}
	at.Number, at.State = 2, state
	res, err := c.Publish(publish.WithAttempt(context.Background(), at), acc, publish.PostContent{Text: "x"}, "k")
	if err != nil {
		t.Fatal(err)
	}
	if res.ExternalID != "901" || res.URL != "https://www.instagram.com/p/abc/" {
		t.Fatalf("res %+v", res)
	}
	if containers.Load() != 1 || publishes.Load() != 1 {
		t.Fatalf("containers=%d publishes=%d", containers.Load(), publishes.Load())
	}
}

// TestPublishInstagramRetryReusesFinishedContainer covers a retry whose
// earlier media_publish did not publish: the stored container is published.
func TestPublishInstagramRetryReusesFinishedContainer(t *testing.T) {
	f, srv := newFake(t)
	f.on("POST /"+igID+"/media", func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("no new container expected")
	})
	f.on("GET /900", jsonReply(`{"status_code":"FINISHED"}`))
	f.on("POST /"+igID+"/media_publish", func(w http.ResponseWriter, r *http.Request) {
		if r.PostForm.Get("creation_id") != "900" {
			t.Errorf("creation_id %q", r.PostForm.Get("creation_id"))
		}
		jsonReply(`{"id":"901"}`)(w, r)
	})
	f.on("GET /901", jsonReply(`{"id":"901"}`))
	at := publish.Attempt{Number: 2, FirstAttemptAt: time.Now(), State: json.RawMessage(`{"containerId":"900"}`)}
	res, err := newConn(srv).Publish(publish.WithAttempt(context.Background(), at), igAccount("https://img.example/a.jpg"),
		publish.PostContent{Text: "x"}, "k")
	if err != nil || res.ExternalID != "901" {
		t.Fatalf("res %+v err %v", res, err)
	}
}

func TestPublishInstagramPermalinkFailureIgnored(t *testing.T) {
	f, srv := newFake(t)
	f.on("POST /"+igID+"/media", jsonReply(`{"id":"900"}`))
	f.on("GET /900", jsonReply(`{"status_code":"FINISHED"}`))
	f.on("POST /"+igID+"/media_publish", jsonReply(`{"id":"901"}`))
	f.on("GET /901", graphErr(500, `{"error":{"message":"boom","code":1}}`, nil))
	res, err := newConn(srv).Publish(context.Background(), igAccount("https://img.example/a.jpg"), publish.PostContent{Text: "x"}, "k")
	if err != nil || res.ExternalID != "901" || res.URL != "" {
		t.Fatalf("res %+v err %v", res, err)
	}
}

func TestPublishInstagramContainerStates(t *testing.T) {
	tests := []struct {
		name      string
		status    string
		transient bool
		code      string
	}{
		{"error", `{"status_code":"ERROR","status":"Error: Media download has failed"}`, false, publish.CodeRejected},
		{"expired", `{"status_code":"EXPIRED"}`, false, publish.CodeRejected},
		{"stuck", `{"status_code":"IN_PROGRESS"}`, true, publish.CodeServer},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f, srv := newFake(t)
			f.on("POST /"+igID+"/media", jsonReply(`{"id":"900"}`))
			f.on("GET /900", jsonReply(tt.status))
			f.on("POST /"+igID+"/media_publish", func(w http.ResponseWriter, r *http.Request) {
				t.Errorf("media_publish must not be called")
			})
			_, err := newConn(srv).Publish(context.Background(), igAccount("https://img.example/a.jpg"), publish.PostContent{Text: "x"}, "k")
			if err == nil || publish.IsTransient(err) != tt.transient || publish.ErrorCode(err) != tt.code {
				t.Fatalf("got %v", err)
			}
		})
	}
}

func TestPublishInstagramContainerRateLimited(t *testing.T) {
	f, srv := newFake(t)
	f.on("POST /"+igID+"/media", graphErr(400, `{"error":{"message":"Application request limit reached","code":4}}`,
		map[string]string{"Retry-After": "12"}))
	_, err := newConn(srv).Publish(context.Background(), igAccount("https://img.example/a.jpg"), publish.PostContent{Text: "x"}, "k")
	if publish.ErrorCode(err) != publish.CodeRateLimit {
		t.Fatalf("err %v", err)
	}
	if d, ok := publish.RetryAfter(err); !ok || d != 12*time.Second {
		t.Fatalf("retry %v", d)
	}
}

func TestSessionErrors(t *testing.T) {
	_, srv := newFake(t)
	c := newConn(srv)
	ctx := context.Background()
	noCreds := account(Settings{})
	noCreds.Credentials = nil
	emptyToken := account(Settings{})
	emptyToken.Credentials = json.RawMessage(`{"pageAccessToken":""}`)
	badPage := account(Settings{PageID: "abc/../x"})
	noIG := account(Settings{Target: TargetInstagram, ImageURL: "https://img.example/a.jpg"})
	for name, acc := range map[string]publish.Account{"no creds": noCreds, "empty token": emptyToken, "bad page": badPage, "no ig": noIG} {
		if _, err := c.Publish(ctx, acc, publish.PostContent{Text: "x"}, "k"); err == nil || publish.IsTransient(err) {
			t.Errorf("%s: err %v", name, err)
		}
	}
	if _, err := c.FetchMetrics(ctx, account(Settings{}), "../x"); publish.ErrorCode(err) != publish.CodeNotFound {
		t.Errorf("bad id: %v", err)
	}
}

func TestFetchMetricsPage(t *testing.T) {
	f, srv := newFake(t)
	f.on("GET /1111_2222", func(w http.ResponseWriter, r *http.Request) {
		checkAuth(t, r)
		if !strings.Contains(r.Form.Get("fields"), "reactions.summary(total_count)") {
			t.Errorf("fields %q", r.Form.Get("fields"))
		}
		jsonReply(`{"id":"1111_2222","shares":{"count":3},"reactions":{"data":[],"summary":{"total_count":12}},"comments":{"data":[],"summary":{"total_count":4}}}`)(w, r)
	})
	f.on("GET /1111_2222/insights", func(w http.ResponseWriter, r *http.Request) {
		// Meta removed post_impressions (Nov 2025) and post_impressions_unique
		// (2026) for all versions and answers them with an invalid-metric error.
		if strings.Contains(r.Form.Get("metric"), "post_impressions") {
			graphErr(400, `{"error":{"message":"(#100) The value must be a valid insights metric","type":"OAuthException","code":100}}`, nil)(w, r)
			return
		}
		if r.Form.Get("metric") != "post_media_view,post_total_media_view_unique" {
			t.Errorf("metric %q", r.Form.Get("metric"))
		}
		jsonReply(`{"data":[{"name":"post_media_view","period":"lifetime","values":[{"value":250}]},{"name":"post_total_media_view_unique","period":"lifetime","values":[{"value":180}]}]}`)(w, r)
	})
	m, err := newConn(srv).FetchMetrics(context.Background(), account(Settings{}), "1111_2222")
	if err != nil {
		t.Fatal(err)
	}
	if *m.Likes != 12 || *m.Comments != 4 || *m.Shares != 3 || *m.Impressions != 250 || *m.Reach != 180 || m.Clicks != nil {
		t.Fatalf("metrics %+v", m)
	}
	var raw map[string]any
	if err := json.Unmarshal(m.Raw, &raw); err != nil || raw["post_media_view"] != 250.0 || raw["reactions"] != 12.0 {
		t.Fatalf("raw %s", m.Raw)
	}
}

func TestFetchMetricsPageInsightsNotPermitted(t *testing.T) {
	f, srv := newFake(t)
	f.on("GET /1111_2222", jsonReply(`{"id":"1111_2222","reactions":{"summary":{"total_count":1}},"comments":{"summary":{"total_count":0}}}`))
	f.on("GET /1111_2222/insights", graphErr(403, `{"error":{"message":"(#10) requires read_insights","code":10}}`, nil))
	m, err := newConn(srv).FetchMetrics(context.Background(), account(Settings{}), "1111_2222")
	if err != nil {
		t.Fatal(err)
	}
	if *m.Likes != 1 || *m.Shares != 0 || m.Impressions != nil {
		t.Fatalf("metrics %+v", m)
	}
}

func TestFetchMetricsInsightsTransient(t *testing.T) {
	f, srv := newFake(t)
	f.on("GET /1111_2222", jsonReply(`{"id":"1111_2222"}`))
	f.on("GET /1111_2222/insights", graphErr(429, `{}`, map[string]string{"Retry-After": "3"}))
	_, err := newConn(srv).FetchMetrics(context.Background(), account(Settings{}), "1111_2222")
	if publish.ErrorCode(err) != publish.CodeRateLimit {
		t.Fatalf("err %v", err)
	}
}

func TestFetchMetricsPostDeleted(t *testing.T) {
	f, srv := newFake(t)
	f.on("GET /1111_2222", graphErr(400, `{"error":{"message":"Unsupported get request. Object does not exist","code":100,"error_subcode":33}}`, nil))
	_, err := newConn(srv).FetchMetrics(context.Background(), account(Settings{}), "1111_2222")
	if publish.ErrorCode(err) != publish.CodeNotFound || publish.IsTransient(err) {
		t.Fatalf("err %v", err)
	}
}

func TestFetchMetricsInstagram(t *testing.T) {
	f, srv := newFake(t)
	f.on("GET /901", jsonReply(`{"id":"901","like_count":40,"comments_count":5}`))
	f.on("GET /901/insights", func(w http.ResponseWriter, r *http.Request) {
		if r.Form.Get("metric") != "views,reach,shares,saved" {
			t.Errorf("metric %q", r.Form.Get("metric"))
		}
		jsonReply(`{"data":[{"name":"views","values":[{"value":900}]},{"name":"reach","total_value":{"value":700}},{"name":"shares","values":[{"value":6}]},{"name":"saved","values":[{"value":14}]}]}`)(w, r)
	})
	m, err := newConn(srv).FetchMetrics(context.Background(), igAccount("https://img.example/a.jpg"), "901")
	if err != nil {
		t.Fatal(err)
	}
	if *m.Likes != 40 || *m.Comments != 5 || *m.Impressions != 900 || *m.Reach != 700 || *m.Shares != 6 {
		t.Fatalf("metrics %+v", m)
	}
	var raw map[string]any
	if err := json.Unmarshal(m.Raw, &raw); err != nil {
		t.Fatalf("unmarshal raw: %v", err)
	}
	if raw["saved"] != 14.0 {
		t.Fatalf("raw[saved] = %v, want 14 (raw=%s)", raw["saved"], m.Raw)
	}
	if f.count() != 2 {
		t.Fatalf("expected 2 requests on happy path, got %d", f.count())
	}
}

func TestFetchMetricsWithoutInsights(t *testing.T) {
	f, srv := newFake(t)
	f.on("GET /901", jsonReply(`{"id":"901","like_count":1}`))
	c := newConn(srv, func(o *Options) { o.InstagramMetrics = []string{} })
	m, err := c.FetchMetrics(context.Background(), igAccount("https://img.example/a.jpg"), "901")
	if err != nil || *m.Likes != 1 || m.Comments != nil || f.count() != 1 {
		t.Fatalf("m %+v err %v calls %d", m, err, f.count())
	}
}

func TestTestConnection(t *testing.T) {
	f, srv := newFake(t)
	f.on("GET /"+pageID, jsonReply(`{"id":"1111","name":"Zenit"}`))
	f.on("GET /"+igID, jsonReply(`{"id":"`+igID+`","username":"zenit"}`))
	c := newConn(srv)
	msg, err := c.TestConnection(context.Background(), account(Settings{}))
	if err != nil || msg != "Verbunden mit der Facebook-Seite „Zenit“" {
		t.Fatalf("msg %q err %v", msg, err)
	}
	msg, err = c.TestConnection(context.Background(), igAccount(""))
	if err != nil || msg != "Verbunden als @zenit (Instagram)" {
		t.Fatalf("msg %q err %v", msg, err)
	}
}

func TestTestConnectionTokenInvalid(t *testing.T) {
	f, srv := newFake(t)
	f.on("GET /"+pageID, graphErr(401, `{"error":{"message":"Error validating access token","code":190}}`, nil))
	_, err := newConn(srv).TestConnection(context.Background(), account(Settings{}))
	if publish.ErrorCode(err) != publish.CodeAuth {
		t.Fatalf("err %v", err)
	}
}

func TestGraphVersion(t *testing.T) {
	var got atomic.Value
	got.Store("")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got.Store(r.URL.Path)
		_, _ = w.Write([]byte(`{"id":"1111_1"}`))
	}))
	defer srv.Close()
	c := New(Options{GraphBaseURL: srv.URL + "/", GraphVersion: "v22.0"})
	if _, err := c.Publish(context.Background(), account(Settings{}), publish.PostContent{Text: "x"}, ""); err != nil {
		t.Fatal(err)
	}
	if got.Load() != "/v22.0/1111/feed" {
		t.Fatalf("path %q", got.Load())
	}
	if New(Options{GraphVersion: "../evil"}).version != DefaultGraphVersion {
		t.Fatal("invalid version accepted")
	}
}

func TestNoAppSecretProofWithoutSecret(t *testing.T) {
	f, srv := newFake(t)
	f.on("POST /"+pageID+"/feed", func(w http.ResponseWriter, r *http.Request) {
		if _, ok := r.Form["appsecret_proof"]; ok {
			t.Errorf("unexpected appsecret_proof")
		}
		jsonReply(`{"id":"1111_1"}`)(w, r)
	})
	c := newConn(srv, func(o *Options) { o.ClientSecret = "" })
	if _, err := c.Publish(context.Background(), account(Settings{}), publish.PostContent{Text: "x"}, ""); err != nil {
		t.Fatal(err)
	}
}

func TestPlatformAndCapabilities(t *testing.T) {
	c := New(Options{})
	if c.Platform() != "meta" {
		t.Fatal(c.Platform())
	}
	caps := c.Capabilities()
	if !caps.OAuth || caps.Auth != publish.AuthOAuth || !caps.Metrics || caps.MaxLength != FacebookMaxLength {
		t.Fatalf("caps %+v", caps)
	}
	reg := publish.NewRegistry(c)
	if _, ok := reg.OAuth("meta"); !ok {
		t.Fatal("not an OAuth connector")
	}
}

func TestUsageRetryAfter(t *testing.T) {
	h := http.Header{}
	h.Set("X-App-Usage", `{"call_count":100,"total_time":20,"total_cputime":20}`)
	if d := usageRetryAfter(h); d != 0 {
		t.Fatalf("d %v", d)
	}
	h.Set("X-Page-Usage", `{"call_count":100,"estimated_time_to_regain_access":2}`)
	if d := usageRetryAfter(h); d != 2*time.Minute {
		t.Fatalf("d %v", d)
	}
}

func TestPublishPageAttemptGuard(t *testing.T) {
	f, srv := newFake(t)
	var mu sync.Mutex
	var saved json.RawMessage
	status := http.StatusInternalServerError
	body := `{"error":{"message":"err","code":1}}`
	f.on("POST /"+pageID+"/feed", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		st, b := status, body
		mu.Unlock()
		w.WriteHeader(st)
		_, _ = w.Write([]byte(b))
	})
	att := publish.Attempt{
		Number: 1,
		SaveState: func(_ context.Context, s json.RawMessage) error {
			saved = s
			return nil
		},
	}
	c := newConn(srv)

	// 500 after connection keeps sentAt, so retry fails with CodeUncertain without hitting API.
	if _, err := c.Publish(publish.WithAttempt(context.Background(), att), account(Settings{}), publish.PostContent{Text: "hi"}, ""); err == nil {
		t.Fatal("expected error")
	}
	if !strings.Contains(string(saved), `"sentAt"`) {
		t.Fatalf("expected sentAt saved, got %s", saved)
	}
	calls := f.count()
	att2 := att
	att2.Number = 2
	att2.State = saved
	_, err := c.Publish(publish.WithAttempt(context.Background(), att2), account(Settings{}), publish.PostContent{Text: "hi"}, "")
	if publish.ErrorCode(err) != publish.CodeUncertain || publish.IsTransient(err) {
		t.Fatalf("got %v, want permanent CodeUncertain", err)
	}
	if f.count() != calls {
		t.Fatalf("retry must not send HTTP request; calls %d -> %d", calls, f.count())
	}

	// 400 with Graph code 1 (unknown/transient -> mapped to 503) keeps sentAt.
	mu.Lock()
	status = http.StatusBadRequest
	mu.Unlock()
	saved = nil
	if _, err := c.Publish(publish.WithAttempt(context.Background(), att), account(Settings{}), publish.PostContent{Text: "hi"}, ""); err == nil {
		t.Fatal("expected error")
	}
	if !strings.Contains(string(saved), `"sentAt"`) {
		t.Fatalf("transient Graph code 1 must keep sentAt, got %s", saved)
	}

	// Permanent 400 (code 100 invalid parameter) clears sentAt.
	mu.Lock()
	status = http.StatusBadRequest
	body = `{"error":{"message":"Invalid parameter","code":100}}`
	mu.Unlock()
	saved = nil
	if _, err := c.Publish(publish.WithAttempt(context.Background(), att), account(Settings{}), publish.PostContent{Text: "hi"}, ""); err == nil {
		t.Fatal("expected 400 error")
	}
	if string(saved) != `{}` {
		t.Fatalf("permanent 400 must clear sentAt, got %s", saved)
	}
}

func TestFetchMetricsInsightsDoesNotSwallow401(t *testing.T) {
	f, srv := newFake(t)
	f.on("GET /1111_2222", jsonReply(`{"id":"1111_2222","reactions":{"summary":{"total_count":1}}}`))
	f.on("GET /1111_2222/insights", graphErr(400, `{"error":{"message":"Invalid OAuth access token","code":190}}`, nil))
	_, err := newConn(srv).FetchMetrics(context.Background(), account(Settings{}), "1111_2222")
	if publish.ErrorCode(err) != publish.CodeAuth {
		t.Fatalf("page insights 190/401: got %v, want CodeAuth", err)
	}

	f.on("GET /901", jsonReply(`{"id":"901","like_count":1}`))
	f.on("GET /901/insights", graphErr(401, `{"error":{"message":"Expired session","code":102}}`, nil))
	_, err = newConn(srv).FetchMetrics(context.Background(), igAccount("https://img.example/a.jpg"), "901")
	if publish.ErrorCode(err) != publish.CodeAuth {
		t.Fatalf("instagram insights 102/401: got %v, want CodeAuth", err)
	}
}

func TestFetchMetricsInstagramSavedVariantsAndFallback(t *testing.T) {
	t.Run("saved via total_value and zero saved included, negative omitted", func(t *testing.T) {
		for _, tc := range []struct {
			name      string
			insights  string
			wantSaved *float64
		}{
			{
				name:      "total_value positive",
				insights:  `{"data":[{"name":"views","values":[{"value":100}]},{"name":"saved","total_value":{"value":23}}]}`,
				wantSaved: func() *float64 { v := 23.0; return &v }(),
			},
			{
				name:      "values zero",
				insights:  `{"data":[{"name":"views","values":[{"value":100}]},{"name":"saved","values":[{"value":0}]}]}`,
				wantSaved: func() *float64 { v := 0.0; return &v }(),
			},
			{
				name:      "negative saved omitted",
				insights:  `{"data":[{"name":"views","values":[{"value":100}]},{"name":"saved","values":[{"value":-3}]}]}`,
				wantSaved: nil,
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				f, srv := newFake(t)
				f.on("GET /901", jsonReply(`{"id":"901","like_count":10,"comments_count":2}`))
				f.on("GET /901/insights", jsonReply(tc.insights))
				m, err := newConn(srv).FetchMetrics(context.Background(), igAccount("https://img.example/a.jpg"), "901")
				if err != nil {
					t.Fatal(err)
				}
				var raw map[string]any
				if err := json.Unmarshal(m.Raw, &raw); err != nil {
					t.Fatalf("unmarshal raw: %v", err)
				}
				got, exists := raw["saved"]
				if tc.wantSaved == nil {
					if exists {
						t.Fatalf("expected raw[saved] omitted, got %v", got)
					}
				} else if !exists || got != *tc.wantSaved {
					t.Fatalf("raw[saved] = (%v, %v), want %v", got, exists, *tc.wantSaved)
				}
			})
		}
	})

	t.Run("HTTP 400 rejecting saved retries batch without saved", func(t *testing.T) {
		f, srv := newFake(t)
		var mu sync.Mutex
		var requested []string
		f.on("GET /901", jsonReply(`{"id":"901","like_count":15,"comments_count":3}`))
		f.on("GET /901/insights", func(w http.ResponseWriter, r *http.Request) {
			metric := r.Form.Get("metric")
			mu.Lock()
			requested = append(requested, metric)
			mu.Unlock()
			if strings.Contains(metric, "saved") {
				graphErr(400, `{"error":{"message":"(#100) The metric saved is not supported for this media type","code":100}}`, nil)(w, r)
				return
			}
			jsonReply(`{"data":[{"name":"views","values":[{"value":500}]},{"name":"reach","total_value":{"value":420}},{"name":"shares","values":[{"value":8}]}]}`)(w, r)
		})
		m, err := newConn(srv).FetchMetrics(context.Background(), igAccount("https://img.example/a.jpg"), "901")
		if err != nil {
			t.Fatal(err)
		}
		if *m.Impressions != 500 || *m.Reach != 420 || *m.Shares != 8 {
			t.Fatalf("metrics = %+v", m)
		}
		var raw map[string]any
		if err := json.Unmarshal(m.Raw, &raw); err != nil {
			t.Fatal(err)
		}
		if _, exists := raw["saved"]; exists {
			t.Fatalf("raw[saved] must be omitted when rejected, got %s", m.Raw)
		}
		mu.Lock()
		gotReqs := append([]string(nil), requested...)
		mu.Unlock()
		if len(gotReqs) != 2 || gotReqs[0] != "views,reach,shares,saved" || gotReqs[1] != "views,reach,shares" {
			t.Fatalf("requests = %v, want [views,reach,shares,saved views,reach,shares]", gotReqs)
		}
	})

	t.Run("batch still rejected falls back to per-metric fetch", func(t *testing.T) {
		f, srv := newFake(t)
		f.on("GET /901", jsonReply(`{"id":"901","like_count":7}`))
		f.on("GET /901/insights", func(w http.ResponseWriter, r *http.Request) {
			metric := r.Form.Get("metric")
			if strings.Contains(metric, ",") || metric == "shares" || metric == "saved" {
				graphErr(400, `{"error":{"message":"(#100) Unsupported metric","code":100}}`, nil)(w, r)
				return
			}
			switch metric {
			case "views":
				jsonReply(`{"data":[{"name":"views","values":[{"value":333}]}]}`)(w, r)
			case "reach":
				jsonReply(`{"data":[{"name":"reach","total_value":{"value":222}}]}`)(w, r)
			default:
				graphErr(400, `{"error":{"message":"bad","code":100}}`, nil)(w, r)
			}
		})
		m, err := newConn(srv).FetchMetrics(context.Background(), igAccount("https://img.example/a.jpg"), "901")
		if err != nil {
			t.Fatal(err)
		}
		if m.Impressions == nil || *m.Impressions != 333 || m.Reach == nil || *m.Reach != 222 || m.Shares != nil {
			t.Fatalf("metrics = %+v", m)
		}
		var raw map[string]any
		if err := json.Unmarshal(m.Raw, &raw); err != nil {
			t.Fatal(err)
		}
		if _, exists := raw["saved"]; exists {
			t.Fatalf("raw[saved] must be omitted, got %s", m.Raw)
		}
	})

	t.Run("fallback propagates 429 and 401 without swallowing", func(t *testing.T) {
		for _, tc := range []struct {
			name     string
			failOn   string
			status   int
			hdr      map[string]string
			body     string
			wantCode string
		}{
			{
				name:     "429 on retry without saved",
				failOn:   "views,reach,shares",
				status:   429,
				hdr:      map[string]string{"Retry-After": "9"},
				body:     `{"error":{"message":"Too many calls","code":4}}`,
				wantCode: publish.CodeRateLimit,
			},
			{
				name:     "401 on retry without saved",
				failOn:   "views,reach,shares",
				status:   400,
				body:     `{"error":{"message":"Invalid OAuth token","code":190}}`,
				wantCode: publish.CodeAuth,
			},
			{
				name:     "429 during per-metric fallback",
				failOn:   "reach",
				status:   429,
				hdr:      map[string]string{"Retry-After": "5"},
				body:     `{"error":{"message":"Rate limit","code":17}}`,
				wantCode: publish.CodeRateLimit,
			},
			{
				name:     "401 during per-metric fallback",
				failOn:   "reach",
				status:   400,
				body:     `{"error":{"message":"Session expired","code":102}}`,
				wantCode: publish.CodeAuth,
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				f, srv := newFake(t)
				var calls atomic.Int32
				f.on("GET /901", jsonReply(`{"id":"901","like_count":1}`))
				f.on("GET /901/insights", func(w http.ResponseWriter, r *http.Request) {
					calls.Add(1)
					metric := r.Form.Get("metric")
					if metric == tc.failOn {
						graphErr(tc.status, tc.body, tc.hdr)(w, r)
						return
					}
					if strings.Contains(metric, ",") {
						graphErr(400, `{"error":{"message":"Unsupported metric","code":100}}`, nil)(w, r)
						return
					}
					jsonReply(`{"data":[{"name":"`+metric+`","values":[{"value":1}]}]}`)(w, r)
				})
				_, err := newConn(srv).FetchMetrics(context.Background(), igAccount("https://img.example/a.jpg"), "901")
				if publish.ErrorCode(err) != tc.wantCode {
					t.Fatalf("got err=%v (code=%s), want %s", err, publish.ErrorCode(err), tc.wantCode)
				}
				if tc.failOn == "reach" && calls.Load() != 4 {
					t.Fatalf("expected immediate abort after 4 insights calls (batch, without-saved, views, reach), got %d", calls.Load())
				}
			})
		}
	})
}

func TestGraphErrorMappingAndUsageRetryAfterZero(t *testing.T) {
	t.Run("rate limit graph codes 4, 17, 32, 613", func(t *testing.T) {
		for _, code := range []string{"4", "17", "32", "613"} {
			t.Run("code_"+code, func(t *testing.T) {
				f, srv := newFake(t)
				f.on("POST /"+pageID+"/feed", graphErr(400, `{"error":{"message":"Rate limit reached","code":`+code+`}}`, nil))
				_, err := newConn(srv).Publish(context.Background(), account(Settings{}), publish.PostContent{Text: "hi"}, "")
				if publish.ErrorCode(err) != publish.CodeRateLimit || !publish.IsTransient(err) {
					t.Fatalf("code %s: got %v (code=%s transient=%v)", code, err, publish.ErrorCode(err), publish.IsTransient(err))
				}
			})
		}
	})

	t.Run("code 803 and code 100 does not exist map to CodeNotFound", func(t *testing.T) {
		cases := []struct {
			name     string
			body     string
			wantCode string
		}{
			{"code 803 alias missing", `{"error":{"message":"(#803) Some of the aliases you requested do not exist","code":803}}`, publish.CodeNotFound},
			{"code 100 subcode 0 does not exist", `{"error":{"message":"Unsupported get request. Object with ID '999' DOES NOT EXIST","code":100,"error_subcode":0}}`, publish.CodeNotFound},
			{"code 100 non-zero subcode stays rejected", `{"error":{"message":"Metric does not exist","code":100,"error_subcode":999}}`, publish.CodeRejected},
			{"code 100 other message stays rejected", `{"error":{"message":"Invalid parameter","code":100}}`, publish.CodeRejected},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				f, srv := newFake(t)
				f.on("GET /1111_2222", graphErr(400, tc.body, nil))
				_, err := newConn(srv).FetchMetrics(context.Background(), account(Settings{}), "1111_2222")
				if publish.ErrorCode(err) != tc.wantCode || publish.IsTransient(err) {
					t.Fatalf("got err=%v (code=%s transient=%v), want permanent %s",
						err, publish.ErrorCode(err), publish.IsTransient(err), tc.wantCode)
				}
			})
		}
	})

	t.Run("code 190, 102 and whitespace token return CodeAuth", func(t *testing.T) {
		for _, code := range []string{"190", "102"} {
			f, srv := newFake(t)
			f.on("GET /"+pageID, graphErr(400, `{"error":{"message":"Invalid token","code":`+code+`}}`, nil))
			_, err := newConn(srv).TestConnection(context.Background(), account(Settings{}))
			if publish.ErrorCode(err) != publish.CodeAuth || publish.IsTransient(err) {
				t.Fatalf("code %s: got %v, want permanent CodeAuth", code, err)
			}
		}

		f, srv := newFake(t)
		wsAcc := account(Settings{})
		wsAcc.Credentials = json.RawMessage(`{"pageAccessToken":"   \t\n  "}`)
		_, err := newConn(srv).FetchMetrics(context.Background(), wsAcc, "1111_2222")
		if publish.ErrorCode(err) != publish.CodeAuth || publish.IsTransient(err) || f.count() != 0 {
			t.Fatalf("whitespace token: err=%v calls=%d, want permanent CodeAuth with 0 calls", err, f.count())
		}
	})

	t.Run("setUsageRetryAfter overrides empty, whitespace, or 0 Retry-After", func(t *testing.T) {
		for _, ra := range []string{"", "   ", "0", " 0 "} {
			f, srv := newFake(t)
			hdr := map[string]string{
				"X-Page-Usage": `{"estimated_time_to_regain_access": 4}`,
			}
			if ra != "" {
				hdr["Retry-After"] = ra
			}
			f.on("POST /"+pageID+"/feed", graphErr(400, `{"error":{"message":"Page limit","code":32}}`, hdr))
			_, err := newConn(srv).Publish(context.Background(), account(Settings{}), publish.PostContent{Text: "hi"}, "")
			if publish.ErrorCode(err) != publish.CodeRateLimit {
				t.Fatalf("ra=%q: got %v", ra, err)
			}
			if d, ok := publish.RetryAfter(err); !ok || d != 4*time.Minute {
				t.Fatalf("ra=%q: RetryAfter=(%v, %v), want 4m", ra, d, ok)
			}
		}
	})
}

func TestFetchMetricsRoutingTrimAndClientError(t *testing.T) {
	t.Run("trims externalID and routes plain numeric page ID to pageMetrics", func(t *testing.T) {
		f, srv := newFake(t)
		f.on("GET /555666", func(w http.ResponseWriter, r *http.Request) {
			if !strings.Contains(r.Form.Get("fields"), "reactions.summary(total_count)") {
				t.Errorf("expected page fields, got %q", r.Form.Get("fields"))
			}
			jsonReply(`{"id":"555666","reactions":{"summary":{"total_count":9}},"comments":{"summary":{"total_count":2}}}`)(w, r)
		})
		f.on("GET /555666/insights", jsonReply(`{"data":[{"name":"post_media_view","values":[{"value":120}]}]}`))
		m, err := newConn(srv).FetchMetrics(context.Background(), account(Settings{Target: TargetPage}), "  555666  ")
		if err != nil {
			t.Fatal(err)
		}
		if m.Likes == nil || *m.Likes != 9 || m.Impressions == nil || *m.Impressions != 120 {
			t.Fatalf("metrics = %+v", m)
		}
	})

	t.Run("session propagates c.client error without secret leak", func(t *testing.T) {
		f, srv := newFake(t)
		c := newConn(srv, func(o *Options) {
			o.Client = func(context.Context) (ClientConfig, error) {
				return ClientConfig{}, errors.New("vault failure raw-secret-xyz")
			}
		})
		_, err := c.FetchMetrics(context.Background(), account(Settings{}), "1111_2222")
		if err == nil || publish.ErrorCode(err) != publish.CodeServer || !publish.IsTransient(err) {
			t.Fatalf("got err=%v (code=%s transient=%v), want transient CodeServer",
				err, publish.ErrorCode(err), publish.IsTransient(err))
		}
		if strings.Contains(err.Error(), "raw-secret-xyz") {
			t.Fatalf("raw client error leaked: %v", err)
		}
		if f.count() != 0 {
			t.Fatalf("expected 0 HTTP calls when client config fails, got %d", f.count())
		}
	})

	t.Run("New clones metric slices so caller mutation has no effect", func(t *testing.T) {
		igMet := []string{"views", "saved"}
		pageMet := []string{"post_media_view"}
		c := New(Options{InstagramMetrics: igMet, PageMetrics: pageMet})
		igMet[0] = "mutated"
		pageMet[0] = "mutated"
		if c.igMet[0] != "views" || c.pageMet[0] != "post_media_view" {
			t.Fatalf("slices were not cloned: ig=%v page=%v", c.igMet, c.pageMet)
		}
	})
}
