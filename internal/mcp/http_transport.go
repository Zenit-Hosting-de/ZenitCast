package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	sessionHeader        = "Mcp-Session-Id"
	maxIdempotentRetries = 2
	retryBaseBackoff     = 100 * time.Millisecond
	maxRetryAfter        = 5 * time.Second
)

type httpTransport struct {
	cfg        ServerConfig
	secret     ServerSecret
	secrets    []string
	client     *http.Client // per-request guarded client (with Timeout)
	sseCli     *http.Client // long-lived guarded client (Timeout: 0) for SSE GET stream
	nextID     atomic.Int64
	closed     atomic.Bool
	mu         sync.RWMutex
	session    string
	sessionGen uint64
	endpoint   string // discovered POST endpoint for legacy SSE transport
	reinitMu   sync.Mutex

	sseMu      sync.Mutex
	sseCancel  context.CancelFunc
	sseStarted bool
	sseErr     error
	sseReady   chan struct{}
	sseDone    chan struct{}

	pendMu  sync.Mutex
	pending map[int64]chan rpcResponse
}

func newHTTPTransport(cfg ServerConfig, secret ServerSecret, override *http.Client) (*httpTransport, error) {
	cfg = cfg.withDefaults()
	u, err := url.Parse(cfg.URL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("%w: invalid MCP server URL", ErrProtocol)
	}
	t := &httpTransport{
		cfg:     cfg,
		secret:  cloneSecret(secret),
		secrets: secret.values(),
		client:  newGuardedHTTPClient(cfg.Timeout, cfg.AllowPrivate, override),
		sseCli:  newGuardedHTTPClient(0, cfg.AllowPrivate, override),
		pending: make(map[int64]chan rpcResponse),
	}
	return t, nil
}

func (t *httpTransport) Call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	if t.closed.Load() {
		return nil, fmt.Errorf("%w: transport closed", ErrProtocol)
	}
	id := t.nextID.Add(1)
	reqBody := rpcRequest{
		JSONRPC: "2.0",
		ID:      id,
		Method:  method,
		Params:  params,
	}
	if t.cfg.Transport == TransportSSE {
		return t.callSSE(ctx, id, reqBody)
	}
	return t.callStreamableHTTP(ctx, id, reqBody)
}

func (t *httpTransport) Notify(ctx context.Context, method string, params any) error {
	if t.closed.Load() {
		return fmt.Errorf("%w: transport closed", ErrProtocol)
	}
	note := rpcNotification{
		JSONRPC: "2.0",
		Method:  method,
		Params:  params,
	}
	targetURL := t.cfg.URL
	if t.cfg.Transport == TransportSSE {
		ep, err := t.ensureSSE(ctx)
		if err != nil {
			return err
		}
		targetURL = ep
	}
	payload, err := json.Marshal(note)
	if err != nil {
		return fmt.Errorf("%w: marshal notification: %s", ErrProtocol, Redact(err.Error(), t.secrets...))
	}
	allowRetry := method == "notifications/initialized"
	reinitAttempted := false
	for {
		sid, gen := t.currentSession()
		resp, err := t.doPostWithRetry(ctx, targetURL, payload, sid, allowRetry)
		if err != nil {
			return err
		}
		if t.cfg.Transport == TransportStreamableHTTP &&
			(resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusGone) &&
			sid != "" && !reinitAttempted && method != "notifications/initialized" {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1024))
			resp.Body.Close()
			if rerr := t.reinitializeSession(ctx, sid, gen); rerr != nil {
				return rerr
			}
			reinitAttempted = true
			continue
		}
		defer resp.Body.Close()
		t.captureSession(resp)
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return fmt.Errorf("%w: notify %s returned HTTP %d", ErrProtocol, method, resp.StatusCode)
		}
		return nil
	}
}

func (t *httpTransport) Close() error {
	if !t.closed.CompareAndSwap(false, true) {
		return nil
	}
	t.sseMu.Lock()
	cancel := t.sseCancel
	done := t.sseDone
	t.sseMu.Unlock()
	if cancel != nil {
		cancel()
	}
	if done != nil {
		<-done
	}
	t.failAllPending(fmt.Errorf("%w: transport closed", ErrProtocol))
	if t.client != nil {
		t.client.CloseIdleConnections()
	}
	if t.sseCli != nil {
		t.sseCli.CloseIdleConnections()
	}
	return nil
}

func (t *httpTransport) callStreamableHTTP(ctx context.Context, id int64, reqBody rpcRequest) (json.RawMessage, error) {
	payload, err := json.Marshal(reqBody)
	if err != nil {
		return nil, fmt.Errorf("%w: marshal request: %s", ErrProtocol, Redact(err.Error(), t.secrets...))
	}
	allowRetry := isIdempotentMethod(reqBody.Method)
	reinitAttempted := false
	for {
		sid, gen := t.currentSession()
		resp, err := t.doPostWithRetry(ctx, t.cfg.URL, payload, sid, allowRetry)
		if err != nil {
			return nil, err
		}
		if (resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusGone) &&
			sid != "" && !reinitAttempted && reqBody.Method != "initialize" {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1024))
			resp.Body.Close()
			if rerr := t.reinitializeSession(ctx, sid, gen); rerr != nil {
				return nil, rerr
			}
			reinitAttempted = true
			continue
		}
		defer resp.Body.Close()
		t.captureSession(resp)

		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return nil, t.httpStatusErr(resp)
		}
		return t.decodeRPCResponse(resp, id)
	}
}

func (t *httpTransport) decodeRPCResponse(resp *http.Response, id int64) (json.RawMessage, error) {
	ct := normalizeMIME(resp.Header.Get("Content-Type"))
	if ct == "text/event-stream" {
		rpcResp, err := t.readSSEResponse(resp.Body, id)
		if err != nil {
			return nil, err
		}
		return t.unwrapRPC(rpcResp)
	}

	body, err := readLimited(resp.Body, t.cfg.MaxResponseBytes)
	if err != nil {
		return nil, err
	}
	if len(bytes.TrimSpace(body)) == 0 {
		return nil, fmt.Errorf("%w: empty JSON-RPC response", ErrInvalidResponse)
	}
	var rpcResp rpcResponse
	if err := json.Unmarshal(body, &rpcResp); err != nil {
		return nil, fmt.Errorf("%w: decode JSON-RPC response: %s", ErrInvalidResponse, Redact(err.Error(), t.secrets...))
	}
	return t.unwrapRPC(rpcResp)
}

func (t *httpTransport) httpStatusErr(resp *http.Response) error {
	snippet, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
	msg := strings.TrimSpace(Redact(string(snippet), t.secrets...))
	if msg != "" {
		return fmt.Errorf("%w: HTTP %d: %s", ErrProtocol, resp.StatusCode, msg)
	}
	return fmt.Errorf("%w: HTTP %d", ErrProtocol, resp.StatusCode)
}

func (t *httpTransport) reinitializeSession(ctx context.Context, staleSID string, staleGen uint64) error {
	t.reinitMu.Lock()
	defer t.reinitMu.Unlock()

	if t.closed.Load() {
		return fmt.Errorf("%w: transport closed", ErrProtocol)
	}

	t.mu.Lock()
	if t.sessionGen != staleGen {
		t.mu.Unlock()
		return nil
	}
	if t.session == staleSID {
		t.session = ""
	}
	t.mu.Unlock()

	initID := t.nextID.Add(1)
	initReq := rpcRequest{
		JSONRPC: "2.0",
		ID:      initID,
		Method:  "initialize",
		Params:  defaultInitParams(),
	}
	initPayload, err := json.Marshal(initReq)
	if err != nil {
		return fmt.Errorf("%w: marshal re-initialize request: %s", ErrProtocol, Redact(err.Error(), t.secrets...))
	}
	resp, err := t.doPostWithRetry(ctx, t.cfg.URL, initPayload, "", true)
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		statusErr := t.httpStatusErr(resp)
		resp.Body.Close()
		return statusErr
	}
	t.captureSession(resp)
	_, decodeErr := t.decodeRPCResponse(resp, initID)
	resp.Body.Close()
	if decodeErr != nil {
		return decodeErr
	}

	note := rpcNotification{
		JSONRPC: "2.0",
		Method:  "notifications/initialized",
		Params:  map[string]any{},
	}
	notePayload, err := json.Marshal(note)
	if err != nil {
		return fmt.Errorf("%w: marshal re-initialized notification: %s", ErrProtocol, Redact(err.Error(), t.secrets...))
	}
	newSID, _ := t.currentSession()
	nresp, err := t.doPostWithRetry(ctx, t.cfg.URL, notePayload, newSID, true)
	if err != nil {
		return err
	}
	t.captureSession(nresp)
	_, _ = io.Copy(io.Discard, io.LimitReader(nresp.Body, 4096))
	nresp.Body.Close()
	if nresp.StatusCode < 200 || nresp.StatusCode >= 300 {
		return fmt.Errorf("%w: notify notifications/initialized returned HTTP %d", ErrProtocol, nresp.StatusCode)
	}

	t.mu.Lock()
	t.sessionGen++
	t.mu.Unlock()
	return nil
}

func (t *httpTransport) callSSE(ctx context.Context, id int64, reqBody rpcRequest) (json.RawMessage, error) {
	ep, err := t.ensureSSE(ctx)
	if err != nil {
		return nil, err
	}
	ch := make(chan rpcResponse, 1)
	t.pendMu.Lock()
	t.pending[id] = ch
	t.pendMu.Unlock()
	defer func() {
		t.pendMu.Lock()
		delete(t.pending, id)
		t.pendMu.Unlock()
	}()

	payload, err := json.Marshal(reqBody)
	if err != nil {
		return nil, fmt.Errorf("%w: marshal request: %s", ErrProtocol, Redact(err.Error(), t.secrets...))
	}
	sid, _ := t.currentSession()
	resp, err := t.doPostWithRetry(ctx, ep, payload, sid, isIdempotentMethod(reqBody.Method))
	if err != nil {
		return nil, err
	}
	t.captureSession(resp)
	body, _ := io.ReadAll(io.LimitReader(resp.Body, t.cfg.MaxResponseBytes+1))
	resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		msg := strings.TrimSpace(Redact(string(body[:min(len(body), 1024)]), t.secrets...))
		if msg != "" {
			return nil, fmt.Errorf("%w: HTTP %d: %s", ErrProtocol, resp.StatusCode, msg)
		}
		return nil, fmt.Errorf("%w: HTTP %d", ErrProtocol, resp.StatusCode)
	}
	// Some SSE servers respond synchronously with JSON to the POST; accept that too.
	if normalizeMIME(resp.Header.Get("Content-Type")) == "application/json" && len(bytes.TrimSpace(body)) > 0 {
		var rpcResp rpcResponse
		if err := json.Unmarshal(body, &rpcResp); err == nil && (len(rpcResp.Result) > 0 || rpcResp.Error != nil) {
			return t.unwrapRPC(rpcResp)
		}
	}

	t.sseMu.Lock()
	done := t.sseDone
	t.sseMu.Unlock()

	select {
	case rpcResp := <-ch:
		return t.unwrapRPC(rpcResp)
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-done:
		// Check if response arrived right before stream closed.
		select {
		case rpcResp := <-ch:
			return t.unwrapRPC(rpcResp)
		default:
		}
		t.sseMu.Lock()
		serr := t.sseErr
		t.sseMu.Unlock()
		if serr != nil {
			return nil, serr
		}
		return nil, fmt.Errorf("%w: SSE stream closed before response", ErrProtocol)
	}
}

func (t *httpTransport) ensureSSE(ctx context.Context) (string, error) {
	t.sseMu.Lock()
	if t.closed.Load() {
		t.sseMu.Unlock()
		return "", fmt.Errorf("%w: transport closed", ErrProtocol)
	}
	if t.sseStarted {
		ready := t.sseReady
		done := t.sseDone
		t.sseMu.Unlock()
		select {
		case <-ready:
			select {
			case <-done:
				t.sseMu.Lock()
				err := t.sseErr
				t.sseMu.Unlock()
				if err != nil {
					return "", err
				}
				return "", fmt.Errorf("%w: SSE stream closed", ErrProtocol)
			default:
			}
			t.mu.RLock()
			ep := t.endpoint
			t.mu.RUnlock()
			if ep != "" {
				return ep, nil
			}
			t.sseMu.Lock()
			err := t.sseErr
			t.sseMu.Unlock()
			if err != nil {
				return "", err
			}
			return "", fmt.Errorf("%w: SSE endpoint not received", ErrProtocol)
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	streamCtx, cancel := context.WithCancel(context.Background())
	ready := make(chan struct{})
	done := make(chan struct{})
	t.sseStarted = true
	t.sseCancel = cancel
	t.sseReady = ready
	t.sseDone = done
	t.sseErr = nil
	t.sseMu.Unlock()

	req, err := http.NewRequestWithContext(streamCtx, http.MethodGet, t.cfg.URL, nil)
	if err != nil {
		cancel()
		wrapped := fmt.Errorf("%w: invalid SSE URL: %s", ErrProtocol, Redact(err.Error(), t.secrets...))
		t.finishSSEReady(ready, wrapped)
		close(done)
		return "", wrapped
	}
	req.Header.Set("Accept", "text/event-stream")
	t.applyAuthHeaders(req)

	resp, err := t.sseCli.Do(req)
	if err != nil {
		cancel()
		wrapped := fmt.Errorf("%w: SSE connect failed: %s", ErrProtocol, Redact(err.Error(), t.secrets...))
		t.finishSSEReady(ready, wrapped)
		close(done)
		return "", wrapped
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		resp.Body.Close()
		cancel()
		wrapped := fmt.Errorf("%w: SSE connect returned HTTP %d", ErrProtocol, resp.StatusCode)
		t.finishSSEReady(ready, wrapped)
		close(done)
		return "", wrapped
	}
	t.captureSession(resp)

	go t.runSSEReader(resp.Body, ready, done)

	select {
	case <-ready:
		t.mu.RLock()
		ep := t.endpoint
		t.mu.RUnlock()
		if ep != "" {
			return ep, nil
		}
		t.sseMu.Lock()
		err := t.sseErr
		t.sseMu.Unlock()
		if err != nil {
			return "", err
		}
		return "", fmt.Errorf("%w: SSE endpoint not received", ErrProtocol)
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

func (t *httpTransport) finishSSEReady(ready chan struct{}, err error) {
	t.sseMu.Lock()
	if err != nil && t.sseErr == nil {
		t.sseErr = err
	}
	t.sseMu.Unlock()
	select {
	case <-ready:
	default:
		close(ready)
	}
}

func (t *httpTransport) runSSEReader(body io.ReadCloser, ready, done chan struct{}) {
	defer close(done)
	defer body.Close()

	baseURL, _ := url.Parse(t.cfg.URL)
	var readyOnce sync.Once
	markReady := func(err error) {
		readyOnce.Do(func() {
			t.finishSSEReady(ready, err)
		})
	}

	err := consumeSSE(body, t.cfg.MaxResponseBytes, func(event, data string) bool {
		switch event {
		case "endpoint":
			epStr := strings.TrimSpace(data)
			if epStr == "" {
				return false
			}
			epURL, parseErr := url.Parse(epStr)
			if parseErr != nil {
				markReady(fmt.Errorf("%w: invalid SSE endpoint URL", ErrProtocol))
				return true
			}
			if baseURL != nil {
				epURL = baseURL.ResolveReference(epURL)
			}
			if (epURL.Scheme != "http" && epURL.Scheme != "https") || epURL.Host == "" {
				markReady(fmt.Errorf("%w: invalid SSE endpoint scheme", ErrProtocol))
				return true
			}
			if baseURL == nil || !strings.EqualFold(epURL.Scheme, baseURL.Scheme) || !strings.EqualFold(epURL.Host, baseURL.Host) || epURL.User != nil {
				markReady(fmt.Errorf("%w: cross-origin SSE endpoint rejected", ErrProtocol))
				return true
			}
			t.mu.Lock()
			t.endpoint = epURL.String()
			t.mu.Unlock()
			markReady(nil)
		case "", "message":
			trimmed := strings.TrimSpace(data)
			if trimmed == "" {
				return false
			}
			var rpcResp rpcResponse
			if uerr := json.Unmarshal([]byte(trimmed), &rpcResp); uerr != nil {
				return false
			}
			if id, ok := parseRPCID(rpcResp.ID); ok {
				t.pendMu.Lock()
				ch, exists := t.pending[id]
				t.pendMu.Unlock()
				if exists {
					select {
					case ch <- rpcResp:
					default:
					}
				}
			}
		}
		return false
	})
	if err != nil && !t.closed.Load() {
		wrapped := fmt.Errorf("%w: SSE stream error: %s", ErrProtocol, Redact(err.Error(), t.secrets...))
		t.sseMu.Lock()
		if t.sseErr == nil {
			t.sseErr = wrapped
		}
		t.sseMu.Unlock()
		markReady(wrapped)
		t.failAllPending(wrapped)
		return
	}
	markReady(fmt.Errorf("%w: SSE stream closed before endpoint event", ErrProtocol))
}

func (t *httpTransport) readSSEResponse(body io.Reader, wantID int64) (rpcResponse, error) {
	var found rpcResponse
	var got bool
	err := consumeSSE(body, t.cfg.MaxResponseBytes, func(event, data string) bool {
		if event != "" && event != "message" {
			return false
		}
		trimmed := strings.TrimSpace(data)
		if trimmed == "" {
			return false
		}
		var rpcResp rpcResponse
		if err := json.Unmarshal([]byte(trimmed), &rpcResp); err != nil {
			return false
		}
		if id, ok := parseRPCID(rpcResp.ID); ok && id == wantID {
			found = rpcResp
			got = true
			return true
		}
		return false
	})
	if got {
		return found, nil
	}
	if err != nil {
		return rpcResponse{}, fmt.Errorf("%w: read SSE response: %s", ErrInvalidResponse, Redact(err.Error(), t.secrets...))
	}
	return rpcResponse{}, fmt.Errorf("%w: SSE stream ended without response for request %d", ErrInvalidResponse, wantID)
}

func consumeSSE(r io.Reader, maxEventBytes int64, handle func(event, data string) (stop bool)) error {
	br := bufio.NewReaderSize(r, 16*1024)
	var event string
	var dataLines []string
	var eventBytes int64

	dispatch := func() bool {
		if event == "" && len(dataLines) == 0 {
			return false
		}
		ev := event
		data := strings.Join(dataLines, "\n")
		event = ""
		dataLines = dataLines[:0]
		eventBytes = 0
		return handle(ev, data)
	}

	for {
		lineBytes, err := readBoundedLine(br, maxEventBytes)
		if err != nil && !errors.Is(err, io.EOF) {
			return err
		}
		if len(lineBytes) > 0 || !errors.Is(err, io.EOF) {
			line := strings.TrimRight(string(lineBytes), "\r\n")
			switch {
			case line == "":
				if dispatch() {
					return nil
				}
			case strings.HasPrefix(line, ":"):
				// SSE comment / keepalive
			case strings.HasPrefix(line, "event:"):
				event = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
			case strings.HasPrefix(line, "data:"):
				val := strings.TrimPrefix(line, "data:")
				val = strings.TrimPrefix(val, " ")
				eventBytes += int64(len(val))
				if maxEventBytes > 0 && eventBytes > maxEventBytes {
					return fmt.Errorf("%w: SSE event exceeds size limit", ErrInvalidResponse)
				}
				dataLines = append(dataLines, val)
			}
		}
		if errors.Is(err, io.EOF) {
			return nil
		}
	}
}

func (t *httpTransport) doPostWithRetry(ctx context.Context, targetURL string, payload []byte, sid string, allowRetry bool) (*http.Response, error) {
	maxRetries := 0
	if allowRetry {
		maxRetries = maxIdempotentRetries
	}
	for attempt := 0; ; attempt++ {
		resp, err := t.doPostWithSession(ctx, targetURL, payload, sid)
		if err != nil {
			return nil, err
		}
		if attempt < maxRetries && isTransientHTTPStatus(resp.StatusCode) {
			wait := retryDelay(attempt, resp.Header.Get("Retry-After"), time.Now())
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1024))
			resp.Body.Close()
			if serr := sleepWithContext(ctx, wait); serr != nil {
				return nil, serr
			}
			continue
		}
		return resp, nil
	}
}

func (t *httpTransport) doPostWithSession(ctx context.Context, targetURL string, payload []byte, sid string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, targetURL, bytes.NewReader(payload))
	if err != nil {
		return nil, fmt.Errorf("%w: build POST request: %s", ErrProtocol, Redact(err.Error(), t.secrets...))
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	t.applyAuthHeaders(req)
	if sid != "" {
		req.Header.Set(sessionHeader, sid)
	}
	resp, err := t.client.Do(req)
	if err != nil {
		if errors.Is(ctx.Err(), context.Canceled) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("%w: POST failed: %s", ErrProtocol, Redact(err.Error(), t.secrets...))
	}
	return resp, nil
}

func (t *httpTransport) currentSession() (string, uint64) {
	t.mu.RLock()
	sid := t.session
	gen := t.sessionGen
	t.mu.RUnlock()
	return sid, gen
}

func isIdempotentMethod(method string) bool {
	switch method {
	case "initialize", "tools/list":
		return true
	default:
		return false
	}
}

func isTransientHTTPStatus(code int) bool {
	switch code {
	case http.StatusTooManyRequests,
		http.StatusBadGateway,
		http.StatusServiceUnavailable,
		http.StatusGatewayTimeout:
		return true
	default:
		return false
	}
}

func retryDelay(attempt int, retryAfterHeader string, now time.Time) time.Duration {
	if d, ok := parseRetryAfter(retryAfterHeader, now); ok {
		return d
	}
	d := retryBaseBackoff << attempt
	if d > maxRetryAfter {
		return maxRetryAfter
	}
	return d
}

func parseRetryAfter(val string, now time.Time) (time.Duration, bool) {
	val = strings.TrimSpace(val)
	if val == "" {
		return 0, false
	}
	if secs, err := strconv.Atoi(val); err == nil {
		if secs < 0 {
			secs = 0
		}
		d := time.Duration(secs) * time.Second
		if d > maxRetryAfter {
			d = maxRetryAfter
		}
		return d, true
	}
	if when, err := http.ParseTime(val); err == nil {
		d := when.Sub(now)
		if d < 0 {
			d = 0
		}
		if d > maxRetryAfter {
			d = maxRetryAfter
		}
		return d, true
	}
	return 0, false
}

func sleepWithContext(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
			return nil
		}
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (t *httpTransport) applyAuthHeaders(req *http.Request) {
	if t.secret.Token != "" {
		req.Header.Set("Authorization", "Bearer "+t.secret.Token)
	}
	for k, v := range t.secret.Headers {
		k = strings.TrimSpace(k)
		if k == "" || strings.ContainsAny(k, "\r\n") || strings.ContainsAny(v, "\r\n") {
			continue
		}
		req.Header.Set(k, v)
	}
}

func (t *httpTransport) captureSession(resp *http.Response) {
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return
	}
	if sid := strings.TrimSpace(resp.Header.Get(sessionHeader)); sid != "" {
		t.mu.Lock()
		t.session = sid
		t.mu.Unlock()
	}
}

func (t *httpTransport) unwrapRPC(rpcResp rpcResponse) (json.RawMessage, error) {
	if rpcResp.Error != nil {
		return nil, fmt.Errorf("%w: JSON-RPC %d: %s", ErrProtocol, rpcResp.Error.Code, Redact(rpcResp.Error.Message, t.secrets...))
	}
	return rpcResp.Result, nil
}

func (t *httpTransport) failAllPending(err error) {
	t.pendMu.Lock()
	defer t.pendMu.Unlock()
	for id, ch := range t.pending {
		select {
		case ch <- rpcResponse{Error: &rpcError{Code: -32000, Message: err.Error()}}:
		default:
		}
		delete(t.pending, id)
	}
}

func readLimited(r io.Reader, max int64) ([]byte, error) {
	if max <= 0 {
		max = DefaultMaxResponseBytes
	}
	data, err := io.ReadAll(io.LimitReader(r, max+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > max {
		return nil, fmt.Errorf("%w: response exceeds %d bytes", ErrInvalidResponse, max)
	}
	return data, nil
}
