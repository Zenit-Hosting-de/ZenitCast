package provider

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// DefaultOpenArtBaseURL is the default OpenArt API endpoint.
const DefaultOpenArtBaseURL = "https://api.openart.ai"

// OpenArt implements text-to-image, text-to-video, and image-to-video via the
// OpenArt API.
type OpenArt struct {
	cfg    ProviderConfig
	client *http.Client
	poll   PollConfig
}

// NewOpenArt constructs an OpenArt provider adapter.
func NewOpenArt(cfg ProviderConfig, opts ...Option) *OpenArt {
	o := applyOptions(opts)
	if cfg.ID == "" {
		cfg.ID = "openart"
	}
	if strings.TrimSpace(cfg.BaseURL) == "" {
		cfg.BaseURL = DefaultOpenArtBaseURL
	}
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = DefaultVideoTimeout
	}
	return &OpenArt{
		cfg:    cfg,
		client: newGuardedClient(timeout, cfg.AllowPrivate, o.httpClient),
		poll:   o.pollOrDefault(),
	}
}

func (p *OpenArt) ID() string          { return "openart" }
func (p *OpenArt) DisplayName() string { return "OpenArt" }

func (p *OpenArt) Capabilities() Capabilities {
	return Capabilities{
		ID:          p.ID(),
		DisplayName: p.DisplayName(),
		Kinds:       []string{KindImage, KindVideo},
		Models: map[string][]string{
			KindImage: {"flux-3-pro", "kling-image-4.0", "nano-banana-3"},
			KindVideo: {"kling-4.5-preview", "kling-4.0", "flux-3.1-video", "seedance-2.6"},
		},
		AspectRatios:         []string{"1:1", "4:5", "5:4", "16:9", "9:16", "4:3", "3:4"},
		MaxDurationSeconds:   10,
		SupportsImageToVideo: true,
		SupportsVoices:       false,
		AllowPrivate:         p.cfg.AllowPrivate,
	}
}

func (p *OpenArt) ready() (string, error) {
	if strings.TrimSpace(p.cfg.APIKey) == "" {
		return "", fmt.Errorf("%w: openart API key missing", ErrNotConfigured)
	}
	return validateOriginBaseURL(p.cfg.BaseURL, "/v1")
}

func (p *OpenArt) headers() map[string]string {
	return map[string]string{
		"Authorization": "Bearer " + p.cfg.APIKey,
	}
}

// GenerateImage generates an image via OpenArt (sync or async task polling).
func (p *OpenArt) GenerateImage(ctx context.Context, req ImageRequest) (Output, error) {
	baseURL, err := p.ready()
	if err != nil {
		return Output{}, err
	}
	model := strings.TrimSpace(req.Model)
	if model == "" {
		model = strings.TrimSpace(p.cfg.DefaultImageModel)
	}
	if model == "" {
		model = "flux-3-pro"
	}
	model = UpgradeLegacyModel(p.ID(), KindImage, model)
	prompt, neg := EnhanceImagePrompt(req.Prompt, req.NegativePrompt, req.AspectRatio, ExtractVisualPreset(req.Params))
	strippedParams := StripInternalParams(req.Params)
	w, h := aspectRatioToDimensions(req.AspectRatio, req.Width, req.Height)
	payload := map[string]any{
		"model":  model,
		"prompt": prompt,
		"width":  w,
		"height": h,
	}
	if neg != "" {
		payload["negative_prompt"] = neg
	}
	if req.AspectRatio != "" {
		payload["aspect_ratio"] = req.AspectRatio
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

	data, mime, err := p.resolveMediaResponse(ctx, baseURL, "/v1/images/generations/", body, KindImage, DefaultMaxImageBytes, secrets)
	if err != nil {
		return Output{}, err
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

// GenerateVideo generates a text-to-video or image-to-video clip via OpenArt.
func (p *OpenArt) GenerateVideo(ctx context.Context, req VideoRequest) (Output, error) {
	baseURL, err := p.ready()
	if err != nil {
		return Output{}, err
	}
	model := strings.TrimSpace(req.Model)
	if model == "" {
		model = strings.TrimSpace(p.cfg.DefaultVideoModel)
	}
	if model == "" {
		model = "kling-4.5-preview"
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
	if neg != "" {
		payload["negative_prompt"] = neg
	}
	if req.AspectRatio != "" {
		payload["aspect_ratio"] = req.AspectRatio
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

	data, mime, err := p.resolveMediaResponse(ctx, baseURL, "/v1/videos/generations/", body, KindVideo, DefaultMaxVideoBytes, secrets)
	if err != nil {
		return Output{}, err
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

type openArtEnvelope struct {
	ID        string          `json:"id"`
	TaskID    string          `json:"task_id"`
	Status    string          `json:"status"`
	StatusURL string          `json:"status_url"`
	PollURL   string          `json:"poll_url"`
	Error     json.RawMessage `json:"error"`
	URL       string          `json:"url"`
	ImageURL  string          `json:"image_url"`
	VideoURL  string          `json:"video_url"`
	B64JSON   string          `json:"b64_json"`
	Data      []struct {
		URL     string `json:"url"`
		B64JSON string `json:"b64_json"`
	} `json:"data"`
	Images []struct {
		URL     string `json:"url"`
		B64JSON string `json:"b64_json"`
	} `json:"images"`
	Videos []struct {
		URL     string `json:"url"`
		B64JSON string `json:"b64_json"`
	} `json:"videos"`
}

func (e openArtEnvelope) errorMessage() string {
	raw := bytes.TrimSpace(e.Error)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return ""
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return strings.TrimSpace(s)
	}
	var obj struct {
		Message string `json:"message"`
		Error   string `json:"error"`
		Detail  string `json:"detail"`
	}
	if err := json.Unmarshal(raw, &obj); err == nil {
		for _, v := range []string{obj.Message, obj.Error, obj.Detail} {
			if trimmed := strings.TrimSpace(v); trimmed != "" {
				return trimmed
			}
		}
	}
	return strings.TrimSpace(string(raw))
}

func (e openArtEnvelope) extractInlineOrURL() (b64, mediaURL string) {
	if e.B64JSON != "" {
		return e.B64JSON, ""
	}
	if len(e.Data) > 0 {
		if e.Data[0].B64JSON != "" {
			return e.Data[0].B64JSON, ""
		}
		if e.Data[0].URL != "" {
			return "", e.Data[0].URL
		}
	}
	if len(e.Images) > 0 {
		if e.Images[0].B64JSON != "" {
			return e.Images[0].B64JSON, ""
		}
		if e.Images[0].URL != "" {
			return "", e.Images[0].URL
		}
	}
	if len(e.Videos) > 0 {
		if e.Videos[0].B64JSON != "" {
			return e.Videos[0].B64JSON, ""
		}
		if e.Videos[0].URL != "" {
			return "", e.Videos[0].URL
		}
	}
	if e.VideoURL != "" {
		return "", e.VideoURL
	}
	if e.ImageURL != "" {
		return "", e.ImageURL
	}
	if e.URL != "" {
		return "", e.URL
	}
	return "", ""
}

func (p *OpenArt) resolveMediaResponse(ctx context.Context, baseURL, statusPrefix string, initialBody []byte, expectedKind string, maxBytes int64, secrets []string) ([]byte, string, error) {
	var env openArtEnvelope
	if err := json.Unmarshal(initialBody, &env); err != nil {
		return nil, "", newProviderError(p.ID(), 0, "invalid JSON response", ErrInvalidResponse, secrets...)
	}

	if b64, mediaURL := env.extractInlineOrURL(); b64 != "" || mediaURL != "" {
		return p.materialize(ctx, baseURL, b64, mediaURL, expectedKind, maxBytes, secrets)
	}

	status := strings.ToLower(strings.TrimSpace(env.Status))
	if status == "failed" || status == "error" || status == "cancelled" || status == "canceled" {
		msg := env.errorMessage()
		if msg == "" {
			msg = "generation failed"
		}
		return nil, "", newProviderError(p.ID(), 0, msg, ErrInvalidResponse, secrets...)
	}

	taskID := env.TaskID
	if taskID == "" {
		taskID = env.ID
	}
	pollURL := env.StatusURL
	if pollURL == "" {
		pollURL = env.PollURL
	}
	if pollURL == "" && taskID != "" {
		pollURL = baseURL + statusPrefix + url.PathEscape(taskID)
	}
	if pollURL == "" {
		return nil, "", newProviderError(p.ID(), 0, "response missing media output and task id", ErrInvalidResponse, secrets...)
	}
	pollURL = resolveURL(baseURL, pollURL)
	if p.cfg.AllowPrivate && !sameOrigin(baseURL, pollURL) {
		return nil, "", newProviderError(p.ID(), 0, "cross-origin poll URL rejected when allowPrivate is enabled", ErrInvalidResponse, secrets...)
	}
	var pollHeaders map[string]string
	if sameOrigin(baseURL, pollURL) {
		pollHeaders = p.headers()
	}

	finalEnv, err := pollOperation(ctx, p.poll, func(ctx context.Context) (openArtEnvelope, bool, error) {
		body, _, err := doJSONRequest(ctx, p.client, p.ID(), http.MethodGet, pollURL, pollHeaders, nil, DefaultMaxResponseBytes, secrets...)
		if err != nil {
			return openArtEnvelope{}, false, err
		}
		var cur openArtEnvelope
		if err := json.Unmarshal(body, &cur); err != nil {
			return openArtEnvelope{}, false, newProviderError(p.ID(), 0, "invalid poll JSON response", ErrInvalidResponse, secrets...)
		}
		st := strings.ToLower(strings.TrimSpace(cur.Status))
		if st == "failed" || st == "error" || st == "cancelled" || st == "canceled" {
			msg := cur.errorMessage()
			if msg == "" {
				msg = "generation failed"
			}
			return openArtEnvelope{}, false, newProviderError(p.ID(), 0, msg, ErrInvalidResponse, secrets...)
		}
		if b64, mediaURL := cur.extractInlineOrURL(); b64 != "" || mediaURL != "" {
			return cur, true, nil
		}
		if st == "completed" || st == "succeeded" || st == "done" || st == "ready" {
			return openArtEnvelope{}, false, newProviderError(p.ID(), 0, "task completed without media output", ErrInvalidResponse, secrets...)
		}
		return openArtEnvelope{}, false, nil
	})
	if err != nil {
		return nil, "", err
	}
	b64, mediaURL := finalEnv.extractInlineOrURL()
	return p.materialize(ctx, baseURL, b64, mediaURL, expectedKind, maxBytes, secrets)
}

func (p *OpenArt) materialize(ctx context.Context, baseURL, b64, mediaURL, expectedKind string, maxBytes int64, secrets []string) ([]byte, string, error) {
	if b64 != "" {
		raw, err := decodeBase64Payload(b64)
		if err != nil {
			return nil, "", newProviderError(p.ID(), 0, err.Error(), err, secrets...)
		}
		if int64(len(raw)) > maxBytes {
			return nil, "", ErrMediaTooLarge
		}
		mime, err := validateMediaBytes(raw, expectedKind)
		if err != nil {
			return nil, "", newProviderError(p.ID(), 0, err.Error(), err, secrets...)
		}
		return raw, mime, nil
	}
	fullURL := resolveURL(baseURL, mediaURL)
	if p.cfg.AllowPrivate && !sameOrigin(baseURL, fullURL) {
		return nil, "", newProviderError(p.ID(), 0, "cross-origin media URL rejected when allowPrivate is enabled", ErrInvalidResponse, secrets...)
	}
	data, mime, err := downloadMedia(ctx, p.client, fullURL, maxBytes, expectedKind, secrets...)
	if err != nil {
		return nil, "", wrapDownloadError(p.ID(), err, secrets...)
	}
	return data, mime, nil
}
