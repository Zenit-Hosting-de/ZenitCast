// Package browser captures live desktop/mobile screenshots of web pages using
// a headless Chrome/Chromium instance over the Chrome DevTools Protocol (CDP),
// supporting both anonymous and authenticated sessions inside isolated browser
// contexts.
package browser

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
)

const (
	defaultCDPReadLimit = 64 << 20 // 64 MiB for Retina full-page PNGs
	defaultCDPTimeout   = 30 * time.Second
	maxCDPLineBytes     = 64 << 10
)

var (
	// ErrChromeUnavailable indicates neither a remote CDP endpoint nor a local
	// Chrome/Chromium binary is reachable.
	ErrChromeUnavailable = errors.New("browser: headless chrome unavailable")
)

type cdpEnvelope struct {
	ID        int64           `json:"id,omitempty"`
	SessionID string          `json:"sessionId,omitempty"`
	Method    string          `json:"method,omitempty"`
	Params    json.RawMessage `json:"params,omitempty"`
	Result    json.RawMessage `json:"result,omitempty"`
	Error     *cdpError       `json:"error,omitempty"`
}

type cdpError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e *cdpError) Error() string {
	if e == nil {
		return ""
	}
	return fmt.Sprintf("cdp error %d: %s", e.Code, e.Message)
}

type cdpEvent struct {
	SessionID string
	Method    string
	Params    json.RawMessage
}

type cdpClient struct {
	conn       *websocket.Conn
	cleanup    func()
	nextID     atomic.Int64
	mu         sync.Mutex
	pending    map[int64]chan cdpEnvelope
	closed     bool
	closeErr   error
	readCtx    context.Context
	readCancel context.CancelFunc
	readDone   chan struct{}
	once       sync.Once

	evMu     sync.Mutex
	evClosed bool
	waiters  []eventWaiter
}

type eventWaiter struct {
	sessionID string
	method    string
	ch        chan cdpEvent
}

// connectCDP connects to either a remote CDP HTTP endpoint (e.g.
// http://zenitcast-chrome:9222) or spawns a local headless Chromium process as
// fallback when cdpURL is empty.
func connectCDP(ctx context.Context, cdpURL, chromeBin string) (*cdpClient, error) {
	cdpURL = strings.TrimSpace(cdpURL)
	if cdpURL != "" {
		wsURL, hostHdr, err := resolveRemoteCDPWebSocket(ctx, cdpURL)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrChromeUnavailable, err)
		}
		return dialCDPWebSocket(ctx, wsURL, hostHdr, nil)
	}
	return launchLocalChrome(ctx, chromeBin)
}

func resolveRemoteCDPWebSocket(ctx context.Context, rawCDPURL string) (string, string, error) {
	base, err := url.Parse(strings.TrimSpace(rawCDPURL))
	if err != nil {
		return "", "", fmt.Errorf("invalid cdp url: %w", err)
	}
	switch strings.ToLower(base.Scheme) {
	case "ws", "wss":
		hostPort := "localhost"
		if p := base.Port(); p != "" {
			hostPort = "localhost:" + p
		}
		return base.String(), hostPort, nil
	case "http", "https":
	default:
		return "", "", fmt.Errorf("unsupported cdp url scheme %q", base.Scheme)
	}
	if base.Host == "" {
		return "", "", errors.New("cdp url missing host")
	}

	verURL := *base
	verURL.Path = strings.TrimRight(base.Path, "/") + "/json/version"
	verURL.RawQuery = ""
	verURL.Fragment = ""

	reqCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, verURL.String(), nil)
	if err != nil {
		return "", "", err
	}
	// Chrome rejects /json/version and WebSocket upgrades whose Host header is
	// a DNS service name (e.g. zenitcast-chrome:9222). Always present localhost.
	hostPort := "localhost"
	if p := base.Port(); p != "" {
		hostPort = "localhost:" + p
	} else {
		hostPort = "localhost:9222"
	}
	req.Host = hostPort

	hc := &http.Client{Timeout: 10 * time.Second}
	defer hc.CloseIdleConnections()
	resp, err := hc.Do(req)
	if err != nil {
		return "", "", fmt.Errorf("fetch /json/version: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return "", "", fmt.Errorf("cdp /json/version returned HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var payload struct {
		WebSocketDebuggerURL string `json:"webSocketDebuggerUrl"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&payload); err != nil {
		return "", "", fmt.Errorf("decode /json/version: %w", err)
	}
	if strings.TrimSpace(payload.WebSocketDebuggerURL) == "" {
		return "", "", errors.New("cdp /json/version missing webSocketDebuggerUrl")
	}

	wsParsed, err := url.Parse(payload.WebSocketDebuggerURL)
	if err != nil {
		return "", "", fmt.Errorf("parse webSocketDebuggerUrl: %w", err)
	}
	if strings.EqualFold(base.Scheme, "https") {
		wsParsed.Scheme = "wss"
	} else {
		wsParsed.Scheme = "ws"
	}
	wsParsed.Host = base.Host
	return wsParsed.String(), hostPort, nil
}

func launchLocalChrome(ctx context.Context, chromeBin string) (*cdpClient, error) {
	bin := strings.TrimSpace(chromeBin)
	if bin == "" {
		for _, candidate := range []string{"chromium", "chromium-browser", "google-chrome", "headless-shell"} {
			if found, err := exec.LookPath(candidate); err == nil {
				bin = found
				break
			}
		}
	}
	if bin == "" {
		return nil, fmt.Errorf("%w: no remote CDP URL configured and no local chromium binary found", ErrChromeUnavailable)
	}

	tmpDir, err := os.MkdirTemp("", "zenit-chrome-*")
	if err != nil {
		return nil, fmt.Errorf("browser: create chrome temp dir: %w", err)
	}
	crashDir := filepath.Join(tmpDir, "crash")
	if err := os.MkdirAll(crashDir, 0o700); err != nil {
		_ = os.RemoveAll(tmpDir)
		return nil, fmt.Errorf("browser: create chrome crash dir: %w", err)
	}

	args := []string{
		"--headless=new",
		"--no-sandbox",
		"--disable-dev-shm-usage",
		"--disable-gpu",
		"--disable-background-networking",
		"--disable-sync",
		"--disable-translate",
		"--no-first-run",
		"--no-default-browser-check",
		"--mute-audio",
		"--hide-scrollbars",
		"--remote-debugging-port=0",
		"--remote-allow-origins=*",
		"--user-data-dir=" + tmpDir,
		"--crash-dumps-dir=" + crashDir,
		"about:blank",
	}

	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.WaitDelay = 3 * time.Second
	stderr, err := cmd.StderrPipe()
	if err != nil {
		_ = os.RemoveAll(tmpDir)
		return nil, fmt.Errorf("browser: chrome stderr pipe: %w", err)
	}
	if err := cmd.Start(); err != nil {
		_ = os.RemoveAll(tmpDir)
		return nil, fmt.Errorf("%w: start %s: %v", ErrChromeUnavailable, bin, err)
	}

	wsCh := make(chan string, 1)
	errCh := make(chan error, 1)
	stderrDone := make(chan struct{})
	go func() {
		defer close(stderrDone)
		scanner := bufio.NewScanner(stderr)
		scanner.Buffer(make([]byte, 4096), maxCDPLineBytes)
		var lastLines []string
		for scanner.Scan() {
			line := scanner.Text()
			if idx := strings.Index(line, "DevTools listening on "); idx >= 0 {
				wsURL := strings.TrimSpace(line[idx+len("DevTools listening on "):])
				if wsURL != "" {
					select {
					case wsCh <- wsURL:
					default:
					}
					// Drain remaining stderr without blocking chrome.
					_, _ = io.Copy(io.Discard, stderr)
					return
				}
			}
			if len(lastLines) < 8 {
				lastLines = append(lastLines, line)
			}
		}
		select {
		case errCh <- fmt.Errorf("chrome exited before DevTools ready: %s", strings.Join(lastLines, " | ")):
		default:
		}
	}()

	var cleanupOnce sync.Once
	cleanupProc := func() {
		cleanupOnce.Do(func() {
			if cmd.Process != nil {
				_ = cmd.Process.Kill()
			}
			// Always let the StderrPipe reader finish before calling cmd.Wait()
			// to satisfy os/exec's pipe contract and avoid data races.
			select {
			case <-stderrDone:
			case <-time.After(3 * time.Second):
				_ = stderr.Close()
				<-stderrDone
			}
			_ = cmd.Wait()
			_ = os.RemoveAll(tmpDir)
		})
	}

	startTimer := time.NewTimer(15 * time.Second)
	defer startTimer.Stop()
	var wsURL string
	select {
	case wsURL = <-wsCh:
	case err := <-errCh:
		cleanupProc()
		return nil, fmt.Errorf("%w: %v", ErrChromeUnavailable, err)
	case <-startTimer.C:
		cleanupProc()
		return nil, fmt.Errorf("%w: timed out waiting for DevTools WebSocket", ErrChromeUnavailable)
	case <-ctx.Done():
		cleanupProc()
		return nil, ctx.Err()
	}

	c, err := dialCDPWebSocket(ctx, wsURL, "", cleanupProc)
	if err != nil {
		cleanupProc()
		return nil, err
	}
	return c, nil
}

func dialCDPWebSocket(ctx context.Context, wsURL, hostHeader string, cleanup func()) (*cdpClient, error) {
	dialCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	var opts *websocket.DialOptions
	if hostHeader != "" {
		opts = &websocket.DialOptions{Host: hostHeader}
	}
	conn, _, err := websocket.Dial(dialCtx, wsURL, opts)
	if err != nil {
		return nil, fmt.Errorf("%w: dial websocket: %v", ErrChromeUnavailable, err)
	}
	conn.SetReadLimit(defaultCDPReadLimit)

	readCtx, readCancel := context.WithCancel(context.Background())
	c := &cdpClient{
		conn:       conn,
		cleanup:    cleanup,
		pending:    make(map[int64]chan cdpEnvelope),
		readCtx:    readCtx,
		readCancel: readCancel,
		readDone:   make(chan struct{}),
	}
	go c.readLoop()
	return c, nil
}

func (c *cdpClient) readLoop() {
	defer close(c.readDone)
	readCtx := c.readCtx
	if readCtx == nil {
		readCtx = context.Background()
	}
	for {
		_, data, err := c.conn.Read(readCtx)
		if err != nil {
			c.failAll(err)
			return
		}
		var env cdpEnvelope
		if err := json.Unmarshal(data, &env); err != nil {
			continue
		}
		if env.ID != 0 {
			c.mu.Lock()
			ch, ok := c.pending[env.ID]
			if ok {
				delete(c.pending, env.ID)
			}
			c.mu.Unlock()
			if ok {
				ch <- env
			}
			continue
		}
		if env.Method != "" {
			ev := cdpEvent{SessionID: env.SessionID, Method: env.Method, Params: env.Params}
			c.evMu.Lock()
			rem := c.waiters[:0]
			for _, w := range c.waiters {
				if (w.sessionID == "" || w.sessionID == ev.SessionID) && w.method == ev.Method {
					select {
					case w.ch <- ev:
					default:
					}
					continue
				}
				rem = append(rem, w)
			}
			for i := len(rem); i < len(c.waiters); i++ {
				c.waiters[i] = eventWaiter{}
			}
			c.waiters = rem
			c.evMu.Unlock()
		}
	}
}

func (c *cdpClient) failAll(err error) {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	c.closed = true
	c.closeErr = err
	for id, ch := range c.pending {
		close(ch)
		delete(c.pending, id)
	}
	c.mu.Unlock()

	c.evMu.Lock()
	c.evClosed = true
	for i, w := range c.waiters {
		close(w.ch)
		c.waiters[i] = eventWaiter{}
	}
	c.waiters = nil
	c.evMu.Unlock()
}

func (c *cdpClient) Close() error {
	var err error
	c.once.Do(func() {
		c.failAll(errors.New("cdp client closed"))
		if c.conn != nil {
			// Attempt a brief graceful close, then cancel readCtx and force-close
			// via CloseNow so a dead or unresponsive remote peer cannot hang Close().
			closeDone := make(chan error, 1)
			go func() {
				closeDone <- c.conn.Close(websocket.StatusNormalClosure, "done")
			}()
			timer := time.NewTimer(500 * time.Millisecond)
			select {
			case err = <-closeDone:
				timer.Stop()
			case <-timer.C:
				if c.readCancel != nil {
					c.readCancel()
				}
				err = c.conn.CloseNow()
				// Do not block on <-closeDone here: under load coder/websocket's graceful
				// close handshake can still wait up to its internal 5s timeout even after
				// CloseNow(). Because closeDone is buffered (len 1), the goroutine exits
				// without leaking once Close returns.
			}
		}
		if c.readCancel != nil {
			c.readCancel()
		}
		if c.readDone != nil {
			timer := time.NewTimer(2 * time.Second)
			select {
			case <-c.readDone:
				timer.Stop()
			case <-timer.C:
				if c.conn != nil {
					_ = c.conn.CloseNow()
				}
				<-c.readDone
			}
		}
		if c.cleanup != nil {
			c.cleanup()
		}
	})
	return err
}

func (c *cdpClient) call(ctx context.Context, sessionID, method string, params any, out any) error {
	id := c.nextID.Add(1)
	var rawParams json.RawMessage
	if params != nil {
		b, err := json.Marshal(params)
		if err != nil {
			return fmt.Errorf("cdp marshal %s: %w", method, err)
		}
		rawParams = b
	}
	ch := make(chan cdpEnvelope, 1)
	c.mu.Lock()
	if c.closed {
		err := c.closeErr
		c.mu.Unlock()
		if err == nil {
			err = errors.New("cdp connection closed")
		}
		return fmt.Errorf("cdp %s: %w", method, err)
	}
	c.pending[id] = ch
	c.mu.Unlock()

	payload, err := json.Marshal(struct {
		ID        int64           `json:"id"`
		SessionID string          `json:"sessionId,omitempty"`
		Method    string          `json:"method"`
		Params    json.RawMessage `json:"params,omitempty"`
	}{
		ID:        id,
		SessionID: sessionID,
		Method:    method,
		Params:    rawParams,
	})
	if err != nil {
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return err
	}

	writeCtx, cancel := context.WithTimeout(ctx, defaultCDPTimeout)
	defer cancel()
	if err := c.conn.Write(writeCtx, websocket.MessageText, payload); err != nil {
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return fmt.Errorf("cdp write %s: %w", method, err)
	}

	select {
	case resp, ok := <-ch:
		if !ok {
			return fmt.Errorf("cdp %s: connection closed", method)
		}
		if resp.Error != nil {
			return fmt.Errorf("cdp %s: %w", method, resp.Error)
		}
		if out != nil && len(resp.Result) > 0 {
			if err := json.Unmarshal(resp.Result, out); err != nil {
				return fmt.Errorf("cdp decode %s result: %w", method, err)
			}
		}
		return nil
	case <-ctx.Done():
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return fmt.Errorf("cdp %s: %w", method, ctx.Err())
	}
}

func (c *cdpClient) waitEvent(sessionID, method string) (<-chan cdpEvent, func()) {
	ch := make(chan cdpEvent, 1)
	c.evMu.Lock()
	if c.evClosed {
		c.evMu.Unlock()
		close(ch)
		return ch, func() {}
	}
	c.waiters = append(c.waiters, eventWaiter{
		sessionID: sessionID,
		method:    method,
		ch:        ch,
	})
	c.evMu.Unlock()

	var once sync.Once
	cancel := func() {
		once.Do(func() {
			c.evMu.Lock()
			rem := c.waiters[:0]
			for _, w := range c.waiters {
				if w.ch == ch {
					continue
				}
				rem = append(rem, w)
			}
			for i := len(rem); i < len(c.waiters); i++ {
				c.waiters[i] = eventWaiter{}
			}
			c.waiters = rem
			c.evMu.Unlock()
		})
	}
	return ch, cancel
}

type isolatedContext struct {
	client           *cdpClient
	browserContextID string
	targetID         string
	sessionID        string
	closed           bool
}

func (c *cdpClient) newIsolatedContext(ctx context.Context) (*isolatedContext, error) {
	var bcRes struct {
		BrowserContextID string `json:"browserContextId"`
	}
	if err := c.call(ctx, "", "Target.createBrowserContext", map[string]any{
		"disposeOnDetach": true,
	}, &bcRes); err != nil {
		return nil, err
	}

	var tRes struct {
		TargetID string `json:"targetId"`
	}
	if err := c.call(ctx, "", "Target.createTarget", map[string]any{
		"url":              "about:blank",
		"browserContextId": bcRes.BrowserContextID,
	}, &tRes); err != nil {
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = c.call(cleanupCtx, "", "Target.disposeBrowserContext", map[string]any{
			"browserContextId": bcRes.BrowserContextID,
		}, nil)
		return nil, err
	}

	var aRes struct {
		SessionID string `json:"sessionId"`
	}
	if err := c.call(ctx, "", "Target.attachToTarget", map[string]any{
		"targetId": tRes.TargetID,
		"flatten":  true,
	}, &aRes); err != nil {
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = c.call(cleanupCtx, "", "Target.closeTarget", map[string]any{"targetId": tRes.TargetID}, nil)
		_ = c.call(cleanupCtx, "", "Target.disposeBrowserContext", map[string]any{"browserContextId": bcRes.BrowserContextID}, nil)
		return nil, err
	}

	return &isolatedContext{
		client:           c,
		browserContextID: bcRes.BrowserContextID,
		targetID:         tRes.TargetID,
		sessionID:        aRes.SessionID,
	}, nil
}

func (ic *isolatedContext) Close() {
	if ic == nil || ic.closed || ic.client == nil {
		return
	}
	ic.closed = true
	cleanupCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if ic.targetID != "" {
		_ = ic.client.call(cleanupCtx, "", "Target.closeTarget", map[string]any{"targetId": ic.targetID}, nil)
	}
	if ic.browserContextID != "" {
		_ = ic.client.call(cleanupCtx, "", "Target.disposeBrowserContext", map[string]any{"browserContextId": ic.browserContextID}, nil)
	}
}

func (ic *isolatedContext) evalString(ctx context.Context, expr string) (string, error) {
	var res struct {
		Result struct {
			Type        string          `json:"type"`
			Value       json.RawMessage `json:"value"`
			Description string          `json:"description"`
		} `json:"result"`
		ExceptionDetails *struct {
			Text string `json:"text"`
		} `json:"exceptionDetails"`
	}
	err := ic.client.call(ctx, ic.sessionID, "Runtime.evaluate", map[string]any{
		"expression":    expr,
		"returnByValue": true,
		"awaitPromise":  true,
	}, &res)
	if err != nil {
		return "", err
	}
	if res.ExceptionDetails != nil {
		return "", fmt.Errorf("js exception: %s", res.ExceptionDetails.Text)
	}
	if len(res.Result.Value) == 0 || string(res.Result.Value) == "null" {
		return "", nil
	}
	var s string
	if err := json.Unmarshal(res.Result.Value, &s); err == nil {
		return s, nil
	}
	return strings.Trim(string(res.Result.Value), `"`), nil
}

func (ic *isolatedContext) evalJSON(ctx context.Context, expr string, out any) error {
	var res struct {
		Result struct {
			Value json.RawMessage `json:"value"`
		} `json:"result"`
		ExceptionDetails *struct {
			Text string `json:"text"`
		} `json:"exceptionDetails"`
	}
	err := ic.client.call(ctx, ic.sessionID, "Runtime.evaluate", map[string]any{
		"expression":    expr,
		"returnByValue": true,
		"awaitPromise":  true,
	}, &res)
	if err != nil {
		return err
	}
	if res.ExceptionDetails != nil {
		return fmt.Errorf("js exception: %s", res.ExceptionDetails.Text)
	}
	if len(res.Result.Value) == 0 || string(res.Result.Value) == "null" {
		return nil
	}
	return json.Unmarshal(res.Result.Value, out)
}
