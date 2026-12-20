package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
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
	blockCh := make(chan struct{})
	enteredCh := make(chan struct{}, 2)
	fake.SetDelayHook(func(method string) {
		if method == "tools/call" {
			select {
			case enteredCh <- struct{}{}:
			default:
			}
			<-blockCh
		}
	})
	srv := fake.StartHTTP()
	defer fake.Close()
	defer close(blockCh)

	client := NewClient(
		ServerConfig{
			ID:           "slow",
			Name:         "Slow Server",
			Enabled:      true,
			Transport:    TransportStreamableHTTP,
			URL:          srv.URL + "/mcp",
			AllowedTools: []string{"slow_tool"},
			Timeout:      100 * time.Millisecond,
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
	<-enteredCh

	cancelClient := NewClient(
		ServerConfig{
			ID:           "slow-cancel",
			Name:         "Slow Cancel Server",
			Enabled:      true,
			Transport:    TransportStreamableHTTP,
			URL:          srv.URL + "/mcp",
			AllowedTools: []string{"slow_tool"},
			Timeout:      5 * time.Second,
		},
		ServerSecret{},
		WithHTTPClientOverride(srv.Client()),
	)
	defer cancelClient.Close()

	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		<-enteredCh
		cancel()
	}()
	_, err = cancelClient.CallTool(ctx, "slow_tool", nil)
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

func TestStreamableHTTPStaleSessionRecovery(t *testing.T) {
	for _, statusCode := range []int{http.StatusNotFound, http.StatusGone} {
		name := fmt.Sprintf("HTTP_%d", statusCode)
		t.Run(name, func(t *testing.T) {
			var mu sync.Mutex
			var initCount int
			var initHadSession []string
			var notifyCount int
			var callSessions []string
			expiredOnce := false

			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, _ := io.ReadAll(r.Body)
				var req struct {
					ID     json.RawMessage `json:"id"`
					Method string          `json:"method"`
				}
				_ = json.Unmarshal(body, &req)
				sid := r.Header.Get(sessionHeader)

				switch req.Method {
				case "initialize":
					mu.Lock()
					initCount++
					n := initCount
					initHadSession = append(initHadSession, sid)
					mu.Unlock()
					newSID := fmt.Sprintf("sess-%d", n)
					w.Header().Set(sessionHeader, newSID)
					w.Header().Set("Content-Type", "application/json")
					fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":"2025-03-26","capabilities":{},"serverInfo":{"name":"recover-srv","version":"2.0"}}}`, string(req.ID))
				case "notifications/initialized":
					mu.Lock()
					notifyCount++
					mu.Unlock()
					w.WriteHeader(http.StatusAccepted)
				case "tools/list":
					w.Header().Set("Content-Type", "application/json")
					fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{"tools":[{"name":"gen_img","description":"image"}]}}`, string(req.ID))
				case "tools/call":
					mu.Lock()
					callSessions = append(callSessions, sid)
					if sid == "sess-1" && !expiredOnce {
						expiredOnce = true
						mu.Unlock()
						w.WriteHeader(statusCode)
						_, _ = w.Write([]byte("session expired"))
						return
					}
					mu.Unlock()
					w.Header().Set("Content-Type", "application/json")
					fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{"content":[{"type":"text","text":"recovered"}]}}`, string(req.ID))
				default:
					w.WriteHeader(http.StatusBadRequest)
				}
			}))
			defer srv.Close()

			client := NewClient(
				ServerConfig{
					ID:           "recover",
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
			if _, err := client.Probe(ctx); err != nil {
				t.Fatalf("Probe failed: %v", err)
			}
			res, err := client.CallTool(ctx, "gen_img", map[string]any{"prompt": "hi"})
			if err != nil {
				t.Fatalf("CallTool after stale session should recover, got: %v", err)
			}
			if res.Text != "recovered" {
				t.Fatalf("expected recovered text, got %q", res.Text)
			}

			mu.Lock()
			defer mu.Unlock()
			if initCount != 2 {
				t.Fatalf("expected 2 initialize calls (initial + recovery), got %d", initCount)
			}
			if initHadSession[1] != "" {
				t.Fatalf("re-initialize must not send stale session header, got %q", initHadSession[1])
			}
			if notifyCount != 2 {
				t.Fatalf("expected 2 notifications/initialized, got %d", notifyCount)
			}
			if len(callSessions) != 2 || callSessions[0] != "sess-1" || callSessions[1] != "sess-2" {
				t.Fatalf("unexpected call sessions: %v", callSessions)
			}
		})
	}
}

func TestStreamableHTTPStaleSessionRetriesOnlyOnce(t *testing.T) {
	var initCount atomic.Int32
	var callCount atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		_ = json.Unmarshal(body, &req)
		switch req.Method {
		case "initialize":
			n := initCount.Add(1)
			w.Header().Set(sessionHeader, fmt.Sprintf("sess-%d", n))
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":"2025-03-26","capabilities":{},"serverInfo":{"name":"s","version":"1"}}}`, string(req.ID))
		case "notifications/initialized":
			w.WriteHeader(http.StatusAccepted)
		case "tools/call":
			callCount.Add(1)
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte("always gone"))
		}
	}))
	defer srv.Close()

	client := NewClient(
		ServerConfig{
			ID:           "once",
			Enabled:      true,
			Transport:    TransportStreamableHTTP,
			URL:          srv.URL + "/mcp",
			AllowedTools: []string{"gen_img"},
		},
		ServerSecret{},
		WithHTTPClientOverride(srv.Client()),
	)
	defer client.Close()

	_, err := client.CallTool(context.Background(), "gen_img", nil)
	if !errors.Is(err, ErrProtocol) || !strings.Contains(err.Error(), "404") {
		t.Fatalf("expected HTTP 404 ErrProtocol after single retry, got %v", err)
	}
	if got := initCount.Load(); got != 2 {
		t.Fatalf("expected 2 initialize attempts (initial + 1 recovery), got %d", got)
	}
	if got := callCount.Load(); got != 2 {
		t.Fatalf("expected 2 tool call attempts (initial + 1 retry), got %d", got)
	}
}

func TestIdempotentRetryHonorsRetryAfterAndCallToolDoesNotRetry(t *testing.T) {
	var initAttempts atomic.Int32
	var listAttempts atomic.Int32
	var callAttempts atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		_ = json.Unmarshal(body, &req)
		switch req.Method {
		case "initialize":
			n := initAttempts.Add(1)
			if n == 1 {
				w.Header().Set("Retry-After", "0")
				w.WriteHeader(http.StatusServiceUnavailable)
				_, _ = w.Write([]byte("temp unavailable"))
				return
			}
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":"2025-03-26","capabilities":{},"serverInfo":{"name":"retry-srv","version":"3.1"}}}`, string(req.ID))
		case "notifications/initialized":
			w.WriteHeader(http.StatusAccepted)
		case "tools/list":
			n := listAttempts.Add(1)
			if n <= 2 {
				w.Header().Set("Retry-After", "0")
				w.WriteHeader(http.StatusServiceUnavailable)
				_, _ = w.Write([]byte("still warming"))
				return
			}
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{"tools":[{"name":"paid_tool","description":"image"}]}}`, string(req.ID))
		case "tools/call":
			callAttempts.Add(1)
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte("backend busy"))
		}
	}))
	defer srv.Close()

	client := NewClient(
		ServerConfig{
			ID:           "retry",
			Enabled:      true,
			Transport:    TransportStreamableHTTP,
			URL:          srv.URL + "/mcp",
			AllowedTools: []string{"paid_tool"},
		},
		ServerSecret{},
		WithHTTPClientOverride(srv.Client()),
	)
	defer client.Close()

	st, err := client.Probe(context.Background())
	if err != nil {
		t.Fatalf("Probe should succeed after bounded retries: %v", err)
	}
	if !st.Healthy {
		t.Fatalf("expected healthy status, got %+v", st)
	}
	if st.ProtocolVersion != "2025-03-26" || st.ServerName != "retry-srv" || st.ServerVersion != "3.1" {
		t.Fatalf("unexpected diagnostics: %+v", st)
	}
	if initAttempts.Load() != 2 {
		t.Fatalf("expected 2 initialize attempts, got %d", initAttempts.Load())
	}
	if listAttempts.Load() != 3 {
		t.Fatalf("expected 3 tools/list attempts (1 + 2 retries), got %d", listAttempts.Load())
	}

	// Non-idempotent paid tools/call MUST NOT retry on 503.
	_, err = client.CallTool(context.Background(), "paid_tool", nil)
	if !errors.Is(err, ErrProtocol) || !strings.Contains(err.Error(), "503") {
		t.Fatalf("expected 503 ErrProtocol on tools/call, got %v", err)
	}
	if got := callAttempts.Load(); got != 1 {
		t.Fatalf("paid tools/call must NOT be retried on 503; got %d attempts", got)
	}
}

func TestIdempotentRetryBoundedAndContextCancel(t *testing.T) {
	var attempts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts.Add(1)
		w.Header().Set("Retry-After", "5")
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte("overloaded"))
	}))
	defer srv.Close()

	client := NewClient(
		ServerConfig{
			ID:        "cancel-retry",
			Enabled:   true,
			Transport: TransportStreamableHTTP,
			URL:       srv.URL + "/mcp",
		},
		ServerSecret{},
		WithHTTPClientOverride(srv.Client()),
	)
	defer client.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Millisecond)
	defer cancel()

	start := time.Now()
	_, err := client.Probe(ctx)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected context.DeadlineExceeded during Retry-After wait, got %v", err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("expected prompt cancellation during Retry-After sleep, took %v", elapsed)
	}
	if got := attempts.Load(); got != 1 {
		t.Fatalf("expected 1 attempt before cancellation during Retry-After sleep, got %d", got)
	}

	// Also verify retry ceiling when Retry-After is 0 and server always returns 503.
	attempts.Store(0)
	srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts.Add(1)
		w.Header().Set("Retry-After", "0")
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv2.Close()

	client2 := NewClient(
		ServerConfig{
			ID:        "cap-retry",
			Enabled:   true,
			Transport: TransportStreamableHTTP,
			URL:       srv2.URL + "/mcp",
		},
		ServerSecret{},
		WithHTTPClientOverride(srv2.Client()),
	)
	defer client2.Close()

	if _, err := client2.Probe(context.Background()); !errors.Is(err, ErrProtocol) {
		t.Fatalf("expected ErrProtocol after max retries, got %v", err)
	}
	if got := attempts.Load(); got != maxIdempotentRetries+1 {
		t.Fatalf("expected %d attempts (1 + %d retries), got %d", maxIdempotentRetries+1, maxIdempotentRetries, got)
	}
}

func TestParseRetryAfter(t *testing.T) {
	now := time.Date(2026, 12, 18, 20, 0, 0, 0, time.UTC)

	if d, ok := parseRetryAfter("2", now); !ok || d != 2*time.Second {
		t.Fatalf("expected 2s, got (%v, %v)", d, ok)
	}
	if d, ok := parseRetryAfter("999", now); !ok || d != maxRetryAfter {
		t.Fatalf("expected capped %v, got (%v, %v)", maxRetryAfter, d, ok)
	}
	if d, ok := parseRetryAfter("-3", now); !ok || d != 0 {
		t.Fatalf("expected 0 for negative Retry-After, got (%v, %v)", d, ok)
	}
	hdrDate := now.Add(3 * time.Second).Format(http.TimeFormat)
	if d, ok := parseRetryAfter(hdrDate, now); !ok || d != 3*time.Second {
		t.Fatalf("expected 3s from HTTP-date, got (%v, %v)", d, ok)
	}
	if _, ok := parseRetryAfter("not-a-date", now); ok {
		t.Fatal("expected invalid Retry-After to return ok=false")
	}
}

func TestMalformedSSEAndOversizedResponseCaps(t *testing.T) {
	t.Run("malformed_sse_payload", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("event: message\ndata: {not valid json\n\n"))
		}))
		defer srv.Close()

		client := NewClient(
			ServerConfig{
				ID:        "bad-sse",
				Enabled:   true,
				Transport: TransportStreamableHTTP,
				URL:       srv.URL + "/mcp",
			},
			ServerSecret{},
			WithHTTPClientOverride(srv.Client()),
		)
		defer client.Close()

		_, err := client.Probe(context.Background())
		if !errors.Is(err, ErrInvalidResponse) {
			t.Fatalf("expected ErrInvalidResponse for malformed SSE, got %v", err)
		}
	})

	t.Run("oversized_sse_event", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("event: message\ndata: " + strings.Repeat("x", 256) + "\n\n"))
		}))
		defer srv.Close()

		client := NewClient(
			ServerConfig{
				ID:               "big-sse",
				Enabled:          true,
				Transport:        TransportStreamableHTTP,
				URL:              srv.URL + "/mcp",
				MaxResponseBytes: 64,
			},
			ServerSecret{},
			WithHTTPClientOverride(srv.Client()),
		)
		defer client.Close()

		_, err := client.Probe(context.Background())
		if !errors.Is(err, ErrInvalidResponse) {
			t.Fatalf("expected ErrInvalidResponse for oversized SSE event, got %v", err)
		}
	})

	t.Run("oversized_json_response", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{"pad":"` + strings.Repeat("a", 512) + `"}}`))
		}))
		defer srv.Close()

		client := NewClient(
			ServerConfig{
				ID:               "big-json",
				Enabled:          true,
				Transport:        TransportStreamableHTTP,
				URL:              srv.URL + "/mcp",
				MaxResponseBytes: 64,
			},
			ServerSecret{},
			WithHTTPClientOverride(srv.Client()),
		)
		defer client.Close()

		_, err := client.Probe(context.Background())
		if !errors.Is(err, ErrInvalidResponse) {
			t.Fatalf("expected ErrInvalidResponse for oversized JSON response, got %v", err)
		}
	})
}

func TestSSERejectsCrossOriginEndpoint(t *testing.T) {
	otherSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer otherSrv.Close()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		fmt.Fprintf(w, "event: endpoint\ndata: %s/messages\n\n", otherSrv.URL)
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
	}))
	defer srv.Close()

	client := NewClient(
		ServerConfig{
			ID:        "sse-xorigin",
			Enabled:   true,
			Transport: TransportSSE,
			URL:       srv.URL + "/sse",
		},
		ServerSecret{},
		WithHTTPClientOverride(srv.Client()),
	)
	defer client.Close()

	_, err := client.Probe(context.Background())
	if !errors.Is(err, ErrProtocol) || !strings.Contains(strings.ToLower(err.Error()), "cross-origin") {
		t.Fatalf("expected cross-origin ErrProtocol, got %v", err)
	}
}

func TestConsumeSSEIgnoresUnterminatedEOF(t *testing.T) {
	var called int
	err := consumeSSE(strings.NewReader("event: message\ndata: {\"jsonrpc\":\"2.0\",\"id\":1}"), 1024, func(event, data string) bool {
		called++
		return false
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if called != 0 {
		t.Fatalf("expected unterminated SSE event at EOF not to dispatch, got %d calls", called)
	}
}

func TestEnsureSSERejectsClosedTransport(t *testing.T) {
	tr, err := newHTTPTransport(ServerConfig{
		ID:        "closed-sse",
		Enabled:   true,
		Transport: TransportSSE,
		URL:       "https://example.com/sse",
	}, ServerSecret{}, &http.Client{})
	if err != nil {
		t.Fatalf("newHTTPTransport: %v", err)
	}
	_ = tr.Close()
	if _, err := tr.ensureSSE(context.Background()); !errors.Is(err, ErrProtocol) {
		t.Fatalf("expected ErrProtocol after Close, got %v", err)
	}
}

func TestEnsureSSEReturnsErrorWhenStreamClosedAfterEndpoint(t *testing.T) {
	tr, err := newHTTPTransport(ServerConfig{
		ID:        "done-sse",
		Enabled:   true,
		Transport: TransportSSE,
		URL:       "https://example.com/sse",
	}, ServerSecret{}, &http.Client{})
	if err != nil {
		t.Fatalf("newHTTPTransport: %v", err)
	}
	ready := make(chan struct{})
	close(ready)
	done := make(chan struct{})
	close(done)

	wantErr := fmt.Errorf("%w: stream dropped", ErrProtocol)
	tr.mu.Lock()
	tr.endpoint = "https://example.com/messages"
	tr.mu.Unlock()
	tr.sseMu.Lock()
	tr.sseStarted = true
	tr.sseReady = ready
	tr.sseDone = done
	tr.sseErr = wantErr
	tr.sseMu.Unlock()

	if ep, err := tr.ensureSSE(context.Background()); !errors.Is(err, ErrProtocol) || ep != "" || !strings.Contains(err.Error(), "stream dropped") {
		t.Fatalf("expected stream dropped ErrProtocol and empty endpoint, got ep=%q err=%v", ep, err)
	}
}
