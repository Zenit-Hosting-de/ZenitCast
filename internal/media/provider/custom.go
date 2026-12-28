package provider

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
)

// Custom implements a flexible self-hosted / ComfyUI / webhook media provider.
// Private/LAN addresses are blocked by netguard unless cfg.AllowPrivate is true.
type Custom struct {
	cfg    ProviderConfig
	client *http.Client
	poll   PollConfig
}

// NewCustom constructs a custom webhook / ComfyUI provider adapter.
func NewCustom(cfg ProviderConfig, opts ...Option) *Custom {
	o := applyOptions(opts)
	if cfg.ID == "" {
		cfg.ID = "custom"
	}
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = DefaultVideoTimeout
	}
	client := newGuardedClient(timeout, cfg.AllowPrivate, o.httpClient)
	if headerName := cfg.extraString("authHeader"); headerName != "" {
		client = withExtraRedirectStrip(client, headerName)
	}
	return &Custom{
		cfg:    cfg,
		client: client,
		poll:   o.pollOrDefault(),
	}
}

func (p *Custom) ID() string          { return "custom" }
func (p *Custom) DisplayName() string { return "Custom / ComfyUI / Webhook" }

func (p *Custom) Capabilities() Capabilities {
	return Capabilities{
		ID:                   p.ID(),
		DisplayName:          p.DisplayName(),
		Kinds:                []string{KindImage, KindVideo, KindAudio},
		AspectRatios:         []string{"1:1", "4:5", "5:4", "16:9", "9:16", "4:3", "3:4"},
		MaxDurationSeconds:   60,
		SupportsImageToVideo: true,
		SupportsVoices:       false,
		AllowPrivate:         p.cfg.AllowPrivate,
	}
}

func (p *Custom) headers() map[string]string {
	h := map[string]string{}
	if strings.TrimSpace(p.cfg.APIKey) != "" {
		headerName := p.cfg.extraString("authHeader")
		if headerName == "" {
			headerName = "Authorization"
		}
		prefix := p.cfg.extraString("authPrefix")
		if prefix == "" && strings.EqualFold(headerName, "Authorization") {
			prefix = "Bearer "
		} else if prefix != "" && !strings.HasSuffix(prefix, " ") {
			prefix += " "
		}
		h[headerName] = prefix + p.cfg.APIKey
	}
	return h
}

func (p *Custom) endpoint(baseURL, kind string) string {
	if p.cfg.extraBool("exactUrl") {
		return baseURL
	}
	var path string
	switch kind {
	case KindImage:
		path = p.cfg.extraString("imagePath")
		if path == "" {
			path = "/generate/image"
		}
	case KindVideo:
		path = p.cfg.extraString("videoPath")
		if path == "" {
			path = "/generate/video"
		}
	case KindAudio:
		path = p.cfg.extraString("audioPath")
		if path == "" {
			path = "/generate/audio"
		}
	}
	return baseURL + "/" + strings.TrimLeft(path, "/")
}

func (p *Custom) GenerateImage(ctx context.Context, req ImageRequest) (Output, error) {
	baseURL, err := validateBaseURL(p.cfg.BaseURL)
	if err != nil {
		return Output{}, err
	}
	model := strings.TrimSpace(req.Model)
	if model == "" {
		model = strings.TrimSpace(p.cfg.DefaultImageModel)
	}
	w, h := aspectRatioToDimensions(req.AspectRatio, req.Width, req.Height)
	payload := map[string]any{
		"kind":   KindImage,
		"prompt": req.Prompt,
		"width":  w,
		"height": h,
	}
	if model != "" {
		payload["model"] = model
	}
	if req.NegativePrompt != "" {
		payload["negative_prompt"] = req.NegativePrompt
	}
	if req.AspectRatio != "" {
		payload["aspect_ratio"] = req.AspectRatio
	}
	for k, v := range StripInternalParams(req.Params) {
		payload[k] = v
	}

	data, mime, err := p.execute(ctx, baseURL, KindImage, payload, DefaultMaxImageBytes)
	if err != nil {
		return Output{}, err
	}
	return Output{
		Kind:      KindImage,
		Data:      data,
		MIMEType:  mime,
		Width:     w,
		Height:    h,
		Provider:  p.ID(),
		Model:     model,
		Extension: ExtensionForMIME(mime),
	}, nil
}

func (p *Custom) GenerateVideo(ctx context.Context, req VideoRequest) (Output, error) {
	baseURL, err := validateBaseURL(p.cfg.BaseURL)
	if err != nil {
		return Output{}, err
	}
	model := strings.TrimSpace(req.Model)
	if model == "" {
		model = strings.TrimSpace(p.cfg.DefaultVideoModel)
	}
	payload := map[string]any{
		"kind":   KindVideo,
		"prompt": req.Prompt,
	}
	if model != "" {
		payload["model"] = model
	}
	if req.NegativePrompt != "" {
		payload["negative_prompt"] = req.NegativePrompt
	}
	if req.AspectRatio != "" {
		payload["aspect_ratio"] = req.AspectRatio
	}
	if req.DurationSeconds > 0 {
		payload["duration_seconds"] = req.DurationSeconds
	}
	if len(req.SourceImage) > 0 {
		srcMIME := req.SourceMIME
		if srcMIME == "" {
			srcMIME = detectMIME(req.SourceImage)
		}
		if srcMIME == "" {
			srcMIME = "image/png"
		}
		payload["source_image"] = "data:" + srcMIME + ";base64," + base64.StdEncoding.EncodeToString(req.SourceImage)
	}
	for k, v := range StripInternalParams(req.Params) {
		payload[k] = v
	}

	data, mime, err := p.execute(ctx, baseURL, KindVideo, payload, DefaultMaxVideoBytes)
	if err != nil {
		return Output{}, err
	}
	return Output{
		Kind:       KindVideo,
		Data:       data,
		MIMEType:   mime,
		DurationMS: int64(req.DurationSeconds) * 1000,
		Provider:   p.ID(),
		Model:      model,
		Extension:  ExtensionForMIME(mime),
	}, nil
}

func (p *Custom) GenerateAudio(ctx context.Context, req AudioRequest) (Output, error) {
	baseURL, err := validateBaseURL(p.cfg.BaseURL)
	if err != nil {
		return Output{}, err
	}
	model := strings.TrimSpace(req.Model)
	if model == "" {
		model = strings.TrimSpace(p.cfg.DefaultAudioModel)
	}
	payload := map[string]any{
		"kind":   KindAudio,
		"prompt": req.Prompt,
		"text":   req.Text,
		"mode":   req.Mode,
	}
	if model != "" {
		payload["model"] = model
	}
	if req.VoiceID != "" {
		payload["voice_id"] = req.VoiceID
	}
	if req.DurationSeconds > 0 {
		payload["duration_seconds"] = req.DurationSeconds
	}
	for k, v := range StripInternalParams(req.Params) {
		payload[k] = v
	}

	data, mime, err := p.execute(ctx, baseURL, KindAudio, payload, DefaultMaxAudioBytes)
	if err != nil {
		return Output{}, err
	}
	return Output{
		Kind:       KindAudio,
		Data:       data,
		MIMEType:   mime,
		DurationMS: int64(req.DurationSeconds) * 1000,
		Provider:   p.ID(),
		Model:      model,
		Transcript: req.Text,
		Extension:  ExtensionForMIME(mime),
	}, nil
}

type customEnvelope struct {
	ID          string `json:"id"`
	JobID       string `json:"job_id"`
	TaskID      string `json:"task_id"`
	Status      string `json:"status"`
	StatusURL   string `json:"status_url"`
	PollURL     string `json:"poll_url"`
	Error       string `json:"error"`
	URL         string `json:"url"`
	OutputURL   string `json:"output_url"`
	ImageURL    string `json:"image_url"`
	VideoURL    string `json:"video_url"`
	AudioURL    string `json:"audio_url"`
	B64JSON     string `json:"b64_json"`
	ImageBase64 string `json:"image_base64"`
	VideoBase64 string `json:"video_base64"`
	AudioBase64 string `json:"audio_base64"`
	Data        any    `json:"data"`
	Outputs     []struct {
		URL     string `json:"url"`
		B64JSON string `json:"b64_json"`
		Data    string `json:"data"`
	} `json:"outputs"`
}

func (e customEnvelope) extract() (b64, mediaURL string) {
	for _, s := range []string{e.B64JSON, e.ImageBase64, e.VideoBase64, e.AudioBase64} {
		if s != "" {
			return s, ""
		}
	}
	for _, s := range []string{e.URL, e.OutputURL, e.ImageURL, e.VideoURL, e.AudioURL} {
		if s != "" {
			return "", s
		}
	}
	for _, o := range e.Outputs {
		if o.B64JSON != "" {
			return o.B64JSON, ""
		}
		if o.Data != "" {
			return o.Data, ""
		}
		if o.URL != "" {
			return "", o.URL
		}
	}
	switch d := e.Data.(type) {
	case string:
		if d != "" {
			return d, ""
		}
	case []any:
		if len(d) > 0 {
			if m, ok := d[0].(map[string]any); ok {
				if s, ok := m["b64_json"].(string); ok && s != "" {
					return s, ""
				}
				if s, ok := m["url"].(string); ok && s != "" {
					return "", s
				}
			}
		}
	}
	return "", ""
}

func (p *Custom) execute(ctx context.Context, baseURL, expectedKind string, payload map[string]any, maxBytes int64) ([]byte, string, error) {
	secrets := p.cfg.secrets()
	raw, contentType, err := doBinaryRequest(ctx, p.client, p.ID(), http.MethodPost,
		p.endpoint(baseURL, expectedKind), p.headers(), payload, maxBytes, secrets...)
	if err != nil {
		return nil, "", err
	}

	// Support direct binary media responses when the body is not JSON.
	if !strings.Contains(strings.ToLower(contentType), "json") && detectMIME(raw) != "" {
		mime, err := validateMediaBytes(raw, expectedKind)
		if err != nil {
			return nil, "", newProviderError(p.ID(), 0, err.Error(), err, secrets...)
		}
		return raw, mime, nil
	}

	var env customEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		// Could still be raw binary served without proper Content-Type header.
		if mime, mErr := validateMediaBytes(raw, expectedKind); mErr == nil {
			return raw, mime, nil
		}
		return nil, "", newProviderError(p.ID(), 0, "invalid custom provider response", ErrInvalidResponse, secrets...)
	}

	if b64, mediaURL := env.extract(); b64 != "" || mediaURL != "" {
		return p.materialize(ctx, baseURL, b64, mediaURL, expectedKind, maxBytes, secrets)
	}

	status := strings.ToLower(strings.TrimSpace(env.Status))
	if status == "failed" || status == "error" || status == "cancelled" {
		msg := env.Error
		if msg == "" {
			msg = "custom generation failed"
		}
		return nil, "", newProviderError(p.ID(), 0, msg, ErrInvalidResponse, secrets...)
	}

	pollURL := env.StatusURL
	if pollURL == "" {
		pollURL = env.PollURL
	}
	rawJobID := env.JobID
	if rawJobID == "" {
		rawJobID = env.TaskID
	}
	if rawJobID == "" {
		rawJobID = env.ID
	}
	if pollURL == "" && rawJobID != "" {
		jobID := strings.TrimSpace(rawJobID)
		if jobID == "" || jobID == "." || jobID == ".." {
			return nil, "", newProviderError(p.ID(), 0, "invalid custom job id", ErrInvalidResponse, secrets...)
		}
		statusPath := p.cfg.extraString("statusPath")
		if statusPath == "" {
			statusPath = "/status/{id}"
		}
		parts := strings.SplitN(statusPath, "?", 2)
		replaced := strings.ReplaceAll(parts[0], "{id}", url.PathEscape(jobID))
		if len(parts) == 2 {
			replaced += "?" + strings.ReplaceAll(parts[1], "{id}", url.QueryEscape(jobID))
		}
		pollURL = baseURL + "/" + strings.TrimLeft(replaced, "/")
	}
	if pollURL == "" {
		return nil, "", newProviderError(p.ID(), 0, "custom response missing output and status url", ErrInvalidResponse, secrets...)
	}
	pollURL = resolveURL(baseURL, pollURL)
	if p.cfg.AllowPrivate && !sameOrigin(baseURL, pollURL) {
		return nil, "", newProviderError(p.ID(), 0, "cross-origin poll URL rejected when allowPrivate is enabled", ErrInvalidResponse, secrets...)
	}
	var pollHeaders map[string]string
	if sameOrigin(baseURL, pollURL) {
		pollHeaders = p.headers()
	}

	finalEnv, err := pollOperation(ctx, p.poll, func(ctx context.Context) (customEnvelope, bool, error) {
		pb, _, err := doJSONRequest(ctx, p.client, p.ID(), http.MethodGet, pollURL, pollHeaders, nil, DefaultMaxResponseBytes, secrets...)
		if err != nil {
			return customEnvelope{}, false, err
		}
		var cur customEnvelope
		if err := json.Unmarshal(pb, &cur); err != nil {
			return customEnvelope{}, false, newProviderError(p.ID(), 0, "invalid custom poll response", ErrInvalidResponse, secrets...)
		}
		st := strings.ToLower(strings.TrimSpace(cur.Status))
		if st == "failed" || st == "error" || st == "cancelled" {
			msg := cur.Error
			if msg == "" {
				msg = "custom generation failed"
			}
			return customEnvelope{}, false, newProviderError(p.ID(), 0, msg, ErrInvalidResponse, secrets...)
		}
		if cb, cu := cur.extract(); cb != "" || cu != "" {
			return cur, true, nil
		}
		if st == "completed" || st == "succeeded" || st == "done" || st == "ready" {
			return customEnvelope{}, false, newProviderError(p.ID(), 0, "custom job completed without output", ErrInvalidResponse, secrets...)
		}
		return customEnvelope{}, false, nil
	})
	if err != nil {
		return nil, "", err
	}
	b64, mediaURL := finalEnv.extract()
	return p.materialize(ctx, baseURL, b64, mediaURL, expectedKind, maxBytes, secrets)
}

func (p *Custom) materialize(ctx context.Context, baseURL, b64, mediaURL, expectedKind string, maxBytes int64, secrets []string) ([]byte, string, error) {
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
	var dlHeaders map[string]string
	if sameOrigin(baseURL, fullURL) {
		dlHeaders = p.headers()
	}
	data, mime, err := downloadMediaWithHeaders(ctx, p.client, fullURL, dlHeaders, maxBytes, expectedKind, secrets...)
	if err != nil {
		return nil, "", wrapDownloadError(p.ID(), err, secrets...)
	}
	return data, mime, nil
}
