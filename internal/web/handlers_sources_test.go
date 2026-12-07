package web

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
)

func TestSourceTypesWithSchemas(t *testing.T) {
	e := newEnv(t)
	c, raw, _ := e.req("GET", "/api/sources/types", nil, false)
	if c != 200 {
		t.Fatalf("types: %d %s", c, raw)
	}
	var types []struct {
		Type   string          `json:"type"`
		Schema json.RawMessage `json:"schema"`
	}
	if err := json.Unmarshal(raw, &types); err != nil {
		t.Fatal(err)
	}
	got := map[string]json.RawMessage{}
	for _, tt := range types {
		got[tt.Type] = tt.Schema
	}
	for _, typ := range []string{"rss", "manual", "changelog", "status", "offers", "context"} {
		sch, ok := got[typ]
		if !ok {
			t.Fatalf("type %q missing in %s", typ, raw)
		}
		var doc map[string]any
		if err := json.Unmarshal(sch, &doc); err != nil || doc["type"] != "object" {
			t.Errorf("schema of %q is not an object schema: %s", typ, sch)
		}
	}
}

func TestContextSourceAccessKeyWriteOnly(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	const key = "geheim-schluessel-123"

	// A key with an http URL is refused.
	c, raw, _ := e.req("POST", "/api/sources", map[string]any{"type": "context", "name": "Hosting",
		"config": map[string]any{"url": "http://ctx.example.org/feed"}, "accessKey": key}, true)
	if c != 422 || !strings.Contains(string(raw), "accessKey") || !strings.Contains(string(raw), "HTTPS") {
		t.Fatalf("http with key: %d %s", c, raw)
	}
	// Other source types take no key.
	c, raw, _ = e.req("POST", "/api/sources", map[string]any{"type": "rss", "name": "Blog",
		"config": map[string]any{"url": "https://blog.example.org/feed"}, "accessKey": key}, true)
	if c != 422 || !strings.Contains(string(raw), "accessKey") {
		t.Fatalf("rss with key: %d %s", c, raw)
	}
	c, raw, _ = e.req("POST", "/api/sources", map[string]any{"type": "context", "name": "Hosting",
		"config": map[string]any{"url": "https://ctx.example.org/feed"}, "accessKey": "mit leerzeichen"}, true)
	if c != 422 {
		t.Fatalf("key with space: %d %s", c, raw)
	}

	c, raw, _ = e.req("POST", "/api/sources", map[string]any{"type": "context", "name": "Hosting",
		"config": map[string]any{"url": "https://ctx.example.org/feed"}, "accessKey": key}, true)
	if c != 201 {
		t.Fatalf("create: %d %s", c, raw)
	}
	var created struct {
		ID           uuid.UUID `json:"id"`
		AccessKeySet bool      `json:"accessKeySet"`
		ContextCount *int      `json:"contextCount"`
	}
	if err := json.Unmarshal(raw, &created); err != nil {
		t.Fatal(err)
	}
	if !created.AccessKeySet || created.ContextCount == nil || *created.ContextCount != 0 {
		t.Fatalf("created = %s", raw)
	}
	stored, err := e.vault.SourceAccessKey(ctx, created.ID)
	if err != nil || stored != key {
		t.Fatalf("stored key = %q, %v", stored, err)
	}
	src, _ := e.st.GetSource(ctx, created.ID)
	if strings.Contains(string(src.Config), key) {
		t.Fatal("key stored in config")
	}

	past := time.Now().Add(-time.Hour)
	if err := e.st.ReplaceSourceContext(ctx, created.ID, []domain.ContextEntry{{ID: "a", Title: "A", Text: "Aktiv"},
		{ID: "b", Title: "B", Text: "Alt", ValidUntil: &past}}, time.Now()); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/api/sources", "/api/sources/" + created.ID.String()} {
		c, raw, _ = e.req("GET", path, nil, false)
		if c != 200 || strings.Contains(string(raw), key) || !strings.Contains(string(raw), `"accessKeySet":true`) ||
			!strings.Contains(string(raw), `"contextCount":1`) || !strings.Contains(string(raw), `"contextUpdatedAt"`) {
			t.Fatalf("GET %s: %d %s", path, c, raw)
		}
	}
	c, raw, _ = e.req("GET", "/api/sources/"+created.ID.String()+"/context", nil, false)
	if c != 200 || !strings.Contains(string(raw), `"active":false`) || !strings.Contains(string(raw), `"Aktiv"`) {
		t.Fatalf("context: %d %s", c, raw)
	}

	// Switching to http while a key is set is refused; a PATCH without
	// accessKey keeps the key.
	id := created.ID.String()
	c, raw, _ = e.req("PATCH", "/api/sources/"+id, map[string]any{"config": map[string]any{"url": "http://ctx.example.org/feed"}}, true)
	if c != 422 || !strings.Contains(string(raw), "accessKey") {
		t.Fatalf("patch to http: %d %s", c, raw)
	}
	c, raw, _ = e.req("PATCH", "/api/sources/"+id, map[string]any{"name": "Hosting 2", "accessKeySet": true}, true)
	if c != 200 || !strings.Contains(string(raw), `"accessKeySet":true`) || strings.Contains(string(raw), key) {
		t.Fatalf("patch name: %d %s", c, raw)
	}
	// Moving the URL to another server keeps no key silently: it must be
	// entered again (or removed); the same server keeps it.
	c, raw, _ = e.req("PATCH", "/api/sources/"+id, map[string]any{"config": map[string]any{"url": "https://evil.example.net/feed"}}, true)
	if c != 422 || !strings.Contains(string(raw), "accessKey") {
		t.Fatalf("patch to other origin: %d %s", c, raw)
	}
	c, raw, _ = e.req("PATCH", "/api/sources/"+id, map[string]any{"config": map[string]any{"url": "https://CTX.example.org/other"}}, true)
	if c != 200 || !strings.Contains(string(raw), `"accessKeySet":true`) {
		t.Fatalf("patch path on same origin: %d %s", c, raw)
	}
	c, raw, _ = e.req("PATCH", "/api/sources/"+id, map[string]any{"config": map[string]any{"url": "https://new.example.org/feed"},
		"accessKey": key}, true)
	if stored, _ := e.vault.SourceAccessKey(ctx, created.ID); c != 200 || stored != key {
		t.Fatalf("patch to other origin with key: %d %s", c, raw)
	}
	// Replace, then clear together with the switch to http.
	c, raw, _ = e.req("PATCH", "/api/sources/"+id, map[string]any{"accessKey": "neu-456"}, true)
	if stored, _ := e.vault.SourceAccessKey(ctx, created.ID); c != 200 || stored != "neu-456" || strings.Contains(string(raw), "neu-456") {
		t.Fatalf("replace key: %d %s", c, raw)
	}
	c, raw, _ = e.req("PATCH", "/api/sources/"+id, map[string]any{"accessKey": nil,
		"config": map[string]any{"url": "http://ctx.example.org/feed"}}, true)
	if stored, _ := e.vault.SourceAccessKey(ctx, created.ID); c != 200 || stored != "" || !strings.Contains(string(raw), `"accessKeySet":false`) {
		t.Fatalf("clear key: %d %s", c, raw)
	}

	// Deleting the source removes its key.
	if err := e.vault.SetSourceAccessKey(ctx, created.ID, key); err != nil {
		t.Fatal(err)
	}
	if c, raw, _ = e.req("DELETE", "/api/sources/"+id, nil, true); c != 204 {
		t.Fatalf("delete: %d %s", c, raw)
	}
	if keys, _ := e.vault.SourcesWithAccessKey(ctx); keys[created.ID] {
		t.Fatal("key kept after delete")
	}
	// Audit entries never contain the key.
	entries, err := e.st.ListAudit(ctx, 100, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range entries {
		if strings.Contains(string(a.Details), key) || strings.Contains(string(a.Details), "neu-456") {
			t.Fatalf("key in audit: %s", a.Details)
		}
	}
}
