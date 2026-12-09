package web

import (
	"context"
	"encoding/json"
	"sort"
	"testing"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
)

func TestHealthLLMHidesDetailsFromAnonymousCallers(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	cfg := e.srv.opts.Settings.LLM()
	if len(cfg.Adapters) == 0 {
		t.Fatal("seeded configuration has no adapters")
	}
	until := time.Now().Add(time.Hour).UTC().Truncate(time.Second)
	probe := time.Now().Add(-time.Minute).UTC().Truncate(time.Second)
	for id := range cfg.Adapters {
		if err := e.st.UpsertAdapterState(ctx, &domain.AdapterState{Adapter: id, InstalledVersion: "9.8.7",
			Health: domain.HealthPaused, PausedUntil: &until, LastProbeAt: &probe}); err != nil {
			t.Fatal(err)
		}
	}
	type body struct {
		Status   string                       `json:"status"`
		Adapters []map[string]json.RawMessage `json:"adapters"`
	}
	get := func(cookie string) body {
		t.Helper()
		c, raw, _ := e.reqAs(cookie, "", "GET", "/api/health/llm", nil, false)
		if c != 200 {
			t.Fatalf("health/llm: %d %s", c, raw)
		}
		var b body
		if err := json.Unmarshal(raw, &b); err != nil {
			t.Fatal(err)
		}
		if b.Status == "" || len(b.Adapters) != len(cfg.Adapters) {
			t.Fatalf("answer: %s", raw)
		}
		return b
	}
	keys := func(m map[string]json.RawMessage) []string {
		out := make([]string, 0, len(m))
		for k := range m {
			out = append(out, k)
		}
		sort.Strings(out)
		return out
	}

	for name, cookie := range map[string]string{"anonymous": "", "invalid session": "not-a-session"} {
		t.Run(name, func(t *testing.T) {
			b := get(cookie)
			for _, a := range b.Adapters {
				if k := keys(a); len(k) != 2 || k[0] != "adapter" || k[1] != "health" {
					t.Fatalf("anonymous adapter entry has %v", k)
				}
			}
		})
	}

	t.Run("logged in", func(t *testing.T) {
		tok, _, _ := e.loginAs("rita", domain.RoleReviewer)
		anon := get("")
		b := get(tok)
		if b.Status != anon.Status {
			t.Fatalf("status differs: %q vs %q", b.Status, anon.Status)
		}
		for _, a := range b.Adapters {
			var version string
			var paused time.Time
			if err := json.Unmarshal(a["version"], &version); err != nil || version != "9.8.7" {
				t.Fatalf("version %s: %v", a["version"], err)
			}
			if err := json.Unmarshal(a["pausedUntil"], &paused); err != nil || !paused.Equal(until) {
				t.Fatalf("pausedUntil %s: %v", a["pausedUntil"], err)
			}
			if _, ok := a["lastProbeAt"]; !ok {
				t.Fatal("lastProbeAt missing for a logged-in caller")
			}
			var health domain.AdapterHealth
			if err := json.Unmarshal(a["health"], &health); err != nil || health == "" {
				t.Fatalf("health %s: %v", a["health"], err)
			}
		}
	})
}
