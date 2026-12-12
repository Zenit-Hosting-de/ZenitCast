// Package mcpclient implements a JSON-RPC 2.0 Model Context Protocol (MCP)
// client supporting stdio subprocesses and Streamable HTTP/SSE transports with
// timeout protection, secret redaction and connection probing.
package mcpclient

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// DefaultProtocolVersion is the MCP protocol version advertised during initialize.
const DefaultProtocolVersion = "2025-03-26"

// Default timeouts for MCP operations.
const (
	DefaultHandshakeTimeout = 15 * time.Second
	DefaultCallTimeout      = 60 * time.Second
	DefaultMaxResponseBytes = 32 << 20 // 32 MiB
	DefaultMaxStderrBytes   = 16 << 10 // 16 KiB
	maxListToolsPages       = 100
)

// Supported transport identifiers.
const (
	TransportHTTP  = "http"
	TransportSSE   = "sse"
	TransportStdio = "stdio"
)

var (
	// ErrInvalidConfig indicates an invalid MCP client/server configuration.
	ErrInvalidConfig = errors.New("mcpclient: ungültige Konfiguration")
	// ErrClosed indicates the transport or client has already been closed.
	ErrClosed = errors.New("mcpclient: Verbindung geschlossen")
	// ErrTimeout indicates an MCP call exceeded its deadline.
	ErrTimeout = errors.New("mcpclient: Zeitüberschreitung")
)

// Transport exchanges JSON-RPC 2.0 requests and notifications with an MCP server.
type Transport interface {
	Send(ctx context.Context, req rpcRequest) (rpcResponse, error)
	Notify(ctx context.Context, notif rpcNotification) error
	Close() error
}

// rpcRequest is a JSON-RPC 2.0 request envelope.
type rpcRequest struct {
	JSONRPC string `json:"jsonrpc"`
	ID      int64  `json:"id"`
	Method  string `json:"method"`
	Params  any    `json:"params,omitempty"`
}

// rpcNotification is a JSON-RPC 2.0 notification (no id).
type rpcNotification struct {
	JSONRPC string `json:"jsonrpc"`
	Method  string `json:"method"`
	Params  any    `json:"params,omitempty"`
}

// rpcResponse is a JSON-RPC 2.0 response envelope.
type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *RPCError       `json:"error,omitempty"`
}

// RPCError is a JSON-RPC 2.0 error object returned by the server.
type RPCError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

func (e *RPCError) Error() string {
	if e == nil {
		return ""
	}
	return fmt.Sprintf("MCP-Fehler %d: %s", e.Code, e.Message)
}

// Implementation identifies an MCP client or server.
type Implementation struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

// InitializeResult is returned by the MCP initialize method.
type InitializeResult struct {
	ProtocolVersion string         `json:"protocolVersion"`
	Capabilities    map[string]any `json:"capabilities,omitempty"`
	ServerInfo      Implementation `json:"serverInfo"`
	Instructions    string         `json:"instructions,omitempty"`
}

// Tool describes one callable tool exposed by an MCP server.
type Tool struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	InputSchema json.RawMessage `json:"inputSchema,omitempty"`
}

type listToolsResult struct {
	Tools      []Tool `json:"tools"`
	NextCursor string `json:"nextCursor,omitempty"`
}

// ResourceContents holds embedded resource data returned by a tool call.
type ResourceContents struct {
	URI      string `json:"uri"`
	MimeType string `json:"mimeType,omitempty"`
	Text     string `json:"text,omitempty"`
	Blob     string `json:"blob,omitempty"`
}

// ContentBlock represents one content entry in an MCP tools/call response.
type ContentBlock struct {
	Type     string            `json:"type"`
	Text     string            `json:"text,omitempty"`
	Data     string            `json:"data,omitempty"`
	MimeType string            `json:"mimeType,omitempty"`
	URI      string            `json:"uri,omitempty"`
	Resource *ResourceContents `json:"resource,omitempty"`
}

// CallToolResult is returned by tools/call.
type CallToolResult struct {
	Content           []ContentBlock  `json:"content"`
	IsError           bool            `json:"isError,omitempty"`
	StructuredContent json.RawMessage `json:"structuredContent,omitempty"`
}

// ProbeResult is the outcome of a connection test (initialize + tools/list).
type ProbeResult struct {
	OK              bool            `json:"ok"`
	LatencyMs       int64           `json:"latencyMs"`
	ProtocolVersion string          `json:"protocolVersion,omitempty"`
	ServerInfo      *Implementation `json:"serverInfo,omitempty"`
	Tools           []Tool          `json:"tools"`
	Error           string          `json:"error,omitempty"`
}
