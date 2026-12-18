package media

import (
	"context"
	"slices"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
)

const (
	maxTrackedAssets = 200
	maxEventsPerItem = 30
	maxSubscribers   = 64
	subBufferSize    = 32
	defaultLogLimit  = 30
	maxFilteredLimit = 100
)

// ActivityFilter scopes activity log queries returned by RecentFiltered.
type ActivityFilter struct {
	DraftID *uuid.UUID
	Status  domain.MediaStatus
	Kind    domain.MediaKind
	Limit   int
}

// progressTracker keeps a bounded in-memory ring of recent media generation
// activity and timestamped progress events so the UI can show live steps and
// logs without requiring an extra database migration.
type progressTracker struct {
	mu        sync.RWMutex
	entries   map[uuid.UUID]*domain.MediaActivityEntry
	order     []uuid.UUID // oldest first, newest last
	subs      map[uint64]chan domain.MediaActivityEntry
	nextSubID uint64
	now       func() time.Time
}

func newProgressTracker() *progressTracker {
	return &progressTracker{
		entries: make(map[uuid.UUID]*domain.MediaActivityEntry),
		subs:    make(map[uint64]chan domain.MediaActivityEntry),
		now:     time.Now,
	}
}

func (p *progressTracker) Record(asset domain.MediaAsset, stage, level, message string, elapsed time.Duration, secrets ...string) {
	p.RecordWithProgress(asset, stage, level, message, elapsed, 0, 0, secrets...)
}

func (p *progressTracker) RecordWithProgress(asset domain.MediaAsset, stage, level, message string, elapsed time.Duration, progressPct, attempt int, secrets ...string) {
	if p == nil || asset.ID == uuid.Nil {
		return
	}
	if level == "" {
		level = "info"
	}
	if progressPct < 0 {
		progressPct = 0
	} else if progressPct > 100 {
		progressPct = 100
	}
	if attempt < 0 {
		attempt = 0
	}
	safeMsg := redactSecrets(message, secrets...)
	safeErr := ""
	if asset.Error != "" {
		safeErr = redactSecrets(asset.Error, secrets...)
	}
	ts := p.now().UTC()
	var durMS int64
	if elapsed > 0 {
		durMS = elapsed.Milliseconds()
	}
	ev := domain.MediaProgressEvent{
		Timestamp:   ts,
		Stage:       stage,
		Level:       level,
		Message:     safeMsg,
		DurationMS:  durMS,
		ProgressPct: progressPct,
		Attempt:     attempt,
	}

	p.mu.Lock()
	defer p.mu.Unlock()

	entry, ok := p.entries[asset.ID]
	if !ok {
		createdAt := asset.CreatedAt.UTC()
		if createdAt.IsZero() {
			createdAt = ts
		}
		entry = &domain.MediaActivityEntry{
			AssetID:   asset.ID,
			DraftID:   asset.DraftID,
			Kind:      asset.Kind,
			Source:    asset.Source,
			CreatedBy: asset.CreatedBy,
			CreatedAt: createdAt,
		}
		p.entries[asset.ID] = entry
		p.order = append(p.order, asset.ID)
	} else {
		p.moveToEndLocked(asset.ID)
	}

	if asset.Status != "" {
		entry.Status = asset.Status
	}
	if stage != "" {
		entry.Stage = stage
	}
	if progressPct > 0 {
		entry.ProgressPct = progressPct
	}
	if asset.Provider != "" {
		entry.Provider = asset.Provider
	}
	if asset.Model != "" {
		entry.Model = asset.Model
	}
	if safeErr != "" {
		entry.Error = safeErr
	} else if level == "error" {
		entry.Error = safeMsg
	} else if asset.Status == domain.MediaStatusReady {
		entry.Error = ""
	}
	if durMS > 0 {
		entry.DurationMS = durMS
	}
	entry.UpdatedAt = ts

	entry.Events = append(entry.Events, ev)
	if len(entry.Events) > maxEventsPerItem {
		entry.Events = append([]domain.MediaProgressEvent(nil), entry.Events[len(entry.Events)-maxEventsPerItem:]...)
	}

	for len(p.order) > maxTrackedAssets {
		evict := p.order[0]
		p.order = p.order[1:]
		delete(p.entries, evict)
	}

	// Non-blocking fan-out under lock prevents send-on-closed-channel races.
	for _, ch := range p.subs {
		snapshot := *entry
		snapshot.Events = slices.Clone(entry.Events)
		select {
		case ch <- snapshot:
		default:
			select {
			case <-ch:
			default:
			}
			select {
			case ch <- snapshot:
			default:
			}
		}
	}
}

func (p *progressTracker) moveToEndLocked(id uuid.UUID) {
	n := len(p.order)
	if n == 0 || p.order[n-1] == id {
		return
	}
	for i := n - 2; i >= 0; i-- {
		if p.order[i] == id {
			copy(p.order[i:], p.order[i+1:])
			p.order[n-1] = id
			return
		}
	}
	p.order = append(p.order, id)
}

func (p *progressTracker) Enrich(a *domain.MediaAsset) {
	if a == nil {
		return
	}
	if p != nil {
		p.mu.RLock()
		entry, ok := p.entries[a.ID]
		if ok {
			a.Stage = entry.Stage
			if entry.ProgressPct > 0 {
				a.ProgressPct = entry.ProgressPct
			}
			a.Events = slices.Clone(entry.Events)
		}
		p.mu.RUnlock()
		if ok {
			return
		}
	}
	if a.Stage == "" {
		a.Stage = defaultStageForStatus(a.Status)
	}
}

func (p *progressTracker) Recent(limit int) []domain.MediaActivityEntry {
	if limit <= 0 {
		limit = defaultLogLimit
	}
	if limit > maxTrackedAssets {
		limit = maxTrackedAssets
	}
	if p == nil {
		return []domain.MediaActivityEntry{}
	}
	p.mu.RLock()
	defer p.mu.RUnlock()

	out := make([]domain.MediaActivityEntry, 0, min(limit, len(p.order)))
	for i := len(p.order) - 1; i >= 0 && len(out) < limit; i-- {
		e, ok := p.entries[p.order[i]]
		if !ok {
			continue
		}
		cp := *e
		cp.Events = slices.Clone(e.Events)
		out = append(out, cp)
	}
	return out
}

// RecentFiltered returns tracked media activity entries matching f, newest first.
// Limit defaults to 30 and is clamped to 1..100.
func (p *progressTracker) RecentFiltered(f ActivityFilter) []domain.MediaActivityEntry {
	limit := f.Limit
	if limit <= 0 {
		limit = defaultLogLimit
	}
	if limit > maxFilteredLimit {
		limit = maxFilteredLimit
	}
	if p == nil {
		return []domain.MediaActivityEntry{}
	}
	p.mu.RLock()
	defer p.mu.RUnlock()

	out := make([]domain.MediaActivityEntry, 0, min(limit, len(p.order)))
	for i := len(p.order) - 1; i >= 0 && len(out) < limit; i-- {
		e, ok := p.entries[p.order[i]]
		if !ok {
			continue
		}
		if f.DraftID != nil && *f.DraftID != uuid.Nil && e.DraftID != *f.DraftID {
			continue
		}
		if f.Status != "" && e.Status != f.Status {
			continue
		}
		if f.Kind != "" && e.Kind != f.Kind {
			continue
		}
		cp := *e
		cp.Events = slices.Clone(e.Events)
		out = append(out, cp)
	}
	return out
}

// Subscribe registers a live activity stream subscriber. If the cap of 64
// concurrent subscribers is reached (or p is nil), it returns (nil, noop).
// Callers MUST check whether the returned channel is nil.
//
// The returned unsubscribe function is idempotent and closes the channel
// cleanly. Subscription is also cancelled automatically when ctx is done.
func (p *progressTracker) Subscribe(ctx context.Context) (<-chan domain.MediaActivityEntry, func()) {
	noop := func() {}
	if p == nil {
		return nil, noop
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		ch := make(chan domain.MediaActivityEntry)
		close(ch)
		return ch, noop
	}

	p.mu.Lock()
	if p.subs == nil {
		p.subs = make(map[uint64]chan domain.MediaActivityEntry)
	}
	if len(p.subs) >= maxSubscribers {
		p.mu.Unlock()
		return nil, noop
	}
	p.nextSubID++
	id := p.nextSubID
	ch := make(chan domain.MediaActivityEntry, subBufferSize)
	p.subs[id] = ch
	p.mu.Unlock()

	var once sync.Once
	remove := func() {
		once.Do(func() {
			p.mu.Lock()
			if existing, ok := p.subs[id]; ok {
				delete(p.subs, id)
				close(existing)
			}
			p.mu.Unlock()
		})
	}
	stopCtx := context.AfterFunc(ctx, remove)
	unsub := func() {
		stopCtx()
		remove()
	}
	return ch, unsub
}

func defaultStageForStatus(st domain.MediaStatus) string {
	switch st {
	case domain.MediaStatusQueued:
		return "queued"
	case domain.MediaStatusGenerating:
		return "generating"
	case domain.MediaStatusReady:
		return "ready"
	case domain.MediaStatusFailed:
		return "failed"
	default:
		return ""
	}
}
