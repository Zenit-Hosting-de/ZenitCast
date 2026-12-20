package linkedin

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
)

const authCode = "auth-code-SECRET"

func oauthHandler(t *testing.T, acls string, aclStatus int) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/oauth/v2/accessToken":
			_ = r.ParseForm()
			if r.Method != http.MethodPost || r.Form.Get("grant_type") != "authorization_code" || r.Form.Get("code") != authCode ||
				r.Form.Get("client_id") != "client-id" || r.Form.Get("client_secret") != clientSecret ||
				r.Form.Get("redirect_uri") != "https://zc.example/api/oauth/linkedin/callback" {
				t.Errorf("token form %v", r.Form)
			}
			_, _ = w.Write([]byte(`{"access_token":"` + accessToken + `","expires_in":5184000,"refresh_token":"` + refreshToken + `","refresh_token_expires_in":31536000,"scope":"r_organization_social,w_organization_social"}`))
		case "/rest/organizationAcls":
			checkHeaders(t, r, accessToken)
			if r.URL.Query().Get("q") != "roleAssignee" || r.URL.Query().Get("state") != "APPROVED" {
				t.Errorf("acl query %q", r.URL.RawQuery)
			}
			if aclStatus != 0 {
				w.WriteHeader(aclStatus)
				return
			}
			_, _ = w.Write([]byte(acls))
		case "/rest/organizations/4242":
			_, _ = w.Write([]byte(`{"id":4242,"localizedName":"Zenit Hosting"}`))
		case "/rest/organizations/77":
			w.WriteHeader(http.StatusForbidden)
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL)
		}
	}
}

const redirect = "https://zc.example/api/oauth/linkedin/callback"

func TestBeginOAuth(t *testing.T) {
	f := newFixture(t, func(w http.ResponseWriter, r *http.Request) { t.Errorf("unexpected request") })
	b, err := f.c.BeginOAuth(context.Background(), json.RawMessage(`{"organizationId":"https://www.linkedin.com/company/4242/"}`), redirect, "state-1")
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(b.AuthorizeURL)
	q := u.Query()
	if u.Path != "/oauth/v2/authorization" || q.Get("response_type") != "code" || q.Get("client_id") != "client-id" ||
		q.Get("redirect_uri") != redirect || q.Get("state") != "state-1" || q.Get("scope") != "w_organization_social r_organization_social" {
		t.Fatalf("authorize url %s", b.AuthorizeURL)
	}
	if strings.Contains(b.AuthorizeURL, clientSecret) || len(b.Pending) != 0 {
		t.Fatalf("secret in begin result")
	}
	var st Settings
	_ = json.Unmarshal(b.Settings, &st)
	if st.OrganizationID != "4242" {
		t.Fatalf("settings %s", b.Settings)
	}
	if _, err := f.c.BeginOAuth(context.Background(), json.RawMessage(`{"organizationId":"nope"}`), redirect, "s"); publish.ErrorCode(err) != publish.CodeInvalidAccount {
		t.Fatalf("err %v", err)
	}
	if _, err := f.c.BeginOAuth(context.Background(), nil, redirect, "s"); err != nil {
		t.Fatalf("empty settings: %v", err)
	}
}

func TestBeginOAuthWithoutClient(t *testing.T) {
	c := New(Options{})
	if _, err := c.BeginOAuth(context.Background(), nil, redirect, "s"); publish.ErrorCode(err) != publish.CodeInvalidAccount {
		t.Fatalf("err %v", err)
	}
	c = New(Options{Client: func(context.Context) (ClientConfig, error) { return ClientConfig{}, errors.New("db down") }})
	if _, err := c.BeginOAuth(context.Background(), nil, redirect, "s"); publish.ErrorCode(err) != publish.CodeInvalidAccount {
		t.Fatalf("err %v", err)
	}
	c = New(Options{Client: func(context.Context) (ClientConfig, error) {
		return ClientConfig{ClientID: "dyn", ClientSecret: "x"}, nil
	}})
	b, err := c.BeginOAuth(context.Background(), nil, redirect, "s")
	if err != nil || !strings.HasPrefix(b.AuthorizeURL, DefaultAuthBaseURL+"/oauth/v2/authorization?") || !strings.Contains(b.AuthorizeURL, "client_id=dyn") {
		t.Fatalf("url %s err %v", b.AuthorizeURL, err)
	}
}

func TestCompleteOAuthWithOrganization(t *testing.T) {
	acls := `{"elements":[{"role":"ADMINISTRATOR","state":"APPROVED","organization":"urn:li:organization:4242","roleAssignee":"urn:li:person:a"},{"role":"ANALYST","state":"APPROVED","organization":"urn:li:organization:9"}]}`
	f := newFixture(t, oauthHandler(t, acls, 0))
	res, err := f.c.CompleteOAuth(context.Background(), json.RawMessage(`{"organizationId":"4242","visibility":"LOGGED_IN"}`), nil, redirect, authCode)
	if err != nil {
		t.Fatal(err)
	}
	var creds Credentials
	_ = json.Unmarshal(res.Credentials, &creds)
	if creds.AccessToken != accessToken || creds.RefreshToken != refreshToken || creds.ExpiresAt == nil ||
		!creds.ExpiresAt.Equal(testNow.Add(60*24*time.Hour)) || creds.RefreshTokenExpiresAt == nil {
		t.Fatalf("creds %+v", creds)
	}
	if res.ExpiresAt == nil || !res.ExpiresAt.Equal(*creds.ExpiresAt) || res.DisplayName != "Zenit Hosting" {
		t.Fatalf("res %+v", res)
	}
	var st Settings
	_ = json.Unmarshal(res.Settings, &st)
	if st.OrganizationID != "4242" || st.OrganizationName != "Zenit Hosting" || st.Visibility != "LOGGED_IN" {
		t.Fatalf("settings %+v", st)
	}
	if strings.Contains(string(res.Settings), accessToken) {
		t.Fatalf("token in settings")
	}
}

func TestCompleteOAuthPicksSingleOrganization(t *testing.T) {
	acls := `{"elements":[{"role":"CONTENT_ADMINISTRATOR","state":"APPROVED","organizationTarget":"urn:li:organization:77"}]}`
	f := newFixture(t, oauthHandler(t, acls, 0))
	res, err := f.c.CompleteOAuth(context.Background(), nil, nil, redirect, authCode)
	if err != nil {
		t.Fatal(err)
	}
	var st Settings
	_ = json.Unmarshal(res.Settings, &st)
	if st.OrganizationID != "77" || res.DisplayName != "LinkedIn-Organisation 77" {
		t.Fatalf("settings %+v display %q", st, res.DisplayName)
	}
}

func TestCompleteOAuthOrganizationErrors(t *testing.T) {
	tests := []struct {
		name     string
		settings string
		acls     string
		status   int
		code     string
	}{
		{"not admin", `{"organizationId":"4242"}`, `{"elements":[{"role":"ANALYST","state":"APPROVED","organization":"urn:li:organization:4242"}]}`, 0, publish.CodeAuth},
		{"none", ``, `{"elements":[]}`, 0, publish.CodeAuth},
		{"several", ``, `{"elements":[{"role":"ADMINISTRATOR","organization":"urn:li:organization:1"},{"role":"ADMINISTRATOR","organization":"urn:li:organization:2"}]}`, 0, publish.CodeInvalidAccount},
		{"acl forbidden without id", ``, ``, http.StatusForbidden, publish.CodeInvalidAccount},
		{"acl rate limit", `{"organizationId":"4242"}`, ``, http.StatusTooManyRequests, publish.CodeRateLimit},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t, oauthHandler(t, tt.acls, tt.status))
			var settings json.RawMessage
			if tt.settings != "" {
				settings = json.RawMessage(tt.settings)
			}
			_, err := f.c.CompleteOAuth(context.Background(), settings, nil, redirect, authCode)
			if publish.ErrorCode(err) != tt.code {
				t.Fatalf("err %v, want code %s", err, tt.code)
			}
			if strings.Contains(err.Error(), accessToken) {
				t.Fatalf("token leaked: %v", err)
			}
		})
	}
}

func TestCompleteOAuthACLForbiddenWithOrganization(t *testing.T) {
	f := newFixture(t, oauthHandler(t, "", http.StatusForbidden))
	res, err := f.c.CompleteOAuth(context.Background(), json.RawMessage(`{"organizationId":"4242"}`), nil, redirect, authCode)
	if err != nil || res.DisplayName != "Zenit Hosting" {
		t.Fatalf("res %+v err %v", res, err)
	}
}

func TestCompleteOAuthExchangeFailureRedactsSecrets(t *testing.T) {
	f := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":"invalid_request","error_description":"code ` + authCode + ` with secret ` + clientSecret + ` is invalid"}`))
	})
	_, err := f.c.CompleteOAuth(context.Background(), json.RawMessage(`{"organizationId":"4242"}`), nil, redirect, authCode)
	if publish.ErrorCode(err) != publish.CodeRejected {
		t.Fatalf("err %v", err)
	}
	if strings.Contains(err.Error(), authCode) || strings.Contains(err.Error(), clientSecret) {
		t.Fatalf("secret leaked: %v", err)
	}
}

func TestCompleteOAuthTokenWithoutAccessToken(t *testing.T) {
	f := newFixture(t, func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(`{}`)) })
	_, err := f.c.CompleteOAuth(context.Background(), nil, nil, redirect, authCode)
	if publish.ErrorCode(err) != publish.CodeInvalidResponse {
		t.Fatalf("err %v", err)
	}
}

func TestRefreshCredentials(t *testing.T) {
	f := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"access_token":"new","expires_in":60,"refresh_token":"rotated-refresh","refresh_token_expires_in":120}`))
	})
	acc := account(t, Credentials{AccessToken: accessToken, RefreshToken: refreshToken, Scope: "s"})
	res, err := f.c.RefreshCredentials(context.Background(), acc)
	if err != nil {
		t.Fatal(err)
	}
	var nc Credentials
	_ = json.Unmarshal(res.Credentials, &nc)
	if nc.AccessToken != "new" || nc.RefreshToken != "rotated-refresh" || nc.Scope != "s" ||
		!nc.RefreshTokenExpiresAt.Equal(testNow.Add(2*time.Minute)) || res.DisplayName != "Zenit" {
		t.Fatalf("creds %+v res %+v", nc, res)
	}
	if _, err := f.c.RefreshCredentials(context.Background(), account(t, Credentials{AccessToken: accessToken})); publish.ErrorCode(err) != publish.CodeAuth {
		t.Fatalf("err %v", err)
	}
}

func TestRefreshServerErrorIsTransient(t *testing.T) {
	f := newFixture(t, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusBadGateway) })
	_, err := f.c.RefreshToken(context.Background(), Credentials{RefreshToken: refreshToken})
	if !publish.IsTransient(err) || publish.ErrorCode(err) != publish.CodeServer {
		t.Fatalf("err %v", err)
	}
}

func TestCompleteOAuthInvalidOrgBeforeExchangeCode(t *testing.T) {
	f := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
		t.Fatalf("unexpected request %s %s (must validate organizationId before ExchangeCode)", r.Method, r.URL.Path)
	})
	_, err := f.c.CompleteOAuth(context.Background(), json.RawMessage(`{"organizationId":"not-a-valid-id"}`), nil, redirect, authCode)
	if publish.ErrorCode(err) != publish.CodeInvalidAccount || publish.IsTransient(err) {
		t.Fatalf("err %v, want permanent CodeInvalidAccount", err)
	}
}
