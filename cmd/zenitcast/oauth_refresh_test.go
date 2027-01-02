package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/web"
)

type fakeOAuthStore struct {
	accounts []domain.PlatformAccount
	status   map[uuid.UUID]string
}

func (f *fakeOAuthStore) ListPlatformAccounts(context.Context, string) ([]domain.PlatformAccount, error) {
	return f.accounts, nil
}

func (f *fakeOAuthStore) SetPlatformAccountStatus(_ context.Context, id uuid.UUID, status string) error {
	if f.status == nil {
		f.status = map[uuid.UUID]string{}
	}
	f.status[id] = status
	return nil
}

type fakeOAuthVault struct {
	creds   map[uuid.UUID]json.RawMessage
	updated map[uuid.UUID]*time.Time
	oldEnc  map[uuid.UUID][]byte
	err     error
}

func (f *fakeOAuthVault) Account(acc *domain.PlatformAccount) (publish.Account, error) {
	c := json.RawMessage(`{"refreshToken":"old"}`)
	if f.creds != nil {
		if override, ok := f.creds[acc.ID]; ok {
			c = override
		}
	}
	return publish.Account{ID: acc.ID, Platform: acc.Platform, DisplayName: acc.DisplayName, Credentials: c}, nil
}

func (f *fakeOAuthVault) UpdateCredentialsIfUnchanged(_ context.Context, id uuid.UUID, _ json.RawMessage, expiresAt *time.Time, oldEnc []byte) error {
	if f.err != nil {
		return f.err
	}
	if f.updated == nil {
		f.updated = map[uuid.UUID]*time.Time{}
	}
	if f.oldEnc == nil {
		f.oldEnc = map[uuid.UUID][]byte{}
	}
	f.updated[id] = expiresAt
	f.oldEnc[id] = append([]byte(nil), oldEnc...)
	return nil
}

type fakeRefresherConnector struct {
	calls int
	err   error
	exp   *time.Time
}

func (f *fakeRefresherConnector) Platform() string                             { return domain.PlatformX }
func (f *fakeRefresherConnector) Capabilities() publish.Capabilities           { return publish.Capabilities{} }
func (f *fakeRefresherConnector) Validate(publish.PostContent) []publish.Issue { return nil }
func (f *fakeRefresherConnector) Publish(context.Context, publish.Account, publish.PostContent, string) (publish.PublishResult, error) {
	return publish.PublishResult{}, nil
}
func (f *fakeRefresherConnector) FetchMetrics(context.Context, publish.Account, string) (*publish.Metrics, error) {
	return nil, nil
}
func (f *fakeRefresherConnector) RefreshCredentials(context.Context, publish.Account) (publish.OAuthResult, error) {
	f.calls++
	if f.err != nil {
		return publish.OAuthResult{}, f.err
	}
	return publish.OAuthResult{Credentials: json.RawMessage(`{"access_token":"new"}`), ExpiresAt: f.exp}, nil
}

type fakeOAuthRegistry struct {
	conn publish.Connector
}

func (f *fakeOAuthRegistry) Get(platform string) (publish.Connector, bool) {
	if platform == domain.PlatformX {
		return f.conn, true
	}
	return nil, false
}

func TestRefreshExpiringOAuthAccounts(t *testing.T) {
	now := time.Date(2026, 12, 31, 15, 0, 0, 0, time.UTC)
	soon := now.Add(20 * time.Minute)
	later := now.Add(3 * time.Hour)
	tooOld := now.Add(-20 * 24 * time.Hour)
	newExp := now.Add(2 * time.Hour)

	idSoon := uuid.New()
	idLater := uuid.New()
	idOld := uuid.New()

	st := &fakeOAuthStore{accounts: []domain.PlatformAccount{
		{ID: idSoon, Platform: domain.PlatformX, Status: web.AccountConnected, TokenExpiresAt: &soon, CredentialsEnc: []byte("enc")},
		{ID: idLater, Platform: domain.PlatformX, Status: web.AccountConnected, TokenExpiresAt: &later, CredentialsEnc: []byte("enc")},
		{ID: idOld, Platform: domain.PlatformX, Status: web.AccountConnected, TokenExpiresAt: &tooOld, CredentialsEnc: []byte("enc")},
	}}
	vault := &fakeOAuthVault{}
	reg := &fakeOAuthRegistry{conn: &fakeRefresherConnector{exp: &newExp}}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))

	n := refreshExpiringOAuthAccounts(context.Background(), st, vault, reg, nil, "zc:", now, log)
	if n != 1 {
		t.Fatalf("refreshed = %d, want 1", n)
	}
	if _, ok := vault.updated[idSoon]; !ok {
		t.Fatal("expected soon-expiring account to be refreshed")
	}
	if string(vault.oldEnc[idSoon]) != "enc" {
		t.Fatalf("oldEnc = %q, want %q", vault.oldEnc[idSoon], "enc")
	}
	if _, ok := vault.updated[idLater]; ok {
		t.Fatal("did not expect non-expiring account to be refreshed")
	}
	if _, ok := vault.updated[idOld]; ok {
		t.Fatal("did not expect stale (>14d) account to be refreshed")
	}
}

func TestRefreshExpiringOAuthAccounts_MarksExpiredOnPermanentAuthError(t *testing.T) {
	now := time.Date(2026, 12, 31, 15, 0, 0, 0, time.UTC)
	expired := now.Add(-1 * time.Hour)
	id := uuid.New()

	st := &fakeOAuthStore{accounts: []domain.PlatformAccount{
		{ID: id, Platform: domain.PlatformX, Status: web.AccountConnected, TokenExpiresAt: &expired, CredentialsEnc: []byte("enc")},
	}}
	vault := &fakeOAuthVault{}
	authErr := publish.Permanent(publish.CodeAuth, "invalid refresh token", errors.New("401"))
	reg := &fakeOAuthRegistry{conn: &fakeRefresherConnector{err: authErr}}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))

	n := refreshExpiringOAuthAccounts(context.Background(), st, vault, reg, nil, "zc:", now, log)
	if n != 0 {
		t.Fatalf("refreshed = %d, want 0", n)
	}
	if st.status[id] != web.AccountExpired {
		t.Fatalf("status = %q, want %q", st.status[id], web.AccountExpired)
	}
}

func TestRefreshExpiringOAuthAccounts_NoRefreshTokenRespectsExpiry(t *testing.T) {
	now := time.Date(2026, 12, 31, 15, 0, 0, 0, time.UTC)
	plus30m := now.Add(30 * time.Minute)
	minus1m := now.Add(-1 * time.Minute)
	idValid := uuid.New()
	idExpired := uuid.New()

	st := &fakeOAuthStore{accounts: []domain.PlatformAccount{
		{ID: idValid, Platform: domain.PlatformX, Status: web.AccountConnected, TokenExpiresAt: &plus30m, CredentialsEnc: []byte("enc-valid")},
		{ID: idExpired, Platform: domain.PlatformX, Status: web.AccountConnected, TokenExpiresAt: &minus1m, CredentialsEnc: []byte("enc-expired")},
	}}
	vault := &fakeOAuthVault{creds: map[uuid.UUID]json.RawMessage{
		idValid:   json.RawMessage(`{"accessToken":"still-good"}`),
		idExpired: json.RawMessage(`{"accessToken":"expired-no-refresh"}`),
	}}
	conn := &fakeRefresherConnector{}
	reg := &fakeOAuthRegistry{conn: conn}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))

	n := refreshExpiringOAuthAccounts(context.Background(), st, vault, reg, nil, "zc:", now, log)
	if n != 0 {
		t.Fatalf("refreshed = %d, want 0", n)
	}
	if conn.calls != 0 {
		t.Fatalf("RefreshCredentials calls = %d, want 0", conn.calls)
	}
	if _, flipped := st.status[idValid]; flipped {
		t.Fatalf("expected +30m account without refreshToken to stay connected, got status %q", st.status[idValid])
	}
	if st.status[idExpired] != web.AccountExpired {
		t.Fatalf("expected -1m account without refreshToken to become expired, got %q", st.status[idExpired])
	}
}

func TestRefreshExpiringOAuthAccounts_CASConflict(t *testing.T) {
	now := time.Date(2026, 12, 31, 15, 0, 0, 0, time.UTC)
	soon := now.Add(20 * time.Minute)
	newExp := now.Add(2 * time.Hour)
	id := uuid.New()

	st := &fakeOAuthStore{accounts: []domain.PlatformAccount{
		{ID: id, Platform: domain.PlatformX, Status: web.AccountConnected, TokenExpiresAt: &soon, CredentialsEnc: []byte("old-enc")},
	}}
	vault := &fakeOAuthVault{err: store.ErrNotFound}
	reg := &fakeOAuthRegistry{conn: &fakeRefresherConnector{exp: &newExp}}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))

	n := refreshExpiringOAuthAccounts(context.Background(), st, vault, reg, nil, "zc:", now, log)
	if n != 0 {
		t.Fatalf("refreshed = %d, want 0 on CAS conflict", n)
	}
	if _, changed := st.status[id]; changed {
		t.Fatalf("expected account status unchanged on CAS conflict, got %q", st.status[id])
	}
}
