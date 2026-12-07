package audit

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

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
