package meta

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
)

func TestRefreshToken(t *testing.T) {
	fixedNow := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v24.0/oauth/access_token":
			q := r.URL.Query()
			if q.Get("grant_type") != "fb_exchange_token" || q.Get("fb_exchange_token") != "old-user-token" {
				t.Errorf("unexpected query %v", q)
			}
			_, _ = w.Write([]byte(`{"access_token":"new-user-token","token_type":"bearer","expires_in":5184000}`))
		case "/v24.0/me/accounts":
			_, _ = w.Write([]byte(`{"data":[{"id":"123","name":"Zenit Page","access_token":"new-long-token"}]}`))
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer ts.Close()

	c := New(Options{
		HTTPOptions:  publish.HTTPOptions{AllowInternalAddresses: true},
		ClientID:     "app-id",
		ClientSecret: "app-secret",
		GraphBaseURL: ts.URL,
		Now:          func() time.Time { return fixedNow },
	})

	acc := publish.Account{
		ID:          uuid.New(),
		Platform:    domain.PlatformMeta,
		DisplayName: "Zenit Page",
		Settings:    json.RawMessage(`{"target":"page","pageId":"123"}`),
		Credentials: json.RawMessage(`{"pageAccessToken":"old-token","userAccessToken":"old-user-token"}`),
	}
	res, err := publish.RefreshToken(context.Background(), c, acc)
	if err != nil {
		t.Fatalf("RefreshToken: %v", err)
	}
	var nc Credentials
	if err := json.Unmarshal(res.Credentials, &nc); err != nil {
		t.Fatal(err)
	}
	if nc.PageAccessToken != "new-long-token" {
		t.Fatalf("PageAccessToken = %q, want new-long-token", nc.PageAccessToken)
	}
	wantExp := fixedNow.Add(5184000 * time.Second)
	if res.ExpiresAt == nil || !res.ExpiresAt.Equal(wantExp) {
		t.Fatalf("ExpiresAt = %v, want %v", res.ExpiresAt, wantExp)
	}

	// Missing token yields permanent CodeAuth.
	emptyAcc := acc
	emptyAcc.Credentials = json.RawMessage(`{"pageAccessToken":""}`)
	if _, err := c.RefreshToken(context.Background(), emptyAcc); publish.ErrorCode(err) != publish.CodeAuth {
		t.Fatalf("empty token err = %v, want CodeAuth", err)
	}
}
