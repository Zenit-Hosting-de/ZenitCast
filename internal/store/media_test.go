package store_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store/storetest"
)

func TestMediaAssetCRUDAndSync(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	c := ctx(t)

	d := newDraft(t, s, domain.PlatformMastodon, domain.DraftDraft, nil)

	// Missing asset returns ErrNotFound.
	if _, err := s.GetMediaAsset(c, uuid.New()); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("GetMediaAsset(missing) = %v, want ErrNotFound", err)
	}

	// Create queued asset (defaults status=queued, audioMode=none).
	img := &domain.MediaAsset{
		DraftID:     d.ID,
		Kind:        domain.MediaKindImage,
		Source:      domain.MediaSourceAI,
		Provider:    "openai",
		Model:       "gpt-image-2.6-sunburst",
		Prompt:      "A blue lighthouse at dusk",
		AltText:     "Blue lighthouse",
		AspectRatio: "16:9",
		Selected:    true,
		SortOrder:   2,
		CreatedBy:   "anna",
	}
	must(t, s.CreateMediaAsset(c, img))
	if img.ID == uuid.Nil || img.Status != domain.MediaStatusQueued || img.AudioMode != domain.AudioModeNone {
		t.Fatalf("unexpected defaults: %+v", img)
	}

	// Ensure storage key is never serialized to JSON.
	img.StorageKey = "secret/internal/path.png"
	b, err := json.Marshal(img)
	must(t, err)
	var m map[string]any
	must(t, json.Unmarshal(b, &m))
	if _, ok := m["storageKey"]; ok {
		t.Fatalf("storageKey leaked into JSON: %s", b)
	}

	// Create a second asset referencing the first as SourceAssetID.
	vid := &domain.MediaAsset{
		DraftID:       d.ID,
		Kind:          domain.MediaKindVideo,
		Status:        domain.MediaStatusGenerating,
		Source:        domain.MediaSourceAI,
		SourceAssetID: &img.ID,
		Prompt:        "Slow pan around lighthouse",
		AltText:       "Lighthouse video",
		Selected:      true,
		SortOrder:     1,
	}
	must(t, s.CreateMediaAsset(c, vid))

	count, err := s.CountMediaAssetsByDraft(c, d.ID)
	must(t, err)
	if count != 2 {
		t.Fatalf("CountMediaAssetsByDraft = %d, want 2", count)
	}

	// Update status.
	up, err := s.UpdateMediaAssetStatus(c, img.ID, domain.MediaStatusGenerating, "")
	must(t, err)
	if up.Status != domain.MediaStatusGenerating {
		t.Fatalf("status = %s, want generating", up.Status)
	}

	// Update result atomically.
	res, err := s.UpdateMediaAssetResult(c, img.ID, store.MediaAssetResult{
		Status:     domain.MediaStatusReady,
		StorageKey: "2026/12/lighthouse.png",
		MIMEType:   "image/png",
		SizeBytes:  1024,
		Width:      1280,
		Height:     720,
		SHA256:     "deadbeef",
	})
	must(t, err)
	if res.Status != domain.MediaStatusReady || res.StorageKey != "2026/12/lighthouse.png" || res.Width != 1280 || res.SizeBytes != 1024 {
		t.Fatalf("UpdateMediaAssetResult = %+v", res)
	}

	// Update meta.
	meta, err := s.UpdateMediaAssetMeta(c, img.ID, store.MediaAssetMeta{
		AltText:   "Updated lighthouse alt text",
		Selected:  true,
		SortOrder: 0,
	})
	must(t, err)
	if meta.AltText != "Updated lighthouse alt text" || meta.SortOrder != 0 {
		t.Fatalf("UpdateMediaAssetMeta = %+v", meta)
	}

	// List order follows sort_order.
	list, err := s.ListMediaAssetsByDraft(c, d.ID)
	must(t, err)
	if len(list) != 2 || list[0].ID != img.ID || list[1].ID != vid.ID {
		t.Fatalf("ListMediaAssetsByDraft = %+v", list)
	}

	// SyncDraftMedia only includes selected + ready assets.
	must(t, s.SyncDraftMedia(c, d.ID))
	gotDraft, err := s.GetDraft(c, d.ID)
	must(t, err)
	var atts []domain.MediaAttachment
	must(t, json.Unmarshal(gotDraft.Media, &atts))
	if len(atts) != 1 || atts[0].AssetID != img.ID || atts[0].MIMEType != "image/png" || atts[0].AltText != "Updated lighthouse alt text" {
		t.Fatalf("synced draft media = %+v", atts)
	}

	// Deselecting and syncing clears platform_draft.media.
	_, err = s.UpdateMediaAssetMeta(c, img.ID, store.MediaAssetMeta{AltText: "Updated lighthouse alt text", Selected: false, SortOrder: 0})
	must(t, err)
	must(t, s.SyncDraftMedia(c, d.ID))
	gotDraft, err = s.GetDraft(c, d.ID)
	must(t, err)
	if len(gotDraft.Media) != 0 {
		t.Fatalf("expected empty draft media, got %s", gotDraft.Media)
	}

	// SyncDraftMedia on missing draft returns ErrNotFound.
	if err := s.SyncDraftMedia(c, uuid.New()); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("SyncDraftMedia(missing) = %v, want ErrNotFound", err)
	}

	// Expired assets query.
	old := &domain.MediaAsset{
		DraftID:   d.ID,
		Kind:      domain.MediaKindAudio,
		Status:    domain.MediaStatusFailed,
		Source:    domain.MediaSourceMCP,
		CreatedAt: time.Now().Add(-48 * time.Hour).Truncate(time.Microsecond),
	}
	must(t, s.CreateMediaAsset(c, old))
	expired, err := s.ListExpiredMediaAssets(c, time.Now().Add(-24*time.Hour), 10)
	must(t, err)
	if len(expired) != 1 || expired[0].ID != old.ID {
		t.Fatalf("ListExpiredMediaAssets = %+v", expired)
	}

	// Delete img: vid.SourceAssetID must be set to NULL via FK ON DELETE SET NULL.
	must(t, s.DeleteMediaAsset(c, img.ID))
	gotVid, err := s.GetMediaAsset(c, vid.ID)
	must(t, err)
	if gotVid.SourceAssetID != nil {
		t.Fatalf("expected vid.SourceAssetID nil after deleting source asset, got %v", gotVid.SourceAssetID)
	}
}

func TestMediaAssetForeignKeysAreIndexed(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	c := ctx(t)
	for _, fk := range []struct{ table, column string }{
		{"media_asset", "draft_id"},
		{"media_asset", "source_asset_id"},
		{"media_asset", "attached_audio_asset_id"},
	} {
		var ok bool
		must(t, s.Pool().QueryRow(c, `
			SELECT EXISTS (SELECT 1 FROM pg_index x
				JOIN pg_class t ON t.oid = x.indrelid
				JOIN pg_attribute a ON a.attrelid = t.oid AND a.attnum = x.indkey[0]
				WHERE t.relnamespace = current_schema()::regnamespace AND t.relname = $1 AND a.attname = $2)`,
			fk.table, fk.column).Scan(&ok))
		if !ok {
			t.Errorf("no index leads with %s.%s", fk.table, fk.column)
		}
	}
}

func TestFailStuckMediaAssets(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	c := ctx(t)

	d := newDraft(t, s, domain.PlatformMastodon, domain.DraftDraft, nil)
	now := time.Now().UTC().Truncate(time.Microsecond)
	oldTime := now.Add(-2 * time.Hour)
	freshTime := now.Add(-5 * time.Minute)

	staleQueued := &domain.MediaAsset{
		DraftID: d.ID, Kind: domain.MediaKindImage, Status: domain.MediaStatusQueued,
		Source: domain.MediaSourceAI, CreatedAt: oldTime, UpdatedAt: oldTime,
	}
	staleGenerating := &domain.MediaAsset{
		DraftID: d.ID, Kind: domain.MediaKindVideo, Status: domain.MediaStatusGenerating,
		Source: domain.MediaSourceAI, CreatedAt: oldTime, UpdatedAt: oldTime,
	}
	staleReady := &domain.MediaAsset{
		DraftID: d.ID, Kind: domain.MediaKindImage, Status: domain.MediaStatusReady,
		Source: domain.MediaSourceUpload, CreatedAt: oldTime, UpdatedAt: oldTime,
	}
	freshQueued := &domain.MediaAsset{
		DraftID: d.ID, Kind: domain.MediaKindAudio, Status: domain.MediaStatusQueued,
		Source: domain.MediaSourceAI, CreatedAt: freshTime, UpdatedAt: freshTime,
	}
	for _, a := range []*domain.MediaAsset{staleQueued, staleGenerating, staleReady, freshQueued} {
		must(t, s.CreateMediaAsset(c, a))
	}

	const msg = "Erzeugung nach Neustart oder Timeout unterbrochen."
	n, err := s.FailStuckMediaAssets(c, now.Add(-30*time.Minute), msg)
	must(t, err)
	if n != 2 {
		t.Fatalf("FailStuckMediaAssets affected %d rows, want 2", n)
	}

	for _, id := range []uuid.UUID{staleQueued.ID, staleGenerating.ID} {
		got, err := s.GetMediaAsset(c, id)
		must(t, err)
		if got.Status != domain.MediaStatusFailed || got.Error != msg {
			t.Fatalf("stale asset %s = (%s, %q), want (failed, %q)", id, got.Status, got.Error, msg)
		}
	}
	gotReady, err := s.GetMediaAsset(c, staleReady.ID)
	must(t, err)
	if gotReady.Status != domain.MediaStatusReady {
		t.Fatalf("ready asset status = %s, want ready", gotReady.Status)
	}
	gotFresh, err := s.GetMediaAsset(c, freshQueued.ID)
	must(t, err)
	if gotFresh.Status != domain.MediaStatusQueued {
		t.Fatalf("fresh queued asset status = %s, want queued", gotFresh.Status)
	}
}

func TestSyncDraftMediaOrderingAndIdempotency(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	c := ctx(t)

	d := newDraft(t, s, domain.PlatformMastodon, domain.DraftDraft, nil)
	otherDraft := newDraft(t, s, domain.PlatformBluesky, domain.DraftDraft, nil)

	t1 := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)
	t2 := t1.Add(time.Minute)

	// Two UUIDs with a known lexicographic order for tie-breaking on equal sort_order and created_at.
	idLow := uuid.MustParse("00000000-0000-4000-8000-000000000001")
	idHigh := uuid.MustParse("00000000-0000-4000-8000-000000000002")

	mkReady := func(id, draftID uuid.UUID, kind domain.MediaKind, mime, alt string, sortOrder int, selected bool, at time.Time) *domain.MediaAsset {
		a := &domain.MediaAsset{
			ID:        id,
			DraftID:   draftID,
			Kind:      kind,
			Status:    domain.MediaStatusReady,
			Source:    domain.MediaSourceUpload,
			MIMEType:  mime,
			AltText:   alt,
			Width:     800,
			Height:    600,
			Selected:  selected,
			SortOrder: sortOrder,
			CreatedAt: at,
			UpdatedAt: at,
		}
		must(t, s.CreateMediaAsset(c, a))
		return a
	}

	negOrder := mkReady(uuid.New(), d.ID, domain.MediaKindImage, "image/png", "first negative", -1, true, t2)
	tieLow := mkReady(idLow, d.ID, domain.MediaKindImage, "image/jpeg", "tie id low", 1, true, t1)
	tieHigh := mkReady(idHigh, d.ID, domain.MediaKindImage, "image/jpeg", "tie id high", 1, true, t1)
	tieLater := mkReady(uuid.New(), d.ID, domain.MediaKindVideo, "video/mp4", "tie later created", 1, true, t2)
	lastOrder := mkReady(uuid.New(), d.ID, domain.MediaKindAudio, "audio/mpeg", "last order", 5, true, t1)

	// Excluded assets: unselected ready, non-ready selected statuses, and another draft's asset.
	mkReady(uuid.New(), d.ID, domain.MediaKindImage, "image/png", "unselected", 0, false, t1)
	for _, st := range []domain.MediaStatus{domain.MediaStatusQueued, domain.MediaStatusGenerating, domain.MediaStatusFailed} {
		must(t, s.CreateMediaAsset(c, &domain.MediaAsset{
			DraftID: d.ID, Kind: domain.MediaKindImage, Status: st,
			Source: domain.MediaSourceAI, Selected: true, SortOrder: 0, CreatedAt: t1, UpdatedAt: t1,
		}))
	}
	mkReady(uuid.New(), otherDraft.ID, domain.MediaKindImage, "image/png", "other draft", -5, true, t1)

	wantOrder := []uuid.UUID{negOrder.ID, tieLow.ID, tieHigh.ID, tieLater.ID, lastOrder.ID}

	must(t, s.SyncDraftMedia(c, d.ID))
	gotDraft, err := s.GetDraft(c, d.ID)
	must(t, err)
	assertDraftMediaIDs := func(label string, draft *domain.PlatformDraft, want []uuid.UUID) {
		t.Helper()
		if len(want) == 0 {
			if len(draft.Media) != 0 {
				t.Fatalf("%s: expected empty media, got %s", label, draft.Media)
			}
			return
		}
		var atts []domain.MediaAttachment
		must(t, json.Unmarshal(draft.Media, &atts))
		if len(atts) != len(want) {
			t.Fatalf("%s: got %d attachments, want %d (%s)", label, len(atts), len(want), draft.Media)
		}
		for i, id := range want {
			if atts[i].AssetID != id {
				t.Fatalf("%s: atts[%d] = %s, want %s", label, i, atts[i].AssetID, id)
			}
		}
	}
	assertDraftMediaIDs("initial sync", gotDraft, wantOrder)
	firstMedia := append([]byte(nil), gotDraft.Media...)
	firstVersion := gotDraft.Version
	firstUpdatedAt := gotDraft.UpdatedAt

	// Calling SyncDraftMedia again without changes is idempotent and leaves version/updated_at untouched.
	must(t, s.SyncDraftMedia(c, d.ID))
	gotAgain, err := s.GetDraft(c, d.ID)
	must(t, err)
	if !bytes.Equal(gotAgain.Media, firstMedia) || gotAgain.Version != firstVersion || !gotAgain.UpdatedAt.Equal(firstUpdatedAt) {
		t.Fatalf("second sync changed draft: media=%s version=%d updatedAt=%v", gotAgain.Media, gotAgain.Version, gotAgain.UpdatedAt)
	}

	// Reordering updates the JSON array order.
	_, err = s.UpdateMediaAssetMeta(c, lastOrder.ID, store.MediaAssetMeta{AltText: lastOrder.AltText, Selected: true, SortOrder: -10})
	must(t, err)
	must(t, s.SyncDraftMedia(c, d.ID))
	reordered, err := s.GetDraft(c, d.ID)
	must(t, err)
	assertDraftMediaIDs("after reorder", reordered, []uuid.UUID{lastOrder.ID, negOrder.ID, tieLow.ID, tieHigh.ID, tieLater.ID})

	// Failing a selected asset removes it on next sync.
	_, err = s.UpdateMediaAssetStatus(c, tieLater.ID, domain.MediaStatusFailed, "broken")
	must(t, err)
	must(t, s.SyncDraftMedia(c, d.ID))
	afterFail, err := s.GetDraft(c, d.ID)
	must(t, err)
	assertDraftMediaIDs("after status failed", afterFail, []uuid.UUID{lastOrder.ID, negOrder.ID, tieLow.ID, tieHigh.ID})

	// Concurrent SyncDraftMedia calls serialize cleanly without error or lost items.
	var wg sync.WaitGroup
	errs := make(chan error, 6)
	for range 6 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := s.SyncDraftMedia(c, d.ID); err != nil {
				errs <- err
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent SyncDraftMedia error: %v", err)
	}
	afterConcurrent, err := s.GetDraft(c, d.ID)
	must(t, err)
	assertDraftMediaIDs("after concurrent sync", afterConcurrent, []uuid.UUID{lastOrder.ID, negOrder.ID, tieLow.ID, tieHigh.ID})

	// Deleting remaining selected assets and syncing clears platform_draft.media to NULL.
	for _, id := range []uuid.UUID{lastOrder.ID, negOrder.ID, tieLow.ID, tieHigh.ID} {
		must(t, s.DeleteMediaAsset(c, id))
	}
	must(t, s.SyncDraftMedia(c, d.ID))
	cleared, err := s.GetDraft(c, d.ID)
	must(t, err)
	assertDraftMediaIDs("after delete all", cleared, nil)
	// Syncing again while already NULL remains a clean no-op.
	must(t, s.SyncDraftMedia(c, d.ID))
	clearedAgain, err := s.GetDraft(c, d.ID)
	must(t, err)
	assertDraftMediaIDs("idempotent empty sync", clearedAgain, nil)
}
