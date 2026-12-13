package web

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/audit"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/crypto"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish/publishtest"
)

type healthFakeConnector struct {
	*publishtest.Fake
	verifyFn  func(ctx context.Context, acc publish.Account) (publish.VerifyResult, error)
	refreshFn func(ctx context.Context, acc publish.Account) (publish.OAuthResult, error)
}

func (h *healthFakeConnector) VerifyConnection(ctx context.Context, acc publish.Account) (publish.VerifyResult, error) {
	return h.verifyFn(ctx, acc)
}

func (h *healthFakeConnector) RefreshToken(ctx context.Context, acc publish.Account) (publish.OAuthResult, error) {
	return h.refreshFn(ctx, acc)
}

func TestRunAccountVerifyAndRefreshUnit(t *testing.T) {
	key, err := crypto.RandomBytes(32)
	if err != nil {
		t.Fatal(err)
	}
	kr, err := crypto.NewKeyring(key, nil)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	exp := now.Add(2 * time.Hour)

	sealAcc := func(platform, name string, creds string, status string) *domain.PlatformAccount {
		id := uuid.New()
		sealed, err := kr.Seal([]byte(creds), accountAAD(id))
		if err != nil {
			t.Fatal(err)
		}
		return &domain.PlatformAccount{
			ID:             id,
			Platform:       platform,
			DisplayName:    name,
			Settings:       json.RawMessage(`{}`),
			CredentialsEnc: sealed.Ciphertext,
			Nonce:          sealed.Nonce,
			KeyVersion:     sealed.KeyVersion,
			Status:         status,
		}
	}

	okConn := &healthFakeConnector{
		Fake: publishtest.New("okplat"),
		verifyFn: func(_ context.Context, acc publish.Account) (publish.VerifyResult, error) {
			return publish.VerifyResult{
				OK:             true,
				Status:         publish.StatusConnected,
				Message:        "Verbunden als @demo",
				AccountName:    "@demo",
				TokenExpiresAt: &exp,
				CanRefresh:     true,
				NeedsRefresh:   false,
				CheckedAt:      now,
			}, nil
		},
		refreshFn: func(_ context.Context, acc publish.Account) (publish.OAuthResult, error) {
			return publish.OAuthResult{}, publish.Permanent(publish.CodeRefreshUnsupported,
				"Diese Plattform benötigt keine Token-Erneuerung.", nil)
		},
	}

	authFailConn := &healthFakeConnector{
		Fake: publishtest.New("expplat"),
		verifyFn: func(_ context.Context, acc publish.Account) (publish.VerifyResult, error) {
			err := publish.Permanent(publish.CodeAuth, "Token abgelaufen.", nil)
			return publish.VerifyResult{
				OK:           false,
				Status:       publish.StatusExpired,
				Message:      err.Message,
				CanRefresh:   true,
				NeedsRefresh: true,
				CheckedAt:    now,
			}, err
		},
		refreshFn: func(_ context.Context, acc publish.Account) (publish.OAuthResult, error) {
			return publish.OAuthResult{}, publish.Permanent(publish.CodeAuth, "Refresh abgelehnt.", nil)
		},
	}

	srv := &Server{
		opts:  Options{Registry: publish.NewRegistry(okConn, authFailConn)},
		vault: NewVault(nil, kr),
	}

	ctx := context.Background()

	// 1. Connected verification
	accOK := sealAcc("okplat", "Demo", `{"accessToken":"tok"}`, AccountConnected)
	vr, _ := srv.runAccountVerify(ctx, accOK, 5*time.Second)
	if !vr.OK || vr.Status != AccountConnected || vr.AccountName != "@demo" || !vr.CanRefresh || vr.NeedsRefresh || vr.TokenExpiresAt == nil {
		t.Fatalf("ok verify = %+v", vr)
	}

	// Verify JSON contract of accountTestResponse
	rawTest, _ := json.Marshal(accountTestResponse{
		OK: vr.OK, Message: vr.Message, Status: vr.Status, AccountName: vr.AccountName,
		TokenExpiresAt: vr.TokenExpiresAt, CanRefresh: vr.CanRefresh, NeedsRefresh: vr.NeedsRefresh, CheckedAt: vr.CheckedAt,
	})
	var m map[string]any
	_ = json.Unmarshal(rawTest, &m)
	for _, k := range []string{"ok", "message", "status", "accountName", "tokenExpiresAt", "canRefresh", "needsRefresh", "checkedAt"} {
		if _, exists := m[k]; !exists {
			t.Fatalf("accountTestResponse missing key %q: %s", k, rawTest)
		}
	}

	// 2. Auth failure verification -> expired
	accExp := sealAcc("expplat", "Old", `{"accessToken":"old"}`, AccountConnected)
	vrExp, _ := srv.runAccountVerify(ctx, accExp, 5*time.Second)
	if vrExp.OK || vrExp.Status != AccountExpired || !vrExp.NeedsRefresh {
		t.Fatalf("expired verify = %+v", vrExp)
	}

	// 3. Unknown platform verification -> error
	accUnknown := sealAcc("missing", "Missing", `{}`, AccountConnected)
	vrUnk, _ := srv.runAccountVerify(ctx, accUnknown, 5*time.Second)
	if vrUnk.OK || vrUnk.Status != AccountError {
		t.Fatalf("unknown verify = %+v", vrUnk)
	}

	// 4. Refresh unsupported -> ok=true, refreshed=false
	refResp, perr := srv.runAccountRefresh(ctx, accOK, 5*time.Second)
	if perr != nil || !refResp.OK || refResp.Refreshed || refResp.Status != AccountConnected {
		t.Fatalf("unsupported refresh = %+v err=%v", refResp, perr)
	}

	// 5. Refresh auth failure -> ok=false, refreshed=false, status=expired
	refFail, perr := srv.runAccountRefresh(ctx, accExp, 5*time.Second)
	if perr != nil || refFail.OK || refFail.Refreshed || refFail.Status != AccountExpired {
		t.Fatalf("failed refresh = %+v err=%v", refFail, perr)
	}
}

func TestAccountHealthAndRefreshEndpointsIntegration(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	newExp := now.Add(24 * time.Hour)

	refreshable := &healthFakeConnector{
		Fake: publishtest.New("oauthfake"),
		verifyFn: func(_ context.Context, acc publish.Account) (publish.VerifyResult, error) {
			var c struct {
				Token string `json:"token"`
			}
			_ = acc.DecodeCredentials(&c)
			if c.Token == "expired" {
				err := publish.Permanent(publish.CodeAuth, "Token abgelaufen.", nil)
				return publish.VerifyResult{
					OK:           false,
					Status:       publish.StatusExpired,
					Message:      err.Message,
					AccountName:  acc.DisplayName,
					CanRefresh:   true,
					NeedsRefresh: true,
					CheckedAt:    now,
				}, err
			}
			return publish.VerifyResult{
				OK:             true,
				Status:         publish.StatusConnected,
				Message:        "Verbunden als @fresh",
				AccountName:    "@fresh",
				TokenExpiresAt: &newExp,
				CanRefresh:     true,
				NeedsRefresh:   false,
				CheckedAt:      now,
			}, nil
		},
		refreshFn: func(_ context.Context, acc publish.Account) (publish.OAuthResult, error) {
			return publish.OAuthResult{
				Credentials: json.RawMessage(`{"token":"fresh"}`),
				Settings:    acc.Settings,
				DisplayName: acc.DisplayName,
				ExpiresAt:   &newExp,
			}, nil
		},
	}
	staticConn := &healthFakeConnector{
		Fake: publishtest.New("staticfake"),
		verifyFn: func(_ context.Context, acc publish.Account) (publish.VerifyResult, error) {
			return publish.VerifyResult{
				OK:          true,
				Status:      publish.StatusConnected,
				Message:     "Webhook erreichbar",
				AccountName: acc.DisplayName,
				CanRefresh:  false,
				CheckedAt:   now,
			}, nil
		},
		refreshFn: func(_ context.Context, acc publish.Account) (publish.OAuthResult, error) {
			return publish.OAuthResult{}, publish.Permanent(publish.CodeRefreshUnsupported, "Kein Token-Refresh erforderlich.", nil)
		},
	}
	for _, c := range []publish.Connector{refreshable, staticConn} {
		if err := e.srv.opts.Registry.Register(c); err != nil {
			t.Fatal(err)
		}
	}

	acc1 := &domain.PlatformAccount{Platform: "oauthfake", DisplayName: "@acc1"}
	if err := e.vault.CreateAccount(ctx, acc1, json.RawMessage(`{"token":"expired"}`)); err != nil {
		t.Fatal(err)
	}
	acc2 := &domain.PlatformAccount{Platform: "staticfake", DisplayName: "Webhook"}
	if err := e.vault.CreateAccount(ctx, acc2, json.RawMessage(`{"webhookUrl":"https://hooks.example/1"}`)); err != nil {
		t.Fatal(err)
	}

	// 1. POST /api/accounts/{id}/test detects expired token and updates DB status
	code, raw, _ := e.req(http.MethodPost, "/api/accounts/"+acc1.ID.String()+"/test", nil, true)
	if code != http.StatusOK {
		t.Fatalf("test expired: %d %s", code, raw)
	}
	var testRes accountTestResponse
	_ = json.Unmarshal(raw, &testRes)
	if testRes.OK || testRes.Status != AccountExpired || !testRes.CanRefresh || !testRes.NeedsRefresh {
		t.Fatalf("testRes = %+v", testRes)
	}
	stored1, _ := e.st.GetPlatformAccount(ctx, acc1.ID)
	if stored1.Status != AccountExpired {
		t.Fatalf("db status = %q, want expired", stored1.Status)
	}

	// 2. POST /api/accounts/{id}/refresh renews credentials, persists TokenExpiresAt & sets connected
	code, raw, _ = e.req(http.MethodPost, "/api/accounts/"+acc1.ID.String()+"/refresh", nil, true)
	if code != http.StatusOK {
		t.Fatalf("refresh: %d %s", code, raw)
	}
	var refRes accountRefreshResponse
	_ = json.Unmarshal(raw, &refRes)
	if !refRes.OK || !refRes.Refreshed || refRes.Status != AccountConnected || refRes.TokenExpiresAt == nil {
		t.Fatalf("refRes = %+v", refRes)
	}
	stored1, _ = e.st.GetPlatformAccount(ctx, acc1.ID)
	if stored1.Status != AccountConnected || stored1.TokenExpiresAt == nil {
		t.Fatalf("after refresh db = %+v", stored1)
	}
	e.oneAudit(audit.ActionAccountRefresh, "admin", audit.TargetAccount, acc1.ID.String())

	// 3. POST /api/accounts/{id}/refresh on static connector -> 200 ok=true refreshed=false
	code, raw, _ = e.req(http.MethodPost, "/api/accounts/"+acc2.ID.String()+"/refresh", nil, true)
	if code != http.StatusOK {
		t.Fatalf("refresh static: %d %s", code, raw)
	}
	var refStatic accountRefreshResponse
	_ = json.Unmarshal(raw, &refStatic)
	if !refStatic.OK || refStatic.Refreshed || refStatic.Status != AccountConnected {
		t.Fatalf("refStatic = %+v", refStatic)
	}

	// 4. POST /api/accounts/{unknown}/refresh -> 404
	code, _, _ = e.req(http.MethodPost, "/api/accounts/"+uuid.New().String()+"/refresh", nil, true)
	if code != http.StatusNotFound {
		t.Fatalf("unknown refresh status = %d, want 404", code)
	}

	// 5. POST /api/accounts/verify-all checks all accounts and logs audit event
	code, raw, _ = e.req(http.MethodPost, "/api/accounts/verify-all", nil, true)
	if code != http.StatusOK {
		t.Fatalf("verify-all: %d %s", code, raw)
	}
	var allRes struct {
		Results []accountVerifyAllItem `json:"results"`
	}
	_ = json.Unmarshal(raw, &allRes)
	if len(allRes.Results) != 2 {
		t.Fatalf("verify-all results = %+v", allRes.Results)
	}
	for _, item := range allRes.Results {
		if !item.OK || item.Status != AccountConnected {
			t.Fatalf("item not connected: %+v", item)
		}
	}
	e.oneAudit(audit.ActionAccountVerifyAll, "admin", audit.TargetSystem, "accounts")
}
