package store_test

import (
	"strings"
	"testing"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store"
)

// The dashboard counts of open and failed schedule entries must come from
// an index instead of a sequential scan per count (200k entries).
func TestDashboardCountsUseEntryStatusIndex(t *testing.T) {
	t.Parallel()
	s, tr := tracedStore(t)
	c := ctx(t)
	d := newDraft(t, s, domain.PlatformMastodon, domain.DraftScheduled, nil)
	for _, st := range []domain.ScheduleStatus{domain.SchedulePlanned, domain.ScheduleFailed, domain.ScheduleDone} {
		must(t, s.CreateScheduleEntry(c, &domain.ScheduleEntry{DraftID: d.ID, PlannedAt: time.Now().Add(time.Hour), Status: st}))
	}
	var got store.DashboardCounts
	plan := planOf(t, s, tr, "FROM schedule_entry WHERE status", func() (err error) {
		got, err = s.DashboardCounts(c, time.Now())
		return err
	})
	if n := strings.Count(plan, "using schedule_entry_status_idx on schedule_entry"); n != 2 {
		t.Errorf("entry counts use the status index %d times, want 2:\n%s", n, plan)
	}
	t.Logf("counts %+v", got)
}

// The items of a source must be read in list order (newest first) and stop
// at the limit instead of sorting all items of the source.
func TestListSourceItemsReadsIndexInOrder(t *testing.T) {
	t.Parallel()
	s, tr := tracedStore(t)
	c := ctx(t)
	src := &domain.Source{Type: "rss", Name: "Blog", Enabled: true, PollInterval: time.Hour}
	must(t, s.CreateSource(c, src))
	old := time.Now().Add(-48 * time.Hour)
	for i, pub := range []*time.Time{&old, nil, nil} {
		_, err := s.InsertSourceItem(c, &domain.SourceItem{SourceID: src.ID, ExternalID: string(rune('a' + i)), Title: "x", PublishedAt: pub})
		must(t, err)
	}
	var got []domain.SourceItem
	plan := planOf(t, s, tr, "FROM source_item WHERE source_id", func() (err error) {
		got, err = s.ListSourceItems(c, src.ID, 2)
		return err
	})
	if len(got) != 2 || got[0].ExternalID == "a" || got[1].ExternalID == "a" {
		t.Fatalf("items %+v", got)
	}
	if !strings.Contains(plan, "using source_item_source_published_idx on source_item") || strings.Contains(plan, "Sort") {
		t.Errorf("source items not read in list order:\n%s", plan)
	}
}

// The idea list without status filter must be read in list order and stop
// at the limit (idea_status_idx only serves one status).
func TestListIdeasReadsIndexInOrder(t *testing.T) {
	t.Parallel()
	s, tr := tracedStore(t)
	c := ctx(t)
	for _, st := range []domain.IdeaStatus{domain.IdeaNew, domain.IdeaAccepted, domain.IdeaNew} {
		must(t, s.CreateIdea(c, &domain.Idea{Title: "Idee", Status: st, Origin: domain.OriginManual, CreatedBy: "alice"}))
	}
	var got []domain.Idea
	plan := planOf(t, s, tr, "FROM idea", func() (err error) {
		got, err = s.ListIdeas(c, store.IdeaFilter{Limit: 2})
		return err
	})
	if len(got) != 2 {
		t.Fatalf("%d ideas, want 2", len(got))
	}
	if !strings.Contains(plan, "using idea_created_idx on idea") || strings.Contains(plan, "Sort") {
		t.Errorf("ideas not read in list order:\n%s", plan)
	}
}
