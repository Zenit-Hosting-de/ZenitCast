package store_test

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store/storetest"
)

// Audit entries written in one transaction share created_at; paging with
// the last entry as cursor must not skip the rest of such a group.
func TestListAuditPagesThroughTies(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	c := ctx(t)
	ts := time.Now().UTC().Truncate(time.Microsecond)
	want := map[uuid.UUID]bool{}
	for i := 0; i < 5; i++ {
		e := &domain.AuditEntry{Actor: "a", Action: "x", CreatedAt: ts}
		must(t, s.InsertAudit(c, e))
		want[e.ID] = true
	}
	older := &domain.AuditEntry{Actor: "a", Action: "old", CreatedAt: ts.Add(-time.Second)}
	must(t, s.InsertAudit(c, older))
	want[older.ID] = true

	var before *time.Time
	var beforeID *uuid.UUID
	seen := map[uuid.UUID]bool{}
	for page := 0; page < 10; page++ {
		got, err := s.ListAuditBefore(c, 2, before, beforeID)
		must(t, err)
		if len(got) == 0 {
			break
		}
		for _, e := range got {
			if seen[e.ID] {
				t.Fatalf("entry %s returned twice", e.ID)
			}
			seen[e.ID] = true
		}
		last := got[len(got)-1]
		before, beforeID = &last.CreatedAt, &last.ID
	}
	if len(seen) != len(want) {
		t.Fatalf("paged %d of %d entries", len(seen), len(want))
	}
}

// auditQueryTracer records the last audit_log query and its arguments.
type auditQueryTracer struct {
	mu   sync.Mutex
	sql  string
	args []any
}

func (a *auditQueryTracer) TraceQueryStart(ctx context.Context, _ *pgx.Conn, d pgx.TraceQueryStartData) context.Context {
	if strings.Contains(d.SQL, "FROM audit_log") {
		a.mu.Lock()
		a.sql, a.args = d.SQL, d.Args
		a.mu.Unlock()
	}
	return ctx
}

func (a *auditQueryTracer) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

// A cursor page must start the index scan at the cursor, not walk every
// newer entry and drop it by filter (audit_log is never pruned).
func TestListAuditCursorIsIndexBound(t *testing.T) {
	t.Parallel()
	_, url := storetest.NewUnmigrated(t)
	c := ctx(t)
	cfg, err := pgxpool.ParseConfig(url)
	must(t, err)
	tr := &auditQueryTracer{}
	cfg.ConnConfig.Tracer = tr
	s, err := store.OpenConfig(c, cfg)
	must(t, err)
	t.Cleanup(s.Close)
	must(t, s.Migrate(c))

	ts := time.Now().UTC()
	id := uuid.New()
	for _, tc := range []struct {
		name     string
		beforeID *uuid.UUID
	}{{"time only", nil}, {"time and id", &id}} {
		_, err := s.ListAuditBefore(c, 10, &ts, tc.beforeID)
		must(t, err)
		tr.mu.Lock()
		sql, args := tr.sql, tr.args
		tr.mu.Unlock()

		conn, err := s.Pool().Acquire(c)
		must(t, err)
		_, err = conn.Exec(c, `SET enable_seqscan = off; SET enable_bitmapscan = off`)
		must(t, err)
		rows, err := conn.Query(c, "EXPLAIN "+sql, args...)
		must(t, err)
		var plan []string
		for rows.Next() {
			var line string
			must(t, rows.Scan(&line))
			plan = append(plan, line)
		}
		must(t, rows.Err())
		_, err = conn.Exec(c, `RESET enable_seqscan; RESET enable_bitmapscan`)
		must(t, err)
		conn.Release()
		text := strings.Join(plan, "\n")
		if !strings.Contains(text, "Index Cond: (created_at <") {
			t.Errorf("%s: cursor is not an index condition:\n%s", tc.name, text)
		}
	}
}
