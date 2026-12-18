package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/mcp/mcptest"
)

func TestAllowedToolsHardBlock(t *testing.T) {
	fake := mcptest.NewFakeServer(
		mcptest.ToolDef{Name: "allowed_tool"},
		mcptest.ToolDef{Name: "forbidden_tool"},
	)
	srv := fake.StartHTTP()
	defer fake.Close()

	client := NewClient(
		ServerConfig{
			ID:           "allow-test",
			Enabled:      true,
			Transport:    TransportStreamableHTTP,
			URL:          srv.URL + "/mcp",
			AllowedTools: []string{"allowed_tool"},
		},
		ServerSecret{},
		WithHTTPClientOverride(srv.Client()),
	)
	defer client.Close()

	_, err := client.CallTool(context.Background(), "forbidden_tool", map[string]any{"x": 1})
	if !errors.Is(err, ErrToolNotAllowed) {
		t.Fatalf("expected ErrToolNotAllowed, got %v", err)
	}
	// Server must NEVER even be initialized or called!
	if fake.InitCount() != 0 {
		t.Fatalf("expected 0 initialize calls, got %d", fake.InitCount())
	}
	if fake.CallCount("") != 0 {
		t.Fatalf("expected 0 tool calls, got %d", fake.CallCount(""))
	}

	// Allowed tool works.
	if _, err := client.CallTool(context.Background(), "allowed_tool", nil); err != nil {
		t.Fatalf("expected allowed_tool to succeed: %v", err)
	}
	if fake.CallCount("allowed_tool") != 1 {
		t.Fatalf("expected 1 allowed_tool call, got %d", fake.CallCount("allowed_tool"))
	}
}

func TestEmptyAllowedToolsBlocksAllCalls(t *testing.T) {
	fake := mcptest.NewFakeServer(mcptest.ToolDef{Name: "any_tool"})
	srv := fake.StartHTTP()
	defer fake.Close()

	client := NewClient(
		ServerConfig{
			ID:           "empty-allow",
			Enabled:      true,
			Transport:    TransportStreamableHTTP,
			URL:          srv.URL + "/mcp",
			AllowedTools: nil,
		},
		ServerSecret{},
		WithHTTPClientOverride(srv.Client()),
	)
	defer client.Close()

	_, err := client.CallTool(context.Background(), "any_tool", nil)
	if !errors.Is(err, ErrToolNotAllowed) {
		t.Fatalf("expected ErrToolNotAllowed for empty allowlist, got %v", err)
	}
	if fake.InitCount() != 0 || fake.CallCount("") != 0 {
		t.Fatalf("server must never be invoked when allowlist is empty (init=%d calls=%d)", fake.InitCount(), fake.CallCount(""))
	}
}

func TestListToolsCacheAndProbeRefresh(t *testing.T) {
	fake := mcptest.NewFakeServer(mcptest.ToolDef{Name: "generate_image"})
	srv := fake.StartHTTP()
	defer fake.Close()

	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	client := NewClient(
		ServerConfig{
			ID:           "cache-srv",
			Enabled:      true,
			Transport:    TransportStreamableHTTP,
			URL:          srv.URL + "/mcp",
			AllowedTools: []string{"generate_image"},
			CacheTTL:     5 * time.Minute,
		},
		ServerSecret{},
		WithHTTPClientOverride(srv.Client()),
		WithNow(func() time.Time { return now }),
	)
	defer client.Close()

	ctx := context.Background()
	if _, err := client.ListTools(ctx); err != nil {
		t.Fatalf("first ListTools failed: %v", err)
	}
	if _, err := client.ListTools(ctx); err != nil {
		t.Fatalf("second ListTools failed: %v", err)
	}
	if fake.ListCount() != 1 {
		t.Fatalf("expected cached ListTools (1 server call), got %d", fake.ListCount())
	}

	// Probe bypasses cache.
	if _, err := client.Probe(ctx); err != nil {
		t.Fatalf("Probe failed: %v", err)
	}
	if fake.ListCount() != 2 {
		t.Fatalf("expected Probe to refresh tools/list (2 server calls), got %d", fake.ListCount())
	}

	// Advance clock beyond TTL.
	now = now.Add(6 * time.Minute)
	if _, err := client.ListTools(ctx); err != nil {
		t.Fatalf("third ListTools failed: %v", err)
	}
	if fake.ListCount() != 3 {
		t.Fatalf("expected expired cache to refresh (3 server calls), got %d", fake.ListCount())
	}
}

func TestClassifyTool(t *testing.T) {
	cases := []struct {
		name     string
		tool     Tool
		mappings map[string]ToolMapping
		want     string
	}{
		{
			name:     "explicit mapping overrides heuristic",
			tool:     Tool{Name: "generate_image", Description: "looks like image"},
			mappings: map[string]ToolMapping{"generate_image": {Kind: "video"}},
			want:     "video",
		},
		{
			name: "image_to_video classifies as video",
			tool: Tool{Name: "image_to_video"},
			want: "video",
		},
		{
			name: "flux image tool",
			tool: Tool{Name: "run_flux", Description: "render artwork"},
			want: "image",
		},
		{
			name: "elevenlabs tts tool",
			tool: Tool{Name: "elevenlabs_speak"},
			want: "audio",
		},
		{
			name: "inputSchema fallback voice_id",
			tool: Tool{
				Name:        "synth",
				InputSchema: json.RawMessage(`{"type":"object","properties":{"voice_id":{"type":"string"}}}`),
			},
			want: "audio",
		},
		{
			name: "inputSchema fallback fps",
			tool: Tool{
				Name:        "make_it",
				InputSchema: json.RawMessage(`{"type":"object","properties":{"fps":{"type":"integer"}}}`),
			},
			want: "video",
		},
		{
			name: "inputSchema fallback negative_prompt",
			tool: Tool{
				Name:        "create",
				InputSchema: json.RawMessage(`{"type":"object","properties":{"negative_prompt":{"type":"string"}}}`),
			},
			want: "image",
		},
		{
			name: "unrelated utility tool",
			tool: Tool{Name: "get_weather", Description: "Returns temperature"},
			want: "",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := ClassifyTool(tc.tool, tc.mappings); got != tc.want {
				t.Fatalf("ClassifyTool(%q) = %q, want %q", tc.tool.Name, got, tc.want)
			}
		})
	}
}

func TestSecretRedaction(t *testing.T) {
	sec := ServerSecret{
		Token:   "tok-secret-1",
		Headers: map[string]string{"Authorization": "Bearer hdr-secret-2"},
		Env:     map[string]string{"API_KEY": "env-secret-3"},
	}
	if got := fmt.Sprintf("%s", sec); got != "[REDACTED]" {
		t.Fatalf("String() leaked: %q", got)
	}
	if got := fmt.Sprintf("%#v", sec); got != "[REDACTED]" {
		t.Fatalf("GoString() leaked: %q", got)
	}
	msg := "err with short=abc and long=abcdef and tok-secret-1"
	red := Redact(msg, "abc", "abcdef", "tok-secret-1")
	if strings.Contains(red, "abc") || strings.Contains(red, "def") || strings.Contains(red, "tok-secret-1") {
		t.Fatalf("Redact left fragments: %q", red)
	}
}
