package browser

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
)

type mockCDPServer struct {
	server         *httptest.Server
	mu             sync.Mutex
	cookies        []cdpCookie
	navigated      []string
	userAgents     []string
	disposed       int
	redirectToURL  string
	currentURL     string
	pageTitle      string
	screenshotData string
}

func newMockCDPServer(t *testing.T, pageTitle string) *mockCDPServer {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 120, 240))
	for y := 0; y < 240; y++ {
		for x := 0; x < 120; x++ {
			img.SetRGBA(x, y, color.RGBA{R: 12, G: 14, B: 20, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode png: %v", err)
	}

	m := &mockCDPServer{
		pageTitle:      pageTitle,
		screenshotData: base64.StdEncoding.EncodeToString(buf.Bytes()),
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/json/version", func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.Host, "localhost") {
			http.Error(w, "bad host header", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{
			"webSocketDebuggerUrl": "ws://127.0.0.1:9999/devtools/browser/mock",
		})
	})
	mux.HandleFunc("/devtools/browser/mock", func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.Host, "localhost") {
			http.Error(w, "bad ws host header", http.StatusInternalServerError)
			return
		}
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close(websocket.StatusNormalClosure, "")
		for {
			_, data, err := conn.Read(r.Context())
			if err != nil {
				return
			}
			var req struct {
				ID        int64           `json:"id"`
				SessionID string          `json:"sessionId"`
				Method    string          `json:"method"`
				Params    json.RawMessage `json:"params"`
			}
			if err := json.Unmarshal(data, &req); err != nil {
				continue
			}
			var result any = map[string]any{}
			switch req.Method {
			case "Target.createBrowserContext":
				result = map[string]any{"browserContextId": "bc-1"}
			case "Target.createTarget":
				result = map[string]any{"targetId": "tgt-1"}
			case "Target.attachToTarget":
				result = map[string]any{"sessionId": "sess-1"}
			case "Target.disposeBrowserContext":
				m.mu.Lock()
				m.disposed++
				m.mu.Unlock()
			case "Network.setCookie":
				var ck cdpCookie
				_ = json.Unmarshal(req.Params, &ck)
				m.mu.Lock()
				m.cookies = append(m.cookies, ck)
				m.mu.Unlock()
				result = map[string]any{"success": true}
			case "Network.setUserAgentOverride":
				var p struct {
					UserAgent string `json:"userAgent"`
				}
				_ = json.Unmarshal(req.Params, &p)
				m.mu.Lock()
				m.userAgents = append(m.userAgents, p.UserAgent)
				m.mu.Unlock()
			case "Page.navigate":
				var p struct {
					URL string `json:"url"`
				}
				_ = json.Unmarshal(req.Params, &p)
				m.mu.Lock()
				m.navigated = append(m.navigated, p.URL)
				if m.redirectToURL != "" {
					m.currentURL = m.redirectToURL
				} else {
					m.currentURL = p.URL
				}
				m.mu.Unlock()
				ev, _ := json.Marshal(map[string]any{
					"sessionId": req.SessionID,
					"method":    "Page.loadEventFired",
					"params":    map[string]any{},
				})
				_ = conn.Write(r.Context(), websocket.MessageText, ev)
				result = map[string]any{"frameId": "frame-1"}
			case "Runtime.evaluate":
				var p struct {
					Expression string `json:"expression"`
				}
				_ = json.Unmarshal(req.Params, &p)
				m.mu.Lock()
				cur := m.currentURL
				title := m.pageTitle
				m.mu.Unlock()
				switch {
				case p.Expression == "location.href":
					result = map[string]any{"result": map[string]any{"type": "string", "value": cur}}
				case strings.Contains(p.Expression, "scrollHeight"):
					result = map[string]any{"result": map[string]any{"type": "object", "value": map[string]any{"scrollHeight": 1400, "title": title}}}
				default:
					result = map[string]any{"result": map[string]any{"type": "string", "value": "ok"}}
				}
			case "Page.captureScreenshot":
				result = map[string]any{"data": m.screenshotData}
			}
			resp, _ := json.Marshal(map[string]any{
				"id":        req.ID,
				"sessionId": req.SessionID,
				"result":    result,
			})
			_ = conn.Write(r.Context(), websocket.MessageText, resp)
		}
	})
	m.server = httptest.NewServer(mux)
	t.Cleanup(m.server.Close)
	return m
}

func TestCaptureAnonymous(t *testing.T) {
	cdp := newMockCDPServer(t, "Zenit Flex")
	res, err := Capture(context.Background(), CaptureRequest{
		URLs:                 []string{"http://127.0.0.1:18080/flex"},
		AuthMode:             AuthAnonymous,
		CDPURL:               cdp.server.URL,
		WaitAfterLoad:        1,
		allowLoopbackForTest: true,
	})
	if err != nil {
		t.Fatalf("anonymous capture failed: %v", err)
	}
	if res.Authenticated {
		t.Fatalf("expected anonymous result")
	}
	if len(res.Screens) != 1 || res.Screens[0].Title != "Zenit Flex" {
		t.Fatalf("unexpected screens: %+v", res.Screens)
	}
	if len(cdp.cookies) != 0 {
		t.Fatalf("expected no cookies in anonymous mode, got %d", len(cdp.cookies))
	}
	if cdp.disposed != 1 {
		t.Fatalf("expected browser context disposed once, got %d", cdp.disposed)
	}
}

func TestCaptureSyntheticSession(t *testing.T) {
	cdp := newMockCDPServer(t, "Dashboard")
	var (
		gotToken   string
		gotDeleted bool
		gotUA      string
	)
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/synthetic/session":
			gotToken = r.Header.Get("X-Zenit-Synthetic-Token")
			gotUA = r.Header.Get("User-Agent")
			http.SetCookie(w, &http.Cookie{
				Name:     "access_token",
				Value:    "jwt-secret-val",
				Path:     "/",
				HttpOnly: true,
			})
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodDelete && r.URL.Path == "/api/v1/synthetic/session":
			if r.Header.Get("X-Zenit-Client") == "zenitcast" {
				gotDeleted = true
			}
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer api.Close()

	res, err := Capture(context.Background(), CaptureRequest{
		URLs:     []string{"http://127.0.0.1:18080/user/dashboard"},
		AuthMode: AuthAuto,
		CDPURL:   cdp.server.URL,
		Auth: &AuthConfig{
			Mode:           AuthSyntheticSession,
			APIBaseURL:     api.URL + "/api/v1",
			SyntheticToken: "zst_super_secret_token_value",
			httpClient:     api.Client(),
		},
		MaskPII:              true,
		WaitAfterLoad:        1,
		allowLoopbackForTest: true,
	})
	if err != nil {
		t.Fatalf("synthetic capture failed: %v", err)
	}
	if !res.Authenticated || !res.Screens[0].Authenticated {
		t.Fatalf("expected authenticated screen")
	}
	if gotToken != "zst_super_secret_token_value" {
		t.Fatalf("unexpected synthetic token header: %q", gotToken)
	}
	if !strings.Contains(gotUA, "ZenitSyntheticCheck") {
		t.Fatalf("expected ZenitSyntheticCheck marker in UA, got %q", gotUA)
	}
	if !gotDeleted {
		t.Fatalf("expected DELETE /synthetic/session cleanup call")
	}
	if len(cdp.cookies) != 1 || cdp.cookies[0].Name != "access_token" {
		t.Fatalf("expected access_token injected via CDP, got %+v", cdp.cookies)
	}
}

func TestParseSetCookiesPropagatesAPIAndTargetDomains(t *testing.T) {
	apiURL, _ := url.Parse("https://api.zenit-hosting.de/api/v1/synthetic/session")
	targetURL, _ := url.Parse("https://zenit-hosting.de/user/dashboard")
	cookies := parseSetCookies([]*http.Cookie{
		{Name: "refresh_token", Value: "", Expires: time.Now().Add(-time.Hour)},
		{Name: "access_token", Value: "jwt-123", Path: "/", Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode, Expires: time.Now().Add(2 * time.Hour)},
	}, apiURL, targetURL)
	if len(cookies) != 2 {
		t.Fatalf("expected 2 cookies (api + target), got %d: %+v", len(cookies), cookies)
	}
	if cookies[0].Domain != "api.zenit-hosting.de" || cookies[1].Domain != "zenit-hosting.de" {
		t.Fatalf("unexpected domains: %+v", cookies)
	}
	if !cookies[0].Secure || !cookies[0].HTTPOnly || cookies[0].SameSite != "Lax" {
		t.Fatalf("unexpected cookie attrs: %+v", cookies[0])
	}
}

func TestCaptureLoginAPIAndSecretRedaction(t *testing.T) {
	cdp := newMockCDPServer(t, "Panel")
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/auth/login" {
			var body map[string]string
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["email"] == "demo@example.com" && body["password"] == "pw-12345" {
				http.SetCookie(w, &http.Cookie{Name: "access_token", Value: "tok", Path: "/"})
				w.WriteHeader(http.StatusOK)
				return
			}
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer api.Close()

	res, err := Capture(context.Background(), CaptureRequest{
		URLs:     []string{"http://127.0.0.1:18080/user/game-servers"},
		AuthMode: AuthAuthenticated,
		CDPURL:   cdp.server.URL,
		Auth: &AuthConfig{
			Mode:       AuthLoginAPI,
			APIBaseURL: api.URL + "/api/v1",
			Email:      "demo@example.com",
			Password:   "pw-12345",
			httpClient: api.Client(),
		},
		WaitAfterLoad:        1,
		allowLoopbackForTest: true,
	})
	if err != nil {
		t.Fatalf("login_api capture failed: %v", err)
	}
	if !res.Authenticated || len(cdp.cookies) != 1 {
		t.Fatalf("expected login_api authenticated cookie")
	}

	// Verify failure does not leak password.
	_, err = Capture(context.Background(), CaptureRequest{
		URLs:     []string{"http://127.0.0.1:18080/user/game-servers"},
		AuthMode: AuthAuthenticated,
		CDPURL:   cdp.server.URL,
		Auth: &AuthConfig{
			Mode:       AuthLoginAPI,
			APIBaseURL: api.URL + "/api/v1",
			Email:      "demo@example.com",
			Password:   "wrong-secret-pw",
			httpClient: api.Client(),
		},
		WaitAfterLoad:        1,
		allowLoopbackForTest: true,
	})
	if err == nil || !errors.Is(err, ErrAuthRequired) {
		t.Fatalf("expected ErrAuthRequired, got %v", err)
	}
	if strings.Contains(err.Error(), "wrong-secret-pw") {
		t.Fatalf("password leaked into error: %v", err)
	}
}

func TestCaptureDetectsLoginRedirect(t *testing.T) {
	cdp := newMockCDPServer(t, "Login")
	cdp.redirectToURL = "http://127.0.0.1:18080/login"
	_, err := Capture(context.Background(), CaptureRequest{
		URLs:     []string{"http://127.0.0.1:18080/user/dashboard"},
		AuthMode: AuthAuthenticated,
		CDPURL:   cdp.server.URL,
		Auth: &AuthConfig{
			Mode:         AuthCookie,
			CookieHeader: "access_token=expired",
		},
		WaitAfterLoad:        1,
		allowLoopbackForTest: true,
	})
	if err == nil || !errors.Is(err, ErrAuthRequired) {
		t.Fatalf("expected ErrAuthRequired on /login redirect, got %v", err)
	}
}

func TestCleanupDOMScriptHidesOnboardingAndFixedBottomBars(t *testing.T) {
	script := cleanupDOMScript(true)
	for _, want := range []string{
		"zenitcast-capture-cleanup-style",
		"app-tutorial-overlay",
		`[data-placement="bottom-sheet"]`,
		"z-bottom-nav",
		`[class*="bottom-nav" i]`,
		`[class*="tab-bar" i]`,
		`[role="dialog"][aria-modal="true"]`,
		"key: 'Escape'",
		"cs.position !== 'fixed'",
		"rect.height <= 120",
		"demo@zenit-hosting.de",
		"zenit-synthetic",
		"demo-kunde",
		"Extended_Pictographic",
	} {
		if !strings.Contains(script, want) {
			t.Errorf("cleanupDOMScript missing %q", want)
		}
	}
	if strings.Contains(script, "synthetic-check@zenit-hosting.invalid") {
		t.Errorf("cleanupDOMScript must not bypass masking for synthetic-check email")
	}
	for _, want := range []string{"z-skeleton", ".prf-placeholder", "app-load-state"} {
		if !strings.Contains(waitForContentReadyScript, want) {
			t.Errorf("waitForContentReadyScript missing %q", want)
		}
	}
}

func TestValidateTargetURLBlocksSSRF(t *testing.T) {
	ctx := context.Background()
	for _, bad := range []string{
		"file:///etc/passwd",
		"chrome://settings",
		"http://169.254.169.254/latest/meta-data/",
		"http://127.0.0.1:8080/",
		"http://localhost/admin",
	} {
		if err := validateTargetURL(ctx, bad, nil, false, false); err == nil {
			t.Errorf("expected URL %q to be blocked", bad)
		}
	}
	if err := validateTargetURL(ctx, "https://evil.example/page", []string{"zenit-hosting.de"}, false, false); err == nil {
		t.Errorf("expected disallowed host to be blocked")
	}
}

func TestComputePerURLBudgetBounds(t *testing.T) {
	tests := []struct {
		name      string
		remaining time.Duration
		urls      int
		want      time.Duration
	}{
		{name: "3 urls full 60s", remaining: 60 * time.Second, urls: 3, want: 20 * time.Second},
		{name: "1 url clamped to max 35s", remaining: 60 * time.Second, urls: 1, want: 35 * time.Second},
		{name: "3 urls 30s raised to min 12s", remaining: 30 * time.Second, urls: 3, want: 12 * time.Second},
		{name: "remaining below min capped to remaining", remaining: 7 * time.Second, urls: 2, want: 7 * time.Second},
		{name: "2 urls 65s fair split", remaining: 65 * time.Second, urls: 2, want: 32500 * time.Millisecond},
		{name: "expired returns zero", remaining: 0, urls: 2, want: 0},
		{name: "negative returns zero", remaining: -time.Second, urls: 1, want: 0},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := computePerURLBudget(tc.remaining, tc.urls); got != tc.want {
				t.Fatalf("computePerURLBudget(%v, %d) = %v, want %v", tc.remaining, tc.urls, got, tc.want)
			}
		})
	}
}

func TestCDPWaitEventUnsubscribeAndCloseNoLeak(t *testing.T) {
	c := &cdpClient{
		pending: make(map[int64]chan cdpEnvelope),
	}

	// Register multiple waiters and unsubscribe some (idempotently).
	_, cancel1 := c.waitEvent("sess-1", "Page.loadEventFired")
	ch2, cancel2 := c.waitEvent("sess-1", "Page.loadEventFired")
	_, cancel3 := c.waitEvent("sess-2", "Page.domContentEventFired")

	c.evMu.Lock()
	if got := len(c.waiters); got != 3 {
		c.evMu.Unlock()
		t.Fatalf("expected 3 waiters, got %d", got)
	}
	c.evMu.Unlock()

	// Double cancel must be safe and remove only its waiter.
	cancel1()
	cancel1()
	c.evMu.Lock()
	if got := len(c.waiters); got != 2 {
		c.evMu.Unlock()
		t.Fatalf("expected 2 waiters after cancel1, got %d", got)
	}
	c.evMu.Unlock()

	// Close must drain all remaining waiters and close their channels.
	_ = c.Close()
	c.evMu.Lock()
	rem := len(c.waiters)
	closed := c.evClosed
	c.evMu.Unlock()
	if rem != 0 || !closed {
		t.Fatalf("expected 0 waiters and evClosed=true after Close, got rem=%d closed=%v", rem, closed)
	}

	select {
	case _, ok := <-ch2:
		if ok {
			t.Fatal("expected ch2 to be closed on client Close")
		}
	default:
		t.Fatal("expected ch2 to be immediately readable (closed)")
	}

	// Calling cancel2/cancel3 after Close must be safe.
	cancel2()
	cancel3()

	// Registering after Close must return an already-closed channel and not grow waiters.
	chAfter, cancelAfter := c.waitEvent("sess-1", "Page.loadEventFired")
	cancelAfter()
	if _, ok := <-chAfter; ok {
		t.Fatal("expected waitEvent after Close to return closed channel")
	}
	c.evMu.Lock()
	if len(c.waiters) != 0 {
		c.evMu.Unlock()
		t.Fatalf("expected 0 waiters after closed waitEvent, got %d", len(c.waiters))
	}
	c.evMu.Unlock()
}

func TestDecodeGuardedPNG_MemoryBounds(t *testing.T) {
	// Empty payload rejected.
	if _, err := decodeGuardedPNG(nil); err == nil {
		t.Fatal("expected error for empty PNG payload")
	}

	// Oversized byte slice rejected before decode.
	tooBig := make([]byte, MaxCapturedPNGBytes+1)
	if _, err := decodeGuardedPNG(tooBig); err == nil {
		t.Fatal("expected error for payload > MaxCapturedPNGBytes")
	}

	// Dimension > MaxCapturedImageDim rejected via DecodeConfig before full pixel decode.
	wide := image.NewPaletted(image.Rect(0, 0, MaxCapturedImageDim+1, 2), color.Palette{color.Black})
	var buf bytes.Buffer
	if err := png.Encode(&buf, wide); err != nil {
		t.Fatalf("encode wide png: %v", err)
	}
	if _, err := decodeGuardedPNG(buf.Bytes()); err == nil || !strings.Contains(err.Error(), "exceed limits") {
		t.Fatalf("expected dimension limit error, got %v", err)
	}

	// Total pixels > MaxCapturedPixels (e.g., 4001x4001 = 16,008,001 > 16,000,000) rejected.
	hugePix := image.NewPaletted(image.Rect(0, 0, 4001, 4001), color.Palette{color.Black})
	buf.Reset()
	if err := png.Encode(&buf, hugePix); err != nil {
		t.Fatalf("encode huge png: %v", err)
	}
	if _, err := decodeGuardedPNG(buf.Bytes()); err == nil || !strings.Contains(err.Error(), "exceed limits") {
		t.Fatalf("expected MaxCapturedPixels limit error, got %v", err)
	}

	// Valid RGBA PNG decodes cleanly.
	valid := image.NewRGBA(image.Rect(0, 0, 64, 64))
	buf.Reset()
	if err := png.Encode(&buf, valid); err != nil {
		t.Fatalf("encode valid png: %v", err)
	}
	got, err := decodeGuardedPNG(buf.Bytes())
	if err != nil {
		t.Fatalf("expected valid PNG to decode, got %v", err)
	}
	if got.Bounds().Dx() != 64 || got.Bounds().Dy() != 64 {
		t.Fatalf("unexpected decoded bounds: %v", got.Bounds())
	}
}

func TestCaptureTimeoutAndFriendlyGermanErrors(t *testing.T) {
	// 1. Timeout error wraps ErrCaptureTimeout with German message and no secrets.
	authCfg := &AuthConfig{
		Password:       "super-secret-password",
		SyntheticToken: "zst_top_secret_token",
		CookieHeader:   "session=secret-cookie-val",
	}
	tErr := formatCaptureError(context.DeadlineExceeded, "zenit-hosting.de/flex", authCfg)
	if !errors.Is(tErr, ErrCaptureTimeout) {
		t.Fatalf("expected ErrCaptureTimeout, got %v", tErr)
	}
	if !strings.Contains(tErr.Error(), "Zeitbudget") {
		t.Fatalf("expected German timeout message, got %q", tErr.Error())
	}

	// 2. Chrome unavailable wraps ErrChromeUnavailable with clean German message (no internal paths/stacktraces).
	cErr := formatCaptureError(errors.Join(ErrChromeUnavailable, errors.New("/usr/bin/chromium stderr stacktrace")), "", authCfg)
	if !errors.Is(cErr, ErrChromeUnavailable) {
		t.Fatalf("expected ErrChromeUnavailable, got %v", cErr)
	}
	if strings.Contains(cErr.Error(), "/usr/bin/chromium") || strings.Contains(cErr.Error(), "stacktrace") {
		t.Fatalf("chrome error leaked internal details: %q", cErr.Error())
	}

	// 3. Auth error wraps ErrAuthRequired without leaking secrets.
	aErr := formatCaptureError(errors.Join(ErrAuthRequired, errors.New("token zst_top_secret_token rejected")), "zenit-hosting.de/user", authCfg)
	if !errors.Is(aErr, ErrAuthRequired) {
		t.Fatalf("expected ErrAuthRequired, got %v", aErr)
	}
	if strings.Contains(aErr.Error(), "zst_top_secret_token") {
		t.Fatalf("auth error leaked secret: %q", aErr.Error())
	}

	// 4. End-to-end Capture timeout on a hung CDP page returns ErrCaptureTimeout.
	hungMux := http.NewServeMux()
	hungMux.HandleFunc("/json/version", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{
			"webSocketDebuggerUrl": "ws://127.0.0.1:9999/devtools/browser/hung",
		})
	})
	hungMux.HandleFunc("/devtools/browser/hung", func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close(websocket.StatusNormalClosure, "")
		for {
			_, data, err := conn.Read(r.Context())
			if err != nil {
				return
			}
			var req struct {
				ID        int64  `json:"id"`
				SessionID string `json:"sessionId"`
				Method    string `json:"method"`
			}
			if err := json.Unmarshal(data, &req); err != nil {
				continue
			}
			if req.Method == "Page.navigate" {
				// Simulate a hung page that never replies to Page.navigate.
				<-r.Context().Done()
				return
			}
			var result any = map[string]any{}
			switch req.Method {
			case "Target.createBrowserContext":
				result = map[string]any{"browserContextId": "bc-hung"}
			case "Target.createTarget":
				result = map[string]any{"targetId": "tgt-hung"}
			case "Target.attachToTarget":
				result = map[string]any{"sessionId": "sess-hung"}
			}
			resp, _ := json.Marshal(map[string]any{"id": req.ID, "sessionId": req.SessionID, "result": result})
			_ = conn.Write(r.Context(), websocket.MessageText, resp)
		}
	})
	hungSrv := httptest.NewServer(hungMux)
	defer hungSrv.Close()

	shortCtx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	_, err := Capture(shortCtx, CaptureRequest{
		URLs:                 []string{"http://127.0.0.1:18080/slow"},
		AuthMode:             AuthAnonymous,
		CDPURL:               hungSrv.URL,
		WaitAfterLoad:        1,
		allowLoopbackForTest: true,
	})
	if err == nil || !errors.Is(err, ErrCaptureTimeout) {
		t.Fatalf("expected ErrCaptureTimeout for hung page, got %v", err)
	}
}
