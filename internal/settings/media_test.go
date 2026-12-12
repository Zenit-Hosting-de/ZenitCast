package settings

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/redis/go-redis/v9"
)

func TestMediaDefaultsAndValidation(t *testing.T) {
	s := newTestService(t, Options{Redis: redis.NewClient(&redis.Options{Addr: "127.0.0.1:1"})})
	allow := newTestService(t, Options{Redis: redis.NewClient(&redis.Options{Addr: "127.0.0.1:1"}), AllowCustomCommands: true})

	// Shipped default media document is valid and initializes defaults.
	def, err := s.Default(KeyMedia)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Validate(KeyMedia, def); err != nil {
		t.Fatalf("media default invalid: %v", err)
	}
	if m := s.Media(); m.AssetStorage.MaxAssetBytes <= 0 || m.Servers == nil || len(m.Servers) != 0 {
		t.Fatalf("unexpected default media config: %+v", m)
	}
	sch, err := s.Schema(KeyMedia)
	if err != nil || !json.Valid(sch) {
		t.Fatalf("media schema invalid: %v", err)
	}

	// Valid HTTP server passes without AllowCustomCommands.
	validHTTP := `{
		"assetStorage": {"dir": "/data/media", "maxAssetBytes": 10485760},
		"servers": [{
			"id": "openart-1",
			"name": "OpenArt",
			"preset": "openart",
			"enabled": true,
			"transport": "http",
			"endpoint": "https://mcp.openart.ai/mcp",
			"capabilities": ["image", "video"],
			"timeoutSeconds": 60,
			"secretHeader": "Authorization",
			"secretPrefix": "Bearer ",
			"toolMapping": {"image": "generate_image"}
		}]
	}`
	if err := s.Validate(KeyMedia, []byte(validHTTP)); err != nil {
		t.Fatalf("valid HTTP media config rejected: %v", err)
	}

	// Valid stdio server requires AllowCustomCommands.
	validStdio := `{
		"servers": [{
			"id": "elevenlabs-local",
			"name": "ElevenLabs Local",
			"preset": "elevenlabs",
			"enabled": true,
			"transport": "stdio",
			"command": "uvx",
			"args": ["elevenlabs-mcp"],
			"capabilities": ["audio"],
			"secretEnvVar": "ELEVENLABS_API_KEY"
		}]
	}`
	err = s.Validate(KeyMedia, []byte(validStdio))
	if !hasPath(err, "servers.0.transport") || !strings.Contains(err.Error(), "ZENITCAST_ALLOW_CUSTOM_COMMANDS") {
		t.Fatalf("stdio without AllowCustomCommands should fail on transport, got %v", err)
	}
	if err := allow.Validate(KeyMedia, []byte(validStdio)); err != nil {
		t.Fatalf("stdio with AllowCustomCommands rejected: %v", err)
	}

	cases := []struct {
		name  string
		doc   string
		paths []string
	}{
		{
			name:  "plaintext apiKey rejected by schema",
			doc:   `{"servers":[{"id":"oa","name":"OA","transport":"http","endpoint":"https://mcp.openart.ai/mcp","apiKey":"secret"}]}`,
			paths: []string{"servers.0.apiKey"},
		},
		{
			name:  "duplicate server id",
			doc:   `{"servers":[{"id":"oa","name":"A","transport":"http","endpoint":"https://a.example/mcp"},{"id":"oa","name":"B","transport":"http","endpoint":"https://b.example/mcp"}]}`,
			paths: []string{"servers.1.id"},
		},
		{
			name:  "invalid endpoint scheme",
			doc:   `{"servers":[{"id":"oa","name":"A","transport":"http","endpoint":"ftp://example.com"}]}`,
			paths: []string{"servers.0.endpoint"},
		},
		{
			name:  "unknown preset",
			doc:   `{"servers":[{"id":"oa","name":"A","preset":"does-not-exist","transport":"http","endpoint":"https://a.example/mcp"}]}`,
			paths: []string{"servers.0.preset"},
		},
		{
			name:  "invalid toolMapping capability key",
			doc:   `{"servers":[{"id":"oa","name":"A","transport":"http","endpoint":"https://a.example/mcp","toolMapping":{"pdf":"x"}}]}`,
			paths: []string{"servers.0.toolMapping.pdf"},
		},
		{
			name:  "timeout out of range",
			doc:   `{"servers":[{"id":"oa","name":"A","transport":"http","endpoint":"https://a.example/mcp","timeoutSeconds":999}]}`,
			paths: []string{"servers.0.timeoutSeconds"},
		},
		{
			name:  "invalid id characters",
			doc:   `{"servers":[{"id":"Bad ID!","name":"A","transport":"http","endpoint":"https://a.example/mcp"}]}`,
			paths: []string{"servers.0.id"},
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
					t.Errorf("missing path %q in %v (err=%v)", p, fieldPaths(err), err)
				}
			}
		})
	}
}
