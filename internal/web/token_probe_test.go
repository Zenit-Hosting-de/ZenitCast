package web

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/jobs"
)

// Storing or deleting a token probes the adapter with the current token
// (or none), so the worker replaces or drops its cached token at once.
func TestTokenChangeProbesWithCurrentToken(t *testing.T) {
	e := newEnv(t)
	var mu sync.Mutex
	var calls []probeCall
	e.srv.probeDelay, e.srv.probeRetry = 0, 10*time.Millisecond
	e.srv.probe = func(_ context.Context, id string, env map[string]string) (*jobs.AdapterStateUpdate, error) {
		mu.Lock()
		defer mu.Unlock()
		calls = append(calls, probeCall{id, env})
		return &jobs.AdapterStateUpdate{Adapter: id, Health: domain.HealthUp}, nil
	}
	take := func() []probeCall {
		e.srv.waitBackground()
		mu.Lock()
		defer mu.Unlock()
		out := calls
		calls = nil
		return out
	}
	if c, raw, _ := e.req("PUT", "/api/llm/adapters/claude/token", map[string]string{"token": "sk-new"}, true); c != 204 {
		t.Fatalf("put token: %d %s", c, raw)
	}
	if got := take(); len(got) != 1 || got[0].id != "claude" || got[0].env["CLAUDE_CODE_OAUTH_TOKEN"] != "sk-new" {
		t.Fatalf("probe after put: %+v", got)
	}
	if c, raw, _ := e.req("DELETE", "/api/llm/adapters/claude/token", nil, true); c != 204 {
		t.Fatalf("delete token: %d %s", c, raw)
	}
	if got := take(); len(got) != 1 || got[0].id != "claude" || len(got[0].env) != 0 {
		t.Fatalf("probe after delete: %+v", got)
	}
}

// A failed probe stores its redacted, shortened message; an UP probe
// clears it.
func TestProbeMessageStoredAndCleared(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	var mu sync.Mutex
	next := &jobs.AdapterStateUpdate{Health: domain.HealthNotLoggedIn}
	e.srv.probeDelay, e.srv.probeRetry = 0, 10*time.Millisecond
	e.srv.probe = func(_ context.Context, id string, env map[string]string) (*jobs.AdapterStateUpdate, error) {
		mu.Lock()
		defer mu.Unlock()
		now := time.Now()
		u := *next
		u.Adapter, u.ProbedAt = id, &now
		return &u, nil
	}
	const token = "sk-very-secret-token"
	next.Message = "login required for " + token + " " + strings.Repeat("x", 400)
	if c, raw, _ := e.req("PUT", "/api/llm/adapters/claude/token", map[string]string{"token": token}, true); c != 204 {
		t.Fatalf("put token: %d %s", c, raw)
	}
	e.srv.waitBackground()
	st, err := e.st.GetAdapterState(ctx, "claude")
	if err != nil {
		t.Fatal(err)
	}
	if st.Health != domain.HealthNotLoggedIn || !strings.HasPrefix(st.LastProbeMessage, "login required for ") ||
		strings.Contains(st.LastProbeMessage, token) || utf8.RuneCountInString(st.LastProbeMessage) > 300 {
		t.Fatalf("probe message: %+v", st)
	}
	_, raw, _ := e.req("GET", "/api/llm/adapters", nil, false)
	if !strings.Contains(string(raw), `"lastProbeMessage":"login required for `) {
		t.Fatalf("adapters response lacks lastProbeMessage: %s", raw)
	}

	mu.Lock()
	next = &jobs.AdapterStateUpdate{Health: domain.HealthUp, Message: "ok"}
	mu.Unlock()
	if c, raw, _ := e.req("DELETE", "/api/llm/adapters/claude/token", nil, true); c != 204 {
		t.Fatalf("delete token: %d %s", c, raw)
	}
	e.srv.waitBackground()
	if st, err = e.st.GetAdapterState(ctx, "claude"); err != nil || st.Health != domain.HealthUp || st.LastProbeMessage != "" {
		t.Fatalf("after UP: %+v %v", st, err)
	}
}
