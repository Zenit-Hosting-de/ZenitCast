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
	wantAud := []string{"eleven_v3", "eleven_multilingual_v2", "eleven_flash_v2_5", "eleven_turbo_v2_5", "eleven_v4", "eleven_v4_turbo"}
	if !slices.Equal(caps.Models[KindAudio], wantAud) {
		t.Fatalf("audio models = %v, want %v", caps.Models[KindAudio], wantAud)
	}
}

func TestElevenLabsTTS_SFX_Voices_AndErrors(t *testing.T) {
	const apiKey = "xi-secret-elevenlabs-key-777"
	var mu sync.Mutex
	var lastModelID string
	var lastOutputFormat string
	var lastVoiceSettings map[string]any
	var lastLangCode string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("xi-api-key") != apiKey {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"detail":"invalid xi-api-key ` + apiKey + `"}`))
			return
		}
		switch r.URL.Path {
		case "/v1/text-to-speech/voice-1", "/v1/text-to-speech/voice-de":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			mu.Lock()
			lastModelID, _ = body["model_id"].(string)
			lastOutputFormat = r.URL.Query().Get("output_format")
			lastVoiceSettings, _ = body["voice_settings"].(map[string]any)
			lastLangCode, _ = body["language_code"].(string)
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
					{"voice_id": "voice-de", "name": "Lukas", "preview_url": "https://example.com/l.mp3", "labels": map[string]string{"language": "de"}},
				},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	p := NewElevenLabs(ProviderConfig{BaseURL: srv.URL + "/v1", APIKey: apiKey, DefaultVoiceID: "voice-1"},
		WithHTTPClient(srv.Client()))

	tts, err := p.GenerateAudio(context.Background(), AudioRequest{
		Text:   "Guten Tag",
		Mode:   AudioTTS,
		Params: map[string]any{"language_code": "de", "style": 0.2},
	})
	if err != nil || tts.MIMEType != "audio/mpeg" || tts.Transcript != "Guten Tag" || tts.CostHint != "elevenlabs:tts" || tts.Model != "eleven_v3" {
		t.Fatalf("TTS failed: %+v err=%v", tts, err)
	}
	mu.Lock()
	gotModel, gotFmt, gotSettings, gotLang := lastModelID, lastOutputFormat, lastVoiceSettings, lastLangCode
	mu.Unlock()
	if gotModel != "eleven_v3" {
		t.Fatalf("default wire model_id = %q, want eleven_v3", gotModel)
	}
	if gotFmt != "mp3_44100_128" {
		t.Fatalf("output_format = %q, want mp3_44100_128", gotFmt)
	}
	if gotLang != "de" || gotSettings["use_speaker_boost"] != true || gotSettings["style"] != 0.2 {
		t.Fatalf("unexpected voice settings/lang: lang=%q settings=%+v", gotLang, gotSettings)
	}

	// Explicit eleven_multilingual_v2 stays preserved; legacy eleven_multilingual_v1 upgrades to eleven_v3.
	ttsMV2, err := p.GenerateAudio(context.Background(), AudioRequest{Text: "Hallo", Mode: AudioTTS, Model: "eleven_multilingual_v2"})
	if err != nil || ttsMV2.Model != "eleven_multilingual_v2" {
		t.Fatalf("explicit eleven_multilingual_v2 failed: %+v err=%v", ttsMV2, err)
	}
	ttsLeg, err := p.GenerateAudio(context.Background(), AudioRequest{Text: "Hallo", Mode: AudioTTS, Model: "eleven_multilingual_v1"})
	if err != nil || ttsLeg.Model != "eleven_v3" {
		t.Fatalf("legacy TTS upgrade failed: %+v err=%v", ttsLeg, err)
	}

	// Piper catalog voiceId must be ignored so ElevenLabs falls back to its own voice.
	ttsPiperID, err := p.GenerateAudio(context.Background(), AudioRequest{Text: "Hallo", Mode: AudioTTS, VoiceID: DefaultPiperVoiceID})
	if err != nil || ttsPiperID.MIMEType != "audio/mpeg" {
		t.Fatalf("Piper voiceId fallback failed: %+v err=%v", ttsPiperID, err)
	}

	// Without DefaultVoiceID, ElevenLabs auto-resolves a German voice from /v1/voices.
	pAuto := NewElevenLabs(ProviderConfig{BaseURL: srv.URL + "/v1", APIKey: apiKey}, WithHTTPClient(srv.Client()))
	pAuto.SetTextNormalizer(NormalizeGermanSpeechText)
	ttsAuto, err := pAuto.GenerateAudio(context.Background(), AudioRequest{Text: "Ab 1,98 € #gaming"})
	if err != nil || !strings.Contains(ttsAuto.Transcript, "1 Komma 98 Euro") || strings.Contains(ttsAuto.Transcript, "#gaming") {
		t.Fatalf("auto-voice + normalizer failed: %+v err=%v", ttsAuto, err)
	}
	authMode, models, err := pAuto.TestConnection(context.Background())
	if err != nil || authMode != "api-key" || len(models) == 0 {
		t.Fatalf("TestConnection failed: authMode=%q models=%v err=%v", authMode, models, err)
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
	if err != nil || len(voices) != 2 || voices[0].ID != "voice-1" || voices[0].Language != "en" || voices[1].ID != "voice-de" {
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
