package main

import (
	"context"
	"encoding/json"
	"log/slog"
	"time"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/web"
)

const (
	oauthRefreshInterval   = 15 * time.Minute
	oauthRefreshStartup    = 20 * time.Second
	oauthRefreshAhead      = 45 * time.Minute
	oauthRefreshMaxExpired = 14 * 24 * time.Hour
	oauthRefreshCallLimit  = 25 * time.Second
)

type credentialsRefresher interface {
	RefreshCredentials(ctx context.Context, acc publish.Account) (publish.OAuthResult, error)
}

type oauthAccountStore interface {
	ListPlatformAccounts(ctx context.Context, platform string) ([]domain.PlatformAccount, error)
	SetPlatformAccountStatus(ctx context.Context, id uuid.UUID, status string) error
}

type oauthVault interface {
	Account(acc *domain.PlatformAccount) (publish.Account, error)
	UpdateCredentials(ctx context.Context, id uuid.UUID, credentials json.RawMessage, expiresAt *time.Time) error
}

type oauthRegistry interface {
	Get(platform string) (publish.Connector, bool)
}

func runOAuthRefreshLoop(ctx context.Context, st *store.Store, vault *web.Vault, reg *publish.Registry, log *slog.Logger) error {
	if st == nil || vault == nil || reg == nil {
		return nil
	}
	if log == nil {
		log = slog.Default()
	}
	timer := time.NewTimer(oauthRefreshStartup)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
	}

	_ = refreshExpiringOAuthAccounts(ctx, st, vault, reg, time.Now().UTC(), log)

	ticker := time.NewTicker(oauthRefreshInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
			_ = refreshExpiringOAuthAccounts(ctx, st, vault, reg, time.Now().UTC(), log)
		}
	}
}

func shouldRefreshOAuthAccount(acc domain.PlatformAccount, now time.Time) bool {
	if acc.Status != web.AccountConnected && acc.Status != web.AccountExpired {
		return false
	}
	if acc.TokenExpiresAt == nil || len(acc.CredentialsEnc) == 0 {
		return false
	}
	exp := acc.TokenExpiresAt.UTC()
	if exp.After(now.Add(oauthRefreshAhead)) {
		return false
	}
	if now.Sub(exp) > oauthRefreshMaxExpired {
		return false
	}
	return true
}

func refreshExpiringOAuthAccounts(ctx context.Context, st oauthAccountStore, vault oauthVault, reg oauthRegistry, now time.Time, log *slog.Logger) int {
	if log == nil {
		log = slog.Default()
	}
	accounts, err := st.ListPlatformAccounts(ctx, "")
	if err != nil {
		if ctx.Err() == nil {
			log.Warn("oauth refresh: list accounts failed", "err", err)
		}
		return 0
	}
	refreshed := 0
	for i := range accounts {
		if ctx.Err() != nil {
			return refreshed
		}
		acc := accounts[i]
		if !shouldRefreshOAuthAccount(acc, now) {
			continue
		}
		conn, ok := reg.Get(acc.Platform)
		if !ok {
			continue
		}
		refresher, ok := conn.(credentialsRefresher)
		if !ok {
			continue
		}
		view, err := vault.Account(&acc)
		if err != nil {
			log.Warn("oauth refresh: decrypt credentials failed", "platform", acc.Platform, "account_id", acc.ID, "err", err)
			continue
		}
		rctx, cancel := context.WithTimeout(ctx, oauthRefreshCallLimit)
		res, err := refresher.RefreshCredentials(rctx, view)
		cancel()
		if err != nil {
			if ctx.Err() != nil {
				return refreshed
			}
			if publish.ErrorCode(err) == publish.CodeAuth {
				if acc.Status != web.AccountExpired {
					if serr := st.SetPlatformAccountStatus(ctx, acc.ID, web.AccountExpired); serr != nil {
						log.Warn("oauth refresh: mark account expired failed", "platform", acc.Platform, "account_id", acc.ID, "err", serr)
					}
				}
				log.Warn("oauth refresh: permanent auth error; reconnect required", "platform", acc.Platform, "account_id", acc.ID, "err", err)
				continue
			}
			log.Warn("oauth refresh: transient failure", "platform", acc.Platform, "account_id", acc.ID, "err", err)
			continue
		}
		if len(res.Credentials) == 0 {
			continue
		}
		if err := vault.UpdateCredentials(ctx, acc.ID, res.Credentials, res.ExpiresAt); err != nil {
			log.Error("oauth refresh: persist refreshed credentials failed", "platform", acc.Platform, "account_id", acc.ID, "err", err)
			continue
		}
		refreshed++
		log.Info("oauth refresh: account token renewed", "platform", acc.Platform, "account_id", acc.ID, "expires_at", res.ExpiresAt)
	}
	return refreshed
}
