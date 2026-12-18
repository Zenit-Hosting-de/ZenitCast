package media

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/mcp"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/media/provider"
)

type fakeSecrets struct {
	keys    map[string]string
	secrets map[string]mcp.ServerSecret
	keyErr  error
}

func (f *fakeSecrets) MediaProviderKey(_ context.Context, id string) (string, error) {
	if f.keyErr != nil {
		return "", f.keyErr
	}
	return f.keys[id], nil
}

func (f *fakeSecrets) HasMediaProviderKey(_ context.Context, id string) (bool, error) {
	if f.keyErr != nil {
		return false, f.keyErr
	}
	return f.keys[id] != "", nil
}

func (f *fakeSecrets) MCPSecret(_ context.Context, id string) (mcp.ServerSecret, error) {
	return f.secrets[id], nil
}

func (f *fakeSecrets) HasMCPSecret(_ context.Context, id string) (bool, error) {
	s, ok := f.secrets[id]
	return ok && (s.Token != "" || len(s.Headers) > 0 || len(s.Env) > 0), nil
}

func TestMuxerUnavailableGraceful(t *testing.T) {
	m := NewMuxer(WithFFmpegBinary("zenitcast-definitely-missing-ffmpeg-binary"))
	if m.Available() {
		t.Fatal("expected missing ffmpeg binary to report Available() == false")
	}

	tmp := t.TempDir()
	err := m.Mux(
		context.Background(),
		filepath.Join(tmp, "v.mp4"),
		filepath.Join(tmp, "a.wav"),
		filepath.Join(tmp, "out.mp4"),
	)
	if !errors.Is(err, ErrFFmpegUnavailable) {
		t.Fatalf("expected ErrFFmpegUnavailable, got %v", err)
	}

	empty := NewMuxer(WithFFmpegBinary(""))
	if empty.Available() {
		t.Fatal("expected empty binary override to report Available() == false")
	}

	var nilMuxer *Muxer
	if nilMuxer.Available() {
		t.Fatal("expected nil muxer to report Available() == false")
	}
}

func TestMuxerRejectsRelativePaths(t *testing.T) {
	// Use the current test binary itself solely to pass Available() for input validation check.
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	m := NewMuxer(WithFFmpegBinary(exe))
	if !m.Available() {
		t.Fatal("expected executable path to be available")
	}
	if err := m.Mux(context.Background(), "-flag.mp4", "a.wav", "out.mp4"); !errors.Is(err, ErrInvalidMedia) {
		t.Fatalf("expected ErrInvalidMedia for non-absolute paths, got %v", err)
	}
}

func TestTailBufferBounds(t *testing.T) {
	tb := newTailBuffer(8)
	_, _ = tb.Write([]byte("12345"))
	_, _ = tb.Write([]byte("67890"))
	if got := tb.String(); got != "34567890" {
		t.Fatalf("got %q, want %q", got, "34567890")
	}
	_, _ = tb.Write([]byte("abcdefghij"))
	if got := tb.String(); got != "cdefghij" {
		t.Fatalf("got %q, want %q", got, "cdefghij")
	}
}

func TestServiceCapabilitiesAndNoSecretLeak(t *testing.T) {
	const superSecret = "sk-supersecretkey1234567890"
	secrets := &fakeSecrets{
		keys: map[string]string{
			"openai": superSecret,
		},
	}
	svc := NewService(ServiceOptions{
		Config: func() Config {
			return Config{
				Providers: map[string]ProviderConfig{
					"openai": {Enabled: true, TimeoutSeconds: 60},
					"gemini": {Enabled: false},
					"custom": {Enabled: true, BaseURL: "http://127.0.0.1:8188", AllowPrivate: true},
				},
				MCPServers: []mcp.ServerConfig{
					{
						ID:           "comfy",
						Name:         "ComfyUI MCP",
						Enabled:      true,
						Transport:    mcp.TransportStreamableHTTP,
						URL:          "https://mcp.example.com",
						AllowedTools: []string{"generate_image"},
					},
				},
			}
		},
		Secrets: secrets,
		Muxer:   NewMuxer(WithFFmpegBinary("")),
		UseStub: true,
	})
	defer svc.Close()

	caps := svc.Capabilities(context.Background())
	if caps.FFmpegAvailable {
		t.Fatal("expected FFmpegAvailable == false")
	}
	found := map[string]domain.MediaProviderInfo{}
	for _, p := range caps.Providers {
		found[p.ID] = p
		if strings.Contains(p.Error, superSecret) || strings.Contains(p.DisplayName, superSecret) {
			t.Fatalf("secret leaked in provider info for %s", p.ID)
		}
	}
	if !found["openai"].Enabled || !found["openai"].Configured {
		t.Fatalf("expected openai enabled+configured, got %+v", found["openai"])
	}
	if found["gemini"].Enabled || found["gemini"].Configured {
		t.Fatalf("expected gemini disabled+unconfigured, got %+v", found["gemini"])
	}
	if !found["custom"].Configured || !found["custom"].AllowPrivate {
		t.Fatalf("expected custom configured+allowPrivate, got %+v", found["custom"])
	}
	if !found["stub"].Enabled || !found["stub"].Configured {
		t.Fatalf("expected stub enabled+configured, got %+v", found["stub"])
	}
	if len(caps.MCPServers) != 1 || caps.MCPServers[0].ID != "comfy" {
		t.Fatalf("unexpected MCP servers: %+v", caps.MCPServers)
	}
}

func TestServiceStubRoutingAndVoices(t *testing.T) {
	svc := NewService(ServiceOptions{
		UseStub: true,
		Muxer:   NewMuxer(WithFFmpegBinary("")),
	})
	defer svc.Close()

	voices, err := svc.ListVoices(context.Background(), "stub")
	if err != nil {
		t.Fatalf("ListVoices(stub): %v", err)
	}
	if len(voices) == 0 {
		t.Fatal("expected stub voices to be non-empty")
	}

	reg, _, err := svc.buildRegistry(context.Background(), Config{
		MCPServers: []mcp.ServerConfig{
			{
				ID:           "local",
				Enabled:      true,
				Transport:    mcp.TransportStreamableHTTP,
				URL:          "https://mcp.example.com",
				AllowedTools: []string{"gen_img"},
				ToolMappings: map[string]mcp.ToolMapping{
					"gen_img": {Kind: "image", PromptArg: "prompt"},
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("buildRegistry: %v", err)
	}

	out, err := reg.GenerateImageWithFallback(context.Background(), "", provider.ImageRequest{
		Prompt:      "a clean minimalist studio photo",
		AspectRatio: "16:9",
	})
	if err != nil {
		t.Fatalf("stub image generation failed: %v", err)
	}
	if out.MIMEType != "image/png" || len(out.Data) == 0 {
		t.Fatalf("unexpected stub image output: mime=%q len=%d", out.MIMEType, len(out.Data))
	}

	// Verify MCP allowlist enforcement via registry resolver.
	if _, err := reg.Resolve(provider.KindImage, "mcp:local:forbidden_tool", "", false); !errors.Is(err, mcp.ErrToolNotAllowed) {
		t.Fatalf("expected ErrToolNotAllowed, got %v", err)
	}
	cands, err := reg.Resolve(provider.KindImage, "mcp:local:gen_img", "", false)
	if err != nil || len(cands) == 0 || cands[0].ID() != "mcp:local:gen_img" {
		t.Fatalf("expected allowed MCP bridge candidate, got cands=%v err=%v", cands, err)
	}
}

func TestResolveGenerateSource(t *testing.T) {
	vidID := uuid.New()
	audID := uuid.New()

	cases := []struct {
		name     string
		req      GenerateInput
		wantSrc  domain.MediaSource
		wantProv string
		wantSID  string
		wantTool string
	}{
		{
			name:     "direct provider",
			req:      GenerateInput{Kind: domain.MediaKindImage, Provider: "openai", Prompt: "cat"},
			wantSrc:  domain.MediaSourceAI,
			wantProv: "openai",
		},
		{
			name:     "explicit mcp fields",
			req:      GenerateInput{Kind: domain.MediaKindImage, MCPServerID: "srv", MCPTool: "draw", Prompt: "cat"},
			wantSrc:  domain.MediaSourceMCP,
			wantProv: "mcp:srv:draw",
			wantSID:  "srv",
			wantTool: "draw",
		},
		{
			name:     "mcp target in provider string",
			req:      GenerateInput{Kind: domain.MediaKindImage, Provider: "mcp:srv:draw", Prompt: "cat"},
			wantSrc:  domain.MediaSourceMCP,
			wantProv: "mcp:srv:draw",
			wantSID:  "srv",
			wantTool: "draw",
		},
		{
			name: "mux only",
			req: GenerateInput{
				Kind:               domain.MediaKindVideo,
				SourceAssetID:      &vidID,
				AttachAudioAssetID: &audID,
				MuxWithVideo:       true,
			},
			wantSrc: domain.MediaSourceMux,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			src, prov, sid, tool := resolveGenerateSource(tc.req)
			if src != tc.wantSrc || prov != tc.wantProv || sid != tc.wantSID || tool != tc.wantTool {
				t.Fatalf("got (%q,%q,%q,%q), want (%q,%q,%q,%q)", src, prov, sid, tool, tc.wantSrc, tc.wantProv, tc.wantSID, tc.wantTool)
			}
		})
	}
}

func TestRedactSecrets(t *testing.T) {
	raw := "failed calling api with sk-abc123def456ghi789 and Bearer my-tok-999 and ?api_key=xyz123&ok=1 and explicit=mysecretval"
	got := redactSecrets(raw, "mysecretval")
	for _, leaked := range []string{"sk-abc123def456ghi789", "my-tok-999", "xyz123", "mysecretval"} {
		if strings.Contains(got, leaked) {
			t.Fatalf("expected %q to be redacted in %q", leaked, got)
		}
	}
}

func TestMCPStatusToDomain(t *testing.T) {
	now := time.Now().UTC()
	st := mcpStatusToDomain(mcp.ServerStatus{
		ID:           "s1",
		Name:         "Server 1",
		Enabled:      true,
		Transport:    mcp.TransportStreamableHTTP,
		Configured:   true,
		Healthy:      true,
		Message:      "ok with Bearer topsecret123",
		ProbedAt:     &now,
		AllowedTools: []string{"t1"},
		Tools: []mcp.Tool{
			{Name: "t1", Kind: "video", Allowed: true},
			{Name: "t2", Kind: "unknown", Allowed: false},
		},
	})
	if st.Transport != "streamable-http" || len(st.Tools) != 2 {
		t.Fatalf("unexpected converted status: %+v", st)
	}
	if strings.Contains(st.Message, "topsecret123") {
		t.Fatalf("secret leaked in MCP status message: %q", st.Message)
	}
	if st.Tools[0].Kind != domain.MediaKindVideo || st.Tools[1].Kind != domain.MediaKindImage {
		t.Fatalf("unexpected tool kinds: %+v", st.Tools)
	}
}

func TestBuildStorageKeyAndAltText(t *testing.T) {
	dID := uuid.New()
	aID := uuid.New()
	key := buildStorageKey(dID, aID, "png")
	if !strings.HasPrefix(key, "drafts/"+dID.String()+"/") || !strings.HasSuffix(key, "/"+aID.String()+".png") {
		t.Fatalf("unexpected key %q", key)
	}
	if got := defaultAltText(domain.MediaKindImage, ""); got != "Generated image" {
		t.Fatalf("unexpected default alt text: %q", got)
	}
	long := strings.Repeat("a", 200)
	if got := len([]rune(defaultAltText(domain.MediaKindImage, long))); got != 160 {
		t.Fatalf("expected truncated alt text length 160, got %d", got)
	}
}
