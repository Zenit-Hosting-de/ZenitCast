package store_test

import (
	"testing"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store/storetest"
)

// Review events written in one transaction (submit then auto-approve) must
// be listed in the order they were written.
func TestListReviewEventsOrderWithinTx(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	c := ctx(t)
	for i := 0; i < 20; i++ {
		d := newDraft(t, s, "mastodon", domain.DraftDraft, nil)
		must(t, s.WithTx(c, func(q *store.Store) error {
			if err := q.InsertReviewEvent(c, &domain.ReviewEvent{DraftID: d.ID, Action: "submit"}); err != nil {
				return err
			}
			return q.InsertReviewEvent(c, &domain.ReviewEvent{DraftID: d.ID, Action: "auto-approve"})
		}))
		ev, err := s.ListReviewEvents(c, d.ID)
		must(t, err)
		if len(ev) != 2 || ev[0].Action != "submit" || ev[1].Action != "auto-approve" {
			t.Fatalf("events out of order: %+v", ev)
		}
	}
}
