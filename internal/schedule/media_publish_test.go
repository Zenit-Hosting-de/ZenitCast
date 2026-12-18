package schedule_test

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/schedule"
)

func attachReadyMedia(t *testing.T, e *env, draftID uuid.UUID, kind domain.MediaKind, mime, alt string) {
	t.Helper()
	ctx := context.Background()
	asset := &domain.MediaAsset{
		DraftID:    draftID,
		Kind:       kind,
		Status:     domain.MediaStatusReady,
		Source:     domain.MediaSourceUpload,
		MIMEType:   mime,
		AltText:    alt,
		StorageKey: "drafts/" + draftID.String() + "/" + uuid.NewString() + ".png",
		Selected:   true,
	}
	if err := e.st.CreateMediaAsset(ctx, asset); err != nil {
		t.Fatal(err)
	}
	if err := e.st.SyncDraftMedia(ctx, draftID); err != nil {
		t.Fatal(err)
	}
}

func TestPublishForwardsMediaAttachments(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := context.Background()

	var loaderCalls atomic.Int32
	wantBytes := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}
	s := e.service(func(c *schedule.Config) {
		c.MediaLoader = func(_ context.Context, draftID uuid.UUID) ([]publish.MediaAttachment, error) {
			loaderCalls.Add(1)
			return []publish.MediaAttachment{
				{
					Kind:     "image",
					MIMEType: "image/png",
					AltText:  "Test image",
					Data:     wantBytes,
					Width:    640,
					Height:   480,
				},
			}, nil
		}
	})

	d := e.approvedDraft()
	attachReadyMedia(t, e, d.ID, domain.MediaKindImage, "image/png", "Test image")

	at := e.clock.Now()
	entries, err := s.Schedule(ctx, d.ID, schedule.Request{PlannedAt: &at}, "rita")
	if err != nil {
		t.Fatal(err)
	}
	mustTick(t, s)

	if loaderCalls.Load() != 1 {
		t.Fatalf("MediaLoader called %d times, want 1", loaderCalls.Load())
	}
	calls := e.conn.Calls()
	if len(calls) != 1 {
		t.Fatalf("connector called %d times, want 1", len(calls))
	}
	if len(calls[0].Content.Media) != 1 {
		t.Fatalf("forwarded media len = %d, want 1", len(calls[0].Content.Media))
	}
	got := calls[0].Content.Media[0]
	if got.Kind != "image" || got.MIMEType != "image/png" || got.AltText != "Test image" || len(got.Data) != len(wantBytes) {
		t.Fatalf("unexpected forwarded media: %+v", got)
	}
	if en := e.entry(entries[0].ID); en.Status != domain.ScheduleDone {
		t.Fatalf("entry status = %s, want done", en.Status)
	}
}

func TestPublishSkipsMediaLoaderWhenDraftHasNoMedia(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := context.Background()

	var loaderCalls atomic.Int32
	s := e.service(func(c *schedule.Config) {
		c.MediaLoader = func(_ context.Context, _ uuid.UUID) ([]publish.MediaAttachment, error) {
			loaderCalls.Add(1)
			return nil, errors.New("should not be called")
		}
	})

	d := e.approvedDraft()
	at := e.clock.Now()
	if _, err := s.Schedule(ctx, d.ID, schedule.Request{PlannedAt: &at}, "rita"); err != nil {
		t.Fatal(err)
	}
	mustTick(t, s)

	if loaderCalls.Load() != 0 {
		t.Fatalf("MediaLoader called %d times for text-only draft, want 0", loaderCalls.Load())
	}
	if n := len(e.conn.Calls()); n != 1 {
		t.Fatalf("connector called %d times, want 1", n)
	}
}

func TestPublishMediaLoaderErrorFailsWithoutPosting(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := context.Background()

	s := e.service(func(c *schedule.Config) {
		c.MediaLoader = func(_ context.Context, _ uuid.UUID) ([]publish.MediaAttachment, error) {
			return nil, errors.New("missing file on disk")
		}
	})

	d := e.approvedDraft()
	attachReadyMedia(t, e, d.ID, domain.MediaKindImage, "image/png", "Missing")

	at := e.clock.Now()
	entries, err := s.Schedule(ctx, d.ID, schedule.Request{PlannedAt: &at}, "rita")
	if err != nil {
		t.Fatal(err)
	}
	mustTick(t, s)

	if n := len(e.conn.Calls()); n != 0 {
		t.Fatalf("connector called %d times on media load failure, want 0", n)
	}
	if en := e.entry(entries[0].ID); en.Status != domain.ScheduleFailed {
		t.Fatalf("entry status = %s, want failed", en.Status)
	}
	if got := e.draft(d.ID); got.Status != domain.DraftFailed {
		t.Fatalf("draft status = %s, want failed", got.Status)
	}
}
