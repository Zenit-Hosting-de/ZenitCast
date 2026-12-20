package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"sync/atomic"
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

func TestPoolDiagnosticsAndConcurrentConfigureCallList(t *testing.T) {
	fake := mcptest.NewFakeServer(mcptest.ToolDef{Name: "gen_img", Description: "image"})
	srv := fake.StartHTTP()
	defer fake.Close()

	pool := NewPool(PoolOptions{
		HTTPClientOverride: srv.Client(),
	})
	defer pool.Close()

	cfgV1 := []ServerConfig{{
		ID:           "srv-1",
		Name:         "Primary",
		Enabled:      true,
		Transport:    TransportStreamableHTTP,
		URL:          srv.URL + "/mcp",
		AllowedTools: []string{"gen_img"},
	}}
	cfgV2 := []ServerConfig{{
		ID:           "srv-1",
		Name:         "Primary v2",
		Enabled:      true,
		Transport:    TransportStreamableHTTP,
		URL:          srv.URL + "/mcp",
		AllowedTools: []string{"gen_img"},
	}}

	pool.Configure(cfgV1)
	ctx := context.Background()

	st, err := pool.Probe(ctx, "srv-1")
	if err != nil {
		t.Fatalf("Probe failed: %v", err)
	}
	if st.ProtocolVersion != "2025-03-26" || st.ServerName != "fake-mcp" || st.ServerVersion != "1.0" {
		t.Fatalf("unexpected diagnostics from Pool.Probe: %+v", st)
	}
	list := pool.ListServers(ctx)
	if len(list) != 1 || list[0].ServerName != "fake-mcp" || list[0].ProtocolVersion != "2025-03-26" {
		t.Fatalf("expected diagnostics propagated to ListServers, got %+v", list)
	}
	raw, err := json.Marshal(list[0])
	if err != nil {
		t.Fatalf("marshal ServerStatus: %v", err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("unmarshal ServerStatus: %v", err)
	}
	if decoded["protocolVersion"] != "2025-03-26" || decoded["serverName"] != "fake-mcp" || decoded["serverVersion"] != "1.0" {
		t.Fatalf("expected diagnostic JSON keys, got %+v", decoded)
	}

	// Stress concurrent CallTool + Configure + ListServers.
	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(3)
		go func() {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				_, _ = pool.CallTool(ctx, "srv-1", "gen_img", map[string]any{"prompt": "stress"})
			}
		}()
		go func(id int) {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				if (j+id)%2 == 0 {
					pool.Configure(cfgV1)
				} else {
					pool.Configure(cfgV2)
				}
			}
		}(i)
		go func() {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				_ = pool.ListServers(ctx)
			}
		}()
	}
	wg.Wait()
}

type noopPoolTransport struct{}

func (n *noopPoolTransport) Call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	return json.RawMessage(`{"protocolVersion":"2025-03-26","capabilities":{},"serverInfo":{"name":"s","version":"1"}}`), nil
}
func (n *noopPoolTransport) Notify(ctx context.Context, method string, params any) error { return nil }
func (n *noopPoolTransport) Close() error                                                { return nil }

func TestPoolStaleSecretDoesNotOverwriteNewerClient(t *testing.T) {
	var callNum atomic.Int32
	firstEntered := make(chan struct{})
	releaseFirst := make(chan struct{})

	pool := NewPool(PoolOptions{
		SecretFunc: func(ctx context.Context, serverID string) (ServerSecret, error) {
			n := callNum.Add(1)
			if n == 1 {
				close(firstEntered)
				<-releaseFirst
				return ServerSecret{Token: "old-secret"}, nil
			}
			return ServerSecret{Token: "new-secret"}, nil
		},
		TransportFactory: func(ServerConfig, ServerSecret) (Transport, error) {
			return &noopPoolTransport{}, nil
		},
	})
	defer pool.Close()

	pool.Configure([]ServerConfig{{
		ID:        "srv-gen",
		Name:      "Gen",
		Enabled:   true,
		Transport: TransportStreamableHTTP,
		URL:       "https://example.com/mcp",
	}})

	ctx := context.Background()
	var c1 *Client
	var err1 error
	done1 := make(chan struct{})
	go func() {
		defer close(done1)
		c1, _, err1 = pool.clientFor(ctx, "srv-gen")
	}()

	<-firstEntered
	c2, _, err2 := pool.clientFor(ctx, "srv-gen")
	if err2 != nil {
		t.Fatalf("second clientFor failed: %v", err2)
	}
	close(releaseFirst)
	<-done1
	if err1 != nil {
		t.Fatalf("first clientFor failed: %v", err1)
	}
	if c1 != c2 {
		t.Fatal("stale secret call replaced or diverged from newer client")
	}
	pool.mu.Lock()
	gotSecret := pool.entries["srv-gen"].secret.Token
	pool.mu.Unlock()
	if gotSecret != "new-secret" {
		t.Fatalf("entry secret = %q, want new-secret", gotSecret)
	}
	c2.mu.Lock()
	closed := c2.closed
	c2.mu.Unlock()
	if closed {
		t.Fatal("newer client was prematurely closed by stale secret read")
	}
}
