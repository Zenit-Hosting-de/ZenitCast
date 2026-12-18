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

func TestGeminiImagenVeoAndRedaction(t *testing.T) {
	const apiKey = "AIzaSySecretGeminiKey123456"
	var polls atomic.Int32
	var dlSawKey atomic.Bool
	var veoSawImage atomic.Bool

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("x-goog-api-key") != apiKey {
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"error":{"message":"invalid key ` + apiKey + `"}}`))
			return
		}
		if r.URL.Query().Get("key") != "" {
			t.Errorf("API key must never be sent as query parameter")
		}
		switch {
		case strings.HasSuffix(r.URL.Path, "imagen-3.0-generate-002:predict"):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"predictions": []map[string]any{
					{"bytesBase64Encoded": base64.StdEncoding.EncodeToString(testPNG), "mimeType": "image/png"},
				},
			})
		case strings.HasSuffix(r.URL.Path, "gemini-2.5-flash-image:generateContent"):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"candidates": []map[string]any{
					{"content": map[string]any{"parts": []map[string]any{
						{"inlineData": map[string]any{"mimeType": "image/png", "data": base64.StdEncoding.EncodeToString(testPNG)}},
					}}},
				},
			})
		case strings.HasSuffix(r.URL.Path, "veo-2.0-generate-001:predictLongRunning"):
			var body struct {
				Instances []map[string]any `json:"instances"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			if len(body.Instances) > 0 && body.Instances[0]["image"] != nil {
				veoSawImage.Store(true)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"name": "operations/op-123", "done": false})
		case r.URL.Path == "/v1beta/operations/op-123":
			if polls.Add(1) < 2 {
				_ = json.NewEncoder(w).Encode(map[string]any{"name": "operations/op-123", "done": false})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"name": "operations/op-123",
				"done": true,
				"response": map[string]any{
					"generateVideoResponse": map[string]any{
						"generatedSamples": []map[string]any{
							{"video": map[string]any{"uri": srv.URL + "/files/video.mp4"}},
						},
					},
				},
			})
		case r.URL.Path == "/files/video.mp4":
			dlSawKey.Store(true)
			w.Header().Set("Content-Type", "video/mp4")
			_, _ = w.Write(testMP4)
		default:
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"error":{"message":"quota hit ` + apiKey + `"}}`))
		}
	}))
	defer srv.Close()

	p := NewGemini(ProviderConfig{BaseURL: srv.URL + "/v1beta", APIKey: apiKey},
		WithHTTPClient(srv.Client()),
		WithPollConfig(fastPoll()))

	// Imagen
	img, err := p.GenerateImage(context.Background(), ImageRequest{Prompt: "mountain"})
	if err != nil || img.MIMEType != "image/png" || img.CostHint != "gemini:imagen-3.0-generate-002" {
		t.Fatalf("Imagen failed: %+v err=%v", img, err)
	}

	// Gemini native image
	gImg, err := p.GenerateImage(context.Background(), ImageRequest{Prompt: "lake", Model: "gemini-2.5-flash-image"})
	if err != nil || gImg.MIMEType != "image/png" || gImg.CostHint != "gemini:gemini-2.5-flash-image" {
		t.Fatalf("Gemini generateContent image failed: %+v err=%v", gImg, err)
	}

	// Veo I2V async polling + guarded download with x-goog-api-key header
	vid, err := p.GenerateVideo(context.Background(), VideoRequest{Prompt: "waves", SourceImage: testPNG, DurationSeconds: 6})
	if err != nil || vid.MIMEType != "video/mp4" || !veoSawImage.Load() || !dlSawKey.Load() || vid.CostHint != "gemini:veo-2.0-generate-001" {
		t.Fatalf("Veo failed: %+v err=%v i2v=%t dlKey=%t", vid, err, veoSawImage.Load(), dlSawKey.Load())
	}

	// 429 + redaction
	_, err = p.GenerateImage(context.Background(), ImageRequest{Prompt: "x", Model: "imagen-unknown"})
	if !errors.Is(err, ErrRateLimited) || strings.Contains(err.Error(), apiKey) {
		t.Fatalf("expected redacted ErrRateLimited, got: %v", err)
	}
}
