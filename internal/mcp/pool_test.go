package mcp

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/mcp/mcptest"
)

func TestPoolLifecycleProbeAndCallTool(t *testing.T) {
	fakeA := mcptest.NewFakeServer(mcptest.ToolDef{Name: "gen_img", Description: "image"})
	srvA := fakeA.StartHTTP()
	defer fakeA.Close()

	var secMu sync.Mutex
	token := "tok-v1"
	pool := NewPool(PoolOptions{
		SecretFunc: func(ctx context.Context, serverID string) (ServerSecret, error) {
			secMu.Lock()
			defer secMu.Unlock()
			return ServerSecret{Token: token}, nil
		},
		HTTPClientOverride: srvA.Client(),
	})
	defer pool.Close()

	pool.Configure([]ServerConfig{
		{
			ID:           "srv-b",
			Name:         "Disabled Server",
			Enabled:      false,
			Transport:    TransportStreamableHTTP,
			URL:          srvA.URL + "/mcp",
			AllowedTools: []string{"gen_img"},
		},
		{
			ID:           "srv-a",
			Name:         "Enabled Server",
			Enabled:      true,
			Transport:    TransportStreamableHTTP,
			URL:          srvA.URL + "/mcp",
			AllowedTools: []string{"gen_img"},
		},
	})

	ctx := context.Background()
	list := pool.ListServers(ctx)
	if len(list) != 2 || list[0].ID != "srv-a" || list[1].ID != "srv-b" {
		t.Fatalf("expected sorted [srv-a, srv-b], got %+v", list)
	}

	if _, err := pool.Probe(ctx, "missing"); !errors.Is(err, ErrServerNotFound) {
		t.Fatalf("expected ErrServerNotFound, got %v", err)
	}
	if _, err := pool.Probe(ctx, "srv-b"); !errors.Is(err, ErrServerDisabled) {
		t.Fatalf("expected ErrServerDisabled, got %v", err)
	}
	if _, err := pool.CallTool(ctx, "srv-b", "gen_img", nil); !errors.Is(err, ErrServerDisabled) {
		t.Fatalf("expected ErrServerDisabled on CallTool, got %v", err)
	}
	if _, err := pool.CallTool(ctx, "srv-a", "other_tool", nil); !errors.Is(err, ErrToolNotAllowed) {
		t.Fatalf("expected ErrToolNotAllowed, got %v", err)
	}

	st, err := pool.Probe(ctx, "srv-a")
	if err != nil || !st.Healthy {
		t.Fatalf("Probe srv-a failed: st=%+v err=%v", st, err)
	}
	if got := fakeA.LastHeaders().Get("Authorization"); got != "Bearer tok-v1" {
		t.Fatalf("expected tok-v1, got %q", got)
	}

	// Secret rotation triggers client replacement with new token.
	secMu.Lock()
	token = "tok-v2"
	secMu.Unlock()
	if _, err := pool.CallTool(ctx, "srv-a", "gen_img", map[string]any{"prompt": "hi"}); err != nil {
		t.Fatalf("CallTool after rotation failed: %v", err)
	}
	if got := fakeA.LastHeaders().Get("Authorization"); got != "Bearer tok-v2" {
		t.Fatalf("expected tok-v2 after rotation, got %q", got)
	}

	// Concurrent calls.
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = pool.CallTool(ctx, "srv-a", "gen_img", map[string]any{"prompt": "concurrent"})
			_ = pool.ListServers(ctx)
		}()
	}
	wg.Wait()

	// Remove srv-a via Configure.
	pool.Configure(nil)
	if len(pool.ListServers(ctx)) != 0 {
		t.Fatal("expected empty server list after Configure(nil)")
	}
	if _, err := pool.CallTool(ctx, "srv-a", "gen_img", nil); !errors.Is(err, ErrServerNotFound) {
		t.Fatalf("expected ErrServerNotFound after removal, got %v", err)
	}
}
