package audit

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store/storetest"
)

type memInserter struct {
	entries []domain.AuditEntry
	err     error
}

func (m *memInserter) InsertAudit(_ context.Context, e *domain.AuditEntry) error {
	if m.err != nil {
		return m.err
	}
	m.entries = append(m.entries, *e)
	return nil
}

func TestLog(t *testing.T) {
	m := &memInserter{}
	l := New(m, nil)
	if err := l.Log(context.Background(), "alice", ActionConfigUpdate, TargetConfig, "brand", map[string]int{"version": 2}); err != nil {
		t.Fatal(err)
	}
	if err := l.Log(context.Background(), "", ActionLogout, "", "", nil); err != nil {
		t.Fatal(err)
	}
	if len(m.entries) != 2 {
		t.Fatalf("entries = %d", len(m.entries))
	}
	e := m.entries[0]
	if e.Actor != "alice" || e.TargetID != "brand" || string(e.Details) != `{"version":2}` || e.CreatedAt.IsZero() {
		t.Fatalf("unexpected entry %+v", e)
	}
	if m.entries[1].Actor != "system" || m.entries[1].Details != nil {
		t.Fatalf("unexpected entry %+v", m.entries[1])
	}

	m.err = errors.New("db down")
	if err := l.Log(context.Background(), "a", "x", "", "", json.RawMessage(`{}`)); err == nil {
		t.Fatal("expected error")
	}
	var nilLogger *Logger
	if err := nilLogger.Log(context.Background(), "a", "x", "", "", nil); err != nil {
		t.Fatal(err)
	}
}

func TestLogStore(t *testing.T) {
	st := storetest.New(t)
	l := New(st, nil)
	ctx := context.Background()
	if err := l.Log(ctx, "bob", ActionLogin, TargetUser, "u1", map[string]string{"ip": "10.0.0.1"}); err != nil {
		t.Fatal(err)
	}
	got, err := st.ListAudit(ctx, 10, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Action != ActionLogin || got[0].Actor != "bob" {
		t.Fatalf("unexpected audit rows %+v", got)
	}
}

func TestLogOmitsDetailsFromSlogAndHandlesEdgeCases(t *testing.T) {
	var buf bytes.Buffer
	m := &memInserter{}
	l := New(m, slog.New(slog.NewTextHandler(&buf, nil)))
	const sentinel = "SUPER-SECRET-TOKEN-VALUE-DO-NOT-LOG"

	if err := l.Log(context.Background(), "alice", ActionAccountCreate, TargetAccount, "acc-1",
		[]byte(`{"note":"`+sentinel+`"}`)); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(buf.String(), sentinel) {
		t.Fatalf("slog output leaked details payload: %s", buf.String())
	}
	if string(m.entries[0].Details) != `{"note":"`+sentinel+`"}` {
		t.Fatalf("raw []byte details not preserved: %s", m.entries[0].Details)
	}

	// Unmarshalable details must return error without inserting a partial row.
	if err := l.Log(context.Background(), "alice", ActionConfigUpdate, TargetConfig, "k", make(chan int)); err == nil {
		t.Fatal("expected marshal error")
	}
	if len(m.entries) != 1 {
		t.Fatalf("marshal error must not insert row, got %d", len(m.entries))
	}

	// Record with explicit timestamp preserves CreatedAt; nil logger is a no-op.
	ts := time.Date(2026, 2, 3, 4, 5, 6, 0, time.UTC)
	if err := l.Record(context.Background(), &domain.AuditEntry{
		Action: ActionLogout, CreatedAt: ts,
	}); err != nil {
		t.Fatal(err)
	}
	if m.entries[1].Actor != "system" || !m.entries[1].CreatedAt.Equal(ts) {
		t.Fatalf("unexpected recorded entry: %+v", m.entries[1])
	}
	var nilLogger *Logger
	if err := nilLogger.Record(context.Background(), &domain.AuditEntry{Action: ActionLogout}); err != nil {
		t.Fatalf("nil logger Record: %v", err)
	}

	// Invalid raw JSON must fail without inserting a row or logging the payload.
	buf.Reset()
	before := len(m.entries)
	if err := l.Log(context.Background(), "alice", ActionConfigUpdate, TargetConfig, "k", json.RawMessage(`{bad-`+sentinel)); err == nil {
		t.Fatal("expected error for invalid json.RawMessage")
	}
	if err := l.Log(context.Background(), "alice", ActionConfigUpdate, TargetConfig, "k", []byte(`{bad-`+sentinel)); err == nil {
		t.Fatal("expected error for invalid []byte JSON")
	}
	if len(m.entries) != before {
		t.Fatalf("invalid JSON inserted row: got %d want %d", len(m.entries), before)
	}
	if strings.Contains(buf.String(), sentinel) {
		t.Fatalf("slog output leaked invalid JSON payload: %s", buf.String())
	}
}
