package media

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/mcpclient"
)

func TestDefaultPresets(t *testing.T) {
	reg := DefaultPresetRegistry()
	list := reg.List()
	if len(list) != 3 {
		t.Fatalf("expected 3 default presets, got %d", len(list))
	}

	oa, ok := reg.Get(PresetOpenArt)
	if !ok || oa.Name != "OpenArt" || oa.DefaultEndpoint != "https://mcp.openart.ai/mcp" ||
		oa.DefaultSecretHeader != "Authorization" || oa.DefaultSecretPrefix != "Bearer " ||
		oa.DefaultSecretEnvVar != "OPENART_API_KEY" || !oa.RequiresAPIKey || oa.DocsURL != "https://openart.ai" {
		t.Fatalf("unexpected openart preset: %+v", oa)
	}
	if len(oa.Capabilities) != 2 || oa.Capabilities[0] != CapabilityImage || oa.Capabilities[1] != CapabilityVideo {
		t.Fatalf("unexpected openart capabilities: %+v", oa.Capabilities)
	}

	el, ok := reg.Get(PresetElevenLabs)
	if !ok || el.Name != "ElevenLabs" || el.DefaultEndpoint != "https://mcp.elevenlabs.io/mcp" ||
		el.DefaultCommand != "uvx" || len(el.DefaultArgs) != 1 || el.DefaultArgs[0] != "elevenlabs-mcp" ||
		el.DefaultSecretHeader != "xi-api-key" || el.DefaultSecretPrefix != "" ||
		el.DefaultSecretEnvVar != "ELEVENLABS_API_KEY" || !el.RequiresAPIKey || el.DocsURL != "https://elevenlabs.io" {
		t.Fatalf("unexpected elevenlabs preset: %+v", el)
	}

	cu, ok := reg.Get(PresetCustom)
	if !ok || cu.Name != "Custom MCP-Server" || cu.RequiresAPIKey || cu.DefaultSecretEnvVar != "MCP_API_KEY" {
		t.Fatalf("unexpected custom preset: %+v", cu)
	}
}

func TestRegistryOperations(t *testing.T) {
	p1 := NewMCPProvider(MCPProviderOptions{Config: ServerConfig{ID: "oa", Name: "OpenArt", Capabilities: []Capability{CapabilityImage, CapabilityVideo}}})
	p2 := NewMCPProvider(MCPProviderOptions{Config: ServerConfig{ID: "el", Name: "ElevenLabs", Capabilities: []Capability{CapabilityAudio}}})

	reg := NewRegistry()
	if err := reg.Register(p1); err != nil {
		t.Fatal(err)
	}
	if err := reg.Register(p1); !errors.Is(err, ErrProviderExists) {
		t.Fatalf("expected ErrProviderExists, got %v", err)
	}
	if err := reg.Register(p2); err != nil {
		t.Fatal(err)
	}
	if got := reg.List(); len(got) != 2 || got[0].ID() != "el" || got[1].ID() != "oa" {
		t.Fatalf("list = %+v", got)
	}
	if imgs := reg.ByCapability(CapabilityImage); len(imgs) != 1 || imgs[0].ID() != "oa" {
		t.Fatalf("ByCapability(image) = %+v", imgs)
	}
	if auds := reg.ByCapability(CapabilityAudio); len(auds) != 1 || auds[0].ID() != "el" {
		t.Fatalf("ByCapability(audio) = %+v", auds)
	}
	reg.Unregister("oa")
	if _, ok := reg.Get("oa"); ok {
		t.Fatal("expected oa unregistered")
	}
}

func TestLocalAssetStoreLifecycleAndSecurity(t *testing.T) {
	ctx := context.Background()
	dir := filepath.Join(t.TempDir(), "assets")
	now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)

	st, err := NewLocalAssetStore(LocalAssetStoreOptions{
		Dir:           dir,
		MaxAssetBytes: 1024,
		Now:           func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}

	// Minimal valid PNG header bytes.
	pngBytes := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 0, 0, 0, 13}
	asset, err := st.Save(ctx, SaveAssetInput{
		ProviderID: "openart",
		Kind:       CapabilityImage,
		Data:       bytes.NewReader(pngBytes), // empty MimeType -> sniffed as image/png
	})
	if err != nil {
		t.Fatal(err)
	}
	if asset.MimeType != "image/png" || asset.SizeBytes != int64(len(pngBytes)) || !strings.HasSuffix(asset.Path, ".png") {
		t.Fatalf("unexpected asset: %+v", asset)
	}

	got, err := st.Get(ctx, asset.ID)
	if err != nil || got.ID != asset.ID || got.ProviderID != "openart" {
		t.Fatalf("Get: %+v %v", got, err)
	}

	rc, meta, err := st.Open(ctx, asset.ID)
	if err != nil {
		t.Fatal(err)
	}
	readBack, _ := io.ReadAll(rc)
	_ = rc.Close()
	if !bytes.Equal(readBack, pngBytes) || meta.MimeType != "image/png" {
		t.Fatalf("Open content mismatch")
	}

	listed, err := st.List(ctx)
	if err != nil || len(listed) != 1 || listed[0].ID != asset.ID {
		t.Fatalf("List: %+v %v", listed, err)
	}

	// Oversized asset rejected.
	big := bytes.Repeat([]byte{'a'}, 1025)
	if _, err := st.Save(ctx, SaveAssetInput{ProviderID: "openart", Kind: CapabilityAudio, MimeType: "audio/mpeg", Data: bytes.NewReader(big)}); !errors.Is(err, ErrAssetTooLarge) {
		t.Fatalf("expected ErrAssetTooLarge, got %v", err)
	}

	// Unsupported MIME rejected.
	if _, err := st.Save(ctx, SaveAssetInput{ProviderID: "openart", Kind: CapabilityImage, MimeType: "application/x-executable", Data: strings.NewReader("ELF")}); !errors.Is(err, ErrUnsupportedMimeType) {
		t.Fatalf("expected ErrUnsupportedMimeType, got %v", err)
	}

	// Path traversal IDs rejected across all methods.
	for _, badID := range []string{"../etc/passwd", "..", "a/b", `a\b`, ".hidden", "bad id!"} {
		if _, err := st.Save(ctx, SaveAssetInput{ID: badID, MimeType: "image/png", Data: bytes.NewReader(pngBytes)}); !errors.Is(err, ErrInvalidAssetID) {
			t.Errorf("Save(%q) err = %v, want ErrInvalidAssetID", badID, err)
		}
		if _, err := st.Get(ctx, badID); !errors.Is(err, ErrInvalidAssetID) {
			t.Errorf("Get(%q) err = %v, want ErrInvalidAssetID", badID, err)
		}
		if _, _, err := st.Open(ctx, badID); !errors.Is(err, ErrInvalidAssetID) {
			t.Errorf("Open(%q) err = %v, want ErrInvalidAssetID", badID, err)
		}
		if err := st.Delete(ctx, badID); !errors.Is(err, ErrInvalidAssetID) {
			t.Errorf("Delete(%q) err = %v, want ErrInvalidAssetID", badID, err)
		}
	}

	if err := st.Delete(ctx, asset.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Get(ctx, asset.ID); !errors.Is(err, ErrAssetNotFound) {
		t.Fatalf("expected ErrAssetNotFound after Delete, got %v", err)
	}
}

func TestMCPProviderGenerateInlineAndURLDownload(t *testing.T) {
	ctx := context.Background()
	pngBytes := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 1, 2, 3, 4}
	mp3Bytes := []byte{'I', 'D', '3', 3, 0, 0, 0, 0, 0, 0}

	assetSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(pngBytes)
	}))
	defer assetSrv.Close()

	const wantSecret = "xi-secret-token-4242"
	mcpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+wantSecret {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params struct {
				Name      string         `json:"name"`
				Arguments map[string]any `json:"arguments"`
			} `json:"params"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if req.Method == "notifications/initialized" {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch req.Method {
		case "initialize":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0", "id": req.ID,
				"result": map[string]any{"protocolVersion": mcpclient.DefaultProtocolVersion, "serverInfo": map[string]any{"name": "openart-mock", "version": "1.0"}},
			})
		case "tools/list":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0", "id": req.ID,
				"result": map[string]any{"tools": []map[string]any{{"name": "gen_img"}, {"name": "gen_audio"}, {"name": "gen_url"}}},
			})
		case "tools/call":
			switch req.Params.Name {
			case "gen_img":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"jsonrpc": "2.0", "id": req.ID,
					"result": map[string]any{
						"content": []map[string]any{
							{"type": "image", "mimeType": "image/png", "data": base64.StdEncoding.EncodeToString(pngBytes)},
						},
					},
				})
			case "gen_audio":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"jsonrpc": "2.0", "id": req.ID,
					"result": map[string]any{
						"content": []map[string]any{
							{"type": "resource", "resource": map[string]any{
								"uri":      "mcp://audio/1.mp3",
								"mimeType": "audio/mpeg",
								"blob":     base64.StdEncoding.EncodeToString(mp3Bytes),
							}},
						},
					},
				})
			case "gen_url":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"jsonrpc": "2.0", "id": req.ID,
					"result": map[string]any{
						"content": []map[string]any{
							{"type": "text", "text": `{"imageUrl":"` + assetSrv.URL + `/img.png"}`},
						},
					},
				})
			case "fail_secret":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"jsonrpc": "2.0", "id": req.ID,
					"result": map[string]any{
						"isError": true,
						"content": []map[string]any{{"type": "text", "text": "auth error with " + wantSecret}},
					},
				})
			}
		}
	}))
	defer mcpSrv.Close()

	store, err := NewLocalAssetStore(LocalAssetStoreOptions{Dir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}

	prov := NewMCPProvider(MCPProviderOptions{
		Config: ServerConfig{
			ID:           "openart-main",
			Name:         "OpenArt Main",
			Preset:       PresetOpenArt,
			Enabled:      true,
			Transport:    mcpclient.TransportHTTP,
			Endpoint:     mcpSrv.URL,
			Capabilities: []Capability{CapabilityImage, CapabilityAudio},
			ToolMapping: map[string]string{
				"image": "gen_img",
				"audio": "gen_audio",
			},
		},
		Store:          store,
		ResolveSecret:  func(context.Context, string) (string, error) { return wantSecret, nil },
		AllowLocalhost: true,
	})

	probe := prov.TestConnection(ctx)
	if !probe.OK || len(probe.Tools) != 3 {
		t.Fatalf("probe failed: %+v", probe)
	}

	// 1. Inline base64 image.
	imgRes, err := prov.Generate(ctx, GenerateRequest{Capability: CapabilityImage, Prompt: "A sunset"})
	if err != nil || len(imgRes.Assets) != 1 || imgRes.Assets[0].MimeType != "image/png" {
		t.Fatalf("image generate: %+v %v", imgRes, err)
	}

	// 2. Resource blob audio.
	audRes, err := prov.Generate(ctx, GenerateRequest{Capability: CapabilityAudio, Prompt: "Hello"})
	if err != nil || len(audRes.Assets) != 1 || audRes.Assets[0].MimeType != "audio/mpeg" {
		t.Fatalf("audio generate: %+v %v", audRes, err)
	}

	// 3. Download URL asset.
	urlRes, err := prov.Generate(ctx, GenerateRequest{Capability: CapabilityImage, ToolName: "gen_url", Prompt: "A tree"})
	if err != nil || len(urlRes.Assets) != 1 || urlRes.Assets[0].SizeBytes != int64(len(pngBytes)) {
		t.Fatalf("url generate: %+v %v", urlRes, err)
	}

	// 4. Tool isError redacts secret.
	_, err = prov.Generate(ctx, GenerateRequest{Capability: CapabilityImage, ToolName: "fail_secret"})
	if err == nil || strings.Contains(err.Error(), wantSecret) || !strings.Contains(err.Error(), mcpclient.RedactedPlaceholder) {
		t.Fatalf("expected redacted tool error, got %v", err)
	}

	// 5. Unsupported capability rejected.
	if _, err := prov.Generate(ctx, GenerateRequest{Capability: CapabilityVideo}); !errors.Is(err, ErrUnsupportedCapability) {
		t.Fatalf("expected ErrUnsupportedCapability, got %v", err)
	}

	// 6. SSRF blocks localhost asset downloads when AllowLocalhost is false.
	guardedProv := NewMCPProvider(MCPProviderOptions{
		Config: ServerConfig{
			ID:           "guarded",
			Name:         "Guarded",
			Preset:       PresetOpenArt,
			Enabled:      true,
			Transport:    mcpclient.TransportHTTP,
			Endpoint:     mcpSrv.URL,
			Capabilities: []Capability{CapabilityImage},
		},
		Store: store,
		Dial: func(ctx context.Context, cfg mcpclient.ServerConfig) (*mcpclient.Client, error) {
			cfg.AllowLocalhost = true // allow MCP server call, keep downloadClient guarded!
			return mcpclient.Dial(ctx, cfg)
		},
		ResolveSecret:  func(context.Context, string) (string, error) { return wantSecret, nil },
		AllowLocalhost: false,
	})
	if _, err := guardedProv.Generate(ctx, GenerateRequest{Capability: CapabilityImage, ToolName: "gen_url"}); err == nil || !strings.Contains(err.Error(), "SSRF") {
		t.Fatalf("expected SSRF block on download URL, got %v", err)
	}
}
