// Package analytics collects engagement metrics of published posts
// (ARCHITECTURE section 10). The Collector fetches connector metrics on a
// staggered schedule after publication (1 h, 24 h, 7 days, then weekly until
// 30 days) and stores them as metric_snapshot rows. Click numbers from an
// external analytics system are read through an AnalyticsProvider plugin.
package analytics

import (
	"context"
	"errors"
	"log/slog"
	"math"
	"net/http"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store"
)

// Clock returns the current time.
type Clock interface {
	Now() time.Time
}

type systemClock struct{}

func (systemClock) Now() time.Time { return time.Now() }

// AccountResolver returns the connector view of an account with decrypted
// credentials. It has the same method set as schedule.AccountResolver, so
// one implementation serves both.
type AccountResolver interface {
	ResolveAccount(ctx context.Context, platform string, accountID *uuid.UUID) (publish.Account, error)
}

// DefaultCheckpoints are the offsets after publication at which metrics are
// fetched: 1 h, 24 h, 7 days, then weekly until 30 days. After the last
// checkpoint a publication is not fetched again.
var DefaultCheckpoints = []time.Duration{
	time.Hour,
	24 * time.Hour,
	7 * 24 * time.Hour,
	14 * 24 * time.Hour,
	21 * 24 * time.Hour,
	28 * 24 * time.Hour,
	30 * 24 * time.Hour,
}

// DueCheckpoint returns the latest checkpoint that has passed at now, and
// whether a snapshot is due: no snapshot was fetched at or after that
// checkpoint yet. Missed checkpoints collapse into one fetch.
func DueCheckpoint(checkpoints []time.Duration, publishedAt time.Time, lastFetched *time.Time, now time.Time) (time.Duration, bool) {
	var cp time.Duration
	found := false
	for _, c := range checkpoints {
		if !publishedAt.Add(c).After(now) {
			cp, found = c, true
		}
	}
	if !found {
		return 0, false
	}
	if lastFetched != nil && !lastFetched.Before(publishedAt.Add(cp)) {
		return cp, false
	}
	return cp, true
}

// NextCheckpoint returns the time of the first checkpoint after now, and
// false when the last checkpoint has passed (collection is finished).
func NextCheckpoint(checkpoints []time.Duration, publishedAt, now time.Time) (time.Time, bool) {
	for _, c := range checkpoints {
		if t := publishedAt.Add(c); t.After(now) {
			return t, true
		}
	}
	return time.Time{}, false
}

// Config configures a Collector.
type Config struct {
	Store    *store.Store      // required
	Registry *publish.Registry // required
	Accounts AccountResolver   // required
	Provider AnalyticsProvider // default NoopProvider
	Clock    Clock             // default system clock
	Logger   *slog.Logger      // default slog.Default()

	Checkpoints []time.Duration // default DefaultCheckpoints
	Interval    time.Duration   // how often Run collects (5m)
	Batch       int             // publications considered per run (500)
	Timeout     time.Duration   // per FetchMetrics call (30s)
	// AnalyticsInterval is how often Run asks the provider (24h). The
	// provider is asked for the previous full period of that length.
	AnalyticsInterval time.Duration
	// MaxBackoff caps the wait after failed fetches (6h). The wait starts
	// at Interval and doubles per consecutive failure; a later retry time
	// announced by the platform (publish.RetryAt) always wins.
	MaxBackoff time.Duration

	// Metrics optionally records Prometheus metrics for sync outcomes,
	// durations, and stored snapshots. Nil is a no-op.
	Metrics *AnalyticsMetrics
}

// Collector fetches metrics. Safe for concurrent use; running several
// collectors at once may store duplicate snapshots but no wrong data.
type Collector struct {
	cfg Config
	log *slog.Logger

	mu sync.Mutex
	// pubs holds per-publication backoff after failed or empty fetches.
	pubs map[uuid.UUID]backoff
	// accounts holds per-account blocks after rate limits or auth errors,
	// so the other publications of that account wait as well.
	accounts map[accountKey]time.Time

	nextAnalytics time.Time
}

type backoff struct {
	until    time.Time
	failures int
}

type accountKey struct {
	platform string
	account  uuid.UUID
}

// authBackoff is how long an account with rejected or missing credentials is
// skipped. The scheduler and the accounts page surface the problem to the user.
const authBackoff = time.Hour

// minRateLimitBackoff enforces a conservative floor (>= 60s) on rate-limit
// backoffs (e.g., Meta/Discord) even when Interval or Retry-After is shorter.
const minRateLimitBackoff = 60 * time.Second

// New returns a Collector.
func New(cfg Config) (*Collector, error) {
	if cfg.Store == nil || cfg.Registry == nil || cfg.Accounts == nil {
		return nil, errors.New("analytics: Store, Registry and Accounts are required")
	}
	if cfg.Provider == nil {
		cfg.Provider = NoopProvider{}
	}
	if cfg.Clock == nil {
		cfg.Clock = systemClock{}
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	if len(cfg.Checkpoints) == 0 {
		cfg.Checkpoints = DefaultCheckpoints
	}
	if cfg.Interval <= 0 {
		cfg.Interval = 5 * time.Minute
	}
	if cfg.Batch <= 0 {
		cfg.Batch = 500
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = 30 * time.Second
	}
	if cfg.AnalyticsInterval <= 0 {
		cfg.AnalyticsInterval = 24 * time.Hour
	}
	if cfg.MaxBackoff <= 0 {
		cfg.MaxBackoff = 6 * time.Hour
	}
	return &Collector{cfg: cfg, log: cfg.Logger.With("component", "analytics"),
		pubs: map[uuid.UUID]backoff{}, accounts: map[accountKey]time.Time{}}, nil
}

// Run collects every Interval until ctx is cancelled and returns nil then.
func (c *Collector) Run(ctx context.Context) error {
	if ctx.Err() != nil {
		return nil
	}
	t := time.NewTicker(c.cfg.Interval)
	defer t.Stop()
	for {
		if _, err := c.CollectMetrics(ctx); err != nil && ctx.Err() == nil {
			c.log.Warn("metric collection failed", "err", err)
		}
		if now := c.cfg.Clock.Now(); !now.Before(c.getNextAnalytics()) {
			err := c.runAnalytics(ctx, now)
			switch {
			case ctx.Err() != nil:
			case err != nil:
				// Retry failed periods sooner, but do not hammer the provider.
				c.log.Warn("analytics collection failed", "err", err)
				c.setNextAnalytics(now.Add(min(time.Hour, c.cfg.AnalyticsInterval)))
			default:
				c.setNextAnalytics(now.Add(c.cfg.AnalyticsInterval))
			}
		}
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
		}
	}
}

// maxAnalyticsBackfill caps how many missed periods one Run step asks the
// provider for per campaign, so a period that keeps failing or a long
// downtime does not grow the work without bound.
const maxAnalyticsBackfill = 31

// ClickGracePeriod is how long after a campaign's end (EndsAt) its clicks
// are still collected: links stay online after the campaign ends, and the
// post metrics are fetched for 30 days after publication as well. Periods
// that start after EndsAt plus ClickGracePeriod are not asked for.
const ClickGracePeriod = 30 * 24 * time.Hour

// collectsClicks reports whether clicks of the campaign are collected for
// the period starting at from.
func collectsClicks(camp domain.Campaign, from time.Time) bool {
	return camp.EndsAt == nil || from.Before(camp.EndsAt.Add(ClickGracePeriod))
}

// runAnalytics is the analytics step of Run. For every active campaign it
// collects the last full period and every earlier period since the last
// collected one. The progress is stored per campaign
// (store.SetCampaignAnalyticsCollected), so periods missed while Run was
// late, the provider was down or ZenitCast was stopped are caught up, also
// after a restart (at most maxAnalyticsBackfill periods). A campaign whose
// period fails is retried from that period at the next step.
func isNoopProvider(p AnalyticsProvider) bool {
	if p == nil {
		return true
	}
	switch p.(type) {
	case NoopProvider, *NoopProvider:
		return true
	}
	return false
}

func (c *Collector) runAnalytics(ctx context.Context, now time.Time) error {
	if isNoopProvider(c.cfg.Provider) {
		return nil
	}
	iv := c.cfg.AnalyticsInterval
	last, _ := AnalyticsPeriod(now, iv)
	oldest := last.Add(-(maxAnalyticsBackfill - 1) * iv)
	campaigns, err := c.cfg.Store.ListCampaigns(ctx, true)
	if err != nil {
		return err
	}
	progress, err := c.cfg.Store.CampaignAnalyticsProgress(ctx)
	if err != nil {
		return err
	}
	var errs []error
	for _, camp := range campaigns {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		start := last
		if until, ok := progress[camp.ID]; ok && until.Before(last) {
			start = until.UTC().Truncate(iv)
			if start.Before(oldest) {
				start = oldest
			}
		}
		for from := start; !from.After(last) && collectsClicks(camp, from); from = from.Add(iv) {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if _, err := c.collectCampaign(ctx, camp, from, from.Add(iv)); err != nil {
				errs = append(errs, err)
				break
			}
			if err := c.cfg.Store.SetCampaignAnalyticsCollected(ctx, camp.ID, from.Add(iv)); err != nil {
				errs = append(errs, err)
				break
			}
		}
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return errors.Join(errs...)
}

// CollectMetrics fetches one snapshot for every PUBLISHED publication that
// has a due checkpoint and returns the number of stored snapshots.
// Platforms without metrics (Capabilities.Metrics false) are skipped; a
// connector returning no metrics for a post is asked again at the next
// checkpoint. Failed fetches back off per publication; rate limits and
// rejected credentials block all publications of the account until the
// platform's retry time. Errors of single publications are logged and
// joined into the returned error; the other publications are still handled.
func (c *Collector) CollectMetrics(ctx context.Context) (int, error) {
	now := c.cfg.Clock.Now().UTC()
	c.prune(now)
	maxCP := c.cfg.Checkpoints[len(c.cfg.Checkpoints)-1]
	q := store.MetricsQuery{Now: now, Since: now.Add(-maxCP - 24*time.Hour), Checkpoints: c.cfg.Checkpoints,
		Platforms: c.metricPlatforms(), Limit: c.cfg.Batch}
	q.ExcludePublications, q.ExcludeAccounts = c.backingOff(now)
	pubs, err := c.cfg.Store.ListPublicationsForMetrics(ctx, q)
	if err != nil {
		return 0, err
	}
	stored := 0
	var errs []error
	for i := range pubs {
		if ctx.Err() != nil {
			break
		}
		ok, err := c.collectOne(ctx, &pubs[i], now)
		if err != nil && ctx.Err() != nil {
			break
		}
		if err != nil {
			if publish.ErrorCode(err) == publish.CodeNotFound {
				c.log.Info("post not found while fetching metrics; deferring past last checkpoint",
					"publication", pubs[i].ID, "platform", pubs[i].Platform, "err", err)
			} else {
				c.log.Warn("fetching metrics failed", "publication", pubs[i].ID, "platform", pubs[i].Platform, "err", err)
			}
			errs = append(errs, err)
		}
		if ok {
			stored++
		}
	}
	return stored, errors.Join(errs...)
}

func (c *Collector) collectOne(ctx context.Context, p *domain.Publication, now time.Time) (bool, error) {
	if p.PublishedAt == nil || p.ExternalPostID == "" {
		return false, nil
	}
	conn, ok := c.cfg.Registry.Get(p.Platform)
	if !ok || !conn.Capabilities().Metrics {
		return false, nil
	}
	key := accountKey{p.Platform, p.AccountID}
	if c.blocked(p.ID, key, now) {
		return false, nil
	}
	var last *time.Time
	snap, err := c.cfg.Store.LatestMetricSnapshot(ctx, p.ID)
	switch {
	case err == nil && snap != nil:
		last = &snap.FetchedAt
	case err != nil && !errors.Is(err, store.ErrNotFound):
		return false, err
	}
	if _, due := DueCheckpoint(c.cfg.Checkpoints, *p.PublishedAt, last, now); !due {
		return false, nil
	}
	started := time.Now()
	accID := p.AccountID
	acc, err := c.cfg.Accounts.ResolveAccount(ctx, p.Platform, &accID)
	if err != nil {
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		outcome := classifyResolveAccountError(err)
		if outcome == OutcomeTimeout {
			c.fail(p, key, err, now)
		} else {
			c.failAccountAuth(p, key, err, now)
		}
		c.cfg.Metrics.ObserveSync(p.Platform, outcome, time.Since(started))
		return false, err
	}
	fctx, cancel := context.WithTimeout(ctx, c.cfg.Timeout)
	m, err := conn.FetchMetrics(fctx, acc, p.ExternalPostID)
	fctxErr := fctx.Err()
	cancel()
	if err != nil {
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		c.fail(p, key, err, now)
		c.cfg.Metrics.ObserveSync(p.Platform, classifySyncError(err, fctxErr), time.Since(started))
		return false, err
	}
	if m == nil {
		// No metrics for this post right now: try again at the next
		// checkpoint instead of every Interval.
		c.deferTo(p, now)
		c.cfg.Metrics.ObserveSync(p.Platform, OutcomeEmpty, time.Since(started))
		return false, nil
	}
	s := m.Snapshot(p.ID, now)
	if err := c.cfg.Store.InsertMetricSnapshot(ctx, &s); err != nil {
		c.cfg.Metrics.ObserveSync(p.Platform, OutcomeError, time.Since(started))
		return false, err
	}
	c.mu.Lock()
	delete(c.pubs, p.ID)
	c.mu.Unlock()
	c.cfg.Metrics.ObserveSync(p.Platform, OutcomeOK, time.Since(started))
	c.cfg.Metrics.IncSnapshotsStored(p.Platform)
	return true, nil
}

// metricPlatforms returns the registered platforms that report metrics.
func (c *Collector) metricPlatforms() []string {
	out := []string{}
	for _, conn := range c.cfg.Registry.All() {
		if conn.Capabilities().Metrics {
			out = append(out, conn.Platform())
		}
	}
	return out
}

// backingOff returns the publications and accounts that wait at now, so
// the store query does not spend batch slots on them.
func (c *Collector) backingOff(now time.Time) (pubs, accounts []uuid.UUID) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for id, b := range c.pubs {
		if now.Before(b.until) {
			pubs = append(pubs, id)
		}
	}
	for k, t := range c.accounts {
		if now.Before(t) {
			accounts = append(accounts, k.account)
		}
	}
	return pubs, accounts
}

// blocked reports whether the publication or its account is backing off.
func (c *Collector) blocked(pub uuid.UUID, key accountKey, now time.Time) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if t, ok := c.accounts[key]; ok && now.Before(t) {
		return true
	}
	b, ok := c.pubs[pub]
	return ok && now.Before(b.until)
}

// fail records a failed fetch. The publication waits Interval doubled per
// consecutive failure (capped at MaxBackoff), or until the platform's retry
// time when that is later. Rate limits and auth errors block the account;
// a deleted post is not fetched again before its next checkpoint.
func (c *Collector) fail(p *domain.Publication, key accountKey, err error, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	b := c.pubs[p.ID]
	b.failures++
	// Double step by step: Interval<<(failures-1) overflows int64 long
	// before 32 failures and would wrap to a negative wait.
	wait := c.cfg.Interval
	for i := 1; i < b.failures && wait < c.cfg.MaxBackoff; i++ {
		if wait > c.cfg.MaxBackoff/2 || wait > math.MaxInt64/2 {
			wait = c.cfg.MaxBackoff
			break
		}
		wait *= 2
	}
	wait = min(wait, c.cfg.MaxBackoff)
	b.until = now.Add(wait)
	retryAt, hasRetry := publish.RetryAt(err, now)
	if hasRetry && retryAt.After(b.until) {
		b.until = retryAt
	}
	switch publish.ErrorCode(err) {
	case publish.CodeRateLimit:
		rlWait := max(wait, minRateLimitBackoff)
		until := now.Add(rlWait)
		if hasRetry && retryAt.After(until) {
			until = retryAt
		}
		if until.After(b.until) {
			b.until = until
		}
		if until.After(c.accounts[key]) {
			c.accounts[key] = until
		}
	case publish.CodeAuth, publish.CodeInvalidAccount:
		var pe *publish.Error
		if errors.As(err, &pe) && pe != nil && pe.Status == http.StatusForbidden {
			// HTTP 403 may apply only to this publication (e.g. restricted
			// post), so keep the backoff scoped to the publication instead
			// of blocking the whole account for an hour.
			break
		}
		if t := now.Add(authBackoff); t.After(c.accounts[key]) {
			c.accounts[key] = t
		}
	case publish.CodeNotFound:
		maxCP := c.cfg.Checkpoints[len(c.cfg.Checkpoints)-1]
		var until time.Time
		if p.PublishedAt != nil {
			until = p.PublishedAt.Add(maxCP + 24*time.Hour)
		}
		if !until.After(now) {
			until = now.Add(maxCP + 24*time.Hour)
		}
		if until.After(b.until) {
			b.until = until
		}
	}
	c.pubs[p.ID] = b
}

// failAccountAuth records an account credential/token resolution failure and
// blocks the account for authBackoff so sibling publications do not stall or
// repeatedly hit the vault/store.
func (c *Collector) failAccountAuth(p *domain.Publication, key accountKey, err error, now time.Time) {
	c.fail(p, key, err, now)
	c.mu.Lock()
	defer c.mu.Unlock()
	until := now.Add(authBackoff)
	if until.After(c.accounts[key]) {
		c.accounts[key] = until
	}
	b := c.pubs[p.ID]
	if until.After(b.until) {
		b.until = until
	}
	c.pubs[p.ID] = b
}

func classifyResolveAccountError(err error) string {
	if errors.Is(err, context.DeadlineExceeded) {
		return OutcomeTimeout
	}
	switch publish.ErrorCode(err) {
	case publish.CodeAuth:
		return OutcomeAuthError
	case publish.CodeInvalidAccount:
		return OutcomeMissingToken
	default:
		return OutcomeMissingToken
	}
}

func classifySyncError(err error, fctxErr error) string {
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(fctxErr, context.DeadlineExceeded) {
		return OutcomeTimeout
	}
	switch publish.ErrorCode(err) {
	case publish.CodeRateLimit:
		return OutcomeRateLimited
	case publish.CodeAuth:
		return OutcomeAuthError
	case publish.CodeInvalidAccount:
		return OutcomeMissingToken
	case publish.CodeNotFound:
		return OutcomeNotFound
	default:
		return OutcomeError
	}
}

// deferTo skips the publication until its next checkpoint.
func (c *Collector) deferTo(p *domain.Publication, now time.Time) {
	var (
		next time.Time
		ok   bool
	)
	if p.PublishedAt != nil {
		next, ok = NextCheckpoint(c.cfg.Checkpoints, *p.PublishedAt, now)
	}
	if !ok {
		next = now.Add(c.cfg.Checkpoints[len(c.cfg.Checkpoints)-1] + 24*time.Hour)
	}
	c.mu.Lock()
	c.pubs[p.ID] = backoff{until: next}
	c.mu.Unlock()
}

// prune forgets expired account blocks and publication backoffs whose wait
// ended more than MaxBackoff ago (their failure count no longer matters).
func (c *Collector) prune(now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for k, t := range c.accounts {
		if !now.Before(t) {
			delete(c.accounts, k)
		}
	}
	for k, b := range c.pubs {
		if now.Sub(b.until) > c.cfg.MaxBackoff {
			delete(c.pubs, k)
		}
	}
}

// AnalyticsPeriod returns the last full period of length interval before
// now, aligned to multiples of interval since the zero time (for 24 h: the
// previous UTC day).
func AnalyticsPeriod(now time.Time, interval time.Duration) (from, to time.Time) {
	if interval <= 0 {
		interval = 24 * time.Hour
	}
	to = now.UTC().Truncate(interval)
	return to.Add(-interval), to
}

// CollectAnalytics asks the provider for the clicks of every active
// campaign in the last full period (see AnalyticsPeriod) and stores the
// rows. Campaigns that already have rows for that period are skipped, and
// the unique (campaign, utm_source, period start) index drops rows stored
// twice by concurrent collectors, so clicks are never counted twice. It
// returns the number of stored rows.
func (c *Collector) CollectAnalytics(ctx context.Context, now time.Time) (int, error) {
	from, to := AnalyticsPeriod(now, c.cfg.AnalyticsInterval)
	return c.collectPeriod(ctx, from, to)
}

// collectPeriod is CollectAnalytics for the period [from, to).
func (c *Collector) collectPeriod(ctx context.Context, from, to time.Time) (int, error) {
	if isNoopProvider(c.cfg.Provider) {
		return 0, nil
	}
	campaigns, err := c.cfg.Store.ListCampaigns(ctx, true)
	if err != nil {
		return 0, err
	}
	stored := 0
	var errs []error
	for _, camp := range campaigns {
		if ctx.Err() != nil {
			break
		}
		if !collectsClicks(camp, from) {
			continue
		}
		n, err := c.collectCampaign(ctx, camp, from, to)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		stored += n
	}
	return stored, errors.Join(errs...)
}

func (c *Collector) getNextAnalytics() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.nextAnalytics
}

func (c *Collector) setNextAnalytics(t time.Time) {
	c.mu.Lock()
	c.nextAnalytics = t
	c.mu.Unlock()
}

// collectCampaign asks the provider for the clicks of one campaign in
// [from, to) and stores the rows, unless the period is stored already.
func (c *Collector) collectCampaign(ctx context.Context, camp domain.Campaign, from, to time.Time) (int, error) {
	// Skip periods that are already stored instead of asking the provider
	// again; the unique index drops rows of a racing collector.
	done, err := c.cfg.Store.HasAnalyticsPeriod(ctx, camp.ID, from)
	if err != nil || done {
		return 0, err
	}
	cctx, cancel := context.WithTimeout(ctx, c.cfg.Timeout)
	rows, err := c.cfg.Provider.Clicks(cctx, camp, from, to)
	cancel()
	if err != nil {
		return 0, err
	}
	for i := range rows {
		r := &rows[i]
		r.CampaignID = camp.ID
		if r.PeriodStart.IsZero() {
			r.PeriodStart = from
		}
		if r.PeriodEnd.IsZero() {
			r.PeriodEnd = to
		}
	}
	// All rows of the period in one transaction: a partly stored period
	// would count as done above and its missing rows would never be
	// fetched again.
	return c.cfg.Store.InsertAnalyticsSnapshots(ctx, rows)
}
