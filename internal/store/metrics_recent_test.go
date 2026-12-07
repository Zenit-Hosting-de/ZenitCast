package store_test

import (
	"testing"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store/storetest"
)

// TestRecentPublicationsOrderMatchesShownTime checks that the dashboard list
// is ordered by the time it shows: published_at, or created_at for
// publications that were never published (failed, pending).
func TestRecentPublicationsOrderMatchesShownTime(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	c := ctx(t)
	acc := &domain.PlatformAccount{Platform: domain.PlatformMastodon, DisplayName: "M",
		Settings: []byte(`{"instanceUrl":"https://m.example"}`), Status: "connected"}
	must(t, s.CreatePlatformAccount(c, acc))
	now := time.Now().UTC().Truncate(time.Microsecond)
	add := func(key string, status domain.PublicationStatus, created time.Time, published *time.Time) *domain.Publication {
		d := newDraft(t, s, domain.PlatformMastodon, domain.DraftPublished, nil)
		e := &domain.ScheduleEntry{DraftID: d.ID, PlannedAt: created, Status: domain.ScheduleDone}
		must(t, s.CreateScheduleEntry(c, e))
		p := &domain.Publication{ScheduleEntryID: e.ID, DraftID: d.ID, Platform: d.Platform, AccountID: acc.ID,
			IdempotencyKey: key, Status: status, CreatedAt: created, PublishedAt: published, Attempts: 1}
		must(t, s.CreatePublication(c, p))
		return p
	}
	// Failed three hours ago (its row is written just now, so updated_at is
	// the newest of all), published one hour ago, failed two hours ago.
	pub := now.Add(-time.Hour)
	failedOld := add("k1", domain.PublicationFailed, now.Add(-3*time.Hour), nil)
	published := add("k2", domain.PublicationPublished, now.Add(-90*time.Minute), &pub)
	failedNew := add("k3", domain.PublicationFailed, now.Add(-2*time.Hour), nil)

	got, err := s.RecentPublications(c, 10)
	must(t, err)
	want := []*domain.Publication{published, failedNew, failedOld}
	if len(got) != len(want) {
		t.Fatalf("got %d publications, want %d", len(got), len(want))
	}
	for i, w := range want {
		if got[i].ID != w.ID {
			t.Fatalf("position %d: got %s, want %s", i, got[i].IdempotencyKey, w.IdempotencyKey)
		}
	}
}
