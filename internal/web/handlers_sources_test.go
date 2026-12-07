package web

import (
	"encoding/json"
	"testing"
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
	for _, typ := range []string{"rss", "manual", "changelog", "status", "offers"} {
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
