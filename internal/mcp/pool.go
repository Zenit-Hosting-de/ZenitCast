package mcp

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"sort"
	"sync"
)

// PoolOptions configures a Pool of MCP server clients.
type PoolOptions struct {
	SecretFunc         func(ctx context.Context, serverID string) (ServerSecret, error)
	Logger             *slog.Logger
	HTTPClientOverride *http.Client     // test-only: bypasses netguard for loopback httptest servers
	TransportFactory   TransportFactory // test-only: custom transport factory
}

type poolEntry struct {
	cfg        ServerConfig
	secret     ServerSecret
	client     *Client
	secretGen  uint64
	appliedGen uint64
}

// Pool manages multiple configured MCP server clients safely across goroutines.
type Pool struct {
	opts PoolOptions

	mu      sync.Mutex
	entries map[string]*poolEntry
	closed  bool
}

// NewPool creates an empty MCP client pool.
func NewPool(opts PoolOptions) *Pool {
	return &Pool{
		opts:    opts,
		entries: make(map[string]*poolEntry),
	}
}

// Configure reconciles the pool against servers, closing clients for removed
// or modified server configurations.
func (p *Pool) Configure(servers []ServerConfig) {
	desired := make(map[string]ServerConfig, len(servers))
	for _, s := range servers {
		if s.ID == "" {
			continue
		}
		desired[s.ID] = cloneServerConfig(s).withDefaults()
	}

	var toClose []*Client
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return
	}
	for id, entry := range p.entries {
		cfg, ok := desired[id]
		if !ok || !entry.cfg.equal(cfg) {
			if entry.client != nil {
				toClose = append(toClose, entry.client)
			}
			delete(p.entries, id)
		}
	}
	for id, cfg := range desired {
		if _, exists := p.entries[id]; !exists {
			p.entries[id] = &poolEntry{cfg: cfg}
		}
	}
	p.mu.Unlock()

	for _, c := range toClose {
		_ = c.Close()
	}
}

// ListServers returns a sorted snapshot of all configured servers and their
// last known status without performing network or subprocess I/O.
func (p *Pool) ListServers(ctx context.Context) []ServerStatus {
	_ = ctx
	p.mu.Lock()
	out := make([]ServerStatus, 0, len(p.entries))
	for _, e := range p.entries {
		if e.client != nil {
			out = append(out, e.client.Status())
			continue
		}
		out = append(out, ServerStatus{
			ID:           e.cfg.ID,
			Name:         e.cfg.Name,
			Enabled:      e.cfg.Enabled,
			Transport:    e.cfg.Transport,
			Configured:   isConfigured(e.cfg),
			AllowedTools: append([]string(nil), e.cfg.AllowedTools...),
			AllowPrivate: e.cfg.AllowPrivate,
		})
	}
	p.mu.Unlock()
	sort.Slice(out, func(i, j int) bool {
		return out[i].ID < out[j].ID
	})
	return out
}

// Probe forces a fresh MCP handshake and tools/list for serverID.
func (p *Pool) Probe(ctx context.Context, serverID string) (ServerStatus, error) {
	c, cfg, err := p.clientFor(ctx, serverID)
	if err != nil {
		if err == ErrServerDisabled {
			return ServerStatus{
				ID:           cfg.ID,
				Name:         cfg.Name,
				Enabled:      false,
				Transport:    cfg.Transport,
				Configured:   isConfigured(cfg),
				AllowedTools: append([]string(nil), cfg.AllowedTools...),
				AllowPrivate: cfg.AllowPrivate,
				Message:      "server disabled",
			}, ErrServerDisabled
		}
		return ServerStatus{}, err
	}
	return c.Probe(ctx)
}

// CallTool invokes toolName on serverID with strict allowlist enforcement.
func (p *Pool) CallTool(ctx context.Context, serverID, toolName string, args map[string]any) (CallResult, error) {
	c, _, err := p.clientFor(ctx, serverID)
	if err != nil {
		return CallResult{}, err
	}
	return c.CallTool(ctx, toolName, args)
}

// Close closes all managed clients and marks the pool closed.
func (p *Pool) Close() error {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil
	}
	p.closed = true
	var toClose []*Client
	for _, e := range p.entries {
		if e.client != nil {
			toClose = append(toClose, e.client)
		}
	}
	p.entries = make(map[string]*poolEntry)
	p.mu.Unlock()

	var firstErr error
	for _, c := range toClose {
		if err := c.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func (p *Pool) clientFor(ctx context.Context, serverID string) (*Client, ServerConfig, error) {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil, ServerConfig{}, fmt.Errorf("%w: pool closed", ErrProtocol)
	}
	e, ok := p.entries[serverID]
	if !ok {
		p.mu.Unlock()
		return nil, ServerConfig{}, fmt.Errorf("%w: %s", ErrServerNotFound, serverID)
	}
	cfg := cloneServerConfig(e.cfg)
	origEntry := e
	e.secretGen++
	gen := e.secretGen
	p.mu.Unlock()

	if !cfg.Enabled {
		return nil, cfg, ErrServerDisabled
	}

	var secret ServerSecret
	if p.opts.SecretFunc != nil {
		s, err := p.opts.SecretFunc(ctx, serverID)
		if err != nil {
			return nil, cfg, fmt.Errorf("mcp: load secret for %s: %w", serverID, err)
		}
		secret = cloneSecret(s)
	}

	var toClose *Client
	p.mu.Lock()
	e, ok = p.entries[serverID]
	if !ok || p.closed || e != origEntry {
		p.mu.Unlock()
		return nil, cfg, fmt.Errorf("%w: %s", ErrServerNotFound, serverID)
	}
	if !e.cfg.equal(cfg) {
		cfg = cloneServerConfig(e.cfg)
	}
	if !cfg.Enabled {
		p.mu.Unlock()
		return nil, cfg, ErrServerDisabled
	}
	if gen < e.appliedGen && e.client != nil {
		c := e.client
		p.mu.Unlock()
		return c, cfg, nil
	}
	if gen >= e.appliedGen {
		e.appliedGen = gen
		if e.client == nil || !e.secret.equal(secret) {
			toClose = e.client
			e.secret = cloneSecret(secret)
			e.client = NewClient(cfg, secret,
				WithLogger(p.opts.Logger),
				WithHTTPClientOverride(p.opts.HTTPClientOverride),
				WithTransportFactory(p.opts.TransportFactory),
			)
		}
	}
	c := e.client
	p.mu.Unlock()

	if toClose != nil {
		_ = toClose.Close()
	}
	return c, cfg, nil
}

func isConfigured(cfg ServerConfig) bool {
	switch cfg.Transport {
	case TransportStreamableHTTP, TransportSSE:
		return cfg.URL != ""
	case TransportStdio:
		return cfg.Command != ""
	default:
		return false
	}
}
