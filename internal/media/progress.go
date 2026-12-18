package media

import (
	"slices"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
)

const (
	maxTrackedAssets = 200
	maxEventsPerItem = 30
)

// progressTracker keeps a bounded in-memory ring of recent media generation
// activity and timestamped progress events so the UI can show live steps and
// logs without requiring an extra database migration.
type progressTracker struct {
	mu      sync.RWMutex
	entries map[uuid.UUID]*domain.MediaActivityEntry
	order   []uuid.UUID // oldest first, newest last
	now     func() time.Time
}

func newProgressTracker() *progressTracker {
	return &progressTracker{
		entries: make(map[uuid.UUID]*domain.MediaActivityEntry),
		now:     time.Now,
	}
}

func (p *progressTracker) Record(asset domain.MediaAsset, stage, level, message string, elapsed time.Duration, secrets ...string) {
	if p == nil || asset.ID == uuid.Nil {
		return
	}
	if level == "" {
		level = "info"
	}
	safeMsg := redactSecrets(message, secrets...)
	ts := p.now().UTC()
	var durMS int64
	if elapsed > 0 {
		durMS = elapsed.Milliseconds()
	}
	ev := domain.MediaProgressEvent{
		Timestamp:  ts,
		Stage:      stage,
		Level:      level,
		Message:    safeMsg,
		DurationMS: durMS,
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
	if asset.Provider != "" {
		entry.Provider = asset.Provider
	}
	if asset.Model != "" {
		entry.Model = asset.Model
	}
	if asset.Error != "" {
		entry.Error = redactSecrets(asset.Error, secrets...)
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
		limit = 30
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
