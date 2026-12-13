package source

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/campaigns"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store"
)

// SyncEvent summarizes a completed poll of one source for Prometheus metrics
// and observability hooks.
type SyncEvent struct {
	SourceID     uuid.UUID
	SourceName   string
	SourceType   string
	Mode         string // "primary" or "fallback"
	Result       string // "ok" or "error"
	Status       domain.SyncHealthStatus
	UsedFallback bool
	Inserted     int
	Deduplicated int
	Duration     time.Duration
}

// IdeaGenerator enqueues an ideas job for a new source item.
// *pipeline.Service implements it.
type IdeaGenerator interface {
	GenerateIdeas(ctx context.Context, item domain.SourceItem) (*domain.LLMJob, error)
}

// AccessKeys returns the decrypted access key of a source ("" when none
// is set). The web Vault implements it.
type AccessKeys interface {
	SourceAccessKey(ctx context.Context, sourceID uuid.UUID) (string, error)
}

// Defaults of the poller.
const (
	DefaultTick        = 30 * time.Second
	DefaultLockTTL     = 5 * time.Minute
	DefaultPollTimeout = 2 * time.Minute
	maxErrorRunes      = 500
)

// PollerOptions configure a Poller.
type PollerOptions struct {
	// Store (required).
	Store *store.Store
	// Redis (required) holds the per-source poll lock
	// <Prefix>source:lock:<id>.
	Redis  redis.UniversalClient
	Prefix string
	// Registry (default DefaultRegistry()).
	Registry *Registry
	// Ideas (optional) is called for each new item of a source with
	// autoGenerateIdeas.
	Ideas IdeaGenerator
	// AccessKeys (optional) supplies the access keys of sources whose
	// plugin accepts one (AccessKeyPlugin).
	AccessKeys AccessKeys
	Logger     *slog.Logger
	// Tick is the interval in which due sources are looked up (default 30s).
	Tick time.Duration
	// LockTTL bounds the poll lock (default 5m).
	LockTTL time.Duration
	// PollTimeout bounds one poll (default 2m).
	PollTimeout time.Duration
	// Now (default time.Now).
	Now func() time.Time
	// OnSync (optional) is invoked after each completed source poll.
	OnSync func(SyncEvent)
}

// Poller polls due sources and stores new items.
type Poller struct {
	opts      PollerOptions
	st        *store.Store
	log       *slog.Logger
	mu        sync.RWMutex
	observers []func(SyncEvent)
	health    map[uuid.UUID]domain.SourceSyncHealth
}

// NewPoller validates the options.
func NewPoller(opts PollerOptions) (*Poller, error) {
	if opts.Store == nil || opts.Redis == nil {
		return nil, errors.New("source: Store and Redis are required")
	}
	if opts.Registry == nil {
		opts.Registry = DefaultRegistry()
	}
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	if opts.Tick <= 0 {
		opts.Tick = DefaultTick
	}
	if opts.LockTTL <= 0 {
		opts.LockTTL = DefaultLockTTL
	}
	if opts.PollTimeout <= 0 {
		opts.PollTimeout = DefaultPollTimeout
	}
	if opts.PollTimeout > opts.LockTTL {
		opts.PollTimeout = opts.LockTTL
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	p := &Poller{
		opts:   opts,
		st:     opts.Store,
		log:    opts.Logger.With("component", "source"),
		health: map[uuid.UUID]domain.SourceSyncHealth{},
	}
	if opts.OnSync != nil {
		p.observers = append(p.observers, opts.OnSync)
	}
	return p, nil
}

// AddSyncObserver registers a callback invoked after every completed poll.
// Safe for concurrent use.
func (p *Poller) AddSyncObserver(fn func(SyncEvent)) {
	if fn == nil {
		return
	}
	p.mu.Lock()
	p.observers = append(p.observers, fn)
	p.mu.Unlock()
}

// SyncHealth returns the latest in-memory sync health recorded by this poller
// for sourceID. Safe for concurrent use.
func (p *Poller) SyncHealth(sourceID uuid.UUID) (domain.SourceSyncHealth, bool) {
	p.mu.RLock()
	h, ok := p.health[sourceID]
	p.mu.RUnlock()
	return h, ok
}

// Registry returns the plugin registry.
func (p *Poller) Registry() *Registry { return p.opts.Registry }

// LockKey returns the Redis key of a source's poll lock.
func (p *Poller) LockKey(sourceID uuid.UUID) string {
	return p.opts.Prefix + "source:lock:" + sourceID.String()
}

// Run polls due sources every Tick until ctx is done. It returns nil on
// cancellation. Safe to run on several instances: the Redis lock ensures a
// source is polled by one instance at a time.
func (p *Poller) Run(ctx context.Context) error {
	t := time.NewTicker(p.opts.Tick)
	defer t.Stop()
	for {
		if _, err := p.PollDue(ctx); err != nil && ctx.Err() == nil {
			p.log.Warn("poll due sources", "err", err)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
		}
	}
}

// PollDue polls every due source once and returns the number of new items.
func (p *Poller) PollDue(ctx context.Context) (int, error) {
	due, err := p.st.ListDueSources(ctx, p.opts.Now())
	if err != nil {
		return 0, err
	}
	total := 0
	for _, src := range due {
		if ctx.Err() != nil {
			return total, ctx.Err()
		}
		n, err := p.poll(ctx, src)
		switch {
		case errors.Is(err, ErrPollInProgress):
		case err != nil:
			p.log.Warn("poll source", "source", src.ID, "type", src.Type, "err", err)
		}
		total += n
	}
	return total, nil
}

// PollNow polls one source immediately (also when disabled) and returns
// the number of new items. It returns store.ErrNotFound for an unknown
// source and ErrPollInProgress while another poll of the source runs.
// Fetch errors are stored in source.last_error and returned.
func (p *Poller) PollNow(ctx context.Context, sourceID uuid.UUID) (int, error) {
	src, err := p.st.GetSource(ctx, sourceID)
	if err != nil {
		return 0, err
	}
	return p.poll(ctx, *src)
}

func (p *Poller) poll(ctx context.Context, src domain.Source) (int, error) {
	release, ok, err := p.lock(ctx, src.ID)
	if err != nil {
		return 0, err
	}
	if !ok {
		return 0, ErrPollInProgress
	}
	defer release()

	// Re-read under the lock so the cursor is current.
	if cur, err := p.st.GetSource(ctx, src.ID); err == nil {
		src = *cur
	} else {
		return 0, err
	}

	pctx, cancel := context.WithTimeout(ctx, p.opts.PollTimeout)
	defer cancel()
	wallStart := time.Now()
	res, fetchErr := p.fetch(pctx, src)
	newItems, cursor := res.Items, res.Cursor
	now := p.opts.Now()

	if fetchErr == nil && res.Context != nil {
		if err := p.st.ReplaceSourceContext(ctx, src.ID, res.Context, now); err != nil {
			fetchErr = err
			newItems, cursor = nil, nil
		}
	}
	if fetchErr == nil && res.ContextUnchanged {
		// Confirm the stored snapshot so its age shows the last successful
		// poll, not the last change.
		if c, err := p.st.GetSourceContext(ctx, src.ID); err == nil {
			if err := p.st.ReplaceSourceContext(ctx, src.ID, c.Entries, now); err != nil {
				fetchErr = err
			}
		} else if !errors.Is(err, store.ErrNotFound) {
			fetchErr = err
		}
	}

	n := 0
	deduplicated := res.Deduplicated
	var created []domain.SourceItem
	for _, it := range newItems {
		item, inserted, err := p.store(ctx, src, it)
		if err != nil {
			fetchErr = err
			cursor = nil // keep the old cursor so the items are fetched again
			break
		}
		if inserted {
			n++
			created = append(created, item)
		} else {
			deduplicated++
		}
	}

	if fetchErr == nil && len(created) > 0 {
		p.suggestCampaigns(ctx, src, created)
	}

	// Stored items are known from now on and never enqueued again, so
	// their ideas are enqueued even on shutdown.
	defer p.enqueueIdeas(context.WithoutCancel(ctx), src, created)

	lastErr := ""
	if fetchErr != nil {
		if ctx.Err() != nil {
			return n, ctx.Err()
		}
		lastErr = errorText(fetchErr)
		// last_error is UI text; the log keeps the full error.
		p.log.Warn("source poll failed", "source", src.ID, "type", src.Type, "err", fetchErr)
		cursor = nil
	} else if res.UsedFallback {
		p.log.Warn("source poll used fallback RSS", "source", src.ID, "type", src.Type, "primaryError", res.PrimaryError)
	}
	if err := p.st.UpdateSourcePollResult(ctx, src.ID, cursor, now, lastErr); err != nil {
		return n, err
	}
	dur := time.Since(wallStart)
	p.recordSyncHealth(ctx, src, fetchErr == nil, res.UsedFallback, res.PrimaryError, lastErr, n, deduplicated, dur, now)
	if n > 0 {
		p.log.Info("new source items", "source", src.ID, "count", n)
	}
	return n, fetchErr
}

func (p *Poller) suggestCampaigns(ctx context.Context, src domain.Source, created []domain.SourceItem) {
	if src.Type != TypeContext || !contextAutoSuggestEnabled(src.Config) {
		return
	}
	for _, item := range created {
		sug, ok := campaigns.SuggestFromItem(item)
		if !ok {
			continue
		}
		if _, err := p.st.InsertCampaignSuggestion(ctx, sug); err != nil {
			p.log.Warn("insert campaign suggestion", "source", src.ID, "item", item.ID, "err", err)
		}
	}
}

func contextAutoSuggestEnabled(raw json.RawMessage) bool {
	var cfg ContextFeedConfig
	if len(raw) == 0 || json.Unmarshal(raw, &cfg) != nil {
		return true
	}
	return cfg.AutoSuggestEnabled()
}

func (p *Poller) recordSyncHealth(ctx context.Context, src domain.Source, success, usedFallback bool, primaryErr, lastErr string, inserted, deduplicated int, dur time.Duration, at time.Time) {
	durMs := dur.Milliseconds()
	if durMs < 0 {
		durMs = 0
	}
	errMsg := primaryErr
	if !success {
		errMsg = lastErr
	}
	h, err := p.st.RecordSourceSyncHealth(ctx, store.SourceSyncHealthUpdate{
		SourceID:     src.ID,
		Success:      success,
		UsedFallback: usedFallback,
		Deduplicated: deduplicated,
		DurationMs:   durMs,
		PrimaryError: errMsg,
		At:           at,
	})
	if err != nil {
		p.log.Warn("record source sync health", "source", src.ID, "err", err)
	}

	status := domain.SyncHealthHealthy
	mode := "primary"
	result := "ok"
	if !success {
		status = domain.SyncHealthError
		result = "error"
	} else if usedFallback {
		status = domain.SyncHealthDegraded
		mode = "fallback"
	}

	p.mu.Lock()
	if h != nil {
		p.health[src.ID] = *h
	} else {
		cur := p.health[src.ID]
		cur.SourceID = src.ID
		cur.Status = status
		cur.UsingFallback = success && usedFallback
		cur.TotalSyncs++
		cur.TotalDeduplicated += deduplicated
		d := durMs
		cur.LastDurationMs = &d
		if !success {
			cur.ConsecutiveFailures++
			cur.TotalErrors++
		} else {
			cur.ConsecutiveFailures = 0
			t := at
			cur.LastSuccessAt = &t
			if usedFallback {
				cur.TotalFallbackSyncs++
				fb := at
				cur.LastFallbackAt = &fb
			}
		}
		p.health[src.ID] = cur
	}
	observers := make([]func(SyncEvent), len(p.observers))
	copy(observers, p.observers)
	p.mu.Unlock()

	ev := SyncEvent{
		SourceID:     src.ID,
		SourceName:   src.Name,
		SourceType:   src.Type,
		Mode:         mode,
		Result:       result,
		Status:       status,
		UsedFallback: success && usedFallback,
		Inserted:     inserted,
		Deduplicated: deduplicated,
		Duration:     dur,
	}
	for _, obs := range observers {
		obs(ev)
	}
}

func (p *Poller) enqueueIdeas(ctx context.Context, src domain.Source, created []domain.SourceItem) {
	if !src.AutoGenerateIdeas || p.opts.Ideas == nil {
		return
	}
	for _, item := range created {
		if _, err := p.opts.Ideas.GenerateIdeas(ctx, item); err != nil {
			p.log.Warn("enqueue ideas job", "source", src.ID, "item", item.ID, "err", err)
		}
	}
}

// errAccessKey is the UI-safe error when the access key cannot be read.
var errAccessKey = &FetchError{Message: "Der Zugangsschlüssel der Quelle konnte nicht gelesen werden."}

func (p *Poller) fetch(ctx context.Context, src domain.Source) (res FetchResult, err error) {
	plugin, ok := p.opts.Registry.Get(src.Type)
	if !ok {
		return FetchResult{}, fmt.Errorf("%w %q", ErrUnknownType, src.Type)
	}
	defer func() {
		if r := recover(); r != nil {
			res, err = FetchResult{}, fmt.Errorf("source: plugin %s panicked: %v", src.Type, r)
		}
	}()
	rf, ok := plugin.(RequestFetcher)
	if !ok {
		items, cursor, err := plugin.Fetch(ctx, src.Config, src.Cursor)
		return FetchResult{Items: items, Cursor: cursor}, err
	}
	req := FetchRequest{Config: src.Config, Cursor: src.Cursor}
	if _, ok := plugin.(AccessKeyPlugin); ok && p.opts.AccessKeys != nil {
		key, err := p.opts.AccessKeys.SourceAccessKey(ctx, src.ID)
		if err != nil {
			p.log.Warn("read source access key", "source", src.ID, "err", err)
			return FetchResult{}, errAccessKey
		}
		req.AccessKey = key
	}
	return rf.FetchRequest(ctx, req)
}

// store deduplicates by content fingerprint (across sources), by
// (source, external id), and for context feeds (including RSS fallback) also
// by normalized content hash so switching between JSON-v1 and RSS-2.0 never
// stores the same item twice. Within a source the external id decides, except
// for feed items (rss, changelog feeds, context feeds): a feed that changes its
// GUIDs (e.g. from http to https or JSON id to RSS guid) must not repeat its
// items, so their fingerprint (also in the form earlier versions stored) counts
// within the source too. A fingerprint of a title without URL is too weak to
// drop an item of another source.
func (p *Poller) store(ctx context.Context, src domain.Source, it ItemDraft) (domain.SourceItem, bool, error) {
	if it.ExternalID == "" {
		it.ExternalID = "fp:" + Fingerprint(it.Title, it.URL, it.Content)
	}
	fp := Fingerprint(it.Title, it.URL, it.Content)
	ch := ContentHash(it.Title, it.Content)
	if feedSource(src) {
		if strings.TrimSpace(it.URL) != "" {
			fps := append([]string{fp}, legacyFingerprints(it.Title, it.URL, it.Content)...)
			exists, err := p.st.SourceItemFingerprintExistsAny(ctx, fps...)
			if err != nil {
				return domain.SourceItem{}, false, err
			}
			if exists {
				return domain.SourceItem{}, false, nil
			}
		} else if src.Type == TypeContext && strings.TrimSpace(it.Title) != "" {
			exists, err := p.st.SourceItemFingerprintExistsInSource(ctx, src.ID, fp)
			if err != nil {
				return domain.SourceItem{}, false, err
			}
			if exists {
				return domain.SourceItem{}, false, nil
			}
		}
		if src.Type == TypeContext && ch != "" {
			exists, err := p.st.SourceItemContentHashExists(ctx, src.ID, ch)
			if err != nil {
				return domain.SourceItem{}, false, err
			}
			if exists {
				return domain.SourceItem{}, false, nil
			}
		}
	} else if strings.TrimSpace(it.URL) != "" || strings.TrimSpace(it.Title) == "" {
		exists, err := p.st.SourceItemFingerprintExists(ctx, fp, src.ID)
		if err != nil {
			return domain.SourceItem{}, false, err
		}
		if exists {
			return domain.SourceItem{}, false, nil
		}
	}
	item := domain.SourceItem{
		SourceID:    src.ID,
		ExternalID:  it.ExternalID,
		Title:       it.Title,
		URL:         it.URL,
		Summary:     it.Summary,
		Content:     it.Content,
		PublishedAt: it.PublishedAt,
		Fingerprint: fp,
		ContentHash: ch,
		Raw:         it.Raw,
	}
	inserted, err := p.st.InsertSourceItem(ctx, &item)
	if err != nil {
		return domain.SourceItem{}, false, err
	}
	return item, inserted, nil
}

// feedSource reports whether src is a feed: an rss source, a context feed
// (JSON-v1 with optional RSS-2.0 fallback) or a changelog source in feed mode.
func feedSource(src domain.Source) bool {
	switch src.Type {
	case TypeRSS, TypeContext:
		return true
	case TypeChangelog:
		var cfg ChangelogConfig
		_ = json.Unmarshal(src.Config, &cfg)
		return cfg.Mode == "" || cfg.Mode == ChangelogModeFeed
	}
	return false
}

var unlockScript = redis.NewScript(`
if redis.call("GET", KEYS[1]) == ARGV[1] then
  return redis.call("DEL", KEYS[1])
end
return 0`)

func (p *Poller) lock(ctx context.Context, id uuid.UUID) (release func(), ok bool, err error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return nil, false, err
	}
	token := hex.EncodeToString(b[:])
	key := p.LockKey(id)
	ok, err = p.opts.Redis.SetNX(ctx, key, token, p.opts.LockTTL).Result()
	if err != nil || !ok {
		return nil, false, err
	}
	return func() {
		rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if err := unlockScript.Run(rctx, p.opts.Redis, []string{key}, token).Err(); err != nil {
			p.log.Warn("release source lock", "source", id, "err", err)
		}
	}, true, nil
}

// internalErrorText is the last_error of failures that are not meant for
// the UI (database errors, plugin panics, …); the details are logged.
const internalErrorText = "Der Abruf ist wegen eines internen Fehlers fehlgeschlagen. Details stehen im Server-Log."

// errorText returns a UI-safe German error text for last_error.
func errorText(err error) string {
	var msg string
	switch fe, ok := IsFetchError(err); {
	case ok:
		msg = fe.Message
	case errors.Is(err, ErrInvalidConfig):
		msg = "Die Konfiguration der Quelle ist ungültig: " + err.Error()
	case errors.Is(err, ErrUnknownType):
		msg = "Unbekannter Quellentyp."
	case errors.Is(err, context.DeadlineExceeded):
		msg = "Der Abruf hat zu lange gedauert."
	default:
		msg = internalErrorText
	}
	return Truncate(msg, maxErrorRunes)
}
