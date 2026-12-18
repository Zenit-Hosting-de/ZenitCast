package settings

import (
	"encoding/json"
	"io/fs"
	"strings"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/Zenit-Hosting-de/ZenitCast/defaults"
)

func TestMediaShippedDefaults(t *testing.T) {
	s := newTestService(t, Options{Redis: redis.NewClient(&redis.Options{Addr: "127.0.0.1:1"})})

	raw, err := s.Default(KeyMedia)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Validate(KeyMedia, raw); err != nil {
		t.Fatalf("shipped media default invalid: %v", err)
	}

	m := s.Media()
	for _, id := range []string{"openart", "gemini", "openai", "elevenlabs", "custom"} {
		p, ok := m.Providers[id]
		if !ok {
			t.Errorf("missing default provider %q", id)
			continue
		}
		if p.Enabled {
			t.Errorf("provider %q should be disabled by default", id)
		}
		if p.AllowPrivate {
			t.Errorf("provider %q should not allow private URLs by default", id)
		}
		if p.TimeoutSeconds <= 0 {
			t.Errorf("provider %q timeoutSeconds = %d, want > 0", id, p.TimeoutSeconds)
		}
	}
	if len(m.MCPServers) != 0 {
		t.Errorf("mcpServers should be empty by default, got %d", len(m.MCPServers))
	}
	if m.Defaults.AudioEnabledByDefault {
		t.Error("audioEnabledByDefault should be false")
	}
	if m.Defaults.AutoMuxAudioWithVideo {
		t.Error("autoMuxAudioWithVideo should be false")
	}
	if m.Defaults.MaxImageMB != 16 || m.Defaults.MaxVideoMB != 200 || m.Defaults.MaxAudioMB != 32 {
		t.Errorf("unexpected size limits: %+v", m.Defaults)
	}
	if m.Defaults.MaxAssetsPerDraft != 12 || m.Defaults.RetentionDays != 90 {
		t.Errorf("unexpected draft/retention limits: %+v", m.Defaults)
	}
	if m.Retention() != 90*24*time.Hour {
		t.Errorf("Retention() = %v, want 90d", m.Retention())
	}
	for plat, want := range map[string]string{
		"meta":      "4:5",
		"instagram": "4:5",
		"facebook":  "16:9",
		"x":         "16:9",
		"linkedin":  "16:9",
		"mastodon":  "16:9",
		"bluesky":   "16:9",
		"discord":   "16:9",
		"reddit":    "16:9",
	} {
		if got := m.AspectRatio(plat); got != want {
			t.Errorf("AspectRatio(%q) = %q, want %q", plat, got, want)
		}
	}
	if got := m.AspectRatio("unknown"); got != DefaultMediaAspectRatio {
		t.Errorf("AspectRatio(unknown) = %q, want %q", got, DefaultMediaAspectRatio)
	}

	sch, err := s.Schema(KeyMedia)
	if err != nil || !json.Valid(sch) {
		t.Fatalf("media schema not valid JSON: %v", err)
	}
	for _, name := range []string{"prompts/media_prompt.txt", "prompts/voiceover_script.txt"} {
		b, err := fs.ReadFile(defaults.FS, name)
		if err != nil || strings.TrimSpace(string(b)) == "" {
			t.Fatalf("prompt %s missing or empty: %v", name, err)
		}
	}
}

func TestParseMediaRouteTarget(t *testing.T) {
	tests := []struct {
		input    string
		wantMCP  bool
		wantProv string
		wantSrv  string
		wantTool string
		wantErr  bool
	}{
		{input: "gemini", wantProv: "gemini"},
		{input: "openart", wantProv: "openart"},
		{input: "my_custom-1", wantProv: "my_custom-1"},
		{input: "mcp:comfy:generate_image", wantMCP: true, wantSrv: "comfy", wantTool: "generate_image"},
		{input: "mcp:local-gpu:video.render:v2", wantMCP: true, wantSrv: "local-gpu", wantTool: "video.render:v2"},
		{input: "", wantErr: true},
		{input: "mcp:", wantErr: true},
		{input: "mcp:onlyserver", wantErr: true},
		{input: "mcp:bad id:tool", wantErr: true},
		{input: "mcp:srv:", wantErr: true},
		{input: "BadCaps", wantErr: true},
	}
	for _, tc := range tests {
		got, err := ParseMediaRouteTarget(tc.input)
		if tc.wantErr {
			if err == nil {
				t.Errorf("ParseMediaRouteTarget(%q) = %+v, want error", tc.input, got)
			}
			continue
		}
		if err != nil {
			t.Errorf("ParseMediaRouteTarget(%q) unexpected err: %v", tc.input, err)
			continue
		}
		if got.IsMCP() != tc.wantMCP || got.Provider != tc.wantProv || got.ServerID != tc.wantSrv || got.Tool != tc.wantTool {
			t.Errorf("ParseMediaRouteTarget(%q) = %+v", tc.input, got)
		}
		if got.String() != tc.input {
			t.Errorf("String() = %q, want %q", got.String(), tc.input)
		}
	}
}

func TestMediaValidation(t *testing.T) {
	s := newTestService(t, Options{Redis: redis.NewClient(&redis.Options{Addr: "127.0.0.1:1"})})

	valid := `{
		"providers": {
			"gemini": {"enabled": true, "baseUrl": "https://generativelanguage.googleapis.com/v1beta", "timeoutSeconds": 180},
			"comfy": {"enabled": true, "baseUrl": "http://127.0.0.1:8188", "allowPrivate": true, "timeoutSeconds": 300}
		},
		"mcpServers": [
			{
				"id": "local-media",
				"name": "Local MCP",
				"enabled": true,
				"transport": "streamable-http",
				"url": "http://127.0.0.1:9000/mcp",
				"allowPrivate": true,
				"allowedTools": ["gen_img", "gen_vid"],
				"toolMappings": {
					"gen_img": {"kind": "image", "promptArg": "prompt", "aspectRatioArg": "ratio"},
					"gen_vid": {"kind": "video", "promptArg": "prompt", "durationArg": "seconds"}
				},
				"timeoutSeconds": 240
			},
			{
				"id": "cli-audio",
				"enabled": false,
				"transport": "stdio",
				"command": "/usr/local/bin/audio-mcp",
				"args": ["--mode", "serve"],
				"allowedTools": ["tts"]
			}
		],
		"routing": {
			"image": ["mcp:local-media:gen_img", "gemini"],
			"video": ["mcp:local-media:gen_vid"],
			"audioTts": ["mcp:cli-audio:tts"]
		},
		"defaults": {
			"aspectRatios": {"instagram": "4:5", "x": "16:9"},
			"audioEnabledByDefault": false,
			"autoMuxAudioWithVideo": false,
			"maxImageMB": 16,
			"maxVideoMB": 200,
			"maxAudioMB": 32,
			"maxAssetsPerDraft": 12,
			"retentionDays": 90
		}
	}`
	if err := s.Validate(KeyMedia, []byte(valid)); err != nil {
		t.Fatalf("valid media config rejected: %v", err)
	}

	cases := []struct {
		name  string
		doc   string
		paths []string
	}{
		{
			name:  "invalid MCP transport",
			doc:   `{"mcpServers":[{"id":"srv","transport":"grpc"}]}`,
			paths: []string{"mcpServers.0.transport"},
		},
		{
			name:  "duplicate MCP server ID",
			doc:   `{"mcpServers":[{"id":"dup","transport":"stdio","command":"a"},{"id":"dup","transport":"stdio","command":"b"}]}`,
			paths: []string{"mcpServers.1.id"},
		},
		{
			name:  "missing URL for streamable-http MCP",
			doc:   `{"mcpServers":[{"id":"http1","transport":"streamable-http"}]}`,
			paths: []string{"mcpServers.0.url"},
		},
		{
			name:  "missing URL for sse MCP",
			doc:   `{"mcpServers":[{"id":"sse1","transport":"sse","url":"ftp://example.com/sse"}]}`,
			paths: []string{"mcpServers.0.url"},
		},
		{
			name:  "missing command for stdio MCP",
			doc:   `{"mcpServers":[{"id":"stdio1","transport":"stdio","command":"   "}]}`,
			paths: []string{"mcpServers.0.command"},
		},
		{
			name:  "invalid provider baseUrl",
			doc:   `{"providers":{"custom":{"baseUrl":"ftp://example.com"}}}`,
			paths: []string{"providers.custom.baseUrl"},
		},
		{
			name:  "toolMapping not in allowedTools",
			doc:   `{"mcpServers":[{"id":"s1","transport":"stdio","command":"cmd","allowedTools":["a"],"toolMappings":{"b":{"kind":"image"}}}]}`,
			paths: []string{"mcpServers.0.toolMappings.b"},
		},
		{
			name:  "invalid routing provider",
			doc:   `{"providers":{"gemini":{"enabled":true}},"routing":{"image":["unknown"]}}`,
			paths: []string{"routing.image.0"},
		},
		{
			name:  "routing references unknown MCP server",
			doc:   `{"mcpServers":[],"routing":{"image":["mcp:missing:gen"]}}`,
			paths: []string{"routing.image.0"},
		},
		{
			name:  "routing references tool not in allowedTools",
			doc:   `{"mcpServers":[{"id":"s1","transport":"stdio","command":"cmd","allowedTools":["ok"]}],"routing":{"image":["mcp:s1:nope"]}}`,
			paths: []string{"routing.image.0"},
		},
		{
			name:  "routing target bad pattern",
			doc:   `{"routing":{"image":["mcp:bad"]}}`,
			paths: []string{"routing.image.0"},
		},
		{
			name: "size and timeout bounds",
			doc: `{
				"providers":{"gemini":{"timeoutSeconds":0},"openai":{"timeoutSeconds":9999}},
				"mcpServers":[{"id":"s1","transport":"stdio","command":"cmd","timeoutSeconds":0}],
				"defaults":{"maxImageMB":0,"maxVideoMB":5000,"maxAudioMB":0,"maxAssetsPerDraft":0,"retentionDays":0,"aspectRatios":{"x":"wide"}}
			}`,
			paths: []string{
				"providers.gemini.timeoutSeconds",
				"providers.openai.timeoutSeconds",
				"mcpServers.0.timeoutSeconds",
				"defaults.maxImageMB",
				"defaults.maxVideoMB",
				"defaults.maxAudioMB",
				"defaults.maxAssetsPerDraft",
				"defaults.retentionDays",
				"defaults.aspectRatios.x",
			},
		},
		{
			name:  "unknown top-level property",
			doc:   `{"bogus":true}`,
			paths: []string{"bogus"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := s.Validate(KeyMedia, []byte(tc.doc))
			if err == nil {
				t.Fatalf("expected validation error for %s", tc.doc)
			}
			for _, p := range tc.paths {
				if !hasPath(err, p) {
					t.Errorf("missing path %q in %v (err: %v)", p, fieldPaths(err), err)
				}
			}
		})
	}
}
