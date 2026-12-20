package provider

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestGeminiCapabilitiesAndDisplayName(t *testing.T) {
	p := NewGemini(ProviderConfig{})
	if got := p.DisplayName(); got != "Google Flow (Nano Banana & Veo)" {
		t.Fatalf("DisplayName() = %q, want %q", got, "Google Flow (Nano Banana & Veo)")
	}
	caps := p.Capabilities()
	wantImg := []string{"gemini-nano-banana-3", "gemini-3-pro-image", "gemini-3.1-flash-image", "gemini-nano-banana-2.1"}
	if !slices.Equal(caps.Models[KindImage], wantImg) {
		t.Fatalf("image models = %v, want %v", caps.Models[KindImage], wantImg)
	}
	wantVid := []string{"veo-3.1-generate-preview", "veo-3.1-fast-generate-preview", "veo-3.1-lite-generate-preview", "gemini-omni-1.2-flash"}
	if !slices.Equal(caps.Models[KindVideo], wantVid) {
		t.Fatalf("video models = %v, want %v", caps.Models[KindVideo], wantVid)
	}
	wantAR := []string{"9:16", "4:5", "1:1", "16:9", "4:3", "3:4"}
	if !slices.Equal(caps.AspectRatios, wantAR) {
		t.Fatalf("aspect ratios = %v, want %v", caps.AspectRatios, wantAR)
	}
}

func TestGeminiImagenVeoAndRedaction(t *testing.T) {
	const apiKey = "AIzaSySecretGeminiKey123456"
	var polls atomic.Int32
	var dlSawKey atomic.Bool
	var veoSawImage atomic.Bool

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("x-goog-api-key") != apiKey {
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"error":{"message":"invalid key ` + apiKey + `"}}`))
			return
		}
		if r.URL.Query().Get("key") != "" {
			t.Errorf("API key must never be sent as query parameter")
		}
		switch {
		case strings.HasSuffix(r.URL.Path, "gemini-nano-banana-3:generateContent"):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"candidates": []map[string]any{
					{"content": map[string]any{"parts": []map[string]any{
						{"inlineData": map[string]any{"mimeType": "image/png", "data": base64.StdEncoding.EncodeToString(testPNG)}},
					}}},
				},
			})
		case strings.HasSuffix(r.URL.Path, "veo-3.1-generate-preview:predictLongRunning"):
			var body struct {
				Instances  []map[string]any `json:"instances"`
				Parameters map[string]any   `json:"parameters"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			if len(body.Instances) > 0 && body.Instances[0]["image"] != nil {
				veoSawImage.Store(true)
			}
			if _, ok := body.Parameters["visualPreset"]; ok {
				t.Errorf("internal visualPreset leaked to Veo parameters: %+v", body.Parameters)
			}
			if _, ok := body.Parameters["reelMode"]; ok {
				t.Errorf("internal reelMode leaked to Veo parameters: %+v", body.Parameters)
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
							{"video": map[string]any{"uri": "http://" + r.Host + "/files/video.mp4"}},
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

	// Default image uses gemini-nano-banana-3
	img, err := p.GenerateImage(context.Background(), ImageRequest{Prompt: "mountain"})
	if err != nil || img.MIMEType != "image/png" || img.CostHint != "gemini:gemini-nano-banana-3" {
		t.Fatalf("Default Nano Banana image failed: %+v err=%v", img, err)
	}

	// Legacy imagen-3.0-generate-002 auto-upgrades to gemini-nano-banana-3
	upImg, err := p.GenerateImage(context.Background(), ImageRequest{Prompt: "lake", Model: "imagen-3.0-generate-002"})
	if err != nil || upImg.MIMEType != "image/png" || upImg.Model != "gemini-nano-banana-3" || upImg.CostHint != "gemini:gemini-nano-banana-3" {
		t.Fatalf("Legacy Imagen upgrade failed: %+v err=%v", upImg, err)
	}

	// Legacy veo-2.0-generate-001 auto-upgrades to veo-3.1-generate-preview + strips internal params
	vid, err := p.GenerateVideo(context.Background(), VideoRequest{
		Prompt:          "waves",
		Model:           "veo-2.0-generate-001",
		SourceImage:     testPNG,
		DurationSeconds: 6,
		Params:          map[string]any{"visualPreset": "photorealistic", "reelMode": true},
	})
	if err != nil || vid.MIMEType != "video/mp4" || !veoSawImage.Load() || !dlSawKey.Load() || vid.CostHint != "gemini:veo-3.1-generate-preview" {
		t.Fatalf("Veo failed: %+v err=%v i2v=%t dlKey=%t", vid, err, veoSawImage.Load(), dlSawKey.Load())
	}

	// 429 + redaction on custom non-gemini :predict model
	_, err = p.GenerateImage(context.Background(), ImageRequest{
		Prompt: "x",
		Model:  "imagen-unknown",
		Params: map[string]any{"visualPreset": "editorial", "reelMode": true},
	})
	if !errors.Is(err, ErrRateLimited) || strings.Contains(err.Error(), apiKey) {
		t.Fatalf("expected redacted ErrRateLimited, got: %v", err)
	}
}

func TestGeminiAuthPrecedenceAndUnconfigured(t *testing.T) {
	// Neither AccessToken nor APIKey -> ErrNotConfigured
	unconfigured := NewGemini(ProviderConfig{})
	if _, err := unconfigured.GenerateImage(context.Background(), ImageRequest{Prompt: "x"}); !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("expected ErrNotConfigured when unconfigured, got: %v", err)
	}
	if _, err := unconfigured.GenerateVideo(context.Background(), VideoRequest{Prompt: "x"}); !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("expected ErrNotConfigured for video when unconfigured, got: %v", err)
	}

	// Both set -> prefer OAuth Bearer token over API key and redact token on errors.
	const (
		bearer = "ya29.oauth-bearer-secret-999"
		apiKey = "AIzaSyFallbackKeyShouldNotBeUsed"
	)
	var mu sync.Mutex
	var sawAuth, sawAPIKey, sawUserProject string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		sawAuth = r.Header.Get("Authorization")
		sawAPIKey = r.Header.Get("x-goog-api-key")
		sawUserProject = r.Header.Get("x-goog-user-project")
		mu.Unlock()
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":{"message":"rejected ` + bearer + `"}}`))
	}))
	defer srv.Close()

	p := NewGemini(ProviderConfig{
		BaseURL:      srv.URL,
		AccessToken:  bearer,
		APIKey:       apiKey,
		GCPProjectID: "my-gcp-project",
	}, WithHTTPClient(srv.Client()))

	_, err := p.GenerateImage(context.Background(), ImageRequest{Prompt: "test", Model: "gemini-3.1-flash-image"})
	if err == nil {
		t.Fatal("expected error from 401")
	}
	mu.Lock()
	gotAuth, gotAPIKey, gotUserProject := sawAuth, sawAPIKey, sawUserProject
	mu.Unlock()
	if gotAuth != "Bearer "+bearer {
		t.Fatalf("expected Authorization Bearer header, got %q", gotAuth)
	}
	if gotAPIKey != "" {
		t.Fatalf("expected x-goog-api-key to be omitted when AccessToken is set, got %q", gotAPIKey)
	}
	if gotUserProject != "my-gcp-project" {
		t.Fatalf("expected x-goog-user-project=my-gcp-project, got %q", gotUserProject)
	}
	if strings.Contains(err.Error(), bearer) {
		t.Fatalf("expected AccessToken redacted from error, got: %v", err)
	}
}

func TestGeminiNanoBananaImageConfigAndReferenceImage(t *testing.T) {
	var mu sync.Mutex
	var gotBody struct {
		Contents []struct {
			Role  string           `json:"role"`
			Parts []map[string]any `json:"parts"`
		} `json:"contents"`
		GenerationConfig struct {
			ResponseModalities []string       `json:"responseModalities"`
			ImageConfig        map[string]any `json:"imageConfig"`
		} `json:"generationConfig"`
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1beta/models/gemini-3-pro-image:generateContent" {
			t.Errorf("unexpected path: %s", r.URL.Path)
		}
		var decoded struct {
			Contents []struct {
				Role  string           `json:"role"`
				Parts []map[string]any `json:"parts"`
			} `json:"contents"`
			GenerationConfig struct {
				ResponseModalities []string       `json:"responseModalities"`
				ImageConfig        map[string]any `json:"imageConfig"`
			} `json:"generationConfig"`
		}
		if err := json.NewDecoder(r.Body).Decode(&decoded); err != nil {
			http.Error(w, "decode body: "+err.Error(), http.StatusBadRequest)
			return
		}
		mu.Lock()
		gotBody = decoded
		mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{
			"candidates": []map[string]any{
				{"content": map[string]any{"parts": []map[string]any{
					{"inlineData": map[string]any{"mimeType": "image/png", "data": base64.StdEncoding.EncodeToString(testPNG)}},
				}}},
			},
		})
	}))
	defer srv.Close()

	p := NewGemini(ProviderConfig{BaseURL: srv.URL, APIKey: "k"}, WithHTTPClient(srv.Client()))
	out, err := p.GenerateImage(context.Background(), ImageRequest{
		Prompt:         "sunset cabin",
		NegativePrompt: "blurry",
		Model:          "gemini-3-pro-image",
		AspectRatio:    "16:9",
		SourceImage:    testPNG,
		Params:         map[string]any{"visualPreset": "photorealistic", "reelMode": true},
	})
	if err != nil {
		t.Fatalf("GenerateImage error: %v", err)
	}
	if out.MIMEType != "image/png" || out.Model != "gemini-3-pro-image" {
		t.Fatalf("unexpected output: %+v", out)
	}
	mu.Lock()
	bodySnap := gotBody
	mu.Unlock()
	if len(bodySnap.Contents) != 1 || bodySnap.Contents[0].Role != "user" {
		t.Fatalf("unexpected contents: %+v", bodySnap.Contents)
	}
	if len(bodySnap.Contents[0].Parts) != 2 {
		t.Fatalf("expected 2 parts (inlineData + text), got %d", len(bodySnap.Contents[0].Parts))
	}
	inlineData, ok := bodySnap.Contents[0].Parts[0]["inlineData"].(map[string]any)
	if !ok || inlineData["mimeType"] != "image/png" || inlineData["data"] != base64.StdEncoding.EncodeToString(testPNG) {
		t.Fatalf("expected reference image inlineData as first part, got %+v", bodySnap.Contents[0].Parts[0])
	}
	textPart, _ := bodySnap.Contents[0].Parts[1]["text"].(string)
	if !strings.Contains(textPart, "sunset cabin") || !strings.Contains(textPart, "Avoid: blurry") {
		t.Fatalf("unexpected text part: %q", textPart)
	}
	if bodySnap.GenerationConfig.ImageConfig["aspectRatio"] != "16:9" {
		t.Fatalf("expected imageConfig.aspectRatio=16:9, got %+v", bodySnap.GenerationConfig.ImageConfig)
	}
}

func TestGeminiVeo31DefaultAndGenerateAudio(t *testing.T) {
	var mu sync.Mutex
	var sawPath string
	var gotBody struct {
		Instances  []map[string]any `json:"instances"`
		Parameters map[string]any   `json:"parameters"`
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var decoded struct {
			Instances  []map[string]any `json:"instances"`
			Parameters map[string]any   `json:"parameters"`
		}
		if err := json.NewDecoder(r.Body).Decode(&decoded); err != nil {
			http.Error(w, "decode body: "+err.Error(), http.StatusBadRequest)
			return
		}
		mu.Lock()
		sawPath = r.URL.Path
		gotBody = decoded
		mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{
			"name": "operations/veo31-op",
			"done": true,
			"response": map[string]any{
				"generateVideoResponse": map[string]any{
					"generatedVideos": []map[string]any{
						{"video": map[string]any{"bytesBase64Encoded": base64.StdEncoding.EncodeToString(testMP4)}},
					},
				},
			},
		})
	}))
	defer srv.Close()

	p := NewGemini(ProviderConfig{BaseURL: srv.URL, APIKey: "k"}, WithHTTPClient(srv.Client()))
	out, err := p.GenerateVideo(context.Background(), VideoRequest{
		Prompt:          "ocean waves crashing with seagulls",
		AspectRatio:     "9:16",
		DurationSeconds: 8,
		SourceImage:     testPNG,
		Params:          map[string]any{"generateAudio": true, "visualPreset": "editorial", "reelMode": true},
	})
	if err != nil {
		t.Fatalf("GenerateVideo error: %v", err)
	}
	mu.Lock()
	gotPath := sawPath
	bodySnap := gotBody
	mu.Unlock()
	if gotPath != "/v1beta/models/veo-3.1-generate-preview:predictLongRunning" {
		t.Fatalf("expected default veo-3.1-generate-preview path, got %q", gotPath)
	}
	if out.Model != "veo-3.1-generate-preview" || out.MIMEType != "video/mp4" {
		t.Fatalf("unexpected output: %+v", out)
	}
	if bodySnap.Parameters["generateAudio"] != true {
		t.Fatalf("expected parameters.generateAudio=true, got %+v", bodySnap.Parameters)
	}
	if _, ok := bodySnap.Parameters["visualPreset"]; ok {
		t.Fatalf("expected visualPreset stripped from parameters, got %+v", bodySnap.Parameters)
	}
	if _, ok := bodySnap.Parameters["reelMode"]; ok {
		t.Fatalf("expected reelMode stripped from parameters, got %+v", bodySnap.Parameters)
	}
	if bodySnap.Parameters["aspectRatio"] != "9:16" {
		t.Fatalf("expected aspectRatio=9:16, got %+v", bodySnap.Parameters)
	}
	if len(bodySnap.Instances) != 1 || bodySnap.Instances[0]["image"] == nil {
		t.Fatalf("expected I2V image in instance, got %+v", bodySnap.Instances)
	}
	if promptStr, _ := bodySnap.Instances[0]["prompt"].(string); !strings.Contains(promptStr, "visual hook") {
		t.Fatalf("expected reel hook directive in prompt, got %q", promptStr)
	}
}

func TestGeminiVertexAIRoutingAndPolling(t *testing.T) {
	const (
		accessToken = "ya29.vertex-secret-token"
		projectID   = "zenit-flow-prod"
		location    = "europe-west4"
	)
	var polls atomic.Int32
	var seenURLs []string

	httpClient := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			seenURLs = append(seenURLs, r.Method+" "+r.URL.String())
			if r.Header.Get("Authorization") != "Bearer "+accessToken {
				t.Errorf("missing Bearer auth header on %s", r.URL.String())
			}
			if r.Header.Get("x-goog-user-project") != projectID {
				t.Errorf("missing x-goog-user-project header on %s", r.URL.String())
			}
			if r.Header.Get("x-goog-api-key") != "" {
				t.Errorf("x-goog-api-key must not be sent in OAuth mode")
			}

			var respJSON any
			switch r.URL.String() {
			case "https://europe-west4-aiplatform.googleapis.com/v1/projects/zenit-flow-prod/locations/europe-west4/publishers/google/models/gemini-nano-banana-3:generateContent":
				respJSON = map[string]any{
					"candidates": []map[string]any{
						{"content": map[string]any{"parts": []map[string]any{
							{"inlineData": map[string]any{"mimeType": "image/png", "data": base64.StdEncoding.EncodeToString(testPNG)}},
						}}},
					},
				}
			case "https://europe-west4-aiplatform.googleapis.com/v1/projects/zenit-flow-prod/locations/europe-west4/publishers/google/models/veo-3.1-generate-preview:predictLongRunning":
				respJSON = map[string]any{
					"name": "projects/zenit-flow-prod/locations/europe-west4/publishers/google/models/veo-3.1-generate-preview/operations/op-vtx-1",
					"done": false,
				}
			case "https://europe-west4-aiplatform.googleapis.com/v1/projects/zenit-flow-prod/locations/europe-west4/publishers/google/models/veo-3.1-generate-preview:fetchPredictOperation":
				var pollReq map[string]string
				_ = json.NewDecoder(r.Body).Decode(&pollReq)
				if pollReq["operationName"] != "projects/zenit-flow-prod/locations/europe-west4/publishers/google/models/veo-3.1-generate-preview/operations/op-vtx-1" {
					t.Errorf("unexpected fetchPredictOperation body: %+v", pollReq)
				}
				if polls.Add(1) < 2 {
					respJSON = map[string]any{"name": pollReq["operationName"], "done": false}
				} else {
					respJSON = map[string]any{
						"name": pollReq["operationName"],
						"done": true,
						"response": map[string]any{
							"videos": []map[string]any{
								{"bytesBase64Encoded": base64.StdEncoding.EncodeToString(testMP4)},
							},
						},
					}
				}
			default:
				return &http.Response{
					StatusCode: http.StatusNotFound,
					Header:     make(http.Header),
					Body:       io.NopCloser(strings.NewReader(`{"error":{"message":"not found ` + accessToken + `"}}`)),
				}, nil
			}
			b, _ := json.Marshal(respJSON)
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(bytes.NewReader(b)),
			}, nil
		}),
	}

	p := NewGemini(ProviderConfig{
		AccessToken:  accessToken,
		GCPProjectID: projectID,
		GCPLocation:  location,
	}, WithHTTPClient(httpClient), WithPollConfig(fastPoll()))

	img, err := p.GenerateImage(context.Background(), ImageRequest{
		Prompt:      "banana neon",
		Model:       "gemini-nano-banana-3",
		AspectRatio: "1:1",
	})
	if err != nil || img.MIMEType != "image/png" {
		t.Fatalf("Vertex AI Nano Banana failed: %+v err=%v", img, err)
	}

	vid, err := p.GenerateVideo(context.Background(), VideoRequest{
		Prompt:      "banana dance",
		SourceImage: testPNG,
		Params:      map[string]any{"generateAudio": true},
	})
	if err != nil || vid.MIMEType != "video/mp4" {
		t.Fatalf("Vertex AI Veo failed: %+v err=%v", vid, err)
	}
	if polls.Load() != 2 {
		t.Fatalf("expected 2 fetchPredictOperation polls, got %d (urls=%v)", polls.Load(), seenURLs)
	}

	// Default location (us-central1) when GCPLocation is omitted and default Gemini BaseURL is set.
	var defaultLocURL string
	defaultClient := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			defaultLocURL = r.URL.String()
			return &http.Response{
				StatusCode: http.StatusForbidden,
				Header:     make(http.Header),
				Body:       io.NopCloser(strings.NewReader(`{"error":{"message":"denied ` + accessToken + `"}}`)),
			}, nil
		}),
	}
	pDefault := NewGemini(ProviderConfig{
		BaseURL:      DefaultGeminiBaseURL + "/v1beta",
		AccessToken:  accessToken,
		GCPProjectID: projectID,
	}, WithHTTPClient(defaultClient))
	_, err = pDefault.GenerateImage(context.Background(), ImageRequest{Prompt: "x", Model: "gemini-3.1-flash-image"})
	wantDefaultURL := "https://us-central1-aiplatform.googleapis.com/v1/projects/zenit-flow-prod/locations/us-central1/publishers/google/models/gemini-3.1-flash-image:generateContent"
	if defaultLocURL != wantDefaultURL {
		t.Fatalf("default location Vertex URL = %q, want %q", defaultLocURL, wantDefaultURL)
	}
	if err == nil || strings.Contains(err.Error(), accessToken) {
		t.Fatalf("expected redacted Vertex error, got: %v", err)
	}
}

func TestGeminiProgressUpdates(t *testing.T) {
	const apiKey = "AIzaSyProgressSecretKey987654"
	var polls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "custom-imagen-predict:predict"):
			var body struct {
				Parameters map[string]any `json:"parameters"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			if _, ok := body.Parameters["visualPreset"]; ok {
				t.Errorf("internal visualPreset leaked to :predict parameters: %+v", body.Parameters)
			}
			if _, ok := body.Parameters["reelMode"]; ok {
				t.Errorf("internal reelMode leaked to :predict parameters: %+v", body.Parameters)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"predictions": []map[string]any{
					{"bytesBase64Encoded": base64.StdEncoding.EncodeToString(testPNG), "mimeType": "image/png"},
				},
			})
		case strings.HasSuffix(r.URL.Path, "gemini-nano-banana-3:generateContent"):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"candidates": []map[string]any{
					{"content": map[string]any{"parts": []map[string]any{
						{"inlineData": map[string]any{"mimeType": "image/png", "data": base64.StdEncoding.EncodeToString(testPNG)}},
					}}},
				},
			})
		case strings.HasSuffix(r.URL.Path, "veo-3.1-generate-preview:predictLongRunning"):
			_ = json.NewEncoder(w).Encode(map[string]any{"name": "operations/prog-op", "done": false})
		case r.URL.Path == "/v1beta/operations/prog-op":
			if polls.Add(1) < 2 {
				_ = json.NewEncoder(w).Encode(map[string]any{"name": "operations/prog-op", "done": false})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"name": "operations/prog-op",
				"done": true,
				"response": map[string]any{
					"generateVideoResponse": map[string]any{
						"generatedSamples": []map[string]any{
							{"video": map[string]any{"uri": "http://" + r.Host + "/files/prog.mp4"}},
						},
					},
				},
			})
		case r.URL.Path == "/files/prog.mp4":
			w.Header().Set("Content-Type", "video/mp4")
			_, _ = w.Write(testMP4)
		case strings.HasSuffix(r.URL.Path, "veo-3.1-fast-generate-preview:predictLongRunning"):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"name": "operations/prog-b64",
				"done": true,
				"response": map[string]any{
					"videos": []map[string]any{
						{"bytesBase64Encoded": base64.StdEncoding.EncodeToString(testMP4)},
					},
				},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	p := NewGemini(ProviderConfig{BaseURL: srv.URL, APIKey: apiKey},
		WithHTTPClient(srv.Client()),
		WithPollConfig(fastPoll()))

	capture := func() (context.Context, func() []ProgressUpdate) {
		var mu sync.Mutex
		var updates []ProgressUpdate
		ctx := WithProgressCallback(context.Background(), func(u ProgressUpdate) {
			if strings.Contains(u.Message, apiKey) {
				t.Errorf("progress message leaked secret: %q", u.Message)
			}
			mu.Lock()
			updates = append(updates, u)
			mu.Unlock()
		})
		return ctx, func() []ProgressUpdate {
			mu.Lock()
			defer mu.Unlock()
			return slices.Clone(updates)
		}
	}

	// 1. Custom :predict image generation progress + internal param stripping
	ctx, get := capture()
	if _, err := p.GenerateImage(ctx, ImageRequest{
		Prompt: "alps",
		Model:  "custom-imagen-predict",
		Params: map[string]any{"visualPreset": "photorealistic", "reelMode": true},
	}); err != nil {
		t.Fatalf("Imagen GenerateImage error: %v", err)
	}
	ups := get()
	if len(ups) != 2 || ups[0].Stage != "requesting" || ups[0].ProgressPct != 5 || ups[1].Stage != "decoding" || ups[1].ProgressPct != 95 {
		t.Fatalf("unexpected Imagen progress updates: %+v", ups)
	}

	// 2. Gemini native generateContent default image progress
	ctx, get = capture()
	if _, err := p.GenerateImage(ctx, ImageRequest{Prompt: "forest"}); err != nil {
		t.Fatalf("Gemini GenerateImage error: %v", err)
	}
	ups = get()
	if len(ups) != 2 || ups[0].Stage != "requesting" || ups[0].ProgressPct != 5 || ups[1].Stage != "decoding" || ups[1].ProgressPct != 95 {
		t.Fatalf("unexpected Gemini content progress updates: %+v", ups)
	}

	// 3. Veo polling + download progress
	ctx, get = capture()
	if _, err := p.GenerateVideo(ctx, VideoRequest{Prompt: "river"}); err != nil {
		t.Fatalf("Veo GenerateVideo (URI) error: %v", err)
	}
	ups = get()
	if len(ups) < 4 {
		t.Fatalf("expected requesting + >=2 polling + downloading updates, got %+v", ups)
	}
	if ups[0].Stage != "requesting" || ups[0].ProgressPct != 5 {
		t.Fatalf("expected first update requesting/5, got %+v", ups[0])
	}
	if ups[1].Stage != "polling" || ups[2].Stage != "polling" {
		t.Fatalf("expected polling updates, got %+v", ups)
	}
	last := ups[len(ups)-1]
	if last.Stage != "downloading" || last.ProgressPct != 95 {
		t.Fatalf("expected last update downloading/95, got %+v", last)
	}

	// 4. Veo inline base64 decoding progress
	ctx, get = capture()
	if _, err := p.GenerateVideo(ctx, VideoRequest{Prompt: "cloud", Model: "veo-3.1-fast-generate-preview"}); err != nil {
		t.Fatalf("Veo GenerateVideo (b64) error: %v", err)
	}
	ups = get()
	if len(ups) != 2 || ups[0].Stage != "requesting" || ups[0].ProgressPct != 5 || ups[1].Stage != "decoding" || ups[1].ProgressPct != 95 {
		t.Fatalf("unexpected Veo inline progress updates: %+v", ups)
	}
}

func TestGeminiTestConnection(t *testing.T) {
	// Missing credentials (and whitespace-only) -> authMode "none" + ErrNotConfigured.
	for name, cfg := range map[string]ProviderConfig{
		"empty":      {},
		"whitespace": {APIKey: "   ", AccessToken: "\t\n"},
	} {
		t.Run("unconfigured_"+name, func(t *testing.T) {
			p := NewGemini(cfg)
			mode, models, err := p.TestConnection(context.Background())
			if mode != "none" || models != nil || !errors.Is(err, ErrNotConfigured) {
				t.Fatalf("TestConnection() = (%q, %v, %v), want (\"none\", nil, ErrNotConfigured)", mode, models, err)
			}
		})
	}

	// API key success: strips models/ prefix, caps at 20, skips blank names, no query key.
	t.Run("api_key_success", func(t *testing.T) {
		const apiKey = "AIzaSyTestConnSecret111111"
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet {
				t.Errorf("method = %s, want GET", r.Method)
			}
			if r.URL.Path != "/v1beta/models" || r.URL.Query().Get("pageSize") != "20" {
				t.Errorf("unexpected URL: %s", r.URL.String())
			}
			if r.URL.Query().Get("key") != "" {
				t.Errorf("API key must never be sent in query string")
			}
			if r.Header.Get("x-goog-api-key") != apiKey {
				t.Errorf("missing x-goog-api-key header")
			}
			if r.Header.Get("Authorization") != "" {
				t.Errorf("unexpected Authorization header in api_key mode")
			}
			list := make([]map[string]any, 0, 26)
			list = append(list, map[string]any{"name": ""})
			list = append(list, map[string]any{"name": "   "})
			for i := 1; i <= 24; i++ {
				list = append(list, map[string]any{"name": fmt.Sprintf("models/gemini-test-%02d", i)})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"models": list})
		}))
		defer srv.Close()

		p := NewGemini(ProviderConfig{BaseURL: srv.URL + "/v1beta", APIKey: apiKey}, WithHTTPClient(srv.Client()))
		mode, models, err := p.TestConnection(context.Background())
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if mode != "api_key" {
			t.Fatalf("authMode = %q, want api_key", mode)
		}
		if len(models) != 20 || models[0] != "gemini-test-01" || models[19] != "gemini-test-20" {
			t.Fatalf("unexpected models (len=%d): %v", len(models), models)
		}
	})

	// OAuth mode success (standard endpoint).
	t.Run("oauth_success", func(t *testing.T) {
		const bearer = "ya29.test-conn-oauth-token"
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/v1beta/models" {
				t.Errorf("unexpected path: %s", r.URL.Path)
			}
			if r.Header.Get("Authorization") != "Bearer "+bearer {
				t.Errorf("unexpected Authorization header: %q", r.Header.Get("Authorization"))
			}
			if r.Header.Get("x-goog-api-key") != "" {
				t.Errorf("x-goog-api-key must not be sent in oauth mode")
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"models": []map[string]any{
					{"name": "models/imagen-3.0-generate-002"},
					{"name": "veo-3.1-generate-preview"},
				},
			})
		}))
		defer srv.Close()

		p := NewGemini(ProviderConfig{BaseURL: srv.URL, AccessToken: bearer, APIKey: "AIzaSyIgnored"}, WithHTTPClient(srv.Client()))
		mode, models, err := p.TestConnection(context.Background())
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if mode != "oauth" {
			t.Fatalf("authMode = %q, want oauth", mode)
		}
		if !slices.Equal(models, []string{"imagen-3.0-generate-002", "veo-3.1-generate-preview"}) {
			t.Fatalf("models = %v", models)
		}
	})

	// OAuth Vertex AI mode success (project-scoped Model Registry probe + foundation model fallback).
	t.Run("oauth_vertex_success", func(t *testing.T) {
		const bearer = "ya29.vertex-test-conn"
		const project = "zenit-test-proj"
		client := &http.Client{
			Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				wantURL := "https://europe-west4-aiplatform.googleapis.com/v1/projects/zenit-test-proj/locations/europe-west4/models?pageSize=1"
				if r.URL.String() != wantURL {
					t.Errorf("URL = %q, want %q", r.URL.String(), wantURL)
				}
				if r.Header.Get("Authorization") != "Bearer "+bearer {
					t.Errorf("missing Bearer header")
				}
				if r.Header.Get("x-goog-user-project") != project {
					t.Errorf("missing x-goog-user-project header")
				}
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(strings.NewReader(`{}`)),
				}, nil
			}),
		}
		p := NewGemini(ProviderConfig{
			AccessToken:  bearer,
			GCPProjectID: project,
			GCPLocation:  "europe-west4",
		}, WithHTTPClient(client))
		mode, models, err := p.TestConnection(context.Background())
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if mode != "oauth" {
			t.Fatalf("authMode = %q, want oauth", mode)
		}
		caps := p.Capabilities()
		want := append(append([]string{}, caps.Models[KindImage]...), caps.Models[KindVideo]...)
		if !slices.Equal(models, want) {
			t.Fatalf("models = %v, want %v", models, want)
		}
	})

	// HTTP error status mapping + secret redaction.
	origBackoff := retryBaseBackoff
	retryBaseBackoff = 1
	defer func() { retryBaseBackoff = origBackoff }()

	statusCases := []struct {
		name     string
		status   int
		wantText string
		wantErr  error
	}{
		{"401", http.StatusUnauthorized, "HTTP 401", nil},
		{"403", http.StatusForbidden, "HTTP 403", nil},
		{"404", http.StatusNotFound, "HTTP 404", nil},
		{"429", http.StatusTooManyRequests, "HTTP 429", ErrRateLimited},
		{"500", http.StatusInternalServerError, "HTTP 500", nil},
	}
	for _, tc := range statusCases {
		t.Run("status_"+tc.name, func(t *testing.T) {
			const secret = "AIzaSyLeakTestSecretValue999"
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(`{"error":{"message":"bad key ` + secret + `"}}`))
			}))
			defer srv.Close()

			p := NewGemini(ProviderConfig{BaseURL: srv.URL, APIKey: secret}, WithHTTPClient(srv.Client()))
			mode, models, err := p.TestConnection(context.Background())
			if err == nil {
				t.Fatalf("expected error for HTTP %d", tc.status)
			}
			if mode != "api_key" || models != nil {
				t.Fatalf("unexpected mode=%q models=%v", mode, models)
			}
			if strings.Contains(err.Error(), secret) {
				t.Fatalf("secret leaked in error: %v", err)
			}
			if !strings.Contains(err.Error(), tc.wantText) {
				t.Fatalf("error %q missing %q", err.Error(), tc.wantText)
			}
			if !strings.Contains(err.Error(), "bad key [REDACTED]") {
				t.Fatalf("error %q missing redacted Google detail", err.Error())
			}
			var pe *ProviderError
			if !errors.As(err, &pe) || pe.StatusCode != tc.status {
				t.Fatalf("expected ProviderError with status %d, got %v", tc.status, err)
			}
			if tc.wantErr != nil && !errors.Is(err, tc.wantErr) {
				t.Fatalf("expected errors.Is(%v, %v)", err, tc.wantErr)
			}
		})
	}

	// Unreachable / network error containing secret must be redacted.
	t.Run("unreachable_redacted", func(t *testing.T) {
		const secret = "AIzaSyNetworkErrSecret888"
		client := &http.Client{
			Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				return nil, errors.New("dial failed with header x-goog-api-key=" + secret)
			}),
		}
		p := NewGemini(ProviderConfig{BaseURL: "http://127.0.0.1:1", APIKey: secret}, WithHTTPClient(client))
		mode, models, err := p.TestConnection(context.Background())
		if err == nil {
			t.Fatal("expected error for unreachable endpoint")
		}
		if mode != "api_key" || models != nil {
			t.Fatalf("unexpected mode=%q models=%v", mode, models)
		}
		if strings.Contains(err.Error(), secret) {
			t.Fatalf("secret leaked in network error: %v", err)
		}
	})

	// Invalid JSON body -> ErrInvalidResponse.
	t.Run("invalid_json", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("<html>not json</html>"))
		}))
		defer srv.Close()

		p := NewGemini(ProviderConfig{BaseURL: srv.URL, APIKey: "k"}, WithHTTPClient(srv.Client()))
		_, _, err := p.TestConnection(context.Background())
		if !errors.Is(err, ErrInvalidResponse) {
			t.Fatalf("expected ErrInvalidResponse, got %v", err)
		}
	})
}

func TestGeminiVeoInvalidOpNameAndDownloadStatusPreservation(t *testing.T) {
	t.Run("invalid opName rejected", func(t *testing.T) {
		badNames := []string{
			"operations/abc?x=1",
			"operations/abc#frag",
			`operations\abc`,
			"operations/./abc",
			"operations/../secret",
			"///",
		}
		for _, opName := range badNames {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]any{
					"name": opName,
					"done": false,
				})
			}))
			p := NewGemini(ProviderConfig{BaseURL: srv.URL, APIKey: "k"}, WithHTTPClient(srv.Client()), WithPollConfig(fastPoll()))
			_, err := p.GenerateVideo(context.Background(), VideoRequest{Prompt: "test"})
			srv.Close()
			if !errors.Is(err, ErrInvalidResponse) {
				t.Fatalf("opName=%q: expected ErrInvalidResponse, got %v", opName, err)
			}
		}
	})

	t.Run("video download preserves status code", func(t *testing.T) {
		setFastRetryBackoff(t, time.Millisecond)
		var srvURL string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.Contains(r.URL.Path, ":predictLongRunning") {
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]any{
					"done": true,
					"response": map[string]any{
						"generateVideoResponse": map[string]any{
							"generatedVideos": []map[string]any{
								{"video": map[string]any{"uri": srvURL + "/video-429.mp4"}},
							},
						},
					},
				})
				return
			}
			w.WriteHeader(http.StatusTooManyRequests)
		}))
		srvURL = srv.URL
		defer srv.Close()

		p := NewGemini(ProviderConfig{BaseURL: srv.URL, APIKey: "k"}, WithHTTPClient(srv.Client()), WithPollConfig(fastPoll()))
		_, err := p.GenerateVideo(context.Background(), VideoRequest{Prompt: "test"})
		var pe *ProviderError
		if !errors.As(err, &pe) || pe.StatusCode != http.StatusTooManyRequests || !errors.Is(err, ErrRateLimited) {
			t.Fatalf("expected ProviderError 429 ErrRateLimited, got %v", err)
		}
	})
}
