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
	"sync/atomic"
	"testing"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/mcpclient"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/netguard"
)

func TestGeminiProviderImagen4Generation(t *testing.T) {
	ctx := context.Background()
	const sampleKey = "gemini-test-fixture-imagen-01"
	pngBytes := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 1, 2, 3, 4, 5, 6}

	var gotPath, gotAPIKey string
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAPIKey = r.Header.Get(geminiAPIKeyHeader)
		_ = json.NewDecoder(r.Body).Decode(&gotBody)

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"predictions": []map[string]any{
				{
					"bytesBase64Encoded": base64.StdEncoding.EncodeToString(pngBytes),
					"mimeType":           "image/png",
				},
			},
		})
	}))
	defer srv.Close()

	store, err := NewLocalAssetStore(LocalAssetStoreOptions{Dir: filepath.Join(t.TempDir(), "assets")})
	if err != nil {
		t.Fatal(err)
	}

	p := NewGeminiProvider(GeminiProviderOptions{
		Config: GeminiConfig{
			Enabled:    true,
			BaseURL:    srv.URL,
			ImageModel: GeminiModelImagen4,
		},
		Store:          store,
		ResolveAPIKey:  func(context.Context) (string, error) { return sampleKey, nil },
		AllowLocalhost: true,
	})

	res, err := p.Generate(ctx, GenerateRequest{
		Capability: CapabilityImage,
		Prompt:     "Modern cloud server rack with blue lighting",
		Params:     map[string]any{"aspectRatio": "4:5"}, // mapped to 3:4 for Imagen 4
	})
	if err != nil {
		t.Fatalf("Generate(image) failed: %v", err)
	}
	if gotPath != "/models/imagen-4.0-generate-001:predict" {
		t.Fatalf("path = %q, want /models/imagen-4.0-generate-001:predict", gotPath)
	}
	if gotAPIKey != sampleKey {
		t.Fatalf("expected x-goog-api-key header")
	}
	paramsMap, _ := gotBody["parameters"].(map[string]any)
	if paramsMap["aspectRatio"] != "3:4" {
		t.Fatalf("aspectRatio = %v, want 3:4", paramsMap["aspectRatio"])
	}
	if res.ProviderID != ProviderIDGemini || res.ToolName != GeminiModelImagen4 || len(res.Assets) != 1 {
		t.Fatalf("unexpected result: %+v", res)
	}

	rc, meta, err := store.Open(ctx, res.Assets[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	defer rc.Close()
	stored, _ := io.ReadAll(rc)
	if !bytes.Equal(stored, pngBytes) || meta.MimeType != "image/png" || meta.ProviderID != ProviderIDGemini {
		t.Fatalf("stored image mismatch: meta=%+v len=%d", meta, len(stored))
	}
}

func TestGeminiProviderVeo31AsyncPollingRedirectAndDownload(t *testing.T) {
	ctx := context.Background()
	const sampleKey = "gemini-test-fixture-veo-02"
	mp4Bytes := []byte{0x00, 0x00, 0x00, 0x18, 'f', 't', 'y', 'p', 'm', 'p', '4', '2', 0, 0, 0, 0, 'm', 'p', '4', '2', 'i', 's', 'o', 'm'}

	// Second host simulating external signed CDN/storage redirect target.
	// Must NOT receive x-goog-api-key!
	var cdnGotKey atomic.Value
	cdnGotKey.Store("")
	cdnSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cdnGotKey.Store(r.Header.Get(geminiAPIKeyHeader))
		w.Header().Set("Content-Type", "video/mp4")
		_, _ = w.Write(mp4Bytes)
	}))
	defer cdnSrv.Close()

	var pollCalls atomic.Int32
	var startPath atomic.Value
	var apiDownloadGotKey atomic.Value
	apiDownloadGotKey.Store("")

	var apiSrv *httptest.Server
	apiSrv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(geminiAPIKeyHeader) != sampleKey {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch {
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, ":predictLongRunning"):
			startPath.Store(r.URL.Path)
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"name": "models/veo-3.1-fast-generate-preview/operations/op-12345",
				"done": false,
			})
		case r.Method == http.MethodGet && r.URL.Path == "/models/veo-3.1-fast-generate-preview/operations/op-12345":
			n := pollCalls.Add(1)
			w.Header().Set("Content-Type", "application/json")
			switch n {
			case 1:
				// Still running
				_ = json.NewEncoder(w).Encode(map[string]any{
					"name": "models/veo-3.1-fast-generate-preview/operations/op-12345",
					"done": false,
				})
			case 2:
				// Transient 503 during poll must be retried transparently
				w.WriteHeader(http.StatusServiceUnavailable)
				_, _ = w.Write([]byte(`{"error":{"code":503,"message":"temporary backend hiccup"}}`))
			default:
				// Completed with Files API URI (which redirects to cdnSrv)
				_ = json.NewEncoder(w).Encode(map[string]any{
					"name": "models/veo-3.1-fast-generate-preview/operations/op-12345",
					"done": true,
					"response": map[string]any{
						"generateVideoResponse": map[string]any{
							"generatedSamples": []map[string]any{
								{
									"video": map[string]any{
										"uri":      apiSrv.URL + "/files/video-123:download?alt=media",
										"mimeType": "video/mp4",
									},
								},
							},
						},
					},
				})
			}
		case r.Method == http.MethodGet && r.URL.Path == "/files/video-123:download":
			apiDownloadGotKey.Store(r.Header.Get(geminiAPIKeyHeader))
			// Redirect to a different host (different port/hostname -> cross-host check)
			// Use 127.0.0.1 vs localhost or inspect host change on redirect:
			// Since both httptest servers are on 127.0.0.1 (different ports), simulate
			// cross-host by redirecting to http://localhost:<cdnPort>/video.mp4.
			cdnURL := strings.Replace(cdnSrv.URL, "127.0.0.1", "localhost", 1) + "/signed-video.mp4"
			http.Redirect(w, r, cdnURL, http.StatusFound)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer apiSrv.Close()

	store, err := NewLocalAssetStore(LocalAssetStoreOptions{Dir: filepath.Join(t.TempDir(), "assets")})
	if err != nil {
		t.Fatal(err)
	}

	p := NewGeminiProvider(GeminiProviderOptions{
		Config: GeminiConfig{
			Enabled:              true,
			BaseURL:              apiSrv.URL,
			UseFastVideo:         true,
			VideoDurationSeconds: 6,
			VideoResolution:      "1080p",
		},
		Store:          store,
		ResolveAPIKey:  func(context.Context) (string, error) { return sampleKey, nil },
		AllowLocalhost: true,
		PollInterval:   5 * time.Millisecond,
		VideoTimeout:   5 * time.Second,
	})

	res, err := p.Generate(ctx, GenerateRequest{
		Capability: CapabilityVideo,
		Prompt:     "Smooth 9:16 vertical drone shot over datacenter",
		Params:     map[string]any{"aspectRatio": "9:16"},
	})
	if err != nil {
		t.Fatalf("Generate(video) failed: %v", err)
	}
	if startPath.Load() != "/models/veo-3.1-fast-generate-preview:predictLongRunning" {
		t.Fatalf("startPath = %v", startPath.Load())
	}
	if pollCalls.Load() != 3 {
		t.Fatalf("pollCalls = %d, want 3", pollCalls.Load())
	}
	if apiDownloadGotKey.Load() != sampleKey {
		t.Fatalf("expected API download endpoint to receive x-goog-api-key")
	}
	if got := cdnGotKey.Load().(string); got != "" {
		t.Fatalf("cross-host CDN redirect MUST strip x-goog-api-key, got %q", got)
	}
	if res.ToolName != GeminiModelVeo31Fast || len(res.Assets) != 1 || res.Assets[0].Kind != CapabilityVideo {
		t.Fatalf("unexpected video result: %+v", res)
	}

	rc, meta, err := store.Open(ctx, res.Assets[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	defer rc.Close()
	stored, _ := io.ReadAll(rc)
	if !bytes.Equal(stored, mp4Bytes) || meta.MimeType != "video/mp4" {
		t.Fatalf("stored video mismatch: meta=%+v", meta)
	}
}

func TestGeminiProviderVeo31TimeoutAndErrorsAndRedaction(t *testing.T) {
	const sampleKey = "gemini-secret-redaction-check-99"

	t.Run("polling timeout", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"name": "models/veo-3.1-generate-preview/operations/op-slow",
				"done": false,
			})
		}))
		defer srv.Close()

		store, _ := NewLocalAssetStore(LocalAssetStoreOptions{Dir: filepath.Join(t.TempDir(), "assets")})
		p := NewGeminiProvider(GeminiProviderOptions{
			Config:         GeminiConfig{Enabled: true, BaseURL: srv.URL},
			Store:          store,
			ResolveAPIKey:  func(context.Context) (string, error) { return sampleKey, nil },
			AllowLocalhost: true,
			PollInterval:   10 * time.Millisecond,
			VideoTimeout:   60 * time.Millisecond,
		})

		_, err := p.Generate(context.Background(), GenerateRequest{Capability: CapabilityVideo, Prompt: "slow clip"})
		if !errors.Is(err, ErrTimeout) {
			t.Fatalf("expected ErrTimeout, got %v", err)
		}
	})

	t.Run("rate limit 429 classified as ErrRateLimited", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Retry-After", "15")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"error":{"code":429,"status":"RESOURCE_EXHAUSTED","message":"Quota exceeded"}}`))
		}))
		defer srv.Close()

		store, _ := NewLocalAssetStore(LocalAssetStoreOptions{Dir: filepath.Join(t.TempDir(), "assets")})
		p := NewGeminiProvider(GeminiProviderOptions{
			Config:         GeminiConfig{Enabled: true, BaseURL: srv.URL},
			Store:          store,
			ResolveAPIKey:  func(context.Context) (string, error) { return sampleKey, nil },
			AllowLocalhost: true,
		})

		_, err := p.Generate(context.Background(), GenerateRequest{Capability: CapabilityImage, Prompt: "rate limit test"})
		if !errors.Is(err, ErrRateLimited) {
			t.Fatalf("expected ErrRateLimited, got %v", err)
		}
	})

	t.Run("401 redacts echoed api key", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":{"code":401,"message":"Invalid key ` + sampleKey + ` in x-goog-api-key: ` + sampleKey + `"}}`))
		}))
		defer srv.Close()

		store, _ := NewLocalAssetStore(LocalAssetStoreOptions{Dir: filepath.Join(t.TempDir(), "assets")})
		p := NewGeminiProvider(GeminiProviderOptions{
			Config:         GeminiConfig{Enabled: true, BaseURL: srv.URL},
			Store:          store,
			ResolveAPIKey:  func(context.Context) (string, error) { return sampleKey, nil },
			AllowLocalhost: true,
		})

		_, err := p.Generate(context.Background(), GenerateRequest{Capability: CapabilityImage, Prompt: "auth test"})
		if !errors.Is(err, ErrProviderAuth) {
			t.Fatalf("expected ErrProviderAuth, got %v", err)
		}
		if strings.Contains(err.Error(), sampleKey) || !strings.Contains(err.Error(), mcpclient.RedactedPlaceholder) {
			t.Fatalf("secret leaked in error: %v", err)
		}

		probe := p.TestConnection(context.Background())
		if probe.OK || strings.Contains(probe.Error, sampleKey) || !strings.Contains(probe.Error, mcpclient.RedactedPlaceholder) {
			t.Fatalf("secret leaked in probe: %+v", probe)
		}
	})

	t.Run("unsafe operation name rejected", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"name": "../../etc/passwd",
				"done": false,
			})
		}))
		defer srv.Close()

		store, _ := NewLocalAssetStore(LocalAssetStoreOptions{Dir: filepath.Join(t.TempDir(), "assets")})
		p := NewGeminiProvider(GeminiProviderOptions{
			Config:         GeminiConfig{Enabled: true, BaseURL: srv.URL},
			Store:          store,
			ResolveAPIKey:  func(context.Context) (string, error) { return sampleKey, nil },
			AllowLocalhost: true,
		})
		if _, err := p.Generate(context.Background(), GenerateRequest{Capability: CapabilityVideo, Prompt: "traversal"}); err == nil {
			t.Fatal("expected error for unsafe operation name")
		}
	})

	t.Run("SSRF blocks localhost when AllowLocalhost is false", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
		}))
		defer srv.Close()

		store, _ := NewLocalAssetStore(LocalAssetStoreOptions{Dir: filepath.Join(t.TempDir(), "assets")})
		p := NewGeminiProvider(GeminiProviderOptions{
			Config:         GeminiConfig{Enabled: true, BaseURL: srv.URL},
			Store:          store,
			ResolveAPIKey:  func(context.Context) (string, error) { return sampleKey, nil },
			AllowLocalhost: false,
		})
		_, err := p.Generate(context.Background(), GenerateRequest{Capability: CapabilityImage, Prompt: "ssrf"})
		if !errors.Is(err, netguard.ErrBlocked) {
			t.Fatalf("expected netguard.ErrBlocked, got %v", err)
		}
	})
}

func TestGeminiProviderTestConnectionSuccessAndMissingKey(t *testing.T) {
	const sampleKey = "gemini-test-fixture-probe-03"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/models" || r.Header.Get(geminiAPIKeyHeader) != sampleKey {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"models": []map[string]any{
				{"name": "models/" + GeminiModelImagen4, "displayName": "Imagen 4"},
				{"name": "models/" + GeminiModelVeo31, "displayName": "Veo 3.1"},
			},
		})
	}))
	defer srv.Close()

	// Missing API key
	noKey := NewGeminiProvider(GeminiProviderOptions{
		Config:         GeminiConfig{Enabled: true, BaseURL: srv.URL},
		ResolveAPIKey:  func(context.Context) (string, error) { return "", nil },
		AllowLocalhost: true,
	})
	if res := noKey.TestConnection(context.Background()); res.OK || !strings.Contains(res.Error, "GEMINI_API_KEY") {
		t.Fatalf("expected missing key error, got %+v", res)
	}

	// Valid API key
	okProv := NewGeminiProvider(GeminiProviderOptions{
		Config:         GeminiConfig{Enabled: true, BaseURL: srv.URL},
		ResolveAPIKey:  func(context.Context) (string, error) { return sampleKey, nil },
		AllowLocalhost: true,
	})
	res := okProv.TestConnection(context.Background())
	if !res.OK || res.ServerInfo == nil || res.ServerInfo.Name != "Google Gemini API" || len(res.Tools) != 2 {
		t.Fatalf("unexpected probe result: %+v", res)
	}

	// Non-JSON 200 OK (e.g. HTML proxy error page) must fail TestConnection!
	htmlSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("<html><body>Captive Portal</body></html>"))
	}))
	defer htmlSrv.Close()
	badJSONProv := NewGeminiProvider(GeminiProviderOptions{
		Config:         GeminiConfig{Enabled: true, BaseURL: htmlSrv.URL},
		ResolveAPIKey:  func(context.Context) (string, error) { return sampleKey, nil },
		AllowLocalhost: true,
	})
	if badRes := badJSONProv.TestConnection(context.Background()); badRes.OK || badRes.Error == "" {
		t.Fatalf("expected non-JSON 200 OK to fail probe, got %+v", badRes)
	}
}

func TestGeminiProviderHardeningRedirectsContentTypeAndSafetyFilter(t *testing.T) {
	ctx := context.Background()
	const sampleKey = "gemini-hardening-secret-key-88"
	mp4Bytes := []byte{0x00, 0x00, 0x00, 0x18, 'f', 't', 'y', 'p', 'm', 'p', '4', '2', 0, 0, 0, 0, 'm', 'p', '4', '2', 'i', 's', 'o', 'm'}

	t.Run("2-hop redirect on same host different port strips x-goog-api-key on every hop", func(t *testing.T) {
		var step1Key, step2Key atomic.Value
		step1Key.Store("")
		step2Key.Store("")

		var cdnSrv *httptest.Server
		cdnSrv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/step1":
				step1Key.Store(r.Header.Get(geminiAPIKeyHeader))
				// Second hop stays on the same CDN host/port!
				// Must STILL strip x-goog-api-key (which net/http copies from via[0]).
				http.Redirect(w, r, cdnSrv.URL+"/step2", http.StatusFound)
			case "/step2":
				step2Key.Store(r.Header.Get(geminiAPIKeyHeader))
				w.Header().Set("Content-Type", "video/mp4")
				_, _ = w.Write(mp4Bytes)
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		defer cdnSrv.Close()

		var apiSrv *httptest.Server
		apiSrv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get(geminiAPIKeyHeader) != sampleKey {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			switch {
			case r.Method == http.MethodPost:
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]any{
					"name": "models/veo-3.1-generate-preview/operations/op-2hop",
					"done": true,
					"response": map[string]any{
						"generateVideoResponse": map[string]any{
							"generatedSamples": []map[string]any{
								{"video": map[string]any{"uri": apiSrv.URL + "/files/v1:download", "mimeType": "video/mp4"}},
							},
						},
					},
				})
			case r.URL.Path == "/files/v1:download":
				// Same hostname (127.0.0.1), different port -> cross-origin!
				http.Redirect(w, r, cdnSrv.URL+"/step1", http.StatusFound)
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		defer apiSrv.Close()

		store, err := NewLocalAssetStore(LocalAssetStoreOptions{Dir: filepath.Join(t.TempDir(), "assets")})
		if err != nil {
			t.Fatal(err)
		}
		p := NewGeminiProvider(GeminiProviderOptions{
			Config:         GeminiConfig{Enabled: true, BaseURL: apiSrv.URL},
			Store:          store,
			ResolveAPIKey:  func(context.Context) (string, error) { return sampleKey, nil },
			AllowLocalhost: true,
		})
		res, err := p.Generate(ctx, GenerateRequest{Capability: CapabilityVideo, Prompt: "two-hop test"})
		if err != nil || len(res.Assets) != 1 {
			t.Fatalf("expected video download to succeed, got res=%+v err=%v", res, err)
		}
		if got := step1Key.Load().(string); got != "" {
			t.Fatalf("hop 1 leaked x-goog-api-key: %q", got)
		}
		if got := step2Key.Load().(string); got != "" {
			t.Fatalf("hop 2 leaked x-goog-api-key: %q", got)
		}
	})

	t.Run("scheme downgrade and non-http redirect policy", func(t *testing.T) {
		origReq, _ := http.NewRequest(http.MethodGet, "https://generativelanguage.googleapis.com/files/v1", nil)
		origReq.Header.Set(geminiAPIKeyHeader, sampleKey)
		origReq.Header.Set("Authorization", "Bearer "+sampleKey)

		downReq, _ := http.NewRequest(http.MethodGet, "http://generativelanguage.googleapis.com/files/v1", nil)
		downReq.Header.Set(geminiAPIKeyHeader, sampleKey)
		downReq.Header.Set("Authorization", "Bearer "+sampleKey)
		if err := stripCredsOnCrossOriginRedirect(downReq, []*http.Request{origReq}); err != nil {
			t.Fatalf("unexpected error on downgrade check: %v", err)
		}
		if downReq.Header.Get(geminiAPIKeyHeader) != "" || downReq.Header.Get("Authorization") != "" {
			t.Fatalf("scheme downgrade MUST strip credentials, got headers=%v", downReq.Header)
		}

		fileReq, _ := http.NewRequest(http.MethodGet, "file:///etc/passwd", nil)
		if err := stripCredsOnCrossOriginRedirect(fileReq, []*http.Request{origReq}); err == nil {
			t.Fatal("expected non-http(s) redirect scheme to be rejected")
		}
	})

	t.Run("non-video content-type on download is rejected", func(t *testing.T) {
		var srv *httptest.Server
		srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodPost {
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]any{
					"name": "models/veo-3.1-generate-preview/operations/op-html",
					"done": true,
					"response": map[string]any{
						"generateVideoResponse": map[string]any{
							"generatedSamples": []map[string]any{
								{"video": map[string]any{"uri": srv.URL + "/files/bad", "mimeType": "video/mp4"}},
							},
						},
					},
				})
				return
			}
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte("<html>error</html>"))
		}))
		defer srv.Close()

		store, _ := NewLocalAssetStore(LocalAssetStoreOptions{Dir: filepath.Join(t.TempDir(), "assets")})
		p := NewGeminiProvider(GeminiProviderOptions{
			Config:         GeminiConfig{Enabled: true, BaseURL: srv.URL},
			Store:          store,
			ResolveAPIKey:  func(context.Context) (string, error) { return sampleKey, nil },
			AllowLocalhost: true,
		})
		_, err := p.Generate(ctx, GenerateRequest{Capability: CapabilityVideo, Prompt: "bad ct"})
		var perr *ProviderError
		if !errors.As(err, &perr) || perr.Code != "invalid_response" {
			t.Fatalf("expected invalid_response ProviderError, got %v", err)
		}
	})

	t.Run("Veo safety filter reasons surfaced as content_filtered", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"name": "models/veo-3.1-generate-preview/operations/op-rai",
				"done": true,
				"response": map[string]any{
					"generateVideoResponse": map[string]any{
						"raiMediaFilteredCount":   1,
						"raiMediaFilteredReasons": []string{"Safety policy violation"},
					},
				},
			})
		}))
		defer srv.Close()

		store, _ := NewLocalAssetStore(LocalAssetStoreOptions{Dir: filepath.Join(t.TempDir(), "assets")})
		p := NewGeminiProvider(GeminiProviderOptions{
			Config:         GeminiConfig{Enabled: true, BaseURL: srv.URL},
			Store:          store,
			ResolveAPIKey:  func(context.Context) (string, error) { return sampleKey, nil },
			AllowLocalhost: true,
		})
		_, err := p.Generate(ctx, GenerateRequest{Capability: CapabilityVideo, Prompt: "filtered"})
		var perr *ProviderError
		if !errors.As(err, &perr) || perr.Code != "content_filtered" || perr.Retryable || !strings.Contains(perr.Message, "Safety policy violation") {
			t.Fatalf("expected non-retryable content_filtered error, got %v", err)
		}
	})

	t.Run("dot operation name segments rejected", func(t *testing.T) {
		for _, bad := range []string{".", "models/./operations/1", "models/../operations/1", "/operations/1"} {
			if isSafeOperationName(bad) {
				t.Errorf("isSafeOperationName(%q) = true, want false", bad)
			}
		}
		if !isSafeOperationName("models/veo-3.1-generate-preview/operations/abc-123") {
			t.Error("valid operation name rejected")
		}
		if ValidateGeminiModel("imagen..bad") {
			t.Error("expected double-dot model ID to be rejected")
		}
	})

	t.Run("3-hop cross-origin bounce-back still strips credentials", func(t *testing.T) {
		r0, _ := http.NewRequest(http.MethodGet, "https://generativelanguage.googleapis.com/files/a", nil)
		r1, _ := http.NewRequest(http.MethodGet, "https://evil.example/bounce", nil)
		r2, _ := http.NewRequest(http.MethodGet, "https://generativelanguage.googleapis.com/files/b", nil)
		r3, _ := http.NewRequest(http.MethodGet, "https://generativelanguage.googleapis.com/files/c", nil)
		r3.Header.Set(geminiAPIKeyHeader, sampleKey)
		r3.Header.Set("Authorization", "Bearer "+sampleKey)

		if err := stripCredsOnCrossOriginRedirect(r3, []*http.Request{r0, r1, r2}); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if r3.Header.Get(geminiAPIKeyHeader) != "" || r3.Header.Get("Authorization") != "" {
			t.Fatalf("3-hop bounce-back leaked credentials: %v", r3.Header)
		}
	})

	t.Run("TestConnection rejects null and unrelated JSON objects", func(t *testing.T) {
		for _, body := range []string{`null`, `{"ok":true}`, `[]`} {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(body))
			}))
			p := NewGeminiProvider(GeminiProviderOptions{
				Config:         GeminiConfig{Enabled: true, BaseURL: srv.URL},
				ResolveAPIKey:  func(context.Context) (string, error) { return sampleKey, nil },
				AllowLocalhost: true,
			})
			res := p.TestConnection(ctx)
			srv.Close()
			if res.OK {
				t.Fatalf("expected TestConnection to reject body %s, got %+v", body, res)
			}
		}
	})

	t.Run("Imagen 4 RAI filter surfaced as content_filtered", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"predictions": []map[string]any{
					{"raiFilteredReason": "Blocked policy (" + sampleKey + ")"},
				},
			})
		}))
		defer srv.Close()

		store, _ := NewLocalAssetStore(LocalAssetStoreOptions{Dir: filepath.Join(t.TempDir(), "assets")})
		p := NewGeminiProvider(GeminiProviderOptions{
			Config:         GeminiConfig{Enabled: true, BaseURL: srv.URL},
			Store:          store,
			ResolveAPIKey:  func(context.Context) (string, error) { return sampleKey, nil },
			AllowLocalhost: true,
		})
		_, err := p.Generate(ctx, GenerateRequest{Capability: CapabilityImage, Prompt: "filtered image"})
		var perr *ProviderError
		if !errors.As(err, &perr) || perr.Code != "content_filtered" || perr.Retryable || strings.Contains(perr.Message, sampleKey) {
			t.Fatalf("expected redacted non-retryable content_filtered error, got %v", err)
		}
	})

	t.Run("Veo download rejects HTML masquerading as octet-stream and empty bodies", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			body string
		}{
			{"html as octet-stream", "<!doctype html><html><body>Error</body></html>"},
			{"empty body", ""},
		} {
			t.Run(tc.name, func(t *testing.T) {
				var srv *httptest.Server
				srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.Method == http.MethodPost {
						w.Header().Set("Content-Type", "application/json")
						_ = json.NewEncoder(w).Encode(map[string]any{
							"name": "models/veo-3.1-generate-preview/operations/op-dl",
							"done": true,
							"response": map[string]any{
								"generateVideoResponse": map[string]any{
									"generatedSamples": []map[string]any{
										{"video": map[string]any{"uri": srv.URL + "/files/bad", "mimeType": "video/mp4"}},
									},
								},
							},
						})
						return
					}
					w.Header().Set("Content-Type", "application/octet-stream")
					_, _ = w.Write([]byte(tc.body))
				}))
				defer srv.Close()

				store, _ := NewLocalAssetStore(LocalAssetStoreOptions{Dir: filepath.Join(t.TempDir(), "assets")})
				p := NewGeminiProvider(GeminiProviderOptions{
					Config:         GeminiConfig{Enabled: true, BaseURL: srv.URL},
					Store:          store,
					ResolveAPIKey:  func(context.Context) (string, error) { return sampleKey, nil },
					AllowLocalhost: true,
				})
				_, err := p.Generate(ctx, GenerateRequest{Capability: CapabilityVideo, Prompt: "dl check"})
				var perr *ProviderError
				if !errors.As(err, &perr) || perr.Code != "invalid_response" {
					t.Fatalf("expected invalid_response error for %s, got %v", tc.name, err)
				}
			})
		}
	})

	t.Run("immediate LRO error in start response classified before op name check", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"done": false,
				"error": map[string]any{
					"code":    8,
					"status":  "RESOURCE_EXHAUSTED",
					"message": "Veo quota exhausted for key " + sampleKey,
				},
			})
		}))
		defer srv.Close()

		store, _ := NewLocalAssetStore(LocalAssetStoreOptions{Dir: filepath.Join(t.TempDir(), "assets")})
		p := NewGeminiProvider(GeminiProviderOptions{
			Config:         GeminiConfig{Enabled: true, BaseURL: srv.URL},
			Store:          store,
			ResolveAPIKey:  func(context.Context) (string, error) { return sampleKey, nil },
			AllowLocalhost: true,
		})
		_, err := p.Generate(ctx, GenerateRequest{Capability: CapabilityVideo, Prompt: "immediate lro error"})
		if !errors.Is(err, ErrRateLimited) {
			t.Fatalf("expected ErrRateLimited for immediate LRO RESOURCE_EXHAUSTED, got %v", err)
		}
		if strings.Contains(err.Error(), sampleKey) {
			t.Fatalf("secret leaked in immediate LRO error: %v", err)
		}
	})
}
