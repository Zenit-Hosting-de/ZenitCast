package settings

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
)

func TestAuditLogRetention(t *testing.T) {
	// A document saved before the field existed gets the one-year default.
	var g General
	if err := json.Unmarshal([]byte(`{"timezone":"UTC"}`), &g); err != nil {
		t.Fatal(err)
	}
	g.applyDefaults()
	if g.AuditLogRetentionDays != DefaultAuditRetentionDays || g.AuditLogRetention() != 365*24*time.Hour {
		t.Fatalf("default: %+v", g)
	}
	if (General{AuditLogRetentionDays: 30}).AuditLogRetention() != 30*24*time.Hour {
		t.Fatal("configured value ignored")
	}

	s := newTestService(t, Options{Redis: redis.NewClient(&redis.Options{Addr: "127.0.0.1:1"})})
	// Very short periods are refused so a typo cannot wipe the audit trail.
	for _, doc := range []string{`{"auditLogRetentionDays":0}`, `{"auditLogRetentionDays":7}`} {
		if err := s.Validate(KeyGeneral, []byte(doc)); err == nil || !hasPath(err, "auditLogRetentionDays") {
			t.Errorf("%s: %v", doc, err)
		}
	}
	if err := s.Validate(KeyGeneral, []byte(`{"auditLogRetentionDays":730}`)); err != nil {
		t.Fatal(err)
	}
}
