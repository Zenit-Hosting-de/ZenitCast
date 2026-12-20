package provider

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

var (
	gcpProjectIDRe = regexp.MustCompile(`^[a-z][a-z0-9-]{4,29}$`)
	gcpLocationRe  = regexp.MustCompile(`^[a-z0-9-]{2,32}$`)
)

const (
	// DefaultGeminiBaseURL is the default Google Generative Language API endpoint.
	DefaultGeminiBaseURL = "https://generativelanguage.googleapis.com"
	// DefaultGCPLocation is the default Vertex AI region for OAuth routing.
	DefaultGCPLocation = "us-central1"
	// DefaultGeminiImageModel is the default Nano Banana / Gemini image generation model.
	DefaultGeminiImageModel = "gemini-nano-banana-3"
	// DefaultVeoModel is the default Veo model for video generation.
	DefaultVeoModel = "veo-3.1-generate-preview"

	testConnectionTimeout = 15 * time.Second
	maxTestModels         = 20
)

// Gemini implements Google Flow (Nano Banana / Gemini image generation and
// Veo 3.1 / Gemini Omni video generation) over either the
// Gemini API or Vertex AI OAuth.
type Gemini struct {
	cfg    ProviderConfig
	client *http.Client
	poll   PollConfig
}

type geminiEndpointTarget struct {
	baseURL  string
	isVertex bool
	location string
	project  string
}

func (t geminiEndpointTarget) modelURL(model, action string) string {
	escapedModel := url.PathEscape(model)
	if t.isVertex {
		return fmt.Sprintf("%s/v1/projects/%s/locations/%s/publishers/google/models/%s:%s",
			t.baseURL,
			url.PathEscape(t.project),
			url.PathEscape(t.location),
			escapedModel,
			action,
		)
	}
	return fmt.Sprintf("%s/v1beta/models/%s:%s", t.baseURL, escapedModel, action)
}

// NewGemini constructs a Google Flow (Nano Banana & Veo) provider adapter.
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
func (p *Gemini) DisplayName() string { return "Google Flow (Nano Banana & Veo)" }

func (p *Gemini) Capabilities() Capabilities {
	return Capabilities{
		ID:          p.ID(),
		DisplayName: p.DisplayName(),
		Kinds:       []string{KindImage, KindVideo},
		Models: map[string][]string{
			KindImage: {
				"gemini-nano-banana-3",
				"gemini-3-pro-image",
				"gemini-3.1-flash-image",
				"gemini-nano-banana-2.1",
			},
			KindVideo: {
				"veo-3.1-generate-preview",
				"veo-3.1-fast-generate-preview",
				"veo-3.1-lite-generate-preview",
				"gemini-omni-1.2-flash",
			},
		},
		AspectRatios:         []string{"9:16", "4:5", "1:1", "16:9", "4:3", "3:4"},
		MaxDurationSeconds:   8,
		SupportsImageToVideo: true,
		SupportsVoices:       false,
		AllowPrivate:         p.cfg.AllowPrivate,
	}
}

func isDefaultGeminiBaseURL(raw string) bool {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return true
	}
	origin, err := validateOriginBaseURL(trimmed, "/v1beta", "/v1")
	if err != nil {
		return false
	}
	return strings.EqualFold(origin, DefaultGeminiBaseURL)
}

func (p *Gemini) ready() (geminiEndpointTarget, error) {
	accessToken := strings.TrimSpace(p.cfg.AccessToken)
	apiKey := strings.TrimSpace(p.cfg.APIKey)
	if accessToken == "" && apiKey == "" {
		return geminiEndpointTarget{}, fmt.Errorf("%w: gemini OAuth token and API key missing", ErrNotConfigured)
	}
	project := strings.TrimSpace(p.cfg.GCPProjectID)
	if accessToken != "" && project != "" && isDefaultGeminiBaseURL(p.cfg.BaseURL) {
		if !gcpProjectIDRe.MatchString(project) {
			return geminiEndpointTarget{}, fmt.Errorf("%w: invalid GCP project ID", ErrNotConfigured)
		}
		loc := strings.TrimSpace(p.cfg.GCPLocation)
		if loc == "" {
			loc = DefaultGCPLocation
		}
		if !gcpLocationRe.MatchString(loc) {
			return geminiEndpointTarget{}, fmt.Errorf("%w: invalid GCP location", ErrNotConfigured)
		}
		vertexBase := fmt.Sprintf("https://%s-aiplatform.googleapis.com", loc)
		validated, err := validateOriginBaseURL(vertexBase, "/v1")
		if err != nil {
			return geminiEndpointTarget{}, err
		}
		return geminiEndpointTarget{
			baseURL:  validated,
			isVertex: true,
			location: loc,
			project:  project,
		}, nil
	}
	baseURL, err := validateOriginBaseURL(p.cfg.BaseURL, "/v1beta", "/v1")
	if err != nil {
		return geminiEndpointTarget{}, err
	}
	return geminiEndpointTarget{baseURL: baseURL}, nil
}

func (p *Gemini) headers() map[string]string {
	if tok := strings.TrimSpace(p.cfg.AccessToken); tok != "" {
		h := map[string]string{
			"Authorization": "Bearer " + tok,
		}
		if proj := strings.TrimSpace(p.cfg.GCPProjectID); proj != "" {
			h["x-goog-user-project"] = proj
		}
		return h
	}
	return map[string]string{
		"x-goog-api-key": strings.TrimSpace(p.cfg.APIKey),
	}
}

func (p *Gemini) secrets() []string {
	s := p.cfg.secrets()
	if trimmed := strings.TrimSpace(p.cfg.APIKey); trimmed != "" {
		s = append(s, trimmed)
	}
	if trimmed := strings.TrimSpace(p.cfg.AccessToken); trimmed != "" {
		s = append(s, trimmed)
	}
	return s
}

// TestConnection verifies credentials and reachability against Gemini without generating media.
func (p *Gemini) TestConnection(ctx context.Context) (authMode string, models []string, err error) {
	accessToken := strings.TrimSpace(p.cfg.AccessToken)
	apiKey := strings.TrimSpace(p.cfg.APIKey)
	switch {
	case accessToken != "":
		authMode = "oauth"
	case apiKey != "":
		authMode = "api_key"
	default:
		return "none", nil, fmt.Errorf("%w: gemini OAuth token and API key missing", ErrNotConfigured)
	}

	target, err := p.ready()
	if err != nil {
		return authMode, nil, err
	}

	if ctx == nil {
		ctx = context.Background()
	}
	probeCtx, cancel := context.WithTimeout(ctx, testConnectionTimeout)
	defer cancel()

	endpoint := fmt.Sprintf("%s/v1beta/models?pageSize=%d", target.baseURL, maxTestModels)
	if target.isVertex {
		endpoint = fmt.Sprintf("%s/v1/projects/%s/locations/%s/models?pageSize=1",
			target.baseURL,
			url.PathEscape(target.project),
			url.PathEscape(target.location),
		)
	}

	secrets := p.secrets()
	body, _, err := doJSONRequest(probeCtx, p.client, p.ID(), http.MethodGet, endpoint, p.headers(), nil, DefaultMaxResponseBytes, secrets...)
	if err != nil {
		var pe *ProviderError
		if errors.As(err, &pe) && pe.StatusCode > 0 {
			detail := strings.TrimSpace(pe.Message)
			withDetail := func(base string) string {
				if detail == "" {
					return base
				}
				return base + ": " + detail
			}
			switch pe.StatusCode {
			case http.StatusUnauthorized:
				return authMode, nil, newProviderError(p.ID(), pe.StatusCode, withDetail("Authentifizierung fehlgeschlagen (HTTP 401) — API-Key oder OAuth-Token prüfen"), pe.Err, secrets...)
			case http.StatusForbidden:
				return authMode, nil, newProviderError(p.ID(), pe.StatusCode, withDetail("Zugriff verweigert (HTTP 403) — Berechtigungen, API-Aktivierung oder Abrechnung prüfen"), pe.Err, secrets...)
			case http.StatusNotFound:
				return authMode, nil, newProviderError(p.ID(), pe.StatusCode, withDetail("Endpunkt nicht gefunden (HTTP 404) — Base-URL prüfen"), pe.Err, secrets...)
			case http.StatusTooManyRequests:
				return authMode, nil, newProviderError(p.ID(), pe.StatusCode, withDetail("Rate-Limit erreicht (HTTP 429) — Kontingent prüfen oder später erneut versuchen"), ErrRateLimited, secrets...)
			default:
				if pe.StatusCode >= 500 {
					return authMode, nil, newProviderError(p.ID(), pe.StatusCode, withDetail(fmt.Sprintf("Google-API vorübergehend nicht erreichbar (HTTP %d)", pe.StatusCode)), pe.Err, secrets...)
				}
				return authMode, nil, newProviderError(p.ID(), pe.StatusCode, withDetail(fmt.Sprintf("Verbindungstest fehlgeschlagen (HTTP %d)", pe.StatusCode)), pe.Err, secrets...)
			}
		}
		if errors.Is(err, context.DeadlineExceeded) {
			return authMode, nil, newProviderError(p.ID(), 0, "Zeitüberschreitung beim Verbindungstest zu Gemini", err, secrets...)
		}
		if errors.Is(err, context.Canceled) {
			return authMode, nil, err
		}
		return authMode, nil, newProviderError(p.ID(), 0, "Gemini-Endpunkt nicht erreichbar: "+err.Error(), err, secrets...)
	}

	var resp struct {
		Models []struct {
			Name string `json:"name"`
		} `json:"models"`
		PublisherModels []struct {
			Name string `json:"name"`
		} `json:"publisherModels"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return authMode, nil, newProviderError(p.ID(), 0, "invalid Gemini models JSON response", ErrInvalidResponse, secrets...)
	}

	for _, m := range resp.Models {
		name := strings.TrimPrefix(strings.TrimSpace(m.Name), "models/")
		if name == "" {
			continue
		}
		models = append(models, name)
		if len(models) >= maxTestModels {
			return authMode, models, nil
		}
	}
	for _, m := range resp.PublisherModels {
		name := strings.TrimPrefix(strings.TrimSpace(m.Name), "publishers/google/models/")
		name = strings.TrimPrefix(name, "models/")
		if name == "" {
			continue
		}
		models = append(models, name)
		if len(models) >= maxTestModels {
			return authMode, models, nil
		}
	}
	if target.isVertex && len(models) == 0 {
		caps := p.Capabilities()
		for _, kind := range []string{KindImage, KindVideo} {
			for _, name := range caps.Models[kind] {
				models = append(models, name)
				if len(models) >= maxTestModels {
					return authMode, models, nil
				}
			}
		}
	}
	return authMode, models, nil
}

// GenerateImage generates an image via Nano Banana / Gemini (`:generateContent`)
// or a custom non-Gemini `:predict` model depending on the selected model name.
func (p *Gemini) GenerateImage(ctx context.Context, req ImageRequest) (Output, error) {
	target, err := p.ready()
	if err != nil {
		return Output{}, err
	}
	model := strings.TrimSpace(req.Model)
	if model == "" {
		model = strings.TrimSpace(p.cfg.DefaultImageModel)
	}
	if model == "" {
		model = DefaultGeminiImageModel
	}
	model = UpgradeLegacyModel("gemini", KindImage, model)

	prompt, negPrompt := EnhanceImagePrompt(req.Prompt, req.NegativePrompt, req.AspectRatio, ExtractVisualPreset(req.Params))
	req.Prompt = prompt
	req.NegativePrompt = negPrompt
	req.Params = StripInternalParams(req.Params)

	if strings.HasPrefix(strings.ToLower(model), "gemini-") {
		return p.generateGeminiContentImage(ctx, target, model, req)
	}
	return p.generateImagenImage(ctx, target, model, req)
}

func (p *Gemini) generateImagenImage(ctx context.Context, target geminiEndpointTarget, model string, req ImageRequest) (Output, error) {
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

	secrets := p.secrets()
	endpoint := target.modelURL(model, "predict")
	EmitProgress(ctx, ProgressUpdate{
		Stage:       "requesting",
		Message:     fmt.Sprintf("Bildanfrage an %s wird gesendet", model),
		ProgressPct: 5,
	})
	body, _, err := doJSONRequest(ctx, p.client, p.ID(), http.MethodPost, endpoint, p.headers(), payload, DefaultMaxResponseBytes, secrets...)
	if err != nil {
		return Output{}, err
	}
	EmitProgress(ctx, ProgressUpdate{
		Stage:       "decoding",
		Message:     "Bilddaten werden dekodiert",
		ProgressPct: 95,
	})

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

func (p *Gemini) generateGeminiContentImage(ctx context.Context, target geminiEndpointTarget, model string, req ImageRequest) (Output, error) {
	promptText := req.Prompt
	if req.NegativePrompt != "" {
		promptText = promptText + "\nAvoid: " + req.NegativePrompt
	}

	parts := make([]map[string]any, 0, 2)
	if len(req.SourceImage) > 0 {
		srcMIME := strings.TrimSpace(req.SourceMIME)
		if srcMIME == "" {
			srcMIME = detectMIME(req.SourceImage)
		}
		if srcMIME == "" {
			srcMIME = "image/png"
		}
		parts = append(parts, map[string]any{
			"inlineData": map[string]any{
				"mimeType": srcMIME,
				"data":     base64.StdEncoding.EncodeToString(req.SourceImage),
			},
		})
	}
	parts = append(parts, map[string]any{"text": promptText})

	genConfig := map[string]any{
		"responseModalities": []string{"IMAGE"},
	}
	if ar := strings.TrimSpace(req.AspectRatio); ar != "" {
		genConfig["imageConfig"] = map[string]any{
			"aspectRatio": ar,
		}
	}

	payload := map[string]any{
		"contents": []map[string]any{
			{
				"role":  "user",
				"parts": parts,
			},
		},
		"generationConfig": genConfig,
	}

	secrets := p.secrets()
	endpoint := target.modelURL(model, "generateContent")
	EmitProgress(ctx, ProgressUpdate{
		Stage:       "requesting",
		Message:     fmt.Sprintf("Bildanfrage an %s wird gesendet", model),
		ProgressPct: 5,
	})
	body, _, err := doJSONRequest(ctx, p.client, p.ID(), http.MethodPost, endpoint, p.headers(), payload, DefaultMaxResponseBytes, secrets...)
	if err != nil {
		return Output{}, err
	}
	EmitProgress(ctx, ProgressUpdate{
		Stage:       "decoding",
		Message:     "Bilddaten werden dekodiert",
		ProgressPct: 95,
	})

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
	target, err := p.ready()
	if err != nil {
		return Output{}, err
	}
	model := strings.TrimSpace(req.Model)
	if model == "" {
		model = strings.TrimSpace(p.cfg.DefaultVideoModel)
	}
	if model == "" {
		model = DefaultVeoModel
	}
	model = UpgradeLegacyModel("gemini", KindVideo, model)

	prompt, negPrompt := EnhanceVideoPrompt(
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

	instance := map[string]any{
		"prompt": prompt,
	}
	if len(req.SourceImage) > 0 {
		srcMIME := strings.TrimSpace(req.SourceMIME)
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
	if negPrompt != "" {
		params["negativePrompt"] = negPrompt
	}
	for k, v := range strippedParams {
		params[k] = v
	}

	payload := map[string]any{
		"instances":  []map[string]any{instance},
		"parameters": params,
	}

	secrets := p.secrets()
	endpoint := target.modelURL(model, "predictLongRunning")
	EmitProgress(ctx, ProgressUpdate{
		Stage:       "requesting",
		Message:     fmt.Sprintf("Videoanfrage an %s wird gesendet", model),
		ProgressPct: 5,
	})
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
		opName := op.Name
		var pollMethod, pollURL string
		var pollPayload any
		if target.isVertex {
			pollMethod = http.MethodPost
			pollURL = target.modelURL(model, "fetchPredictOperation")
			pollPayload = map[string]any{"operationName": opName}
		} else {
			if strings.ContainsAny(opName, "?#\\") {
				return Output{}, newProviderError(p.ID(), 0, "invalid Veo operation name", ErrInvalidResponse, secrets...)
			}
			trimmedOp := strings.TrimLeft(opName, "/")
			if trimmedOp == "" {
				return Output{}, newProviderError(p.ID(), 0, "invalid Veo operation name", ErrInvalidResponse, secrets...)
			}
			for _, seg := range strings.Split(trimmedOp, "/") {
				if seg == "." || seg == ".." {
					return Output{}, newProviderError(p.ID(), 0, "invalid Veo operation name", ErrInvalidResponse, secrets...)
				}
			}
			pollMethod = http.MethodGet
			pollURL = target.baseURL + "/v1beta/" + trimmedOp
		}
		op, err = pollOperation(ctx, p.poll, func(ctx context.Context) (geminiOperation, bool, error) {
			pollBody, _, err := doJSONRequest(ctx, p.client, p.ID(), pollMethod, pollURL, p.headers(), pollPayload, DefaultMaxResponseBytes, secrets...)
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
		EmitProgress(ctx, ProgressUpdate{
			Stage:       "decoding",
			Message:     "Videodaten werden dekodiert",
			ProgressPct: 95,
		})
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
		EmitProgress(ctx, ProgressUpdate{
			Stage:       "downloading",
			Message:     "Video wird heruntergeladen",
			ProgressPct: 95,
		})
		fullURL := resolveURL(target.baseURL, videoURI)
		var dlHeaders map[string]string
		if shouldSendGoogleAuthHeaders(target.baseURL, fullURL) {
			dlHeaders = p.headers()
		}
		var dlErr error
		data, mime, dlErr = downloadMediaWithHeaders(ctx, p.client, fullURL, dlHeaders, DefaultMaxVideoBytes, KindVideo, secrets...)
		if dlErr != nil {
			return Output{}, wrapDownloadError(p.ID(), dlErr, secrets...)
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

func shouldSendGoogleAuthHeaders(baseURL, targetURL string) bool {
	tu, err := url.Parse(strings.TrimSpace(targetURL))
	if err != nil || tu.Host == "" {
		return false
	}
	if bu, err := url.Parse(strings.TrimSpace(baseURL)); err == nil && bu.Host != "" &&
		strings.EqualFold(tu.Scheme, bu.Scheme) && strings.EqualFold(tu.Host, bu.Host) {
		return true
	}
	host := strings.ToLower(tu.Hostname())
	return strings.EqualFold(tu.Scheme, "https") &&
		(host == "googleapis.com" || strings.HasSuffix(host, ".googleapis.com"))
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
		Videos []struct {
			URI                string `json:"uri"`
			BytesBase64Encoded string `json:"bytesBase64Encoded"`
		} `json:"videos"`
	} `json:"response"`
}

func (o geminiOperation) extractVideo() (uri, b64 string) {
	if o.Response == nil {
		return "", ""
	}
	if o.Response.GenerateVideoResponse != nil {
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
	}
	for _, v := range o.Response.Videos {
		if v.URI != "" || v.BytesBase64Encoded != "" {
			return v.URI, v.BytesBase64Encoded
		}
	}
	return "", ""
}
