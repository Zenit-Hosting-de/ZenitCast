package provider

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

var (
	testPNG  = mustStubPNG()
	testMP4  = buildMinimalMP4()
	testWAV  = buildMinimalWAV(16000, 1, 16, 160)
	testJPEG = []byte{0xff, 0xd8, 0xff, 0xe0, 0x00, 0x10, 'J', 'F', 'I', 'F', 0x00}
	testGIF  = []byte("GIF89a\x01\x00\x01\x00\x80\x00\x00")
	testWEBP = []byte("RIFF\x10\x00\x00\x00WEBPVP8 ")
	testWEBM = []byte{0x1a, 0x45, 0xdf, 0xa3, 0x9f, 0x42, 0x82, 0x84, 'w', 'e', 'b', 'm'}
	testMP3  = []byte{'I', 'D', '3', 0x03, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00}
	testOGG  = []byte{'O', 'g', 'g', 'S', 0x00, 0x02, 0x00, 0x00}
	testAAC  = []byte{0xff, 0xf1, 0x50, 0x80, 0x02, 0x1f, 0xfc}
	testM4A  = []byte{0x00, 0x00, 0x00, 0x14, 'f', 't', 'y', 'p', 'M', '4', 'A', ' '}
)

func mustStubPNG() []byte {
	out, err := NewStub().GenerateImage(context.Background(), ImageRequest{Prompt: "seed"})
	if err != nil {
		panic(err)
	}
	return out.Data
}

func fastPoll() PollConfig {
	return PollConfig{
		InitialInterval: 2 * time.Millisecond,
		MaxInterval:     5 * time.Millisecond,
		Factor:          1.5,
		MaxAttempts:     5,
		MaxElapsed:      2 * time.Second,
	}
}

func TestDetectMIME(t *testing.T) {
	cases := []struct {
		name string
		data []byte
		want string
	}{
		{"png", testPNG, "image/png"},
		{"jpeg", testJPEG, "image/jpeg"},
		{"gif", testGIF, "image/gif"},
		{"webp", testWEBP, "image/webp"},
		{"mp4", testMP4, "video/mp4"},
		{"webm", testWEBM, "video/webm"},
		{"wav", testWAV, "audio/wav"},
		{"mp3-id3", testMP3, "audio/mpeg"},
		{"mp3-sync", []byte{0xff, 0xfb, 0x90, 0x00}, "audio/mpeg"},
		{"ogg", testOGG, "audio/ogg"},
		{"aac", testAAC, "audio/aac"},
		{"m4a", testM4A, "audio/mp4"},
		{"html", []byte("<html><body>err</body></html>"), ""},
		{"empty", nil, ""},
	}
	for _, tc := range cases {
		if got := detectMIME(tc.data); got != tc.want {
			t.Errorf("%s: detectMIME() = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestReadCapped(t *testing.T) {
	got, err := readCapped(bytes.NewReader([]byte("hello")), 5)
	if err != nil || string(got) != "hello" {
		t.Fatalf("expected ok read, got %q, %v", got, err)
	}
	_, err = readCapped(bytes.NewReader([]byte("hello!")), 5)
	if !errors.Is(err, ErrMediaTooLarge) {
		t.Fatalf("expected ErrMediaTooLarge, got %v", err)
	}
}

func TestRedact(t *testing.T) {
	secret := "my-super-secret-token-12345"
	in := "failed calling https://api.example.com?key=" + secret + " Authorization: Bearer abcdef123456 xi-api-key: xyz999 x-goog-api-key: AIzaSyTestKey123456789 sk-proj1234567890abcdef"
	out := redact(in, secret)
	for _, leak := range []string{secret, "abcdef123456", "xyz999", "AIzaSyTestKey123456789", "sk-proj1234567890abcdef"} {
		if strings.Contains(out, leak) {
			t.Errorf("redact leaked %q in %q", leak, out)
		}
	}
}

func TestProviderConfigRedaction(t *testing.T) {
	cfg := ProviderConfig{
		ID:     "openai",
		APIKey: "sk-live-secret-987654321",
	}
	if strings.Contains(cfg.String(), cfg.APIKey) || strings.Contains(cfg.GoString(), cfg.APIKey) {
		t.Fatalf("ProviderConfig leaked APIKey in String/GoString")
	}
}

func TestNetguardBlocksLoopbackByDefault(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	// No WithHTTPClient override and AllowPrivate=false: netguard MUST block loopback.
	p := NewOpenArt(ProviderConfig{
		BaseURL:      srv.URL,
		APIKey:       "test-secret-key",
		AllowPrivate: false,
	})
	_, err := p.GenerateImage(context.Background(), ImageRequest{Prompt: "blocked"})
	if err == nil {
		t.Fatal("expected netguard to block loopback request, got nil error")
	}
	if !strings.Contains(strings.ToLower(err.Error()), "not allowed") {
		t.Fatalf("expected netguard address-not-allowed error, got: %v", err)
	}
}

func TestPollOperation(t *testing.T) {
	attempts := 0
	val, err := pollOperation(context.Background(), fastPoll(), func(ctx context.Context) (string, bool, error) {
		attempts++
		if attempts == 3 {
			return "ok", true, nil
		}
		return "", false, nil
	})
	if err != nil || val != "ok" || attempts != 3 {
		t.Fatalf("got val=%q attempts=%d err=%v", val, attempts, err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = pollOperation(ctx, fastPoll(), func(ctx context.Context) (string, bool, error) {
		return "", false, nil
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
}

type fakeProvider struct {
	id    string
	kinds []string
	i2v   bool
	err   error
	out   Output
	calls int
}

func (f *fakeProvider) ID() string          { return f.id }
func (f *fakeProvider) DisplayName() string { return f.id }
func (f *fakeProvider) Capabilities() Capabilities {
	return Capabilities{ID: f.id, DisplayName: f.id, Kinds: f.kinds, SupportsImageToVideo: f.i2v}
}
func (f *fakeProvider) GenerateImage(ctx context.Context, req ImageRequest) (Output, error) {
	f.calls++
	return f.out, f.err
}
func (f *fakeProvider) GenerateVideo(ctx context.Context, req VideoRequest) (Output, error) {
	f.calls++
	return f.out, f.err
}
func (f *fakeProvider) GenerateAudio(ctx context.Context, req AudioRequest) (Output, error) {
	f.calls++
	return f.out, f.err
}

func TestRegistryFallbackAndExplicit(t *testing.T) {
	p1 := &fakeProvider{id: "p1", kinds: []string{KindImage}, err: ErrRateLimited}
	p2 := &fakeProvider{id: "p2", kinds: []string{KindImage}, out: Output{Kind: KindImage, Provider: "p2", Data: testPNG, MIMEType: "image/png"}}
	pCancel := &fakeProvider{id: "pc", kinds: []string{KindImage}, err: context.Canceled}

	reg := NewRegistry()
	reg.Register(p1)
	reg.Register(p2)
	reg.Register(pCancel)
	reg.SetRouting(RoutingConfig{Image: []string{"p1", "p2"}})

	// Fallback from p1 (429) to p2.
	out, err := reg.GenerateImageWithFallback(context.Background(), "", ImageRequest{Prompt: "hi"})
	if err != nil || out.Provider != "p2" || p1.calls != 1 || p2.calls != 1 {
		t.Fatalf("fallback failed: out=%+v err=%v p1=%d p2=%d", out, err, p1.calls, p2.calls)
	}

	// Explicit provider comes first.
	p2.calls = 0
	out, err = reg.GenerateImageWithFallback(context.Background(), "p2", ImageRequest{Prompt: "hi"})
	if err != nil || out.Provider != "p2" || p2.calls != 1 {
		t.Fatalf("explicit provider failed: out=%+v err=%v", out, err)
	}

	// context.Canceled must stop fallback immediately.
	p2.calls = 0
	reg.SetRouting(RoutingConfig{Image: []string{"pc", "p2"}})
	_, err = reg.GenerateImageWithFallback(context.Background(), "", ImageRequest{Prompt: "hi"})
	if !errors.Is(err, context.Canceled) || p2.calls != 0 {
		t.Fatalf("expected immediate stop on context.Canceled, got err=%v p2.calls=%d", err, p2.calls)
	}

	// Dynamic MCP target resolution.
	reg.SetMCPResolver(func(serverID, toolName string) (Provider, error) {
		return NewMCPBridge(&fakeMCPCaller{
			result: MCPCallResult{Media: []MCPMediaItem{{Kind: KindImage, Data: testPNG, MIMEType: "image/png"}}},
		}, MCPBridgeConfig{ServerID: serverID, ToolName: toolName, Mapping: MCPToolMapping{Kind: KindImage}}), nil
	})
	reg.SetRouting(RoutingConfig{Image: []string{"mcp:srv:gen_img"}})
	out, err = reg.GenerateImageWithFallback(context.Background(), "", ImageRequest{Prompt: "mcp"})
	if err != nil || out.Provider != "mcp:srv:gen_img" {
		t.Fatalf("mcp target resolve failed: out=%+v err=%v", out, err)
	}

	if len(reg.AllCapabilities()) != 3 {
		t.Fatalf("expected 3 registered capabilities, got %d", len(reg.AllCapabilities()))
	}
}

func TestValidateOriginBaseURL(t *testing.T) {
	cases := []struct {
		raw      string
		suffixes []string
		want     string
	}{
		{"https://api.openai.com", []string{"/v1"}, "https://api.openai.com"},
		{"https://api.openai.com/v1", []string{"/v1"}, "https://api.openai.com"},
		{"https://api.openai.com/v1/", []string{"/v1"}, "https://api.openai.com"},
		{"https://proxy.example.com/litellm/v1", []string{"/v1"}, "https://proxy.example.com/litellm"},
		{"https://generativelanguage.googleapis.com/v1beta/", []string{"/v1beta", "/v1"}, "https://generativelanguage.googleapis.com"},
		{"https://generativelanguage.googleapis.com", []string{"/v1beta", "/v1"}, "https://generativelanguage.googleapis.com"},
	}
	for _, tc := range cases {
		got, err := validateOriginBaseURL(tc.raw, tc.suffixes...)
		if err != nil {
			t.Fatalf("validateOriginBaseURL(%q) error: %v", tc.raw, err)
		}
		if got != tc.want {
			t.Errorf("validateOriginBaseURL(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}
}
