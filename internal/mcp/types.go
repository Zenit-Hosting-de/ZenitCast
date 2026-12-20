// Package mcp implements a lightweight, dependency-free Model Context Protocol
// (MCP, JSON-RPC 2.0) client supporting Streamable HTTP, SSE, and stdio
// transports with strict allowlist enforcement, netguard SSRF protection,
// environment whitelisting, and secret redaction.
package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"sort"
	"strings"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/netguard"
)

// MCP protocol and client identity constants.
const (
	ProtocolVersion = "2025-03-26"
	ClientName      = "zenitcast"
	ClientVersion   = "1.0"

	DefaultTimeout          = 60 * time.Second
	DefaultCacheTTL         = 5 * time.Minute
	DefaultMaxResponseBytes = 16 << 20 // 16 MiB
	DefaultMaxMediaBytes    = 64 << 20 // 64 MiB
	DefaultMaxStderrBytes   = 64 << 10 // 64 KiB
	DefaultKillGrace        = 2 * time.Second
	DefaultListMaxPages     = 50
)

// Sentinel errors returned by the mcp package.
var (
	ErrToolNotAllowed  = errors.New("mcp: tool not allowed")
	ErrServerDisabled  = errors.New("mcp: server disabled")
	ErrServerNotFound  = errors.New("mcp: server not found")
	ErrProtocol        = errors.New("mcp: protocol error")
	ErrInvalidResponse = errors.New("mcp: invalid response")
	ErrInvalidArgs     = errors.New("mcp: invalid tool arguments")
	ErrMediaTooLarge   = errors.New("mcp: media exceeds size limit")
)

// TransportKind identifies how the client connects to an MCP server.
type TransportKind string

const (
	TransportStreamableHTTP TransportKind = "streamable-http"
	TransportSSE            TransportKind = "sse"
	TransportStdio          TransportKind = "stdio"
)

// Valid reports whether k is a supported MCP transport.
func (k TransportKind) Valid() bool {
	switch k {
	case TransportStreamableHTTP, TransportSSE, TransportStdio:
		return true
	default:
		return false
	}
}

// ToolMapping describes how to map generic media generation parameters onto a
// specific MCP tool's arguments and what media kind the tool produces.
type ToolMapping struct {
	Kind           string         `json:"kind,omitempty"`
	PromptArg      string         `json:"promptArg,omitempty"`
	ImageArg       string         `json:"imageArg,omitempty"`
	ModelArg       string         `json:"modelArg,omitempty"`
	AspectRatioArg string         `json:"aspectRatioArg,omitempty"`
	DurationArg    string         `json:"durationArg,omitempty"`
	VoiceArg       string         `json:"voiceArg,omitempty"`
	ExtraArgs      map[string]any `json:"extraArgs,omitempty"`
}

// ServerConfig configures a single MCP server connection.
type ServerConfig struct {
	ID               string                 `json:"id"`
	Name             string                 `json:"name"`
	Enabled          bool                   `json:"enabled"`
	Transport        TransportKind          `json:"transport"`
	URL              string                 `json:"url,omitempty"`
	Command          string                 `json:"command,omitempty"`
	Args             []string               `json:"args,omitempty"`
	AllowedTools     []string               `json:"allowedTools,omitempty"`
	ToolMappings     map[string]ToolMapping `json:"toolMappings,omitempty"`
	Timeout          time.Duration          `json:"timeout,omitempty"`
	AllowPrivate     bool                   `json:"allowPrivate,omitempty"`
	CacheTTL         time.Duration          `json:"cacheTtl,omitempty"`
	MaxResponseBytes int64                  `json:"maxResponseBytes,omitempty"`
	MaxMediaBytes    int64                  `json:"maxMediaBytes,omitempty"`
}

func (c ServerConfig) withDefaults() ServerConfig {
	if c.Timeout <= 0 {
		c.Timeout = DefaultTimeout
	}
	if c.CacheTTL <= 0 {
		c.CacheTTL = DefaultCacheTTL
	}
	if c.MaxResponseBytes <= 0 {
		c.MaxResponseBytes = DefaultMaxResponseBytes
	}
	if c.MaxMediaBytes <= 0 {
		c.MaxMediaBytes = DefaultMaxMediaBytes
	}
	return c
}

func (c ServerConfig) isToolAllowed(name string) bool {
	if name == "" || len(c.AllowedTools) == 0 {
		return false
	}
	for _, a := range c.AllowedTools {
		if a == name {
			return true
		}
	}
	return false
}

func (c ServerConfig) equal(other ServerConfig) bool {
	if c.ID != other.ID ||
		c.Name != other.Name ||
		c.Enabled != other.Enabled ||
		c.Transport != other.Transport ||
		c.URL != other.URL ||
		c.Command != other.Command ||
		c.Timeout != other.Timeout ||
		c.AllowPrivate != other.AllowPrivate ||
		c.CacheTTL != other.CacheTTL ||
		c.MaxResponseBytes != other.MaxResponseBytes ||
		c.MaxMediaBytes != other.MaxMediaBytes {
		return false
	}
	if !equalStringSlice(c.Args, other.Args) || !equalStringSlice(c.AllowedTools, other.AllowedTools) {
		return false
	}
	cb, _ := json.Marshal(c.ToolMappings)
	ob, _ := json.Marshal(other.ToolMappings)
	return string(cb) == string(ob)
}

func equalStringSlice(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func cloneServerConfig(c ServerConfig) ServerConfig {
	cp := c
	if c.Args != nil {
		cp.Args = append([]string(nil), c.Args...)
	}
	if c.AllowedTools != nil {
		cp.AllowedTools = append([]string(nil), c.AllowedTools...)
	}
	if c.ToolMappings != nil {
		cp.ToolMappings = make(map[string]ToolMapping, len(c.ToolMappings))
		for k, v := range c.ToolMappings {
			mv := v
			if v.ExtraArgs != nil {
				mv.ExtraArgs = make(map[string]any, len(v.ExtraArgs))
				for ek, ev := range v.ExtraArgs {
					mv.ExtraArgs[ek] = ev
				}
			}
			cp.ToolMappings[k] = mv
		}
	}
	return cp
}

// ServerSecret holds sensitive credentials for an MCP server.
// Its String and GoString methods always return "[REDACTED]" to prevent
// accidental secret leakage in logs or formatted errors.
type ServerSecret struct {
	Token   string
	Headers map[string]string
	Env     map[string]string
}

// String implements fmt.Stringer without exposing credentials.
func (ServerSecret) String() string { return "[REDACTED]" }

// GoString implements fmt.GoStringer without exposing credentials.
func (ServerSecret) GoString() string { return "[REDACTED]" }

func (s ServerSecret) values() []string {
	var out []string
	if s.Token != "" {
		out = append(out, s.Token)
	}
	for _, v := range s.Headers {
		if v != "" {
			out = append(out, v)
		}
	}
	for _, v := range s.Env {
		if v != "" {
			out = append(out, v)
		}
	}
	return out
}

func (s ServerSecret) equal(other ServerSecret) bool {
	if s.Token != other.Token || !equalStringMap(s.Headers, other.Headers) || !equalStringMap(s.Env, other.Env) {
		return false
	}
	return true
}

func equalStringMap(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if ov, ok := b[k]; !ok || ov != v {
			return false
		}
	}
	return true
}

func cloneSecret(s ServerSecret) ServerSecret {
	cp := ServerSecret{Token: s.Token}
	if s.Headers != nil {
		cp.Headers = make(map[string]string, len(s.Headers))
		for k, v := range s.Headers {
			cp.Headers[k] = v
		}
	}
	if s.Env != nil {
		cp.Env = make(map[string]string, len(s.Env))
		for k, v := range s.Env {
			cp.Env[k] = v
		}
	}
	return cp
}

// Tool describes a tool exposed by an MCP server.
type Tool struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	Kind        string          `json:"kind,omitempty"`
	Allowed     bool            `json:"allowed"`
	InputSchema json.RawMessage `json:"inputSchema,omitempty"`
}

// ServerStatus summarizes the configuration, health, and discovered tools of an
// MCP server.
type ServerStatus struct {
	ID              string        `json:"id"`
	Name            string        `json:"name"`
	Enabled         bool          `json:"enabled"`
	Transport       TransportKind `json:"transport"`
	Configured      bool          `json:"configured"`
	Healthy         bool          `json:"healthy"`
	Message         string        `json:"message,omitempty"`
	ProbedAt        *time.Time    `json:"probedAt,omitempty"`
	Tools           []Tool        `json:"tools,omitempty"`
	AllowedTools    []string      `json:"allowedTools,omitempty"`
	AllowPrivate    bool          `json:"allowPrivate"`
	ProtocolVersion string        `json:"protocolVersion,omitempty"`
	ServerName      string        `json:"serverName,omitempty"`
	ServerVersion   string        `json:"serverVersion,omitempty"`
	LatencyMS       int64         `json:"latencyMs,omitempty"`
}

// MediaItem represents a verified binary media artifact extracted from an MCP
// tool call result.
type MediaItem struct {
	Kind      string `json:"kind"`
	MIMEType  string `json:"mimeType"`
	Data      []byte `json:"data,omitempty"`
	Filename  string `json:"filename,omitempty"`
	SourceURL string `json:"sourceUrl,omitempty"`
}

// CallResult represents the parsed output of an MCP tools/call invocation.
type CallResult struct {
	Raw     json.RawMessage `json:"raw,omitempty"`
	Text    string          `json:"text,omitempty"`
	Media   []MediaItem     `json:"media,omitempty"`
	IsError bool            `json:"isError,omitempty"`
}

// Transport abstracts a single JSON-RPC 2.0 MCP connection.
type Transport interface {
	Call(ctx context.Context, method string, params any) (json.RawMessage, error)
	Notify(ctx context.Context, method string, params any) error
	Close() error
}

// Redact replaces every non-empty secret value found in s with "[REDACTED]".
// Longer secret strings are replaced first so overlapping secrets do not leave
// trailing fragments behind.
func Redact(s string, secrets ...string) string {
	if s == "" || len(secrets) == 0 {
		return s
	}
	list := make([]string, 0, len(secrets))
	for _, sec := range secrets {
		if sec != "" {
			list = append(list, sec)
		}
	}
	if len(list) == 0 {
		return s
	}
	sort.Slice(list, func(i, j int) bool {
		return len(list[i]) > len(list[j])
	})
	for _, sec := range list {
		s = strings.ReplaceAll(s, sec, "[REDACTED]")
	}
	return s
}

type rpcRequest struct {
	JSONRPC string `json:"jsonrpc"`
	ID      int64  `json:"id"`
	Method  string `json:"method"`
	Params  any    `json:"params,omitempty"`
}

type rpcNotification struct {
	JSONRPC string `json:"jsonrpc"`
	Method  string `json:"method"`
	Params  any    `json:"params,omitempty"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

func (e *rpcError) Error() string {
	if e == nil {
		return ""
	}
	return e.Message
}

func parseRPCID(raw json.RawMessage) (int64, bool) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return 0, false
	}
	var id int64
	if err := json.Unmarshal(raw, &id); err == nil {
		return id, true
	}
	return 0, false
}

// newGuardedHTTPClient builds an *http.Client whose transport enforces
// netguard.Check on every dialed socket address (covering redirects and DNS
// rebinding). override is strictly for tests using loopback httptest servers.
func newGuardedHTTPClient(timeout time.Duration, allowPrivate bool, override *http.Client) *http.Client {
	if override != nil {
		cp := *override
		if timeout > 0 {
			cp.Timeout = timeout
		}
		return &cp
	}
	tr := &http.Transport{
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          16,
		IdleConnTimeout:       60 * time.Second,
		TLSHandshakeTimeout:   15 * time.Second,
		ResponseHeaderTimeout: timeout,
		ExpectContinueTimeout: 1 * time.Second,
	}
	dialer := &net.Dialer{
		Timeout:   15 * time.Second,
		KeepAlive: 30 * time.Second,
	}
	netguard.Guard(tr, dialer, func(ap netip.AddrPort) error {
		return netguard.Check(ap, !allowPrivate)
	})
	return &http.Client{
		Transport: tr,
		Timeout:   timeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 10 {
				return errors.New("stopped after 10 redirects")
			}
			if len(via) > 0 && via[0].URL != nil && req.URL != nil {
				if !strings.EqualFold(via[0].URL.Scheme, req.URL.Scheme) || !strings.EqualFold(via[0].URL.Host, req.URL.Host) {
					return fmt.Errorf("%w: cross-origin redirect rejected", ErrProtocol)
				}
			}
			return nil
		},
	}
}
