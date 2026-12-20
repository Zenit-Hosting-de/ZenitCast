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

func TestOpenAICapabilities(t *testing.T) {
	caps := NewOpenAI(ProviderConfig{}).Capabilities()
	wantImg := []string{"gpt-image-2.6-sunburst", "gpt-image-2.6-flare", "gpt-image-2"}
	if !slices.Equal(caps.Models[KindImage], wantImg) {
		t.Fatalf("image models = %v, want %v", caps.Models[KindImage], wantImg)
	}
	wantVid := []string{"veo-3.1-generate-preview", "kling-4.5-preview"}
	if !slices.Equal(caps.Models[KindVideo], wantVid) {
		t.Fatalf("video models = %v, want %v", caps.Models[KindVideo], wantVid)
	}
	wantAud := []string{"gpt-realtime-2.1-mini", "gpt-audio-1.5"}
	if !slices.Equal(caps.Models[KindAudio], wantAud) {
		t.Fatalf("audio models = %v, want %v", caps.Models[KindAudio], wantAud)
	}
}

func TestOpenAIImageAudioVideoAndVoices(t *testing.T) {
	const apiKey = "sk-test-openai-secret-123456"
	var mu sync.Mutex
	var lastImgBody, lastVidBody, lastAudBody map[string]any

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/v1/") && r.Header.Get("Authorization") != "Bearer "+apiKey {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":{"message":"bad auth ` + apiKey + `"}}`))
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
			case strings.Contains(prompt, "by-url"):
				_ = json.NewEncoder(w).Encode(map[string]any{
					"data": []map[string]any{{"url": "http://" + r.Host + "/img.png"}},
				})
			case strings.Contains(prompt, "429"):
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = w.Write([]byte(`{"error":{"message":"rate limit ` + apiKey + `"}}`))
			default:
				_ = json.NewEncoder(w).Encode(map[string]any{
					"data": []map[string]any{{"b64_json": base64.StdEncoding.EncodeToString(testPNG)}},
				})
			}
		case "/img.png":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(testPNG)
		case "/v1/audio/speech":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			mu.Lock()
			lastAudBody = body
			mu.Unlock()
			if body["input"] == "bad-mime" {
				w.Header().Set("Content-Type", "audio/mpeg")
				_, _ = w.Write([]byte("<html>oops</html>"))
				return
			}
			w.Header().Set("Content-Type", "audio/mpeg")
			_, _ = w.Write(testMP3)
		case "/v1/videos/generations":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			mu.Lock()
			lastVidBody = body
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"status": "queued", "id": "vid-1"})
		case "/v1/videos/generations/vid-1":
			_ = json.NewEncoder(w).Encode(map[string]any{"status": "completed", "url": "http://" + r.Host + "/v.mp4"})
		case "/v.mp4":
			w.Header().Set("Content-Type", "video/mp4")
			_, _ = w.Write(testMP4)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	p := NewOpenAI(ProviderConfig{BaseURL: srv.URL + "/v1", APIKey: apiKey},
		WithHTTPClient(srv.Client()),
		WithPollConfig(fastPoll()))

	// b64_json image (default model, quality=high, stripped internal params, Avoid appended)
	img, err := p.GenerateImage(context.Background(), ImageRequest{
		Prompt:         "robot",
		NegativePrompt: "blurry",
		Params:         map[string]any{"visualPreset": "photorealistic", "reelMode": true},
	})
	if err != nil || img.MIMEType != "image/png" || img.CostHint != "openai:gpt-image-2.6-sunburst" {
		t.Fatalf("b64 image failed: %+v err=%v", img, err)
	}
	mu.Lock()
	imgSnap := lastImgBody
	mu.Unlock()
	if imgSnap["quality"] != "high" {
		t.Fatalf("expected default quality=high, got %+v", imgSnap["quality"])
	}
	if _, ok := imgSnap["visualPreset"]; ok {
		t.Fatalf("visualPreset leaked to OpenAI image payload: %+v", imgSnap)
	}
	if _, ok := imgSnap["reelMode"]; ok {
		t.Fatalf("reelMode leaked to OpenAI image payload: %+v", imgSnap)
	}
	if promptStr, _ := imgSnap["prompt"].(string); !strings.Contains(promptStr, "\nAvoid: ") || !strings.Contains(promptStr, "blurry") {
		t.Fatalf("expected enhanced prompt with Avoid clause, got %q", promptStr)
	}

	// Legacy image model upgrade + explicit quality preserved
	imgLeg, err := p.GenerateImage(context.Background(), ImageRequest{
		Prompt: "by-url",
		Model:  "gpt-image-1",
		Params: map[string]any{"quality": "medium"},
	})
	if err != nil || imgLeg.MIMEType != "image/png" || imgLeg.CostHint != "openai:gpt-image-2.6-sunburst" {
		t.Fatalf("legacy url image failed: %+v err=%v", imgLeg, err)
	}
	mu.Lock()
	imgSnap = lastImgBody
	mu.Unlock()
	if imgSnap["model"] != "gpt-image-2.6-sunburst" || imgSnap["quality"] != "medium" {
		t.Fatalf("expected upgraded model and preserved quality=medium, got %+v", imgSnap)
	}

	// TTS audio (default model + stripped internal params)
	aud, err := p.GenerateAudio(context.Background(), AudioRequest{
		Text:    "Hallo Welt",
		Mode:    AudioTTS,
		VoiceID: "nova",
		Params:  map[string]any{"visualPreset": "editorial", "reelMode": true},
	})
	if err != nil || aud.MIMEType != "audio/mpeg" || aud.Transcript != "Hallo Welt" || aud.CostHint != "openai:gpt-realtime-2.1-mini" {
		t.Fatalf("TTS failed: %+v err=%v", aud, err)
	}
	mu.Lock()
	audSnap := lastAudBody
	mu.Unlock()
	if _, ok := audSnap["visualPreset"]; ok {
		t.Fatalf("visualPreset leaked to OpenAI audio payload: %+v", audSnap)
	}
	if _, ok := audSnap["reelMode"]; ok {
		t.Fatalf("reelMode leaked to OpenAI audio payload: %+v", audSnap)
	}

	// Legacy audio model upgrade
	audLeg, err := p.GenerateAudio(context.Background(), AudioRequest{Text: "Hi", Mode: AudioTTS, Model: "gpt-4o-mini-tts"})
	if err != nil || audLeg.Model != "gpt-realtime-2.1-mini" {
		t.Fatalf("legacy TTS upgrade failed: %+v err=%v", audLeg, err)
	}

	// Reject unsupported audio mode
	_, err = p.GenerateAudio(context.Background(), AudioRequest{Prompt: "boom", Mode: AudioSFX})
	if !errors.Is(err, ErrNotSupported) {
		t.Fatalf("expected ErrNotSupported for SFX, got %v", err)
	}
	// Reject HTML disguised as audio
	_, err = p.GenerateAudio(context.Background(), AudioRequest{Text: "bad-mime", Mode: AudioTTS})
	if !errors.Is(err, ErrInvalidResponse) {
		t.Fatalf("expected ErrInvalidResponse for HTML audio, got %v", err)
	}
	// Video polling + legacy sora-2 upgrade + stripped internal params
	vid, err := p.GenerateVideo(context.Background(), VideoRequest{
		Prompt:      "city",
		Model:       "sora-2",
		SourceImage: testPNG,
		Params:      map[string]any{"visualPreset": "photorealistic", "reelMode": true},
	})
	if err != nil || vid.MIMEType != "video/mp4" || vid.CostHint != "openai:veo-3.1-generate-preview" {
		t.Fatalf("video failed: %+v err=%v", vid, err)
	}
	mu.Lock()
	vidSnap := lastVidBody
	mu.Unlock()
	if vidSnap["model"] != "veo-3.1-generate-preview" {
		t.Fatalf("expected upgraded video model veo-3.1-generate-preview, got %+v", vidSnap["model"])
	}
	if _, ok := vidSnap["visualPreset"]; ok {
		t.Fatalf("visualPreset leaked to OpenAI video payload: %+v", vidSnap)
	}
	if _, ok := vidSnap["reelMode"]; ok {
		t.Fatalf("reelMode leaked to OpenAI video payload: %+v", vidSnap)
	}
	if promptStr, _ := vidSnap["prompt"].(string); !strings.Contains(promptStr, "visual hook") {
		t.Fatalf("expected reel hook in OpenAI video prompt, got %q", promptStr)
	}
	// Voices
	voices, err := p.ListVoices(context.Background())
	if err != nil || len(voices) < 6 {
		t.Fatalf("ListVoices failed: %v %d", err, len(voices))
	}
	// 429 + redaction
	_, err = p.GenerateImage(context.Background(), ImageRequest{Prompt: "429"})
	if !errors.Is(err, ErrRateLimited) || strings.Contains(err.Error(), apiKey) {
		t.Fatalf("expected redacted ErrRateLimited, got %v", err)
	}
}

func TestOpenAIVideoPollObjectErrorCanceledAndEmptyCompleted(t *testing.T) {
	var lastEscaped atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			prompt, _ := body["prompt"].(string)
			taskID := "empty"
			switch {
			case strings.Contains(prompt, "objerr/1"):
				taskID = "objerr/1"
			case strings.Contains(prompt, "canceled"):
				taskID = "canceled"
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"status":"pending","task_id":"` + taskID + `"}`))
			return
		}
		lastEscaped.Store(r.URL.EscapedPath())
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.Contains(r.URL.RawPath, "objerr") || strings.Contains(r.URL.Path, "objerr"):
			_, _ = w.Write([]byte(`{"status":"failed","error":{"message":"structured boom"}}`))
		case strings.Contains(r.URL.Path, "canceled"):
			_, _ = w.Write([]byte(`{"status":"canceled"}`))
		case strings.Contains(r.URL.Path, "empty"):
			_, _ = w.Write([]byte(`{"status":"completed"}`))
		}
	}))
	defer srv.Close()

	p := NewOpenAI(ProviderConfig{BaseURL: srv.URL, APIKey: "sk-test"},
		WithHTTPClient(srv.Client()), WithPollConfig(fastPoll()))

	_, err := p.GenerateVideo(context.Background(), VideoRequest{Prompt: "objerr/1"})
	if err == nil || !strings.Contains(err.Error(), "structured boom") {
		t.Fatalf("expected structured object error message, got %v", err)
	}
	if got, _ := lastEscaped.Load().(string); got != "/v1/videos/generations/objerr%2F1" {
		t.Fatalf("expected escaped task_id path, got %q", got)
	}
	_, err = p.GenerateVideo(context.Background(), VideoRequest{Prompt: "canceled"})
	if !errors.Is(err, ErrInvalidResponse) {
		t.Fatalf("expected ErrInvalidResponse for canceled status, got %v", err)
	}
	_, err = p.GenerateVideo(context.Background(), VideoRequest{Prompt: "empty"})
	if !errors.Is(err, ErrInvalidResponse) || !strings.Contains(err.Error(), "without media") {
		t.Fatalf("expected fast fail on completed-without-media, got %v", err)
	}
}
