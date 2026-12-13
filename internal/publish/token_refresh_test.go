package publish_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish/discord"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish/mastodon"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish/publishtest"
)

type tokenRefresherStub struct {
	*publishtest.Fake
	res publish.OAuthResult
	err error
}

func (s *tokenRefresherStub) RefreshToken(_ context.Context, _ publish.Account) (publish.OAuthResult, error) {
	return s.res, s.err
}

type credRefresherStub struct {
	*publishtest.Fake
	res publish.OAuthResult
	err error
}

func (s *credRefresherStub) RefreshCredentials(_ context.Context, _ publish.Account) (publish.OAuthResult, error) {
	return s.res, s.err
}

func TestRefreshTokenHelpers(t *testing.T) {
	ctx := context.Background()
	acc := publish.Account{ID: uuid.New(), Platform: "test", DisplayName: "Test"}
	exp := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)

	if _, err := publish.RefreshToken(ctx, nil, acc); publish.ErrorCode(err) != publish.CodeInvalidAccount {
		t.Fatalf("nil connector err = %v, want CodeInvalidAccount", err)
	}
	if publish.SupportsTokenRefresh(nil) {
		t.Fatal("nil connector should not support token refresh")
	}

	// TokenRefresher implementation.
	tr := &tokenRefresherStub{
		Fake: publishtest.New("tr"),
		res:  publish.OAuthResult{Credentials: json.RawMessage(`{"accessToken":"fresh"}`), ExpiresAt: &exp},
	}
	if !publish.SupportsTokenRefresh(tr) {
		t.Fatal("TokenRefresher should report supported")
	}
	res, err := publish.RefreshToken(ctx, tr, acc)
	if err != nil || string(res.Credentials) != `{"accessToken":"fresh"}` || res.ExpiresAt == nil || !res.ExpiresAt.Equal(exp) {
		t.Fatalf("TokenRefresher result = %+v, err = %v", res, err)
	}

	// CredentialsRefresher implementation.
	cr := &credRefresherStub{
		Fake: publishtest.New("cr"),
		res:  publish.OAuthResult{Credentials: json.RawMessage(`{"accessToken":"cred-fresh"}`), ExpiresAt: &exp},
	}
	if !publish.SupportsTokenRefresh(cr) {
		t.Fatal("CredentialsRefresher should report supported")
	}
	res, err = publish.RefreshToken(ctx, cr, acc)
	if err != nil || string(res.Credentials) != `{"accessToken":"cred-fresh"}` {
		t.Fatalf("CredentialsRefresher result = %+v, err = %v", res, err)
	}

	// Static connectors (Discord, Mastodon) return CodeRefreshUnsupported.
	dc := discord.New(discord.Options{})
	mc := mastodon.New(mastodon.Options{})
	reg := publish.NewRegistry(tr, cr, dc, mc)
	if !reg.SupportsRefresh("tr") || !reg.SupportsRefresh("cr") {
		t.Fatal("registry should report refresh supported for refresher connectors")
	}
	if reg.SupportsRefresh(domain.PlatformDiscord) || reg.SupportsRefresh(domain.PlatformMastodon) {
		t.Fatal("static connectors must not report refresh supported")
	}
	for _, conn := range []publish.Connector{dc, mc} {
		if _, err := publish.RefreshToken(ctx, conn, acc); publish.ErrorCode(err) != publish.CodeRefreshUnsupported || publish.IsTransient(err) {
			t.Fatalf("%s: err = %v, want permanent CodeRefreshUnsupported", conn.Platform(), err)
		}
	}
}
