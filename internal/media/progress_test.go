package media

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
)

func TestProgressTrackerRecordEnrichAndRedact(t *testing.T) {
	tr := newProgressTracker()
	asset := domain.MediaAsset{
		ID:       uuid.New(),
		DraftID:  uuid.New(),
		Kind:     domain.MediaKindImage,
		Status:   domain.MediaStatusQueued,
		Source:   domain.MediaSourceAI,
		Provider: "gemini",
		Model:    "gemini-2.5-flash-image",
	}

	tr.Record(asset, "queued", "info", "In Warteschlange", 0)
	asset.Status = domain.MediaStatusGenerating
	tr.Record(asset, "generating", "info", "Token sk-super-secret-value verwendet", 1500*time.Millisecond, "sk-super-secret-value")

	got := asset
	tr.Enrich(&got)
	if got.Stage != "generating" {
		t.Fatalf("Stage = %q, want generating", got.Stage)
	}
	if len(got.Events) != 2 {
		t.Fatalf("len(Events) = %d, want 2", len(got.Events))
	}
	if strings.Contains(got.Events[1].Message, "sk-super-secret-value") {
		t.Fatalf("event message leaked secret: %q", got.Events[1].Message)
	}
	if got.Events[1].DurationMS != 1500 {
		t.Fatalf("DurationMS = %d, want 1500", got.Events[1].DurationMS)
	}

	// Defensive copy check.
	got.Events[0].Message = "mutated"
	recent := tr.Recent(10)
	if len(recent) != 1 || recent[0].Events[0].Message != "In Warteschlange" {
		t.Fatalf("expected defensive copy in Recent(), got %+v", recent)
	}
}

func TestProgressTrackerBoundsAndFallbackStage(t *testing.T) {
	tr := newProgressTracker()
	unknown := domain.MediaAsset{ID: uuid.New(), Status: domain.MediaStatusReady}
	tr.Enrich(&unknown)
	if unknown.Stage != "ready" {
		t.Fatalf("fallback Stage = %q, want ready", unknown.Stage)
	}

	a := domain.MediaAsset{ID: uuid.New(), DraftID: uuid.New(), Kind: domain.MediaKindVideo, Status: domain.MediaStatusGenerating}
	for i := 0; i < maxEventsPerItem+10; i++ {
		tr.Record(a, "generating", "info", "tick", time.Duration(i)*time.Millisecond)
	}
	tr.Enrich(&a)
	if len(a.Events) != maxEventsPerItem {
		t.Fatalf("events not bounded: got %d, want %d", len(a.Events), maxEventsPerItem)
	}

	for i := 0; i < maxTrackedAssets+10; i++ {
		tr.Record(domain.MediaAsset{ID: uuid.New(), DraftID: uuid.New(), Kind: domain.MediaKindImage, Status: domain.MediaStatusReady}, "ready", "info", "ok", 0)
	}
	if got := len(tr.Recent(maxTrackedAssets + 50)); got != maxTrackedAssets {
		t.Fatalf("tracked assets not bounded: got %d, want %d", got, maxTrackedAssets)
	}
}

func TestProgressTrackerRecordWithProgressAndRedact(t *testing.T) {
	tr := newProgressTracker()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	ch, unsub := tr.Subscribe(ctx)
	if ch == nil {
		t.Fatal("expected non-nil subscription channel")
	}
	defer unsub()

	asset := domain.MediaAsset{
		ID:       uuid.New(),
		DraftID:  uuid.New(),
		Kind:     domain.MediaKindImage,
		Status:   domain.MediaStatusGenerating,
		Source:   domain.MediaSourceAI,
		Provider: "gemini",
		Model:    "gemini-2.5-flash-image",
	}

	// Negative progress & attempt clamped to 0.
	tr.RecordWithProgress(asset, "queued", "info", "init", 10*time.Millisecond, -15, -3)
	// Valid mid-progress & attempt.
	tr.RecordWithProgress(asset, "generating", "info", "step with sk-live-secret-123", 250*time.Millisecond, 42, 2, "sk-live-secret-123")
	// Plain Record must not regress entry.ProgressPct.
	tr.Record(asset, "generating", "info", "note", 300*time.Millisecond)
	// Progress > 100 clamped to 100, and asset.Error redacted before fan-out.
	asset.Status = domain.MediaStatusFailed
	asset.Error = "upstream rejected key=sk-err-secret-456"
	tr.RecordWithProgress(asset, "failed", "error", "boom sk-msg-secret-789", 500*time.Millisecond, 150, 3, "sk-err-secret-456", "sk-msg-secret-789")

	var gotSub []domain.MediaActivityEntry
	for i := 0; i < 4; i++ {
		select {
		case e, ok := <-ch:
			if !ok {
				t.Fatalf("channel closed prematurely at event %d", i)
			}
			gotSub = append(gotSub, e)
		case <-time.After(time.Second):
			t.Fatalf("timed out waiting for event %d", i)
		}
	}

	if gotSub[0].ProgressPct != 0 || gotSub[0].Events[0].ProgressPct != 0 || gotSub[0].Events[0].Attempt != 0 {
		t.Fatalf("expected negative values clamped to 0, got entry=%d ev=%+v", gotSub[0].ProgressPct, gotSub[0].Events[0])
	}
	if gotSub[1].ProgressPct != 42 || gotSub[1].Events[1].ProgressPct != 42 || gotSub[1].Events[1].Attempt != 2 {
		t.Fatalf("expected progress=42 attempt=2, got entry=%d ev=%+v", gotSub[1].ProgressPct, gotSub[1].Events[1])
	}
	if strings.Contains(gotSub[1].Events[1].Message, "sk-live-secret-123") {
		t.Fatalf("subscriber event leaked message secret: %q", gotSub[1].Events[1].Message)
	}
	if gotSub[2].ProgressPct != 42 {
		t.Fatalf("plain Record regressed ProgressPct: got %d, want 42", gotSub[2].ProgressPct)
	}
	if gotSub[3].ProgressPct != 100 || gotSub[3].Events[3].ProgressPct != 100 || gotSub[3].Events[3].Attempt != 3 {
		t.Fatalf("expected progress clamped to 100 attempt=3, got entry=%d ev=%+v", gotSub[3].ProgressPct, gotSub[3].Events[3])
	}
	if strings.Contains(gotSub[3].Error, "sk-err-secret-456") {
		t.Fatalf("subscriber entry leaked error secret: %q", gotSub[3].Error)
	}
	if strings.Contains(gotSub[3].Events[3].Message, "sk-msg-secret-789") {
		t.Fatalf("subscriber entry leaked failure message secret: %q", gotSub[3].Events[3].Message)
	}

	enriched := asset
	tr.Enrich(&enriched)
	if enriched.ProgressPct != 100 || len(enriched.Events) != 4 {
		t.Fatalf("Enrich mismatch: progress=%d len(events)=%d", enriched.ProgressPct, len(enriched.Events))
	}
	if strings.Contains(enriched.Events[1].Message, "sk-live-secret-123") {
		t.Fatalf("stored event leaked message secret: %q", enriched.Events[1].Message)
	}
}

func TestProgressTrackerRecentFiltered(t *testing.T) {
	var nilTracker *progressTracker
	if got := nilTracker.RecentFiltered(ActivityFilter{}); len(got) != 0 {
		t.Fatalf("nil tracker RecentFiltered = %+v, want empty", got)
	}

	tr := newProgressTracker()
	draftA := uuid.New()
	draftB := uuid.New()
	a1 := domain.MediaAsset{ID: uuid.New(), DraftID: draftA, Kind: domain.MediaKindImage, Status: domain.MediaStatusReady}
	a2 := domain.MediaAsset{ID: uuid.New(), DraftID: draftA, Kind: domain.MediaKindVideo, Status: domain.MediaStatusFailed}
	a3 := domain.MediaAsset{ID: uuid.New(), DraftID: draftB, Kind: domain.MediaKindImage, Status: domain.MediaStatusReady}
	a4 := domain.MediaAsset{ID: uuid.New(), DraftID: draftA, Kind: domain.MediaKindImage, Status: domain.MediaStatusGenerating}

	tr.RecordWithProgress(a1, "ready", "info", "a1", 0, 100, 1)
	tr.RecordWithProgress(a2, "failed", "error", "a2", 0, 50, 1)
	tr.RecordWithProgress(a3, "ready", "info", "a3", 0, 100, 1)
	tr.RecordWithProgress(a4, "generating", "info", "a4", 0, 25, 1)

	// Filter by DraftID (newest-first: a4, a2, a1).
	byDraft := tr.RecentFiltered(ActivityFilter{DraftID: &draftA})
	if len(byDraft) != 3 || byDraft[0].AssetID != a4.ID || byDraft[1].AssetID != a2.ID || byDraft[2].AssetID != a1.ID {
		t.Fatalf("DraftID filter mismatch: %+v", byDraft)
	}

	// Filter by Status.
	byStatus := tr.RecentFiltered(ActivityFilter{Status: domain.MediaStatusReady})
	if len(byStatus) != 2 || byStatus[0].AssetID != a3.ID || byStatus[1].AssetID != a1.ID {
		t.Fatalf("Status filter mismatch: %+v", byStatus)
	}

	// Filter by Kind.
	byKind := tr.RecentFiltered(ActivityFilter{Kind: domain.MediaKindVideo})
	if len(byKind) != 1 || byKind[0].AssetID != a2.ID {
		t.Fatalf("Kind filter mismatch: %+v", byKind)
	}

	// Combined filters.
	combo := tr.RecentFiltered(ActivityFilter{DraftID: &draftA, Status: domain.MediaStatusReady, Kind: domain.MediaKindImage})
	if len(combo) != 1 || combo[0].AssetID != a1.ID {
		t.Fatalf("combined filter mismatch: %+v", combo)
	}

	// Limit clamping: <=0 defaults to 30, >100 clamps to 100, explicit small limit respected.
	for i := 0; i < 120; i++ {
		tr.RecordWithProgress(domain.MediaAsset{ID: uuid.New(), DraftID: draftB, Kind: domain.MediaKindAudio, Status: domain.MediaStatusReady}, "ready", "info", "bulk", 0, 100, 1)
	}
	if got := len(tr.RecentFiltered(ActivityFilter{Limit: 0})); got != 30 {
		t.Fatalf("default Limit got %d, want 30", got)
	}
	if got := len(tr.RecentFiltered(ActivityFilter{Limit: -5})); got != 30 {
		t.Fatalf("negative Limit got %d, want 30", got)
	}
	if got := len(tr.RecentFiltered(ActivityFilter{Limit: 500})); got != 100 {
		t.Fatalf("clamped Limit got %d, want 100", got)
	}
	if got := len(tr.RecentFiltered(ActivityFilter{Limit: 7})); got != 7 {
		t.Fatalf("explicit Limit got %d, want 7", got)
	}
}

func TestProgressTrackerSubscribeLifecycleAndCap(t *testing.T) {
	var nilTracker *progressTracker
	if ch, unsub := nilTracker.Subscribe(context.Background()); ch != nil {
		unsub()
		t.Fatal("expected nil channel from nil tracker")
	}

	tr := newProgressTracker()

	// Pre-cancelled context returns closed channel without consuming a slot.
	preCtx, preCancel := context.WithCancel(context.Background())
	preCancel()
	preCh, preUnsub := tr.Subscribe(preCtx)
	if preCh == nil {
		t.Fatal("expected closed non-nil channel for pre-cancelled ctx")
	}
	if _, ok := <-preCh; ok {
		t.Fatal("expected pre-cancelled channel to be closed immediately")
	}
	preUnsub()

	// Subscriber cap: 64 succeed, 65th returns nil.
	subs := make([]struct {
		ch    <-chan domain.MediaActivityEntry
		unsub func()
	}, 0, maxSubscribers)
	for i := 0; i < maxSubscribers; i++ {
		ch, unsub := tr.Subscribe(context.Background())
		if ch == nil {
			t.Fatalf("subscriber %d unexpectedly hit cap", i+1)
		}
		subs = append(subs, struct {
			ch    <-chan domain.MediaActivityEntry
			unsub func()
		}{ch: ch, unsub: unsub})
	}
	if ch65, unsub65 := tr.Subscribe(context.Background()); ch65 != nil {
		unsub65()
		t.Fatal("expected 65th subscriber to return nil channel")
	}

	// Idempotent unsubscribe frees a slot so a new subscriber succeeds.
	subs[0].unsub()
	subs[0].unsub()
	if _, ok := <-subs[0].ch; ok {
		t.Fatal("expected unsubscribed channel to be closed")
	}
	ctxCancel, cancel := context.WithCancel(context.Background())
	chNew, unsubNew := tr.Subscribe(ctxCancel)
	if chNew == nil {
		t.Fatal("expected new subscriber after freeing a slot")
	}

	// Verify context cancellation closes chNew automatically.
	cancel()
	select {
	case _, ok := <-chNew:
		if ok {
			t.Fatal("expected channel to be closed on ctx cancel")
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for ctx-cancelled subscription to close")
	}
	unsubNew()

	// Clean up remaining subscribers.
	for i := 1; i < len(subs); i++ {
		subs[i].unsub()
	}

	// Slow subscriber drop-oldest behavior.
	slowCh, slowUnsub := tr.Subscribe(context.Background())
	defer slowUnsub()
	asset := domain.MediaAsset{ID: uuid.New(), DraftID: uuid.New(), Kind: domain.MediaKindImage, Status: domain.MediaStatusGenerating}
	total := subBufferSize + 5
	for i := 1; i <= total; i++ {
		tr.RecordWithProgress(asset, "generating", "info", fmt.Sprintf("msg-%d", i), 0, i, 1)
	}
	var last domain.MediaActivityEntry
	received := 0
	for {
		select {
		case e := <-slowCh:
			last = e
			received++
		default:
			goto drained
		}
	}
drained:
	if received != subBufferSize {
		t.Fatalf("expected %d buffered events, got %d", subBufferSize, received)
	}
	if got := last.Events[len(last.Events)-1].Message; got != fmt.Sprintf("msg-%d", total) {
		t.Fatalf("expected newest message msg-%d, got %q", total, got)
	}

	// Defensive copy isolation between subscribers.
	chA, unsubA := tr.Subscribe(context.Background())
	defer unsubA()
	chB, unsubB := tr.Subscribe(context.Background())
	defer unsubB()
	tr.RecordWithProgress(asset, "ready", "info", "final", 0, 100, 1)
	evA := <-chA
	evB := <-chB
	evA.Events[0].Message = "mutated-a"
	if evB.Events[0].Message == "mutated-a" {
		t.Fatal("subscribers shared mutable Events slice")
	}
}

func TestProgressTrackerConcurrentStress(t *testing.T) {
	tr := newProgressTracker()
	var wg sync.WaitGroup

	// Writers.
	for w := 0; w < 6; w++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			asset := domain.MediaAsset{
				ID:      uuid.New(),
				DraftID: uuid.New(),
				Kind:    domain.MediaKindImage,
				Status:  domain.MediaStatusGenerating,
			}
			for i := 0; i < 80; i++ {
				tr.RecordWithProgress(asset, "generating", "info", fmt.Sprintf("w%d-%d sk-secret-%d", id, i, id), time.Duration(i)*time.Millisecond, i, i%3, fmt.Sprintf("sk-secret-%d", id))
				_ = tr.RecentFiltered(ActivityFilter{Limit: 10, Status: domain.MediaStatusGenerating})
				cp := asset
				tr.Enrich(&cp)
			}
		}(w)
	}

	// Churning subscribers.
	for s := 0; s < 20; s++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 20; i++ {
				ctx, cancel := context.WithCancel(context.Background())
				ch, unsub := tr.Subscribe(ctx)
				if ch != nil {
					done := make(chan struct{})
					go func() {
						defer close(done)
						for range ch {
						}
					}()
					time.Sleep(time.Millisecond)
					if (id+i)%2 == 0 {
						cancel()
					}
					unsub()
					unsub()
					cancel()
					<-done
				} else {
					cancel()
				}
			}
		}(s)
	}

	wg.Wait()
}
