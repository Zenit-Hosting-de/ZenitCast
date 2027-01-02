package community

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/brand"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish/discord"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/settings"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store"
)

func TestFetchBackendCampaignsAndIssueVoucher(t *testing.T) {
	const secretKey = "backend-secret-key-xyz"
	const issuedCode = "REAL-BACKEND-CODE-999"
	var gotAuth, gotCustomHeader string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotCustomHeader = r.Header.Get("X-ZenitCast-Key")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/campaigns":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"campaigns": []map[string]any{
					{
						"slug":          "winter-2026",
						"title":         "Winter-Aktion",
						"description":   "15 % auf alle Gameserver.",
						"discountLabel": "15 % Rabatt",
						"redeemUrl":     "https://zenit-hosting.de/winter",
						"active":        true,
						"productFocus":  "Gameserver",
						"keyPoints":     []string{"NVMe", "DDoS-Schutz"},
						"utmCampaign":   "winter-gameserver-2026",
					},
				},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/vouchers/issue":
			var req ExternalIssueRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			switch req.CampaignSlug {
			case "winter-2026":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"code":          issuedCode,
					"title":         "Winter-Aktion",
					"discountLabel": "15 % Rabatt",
					"redeemUrl":     "https://zenit-hosting.de/winter",
				})
			case "limit":
				w.WriteHeader(http.StatusConflict)
				_, _ = w.Write([]byte(`{"error":"already_claimed"}`))
			case "expired":
				w.WriteHeader(http.StatusGone)
				_, _ = w.Write([]byte(`{"error":"campaign expired"}`))
			case "exhausted":
				w.WriteHeader(http.StatusGone)
				_, _ = w.Write([]byte(`{"error":"budget exhausted"}`))
			case "cooldown":
				w.WriteHeader(http.StatusTooManyRequests)
			case "missing":
				w.WriteHeader(http.StatusNotFound)
			default:
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = w.Write([]byte(`{"error":"boom ` + secretKey + `"}`))
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	ctx := context.Background()
	camps, err := FetchBackendCampaigns(ctx, srv.Client(), srv.URL, secretKey)
	if err != nil {
		t.Fatalf("FetchBackendCampaigns failed: %v", err)
	}
	if len(camps) != 1 || camps[0].Slug != "winter-2026" || camps[0].UTMCampaign != "winter-gameserver-2026" {
		t.Fatalf("unexpected campaigns: %+v", camps)
	}
	if gotAuth != "Bearer "+secretKey || gotCustomHeader != secretKey {
		t.Fatalf("expected auth headers set, got auth=%q custom=%q", gotAuth, gotCustomHeader)
	}

	issued, err := IssueBackendVoucher(ctx, srv.Client(), srv.URL, secretKey, ExternalIssueRequest{
		CampaignSlug: "winter-2026", Platform: "discord", ExternalUserID: "123", Username: "kian",
	})
	if err != nil || issued.Code != issuedCode {
		t.Fatalf("IssueBackendVoucher failed: issued=%+v err=%v", issued, err)
	}

	errCases := []struct {
		slug string
		want error
	}{
		{"limit", store.ErrVoucherUserLimit},
		{"expired", store.ErrVoucherInactive},
		{"exhausted", store.ErrVoucherExhausted},
		{"cooldown", store.ErrVoucherCooldown},
		{"missing", store.ErrNotFound},
	}
	for _, tc := range errCases {
		_, err := IssueBackendVoucher(ctx, srv.Client(), srv.URL, secretKey, ExternalIssueRequest{CampaignSlug: tc.slug})
		if !errors.Is(err, tc.want) {
			t.Fatalf("slug %q: got err %v, want %v", tc.slug, err, tc.want)
		}
	}

	_, err = IssueBackendVoucher(ctx, srv.Client(), srv.URL, secretKey, ExternalIssueRequest{CampaignSlug: "error"})
	if err == nil || strings.Contains(err.Error(), secretKey) {
		t.Fatalf("expected redacted error without secretKey, got %v", err)
	}
}

func TestSyncBackendCampaignsAndLiveVoucherIssue(t *testing.T) {
	const secretKey = "api-key-super-secret"
	const issuedCode = "LIVE-CODE-ABC-777"
	var dmSent bool

	backendSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/campaigns":
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{
					"slug":          "spring-20",
					"title":         "Frühlings-Sale",
					"description":   "20 % auf vServer.",
					"discountLabel": "20 % Rabatt",
					"redeemUrl":     "https://zenit-hosting.de/spring",
					"active":        true,
					"productFocus":  "KVM vServer",
					"keyPoints":     []string{"NVMe", "DE-Standort"},
					"utmCampaign":   "spring-vserver",
				},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/vouchers/issue":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code":          issuedCode,
				"title":         "Frühlings-Sale",
				"discountLabel": "20 % Rabatt",
				"redeemUrl":     "https://zenit-hosting.de/spring",
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer backendSrv.Close()

	discordHTTP, _ := newTestHTTPClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v10/users/@me/channels":
			_ = json.NewEncoder(w).Encode(discord.DMChannel{ID: "888777666555444333"})
		case r.Method == http.MethodPost && r.URL.Path == "/api/v10/channels/888777666555444333/messages":
			dmSent = true
			_ = json.NewEncoder(w).Encode(discord.Message{ID: "1", ChannelID: "888777666555444333"})
		default:
			http.NotFound(w, r)
		}
	})

	st := newFakeStore()
	cfg := settings.OptimalCommunityConfig()
	cfg.Backend.Enabled = true
	cfg.Backend.BaseURL = backendSrv.URL
	cfg.Backend.AllowLocalVouchers = false
	cfg.Backend.SyncUTMCampaigns = true
	cfg.Discord.DefaultVoucherSlug = "spring-20"

	var mirrored []*domain.Campaign
	svc := NewService(Options{
		Store:    st,
		Settings: &fakeSettings{community: cfg, brandCfg: brand.Config{}},
		BotConfig: func(context.Context) (string, string, string, error) {
			return "bot-token-xyz", "999888777666555444", "#5865F2", nil
		},
		BackendAPIKey: func(context.Context) (string, error) { return secretKey, nil },
		UpsertUTMCampaign: func(_ context.Context, c *domain.Campaign) error {
			mirrored = append(mirrored, c)
			return nil
		},
		BackendHTTPClient: func(time.Duration, bool) *http.Client { return backendSrv.Client() },
		HTTPClient:        discordHTTP,
	})

	ctx := context.Background()
	res, err := svc.SyncBackendCampaigns(ctx)
	if err != nil {
		t.Fatalf("SyncBackendCampaigns failed: %v", err)
	}
	if !res.OK || res.CampaignsSynced != 1 || res.UTMCampaignsSynced != 1 {
		t.Fatalf("unexpected sync result: %+v", res)
	}
	if len(mirrored) != 1 || mirrored[0].Slug != "spring-vserver" {
		t.Fatalf("expected mirrored UTM campaign spring-vserver, got %+v", mirrored)
	}

	reply, err := svc.HandleVoucher(ctx, testActor(), "spring-20")
	if err != nil {
		t.Fatalf("HandleVoucher external failed: %v", err)
	}
	if !dmSent || reply.Title != "Gutschein unterwegs" {
		t.Fatalf("expected DM sent confirmation, dmSent=%v reply=%+v", dmSent, reply)
	}
	if len(st.claims) != 1 || st.claims[0].CodeIssued != "[EXTERNAL]" || !st.claims[0].DMSent {
		t.Fatalf("expected masked [EXTERNAL] claim record, got %+v", st.claims)
	}
	assertNoSecrets(t, "", st.logs, issuedCode, secretKey, "bot-token-xyz")
}

func TestBackendClientStripsAuthOnCrossOriginRedirect(t *testing.T) {
	const secretKey = "redirect-secret-key"
	var gotAuth, gotProxyAuth, gotCookie, gotCustomHeader string

	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotProxyAuth = r.Header.Get("Proxy-Authorization")
		gotCookie = r.Header.Get("Cookie")
		gotCustomHeader = r.Header.Get("X-ZenitCast-Key")
		if r.URL.Path == "/vouchers/issue" {
			_ = json.NewEncoder(w).Encode(map[string]any{"code": "OK"})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"campaigns": []any{}})
	}))
	defer target.Close()

	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+r.URL.Path, http.StatusFound)
	}))
	defer origin.Close()

	callerClient := origin.Client()
	if callerClient.CheckRedirect != nil {
		t.Fatal("expected caller client without CheckRedirect initially")
	}

	if _, err := FetchBackendCampaigns(context.Background(), callerClient, origin.URL, secretKey); err != nil {
		t.Fatalf("FetchBackendCampaigns across redirect failed: %v", err)
	}
	if callerClient.CheckRedirect != nil {
		t.Fatal("expected caller client CheckRedirect not to be mutated")
	}
	if gotAuth != "" || gotProxyAuth != "" || gotCookie != "" || gotCustomHeader != "" {
		t.Fatalf("expected auth headers stripped on cross-origin redirect (GET), got auth=%q proxy=%q cookie=%q custom=%q",
			gotAuth, gotProxyAuth, gotCookie, gotCustomHeader)
	}

	if _, err := IssueBackendVoucher(context.Background(), callerClient, origin.URL, secretKey, ExternalIssueRequest{
		CampaignSlug: "winter-2026", Platform: "discord", ExternalUserID: "123",
	}); err != nil {
		t.Fatalf("IssueBackendVoucher across redirect failed: %v", err)
	}
	if gotAuth != "" || gotProxyAuth != "" || gotCookie != "" || gotCustomHeader != "" {
		t.Fatalf("expected auth headers stripped on cross-origin redirect (POST), got auth=%q proxy=%q cookie=%q custom=%q",
			gotAuth, gotProxyAuth, gotCookie, gotCustomHeader)
	}

	// Verify redirect cap enforcement.
	guard := stripBackendAuthOnCrossOriginRedirect(nil)
	via := make([]*http.Request, maxBackendRedirects)
	req, _ := http.NewRequest(http.MethodGet, origin.URL+"/loop", nil)
	if err := guard(req, via); err == nil {
		t.Fatal("expected redirect guard to stop after 10 redirects")
	}
}
