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

func TestListPublishedPostMetrics(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	c := ctx(t)

	mastodonAcc := &domain.PlatformAccount{
		Platform:    domain.PlatformMastodon,
		DisplayName: "Mastodon",
		Settings:    json.RawMessage(`{"instanceUrl":"https://m.example"}`),
		Status:      "connected",
	}
	must(t, s.CreatePlatformAccount(c, mastodonAcc))

	blueskyAcc := &domain.PlatformAccount{
		Platform:    domain.PlatformBluesky,
		DisplayName: "Bluesky",
		Settings:    json.RawMessage(`{}`),
		Status:      "connected",
	}
	must(t, s.CreatePlatformAccount(c, blueskyAcc))

	now := time.Now().UTC().Truncate(time.Microsecond)

	publishDraft := func(d *domain.PlatformDraft, accID uuid.UUID, status domain.PublicationStatus, publishedAt *time.Time, url string) *domain.Publication {
		e := &domain.ScheduleEntry{DraftID: d.ID, PlannedAt: now, Status: domain.ScheduleDone}
		must(t, s.CreateScheduleEntry(c, e))
		p := &domain.Publication{
			ScheduleEntryID: e.ID,
			DraftID:         d.ID,
			Platform:        d.Platform,
			AccountID:       accID,
			IdempotencyKey:  uuid.NewString(),
			ExternalPostID:  uuid.NewString(),
			ExternalURL:     url,
			Status:          status,
			PublishedAt:     publishedAt,
			Attempts:        1,
		}
		must(t, s.CreatePublication(c, p))
		return p
	}

	// 1. Mastodon post with selected ready image + two snapshots (latest must win).
	t1 := now.Add(-2 * time.Hour)
	dImg := newDraft(t, s, domain.PlatformMastodon, domain.DraftPublished, nil)
	must(t, s.CreateMediaAsset(c, &domain.MediaAsset{
		DraftID:  dImg.ID,
		Kind:     domain.MediaKindImage,
		Status:   domain.MediaStatusReady,
		Source:   domain.MediaSourceAI,
		Provider: "openai",
		Model:    "gpt-image-2.6-sunburst",
		Selected: true,
	}))
	pImg := publishDraft(dImg, mastodonAcc.ID, domain.PublicationPublished, &t1, "https://m.example/@u/1")
	must(t, s.InsertMetricSnapshot(c, &domain.MetricSnapshot{
		PublicationID: pImg.ID, FetchedAt: t1.Add(15 * time.Minute),
		Impressions: i64(100), Likes: i64(5),
	}))
	f1 := t1.Add(time.Hour)
	must(t, s.InsertMetricSnapshot(c, &domain.MetricSnapshot{
		PublicationID: pImg.ID, FetchedAt: f1,
		Impressions: i64(420), Reach: i64(380), Likes: i64(25), Shares: i64(7), Comments: i64(4), Clicks: i64(12),
	}))

	// 2. Bluesky post with both a selected video and a selected mux asset (mux must win).
	t2 := now.Add(-1 * time.Hour)
	dMux := newDraft(t, s, domain.PlatformBluesky, domain.DraftPublished, nil)
	must(t, s.CreateMediaAsset(c, &domain.MediaAsset{
		DraftID:   dMux.ID,
		Kind:      domain.MediaKindVideo,
		Status:    domain.MediaStatusReady,
		Source:    domain.MediaSourceAI,
		Provider:  "veo",
		Model:     "veo-2",
		Selected:  true,
		SortOrder: 0,
	}))
	must(t, s.CreateMediaAsset(c, &domain.MediaAsset{
		DraftID:   dMux.ID,
		Kind:      domain.MediaKindVideo,
		Status:    domain.MediaStatusReady,
		Source:    domain.MediaSourceMux,
		Provider:  "ffmpeg",
		Model:     "mux-v1",
		Selected:  true,
		SortOrder: 1,
	}))
	pMux := publishDraft(dMux, blueskyAcc.ID, domain.PublicationPublished, &t2, "https://bsky.app/profile/u/post/2")

	// 3. Mastodon post with unselected ready image -> must report "text-only".
	t3 := now.Add(-30 * time.Minute)
	dText := newDraft(t, s, domain.PlatformMastodon, domain.DraftPublished, nil)
	must(t, s.CreateMediaAsset(c, &domain.MediaAsset{
		DraftID:  dText.ID,
		Kind:     domain.MediaKindImage,
		Status:   domain.MediaStatusReady,
		Source:   domain.MediaSourceUpload,
		Provider: "local",
		Selected: false,
	}))
	pText := publishDraft(dText, mastodonAcc.ID, domain.PublicationPublished, &t3, "https://m.example/@u/3")

	// 4. Excluded rows: older than since, and FAILED status.
	oldTime := now.Add(-48 * time.Hour)
	dOld := newDraft(t, s, domain.PlatformMastodon, domain.DraftPublished, nil)
	publishDraft(dOld, mastodonAcc.ID, domain.PublicationPublished, &oldTime, "https://m.example/@u/old")
	dFailed := newDraft(t, s, domain.PlatformMastodon, domain.DraftFailed, nil)
	publishDraft(dFailed, mastodonAcc.ID, domain.PublicationFailed, &t3, "")

	since := now.Add(-24 * time.Hour)

	// All platforms, newest first.
	all, err := s.ListPublishedPostMetrics(c, since, "", 10)
	must(t, err)
	if len(all) != 3 {
		t.Fatalf("ListPublishedPostMetrics(all) = %d rows, want 3: %+v", len(all), all)
	}
	if all[0].PublicationID != pText.ID || all[0].MediaKind != "text-only" || all[0].Provider != "" || all[0].FetchedAt != nil {
		t.Fatalf("row[0] = %+v, want text-only %s with nil FetchedAt", all[0], pText.ID)
	}
	if all[1].PublicationID != pMux.ID || all[1].MediaKind != "mux" || all[1].Provider != "ffmpeg" || all[1].Model != "mux-v1" {
		t.Fatalf("row[1] = %+v, want mux %s with ffmpeg/mux-v1", all[1], pMux.ID)
	}
	if all[2].PublicationID != pImg.ID || all[2].MediaKind != "image" || all[2].Provider != "openai" || all[2].Model != "gpt-image-2.6-sunburst" {
		t.Fatalf("row[2] = %+v, want image %s with openai/gpt-image-2.6-sunburst", all[2], pImg.ID)
	}
	if all[2].Impressions != 420 || all[2].Reach != 380 || all[2].Likes != 25 || all[2].Shares != 7 || all[2].Comments != 4 || all[2].Clicks != 12 {
		t.Fatalf("row[2] metrics = %+v, want latest snapshot values", all[2])
	}
	if all[2].FetchedAt == nil || !all[2].FetchedAt.Equal(f1) {
		t.Fatalf("row[2] FetchedAt = %v, want %v", all[2].FetchedAt, f1)
	}

	// Platform filter.
	masto, err := s.ListPublishedPostMetrics(c, since, domain.PlatformMastodon, 10)
	must(t, err)
	if len(masto) != 2 {
		t.Fatalf("ListPublishedPostMetrics(mastodon) = %d rows, want 2", len(masto))
	}

	// Limit.
	limited, err := s.ListPublishedPostMetrics(c, since, "", 1)
	must(t, err)
	if len(limited) != 1 || limited[0].PublicationID != pText.ID {
		t.Fatalf("ListPublishedPostMetrics(limit=1) = %+v, want [%s]", limited, pText.ID)
	}
}

func TestListPublishedPostMetricsEnrichedAndRange(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	c := ctx(t)

	acc := &domain.PlatformAccount{
		Platform:    domain.PlatformMeta,
		DisplayName: "Instagram",
		Settings:    json.RawMessage(`{}`),
		Status:      "connected",
	}
	must(t, s.CreatePlatformAccount(c, acc))

	now := time.Now().UTC().Truncate(time.Microsecond)

	createEnriched := func(title, notes, runSummary string, publishedAt time.Time, raw json.RawMessage) *domain.Publication {
		idea := &domain.Idea{Title: title, Notes: notes, Status: domain.IdeaAccepted, Origin: domain.OriginManual}
		must(t, s.CreateIdea(c, idea))
		post := &domain.Post{IdeaID: idea.ID}
		must(t, s.CreatePost(c, post))
		if runSummary != "" {
			fin := publishedAt.Add(-10 * time.Minute)
			must(t, s.CreateAutopilotRun(c, &domain.AutopilotRun{
				RunDate:    publishedAt.Format("2006-01-02"),
				Trigger:    domain.AutopilotTriggerManual,
				Status:     domain.AutopilotRunCompleted,
				IdeaID:     &idea.ID,
				PostID:     &post.ID,
				Summary:    runSummary,
				StartedAt:  fin.Add(-time.Minute),
				FinishedAt: &fin,
			}))
		}
		d := &domain.PlatformDraft{PostID: post.ID, Platform: domain.PlatformMeta, Text: "Body " + title, Status: domain.DraftPublished}
		must(t, s.CreateDraft(c, d))
		e := &domain.ScheduleEntry{DraftID: d.ID, PlannedAt: publishedAt, Status: domain.ScheduleDone}
		must(t, s.CreateScheduleEntry(c, e))
		p := &domain.Publication{
			ScheduleEntryID: e.ID,
			DraftID:         d.ID,
			Platform:        domain.PlatformMeta,
			AccountID:       acc.ID,
			IdempotencyKey:  uuid.NewString(),
			ExternalPostID:  uuid.NewString(),
			Status:          domain.PublicationPublished,
			PublishedAt:     &publishedAt,
			Attempts:        1,
		}
		must(t, s.CreatePublication(c, p))
		if raw != nil {
			must(t, s.InsertMetricSnapshot(c, &domain.MetricSnapshot{
				PublicationID: p.ID,
				FetchedAt:     publishedAt.Add(time.Hour),
				Reach:         i64(500),
				Likes:         i64(20),
				Raw:           raw,
			}))
		}
		return p
	}

	tPrev := now.Add(-10 * 24 * time.Hour)
	tBoundary := now.Add(-7 * 24 * time.Hour)
	tCurr := now.Add(-2 * 24 * time.Hour)

	pPrev := createEnriched("Prev Post", "Inhaltssäule: Hardware.", "Säule: Hardware. [pillar:hardware]", tPrev, json.RawMessage(`{"saved":"14"}`))
	pBound := createEnriched("Boundary Post", "Inhaltssäule: Guides.", "", tBoundary, json.RawMessage(`{"saves":"7"}`))
	pCurr := createEnriched("Current Post", "Bad saved value", "", tCurr, json.RawMessage(`{"saved":"not-a-number"}`))

	// Half-open [tPrev, tBoundary) must include pPrev and exclude pBound and pCurr.
	prevRows, err := s.ListPublishedPostMetricsRange(c, tPrev, tBoundary, domain.PlatformMeta, 50)
	must(t, err)
	if len(prevRows) != 1 || prevRows[0].PublicationID != pPrev.ID {
		t.Fatalf("prev range = %+v, want only %s", prevRows, pPrev.ID)
	}
	if prevRows[0].Saves != 14 || prevRows[0].IdeaTitle != "Prev Post" ||
		prevRows[0].IdeaNotes != "Inhaltssäule: Hardware." ||
		prevRows[0].AutopilotSummary != "Säule: Hardware. [pillar:hardware]" {
		t.Fatalf("unexpected enriched row: %+v", prevRows[0])
	}

	// Half-open [tBoundary, now) includes pBound (saves=7) and pCurr (non-numeric saved -> 0).
	currRows, err := s.ListPublishedPostMetricsRange(c, tBoundary, now, domain.PlatformMeta, 50)
	must(t, err)
	if len(currRows) != 2 {
		t.Fatalf("curr range = %d rows, want 2", len(currRows))
	}
	if currRows[0].PublicationID != pCurr.ID || currRows[0].Saves != 0 {
		t.Fatalf("currRows[0] = %+v, want %s with saves=0", currRows[0], pCurr.ID)
	}
	if currRows[1].PublicationID != pBound.ID || currRows[1].Saves != 7 {
		t.Fatalf("currRows[1] = %+v, want %s with saves=7", currRows[1], pBound.ID)
	}
}

func TestGetPipelineHealthStatsAndIndexes(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	c := ctx(t)

	// Verify 00021 and 00022 indexes exist.
	for _, idxName := range []string{
		"publication_published_platform_idx",
		"publication_created_status_idx",
		"media_asset_draft_ready_sel_idx",
		"autopilot_run_completed_post_idx",
		"publication_published_at_idx",
		"media_asset_created_idx",
		"autopilot_run_completed_post_id_idx",
	} {
		var ok bool
		must(t, s.Pool().QueryRow(c, `
			SELECT EXISTS (
				SELECT 1 FROM pg_indexes
				WHERE schemaname = current_schema() AND indexname = $1
			)`, idxName).Scan(&ok))
		if !ok {
			t.Errorf("expected migration index %s to exist", idxName)
		}
	}

	now := time.Now().UTC().Truncate(time.Microsecond)
	acc := &domain.PlatformAccount{Platform: domain.PlatformBluesky, DisplayName: "bsky", Status: "connected"}
	must(t, s.CreatePlatformAccount(c, acc))

	d1 := newDraft(t, s, domain.PlatformBluesky, domain.DraftPublished, nil)
	d2 := newDraft(t, s, domain.PlatformBluesky, domain.DraftFailed, nil)
	// Ready AI video: 12s render duration (DurationMS=60000 clip length must be ignored).
	must(t, s.CreateMediaAsset(c, &domain.MediaAsset{
		DraftID:    d1.ID,
		Kind:       domain.MediaKindVideo,
		Status:     domain.MediaStatusReady,
		Source:     domain.MediaSourceAI,
		Provider:   "gemini",
		Model:      "veo-3",
		DurationMS: 60000,
		CostHint:   "gemini:veo-3",
		Selected:   true,
		CreatedAt:  now.Add(-10 * time.Minute),
		UpdatedAt:  now.Add(-10*time.Minute + 12*time.Second),
	}))
	// Ready AI image: 6s render duration -> average with 12s must be 9000ms.
	must(t, s.CreateMediaAsset(c, &domain.MediaAsset{
		DraftID:   d1.ID,
		Kind:      domain.MediaKindImage,
		Status:    domain.MediaStatusReady,
		Source:    domain.MediaSourceAI,
		Provider:  "social-card",
		Model:     "zenit-card-v1",
		CreatedAt: now.Add(-9 * time.Minute),
		UpdatedAt: now.Add(-9*time.Minute + 6*time.Second),
	}))
	// Ready upload: excluded from render avg (source = 'upload'), still counted in MediaReadyCount.
	must(t, s.CreateMediaAsset(c, &domain.MediaAsset{
		DraftID:   d1.ID,
		Kind:      domain.MediaKindImage,
		Status:    domain.MediaStatusReady,
		Source:    domain.MediaSourceUpload,
		Provider:  "local",
		CreatedAt: now.Add(-8 * time.Minute),
		UpdatedAt: now.Add(-8*time.Minute + 30*time.Second),
	}))
	// Ready AI asset edited >30m later: excluded from render avg, still counted in MediaReadyCount.
	must(t, s.CreateMediaAsset(c, &domain.MediaAsset{
		DraftID:   d1.ID,
		Kind:      domain.MediaKindImage,
		Status:    domain.MediaStatusReady,
		Source:    domain.MediaSourceAI,
		Provider:  "social-card",
		CreatedAt: now.Add(-45 * time.Minute),
		UpdatedAt: now.Add(-5 * time.Minute),
	}))
	must(t, s.CreateMediaAsset(c, &domain.MediaAsset{
		DraftID:   d2.ID,
		Kind:      domain.MediaKindImage,
		Status:    domain.MediaStatusFailed,
		Source:    domain.MediaSourceAI,
		Provider:  "gemini",
		CostHint:  "gemini:imagen",
		CreatedAt: now.Add(-7 * time.Minute),
		UpdatedAt: now.Add(-7*time.Minute + 4*time.Second),
	}))

	addPub := func(d *domain.PlatformDraft, status domain.PublicationStatus) {
		e := &domain.ScheduleEntry{DraftID: d.ID, PlannedAt: now, Status: domain.ScheduleDone}
		must(t, s.CreateScheduleEntry(c, e))
		var pubAt *time.Time
		if status == domain.PublicationPublished {
			pubAt = &now
		}
		must(t, s.CreatePublication(c, &domain.Publication{
			ScheduleEntryID: e.ID,
			DraftID:         d.ID,
			Platform:        d.Platform,
			AccountID:       acc.ID,
			IdempotencyKey:  uuid.NewString(),
			Status:          status,
			PublishedAt:     pubAt,
		}))
	}
	addPub(d1, domain.PublicationPublished)
	addPub(d2, domain.PublicationFailed)

	job := &domain.LLMJob{Task: "drafts", Status: domain.JobDone}
	must(t, s.CreateLLMJob(c, job))
	must(t, s.InsertLLMCall(c, &domain.LLMCall{
		JobID:       job.ID,
		Task:        "drafts",
		Adapter:     "claude",
		Prompt:      "hello world", // 11 chars
		ResponseRaw: "ok!",         // 3 chars
		Status:      domain.CallSuccess,
		DurationMs:  400,
	}))
	must(t, s.InsertLLMCall(c, &domain.LLMCall{
		JobID:       job.ID,
		Task:        "drafts",
		Adapter:     "claude",
		Prompt:      "retry", // 5 chars
		ResponseRaw: "",      // 0 chars
		Status:      domain.CallError,
		DurationMs:  200,
	}))

	stats, err := s.GetPipelineHealthStats(c, now.Add(-time.Hour), domain.PlatformBluesky)
	must(t, err)
	if stats.TotalPublications != 2 || stats.PublishedCount != 1 || stats.FailedCount != 1 || stats.PendingCount != 0 {
		t.Fatalf("unexpected publication stats: %+v", stats)
	}
	if stats.SuccessRate != 0.5 || stats.ErrorRate != 0.5 {
		t.Fatalf("unexpected pub rates: success=%v error=%v", stats.SuccessRate, stats.ErrorRate)
	}
	if stats.MediaReadyCount != 4 || stats.MediaFailedCount != 1 || stats.AvgMediaDurationMs != 9000 {
		t.Fatalf("unexpected media stats: %+v", stats)
	}
	if len(stats.MediaCostHints) != 2 {
		t.Fatalf("MediaCostHints = %+v, want 2 entries", stats.MediaCostHints)
	}
	if stats.LLMTotalCalls != 2 || stats.LLMSuccessRate != 0.5 || stats.LLMAvgDurationMs != 300 ||
		stats.LLMTotalCharsIn != 16 || stats.LLMTotalCharsOut != 3 {
		t.Fatalf("unexpected LLM stats: %+v", stats)
	}
}

func TestAutopilotRunCRUDAndGuards(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	c := ctx(t)

	if _, err := s.GetAutopilotRun(c, uuid.New()); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("GetAutopilotRun(missing) = %v, want ErrNotFound", err)
	}
	if _, err := s.LatestAutopilotRun(c); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("LatestAutopilotRun(empty) = %v, want ErrNotFound", err)
	}

	idea := &domain.Idea{Title: "Autopilot Idea", Status: domain.IdeaAccepted, Origin: domain.OriginManual}
	must(t, s.CreateIdea(c, idea))
	post := &domain.Post{IdeaID: idea.ID, TargetURL: "https://example.org/ap"}
	must(t, s.CreatePost(c, post))

	const runDate = "2026-12-18"
	has, err := s.HasScheduledAutopilotRunOnDate(c, runDate)
	must(t, err)
	if has {
		t.Fatalf("HasScheduledAutopilotRunOnDate(%s) = true, want false", runDate)
	}

	t0 := time.Now().UTC().Truncate(time.Microsecond).Add(-10 * time.Minute)
	run := &domain.AutopilotRun{
		RunDate:     runDate,
		Trigger:     domain.AutopilotTriggerSchedule,
		TriggeredBy: "scheduler",
		StartedAt:   t0,
	}
	must(t, s.CreateAutopilotRun(c, run))
	if run.ID == uuid.Nil || run.Status != domain.AutopilotRunRunning {
		t.Fatalf("unexpected defaults: %+v", run)
	}

	has, err = s.HasScheduledAutopilotRunOnDate(c, runDate)
	must(t, err)
	if !has {
		t.Fatalf("HasScheduledAutopilotRunOnDate(%s) = false while running, want true", runDate)
	}

	// Duplicate scheduled running run on the same date must conflict (single active runner per day).
	dup := &domain.AutopilotRun{
		RunDate: runDate,
		Trigger: domain.AutopilotTriggerSchedule,
		Status:  domain.AutopilotRunRunning,
	}
	if err := s.CreateAutopilotRun(c, dup); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("duplicate scheduled running run = %v, want ErrConflict", err)
	}

	// Manual run on the same date is allowed.
	draftID := uuid.New()
	assetID := uuid.New()
	t1 := t0.Add(2 * time.Minute)
	manual := &domain.AutopilotRun{
		RunDate:           runDate,
		Trigger:           domain.AutopilotTriggerManual,
		Status:            domain.AutopilotRunCompleted,
		IdeaID:            &idea.ID,
		PostID:            &post.ID,
		DraftIDs:          []uuid.UUID{draftID},
		MediaAssetIDs:     []uuid.UUID{assetID},
		SelectedMediaKind: "image",
		Summary:           "created 1 draft",
		TriggeredBy:       "anna",
		StartedAt:         t1,
		FinishedAt:        &t1,
	}
	must(t, s.CreateAutopilotRun(c, manual))

	// Update scheduled run to failed; guard must now return false.
	fin := t0.Add(time.Minute)
	run.Status = domain.AutopilotRunFailed
	run.Error = "timeout"
	run.FinishedAt = &fin
	must(t, s.UpdateAutopilotRun(c, run))

	has, err = s.HasScheduledAutopilotRunOnDate(c, runDate)
	must(t, err)
	if has {
		t.Fatalf("HasScheduledAutopilotRunOnDate(%s) = true after failed, want false", runDate)
	}

	// Missing update returns ErrNotFound.
	if err := s.UpdateAutopilotRun(c, &domain.AutopilotRun{ID: uuid.New(), Status: domain.AutopilotRunFailed}); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("UpdateAutopilotRun(missing) = %v, want ErrNotFound", err)
	}

	// Latest & list ordering (manual started later).
	latest, err := s.LatestAutopilotRun(c)
	must(t, err)
	if latest.ID != manual.ID || latest.Summary != "created 1 draft" || len(latest.DraftIDs) != 1 || latest.DraftIDs[0] != draftID {
		t.Fatalf("LatestAutopilotRun = %+v, want %s", latest, manual.ID)
	}
	runs, err := s.ListAutopilotRuns(c, 10)
	must(t, err)
	if len(runs) != 2 || runs[0].ID != manual.ID || runs[1].ID != run.ID {
		t.Fatalf("ListAutopilotRuns = %+v", runs)
	}

	// Deleting the idea cascades to post and sets both FKs to NULL on autopilot_run.
	must(t, s.DeleteIdea(c, idea.ID))
	got, err := s.GetAutopilotRun(c, manual.ID)
	must(t, err)
	if got.IdeaID != nil || got.PostID != nil {
		t.Fatalf("expected IdeaID and PostID nil after deleting idea, got idea=%v post=%v", got.IdeaID, got.PostID)
	}
}

func TestAutopilotRunMultipleScheduledCompletedSameDay(t *testing.T) {
	s := storetest.New(t)
	c := t.Context()
	runDate := "2026-12-31"
	t0 := time.Date(2026, 12, 31, 8, 0, 0, 0, time.UTC)
	fin1 := t0.Add(time.Minute)

	first := &domain.AutopilotRun{
		RunDate:     runDate,
		Trigger:     domain.AutopilotTriggerSchedule,
		Status:      domain.AutopilotRunRunning,
		TriggeredBy: "scheduler",
		StartedAt:   t0,
	}
	must(t, s.CreateAutopilotRun(c, first))

	// Concurrent second running scheduled run must still conflict.
	if err := s.CreateAutopilotRun(c, &domain.AutopilotRun{
		RunDate: runDate,
		Trigger: domain.AutopilotTriggerSchedule,
		Status:  domain.AutopilotRunRunning,
	}); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("concurrent scheduled running run = %v, want ErrConflict", err)
	}

	first.Status = domain.AutopilotRunCompleted
	first.FinishedAt = &fin1
	must(t, s.UpdateAutopilotRun(c, first))

	// After the first completes, a second scheduled run on the same date must succeed (maxPostsPerDay >= 2).
	second := &domain.AutopilotRun{
		RunDate:     runDate,
		Trigger:     domain.AutopilotTriggerSchedule,
		Status:      domain.AutopilotRunRunning,
		TriggeredBy: "scheduler",
		StartedAt:   t0.Add(2 * time.Minute),
	}
	must(t, s.CreateAutopilotRun(c, second))
	fin2 := t0.Add(3 * time.Minute)
	second.Status = domain.AutopilotRunCompleted
	second.FinishedAt = &fin2
	must(t, s.UpdateAutopilotRun(c, second))

	cnt, err := s.CountCompletedAutopilotRunsOnDate(c, runDate)
	must(t, err)
	if cnt != 2 {
		t.Fatalf("CountCompletedAutopilotRunsOnDate(%s) = %d, want 2", runDate, cnt)
	}
}

func TestAutopilotRunForeignKeysAreIndexed(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	c := ctx(t)
	for _, fk := range []struct{ table, column string }{
		{"autopilot_run", "idea_id"},
		{"autopilot_run", "post_id"},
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

func TestListPublishedPostMetricsMuxSourceFallback(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	c := ctx(t)

	acc := &domain.PlatformAccount{Platform: domain.PlatformMeta, DisplayName: "IG", Status: "connected"}
	must(t, s.CreatePlatformAccount(c, acc))

	now := time.Now().UTC().Truncate(time.Microsecond)
	d := newDraft(t, s, domain.PlatformMeta, domain.DraftPublished, nil)

	src := &domain.MediaAsset{
		DraftID:  d.ID,
		Kind:     domain.MediaKindVideo,
		Status:   domain.MediaStatusReady,
		Source:   domain.MediaSourceAI,
		Provider: "social-card",
		Model:    "zenit-browser-reel-v1",
		Selected: false,
	}
	must(t, s.CreateMediaAsset(c, src))

	mux := &domain.MediaAsset{
		DraftID:       d.ID,
		Kind:          domain.MediaKindVideo,
		Status:        domain.MediaStatusReady,
		Source:        domain.MediaSourceMux,
		Provider:      "",
		Model:         "",
		SourceAssetID: &src.ID,
		Selected:      true,
	}
	must(t, s.CreateMediaAsset(c, mux))

	e := &domain.ScheduleEntry{DraftID: d.ID, PlannedAt: now, Status: domain.ScheduleDone}
	must(t, s.CreateScheduleEntry(c, e))
	p := &domain.Publication{
		ScheduleEntryID: e.ID,
		DraftID:         d.ID,
		Platform:        domain.PlatformMeta,
		AccountID:       acc.ID,
		IdempotencyKey:  uuid.NewString(),
		ExternalPostID:  uuid.NewString(),
		Status:          domain.PublicationPublished,
		PublishedAt:     &now,
		Attempts:        1,
	}
	must(t, s.CreatePublication(c, p))

	rows, err := s.ListPublishedPostMetrics(c, now.Add(-time.Hour), domain.PlatformMeta, 10)
	must(t, err)
	if len(rows) != 1 {
		t.Fatalf("got %d rows, want 1", len(rows))
	}
	if rows[0].MediaKind != "mux" || rows[0].Provider != "social-card" || rows[0].Model != "zenit-browser-reel-v1" {
		t.Fatalf("mux fallback = %+v, want kind=mux provider=social-card model=zenit-browser-reel-v1", rows[0])
	}
}

func TestListPublicationsForMetricsIgnoreCheckpoints(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	c := ctx(t)

	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	acc := &domain.PlatformAccount{Platform: domain.PlatformMastodon, DisplayName: "M", Status: "connected"}
	must(t, s.CreatePlatformAccount(c, acc))

	publish := func(age time.Duration, lastFetch *time.Duration) *domain.Publication {
		t.Helper()
		d := newDraft(t, s, domain.PlatformMastodon, domain.DraftPublished, nil)
		e := &domain.ScheduleEntry{DraftID: d.ID, PlannedAt: now, Status: domain.ScheduleDone}
		must(t, s.CreateScheduleEntry(c, e))
		at := now.Add(-age)
		p := &domain.Publication{
			ScheduleEntryID: e.ID,
			DraftID:         d.ID,
			Platform:        domain.PlatformMastodon,
			AccountID:       acc.ID,
			IdempotencyKey:  uuid.NewString(),
			ExternalPostID:  uuid.NewString(),
			Status:          domain.PublicationPublished,
			PublishedAt:     &at,
		}
		must(t, s.CreatePublication(c, p))
		if lastFetch != nil {
			must(t, s.InsertMetricSnapshot(c, &domain.MetricSnapshot{
				PublicationID: p.ID,
				FetchedAt:     now.Add(-*lastFetch),
			}))
		}
		return p
	}
	dur := func(d time.Duration) *time.Duration { return &d }

	// Fresh post (<1h, never fetched) — not checkpoint-due yet.
	freshNewest := publish(10*time.Minute, nil)
	// Older post (<1h, never fetched) — also not checkpoint-due yet.
	freshOlder := publish(30*time.Minute, nil)
	// Recently fetched post (1h done, 24h not yet due).
	fetchedOld := publish(3*time.Hour, dur(2*time.Hour))
	// Very recently fetched post (1h done, 24h not yet due).
	fetchedRecent := publish(2*time.Hour, dur(15*time.Minute))

	checkpoints := []time.Duration{time.Hour, 24 * time.Hour}
	since := now.Add(-7 * 24 * time.Hour)

	// Without IgnoreCheckpoints: none of the four posts are checkpoint-due.
	due, err := s.ListPublicationsForMetrics(c, store.MetricsQuery{
		Now:         now,
		Since:       since,
		Checkpoints: checkpoints,
	})
	must(t, err)
	if len(due) != 0 {
		t.Fatalf("IgnoreCheckpoints=false returned %d rows, want 0", len(due))
	}

	// With IgnoreCheckpoints=true (even with nil Checkpoints): all 4 returned,
	// ordered by m.last NULLS FIRST, p.published_at DESC, p.id.
	all, err := s.ListPublicationsForMetrics(c, store.MetricsQuery{
		Now:               now,
		Since:             since,
		IgnoreCheckpoints: true,
	})
	must(t, err)
	wantOrder := []uuid.UUID{freshNewest.ID, freshOlder.ID, fetchedOld.ID, fetchedRecent.ID}
	if len(all) != len(wantOrder) {
		t.Fatalf("IgnoreCheckpoints=true returned %d rows, want %d", len(all), len(wantOrder))
	}
	for i, wantID := range wantOrder {
		if all[i].ID != wantID {
			t.Fatalf("order[%d] = %s, want %s (got=%v)", i, all[i].ID, wantID, all)
		}
	}
}
