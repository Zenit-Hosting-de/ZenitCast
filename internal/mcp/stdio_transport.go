package mcp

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
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// BuildEnv returns a strictly whitelisted environment for a stdio MCP
// subprocess. Only safe baseline variables are inherited from the host process,
// merged with explicit env overrides. Explicit variables cannot override PATH,
// HOME, or USERPROFILE, and keys/values containing NUL or '=' (in keys) are
// skipped.
func BuildEnv(extra map[string]string) []string {
	env := map[string]string{
		"LANG": "C.UTF-8",
		"TZ":   "UTC",
	}
	baseline := []string{"PATH", "HOME", "LANG", "TZ", "TMPDIR", "TEMP"}
	if runtime.GOOS == "windows" {
		baseline = append(baseline, "USERPROFILE", "TMP", "SystemRoot", "PATHEXT", "COMSPEC")
	}
	for _, k := range baseline {
		if v := os.Getenv(k); v != "" {
			env[k] = v
		}
	}
	for k, v := range extra {
		if isDisallowedEnvKey(k) || strings.ContainsRune(v, 0) {
			continue
		}
		env[k] = v
	}
	out := make([]string, 0, len(env))
	for k, v := range env {
		out = append(out, k+"="+v)
	}
	sort.Strings(out)
	return out
}

func isDisallowedEnvKey(k string) bool {
	if k == "" || strings.ContainsAny(k, "=\x00") {
		return true
	}
	return strings.EqualFold(k, "PATH") ||
		strings.EqualFold(k, "HOME") ||
		strings.EqualFold(k, "USERPROFILE")
}

type stdioTransport struct {
	cfg     ServerConfig
	secrets []string
	cmd     *exec.Cmd
	stdin   io.WriteCloser
	stdout  io.ReadCloser
	stderr  *tailBuffer
	waitCh  chan struct{}
	readCh  chan struct{}
	errCh   chan struct{}

	writeMu sync.Mutex
	pendMu  sync.Mutex
	pending map[int64]chan rpcResponse

	nextID atomic.Int64
	closed atomic.Bool
}

func newStdioTransport(cfg ServerConfig, secret ServerSecret) (*stdioTransport, error) {
	cfg = cfg.withDefaults()
	if strings.TrimSpace(cfg.Command) == "" {
		return nil, fmt.Errorf("%w: empty stdio command", ErrProtocol)
	}
	secrets := secret.values()
	cmd := exec.Command(cfg.Command, cfg.Args...)
	cmd.Env = BuildEnv(secret.Env)
	configureProc(cmd)

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("%w: stdin pipe: %s", ErrProtocol, Redact(err.Error(), secrets...))
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		stdin.Close()
		return nil, fmt.Errorf("%w: stdout pipe: %s", ErrProtocol, Redact(err.Error(), secrets...))
	}
	stderrPipe, err := cmd.StderrPipe()
	if err != nil {
		stdin.Close()
		stdout.Close()
		return nil, fmt.Errorf("%w: stderr pipe: %s", ErrProtocol, Redact(err.Error(), secrets...))
	}

	if err := cmd.Start(); err != nil {
		stdin.Close()
		stdout.Close()
		stderrPipe.Close()
		return nil, fmt.Errorf("%w: start stdio server: %s", ErrProtocol, Redact(err.Error(), secrets...))
	}

	t := &stdioTransport{
		cfg:     cfg,
		secrets: secrets,
		cmd:     cmd,
		stdin:   stdin,
		stdout:  stdout,
		stderr:  &tailBuffer{max: DefaultMaxStderrBytes},
		waitCh:  make(chan struct{}),
		readCh:  make(chan struct{}),
		errCh:   make(chan struct{}),
		pending: make(map[int64]chan rpcResponse),
	}

	go func() {
		defer close(t.errCh)
		_, _ = io.Copy(t.stderr, stderrPipe)
		_ = stderrPipe.Close()
	}()
	go func() {
		defer close(t.waitCh)
		_ = cmd.Wait()
	}()
	go t.readLoop()

	return t, nil
}

func (t *stdioTransport) Call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	if t.closed.Load() {
		return nil, fmt.Errorf("%w: stdio transport closed", ErrProtocol)
	}
	id := t.nextID.Add(1)
	ch := make(chan rpcResponse, 1)
	t.pendMu.Lock()
	t.pending[id] = ch
	t.pendMu.Unlock()
	defer func() {
		t.pendMu.Lock()
		delete(t.pending, id)
		t.pendMu.Unlock()
	}()

	req := rpcRequest{
		JSONRPC: "2.0",
		ID:      id,
		Method:  method,
		Params:  params,
	}
	if err := t.writeMessage(req); err != nil {
		return nil, err
	}

	select {
	case resp := <-ch:
		if resp.Error != nil {
			return nil, fmt.Errorf("%w: JSON-RPC %d: %s", ErrProtocol, resp.Error.Code, Redact(resp.Error.Message, t.secrets...))
		}
		return resp.Result, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (t *stdioTransport) Notify(ctx context.Context, method string, params any) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if t.closed.Load() {
		return fmt.Errorf("%w: stdio transport closed", ErrProtocol)
	}
	note := rpcNotification{
		JSONRPC: "2.0",
		Method:  method,
		Params:  params,
	}
	return t.writeMessage(note)
}

func (t *stdioTransport) writeMessage(v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return fmt.Errorf("%w: marshal stdio message: %s", ErrProtocol, Redact(err.Error(), t.secrets...))
	}
	data = append(data, '\n')
	t.writeMu.Lock()
	defer t.writeMu.Unlock()
	if t.closed.Load() {
		return fmt.Errorf("%w: stdio transport closed", ErrProtocol)
	}
	if _, err := t.stdin.Write(data); err != nil {
		return fmt.Errorf("%w: write stdio message: %s", ErrProtocol, Redact(err.Error(), t.secrets...))
	}
	return nil
}

func (t *stdioTransport) readLoop() {
	defer close(t.readCh)
	br := bufio.NewReaderSize(t.stdout, 16*1024)
	for {
		line, err := readBoundedLine(br, t.cfg.MaxResponseBytes)
		if len(line) > 0 {
			trimmed := bytes.TrimSpace(line)
			if len(trimmed) > 0 {
				var resp rpcResponse
				if uerr := json.Unmarshal(trimmed, &resp); uerr == nil {
					if id, ok := parseRPCID(resp.ID); ok {
						t.pendMu.Lock()
						ch, exists := t.pending[id]
						t.pendMu.Unlock()
						if exists {
							select {
							case ch <- resp:
							default:
							}
						}
					}
				}
			}
		}
		if err != nil {
			msg := "stdio server closed stdout"
			if !errors.Is(err, io.EOF) {
				msg = Redact(err.Error(), t.secrets...)
			}
			if tail := strings.TrimSpace(t.redactedStderr()); tail != "" {
				msg = fmt.Sprintf("%s (stderr: %s)", msg, tail)
			}
			t.failAllPending(fmt.Errorf("%w: %s", ErrProtocol, msg))
			return
		}
	}
}

func (t *stdioTransport) failAllPending(err error) {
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

func (t *stdioTransport) redactedStderr() string {
	return Redact(t.stderr.String(), t.secrets...)
}

func (t *stdioTransport) Close() error {
	if !t.closed.CompareAndSwap(false, true) {
		return nil
	}
	t.writeMu.Lock()
	_ = t.stdin.Close()
	t.writeMu.Unlock()

	terminateProc(t.cmd, t.waitCh, DefaultKillGrace)
	_ = t.stdout.Close()

	select {
	case <-t.readCh:
	case <-time.After(1 * time.Second):
	}
	select {
	case <-t.errCh:
	case <-time.After(1 * time.Second):
	}
	t.failAllPending(fmt.Errorf("%w: stdio transport closed", ErrProtocol))
	return nil
}

// readBoundedLine reads until '\n' or EOF without allowing unbounded memory
// growth beyond maxBytes.
func readBoundedLine(br *bufio.Reader, maxBytes int64) ([]byte, error) {
	if maxBytes <= 0 {
		maxBytes = DefaultMaxResponseBytes
	}
	var buf []byte
	for {
		frag, err := br.ReadSlice('\n')
		if int64(len(buf)+len(frag)) > maxBytes {
			return nil, fmt.Errorf("%w: line exceeds %d bytes", ErrInvalidResponse, maxBytes)
		}
		buf = append(buf, frag...)
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		return buf, err
	}
}

// tailBuffer keeps the last max bytes written to it (thread-safe).
type tailBuffer struct {
	mu  sync.Mutex
	buf []byte
	max int
}

func (b *tailBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.buf = append(b.buf, p...)
	if b.max > 0 && len(b.buf) > 2*b.max {
		b.buf = append([]byte(nil), b.buf[len(b.buf)-b.max:]...)
	}
	return len(p), nil
}

func (b *tailBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.max > 0 && len(b.buf) > b.max {
		return string(b.buf[len(b.buf)-b.max:])
	}
	return string(b.buf)
}
