package mcpclient

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// TestHelperMCPStdioServer is invoked as a subprocess by stdio tests when
// MCP_TEST_HELPER_MODE is set.
func TestHelperMCPStdioServer(t *testing.T) {
	mode := os.Getenv("MCP_TEST_HELPER_MODE")
	if mode == "" {
		return
	}
	defer os.Exit(0)

	secret := os.Getenv("TEST_API_KEY")
	if mode == "crash-with-secret" {
		fmt.Fprintf(os.Stderr, "fatal auth failed for key=%s Bearer %s\n", secret, secret)
		os.Exit(1)
	}

	scanner := bufio.NewScanner(os.Stdin)
	buf := make([]byte, 1024*1024)
	scanner.Buffer(buf, 1024*1024)
	enc := json.NewEncoder(os.Stdout)

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var req struct {
			JSONRPC string          `json:"jsonrpc"`
			ID      json.RawMessage `json:"id"`
			Method  string          `json:"method"`
			Params  json.RawMessage `json:"params"`
		}
		if err := json.Unmarshal([]byte(line), &req); err != nil {
			continue
		}
		if len(req.ID) == 0 {
			// Notification (e.g. notifications/initialized)
			continue
		}

		if mode == "slow" && req.Method == "tools/call" {
			time.Sleep(2 * time.Second)
		}

		switch req.Method {
		case "initialize":
			// Emit a stray server notification before responding to ensure client ignores it.
			_ = enc.Encode(map[string]any{
				"jsonrpc": "2.0",
				"method":  "notifications/message",
				"params":  map[string]any{"level": "info", "data": "booting"},
			})
			_ = enc.Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result": map[string]any{
					"protocolVersion": DefaultProtocolVersion,
					"serverInfo":      map[string]any{"name": "mock-stdio", "version": "0.1.0"},
					"capabilities":    map[string]any{"tools": map[string]any{}},
				},
			})
		case "tools/list":
			var p struct {
				Cursor string `json:"cursor"`
			}
			_ = json.Unmarshal(req.Params, &p)
			if p.Cursor == "" {
				_ = enc.Encode(map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result": map[string]any{
						"tools": []map[string]any{
							{"name": "text_to_speech", "description": "Generate audio"},
						},
						"nextCursor": "page-2",
					},
				})
			} else {
				_ = enc.Encode(map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result": map[string]any{
						"tools": []map[string]any{
							{"name": "sound_effects", "description": "Generate SFX"},
						},
					},
				})
			}
		case "tools/call":
			var p struct {
				Name      string         `json:"name"`
				Arguments map[string]any `json:"arguments"`
			}
			_ = json.Unmarshal(req.Params, &p)
			if p.Name == "leak_secret" {
				_ = enc.Encode(map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"error":   map[string]any{"code": -32000, "message": "upstream rejected " + secret},
				})
				continue
			}
			_ = enc.Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result": map[string]any{
					"content": []map[string]any{
						{"type": "text", "text": fmt.Sprintf("called %s with env=%t", p.Name, secret != "")},
					},
					"structuredContent": map[string]any{"ok": true},
				},
			})
		default:
			_ = enc.Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"error":   map[string]any{"code": -32601, "message": "method not found"},
			})
		}
	}
}

func helperStdioConfig(mode, secret string) ServerConfig {
	return ServerConfig{
		Transport: TransportStdio,
		Command:   os.Args[0],
		Args:      []string{"-test.run=TestHelperMCPStdioServer"},
		Env: map[string]string{
			"MCP_TEST_HELPER_MODE": mode,
			"TEST_API_KEY":         secret,
		},
		Secrets:          []string{secret},
		HandshakeTimeout: 5 * time.Second,
		CallTimeout:      5 * time.Second,
	}
}

func TestStdioLifecyclePaginationAndRedaction(t *testing.T) {
	ctx := context.Background()
	secret := "sk-super-secret-stdio-key-987654"
	cfg := helperStdioConfig("normal", secret)

	probe := TestConnection(ctx, cfg)
	if !probe.OK {
		t.Fatalf("probe failed: %+v", probe)
	}
	if probe.ProtocolVersion != DefaultProtocolVersion {
		t.Fatalf("protocol = %q", probe.ProtocolVersion)
	}
	if probe.ServerInfo == nil || probe.ServerInfo.Name != "mock-stdio" || probe.ServerInfo.Version != "0.1.0" {
		t.Fatalf("serverInfo = %+v", probe.ServerInfo)
	}
	if len(probe.Tools) != 2 || probe.Tools[0].Name != "text_to_speech" || probe.Tools[1].Name != "sound_effects" {
		t.Fatalf("tools = %+v", probe.Tools)
	}

	client, err := Dial(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	if _, err := client.Initialize(ctx); err != nil {
		t.Fatal(err)
	}
	res, err := client.CallTool(ctx, "text_to_speech", map[string]any{"text": "Hallo"})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Content) != 1 || res.Content[0].Text != "called text_to_speech with env=true" {
		t.Fatalf("unexpected call result: %+v", res)
	}
	if string(res.StructuredContent) != `{"ok":true}` {
		t.Fatalf("unexpected structuredContent: %s", res.StructuredContent)
	}

	// Secret in RPC error must be redacted.
	_, err = client.CallTool(ctx, "leak_secret", nil)
	if err == nil {
		t.Fatal("expected error from leak_secret")
	}
	if strings.Contains(err.Error(), secret) || !strings.Contains(err.Error(), RedactedPlaceholder) {
		t.Fatalf("secret leaked in error: %q", err.Error())
	}
}

func TestStdioCrashRedactsStderr(t *testing.T) {
	secret := "sk-crash-secret-xyz-999"
	cfg := helperStdioConfig("crash-with-secret", secret)
	probe := TestConnection(context.Background(), cfg)
	if probe.OK {
		t.Fatalf("expected crash probe to fail: %+v", probe)
	}
	if strings.Contains(probe.Error, secret) {
		t.Fatalf("stderr leaked secret: %q", probe.Error)
	}
	if !strings.Contains(probe.Error, RedactedPlaceholder) {
		t.Fatalf("expected redacted placeholder in error: %q", probe.Error)
	}
}

func TestStdioTimeout(t *testing.T) {
	cfg := helperStdioConfig("slow", "sk-slow-12345")
	cfg.CallTimeout = 150 * time.Millisecond

	client, err := Dial(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	if _, err := client.Initialize(context.Background()); err != nil {
		t.Fatal(err)
	}
	_, err = client.CallTool(context.Background(), "text_to_speech", nil)
	if !errors.Is(err, ErrTimeout) {
		t.Fatalf("expected ErrTimeout, got %v", err)
	}
}

func TestHTTPJSONAndSessionPropagation(t *testing.T) {
	const wantAuth = "Bearer sk-openart-secret-001"
	var sawSession atomic.Int32
	var sawInitialized atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != wantAuth {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = fmt.Fprintf(w, "invalid token: %s", r.Header.Get("Authorization"))
			return
		}
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params struct {
				Cursor string `json:"cursor"`
			} `json:"params"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		switch req.Method {
		case "initialize":
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set(SessionHeader, "sess-42")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result": map[string]any{
					"protocolVersion": "2025-03-26",
					"serverInfo":      map[string]any{"name": "openart-mcp", "version": "2.0"},
				},
			})
		case "notifications/initialized":
			if r.Header.Get(SessionHeader) == "sess-42" {
				sawSession.Add(1)
			}
			sawInitialized.Add(1)
			w.WriteHeader(http.StatusAccepted)
		case "tools/list":
			if r.Header.Get(SessionHeader) == "sess-42" {
				sawSession.Add(1)
			}
			w.Header().Set("Content-Type", "application/json")
			if req.Params.Cursor == "" {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result": map[string]any{
						"tools": []map[string]any{
							{"name": "generate_image", "description": "Create image", "inputSchema": map[string]any{"type": "object"}},
						},
						"nextCursor": "c2",
					},
				})
			} else {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result": map[string]any{
						"tools": []map[string]any{
							{"name": "generate_video", "description": "Create video"},
						},
					},
				})
			}
		case "tools/call":
			if r.Header.Get(SessionHeader) == "sess-42" {
				sawSession.Add(1)
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result": map[string]any{
					"content": []map[string]any{
						{"type": "image", "data": "iVBORw0KGgo=", "mimeType": "image/png"},
					},
				},
			})
		}
	}))
	defer srv.Close()

	cfg := ServerConfig{
		Transport:      TransportHTTP,
		Endpoint:       srv.URL,
		Headers:        map[string]string{"Authorization": wantAuth},
		Secrets:        []string{"sk-openart-secret-001"},
		AllowLocalhost: true,
	}

	probe := TestConnection(context.Background(), cfg)
	if !probe.OK || len(probe.Tools) != 2 || probe.ServerInfo == nil || probe.ServerInfo.Name != "openart-mcp" {
		t.Fatalf("unexpected probe: %+v", probe)
	}
	if sawInitialized.Load() != 1 || sawSession.Load() < 3 {
		t.Fatalf("session propagation failed: init=%d session=%d", sawInitialized.Load(), sawSession.Load())
	}

	// Test redaction on HTTP 401 echoing secret.
	badCfg := cfg
	badCfg.Headers = map[string]string{"Authorization": "Bearer sk-wrong-secret-777"}
	badCfg.Secrets = []string{"sk-wrong-secret-777"}
	badProbe := TestConnection(context.Background(), badCfg)
	if badProbe.OK {
		t.Fatal("expected 401 probe to fail")
	}
	if strings.Contains(badProbe.Error, "sk-wrong-secret-777") || !strings.Contains(badProbe.Error, RedactedPlaceholder) {
		t.Fatalf("secret leaked in HTTP error: %q", badProbe.Error)
	}
}

func TestHTTPSSETransport(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if req.Method == "notifications/initialized" {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
		w.Header().Set(SessionHeader, "sse-session-1")
		flusher, _ := w.(http.Flusher)

		switch req.Method {
		case "initialize":
			fmt.Fprint(w, ": keepalive comment\n\n")
			fmt.Fprint(w, "event: message\ndata: {\"jsonrpc\":\"2.0\",\"method\":\"notifications/progress\",\"params\":{}}\n\n")
			fmt.Fprintf(w, "event: message\ndata: {\"jsonrpc\":\"2.0\",\"id\":%s,\"result\":{\"protocolVersion\":\"2025-03-26\",\"serverInfo\":{\"name\":\"sse-srv\",\"version\":\"1.2\"}}}\n\n", string(req.ID))
		case "tools/list":
			fmt.Fprintf(w, "data: {\"jsonrpc\":\"2.0\",\"id\":%s,\"result\":{\"tools\":[{\"name\":\"voiceover\",\"description\":\"TTS\"}]}}\n\n", string(req.ID))
		}
		if flusher != nil {
			flusher.Flush()
		}
	}))
	defer srv.Close()

	probe := TestConnection(context.Background(), ServerConfig{
		Transport:      TransportSSE,
		Endpoint:       srv.URL,
		AllowLocalhost: true,
	})
	if !probe.OK || probe.ServerInfo == nil || probe.ServerInfo.Name != "sse-srv" || len(probe.Tools) != 1 || probe.Tools[0].Name != "voiceover" {
		t.Fatalf("SSE probe failed: %+v", probe)
	}
}

func TestHTTPSSRFBlocksLocalhostByDefault(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	probe := TestConnection(context.Background(), ServerConfig{
		Transport:      TransportHTTP,
		Endpoint:       srv.URL,
		AllowLocalhost: false,
	})
	if probe.OK {
		t.Fatal("expected SSRF guard to block localhost")
	}
	if !strings.Contains(probe.Error, "SSRF") {
		t.Fatalf("expected SSRF error message, got %q", probe.Error)
	}
}

func TestHTTPTimeout(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(500 * time.Millisecond)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	client, err := Dial(context.Background(), ServerConfig{
		Transport:        TransportHTTP,
		Endpoint:         srv.URL,
		AllowLocalhost:   true,
		HandshakeTimeout: 80 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	_, err = client.Initialize(context.Background())
	if !errors.Is(err, ErrTimeout) {
		t.Fatalf("expected ErrTimeout, got %v", err)
	}
}

func TestRedactSecrets(t *testing.T) {
	syntheticGoogleKey := "AIza" + strings.Repeat("Z", 35)
	out := RedactSecrets(
		"request failed: Authorization: Bearer eyJhbGci.12345 xi-api-key=xi_secret_abc x-goog-api-key: goog-fixture-123 https://generativelanguage.googleapis.com/v1beta/models?key=query-fixture-456&alt=media https://user:pw123@host/p raw="+syntheticGoogleKey+" custom=my-key-value",
		"my-key-value",
	)
	for _, leaked := range []string{"eyJhbGci.12345", "xi_secret_abc", "goog-fixture-123", "query-fixture-456", "pw123", syntheticGoogleKey, "my-key-value"} {
		if strings.Contains(out, leaked) {
			t.Errorf("secret %q leaked in %q", leaked, out)
		}
	}
	if !strings.Contains(out, RedactedPlaceholder) {
		t.Errorf("missing placeholder in %q", out)
	}
}

func TestGuardedHTTPClientBounceBackRedirectStripsCredentials(t *testing.T) {
	client := NewGuardedHTTPClient(true, false)
	req0, _ := http.NewRequest(http.MethodGet, "https://api.example/start", nil)
	req1, _ := http.NewRequest(http.MethodGet, "https://cdn.other/bounce", nil)
	req2, _ := http.NewRequest(http.MethodGet, "https://api.example/return1", nil)
	req3, _ := http.NewRequest(http.MethodGet, "https://api.example/return2", nil)
	req3.Header.Set("Authorization", "Bearer top-secret")
	req3.Header.Set("x-goog-api-key", "goog-secret")
	req3.Header.Set("Cookie", "sid=1")

	if err := client.CheckRedirect(req3, []*http.Request{req0, req1, req2}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	for _, hdr := range []string{"Authorization", "x-goog-api-key", "Cookie"} {
		if got := req3.Header.Get(hdr); got != "" {
			t.Fatalf("3-hop bounce-back leaked %s=%q", hdr, got)
		}
	}

	fileReq, _ := http.NewRequest(http.MethodGet, "file:///etc/passwd", nil)
	if err := client.CheckRedirect(fileReq, []*http.Request{req0}); err == nil {
		t.Fatal("expected non-http(s) redirect scheme to be rejected")
	}
}
