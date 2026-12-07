package x

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
)

// TestRefreshAccountReload covers the decision after X rejected the refresh
// token: only credentials with a different refresh token, as stored by
// another process, may be used; anything else keeps the auth error.
func TestRefreshAccountReload(t *testing.T) {
	soon := fixedNow.Add(refreshLeeway - time.Second)
	later := fixedNow.Add(time.Hour)
	stored := func(c Credentials) json.RawMessage { b, _ := json.Marshal(c); return b }
	tests := []struct {
		name       string
		tokenErr   int // status for the first token request
		reload     func() (json.RawMessage, error)
		noReload   bool
		wantAccess string
		wantCode   string
		transient  bool
		wantCalls  int // token requests
	}{
		{name: "server error is not an auth failure", tokenErr: 503, noReload: true,
			wantCode: publish.CodeServer, transient: true, wantCalls: 1},
		{name: "reload fails", tokenErr: 400,
			reload:   func() (json.RawMessage, error) { return nil, errors.New("db down") },
			wantCode: publish.CodeAuth, wantCalls: 1},
		{name: "stored credentials unreadable", tokenErr: 400,
			reload:   func() (json.RawMessage, error) { return json.RawMessage(`{`), nil },
			wantCode: publish.CodeAuth, wantCalls: 1},
		{name: "stored without refresh token", tokenErr: 400,
			reload: func() (json.RawMessage, error) {
				return stored(Credentials{AccessToken: "other", ExpiresAt: &later}), nil
			},
			wantCode: publish.CodeAuth, wantCalls: 1},
		{name: "stored token unchanged", tokenErr: 400,
			reload: func() (json.RawMessage, error) {
				return stored(Credentials{AccessToken: "other", ExpiresAt: &later, RefreshToken: refreshToken}), nil
			},
			wantCode: publish.CodeAuth, wantCalls: 1},
		{name: "rotated and still valid", tokenErr: 400,
			reload: func() (json.RawMessage, error) {
				return stored(Credentials{AccessToken: "rotated", ExpiresAt: &later, RefreshToken: "refresh-2"}), nil
			},
			wantAccess: "rotated", wantCalls: 1},
		{name: "rotated without expiry", tokenErr: 400,
			reload: func() (json.RawMessage, error) {
				return stored(Credentials{AccessToken: "rotated", RefreshToken: "refresh-2"}), nil
			},
			wantAccess: "rotated", wantCalls: 1},
		{name: "rotated but expiring within leeway", tokenErr: 400,
			reload: func() (json.RawMessage, error) {
				return stored(Credentials{AccessToken: "rotated", ExpiresAt: &soon, RefreshToken: "refresh-2"}), nil
			},
			wantAccess: "fresh", wantCalls: 2},
		{name: "rotated without access token", tokenErr: 400,
			reload: func() (json.RawMessage, error) {
				return stored(Credentials{RefreshToken: "refresh-2"}), nil
			},
			wantAccess: "fresh", wantCalls: 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			calls := 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/2/oauth2/token" {
					t.Errorf("unexpected %s", r.URL.Path)
					return
				}
				_ = r.ParseForm()
				calls++
				switch r.PostForm.Get("refresh_token") {
				case refreshToken:
					w.WriteHeader(tt.tokenErr)
					_, _ = w.Write([]byte(`{"error":"invalid_request"}`))
				case "refresh-2":
					_, _ = w.Write([]byte(`{"access_token":"fresh","expires_in":7200,"refresh_token":"refresh-3"}`))
				default:
					t.Errorf("refresh_token %q", r.PostForm.Get("refresh_token"))
				}
			}))
			t.Cleanup(srv.Close)
			reloads := 0
			c := New(Options{
				HTTP:     publish.NewHTTP(publish.HTTPOptions{Now: func() time.Time { return fixedNow }}),
				ClientID: "client-id", ClientSecret: clientSecret,
				APIBaseURL: srv.URL, AuthBaseURL: srv.URL,
				Now: func() time.Time { return fixedNow },
				Reload: func(_ context.Context, acc publish.Account) (publish.Account, error) {
					reloads++
					if tt.reload == nil {
						return acc, nil
					}
					cr, err := tt.reload()
					acc.Credentials = cr
					return acc, err
				},
			})
			creds := validCreds()
			creds.ExpiresAt = &fixedNow
			res, err := c.RefreshCredentials(context.Background(), account(t, creds))
			noSecrets(t, err)
			if calls != tt.wantCalls {
				t.Fatalf("token calls %d, want %d", calls, tt.wantCalls)
			}
			if tt.noReload && reloads != 0 {
				t.Fatalf("reload called %d times", reloads)
			}
			if tt.wantCode != "" {
				if publish.ErrorCode(err) != tt.wantCode || publish.IsTransient(err) != tt.transient {
					t.Fatalf("err %v, want %s transient %v", err, tt.wantCode, tt.transient)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			var got Credentials
			if err := json.Unmarshal(res.Credentials, &got); err != nil || got.AccessToken != tt.wantAccess {
				t.Fatalf("credentials %s err %v, want access %s", res.Credentials, err, tt.wantAccess)
			}
		})
	}
}

func TestRateLimitWait(t *testing.T) {
	unix := func(d time.Duration) string { return strconv.FormatInt(fixedNow.Add(d).Unix(), 10) }
	tests := []struct {
		name   string
		header map[string]string
		want   time.Duration
		ok     bool
	}{
		{"no headers", nil, 0, false},
		{"daily remaining but no reset", map[string]string{"X-User-Limit-24hour-Remaining": "3", "X-User-Limit-24hour-Reset": unix(time.Hour)}, 0, false},
		{"daily exhausted without reset falls back to window", map[string]string{
			"X-User-Limit-24hour-Remaining": " 0 ", "X-Rate-Limit-Reset": unix(time.Minute)}, time.Minute, true},
		{"daily exhausted with garbage reset falls back to window", map[string]string{
			"X-User-Limit-24hour-Remaining": "0", "X-User-Limit-24hour-Reset": "soon", "X-Rate-Limit-Reset": unix(2 * time.Minute)}, 2 * time.Minute, true},
		{"reset in milliseconds or seconds-from-now rejected", map[string]string{"X-Rate-Limit-Reset": "900"}, 0, false},
		{"negative reset rejected", map[string]string{"X-Rate-Limit-Reset": "-1700000000"}, 0, false},
		{"reset now clamps to one second", map[string]string{"X-Rate-Limit-Reset": unix(0)}, time.Second, true},
		{"whitespace tolerated", map[string]string{"X-Rate-Limit-Reset": " " + unix(30*time.Second) + " "}, 30 * time.Second, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := http.Header{}
			for k, v := range tt.header {
				h.Set(k, v)
			}
			got, ok := rateLimitWait(h, fixedNow)
			if got != tt.want || ok != tt.ok {
				t.Fatalf("got %v %v, want %v %v", got, ok, tt.want, tt.ok)
			}
		})
	}
}
