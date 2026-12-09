package schedule_test

import (
	"context"
	"testing"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/schedule"
)

// When the published result cannot be stored in the database, the result
// kept in Redis lets recovery finalise the entry without posting again.
func TestPublishResultSurvivesFailedDatabaseWrite(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := context.Background()
	s := e.service(func(c *schedule.Config) { c.PersistBackoff = time.Millisecond })
	d := e.approvedDraft()
	at := e.clock.Now()
	entries, err := s.Schedule(ctx, d.ID, schedule.Request{PlannedAt: &at}, "rita")
	if err != nil {
		t.Fatal(err)
	}

	// Every write of an external post id fails, like a database outage
	// right after the platform accepted the post.
	pool := e.st.Pool()
	if _, err := pool.Exec(ctx, `
		CREATE FUNCTION fail_publication_result() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN
			IF NEW.external_post_id <> '' THEN
				RAISE EXCEPTION 'simulated outage';
			END IF;
			RETURN NEW;
		END $$;
		CREATE TRIGGER fail_publication_result BEFORE UPDATE ON publication
			FOR EACH ROW EXECUTE FUNCTION fail_publication_result();`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	if got := e.entry(entries[0].ID); got.Status != domain.ScheduleDue {
		t.Fatalf("entry %s, want DUE (result not stored)", got.Status)
	}
	if n := e.conn.Published(); n != 1 {
		t.Fatalf("published %d, want 1", n)
	}

	// The database is back; recovery finalises from the result in Redis.
	if _, err := pool.Exec(ctx, `DROP TRIGGER fail_publication_result ON publication`); err != nil {
		t.Fatal(err)
	}
	e.clock.Advance(5 * time.Minute)
	if n, err := s.RecoverStuck(ctx); err != nil || n != 1 {
		t.Fatalf("recovered %d, %v", n, err)
	}
	if got := e.entry(entries[0].ID); got.Status != domain.ScheduleDone {
		t.Fatalf("entry %s, want DONE", got.Status)
	}
	if got := e.draft(d.ID); got.Status != domain.DraftPublished {
		t.Fatalf("draft %s, want PUBLISHED", got.Status)
	}
	pub, err := e.st.GetPublicationByIdempotencyKey(ctx, schedule.IdempotencyKey(entries[0].ID))
	if err != nil {
		t.Fatal(err)
	}
	if pub.Status != domain.PublicationPublished || pub.ExternalPostID != "fake-1" || pub.ExternalURL == "" {
		t.Fatalf("publication %+v", pub)
	}
	if n, calls := e.conn.Published(), len(e.conn.Calls()); n != 1 || calls != 1 {
		t.Fatalf("published %d with %d calls, want 1 and 1", n, calls)
	}
}
