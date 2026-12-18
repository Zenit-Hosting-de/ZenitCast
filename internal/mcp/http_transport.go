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
	"strings"
	"sync"
	"sync/atomic"
)

const sessionHeader = "Mcp-Session-Id"

type httpTransport struct {
	cfg      ServerConfig
	secret   ServerSecret
	secrets  []string
	client   *http.Client // per-request guarded client (with Timeout)
	sseCli   *http.Client // long-lived guarded client (Timeout: 0) for SSE GET stream
	nextID   atomic.Int64
	closed   atomic.Bool
	mu       sync.RWMutex
	session  string
	endpoint string // discovered POST endpoint for legacy SSE transport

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
	resp, err := t.doPost(ctx, targetURL, payload)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	t.captureSession(resp)
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("%w: notify %s returned HTTP %d", ErrProtocol, method, resp.StatusCode)
	}
	return nil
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
	resp, err := t.doPost(ctx, t.cfg.URL, payload)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	t.captureSession(resp)

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		snippet, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		msg := strings.TrimSpace(Redact(string(snippet), t.secrets...))
		if msg != "" {
			return nil, fmt.Errorf("%w: HTTP %d: %s", ErrProtocol, resp.StatusCode, msg)
		}
		return nil, fmt.Errorf("%w: HTTP %d", ErrProtocol, resp.StatusCode)
	}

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
	resp, err := t.doPost(ctx, ep, payload)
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
	if t.sseStarted {
		ready := t.sseReady
		t.sseMu.Unlock()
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
		t.finishSSEReady(ready, fmt.Errorf("%w: invalid SSE URL: %s", ErrProtocol, Redact(err.Error(), t.secrets...)))
		close(done)
		return "", t.sseErr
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
			_ = dispatch()
			return nil
		}
	}
}

func (t *httpTransport) doPost(ctx context.Context, targetURL string, payload []byte) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, targetURL, bytes.NewReader(payload))
	if err != nil {
		return nil, fmt.Errorf("%w: build POST request: %s", ErrProtocol, Redact(err.Error(), t.secrets...))
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	t.applyAuthHeaders(req)
	t.mu.RLock()
	sid := t.session
	t.mu.RUnlock()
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
