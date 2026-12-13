package schedule

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish/publishtest"
)

type refreshingConnector struct {
	*publishtest.Fake
	result publish.OAuthResult
	err    error
	called int
}

func (r *refreshingConnector) RefreshToken(_ context.Context, _ publish.Account) (publish.OAuthResult, error) {
	r.called++
	return r.result, r.err
}

type resolverWithRefresh struct {
	persisted int
	lastRes   publish.OAuthResult
}

func (r *resolverWithRefresh) ResolveAccount(context.Context, string, *uuid.UUID) (publish.Account, error) {
	return publish.Account{}, nil
}

func (r *resolverWithRefresh) OnRefresh(_ context.Context, _ publish.Account, res publish.OAuthResult) error {
	r.persisted++
	r.lastRes = res
	return nil
}

func TestRefreshAccountToken(t *testing.T) {
	exp := time.Date(2026, 12, 13, 18, 0, 0, 0, time.UTC)
	conn := &refreshingConnector{
		Fake: publishtest.New("youtube"),
		result: publish.OAuthResult{
			Credentials: json.RawMessage(`{"accessToken":"fresh-tok"}`),
			ExpiresAt:   &exp,
		},
	}

	var callbackCalled int
	svc := &Service{
		cfg: Config{
			PublishTimeout: 5 * time.Second,
			OnRefresh: func(_ context.Context, _ publish.Account, res publish.OAuthResult) error {
				callbackCalled++
				if string(res.Credentials) != `{"accessToken":"fresh-tok"}` {
					t.Errorf("unexpected credentials: %s", res.Credentials)
				}
				return nil
			},
		},
		log: slog.New(slog.NewTextHandler(io.Discard, nil)),
	}

	acc := publish.Account{
		ID:          uuid.New(),
		Platform:    "youtube",
		Credentials: json.RawMessage(`{"accessToken":"old-tok"}`),
	}
	updated, err := svc.refreshAccountToken(context.Background(), conn, acc)
	if err != nil {
		t.Fatalf("refreshAccountToken: %v", err)
	}
	if conn.called != 1 || callbackCalled != 1 {
		t.Fatalf("called=%d callbackCalled=%d", conn.called, callbackCalled)
	}
	if string(updated.Credentials) != `{"accessToken":"fresh-tok"}` {
		t.Fatalf("updated credentials = %s", updated.Credentials)
	}

	// Fallback to Accounts.(tokenPersister) when Config.OnRefresh is nil.
	vaultLike := &resolverWithRefresh{}
	svc2 := &Service{
		cfg: Config{PublishTimeout: 5 * time.Second, Accounts: vaultLike},
		log: slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	if _, err := svc2.refreshAccountToken(context.Background(), conn, acc); err != nil {
		t.Fatalf("refreshAccountToken with Accounts persister: %v", err)
	}
	if vaultLike.persisted != 1 || string(vaultLike.lastRes.Credentials) != `{"accessToken":"fresh-tok"}` {
		t.Fatalf("expected vault-like persister called, got %+v", vaultLike)
	}

	// Non-refresher connector returns account unchanged without error.
	plain := publishtest.New("discord")
	unchanged, err := svc.refreshAccountToken(context.Background(), plain, acc)
	if err != nil || string(unchanged.Credentials) != string(acc.Credentials) {
		t.Fatalf("non-refresher failed: %v, %s", err, unchanged.Credentials)
	}

	// Connector implementing RefreshCredentials (like x/linkedin/reddit) is also refreshed.
	credConn := &credRefreshingConnector{
		Fake: publishtest.New("x"),
		result: publish.OAuthResult{
			Credentials: json.RawMessage(`{"accessToken":"fresh-x"}`),
			ExpiresAt:   &exp,
		},
	}
	vaultLikeX := &resolverWithRefresh{}
	svc3 := &Service{
		cfg: Config{PublishTimeout: 5 * time.Second, Accounts: vaultLikeX},
		log: slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	updatedX, err := svc3.refreshAccountToken(context.Background(), credConn, acc)
	if err != nil || credConn.called != 1 || vaultLikeX.persisted != 1 || string(updatedX.Credentials) != `{"accessToken":"fresh-x"}` {
		t.Fatalf("RefreshCredentials fallback failed: err=%v called=%d persisted=%d creds=%s", err, credConn.called, vaultLikeX.persisted, updatedX.Credentials)
	}
}

type credRefreshingConnector struct {
	*publishtest.Fake
	result publish.OAuthResult
	called int
}

func (c *credRefreshingConnector) RefreshCredentials(_ context.Context, _ publish.Account) (publish.OAuthResult, error) {
	c.called++
	return c.result, nil
}
