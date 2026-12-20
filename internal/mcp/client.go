package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"
)

// TransportFactory constructs a Transport for a server configuration and secret.
// Used primarily in tests to substitute mock transports.
type TransportFactory func(cfg ServerConfig, secret ServerSecret) (Transport, error)

// ClientOption configures a Client.
type ClientOption func(*clientOptions)

type clientOptions struct {
	logger             *slog.Logger
	httpClientOverride *http.Client // test-only: bypasses netguard for loopback httptest servers
	transportFactory   TransportFactory
	now                func() time.Time
}

// WithLogger attaches a structured logger to the client.
func WithLogger(l *slog.Logger) ClientOption {
	return func(o *clientOptions) { o.logger = l }
}

// WithHTTPClientOverride replaces the guarded netguard HTTP client.
// TEST-ONLY: never set this in production.
func WithHTTPClientOverride(c *http.Client) ClientOption {
	return func(o *clientOptions) { o.httpClientOverride = c }
}

// WithTransportFactory overrides transport creation.
// TEST-ONLY: used for unit tests with fake transports.
func WithTransportFactory(fn TransportFactory) ClientOption {
	return func(o *clientOptions) { o.transportFactory = fn }
}

// WithNow overrides the clock used for cache TTL and Probe timestamps.
func WithNow(fn func() time.Time) ClientOption {
	return func(o *clientOptions) { o.now = fn }
}

// Client manages the lifecycle, handshake, tool discovery cache, and strictly
// allowlisted tool execution for a single MCP server.
type Client struct {
	cfg     ServerConfig
	secret  ServerSecret
	secrets []string
	opts    clientOptions

	initMu                sync.Mutex
	mu                    sync.Mutex
	transport             Transport
	initialized           bool
	cachedTools           []Tool
	toolsCached           time.Time
	lastStatus            *ServerStatus
	serverProtocolVersion string
	serverName            string
	serverVersion         string
	mediaClient           *http.Client
	closed                bool
}

// NewClient creates a new MCP client for cfg and secret. It does not open a
// network connection or spawn a subprocess until Probe, ListTools, or CallTool
// is called.
func NewClient(cfg ServerConfig, secret ServerSecret, opts ...ClientOption) *Client {
	var o clientOptions
	o.now = time.Now
	for _, opt := range opts {
		if opt != nil {
			opt(&o)
		}
	}
	cfg = cloneServerConfig(cfg).withDefaults()
	sec := cloneSecret(secret)
	return &Client{
		cfg:         cfg,
		secret:      sec,
		secrets:     sec.values(),
		opts:        o,
		mediaClient: newGuardedHTTPClient(cfg.Timeout, cfg.AllowPrivate, o.httpClientOverride),
	}
}

func (c *Client) withTimeout(ctx context.Context) (context.Context, context.CancelFunc) {
	if _, hasDeadline := ctx.Deadline(); hasDeadline {
		return ctx, func() {}
	}
	return context.WithTimeout(ctx, c.cfg.Timeout)
}

func defaultInitParams() map[string]any {
	return map[string]any{
		"protocolVersion": ProtocolVersion,
		"capabilities":    map[string]any{},
		"clientInfo": map[string]any{
			"name":    ClientName,
			"version": ClientVersion,
		},
	}
}

type initializeResult struct {
	ProtocolVersion string `json:"protocolVersion"`
	ServerInfo      struct {
		Name    string `json:"name"`
		Version string `json:"version"`
	} `json:"serverInfo"`
}

func (c *Client) ensureInitialized(ctx context.Context, forceReconnect bool) (Transport, error) {
	c.initMu.Lock()
	defer c.initMu.Unlock()

	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil, fmt.Errorf("%w: client closed", ErrProtocol)
	}
	if !forceReconnect && c.transport != nil && c.initialized {
		tr := c.transport
		c.mu.Unlock()
		return tr, nil
	}
	old := c.transport
	c.transport = nil
	c.initialized = false
	c.mu.Unlock()

	if old != nil {
		_ = old.Close()
	}

	tr, err := c.openTransport()
	if err != nil {
		return nil, err
	}

	rawInit, err := tr.Call(ctx, "initialize", defaultInitParams())
	if err != nil {
		_ = tr.Close()
		return nil, c.redactErr(err)
	}
	var initRes initializeResult
	if len(rawInit) > 0 {
		_ = json.Unmarshal(rawInit, &initRes)
	}
	if err := tr.Notify(ctx, "notifications/initialized", map[string]any{}); err != nil {
		_ = tr.Close()
		return nil, c.redactErr(err)
	}

	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		_ = tr.Close()
		return nil, fmt.Errorf("%w: client closed", ErrProtocol)
	}
	c.transport = tr
	c.initialized = true
	c.serverProtocolVersion = initRes.ProtocolVersion
	c.serverName = initRes.ServerInfo.Name
	c.serverVersion = initRes.ServerInfo.Version
	c.mu.Unlock()
	return tr, nil
}

func (c *Client) openTransport() (Transport, error) {
	if c.opts.transportFactory != nil {
		return c.opts.transportFactory(cloneServerConfig(c.cfg), cloneSecret(c.secret))
	}
	switch c.cfg.Transport {
	case TransportStreamableHTTP, TransportSSE:
		return newHTTPTransport(c.cfg, c.secret, c.opts.httpClientOverride)
	case TransportStdio:
		return newStdioTransport(c.cfg, c.secret)
	default:
		return nil, fmt.Errorf("%w: unsupported transport %q", ErrProtocol, c.cfg.Transport)
	}
}

// ListTools returns the tools exposed by the server, served from a TTL cache
// (default 5 minutes) when fresh.
func (c *Client) ListTools(ctx context.Context) ([]Tool, error) {
	if !c.cfg.Enabled {
		return nil, ErrServerDisabled
	}
	now := c.opts.now()
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil, fmt.Errorf("%w: client closed", ErrProtocol)
	}
	if !c.toolsCached.IsZero() && now.Sub(c.toolsCached) < c.cfg.CacheTTL {
		out := append([]Tool(nil), c.cachedTools...)
		c.mu.Unlock()
		return out, nil
	}
	c.mu.Unlock()

	callCtx, cancel := c.withTimeout(ctx)
	defer cancel()

	tr, err := c.ensureInitialized(callCtx, false)
	if err != nil {
		return nil, err
	}
	return c.fetchTools(callCtx, tr)
}

func (c *Client) fetchTools(ctx context.Context, tr Transport) ([]Tool, error) {
	var all []Tool
	cursor := ""
	seenCursors := make(map[string]struct{})
	for page := 0; page < DefaultListMaxPages; page++ {
		var params any
		if cursor != "" {
			params = map[string]any{"cursor": cursor}
		}
		raw, err := tr.Call(ctx, "tools/list", params)
		if err != nil {
			return nil, c.redactErr(err)
		}
		var parsed struct {
			Tools []struct {
				Name        string          `json:"name"`
				Description string          `json:"description"`
				InputSchema json.RawMessage `json:"inputSchema"`
			} `json:"tools"`
			NextCursor string `json:"nextCursor"`
		}
		if err := json.Unmarshal(raw, &parsed); err != nil {
			return nil, fmt.Errorf("%w: decode tools/list: %s", ErrInvalidResponse, Redact(err.Error(), c.secrets...))
		}
		for _, item := range parsed.Tools {
			t := Tool{
				Name:        item.Name,
				Description: item.Description,
				InputSchema: item.InputSchema,
				Allowed:     c.cfg.isToolAllowed(item.Name),
			}
			t.Kind = ClassifyTool(t, c.cfg.ToolMappings)
			all = append(all, t)
		}
		if parsed.NextCursor == "" {
			break
		}
		if _, dup := seenCursors[parsed.NextCursor]; dup {
			break
		}
		seenCursors[parsed.NextCursor] = struct{}{}
		cursor = parsed.NextCursor
	}
	now := c.opts.now()
	c.mu.Lock()
	c.cachedTools = append([]Tool(nil), all...)
	c.toolsCached = now
	c.mu.Unlock()
	return all, nil
}

// Probe forces a fresh initialize handshake and tools/list call, returning the
// updated ServerStatus. It never returns raw secret values in Message.
func (c *Client) Probe(ctx context.Context) (ServerStatus, error) {
	st := c.baseStatus()
	if !c.cfg.Enabled {
		st.Message = "server disabled"
		return st, ErrServerDisabled
	}
	callCtx, cancel := c.withTimeout(ctx)
	defer cancel()

	start := time.Now()
	now := c.opts.now()
	st.ProbedAt = &now

	tr, err := c.ensureInitialized(callCtx, true)
	if err != nil {
		st.Healthy = false
		st.LatencyMS = time.Since(start).Milliseconds()
		st.Message = Redact(err.Error(), c.secrets...)
		c.saveStatus(st)
		return st, err
	}
	c.mu.Lock()
	st.ProtocolVersion = c.serverProtocolVersion
	st.ServerName = c.serverName
	st.ServerVersion = c.serverVersion
	c.mu.Unlock()

	tools, err := c.fetchTools(callCtx, tr)
	st.LatencyMS = time.Since(start).Milliseconds()
	if err != nil {
		st.Healthy = false
		st.Message = Redact(err.Error(), c.secrets...)
		c.saveStatus(st)
		return st, err
	}
	st.Healthy = true
	st.Tools = tools
	st.Message = fmt.Sprintf("ok (%d tools)", len(tools))
	c.saveStatus(st)
	return st, nil
}

// CallTool invokes an MCP tool on the server.
//
// HARD ALLOWLIST ENFORCEMENT: if AllowedTools is empty or name is not listed
// in AllowedTools, ErrToolNotAllowed is returned immediately without opening a
// connection or invoking the server.
func (c *Client) CallTool(ctx context.Context, name string, args map[string]any) (CallResult, error) {
	if !c.cfg.Enabled {
		return CallResult{}, ErrServerDisabled
	}
	if !c.cfg.isToolAllowed(name) {
		return CallResult{}, fmt.Errorf("%w: %s", ErrToolNotAllowed, name)
	}
	if args == nil {
		args = map[string]any{}
	}
	if tool, ok := c.lookupCachedTool(name); ok {
		if err := ValidateToolArgs(tool, args); err != nil {
			return CallResult{}, err
		}
	}
	callCtx, cancel := c.withTimeout(ctx)
	defer cancel()

	tr, err := c.ensureInitialized(callCtx, false)
	if err != nil {
		return CallResult{}, err
	}
	params := map[string]any{
		"name":      name,
		"arguments": args,
	}
	raw, err := tr.Call(callCtx, "tools/call", params)
	if err != nil {
		return CallResult{}, c.redactErr(err)
	}
	return extractCallResult(callCtx, raw, c.mediaClient, c.cfg.MaxMediaBytes, c.secrets)
}

func (c *Client) lookupCachedTool(name string) (Tool, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, t := range c.cachedTools {
		if t.Name == name {
			return t, true
		}
	}
	return Tool{}, false
}

// ValidateToolArgs checks that every field listed in tool.InputSchema's
// "required" array is present and non-nil in args. It returns an error
// wrapping ErrInvalidArgs listing all missing field names.
func ValidateToolArgs(tool Tool, args map[string]any) error {
	if len(tool.InputSchema) == 0 {
		return nil
	}
	var schema struct {
		Required []string `json:"required"`
	}
	if err := json.Unmarshal(tool.InputSchema, &schema); err != nil || len(schema.Required) == 0 {
		return nil
	}
	var missing []string
	seen := make(map[string]struct{}, len(schema.Required))
	for _, field := range schema.Required {
		if field == "" {
			continue
		}
		if _, dup := seen[field]; dup {
			continue
		}
		seen[field] = struct{}{}
		val, ok := args[field]
		if !ok || val == nil {
			missing = append(missing, field)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("%w: tool %q missing required argument(s): %s", ErrInvalidArgs, tool.Name, strings.Join(missing, ", "))
	}
	return nil
}

// Status returns the last known ServerStatus snapshot without performing any
// network or subprocess I/O.
func (c *Client) Status() ServerStatus {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.lastStatus != nil {
		st := *c.lastStatus
		if st.Tools != nil {
			st.Tools = append([]Tool(nil), st.Tools...)
		}
		if st.AllowedTools != nil {
			st.AllowedTools = append([]string(nil), st.AllowedTools...)
		}
		return st
	}
	return c.baseStatus()
}

func (c *Client) baseStatus() ServerStatus {
	configured := false
	switch c.cfg.Transport {
	case TransportStreamableHTTP, TransportSSE:
		configured = strings.TrimSpace(c.cfg.URL) != ""
	case TransportStdio:
		configured = strings.TrimSpace(c.cfg.Command) != ""
	}
	return ServerStatus{
		ID:           c.cfg.ID,
		Name:         c.cfg.Name,
		Enabled:      c.cfg.Enabled,
		Transport:    c.cfg.Transport,
		Configured:   configured,
		AllowedTools: append([]string(nil), c.cfg.AllowedTools...),
		AllowPrivate: c.cfg.AllowPrivate,
	}
}

func (c *Client) saveStatus(st ServerStatus) {
	c.mu.Lock()
	cp := st
	if st.Tools != nil {
		cp.Tools = append([]Tool(nil), st.Tools...)
	}
	if st.AllowedTools != nil {
		cp.AllowedTools = append([]string(nil), st.AllowedTools...)
	}
	c.lastStatus = &cp
	c.mu.Unlock()
}

// Close closes the underlying transport and idle HTTP connections.
func (c *Client) Close() error {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil
	}
	c.closed = true
	tr := c.transport
	c.transport = nil
	c.initialized = false
	c.mu.Unlock()

	if c.mediaClient != nil {
		c.mediaClient.CloseIdleConnections()
	}
	if tr != nil {
		return tr.Close()
	}
	return nil
}

func (c *Client) redactErr(err error) error {
	if err == nil {
		return nil
	}
	redacted := Redact(err.Error(), c.secrets...)
	if redacted == err.Error() {
		return err
	}
	for _, sentinel := range []error{context.Canceled, context.DeadlineExceeded, ErrProtocol, ErrInvalidResponse, ErrMediaTooLarge} {
		if errors.Is(err, sentinel) {
			return fmt.Errorf("%w: %s", sentinel, redacted)
		}
	}
	return errors.New(redacted)
}

// ClassifyTool determines whether an MCP tool produces "image", "video",
// "audio", or "" (unknown). Explicit ToolMapping entries take precedence over
// name/description/inputSchema heuristics.
func ClassifyTool(t Tool, mappings map[string]ToolMapping) string {
	if m, ok := mappings[t.Name]; ok {
		switch k := strings.ToLower(strings.TrimSpace(m.Kind)); k {
		case "image", "video", "audio":
			return k
		}
	}
	// Check name first (highest signal). Check video before image so tools
	// named "image_to_video" classify as video.
	name := strings.ToLower(t.Name)
	if k := matchMediaKeywords(name); k != "" {
		return k
	}
	// Then description.
	desc := strings.ToLower(t.Description)
	if k := matchMediaKeywords(desc); k != "" {
		return k
	}
	// Finally inspect inputSchema property keys.
	if len(t.InputSchema) > 0 {
		var schema struct {
			Properties map[string]json.RawMessage `json:"properties"`
		}
		if err := json.Unmarshal(t.InputSchema, &schema); err == nil {
			var keys []string
			for k := range schema.Properties {
				keys = append(keys, strings.ToLower(k))
			}
			joined := strings.Join(keys, " ")
			if containsAny(joined, "voice_id", "voiceid", "voice", "tts", "audio", "speech", "narration") {
				return "audio"
			}
			if containsAny(joined, "fps", "video", "motion", "i2v", "animate") {
				return "video"
			}
			if containsAny(joined, "image_size", "negative_prompt", "imagen", "sdxl", "flux") {
				return "image"
			}
		}
	}
	return ""
}

func matchMediaKeywords(s string) string {
	if s == "" {
		return ""
	}
	if containsAny(s, "video", "i2v", "t2v", "animate", "veo", "runway", "kling", "sora", "movie", "reel", "motion_clip") {
		return "video"
	}
	if containsAny(s, "audio", "tts", "text_to_speech", "text-to-speech", "speech", "voice", "sound", "sfx", "music", "elevenlabs", "narration", "voiceover", "speak", "podcast") {
		return "audio"
	}
	if containsAny(s, "image", "img", "photo", "picture", "draw", "render", "imagen", "flux", "sdxl", "dall", "midjourney", "thumbnail", "poster", "banner", "illustration", "artwork") {
		return "image"
	}
	return ""
}

func containsAny(s string, subs ...string) bool {
	for _, sub := range subs {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}
