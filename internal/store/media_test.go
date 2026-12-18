package store_test

import (
	"encoding/json"
	"errors"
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
		Model:       "gpt-image-1",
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
