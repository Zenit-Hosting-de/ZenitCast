// Package schedule plans approved drafts and publishes them when they are
// due (ARCHITECTURE section 9).
//
// Planning: time slots per platform/account suggest the next free slot;
// Schedule creates schedule entries for one time or for an RRULE. Recurring
// entries are materialised rolling Config.Horizon (30 days) ahead by the
// maintenance loop.
//
// Execution: PostgreSQL is authoritative. A Redis ZSET (<prefix>schedule,
// member = entry id, score = planned time in Unix milliseconds) is a fast
// index that tells a tick whether anything is due; it is rebuilt from the
// database at start and periodically, and the database is polled at least
// every Config.FallbackPoll regardless of the index. Due entries are claimed
// with store.ClaimDue (safe across instances) and published while holding a
// per-draft Redis lock (<prefix>schedule:lock:<draftId>).
//
// Draft status and recurrence: a draft is SCHEDULED while it has open
// entries. Publishing moves it to PUBLISHING; afterwards it becomes
// PUBLISHED, or SCHEDULED again when further entries are open or its
// recurrence has a later occurrence. A permanent failure makes the draft
// FAILED, except for recurring drafts with later occurrences: there only
// the entry and its publication are FAILED and the draft stays SCHEDULED.
// Transient errors put the entry back to PLANNED at now+backoff or at the
// retry time the platform reported (publish.RetryAt), whichever is later,
// and the draft back to SCHEDULED; the publication (same
// idempotency key) records the attempts.
package schedule

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/review"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store"
)

// Clock returns the current time. Inject a fake in tests.
type Clock interface {
	Now() time.Time
}

// ClockFunc adapts a function to Clock.
type ClockFunc func() time.Time

// Now implements Clock.
func (f ClockFunc) Now() time.Time { return f() }

// SystemClock is the real clock.
var SystemClock Clock = ClockFunc(time.Now)

// AccountResolver returns the connector view of a platform account with
// decrypted credentials. accountID is the draft's account; when it is nil
// the resolver picks the platform's default account or fails. Errors that
// are publish.Transient are retried, all others fail the entry.
type AccountResolver interface {
	ResolveAccount(ctx context.Context, platform string, accountID *uuid.UUID) (publish.Account, error)
}

// AccountResolverFunc adapts a function to AccountResolver.
type AccountResolverFunc func(ctx context.Context, platform string, accountID *uuid.UUID) (publish.Account, error)

// ResolveAccount implements AccountResolver.
func (f AccountResolverFunc) ResolveAccount(ctx context.Context, platform string, accountID *uuid.UUID) (publish.Account, error) {
	return f(ctx, platform, accountID)
}

// DefaultJitterFraction is the default symmetric jitter (±15%) applied when
// deployments enable retry jitter.
const DefaultJitterFraction = 0.15

// Default token-refresh worker timings.
const (
	DefaultTokenRefreshInterval    = 5 * time.Minute
	DefaultTokenRefreshLeadTime    = 30 * time.Minute
	DefaultPrePublishRefreshWindow = 15 * time.Minute
)

// RetryPolicy controls retries of transient publish errors.
type RetryPolicy struct {
	// MaxAttempts is the total number of publish attempts per entry.
	MaxAttempts    int
	InitialBackoff time.Duration
	Multiplier     float64
	MaxBackoff     time.Duration
	// JitterFraction adds symmetric jitter in [-JitterFraction, +JitterFraction]
	// to the exponential backoff (e.g. 0.15 for ±15%). 0 disables jitter.
	JitterFraction float64
}

// Backoff returns the wait after the given (1-based) failed attempt.
func (p RetryPolicy) Backoff(attempt int) time.Duration {
	return p.BackoffWithRand(attempt, nil)
}

// BackoffWithRand is Backoff using rnd (returning [0.0, 1.0)) for deterministic
// jitter calculation in tests. When rnd is nil, math/rand/v2.Float64 is used.
func (p RetryPolicy) BackoffWithRand(attempt int, rnd func() float64) time.Duration {
	d := float64(p.InitialBackoff)
	for i := 1; i < attempt; i++ {
		d *= p.Multiplier
		if time.Duration(d) >= p.MaxBackoff {
			d = float64(p.MaxBackoff)
			break
		}
	}
	if time.Duration(d) > p.MaxBackoff {
		d = float64(p.MaxBackoff)
	}
	base := time.Duration(d)
	if p.JitterFraction <= 0 || base <= 0 {
		return base
	}
	jf := p.JitterFraction
	if jf > 0.5 {
		jf = 0.5
	}
	if rnd == nil {
		rnd = rand.Float64
	}
	r := rnd()
	if r < 0 {
		r = 0
	} else if r >= 1 {
		r = 0.999999999
	}
	factor := 1.0 + (r*2.0-1.0)*jf
	jittered := time.Duration(float64(base) * factor)
	if jittered < time.Second && base >= time.Second {
		return time.Second
	}
	if jittered <= 0 {
		return base
	}
	return jittered
}

// Config configures a Service. Zero durations take the defaults in
// parentheses.
type Config struct {
	Store    *store.Store          // required
	Redis    redis.UniversalClient // required (index and locks)
	Registry *publish.Registry     // required for publishing
	Accounts AccountResolver       // required for publishing
	Review   *review.Service       // default review.New(Store, {})
	Prefix   string                // Redis key prefix ("zc:")
	Clock    Clock                 // (SystemClock)
	Location func() *time.Location // configured timezone, re-read on use (UTC)
	Logger   *slog.Logger          // (slog.Default())
	// DefaultSlots returns the platform's default slots, used by NextSlot
	// when no active time slot is configured for it (none). Re-read on use.
	DefaultSlots func(platform string) []domain.TimeSlot
	// PlatformEnabled reports whether a platform is turned on in the
	// platforms document (nil: all are). Drafts of a disabled platform are
	// neither scheduled nor published. Re-read on use.
	PlatformEnabled func(platform string) bool
	// OnRefresh persists renewed OAuth credentials after pre-publish token
	// refresh (connectors implementing publish.TokenRefresher). When nil,
	// Accounts is checked for an OnRefresh method (implemented by *web.Vault).
	OnRefresh func(ctx context.Context, acc publish.Account, res publish.OAuthResult) error
	// TokenRefreshLeeway triggers pre-publish token refresh when an account's
	// TokenExpiresAt is within this duration of now (default 5m).
	TokenRefreshLeeway time.Duration

	Tick                time.Duration // scheduler tick (15s)
	MaintenanceInterval time.Duration // materialise, rebuild index, recover (5m)
	FallbackPoll        time.Duration // poll the DB even if the index is empty (1m)
	Horizon             time.Duration // recurrence materialisation horizon (30 days)
	SlotHorizon         time.Duration // how far NextSlot searches (8 weeks)
	ClaimBatch          int           // entries per ClaimDue (10)
	Workers             int           // parallel publishes per tick (4)
	PublishTimeout      time.Duration // per connector call (60s)
	LockTTL             time.Duration // per-draft lock TTL (5m)
	StuckAfter          time.Duration // DUE entries older than this are recovered (2m)
	PastTolerance       time.Duration // how far in the past plannedAt may lie (1m)
	Retry               RetryPolicy   // (5 attempts, 30s, x2, max 30m)
	// MaxLateness is how far past its planned time an entry may still be
	// published, e.g. after downtime; later entries fail with
	// publish.CodeMissed without being posted. 0 turns the check off (the
	// zero value; deployments use DefaultMaxLateness via the environment).
	MaxLateness time.Duration
	// PersistBackoff is the first wait between retries of storing a
	// publish result in the database; it doubles per retry (1s, 6 tries).
	PersistBackoff time.Duration

	// TokenRefresher renews expiring account tokens proactively and before
	// publishing (optional; nil disables proactive token refresh).
	TokenRefresher TokenRefresher
	// TokenRefreshInterval is how often the background token-refresh worker
	// checks expiring tokens (default 5m; < 0 disables the periodic ticker).
	TokenRefreshInterval time.Duration
	// TokenRefreshLeadTime refreshes tokens that expire within this window
	// (default 30m).
	TokenRefreshLeadTime time.Duration
	// PrePublishRefreshWindow refreshes tokens of accounts with upcoming
	// planned entries or right before Publish() within this window (default 15m).
	PrePublishRefreshWindow time.Duration
	// RetryRand overrides the jitter RNG (tests only).
	RetryRand func() float64
}

// DefaultMaxLateness is the MaxLateness deployments use unless configured
// otherwise (ZENITCAST_PUBLISH_MAX_LATENESS).
const DefaultMaxLateness = 6 * time.Hour

// DefaultPublishTimeout bounds one connector call. Shutdown waits for a
// publish in flight (aborting it could post twice on retry), so the
// deployment's stop grace period (terminationGracePeriodSeconds,
// stop_grace_period) must exceed it with some margin.
const DefaultPublishTimeout = 60 * time.Second

func (c *Config) defaults() {
	def := func(d *time.Duration, v time.Duration) {
		if *d <= 0 {
			*d = v
		}
	}
	if c.Prefix == "" {
		c.Prefix = "zc:"
	}
	if c.Clock == nil {
		c.Clock = SystemClock
	}
	if c.Logger == nil {
		c.Logger = slog.Default()
	}
	def(&c.Tick, 15*time.Second)
	def(&c.MaintenanceInterval, 5*time.Minute)
	def(&c.FallbackPoll, time.Minute)
	def(&c.Horizon, 30*24*time.Hour)
	def(&c.SlotHorizon, 8*7*24*time.Hour)
	def(&c.PublishTimeout, DefaultPublishTimeout)
	def(&c.LockTTL, 5*time.Minute)
	def(&c.StuckAfter, 2*time.Minute)
	def(&c.PastTolerance, time.Minute)
	def(&c.PersistBackoff, time.Second)
	if c.TokenRefreshInterval == 0 {
		c.TokenRefreshInterval = DefaultTokenRefreshInterval
	}
	def(&c.TokenRefreshLeadTime, DefaultTokenRefreshLeadTime)
	def(&c.PrePublishRefreshWindow, DefaultPrePublishRefreshWindow)
	def(&c.TokenRefreshLeeway, 5*time.Minute)
	if c.ClaimBatch <= 0 {
		c.ClaimBatch = 10
	}
	if c.Workers <= 0 {
		c.Workers = 4
	}
	if c.Retry.MaxAttempts <= 0 {
		c.Retry.MaxAttempts = 5
	}
	def(&c.Retry.InitialBackoff, 30*time.Second)
	if c.Retry.Multiplier < 1 {
		c.Retry.Multiplier = 2
	}
	def(&c.Retry.MaxBackoff, 30*time.Minute)
}

// Errors returned by planning methods.
var (
	// ErrPastTime is returned when plannedAt lies in the past.
	ErrPastTime = errors.New("schedule: planned time lies in the past")
	// ErrNotSchedulable is returned when the draft is neither APPROVED nor
	// SCHEDULED with a valid approval.
	ErrNotSchedulable = errors.New("schedule: draft is not approved")
	// ErrEntryState is returned when an entry is not in the status the
	// operation requires (e.g. reschedule of a DONE entry).
	ErrEntryState = errors.New("schedule: entry status does not allow this")
	// ErrPlatformDisabled is returned when the draft's platform is turned
	// off in the platforms document.
	ErrPlatformDisabled = errors.New("schedule: platform is disabled")
)

// Service plans and publishes schedule entries. Safe for concurrent use.
type Service struct {
	cfg Config
	st  *store.Store
	rv  *review.Service
	log *slog.Logger

	mu       sync.Mutex
	lastPoll time.Time

	running atomic.Bool

	refreshMu          sync.Mutex
	refreshLastRun     *time.Time
	refreshTotalOK     int64
	refreshTotalFailed int64
	refreshLastOK      int
	refreshLastFailed  int
	accountRefresh     map[uuid.UUID]accountRefreshInfo
}

// New validates cfg and returns a Service.
func New(cfg Config) (*Service, error) {
	if cfg.Store == nil {
		return nil, errors.New("schedule: Store is required")
	}
	if cfg.Redis == nil {
		return nil, errors.New("schedule: Redis is required")
	}
	cfg.defaults()
	rv := cfg.Review
	if rv == nil {
		rv = review.New(cfg.Store, review.Options{})
	}
	return &Service{
		cfg:            cfg,
		st:             cfg.Store,
		rv:             rv,
		log:            cfg.Logger.With("component", "scheduler"),
		accountRefresh: map[uuid.UUID]accountRefreshInfo{},
	}, nil
}

func (s *Service) now() time.Time { return s.cfg.Clock.Now().UTC() }

// platformEnabled reports whether drafts of platform may be scheduled and
// published.
func (s *Service) platformEnabled(platform string) bool {
	return s.cfg.PlatformEnabled == nil || s.cfg.PlatformEnabled(platform)
}

func (s *Service) location() *time.Location {
	if s.cfg.Location != nil {
		if l := s.cfg.Location(); l != nil {
			return l
		}
	}
	return time.UTC
}

// IndexKey is the Redis ZSET with planned entries.
func (s *Service) IndexKey() string { return s.cfg.Prefix + "schedule" }

// attemptsKey counts the attempts of an entry that has no publication yet.
func (s *Service) attemptsKey(entryID uuid.UUID) string {
	return s.cfg.Prefix + "schedule:attempts:" + entryID.String()
}

// rateLimitedKey counts the rate-limited runs of an entry, which do not
// count as attempts.
func (s *Service) rateLimitedKey(entryID uuid.UUID) string {
	return s.cfg.Prefix + "schedule:ratelimited:" + entryID.String()
}

// rateLimitGateKey holds the Unix time (seconds) until which a platform
// account is rate limited.
func (s *Service) rateLimitGateKey(platform string, accountID uuid.UUID) string {
	return s.cfg.Prefix + "schedule:ratelimit:" + platform + ":" + accountID.String()
}

// retryQueueKey holds the structured retry state of a requeued entry.
func (s *Service) retryQueueKey(entryID uuid.UUID) string {
	return s.cfg.Prefix + "schedule:retry:" + entryID.String()
}

// postedKey keeps the result of a successful connector call until it is
// stored in the database.
func (s *Service) postedKey(idempotencyKey string) string {
	return s.cfg.Prefix + "schedule:posted:" + idempotencyKey
}

func (s *Service) lockKey(draftID uuid.UUID) string {
	return s.cfg.Prefix + "schedule:lock:" + draftID.String()
}

// IdempotencyKey is the deterministic idempotency key of the publication of
// a schedule entry. Retries of the same entry reuse it.
func IdempotencyKey(entryID uuid.UUID) string { return "zc-" + entryID.String() }

// Request is the body of POST /api/drafts/{id}/schedule.
type Request struct {
	// PlannedAt is the (first) publication time. When nil, the next free
	// slot is used.
	PlannedAt *time.Time `json:"plannedAt,omitempty"`
	// UseNextSlot forces the next free slot even if PlannedAt is set.
	UseNextSlot bool `json:"useNextSlot,omitempty"`
	// RRule makes the plan recurring ("FREQ=WEEKLY;BYDAY=MO"); DTSTART is
	// PlannedAt in the configured timezone, or the slot's own timezone when
	// the start is the next free slot.
	RRule    string     `json:"rrule,omitempty"`
	Until    *time.Time `json:"until,omitempty"`
	MaxCount *int       `json:"maxCount,omitempty"`
}

// Schedule plans an approved draft and returns the created entries. The
// draft must be APPROVED (it becomes SCHEDULED) or already SCHEDULED, and
// its current version must be approved. For a recurring plan the entries
// within the horizon are created now, later ones by the maintenance loop;
// the result may then be empty although the plan exists.
func (s *Service) Schedule(ctx context.Context, draftID uuid.UUID, req Request, actor string) ([]domain.ScheduleEntry, error) {
	d, err := s.st.GetDraft(ctx, draftID)
	if err != nil {
		return nil, err
	}
	if (d.Status != domain.DraftApproved && d.Status != domain.DraftScheduled) || !review.IsApproved(d) {
		return nil, fmt.Errorf("%w (status %s)", ErrNotSchedulable, d.Status)
	}
	if !s.platformEnabled(d.Platform) {
		return nil, ErrPlatformDisabled
	}
	now := s.now()
	explicit := req.PlannedAt != nil && !req.UseNextSlot
	var start time.Time
	if explicit {
		start = req.PlannedAt.UTC().Truncate(time.Second)
		if start.Before(now.Add(-s.cfg.PastTolerance)) {
			return nil, ErrPastTime
		}
	}

	var out []domain.ScheduleEntry
	err = s.st.WithTx(ctx, func(q *store.Store) error {
		loc := s.location()
		if !explicit {
			// Choose the slot under the platform's slot lock, which is held
			// until the entries are committed.
			if err := q.LockSlots(ctx, d.Platform); err != nil {
				return err
			}
			var err error
			if start, loc, err = s.nextSlot(ctx, q, d.Platform, d.AccountID, now); err != nil {
				return err
			}
		}
		var rec *domain.Recurrence
		times := []time.Time{start}
		if strings.TrimSpace(req.RRule) != "" {
			r, err := BuildRecurrence(req.RRule, start, loc, req.Until, req.MaxCount)
			if err != nil {
				return err
			}
			r.DraftID = d.ID
			rec = &r
			if _, ok, err := nextOccurrence(r, start.Add(-time.Second)); err != nil {
				return err
			} else if !ok {
				return fmt.Errorf("%w: no occurrence", ErrInvalidRule)
			}
			if times, err = Occurrences(r, start, now.Add(s.cfg.Horizon)); err != nil {
				return err
			}
		}

		details := map[string]any{"plannedAt": start}
		if rec != nil {
			details["rrule"] = req.RRule
		}
		if _, err := s.rv.WithStore(q).MarkScheduled(ctx, d.ID, actor, details); err != nil {
			return err
		}
		var recID *uuid.UUID
		if rec != nil {
			if err := q.CreateRecurrence(ctx, rec); err != nil {
				return err
			}
			recID = &rec.ID
		}
		for _, t := range times {
			e := domain.ScheduleEntry{DraftID: d.ID, RecurrenceID: recID, PlannedAt: t}
			if err := q.CreateScheduleEntry(ctx, &e); err != nil {
				return err
			}
			out = append(out, e)
		}
		if rec != nil && len(times) > 0 {
			return q.AdvanceRecurrence(ctx, rec.ID, times[len(times)-1])
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	s.indexAdd(ctx, out...)
	if out == nil {
		out = []domain.ScheduleEntry{}
	}
	return out, nil
}

// Reschedule moves a PLANNED entry (PATCH /api/schedule/{id}).
func (s *Service) Reschedule(ctx context.Context, entryID uuid.UUID, plannedAt time.Time, actor string) (*domain.ScheduleEntry, error) {
	plannedAt = plannedAt.UTC().Truncate(time.Second)
	if plannedAt.Before(s.now().Add(-s.cfg.PastTolerance)) {
		return nil, ErrPastTime
	}
	var out *domain.ScheduleEntry
	err := s.st.WithTx(ctx, func(q *store.Store) error {
		old, err := q.GetScheduleEntry(ctx, entryID)
		if err != nil {
			return err
		}
		e, err := q.RescheduleEntry(ctx, entryID, plannedAt)
		if errors.Is(err, store.ErrConflict) {
			return fmt.Errorf("%w: entry is %s", ErrEntryState, old.Status)
		}
		if err != nil {
			return err
		}
		out = e
		return audit(ctx, q, actor, "schedule.reschedule", e, map[string]any{"from": old.PlannedAt, "to": plannedAt})
	})
	if err != nil {
		return nil, err
	}
	s.indexAdd(ctx, *out)
	return out, nil
}

// CancelEntry cancels a PLANNED entry (DELETE /api/schedule/{id}). When it
// was the draft's last open entry and no recurrence remains, the draft goes
// back from SCHEDULED to APPROVED (approval kept).
func (s *Service) CancelEntry(ctx context.Context, entryID uuid.UUID, actor string) (*domain.ScheduleEntry, error) {
	var out *domain.ScheduleEntry
	err := s.st.WithTx(ctx, func(q *store.Store) error {
		cur, err := q.GetScheduleEntry(ctx, entryID)
		if err != nil {
			return err
		}
		// Lock the draft first (before the entry row, like Edit and
		// Unschedule) and before counting its open entries: a concurrent
		// Schedule holds the lock while it adds entries.
		d, err := q.GetDraftForUpdate(ctx, cur.DraftID)
		if err != nil {
			return err
		}
		e, err := q.UpdateScheduleEntryStatus(ctx, entryID, domain.SchedulePlanned, domain.ScheduleCancelled)
		if errors.Is(err, store.ErrConflict) {
			return fmt.Errorf("%w: only planned entries can be cancelled", ErrEntryState)
		}
		if err != nil {
			return err
		}
		out = e
		if err := audit(ctx, q, actor, "schedule.cancel", e, nil); err != nil {
			return err
		}
		if d.Status != domain.DraftScheduled {
			return nil
		}
		more, err := s.hasFuture(ctx, q, d.ID)
		if err != nil || more {
			return err
		}
		_, err = s.rv.WithStore(q).MarkUnplanned(ctx, d.ID, actor, "Letzter Termin abgesagt")
		return err
	})
	if err != nil {
		return nil, err
	}
	s.indexRemove(ctx, entryID)
	s.clearRetryQueueEntry(ctx, entryID)
	return out, nil
}

// RetryEntry re-plans a FAILED entry for now (POST /api/schedule/{id}/retry).
// Its publication (same idempotency key) or, without one, the attempt
// counter in Redis is reset to 0 attempts, and a FAILED
// draft goes back to SCHEDULED; the draft's current version must still be
// approved.
func (s *Service) RetryEntry(ctx context.Context, entryID uuid.UUID, actor string) (*domain.ScheduleEntry, error) {
	now := s.now()
	var out *domain.ScheduleEntry
	err := s.st.WithTx(ctx, func(q *store.Store) error {
		e, err := q.GetScheduleEntry(ctx, entryID)
		if err != nil {
			return err
		}
		if e.Status != domain.ScheduleFailed {
			return fmt.Errorf("%w: only failed entries can be retried", ErrEntryState)
		}
		d, err := q.GetDraft(ctx, e.DraftID)
		if err != nil {
			return err
		}
		rv := s.rv.WithStore(q)
		switch d.Status {
		case domain.DraftFailed:
			_, err = rv.Retry(ctx, d.ID, actor, map[string]any{"entryId": e.ID})
		case domain.DraftApproved:
			_, err = rv.MarkScheduled(ctx, d.ID, actor, map[string]any{"entryId": e.ID})
		case domain.DraftScheduled:
			if !review.IsApproved(d) {
				err = review.ErrNotApproved
			}
		default:
			err = fmt.Errorf("%w (status %s)", ErrNotSchedulable, d.Status)
		}
		if err != nil {
			return err
		}
		if _, err := q.UpdateScheduleEntryStatus(ctx, e.ID, domain.ScheduleFailed, domain.SchedulePlanned); err != nil {
			return err
		}
		if out, err = q.RescheduleEntry(ctx, e.ID, now); err != nil {
			return err
		}
		pub, err := q.GetPublicationByIdempotencyKey(ctx, IdempotencyKey(e.ID))
		if err == nil && pub.Status == domain.PublicationFailed {
			pub.Status, pub.Attempts, pub.LastError = domain.PublicationPending, 0, ""
			if err := q.UpdatePublication(ctx, pub); err != nil {
				return err
			}
			// A manual retry sends again: drop the connector state of the
			// failed run (e.g. Discord's "sent" marker, which would make
			// the retry stop as uncertain without sending).
			if err := q.SetPublicationAttemptState(ctx, pub.ID, nil); err != nil {
				return err
			}
		} else if err != nil && !errors.Is(err, store.ErrNotFound) {
			return err
		}
		return audit(ctx, q, actor, "schedule.retry", out, nil)
	})
	if err != nil {
		return nil, err
	}
	if err := s.cfg.Redis.Del(ctx, s.attemptsKey(entryID), s.rateLimitedKey(entryID)).Err(); err != nil {
		s.log.Warn("reset attempt counter", "entry", entryID, "err", err)
	}
	s.clearRetryQueueEntry(ctx, entryID)
	s.indexAdd(ctx, *out)
	return out, nil
}

// hasFuture reports whether the draft has open (PLANNED/DUE) entries or a
// recurrence with an occurrence after the later of now and its latest
// materialised occurrence. Occurrences up to that cursor all have entries,
// so only later ones are still to come; the time of an entry being
// cancelled or published must not be used, it may lie after occurrences
// that are not materialised yet.
func (s *Service) hasFuture(ctx context.Context, q *store.Store, draftID uuid.UUID) (bool, error) {
	n, err := q.CountOpenDraftEntries(ctx, draftID)
	if err != nil || n > 0 {
		return n > 0, err
	}
	recs, err := q.ListRecurrencesByDraft(ctx, draftID)
	if err != nil {
		return false, err
	}
	for _, r := range recs {
		_, last, err := q.RecurrenceProgress(ctx, r.ID)
		if err != nil {
			return false, err
		}
		t := s.now()
		if last != nil && last.After(t) {
			t = *last
		}
		_, ok, err := nextOccurrence(r, t)
		if err != nil {
			s.log.Warn("invalid recurrence", "recurrence", r.ID, "err", err)
			continue
		}
		if ok {
			return true, nil
		}
	}
	return false, nil
}

func audit(ctx context.Context, q *store.Store, actor, action string, e *domain.ScheduleEntry, extra map[string]any) error {
	details := map[string]any{"draftId": e.DraftID, "plannedAt": e.PlannedAt, "status": e.Status}
	for k, v := range extra {
		details[k] = v
	}
	raw, err := marshal(details)
	if err != nil {
		return err
	}
	return q.InsertAudit(ctx, &domain.AuditEntry{Actor: actor, Action: action, TargetType: "schedule_entry",
		TargetID: e.ID.String(), Details: raw})
}
