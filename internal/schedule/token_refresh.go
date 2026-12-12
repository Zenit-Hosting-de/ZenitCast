package schedule

import (
	"context"
	"errors"
	"sort"
	"time"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store"
)

// TokenRefresher renews credentials for a stored platform account and persists
// the updated credentials and TokenExpiresAt (e.g. via web.Vault + publish.Registry).
type TokenRefresher interface {
	RefreshToken(ctx context.Context, acc domain.PlatformAccount) (expiresAt *time.Time, err error)
}

// TokenRefresherFunc adapts a function to TokenRefresher.
type TokenRefresherFunc func(ctx context.Context, acc domain.PlatformAccount) (*time.Time, error)

// RefreshToken implements TokenRefresher.
func (f TokenRefresherFunc) RefreshToken(ctx context.Context, acc domain.PlatformAccount) (*time.Time, error) {
	return f(ctx, acc)
}

// Token refresh result statuses.
const (
	RefreshStatusRefreshed   = "refreshed"
	RefreshStatusSkipped     = "skipped"
	RefreshStatusUnsupported = "unsupported"
	RefreshStatusFailed      = "failed"
)

// TokenRefreshResult is the per-account outcome of a token refresh run.
type TokenRefreshResult struct {
	AccountID      uuid.UUID  `json:"accountId"`
	Platform       string     `json:"platform"`
	DisplayName    string     `json:"displayName"`
	Status         string     `json:"status"`
	TokenExpiresAt *time.Time `json:"tokenExpiresAt,omitempty"`
	Message        string     `json:"message,omitempty"`
}

// TokenRefreshSummary summarizes a proactive or on-demand token refresh run.
type TokenRefreshSummary struct {
	Checked   int                  `json:"checked"`
	Refreshed int                  `json:"refreshed"`
	Failed    int                  `json:"failed"`
	Results   []TokenRefreshResult `json:"results"`
}

// TokenRefreshMetricsSnapshot holds observability counters for token refreshes.
type TokenRefreshMetricsSnapshot struct {
	Enabled         bool
	LeadTimeSeconds int64
	LastRunAt       *time.Time
	TotalRefreshed  int64
	TotalFailed     int64
	LastRefreshed   int
	LastFailed      int
}

type accountRefreshInfo struct {
	lastRefreshedAt *time.Time
	lastError       string
}

// TokenRefreshMetrics returns a point-in-time snapshot of token-refresh telemetry.
func (s *Service) TokenRefreshMetrics() TokenRefreshMetricsSnapshot {
	s.refreshMu.Lock()
	defer s.refreshMu.Unlock()
	var last *time.Time
	if s.refreshLastRun != nil {
		t := *s.refreshLastRun
		last = &t
	}
	return TokenRefreshMetricsSnapshot{
		Enabled:         s.cfg.TokenRefresher != nil,
		LeadTimeSeconds: int64(s.cfg.TokenRefreshLeadTime.Seconds()),
		LastRunAt:       last,
		TotalRefreshed:  s.refreshTotalOK,
		TotalFailed:     s.refreshTotalFailed,
		LastRefreshed:   s.refreshLastOK,
		LastFailed:      s.refreshLastFailed,
	}
}

func (s *Service) recordAccountRefresh(id uuid.UUID, refreshedAt *time.Time, errMsg string) {
	s.refreshMu.Lock()
	defer s.refreshMu.Unlock()
	info := s.accountRefresh[id]
	if refreshedAt != nil {
		t := refreshedAt.UTC()
		info.lastRefreshedAt = &t
	}
	info.lastError = errMsg
	s.accountRefresh[id] = info
}

func (s *Service) accountRefreshSnapshot() map[uuid.UUID]accountRefreshInfo {
	s.refreshMu.Lock()
	defer s.refreshMu.Unlock()
	out := make(map[uuid.UUID]accountRefreshInfo, len(s.accountRefresh))
	for k, v := range s.accountRefresh {
		info := accountRefreshInfo{lastError: v.lastError}
		if v.lastRefreshedAt != nil {
			t := *v.lastRefreshedAt
			info.lastRefreshedAt = &t
		}
		out[k] = info
	}
	return out
}

// RefreshExpiringTokens runs one proactive token-refresh sweep for accounts
// expiring within TokenRefreshLeadTime and accounts needed for upcoming
// PLANNED schedule entries within PrePublishRefreshWindow.
func (s *Service) RefreshExpiringTokens(ctx context.Context) (TokenRefreshSummary, error) {
	return s.RefreshTokens(ctx, nil, false)
}

// RefreshTokens refreshes expiring tokens proactively (accountID == nil, !force)
// or on-demand for one account or all accounts (force == true).
func (s *Service) RefreshTokens(ctx context.Context, accountID *uuid.UUID, force bool) (TokenRefreshSummary, error) {
	summary := TokenRefreshSummary{Results: []TokenRefreshResult{}}
	if s.cfg.TokenRefresher == nil {
		return summary, nil
	}
	now := s.now()
	candidates, err := s.collectRefreshCandidates(ctx, now, accountID, force)
	if err != nil {
		return summary, err
	}
	summary.Checked = len(candidates)

	for _, acc := range candidates {
		if ctx.Err() != nil {
			break
		}
		res := s.refreshSingleAccount(ctx, acc, now, force)
		summary.Results = append(summary.Results, res)
		switch res.Status {
		case RefreshStatusRefreshed:
			summary.Refreshed++
		case RefreshStatusFailed:
			summary.Failed++
		}
	}

	s.refreshMu.Lock()
	runAt := now
	s.refreshLastRun = &runAt
	s.refreshTotalOK += int64(summary.Refreshed)
	s.refreshTotalFailed += int64(summary.Failed)
	s.refreshLastOK = summary.Refreshed
	s.refreshLastFailed = summary.Failed
	s.refreshMu.Unlock()

	return summary, nil
}

func (s *Service) collectRefreshCandidates(ctx context.Context, now time.Time, accountID *uuid.UUID, force bool) ([]domain.PlatformAccount, error) {
	if accountID != nil {
		acc, err := s.st.GetPlatformAccount(ctx, *accountID)
		if err != nil {
			return nil, err
		}
		return []domain.PlatformAccount{*acc}, nil
	}
	if force {
		return s.st.ListPlatformAccounts(ctx, "")
	}

	byID := map[uuid.UUID]domain.PlatformAccount{}
	expiring, err := s.st.ListAccountsExpiringBefore(ctx, now.Add(s.cfg.TokenRefreshLeadTime))
	if err != nil {
		return nil, err
	}
	for _, acc := range expiring {
		byID[acc.ID] = acc
	}

	// Also check accounts needed for soon-to-be-published PLANNED entries.
	upcoming, err := s.st.ListScheduleEntries(ctx, store.ScheduleFilter{
		From:     now.Add(-s.cfg.PastTolerance),
		To:       now.Add(s.cfg.PrePublishRefreshWindow),
		Statuses: []domain.ScheduleStatus{domain.SchedulePlanned},
		Limit:    500,
	})
	if err != nil {
		s.log.Warn("load upcoming schedule entries for token refresh", "err", err)
	} else if len(upcoming) > 0 {
		allAccounts, aerr := s.st.ListPlatformAccounts(ctx, "")
		if aerr != nil {
			s.log.Warn("load accounts for upcoming entries", "err", aerr)
		} else {
			accByID := make(map[uuid.UUID]domain.PlatformAccount, len(allAccounts))
			defaultByPlatform := make(map[string]domain.PlatformAccount)
			for _, a := range allAccounts {
				accByID[a.ID] = a
				if cur, exists := defaultByPlatform[a.Platform]; !exists || (cur.Status != "connected" && a.Status == "connected") {
					defaultByPlatform[a.Platform] = a
				}
			}
			for _, row := range upcoming {
				var target domain.PlatformAccount
				var found bool
				if row.Draft.AccountID != nil {
					target, found = accByID[*row.Draft.AccountID]
				} else {
					target, found = defaultByPlatform[row.Draft.Platform]
				}
				if found {
					byID[target.ID] = target
				}
			}
		}
	}

	out := make([]domain.PlatformAccount, 0, len(byID))
	for _, acc := range byID {
		out = append(out, acc)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Platform != out[j].Platform {
			return out[i].Platform < out[j].Platform
		}
		return out[i].DisplayName < out[j].DisplayName
	})
	return out, nil
}

func (s *Service) needsProactiveRefresh(acc domain.PlatformAccount, now time.Time) bool {
	if acc.Status == accountExpired {
		return false
	}
	if acc.TokenExpiresAt == nil {
		return false
	}
	return !acc.TokenExpiresAt.After(now.Add(s.cfg.TokenRefreshLeadTime))
}

func (s *Service) refreshSingleAccount(ctx context.Context, acc domain.PlatformAccount, now time.Time, force bool) TokenRefreshResult {
	res := TokenRefreshResult{
		AccountID:      acc.ID,
		Platform:       acc.Platform,
		DisplayName:    acc.DisplayName,
		TokenExpiresAt: acc.TokenExpiresAt,
	}
	if s.cfg.Registry != nil && !s.cfg.Registry.SupportsRefresh(acc.Platform) {
		res.Status = RefreshStatusUnsupported
		res.Message = "Plattform unterstützt keine automatische Token-Erneuerung."
		return res
	}
	if !force && !s.needsProactiveRefresh(acc, now) {
		res.Status = RefreshStatusSkipped
		if acc.Status == accountExpired {
			res.Message = "Konto ist als abgelaufen markiert."
		} else if acc.TokenExpiresAt == nil {
			res.Message = "Token hat kein Ablaufdatum."
		} else {
			res.Message = "Token ist noch ausreichend gültig."
		}
		return res
	}

	rctx, cancel := context.WithTimeout(ctx, s.cfg.PublishTimeout)
	expiresAt, err := s.cfg.TokenRefresher.RefreshToken(rctx, acc)
	cancel()
	if err != nil {
		if publish.ErrorCode(err) == publish.CodeRefreshUnsupported {
			res.Status = RefreshStatusUnsupported
			res.Message = err.Error()
			return res
		}
		res.Status = RefreshStatusFailed
		res.Message = err.Error()
		s.recordAccountRefresh(acc.ID, nil, err.Error())
		if !publish.IsTransient(err) && publish.ErrorCode(err) == publish.CodeAuth && credentialsRejected(err) {
			if serr := s.st.SetPlatformAccountStatus(ctx, acc.ID, accountExpired); serr != nil && !errors.Is(serr, store.ErrNotFound) {
				s.log.Warn("marking account expired after refresh failure failed", "account", acc.ID, "err", serr)
			}
			s.log.Warn("token refresh rejected permanently, account marked expired",
				"account", acc.ID, "platform", acc.Platform, "err", err)
		} else {
			s.log.Warn("token refresh failed", "account", acc.ID, "platform", acc.Platform,
				"transient", publish.IsTransient(err), "err", err)
		}
		return res
	}

	res.Status = RefreshStatusRefreshed
	res.TokenExpiresAt = expiresAt
	s.recordAccountRefresh(acc.ID, &now, "")
	s.log.Info("token refreshed proactively", "account", acc.ID, "platform", acc.Platform, "expiresAt", expiresAt)
	return res
}

// prePublishRefresh refreshes an account's token immediately before Publish()
// when TokenExpiresAt lies within PrePublishRefreshWindow (or in the past).
// On a permanent CodeAuth rejection it marks the account expired and returns
// the auth error so the entry fails cleanly without hitting the platform.
// Transient errors are logged and do not abort publishing.
func (s *Service) prePublishRefresh(ctx context.Context, stored *domain.PlatformAccount, acc publish.Account, platform string) (publish.Account, error) {
	if s.cfg.TokenRefresher == nil || stored == nil || stored.TokenExpiresAt == nil {
		return acc, nil
	}
	now := s.now()
	if stored.TokenExpiresAt.After(now.Add(s.cfg.PrePublishRefreshWindow)) {
		return acc, nil
	}
	if s.cfg.Registry != nil && !s.cfg.Registry.SupportsRefresh(platform) {
		return acc, nil
	}
	rctx, cancel := context.WithTimeout(ctx, s.cfg.PublishTimeout)
	_, err := s.cfg.TokenRefresher.RefreshToken(rctx, *stored)
	cancel()
	if err != nil {
		if publish.ErrorCode(err) == publish.CodeRefreshUnsupported {
			return acc, nil
		}
		s.recordAccountRefresh(stored.ID, nil, err.Error())
		s.refreshMu.Lock()
		s.refreshTotalFailed++
		s.refreshMu.Unlock()
		if !publish.IsTransient(err) && publish.ErrorCode(err) == publish.CodeAuth && credentialsRejected(err) {
			if serr := s.st.SetPlatformAccountStatus(ctx, stored.ID, accountExpired); serr != nil && !errors.Is(serr, store.ErrNotFound) {
				s.log.Warn("marking account expired after pre-publish refresh failed", "account", stored.ID, "err", serr)
			}
			return acc, err
		}
		s.log.Warn("pre-publish token refresh failed, continuing with current credentials",
			"account", stored.ID, "platform", platform, "err", err)
		return acc, nil
	}

	s.recordAccountRefresh(stored.ID, &now, "")
	s.refreshMu.Lock()
	s.refreshTotalOK++
	s.refreshMu.Unlock()
	id := stored.ID
	fresh, rerr := s.cfg.Accounts.ResolveAccount(ctx, platform, &id)
	if rerr != nil {
		s.log.Warn("reload refreshed account credentials failed, continuing", "account", stored.ID, "err", rerr)
		return acc, nil
	}
	return fresh, nil
}
