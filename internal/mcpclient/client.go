package mcpclient

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"time"
)

// ServerConfig holds all parameters needed to connect to an MCP server.
type ServerConfig struct {
	Transport string
	Endpoint  string
	Command   string
	Args      []string
	Headers   map[string]string
	Env       map[string]string

	// Secrets lists raw secret strings (e.g. API keys, tokens) that must be
	// redacted from errors and diagnostics.
	Secrets []string

	HandshakeTimeout time.Duration
	CallTimeout      time.Duration
	ClientInfo       Implementation

	// AllowLocalhost permits loopback HTTP endpoints (for unit tests).
	AllowLocalhost bool
	// BlockPrivate blocks RFC1918/private IP ranges for HTTP endpoints.
	BlockPrivate bool
	// HTTPClient overrides the default SSRF-guarded client (for tests).
	HTTPClient *http.Client
}

// ClientOptions configures a Client wrapping an existing Transport.
type ClientOptions struct {
	HandshakeTimeout time.Duration
	CallTimeout      time.Duration
	ClientInfo       Implementation
	Redactor         *Redactor
}

// Client is a JSON-RPC 2.0 MCP client.
type Client struct {
	transport        Transport
	redactor         *Redactor
	handshakeTimeout time.Duration
	callTimeout      time.Duration
	clientInfo       Implementation
	nextID           atomic.Int64
}

// NewClient wraps transport with MCP protocol methods, timeouts and redaction.
func NewClient(transport Transport, opts ClientOptions) *Client {
	ht := opts.HandshakeTimeout
	if ht <= 0 {
		ht = DefaultHandshakeTimeout
	}
	ct := opts.CallTimeout
	if ct <= 0 {
		ct = DefaultCallTimeout
	}
	ci := opts.ClientInfo
	if ci.Name == "" {
		ci = Implementation{Name: "ZenitCast", Version: "1.0.0"}
	}
	red := opts.Redactor
	if red == nil {
		red = NewRedactor()
	}
	return &Client{
		transport:        transport,
		redactor:         red,
		handshakeTimeout: ht,
		callTimeout:      ct,
		clientInfo:       ci,
	}
}

func buildRedactor(cfg ServerConfig) *Redactor {
	red := NewRedactor(cfg.Secrets...)
	for k, v := range cfg.Headers {
		lk := strings.ToLower(k)
		if strings.Contains(lk, "auth") || strings.Contains(lk, "key") || strings.Contains(lk, "token") || strings.Contains(lk, "secret") {
			red.Add(v)
		}
	}
	for k, v := range cfg.Env {
		lk := strings.ToLower(k)
		if strings.Contains(lk, "key") || strings.Contains(lk, "token") || strings.Contains(lk, "secret") || strings.Contains(lk, "pass") {
			red.Add(v)
		}
	}
	return red
}

// Dial builds the configured transport and returns a connected MCP Client.
func Dial(ctx context.Context, cfg ServerConfig) (*Client, error) {
	red := buildRedactor(cfg)

	var tr Transport
	var err error
	switch strings.ToLower(strings.TrimSpace(cfg.Transport)) {
	case "", TransportHTTP, TransportSSE:
		tr, err = NewHTTPTransport(HTTPOptions{
			Endpoint:       cfg.Endpoint,
			Headers:        cfg.Headers,
			HTTPClient:     cfg.HTTPClient,
			AllowLocalhost: cfg.AllowLocalhost,
			BlockPrivate:   cfg.BlockPrivate,
			Redactor:       red,
		})
	case TransportStdio:
		tr, err = NewStdioTransport(ctx, StdioOptions{
			Command:  cfg.Command,
			Args:     cfg.Args,
			Env:      cfg.Env,
			Redactor: red,
		})
	default:
		return nil, fmt.Errorf("%w: unbekannter Transport „%s“", ErrInvalidConfig, cfg.Transport)
	}
	if err != nil {
		return nil, red.RedactError(err)
	}
	return NewClient(tr, ClientOptions{
		HandshakeTimeout: cfg.HandshakeTimeout,
		CallTimeout:      cfg.CallTimeout,
		ClientInfo:       cfg.ClientInfo,
		Redactor:         red,
	}), nil
}

// Close closes the underlying transport.
func (c *Client) Close() error {
	if c == nil || c.transport == nil {
		return nil
	}
	return c.transport.Close()
}

// Redactor returns the client's secret redactor.
func (c *Client) Redactor() *Redactor { return c.redactor }

// Initialize runs the MCP initialize handshake followed by notifications/initialized.
func (c *Client) Initialize(ctx context.Context) (*InitializeResult, error) {
	ctx, cancel := withBoundedTimeout(ctx, c.handshakeTimeout)
	defer cancel()

	params := map[string]any{
		"protocolVersion": DefaultProtocolVersion,
		"capabilities":    map[string]any{},
		"clientInfo":      c.clientInfo,
	}
	raw, err := c.call(ctx, "initialize", params)
	if err != nil {
		return nil, err
	}
	var res InitializeResult
	if err := json.Unmarshal(raw, &res); err != nil {
		return nil, c.redactor.RedactError(fmt.Errorf("mcpclient: initialize-Antwort ungültig: %w", err))
	}
	if err := c.notify(ctx, "notifications/initialized", nil); err != nil {
		// Some servers return 204/202, others do not require initialized; still propagate real transport errors.
		return &res, err
	}
	return &res, nil
}

// ListTools fetches all tools from the MCP server, following nextCursor pagination.
func (c *Client) ListTools(ctx context.Context) ([]Tool, error) {
	ctx, cancel := withBoundedTimeout(ctx, c.handshakeTimeout)
	defer cancel()

	all := []Tool{}
	cursor := ""
	seenCursors := map[string]struct{}{}
	for page := 0; page < maxListToolsPages; page++ {
		var params any
		if cursor != "" {
			params = map[string]any{"cursor": cursor}
		} else {
			params = map[string]any{}
		}
		raw, err := c.call(ctx, "tools/list", params)
		if err != nil {
			return nil, err
		}
		var res listToolsResult
		if err := json.Unmarshal(raw, &res); err != nil {
			return nil, c.redactor.RedactError(fmt.Errorf("mcpclient: tools/list-Antwort ungültig: %w", err))
		}
		all = append(all, res.Tools...)
		if res.NextCursor == "" {
			break
		}
		if _, dup := seenCursors[res.NextCursor]; dup {
			break
		}
		seenCursors[res.NextCursor] = struct{}{}
		cursor = res.NextCursor
	}
	return all, nil
}

// CallTool invokes a named MCP tool with the given arguments.
func (c *Client) CallTool(ctx context.Context, name string, args map[string]any) (*CallToolResult, error) {
	if strings.TrimSpace(name) == "" {
		return nil, fmt.Errorf("%w: Tool-Name fehlt", ErrInvalidConfig)
	}
	ctx, cancel := withBoundedTimeout(ctx, c.callTimeout)
	defer cancel()

	if args == nil {
		args = map[string]any{}
	}
	params := map[string]any{
		"name":      name,
		"arguments": args,
	}
	raw, err := c.call(ctx, "tools/call", params)
	if err != nil {
		return nil, err
	}
	var res CallToolResult
	if err := json.Unmarshal(raw, &res); err != nil {
		return nil, c.redactor.RedactError(fmt.Errorf("mcpclient: tools/call-Antwort ungültig: %w", err))
	}
	if res.Content == nil {
		res.Content = []ContentBlock{}
	}
	return &res, nil
}

// Probe executes initialize + tools/list on an open client and returns a
// structured diagnostic result with redacted error text.
func (c *Client) Probe(ctx context.Context) ProbeResult {
	start := time.Now()
	res := ProbeResult{Tools: []Tool{}}

	initRes, err := c.Initialize(ctx)
	if err != nil {
		res.LatencyMs = time.Since(start).Milliseconds()
		res.Error = c.redactor.Redact(err.Error())
		return res
	}
	res.ProtocolVersion = initRes.ProtocolVersion
	if initRes.ServerInfo.Name != "" || initRes.ServerInfo.Version != "" {
		info := initRes.ServerInfo
		res.ServerInfo = &info
	}

	tools, err := c.ListTools(ctx)
	res.LatencyMs = time.Since(start).Milliseconds()
	if err != nil {
		res.Error = c.redactor.Redact(err.Error())
		return res
	}
	if tools == nil {
		tools = []Tool{}
	}
	res.Tools = tools
	res.OK = true
	return res
}

// TestConnection dials cfg, runs initialize + tools/list, closes the client and
// returns a ProbeResult with latency and redacted error details.
func TestConnection(ctx context.Context, cfg ServerConfig) ProbeResult {
	start := time.Now()
	red := buildRedactor(cfg)

	client, err := Dial(ctx, cfg)
	if err != nil {
		return ProbeResult{
			OK:        false,
			LatencyMs: time.Since(start).Milliseconds(),
			Tools:     []Tool{},
			Error:     red.Redact(err.Error()),
		}
	}
	defer client.Close()

	res := client.Probe(ctx)
	res.LatencyMs = time.Since(start).Milliseconds()
	if res.Error != "" {
		res.Error = red.Redact(res.Error)
	}
	return res
}

func (c *Client) call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	id := c.nextID.Add(1)
	resp, err := c.transport.Send(ctx, rpcRequest{
		JSONRPC: "2.0",
		ID:      id,
		Method:  method,
		Params:  params,
	})
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) && !errors.Is(err, ErrTimeout) {
			err = fmt.Errorf("%w: %v", ErrTimeout, err)
		}
		return nil, c.redactor.RedactError(err)
	}
	if resp.Error != nil {
		return nil, c.redactor.RedactError(resp.Error)
	}
	return resp.Result, nil
}

func (c *Client) notify(ctx context.Context, method string, params any) error {
	err := c.transport.Notify(ctx, rpcNotification{
		JSONRPC: "2.0",
		Method:  method,
		Params:  params,
	})
	if err != nil {
		return c.redactor.RedactError(err)
	}
	return nil
}

func withBoundedTimeout(ctx context.Context, d time.Duration) (context.Context, context.CancelFunc) {
	if d <= 0 {
		return ctx, func() {}
	}
	if dl, ok := ctx.Deadline(); ok && time.Until(dl) <= d {
		return ctx, func() {}
	}
	return context.WithTimeout(ctx, d)
}
