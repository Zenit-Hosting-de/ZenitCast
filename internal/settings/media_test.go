package settings

import (
	"context"
	"encoding/json"
	"io/fs"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/Zenit-Hosting-de/ZenitCast/defaults"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/audit"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store/storetest"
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
	for _, id := range []string{"openart", "gemini", "antigravity", "openai", "elevenlabs", "custom"} {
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
	if gem := m.Providers["gemini"]; gem.DefaultImageModel != "gemini-nano-banana-3" || gem.DefaultVideoModel != "veo-3.1-generate-preview" || gem.GCPProjectID != "" || gem.GCPLocation != "" {
		t.Errorf("unexpected gemini defaults: %+v", gem)
	}
	if oa := m.Providers["openart"]; oa.DefaultImageModel != "flux-3-pro" || oa.DefaultVideoModel != "kling-4.5-preview" {
		t.Errorf("unexpected openart defaults: %+v", oa)
	}
	if oai := m.Providers["openai"]; oai.DefaultImageModel != "gpt-image-2.6-sunburst" || oai.DefaultAudioModel != "gpt-realtime-2.1-mini" {
		t.Errorf("unexpected openai defaults: %+v", oai)
	}
	if el := m.Providers["elevenlabs"]; el.DefaultAudioModel != "eleven_v3" {
		t.Errorf("unexpected elevenlabs defaults: %+v", el)
	}
	if ag := m.Providers["antigravity"]; ag.Enabled || ag.AllowPrivate || ag.DefaultImageModel != "auto" || ag.TimeoutSeconds != 240 {
		t.Errorf("unexpected antigravity defaults: %+v", ag)
	}
	if piper, ok := m.Providers["piper"]; !ok || !piper.Enabled || piper.AllowPrivate || piper.DefaultAudioModel != DefaultPiperVoiceID || piper.DefaultVoiceID != DefaultPiperVoiceID || piper.TimeoutSeconds != 120 {
		t.Errorf("unexpected piper defaults: ok=%v %+v", ok, piper)
	}
	if !slices.Equal(m.Routing.AudioTTS, []string{"elevenlabs", "openai", "piper"}) {
		t.Errorf("routing.audioTts = %v, want [elevenlabs openai piper]", m.Routing.AudioTTS)
	}
	if m.Defaults.ReelAudioMode != ReelAudioModeVoiceover {
		t.Errorf("defaults.reelAudioMode = %q, want %q", m.Defaults.ReelAudioMode, ReelAudioModeVoiceover)
	}
	if m.Defaults.DefaultVoiceID != DefaultPiperVoiceID {
		t.Errorf("defaults.defaultVoiceId = %q, want %q", m.Defaults.DefaultVoiceID, DefaultPiperVoiceID)
	}
	foundAGRoute := false
	for _, target := range m.Routing.Image {
		if target == "antigravity" {
			foundAGRoute = true
			break
		}
	}
	if !foundAGRoute {
		t.Errorf("routing.image %v should include %q", m.Routing.Image, "antigravity")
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
	if m.Defaults.MaxAssetsPerDraft != 12 || m.Defaults.RetentionDays != 60 {
		t.Errorf("unexpected draft/retention limits: %+v", m.Defaults)
	}
	if m.Retention() != 60*24*time.Hour {
		t.Errorf("Retention() = %v, want 60d", m.Retention())
	}
	if m.Storage.Backend != StorageBackendLocal || m.Storage.RetentionDays != 60 {
		t.Errorf("unexpected storage defaults: %+v", m.Storage)
	}
	if m.Storage.S3.Region != DefaultMediaS3Region || m.Storage.S3.Prefix != "zenitcast/media" || !m.Storage.S3.PathStyle || m.Storage.S3.AllowPrivate || m.Storage.S3.TimeoutSeconds != DefaultMediaS3TimeoutSeconds || !m.Storage.S3.LocalMirror {
		t.Errorf("unexpected storage.s3 defaults: %+v", m.Storage.S3)
	}
	if m.Autopilot.Enabled || m.Autopilot.DailyTime != DefaultAutopilotDailyTime || m.Autopilot.LookbackDays != DefaultAutopilotLookbackDays || m.Autopilot.MaxPostsPerDay != DefaultAutopilotMaxPostsPerDay || m.Autopilot.PreferredMediaKind != DefaultAutopilotPreferredKind {
		t.Errorf("unexpected autopilot defaults: %+v", m.Autopilot)
	}
	if !m.Autopilot.UseImportedStyle {
		t.Error("autopilot.useImportedStyle should be true by default")
	}
	if len(m.Autopilot.TargetPlatforms) != 0 || m.Autopilot.IncludeAudio || m.Autopilot.AutoApprove || m.Autopilot.AutoSchedule {
		t.Errorf("unexpected autopilot flags/platforms: %+v", m.Autopilot)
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
	s := newTestService(t, Options{Redis: redis.NewClient(&redis.Options{Addr: "127.0.0.1:1"}), AllowCustomCommands: true})
	sNoCustom := newTestService(t, Options{Redis: redis.NewClient(&redis.Options{Addr: "127.0.0.1:1"})})

	valid := `{
		"providers": {
			"gemini": {"enabled": true, "baseUrl": "https://generativelanguage.googleapis.com/v1beta", "defaultImageModel": "gemini-nano-banana-3", "defaultVideoModel": "veo-3.1-generate-preview", "gcpProjectId": "my-gcp-project-1", "gcpLocation": "us-central1", "timeoutSeconds": 180},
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
			"retentionDays": 60
		},
		"storage": {
			"backend": "local",
			"retentionDays": 60,
			"s3": {
				"endpoint": "",
				"region": "eu-central-1",
				"bucket": "",
				"prefix": "zenitcast/media",
				"pathStyle": true,
				"allowPrivate": false,
				"timeoutSeconds": 60,
				"localMirror": true
			}
		},
		"autopilot": {
			"enabled": true,
			"dailyTime": "08:30",
			"lookbackDays": 60,
			"maxPostsPerDay": 2,
			"targetPlatforms": ["instagram", "linkedin"],
			"preferredMediaKind": "image",
			"includeAudio": false,
			"autoApprove": true,
			"autoSchedule": true
		}
	}`
	if err := s.Validate(KeyMedia, []byte(valid)); err != nil {
		t.Fatalf("valid media config rejected with AllowCustomCommands=true: %v", err)
	}
	if err := sNoCustom.Validate(KeyMedia, []byte(valid)); err == nil || !hasPath(err, "mcpServers.1.transport") {
		t.Fatalf("stdio MCP server must be rejected when AllowCustomCommands=false, got err=%v", err)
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
			name:  "invalid provider gcpProjectId uppercase",
			doc:   `{"providers":{"gemini":{"gcpProjectId":"MyProject"}}}`,
			paths: []string{"providers.gemini.gcpProjectId"},
		},
		{
			name:  "invalid provider gcpProjectId too short",
			doc:   `{"providers":{"gemini":{"gcpProjectId":"abcd"}}}`,
			paths: []string{"providers.gemini.gcpProjectId"},
		},
		{
			name:  "invalid provider gcpLocation",
			doc:   `{"providers":{"gemini":{"gcpLocation":"US_CENTRAL1"}}}`,
			paths: []string{"providers.gemini.gcpLocation"},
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
		{
			name: "s3 backend missing endpoint bucket region",
			doc:  `{"storage":{"backend":"s3","s3":{"region":""}}}`,
			paths: []string{
				"storage.s3.endpoint",
				"storage.s3.bucket",
				"storage.s3.region",
			},
		},
		{
			name: "hybrid backend missing endpoint and bucket",
			doc:  `{"storage":{"backend":"hybrid","s3":{"region":"eu-central-1"}}}`,
			paths: []string{
				"storage.s3.endpoint",
				"storage.s3.bucket",
			},
		},
		{
			name:  "s3 bad endpoint scheme",
			doc:   `{"storage":{"backend":"s3","s3":{"endpoint":"ftp://minio.local:9000","bucket":"media","region":"us-east-1"}}}`,
			paths: []string{"storage.s3.endpoint"},
		},
		{
			name:  "local backend bad s3 endpoint scheme",
			doc:   `{"storage":{"backend":"local","s3":{"endpoint":"ftp://minio.local:9000"}}}`,
			paths: []string{"storage.s3.endpoint"},
		},
		{
			name:  "invalid storage backend and timeout bounds",
			doc:   `{"storage":{"backend":"gcs","retentionDays":0,"s3":{"timeoutSeconds":4}}}`,
			paths: []string{"storage.backend", "storage.retentionDays", "storage.s3.timeoutSeconds"},
		},
		{
			name:  "invalid autopilot dailyTime 25:00",
			doc:   `{"autopilot":{"dailyTime":"25:00"}}`,
			paths: []string{"autopilot.dailyTime"},
		},
		{
			name:  "invalid autopilot dailyTime 9:00",
			doc:   `{"autopilot":{"dailyTime":"9:00"}}`,
			paths: []string{"autopilot.dailyTime"},
		},
		{
			name:  "invalid autopilot preferredMediaKind",
			doc:   `{"autopilot":{"preferredMediaKind":"gif"}}`,
			paths: []string{"autopilot.preferredMediaKind"},
		},
		{
			name:  "autopilot lookbackDays too low",
			doc:   `{"autopilot":{"lookbackDays":6}}`,
			paths: []string{"autopilot.lookbackDays"},
		},
		{
			name:  "autopilot lookbackDays too high",
			doc:   `{"autopilot":{"lookbackDays":366}}`,
			paths: []string{"autopilot.lookbackDays"},
		},
		{
			name:  "autopilot maxPostsPerDay and targetPlatforms",
			doc:   `{"autopilot":{"maxPostsPerDay":11,"targetPlatforms":["","BadCaps"]}}`,
			paths: []string{"autopilot.maxPostsPerDay", "autopilot.targetPlatforms.0", "autopilot.targetPlatforms.1"},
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

func TestMediaStorageAndAutopilotValid(t *testing.T) {
	s := newTestService(t, Options{Redis: redis.NewClient(&redis.Options{Addr: "127.0.0.1:1"})})

	cases := []struct {
		name string
		doc  string
	}{
		{
			name: "MinIO s3 backend",
			doc: `{
				"storage": {
					"backend": "s3",
					"retentionDays": 60,
					"s3": {
						"endpoint": "http://127.0.0.1:9000",
						"region": "us-east-1",
						"bucket": "zenitcast-media",
						"prefix": "dev/media",
						"pathStyle": true,
						"allowPrivate": true,
						"timeoutSeconds": 60,
						"localMirror": true
					}
				}
			}`,
		},
		{
			name: "AWS S3 hybrid backend",
			doc: `{
				"storage": {
					"backend": "hybrid",
					"retentionDays": 60,
					"s3": {
						"endpoint": "https://s3.eu-central-1.amazonaws.com",
						"region": "eu-central-1",
						"bucket": "my-prod-bucket",
						"prefix": "zenitcast/media",
						"pathStyle": false,
						"allowPrivate": false,
						"timeoutSeconds": 120,
						"localMirror": true
					}
				}
			}`,
		},
		{
			name: "valid autopilot config",
			doc: `{
				"autopilot": {
					"enabled": true,
					"dailyTime": "09:00",
					"lookbackDays": 60,
					"maxPostsPerDay": 3,
					"targetPlatforms": ["x", "linkedin", "bluesky"],
					"preferredMediaKind": "auto",
					"includeAudio": true,
					"autoApprove": true,
					"autoSchedule": true
				}
			}`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := s.Validate(KeyMedia, []byte(tc.doc)); err != nil {
				t.Fatalf("expected valid config for %s, got: %v", tc.name, err)
			}
		})
	}

	var cfg MediaConfig
	cfg.applyDefaults()
	if cfg.Storage.Backend != StorageBackendLocal || cfg.Storage.RetentionDays != 60 || cfg.Storage.S3.Region != "eu-central-1" || cfg.Storage.S3.TimeoutSeconds != 60 {
		t.Errorf("applyDefaults() storage = %+v", cfg.Storage)
	}
	if cfg.Autopilot.DailyTime != "09:00" || cfg.Autopilot.LookbackDays != 60 || cfg.Autopilot.MaxPostsPerDay != 1 || cfg.Autopilot.PreferredMediaKind != "auto" || cfg.Autopilot.TargetPlatforms == nil {
		t.Errorf("applyDefaults() autopilot = %+v", cfg.Autopilot)
	}
}

func TestValidateMediaSemanticDirect(t *testing.T) {
	// Ensures semantic validation catches invalid values even without schema pass.
	verr := &ValidationError{Key: KeyMedia}
	validateMedia([]byte(`{
		"providers": {"gemini": {"gcpProjectId": "BAD!", "gcpLocation": "x"}},
		"storage": {"backend": "s3", "s3": {"endpoint": "", "bucket": "", "region": ""}},
		"autopilot": {"dailyTime": "24:00", "lookbackDays": 3, "maxPostsPerDay": 15, "preferredMediaKind": "bad", "targetPlatforms": ["Invalid!"], "autoSchedule": true, "autoApprove": false}
	}`), semanticOptions{}, verr)
	err := verr.orNil()
	if err == nil {
		t.Fatal("expected semantic validation error")
	}
	for _, p := range []string{
		"providers.gemini.gcpProjectId",
		"providers.gemini.gcpLocation",
		"storage.s3.endpoint",
		"storage.s3.bucket",
		"storage.s3.region",
		"autopilot.dailyTime",
		"autopilot.lookbackDays",
		"autopilot.maxPostsPerDay",
		"autopilot.preferredMediaKind",
		"autopilot.targetPlatforms.0",
	} {
		if !hasPath(err, p) {
			t.Errorf("missing path %q in %v", p, fieldPaths(err))
		}
	}
}

func TestOptimalMediaConfigValid(t *testing.T) {
	s := newTestService(t, Options{Redis: redis.NewClient(&redis.Options{Addr: "127.0.0.1:1"})})

	opt := OptimalMediaConfig()
	raw, err := json.Marshal(opt)
	if err != nil {
		t.Fatalf("marshal OptimalMediaConfig: %v", err)
	}
	if err := s.Validate(KeyMedia, raw); err != nil {
		t.Fatalf("OptimalMediaConfig invalid: %v", err)
	}
	if gem := opt.Providers["gemini"]; gem.Enabled || gem.DefaultImageModel != "gemini-nano-banana-3" || gem.DefaultVideoModel != "veo-3.1-generate-preview" {
		t.Errorf("unexpected optimal gemini config: %+v", gem)
	}
	if oa := opt.Providers["openart"]; oa.Enabled || oa.DefaultImageModel != "flux-3-pro" || oa.DefaultVideoModel != "kling-4.5-preview" {
		t.Errorf("unexpected optimal openart config: %+v", oa)
	}
	if oai := opt.Providers["openai"]; oai.Enabled || oai.DefaultImageModel != "gpt-image-2.6-sunburst" || oai.DefaultAudioModel != "gpt-realtime-2.1-mini" {
		t.Errorf("unexpected optimal openai config: %+v", oai)
	}
	if el := opt.Providers["elevenlabs"]; el.Enabled || el.DefaultAudioModel != "eleven_v3" {
		t.Errorf("unexpected optimal elevenlabs config: %+v", el)
	}
	if ag := opt.Providers["antigravity"]; ag.Enabled || ag.AllowPrivate || ag.DefaultImageModel != "auto" || ag.TimeoutSeconds != 240 {
		t.Errorf("unexpected optimal antigravity config: %+v", ag)
	}
	if piper, ok := opt.Providers["piper"]; !ok || !piper.Enabled || piper.AllowPrivate || piper.DefaultAudioModel != DefaultPiperVoiceID || piper.DefaultVoiceID != DefaultPiperVoiceID || piper.TimeoutSeconds != 120 {
		t.Errorf("unexpected optimal piper config: ok=%v %+v", ok, piper)
	}
	if !slices.Equal(opt.Routing.AudioTTS, []string{"elevenlabs", "openai", "piper"}) {
		t.Errorf("optimal routing.audioTts = %v, want [elevenlabs openai piper]", opt.Routing.AudioTTS)
	}
	if opt.Defaults.ReelAudioMode != ReelAudioModeVoiceover || opt.Defaults.DefaultVoiceID != DefaultPiperVoiceID {
		t.Errorf("unexpected optimal reel audio defaults: mode=%q voice=%q", opt.Defaults.ReelAudioMode, opt.Defaults.DefaultVoiceID)
	}
	foundAGRoute := false
	for _, target := range opt.Routing.Image {
		if target == "antigravity" {
			foundAGRoute = true
			break
		}
	}
	if !foundAGRoute {
		t.Errorf("optimal routing.image %v should include %q", opt.Routing.Image, "antigravity")
	}
	if opt.Storage.Backend != StorageBackendLocal || opt.Storage.RetentionDays != 60 || opt.Storage.S3.Region != "eu-central-1" || opt.Storage.S3.Prefix != "zenitcast/media" || !opt.Storage.S3.PathStyle || !opt.Storage.S3.LocalMirror || opt.Storage.S3.TimeoutSeconds != 60 {
		t.Errorf("unexpected optimal storage config: %+v", opt.Storage)
	}
	if opt.Autopilot.Enabled || opt.Autopilot.DailyTime != "09:00" || opt.Autopilot.LookbackDays != 60 || opt.Autopilot.MaxPostsPerDay != 1 || opt.Autopilot.PreferredMediaKind != AutopilotMediaKindAuto || !opt.Autopilot.UseImportedStyle || opt.Autopilot.IncludeAudio || opt.Autopilot.AutoApprove || opt.Autopilot.AutoSchedule {
		t.Errorf("unexpected optimal autopilot config: %+v", opt.Autopilot)
	}
	if opt.Defaults.AspectRatios["meta"] != "4:5" || opt.Defaults.AspectRatios["instagram"] != "4:5" || opt.Defaults.AspectRatios["x"] != "16:9" || opt.Defaults.AudioEnabledByDefault || opt.Defaults.AutoMuxAudioWithVideo || opt.Defaults.MaxImageMB != 16 || opt.Defaults.MaxVideoMB != 200 || opt.Defaults.MaxAudioMB != 32 || opt.Defaults.MaxAssetsPerDraft != 12 || opt.Defaults.RetentionDays != 60 {
		t.Errorf("unexpected optimal defaults config: %+v", opt.Defaults)
	}
	if opt.BrandStyle != nil {
		t.Errorf("expected nil brandStyle in OptimalMediaConfig, got %+v", opt.BrandStyle)
	}
}

func TestMediaBrandStyleValidation(t *testing.T) {
	s := newTestService(t, Options{Redis: redis.NewClient(&redis.Options{Addr: "127.0.0.1:1"})})

	valid := `{
		"brandStyle": {
			"sourceAccountId": "11111111-2222-3333-4444-555555555555",
			"sourcePlatform": "meta",
			"sourceHandle": "@zenitcast",
			"sampleCount": 12,
			"analyzedImages": 8,
			"visualStyle": "Hell, minimalistisch und markenkonform",
			"colorPalette": ["#1A2B3C", "#F4A261", "#2A9D8F"],
			"lightingMood": "Hell & luftig",
			"composition": "Hochformat 4:5 mit ruhigem Fokus",
			"preferredAspectRatio": "4:5",
			"preferredMediaKind": "image",
			"tone": "Direktes Du",
			"writingStyle": "Kurze, prägnante Sätze",
			"emojiUsage": "Sparsam",
			"ctaStyle": "Frage am Ende",
			"signatureHashtags": ["cloud", "hosting"],
			"doRules": ["Natürliches Licht nutzen"],
			"dontRules": ["Kein eingebetteter Text"],
			"layoutPattern": "Klares Grid mit ruhiger Headline-Zone",
			"graphicStyle": "Moderne Editorial-Grafik mit feinen Linien",
			"typographyStyle": "Geometrische Grotesk, hohe Kontraste",
			"textOverlayStyle": "Kurze Schlagzeile oben links",
			"backgroundStyle": "Heller neutraler Hintergrund mit sanftem Verlauf",
			"videoStyle": "Ruhige Kamerafahrten mit schnellen Schnitten",
			"visualElements": ["Subtile Karten", "Dünne Trennlinien", "Klare Icons"],
			"colorRoles": {
				"background": "#F8FAFC",
				"surface": "#FFFFFF",
				"accent": "#2A9D8F",
				"text": "#1A2B3C"
			},
			"imagePromptGuide": "Clean editorial photography with soft daylight and neutral background.",
			"videoPromptGuide": "Smooth vertical 9:16 motion with crisp pacing and brand accent lighting.",
			"visionAnalyzedImages": 6,
			"visionProvider": "gemini",
			"imageCount": 7,
			"videoCount": 3,
			"carouselCount": 2,
			"topSamples": [
				{
					"id": "ig-1",
					"mediaType": "image",
					"permalink": "https://www.instagram.com/p/abc123/",
					"captionPreview": "Neues Update live!",
					"likes": 120,
					"comments": 14,
					"timestamp": "2026-12-01T10:00:00Z",
					"aspectRatio": "4:5",
					"isReel": false,
					"slideCount": 3
				}
			],
			"importedAt": "2026-12-18T12:00:00Z"
		}
	}`
	if err := s.Validate(KeyMedia, []byte(valid)); err != nil {
		t.Fatalf("valid brandStyle rejected: %v", err)
	}
	if err := s.Validate(KeyMedia, []byte(`{"brandStyle":null}`)); err != nil {
		t.Fatalf("null brandStyle rejected: %v", err)
	}
	if err := s.Validate(KeyMedia, []byte(`{"brandStyle":{"colorRoles":null}}`)); err != nil {
		t.Fatalf("null colorRoles rejected: %v", err)
	}

	cases := []struct {
		name  string
		doc   string
		paths []string
	}{
		{
			name:  "invalid hex color",
			doc:   `{"brandStyle":{"colorPalette":["#123456","not-a-color","#FFF"]}}`,
			paths: []string{"brandStyle.colorPalette.1", "brandStyle.colorPalette.2"},
		},
		{
			name:  "invalid hex in colorRoles",
			doc:   `{"brandStyle":{"colorRoles":{"background":"red","surface":"#123","accent":"#2A9D8F","text":""}}}`,
			paths: []string{"brandStyle.colorRoles.background", "brandStyle.colorRoles.surface"},
		},
		{
			name:  "too many visualElements",
			doc:   `{"brandStyle":{"visualElements":["1","2","3","4","5","6","7","8","9","10","11","12","13"]}}`,
			paths: []string{"brandStyle.visualElements"},
		},
		{
			name:  "invalid aspect ratio and negative counts",
			doc:   `{"brandStyle":{"sampleCount":-1,"analyzedImages":-2,"visionAnalyzedImages":-3,"imageCount":-1,"videoCount":-1,"carouselCount":-1,"preferredAspectRatio":"tall"}}`,
			paths: []string{"brandStyle.sampleCount", "brandStyle.analyzedImages", "brandStyle.visionAnalyzedImages", "brandStyle.imageCount", "brandStyle.videoCount", "brandStyle.carouselCount", "brandStyle.preferredAspectRatio"},
		},
		{
			name:  "unknown brandStyle field",
			doc:   `{"brandStyle":{"extra":true}}`,
			paths: []string{"brandStyle.extra"},
		},
		{
			name:  "too many colors",
			doc:   `{"brandStyle":{"colorPalette":["#000001","#000002","#000003","#000004","#000005","#000006","#000007","#000008","#000009","#00000A","#00000B","#00000C","#00000D"]}}`,
			paths: []string{"brandStyle.colorPalette"},
		},
		{
			name:  "invalid sample permalink",
			doc:   `{"brandStyle":{"topSamples":[{"id":"1","permalink":"javascript:alert(1)"}]}}`,
			paths: []string{"brandStyle.topSamples.0.permalink"},
		},
		{
			name:  "invalid sample aspectRatio and negative slideCount",
			doc:   `{"brandStyle":{"topSamples":[{"id":"1","aspectRatio":"wide","slideCount":-1}]}}`,
			paths: []string{"brandStyle.topSamples.0.aspectRatio", "brandStyle.topSamples.0.slideCount"},
		},
		{
			name:  "negative sample engagement",
			doc:   `{"brandStyle":{"topSamples":[{"id":"1","likes":-5,"comments":-1}]}}`,
			paths: []string{"brandStyle.topSamples.0.likes", "brandStyle.topSamples.0.comments"},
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

	// Direct semantic check ensures hex colors and sample permalinks are rejected even without schema pass.
	verr := &ValidationError{Key: KeyMedia}
	validateMedia([]byte(`{
		"brandStyle": {
			"colorPalette": ["#GG0000"],
			"colorRoles": {"background": "bad", "surface": "#12345", "accent": "#GGGGGG", "text": "nope"},
			"visualElements": ["1","2","3","4","5","6","7","8","9","10","11","12","13"],
			"preferredAspectRatio": "bad",
			"sampleCount": -1,
			"visionAnalyzedImages": -1,
			"imageCount": -1,
			"videoCount": -1,
			"carouselCount": -1,
			"topSamples": [{"id":"1","permalink":"ftp://example.com/p","likes":-1,"comments":-2,"aspectRatio":"bad","slideCount":-1}]
		}
	}`), semanticOptions{}, verr)
	err := verr.orNil()
	if err == nil {
		t.Fatal("expected semantic validation error for brandStyle")
	}
	for _, p := range []string{
		"brandStyle.colorPalette.0",
		"brandStyle.colorRoles.background",
		"brandStyle.colorRoles.surface",
		"brandStyle.colorRoles.accent",
		"brandStyle.colorRoles.text",
		"brandStyle.visualElements",
		"brandStyle.preferredAspectRatio",
		"brandStyle.sampleCount",
		"brandStyle.visionAnalyzedImages",
		"brandStyle.imageCount",
		"brandStyle.videoCount",
		"brandStyle.carouselCount",
		"brandStyle.topSamples.0.permalink",
		"brandStyle.topSamples.0.likes",
		"brandStyle.topSamples.0.comments",
		"brandStyle.topSamples.0.aspectRatio",
		"brandStyle.topSamples.0.slideCount",
	} {
		if !hasPath(err, p) {
			t.Errorf("missing semantic path %q in %v", p, fieldPaths(err))
		}
	}

	for _, bad := range []string{
		"http://:8080/api",
		"https:///path",
		"https://example.com/has space",
		"https://user:pass@example.com/api",
		"https://token@example.com/api",
	} {
		if isValidHTTPURL(bad) {
			t.Errorf("isValidHTTPURL(%q) = true, want false", bad)
		}
	}
	for _, good := range []string{
		"https://api.example.com/v1",
		"http://localhost:8080/mcp",
	} {
		if !isValidHTTPURL(good) {
			t.Errorf("isValidHTTPURL(%q) = false, want true", good)
		}
	}
}

func TestBrandStylePresetPermalinkValidation(t *testing.T) {
	s := newTestService(t, Options{Redis: redis.NewClient(&redis.Options{Addr: "127.0.0.1:1"})})
	doc := `{"brandStylePresets":[{"id":"zenit","name":"Zenit","createdAt":"2026-12-28T00:00:00Z","updatedAt":"2026-12-28T00:00:00Z","profile":{"visualStyle":"dark","colorPalette":[],"signatureHashtags":[],"doRules":[],"dontRules":[],"importedAt":"2026-12-28T00:00:00Z","topSamples":[{"id":"s1","mediaType":"image","permalink":"javascript:alert(1)"}]}}]}`
	err := s.Validate(KeyMedia, []byte(doc))
	if err == nil {
		t.Fatal("expected validation error for javascript: permalink in brandStylePresets")
	}
	if !hasPath(err, "brandStylePresets.0.profile.topSamples.0.permalink") {
		t.Fatalf("missing permalink error path in %v (err: %v)", fieldPaths(err), err)
	}
}

func TestMediaLegacyBackwardCompatibilityAndPiperDefaults(t *testing.T) {
	// Representative legacy PROD/DEV config_document row without piper, reelAudioMode, or defaultVoiceId.
	legacyJSON := []byte(`{
		"providers": {
			"openart": {"enabled": false, "baseUrl": "https://api.openart.ai/v1", "defaultImageModel": "flux-3-pro", "defaultVideoModel": "kling-4.5-preview", "timeoutSeconds": 300, "allowPrivate": false},
			"gemini": {"enabled": true, "baseUrl": "https://generativelanguage.googleapis.com/v1beta", "defaultImageModel": "gemini-nano-banana-3", "defaultVideoModel": "veo-3.1-generate-preview", "timeoutSeconds": 300, "allowPrivate": false},
			"openai": {"enabled": false, "baseUrl": "https://api.openai.com/v1", "defaultImageModel": "gpt-image-2.6-sunburst", "defaultAudioModel": "gpt-realtime-2.1-mini", "timeoutSeconds": 180, "allowPrivate": false},
			"elevenlabs": {"enabled": false, "baseUrl": "https://api.elevenlabs.io/v1", "defaultAudioModel": "eleven_v3", "timeoutSeconds": 120, "allowPrivate": false},
			"social-card": {"enabled": true, "defaultImageModel": "zenit-card-v1", "timeoutSeconds": 30, "allowPrivate": false}
		},
		"mcpServers": [],
		"routing": {
			"image": ["gemini", "openai", "openart", "social-card"],
			"video": ["gemini", "openart", "openai"],
			"imageToVideo": ["openart", "gemini"],
			"audioTts": ["elevenlabs", "openai"],
			"audioSfx": ["elevenlabs"],
			"audioMusic": ["elevenlabs"]
		},
		"defaults": {
			"aspectRatios": {"instagram": "4:5", "x": "16:9"},
			"audioEnabledByDefault": false,
			"autoMuxAudioWithVideo": false,
			"maxImageMB": 16,
			"maxVideoMB": 200,
			"maxAudioMB": 32,
			"maxAssetsPerDraft": 12,
			"retentionDays": 60,
			"brandVisualStyle": ""
		}
	}`)

	st := storetest.New(t)
	ctx := context.Background()
	s := newTestService(t, Options{Store: st, Audit: audit.New(st, nil), RefreshInterval: -1})

	// Legacy JSON must validate cleanly against media.schema.json + validateMedia.
	if err := s.Validate(KeyMedia, legacyJSON); err != nil {
		t.Fatalf("legacy media config rejected: %v", err)
	}

	// Saving legacy JSON directly must succeed and hydrate piper defaults in cache.
	savedLegacy, err := s.Save(ctx, KeyMedia, legacyJSON, 0, "tester", "seed legacy")
	if err != nil {
		t.Fatalf("Save(legacy) failed: %v", err)
	}

	hydrated := s.Media()
	piper, ok := hydrated.Providers["piper"]
	if !ok {
		t.Fatal("applyDefaults did not backfill providers.piper")
	}
	if !piper.Enabled || piper.DefaultAudioModel != DefaultPiperVoiceID || piper.DefaultVoiceID != DefaultPiperVoiceID || piper.TimeoutSeconds != DefaultMediaTimeoutSeconds || piper.AllowPrivate {
		t.Errorf("unexpected backfilled piper config: %+v", piper)
	}
	if !slices.Equal(hydrated.Routing.AudioTTS, []string{"elevenlabs", "openai", "piper"}) {
		t.Errorf("hydrated routing.audioTts = %v, want [elevenlabs openai piper]", hydrated.Routing.AudioTTS)
	}
	if hydrated.Defaults.ReelAudioMode != ReelAudioModeVoiceover {
		t.Errorf("hydrated defaults.reelAudioMode = %q, want %q", hydrated.Defaults.ReelAudioMode, ReelAudioModeVoiceover)
	}
	if hydrated.Defaults.DefaultVoiceID != DefaultPiperVoiceID {
		t.Errorf("hydrated defaults.defaultVoiceId = %q, want %q", hydrated.Defaults.DefaultVoiceID, DefaultPiperVoiceID)
	}

	// Re-marshaling the hydrated config and saving it back must pass validation (checkRoute consistency).
	resavedRaw, err := json.Marshal(hydrated)
	if err != nil {
		t.Fatalf("marshal hydrated config: %v", err)
	}
	if _, err := s.Save(ctx, KeyMedia, resavedRaw, savedLegacy.Version, "tester", "resave hydrated"); err != nil {
		t.Fatalf("Save(hydrated) failed: %v", err)
	}

	// Explicit user config with piper disabled and omitted from routing.audioTts must be preserved without panic.
	explicitDisabled := MediaConfig{
		Providers: map[string]MediaProviderConfig{
			"elevenlabs": {Enabled: true, TimeoutSeconds: 120},
			"piper":      {Enabled: false, DefaultAudioModel: DefaultPiperVoiceID, DefaultVoiceID: DefaultPiperVoiceID, TimeoutSeconds: 120},
		},
		Routing: MediaRoutingConfig{
			AudioTTS: []string{"elevenlabs"},
		},
	}
	explicitDisabled.applyDefaults()
	if explicitDisabled.Providers["piper"].Enabled {
		t.Error("applyDefaults must not re-enable an explicitly disabled piper provider")
	}
	if slices.Contains(explicitDisabled.Routing.AudioTTS, "piper") {
		t.Errorf("applyDefaults must not force piper into routing.audioTts when piper is already configured: %v", explicitDisabled.Routing.AudioTTS)
	}
	rawDisabled, err := json.Marshal(explicitDisabled)
	if err != nil {
		t.Fatalf("marshal explicitDisabled: %v", err)
	}
	if err := s.Validate(KeyMedia, rawDisabled); err != nil {
		t.Fatalf("explicitDisabled config failed validation: %v", err)
	}

	// Enabled piper missing from routing.audioTts must be appended as local fallback.
	enabledMissingRoute := MediaConfig{
		Providers: map[string]MediaProviderConfig{
			"elevenlabs": {Enabled: true, TimeoutSeconds: 120},
			"piper":      {Enabled: true, DefaultAudioModel: DefaultPiperVoiceID, DefaultVoiceID: DefaultPiperVoiceID, TimeoutSeconds: 120},
		},
		Routing: MediaRoutingConfig{
			AudioTTS: []string{"elevenlabs", "openai"},
		},
	}
	enabledMissingRoute.applyDefaults()
	if !slices.Equal(enabledMissingRoute.Routing.AudioTTS, []string{"elevenlabs", "openai", "piper"}) {
		t.Errorf("enabledMissingRoute routing.audioTts = %v, want [elevenlabs openai piper]", enabledMissingRoute.Routing.AudioTTS)
	}

	// Empty config with nil providers and nil routing.audioTts must not panic and must validate after applyDefaults.
	var empty MediaConfig
	empty.applyDefaults()
	if _, ok := empty.Providers["piper"]; !ok {
		t.Fatal("empty applyDefaults must backfill providers.piper")
	}
	if !slices.Equal(empty.Routing.AudioTTS, []string{"piper"}) {
		t.Errorf("empty applyDefaults routing.audioTts = %v, want [piper]", empty.Routing.AudioTTS)
	}
	rawEmpty, err := json.Marshal(empty)
	if err != nil {
		t.Fatalf("marshal empty: %v", err)
	}
	if err := s.Validate(KeyMedia, rawEmpty); err != nil {
		t.Fatalf("hydrated empty config failed validation: %v", err)
	}
}

func TestMediaReelAudioModeAndDefaultVoiceValidation(t *testing.T) {
	s := newTestService(t, Options{Redis: redis.NewClient(&redis.Options{Addr: "127.0.0.1:1"})})

	for _, mode := range []string{"", "voiceover", "silence", "ambient"} {
		doc := `{"defaults":{"reelAudioMode":"` + mode + `","defaultVoiceId":"de_DE-thorsten-high"}}`
		if err := s.Validate(KeyMedia, []byte(doc)); err != nil {
			t.Errorf("reelAudioMode=%q should be valid, got: %v", mode, err)
		}
	}

	// Invalid reelAudioMode must fail full validation (schema + semantic).
	err := s.Validate(KeyMedia, []byte(`{"defaults":{"reelAudioMode":"screaming"}}`))
	if err == nil {
		t.Fatal("expected validation error for invalid reelAudioMode")
	}
	if !hasPath(err, "defaults.reelAudioMode") {
		t.Errorf("missing path defaults.reelAudioMode in %v (err: %v)", fieldPaths(err), err)
	}

	// Direct semantic check must also reject invalid reelAudioMode without schema pass.
	verr := &ValidationError{Key: KeyMedia}
	validateMedia([]byte(`{"defaults":{"reelAudioMode":"screaming"}}`), semanticOptions{}, verr)
	if semErr := verr.orNil(); semErr == nil || !hasPath(semErr, "defaults.reelAudioMode") {
		t.Fatalf("expected semantic error on defaults.reelAudioMode, got: %v", semErr)
	}

	// defaultVoiceId exceeding maxLength 120 must fail schema validation.
	tooLongVoice := strings.Repeat("a", 121)
	if err := s.Validate(KeyMedia, []byte(`{"defaults":{"defaultVoiceId":"`+tooLongVoice+`"}}`)); err == nil || !hasPath(err, "defaults.defaultVoiceId") {
		t.Fatalf("expected validation error on defaults.defaultVoiceId > 120 chars, got: %v", err)
	}
}
