package media

import (
	"strings"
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
