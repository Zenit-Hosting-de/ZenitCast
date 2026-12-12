package mcpclient

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// StdioOptions configures a stdio MCP transport subprocess.
type StdioOptions struct {
	Command       string
	Args          []string
	Env           map[string]string
	Dir           string
	MaxLineBytes  int
	MaxStderr     int
	ShutdownGrace time.Duration
	Redactor      *Redactor
}

// StdioTransport communicates with an MCP server subprocess over stdin/stdout
// using newline-delimited JSON-RPC 2.0 messages.
type StdioTransport struct {
	cmd      *exec.Cmd
	stdin    io.WriteCloser
	stdout   io.ReadCloser
	stderr   *tailBuffer
	redactor *Redactor
	grace    time.Duration

	writeMu sync.Mutex

	mu      sync.Mutex
	pending map[int64]chan rpcResponse
	closed  bool
	readErr error

	doneCh   chan struct{}
	closeCh  chan struct{}
	closeErr error
	once     sync.Once
}

// NewStdioTransport starts the MCP subprocess without shell interpolation.
func NewStdioTransport(ctx context.Context, opts StdioOptions) (*StdioTransport, error) {
	cmdName := strings.TrimSpace(opts.Command)
	if cmdName == "" || strings.ContainsAny(cmdName, "\x00\r\n") {
		return nil, fmt.Errorf("%w: Befehl fehlt oder enthält ungültige Zeichen", ErrInvalidConfig)
	}
	for _, a := range opts.Args {
		if strings.ContainsRune(a, 0) {
			return nil, fmt.Errorf("%w: Argument enthält ungültiges Null-Byte", ErrInvalidConfig)
		}
	}
	maxLine := opts.MaxLineBytes
	if maxLine <= 0 {
		maxLine = DefaultMaxResponseBytes
	}
	maxStderr := opts.MaxStderr
	if maxStderr <= 0 {
		maxStderr = DefaultMaxStderrBytes
	}
	grace := opts.ShutdownGrace
	if grace <= 0 {
		grace = 2 * time.Second
	}

	cmd := exec.CommandContext(ctx, cmdName, opts.Args...)
	cmd.Dir = opts.Dir
	cmd.Env = mergeStdioEnv(opts.Env)

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("mcpclient: stdin-Pipe: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return nil, fmt.Errorf("mcpclient: stdout-Pipe: %w", err)
	}
	stderrBuf := &tailBuffer{max: maxStderr}
	cmd.Stderr = stderrBuf

	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		msg := err.Error()
		if opts.Redactor != nil {
			msg = opts.Redactor.Redact(msg)
		}
		return nil, fmt.Errorf("mcpclient: Prozessstart fehlgeschlagen: %s", msg)
	}

	t := &StdioTransport{
		cmd:      cmd,
		stdin:    stdin,
		stdout:   stdout,
		stderr:   stderrBuf,
		redactor: opts.Redactor,
		grace:    grace,
		pending:  map[int64]chan rpcResponse{},
		doneCh:   make(chan struct{}),
		closeCh:  make(chan struct{}),
	}
	go t.readLoop(maxLine)
	return t, nil
}

func mergeStdioEnv(extra map[string]string) []string {
	envMap := map[string]string{}
	for _, kv := range os.Environ() {
		if k, v, ok := strings.Cut(kv, "="); ok {
			envMap[k] = v
		}
	}
	for k, v := range extra {
		if k == "" || strings.ContainsAny(k, "=\x00\r\n") || strings.ContainsRune(v, 0) {
			continue
		}
		envMap[k] = v
	}
	out := make([]string, 0, len(envMap))
	for k, v := range envMap {
		out = append(out, k+"="+v)
	}
	sort.Strings(out)
	return out
}

func (t *StdioTransport) readLoop(maxLine int) {
	defer close(t.doneCh)
	reader := bufio.NewReaderSize(t.stdout, 64*1024)
	for {
		line, err := readBoundedLine(reader, maxLine)
		if len(line) > 0 {
			trimmed := bytes.TrimSpace(line)
			if len(trimmed) > 0 && trimmed[0] == '{' {
				var resp rpcResponse
				if jerr := json.Unmarshal(trimmed, &resp); jerr == nil && len(resp.ID) > 0 {
					if id, ok := parseNumericID(resp.ID); ok {
						t.mu.Lock()
						ch, exists := t.pending[id]
						if exists {
							delete(t.pending, id)
						}
						t.mu.Unlock()
						if exists {
							ch <- resp
							close(ch)
						}
					}
				}
			}
		}
		if err != nil {
			t.mu.Lock()
			if !errors.Is(err, io.EOF) {
				t.readErr = err
			}
			for id, ch := range t.pending {
				delete(t.pending, id)
				close(ch)
			}
			t.mu.Unlock()
			return
		}
	}
}

func readBoundedLine(r *bufio.Reader, maxBytes int) ([]byte, error) {
	var buf bytes.Buffer
	for {
		frag, isPrefix, err := r.ReadLine()
		if len(frag) > 0 {
			if buf.Len()+len(frag) > maxBytes {
				return nil, fmt.Errorf("mcpclient: Antwortzeile überschreitet Limit (%d Bytes)", maxBytes)
			}
			buf.Write(frag)
		}
		if err != nil {
			return buf.Bytes(), err
		}
		if !isPrefix {
			return buf.Bytes(), nil
		}
	}
}

func parseNumericID(raw json.RawMessage) (int64, bool) {
	s := strings.TrimSpace(string(raw))
	if s == "" || s == "null" {
		return 0, false
	}
	if id, err := strconv.ParseInt(s, 10, 64); err == nil {
		return id, true
	}
	var str string
	if err := json.Unmarshal(raw, &str); err == nil {
		if id, err := strconv.ParseInt(str, 10, 64); err == nil {
			return id, true
		}
	}
	return 0, false
}

// Send sends a JSON-RPC request and waits for the matching response.
func (t *StdioTransport) Send(ctx context.Context, req rpcRequest) (rpcResponse, error) {
	ch := make(chan rpcResponse, 1)
	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		return rpcResponse{}, ErrClosed
	}
	t.pending[req.ID] = ch
	t.mu.Unlock()

	if err := t.writeJSON(req); err != nil {
		t.mu.Lock()
		delete(t.pending, req.ID)
		t.mu.Unlock()
		return rpcResponse{}, t.withStderr(err)
	}

	select {
	case resp, ok := <-ch:
		if !ok {
			t.mu.Lock()
			rerr := t.readErr
			t.mu.Unlock()
			if rerr != nil {
				return rpcResponse{}, t.withStderr(rerr)
			}
			return rpcResponse{}, t.withStderr(errors.New("mcpclient: Stdio-Prozess beendet bevor eine Antwort eintraf"))
		}
		return resp, nil
	case <-ctx.Done():
		t.mu.Lock()
		delete(t.pending, req.ID)
		t.mu.Unlock()
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return rpcResponse{}, fmt.Errorf("%w: %v", ErrTimeout, ctx.Err())
		}
		return rpcResponse{}, ctx.Err()
	case <-t.doneCh:
		select {
		case resp, ok := <-ch:
			if ok {
				return resp, nil
			}
		default:
		}
		t.mu.Lock()
		rerr := t.readErr
		t.mu.Unlock()
		if rerr != nil {
			return rpcResponse{}, t.withStderr(rerr)
		}
		return rpcResponse{}, t.withStderr(errors.New("mcpclient: Stdio-Prozess unerwartet beendet"))
	}
}

// Notify sends a JSON-RPC notification without waiting for a response.
func (t *StdioTransport) Notify(ctx context.Context, notif rpcNotification) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	t.mu.Lock()
	closed := t.closed
	t.mu.Unlock()
	if closed {
		return ErrClosed
	}
	if err := t.writeJSON(notif); err != nil {
		return t.withStderr(err)
	}
	return nil
}

func (t *StdioTransport) writeJSON(v any) error {
	payload, err := json.Marshal(v)
	if err != nil {
		return err
	}
	payload = append(payload, '\n')
	t.writeMu.Lock()
	defer t.writeMu.Unlock()
	_, err = t.stdin.Write(payload)
	return err
}

func (t *StdioTransport) withStderr(err error) error {
	if err == nil {
		return nil
	}
	snippet := strings.TrimSpace(t.stderr.String())
	if t.redactor != nil {
		snippet = t.redactor.Redact(snippet)
		err = t.redactor.RedactError(err)
	}
	if snippet == "" {
		return err
	}
	if len(snippet) > 512 {
		snippet = snippet[len(snippet)-512:]
	}
	return fmt.Errorf("%w (stderr: %s)", err, snippet)
}

// Close shuts down the subprocess cleanly.
func (t *StdioTransport) Close() error {
	t.once.Do(func() {
		t.mu.Lock()
		t.closed = true
		t.mu.Unlock()
		close(t.closeCh)

		_ = t.stdin.Close()

		// Wait for stdout EOF (reader finished) before cmd.Wait as required by
		// os/exec.Cmd.StdoutPipe; kill the process if it does not exit in time.
		select {
		case <-t.doneCh:
		case <-time.After(t.grace):
			if t.cmd.Process != nil {
				_ = t.cmd.Process.Kill()
			}
			<-t.doneCh
		}
		t.closeErr = t.cmd.Wait()
	})
	return nil
}

// StderrSnippet returns the redacted tail of the subprocess stderr.
func (t *StdioTransport) StderrSnippet() string {
	s := strings.TrimSpace(t.stderr.String())
	if t.redactor != nil {
		return t.redactor.Redact(s)
	}
	return s
}

type tailBuffer struct {
	mu  sync.Mutex
	buf []byte
	max int
}

func (b *tailBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.buf = append(b.buf, p...)
	if len(b.buf) > 2*b.max {
		b.buf = append([]byte(nil), b.buf[len(b.buf)-b.max:]...)
	}
	return len(p), nil
}

func (b *tailBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.buf) > b.max {
		return string(b.buf[len(b.buf)-b.max:])
	}
	return string(b.buf)
}
