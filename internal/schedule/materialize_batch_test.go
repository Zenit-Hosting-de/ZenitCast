package schedule_test

import (
	"context"
	"fmt"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish/publishtest"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/schedule"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store/storetest"
)

// countingTracer counts the statements sent to the database.
type countingTracer struct{ n atomic.Int64 }

func (c *countingTracer) TraceQueryStart(ctx context.Context, _ *pgx.Conn, _ pgx.TraceQueryStartData) context.Context {
	c.n.Add(1)
	return ctx
}

func (c *countingTracer) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

// newTracedEnv is newEnv with a store whose statements are counted.
func newTracedEnv(t *testing.T) (*env, *countingTracer) {
	t.Helper()
	rdb, prefix := newRedis(t)
	_, url := storetest.NewUnmigrated(t)
	ctx := context.Background()
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		t.Fatal(err)
	}
	tr := &countingTracer{}
	cfg.ConnConfig.Tracer = tr
	st, err := store.OpenConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(st.Close)
	if err := st.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	acc := &domain.PlatformAccount{Platform: platform, DisplayName: "Test"}
	if err := st.CreatePlatformAccount(ctx, acc); err != nil {
		t.Fatal(err)
	}
	conn := publishtest.New(platform)
	return &env{
		t: t, st: st, rdb: rdb, prefix: prefix, conn: conn, reg: publish.NewRegistry(conn), account: acc,
		clock: &fakeClock{t: time.Date(2026, 12, 7, 9, 0, 0, 0, time.UTC)},
	}, tr
}

type occKey struct {
	rec uuid.UUID
	at  int64
}

func recurrenceEntries(t *testing.T, st *store.Store) map[occKey]bool {
	t.Helper()
	rows, err := st.Pool().Query(context.Background(), `SELECT recurrence_id, planned_at FROM schedule_entry WHERE recurrence_id IS NOT NULL`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := map[occKey]bool{}
	for rows.Next() {
		var id uuid.UUID
		var at time.Time
		if err := rows.Scan(&id, &at); err != nil {
			t.Fatal(err)
		}
		out[occKey{id, at.Unix()}] = true
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// Materialising many recurrences takes a bounded number of statements (one
// insert and one cursor update per chunk instead of several round trips per
// recurrence and occurrence) and creates exactly the entries the
// per-recurrence rules give: occurrences after the later of now and the
// cursor (or the latest entry without cursor) up to the horizon, across DST
// changes, with until and count limits.
func TestMaterializeManyRecurrencesBoundedQueries(t *testing.T) {
	t.Parallel()
	e, tr := newTracedEnv(t)
	const horizon = 120 * 24 * time.Hour // crosses the March DST changes
	s := e.service(func(c *schedule.Config) { c.Horizon = horizon })
	ctx := context.Background()
	d := e.approvedDraft()
	at := e.clock.Now().Add(time.Hour)
	if _, err := s.Schedule(ctx, d.ID, schedule.Request{PlannedAt: &at, RRule: "FREQ=WEEKLY;BYDAY=MO"}, "rita"); err != nil {
		t.Fatal(err)
	}

	berlin := berlin(t)
	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	rules := []struct {
		rule string
		loc  *time.Location
	}{
		{"FREQ=WEEKLY;BYDAY=MO", berlin},
		{"FREQ=WEEKLY;BYDAY=SU;BYHOUR=2;BYMINUTE=30", berlin}, // 2027-03-28 02:30 does not exist
		{"FREQ=WEEKLY;BYDAY=SU;BYHOUR=1;BYMINUTE=30", ny},
		{"FREQ=MONTHLY;BYMONTHDAY=31", berlin},
		{"FREQ=DAILY;COUNT=5", time.UTC},
		{"FREQ=WEEKLY;BYDAY=TU,FR", ny},
	}
	const n = 1100 // three chunks
	start := time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)
	for i := 0; i < n; i++ {
		r := rules[i%len(rules)]
		var until *time.Time
		if i%5 == 0 {
			until = ptr(start.Add(time.Duration(30+i%60) * 24 * time.Hour))
		}
		rec, err := schedule.BuildRecurrence(r.rule, start.Add(time.Duration(i%97)*time.Minute), r.loc, until, nil)
		if err != nil {
			t.Fatal(err)
		}
		rec.DraftID = d.ID
		if err := e.st.CreateRecurrence(ctx, &rec); err != nil {
			t.Fatal(err)
		}
		if i%7 == 0 {
			// An entry without cursor: only later occurrences are created.
			times, err := schedule.Occurrences(rec, start, start.Add(40*24*time.Hour))
			if err != nil || len(times) == 0 {
				t.Fatalf("occurrences %v %v", times, err)
			}
			x := domain.ScheduleEntry{DraftID: d.ID, RecurrenceID: &rec.ID, PlannedAt: times[len(times)/2]}
			if err := e.st.CreateScheduleEntry(ctx, &x); err != nil {
				t.Fatal(err)
			}
		}
	}

	for round, advance := range []time.Duration{0, 10 * 24 * time.Hour} {
		e.clock.Advance(advance)
		now := e.clock.Now().UTC()
		recs, err := e.st.ListRecurrencesByDraft(ctx, d.ID)
		if err != nil {
			t.Fatal(err)
		}
		if len(recs) != n+1 {
			t.Fatalf("%d recurrences", len(recs))
		}
		// The expectation follows the per-recurrence rules with the cursor
		// as RecurrenceProgress reports it.
		before := recurrenceEntries(t, e.st)
		want := map[occKey]bool{}
		wantCursor := map[uuid.UUID]time.Time{}
		for _, r := range recs {
			_, last, err := e.st.RecurrenceProgress(ctx, r.ID)
			if err != nil {
				t.Fatal(err)
			}
			from := now
			if last != nil && !last.Before(from) {
				from = last.Add(time.Second)
			}
			times, err := schedule.Occurrences(r, from, now.Add(horizon))
			if err != nil {
				t.Fatal(err)
			}
			for _, x := range times {
				if k := (occKey{r.ID, x.Unix()}); !before[k] {
					want[k] = true
				}
			}
			if len(times) > 0 {
				wantCursor[r.ID] = times[len(times)-1]
			} else if last != nil {
				wantCursor[r.ID] = *last
			}
		}
		if len(want) == 0 {
			t.Fatalf("round %d: nothing to materialise", round)
		}

		tr.n.Store(0)
		created, err := s.MaterializeRecurrences(ctx)
		queries := tr.n.Load()
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("round %d: %d recurrences, %d entries, %d statements", round, n+1, created, queries)
		if limit := int64(1 + 4*((n+1+499)/500)); queries > limit {
			t.Errorf("round %d: %d statements, want at most %d", round, queries, limit)
		}
		if created != len(want) {
			t.Errorf("round %d: created %d, want %d", round, created, len(want))
		}
		after := recurrenceEntries(t, e.st)
		var missing, extra []string
		for k := range want {
			if !after[k] {
				missing = append(missing, fmt.Sprint(k.rec, time.Unix(k.at, 0).UTC()))
			}
		}
		for k := range after {
			if !before[k] && !want[k] {
				extra = append(extra, fmt.Sprint(k.rec, time.Unix(k.at, 0).UTC()))
			}
		}
		slices.Sort(missing)
		slices.Sort(extra)
		if len(missing) > 0 || len(extra) > 0 {
			t.Fatalf("round %d: missing %d %v, extra %d %v", round, len(missing), head(missing), len(extra), head(extra))
		}
		for _, r := range recs {
			_, last, err := e.st.RecurrenceProgress(ctx, r.ID)
			if err != nil {
				t.Fatal(err)
			}
			w, ok := wantCursor[r.ID]
			if ok != (last != nil) || (ok && !last.Equal(w)) {
				t.Fatalf("round %d: cursor of %s is %v, want %v", round, r.ID, last, w)
			}
		}
		// Running again creates nothing.
		if again, err := s.MaterializeRecurrences(ctx); err != nil || again != 0 {
			t.Fatalf("round %d: second run created %d (%v)", round, again, err)
		}
	}
}

func head(s []string) []string { return s[:min(len(s), 5)] }

// Occurrences of a recurrence deleted in the meantime (its draft was
// unscheduled) are skipped instead of failing the whole batch, and an
// occurrence not after the current cursor is not created again.
func TestCreateRecurrenceEntriesSkipsDeletedAndMaterialized(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	s := e.service()
	ctx := context.Background()
	d := e.approvedDraft()
	at := e.clock.Now().Add(time.Hour)
	entries, err := s.Schedule(ctx, d.ID, schedule.Request{PlannedAt: &at, RRule: "FREQ=DAILY"}, "rita")
	if err != nil {
		t.Fatal(err)
	}
	rec := *entries[0].RecurrenceID
	last := entries[len(entries)-1]
	// Moved by hand: the cursor still covers its original time.
	if _, err := s.Reschedule(ctx, last.ID, last.PlannedAt.Add(-18*time.Hour), "rita"); err != nil {
		t.Fatal(err)
	}
	next := last.PlannedAt.Add(24 * time.Hour)
	got, err := e.st.CreateRecurrenceEntries(ctx, []store.Occurrence{
		{RecurrenceID: uuid.New(), PlannedAt: next},
		{RecurrenceID: rec, PlannedAt: last.PlannedAt},
		{RecurrenceID: rec, PlannedAt: next},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || *got[0].RecurrenceID != rec || !got[0].PlannedAt.Equal(next) || got[0].DraftID != d.ID ||
		got[0].Status != domain.SchedulePlanned || got[0].CreatedAt.IsZero() {
		t.Fatalf("created %+v", got)
	}
}
