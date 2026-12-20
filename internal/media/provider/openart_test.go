package provider

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

func TestOpenArtCapabilities(t *testing.T) {
	caps := NewOpenArt(ProviderConfig{}).Capabilities()
	wantImg := []string{"flux-3-pro", "kling-image-4.0", "nano-banana-3"}
	if !slices.Equal(caps.Models[KindImage], wantImg) {
		t.Fatalf("image models = %v, want %v", caps.Models[KindImage], wantImg)
	}
	wantVid := []string{"kling-4.5-preview", "kling-4.0", "flux-3.1-video", "seedance-2.6"}
	if !slices.Equal(caps.Models[KindVideo], wantVid) {
		t.Fatalf("video models = %v, want %v", caps.Models[KindVideo], wantVid)
	}
}

func TestOpenArtImageVideoAndErrors(t *testing.T) {
	const apiKey = "oa-secret-key-999999"
	var pollCount atomic.Int32
	var sawI2V atomic.Bool
	var mu sync.Mutex
	var lastImgBody, lastVidBody map[string]any

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/v1/") && r.Header.Get("Authorization") != "Bearer "+apiKey {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":"bad key ` + apiKey + `"}`))
			return
		}
		switch r.URL.Path {
		case "/v1/images/generations":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			mu.Lock()
			lastImgBody = body
			mu.Unlock()
			prompt, _ := body["prompt"].(string)
			switch {
			case strings.Contains(prompt, "rate-limit"):
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = w.Write([]byte(`{"error":"slow down ` + apiKey + `"}`))
			case strings.Contains(prompt, "html"):
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]any{"url": "http://" + r.Host + "/bad.html"})
			default:
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]any{
					"data": []map[string]any{{"b64_json": base64.StdEncoding.EncodeToString(testPNG)}},
				})
			}
		case "/bad.html":
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte("<html>error</html>"))
		case "/v1/videos/generations":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			mu.Lock()
			lastVidBody = body
			mu.Unlock()
			if s, ok := body["image_url"].(string); ok && strings.HasPrefix(s, "data:image/png;base64,") {
				sawI2V.Store(true)
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "job-1", "status": "queued"})
		case "/v1/videos/generations/job-1":
			if pollCount.Add(1) < 2 {
				_ = json.NewEncoder(w).Encode(map[string]any{"id": "job-1", "status": "processing"})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "job-1", "status": "completed", "video_url": "http://" + r.Host + "/vid.mp4"})
		case "/vid.mp4":
			w.Header().Set("Content-Type", "video/mp4")
			_, _ = w.Write(testMP4)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	p := NewOpenArt(ProviderConfig{BaseURL: srv.URL + "/v1", APIKey: apiKey},
		WithHTTPClient(srv.Client()),
		WithPollConfig(fastPoll()))

	// Happy path image (default flux-3-pro + stripped internal params)
	img, err := p.GenerateImage(context.Background(), ImageRequest{
		Prompt:      "sunset",
		AspectRatio: "16:9",
		Params:      map[string]any{"visualPreset": "photorealistic", "reelMode": true},
	})
	if err != nil || img.MIMEType != "image/png" || img.Extension != ".png" || img.CostHint != "openart:flux-3-pro" {
		t.Fatalf("GenerateImage failed: %+v err=%v", img, err)
	}
	mu.Lock()
	imgSnap := lastImgBody
	mu.Unlock()
	if _, ok := imgSnap["visualPreset"]; ok {
		t.Fatalf("visualPreset leaked to OpenArt image payload: %+v", imgSnap)
	}
	if _, ok := imgSnap["reelMode"]; ok {
		t.Fatalf("reelMode leaked to OpenArt image payload: %+v", imgSnap)
	}

	// Legacy flux-1.1-pro upgrades to flux-3-pro
	imgLeg, err := p.GenerateImage(context.Background(), ImageRequest{Prompt: "forest", Model: "flux-1.1-pro"})
	if err != nil || imgLeg.Model != "flux-3-pro" || imgLeg.CostHint != "openart:flux-3-pro" {
		t.Fatalf("legacy OpenArt image upgrade failed: %+v err=%v", imgLeg, err)
	}

	// Async polling I2V video (legacy kling-1.6 upgrades to kling-4.5-preview + stripped internal params)
	vid, err := p.GenerateVideo(context.Background(), VideoRequest{
		Prompt:          "animate",
		Model:           "kling-1.6",
		SourceImage:     testPNG,
		DurationSeconds: 4,
		Params:          map[string]any{"visualPreset": "editorial", "reelMode": true},
	})
	if err != nil || vid.MIMEType != "video/mp4" || !sawI2V.Load() || pollCount.Load() < 2 || vid.CostHint != "openart:kling-4.5-preview" {
		t.Fatalf("GenerateVideo I2V failed: %+v err=%v i2v=%t polls=%d", vid, err, sawI2V.Load(), pollCount.Load())
	}
	mu.Lock()
	vidSnap := lastVidBody
	mu.Unlock()
	if vidSnap["model"] != "kling-4.5-preview" {
		t.Fatalf("expected upgraded OpenArt video model kling-4.5-preview, got %+v", vidSnap["model"])
	}
	if _, ok := vidSnap["visualPreset"]; ok {
		t.Fatalf("visualPreset leaked to OpenArt video payload: %+v", vidSnap)
	}
	if _, ok := vidSnap["reelMode"]; ok {
		t.Fatalf("reelMode leaked to OpenArt video payload: %+v", vidSnap)
	}

	// 429 rate limit + key redaction
	_, err = p.GenerateImage(context.Background(), ImageRequest{Prompt: "rate-limit"})
	if !errors.Is(err, ErrRateLimited) || strings.Contains(err.Error(), apiKey) {
		t.Fatalf("expected redacted ErrRateLimited, got: %v", err)
	}

	// HTML error page rejected by magic-byte check
	_, err = p.GenerateImage(context.Background(), ImageRequest{Prompt: "html"})
	if !errors.Is(err, ErrInvalidResponse) {
		t.Fatalf("expected ErrInvalidResponse for HTML payload, got: %v", err)
	}

	// Context cancellation
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = p.GenerateImage(ctx, ImageRequest{Prompt: "cancel"})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got: %v", err)
	}
}

func TestOpenArtObjectErrorAndTaskIDEscaping(t *testing.T) {
	var lastEscaped atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"status":"pending","task_id":"task/42"}`))
			return
		}
		lastEscaped.Store(r.URL.EscapedPath())
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"failed","error":{"message":"openart object error"}}`))
	}))
	defer srv.Close()

	p := NewOpenArt(ProviderConfig{BaseURL: srv.URL, APIKey: "oa-key"},
		WithHTTPClient(srv.Client()), WithPollConfig(fastPoll()))
	_, err := p.GenerateImage(context.Background(), ImageRequest{Prompt: "x"})
	if err == nil || !strings.Contains(err.Error(), "openart object error") {
		t.Fatalf("expected object error message, got %v", err)
	}
	if got, _ := lastEscaped.Load().(string); !strings.HasSuffix(got, "/task%2F42") {
		t.Fatalf("expected escaped taskID in path, got %q", got)
	}
}
