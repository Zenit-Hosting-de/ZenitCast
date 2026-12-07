package store_test

import (
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store/storetest"
)

// Audit entries written in one transaction share created_at; paging with
// the last entry as cursor must not skip the rest of such a group.
func TestListAuditPagesThroughTies(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	c := ctx(t)
	ts := time.Now().UTC().Truncate(time.Microsecond)
	want := map[uuid.UUID]bool{}
	for i := 0; i < 5; i++ {
		e := &domain.AuditEntry{Actor: "a", Action: "x", CreatedAt: ts}
		must(t, s.InsertAudit(c, e))
		want[e.ID] = true
	}
	older := &domain.AuditEntry{Actor: "a", Action: "old", CreatedAt: ts.Add(-time.Second)}
	must(t, s.InsertAudit(c, older))
	want[older.ID] = true

	var before *time.Time
	var beforeID *uuid.UUID
	seen := map[uuid.UUID]bool{}
	for page := 0; page < 10; page++ {
		got, err := s.ListAuditBefore(c, 2, before, beforeID)
		must(t, err)
		if len(got) == 0 {
			break
		}
		for _, e := range got {
			if seen[e.ID] {
				t.Fatalf("entry %s returned twice", e.ID)
			}
			seen[e.ID] = true
		}
		last := got[len(got)-1]
		before, beforeID = &last.CreatedAt, &last.ID
	}
	if len(seen) != len(want) {
		t.Fatalf("paged %d of %d entries", len(seen), len(want))
	}
}
