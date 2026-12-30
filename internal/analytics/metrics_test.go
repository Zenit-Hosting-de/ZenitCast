package analytics

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish/publishtest"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store"
)

func TestAnalyticsMetrics_NilSafeAndRegistration(t *testing.T) {
	// Nil receiver must never panic.
	var nilM *AnalyticsMetrics
	nilM.ObserveSync("meta", OutcomeOK, time.Second)
	nilM.IncSnapshotsStored("meta")

	// RegisterMetrics(nil) returns (nil, nil).
	m, err := RegisterMetrics(nil)
	if err != nil || m != nil {
		t.Fatalf("RegisterMetrics(nil) = (%v, %v), want (nil, nil)", m, err)
	}

	// Typed nil *prometheus.Registry passed to NewMetrics must not panic.
	var typedNilReg *prometheus.Registry
	unreg := NewMetrics(typedNilReg)
	if unreg == nil {
		t.Fatal("NewMetrics(typedNil) returned nil")
	}
	unreg.ObserveSync("discord", OutcomeEmpty, 25*time.Millisecond)
	unreg.IncSnapshotsStored("discord")

	// Register on real Prometheus registry + verify names & idempotent NewMetrics reuse.
	reg := prometheus.NewRegistry()
	m1, err := RegisterMetrics(reg)
	if err != nil || m1 == nil {
		t.Fatalf("RegisterMetrics(reg) = (%v, %v)", m1, err)
	}
	m2 := NewMetrics(reg) // reuses registered collectors without panicking

	m1.ObserveSync("Meta", OutcomeOK, 150*time.Millisecond)
	m2.ObserveSync("meta", OutcomeRateLimited, 50*time.Millisecond)
	m2.IncSnapshotsStored("meta")

	families, err := reg.Gather()
	if err != nil {
		t.Fatalf("reg.Gather: %v", err)
	}
	found := map[string]bool{}
	var okCount, rlCount, snapCount float64
	var durationCount uint64
	for _, f := range families {
		found[f.GetName()] = true
		switch f.GetName() {
		case "zenitcast_analytics_sync_total":
			for _, metric := range f.GetMetric() {
				labels := map[string]string{}
				for _, lp := range metric.GetLabel() {
					labels[lp.GetName()] = lp.GetValue()
				}
				if labels["platform"] == "meta" && labels["outcome"] == OutcomeOK {
					okCount = metric.GetCounter().GetValue()
				}
				if labels["platform"] == "meta" && labels["outcome"] == OutcomeRateLimited {
					rlCount = metric.GetCounter().GetValue()
				}
			}
		case "zenitcast_analytics_sync_duration_seconds":
			for _, metric := range f.GetMetric() {
				durationCount += metric.GetHistogram().GetSampleCount()
			}
		case "zenitcast_analytics_snapshots_stored_total":
			for _, metric := range f.GetMetric() {
				snapCount += metric.GetCounter().GetValue()
			}
		}
	}
	for _, name := range []string{
		"zenitcast_analytics_sync_total",
		"zenitcast_analytics_sync_duration_seconds",
		"zenitcast_analytics_snapshots_stored_total",
	} {
		if !found[name] {
			t.Errorf("missing expected metric family %q", name)
		}
	}
	if okCount != 1 || rlCount != 1 || snapCount != 1 || durationCount != 2 {
		t.Fatalf("metrics values: ok=%v rl=%v snaps=%v durationCount=%d, want 1/1/1/2",
			okCount, rlCount, snapCount, durationCount)
	}
}

func TestClassifySyncAndResolveErrors(t *testing.T) {
	if got := classifyResolveAccountError(publish.Permanent(publish.CodeAuth, "revoked", nil)); got != OutcomeAuthError {
		t.Fatalf("resolve auth = %q, want %q", got, OutcomeAuthError)
	}
	if got := classifyResolveAccountError(errors.New("token not found")); got != OutcomeMissingToken {
		t.Fatalf("resolve plain = %q, want %q", got, OutcomeMissingToken)
	}
	if got := classifyResolveAccountError(context.DeadlineExceeded); got != OutcomeTimeout {
		t.Fatalf("resolve timeout = %q, want %q", got, OutcomeTimeout)
	}

	cases := []struct {
		name    string
		err     error
		fctxErr error
		want    string
	}{
		{"rate_limited", publish.Transient(publish.CodeRateLimit, "429", nil), nil, OutcomeRateLimited},
		{"auth_error", publish.Permanent(publish.CodeAuth, "401", nil), nil, OutcomeAuthError},
		{"missing_token", publish.Permanent(publish.CodeInvalidAccount, "no token", nil), nil, OutcomeMissingToken},
		{"not_found", publish.Permanent(publish.CodeNotFound, "404", nil), nil, OutcomeNotFound},
		{"timeout_err", context.DeadlineExceeded, nil, OutcomeTimeout},
		{"timeout_ctx", errors.New("canceled"), context.DeadlineExceeded, OutcomeTimeout},
		{"generic_error", publish.Transient(publish.CodeServer, "500", nil), nil, OutcomeError},
	}
	for _, tc := range cases {
		if got := classifySyncError(tc.err, tc.fctxErr); got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestCollectorFailResilienceUnits(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	pubAt := now.Add(-time.Hour)
	c := &Collector{
		cfg: Config{
			Checkpoints: DefaultCheckpoints,
			Interval:    10 * time.Second, // intentionally < 60s
			MaxBackoff:  30 * time.Second,
		},
		pubs:     map[uuid.UUID]backoff{},
		accounts: map[accountKey]time.Time{},
	}

	// 1. Rate limit enforces >= 60s minimum floor even with 10s Interval and 5s RetryAfter.
	p1 := &domain.Publication{ID: uuid.New(), Platform: "meta", AccountID: uuid.New(), PublishedAt: &pubAt}
	k1 := accountKey{p1.Platform, p1.AccountID}
	c.fail(p1, k1, &publish.Error{Kind: publish.KindTransient, Code: publish.CodeRateLimit, RetryAfter: 5 * time.Second}, now)
	if got := c.accounts[k1].Sub(now); got < minRateLimitBackoff {
		t.Fatalf("rate-limit account backoff = %s, want >= %s", got, minRateLimitBackoff)
	}
	if got := c.pubs[p1.ID].until.Sub(now); got < minRateLimitBackoff {
		t.Fatalf("rate-limit pub backoff = %s, want >= %s", got, minRateLimitBackoff)
	}

	// 2. Rate limit respects later publish.RetryAt.
	p2 := &domain.Publication{ID: uuid.New(), Platform: "discord", AccountID: uuid.New(), PublishedAt: &pubAt}
	k2 := accountKey{p2.Platform, p2.AccountID}
	retryAt := now.Add(5 * time.Minute)
	c.fail(p2, k2, &publish.Error{Kind: publish.KindTransient, Code: publish.CodeRateLimit, RetryAt: retryAt}, now)
	if !c.accounts[k2].Equal(retryAt) {
		t.Fatalf("account backoff = %v, want RetryAt %v", c.accounts[k2], retryAt)
	}

	// 3. Deleted post (CodeNotFound) defers past the last checkpoint (30d + 24h after pubAt).
	p3 := &domain.Publication{ID: uuid.New(), Platform: "meta", AccountID: uuid.New(), PublishedAt: &pubAt}
	k3 := accountKey{p3.Platform, p3.AccountID}
	c.fail(p3, k3, publish.Permanent(publish.CodeNotFound, "deleted", nil), now)
	wantUntil := pubAt.Add(DefaultCheckpoints[len(DefaultCheckpoints)-1] + 24*time.Hour)
	if !c.pubs[p3.ID].until.Equal(wantUntil) {
		t.Fatalf("deleted post until = %v, want %v (past last checkpoint)", c.pubs[p3.ID].until, wantUntil)
	}

	// 4. Missing/invalid token during ResolveAccount blocks the whole account for authBackoff.
	p4 := &domain.Publication{ID: uuid.New(), Platform: "meta", AccountID: uuid.New(), PublishedAt: &pubAt}
	k4 := accountKey{p4.Platform, p4.AccountID}
	c.failAccountAuth(p4, k4, errors.New("missing token"), now)
	if got := c.accounts[k4].Sub(now); got < authBackoff {
		t.Fatalf("resolve-account backoff = %s, want >= %s", got, authBackoff)
	}
	if !c.blocked(uuid.New(), k4, now.Add(30*time.Minute)) {
		t.Fatal("expected sibling publication on same account to be blocked during authBackoff")
	}
}

func TestSyncConfigDefaults(t *testing.T) {
	cDefault := &Collector{}
	if got := cDefault.syncCooldown(); got != defaultSyncCooldown {
		t.Fatalf("default syncCooldown = %s, want %s", got, defaultSyncCooldown)
	}
	if got := cDefault.syncTimeout(); got != minSyncTimeout {
		t.Fatalf("default syncTimeout = %s, want %s", got, minSyncTimeout)
	}

	cCustom := &Collector{cfg: Config{SyncCooldown: 45 * time.Second, Timeout: 40 * time.Second}}
	if got := cCustom.syncCooldown(); got != 45*time.Second {
		t.Fatalf("custom syncCooldown = %s, want 45s", got)
	}
	if got := cCustom.syncTimeout(); got != 80*time.Second {
		t.Fatalf("custom syncTimeout = %s, want 80s", got)
	}
}

// --- DB-independent unit & -race tests for CollectMetrics & SyncNow --------

type memClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *memClock) Now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *memClock) Set(t time.Time) {
	c.mu.Lock()
	c.t = t
	c.mu.Unlock()
}

type memResolver struct{}

func (memResolver) ResolveAccount(_ context.Context, platform string, id *uuid.UUID) (publish.Account, error) {
	return publish.Account{ID: *id, Platform: platform}, nil
}

type memMetricsStore struct {
	mu        sync.Mutex
	pubs      []domain.Publication
	snaps     map[uuid.UUID][]domain.MetricSnapshot
	lastQuery store.MetricsQuery
	listErr   error
	insertErr error
}

func newMemMetricsStore(pubs ...domain.Publication) *memMetricsStore {
	return &memMetricsStore{
		pubs:  append([]domain.Publication(nil), pubs...),
		snaps: map[uuid.UUID][]domain.MetricSnapshot{},
	}
}

func (s *memMetricsStore) ListPublicationsForMetrics(_ context.Context, q store.MetricsQuery) ([]domain.Publication, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lastQuery = q
	if s.listErr != nil {
		return nil, s.listErr
	}
	var out []domain.Publication
	for _, p := range s.pubs {
		if p.Status != domain.PublicationPublished || p.ExternalPostID == "" || p.PublishedAt == nil {
			continue
		}
		if p.PublishedAt.Before(q.Since) {
			continue
		}
		if len(q.Platforms) > 0 && !slices.Contains(q.Platforms, p.Platform) {
			continue
		}
		if slices.Contains(q.ExcludePublications, p.ID) || slices.Contains(q.ExcludeAccounts, p.AccountID) {
			continue
		}
		if !q.IgnoreCheckpoints {
			var last *time.Time
			if list := s.snaps[p.ID]; len(list) > 0 {
				t := list[len(list)-1].FetchedAt
				last = &t
			}
			if _, due := DueCheckpoint(q.Checkpoints, *p.PublishedAt, last, q.Now); !due {
				continue
			}
		}
		out = append(out, p)
		if q.Limit > 0 && len(out) >= q.Limit {
			break
		}
	}
	return out, nil
}

func (s *memMetricsStore) LatestMetricSnapshot(_ context.Context, publicationID uuid.UUID) (*domain.MetricSnapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	list := s.snaps[publicationID]
	if len(list) == 0 {
		return nil, store.ErrNotFound
	}
	cp := list[len(list)-1]
	return &cp, nil
}

func (s *memMetricsStore) InsertMetricSnapshot(_ context.Context, x *domain.MetricSnapshot) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.insertErr != nil {
		return s.insertErr
	}
	cp := *x
	if cp.ID == uuid.Nil {
		cp.ID = uuid.New()
	}
	s.snaps[cp.PublicationID] = append(s.snaps[cp.PublicationID], cp)
	return nil
}

func (s *memMetricsStore) snapCount(pubID uuid.UUID) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.snaps[pubID])
}

type unitConn struct {
	*publishtest.Fake
	mu    sync.Mutex
	calls int
	fn    func(ctx context.Context, acc publish.Account, id string) (*publish.Metrics, error)
}

func newUnitConn(platform string, fn func(ctx context.Context, acc publish.Account, id string) (*publish.Metrics, error)) *unitConn {
	f := publishtest.New(platform)
	f.Caps.Metrics = true
	return &unitConn{Fake: f, fn: fn}
}

func (c *unitConn) FetchMetrics(ctx context.Context, acc publish.Account, id string) (*publish.Metrics, error) {
	c.mu.Lock()
	c.calls++
	c.mu.Unlock()
	return c.fn(ctx, acc, id)
}

func (c *unitConn) Calls() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.calls
}

type unitLogRecord struct {
	level slog.Level
	msg   string
}

type unitLogHandler struct {
	mu      *sync.Mutex
	records *[]unitLogRecord
}

func newUnitLogger() (*slog.Logger, func() []unitLogRecord) {
	mu := &sync.Mutex{}
	var recs []unitLogRecord
	return slog.New(&unitLogHandler{mu: mu, records: &recs}), func() []unitLogRecord {
		mu.Lock()
		defer mu.Unlock()
		return append([]unitLogRecord(nil), recs...)
	}
}

func (h *unitLogHandler) Enabled(context.Context, slog.Level) bool { return true }
func (h *unitLogHandler) Handle(_ context.Context, r slog.Record) error {
	h.mu.Lock()
	*h.records = append(*h.records, unitLogRecord{level: r.Level, msg: r.Message})
	h.mu.Unlock()
	return nil
}
func (h *unitLogHandler) WithAttrs([]slog.Attr) slog.Handler { return h }
func (h *unitLogHandler) WithGroup(string) slog.Handler      { return h }

func newUnitCollector(t *testing.T, ms metricsStore, conn publish.Connector, clock Clock, logger *slog.Logger, metrics *AnalyticsMetrics, cooldown time.Duration) *Collector {
	t.Helper()
	c, err := New(Config{
		Store:        &store.Store{},
		Registry:     publish.NewRegistry(conn),
		Accounts:     memResolver{},
		Clock:        clock,
		Logger:       logger,
		Metrics:      metrics,
		SyncCooldown: cooldown,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	c.mstore = ms
	return c
}

func unitPub(platform string, accID uuid.UUID, extID string, publishedAt time.Time) domain.Publication {
	if accID == uuid.Nil {
		accID = uuid.New()
	}
	ts := publishedAt.UTC()
	return domain.Publication{
		ID:             uuid.New(),
		Platform:       platform,
		AccountID:      accID,
		ExternalPostID: extID,
		Status:         domain.PublicationPublished,
		PublishedAt:    &ts,
	}
}

func TestCollectMetrics_CodeNotFoundLogsInfoAndReturnsNil(t *testing.T) {
	t.Parallel()
	published := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	pub := unitPub("x", uuid.Nil, "ext-404", published)
	ms := newMemMetricsStore(pub)

	conn := newUnitConn("x", func(context.Context, publish.Account, string) (*publish.Metrics, error) {
		return nil, publish.Permanent(publish.CodeNotFound, "deleted upstream", nil)
	})
	logger, logs := newUnitLogger()
	reg := prometheus.NewRegistry()
	metrics := NewMetrics(reg)
	clock := &memClock{t: published.Add(time.Hour)}
	c := newUnitCollector(t, ms, conn, clock, logger, metrics, 30*time.Second)

	stored, err := c.CollectMetrics(context.Background())
	if stored != 0 || err != nil {
		t.Fatalf("CollectMetrics on CodeNotFound = (%d, %v), want (0, nil)", stored, err)
	}
	if got := conn.Calls(); got != 1 {
		t.Fatalf("calls = %d, want 1", got)
	}

	var infoCount, warnCount int
	for _, r := range logs() {
		if r.level == slog.LevelInfo {
			infoCount++
		}
		if r.level >= slog.LevelWarn {
			warnCount++
		}
	}
	if infoCount != 1 || warnCount != 0 {
		t.Fatalf("logs: info=%d warn=%d, want info=1 warn=0 (%+v)", infoCount, warnCount, logs())
	}

	// Deferred past the last checkpoint: subsequent ticks do not call connector.
	clock.Set(published.Add(24 * time.Hour))
	if stored, err := c.CollectMetrics(context.Background()); stored != 0 || err != nil {
		t.Fatalf("follow-up CollectMetrics = (%d, %v), want (0, nil)", stored, err)
	}
	if got := conn.Calls(); got != 1 {
		t.Fatalf("calls after defer = %d, want 1", got)
	}
}

func TestSyncNow_BetweenCheckpointsAndCooldown(t *testing.T) {
	t.Parallel()
	t0 := time.Date(2026, 12, 10, 14, 0, 0, 0, time.UTC)
	pYoung := unitPub("meta", uuid.Nil, "ext-young", t0.Add(-10*time.Minute))
	pMid := unitPub("meta", uuid.Nil, "ext-mid", t0.Add(-2*time.Hour))
	ms := newMemMetricsStore(pYoung, pMid)
	oldLikes := int64(5)
	_ = ms.InsertMetricSnapshot(context.Background(), &domain.MetricSnapshot{
		PublicationID: pMid.ID,
		FetchedAt:     t0.Add(-time.Hour),
		Likes:         &oldLikes,
	})

	var returnErr atomic.Bool
	conn := newUnitConn("meta", func(context.Context, publish.Account, string) (*publish.Metrics, error) {
		if returnErr.Load() {
			return nil, publish.Transient(publish.CodeServer, "500", nil)
		}
		likes := int64(25)
		return &publish.Metrics{Likes: &likes}, nil
	})
	reg := prometheus.NewRegistry()
	metrics := NewMetrics(reg)
	clock := &memClock{t: t0}
	c := newUnitCollector(t, ms, conn, clock, slog.Default(), metrics, 0) // default 30s

	// Regular CollectMetrics does not fetch either post.
	if n, err := c.CollectMetrics(context.Background()); n != 0 || err != nil {
		t.Fatalf("CollectMetrics = (%d, %v), want (0, nil)", n, err)
	}

	// SyncNow bypasses checkpoints via IgnoreCheckpoints=true.
	res, err := c.SyncNow(context.Background())
	if err != nil {
		t.Fatalf("SyncNow: %v", err)
	}
	if !ms.lastQuery.IgnoreCheckpoints {
		t.Fatal("expected SyncNow to set MetricsQuery.IgnoreCheckpoints=true")
	}
	if res.Checked != 2 || res.Stored != 2 || res.Skipped != 0 || res.Errors != 0 || res.CooldownSeconds != 0 {
		t.Fatalf("SyncNow = %+v, want Checked=2 Stored=2 Skipped=0 Errors=0 Cooldown=0", res)
	}
	if !res.SyncedAt.Equal(t0) {
		t.Fatalf("SyncedAt = %v, want %v", res.SyncedAt, t0)
	}
	if ms.snapCount(pYoung.ID) != 1 || ms.snapCount(pMid.ID) != 2 {
		t.Fatalf("snap counts = (%d, %d), want (1, 2)", ms.snapCount(pYoung.ID), ms.snapCount(pMid.ID))
	}

	// Within 30s cooldown: returns CooldownSeconds without calling provider.
	clock.Set(t0.Add(12 * time.Second))
	cdRes, err := c.SyncNow(context.Background())
	if err != nil {
		t.Fatalf("cooldown SyncNow err: %v", err)
	}
	if cdRes.CooldownSeconds != 18 || !cdRes.SyncedAt.Equal(t0) || cdRes.Checked != 0 {
		t.Fatalf("cooldown res = %+v, want CooldownSeconds=18 SyncedAt=%v", cdRes, t0)
	}
	if got := conn.Calls(); got != 2 {
		t.Fatalf("calls during cooldown = %d, want 2", got)
	}

	// Sub-second remaining cooldown rounds up to 1s.
	clock.Set(t0.Add(29*time.Second + 750*time.Millisecond))
	cdRes2, err := c.SyncNow(context.Background())
	if err != nil || cdRes2.CooldownSeconds != 1 {
		t.Fatalf("sub-second cooldown res = (%+v, %v), want CooldownSeconds=1", cdRes2, err)
	}

	// After 30s, partial error sweep still updates lastSyncAt and triggers cooldown.
	t1 := t0.Add(30 * time.Second)
	clock.Set(t1)
	returnErr.Store(true)
	errRes, err := c.SyncNow(context.Background())
	if err != nil {
		t.Fatalf("partial-error SyncNow returned err=%v, want nil", err)
	}
	if errRes.Checked != 2 || errRes.Errors != 2 || errRes.Stored != 0 || !errRes.SyncedAt.Equal(t1) {
		t.Fatalf("partial-error SyncNow = %+v", errRes)
	}

	clock.Set(t1.Add(5 * time.Second))
	cdRes3, err := c.SyncNow(context.Background())
	if err != nil || cdRes3.CooldownSeconds != 25 || !cdRes3.SyncedAt.Equal(t1) {
		t.Fatalf("post-error cooldown = (%+v, %v), want CooldownSeconds=25 SyncedAt=%v", cdRes3, err, t1)
	}
}

func TestSyncNow_SingleflightCallerCancelAndPanicRecovery(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 10, 16, 0, 0, 0, time.UTC)
	pub := unitPub("meta", uuid.Nil, "ext-1", now.Add(-5*time.Minute))
	ms := newMemMetricsStore(pub)

	started := make(chan struct{})
	release := make(chan struct{})
	var startOnce sync.Once
	conn := newUnitConn("meta", func(ctx context.Context, _ publish.Account, _ string) (*publish.Metrics, error) {
		startOnce.Do(func() { close(started) })
		select {
		case <-release:
			likes := int64(55)
			return &publish.Metrics{Likes: &likes}, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	})
	clock := &memClock{t: now}
	c := newUnitCollector(t, ms, conn, clock, slog.Default(), nil, 30*time.Second)

	// Start leader with cancellable ctx.
	leaderCtx, cancelLeader := context.WithCancel(context.Background())
	leaderErrCh := make(chan error, 1)
	go func() {
		_, err := c.SyncNow(leaderCtx)
		leaderErrCh <- err
	}()

	<-started

	// Launch 5 followers that coalesce onto the single in-flight sweep.
	const followers = 5
	type out struct {
		res domain.InsightsSyncResult
		err error
	}
	resCh := make(chan out, followers)
	for range followers {
		go func() {
			r, err := c.SyncNow(context.Background())
			resCh <- out{res: r, err: err}
		}()
	}
	time.Sleep(15 * time.Millisecond)

	// Cancel leader mid-sweep; followers must still succeed via WithoutCancel.
	cancelLeader()
	if err := <-leaderErrCh; !errors.Is(err, context.Canceled) {
		t.Fatalf("leader err = %v, want context.Canceled", err)
	}

	close(release)
	for i := range followers {
		o := <-resCh
		if o.err != nil || o.res.Checked != 1 || o.res.Stored != 1 || o.res.Errors != 0 || o.res.CooldownSeconds != 0 {
			t.Fatalf("follower %d = (%+v, %v), want Checked=1 Stored=1", i, o.res, o.err)
		}
	}
	if got := conn.Calls(); got != 1 {
		t.Fatalf("singleflight calls = %d, want 1", got)
	}

	// Panic recovery cleans up syncInFlight so subsequent calls succeed.
	var panicked atomic.Bool
	panicConn := newUnitConn("meta", func(context.Context, publish.Account, string) (*publish.Metrics, error) {
		if panicked.CompareAndSwap(false, true) {
			panic("boom")
		}
		likes := int64(3)
		return &publish.Metrics{Likes: &likes}, nil
	})
	c2 := newUnitCollector(t, newMemMetricsStore(pub), panicConn, clock, slog.Default(), nil, 30*time.Second)
	if _, err := c2.SyncNow(context.Background()); err == nil {
		t.Fatal("expected error after panic recovery")
	}
	res2, err := c2.SyncNow(context.Background())
	if err != nil || res2.Stored != 1 {
		t.Fatalf("post-panic SyncNow = (%+v, %v), want Stored=1", res2, err)
	}
}

func TestSyncNow_RespectsRateLimitAuthNotFoundAndNilMetrics(t *testing.T) {
	t.Parallel()
	t0 := time.Date(2026, 12, 10, 17, 0, 0, 0, time.UTC)

	accRate := uuid.New()
	pRate1 := unitPub("meta", accRate, "rate-1", t0.Add(-20*time.Minute))
	pRate2 := unitPub("meta", accRate, "rate-2", t0.Add(-15*time.Minute))

	accAuth := uuid.New()
	pAuth1 := unitPub("meta", accAuth, "auth-1", t0.Add(-14*time.Minute))
	pAuth2 := unitPub("meta", accAuth, "auth-2", t0.Add(-13*time.Minute))

	p404 := unitPub("meta", uuid.Nil, "post-404", t0.Add(-12*time.Minute))
	pNil := unitPub("meta", uuid.Nil, "post-nil", t0.Add(-11*time.Minute))
	pOK := unitPub("meta", uuid.Nil, "post-ok", t0.Add(-10*time.Minute))

	ms := newMemMetricsStore(pRate1, pRate2, pAuth1, pAuth2, p404, pNil, pOK)

	var mu sync.Mutex
	seen := map[string]int{}
	conn := newUnitConn("meta", func(_ context.Context, _ publish.Account, id string) (*publish.Metrics, error) {
		mu.Lock()
		seen[id]++
		mu.Unlock()
		switch id {
		case "rate-1", "rate-2":
			return nil, &publish.Error{Kind: publish.KindTransient, Code: publish.CodeRateLimit, RetryAfter: 2 * time.Minute}
		case "auth-1", "auth-2":
			e := publish.Permanent(publish.CodeAuth, "unauthorized", nil)
			e.Status = http.StatusUnauthorized
			return nil, e
		case "post-404":
			return nil, publish.Permanent(publish.CodeNotFound, "deleted", nil)
		case "post-nil":
			return nil, nil
		default:
			likes := int64(8)
			return &publish.Metrics{Likes: &likes}, nil
		}
	})

	clock := &memClock{t: t0}
	c := newUnitCollector(t, ms, conn, clock, slog.Default(), nil, 30*time.Second)

	res1, err := c.SyncNow(context.Background())
	if err != nil {
		t.Fatalf("SyncNow #1: %v", err)
	}
	// Checked=7:
	// - rate-1: Error (blocks accRate), rate-2: Skipped
	// - auth-1: Error (blocks accAuth), auth-2: Skipped
	// - post-404: Skipped (CodeNotFound), post-nil: Skipped (nil metrics)
	// - post-ok: Stored
	if res1.Checked != 7 || res1.Stored != 1 || res1.Skipped != 4 || res1.Errors != 2 {
		t.Fatalf("SyncNow #1 = %+v, want Checked=7 Stored=1 Skipped=4 Errors=2", res1)
	}
	if seen["rate-1"] != 1 || seen["rate-2"] != 0 {
		t.Fatalf("rate-limited account calls: rate-1=%d rate-2=%d, want 1/0", seen["rate-1"], seen["rate-2"])
	}
	if seen["auth-1"] != 1 || seen["auth-2"] != 0 {
		t.Fatalf("auth-blocked account calls: auth-1=%d auth-2=%d, want 1/0", seen["auth-1"], seen["auth-2"])
	}

	// Advance 35s (past 30s SyncCooldown, still inside 2m rate-limit, 1h auth, 30d 404 defer):
	// Only post-ok is eligible and refreshed!
	clock.Set(t0.Add(35 * time.Second))
	res2, err := c.SyncNow(context.Background())
	if err != nil {
		t.Fatalf("SyncNow #2: %v", err)
	}
	if res2.Checked != 1 || res2.Stored != 1 || res2.Skipped != 0 || res2.Errors != 0 {
		t.Fatalf("SyncNow #2 = %+v, want Checked=1 Stored=1 Skipped=0 Errors=0", res2)
	}
	if seen["rate-1"] != 1 || seen["rate-2"] != 0 || seen["auth-1"] != 1 || seen["auth-2"] != 0 || seen["post-404"] != 1 || seen["post-ok"] != 2 {
		t.Fatalf("unexpected call counts after second sweep: %+v", seen)
	}
}

func TestSyncNow_ConcurrentWithCollectMetricsRace(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 10, 18, 0, 0, 0, time.UTC)
	pub := unitPub("meta", uuid.Nil, "ext-race", now.Add(-2*time.Hour))
	ms := newMemMetricsStore(pub)
	conn := newUnitConn("meta", func(context.Context, publish.Account, string) (*publish.Metrics, error) {
		likes := int64(13)
		return &publish.Metrics{Likes: &likes}, nil
	})
	clock := &memClock{t: now}
	c := newUnitCollector(t, ms, conn, clock, slog.Default(), NewMetrics(prometheus.NewRegistry()), time.Nanosecond)

	var wg sync.WaitGroup
	for i := range 8 {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			for j := range 5 {
				if idx%2 == 0 {
					if _, err := c.SyncNow(context.Background()); err != nil {
						t.Errorf("SyncNow %d/%d: %v", idx, j, err)
					}
				} else {
					if _, err := c.CollectMetrics(context.Background()); err != nil {
						t.Errorf("CollectMetrics %d/%d: %v", idx, j, err)
					}
				}
			}
		}(i)
	}
	wg.Wait()
}
