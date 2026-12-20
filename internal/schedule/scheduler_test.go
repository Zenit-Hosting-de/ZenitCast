package schedule_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/schedule"
)

// When CreatePublication returns store.ErrConflict because another worker
// already inserted a published publication, process must finalise without
// calling UpdatePublication/Publish again (no double-posting).
func TestCreatePublicationConflictAlreadyPublishedSkipsPublish(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := context.Background()
	d := e.approvedDraft()
	at := e.clock.Now()
	var entryID uuid.UUID

	s := e.service(func(c *schedule.Config) {
		c.Accounts = schedule.AccountResolverFunc(func(rctx context.Context, p string, _ *uuid.UUID) (publish.Account, error) {
			// Runs after the initial GetPublicationByIdempotencyKey check
			// returned ErrNotFound and before CreatePublication executes.
			now := e.clock.Now()
			pub := &domain.Publication{
				ScheduleEntryID: entryID,
				DraftID:         d.ID,
				Platform:        p,
				AccountID:       e.account.ID,
				IdempotencyKey:  schedule.IdempotencyKey(entryID),
				Status:          domain.PublicationPublished,
				ExternalPostID:  "already-posted-1",
				ExternalURL:     "https://example.org/already-posted-1",
				PublishedAt:     &now,
				CreatedAt:       now,
				Attempts:        1,
			}
			if err := e.st.CreatePublication(rctx, pub); err != nil {
				t.Errorf("insert conflicting publication: %v", err)
			}
			return publish.Account{ID: e.account.ID, Platform: p, DisplayName: "Test", Credentials: []byte(`{}`)}, nil
		})
	})

	entries, err := s.Schedule(ctx, d.ID, schedule.Request{PlannedAt: &at}, "rita")
	if err != nil {
		t.Fatal(err)
	}
	entryID = entries[0].ID

	if _, err := s.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	if n := e.conn.Published(); n != 0 {
		t.Fatalf("published %d, want 0 (double-post prevented)", n)
	}
	if got := e.entry(entryID); got.Status != domain.ScheduleDone {
		t.Fatalf("entry %s, want DONE", got.Status)
	}
	if got := e.draft(d.ID); got.Status != domain.DraftPublished {
		t.Fatalf("draft %s, want PUBLISHED", got.Status)
	}
	pub, err := e.st.GetPublicationByIdempotencyKey(ctx, schedule.IdempotencyKey(entryID))
	if err != nil {
		t.Fatal(err)
	}
	if pub.Status != domain.PublicationPublished || pub.ExternalPostID != "already-posted-1" || pub.ExternalURL != "https://example.org/already-posted-1" {
		t.Fatalf("publication %+v", pub)
	}
}

// When CreatePublication hits store.ErrConflict and the reloaded row is still
// PENDING without an external id, a cached Redis publish result must be reused
// to finalise instead of calling Publish again.
func TestCreatePublicationConflictReusesRedisPostedResult(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := context.Background()
	d := e.approvedDraft()
	at := e.clock.Now()
	var entryID uuid.UUID

	s := e.service(func(c *schedule.Config) {
		c.Accounts = schedule.AccountResolverFunc(func(rctx context.Context, p string, _ *uuid.UUID) (publish.Account, error) {
			key := schedule.IdempotencyKey(entryID)
			raw, err := json.Marshal(map[string]string{
				"externalId": "redis-ext-1",
				"url":        "https://example.org/redis-ext-1",
			})
			if err != nil {
				t.Errorf("marshal posted result: %v", err)
			}
			if err := e.rdb.Set(rctx, e.prefix+"schedule:posted:"+key, raw, time.Hour).Err(); err != nil {
				t.Errorf("set posted result: %v", err)
			}
			pub := &domain.Publication{
				ScheduleEntryID: entryID,
				DraftID:         d.ID,
				Platform:        p,
				AccountID:       e.account.ID,
				IdempotencyKey:  key,
				Status:          domain.PublicationPending,
				CreatedAt:       e.clock.Now(),
			}
			if err := e.st.CreatePublication(rctx, pub); err != nil {
				t.Errorf("insert conflicting pending publication: %v", err)
			}
			return publish.Account{ID: e.account.ID, Platform: p, DisplayName: "Test", Credentials: []byte(`{}`)}, nil
		})
	})

	entries, err := s.Schedule(ctx, d.ID, schedule.Request{PlannedAt: &at}, "rita")
	if err != nil {
		t.Fatal(err)
	}
	entryID = entries[0].ID

	if _, err := s.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	if n := e.conn.Published(); n != 0 {
		t.Fatalf("published %d, want 0 (double-post prevented)", n)
	}
	if got := e.entry(entryID); got.Status != domain.ScheduleDone {
		t.Fatalf("entry %s, want DONE", got.Status)
	}
	pub, err := e.st.GetPublicationByIdempotencyKey(ctx, schedule.IdempotencyKey(entryID))
	if err != nil {
		t.Fatal(err)
	}
	if pub.Status != domain.PublicationPublished || pub.ExternalPostID != "redis-ext-1" || pub.ExternalURL != "https://example.org/redis-ext-1" {
		t.Fatalf("publication %+v", pub)
	}
}

// A failed ClaimDue must not advance lastPoll; otherwise the scheduler waits
// for FallbackPoll when the Redis index is empty instead of retrying on the
// next tick.
func TestTickDoesNotAdvanceLastPollOnClaimDueError(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := context.Background()
	s := e.service(func(c *schedule.Config) {
		c.FallbackPoll = time.Hour
	})

	// Prime lastPoll with a successful empty tick.
	if _, err := s.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	e.clock.Advance(2 * time.Hour)

	d := e.approvedDraft()
	at := e.clock.Now()
	entries, err := s.Schedule(ctx, d.ID, schedule.Request{PlannedAt: &at}, "rita")
	if err != nil {
		t.Fatal(err)
	}
	// Clear the Redis index so the next tick relies solely on FallbackPoll.
	if err := e.rdb.Del(ctx, s.IndexKey()).Err(); err != nil {
		t.Fatal(err)
	}

	pool := e.st.Pool()
	if _, err := pool.Exec(ctx, `
		CREATE FUNCTION fail_claim_due() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN
			IF NEW.status = 'DUE' THEN
				RAISE EXCEPTION 'simulated claim outage';
			END IF;
			RETURN NEW;
		END $$;
		CREATE TRIGGER fail_claim_due BEFORE UPDATE ON schedule_entry
			FOR EACH ROW EXECUTE FUNCTION fail_claim_due();`); err != nil {
		t.Fatal(err)
	}

	if _, err := s.Tick(ctx); err == nil {
		t.Fatal("expected Tick error when ClaimDue fails")
	}

	// Database recovers; the very next tick (well before FallbackPoll) must
	// still poll because lastPoll was not advanced on the failed ClaimDue.
	if _, err := pool.Exec(ctx, `DROP TRIGGER fail_claim_due ON schedule_entry`); err != nil {
		t.Fatal(err)
	}
	e.clock.Advance(time.Second)

	n, err := s.Tick(ctx)
	if err != nil {
		t.Fatalf("retry tick failed: %v", err)
	}
	if n != 1 {
		t.Fatalf("retry tick processed %d entries, want 1", n)
	}
	if got := e.entry(entries[0].ID); got.Status != domain.ScheduleDone {
		t.Fatalf("entry %s, want DONE", got.Status)
	}
}
