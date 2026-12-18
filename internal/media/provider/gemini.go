package provider

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
)

// DefaultGeminiBaseURL is the default Google Generative Language API endpoint.
const DefaultGeminiBaseURL = "https://generativelanguage.googleapis.com"

// Gemini implements Google Imagen/Gemini image generation and Veo text-to-video
// / image-to-video generation using the x-goog-api-key header.
type Gemini struct {
	cfg    ProviderConfig
	client *http.Client
	poll   PollConfig
}

// NewGemini constructs a Google Gemini (Imagen & Veo) provider adapter.
func NewGemini(cfg ProviderConfig, opts ...Option) *Gemini {
	o := applyOptions(opts)
	if cfg.ID == "" {
		cfg.ID = "gemini"
	}
	if strings.TrimSpace(cfg.BaseURL) == "" {
		cfg.BaseURL = DefaultGeminiBaseURL
	}
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = DefaultVideoTimeout
	}
	return &Gemini{
		cfg:    cfg,
		client: newGuardedClient(timeout, cfg.AllowPrivate, o.httpClient),
		poll:   o.pollOrDefault(),
	}
}

func (p *Gemini) ID() string          { return "gemini" }
func (p *Gemini) DisplayName() string { return "Google Gemini (Imagen & Veo)" }

func (p *Gemini) Capabilities() Capabilities {
	return Capabilities{
		ID:          p.ID(),
		DisplayName: p.DisplayName(),
		Kinds:       []string{KindImage, KindVideo},
		Models: map[string][]string{
			KindImage: {"imagen-3.0-generate-002", "gemini-2.5-flash-image"},
			KindVideo: {"veo-2.0-generate-001"},
		},
		AspectRatios:         []string{"1:1", "4:3", "3:4", "16:9", "9:16"},
		MaxDurationSeconds:   8,
		SupportsImageToVideo: true,
		SupportsVoices:       false,
		AllowPrivate:         p.cfg.AllowPrivate,
	}
}

func (p *Gemini) ready() (string, error) {
	if strings.TrimSpace(p.cfg.APIKey) == "" {
		return "", fmt.Errorf("%w: gemini API key missing", ErrNotConfigured)
	}
	return validateOriginBaseURL(p.cfg.BaseURL, "/v1beta", "/v1")
}

func (p *Gemini) headers() map[string]string {
	return map[string]string{
		"x-goog-api-key": p.cfg.APIKey,
	}
}

// GenerateImage generates an image via Imagen (`:predict`) or Gemini
// (`:generateContent`) depending on the selected model name.
func (p *Gemini) GenerateImage(ctx context.Context, req ImageRequest) (Output, error) {
	baseURL, err := p.ready()
	if err != nil {
		return Output{}, err
	}
	model := strings.TrimSpace(req.Model)
	if model == "" {
		model = strings.TrimSpace(p.cfg.DefaultImageModel)
	}
	if model == "" {
		model = "imagen-3.0-generate-002"
	}

	if strings.HasPrefix(strings.ToLower(model), "gemini-") {
		return p.generateGeminiContentImage(ctx, baseURL, model, req)
	}
	return p.generateImagenImage(ctx, baseURL, model, req)
}

func (p *Gemini) generateImagenImage(ctx context.Context, baseURL, model string, req ImageRequest) (Output, error) {
	params := map[string]any{
		"sampleCount": 1,
	}
	if req.AspectRatio != "" {
		params["aspectRatio"] = req.AspectRatio
	}
	if req.NegativePrompt != "" {
		params["negativePrompt"] = req.NegativePrompt
	}
	for k, v := range req.Params {
		params[k] = v
	}
	payload := map[string]any{
		"instances":  []map[string]any{{"prompt": req.Prompt}},
		"parameters": params,
	}

	secrets := p.cfg.secrets()
	endpoint := fmt.Sprintf("%s/v1beta/models/%s:predict", baseURL, model)
	body, _, err := doJSONRequest(ctx, p.client, p.ID(), http.MethodPost, endpoint, p.headers(), payload, DefaultMaxResponseBytes, secrets...)
	if err != nil {
		return Output{}, err
	}

	var resp struct {
		Predictions []struct {
			BytesBase64Encoded string `json:"bytesBase64Encoded"`
			MIMEType           string `json:"mimeType"`
		} `json:"predictions"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return Output{}, newProviderError(p.ID(), 0, "invalid Imagen JSON response", ErrInvalidResponse, secrets...)
	}
	if len(resp.Predictions) == 0 || resp.Predictions[0].BytesBase64Encoded == "" {
		return Output{}, newProviderError(p.ID(), 0, "Imagen response contained no image", ErrInvalidResponse, secrets...)
	}
	raw, err := decodeBase64Payload(resp.Predictions[0].BytesBase64Encoded)
	if err != nil {
		return Output{}, newProviderError(p.ID(), 0, err.Error(), err, secrets...)
	}
	if int64(len(raw)) > DefaultMaxImageBytes {
		return Output{}, ErrMediaTooLarge
	}
	mime, err := validateMediaBytes(raw, KindImage)
	if err != nil {
		return Output{}, newProviderError(p.ID(), 0, err.Error(), err, secrets...)
	}
	w, h := aspectRatioToDimensions(req.AspectRatio, req.Width, req.Height)
	out := Output{
		Kind:      KindImage,
		Data:      raw,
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

func (p *Gemini) generateGeminiContentImage(ctx context.Context, baseURL, model string, req ImageRequest) (Output, error) {
	promptText := req.Prompt
	if req.NegativePrompt != "" {
		promptText = promptText + "\nAvoid: " + req.NegativePrompt
	}
	payload := map[string]any{
		"contents": []map[string]any{
			{
				"parts": []map[string]any{
					{"text": promptText},
				},
			},
		},
		"generationConfig": map[string]any{
			"responseModalities": []string{"IMAGE"},
		},
	}

	secrets := p.cfg.secrets()
	endpoint := fmt.Sprintf("%s/v1beta/models/%s:generateContent", baseURL, model)
	body, _, err := doJSONRequest(ctx, p.client, p.ID(), http.MethodPost, endpoint, p.headers(), payload, DefaultMaxResponseBytes, secrets...)
	if err != nil {
		return Output{}, err
	}

	var resp struct {
		Candidates []struct {
			Content struct {
				Parts []struct {
					InlineData *struct {
						MIMEType string `json:"mimeType"`
						Data     string `json:"data"`
					} `json:"inlineData"`
				} `json:"parts"`
			} `json:"content"`
		} `json:"candidates"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return Output{}, newProviderError(p.ID(), 0, "invalid Gemini JSON response", ErrInvalidResponse, secrets...)
	}
	for _, cand := range resp.Candidates {
		for _, part := range cand.Content.Parts {
			if part.InlineData != nil && part.InlineData.Data != "" {
				raw, err := decodeBase64Payload(part.InlineData.Data)
				if err != nil {
					return Output{}, newProviderError(p.ID(), 0, err.Error(), err, secrets...)
				}
				if int64(len(raw)) > DefaultMaxImageBytes {
					return Output{}, ErrMediaTooLarge
				}
				mime, err := validateMediaBytes(raw, KindImage)
				if err != nil {
					return Output{}, newProviderError(p.ID(), 0, err.Error(), err, secrets...)
				}
				w, h := aspectRatioToDimensions(req.AspectRatio, req.Width, req.Height)
				out := Output{
					Kind:      KindImage,
					Data:      raw,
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
		}
	}
	return Output{}, newProviderError(p.ID(), 0, "Gemini response contained no inline image", ErrInvalidResponse, secrets...)
}

// GenerateVideo generates a text-to-video or image-to-video clip using Veo's
// predictLongRunning endpoint and polls until completion.
func (p *Gemini) GenerateVideo(ctx context.Context, req VideoRequest) (Output, error) {
	baseURL, err := p.ready()
	if err != nil {
		return Output{}, err
	}
	model := strings.TrimSpace(req.Model)
	if model == "" {
		model = strings.TrimSpace(p.cfg.DefaultVideoModel)
	}
	if model == "" {
		model = "veo-2.0-generate-001"
	}
	duration := req.DurationSeconds
	if duration <= 0 {
		duration = 5
	}

	instance := map[string]any{
		"prompt": req.Prompt,
	}
	if len(req.SourceImage) > 0 {
		srcMIME := req.SourceMIME
		if srcMIME == "" {
			srcMIME = detectMIME(req.SourceImage)
		}
		if srcMIME == "" {
			srcMIME = "image/png"
		}
		instance["image"] = map[string]any{
			"bytesBase64Encoded": base64.StdEncoding.EncodeToString(req.SourceImage),
			"mimeType":           srcMIME,
		}
	}
	params := map[string]any{
		"durationSeconds": duration,
	}
	if req.AspectRatio != "" {
		params["aspectRatio"] = req.AspectRatio
	}
	if req.NegativePrompt != "" {
		params["negativePrompt"] = req.NegativePrompt
	}
	for k, v := range req.Params {
		params[k] = v
	}

	payload := map[string]any{
		"instances":  []map[string]any{instance},
		"parameters": params,
	}

	secrets := p.cfg.secrets()
	endpoint := fmt.Sprintf("%s/v1beta/models/%s:predictLongRunning", baseURL, model)
	body, _, err := doJSONRequest(ctx, p.client, p.ID(), http.MethodPost, endpoint, p.headers(), payload, DefaultMaxResponseBytes, secrets...)
	if err != nil {
		return Output{}, err
	}

	var op geminiOperation
	if err := json.Unmarshal(body, &op); err != nil {
		return Output{}, newProviderError(p.ID(), 0, "invalid Veo operation JSON", ErrInvalidResponse, secrets...)
	}

	if !op.Done {
		if op.Name == "" {
			return Output{}, newProviderError(p.ID(), 0, "Veo response missing operation name", ErrInvalidResponse, secrets...)
		}
		pollURL := baseURL + "/v1beta/" + strings.TrimLeft(op.Name, "/")
		op, err = pollOperation(ctx, p.poll, func(ctx context.Context) (geminiOperation, bool, error) {
			pollBody, _, err := doJSONRequest(ctx, p.client, p.ID(), http.MethodGet, pollURL, p.headers(), nil, DefaultMaxResponseBytes, secrets...)
			if err != nil {
				return geminiOperation{}, false, err
			}
			var cur geminiOperation
			if err := json.Unmarshal(pollBody, &cur); err != nil {
				return geminiOperation{}, false, newProviderError(p.ID(), 0, "invalid Veo poll JSON", ErrInvalidResponse, secrets...)
			}
			if cur.Error != nil {
				msg := cur.Error.Message
				if msg == "" {
					msg = "Veo operation failed"
				}
				return geminiOperation{}, false, newProviderError(p.ID(), cur.Error.Code, msg, ErrInvalidResponse, secrets...)
			}
			return cur, cur.Done, nil
		})
		if err != nil {
			return Output{}, err
		}
	}

	if op.Error != nil {
		msg := op.Error.Message
		if msg == "" {
			msg = "Veo operation failed"
		}
		return Output{}, newProviderError(p.ID(), op.Error.Code, msg, ErrInvalidResponse, secrets...)
	}

	videoURI, videoB64 := op.extractVideo()
	var data []byte
	var mime string
	switch {
	case videoB64 != "":
		raw, err := decodeBase64Payload(videoB64)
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
	case videoURI != "":
		fullURL := resolveURL(baseURL, videoURI)
		var dlErr error
		data, mime, dlErr = downloadMediaWithHeaders(ctx, p.client, fullURL, p.headers(), DefaultMaxVideoBytes, KindVideo, secrets...)
		if dlErr != nil {
			return Output{}, newProviderError(p.ID(), 0, dlErr.Error(), dlErr, secrets...)
		}
	default:
		return Output{}, newProviderError(p.ID(), 0, "Veo operation completed without video", ErrInvalidResponse, secrets...)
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

type geminiOperation struct {
	Name  string `json:"name"`
	Done  bool   `json:"done"`
	Error *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
	Response *struct {
		GenerateVideoResponse *struct {
			GeneratedSamples []struct {
				Video *struct {
					URI                string `json:"uri"`
					BytesBase64Encoded string `json:"bytesBase64Encoded"`
				} `json:"video"`
			} `json:"generatedSamples"`
			GeneratedVideos []struct {
				Video *struct {
					URI                string `json:"uri"`
					BytesBase64Encoded string `json:"bytesBase64Encoded"`
				} `json:"video"`
			} `json:"generatedVideos"`
		} `json:"generateVideoResponse"`
	} `json:"response"`
}

func (o geminiOperation) extractVideo() (uri, b64 string) {
	if o.Response == nil || o.Response.GenerateVideoResponse == nil {
		return "", ""
	}
	gvr := o.Response.GenerateVideoResponse
	for _, s := range gvr.GeneratedSamples {
		if s.Video != nil && (s.Video.URI != "" || s.Video.BytesBase64Encoded != "") {
			return s.Video.URI, s.Video.BytesBase64Encoded
		}
	}
	for _, v := range gvr.GeneratedVideos {
		if v.Video != nil && (v.Video.URI != "" || v.Video.BytesBase64Encoded != "") {
			return v.Video.URI, v.Video.BytesBase64Encoded
		}
	}
	return "", ""
}
