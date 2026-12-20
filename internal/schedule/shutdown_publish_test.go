package schedule_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish/publishtest"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/schedule"
)

// blockingConn waits in Publish until released or its context ends, like an
// HTTP request in flight.
type blockingConn struct {
	*publishtest.Fake
	once    sync.Once
	started chan struct{}
	release chan struct{}
}

func (c *blockingConn) Publish(ctx context.Context, acc publish.Account, p publish.PostContent, key string) (publish.PublishResult, error) {
	c.once.Do(func() { close(c.started) })
	select {
	case <-c.release:
	case <-ctx.Done():
		return publish.PublishResult{}, publish.Transient(publish.CodeNetwork, "aborted", ctx.Err())
	}
	return c.Fake.Publish(ctx, acc, p, key)
}

// A shutdown while the connector call is in flight must not abort it: the
// platform has usually posted already and a retry would post again.
func TestShutdownDoesNotAbortPublishInFlight(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	conn := &blockingConn{Fake: e.conn, started: make(chan struct{}), release: make(chan struct{})}
	e.reg = publish.NewRegistry(conn)
	s := e.service()
	d := e.approvedDraft()
	at := e.clock.Now().Add(time.Minute)
	entries, err := s.Schedule(context.Background(), d.ID, schedule.Request{PlannedAt: &at}, "rita")
	if err != nil {
		t.Fatal(err)
	}
	e.clock.Advance(time.Minute)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = s.Tick(ctx)
	}()
	<-conn.started
	cancel()
	time.Sleep(50 * time.Millisecond)
	close(conn.release)
	<-done

	if got := e.entry(entries[0].ID); got.Status != domain.ScheduleDone {
		t.Fatalf("entry %s, want DONE", got.Status)
	}
	if got := e.draft(d.ID); got.Status != domain.DraftPublished {
		t.Fatalf("draft %s, want PUBLISHED", got.Status)
	}
	if n := e.conn.Published(); n != 1 {
		t.Fatalf("published %d, want 1", n)
	}
}

// Entries claimed in the same batch that have not started when shutdown
// begins go back to PLANNED, without an attempt or a publication.
func TestShutdownPutsBackUnstartedEntries(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	conn := &blockingConn{Fake: e.conn, started: make(chan struct{}), release: make(chan struct{})}
	e.reg = publish.NewRegistry(conn)
	s := e.service(func(c *schedule.Config) { c.Workers, c.ClaimBatch = 1, 3 })
	ctx := context.Background()
	var ids []domain.ScheduleEntry
	for i := range 3 {
		d := e.approvedDraft()
		at := e.clock.Now().Add(time.Minute + time.Duration(i)*time.Second)
		entries, err := s.Schedule(ctx, d.ID, schedule.Request{PlannedAt: &at}, "rita")
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, entries[0])
	}
	e.clock.Advance(2 * time.Minute)

	tctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = s.Tick(tctx)
	}()
	<-conn.started
	cancel()
	time.Sleep(50 * time.Millisecond)
	close(conn.release)
	<-done

	if got := e.entry(ids[0].ID); got.Status != domain.ScheduleDone {
		t.Fatalf("first entry %s, want DONE", got.Status)
	}
	for _, x := range ids[1:] {
		if got := e.entry(x.ID); got.Status != domain.SchedulePlanned || !got.PlannedAt.Equal(x.PlannedAt) {
			t.Fatalf("entry %s at %s, want PLANNED at %s", got.Status, got.PlannedAt, x.PlannedAt)
		}
		if pub, err := e.st.GetPublicationByIdempotencyKey(ctx, schedule.IdempotencyKey(x.ID)); err == nil {
			t.Fatalf("unstarted entry has a publication: %+v", pub)
		}
		if n, err := e.rdb.Exists(ctx, e.prefix+"schedule:attempts:"+x.ID.String()).Result(); err != nil || n != 0 {
			t.Fatalf("attempt counter exists (%d, %v)", n, err)
		}
		if score, err := e.rdb.ZScore(ctx, s.IndexKey(), x.ID.String()).Result(); err != nil || score != float64(x.PlannedAt.UnixMilli()) {
			t.Fatalf("entry not back in the index (%v, %v)", score, err)
		}
	}
	if n := e.conn.Published(); n != 1 {
		t.Fatalf("published %d, want 1", n)
	}
}
