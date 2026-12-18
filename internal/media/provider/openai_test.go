package provider

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestOpenAIImageAudioVideoAndVoices(t *testing.T) {
	const apiKey = "sk-test-openai-secret-123456"

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/v1/") && r.Header.Get("Authorization") != "Bearer "+apiKey {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":{"message":"bad auth ` + apiKey + `"}}`))
			return
		}
		switch r.URL.Path {
		case "/v1/images/generations":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			switch body["prompt"] {
			case "by-url":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"data": []map[string]any{{"url": srv.URL + "/img.png"}},
				})
			case "429":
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
			if body["input"] == "bad-mime" {
				w.Header().Set("Content-Type", "audio/mpeg")
				_, _ = w.Write([]byte("<html>oops</html>"))
				return
			}
			w.Header().Set("Content-Type", "audio/mpeg")
			_, _ = w.Write(testMP3)
		case "/v1/videos/generations":
			_ = json.NewEncoder(w).Encode(map[string]any{"status": "queued", "id": "vid-1"})
		case "/v1/videos/generations/vid-1":
			_ = json.NewEncoder(w).Encode(map[string]any{"status": "completed", "url": srv.URL + "/v.mp4"})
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

	// b64_json image
	img, err := p.GenerateImage(context.Background(), ImageRequest{Prompt: "robot"})
	if err != nil || img.MIMEType != "image/png" || img.CostHint != "openai:gpt-image-1" {
		t.Fatalf("b64 image failed: %+v err=%v", img, err)
	}
	// url image
	imgURL, err := p.GenerateImage(context.Background(), ImageRequest{Prompt: "by-url"})
	if err != nil || imgURL.MIMEType != "image/png" || imgURL.CostHint != "openai:gpt-image-1" {
		t.Fatalf("url image failed: %+v err=%v", imgURL, err)
	}
	// TTS audio
	aud, err := p.GenerateAudio(context.Background(), AudioRequest{Text: "Hallo Welt", Mode: AudioTTS, VoiceID: "nova"})
	if err != nil || aud.MIMEType != "audio/mpeg" || aud.Transcript != "Hallo Welt" || aud.CostHint != "openai:gpt-4o-mini-tts" {
		t.Fatalf("TTS failed: %+v err=%v", aud, err)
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
	// Video polling
	vid, err := p.GenerateVideo(context.Background(), VideoRequest{Prompt: "city", SourceImage: testPNG})
	if err != nil || vid.MIMEType != "video/mp4" {
		t.Fatalf("video failed: %+v err=%v", vid, err)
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
