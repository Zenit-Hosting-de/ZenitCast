package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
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
	if got := sec.String(); got != "[REDACTED]" {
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

func TestValidateToolArgsAndAllowedGateOrder(t *testing.T) {
	schema := json.RawMessage(`{
		"type": "object",
		"properties": {
			"prompt": {"type": "string"},
			"model": {"type": "string"},
			"seed": {"type": "integer"}
		},
		"required": ["prompt", "model"]
	}`)

	tool := Tool{Name: "gen_img", InputSchema: schema}

	if err := ValidateToolArgs(tool, map[string]any{"prompt": "cat", "model": "v1"}); err != nil {
		t.Fatalf("expected valid args to pass, got %v", err)
	}
	err := ValidateToolArgs(tool, map[string]any{"seed": 42})
	if !errors.Is(err, ErrInvalidArgs) {
		t.Fatalf("expected ErrInvalidArgs, got %v", err)
	}
	if !strings.Contains(err.Error(), "prompt") || !strings.Contains(err.Error(), "model") {
		t.Fatalf("expected missing fields listed in error, got %v", err)
	}
	err = ValidateToolArgs(tool, map[string]any{"prompt": "cat", "model": nil})
	if !errors.Is(err, ErrInvalidArgs) || !strings.Contains(err.Error(), "model") {
		t.Fatalf("expected nil required arg to fail with ErrInvalidArgs, got %v", err)
	}
	if err := ValidateToolArgs(Tool{Name: "no_schema"}, nil); err != nil {
		t.Fatalf("expected tool without schema to pass, got %v", err)
	}
	if err := ValidateToolArgs(Tool{Name: "bad_schema", InputSchema: json.RawMessage(`{bad`)}, nil); err != nil {
		t.Fatalf("expected malformed schema to be ignored, got %v", err)
	}

	fake := mcptest.NewFakeServer(
		mcptest.ToolDef{Name: "gen_img", Description: "image", InputSchema: schema},
		mcptest.ToolDef{Name: "secret_tool", Description: "image", InputSchema: schema},
	)
	srv := fake.StartHTTP()
	defer fake.Close()

	client := NewClient(
		ServerConfig{
			ID:           "schema-srv",
			Enabled:      true,
			Transport:    TransportStreamableHTTP,
			URL:          srv.URL + "/mcp",
			AllowedTools: []string{"gen_img"},
		},
		ServerSecret{},
		WithHTTPClientOverride(srv.Client()),
	)
	defer client.Close()

	ctx := context.Background()
	st, err := client.Probe(ctx)
	if err != nil {
		t.Fatalf("Probe failed: %v", err)
	}
	if st.ProtocolVersion != "2025-03-26" || st.ServerName != "fake-mcp" || st.ServerVersion != "1.0" {
		t.Fatalf("expected diagnostics populated from initialize, got %+v", st)
	}

	// Disallowed tool with missing required args MUST STILL return ErrToolNotAllowed first!
	_, err = client.CallTool(ctx, "secret_tool", map[string]any{})
	if !errors.Is(err, ErrToolNotAllowed) {
		t.Fatalf("expected ErrToolNotAllowed before schema validation, got %v", err)
	}

	// Allowed tool missing required args fails with ErrInvalidArgs without hitting server.
	_, err = client.CallTool(ctx, "gen_img", map[string]any{"prompt": "only prompt"})
	if !errors.Is(err, ErrInvalidArgs) || !strings.Contains(err.Error(), "model") {
		t.Fatalf("expected ErrInvalidArgs for missing model, got %v", err)
	}
	if fake.CallCount("gen_img") != 0 {
		t.Fatalf("expected 0 server tool calls on invalid args, got %d", fake.CallCount("gen_img"))
	}

	// Valid args succeed.
	if _, err := client.CallTool(ctx, "gen_img", map[string]any{"prompt": "cat", "model": "v1"}); err != nil {
		t.Fatalf("expected valid CallTool to succeed, got %v", err)
	}
	if fake.CallCount("gen_img") != 1 {
		t.Fatalf("expected 1 server tool call, got %d", fake.CallCount("gen_img"))
	}
}

type stubCursorTransport struct {
	calls atomic.Int32
}

func (s *stubCursorTransport) Call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	switch method {
	case "initialize":
		return json.RawMessage(`{"protocolVersion":"2025-03-26","capabilities":{},"serverInfo":{"name":"stub","version":"1"}}`), nil
	case "tools/list":
		n := s.calls.Add(1)
		if n == 1 {
			return json.RawMessage(`{"tools":[{"name":"t1"}],"nextCursor":"c1"}`), nil
		}
		return json.RawMessage(`{"tools":[{"name":"t2"}],"nextCursor":"c1"}`), nil
	default:
		return nil, ErrProtocol
	}
}
func (s *stubCursorTransport) Notify(ctx context.Context, method string, params any) error { return nil }
func (s *stubCursorTransport) Close() error                                              { return nil }

func TestFetchToolsCursorCycleTerminates(t *testing.T) {
	tr := &stubCursorTransport{}
	c := NewClient(ServerConfig{ID: "cycle", Enabled: true, Transport: TransportStreamableHTTP}, ServerSecret{},
		WithTransportFactory(func(ServerConfig, ServerSecret) (Transport, error) { return tr, nil }))
	defer c.Close()

	tools, err := c.ListTools(context.Background())
	if err != nil {
		t.Fatalf("ListTools: %v", err)
	}
	if len(tools) != 2 {
		t.Fatalf("expected 2 tools before cycle stop, got %d", len(tools))
	}
	if got := tr.calls.Load(); got != 2 {
		t.Fatalf("expected 2 tools/list calls on cursor cycle, got %d", got)
	}
}

func TestRedactErrPreservesSentinels(t *testing.T) {
	c := NewClient(ServerConfig{ID: "redact", Enabled: true, Transport: TransportStreamableHTTP}, ServerSecret{Token: "top-secret-999"})
	for _, sentinel := range []error{ErrProtocol, ErrInvalidResponse, ErrMediaTooLarge} {
		err := c.redactErr(fmt.Errorf("%w: failed with top-secret-999", sentinel))
		if !errors.Is(err, sentinel) {
			t.Fatalf("expected sentinel %v preserved, got %v", sentinel, err)
		}
		if strings.Contains(err.Error(), "top-secret-999") {
			t.Fatalf("secret leaked in redacted error: %v", err)
		}
	}
}

func TestEnsureInitializedSerialized(t *testing.T) {
	var created atomic.Int32
	tr := &stubCursorTransport{}
	c := NewClient(ServerConfig{ID: "serial", Enabled: true, Transport: TransportStreamableHTTP}, ServerSecret{},
		WithTransportFactory(func(ServerConfig, ServerSecret) (Transport, error) {
			created.Add(1)
			time.Sleep(25 * time.Millisecond)
			return tr, nil
		}))
	defer c.Close()

	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := c.ensureInitialized(context.Background(), false); err != nil {
				t.Errorf("ensureInitialized: %v", err)
			}
		}()
	}
	wg.Wait()
	if got := created.Load(); got != 1 {
		t.Fatalf("expected exactly 1 transport created under concurrent init, got %d", got)
	}
}

func TestRedactErrCoversWrappedContextErrors(t *testing.T) {
	c := NewClient(ServerConfig{ID: "ctx-redact", Enabled: true, Transport: TransportStreamableHTTP}, ServerSecret{Token: "ctx-secret-777"})
	for _, sentinel := range []error{context.Canceled, context.DeadlineExceeded} {
		err := c.redactErr(fmt.Errorf("%w: failed with ctx-secret-777", sentinel))
		if !errors.Is(err, sentinel) {
			t.Fatalf("expected sentinel %v preserved, got %v", sentinel, err)
		}
		if strings.Contains(err.Error(), "ctx-secret-777") {
			t.Fatalf("secret leaked in redacted context error: %v", err)
		}
	}
}

func TestListToolsRejectsClosedClientEvenWithWarmCache(t *testing.T) {
	tr := &stubCursorTransport{}
	c := NewClient(
		ServerConfig{ID: "closed-cache", Enabled: true, Transport: TransportStreamableHTTP, CacheTTL: time.Minute},
		ServerSecret{},
		WithTransportFactory(func(ServerConfig, ServerSecret) (Transport, error) { return tr, nil }),
	)
	if _, err := c.ListTools(context.Background()); err != nil {
		t.Fatalf("warm ListTools failed: %v", err)
	}
	if err := c.Close(); err != nil {
		t.Fatalf("Close failed: %v", err)
	}
	if _, err := c.ListTools(context.Background()); !errors.Is(err, ErrProtocol) {
		t.Fatalf("expected ErrProtocol from ListTools after Close, got %v", err)
	}
}
