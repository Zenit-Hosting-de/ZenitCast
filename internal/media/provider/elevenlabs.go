package provider

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
)

// DefaultElevenLabsBaseURL is the default ElevenLabs API endpoint.
const DefaultElevenLabsBaseURL = "https://api.elevenlabs.io"

// defaultElevenLabsOutputFormat gives crisp 44.1 kHz / 128 kbps MP3 output for Reels.
const defaultElevenLabsOutputFormat = "mp3_44100_128"

var elevenLabsLangCodeRe = regexp.MustCompile(`^[a-z]{2}$`)

const maxElevenLabsAutoVoiceCacheEntries = 256

var (
	elevenLabsAutoVoiceMu    sync.Mutex
	elevenLabsAutoVoiceCache = make(map[string]string)
)

func elevenLabsAutoVoiceCacheKey(baseURL, apiKey string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(apiKey)))
	return strings.TrimRight(strings.TrimSpace(baseURL), "/") + "\x00" + hex.EncodeToString(sum[:])
}

// ElevenLabs implements optional TTS, SFX, and voice listing via xi-api-key.
type ElevenLabs struct {
	cfg        ProviderConfig
	client     *http.Client
	normalizer func(string) string
}

// SetTextNormalizer installs an optional speech text normalizer invoked on
// TTS input (e.g. NormalizeGermanSpeechText). Passing nil disables normalization.
func (p *ElevenLabs) SetTextNormalizer(fn func(string) string) {
	if p == nil {
		return
	}
	p.normalizer = fn
}

func isPiperCatalogVoiceID(id string) bool {
	id = strings.TrimSpace(id)
	if id == "" {
		return false
	}
	for _, spec := range PiperVoiceCatalog {
		if spec.ID == id {
			return true
		}
	}
	return false
}

// NewElevenLabs constructs an ElevenLabs audio provider adapter.
func NewElevenLabs(cfg ProviderConfig, opts ...Option) *ElevenLabs {
	o := applyOptions(opts)
	if cfg.ID == "" {
		cfg.ID = "elevenlabs"
	}
	if strings.TrimSpace(cfg.BaseURL) == "" {
		cfg.BaseURL = DefaultElevenLabsBaseURL
	}
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	return &ElevenLabs{
		cfg:    cfg,
		client: newGuardedClient(timeout, cfg.AllowPrivate, o.httpClient),
	}
}

func (p *ElevenLabs) ID() string          { return "elevenlabs" }
func (p *ElevenLabs) DisplayName() string { return "ElevenLabs" }

func (p *ElevenLabs) Capabilities() Capabilities {
	return Capabilities{
		ID:          p.ID(),
		DisplayName: p.DisplayName(),
		Kinds:       []string{KindAudio},
		Models: map[string][]string{
			KindAudio: {"eleven_v3", "eleven_multilingual_v2", "eleven_flash_v2_5", "eleven_turbo_v2_5", "eleven_v4", "eleven_v4_turbo"},
		},
		MaxDurationSeconds: 22,
		SupportsVoices:     true,
		AllowPrivate:       p.cfg.AllowPrivate,
	}
}

func (p *ElevenLabs) ready() (string, error) {
	if strings.TrimSpace(p.cfg.APIKey) == "" {
		return "", fmt.Errorf("%w: elevenlabs API key missing", ErrNotConfigured)
	}
	return validateOriginBaseURL(p.cfg.BaseURL, "/v1")
}

func (p *ElevenLabs) headers(accept string) map[string]string {
	h := map[string]string{
		"xi-api-key": strings.TrimSpace(p.cfg.APIKey),
	}
	if accept != "" {
		h["Accept"] = accept
	}
	return h
}

func (p *ElevenLabs) secrets() []string {
	out := p.cfg.secrets()
	if trimmed := strings.TrimSpace(p.cfg.APIKey); trimmed != "" {
		out = append(out, trimmed)
	}
	return out
}

// GenerateAudio generates TTS speech or sound effects via ElevenLabs.
func (p *ElevenLabs) GenerateAudio(ctx context.Context, req AudioRequest) (Output, error) {
	baseURL, err := p.ready()
	if err != nil {
		return Output{}, err
	}
	mode := strings.ToLower(strings.TrimSpace(req.Mode))
	if mode == "" {
		mode = AudioTTS
	}
	switch mode {
	case AudioTTS:
		return p.generateTTS(ctx, baseURL, req)
	case AudioSFX:
		return p.generateSFX(ctx, baseURL, req)
	default:
		return Output{}, fmt.Errorf("%w: elevenlabs does not support audio mode %q", ErrNotSupported, mode)
	}
}

// TestConnection verifies the xi-api-key live against /v1/voices.
func (p *ElevenLabs) TestConnection(ctx context.Context) (string, []string, error) {
	if _, err := p.ListVoices(ctx); err != nil {
		return "api-key", nil, err
	}
	return "api-key", p.Capabilities().Models[KindAudio], nil
}

// FetchAccountInfo retrieves non-secret subscription and character quota details from
// /v1/user/subscription. For scoped API keys without user_read permission (HTTP 401/403),
// it verifies connectivity via /v1/voices and reports Connected=true, ScopedKey=true.
func (p *ElevenLabs) FetchAccountInfo(ctx context.Context) (AccountInfo, error) {
	baseURL, err := p.ready()
	if err != nil {
		return AccountInfo{}, err
	}
	secrets := p.secrets()
	body, _, err := doJSONRequest(ctx, p.client, p.ID(), http.MethodGet,
		baseURL+"/v1/user/subscription", p.headers("application/json"), nil, 2<<20, secrets...)
	if err != nil {
		var perr *ProviderError
		if errors.As(err, &perr) && (perr.StatusCode == http.StatusUnauthorized || perr.StatusCode == http.StatusForbidden) {
			if _, verr := p.ListVoices(ctx); verr == nil {
				return AccountInfo{
					Connected: true,
					ScopedKey: true,
					Status:    "active",
				}, nil
			}
		}
		return AccountInfo{}, err
	}
	var resp struct {
		Tier           string `json:"tier"`
		Status         string `json:"status"`
		CharacterCount int    `json:"character_count"`
		CharacterLimit int    `json:"character_limit"`
		NextResetUnix  int64  `json:"next_character_count_reset_unix"`
		VoiceLimit     int    `json:"voice_limit"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return AccountInfo{}, newProviderError(p.ID(), 0, "invalid subscription JSON response", ErrInvalidResponse, secrets...)
	}
	remaining := resp.CharacterLimit - resp.CharacterCount
	if remaining < 0 {
		remaining = 0
	}
	var nextReset *time.Time
	if resp.NextResetUnix > 0 {
		t := time.Unix(resp.NextResetUnix, 0).UTC()
		nextReset = &t
	}
	return AccountInfo{
		Connected:      true,
		Tier:           strings.TrimSpace(resp.Tier),
		Status:         strings.TrimSpace(resp.Status),
		CharacterCount: resp.CharacterCount,
		CharacterLimit: resp.CharacterLimit,
		RemainingChars: remaining,
		NextResetAt:    nextReset,
		VoiceLimit:     resp.VoiceLimit,
	}, nil
}

func (p *ElevenLabs) resolveFallbackVoiceID(ctx context.Context, baseURL string) (string, error) {
	cacheKey := elevenLabsAutoVoiceCacheKey(baseURL, p.cfg.APIKey)
	elevenLabsAutoVoiceMu.Lock()
	cached := elevenLabsAutoVoiceCache[cacheKey]
	elevenLabsAutoVoiceMu.Unlock()
	if cached != "" {
		return cached, nil
	}

	voices, err := p.ListVoices(ctx)
	if err != nil {
		return "", err
	}
	if len(voices) == 0 {
		return "", fmt.Errorf("%w: elevenlabs account has no voices", ErrNotConfigured)
	}
	picked := ""
	for _, v := range voices {
		id := strings.TrimSpace(v.ID)
		if id == "" {
			continue
		}
		lang := strings.ToLower(strings.TrimSpace(v.Language))
		accent := ""
		if v.Labels != nil {
			accent = strings.ToLower(strings.TrimSpace(v.Labels["accent"]))
		}
		if lang == "de" || strings.HasPrefix(lang, "de-") || strings.Contains(accent, "german") || strings.Contains(accent, "deutsch") {
			picked = id
			break
		}
		if picked == "" {
			picked = id
		}
	}
	if picked == "" {
		return "", fmt.Errorf("%w: elevenlabs account has no usable voice_id", ErrNotConfigured)
	}
	elevenLabsAutoVoiceMu.Lock()
	if len(elevenLabsAutoVoiceCache) >= maxElevenLabsAutoVoiceCacheEntries {
		clear(elevenLabsAutoVoiceCache)
	}
	elevenLabsAutoVoiceCache[cacheKey] = picked
	elevenLabsAutoVoiceMu.Unlock()
	return picked, nil
}

func (p *ElevenLabs) generateTTS(ctx context.Context, baseURL string, req AudioRequest) (Output, error) {
	text := strings.TrimSpace(req.Text)
	if text == "" {
		text = strings.TrimSpace(req.Prompt)
	}
	if p.normalizer != nil && text != "" {
		text = strings.TrimSpace(p.normalizer(text))
	}
	if text == "" {
		return Output{}, fmt.Errorf("%w: tts text is empty", ErrInvalidResponse)
	}
	voiceID := strings.TrimSpace(req.VoiceID)
	// Never pass a local Piper catalog voice ID (e.g. de_DE-thorsten-high) to ElevenLabs.
	if isPiperCatalogVoiceID(voiceID) {
		voiceID = ""
	}
	if voiceID == "" {
		voiceID = strings.TrimSpace(p.cfg.DefaultVoiceID)
		if isPiperCatalogVoiceID(voiceID) {
			voiceID = ""
		}
	}
	if voiceID == "" {
		resolved, err := p.resolveFallbackVoiceID(ctx, baseURL)
		if err != nil {
			return Output{}, err
		}
		voiceID = resolved
	}
	model := strings.TrimSpace(req.Model)
	if model == "" {
		model = strings.TrimSpace(p.cfg.DefaultAudioModel)
	}
	if model == "" {
		model = "eleven_v3"
	}
	model = UpgradeLegacyModel("elevenlabs", KindAudio, model)

	stability := 0.5
	similarityBoost := 0.75
	useSpeakerBoost := true
	styleVal := -1.0
	switch strings.ToLower(paramString(req.Params, "voice_preset")) {
	case "reel_energetic":
		stability = 0.42
		similarityBoost = 0.80
		styleVal = 0.28
		useSpeakerBoost = true
	case "broadcast_calm":
		stability = 0.68
		similarityBoost = 0.78
		styleVal = 0.08
		useSpeakerBoost = true
	case "event_festive":
		stability = 0.45
		similarityBoost = 0.82
		styleVal = 0.32
		useSpeakerBoost = true
	}
	if v, ok := req.Params["stability"].(float64); ok && v >= 0 && v <= 1 {
		stability = v
	}
	if v, ok := req.Params["similarity_boost"].(float64); ok && v >= 0 && v <= 1 {
		similarityBoost = v
	}
	if v, ok := req.Params["use_speaker_boost"].(bool); ok {
		useSpeakerBoost = v
	}
	voiceSettings := map[string]any{
		"stability":         stability,
		"similarity_boost":  similarityBoost,
		"use_speaker_boost": useSpeakerBoost,
	}
	if v, ok := req.Params["style"].(float64); ok && v >= 0 && v <= 1 {
		styleVal = v
	}
	if styleVal >= 0 && styleVal <= 1 {
		voiceSettings["style"] = styleVal
	}
	payload := map[string]any{
		"text":           text,
		"model_id":       model,
		"voice_settings": voiceSettings,
	}
	if rawLang, ok := req.Params["language_code"].(string); ok {
		lang := strings.ToLower(strings.TrimSpace(rawLang))
		if elevenLabsLangCodeRe.MatchString(lang) {
			payload["language_code"] = lang
		}
	} else if (model == "eleven_turbo_v2_5" || model == "eleven_flash_v2_5") && looksLikeGermanSpeech(text) {
		payload["language_code"] = "de"
	}

	secrets := p.secrets()
	endpoint := baseURL + "/v1/text-to-speech/" + url.PathEscape(voiceID) + "?output_format=" + defaultElevenLabsOutputFormat
	data, _, err := doBinaryRequest(ctx, p.client, p.ID(), http.MethodPost,
		endpoint, p.headers("audio/mpeg"), payload, DefaultMaxAudioBytes, secrets...)
	if err != nil {
		return Output{}, err
	}
	mime, err := validateMediaBytes(data, KindAudio)
	if err != nil {
		return Output{}, newProviderError(p.ID(), 0, err.Error(), err, secrets...)
	}
	out := Output{
		Kind:       KindAudio,
		Data:       data,
		MIMEType:   mime,
		Provider:   p.ID(),
		Model:      model,
		CostHint:   "elevenlabs:tts",
		Transcript: text,
		Extension:  ExtensionForMIME(mime),
	}
	enrichOutput(&out)
	return out, nil
}

func (p *ElevenLabs) generateSFX(ctx context.Context, baseURL string, req AudioRequest) (Output, error) {
	prompt := strings.TrimSpace(req.Prompt)
	if prompt == "" {
		prompt = strings.TrimSpace(req.Text)
	}
	if prompt == "" {
		return Output{}, fmt.Errorf("%w: sfx prompt is empty", ErrInvalidResponse)
	}
	payload := map[string]any{
		"text": prompt,
	}
	if req.DurationSeconds > 0 {
		payload["duration_seconds"] = req.DurationSeconds
	}
	for k, v := range StripInternalParams(req.Params) {
		payload[k] = v
	}

	secrets := p.secrets()
	data, _, err := doBinaryRequest(ctx, p.client, p.ID(), http.MethodPost,
		baseURL+"/v1/sound-generation", p.headers("audio/mpeg"), payload, DefaultMaxAudioBytes, secrets...)
	if err != nil {
		return Output{}, err
	}
	mime, err := validateMediaBytes(data, KindAudio)
	if err != nil {
		return Output{}, newProviderError(p.ID(), 0, err.Error(), err, secrets...)
	}
	out := Output{
		Kind:       KindAudio,
		Data:       data,
		MIMEType:   mime,
		DurationMS: int64(req.DurationSeconds) * 1000,
		Provider:   p.ID(),
		Model:      "sound-generation",
		CostHint:   "elevenlabs:sfx",
		Extension:  ExtensionForMIME(mime),
	}
	enrichOutput(&out)
	return out, nil
}

// ListVoices fetches available voices from ElevenLabs /v1/voices.
func (p *ElevenLabs) ListVoices(ctx context.Context) ([]Voice, error) {
	baseURL, err := p.ready()
	if err != nil {
		return nil, err
	}
	secrets := p.secrets()
	body, _, err := doJSONRequest(ctx, p.client, p.ID(), http.MethodGet,
		baseURL+"/v1/voices", p.headers("application/json"), nil, 8<<20, secrets...)
	if err != nil {
		return nil, err
	}
	var resp struct {
		Voices []struct {
			VoiceID    string            `json:"voice_id"`
			Name       string            `json:"name"`
			PreviewURL string            `json:"preview_url"`
			Labels     map[string]string `json:"labels"`
		} `json:"voices"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, newProviderError(p.ID(), 0, "invalid voices JSON response", ErrInvalidResponse, secrets...)
	}
	out := make([]Voice, 0, len(resp.Voices))
	for _, v := range resp.Voices {
		lang := ""
		if v.Labels != nil {
			lang = v.Labels["language"]
		}
		out = append(out, Voice{
			ID:         v.VoiceID,
			Name:       v.Name,
			Language:   lang,
			PreviewURL: v.PreviewURL,
			Labels:     v.Labels,
		})
	}
	return out, nil
}

func looksLikeGermanSpeech(s string) bool {
	low := " " + strings.ToLower(s) + " "
	if strings.ContainsAny(low, "äöüß") {
		return true
	}
	hits := 0
	for _, tok := range []string{" der ", " die ", " das ", " und ", " mit ", " für ", " ist ", " auf ", " dein ", " deine ", " jetzt ", " server ", " bei ", " von ", " zu "} {
		if strings.Contains(low, tok) {
			hits++
			if hits >= 2 {
				return true
			}
		}
	}
	return false
}
