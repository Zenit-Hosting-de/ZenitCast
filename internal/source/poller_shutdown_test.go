package source

import (
	"context"
	"testing"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
)

// A shutdown while a poll stores its items must still enqueue the ideas of
// the items stored so far: the next poll sees them as known and never
// enqueues them again.
func TestPollerShutdownEnqueuesIdeasOfStoredItems(t *testing.T) {
	p, st, ideas := newPoller(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// Storing post-2 hangs until the shutdown cancels it.
	_, err := st.Pool().Exec(context.Background(), `
CREATE FUNCTION slow_item() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
	IF NEW.external_id = 'post-2' THEN PERFORM pg_sleep(5); END IF;
	RETURN NEW;
END $$;
CREATE TRIGGER slow_item BEFORE INSERT ON source_item FOR EACH ROW EXECUTE FUNCTION slow_item();`)
	if err != nil {
		t.Fatal(err)
	}
	fs := newFeedServer(t, 3)
	src := &domain.Source{Type: TypeRSS, Name: "Blog", Config: cfgJSON(fs.srv.URL, `,"initialItems":10`),
		Enabled: true, PollInterval: time.Hour, AutoGenerateIdeas: true}
	if err := st.CreateSource(context.Background(), src); err != nil {
		t.Fatal(err)
	}
	// Cancel once post-1 is committed and post-2 has entered pg_sleep(5),
	// so the test does not depend on fixed wall-clock startup timing.
	done := make(chan struct{})
	go func() {
		defer close(done)
		deadline := time.Now().Add(10 * time.Second)
		for time.Now().Before(deadline) {
			if ctx.Err() != nil {
				return
			}
			items, err := st.ListSourceItems(ctx, src.ID, 10)
			if err == nil && len(items) >= 1 {
				timer := time.NewTimer(150 * time.Millisecond)
				select {
				case <-timer.C:
					cancel()
				case <-ctx.Done():
					timer.Stop()
				}
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		cancel()
	}()
	defer func() {
		cancel()
		<-done
	}()
	if _, err := p.PollNow(ctx, src.ID); err == nil {
		t.Fatal("expected the poll to be cancelled")
	}
	items, err := st.ListSourceItems(context.Background(), src.ID, 10)
	if err != nil || len(items) != 1 {
		t.Fatalf("items = %d, %v", len(items), err)
	}
	ideas.mu.Lock()
	defer ideas.mu.Unlock()
	if len(ideas.items) != 1 || ideas.items[0].ID != items[0].ID {
		t.Fatalf("ideas enqueued for %d items, want the stored one", len(ideas.items))
	}
}
