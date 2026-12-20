package provider

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
)

func TestElevenLabsCapabilities(t *testing.T) {
	caps := NewElevenLabs(ProviderConfig{}).Capabilities()
	wantAud := []string{"eleven_v3", "eleven_v4", "eleven_v4_turbo", "eleven_flash_v2_5"}
	if !slices.Equal(caps.Models[KindAudio], wantAud) {
		t.Fatalf("audio models = %v, want %v", caps.Models[KindAudio], wantAud)
	}
}

func TestElevenLabsTTS_SFX_Voices_AndErrors(t *testing.T) {
	const apiKey = "xi-secret-elevenlabs-key-777"
	var mu sync.Mutex
	var lastModelID string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("xi-api-key") != apiKey {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"detail":"invalid xi-api-key ` + apiKey + `"}`))
			return
		}
		switch r.URL.Path {
		case "/v1/text-to-speech/voice-1":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			mu.Lock()
			lastModelID, _ = body["model_id"].(string)
			mu.Unlock()
			if body["text"] == "429" {
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = w.Write([]byte(`{"detail":"quota exceeded ` + apiKey + `"}`))
				return
			}
			if body["text"] == "html" {
				w.Header().Set("Content-Type", "audio/mpeg")
				_, _ = w.Write([]byte("<html>error</html>"))
				return
			}
			w.Header().Set("Content-Type", "audio/mpeg")
			_, _ = w.Write(testMP3)
		case "/v1/sound-generation":
			w.Header().Set("Content-Type", "audio/mpeg")
			_, _ = w.Write(testMP3)
		case "/v1/voices":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"voices": []map[string]any{
					{"voice_id": "voice-1", "name": "Rachel", "preview_url": "https://example.com/r.mp3", "labels": map[string]string{"language": "en"}},
				},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	p := NewElevenLabs(ProviderConfig{BaseURL: srv.URL + "/v1", APIKey: apiKey, DefaultVoiceID: "voice-1"},
		WithHTTPClient(srv.Client()))

	tts, err := p.GenerateAudio(context.Background(), AudioRequest{Text: "Guten Tag", Mode: AudioTTS})
	if err != nil || tts.MIMEType != "audio/mpeg" || tts.Transcript != "Guten Tag" || tts.CostHint != "elevenlabs:tts" || tts.Model != "eleven_v3" {
		t.Fatalf("TTS failed: %+v err=%v", tts, err)
	}
	mu.Lock()
	gotModel := lastModelID
	mu.Unlock()
	if gotModel != "eleven_v3" {
		t.Fatalf("default wire model_id = %q, want eleven_v3", gotModel)
	}

	// Legacy eleven_multilingual_v2 auto-upgrades to eleven_v3
	ttsLeg, err := p.GenerateAudio(context.Background(), AudioRequest{Text: "Hallo", Mode: AudioTTS, Model: "eleven_multilingual_v2"})
	if err != nil || ttsLeg.Model != "eleven_v3" {
		t.Fatalf("legacy TTS upgrade failed: %+v err=%v", ttsLeg, err)
	}
	mu.Lock()
	gotModel = lastModelID
	mu.Unlock()
	if gotModel != "eleven_v3" {
		t.Fatalf("upgraded wire model_id = %q, want eleven_v3", gotModel)
	}

	sfx, err := p.GenerateAudio(context.Background(), AudioRequest{Prompt: "whoosh", Mode: AudioSFX, DurationSeconds: 3})
	if err != nil || sfx.MIMEType != "audio/mpeg" || sfx.DurationMS != 3000 || sfx.CostHint != "elevenlabs:sfx" {
		t.Fatalf("SFX failed: %+v err=%v", sfx, err)
	}

	_, err = p.GenerateAudio(context.Background(), AudioRequest{Prompt: "jazz", Mode: AudioMusic})
	if !errors.Is(err, ErrNotSupported) {
		t.Fatalf("expected ErrNotSupported for music, got %v", err)
	}

	voices, err := p.ListVoices(context.Background())
	if err != nil || len(voices) != 1 || voices[0].ID != "voice-1" || voices[0].Language != "en" {
		t.Fatalf("ListVoices failed: %+v err=%v", voices, err)
	}

	_, err = p.GenerateAudio(context.Background(), AudioRequest{Text: "429", Mode: AudioTTS})
	if !errors.Is(err, ErrRateLimited) || strings.Contains(err.Error(), apiKey) {
		t.Fatalf("expected redacted ErrRateLimited, got %v", err)
	}

	_, err = p.GenerateAudio(context.Background(), AudioRequest{Text: "html", Mode: AudioTTS})
	if !errors.Is(err, ErrInvalidResponse) {
		t.Fatalf("expected ErrInvalidResponse for HTML audio, got %v", err)
	}
}
