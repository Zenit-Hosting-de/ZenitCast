package web

import (
	"context"
	"sync"
	"testing"
	"time"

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
