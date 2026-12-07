package store_test

import (
	"testing"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store/storetest"
)

func TestDeleteAuditBeforeInBatches(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	c := ctx(t)
	now := time.Now().UTC().Truncate(time.Microsecond)
	cut := now.Add(-365 * 24 * time.Hour)
	for i := 0; i < 7; i++ {
		must(t, s.InsertAudit(c, &domain.AuditEntry{Actor: "a", Action: "old", CreatedAt: cut.Add(-time.Duration(i+1) * time.Hour)}))
	}
	keep := []*domain.AuditEntry{
		{Actor: "a", Action: "edge", CreatedAt: cut},
		{Actor: "a", Action: "new", CreatedAt: now},
	}
	for _, e := range keep {
		must(t, s.InsertAudit(c, e))
	}
	n, err := s.DeleteAuditBeforeBatch(c, cut, 3)
	if err != nil || n != 7 {
		t.Fatalf("deleted %d, %v; want 7", n, err)
	}
	got, err := s.ListAudit(c, 100, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].ID != keep[1].ID || got[1].ID != keep[0].ID {
		t.Fatalf("kept %+v", got)
	}
	if n, err := s.DeleteAuditBefore(c, cut); err != nil || n != 0 {
		t.Fatalf("second run: %d, %v", n, err)
	}
}
