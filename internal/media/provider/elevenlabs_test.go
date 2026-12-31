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

func TestElevenLabsVoicePresetsAndAutoLanguageCode(t *testing.T) {
	const apiKey = "xi-secret-preset-test"
	var mu sync.Mutex
	var lastPath string
	var lastBody map[string]any

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("xi-api-key") != apiKey {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/v1/voices":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"voices": []map[string]any{
					{"voice_id": "voice-en", "name": "Rachel", "labels": map[string]string{"language": "en"}},
					{"voice_id": "voice-de", "name": "Lukas", "labels": map[string]string{"language": "de"}},
				},
			})
		default:
			if strings.HasPrefix(r.URL.Path, "/v1/text-to-speech/") {
				var body map[string]any
				_ = json.NewDecoder(r.Body).Decode(&body)
				mu.Lock()
				lastPath = r.URL.Path
				lastBody = body
				mu.Unlock()
				w.Header().Set("Content-Type", "audio/mpeg")
				_, _ = w.Write(testMP3)
				return
			}
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	p := NewElevenLabs(ProviderConfig{BaseURL: srv.URL + "/v1", APIKey: apiKey, DefaultVoiceID: "voice-en"},
		WithHTTPClient(srv.Client()))

	t.Run("voice_preset mappings and explicit overrides", func(t *testing.T) {
		cases := []struct {
			name            string
			params          map[string]any
			wantStability   float64
			wantSimilarity  float64
			wantStyle       float64
			wantHasStyle    bool
			wantSpeakerBost bool
		}{
			{
				name:            "reel_energetic",
				params:          map[string]any{"voice_preset": "reel_energetic"},
				wantStability:   0.42,
				wantSimilarity:  0.80,
				wantStyle:       0.28,
				wantHasStyle:    true,
				wantSpeakerBost: true,
			},
			{
				name:            "broadcast_calm",
				params:          map[string]any{"voice_preset": "broadcast_calm"},
				wantStability:   0.68,
				wantSimilarity:  0.78,
				wantStyle:       0.08,
				wantHasStyle:    true,
				wantSpeakerBost: true,
			},
			{
				name:            "event_festive",
				params:          map[string]any{"voice_preset": "event_festive"},
				wantStability:   0.45,
				wantSimilarity:  0.82,
				wantStyle:       0.32,
				wantHasStyle:    true,
				wantSpeakerBost: true,
			},
			{
				name:            "preset with explicit override",
				params:          map[string]any{"voice_preset": "event_festive", "stability": 0.60, "use_speaker_boost": false},
				wantStability:   0.60,
				wantSimilarity:  0.82,
				wantStyle:       0.32,
				wantHasStyle:    true,
				wantSpeakerBost: false,
			},
			{
				name:            "no preset uses defaults without style",
				params:          nil,
				wantStability:   0.50,
				wantSimilarity:  0.75,
				wantHasStyle:    false,
				wantSpeakerBost: true,
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				_, err := p.GenerateAudio(context.Background(), AudioRequest{
					Text:   "Hallo Welt",
					Mode:   AudioTTS,
					Model:  "eleven_v3",
					Params: tc.params,
				})
				if err != nil {
					t.Fatalf("GenerateAudio: %v", err)
				}
				mu.Lock()
				vs, _ := lastBody["voice_settings"].(map[string]any)
				mu.Unlock()
				if vs["stability"] != tc.wantStability {
					t.Errorf("stability = %v, want %v", vs["stability"], tc.wantStability)
				}
				if vs["similarity_boost"] != tc.wantSimilarity {
					t.Errorf("similarity_boost = %v, want %v", vs["similarity_boost"], tc.wantSimilarity)
				}
				if vs["use_speaker_boost"] != tc.wantSpeakerBost {
					t.Errorf("use_speaker_boost = %v, want %v", vs["use_speaker_boost"], tc.wantSpeakerBost)
				}
				gotStyle, hasStyle := vs["style"]
				if hasStyle != tc.wantHasStyle {
					t.Errorf("has style = %v (val=%v), want %v", hasStyle, gotStyle, tc.wantHasStyle)
				} else if tc.wantHasStyle && gotStyle != tc.wantStyle {
					t.Errorf("style = %v, want %v", gotStyle, tc.wantStyle)
				}
			})
		}
	})

	t.Run("auto language_code de only on turbo_v2_5 and flash_v2_5 with German text", func(t *testing.T) {
		germanText := "Frohe Ostern! Starte jetzt deinen Server mit voller Leistung."
		germanNoUmlaut := "Starte jetzt dein Server bei Zenit Hosting und spiele mit Freunden."
		englishText := "Launch your game server today with instant setup."

		cases := []struct {
			name     string
			model    string
			text     string
			params   map[string]any
			wantLang string
			wantSet  bool
		}{
			{
				name:     "eleven_turbo_v2_5 German umlaut injects de",
				model:    "eleven_turbo_v2_5",
				text:     germanText,
				wantLang: "de",
				wantSet:  true,
			},
			{
				name:     "eleven_flash_v2_5 German umlaut injects de",
				model:    "eleven_flash_v2_5",
				text:     germanText,
				wantLang: "de",
				wantSet:  true,
			},
			{
				name:     "eleven_turbo_v2_5 German tokens without umlaut injects de",
				model:    "eleven_turbo_v2_5",
				text:     germanNoUmlaut,
				wantLang: "de",
				wantSet:  true,
			},
			{
				name:    "eleven_turbo_v2_5 English does not inject language_code",
				model:   "eleven_turbo_v2_5",
				text:    englishText,
				wantSet: false,
			},
			{
				name:    "eleven_flash_v2_5 English does not inject language_code",
				model:   "eleven_flash_v2_5",
				text:    englishText,
				wantSet: false,
			},
			{
				name:    "eleven_multilingual_v2 German does NOT inject language_code",
				model:   "eleven_multilingual_v2",
				text:    germanText,
				wantSet: false,
			},
			{
				name:    "eleven_v3 German does NOT inject language_code",
				model:   "eleven_v3",
				text:    germanText,
				wantSet: false,
			},
			{
				name:     "explicit language_code param respected on eleven_v3",
				model:    "eleven_v3",
				text:     englishText,
				params:   map[string]any{"language_code": "en"},
				wantLang: "en",
				wantSet:  true,
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				_, err := p.GenerateAudio(context.Background(), AudioRequest{
					Text:   tc.text,
					Mode:   AudioTTS,
					Model:  tc.model,
					Params: tc.params,
				})
				if err != nil {
					t.Fatalf("GenerateAudio: %v", err)
				}
				mu.Lock()
				gotLang, hasLang := lastBody["language_code"]
				mu.Unlock()
				if hasLang != tc.wantSet {
					t.Fatalf("language_code present=%v (val=%v), want present=%v", hasLang, gotLang, tc.wantSet)
				}
				if tc.wantSet && gotLang != tc.wantLang {
					t.Fatalf("language_code = %v, want %q", gotLang, tc.wantLang)
				}
			})
		}
	})

	t.Run("Piper voice ID guard rejects de_DE-thorsten-high in request and config", func(t *testing.T) {
		// Guard on req.VoiceID falls back to configured ElevenLabs DefaultVoiceID.
		_, err := p.GenerateAudio(context.Background(), AudioRequest{
			Text:    "Hallo",
			Mode:    AudioTTS,
			VoiceID: "de_DE-thorsten-high",
		})
		if err != nil {
			t.Fatalf("GenerateAudio with Piper req.VoiceID: %v", err)
		}
		mu.Lock()
		gotPath := lastPath
		mu.Unlock()
		if gotPath != "/v1/text-to-speech/voice-en" {
			t.Fatalf("request path = %q, want /v1/text-to-speech/voice-en (never de_DE-thorsten-high)", gotPath)
		}

		// Guard on both req.VoiceID and cfg.DefaultVoiceID falls back to /v1/voices German voice.
		pPiperDefault := NewElevenLabs(ProviderConfig{
			BaseURL:        srv.URL + "/v1",
			APIKey:         apiKey,
			DefaultVoiceID: "de_DE-thorsten-high",
		}, WithHTTPClient(srv.Client()))

		_, err = pPiperDefault.GenerateAudio(context.Background(), AudioRequest{
			Text:    "Frohe Weihnachten!",
			Mode:    AudioTTS,
			VoiceID: "de_DE-thorsten-high",
		})
		if err != nil {
			t.Fatalf("GenerateAudio with Piper DefaultVoiceID: %v", err)
		}
		mu.Lock()
		gotPath = lastPath
		mu.Unlock()
		if gotPath != "/v1/text-to-speech/voice-de" {
			t.Fatalf("request path = %q, want /v1/text-to-speech/voice-de (auto-resolved German voice)", gotPath)
		}
	})
}

func TestElevenLabsFetchAccountInfo(t *testing.T) {
	const fullKey = "xi-full-key-123"
	const scopedKey = "xi-scoped-key-456"
	const badKey = "xi-invalid-key-789"

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := r.Header.Get("xi-api-key")
		switch r.URL.Path {
		case "/v1/user/subscription":
			switch key {
			case fullKey:
				_ = json.NewEncoder(w).Encode(map[string]any{
					"tier":                            "creator",
					"status":                          "active",
					"character_count":                 1600,
					"character_limit":                 100000,
					"next_character_count_reset_unix": 1798761600,
					"voice_limit":                     30,
				})
			case scopedKey:
				w.WriteHeader(http.StatusForbidden)
				_, _ = w.Write([]byte(`{"detail":"missing user_read permission"}`))
			default:
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(`{"detail":"invalid api key ` + key + `"}`))
			}
		case "/v1/voices":
			if key == fullKey || key == scopedKey {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"voices": []map[string]any{
						{"voice_id": "v-de", "name": "Lukas", "labels": map[string]string{"language": "de"}},
					},
				})
				return
			}
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"detail":"invalid api key ` + key + `"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	// 1. Full key returns tier, quota, remaining chars, and next reset time.
	pFull := NewElevenLabs(ProviderConfig{BaseURL: srv.URL + "/v1", APIKey: fullKey}, WithHTTPClient(srv.Client()))
	info, err := pFull.FetchAccountInfo(context.Background())
	if err != nil {
		t.Fatalf("full key FetchAccountInfo: %v", err)
	}
	if !info.Connected || info.ScopedKey || info.Tier != "creator" || info.Status != "active" || info.RemainingChars != 98400 || info.CharacterLimit != 100000 || info.VoiceLimit != 30 || info.NextResetAt == nil {
		t.Fatalf("unexpected full account info: %+v", info)
	}

	// 2. Scoped key (403 on subscription, 200 on voices) falls back cleanly.
	pScoped := NewElevenLabs(ProviderConfig{BaseURL: srv.URL + "/v1", APIKey: scopedKey}, WithHTTPClient(srv.Client()))
	infoScoped, err := pScoped.FetchAccountInfo(context.Background())
	if err != nil {
		t.Fatalf("scoped key FetchAccountInfo: %v", err)
	}
	if !infoScoped.Connected || !infoScoped.ScopedKey || infoScoped.Status != "active" {
		t.Fatalf("unexpected scoped account info: %+v", infoScoped)
	}

	// 3. Invalid key returns redacted error (never echoes key).
	pBad := NewElevenLabs(ProviderConfig{BaseURL: srv.URL + "/v1", APIKey: badKey}, WithHTTPClient(srv.Client()))
	_, err = pBad.FetchAccountInfo(context.Background())
	if err == nil {
		t.Fatal("expected error for invalid key")
	}
	if strings.Contains(err.Error(), badKey) {
		t.Fatalf("error leaked API key: %v", err)
	}
}
