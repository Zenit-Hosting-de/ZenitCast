package web

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/jobs"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/llm"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/sessions"
)

func TestNewlyEnabled(t *testing.T) {
	before := llm.Config{Adapters: map[string]llm.AdapterConfig{
		"a": {Enabled: true}, "b": {Enabled: false}, "c": {Enabled: true},
	}}
	after := llm.Config{Adapters: map[string]llm.AdapterConfig{
		"a": {Enabled: true}, "b": {Enabled: true}, "c": {Enabled: false}, "d": {Enabled: true}, "e": {},
	}}
	if got := newlyEnabled(before, after); !slices.Equal(got, []string{"b", "d"}) {
		t.Fatalf("newlyEnabled = %v", got)
	}
}

type probeCall struct {
	id  string
	env map[string]string
}

func TestProbeAfterLLMConfigChange(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	var mu sync.Mutex
	var calls []probeCall
	failFirst := map[string]bool{"extra": true}
	e.srv.probeDelay, e.srv.probeRetry = 0, 10*time.Millisecond
	e.srv.probe = func(_ context.Context, id string, env map[string]string) (*jobs.AdapterStateUpdate, error) {
		mu.Lock()
		defer mu.Unlock()
		calls = append(calls, probeCall{id, env})
		if failFirst[id] {
			failFirst[id] = false
			return nil, errors.New("sessions: unbekannter Adapter")
		}
		return &jobs.AdapterStateUpdate{Adapter: id, Health: domain.HealthUp}, nil
	}
	ids := func() []string {
		e.srv.waitBackground()
		mu.Lock()
		defer mu.Unlock()
		out := make([]string, 0, len(calls))
		for _, c := range calls {
			out = append(out, c.id)
		}
		calls = nil
		return out
	}
	if c, raw, _ := e.req("PUT", "/api/llm/adapters/claude/token", map[string]string{"token": "sk-probe"}, true); c != 204 {
		t.Fatalf("put token: %d %s", c, raw)
	}
	put := func(mutate func(adapters map[string]any)) {
		t.Helper()
		doc, err := e.srv.opts.Settings.Get(ctx, "llm")
		if err != nil {
			t.Fatal(err)
		}
		var data map[string]any
		if err := json.Unmarshal(doc.Data, &data); err != nil {
			t.Fatal(err)
		}
		mutate(data["adapters"].(map[string]any))
		if c, raw, _ := e.req("PUT", "/api/config/llm", map[string]any{"data": data, "version": doc.Version}, true); c != 200 {
			t.Fatalf("put llm: %d %s", c, raw)
		}
	}

	// Disabling an adapter probes nothing.
	put(func(a map[string]any) { a["claude"].(map[string]any)["enabled"] = false })
	if got := ids(); len(got) != 0 {
		t.Fatalf("probed after disabling: %v", got)
	}
	// Enabling it probes it with the stored token.
	mu.Lock()
	calls = nil
	mu.Unlock()
	put(func(a map[string]any) { a["claude"].(map[string]any)["enabled"] = true })
	e.srv.waitBackground()
	mu.Lock()
	if len(calls) != 1 || calls[0].id != "claude" || calls[0].env["CLAUDE_CODE_OAUTH_TOKEN"] != "sk-probe" {
		mu.Unlock()
		t.Fatalf("probe after enabling: %+v", calls)
	}
	calls = nil
	mu.Unlock()
	if st, err := e.st.GetAdapterState(ctx, "claude"); err != nil || st.Health != domain.HealthUp {
		t.Fatalf("state not stored: %+v %v", st, err)
	}
	// A new enabled adapter is probed; a rejected probe is retried.
	put(func(a map[string]any) {
		a["extra"] = map[string]any{"preset": "claude", "enabled": true}
		a["idle"] = map[string]any{"preset": "claude", "enabled": false}
	})
	if got := ids(); !slices.Equal(got, []string{"extra", "extra"}) {
		t.Fatalf("probe of new adapter: %v", got)
	}
	// Other documents do not probe.
	doc, _ := e.srv.opts.Settings.Get(ctx, "general")
	if c, raw, _ := e.req("PUT", "/api/config/general", map[string]any{"data": doc.Data, "version": doc.Version}, true); c != 200 {
		t.Fatalf("put general: %d %s", c, raw)
	}
	if got := ids(); len(got) != 0 {
		t.Fatalf("probed after general change: %v", got)
	}
	// Without a worker the probe is given up at once.
	e.srv.probe = func(context.Context, string, map[string]string) (*jobs.AdapterStateUpdate, error) {
		mu.Lock()
		defer mu.Unlock()
		calls = append(calls, probeCall{id: "x"})
		return nil, sessions.ErrWorkerUnavailable
	}
	put(func(a map[string]any) { a["idle"].(map[string]any)["enabled"] = true })
	if got := ids(); len(got) != 1 {
		t.Fatalf("retried without worker: %v", got)
	}
}
