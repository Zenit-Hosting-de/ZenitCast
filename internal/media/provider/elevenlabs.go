package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// DefaultElevenLabsBaseURL is the default ElevenLabs API endpoint.
const DefaultElevenLabsBaseURL = "https://api.elevenlabs.io"

// ElevenLabs implements optional TTS, SFX, and voice listing via xi-api-key.
type ElevenLabs struct {
	cfg    ProviderConfig
	client *http.Client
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
			KindAudio: {"eleven_v3", "eleven_v4", "eleven_v4_turbo", "eleven_flash_v2_5"},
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

func (p *ElevenLabs) generateTTS(ctx context.Context, baseURL string, req AudioRequest) (Output, error) {
	text := strings.TrimSpace(req.Text)
	if text == "" {
		text = strings.TrimSpace(req.Prompt)
	}
	if text == "" {
		return Output{}, fmt.Errorf("%w: tts text is empty", ErrInvalidResponse)
	}
	voiceID := strings.TrimSpace(req.VoiceID)
	if voiceID == "" {
		voiceID = strings.TrimSpace(p.cfg.DefaultVoiceID)
	}
	if voiceID == "" {
		return Output{}, fmt.Errorf("%w: elevenlabs voice_id missing", ErrNotConfigured)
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
	if v, ok := req.Params["stability"].(float64); ok {
		stability = v
	}
	if v, ok := req.Params["similarity_boost"].(float64); ok {
		similarityBoost = v
	}
	payload := map[string]any{
		"text":     text,
		"model_id": model,
		"voice_settings": map[string]any{
			"stability":        stability,
			"similarity_boost": similarityBoost,
		},
	}

	secrets := p.secrets()
	endpoint := baseURL + "/v1/text-to-speech/" + url.PathEscape(voiceID)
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
