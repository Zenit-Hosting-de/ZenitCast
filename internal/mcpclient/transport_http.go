package mcpclient

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/netguard"
)

// SessionHeader is the standard MCP Streamable HTTP session header.
const SessionHeader = "Mcp-Session-Id"

// HTTPOptions configures a Streamable HTTP / SSE MCP transport.
type HTTPOptions struct {
	Endpoint         string
	Headers          map[string]string
	HTTPClient       *http.Client
	AllowLocalhost   bool
	BlockPrivate     bool
	MaxResponseBytes int64
	Redactor         *Redactor
}

// HTTPTransport communicates with an MCP server over Streamable HTTP POST
// JSON-RPC 2.0, supporting both application/json and text/event-stream (SSE)
// responses and propagating Mcp-Session-Id across calls.
type HTTPTransport struct {
	endpoint  string
	headers   map[string]string
	client    *http.Client
	maxBytes  int64
	redactor  *Redactor
	mu        sync.RWMutex
	sessionID string
	closed    bool
}

// NewHTTPTransport validates opts and returns an HTTPTransport with SSRF
// protection via internal/netguard unless AllowLocalhost or a custom HTTPClient
// is provided.
func NewHTTPTransport(opts HTTPOptions) (*HTTPTransport, error) {
	ep := strings.TrimSpace(opts.Endpoint)
	u, err := url.Parse(ep)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return nil, fmt.Errorf("%w: Endpoint muss eine gültige http(s)-URL sein", ErrInvalidConfig)
	}
	headers := map[string]string{}
	for k, v := range opts.Headers {
		k = strings.TrimSpace(k)
		if k == "" || strings.ContainsAny(k, "\r\n") || strings.ContainsAny(v, "\r\n") {
			continue
		}
		headers[k] = v
	}
	maxBytes := opts.MaxResponseBytes
	if maxBytes <= 0 {
		maxBytes = DefaultMaxResponseBytes
	}
	hc := opts.HTTPClient
	if hc == nil {
		hc = NewGuardedHTTPClient(opts.AllowLocalhost, opts.BlockPrivate)
	}
	return &HTTPTransport{
		endpoint: ep,
		headers:  headers,
		client:   hc,
		maxBytes: maxBytes,
		redactor: opts.Redactor,
	}, nil
}

// NewGuardedHTTPClient creates an *http.Client protected by internal/netguard.
// When allowLocalhost is true, loopback addresses are permitted (for unit tests).
func NewGuardedHTTPClient(allowLocalhost, blockPrivate bool) *http.Client {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	dialer := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
	if !allowLocalhost {
		netguard.Guard(tr, dialer, func(ap netip.AddrPort) error {
			return netguard.Check(ap, blockPrivate)
		})
	} else {
		tr.DialContext = dialer.DialContext
	}
	return &http.Client{
		Transport: tr,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return errors.New("zu viele Weiterleitungen")
			}
			scheme := strings.ToLower(req.URL.Scheme)
			if scheme != "http" && scheme != "https" {
				return fmt.Errorf("nicht unterstütztes Weiterleitungs-Schema %q", req.URL.Scheme)
			}
			// Strip potentially sensitive headers whenever any prior hop in the
			// redirect chain differed in origin from the current target (blocks
			// multi-hop cross-origin bounce-back credential re-attachment).
			for _, prev := range via {
				if !sameOrigin(prev.URL, req.URL) {
					req.Header.Del("Authorization")
					req.Header.Del("Proxy-Authorization")
					req.Header.Del("Cookie")
					req.Header.Del("xi-api-key")
					req.Header.Del("X-API-Key")
					req.Header.Del("x-goog-api-key")
					break
				}
			}
			return nil
		},
	}
}

func sameOrigin(a, b *url.URL) bool {
	if a == nil || b == nil {
		return false
	}
	return strings.EqualFold(a.Scheme, b.Scheme) &&
		strings.EqualFold(a.Hostname(), b.Hostname()) &&
		effectivePort(a) == effectivePort(b)
}

func effectivePort(u *url.URL) string {
	if p := u.Port(); p != "" {
		return p
	}
	switch strings.ToLower(u.Scheme) {
	case "https":
		return "443"
	case "http":
		return "80"
	default:
		return ""
	}
}

// SessionID returns the Mcp-Session-Id currently negotiated with the server.
func (t *HTTPTransport) SessionID() string {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.sessionID
}

// Send posts a JSON-RPC request and parses either a JSON or SSE response.
func (t *HTTPTransport) Send(ctx context.Context, req rpcRequest) (rpcResponse, error) {
	t.mu.RLock()
	closed := t.closed
	sid := t.sessionID
	t.mu.RUnlock()
	if closed {
		return rpcResponse{}, ErrClosed
	}

	body, err := json.Marshal(req)
	if err != nil {
		return rpcResponse{}, err
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, t.endpoint, bytes.NewReader(body))
	if err != nil {
		return rpcResponse{}, t.redactErr(err)
	}
	t.applyHeaders(httpReq, sid)

	resp, err := t.client.Do(httpReq)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return rpcResponse{}, fmt.Errorf("%w: %s", ErrTimeout, t.redactStr(err.Error()))
		}
		if errors.Is(err, netguard.ErrBlocked) {
			return rpcResponse{}, fmt.Errorf("mcpclient: Zieladresse nicht erlaubt (SSRF-Schutz): %s", t.redactStr(err.Error()))
		}
		return rpcResponse{}, fmt.Errorf("mcpclient: HTTP-Anfrage fehlgeschlagen: %s", t.redactStr(err.Error()))
	}
	defer resp.Body.Close()

	t.captureSessionID(resp.Header)

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		snippet := t.readErrorSnippet(resp.Body)
		if snippet != "" {
			return rpcResponse{}, fmt.Errorf("mcpclient: HTTP %d: %s", resp.StatusCode, snippet)
		}
		return rpcResponse{}, fmt.Errorf("mcpclient: HTTP %d", resp.StatusCode)
	}

	mediaType, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	limited := io.LimitReader(resp.Body, t.maxBytes+1)
	if strings.EqualFold(mediaType, "text/event-stream") {
		return t.parseSSEResponse(limited, req.ID)
	}

	raw, err := io.ReadAll(limited)
	if err != nil {
		return rpcResponse{}, fmt.Errorf("mcpclient: Antwort konnte nicht gelesen werden: %s", t.redactStr(err.Error()))
	}
	if int64(len(raw)) > t.maxBytes {
		return rpcResponse{}, fmt.Errorf("mcpclient: HTTP-Antwort überschreitet Limit (%d Bytes)", t.maxBytes)
	}
	var rpcResp rpcResponse
	if err := json.Unmarshal(bytes.TrimSpace(raw), &rpcResp); err != nil {
		return rpcResponse{}, fmt.Errorf("mcpclient: ungültige JSON-RPC-Antwort: %s", t.redactStr(err.Error()))
	}
	return rpcResp, nil
}

// Notify posts a JSON-RPC notification; 200/202/204 responses are all accepted.
func (t *HTTPTransport) Notify(ctx context.Context, notif rpcNotification) error {
	t.mu.RLock()
	closed := t.closed
	sid := t.sessionID
	t.mu.RUnlock()
	if closed {
		return ErrClosed
	}
	body, err := json.Marshal(notif)
	if err != nil {
		return err
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, t.endpoint, bytes.NewReader(body))
	if err != nil {
		return t.redactErr(err)
	}
	t.applyHeaders(httpReq, sid)

	resp, err := t.client.Do(httpReq)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return fmt.Errorf("%w: %s", ErrTimeout, t.redactStr(err.Error()))
		}
		return fmt.Errorf("mcpclient: HTTP-Benachrichtigung fehlgeschlagen: %s", t.redactStr(err.Error()))
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))

	t.captureSessionID(resp.Header)

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("mcpclient: HTTP %d bei Benachrichtigung %s", resp.StatusCode, notif.Method)
	}
	return nil
}

// Close marks the transport closed.
func (t *HTTPTransport) Close() error {
	t.mu.Lock()
	t.closed = true
	t.mu.Unlock()
	return nil
}

func (t *HTTPTransport) applyHeaders(req *http.Request, sessionID string) {
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	for k, v := range t.headers {
		req.Header.Set(k, v)
	}
	if sessionID != "" {
		req.Header.Set(SessionHeader, sessionID)
	}
}

func (t *HTTPTransport) captureSessionID(h http.Header) {
	if sid := strings.TrimSpace(h.Get(SessionHeader)); sid != "" {
		t.mu.Lock()
		t.sessionID = sid
		t.mu.Unlock()
	}
}

func (t *HTTPTransport) readErrorSnippet(r io.Reader) string {
	b, _ := io.ReadAll(io.LimitReader(r, 1024))
	s := strings.TrimSpace(string(b))
	if s == "" {
		return ""
	}
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > 300 {
		s = s[:300]
	}
	return t.redactStr(s)
}

func (t *HTTPTransport) parseSSEResponse(r io.Reader, expectedID int64) (rpcResponse, error) {
	scanner := bufio.NewScanner(r)
	buf := make([]byte, 64*1024)
	maxScan := int(t.maxBytes)
	if maxScan <= 0 || maxScan > DefaultMaxResponseBytes {
		maxScan = DefaultMaxResponseBytes
	}
	scanner.Buffer(buf, maxScan)

	var dataLines []string
	var fallback *rpcResponse

	flush := func() (*rpcResponse, bool) {
		if len(dataLines) == 0 {
			return nil, false
		}
		payload := strings.TrimSpace(strings.Join(dataLines, "\n"))
		dataLines = dataLines[:0]
		if payload == "" || payload == "[DONE]" {
			return nil, false
		}
		var msg rpcResponse
		if err := json.Unmarshal([]byte(payload), &msg); err != nil {
			return nil, false
		}
		if len(msg.ID) == 0 {
			// Server notification or log message — skip.
			return nil, false
		}
		if id, ok := parseNumericID(msg.ID); ok && id == expectedID {
			return &msg, true
		}
		if fallback == nil && (len(msg.Result) > 0 || msg.Error != nil) {
			cp := msg
			fallback = &cp
		}
		return nil, false
	}

	for scanner.Scan() {
		line := scanner.Text()
		if line == "" {
			if match, ok := flush(); ok {
				return *match, nil
			}
			continue
		}
		if strings.HasPrefix(line, ":") {
			continue
		}
		if strings.HasPrefix(line, "data:") {
			val := strings.TrimPrefix(line, "data:")
			val = strings.TrimPrefix(val, " ")
			dataLines = append(dataLines, val)
		}
	}
	if err := scanner.Err(); err != nil {
		return rpcResponse{}, fmt.Errorf("mcpclient: SSE-Stream-Fehler: %s", t.redactStr(err.Error()))
	}
	if match, ok := flush(); ok {
		return *match, nil
	}
	if fallback != nil {
		return *fallback, nil
	}
	return rpcResponse{}, errors.New("mcpclient: SSE-Antwort enthielt keine JSON-RPC-Antwort")
}

func (t *HTTPTransport) redactStr(s string) string {
	if t.redactor != nil {
		return t.redactor.Redact(s)
	}
	return RedactSecrets(s)
}

func (t *HTTPTransport) redactErr(err error) error {
	if t.redactor != nil {
		return t.redactor.RedactError(err)
	}
	return errors.New(RedactSecrets(err.Error()))
}
