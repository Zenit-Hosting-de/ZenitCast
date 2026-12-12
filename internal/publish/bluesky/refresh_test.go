package bluesky

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
)

func makeTestJWT(exp time.Time) string {
	hdr := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"HS256","typ":"JWT"}`))
	pay := base64.RawURLEncoding.EncodeToString([]byte(fmt.Sprintf(`{"exp":%d}`, exp.Unix())))
	return hdr + "." + pay + ".sig"
}

func TestRefreshToken(t *testing.T) {
	fixedNow := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	newExp := fixedNow.Add(2 * time.Hour)
	newAccess := makeTestJWT(newExp)

	calls := 0
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.URL.Path != "/xrpc/com.atproto.server.refreshSession" {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		if r.Header.Get("Authorization") != "Bearer old-refresh" {
			t.Errorf("unexpected auth header %q", r.Header.Get("Authorization"))
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(sessionResponse{
			AccessJwt:  newAccess,
			RefreshJwt: "new-refresh",
			Handle:     "zenit.bsky.social",
			DID:        "did:plc:zenit123",
		})
	}))
	defer ts.Close()

	c := New(Options{
		AllowInsecureHTTP: true,
		Now:               func() time.Time { return fixedNow },
	})
	acc := publish.Account{
		ID:          uuid.New(),
		Platform:    domain.PlatformBluesky,
		DisplayName: "@zenit.bsky.social",
		Settings:    json.RawMessage(`{"serviceUrl":"` + ts.URL + `"}`),
		Credentials: json.RawMessage(`{"authType":"app-password","identifier":"zenit.bsky.social","appPassword":"pw","accessJwt":"old","refreshJwt":"old-refresh","did":"did:plc:zenit123"}`),
	}

	res, err := publish.RefreshToken(context.Background(), c, acc)
	if err != nil {
		t.Fatalf("RefreshToken: %v", err)
	}
	if calls != 1 {
		t.Fatalf("refreshSession calls = %d, want 1", calls)
	}
	var nc Credentials
	if err := json.Unmarshal(res.Credentials, &nc); err != nil {
		t.Fatal(err)
	}
	if nc.AccessJwt != newAccess || nc.RefreshJwt != "new-refresh" {
		t.Fatalf("unexpected credentials %+v", nc)
	}
	if res.ExpiresAt == nil || !res.ExpiresAt.Equal(newExp) {
		t.Fatalf("ExpiresAt = %v, want %v", res.ExpiresAt, newExp)
	}
}
