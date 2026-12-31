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
	updated map[uuid.UUID]*time.Time
}

func (f *fakeOAuthVault) Account(acc *domain.PlatformAccount) (publish.Account, error) {
	return publish.Account{ID: acc.ID, Platform: acc.Platform, DisplayName: acc.DisplayName, Credentials: json.RawMessage(`{"refresh_token":"old"}`)}, nil
}

func (f *fakeOAuthVault) UpdateCredentials(_ context.Context, id uuid.UUID, _ json.RawMessage, expiresAt *time.Time) error {
	if f.updated == nil {
		f.updated = map[uuid.UUID]*time.Time{}
	}
	f.updated[id] = expiresAt
	return nil
}

type fakeRefresherConnector struct {
	err error
	exp *time.Time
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

	n := refreshExpiringOAuthAccounts(context.Background(), st, vault, reg, now, log)
	if n != 1 {
		t.Fatalf("refreshed = %d, want 1", n)
	}
	if _, ok := vault.updated[idSoon]; !ok {
		t.Fatal("expected soon-expiring account to be refreshed")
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

	n := refreshExpiringOAuthAccounts(context.Background(), st, vault, reg, now, log)
	if n != 0 {
		t.Fatalf("refreshed = %d, want 0", n)
	}
	if st.status[id] != web.AccountExpired {
		t.Fatalf("status = %q, want %q", st.status[id], web.AccountExpired)
	}
}
