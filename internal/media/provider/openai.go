package provider

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// DefaultOpenAIBaseURL is the default OpenAI API endpoint. Overridable for
// compatible gateways (LiteLLM, OpenRouter, fal.ai, etc.).
const DefaultOpenAIBaseURL = "https://api.openai.com"

var openAIDefaultVoices = []Voice{
	{ID: "alloy", Name: "Alloy", Language: "multilingual"},
	{ID: "nova", Name: "Nova", Language: "multilingual"},
	{ID: "shimmer", Name: "Shimmer", Language: "multilingual"},
	{ID: "echo", Name: "Echo", Language: "multilingual"},
	{ID: "onyx", Name: "Onyx", Language: "multilingual"},
	{ID: "fable", Name: "Fable", Language: "multilingual"},
}

// OpenAI implements image generation, TTS audio, and generic video generation
// against OpenAI and compatible HTTP gateways.
type OpenAI struct {
	cfg    ProviderConfig
	client *http.Client
	poll   PollConfig
}

// NewOpenAI constructs an OpenAI-compatible provider adapter.
func NewOpenAI(cfg ProviderConfig, opts ...Option) *OpenAI {
	o := applyOptions(opts)
	if cfg.ID == "" {
		cfg.ID = "openai"
	}
	if strings.TrimSpace(cfg.BaseURL) == "" {
		cfg.BaseURL = DefaultOpenAIBaseURL
	}
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	return &OpenAI{
		cfg:    cfg,
		client: newGuardedClient(timeout, cfg.AllowPrivate, o.httpClient),
		poll:   o.pollOrDefault(),
	}
}

func (p *OpenAI) ID() string          { return "openai" }
func (p *OpenAI) DisplayName() string { return "OpenAI & Compatible" }

func (p *OpenAI) Capabilities() Capabilities {
	return Capabilities{
		ID:          p.ID(),
		DisplayName: p.DisplayName(),
		Kinds:       []string{KindImage, KindVideo, KindAudio},
		Models: map[string][]string{
			KindImage: {"gpt-image-2.6-sunburst", "gpt-image-2.6-flare", "gpt-image-2"},
			KindVideo: {"veo-3.1-generate-preview", "kling-4.5-preview"},
			KindAudio: {"gpt-realtime-2.1-mini", "gpt-audio-1.5"},
		},
		AspectRatios:         []string{"1:1", "16:9", "9:16", "4:5", "3:2", "2:3"},
		MaxDurationSeconds:   20,
		SupportsImageToVideo: true,
		SupportsVoices:       true,
		AllowPrivate:         p.cfg.AllowPrivate,
	}
}

func (p *OpenAI) ready() (string, error) {
	if strings.TrimSpace(p.cfg.APIKey) == "" {
		return "", fmt.Errorf("%w: openai API key missing", ErrNotConfigured)
	}
	return validateOriginBaseURL(p.cfg.BaseURL, "/v1")
}

func (p *OpenAI) headers() map[string]string {
	return map[string]string{
		"Authorization": "Bearer " + p.cfg.APIKey,
	}
}

func openAISize(aspect string, w, h int) (string, int, int) {
	if w > 0 && h > 0 {
		return fmt.Sprintf("%dx%d", w, h), w, h
	}
	switch strings.TrimSpace(aspect) {
	case "16:9", "3:2", "5:4", "4:3":
		return "1536x1024", 1536, 1024
	case "9:16", "2:3", "4:5", "3:4":
		return "1024x1536", 1024, 1536
	default:
		return "1024x1024", 1024, 1024
	}
}

// GenerateImage calls /v1/images/generations and handles both b64_json and url responses.
func (p *OpenAI) GenerateImage(ctx context.Context, req ImageRequest) (Output, error) {
	baseURL, err := p.ready()
	if err != nil {
		return Output{}, err
	}
	model := strings.TrimSpace(req.Model)
	if model == "" {
		model = strings.TrimSpace(p.cfg.DefaultImageModel)
	}
	if model == "" {
		model = "gpt-image-2.6-sunburst"
	}
	model = UpgradeLegacyModel(p.ID(), KindImage, model)
	prompt, neg := EnhanceImagePrompt(req.Prompt, req.NegativePrompt, req.AspectRatio, ExtractVisualPreset(req.Params))
	if neg != "" {
		prompt = prompt + "\nAvoid: " + neg
	}
	strippedParams := StripInternalParams(req.Params)
	size, w, h := openAISize(req.AspectRatio, req.Width, req.Height)
	payload := map[string]any{
		"model":  model,
		"prompt": prompt,
		"size":   size,
		"n":      1,
	}
	if _, ok := strippedParams["quality"]; !ok {
		payload["quality"] = "high"
	}
	for k, v := range strippedParams {
		payload[k] = v
	}

	secrets := p.cfg.secrets()
	body, _, err := doJSONRequest(ctx, p.client, p.ID(), http.MethodPost,
		baseURL+"/v1/images/generations", p.headers(), payload, DefaultMaxResponseBytes, secrets...)
	if err != nil {
		return Output{}, err
	}

	var resp struct {
		Data []struct {
			B64JSON string `json:"b64_json"`
			URL     string `json:"url"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return Output{}, newProviderError(p.ID(), 0, "invalid image JSON response", ErrInvalidResponse, secrets...)
	}
	if len(resp.Data) == 0 {
		return Output{}, newProviderError(p.ID(), 0, "image response contained no data", ErrInvalidResponse, secrets...)
	}
	item := resp.Data[0]
	var data []byte
	var mime string
	switch {
	case item.B64JSON != "":
		raw, err := decodeBase64Payload(item.B64JSON)
		if err != nil {
			return Output{}, newProviderError(p.ID(), 0, err.Error(), err, secrets...)
		}
		if int64(len(raw)) > DefaultMaxImageBytes {
			return Output{}, ErrMediaTooLarge
		}
		mime, err = validateMediaBytes(raw, KindImage)
		if err != nil {
			return Output{}, newProviderError(p.ID(), 0, err.Error(), err, secrets...)
		}
		data = raw
	case item.URL != "":
		imgURL := resolveURL(baseURL, item.URL)
		if p.cfg.AllowPrivate && !sameOrigin(baseURL, imgURL) {
			return Output{}, newProviderError(p.ID(), 0, "cross-origin media URL rejected when allowPrivate is enabled", ErrInvalidResponse, secrets...)
		}
		var dlErr error
		data, mime, dlErr = downloadMedia(ctx, p.client, imgURL, DefaultMaxImageBytes, KindImage, secrets...)
		if dlErr != nil {
			return Output{}, wrapDownloadError(p.ID(), dlErr, secrets...)
		}
	default:
		return Output{}, newProviderError(p.ID(), 0, "image item contained neither b64_json nor url", ErrInvalidResponse, secrets...)
	}

	out := Output{
		Kind:      KindImage,
		Data:      data,
		MIMEType:  mime,
		Provider:  p.ID(),
		Model:     model,
		CostHint:  p.ID() + ":" + model,
		Extension: ExtensionForMIME(mime),
	}
	enrichOutput(&out)
	if out.Width <= 0 || out.Height <= 0 {
		out.Width, out.Height = w, h
	}
	return out, nil
}

// GenerateAudio calls /v1/audio/speech for TTS synthesis.
func (p *OpenAI) GenerateAudio(ctx context.Context, req AudioRequest) (Output, error) {
	baseURL, err := p.ready()
	if err != nil {
		return Output{}, err
	}
	mode := strings.ToLower(strings.TrimSpace(req.Mode))
	if mode != "" && mode != AudioTTS {
		return Output{}, fmt.Errorf("%w: openai supports tts audio only (got %q)", ErrNotSupported, mode)
	}
	input := strings.TrimSpace(req.Text)
	if input == "" {
		input = strings.TrimSpace(req.Prompt)
	}
	if input == "" {
		return Output{}, fmt.Errorf("%w: audio text is empty", ErrInvalidResponse)
	}
	model := strings.TrimSpace(req.Model)
	if model == "" {
		model = strings.TrimSpace(p.cfg.DefaultAudioModel)
	}
	if model == "" {
		model = "gpt-realtime-2.1-mini"
	}
	model = UpgradeLegacyModel(p.ID(), KindAudio, model)
	voice := strings.TrimSpace(req.VoiceID)
	if voice == "" {
		voice = strings.TrimSpace(p.cfg.DefaultVoiceID)
	}
	if voice == "" {
		voice = "alloy"
	}
	strippedParams := StripInternalParams(req.Params)
	respFormat := "mp3"
	if f, ok := strippedParams["response_format"].(string); ok && f != "" {
		respFormat = f
	}
	payload := map[string]any{
		"model":           model,
		"input":           input,
		"voice":           voice,
		"response_format": respFormat,
	}
	for k, v := range strippedParams {
		payload[k] = v
	}

	secrets := p.cfg.secrets()
	data, _, err := doBinaryRequest(ctx, p.client, p.ID(), http.MethodPost,
		baseURL+"/v1/audio/speech", p.headers(), payload, DefaultMaxAudioBytes, secrets...)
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
		CostHint:   p.ID() + ":" + model,
		Transcript: input,
		Extension:  ExtensionForMIME(mime),
	}
	enrichOutput(&out)
	return out, nil
}

// GenerateVideo calls /v1/videos/generations and handles either immediate
// media output or async status polling.
func (p *OpenAI) GenerateVideo(ctx context.Context, req VideoRequest) (Output, error) {
	baseURL, err := p.ready()
	if err != nil {
		return Output{}, err
	}
	model := strings.TrimSpace(req.Model)
	if model == "" {
		model = strings.TrimSpace(p.cfg.DefaultVideoModel)
	}
	if model == "" {
		model = "veo-3.1-generate-preview"
	}
	model = UpgradeLegacyModel(p.ID(), KindVideo, model)
	prompt, neg := EnhanceVideoPrompt(
		req.Prompt,
		req.NegativePrompt,
		req.AspectRatio,
		ExtractVisualPreset(req.Params),
		ExtractReelMode(req.Params),
	)
	strippedParams := StripInternalParams(req.Params)
	duration := req.DurationSeconds
	if duration <= 0 {
		duration = 5
	}
	payload := map[string]any{
		"model":    model,
		"prompt":   prompt,
		"duration": duration,
	}
	if req.AspectRatio != "" {
		payload["aspect_ratio"] = req.AspectRatio
	}
	if neg != "" {
		payload["negative_prompt"] = neg
	}
	if len(req.SourceImage) > 0 {
		srcMIME := req.SourceMIME
		if srcMIME == "" {
			srcMIME = detectMIME(req.SourceImage)
		}
		if srcMIME == "" {
			srcMIME = "image/png"
		}
		payload["image_url"] = "data:" + srcMIME + ";base64," + base64.StdEncoding.EncodeToString(req.SourceImage)
	}
	for k, v := range strippedParams {
		payload[k] = v
	}

	secrets := p.cfg.secrets()
	body, _, err := doJSONRequest(ctx, p.client, p.ID(), http.MethodPost,
		baseURL+"/v1/videos/generations", p.headers(), payload, DefaultMaxResponseBytes, secrets...)
	if err != nil {
		return Output{}, err
	}

	var env openArtEnvelope
	if err := json.Unmarshal(body, &env); err != nil {
		return Output{}, newProviderError(p.ID(), 0, "invalid video JSON response", ErrInvalidResponse, secrets...)
	}

	b64, mediaURL := env.extractInlineOrURL()
	if b64 == "" && mediaURL == "" {
		st := strings.ToLower(strings.TrimSpace(env.Status))
		if st == "failed" || st == "error" || st == "cancelled" || st == "canceled" {
			msg := env.errorMessage()
			if msg == "" {
				msg = "video generation failed"
			}
			return Output{}, newProviderError(p.ID(), 0, msg, ErrInvalidResponse, secrets...)
		}
		pollURL := env.StatusURL
		if pollURL == "" {
			pollURL = env.PollURL
		}
		taskID := env.TaskID
		if taskID == "" {
			taskID = env.ID
		}
		if pollURL == "" && taskID != "" {
			pollURL = baseURL + "/v1/videos/generations/" + url.PathEscape(taskID)
		}
		if pollURL == "" {
			return Output{}, newProviderError(p.ID(), 0, "video response missing output and task id", ErrInvalidResponse, secrets...)
		}
		pollURL = resolveURL(baseURL, pollURL)
		if p.cfg.AllowPrivate && !sameOrigin(baseURL, pollURL) {
			return Output{}, newProviderError(p.ID(), 0, "cross-origin poll URL rejected when allowPrivate is enabled", ErrInvalidResponse, secrets...)
		}
		var pollHeaders map[string]string
		if sameOrigin(baseURL, pollURL) {
			pollHeaders = p.headers()
		}
		finalEnv, err := pollOperation(ctx, p.poll, func(ctx context.Context) (openArtEnvelope, bool, error) {
			pb, _, err := doJSONRequest(ctx, p.client, p.ID(), http.MethodGet, pollURL, pollHeaders, nil, DefaultMaxResponseBytes, secrets...)
			if err != nil {
				return openArtEnvelope{}, false, err
			}
			var cur openArtEnvelope
			if err := json.Unmarshal(pb, &cur); err != nil {
				return openArtEnvelope{}, false, newProviderError(p.ID(), 0, "invalid video poll JSON", ErrInvalidResponse, secrets...)
			}
			cst := strings.ToLower(strings.TrimSpace(cur.Status))
			if cst == "failed" || cst == "error" || cst == "cancelled" || cst == "canceled" {
				msg := cur.errorMessage()
				if msg == "" {
					msg = "video generation failed"
				}
				return openArtEnvelope{}, false, newProviderError(p.ID(), 0, msg, ErrInvalidResponse, secrets...)
			}
			if cb, cu := cur.extractInlineOrURL(); cb != "" || cu != "" {
				return cur, true, nil
			}
			if cst == "completed" || cst == "succeeded" || cst == "done" || cst == "ready" {
				return openArtEnvelope{}, false, newProviderError(p.ID(), 0, "video job completed without media output", ErrInvalidResponse, secrets...)
			}
			return openArtEnvelope{}, false, nil
		})
		if err != nil {
			return Output{}, err
		}
		b64, mediaURL = finalEnv.extractInlineOrURL()
	}

	var data []byte
	var mime string
	switch {
	case b64 != "":
		raw, err := decodeBase64Payload(b64)
		if err != nil {
			return Output{}, newProviderError(p.ID(), 0, err.Error(), err, secrets...)
		}
		if int64(len(raw)) > DefaultMaxVideoBytes {
			return Output{}, ErrMediaTooLarge
		}
		mime, err = validateMediaBytes(raw, KindVideo)
		if err != nil {
			return Output{}, newProviderError(p.ID(), 0, err.Error(), err, secrets...)
		}
		data = raw
	case mediaURL != "":
		fullURL := resolveURL(baseURL, mediaURL)
		if p.cfg.AllowPrivate && !sameOrigin(baseURL, fullURL) {
			return Output{}, newProviderError(p.ID(), 0, "cross-origin media URL rejected when allowPrivate is enabled", ErrInvalidResponse, secrets...)
		}
		var dlErr error
		data, mime, dlErr = downloadMedia(ctx, p.client, fullURL, DefaultMaxVideoBytes, KindVideo, secrets...)
		if dlErr != nil {
			return Output{}, wrapDownloadError(p.ID(), dlErr, secrets...)
		}
	default:
		return Output{}, newProviderError(p.ID(), 0, "video response contained no media", ErrInvalidResponse, secrets...)
	}

	out := Output{
		Kind:       KindVideo,
		Data:       data,
		MIMEType:   mime,
		DurationMS: int64(req.DurationSeconds) * 1000,
		Provider:   p.ID(),
		Model:      model,
		CostHint:   p.ID() + ":" + model,
		Extension:  ExtensionForMIME(mime),
	}
	enrichOutput(&out)
	if out.DurationMS <= 0 {
		out.DurationMS = int64(duration) * 1000
	}
	return out, nil
}

// ListVoices returns the standard OpenAI TTS voices.
func (p *OpenAI) ListVoices(_ context.Context) ([]Voice, error) {
	out := make([]Voice, len(openAIDefaultVoices))
	copy(out, openAIDefaultVoices)
	return out, nil
}
