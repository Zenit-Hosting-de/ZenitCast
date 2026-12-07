package schedule_test

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/schedule"
)

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (w *syncBuffer) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.b.Write(p)
}

func (w *syncBuffer) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.b.String()
}

// A database error rolls back the whole chunk, logs the affected
// recurrences and leaves their cursors, so the next run creates the entries.
func TestMaterializeErrorLogsAffectedRecurrences(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	var logs syncBuffer
	s := e.service(func(c *schedule.Config) {
		c.Logger = slog.New(slog.NewTextHandler(&logs, nil))
		c.Horizon = 14 * 24 * time.Hour
	})
	ctx := context.Background()
	d := e.approvedDraft()
	at := e.clock.Now().Add(time.Hour)
	if _, err := s.Schedule(ctx, d.ID, schedule.Request{PlannedAt: &at, RRule: "FREQ=DAILY"}, "rita"); err != nil {
		t.Fatal(err)
	}
	recs, err := e.st.ListRecurrencesByDraft(ctx, d.ID)
	if err != nil || len(recs) != 1 {
		t.Fatalf("recurrences %v %v", recs, err)
	}
	if _, err := e.st.Pool().Exec(ctx, `CREATE FUNCTION fail_insert() RETURNS trigger LANGUAGE plpgsql AS
		$$ BEGIN RAISE EXCEPTION 'injected failure'; END $$;
		CREATE TRIGGER fail_insert BEFORE INSERT ON schedule_entry FOR EACH ROW EXECUTE FUNCTION fail_insert();`); err != nil {
		t.Fatal(err)
	}
	e.clock.Advance(3 * 24 * time.Hour)
	if n, err := s.MaterializeRecurrences(ctx); err == nil || n != 0 {
		t.Fatalf("created %d, err %v; want an error and nothing created", n, err)
	}
	out := logs.String()
	if !strings.Contains(out, "chunk rolled back") || !strings.Contains(out, recs[0].ID.String()) {
		t.Fatalf("log does not name the affected recurrence:\n%s", out)
	}
	if _, err := e.st.Pool().Exec(ctx, `DROP TRIGGER fail_insert ON schedule_entry`); err != nil {
		t.Fatal(err)
	}
	if n, err := s.MaterializeRecurrences(ctx); err != nil || n != 3 {
		t.Fatalf("after recovery created %d, err %v; want 3", n, err)
	}
}
