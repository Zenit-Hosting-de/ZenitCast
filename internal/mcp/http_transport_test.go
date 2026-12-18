package mcp

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/mcp/mcptest"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/netguard"
)

func TestStreamableHTTPJSONHandshakeAndCall(t *testing.T) {
	fake := mcptest.NewFakeServer(mcptest.ToolDef{
		Name:        "generate_image",
		Description: "Creates a PNG image from a text prompt",
	})
	fake.SessionID = "sess-json-123"
	srv := fake.StartHTTP()
	defer fake.Close()

	client := NewClient(
		ServerConfig{
			ID:           "img-srv",
			Name:         "Image Server",
			Enabled:      true,
			Transport:    TransportStreamableHTTP,
			URL:          srv.URL + "/mcp",
			AllowedTools: []string{"generate_image"},
		},
		ServerSecret{
			Token:   "super-secret-bearer-token",
			Headers: map[string]string{"X-Custom-Key": "custom-secret-val"},
		},
		WithHTTPClientOverride(srv.Client()),
	)
	defer client.Close()

	ctx := context.Background()
	status, err := client.Probe(ctx)
	if err != nil {
		t.Fatalf("Probe failed: %v", err)
	}
	if !status.Healthy {
		t.Fatalf("expected healthy status, got %+v", status)
	}
	if !fake.Initialized() {
		t.Fatal("expected notifications/initialized to be sent")
	}
	if len(status.Tools) != 1 || status.Tools[0].Kind != "image" || !status.Tools[0].Allowed {
		t.Fatalf("unexpected tools: %+v", status.Tools)
	}

	res, err := client.CallTool(ctx, "generate_image", map[string]any{"prompt": "sunset"})
	if err != nil {
		t.Fatalf("CallTool failed: %v", err)
	}
	if !strings.Contains(res.Text, "generate_image") {
		t.Fatalf("unexpected call result text: %q", res.Text)
	}

	hdrs := fake.LastHeaders()
	if got := hdrs.Get("Authorization"); got != "Bearer super-secret-bearer-token" {
		t.Fatalf("expected Bearer auth header, got %q", got)
	}
	if got := hdrs.Get("X-Custom-Key"); got != "custom-secret-val" {
		t.Fatalf("expected custom header, got %q", got)
	}
	if got := hdrs.Get("Mcp-Session-Id"); got != "sess-json-123" {
		t.Fatalf("expected session header sess-json-123, got %q", got)
	}
	if sids := fake.ReceivedSessionIDs(); len(sids) == 0 {
		t.Fatal("expected server to receive Mcp-Session-Id on subsequent requests")
	}
}

func TestStreamableHTTPSSEHandshakeAndCall(t *testing.T) {
	fake := mcptest.NewFakeServer(mcptest.ToolDef{
		Name:        "generate_video",
		Description: "Creates a video clip",
	})
	fake.SSEMode = true
	fake.SessionID = "sess-sse-456"
	srv := fake.StartHTTP()
	defer fake.Close()

	client := NewClient(
		ServerConfig{
			ID:           "vid-srv",
			Name:         "Video SSE Server",
			Enabled:      true,
			Transport:    TransportStreamableHTTP,
			URL:          srv.URL + "/mcp",
			AllowedTools: []string{"generate_video"},
		},
		ServerSecret{Token: "sse-token"},
		WithHTTPClientOverride(srv.Client()),
	)
	defer client.Close()

	ctx := context.Background()
	st, err := client.Probe(ctx)
	if err != nil {
		t.Fatalf("Probe failed: %v", err)
	}
	if !st.Healthy || len(st.Tools) != 1 || st.Tools[0].Kind != "video" {
		t.Fatalf("unexpected status: %+v", st)
	}
	res, err := client.CallTool(ctx, "generate_video", map[string]any{"prompt": "waves"})
	if err != nil {
		t.Fatalf("CallTool failed: %v", err)
	}
	if !strings.Contains(res.Text, "generate_video") {
		t.Fatalf("unexpected result text: %q", res.Text)
	}
	if sids := fake.ReceivedSessionIDs(); len(sids) == 0 || sids[len(sids)-1] != "sess-sse-456" {
		t.Fatalf("expected Mcp-Session-Id sess-sse-456, got %v", sids)
	}
}

func TestLegacySSETransportHandshakeAndCall(t *testing.T) {
	fake := mcptest.NewFakeServer(mcptest.ToolDef{
		Name:        "tts_speak",
		Description: "Text to speech audio",
	})
	fake.SessionID = "sess-legacy-789"
	srv := fake.StartHTTP()
	defer fake.Close()

	client := NewClient(
		ServerConfig{
			ID:           "legacy-sse",
			Name:         "Legacy SSE",
			Enabled:      true,
			Transport:    TransportSSE,
			URL:          srv.URL + "/sse",
			AllowedTools: []string{"tts_speak"},
		},
		ServerSecret{},
		WithHTTPClientOverride(srv.Client()),
	)
	defer client.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	st, err := client.Probe(ctx)
	if err != nil {
		t.Fatalf("Probe failed: %v", err)
	}
	if !st.Healthy || len(st.Tools) != 1 || st.Tools[0].Kind != "audio" {
		t.Fatalf("unexpected status: %+v", st)
	}
	res, err := client.CallTool(ctx, "tts_speak", map[string]any{"text": "hello"})
	if err != nil {
		t.Fatalf("CallTool failed: %v", err)
	}
	if !strings.Contains(res.Text, "tts_speak") {
		t.Fatalf("unexpected result text: %q", res.Text)
	}
}

func TestNetguardBlocksLoopbackByDefault(t *testing.T) {
	fake := mcptest.NewFakeServer(mcptest.ToolDef{Name: "generate_image"})
	srv := fake.StartHTTP()
	defer fake.Close()

	// No HTTPClientOverride, AllowPrivate=false -> netguard MUST block 127.0.0.1!
	client := NewClient(
		ServerConfig{
			ID:           "blocked",
			Name:         "Blocked Loopback",
			Enabled:      true,
			Transport:    TransportStreamableHTTP,
			URL:          srv.URL + "/mcp",
			AllowedTools: []string{"generate_image"},
			AllowPrivate: false,
			Timeout:      3 * time.Second,
		},
		ServerSecret{},
	)
	defer client.Close()

	_, err := client.Probe(context.Background())
	if err == nil {
		t.Fatal("expected netguard to block loopback connection, got nil")
	}
	if !strings.Contains(err.Error(), netguard.ErrBlocked.Error()) && !errors.Is(err, netguard.ErrBlocked) {
		t.Fatalf("expected netguard blocked error, got: %v", err)
	}
	if fake.InitCount() != 0 {
		t.Fatalf("expected server never to receive initialize, got %d", fake.InitCount())
	}
}

func TestHTTPTimeoutAndContextCancel(t *testing.T) {
	fake := mcptest.NewFakeServer(mcptest.ToolDef{Name: "slow_tool"})
	fake.SetDelayHook(func(method string) {
		if method == "tools/call" {
			time.Sleep(500 * time.Millisecond)
		}
	})
	srv := fake.StartHTTP()
	defer fake.Close()

	client := NewClient(
		ServerConfig{
			ID:           "slow",
			Name:         "Slow Server",
			Enabled:      true,
			Transport:    TransportStreamableHTTP,
			URL:          srv.URL + "/mcp",
			AllowedTools: []string{"slow_tool"},
			Timeout:      120 * time.Millisecond,
		},
		ServerSecret{},
		WithHTTPClientOverride(srv.Client()),
	)
	defer client.Close()

	if _, err := client.Probe(context.Background()); err != nil {
		t.Fatalf("Probe should succeed before slow tool call: %v", err)
	}

	_, err := client.CallTool(context.Background(), "slow_tool", nil)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected context.DeadlineExceeded, got %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(40 * time.Millisecond)
		cancel()
	}()
	_, err = client.CallTool(ctx, "slow_tool", nil)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
}

func TestHTTPSecretRedactedInErrorResponse(t *testing.T) {
	const token = "zk_live_SUPER_SECRET_987654"
	const headerSecret = "hdr_SECRET_112233"

	mux := http.NewServeMux()
	mux.HandleFunc("/mcp", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte("denied token=" + token + " hdr=" + headerSecret))
	})
	fake := mcptest.NewFakeServer()
	srv := fake.StartHTTP()
	srv.Config.Handler = mux
	defer fake.Close()

	client := NewClient(
		ServerConfig{
			ID:        "err-srv",
			Enabled:   true,
			Transport: TransportStreamableHTTP,
			URL:       srv.URL + "/mcp",
		},
		ServerSecret{
			Token:   token,
			Headers: map[string]string{"X-Api-Key": headerSecret},
		},
		WithHTTPClientOverride(srv.Client()),
	)
	defer client.Close()

	st, err := client.Probe(context.Background())
	if err == nil {
		t.Fatal("expected error on 401")
	}
	if strings.Contains(err.Error(), token) || strings.Contains(err.Error(), headerSecret) {
		t.Fatalf("secret leaked in error: %v", err)
	}
	if strings.Contains(st.Message, token) || strings.Contains(st.Message, headerSecret) {
		t.Fatalf("secret leaked in status.Message: %v", st.Message)
	}
	if !strings.Contains(err.Error(), "[REDACTED]") {
		t.Fatalf("expected [REDACTED] marker in error: %v", err)
	}
}
