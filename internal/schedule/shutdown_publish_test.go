package schedule_test

import (
	"context"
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
	started chan struct{}
	release chan struct{}
}

func (c *blockingConn) Publish(ctx context.Context, acc publish.Account, p publish.PostContent, key string) (publish.PublishResult, error) {
	close(c.started)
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
