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
	if gem := m.Providers["gemini"]; gem.DefaultImageModel != "gemini-2.5-flash-image" || gem.DefaultVideoModel != "veo-3.1-generate-preview" || gem.GCPProjectID != "" || gem.GCPLocation != "" {
		t.Errorf("unexpected gemini defaults: %+v", gem)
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
	s := newTestService(t, Options{Redis: redis.NewClient(&redis.Options{Addr: "127.0.0.1:1"})})

	valid := `{
		"providers": {
			"gemini": {"enabled": true, "baseUrl": "https://generativelanguage.googleapis.com/v1beta", "defaultImageModel": "gemini-2.5-flash-image", "defaultVideoModel": "veo-3.1-generate-preview", "gcpProjectId": "my-gcp-project-1", "gcpLocation": "us-central1", "timeoutSeconds": 180},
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
			"autoApprove": false,
			"autoSchedule": true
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
					"autoApprove": false,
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
		"autopilot": {"dailyTime": "24:00", "lookbackDays": 3, "maxPostsPerDay": 15, "preferredMediaKind": "bad", "targetPlatforms": ["Invalid!"]}
	}`), verr)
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
