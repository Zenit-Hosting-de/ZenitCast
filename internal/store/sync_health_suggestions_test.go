package store_test

import (
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store/storetest"
)

func TestSourceSyncHealthAndCampaignSuggestionsStore(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	c := ctx(t)

	src := &domain.Source{Type: "context", Name: "Zenit Feed", Enabled: true, PollInterval: time.Hour}
	must(t, s.CreateSource(c, src))

	// ContentHash & in-source fingerprint checks.
	item := &domain.SourceItem{
		SourceID:    src.ID,
		ExternalID:  "ext-1",
		Title:       "GameServer Launch",
		URL:         "https://zenit-hosting.de/news/gs",
		Fingerprint: "fp-1",
		ContentHash: "ch-1",
	}
	inserted, err := s.InsertSourceItem(c, item)
	must(t, err)
	if !inserted {
		t.Fatal("expected source item insert")
	}
	ok, err := s.SourceItemContentHashExists(c, src.ID, "ch-1")
	must(t, err)
	if !ok {
		t.Fatal("expected content hash to exist")
	}
	ok, err = s.SourceItemFingerprintExistsInSource(c, src.ID, "fp-1")
	must(t, err)
	if !ok {
		t.Fatal("expected in-source fingerprint to exist")
	}

	// Sync health transitions: healthy -> degraded -> error -> healthy.
	now := time.Now().UTC().Truncate(time.Microsecond)
	h, err := s.RecordSourceSyncHealth(c, store.SourceSyncHealthUpdate{
		SourceID: src.ID, Success: true, Deduplicated: 1, DurationMs: 50, At: now,
	})
	must(t, err)
	if h.Status != domain.SyncHealthHealthy || h.TotalSyncs != 1 || h.TotalDeduplicated != 1 {
		t.Fatalf("healthy = %+v", h)
	}
	h, err = s.RecordSourceSyncHealth(c, store.SourceSyncHealthUpdate{
		SourceID: src.ID, Success: true, UsedFallback: true, Deduplicated: 2, DurationMs: 80, PrimaryError: "HTTP 500", At: now.Add(time.Minute),
	})
	must(t, err)
	if h.Status != domain.SyncHealthDegraded || !h.UsingFallback || h.TotalFallbackSyncs != 1 || h.TotalDeduplicated != 3 || h.LastFallbackAt == nil {
		t.Fatalf("degraded = %+v", h)
	}
	h, err = s.RecordSourceSyncHealth(c, store.SourceSyncHealthUpdate{
		SourceID: src.ID, Success: false, DurationMs: 120, PrimaryError: "timeout", At: now.Add(2 * time.Minute),
	})
	must(t, err)
	if h.Status != domain.SyncHealthError || h.ConsecutiveFailures != 1 || h.TotalErrors != 1 {
		t.Fatalf("error = %+v", h)
	}
	allHealth, err := s.ListSourceSyncHealth(c)
	must(t, err)
	if len(allHealth) != 1 || allHealth[src.ID].Status != domain.SyncHealthError {
		t.Fatalf("ListSourceSyncHealth = %+v", allHealth)
	}

	// Campaign suggestions idempotency + resolution.
	sug := &domain.CampaignSuggestion{
		SourceID: src.ID, SourceItemID: item.ID, TemplateID: "gameserver-launch",
		TemplateName: "GameServer-Launch", SuggestedName: "GameServer-Launch: Launch",
		SuggestedSlug: "gameserver-launch-launch", Description: "Desc", Reason: "Match",
		Tags: []string{"gameserver"}, Status: domain.SuggestionPending,
	}
	ins, err := s.InsertCampaignSuggestion(c, sug)
	must(t, err)
	if !ins {
		t.Fatal("expected suggestion insert")
	}
	dup := *sug
	dup.ID = uuid.Nil
	ins, err = s.InsertCampaignSuggestion(c, &dup)
	must(t, err)
	if ins || dup.ID != sug.ID {
		t.Fatalf("expected idempotent duplicate skip, got ins=%v id=%s", ins, dup.ID)
	}
	camp := &domain.Campaign{Slug: "gameserver-launch-launch", Name: "GS Launch", Active: true}
	must(t, s.CreateCampaign(c, camp))
	resolved, err := s.ResolveCampaignSuggestion(c, sug.ID, domain.SuggestionAccepted, &camp.ID, now)
	must(t, err)
	if resolved.Status != domain.SuggestionAccepted || resolved.CampaignID == nil || *resolved.CampaignID != camp.ID {
		t.Fatalf("resolved = %+v", resolved)
	}
	if _, err := s.ResolveCampaignSuggestion(c, sug.ID, domain.SuggestionDismissed, nil, now); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("re-resolve expected ErrConflict, got %v", err)
	}
}
