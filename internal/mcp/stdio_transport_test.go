package mcp

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/mcp/mcptest"
)

// TestHelperMCPStdio runs a fake stdio MCP server when invoked as a child
// process by TestStdioTransportHandshakeAndCall. This works natively on both
// Windows and Linux without requiring bash or python.
func TestHelperMCPStdio(t *testing.T) {
	if os.Getenv("ZENITCAST_MCP_HELPER") != "1" {
		return
	}
	fake := mcptest.NewFakeServer(
		mcptest.ToolDef{Name: "generate_image", Description: "Creates an image"},
		mcptest.ToolDef{Name: "echo_env", Description: "Returns env check"},
		mcptest.ToolDef{Name: "big_payload", Description: "Returns large text"},
	)
	fake.Handler = func(name string, args map[string]any) (any, error) {
		switch name {
		case "echo_env":
			// Confirm secret host env was NOT leaked and explicit env IS present.
			hostLeak := os.Getenv("ZENITCAST_HOST_SECRET_SHOULD_NOT_LEAK")
			explicit := os.Getenv("MCP_EXPLICIT_KEY")
			return map[string]any{
				"content": []map[string]any{
					{"type": "text", "text": fmt.Sprintf("leak=%q explicit=%q", hostLeak, explicit)},
				},
			}, nil
		case "generate_image":
			png := minimalPNGBytes()
			return map[string]any{
				"content": []map[string]any{
					{
						"type":     "image",
						"data":     base64.StdEncoding.EncodeToString(png),
						"mimeType": "image/png",
					},
				},
			}, nil
		case "big_payload":
			return map[string]any{
				"content": []map[string]any{
					{"type": "text", "text": strings.Repeat("A", 128*1024)},
				},
			}, nil
		default:
			return map[string]any{
				"content": []map[string]any{{"type": "text", "text": "ok"}},
			}, nil
		}
	}
	_ = fake.ServeStdio(os.Stdin, os.Stdout)
	os.Exit(0)
}

func TestStdioTransportHandshakeAndCall(t *testing.T) {
	t.Setenv("ZENITCAST_HOST_SECRET_SHOULD_NOT_LEAK", "do-not-pass-me")

	client := NewClient(
		ServerConfig{
			ID:           "stdio-srv",
			Name:         "Stdio Helper",
			Enabled:      true,
			Transport:    TransportStdio,
			Command:      os.Args[0],
			Args:         []string{"-test.run=TestHelperMCPStdio"},
			AllowedTools: []string{"generate_image", "echo_env", "big_payload"},
		},
		ServerSecret{
			Env: map[string]string{
				"ZENITCAST_MCP_HELPER": "1",
				"MCP_EXPLICIT_KEY":     "explicit-secret-val",
			},
		},
	)
	defer client.Close()

	ctx := context.Background()
	st, err := client.Probe(ctx)
	if err != nil {
		t.Fatalf("stdio Probe failed: %v", err)
	}
	if !st.Healthy || len(st.Tools) != 3 {
		t.Fatalf("unexpected stdio status: %+v", st)
	}

	envRes, err := client.CallTool(ctx, "echo_env", nil)
	if err != nil {
		t.Fatalf("echo_env failed: %v", err)
	}
	want := `leak="" explicit="explicit-secret-val"`
	if envRes.Text != want {
		t.Fatalf("expected %s, got %s", want, envRes.Text)
	}

	imgRes, err := client.CallTool(ctx, "generate_image", map[string]any{"prompt": "cat"})
	if err != nil {
		t.Fatalf("generate_image failed: %v", err)
	}
	if len(imgRes.Media) != 1 || imgRes.Media[0].MIMEType != "image/png" || imgRes.Media[0].Kind != "image" {
		t.Fatalf("unexpected image media: %+v", imgRes.Media)
	}

	bigRes, err := client.CallTool(ctx, "big_payload", nil)
	if err != nil {
		t.Fatalf("big_payload failed: %v", err)
	}
	if len(bigRes.Text) != 128*1024 {
		t.Fatalf("expected 128 KiB payload, got %d bytes", len(bigRes.Text))
	}

	if err := client.Close(); err != nil {
		t.Fatalf("Close failed: %v", err)
	}
	// Idempotent second close.
	if err := client.Close(); err != nil {
		t.Fatalf("second Close failed: %v", err)
	}
}

func TestBuildEnvWhitelist(t *testing.T) {
	t.Setenv("HOST_PRIVATE_TOKEN", "should-not-appear")
	origPath := os.Getenv("PATH")

	env := BuildEnv(map[string]string{
		"PATH":        "/evil/path",
		"HOME":        "/evil/home",
		"USERPROFILE": `C:\evil`,
		"BAD=KEY":     "nope",
		"BAD\x00KEY":  "nope",
		"BAD_VAL":     "has\x00nul",
		"API_KEY":     "allowed-val",
	})

	envMap := make(map[string]string, len(env))
	for _, kv := range env {
		k, v, ok := strings.Cut(kv, "=")
		if !ok {
			t.Fatalf("malformed env entry: %q", kv)
		}
		envMap[k] = v
	}

	if _, leaked := envMap["HOST_PRIVATE_TOKEN"]; leaked {
		t.Fatal("host environment variable leaked into BuildEnv")
	}
	if envMap["PATH"] != origPath {
		t.Fatalf("PATH was overridden: got %q, want %q", envMap["PATH"], origPath)
	}
	if envMap["HOME"] == "/evil/home" {
		t.Fatal("HOME was overridden")
	}
	if envMap["USERPROFILE"] == `C:\evil` {
		t.Fatal("USERPROFILE was overridden")
	}
	if _, ok := envMap["BAD=KEY"]; ok {
		t.Fatal("invalid key with '=' was accepted")
	}
	if _, ok := envMap["BAD\x00KEY"]; ok {
		t.Fatal("invalid key with NUL was accepted")
	}
	if _, ok := envMap["BAD_VAL"]; ok {
		t.Fatal("value with NUL was accepted")
	}
	if envMap["API_KEY"] != "allowed-val" {
		t.Fatalf("expected API_KEY=allowed-val, got %q", envMap["API_KEY"])
	}
}

func TestTailBufferBounds(t *testing.T) {
	tb := &tailBuffer{max: 16}
	_, _ = tb.Write([]byte("0123456789abcdefghijklmnopqrstuvwxyz"))
	got := tb.String()
	if len(got) != 16 || got != "klmnopqrstuvwxyz" {
		t.Fatalf("unexpected tail buffer output: %q", got)
	}
}

func TestIsDisallowedEnvKey(t *testing.T) {
	blocked := []string{
		"", "A=B", "A\x00B",
		"PATH", "path", "HOME", "USERPROFILE",
		"TMPDIR", "TEMP", "TMP",
		"COMSPEC", "PATHEXT", "SystemRoot", "systemroot",
		"NODE_OPTIONS", "RUBYOPT", "PERL5OPT",
		"BASH_ENV", "ENV", "IFS", "GCONV_PATH",
		"LD_PRELOAD", "ld_library_path",
		"DYLD_INSERT_LIBRARIES", "dyld_library_path",
		"PYTHONPATH", "pythonstartup",
	}
	for _, k := range blocked {
		if !IsDisallowedEnvKey(k) {
			t.Errorf("expected IsDisallowedEnvKey(%q) == true", k)
		}
	}
	allowed := []string{"API_KEY", "MCP_TOKEN", "FOO_BAR"}
	for _, k := range allowed {
		if IsDisallowedEnvKey(k) {
			t.Errorf("expected IsDisallowedEnvKey(%q) == false", k)
		}
	}
}

type nopWriteCloser struct {
	io.Writer
	writes  int
	onWrite func()
}

func (n *nopWriteCloser) Write(p []byte) (int, error) {
	n.writes++
	if n.onWrite != nil {
		n.onWrite()
	}
	return len(p), nil
}
func (n *nopWriteCloser) Close() error { return nil }

func TestStdioCallFailsPromptlyWhenReaderClosed(t *testing.T) {
	readCh := make(chan struct{})
	termErr := fmt.Errorf("%w: stdout EOF (boom)", ErrProtocol)
	stdin := &nopWriteCloser{}
	tr := &stdioTransport{
		stdin:   stdin,
		readCh:  readCh,
		pending: make(map[int64]chan rpcResponse),
	}
	tr.failAllPending(termErr)
	close(readCh)

	// 1. Reader already closed before Call: fails without writing to stdin.
	if _, err := tr.Call(context.Background(), "tools/list", nil); !errors.Is(err, ErrProtocol) || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("expected terminal readErr, got %v", err)
	}
	if stdin.writes != 0 {
		t.Fatalf("expected 0 writes when readCh already closed, got %d", stdin.writes)
	}

	// 2. Reader closes while Call is blocked in select: returns termErr promptly.
	readCh2 := make(chan struct{})
	tr2 := &stdioTransport{
		stdin:   &nopWriteCloser{},
		readCh:  readCh2,
		pending: make(map[int64]chan rpcResponse),
	}
	go func() {
		time.Sleep(15 * time.Millisecond)
		tr2.pendMu.Lock()
		tr2.readErr = termErr
		tr2.pendMu.Unlock()
		close(readCh2)
	}()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if _, err := tr2.Call(ctx, "tools/list", nil); !errors.Is(err, ErrProtocol) || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("expected terminal readErr on close during wait, got %v", err)
	}

	// 3. Response already queued on ch wins even if readCh is closed before select.
	readCh3 := make(chan struct{})
	var tr3 *stdioTransport
	stdin3 := &nopWriteCloser{onWrite: func() {
		tr3.pendMu.Lock()
		ch := tr3.pending[1]
		tr3.readErr = termErr
		tr3.pendMu.Unlock()
		ch <- rpcResponse{Result: json.RawMessage(`{"ok":true}`)}
		close(readCh3)
	}}
	tr3 = &stdioTransport{
		stdin:   stdin3,
		readCh:  readCh3,
		pending: make(map[int64]chan rpcResponse),
	}
	raw, err := tr3.Call(context.Background(), "tools/list", nil)
	if err != nil {
		t.Fatalf("expected ready response preferred over closed readCh, got err=%v", err)
	}
	if string(raw) != `{"ok":true}` {
		t.Fatalf("unexpected resp: %s", raw)
	}
}
