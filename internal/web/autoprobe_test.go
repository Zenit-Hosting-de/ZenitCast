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
	"github.com/Zenit-Hosting-de/ZenitCast/internal/sessions"
)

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
	// Storing a token probes the adapter, so the worker caches the new token.
	if got := ids(); !slices.Equal(got, []string{"claude"}) {
		t.Fatalf("probe after token change: %v", got)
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

// Close cancels a running probe and waits for it, so that no probe uses
// the store or Redis after shutdown, and starts no probes afterwards.
func TestCloseStopsProbes(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.srv.probeDelay, e.srv.probeRetry = 0, 10*time.Millisecond
	started := make(chan struct{}, 4)
	var mu sync.Mutex
	var canceled bool
	e.srv.probe = func(ctx context.Context, _ string, _ map[string]string) (*jobs.AdapterStateUpdate, error) {
		started <- struct{}{}
		<-ctx.Done() // a probe the worker does not answer
		mu.Lock()
		canceled = true
		mu.Unlock()
		return nil, ctx.Err()
	}
	setEnabled := func(on bool) {
		t.Helper()
		doc, err := e.srv.opts.Settings.Get(ctx, "llm")
		if err != nil {
			t.Fatal(err)
		}
		var data map[string]any
		if err := json.Unmarshal(doc.Data, &data); err != nil {
			t.Fatal(err)
		}
		data["adapters"].(map[string]any)["claude"].(map[string]any)["enabled"] = on
		if c, raw, _ := e.req("PUT", "/api/config/llm", map[string]any{"data": data, "version": doc.Version}, true); c != 200 {
			t.Fatalf("put llm: %d %s", c, raw)
		}
	}
	setEnabled(false)
	setEnabled(true)
	select {
	case <-started:
	case <-time.After(10 * time.Second):
		t.Fatal("probe did not start")
	}

	done := make(chan struct{})
	go func() { e.srv.Close(); close(done) }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("Close did not stop the running probe")
	}
	mu.Lock()
	if !canceled {
		t.Error("probe context was not canceled")
	}
	mu.Unlock()

	// No probe starts after Close.
	setEnabled(false)
	setEnabled(true)
	e.srv.waitBackground()
	select {
	case <-started:
		t.Fatal("probe started after Close")
	default:
	}
}

func TestAutoProbeCancelledWhenDisabledOrSuperseded(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.srv.probeDelay, e.srv.probeRetry = 0, 10*time.Millisecond

	started := make(chan struct{}, 2)
	canceled := make(chan struct{}, 2)
	e.srv.probe = func(pctx context.Context, _ string, _ map[string]string) (*jobs.AdapterStateUpdate, error) {
		started <- struct{}{}
		<-pctx.Done()
		canceled <- struct{}{}
		return nil, pctx.Err()
	}

	setEnabled := func(on bool) {
		t.Helper()
		doc, err := e.srv.opts.Settings.Get(ctx, "llm")
		if err != nil {
			t.Fatal(err)
		}
		var data map[string]any
		if err := json.Unmarshal(doc.Data, &data); err != nil {
			t.Fatal(err)
		}
		data["adapters"].(map[string]any)["claude"].(map[string]any)["enabled"] = on
		if c, raw, _ := e.req("PUT", "/api/config/llm", map[string]any{"data": data, "version": doc.Version}, true); c != 200 {
			t.Fatalf("put llm: %d %s", c, raw)
		}
	}

	setEnabled(false)
	setEnabled(true)
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("first probe did not start")
	}

	// Disabling the adapter must cancel its active probe.
	setEnabled(false)
	select {
	case <-canceled:
	case <-time.After(5 * time.Second):
		t.Fatal("probe was not cancelled when adapter was disabled")
	}
	e.srv.waitBackground()
}
