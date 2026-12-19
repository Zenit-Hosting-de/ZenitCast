package meta

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
)

const (
	redirectURI = "https://zenit.example/api/oauth/meta/callback"
	authCode    = "auth-code-SECRET"
	shortToken  = "short-user-token-SECRET"
	longToken   = "long-user-token-SECRET"
)

const pagesJSON = `{"data":[
 {"id":"1111","name":"Zenit","access_token":"` + pageToken + `"},
 {"id":"2222","name":"Zenit Shop","access_token":"page-token-2","instagram_business_account":{"id":"` + igID + `","username":"zenitshop"}}
],"paging":{"cursors":{"before":"a","after":"b"}}}`

func oauthFake(t *testing.T, pages string) (*fakeGraph, *Connector) {
	f, srv := newFake(t)
	f.on("POST /oauth/access_token", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.RawQuery != "" {
			t.Errorf("secrets must not be in URL query: %s", r.URL.RawQuery)
		}
		if ct := r.Header.Get("Content-Type"); ct != "application/x-www-form-urlencoded" {
			t.Errorf("content type %q", ct)
		}
		q := r.PostForm
		if q.Get("client_id") != "app-id" || q.Get("client_secret") != appSecret {
			t.Errorf("client credentials %v", q)
		}
		switch {
		case q.Get("code") != "":
			if q.Get("code") != authCode || q.Get("redirect_uri") != redirectURI {
				t.Errorf("code exchange %v", q)
			}
			jsonReply(`{"access_token":"`+shortToken+`","token_type":"bearer","expires_in":5183}`)(w, r)
		case q.Get("grant_type") == "fb_exchange_token":
			if q.Get("fb_exchange_token") != shortToken {
				t.Errorf("long-lived exchange %v", q)
			}
			jsonReply(`{"access_token":"`+longToken+`","token_type":"bearer","expires_in":5183944}`)(w, r)
		default:
			t.Errorf("unexpected token request %v", q)
		}
	})
	f.on("GET /me/accounts", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+longToken {
			t.Errorf("Authorization %q", r.Header.Get("Authorization"))
		}
		if r.Form.Get("appsecret_proof") != appSecretProof(appSecret, longToken) {
			t.Errorf("proof %q", r.Form.Get("appsecret_proof"))
		}
		if !strings.Contains(r.Form.Get("fields"), "instagram_business_account") {
			t.Errorf("fields %q", r.Form.Get("fields"))
		}
		jsonReply(pages)(w, r)
	})
	return f, newConn(srv)
}

func TestBeginOAuth(t *testing.T) {
	_, srv := newFake(t)
	c := newConn(srv)
	b, err := c.BeginOAuth(context.Background(), json.RawMessage(`{"target":"Instagram","pageId":" 2222 ","imageUrl":" https://img.example/a.jpg "}`), redirectURI, "state-1")
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(b.AuthorizeURL)
	if err != nil {
		t.Fatal(err)
	}
	if u.Host != "dialog.example" || u.Path != "/v24.0/dialog/oauth" {
		t.Fatalf("url %s", b.AuthorizeURL)
	}
	q := u.Query()
	if q.Get("client_id") != "app-id" || q.Get("redirect_uri") != redirectURI || q.Get("state") != "state-1" ||
		q.Get("response_type") != "code" || q.Get("scope") != DefaultScopes {
		t.Fatalf("query %v", q)
	}
	if strings.Contains(b.AuthorizeURL, appSecret) {
		t.Fatal("secret in authorize URL")
	}
	var st Settings
	_ = json.Unmarshal(b.Settings, &st)
	if st.Target != TargetInstagram || st.PageID != "2222" || st.ImageURL != "https://img.example/a.jpg" || b.Pending != nil {
		t.Fatalf("settings %+v pending %s", st, b.Pending)
	}
}

func TestBeginOAuthErrors(t *testing.T) {
	_, srv := newFake(t)
	if _, err := newConn(srv).BeginOAuth(context.Background(), json.RawMessage(`{"pageId":"x/y"}`), redirectURI, "s"); publish.ErrorCode(err) != publish.CodeInvalidAccount {
		t.Fatalf("bad page id: %v", err)
	}
	c := newConn(srv, func(o *Options) { o.ClientSecret = "" })
	if _, err := c.BeginOAuth(context.Background(), nil, redirectURI, "s"); publish.ErrorCode(err) != publish.CodeInvalidAccount {
		t.Fatalf("missing app: %v", err)
	}
	c = newConn(srv, func(o *Options) {
		o.Client = func(context.Context) (ClientConfig, error) { return ClientConfig{}, errors.New("db down") }
	})
	if _, err := c.BeginOAuth(context.Background(), nil, redirectURI, "s"); err == nil || strings.Contains(err.Error(), "db down") {
		t.Fatalf("client error: %v", err)
	}
}

func TestBeginOAuthClientFunc(t *testing.T) {
	_, srv := newFake(t)
	calls := 0
	c := newConn(srv, func(o *Options) {
		o.Client = func(context.Context) (ClientConfig, error) {
			calls++
			return ClientConfig{ClientID: "dynamic-id", ClientSecret: "s3cret-dyn"}, nil
		}
	})
	b, err := c.BeginOAuth(context.Background(), nil, redirectURI, "s")
	if err != nil || !strings.Contains(b.AuthorizeURL, "client_id=dynamic-id") || calls != 1 {
		t.Fatalf("b %+v err %v calls %d", b, err, calls)
	}
}

func TestCompleteOAuthPage(t *testing.T) {
	_, c := oauthFake(t, pagesJSON)
	res, err := c.CompleteOAuth(context.Background(), json.RawMessage(`{}`), nil, redirectURI, authCode)
	if err != nil {
		t.Fatal(err)
	}
	var creds Credentials
	_ = json.Unmarshal(res.Credentials, &creds)
	if creds.PageAccessToken != pageToken {
		t.Fatalf("creds %+v", creds)
	}
	var st Settings
	_ = json.Unmarshal(res.Settings, &st)
	if st.Target != TargetPage || st.PageID != "1111" || st.PageName != "Zenit" || len(st.AvailablePages) != 2 ||
		st.AvailablePages[1].InstagramUsername != "zenitshop" {
		t.Fatalf("settings %+v", st)
	}
	if res.DisplayName != "Zenit" || res.ExpiresAt != nil {
		t.Fatalf("res %+v", res)
	}
	for _, s := range []string{pageToken, shortToken, longToken} {
		if strings.Contains(string(res.Settings), s) {
			t.Fatalf("token in settings: %s", res.Settings)
		}
	}
	// The stored account works with Publish.
	acc := publish.Account{Settings: res.Settings, Credentials: res.Credentials}
	if _, err := c.session(context.Background(), acc); err != nil {
		t.Fatal(err)
	}
}

func TestCompleteOAuthSelectedPage(t *testing.T) {
	_, c := oauthFake(t, pagesJSON)
	res, err := c.CompleteOAuth(context.Background(), json.RawMessage(`{"pageId":"2222"}`), nil, redirectURI, authCode)
	if err != nil {
		t.Fatal(err)
	}
	var creds Credentials
	_ = json.Unmarshal(res.Credentials, &creds)
	var st Settings
	_ = json.Unmarshal(res.Settings, &st)
	if creds.PageAccessToken != "page-token-2" || st.PageID != "2222" || st.InstagramUserID != igID {
		t.Fatalf("creds %+v settings %+v", creds, st)
	}
}

func TestCompleteOAuthInstagram(t *testing.T) {
	// Without pageId the first Page with a linked Instagram account is used.
	_, c := oauthFake(t, pagesJSON)
	res, err := c.CompleteOAuth(context.Background(), json.RawMessage(`{"target":"instagram"}`), nil, redirectURI, authCode)
	if err != nil {
		t.Fatal(err)
	}
	var st Settings
	_ = json.Unmarshal(res.Settings, &st)
	if st.Target != TargetInstagram || st.PageID != "2222" || st.InstagramUserID != igID || st.InstagramUsername != "zenitshop" {
		t.Fatalf("settings %+v", st)
	}
	if res.DisplayName != "@zenitshop" {
		t.Fatalf("display %q", res.DisplayName)
	}
}

func TestCompleteOAuthInstagramNotLinked(t *testing.T) {
	_, c := oauthFake(t, pagesJSON)
	_, err := c.CompleteOAuth(context.Background(), json.RawMessage(`{"target":"instagram","pageId":"1111"}`), nil, redirectURI, authCode)
	if publish.ErrorCode(err) != publish.CodeInvalidAccount || !strings.Contains(err.Error(), "Instagram") {
		t.Fatalf("err %v", err)
	}
}

func TestCompleteOAuthPageNotGranted(t *testing.T) {
	_, c := oauthFake(t, pagesJSON)
	if _, err := c.CompleteOAuth(context.Background(), json.RawMessage(`{"pageId":"9999"}`), nil, redirectURI, authCode); publish.ErrorCode(err) != publish.CodeInvalidAccount {
		t.Fatalf("err %v", err)
	}
}

func TestCompleteOAuthNoPages(t *testing.T) {
	_, c := oauthFake(t, `{"data":[]}`)
	if _, err := c.CompleteOAuth(context.Background(), nil, nil, redirectURI, authCode); publish.ErrorCode(err) != publish.CodeInvalidAccount {
		t.Fatalf("err %v", err)
	}
}

func TestCompleteOAuthPagination(t *testing.T) {
	f, srv := newFake(t)
	f.on("POST /oauth/access_token", jsonReply(`{"access_token":"`+longToken+`"}`))
	var n atomic.Int32
	f.on("GET /me/accounts", func(w http.ResponseWriter, r *http.Request) {
		if n.Add(1) == 1 {
			jsonReply(`{"data":[{"id":"1","name":"A","access_token":"tok-a"}],"paging":{"cursors":{"after":"cur"},"next":"https://graph.example/next"}}`)(w, r)
			return
		}
		if r.Form.Get("after") != "cur" {
			t.Errorf("after %q", r.Form.Get("after"))
		}
		jsonReply(`{"data":[{"id":"2","name":"B","access_token":"tok-b"}]}`)(w, r)
	})
	res, err := newConn(srv).CompleteOAuth(context.Background(), json.RawMessage(`{"pageId":"2"}`), nil, redirectURI, authCode)
	if err != nil || n.Load() != 2 {
		t.Fatalf("err %v n %d", err, n.Load())
	}
	var st Settings
	_ = json.Unmarshal(res.Settings, &st)
	if st.PageID != "2" || len(st.AvailablePages) != 2 {
		t.Fatalf("settings %+v", st)
	}
}

func TestCompleteOAuthCodeRejected(t *testing.T) {
	f, srv := newFake(t)
	f.on("POST /oauth/access_token", graphErr(400,
		`{"error":{"message":"This authorization code has been used.","type":"OAuthException","code":100,"error_subcode":36009}}`, nil))
	_, err := newConn(srv).CompleteOAuth(context.Background(), nil, nil, redirectURI, authCode)
	if err == nil || publish.IsTransient(err) {
		t.Fatalf("err %v", err)
	}
	for _, s := range []string{authCode, appSecret} {
		if strings.Contains(err.Error(), s) {
			t.Fatalf("secret leaked: %v", err)
		}
	}
}

func TestCompleteOAuthRateLimited(t *testing.T) {
	f, srv := newFake(t)
	f.on("POST /oauth/access_token", graphErr(429, `{}`, map[string]string{"Retry-After": "60"}))
	_, err := newConn(srv).CompleteOAuth(context.Background(), nil, nil, redirectURI, authCode)
	if publish.ErrorCode(err) != publish.CodeRateLimit || !publish.IsTransient(err) {
		t.Fatalf("err %v", err)
	}
}

func TestCompleteOAuthEmptyToken(t *testing.T) {
	f, srv := newFake(t)
	f.on("POST /oauth/access_token", jsonReply(`{"token_type":"bearer"}`))
	_, err := newConn(srv).CompleteOAuth(context.Background(), nil, nil, redirectURI, authCode)
	if publish.ErrorCode(err) != publish.CodeInvalidResponse {
		t.Fatalf("err %v", err)
	}
}

func TestAuthorizeURLWithOptions(t *testing.T) {
	_, srv := newFake(t)
	c := newConn(srv)

	base := c.AuthorizeURLWithOptions("app-id", redirectURI, "state-no-re", false)
	if base != c.AuthorizeURL("app-id", redirectURI, "state-no-re") {
		t.Fatalf("AuthorizeURL and AuthorizeURLWithOptions(false) differ: %q vs %q",
			c.AuthorizeURL("app-id", redirectURI, "state-no-re"), base)
	}
	uNo, err := url.Parse(base)
	if err != nil {
		t.Fatal(err)
	}
	if uNo.Query().Get("auth_type") != "" {
		t.Fatalf("unexpected auth_type when rerequest=false: %v", uNo.Query())
	}

	re := c.AuthorizeURLWithOptions("app-id", redirectURI, "state-re", true)
	uRe, err := url.Parse(re)
	if err != nil {
		t.Fatal(err)
	}
	q := uRe.Query()
	if q.Get("auth_type") != "rerequest" || q.Get("client_id") != "app-id" ||
		q.Get("redirect_uri") != redirectURI || q.Get("state") != "state-re" ||
		q.Get("response_type") != "code" || q.Get("scope") != DefaultScopes {
		t.Fatalf("unexpected rerequest query: %v", q)
	}
}

func TestDiscoverPagesExtendedMetadata(t *testing.T) {
	const richPages = `{"data":[
		{"id":"1111","name":"Zenit","access_token":"` + pageToken + `"},
		{"id":"2222","name":"Zenit Shop","access_token":"page-token-2","instagram_business_account":{
			"id":"` + igID + `",
			"username":"zenitshop",
			"name":"Zenit Shop Official",
			"profile_picture_url":"https://cdn.example/ig-avatar.jpg",
			"followers_count":12450,
			"media_count":87
		}}
	]}`
	f, srv := newFake(t)
	f.on("POST /oauth/access_token", func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.PostForm.Get("code") != "":
			jsonReply(`{"access_token":"`+shortToken+`","token_type":"bearer","expires_in":5183}`)(w, r)
		case r.PostForm.Get("grant_type") == "fb_exchange_token":
			jsonReply(`{"access_token":"`+longToken+`","token_type":"bearer","expires_in":5183944}`)(w, r)
		default:
			t.Errorf("unexpected token call: %v", r.PostForm)
		}
	})
	f.on("GET /me/accounts", func(w http.ResponseWriter, r *http.Request) {
		want := "id,name,access_token,instagram_business_account{id,username,name,profile_picture_url,followers_count,media_count}"
		if got := r.Form.Get("fields"); got != want {
			t.Errorf("fields = %q, want %q", got, want)
		}
		jsonReply(richPages)(w, r)
	})

	pages, err := newConn(srv).DiscoverPages(context.Background(), redirectURI, authCode)
	if err != nil {
		t.Fatal(err)
	}
	if len(pages) != 2 {
		t.Fatalf("len(pages) = %d, want 2", len(pages))
	}
	if pages[0].InstagramBusinessAccount != nil {
		t.Fatalf("page 0 should have nil IG account, got %+v", pages[0].InstagramBusinessAccount)
	}
	ig := pages[1].InstagramBusinessAccount
	if ig == nil || ig.ID != igID || ig.Username != "zenitshop" || ig.Name != "Zenit Shop Official" ||
		ig.ProfilePictureURL != "https://cdn.example/ig-avatar.jpg" || ig.FollowersCount != 12450 || ig.MediaCount != 87 {
		t.Fatalf("unexpected IG metadata: %+v", ig)
	}
}

func TestDiscoverPagesRedactsTokensOnError(t *testing.T) {
	f, srv := newFake(t)
	f.on("POST /oauth/access_token", func(w http.ResponseWriter, r *http.Request) {
		if r.PostForm.Get("code") != "" {
			jsonReply(`{"access_token":"`+shortToken+`","token_type":"bearer"}`)(w, r)
			return
		}
		jsonReply(`{"access_token":"`+longToken+`","token_type":"bearer"}`)(w, r)
	})
	f.on("GET /me/accounts", graphErr(400,
		`{"error":{"message":"Invalid token `+longToken+` for secret `+appSecret+`","type":"OAuthException","code":190}}`, nil))

	_, err := newConn(srv).DiscoverPages(context.Background(), redirectURI, authCode)
	if err == nil {
		t.Fatal("expected error")
	}
	for _, secret := range []string{authCode, shortToken, longToken, appSecret} {
		if strings.Contains(err.Error(), secret) {
			t.Fatalf("secret %q leaked in error: %v", secret, err)
		}
	}
}
