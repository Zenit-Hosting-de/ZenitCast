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
// fetched: 1 h, 24 h, 7 days, then weekly until 30 days.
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
}

// Collector fetches metrics. Safe for concurrent use; running several
// collectors at once may store duplicate snapshots but no wrong data.
type Collector struct {
	cfg Config
	log *slog.Logger

	lastAnalytics time.Time
}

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
	return &Collector{cfg: cfg, log: cfg.Logger.With("component", "analytics")}, nil
}

// Run collects every Interval until ctx is cancelled and returns nil then.
func (c *Collector) Run(ctx context.Context) error {
	t := time.NewTicker(c.cfg.Interval)
	defer t.Stop()
	for {
		if _, err := c.CollectMetrics(ctx); err != nil && ctx.Err() == nil {
			c.log.Warn("metric collection failed", "err", err)
		}
		if now := c.cfg.Clock.Now(); now.Sub(c.lastAnalytics) >= c.cfg.AnalyticsInterval {
			if _, err := c.CollectAnalytics(ctx, now); err != nil && ctx.Err() == nil {
				c.log.Warn("analytics collection failed", "err", err)
			} else {
				c.lastAnalytics = now
			}
		}
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
		}
	}
}

// CollectMetrics fetches one snapshot for every PUBLISHED publication that
// has a due checkpoint and returns the number of stored snapshots.
// Platforms without metrics (Capabilities.Metrics false or FetchMetrics
// returning nil) are skipped. Errors of single publications are logged and
// joined into the returned error; the other publications are still handled.
func (c *Collector) CollectMetrics(ctx context.Context) (int, error) {
	now := c.cfg.Clock.Now().UTC()
	maxCP := c.cfg.Checkpoints[len(c.cfg.Checkpoints)-1]
	pubs, err := c.cfg.Store.ListPublicationsForMetrics(ctx, now.Add(-maxCP-24*time.Hour), c.cfg.Batch)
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
		if err != nil {
			c.log.Warn("fetching metrics failed", "publication", pubs[i].ID, "platform", pubs[i].Platform, "err", err)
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
	var last *time.Time
	snap, err := c.cfg.Store.LatestMetricSnapshot(ctx, p.ID)
	switch {
	case err == nil:
		last = &snap.FetchedAt
	case !errors.Is(err, store.ErrNotFound):
		return false, err
	}
	if _, due := DueCheckpoint(c.cfg.Checkpoints, *p.PublishedAt, last, now); !due {
		return false, nil
	}
	accID := p.AccountID
	acc, err := c.cfg.Accounts.ResolveAccount(ctx, p.Platform, &accID)
	if err != nil {
		return false, err
	}
	fctx, cancel := context.WithTimeout(ctx, c.cfg.Timeout)
	m, err := conn.FetchMetrics(fctx, acc, p.ExternalPostID)
	cancel()
	if err != nil || m == nil {
		return false, err
	}
	s := m.Snapshot(p.ID, now)
	if err := c.cfg.Store.InsertMetricSnapshot(ctx, &s); err != nil {
		return false, err
	}
	return true, nil
}

// CollectAnalytics asks the provider for the clicks of every active
// campaign in the period [now-AnalyticsInterval, now) and stores the rows.
// It returns the number of stored rows.
func (c *Collector) CollectAnalytics(ctx context.Context, now time.Time) (int, error) {
	if _, ok := c.cfg.Provider.(NoopProvider); ok {
		return 0, nil
	}
	campaigns, err := c.cfg.Store.ListCampaigns(ctx, true)
	if err != nil {
		return 0, err
	}
	from := now.Add(-c.cfg.AnalyticsInterval).UTC()
	stored := 0
	var errs []error
	for _, camp := range campaigns {
		rows, err := c.cfg.Provider.Clicks(ctx, camp, from, now.UTC())
		if err != nil {
			errs = append(errs, err)
			continue
		}
		for i := range rows {
			r := rows[i]
			r.CampaignID = camp.ID
			if r.PeriodStart.IsZero() {
				r.PeriodStart = from
			}
			if r.PeriodEnd.IsZero() {
				r.PeriodEnd = now.UTC()
			}
			if err := c.cfg.Store.InsertAnalyticsSnapshot(ctx, &r); err != nil {
				errs = append(errs, err)
				continue
			}
			stored++
		}
	}
	return stored, errors.Join(errs...)
}
