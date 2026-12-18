package provider

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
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
	wantImg := []string{"gemini-2.5-flash-image", "gemini-3-pro-image-preview", "gemini-nano-banana-3", "imagen-3.0-generate-002"}
	if !slices.Equal(caps.Models[KindImage], wantImg) {
		t.Fatalf("image models = %v, want %v", caps.Models[KindImage], wantImg)
	}
	wantVid := []string{"veo-3.1-generate-preview", "veo-3.0-generate-001", "veo-2.0-generate-001"}
	if !slices.Equal(caps.Models[KindVideo], wantVid) {
		t.Fatalf("video models = %v, want %v", caps.Models[KindVideo], wantVid)
	}
}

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

	// Veo 2.0 compatibility I2V async polling + guarded download with x-goog-api-key header
	vid, err := p.GenerateVideo(context.Background(), VideoRequest{
		Prompt:          "waves",
		Model:           "veo-2.0-generate-001",
		SourceImage:     testPNG,
		DurationSeconds: 6,
	})
	if err != nil || vid.MIMEType != "video/mp4" || !veoSawImage.Load() || !dlSawKey.Load() || vid.CostHint != "gemini:veo-2.0-generate-001" {
		t.Fatalf("Veo failed: %+v err=%v i2v=%t dlKey=%t", vid, err, veoSawImage.Load(), dlSawKey.Load())
	}

	// 429 + redaction
	_, err = p.GenerateImage(context.Background(), ImageRequest{Prompt: "x", Model: "imagen-unknown"})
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
	var sawAuth, sawAPIKey, sawUserProject string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawAuth = r.Header.Get("Authorization")
		sawAPIKey = r.Header.Get("x-goog-api-key")
		sawUserProject = r.Header.Get("x-goog-user-project")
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

	_, err := p.GenerateImage(context.Background(), ImageRequest{Prompt: "test", Model: "gemini-2.5-flash-image"})
	if err == nil {
		t.Fatal("expected error from 401")
	}
	if sawAuth != "Bearer "+bearer {
		t.Fatalf("expected Authorization Bearer header, got %q", sawAuth)
	}
	if sawAPIKey != "" {
		t.Fatalf("expected x-goog-api-key to be omitted when AccessToken is set, got %q", sawAPIKey)
	}
	if sawUserProject != "my-gcp-project" {
		t.Fatalf("expected x-goog-user-project=my-gcp-project, got %q", sawUserProject)
	}
	if strings.Contains(err.Error(), bearer) {
		t.Fatalf("expected AccessToken redacted from error, got: %v", err)
	}
}

func TestGeminiNanoBananaImageConfigAndReferenceImage(t *testing.T) {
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
		if r.URL.Path != "/v1beta/models/gemini-3-pro-image-preview:generateContent" {
			t.Errorf("unexpected path: %s", r.URL.Path)
		}
		if err := json.NewDecoder(r.Body).Decode(&gotBody); err != nil {
			t.Fatalf("decode body: %v", err)
		}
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
		Model:          "gemini-3-pro-image-preview",
		AspectRatio:    "16:9",
		SourceImage:    testPNG,
	})
	if err != nil {
		t.Fatalf("GenerateImage error: %v", err)
	}
	if out.MIMEType != "image/png" || out.Model != "gemini-3-pro-image-preview" {
		t.Fatalf("unexpected output: %+v", out)
	}
	if len(gotBody.Contents) != 1 || gotBody.Contents[0].Role != "user" {
		t.Fatalf("unexpected contents: %+v", gotBody.Contents)
	}
	if len(gotBody.Contents[0].Parts) != 2 {
		t.Fatalf("expected 2 parts (inlineData + text), got %d", len(gotBody.Contents[0].Parts))
	}
	inlineData, ok := gotBody.Contents[0].Parts[0]["inlineData"].(map[string]any)
	if !ok || inlineData["mimeType"] != "image/png" || inlineData["data"] != base64.StdEncoding.EncodeToString(testPNG) {
		t.Fatalf("expected reference image inlineData as first part, got %+v", gotBody.Contents[0].Parts[0])
	}
	textPart, _ := gotBody.Contents[0].Parts[1]["text"].(string)
	if !strings.Contains(textPart, "sunset cabin") || !strings.Contains(textPart, "Avoid: blurry") {
		t.Fatalf("unexpected text part: %q", textPart)
	}
	if gotBody.GenerationConfig.ImageConfig["aspectRatio"] != "16:9" {
		t.Fatalf("expected imageConfig.aspectRatio=16:9, got %+v", gotBody.GenerationConfig.ImageConfig)
	}
}

func TestGeminiVeo31DefaultAndGenerateAudio(t *testing.T) {
	var sawPath string
	var gotBody struct {
		Instances  []map[string]any `json:"instances"`
		Parameters map[string]any   `json:"parameters"`
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawPath = r.URL.Path
		if err := json.NewDecoder(r.Body).Decode(&gotBody); err != nil {
			t.Fatalf("decode body: %v", err)
		}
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
		Params:          map[string]any{"generateAudio": true},
	})
	if err != nil {
		t.Fatalf("GenerateVideo error: %v", err)
	}
	if sawPath != "/v1beta/models/veo-3.1-generate-preview:predictLongRunning" {
		t.Fatalf("expected default veo-3.1-generate-preview path, got %q", sawPath)
	}
	if out.Model != "veo-3.1-generate-preview" || out.MIMEType != "video/mp4" {
		t.Fatalf("unexpected output: %+v", out)
	}
	if gotBody.Parameters["generateAudio"] != true {
		t.Fatalf("expected parameters.generateAudio=true, got %+v", gotBody.Parameters)
	}
	if gotBody.Parameters["aspectRatio"] != "9:16" {
		t.Fatalf("expected aspectRatio=9:16, got %+v", gotBody.Parameters)
	}
	if len(gotBody.Instances) != 1 || gotBody.Instances[0]["image"] == nil {
		t.Fatalf("expected I2V image in instance, got %+v", gotBody.Instances)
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
	_, err = pDefault.GenerateImage(context.Background(), ImageRequest{Prompt: "x", Model: "gemini-2.5-flash-image"})
	wantDefaultURL := "https://us-central1-aiplatform.googleapis.com/v1/projects/zenit-flow-prod/locations/us-central1/publishers/google/models/gemini-2.5-flash-image:generateContent"
	if defaultLocURL != wantDefaultURL {
		t.Fatalf("default location Vertex URL = %q, want %q", defaultLocURL, wantDefaultURL)
	}
	if err == nil || strings.Contains(err.Error(), accessToken) {
		t.Fatalf("expected redacted Vertex error, got: %v", err)
	}
}
