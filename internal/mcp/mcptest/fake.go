// Package mcptest provides a deterministic fake MCP server supporting
// Streamable HTTP (JSON and SSE response modes), legacy SSE, and stdio
// transports for unit testing.
package mcptest

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
)

// ToolDef describes a tool exposed by FakeServer.
type ToolDef struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	InputSchema json.RawMessage `json:"inputSchema,omitempty"`
}

// CallRecord captures a single tools/call invocation received by FakeServer.
type CallRecord struct {
	Name string
	Args map[string]any
}

// FakeServer implements a minimal, deterministic MCP JSON-RPC 2.0 server.
type FakeServer struct {
	// SSEMode causes Streamable HTTP POST responses to be framed as
	// text/event-stream instead of application/json.
	SSEMode bool
	// SessionID is returned in the Mcp-Session-Id response header when set.
	SessionID string
	// Tools lists tools returned by tools/list.
	Tools []ToolDef
	// Handler handles tools/call invocations. If nil, a default text response
	// echoing the tool name is returned.
	Handler func(name string, args map[string]any) (any, error)

	mu            sync.Mutex
	initialized   bool
	initCount     int
	listCount     int
	calls         []CallRecord
	lastHeaders   http.Header
	receivedSids  []string
	sseClients    map[chan string]struct{}
	server        *httptest.Server
	responseDelay func(method string)
}

// NewFakeServer constructs a FakeServer with optional default tools.
func NewFakeServer(tools ...ToolDef) *FakeServer {
	return &FakeServer{
		Tools:      tools,
		sseClients: make(map[chan string]struct{}),
	}
}

// SetDelayHook installs a hook invoked before handling each JSON-RPC method
// (useful for testing timeouts and context cancellation).
func (f *FakeServer) SetDelayHook(fn func(method string)) {
	f.mu.Lock()
	f.responseDelay = fn
	f.mu.Unlock()
}

// StartHTTP starts an httptest.Server serving Streamable HTTP at /mcp and
// legacy SSE at /sse (with message POSTs at /messages).
func (f *FakeServer) StartHTTP() *httptest.Server {
	mux := http.NewServeMux()
	mux.HandleFunc("/mcp", f.handleStreamableHTTP)
	mux.HandleFunc("/sse", f.handleLegacySSE)
	mux.HandleFunc("/messages", f.handleLegacySSEMessage)
	srv := httptest.NewServer(mux)
	f.mu.Lock()
	f.server = srv
	f.mu.Unlock()
	return srv
}

// Close shuts down the httptest.Server if started.
func (f *FakeServer) Close() {
	f.mu.Lock()
	srv := f.server
	f.server = nil
	for ch := range f.sseClients {
		close(ch)
		delete(f.sseClients, ch)
	}
	f.mu.Unlock()
	if srv != nil {
		srv.Close()
	}
}

// Initialized reports whether notifications/initialized was received.
func (f *FakeServer) Initialized() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.initialized
}

// InitCount returns the number of initialize requests handled.
func (f *FakeServer) InitCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.initCount
}

// ListCount returns the number of tools/list requests handled.
func (f *FakeServer) ListCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.listCount
}

// CallCount returns the total number of tools/call invocations (or for a
// specific tool when name is non-empty).
func (f *FakeServer) CallCount(name string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	if name == "" {
		return len(f.calls)
	}
	n := 0
	for _, c := range f.calls {
		if c.Name == name {
			n++
		}
	}
	return n
}

// Calls returns a copy of all recorded tools/call invocations.
func (f *FakeServer) Calls() []CallRecord {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]CallRecord(nil), f.calls...)
}

// LastHeaders returns a clone of the HTTP headers from the most recent request.
func (f *FakeServer) LastHeaders() http.Header {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.lastHeaders == nil {
		return nil
	}
	return f.lastHeaders.Clone()
}

// ReceivedSessionIDs returns all Mcp-Session-Id values sent by the client.
func (f *FakeServer) ReceivedSessionIDs() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.receivedSids...)
}

// ServeStdio serves newline-delimited JSON-RPC 2.0 requests from in and writes
// responses to out until EOF.
func (f *FakeServer) ServeStdio(in io.Reader, out io.Writer) error {
	br := bufio.NewReaderSize(in, 16*1024)
	for {
		line, err := br.ReadBytes('\n')
		if len(line) > 0 {
			trimmed := strings.TrimSpace(string(line))
			if trimmed != "" {
				resp := f.dispatch([]byte(trimmed))
				if resp != nil {
					b, merr := json.Marshal(resp)
					if merr != nil {
						return merr
					}
					b = append(b, '\n')
					if _, werr := out.Write(b); werr != nil {
						return werr
					}
				}
			}
		}
		if err != nil {
			if err == io.EOF {
				return nil
			}
			return err
		}
	}
}

func (f *FakeServer) recordRequest(r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lastHeaders = r.Header.Clone()
	if sid := r.Header.Get("Mcp-Session-Id"); sid != "" {
		f.receivedSids = append(f.receivedSids, sid)
	}
}

func (f *FakeServer) handleStreamableHTTP(w http.ResponseWriter, r *http.Request) {
	f.recordRequest(r)
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	body, err := io.ReadAll(r.Body)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if f.SessionID != "" {
		w.Header().Set("Mcp-Session-Id", f.SessionID)
	}
	resp := f.dispatch(body)
	if resp == nil {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	data, _ := json.Marshal(resp)
	if f.SSEMode {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		fmt.Fprintf(w, ": keepalive\n\nevent: message\ndata: %s\n\n", string(data))
		if fl, ok := w.(http.Flusher); ok {
			fl.Flush()
		}
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

func (f *FakeServer) handleLegacySSE(w http.ResponseWriter, r *http.Request) {
	f.recordRequest(r)
	fl, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	ch := make(chan string, 16)
	f.mu.Lock()
	f.sseClients[ch] = struct{}{}
	f.mu.Unlock()
	defer func() {
		f.mu.Lock()
		delete(f.sseClients, ch)
		f.mu.Unlock()
	}()

	if f.SessionID != "" {
		w.Header().Set("Mcp-Session-Id", f.SessionID)
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusOK)
	fmt.Fprintf(w, "event: endpoint\ndata: /messages\n\n")
	fl.Flush()

	for {
		select {
		case msg, open := <-ch:
			if !open {
				return
			}
			fmt.Fprintf(w, "event: message\ndata: %s\n\n", msg)
			fl.Flush()
		case <-r.Context().Done():
			return
		}
	}
}

func (f *FakeServer) handleLegacySSEMessage(w http.ResponseWriter, r *http.Request) {
	f.recordRequest(r)
	body, err := io.ReadAll(r.Body)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	resp := f.dispatch(body)
	if resp != nil {
		data, _ := json.Marshal(resp)
		f.mu.Lock()
		for ch := range f.sseClients {
			select {
			case ch <- string(data):
			default:
			}
		}
		f.mu.Unlock()
	}
	w.WriteHeader(http.StatusAccepted)
}

func (f *FakeServer) dispatch(raw []byte) map[string]any {
	var req struct {
		JSONRPC string          `json:"jsonrpc"`
		ID      json.RawMessage `json:"id"`
		Method  string          `json:"method"`
		Params  json.RawMessage `json:"params"`
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		return map[string]any{
			"jsonrpc": "2.0",
			"id":      nil,
			"error":   map[string]any{"code": -32700, "message": "parse error"},
		}
	}

	f.mu.Lock()
	delay := f.responseDelay
	f.mu.Unlock()
	if delay != nil {
		delay(req.Method)
	}

	// Notification (no ID).
	if len(req.ID) == 0 || string(req.ID) == "null" {
		if req.Method == "notifications/initialized" {
			f.mu.Lock()
			f.initialized = true
			f.mu.Unlock()
		}
		return nil
	}

	var id any
	_ = json.Unmarshal(req.ID, &id)

	switch req.Method {
	case "initialize":
		f.mu.Lock()
		f.initCount++
		f.mu.Unlock()
		return map[string]any{
			"jsonrpc": "2.0",
			"id":      id,
			"result": map[string]any{
				"protocolVersion": "2025-03-26",
				"capabilities":    map[string]any{"tools": map[string]any{}},
				"serverInfo":      map[string]any{"name": "fake-mcp", "version": "1.0"},
			},
		}
	case "tools/list":
		f.mu.Lock()
		f.listCount++
		tools := append([]ToolDef(nil), f.Tools...)
		f.mu.Unlock()
		return map[string]any{
			"jsonrpc": "2.0",
			"id":      id,
			"result": map[string]any{
				"tools": tools,
			},
		}
	case "tools/call":
		var params struct {
			Name      string         `json:"name"`
			Arguments map[string]any `json:"arguments"`
		}
		_ = json.Unmarshal(req.Params, &params)
		f.mu.Lock()
		f.calls = append(f.calls, CallRecord{Name: params.Name, Args: params.Arguments})
		handler := f.Handler
		f.mu.Unlock()

		var result any
		var herr error
		if handler != nil {
			result, herr = handler(params.Name, params.Arguments)
		} else {
			result = map[string]any{
				"content": []map[string]any{
					{"type": "text", "text": "called " + params.Name},
				},
			}
		}
		if herr != nil {
			return map[string]any{
				"jsonrpc": "2.0",
				"id":      id,
				"error":   map[string]any{"code": -32000, "message": herr.Error()},
			}
		}
		return map[string]any{
			"jsonrpc": "2.0",
			"id":      id,
			"result":  result,
		}
	default:
		return map[string]any{
			"jsonrpc": "2.0",
			"id":      id,
			"error":   map[string]any{"code": -32601, "message": "method not found: " + req.Method},
		}
	}
}
