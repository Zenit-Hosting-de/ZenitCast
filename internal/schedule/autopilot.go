package schedule

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/review"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store"
)

const (
	retryQueueMinTTL = 24 * time.Hour
	retryQueueMaxTTL = 7 * 24 * time.Hour
)

// RetryQueueEntry represents a scheduled entry currently waiting in the
// smart retry / rate-limit queue in Redis.
type RetryQueueEntry struct {
	EntryID     uuid.UUID  `json:"entryId"`
	DraftID     uuid.UUID  `json:"draftId"`
	Platform    string     `json:"platform"`
	AccountID   *uuid.UUID `json:"accountId,omitempty"`
	Excerpt     string     `json:"excerpt"`
	Attempt     int        `json:"attempt"`
	MaxAttempts int        `json:"maxAttempts"`
	NextRetryAt time.Time  `json:"nextRetryAt"`
	RateLimited bool       `json:"rateLimited"`
	ErrorCode   string     `json:"errorCode,omitempty"`
	LastError   string     `json:"lastError"`
}

// RateLimitGate describes an active account rate-limit window stored in Redis.
type RateLimitGate struct {
	Platform  string    `json:"platform"`
	AccountID uuid.UUID `json:"accountId"`
	Until     time.Time `json:"until"`
}

// PlatformHealth describes the token and rate-limit health of one connected account.
type PlatformHealth struct {
	AccountID        uuid.UUID  `json:"accountId"`
	Platform         string     `json:"platform"`
	DisplayName      string     `json:"displayName"`
	Status           string     `json:"status"` // "connected" | "expiring" | "expired" | "error"
	TokenExpiresAt   *time.Time `json:"tokenExpiresAt,omitempty"`
	ExpiresInSeconds *int64     `json:"expiresInSeconds,omitempty"`
	RefreshSupported bool       `json:"refreshSupported"`
	LastRefreshedAt  *time.Time `json:"lastRefreshedAt,omitempty"`
	RateLimitedUntil *time.Time `json:"rateLimitedUntil,omitempty"`
	LastError        string     `json:"lastError,omitempty"`
}

// TokenRefreshStatus summarizes the proactive token-refresh worker state.
type TokenRefreshStatus struct {
	Enabled           bool       `json:"enabled"`
	LeadTimeSeconds   int64      `json:"leadTimeSeconds"`
	LastRunAt         *time.Time `json:"lastRunAt,omitempty"`
	RefreshedCount    int64      `json:"refreshedCount"`
	FailedCount       int64      `json:"failedCount"`
	ExpiringSoonCount int        `json:"expiringSoonCount"`
}

// AutopilotSummary aggregates top-level autopilot health counts.
type AutopilotSummary struct {
	HealthyAccounts        int `json:"healthyAccounts"`
	ExpiringAccounts       int `json:"expiringAccounts"`
	ExpiredOrErrorAccounts int `json:"expiredOrErrorAccounts"`
	ScheduledCount         int `json:"scheduledCount"`
	RetryQueueCount        int `json:"retryQueueCount"`
	FailedCount            int `json:"failedCount"`
	ActiveRateLimits       int `json:"activeRateLimits"`
}

// FailedPublication describes a failed schedule entry that can potentially be retried.
type FailedPublication struct {
	EntryID       uuid.UUID  `json:"entryId"`
	DraftID       uuid.UUID  `json:"draftId"`
	PublicationID *uuid.UUID `json:"publicationId,omitempty"`
	Platform      string     `json:"platform"`
	AccountID     *uuid.UUID `json:"accountId,omitempty"`
	Excerpt       string     `json:"excerpt"`
	PlannedAt     time.Time  `json:"plannedAt"`
	Attempts      int        `json:"attempts"`
	LastError     string     `json:"lastError"`
	CanRetry      bool       `json:"canRetry"`
}

// AutopilotStatus is the complete snapshot returned by GET /api/autopilot/status.
type AutopilotStatus struct {
	Enabled            bool                `json:"enabled"`
	WorkerAlive        bool                `json:"workerAlive"`
	SchedulerRunning   bool                `json:"schedulerRunning"`
	UpdatedAt          time.Time           `json:"updatedAt"`
	Summary            AutopilotSummary    `json:"summary"`
	TokenRefresh       TokenRefreshStatus  `json:"tokenRefresh"`
	PlatformHealth     []PlatformHealth    `json:"platformHealth"`
	RateLimits         []RateLimitGate     `json:"rateLimits"`
	RetryQueue         []RetryQueueEntry   `json:"retryQueue"`
	FailedPublications []FailedPublication `json:"failedPublications"`
}

// RetryBatchFailure records a single entry that could not be retried in a batch.
type RetryBatchFailure struct {
	EntryID uuid.UUID `json:"entryId"`
	Error   string    `json:"error"`
}

// RetryBatchResult is the outcome of Service.RetryFailedBatch.
type RetryBatchResult struct {
	Retried []uuid.UUID         `json:"retried"`
	Failed  []RetryBatchFailure `json:"failed"`
}

// IsRunning reports whether Service.Run is currently active.
func (s *Service) IsRunning() bool {
	return s.running.Load()
}

func (s *Service) setRetryQueueEntry(ctx context.Context, entry RetryQueueEntry) {
	raw, err := json.Marshal(entry)
	if err != nil {
		s.log.Warn("marshal retry queue entry", "entry", entry.EntryID, "err", err)
		return
	}
	ttl := entry.NextRetryAt.Sub(s.now()) + time.Hour
	if ttl < retryQueueMinTTL {
		ttl = retryQueueMinTTL
	}
	if ttl > retryQueueMaxTTL {
		ttl = retryQueueMaxTTL
	}
	if err := s.cfg.Redis.Set(context.WithoutCancel(ctx), s.retryQueueKey(entry.EntryID), raw, ttl).Err(); err != nil {
		s.log.Warn("store retry queue entry failed", "entry", entry.EntryID, "err", err)
	}
}

func (s *Service) clearRetryQueueEntry(ctx context.Context, entryID uuid.UUID) {
	if err := s.cfg.Redis.Del(context.WithoutCancel(ctx), s.retryQueueKey(entryID)).Err(); err != nil {
		s.log.Warn("delete retry queue entry failed", "entry", entryID, "err", err)
	}
}

// ListRetryQueue returns all currently queued retry entries stored in Redis,
// sorted by NextRetryAt ascending.
func (s *Service) ListRetryQueue(ctx context.Context) ([]RetryQueueEntry, error) {
	prefix := s.cfg.Prefix + "schedule:retry:"
	keys, err := s.scanKeys(ctx, prefix+"*")
	if err != nil {
		return []RetryQueueEntry{}, err
	}
	out := make([]RetryQueueEntry, 0, len(keys))
	for _, key := range keys {
		raw, err := s.cfg.Redis.Get(ctx, key).Bytes()
		if err != nil {
			continue
		}
		var item RetryQueueEntry
		if err := json.Unmarshal(raw, &item); err != nil {
			continue
		}
		out = append(out, item)
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].NextRetryAt.Equal(out[j].NextRetryAt) {
			return out[i].NextRetryAt.Before(out[j].NextRetryAt)
		}
		return out[i].EntryID.String() < out[j].EntryID.String()
	})
	return out, nil
}

// ListActiveRateLimits returns all active account rate-limit gates stored in
// Redis, sorted by Until ascending.
func (s *Service) ListActiveRateLimits(ctx context.Context) ([]RateLimitGate, error) {
	prefix := s.cfg.Prefix + "schedule:ratelimit:"
	keys, err := s.scanKeys(ctx, prefix+"*")
	if err != nil {
		return []RateLimitGate{}, err
	}
	now := s.now()
	out := make([]RateLimitGate, 0, len(keys))
	for _, key := range keys {
		rest := strings.TrimPrefix(key, prefix)
		platform, idStr, ok := strings.Cut(rest, ":")
		if !ok || platform == "" {
			continue
		}
		accID, err := uuid.Parse(idStr)
		if err != nil {
			continue
		}
		raw, err := s.cfg.Redis.Get(ctx, key).Result()
		if err != nil {
			continue
		}
		sec, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
		if err != nil {
			continue
		}
		until := time.Unix(sec, 0).UTC()
		if !until.After(now) {
			continue
		}
		out = append(out, RateLimitGate{Platform: platform, AccountID: accID, Until: until})
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].Until.Equal(out[j].Until) {
			return out[i].Until.Before(out[j].Until)
		}
		return out[i].Platform < out[j].Platform
	})
	return out, nil
}

func (s *Service) scanKeys(ctx context.Context, pattern string) ([]string, error) {
	var keys []string
	var cursor uint64
	for {
		batch, next, err := s.cfg.Redis.Scan(ctx, cursor, pattern, 200).Result()
		if err != nil {
			return keys, err
		}
		keys = append(keys, batch...)
		cursor = next
		if cursor == 0 {
			break
		}
	}
	return keys, nil
}

// AutopilotStatus collects scheduler, token-refresh, platform-health,
// rate-limit, retry-queue and failed-publication status.
func (s *Service) AutopilotStatus(ctx context.Context) (*AutopilotStatus, error) {
	now := s.now()
	accounts, err := s.st.ListPlatformAccounts(ctx, "")
	if err != nil {
		return nil, err
	}
	failedRows, err := s.st.ListScheduleEntries(ctx, store.ScheduleFilter{
		Statuses: []domain.ScheduleStatus{domain.ScheduleFailed},
		Limit:    200,
	})
	if err != nil {
		return nil, err
	}
	counts, err := s.st.DashboardCounts(ctx, now)
	if err != nil {
		return nil, err
	}
	rateLimits, err := s.ListActiveRateLimits(ctx)
	if err != nil {
		s.log.Warn("list active rate limits failed", "err", err)
		rateLimits = []RateLimitGate{}
	}
	retryQueue, err := s.ListRetryQueue(ctx)
	if err != nil {
		s.log.Warn("list retry queue failed", "err", err)
		retryQueue = []RetryQueueEntry{}
	}

	rateByAccount := make(map[uuid.UUID]time.Time, len(rateLimits))
	for _, rl := range rateLimits {
		if cur, ok := rateByAccount[rl.AccountID]; !ok || rl.Until.After(cur) {
			rateByAccount[rl.AccountID] = rl.Until
		}
	}
	refreshInfo := s.accountRefreshSnapshot()

	health := make([]PlatformHealth, 0, len(accounts))
	var healthy, expiring, expiredOrError int
	for _, acc := range accounts {
		status := acc.Status
		if status == "" {
			status = "connected"
		}
		var expiresIn *int64
		if acc.TokenExpiresAt != nil {
			secs := int64(acc.TokenExpiresAt.Sub(now).Seconds())
			expiresIn = &secs
			if status == "connected" {
				if !acc.TokenExpiresAt.After(now) {
					status = accountExpired
				} else if !acc.TokenExpiresAt.After(now.Add(s.cfg.TokenRefreshLeadTime)) {
					status = "expiring"
				}
			}
		}
		switch status {
		case "connected":
			healthy++
		case "expiring":
			expiring++
		default:
			expiredOrError++
		}
		ph := PlatformHealth{
			AccountID:        acc.ID,
			Platform:         acc.Platform,
			DisplayName:      acc.DisplayName,
			Status:           status,
			TokenExpiresAt:   acc.TokenExpiresAt,
			ExpiresInSeconds: expiresIn,
			RefreshSupported: s.cfg.Registry != nil && s.cfg.Registry.SupportsRefresh(acc.Platform),
		}
		if info, ok := refreshInfo[acc.ID]; ok {
			ph.LastRefreshedAt = info.lastRefreshedAt
			ph.LastError = info.lastError
		}
		if until, ok := rateByAccount[acc.ID]; ok {
			t := until
			ph.RateLimitedUntil = &t
		}
		health = append(health, ph)
	}

	failedPubs := make([]FailedPublication, 0, len(failedRows))
	for _, row := range failedRows {
		fp := FailedPublication{
			EntryID:   row.ID,
			DraftID:   row.DraftID,
			Platform:  row.Draft.Platform,
			AccountID: row.Draft.AccountID,
			Excerpt:   textExcerpt(row.Draft.Text, 140),
			PlannedAt: row.PlannedAt,
			CanRetry: (row.Draft.Status == domain.DraftFailed ||
				row.Draft.Status == domain.DraftApproved ||
				row.Draft.Status == domain.DraftScheduled) && review.IsApproved(&row.Draft),
		}
		if row.Publication != nil {
			pubID := row.Publication.ID
			fp.PublicationID = &pubID
			fp.Attempts = row.Publication.Attempts
			fp.LastError = row.Publication.LastError
			if fp.AccountID == nil && row.Publication.AccountID != uuid.Nil {
				aid := row.Publication.AccountID
				fp.AccountID = &aid
			}
		}
		failedPubs = append(failedPubs, fp)
	}

	tm := s.TokenRefreshMetrics()
	return &AutopilotStatus{
		Enabled:          true,
		SchedulerRunning: s.IsRunning(),
		UpdatedAt:        now,
		Summary: AutopilotSummary{
			HealthyAccounts:        healthy,
			ExpiringAccounts:       expiring,
			ExpiredOrErrorAccounts: expiredOrError,
			ScheduledCount:         counts.Scheduled,
			RetryQueueCount:        len(retryQueue),
			FailedCount:            len(failedPubs),
			ActiveRateLimits:       len(rateLimits),
		},
		TokenRefresh: TokenRefreshStatus{
			Enabled:           tm.Enabled,
			LeadTimeSeconds:   tm.LeadTimeSeconds,
			LastRunAt:         tm.LastRunAt,
			RefreshedCount:    tm.TotalRefreshed,
			FailedCount:       tm.TotalFailed,
			ExpiringSoonCount: expiring,
		},
		PlatformHealth:     health,
		RateLimits:         rateLimits,
		RetryQueue:         retryQueue,
		FailedPublications: failedPubs,
	}, nil
}

// RetryFailedBatch retries specific failed schedule entries or all currently
// failed entries in one batch (1-click retry).
func (s *Service) RetryFailedBatch(ctx context.Context, entryIDs []uuid.UUID, retryAll bool, actor string) (*RetryBatchResult, error) {
	seen := map[uuid.UUID]bool{}
	targets := make([]uuid.UUID, 0, len(entryIDs))
	for _, id := range entryIDs {
		if id != uuid.Nil && !seen[id] {
			seen[id] = true
			targets = append(targets, id)
		}
	}
	if retryAll {
		rows, err := s.st.ListScheduleEntries(ctx, store.ScheduleFilter{
			Statuses: []domain.ScheduleStatus{domain.ScheduleFailed},
			Limit:    500,
		})
		if err != nil {
			return nil, err
		}
		for _, r := range rows {
			if !seen[r.ID] {
				seen[r.ID] = true
				targets = append(targets, r.ID)
			}
		}
	}
	res := &RetryBatchResult{
		Retried: []uuid.UUID{},
		Failed:  []RetryBatchFailure{},
	}
	for _, id := range targets {
		if _, err := s.RetryEntry(ctx, id, actor); err != nil {
			res.Failed = append(res.Failed, RetryBatchFailure{
				EntryID: id,
				Error:   retryBatchErrorMessage(err),
			})
			continue
		}
		res.Retried = append(res.Retried, id)
	}
	return res, nil
}

func retryBatchErrorMessage(err error) string {
	switch {
	case errors.Is(err, store.ErrNotFound):
		return "Termin wurde nicht gefunden."
	case errors.Is(err, ErrEntryState):
		return "Nur fehlgeschlagene Termine können erneut versucht werden."
	case errors.Is(err, review.ErrNotApproved), errors.Is(err, ErrNotSchedulable):
		return "Der zugehörige Entwurf ist nicht freigegeben."
	default:
		return err.Error()
	}
}

func textExcerpt(s string, maxRunes int) string {
	s = strings.Join(strings.Fields(s), " ")
	r := []rune(s)
	if maxRunes <= 0 || len(r) <= maxRunes {
		return s
	}
	return strings.TrimSpace(string(r[:maxRunes-1])) + "…"
}
