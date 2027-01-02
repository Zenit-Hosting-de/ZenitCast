package main

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"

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
	oauthRefreshLockTTL    = 2 * time.Minute
)

var oauthRefreshUnlockScript = redis.NewScript(`if redis.call("get", KEYS[1]) == ARGV[1] then return redis.call("del", KEYS[1]) else return 0 end`)

type credentialsRefresher interface {
	RefreshCredentials(ctx context.Context, acc publish.Account) (publish.OAuthResult, error)
}

type oauthAccountStore interface {
	ListPlatformAccounts(ctx context.Context, platform string) ([]domain.PlatformAccount, error)
	SetPlatformAccountStatus(ctx context.Context, id uuid.UUID, status string) error
}

type oauthVault interface {
	Account(acc *domain.PlatformAccount) (publish.Account, error)
	UpdateCredentialsIfUnchanged(ctx context.Context, id uuid.UUID, credentials json.RawMessage, expiresAt *time.Time, oldEnc []byte) error
}

type oauthRegistry interface {
	Get(platform string) (publish.Connector, bool)
}

func runOAuthRefreshLoop(ctx context.Context, st *store.Store, vault *web.Vault, reg *publish.Registry, rdb redis.UniversalClient, redisPrefix string, log *slog.Logger) error {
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

	_ = refreshExpiringOAuthAccounts(ctx, st, vault, reg, rdb, redisPrefix, time.Now().UTC(), log)

	ticker := time.NewTicker(oauthRefreshInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
			_ = refreshExpiringOAuthAccounts(ctx, st, vault, reg, rdb, redisPrefix, time.Now().UTC(), log)
		}
	}
}

func hasRefreshToken(credentials json.RawMessage) bool {
	if len(credentials) == 0 {
		return false
	}
	var payload struct {
		RefreshToken string `json:"refreshToken"`
	}
	if err := json.Unmarshal(credentials, &payload); err != nil {
		return false
	}
	return strings.TrimSpace(payload.RefreshToken) != ""
}

func lockOAuthRefresh(ctx context.Context, rdb redis.UniversalClient, prefix string, accountID uuid.UUID, log *slog.Logger) (release func(), ok bool, err error) {
	if rdb == nil {
		return func() {}, true, nil
	}
	token := uuid.NewString()
	key := prefix + "oauth:refresh:lock:" + accountID.String()
	ok, err = rdb.SetNX(ctx, key, token, oauthRefreshLockTTL).Result()
	if err != nil || !ok {
		return func() {}, false, err
	}
	return func() {
		if uerr := oauthRefreshUnlockScript.Run(context.WithoutCancel(ctx), rdb, []string{key}, token).Err(); uerr != nil && log != nil {
			log.Warn("oauth refresh: unlock failed", "account_id", accountID, "err", uerr)
		}
	}, true, nil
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

func refreshExpiringOAuthAccounts(ctx context.Context, st oauthAccountStore, vault oauthVault, reg oauthRegistry, rdb redis.UniversalClient, redisPrefix string, now time.Time, log *slog.Logger) int {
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
		if !hasRefreshToken(view.Credentials) {
			if acc.TokenExpiresAt != nil && !acc.TokenExpiresAt.UTC().After(now) && acc.Status != web.AccountExpired {
				if serr := st.SetPlatformAccountStatus(ctx, acc.ID, web.AccountExpired); serr != nil {
					log.Warn("oauth refresh: mark account expired failed", "platform", acc.Platform, "account_id", acc.ID, "err", serr)
				} else {
					log.Warn("oauth refresh: token expired without refresh token; reconnect required", "platform", acc.Platform, "account_id", acc.ID)
				}
			}
			continue
		}
		release, locked, lerr := lockOAuthRefresh(ctx, rdb, redisPrefix, acc.ID, log)
		if lerr != nil {
			log.Warn("oauth refresh: acquire lock failed", "platform", acc.Platform, "account_id", acc.ID, "err", lerr)
			continue
		}
		if !locked {
			continue
		}
		func() {
			defer release()
			rctx, cancel := context.WithTimeout(ctx, oauthRefreshCallLimit)
			res, err := refresher.RefreshCredentials(rctx, view)
			cancel()
			if err != nil {
				if ctx.Err() != nil {
					return
				}
				if publish.ErrorCode(err) == publish.CodeAuth {
					if acc.Status != web.AccountExpired {
						if serr := st.SetPlatformAccountStatus(ctx, acc.ID, web.AccountExpired); serr != nil {
							log.Warn("oauth refresh: mark account expired failed", "platform", acc.Platform, "account_id", acc.ID, "err", serr)
						}
					}
					log.Warn("oauth refresh: permanent auth error; reconnect required", "platform", acc.Platform, "account_id", acc.ID, "err", err)
					return
				}
				log.Warn("oauth refresh: transient failure", "platform", acc.Platform, "account_id", acc.ID, "err", err)
				return
			}
			if len(res.Credentials) == 0 {
				return
			}
			if err := vault.UpdateCredentialsIfUnchanged(ctx, acc.ID, res.Credentials, res.ExpiresAt, acc.CredentialsEnc); err != nil {
				if errors.Is(err, store.ErrNotFound) {
					log.Info("oauth refresh: skipped; credentials changed concurrently", "platform", acc.Platform, "account_id", acc.ID)
					return
				}
				log.Error("oauth refresh: persist refreshed credentials failed", "platform", acc.Platform, "account_id", acc.ID, "err", err)
				return
			}
			refreshed++
			log.Info("oauth refresh: account token renewed", "platform", acc.Platform, "account_id", acc.ID, "expires_at", res.ExpiresAt)
		}()
	}
	return refreshed
}
