package schedule_test

import (
	"context"
	"encoding/json"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish/publishtest"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/schedule"
)

// sentMarkerConn behaves like the Discord connector: before sending it saves
// a "sent" marker, and a retry (attempt > 1) that finds the marker stops as
// uncertain instead of posting again.
type sentMarkerConn struct {
	*publishtest.Fake
	posts    atomic.Int64
	failNext atomic.Bool
}

func (c *sentMarkerConn) Publish(ctx context.Context, acc publish.Account, pc publish.PostContent, key string) (publish.PublishResult, error) {
	at, _ := publish.AttemptFrom(ctx)
	var st struct{ SentAt string }
	if at.Number > 1 && len(at.State) > 0 && json.Unmarshal(at.State, &st) == nil && st.SentAt != "" {
		return publish.PublishResult{}, publish.Permanent("uncertain", "Unklar, ob gesendet.", nil)
	}
	if err := at.SaveState(ctx, json.RawMessage(`{"sentAt":"2026-12-07T09:00:00Z"}`)); err != nil {
		return publish.PublishResult{}, err
	}
	c.posts.Add(1)
	if c.failNext.Swap(false) {
		// The request left, the answer got lost.
		return publish.PublishResult{}, publish.Transient(publish.CodeNetwork, "Verbindung abgebrochen.", errors.New("eof"))
	}
	return publish.PublishResult{ExternalID: "m1", URL: "https://example.invalid/m1"}, nil
}

// A manual retry of an entry that failed as uncertain sends again: RetryEntry
// drops the connector state of the failed run.
func TestRetryEntryClearsConnectorState(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	conn := &sentMarkerConn{Fake: publishtest.New(platform)}
	conn.failNext.Store(true)
	e.reg = publish.NewRegistry(conn)
	s := e.service(func(c *schedule.Config) {
		c.Retry = schedule.RetryPolicy{MaxAttempts: 3, InitialBackoff: time.Minute, Multiplier: 2, MaxBackoff: time.Hour}
	})
	ctx := context.Background()
	d := e.approvedDraft()
	at := e.clock.Now()
	entries, err := s.Schedule(ctx, d.ID, schedule.Request{PlannedAt: &at}, "rita")
	if err != nil {
		t.Fatal(err)
	}
	mustTick(t, s) // attempt 1: posted, answer lost
	e.clock.Advance(time.Hour)
	mustTick(t, s) // attempt 2: uncertain
	if got := e.entry(entries[0].ID); got.Status != domain.ScheduleFailed {
		t.Fatalf("entry %s, want FAILED", got.Status)
	}
	if n := conn.posts.Load(); n != 1 {
		t.Fatalf("posts before retry %d, want 1", n)
	}
	if _, err := s.RetryEntry(ctx, entries[0].ID, "rita"); err != nil {
		t.Fatal(err)
	}
	mustTick(t, s)
	if n := conn.posts.Load(); n != 2 {
		t.Fatalf("posts after manual retry %d, want 2", n)
	}
	if got := e.entry(entries[0].ID); got.Status != domain.ScheduleDone {
		t.Fatalf("entry after retry %s, want DONE", got.Status)
	}
}

// A 429 without a retry time counts as an attempt, but earlier rate-limited
// runs with a retry time stay exempt.
func TestRateLimitWithoutRetryTimeKeepsEarlierRunsExempt(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	const maxAttempts = 3
	for range maxAttempts + 2 {
		e.conn.Errors = append(e.conn.Errors, rateLimited(time.Hour))
	}
	e.conn.Errors = append(e.conn.Errors, rateLimited(0))
	s := e.service(func(c *schedule.Config) {
		c.Retry = schedule.RetryPolicy{MaxAttempts: maxAttempts, InitialBackoff: time.Minute, Multiplier: 2, MaxBackoff: time.Hour}
	})
	d := e.approvedDraft()
	at := e.clock.Now()
	entries, err := s.Schedule(context.Background(), d.ID, schedule.Request{PlannedAt: &at}, "rita")
	if err != nil {
		t.Fatal(err)
	}
	for i := range maxAttempts + 3 {
		mustTick(t, s)
		if got := e.entry(entries[0].ID); got.Status != domain.SchedulePlanned {
			t.Fatalf("run %d: entry %s, want PLANNED", i+1, got.Status)
		}
		e.clock.Advance(time.Hour + time.Second)
	}
	mustTick(t, s)
	if got := e.entry(entries[0].ID); got.Status != domain.ScheduleDone {
		t.Fatalf("entry %s, want DONE", got.Status)
	}
}

// A 403 refuses this post only: the account stays usable.
func TestForbiddenDoesNotExpireAccount(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	forbidden := publish.Permanent(publish.CodeAuth, "Keine Berechtigung.", nil)
	forbidden.Status = 403
	e.conn.Errors = []error{forbidden}
	s := e.service()
	ctx := context.Background()
	d := e.approvedDraft(e.account.ID)
	at := e.clock.Now()
	entries, err := s.Schedule(ctx, d.ID, schedule.Request{PlannedAt: &at}, "rita")
	if err != nil {
		t.Fatal(err)
	}
	mustTick(t, s)
	if got := e.entry(entries[0].ID); got.Status != domain.ScheduleFailed {
		t.Fatalf("entry %s, want FAILED", got.Status)
	}
	acc, err := e.st.GetPlatformAccount(ctx, e.account.ID)
	if err != nil {
		t.Fatal(err)
	}
	if acc.Status == "expired" {
		t.Fatal("403 marked the account expired")
	}
}
