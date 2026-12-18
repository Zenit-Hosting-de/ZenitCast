package provider

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestOpenArtImageVideoAndErrors(t *testing.T) {
	const apiKey = "oa-secret-key-999999"
	var pollCount atomic.Int32
	var sawI2V atomic.Bool

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/v1/") && r.Header.Get("Authorization") != "Bearer "+apiKey {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":"bad key ` + apiKey + `"}`))
			return
		}
		switch r.URL.Path {
		case "/v1/images/generations":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			switch body["prompt"] {
			case "rate-limit":
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = w.Write([]byte(`{"error":"slow down ` + apiKey + `"}`))
			case "html":
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]any{"url": srv.URL + "/bad.html"})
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
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "job-1", "status": "completed", "video_url": srv.URL + "/vid.mp4"})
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

	// Happy path image
	img, err := p.GenerateImage(context.Background(), ImageRequest{Prompt: "sunset", AspectRatio: "16:9"})
	if err != nil || img.MIMEType != "image/png" || img.Extension != ".png" || img.CostHint != "openart:flux-1.1-pro" {
		t.Fatalf("GenerateImage failed: %+v err=%v", img, err)
	}

	// Async polling I2V video
	vid, err := p.GenerateVideo(context.Background(), VideoRequest{
		Prompt:          "animate",
		SourceImage:     testPNG,
		DurationSeconds: 4,
	})
	if err != nil || vid.MIMEType != "video/mp4" || !sawI2V.Load() || pollCount.Load() < 2 || vid.CostHint != "openart:kling-1.6" {
		t.Fatalf("GenerateVideo I2V failed: %+v err=%v i2v=%t polls=%d", vid, err, sawI2V.Load(), pollCount.Load())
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
