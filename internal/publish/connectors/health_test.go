package connectors

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish/bluesky"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish/discord"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish/linkedin"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish/mastodon"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish/meta"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish/reddit"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish/tiktok"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish/x"
)

func makeJWT(exp time.Time) string {
	hdr := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"HS256"}`))
	pay, _ := json.Marshal(map[string]int64{"exp": exp.Unix()})
	return hdr + "." + base64.RawURLEncoding.EncodeToString(pay) + ".sig"
}

func TestAllEightConnectorsVerifyAndRefresh(t *testing.T) {
	publish.TestingAllowInternalAddresses.Store(true)
	t.Cleanup(func() { publish.TestingAllowInternalAddresses.Store(false) })

	now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	later := now.Add(2 * time.Hour)
	ctx := context.Background()

	// Single multiplexed httptest server serving mock responses for all 8 platforms.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		// Discord webhook
		case "/discord/webhook/1/tok":
			_, _ = w.Write([]byte(`{"id":"1","name":"News-Kanal","channel_id":"42"}`))
		// Mastodon
		case "/api/v1/accounts/verify_credentials":
			_, _ = w.Write([]byte(`{"id":"1","username":"zenit","acct":"zenit"}`))
		// Bluesky
		case "/xrpc/com.atproto.server.getSession":
			_, _ = w.Write([]byte(`{"did":"did:plc:123","handle":"zenit.bsky.social"}`))
		case "/xrpc/com.atproto.server.refreshSession":
			_, _ = w.Write([]byte(`{"accessJwt":"` + makeJWT(now.Add(4*time.Hour)) + `","refreshJwt":"ref-new","did":"did:plc:123","handle":"zenit.bsky.social"}`))
		// LinkedIn
		case "/rest/posts":
			_, _ = w.Write([]byte(`{"elements":[]}`))
		case "/oauth/v2/accessToken":
			_, _ = w.Write([]byte(`{"access_token":"li-new","expires_in":3600,"refresh_token":"li-ref"}`))
		// X
		case "/2/users/me":
			_, _ = w.Write([]byte(`{"data":{"id":"u1","username":"zenitx","name":"Zenit"}}`))
		case "/2/oauth2/token":
			_, _ = w.Write([]byte(`{"access_token":"x-new","expires_in":7200,"refresh_token":"x-ref-new"}`))
		// Reddit
		case "/api/v1/me":
			_, _ = w.Write([]byte(`{"id":"r1","name":"zenit_bot"}`))
		case "/api/v1/access_token":
			_, _ = w.Write([]byte(`{"access_token":"rd-new","expires_in":3600,"refresh_token":"rd-ref"}`))
		// Meta
		case "/v24.0/1111":
			_, _ = w.Write([]byte(`{"id":"1111","name":"Zenit Page"}`))
		case "/v24.0/oauth/access_token":
			_, _ = w.Write([]byte(`{"access_token":"meta-user-new","expires_in":5184000}`))
		case "/v24.0/me/accounts":
			_, _ = w.Write([]byte(`{"data":[{"id":"1111","name":"Zenit Page","access_token":"meta-page-new"}]}`))
		// TikTok
		case "/v2/user/info/":
			_, _ = w.Write([]byte(`{"data":{"user":{"open_id":"open-1","username":"zenit_tt"}},"error":{"code":"ok"}}`))
		case "/v2/oauth/token/":
			_, _ = w.Write([]byte(`{"open_id":"open-1","access_token":"tt-new","expires_in":86400,"refresh_token":"tt-ref-new","refresh_expires_in":864000}`))
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.String())
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)

	httpClient := publish.NewHTTP(publish.HTTPOptions{AllowInternalAddresses: true, Now: func() time.Time { return now }})
	reg := publish.NewRegistry(
		discord.New(discord.Options{HTTP: httpClient, AllowAnyHost: true}),
		mastodon.New(mastodon.Options{HTTP: httpClient, AllowInsecureHTTP: true, Now: func() time.Time { return now }}),
		bluesky.New(bluesky.Options{HTTP: httpClient, AllowInsecureHTTP: true, Now: func() time.Time { return now }}),
		linkedin.New(linkedin.Options{HTTP: httpClient, ClientID: "id", ClientSecret: "sec", APIBaseURL: srv.URL, AuthBaseURL: srv.URL, Now: func() time.Time { return now }}),
		x.New(x.Options{HTTP: httpClient, ClientID: "id", ClientSecret: "sec", APIBaseURL: srv.URL, AuthBaseURL: srv.URL, Now: func() time.Time { return now }}),
		reddit.New(reddit.Options{HTTP: publish.HTTPOptions{AllowInternalAddresses: true, Now: func() time.Time { return now }}, ClientID: "id", ClientSecret: "sec", APIBaseURL: srv.URL, AuthBaseURL: srv.URL, UserAgent: "web:test:1.0", Now: func() time.Time { return now }}),
		meta.New(meta.Options{ClientID: "id", ClientSecret: "sec", GraphBaseURL: srv.URL, Now: func() time.Time { return now }, HTTPOptions: publish.HTTPOptions{AllowInternalAddresses: true}}),
		tiktok.New(tiktok.Options{HTTP: httpClient, ClientID: "id", ClientSecret: "sec", APIBaseURL: srv.URL, AuthBaseURL: srv.URL, Now: func() time.Time { return now }}),
	)

	mustJSON := func(v any) json.RawMessage {
		b, _ := json.Marshal(v)
		return b
	}

	cases := []struct {
		platform      string
		acc           publish.Account
		wantCanRef    bool
		wantRefreshed bool
	}{
		{
			platform: domain.PlatformDiscord,
			acc: publish.Account{
				ID:          uuid.New(),
				Platform:    domain.PlatformDiscord,
				DisplayName: "Discord",
				Credentials: mustJSON(discord.Credentials{WebhookURL: srv.URL + "/discord/webhook/1/tok"}),
			},
			wantCanRef:    false,
			wantRefreshed: false,
		},
		{
			platform: domain.PlatformMastodon,
			acc: publish.Account{
				ID:          uuid.New(),
				Platform:    domain.PlatformMastodon,
				DisplayName: "@zenit",
				Settings:    mustJSON(mastodon.Settings{InstanceURL: srv.URL}),
				Credentials: mustJSON(mastodon.Credentials{AccessToken: "masto-tok"}),
			},
			wantCanRef:    false,
			wantRefreshed: false,
		},
		{
			platform: domain.PlatformBluesky,
			acc: publish.Account{
				ID:          uuid.New(),
				Platform:    domain.PlatformBluesky,
				DisplayName: "@zenit.bsky.social",
				Settings:    mustJSON(bluesky.Settings{ServiceURL: srv.URL}),
				Credentials: mustJSON(bluesky.Credentials{AuthType: bluesky.AuthTypeAppPassword, AccessJwt: makeJWT(later), RefreshJwt: "ref-old", Identifier: "zenit.bsky.social", AppPassword: "pass"}),
			},
			wantCanRef:    true,
			wantRefreshed: true,
		},
		{
			platform: domain.PlatformLinkedIn,
			acc: publish.Account{
				ID:          uuid.New(),
				Platform:    domain.PlatformLinkedIn,
				DisplayName: "Zenit",
				Settings:    mustJSON(linkedin.Settings{OrganizationID: "123", OrganizationName: "Zenit"}),
				Credentials: mustJSON(linkedin.Credentials{AccessToken: "li-tok", ExpiresAt: &later, RefreshToken: "li-ref"}),
			},
			wantCanRef:    true,
			wantRefreshed: true,
		},
		{
			platform: domain.PlatformX,
			acc: publish.Account{
				ID:          uuid.New(),
				Platform:    domain.PlatformX,
				DisplayName: "@zenitx",
				Credentials: mustJSON(x.Credentials{AccessToken: "x-tok", ExpiresAt: &later, RefreshToken: "x-ref"}),
			},
			wantCanRef:    true,
			wantRefreshed: true,
		},
		{
			platform: domain.PlatformReddit,
			acc: publish.Account{
				ID:          uuid.New(),
				Platform:    domain.PlatformReddit,
				DisplayName: "u/zenit_bot",
				Settings:    mustJSON(reddit.Settings{Subreddit: "zenit", UserAgent: "web:test:1.0"}),
				Credentials: mustJSON(reddit.Credentials{AccessToken: "rd-tok", ExpiresAt: &later, RefreshToken: "rd-ref"}),
			},
			wantCanRef:    true,
			wantRefreshed: true,
		},
		{
			platform: domain.PlatformMeta,
			acc: publish.Account{
				ID:          uuid.New(),
				Platform:    domain.PlatformMeta,
				DisplayName: "Zenit Page",
				Settings:    mustJSON(meta.Settings{Target: meta.TargetPage, PageID: "1111"}),
				Credentials: mustJSON(meta.Credentials{PageAccessToken: "meta-page", UserAccessToken: "meta-user", UserTokenExpiresAt: ptrTime(now.Add(30 * 24 * time.Hour))}),
			},
			wantCanRef:    true,
			wantRefreshed: true,
		},
		{
			platform: domain.PlatformTikTok,
			acc: publish.Account{
				ID:          uuid.New(),
				Platform:    domain.PlatformTikTok,
				DisplayName: "@zenit_tt",
				Settings:    mustJSON(tiktok.Settings{OpenID: "open-1"}),
				Credentials: mustJSON(tiktok.Credentials{AccessToken: "tt-tok", ExpiresAt: &later, RefreshToken: "tt-ref"}),
			},
			wantCanRef:    true,
			wantRefreshed: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.platform, func(t *testing.T) {
			vr, err := reg.VerifyConnection(ctx, tc.acc)
			if err != nil {
				t.Fatalf("VerifyConnection error: %v", err)
			}
			if !vr.OK || vr.Status != publish.StatusConnected || vr.Message == "" || vr.CheckedAt.IsZero() {
				t.Fatalf("VerifyResult = %+v", vr)
			}
			if vr.CanRefresh != tc.wantCanRef {
				t.Fatalf("CanRefresh = %v, want %v", vr.CanRefresh, tc.wantCanRef)
			}

			res, err := reg.RefreshToken(ctx, tc.acc)
			if tc.wantRefreshed {
				if err != nil {
					t.Fatalf("RefreshToken error: %v", err)
				}
				if len(res.Credentials) == 0 || res.ExpiresAt == nil {
					t.Fatalf("RefreshToken result = %+v", res)
				}
			} else {
				if publish.ErrorCode(err) != publish.CodeRefreshUnsupported {
					t.Fatalf("expected CodeRefreshUnsupported, got %v", err)
				}
			}
		})
	}
}

func ptrTime(t time.Time) *time.Time { return &t }
