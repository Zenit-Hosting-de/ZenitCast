package media

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/mcpclient"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/netguard"
)

// Google Gemini API provider defaults and model identifiers.
const (
	ProviderIDGemini                  = "gemini"
	DefaultGeminiName                 = "Google Gemini (Veo 3.1 & Imagen 4)"
	DefaultGeminiBaseURL              = "https://generativelanguage.googleapis.com/v1beta"
	GeminiModelImagen4                = "imagen-4.0-generate-001"
	GeminiModelImagen4Fast            = "imagen-4.0-fast-generate-001"
	GeminiModelImagen4Ultra           = "imagen-4.0-ultra-generate-001"
	GeminiModelVeo31                  = "veo-3.1-generate-preview"
	GeminiModelVeo31Fast              = "veo-3.1-fast-generate-preview"
	DefaultGeminiVideoDurationSeconds = 8
	DefaultGeminiVideoResolution      = "720p"
	DefaultGeminiPollInterval         = 5 * time.Second
	DefaultGeminiVideoTimeout         = 10 * time.Minute
	DefaultGeminiImageTimeout         = 90 * time.Second
	DefaultGeminiProbeTimeout         = 15 * time.Second

	geminiAPIKeyHeader   = "x-goog-api-key"
	maxGeminiJSONBytes   = 40 << 20 // 40 MiB (base64 Imagen 4 payloads)
	maxGeminiProbeBytes  = 4 << 20  // 4 MiB for /models listing responses
	maxDownloadRedirects = 5
)

var (
	geminiModelIDRe     = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,127}$`)
	geminiOperationName = regexp.MustCompile(`^[a-zA-Z0-9._-]+(/[a-zA-Z0-9._-]+)*$`)
)

// AvailableGeminiImageModels lists the official Imagen 4 models selectable in settings.
func AvailableGeminiImageModels() []string {
	return []string{
		GeminiModelImagen4,
		GeminiModelImagen4Fast,
		GeminiModelImagen4Ultra,
	}
}

// AvailableGeminiVideoModels lists the official Veo 3.1 models selectable in settings.
func AvailableGeminiVideoModels() []string {
	return []string{
		GeminiModelVeo31,
		GeminiModelVeo31Fast,
	}
}

// ValidateGeminiModel reports whether model is a safe Gemini model identifier.
func ValidateGeminiModel(model string) bool {
	m := strings.TrimSpace(model)
	if m == "" || strings.Contains(m, "..") {
		return false
	}
	return geminiModelIDRe.MatchString(m)
}

// GeminiConfig holds non-secret settings for the official Google Gemini media
// provider (Imagen 4 for images, Veo 3.1 / Veo 3.1 Fast for async videos).
// The API key is NEVER stored here; it is resolved from the encrypted Vault or
// GEMINI_API_KEY environment variable.
type GeminiConfig struct {
	Enabled              bool   `json:"enabled"`
	BaseURL              string `json:"baseUrl,omitempty"`
	ImageModel           string `json:"imageModel,omitempty"`
	VideoModel           string `json:"videoModel,omitempty"`
	FastVideoModel       string `json:"fastVideoModel,omitempty"`
	UseFastVideo         bool   `json:"useFastVideo"`
	VideoDurationSeconds int    `json:"videoDurationSeconds,omitempty"`
	VideoResolution      string `json:"videoResolution,omitempty"`
	PollIntervalSeconds  int    `json:"pollIntervalSeconds,omitempty"`
	TimeoutSeconds       int    `json:"timeoutSeconds,omitempty"`
}

// WithDefaults returns a copy of c with empty/zero fields populated by defaults.
func (c GeminiConfig) WithDefaults() GeminiConfig {
	out := c
	out.BaseURL = strings.TrimRight(strings.TrimSpace(out.BaseURL), "/")
	if out.BaseURL == "" {
		out.BaseURL = DefaultGeminiBaseURL
	}
	out.ImageModel = strings.TrimSpace(out.ImageModel)
	if out.ImageModel == "" {
		out.ImageModel = GeminiModelImagen4
	}
	out.VideoModel = strings.TrimSpace(out.VideoModel)
	if out.VideoModel == "" {
		out.VideoModel = GeminiModelVeo31
	}
	out.FastVideoModel = strings.TrimSpace(out.FastVideoModel)
	if out.FastVideoModel == "" {
		out.FastVideoModel = GeminiModelVeo31Fast
	}
	if out.VideoDurationSeconds <= 0 {
		out.VideoDurationSeconds = DefaultGeminiVideoDurationSeconds
	}
	out.VideoResolution = strings.TrimSpace(out.VideoResolution)
	if out.VideoResolution == "" {
		out.VideoResolution = DefaultGeminiVideoResolution
	}
	if out.PollIntervalSeconds <= 0 {
		out.PollIntervalSeconds = int(DefaultGeminiPollInterval / time.Second)
	}
	if out.TimeoutSeconds <= 0 {
		out.TimeoutSeconds = int(DefaultGeminiVideoTimeout / time.Second)
	}
	return out
}

// GeminiProviderOptions configures a GeminiProvider instance.
type GeminiProviderOptions struct {
	ID             string
	Name           string
	Config         GeminiConfig
	Store          AssetStore
	ResolveAPIKey  func(ctx context.Context) (string, error)
	HTTPClient     *http.Client
	DownloadClient *http.Client
	AllowLocalhost bool
	BlockPrivate   bool
	MaxDownload    int64
	PollInterval   time.Duration
	VideoTimeout   time.Duration
	ImageTimeout   time.Duration
}

// GeminiProvider implements Provider and CostEstimator using the official
// Google Gemini API (Imagen 4 for image generation and Veo 3.1 / Veo 3.1 Fast
// for asynchronous long-running video generation).
type GeminiProvider struct {
	id             string
	name           string
	cfg            GeminiConfig
	baseURL        *url.URL
	store          AssetStore
	resolveAPIKey  func(ctx context.Context) (string, error)
	httpClient     *http.Client
	downloadClient *http.Client
	maxDownload    int64
	pollInterval   time.Duration
	videoTimeout   time.Duration
	imageTimeout   time.Duration
}

// NewGeminiProvider constructs a GeminiProvider with SSRF-guarded HTTP clients
// and secret-safe defaults.
func NewGeminiProvider(opts GeminiProviderOptions) *GeminiProvider {
	cfg := opts.Config.WithDefaults()
	id := strings.TrimSpace(opts.ID)
	if id == "" {
		id = ProviderIDGemini
	}
	name := strings.TrimSpace(opts.Name)
	if name == "" {
		name = DefaultGeminiName
	}
	maxDownload := opts.MaxDownload
	if maxDownload <= 0 {
		maxDownload = DefaultMaxAssetBytes
	}
	pollInterval := opts.PollInterval
	if pollInterval <= 0 {
		pollInterval = time.Duration(cfg.PollIntervalSeconds) * time.Second
	}
	videoTimeout := opts.VideoTimeout
	if videoTimeout <= 0 {
		videoTimeout = time.Duration(cfg.TimeoutSeconds) * time.Second
	}
	imageTimeout := opts.ImageTimeout
	if imageTimeout <= 0 {
		imageTimeout = DefaultGeminiImageTimeout
	}

	var parsedBaseURL *url.URL
	if u, err := url.Parse(cfg.BaseURL); err == nil {
		parsedBaseURL = u
	}

	apiClient := opts.HTTPClient
	if apiClient == nil {
		apiClient = mcpclient.NewGuardedHTTPClient(opts.AllowLocalhost, opts.BlockPrivate)
		apiClient.CheckRedirect = func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		}
	}
	dlClient := opts.DownloadClient
	if dlClient == nil {
		base := mcpclient.NewGuardedHTTPClient(opts.AllowLocalhost, opts.BlockPrivate)
		dlClient = &http.Client{
			Transport:     base.Transport,
			CheckRedirect: stripCredsOnCrossOriginRedirect,
		}
	}

	return &GeminiProvider{
		id:             id,
		name:           name,
		cfg:            cfg,
		baseURL:        parsedBaseURL,
		store:          opts.Store,
		resolveAPIKey:  opts.ResolveAPIKey,
		httpClient:     apiClient,
		downloadClient: dlClient,
		maxDownload:    maxDownload,
		pollInterval:   pollInterval,
		videoTimeout:   videoTimeout,
		imageTimeout:   imageTimeout,
	}
}

func stripCredsOnCrossOriginRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= maxDownloadRedirects {
		return fmt.Errorf("zu viele Weiterleitungen (%d)", len(via))
	}
	scheme := strings.ToLower(req.URL.Scheme)
	if scheme != "http" && scheme != "https" {
		return fmt.Errorf("nicht unterstütztes Weiterleitungs-Schema %q", req.URL.Scheme)
	}
	// Strip credentials whenever ANY previous hop in the redirect chain had a
	// different origin than the current target. This prevents both direct
	// cross-origin leaks, scheme downgrades, and multi-hop bounce-back attacks
	// (Origin A -> Untrusted B -> Origin A) where net/http re-copies headers
	// from via[0].
	for _, prev := range via {
		if !sameURLOrigin(prev.URL, req.URL) {
			req.Header.Del(geminiAPIKeyHeader)
			req.Header.Del("Authorization")
			req.Header.Del("Proxy-Authorization")
			req.Header.Del("Cookie")
			break
		}
	}
	return nil
}

func sameURLOrigin(a, b *url.URL) bool {
	if a == nil || b == nil {
		return false
	}
	return strings.EqualFold(a.Scheme, b.Scheme) &&
		strings.EqualFold(a.Hostname(), b.Hostname()) &&
		effectiveURLPort(a) == effectiveURLPort(b)
}

func effectiveURLPort(u *url.URL) string {
	if u == nil {
		return ""
	}
	if p := u.Port(); p != "" {
		return p
	}
	switch strings.ToLower(u.Scheme) {
	case "https":
		return "443"
	case "http":
		return "80"
	default:
		return ""
	}
}

func (p *GeminiProvider) ID() string     { return p.id }
func (p *GeminiProvider) Name() string   { return p.name }
func (p *GeminiProvider) Preset() string { return ProviderIDGemini }

func (p *GeminiProvider) Capabilities() []Capability {
	return []Capability{CapabilityImage, CapabilityVideo}
}

func (p *GeminiProvider) Supports(cap Capability) bool {
	return cap == CapabilityImage || cap == CapabilityVideo
}

// TimeoutFor returns the configured execution timeout for cap so Router honors
// custom Gemini timeoutSeconds values (e.g. > 10 minutes for Veo 3.1).
func (p *GeminiProvider) TimeoutFor(cap Capability) time.Duration {
	switch cap {
	case CapabilityVideo:
		return p.videoTimeout
	case CapabilityImage:
		return p.imageTimeout
	default:
		return 0
	}
}

// EstimateCostUSD estimates the USD cost of a Gemini Imagen 4 or Veo 3.1 request.
func (p *GeminiProvider) EstimateCostUSD(req GenerateRequest) float64 {
	switch req.Capability {
	case CapabilityImage:
		model := p.resolveImageModel(req.Params)
		lower := strings.ToLower(model)
		switch {
		case strings.Contains(lower, "fast"):
			return 0.02
		case strings.Contains(lower, "ultra"):
			return 0.06
		default:
			return 0.04
		}
	case CapabilityVideo:
		model := p.resolveVideoModel(req.Params)
		dur := p.resolveVideoDuration(req.Params)
		ratePerSec := 0.40
		if strings.Contains(strings.ToLower(model), "fast") {
			ratePerSec = 0.15
		}
		return float64(dur) * ratePerSec
	default:
		return 0
	}
}

// TestConnection verifies the configured Gemini API key and endpoint by calling
// GET /models and reporting Imagen 4 & Veo 3.1 availability without ever
// exposing the API key.
func (p *GeminiProvider) TestConnection(ctx context.Context) mcpclient.ProbeResult {
	start := time.Now()
	apiKey, err := p.loadAPIKey(ctx)
	if err != nil {
		return mcpclient.ProbeResult{
			OK:        false,
			LatencyMs: time.Since(start).Milliseconds(),
			Tools:     []mcpclient.Tool{},
			Error:     "Gemini API-Schlüssel konnte nicht geladen werden.",
		}
	}
	if apiKey == "" {
		return mcpclient.ProbeResult{
			OK:        false,
			LatencyMs: time.Since(start).Milliseconds(),
			Tools:     []mcpclient.Tool{},
			Error:     "Kein Gemini API-Schlüssel konfiguriert (Vault oder GEMINI_API_KEY).",
		}
	}

	redactor := mcpclient.NewRedactor(apiKey)
	pctx, cancel := context.WithTimeout(ctx, DefaultGeminiProbeTimeout)
	defer cancel()

	endpoint := p.cfg.BaseURL + "/models?pageSize=100"
	httpReq, err := http.NewRequestWithContext(pctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return mcpclient.ProbeResult{
			OK:        false,
			LatencyMs: time.Since(start).Milliseconds(),
			Tools:     []mcpclient.Tool{},
			Error:     redactor.Redact(err.Error()),
		}
	}
	httpReq.Header.Set(geminiAPIKeyHeader, apiKey)
	httpReq.Header.Set("Accept", "application/json")

	resp, err := p.httpClient.Do(httpReq)
	if err != nil {
		msg := redactor.Redact(err.Error())
		if errors.Is(err, netguard.ErrBlocked) {
			msg = "Gemini-Endpoint durch SSRF-Schutz blockiert."
		}
		return mcpclient.ProbeResult{
			OK:        false,
			LatencyMs: time.Since(start).Milliseconds(),
			Tools:     []mcpclient.Tool{},
			Error:     msg,
		}
	}
	defer resp.Body.Close()

	body, readErr := io.ReadAll(io.LimitReader(resp.Body, maxGeminiProbeBytes+1))
	if readErr != nil {
		return mcpclient.ProbeResult{
			OK:        false,
			LatencyMs: time.Since(start).Milliseconds(),
			Tools:     []mcpclient.Tool{},
			Error:     redactor.Redact(readErr.Error()),
		}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		perr := p.classifyHTTPError(resp.StatusCode, resp.Header, body, redactor)
		return mcpclient.ProbeResult{
			OK:        false,
			LatencyMs: time.Since(start).Milliseconds(),
			Tools:     []mcpclient.Tool{},
			Error:     perr.Error(),
		}
	}
	if int64(len(body)) > maxGeminiProbeBytes {
		return mcpclient.ProbeResult{
			OK:        false,
			LatencyMs: time.Since(start).Milliseconds(),
			Tools:     []mcpclient.Tool{},
			Error:     "Antwort der Google Gemini API überschreitet das Größenlimit.",
		}
	}

	var rawObj map[string]json.RawMessage
	if err := json.Unmarshal(body, &rawObj); err != nil || rawObj == nil {
		return mcpclient.ProbeResult{
			OK:        false,
			LatencyMs: time.Since(start).Milliseconds(),
			Tools:     []mcpclient.Tool{},
			Error:     "Ungültige JSON-Antwort von der Google Gemini API.",
		}
	}
	if len(rawObj) > 0 {
		_, hasModels := rawObj["models"]
		_, hasNext := rawObj["nextPageToken"]
		if !hasModels && !hasNext {
			return mcpclient.ProbeResult{
				OK:        false,
				LatencyMs: time.Since(start).Milliseconds(),
				Tools:     []mcpclient.Tool{},
				Error:     "Unerwartete Antwortstruktur von der Google Gemini API (Feld „models“ fehlt).",
			}
		}
	}

	var listResp struct {
		Models []struct {
			Name        string `json:"name"`
			DisplayName string `json:"displayName"`
			Description string `json:"description"`
		} `json:"models"`
	}
	if err := json.Unmarshal(body, &listResp); err != nil {
		return mcpclient.ProbeResult{
			OK:        false,
			LatencyMs: time.Since(start).Milliseconds(),
			Tools:     []mcpclient.Tool{},
			Error:     "Ungültige JSON-Antwort von der Google Gemini API.",
		}
	}

	available := make(map[string]string, len(listResp.Models))
	for _, m := range listResp.Models {
		short := strings.TrimPrefix(m.Name, "models/")
		available[short] = m.DisplayName
	}

	activeVideo := p.cfg.VideoModel
	if p.cfg.UseFastVideo {
		activeVideo = p.cfg.FastVideoModel
	}
	tools := []mcpclient.Tool{
		{
			Name:        p.cfg.ImageModel,
			Description: describeGeminiModel("Imagen 4 Bildgenerierung", p.cfg.ImageModel, available),
		},
		{
			Name:        activeVideo,
			Description: describeGeminiModel("Veo 3.1 Videogenerierung", activeVideo, available),
		},
	}

	return mcpclient.ProbeResult{
		OK:        true,
		LatencyMs: time.Since(start).Milliseconds(),
		ServerInfo: &mcpclient.Implementation{
			Name:    "Google Gemini API",
			Version: "v1beta",
		},
		Tools: tools,
	}
}

func describeGeminiModel(label, model string, available map[string]string) string {
	if len(available) == 0 {
		return label
	}
	if dn, ok := available[model]; ok {
		if dn != "" {
			return fmt.Sprintf("%s (%s – verfügbar)", label, dn)
		}
		return label + " (verfügbar)"
	}
	return label + " (konfiguriert)"
}

// Generate runs Imagen 4 (image) or Veo 3.1 / Veo 3.1 Fast (video) generation
// and persists the resulting asset(s) in the configured AssetStore.
func (p *GeminiProvider) Generate(ctx context.Context, req GenerateRequest) (*GenerateResult, error) {
	if !ValidCapability(req.Capability) || !p.Supports(req.Capability) {
		return nil, fmt.Errorf("%w: %s", ErrUnsupportedCapability, req.Capability)
	}
	if strings.TrimSpace(req.Prompt) == "" {
		return nil, &ProviderError{
			ProviderID: p.id,
			Code:       "invalid_request",
			Message:    "Prompt darf nicht leer sein.",
		}
	}
	if p.store == nil {
		return nil, errors.New("media: kein AssetStore konfiguriert")
	}

	apiKey, err := p.loadAPIKey(ctx)
	if err != nil {
		return nil, &ProviderError{
			ProviderID: p.id,
			Code:       "auth_error",
			Message:    "Gemini API-Schlüssel konnte nicht entschlüsselt werden.",
			Cause:      ErrProviderAuth,
		}
	}
	if apiKey == "" {
		return nil, &ProviderError{
			ProviderID: p.id,
			Code:       "auth_error",
			Message:    "Kein Gemini API-Schlüssel konfiguriert (Vault oder GEMINI_API_KEY).",
			Cause:      ErrProviderAuth,
		}
	}

	redactor := mcpclient.NewRedactor(apiKey)
	switch req.Capability {
	case CapabilityImage:
		return p.generateImage(ctx, apiKey, redactor, req)
	case CapabilityVideo:
		return p.generateVideo(ctx, apiKey, redactor, req)
	default:
		return nil, fmt.Errorf("%w: %s", ErrUnsupportedCapability, req.Capability)
	}
}

func (p *GeminiProvider) loadAPIKey(ctx context.Context) (string, error) {
	if p.resolveAPIKey == nil {
		return "", nil
	}
	k, err := p.resolveAPIKey(ctx)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(k), nil
}

func (p *GeminiProvider) resolveImageModel(params map[string]any) string {
	if m := stringParam(params, "model", "imageModel"); m != "" && ValidateGeminiModel(m) {
		return m
	}
	return p.cfg.ImageModel
}

func (p *GeminiProvider) resolveVideoModel(params map[string]any) string {
	if m := stringParam(params, "model", "videoModel"); m != "" && ValidateGeminiModel(m) {
		return m
	}
	if fast, ok := boolParam(params, "fast", "useFastVideo"); ok {
		if fast {
			return p.cfg.FastVideoModel
		}
		return p.cfg.VideoModel
	}
	if p.cfg.UseFastVideo {
		return p.cfg.FastVideoModel
	}
	return p.cfg.VideoModel
}

func (p *GeminiProvider) resolveVideoDuration(params map[string]any) int {
	if d, ok := intParam(params, "durationSeconds", "duration_seconds", "duration"); ok && d >= 4 && d <= 8 {
		return d
	}
	if p.cfg.VideoDurationSeconds >= 4 && p.cfg.VideoDurationSeconds <= 8 {
		return p.cfg.VideoDurationSeconds
	}
	return DefaultGeminiVideoDurationSeconds
}

func (p *GeminiProvider) resolveVideoResolution(params map[string]any) string {
	if r := stringParam(params, "resolution", "videoResolution"); r == "720p" || r == "1080p" {
		return r
	}
	if p.cfg.VideoResolution == "720p" || p.cfg.VideoResolution == "1080p" {
		return p.cfg.VideoResolution
	}
	return DefaultGeminiVideoResolution
}

// --- Imagen 4 (Synchronous Image Generation) ----------------------------------

func (p *GeminiProvider) generateImage(ctx context.Context, apiKey string, redactor *mcpclient.Redactor, req GenerateRequest) (*GenerateResult, error) {
	model := p.resolveImageModel(req.Params)
	if !ValidateGeminiModel(model) {
		return nil, &ProviderError{
			ProviderID: p.id,
			Code:       "invalid_request",
			Message:    "Ungültiges Imagen-Modell konfiguriert.",
		}
	}

	aspectRatio := normalizeImagenAspectRatio(stringParam(req.Params, "aspectRatio", "aspect_ratio"))
	parameters := map[string]any{
		"sampleCount": 1,
	}
	if aspectRatio != "" {
		parameters["aspectRatio"] = aspectRatio
	}
	if outMime := strings.TrimSpace(req.MimeType); outMime == "image/png" || outMime == "image/jpeg" {
		parameters["outputMimeType"] = outMime
	}
	if pg := stringParam(req.Params, "personGeneration", "person_generation"); pg != "" {
		parameters["personGeneration"] = pg
	}

	payload := map[string]any{
		"instances": []map[string]any{
			{"prompt": strings.TrimSpace(req.Prompt)},
		},
		"parameters": parameters,
	}
	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}

	ictx, cancel := context.WithTimeout(ctx, p.imageTimeout)
	defer cancel()

	endpoint := fmt.Sprintf("%s/models/%s:predict", p.cfg.BaseURL, model)
	httpReq, err := http.NewRequestWithContext(ictx, http.MethodPost, endpoint, bytes.NewReader(bodyBytes))
	if err != nil {
		return nil, redactor.RedactError(err)
	}
	httpReq.Header.Set(geminiAPIKeyHeader, apiKey)
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "application/json")

	resp, err := p.httpClient.Do(httpReq)
	if err != nil {
		return nil, p.classifyTransportError(err, ictx, redactor)
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(io.LimitReader(resp.Body, maxGeminiJSONBytes+1))
	if err != nil {
		return nil, p.classifyTransportError(err, ictx, redactor)
	}
	if int64(len(respBody)) > maxGeminiJSONBytes {
		return nil, &ProviderError{
			ProviderID: p.id,
			Code:       "invalid_response",
			Message:    "Antwort von Gemini Imagen 4 überschreitet das maximale Größenlimit.",
		}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, p.classifyHTTPError(resp.StatusCode, resp.Header, respBody, redactor)
	}

	var predictResp struct {
		Predictions []struct {
			BytesBase64Encoded string `json:"bytesBase64Encoded"`
			MimeType           string `json:"mimeType"`
			RAIFilteredReason  string `json:"raiFilteredReason"`
		} `json:"predictions"`
	}
	if err := json.Unmarshal(respBody, &predictResp); err != nil {
		return nil, &ProviderError{
			ProviderID: p.id,
			Code:       "invalid_response",
			Message:    "Ungültige JSON-Antwort von Gemini Imagen 4.",
			Cause:      err,
		}
	}

	assets := make([]Asset, 0, len(predictResp.Predictions))
	var filteredReasons []string
	cleanupAssets := func() {
		for _, a := range assets {
			_ = p.store.Delete(context.WithoutCancel(ctx), a.ID)
		}
	}
	for _, pred := range predictResp.Predictions {
		if r := strings.TrimSpace(pred.RAIFilteredReason); r != "" {
			filteredReasons = append(filteredReasons, r)
		}
		if strings.TrimSpace(pred.BytesBase64Encoded) == "" {
			continue
		}
		raw, err := decodeBase64Flexible(pred.BytesBase64Encoded)
		if err != nil {
			cleanupAssets()
			return nil, &ProviderError{
				ProviderID: p.id,
				Code:       "invalid_response",
				Message:    "Imagen 4 Bilddaten konnten nicht dekodiert werden.",
				Cause:      err,
			}
		}
		if len(raw) == 0 {
			cleanupAssets()
			return nil, &ProviderError{
				ProviderID: p.id,
				Code:       "invalid_response",
				Message:    "Gemini Imagen 4 lieferte leere Bilddaten.",
			}
		}
		if int64(len(raw)) > p.maxDownload {
			cleanupAssets()
			return nil, fmt.Errorf("%w (Limit: %d Bytes)", ErrAssetTooLarge, p.maxDownload)
		}
		mimeType := normalizeMimeType(firstNonEmpty(pred.MimeType, req.MimeType, "image/png"))
		if !strings.HasPrefix(mimeType, "image/") {
			cleanupAssets()
			return nil, &ProviderError{
				ProviderID: p.id,
				Code:       "invalid_response",
				Message:    fmt.Sprintf("Unerwarteter Bild-MIME-Typ von Gemini Imagen 4: %q", mimeType),
			}
		}
		asset, err := p.store.Save(ictx, SaveAssetInput{
			ProviderID: p.id,
			Kind:       CapabilityImage,
			MimeType:   mimeType,
			Data:       bytes.NewReader(raw),
		})
		if err != nil {
			cleanupAssets()
			if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) || ictx.Err() != nil {
				return nil, p.classifyTransportError(err, ictx, redactor)
			}
			return nil, redactor.RedactError(err)
		}
		assets = append(assets, asset)
	}
	if len(assets) == 0 {
		if len(filteredReasons) > 0 {
			reasonText := redactor.Redact(strings.Join(filteredReasons, "; "))
			return nil, &ProviderError{
				ProviderID: p.id,
				Code:       "content_filtered",
				Message:    "Gemini Imagen 4 hat das Bild durch Sicherheitsfilter blockiert: " + reasonText,
				Retryable:  false,
			}
		}
		return nil, &ProviderError{
			ProviderID: p.id,
			Code:       "empty_result",
			Message:    "Gemini Imagen 4 hat kein Bild zurückgeliefert.",
			Retryable:  true,
		}
	}

	return &GenerateResult{
		ProviderID: p.id,
		ToolName:   model,
		Assets:     assets,
		Metadata: map[string]any{
			"model":            model,
			"aspectRatio":      aspectRatio,
			"estimatedCostUsd": p.EstimateCostUSD(req) * float64(len(assets)),
		},
	}, nil
}

// --- Veo 3.1 / Veo 3.1 Fast (Asynchronous Video Generation + LRO Polling) -----

type geminiOperation struct {
	Name     string          `json:"name"`
	Done     bool            `json:"done"`
	Error    *geminiAPIError `json:"error,omitempty"`
	Response json.RawMessage `json:"response,omitempty"`
}

type geminiAPIError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Status  string `json:"status"`
}

func (p *GeminiProvider) generateVideo(ctx context.Context, apiKey string, redactor *mcpclient.Redactor, req GenerateRequest) (*GenerateResult, error) {
	model := p.resolveVideoModel(req.Params)
	if !ValidateGeminiModel(model) {
		return nil, &ProviderError{
			ProviderID: p.id,
			Code:       "invalid_request",
			Message:    "Ungültiges Veo-Modell konfiguriert.",
		}
	}

	aspectRatio := normalizeVeoAspectRatio(stringParam(req.Params, "aspectRatio", "aspect_ratio"))
	duration := p.resolveVideoDuration(req.Params)
	resolution := p.resolveVideoResolution(req.Params)

	parameters := map[string]any{
		"aspectRatio":     aspectRatio,
		"durationSeconds": duration,
		"resolution":      resolution,
	}
	if neg := stringParam(req.Params, "negativePrompt", "negative_prompt"); neg != "" {
		parameters["negativePrompt"] = neg
	}
	if pg := stringParam(req.Params, "personGeneration", "person_generation"); pg != "" {
		parameters["personGeneration"] = pg
	}

	payload := map[string]any{
		"instances": []map[string]any{
			{"prompt": strings.TrimSpace(req.Prompt)},
		},
		"parameters": parameters,
	}
	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}

	vctx, cancel := context.WithTimeout(ctx, p.videoTimeout)
	defer cancel()

	// Step 1: Start long-running Veo 3.1 operation.
	startEndpoint := fmt.Sprintf("%s/models/%s:predictLongRunning", p.cfg.BaseURL, model)
	startReq, err := http.NewRequestWithContext(vctx, http.MethodPost, startEndpoint, bytes.NewReader(bodyBytes))
	if err != nil {
		return nil, redactor.RedactError(err)
	}
	startReq.Header.Set(geminiAPIKeyHeader, apiKey)
	startReq.Header.Set("Content-Type", "application/json")
	startReq.Header.Set("Accept", "application/json")

	startResp, err := p.httpClient.Do(startReq)
	if err != nil {
		return nil, p.classifyTransportError(err, vctx, redactor)
	}
	startBody, readErr := io.ReadAll(io.LimitReader(startResp.Body, maxGeminiJSONBytes+1))
	_ = startResp.Body.Close()
	if readErr != nil {
		return nil, p.classifyTransportError(readErr, vctx, redactor)
	}
	if int64(len(startBody)) > maxGeminiJSONBytes {
		return nil, &ProviderError{
			ProviderID: p.id,
			Code:       "invalid_response",
			Message:    "Start-Antwort von Gemini Veo 3.1 überschreitet das maximale Größenlimit.",
		}
	}
	if startResp.StatusCode < 200 || startResp.StatusCode >= 300 {
		return nil, p.classifyHTTPError(startResp.StatusCode, startResp.Header, startBody, redactor)
	}

	var op geminiOperation
	if err := json.Unmarshal(startBody, &op); err != nil {
		return nil, &ProviderError{
			ProviderID: p.id,
			Code:       "invalid_response",
			Message:    "Ungültige Operation-Antwort von Gemini Veo 3.1.",
			Cause:      err,
		}
	}

	if op.Error != nil {
		return nil, p.classifyGeminiAPIError(op.Error, redactor)
	}

	// Step 2: Poll operation until done, error, or timeout.
	pollCount := 0
	if !op.Done {
		if !isSafeOperationName(op.Name) {
			return nil, &ProviderError{
				ProviderID: p.id,
				Code:       "invalid_response",
				Message:    "Ungültiger Operation-Name von Gemini Veo 3.1.",
			}
		}
		var pollErr error
		op, pollCount, pollErr = p.pollOperation(vctx, apiKey, redactor, op.Name)
		if pollErr != nil {
			return nil, pollErr
		}
	}

	if op.Error != nil {
		return nil, p.classifyGeminiAPIError(op.Error, redactor)
	}

	// Step 3: Extract generated videos (base64 inline or remote URI) and persist to AssetStore.
	samples, filteredCount, filteredReasons := extractVeoVideos(op.Response)
	if len(samples) == 0 {
		if filteredCount > 0 || len(filteredReasons) > 0 {
			reasonText := redactor.Redact(strings.Join(filteredReasons, "; "))
			msg := "Gemini Veo 3.1 hat das Video durch Sicherheitsfilter blockiert."
			if reasonText != "" {
				msg = "Gemini Veo 3.1 hat das Video durch Sicherheitsfilter blockiert: " + reasonText
			}
			return nil, &ProviderError{
				ProviderID: p.id,
				Code:       "content_filtered",
				Message:    msg,
				Retryable:  false,
			}
		}
		return nil, &ProviderError{
			ProviderID: p.id,
			Code:       "empty_result",
			Message:    "Gemini Veo 3.1 hat kein Video in der abgeschlossenen Operation geliefert.",
			Retryable:  true,
		}
	}

	assets := make([]Asset, 0, len(samples))
	cleanupAssets := func() {
		for _, a := range assets {
			_ = p.store.Delete(context.WithoutCancel(ctx), a.ID)
		}
	}
	for _, sample := range samples {
		var (
			asset Asset
			serr  error
		)
		switch {
		case strings.TrimSpace(sample.BytesBase64Encoded) != "":
			raw, derr := decodeBase64Flexible(sample.BytesBase64Encoded)
			if derr != nil {
				cleanupAssets()
				return nil, &ProviderError{
					ProviderID: p.id,
					Code:       "invalid_response",
					Message:    "Veo 3.1 Videodaten konnten nicht dekodiert werden.",
					Cause:      derr,
				}
			}
			if len(raw) == 0 {
				cleanupAssets()
				return nil, &ProviderError{
					ProviderID: p.id,
					Code:       "invalid_response",
					Message:    "Gemini Veo 3.1 lieferte leere Videodaten.",
				}
			}
			if int64(len(raw)) > p.maxDownload {
				cleanupAssets()
				return nil, fmt.Errorf("%w (Limit: %d Bytes)", ErrAssetTooLarge, p.maxDownload)
			}
			mimeType := normalizeMimeType(firstNonEmpty(sample.MimeType, req.MimeType, "video/mp4"))
			if !strings.HasPrefix(mimeType, "video/") {
				cleanupAssets()
				return nil, &ProviderError{
					ProviderID: p.id,
					Code:       "invalid_response",
					Message:    fmt.Sprintf("Unerwarteter Video-MIME-Typ von Gemini Veo 3.1: %q", mimeType),
				}
			}
			asset, serr = p.store.Save(vctx, SaveAssetInput{
				ProviderID: p.id,
				Kind:       CapabilityVideo,
				MimeType:   mimeType,
				Data:       bytes.NewReader(raw),
			})
			if serr != nil && (errors.Is(serr, context.DeadlineExceeded) || errors.Is(serr, context.Canceled) || vctx.Err() != nil) {
				serr = p.classifyTransportError(serr, vctx, redactor)
			}
		case strings.TrimSpace(sample.URI) != "":
			asset, serr = p.downloadVideo(vctx, apiKey, redactor, sample.URI, firstNonEmpty(sample.MimeType, req.MimeType, "video/mp4"))
		default:
			continue
		}
		if serr != nil {
			cleanupAssets()
			return nil, serr
		}
		assets = append(assets, asset)
	}

	if len(assets) == 0 {
		return nil, &ProviderError{
			ProviderID: p.id,
			Code:       "empty_result",
			Message:    "Gemini Veo 3.1 lieferte keine speicherbare Videodatei.",
			Retryable:  true,
		}
	}

	return &GenerateResult{
		ProviderID: p.id,
		ToolName:   model,
		Assets:     assets,
		Metadata: map[string]any{
			"model":            model,
			"operationName":    op.Name,
			"aspectRatio":      aspectRatio,
			"durationSeconds":  duration,
			"resolution":       resolution,
			"pollCount":        pollCount,
			"estimatedCostUsd": p.EstimateCostUSD(req) * float64(len(assets)),
		},
	}, nil
}

func (p *GeminiProvider) pollOperation(ctx context.Context, apiKey string, redactor *mcpclient.Redactor, opName string) (geminiOperation, int, error) {
	pollURL := p.cfg.BaseURL + "/" + strings.TrimPrefix(opName, "/")
	parsedPollURL, err := url.Parse(pollURL)
	if err != nil || (p.baseURL != nil && !sameURLOrigin(parsedPollURL, p.baseURL)) {
		return geminiOperation{}, 0, &ProviderError{
			ProviderID: p.id,
			Code:       "invalid_response",
			Message:    "Ungültige Polling-URL von Gemini Veo 3.1.",
		}
	}
	const maxTransientPollFailures = 3
	transientFailures := 0
	polls := 0

	for {
		timer := time.NewTimer(p.pollInterval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return geminiOperation{}, polls, p.classifyTransportError(ctx.Err(), ctx, redactor)
		case <-timer.C:
		}

		polls++
		pollReq, err := http.NewRequestWithContext(ctx, http.MethodGet, pollURL, nil)
		if err != nil {
			return geminiOperation{}, polls, redactor.RedactError(err)
		}
		pollReq.Header.Set(geminiAPIKeyHeader, apiKey)
		pollReq.Header.Set("Accept", "application/json")

		resp, err := p.httpClient.Do(pollReq)
		if err != nil {
			if ctx.Err() != nil {
				return geminiOperation{}, polls, p.classifyTransportError(ctx.Err(), ctx, redactor)
			}
			if errors.Is(err, netguard.ErrBlocked) {
				return geminiOperation{}, polls, p.classifyTransportError(err, ctx, redactor)
			}
			transientFailures++
			if transientFailures >= maxTransientPollFailures {
				return geminiOperation{}, polls, p.classifyTransportError(err, ctx, redactor)
			}
			continue
		}
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, maxGeminiJSONBytes+1))
		_ = resp.Body.Close()
		if readErr != nil {
			if ctx.Err() != nil {
				return geminiOperation{}, polls, p.classifyTransportError(ctx.Err(), ctx, redactor)
			}
			transientFailures++
			if transientFailures >= maxTransientPollFailures {
				return geminiOperation{}, polls, p.classifyTransportError(readErr, ctx, redactor)
			}
			continue
		}
		if int64(len(body)) > maxGeminiJSONBytes {
			return geminiOperation{}, polls, &ProviderError{
				ProviderID: p.id,
				Code:       "invalid_response",
				Message:    "Polling-Antwort von Gemini Veo 3.1 überschreitet das maximale Größenlimit.",
			}
		}

		if resp.StatusCode == http.StatusTooManyRequests {
			return geminiOperation{}, polls, p.classifyHTTPError(resp.StatusCode, resp.Header, body, redactor)
		}
		if resp.StatusCode >= 500 && resp.StatusCode <= 599 {
			transientFailures++
			if transientFailures >= maxTransientPollFailures {
				return geminiOperation{}, polls, p.classifyHTTPError(resp.StatusCode, resp.Header, body, redactor)
			}
			continue
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return geminiOperation{}, polls, p.classifyHTTPError(resp.StatusCode, resp.Header, body, redactor)
		}

		transientFailures = 0
		var op geminiOperation
		if err := json.Unmarshal(body, &op); err != nil {
			return geminiOperation{}, polls, &ProviderError{
				ProviderID: p.id,
				Code:       "invalid_response",
				Message:    "Ungültige Polling-Antwort von Gemini Veo 3.1.",
				Cause:      err,
			}
		}
		if op.Name == "" {
			op.Name = opName
		}
		if op.Done || op.Error != nil {
			return op, polls, nil
		}
	}
}

func (p *GeminiProvider) downloadVideo(ctx context.Context, apiKey string, redactor *mcpclient.Redactor, rawURL, fallbackMime string) (Asset, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		return Asset{}, &ProviderError{
			ProviderID: p.id,
			Code:       "invalid_response",
			Message:    "Ungültige Video-Download-URL von Gemini Veo 3.1.",
		}
	}

	dlReq, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return Asset{}, redactor.RedactError(err)
	}
	isOfficialHTTPS := strings.EqualFold(u.Scheme, "https") &&
		strings.EqualFold(u.Hostname(), "generativelanguage.googleapis.com") &&
		effectiveURLPort(u) == "443"
	if u.User == nil && (sameURLOrigin(u, p.baseURL) || isOfficialHTTPS) {
		dlReq.Header.Set(geminiAPIKeyHeader, apiKey)
	}

	resp, err := p.downloadClient.Do(dlReq)
	if err != nil {
		if errors.Is(err, netguard.ErrBlocked) {
			return Asset{}, &ProviderError{
				ProviderID: p.id,
				Code:       "upstream_error",
				Message:    "Video-Download-URL durch SSRF-Schutz blockiert.",
				Cause:      netguard.ErrBlocked,
			}
		}
		return Asset{}, p.classifyTransportError(err, ctx, redactor)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		errBody, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return Asset{}, p.classifyHTTPError(resp.StatusCode, resp.Header, errBody, redactor)
	}
	if resp.ContentLength > p.maxDownload {
		return Asset{}, fmt.Errorf("%w (Limit: %d Bytes)", ErrAssetTooLarge, p.maxDownload)
	}

	rawCT := normalizeMimeType(resp.Header.Get("Content-Type"))
	genericCT := rawCT == "" || rawCT == "application/octet-stream"
	mimeType := rawCT
	if genericCT {
		mimeType = normalizeMimeType(fallbackMime)
	}
	if !strings.HasPrefix(mimeType, "video/") {
		return Asset{}, &ProviderError{
			ProviderID: p.id,
			Code:       "invalid_response",
			Message:    fmt.Sprintf("Unerwarteter Content-Type beim Veo-Video-Download: %q", mimeType),
		}
	}

	limited := io.LimitReader(resp.Body, p.maxDownload+1)
	head := make([]byte, 512)
	n, headErr := io.ReadFull(limited, head)
	if headErr != nil && !errors.Is(headErr, io.EOF) && !errors.Is(headErr, io.ErrUnexpectedEOF) {
		return Asset{}, p.classifyTransportError(headErr, ctx, redactor)
	}
	head = head[:n]
	if len(head) == 0 {
		return Asset{}, &ProviderError{
			ProviderID: p.id,
			Code:       "invalid_response",
			Message:    "Gemini Veo 3.1 lieferte eine leere Videodatei beim Download.",
			Retryable:  true,
		}
	}
	if genericCT {
		sniffed := normalizeMimeType(http.DetectContentType(head))
		if strings.HasPrefix(sniffed, "text/") || sniffed == "application/xml" {
			return Asset{}, &ProviderError{
				ProviderID: p.id,
				Code:       "invalid_response",
				Message:    fmt.Sprintf("Unerwarteter Dateiinhalt beim Veo-Video-Download (%q).", sniffed),
			}
		}
	}

	asset, err := p.store.Save(ctx, SaveAssetInput{
		ProviderID: p.id,
		Kind:       CapabilityVideo,
		MimeType:   mimeType,
		Data:       io.MultiReader(bytes.NewReader(head), limited),
	})
	if err != nil {
		if errors.Is(err, ErrAssetTooLarge) || errors.Is(err, ErrUnsupportedMimeType) {
			return Asset{}, err
		}
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) || ctx.Err() != nil {
			return Asset{}, p.classifyTransportError(err, ctx, redactor)
		}
		return Asset{}, redactor.RedactError(err)
	}
	if asset.SizeBytes == 0 {
		_ = p.store.Delete(context.WithoutCancel(ctx), asset.ID)
		return Asset{}, &ProviderError{
			ProviderID: p.id,
			Code:       "invalid_response",
			Message:    "Gemini Veo 3.1 lieferte eine leere Videodatei beim Download.",
			Retryable:  true,
		}
	}
	if asset.SizeBytes > p.maxDownload {
		_ = p.store.Delete(context.WithoutCancel(ctx), asset.ID)
		return Asset{}, fmt.Errorf("%w (Limit: %d Bytes)", ErrAssetTooLarge, p.maxDownload)
	}
	return asset, nil
}

type veoVideoRef struct {
	URI                string `json:"uri"`
	BytesBase64Encoded string `json:"bytesBase64Encoded"`
	MimeType           string `json:"mimeType"`
}

func extractVeoVideos(raw json.RawMessage) ([]veoVideoRef, int, []string) {
	if len(raw) == 0 {
		return nil, 0, nil
	}
	var shape struct {
		GenerateVideoResponse *struct {
			GeneratedSamples []struct {
				Video *veoVideoRef `json:"video"`
			} `json:"generatedSamples"`
			RAIMediaFilteredCount   int      `json:"raiMediaFilteredCount"`
			RAIMediaFilteredReasons []string `json:"raiMediaFilteredReasons"`
		} `json:"generateVideoResponse"`
		GeneratedVideos []struct {
			Video *veoVideoRef `json:"video"`
		} `json:"generatedVideos"`
		Videos []veoVideoRef `json:"videos"`
	}
	if err := json.Unmarshal(raw, &shape); err != nil {
		return nil, 0, nil
	}
	var (
		out             []veoVideoRef
		filteredCount   int
		filteredReasons []string
	)
	if shape.GenerateVideoResponse != nil {
		filteredCount = shape.GenerateVideoResponse.RAIMediaFilteredCount
		filteredReasons = shape.GenerateVideoResponse.RAIMediaFilteredReasons
		for _, s := range shape.GenerateVideoResponse.GeneratedSamples {
			if s.Video != nil && (s.Video.URI != "" || s.Video.BytesBase64Encoded != "") {
				out = append(out, *s.Video)
			}
		}
	}
	for _, gv := range shape.GeneratedVideos {
		if gv.Video != nil && (gv.Video.URI != "" || gv.Video.BytesBase64Encoded != "") {
			out = append(out, *gv.Video)
		}
	}
	for _, v := range shape.Videos {
		if v.URI != "" || v.BytesBase64Encoded != "" {
			out = append(out, v)
		}
	}
	return out, filteredCount, filteredReasons
}

func (p *GeminiProvider) classifyHTTPError(status int, header http.Header, body []byte, redactor *mcpclient.Redactor) error {
	var envelope struct {
		Error *geminiAPIError `json:"error"`
	}
	_ = json.Unmarshal(body, &envelope)

	detail := ""
	if envelope.Error != nil && strings.TrimSpace(envelope.Error.Message) != "" {
		detail = redactor.Redact(strings.TrimSpace(envelope.Error.Message))
	} else if txt := strings.TrimSpace(string(body)); txt != "" && len(txt) < 300 {
		detail = redactor.Redact(txt)
	}
	if runes := []rune(detail); len(runes) > 500 {
		detail = string(runes[:500]) + "…"
	}

	retryAfter := parseRetryAfter(header.Get("Retry-After"))
	switch {
	case status == http.StatusTooManyRequests || (envelope.Error != nil && envelope.Error.Status == "RESOURCE_EXHAUSTED"):
		msg := "Google Gemini Rate-Limit erreicht (HTTP 429)."
		if detail != "" {
			msg = "Google Gemini Rate-Limit erreicht: " + detail
		}
		return &ProviderError{
			ProviderID: p.id,
			Code:       "rate_limited",
			StatusCode: status,
			RetryAfter: retryAfter,
			Message:    msg,
			Retryable:  true,
			Cause:      ErrRateLimited,
		}
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		msg := fmt.Sprintf("Google Gemini Authentifizierung fehlgeschlagen (HTTP %d).", status)
		if detail != "" {
			msg = fmt.Sprintf("Google Gemini Authentifizierung fehlgeschlagen (HTTP %d): %s", status, detail)
		}
		return &ProviderError{
			ProviderID: p.id,
			Code:       "auth_error",
			StatusCode: status,
			Message:    msg,
			Retryable:  false,
			Cause:      ErrProviderAuth,
		}
	case status >= 500 && status <= 599:
		msg := fmt.Sprintf("Google Gemini Serverfehler (HTTP %d).", status)
		if detail != "" {
			msg = fmt.Sprintf("Google Gemini Serverfehler (HTTP %d): %s", status, detail)
		}
		return &ProviderError{
			ProviderID: p.id,
			Code:       "upstream_error",
			StatusCode: status,
			RetryAfter: retryAfter,
			Message:    msg,
			Retryable:  true,
			Cause:      ErrProviderUnavailable,
		}
	default:
		msg := fmt.Sprintf("Google Gemini Anfrage fehlgeschlagen (HTTP %d).", status)
		if detail != "" {
			msg = fmt.Sprintf("Google Gemini Anfrage fehlgeschlagen (HTTP %d): %s", status, detail)
		}
		return &ProviderError{
			ProviderID: p.id,
			Code:       "upstream_error",
			StatusCode: status,
			Message:    msg,
			Retryable:  false,
		}
	}
}

func (p *GeminiProvider) classifyGeminiAPIError(apiErr *geminiAPIError, redactor *mcpclient.Redactor) error {
	detail := redactor.Redact(strings.TrimSpace(apiErr.Message))
	if detail == "" {
		detail = "Unbekannter Fehler in Gemini-Operation"
	}
	status := strings.ToUpper(strings.TrimSpace(apiErr.Status))
	switch {
	case apiErr.Code == 8 || apiErr.Code == http.StatusTooManyRequests || status == "RESOURCE_EXHAUSTED":
		return &ProviderError{
			ProviderID: p.id,
			Code:       "rate_limited",
			StatusCode: http.StatusTooManyRequests,
			Message:    "Google Gemini Rate-Limit erreicht: " + detail,
			Retryable:  true,
			Cause:      ErrRateLimited,
		}
	case apiErr.Code == 7 || apiErr.Code == 16 || apiErr.Code == http.StatusUnauthorized || apiErr.Code == http.StatusForbidden ||
		status == "PERMISSION_DENIED" || status == "UNAUTHENTICATED":
		return &ProviderError{
			ProviderID: p.id,
			Code:       "auth_error",
			StatusCode: http.StatusUnauthorized,
			Message:    "Google Gemini Authentifizierung fehlgeschlagen: " + detail,
			Retryable:  false,
			Cause:      ErrProviderAuth,
		}
	case apiErr.Code == 4 || status == "DEADLINE_EXCEEDED":
		return &ProviderError{
			ProviderID: p.id,
			Code:       "timeout",
			Message:    "Google Gemini Operation-Zeitüberschreitung: " + detail,
			Retryable:  true,
			Cause:      ErrTimeout,
		}
	default:
		return &ProviderError{
			ProviderID: p.id,
			Code:       "upstream_error",
			Message:    "Google Gemini Operation fehlgeschlagen: " + detail,
			Retryable:  true,
			Cause:      ErrProviderUnavailable,
		}
	}
}

func (p *GeminiProvider) classifyTransportError(err error, ctx context.Context, redactor *mcpclient.Redactor) error {
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return &ProviderError{
			ProviderID: p.id,
			Code:       "timeout",
			Message:    "Zeitüberschreitung bei Google Gemini Anfrage/Polling.",
			Retryable:  true,
			Cause:      ErrTimeout,
		}
	}
	if errors.Is(err, context.Canceled) || errors.Is(ctx.Err(), context.Canceled) {
		return context.Canceled
	}
	if errors.Is(err, netguard.ErrBlocked) {
		return &ProviderError{
			ProviderID: p.id,
			Code:       "upstream_error",
			Message:    "Verbindung durch SSRF-Schutz blockiert.",
			Cause:      netguard.ErrBlocked,
		}
	}
	return &ProviderError{
		ProviderID: p.id,
		Code:       "upstream_error",
		Message:    "Verbindung zu Google Gemini fehlgeschlagen: " + redactor.Redact(err.Error()),
		Retryable:  true,
		Cause:      ErrProviderUnavailable,
	}
}

func isSafeOperationName(name string) bool {
	name = strings.TrimSpace(name)
	if name == "" || len(name) > 512 || strings.Contains(name, "..") || strings.HasPrefix(name, "/") {
		return false
	}
	if !geminiOperationName.MatchString(name) {
		return false
	}
	for _, seg := range strings.Split(name, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return false
		}
	}
	return true
}

func normalizeImagenAspectRatio(raw string) string {
	switch strings.TrimSpace(raw) {
	case "1:1", "3:4", "4:3", "9:16", "16:9":
		return strings.TrimSpace(raw)
	case "4:5":
		return "3:4"
	default:
		return "1:1"
	}
}

func normalizeVeoAspectRatio(raw string) string {
	switch strings.TrimSpace(raw) {
	case "9:16", "4:5", "3:4":
		return "9:16"
	case "16:9", "4:3", "1:1":
		return "16:9"
	default:
		return "16:9"
	}
}

func decodeBase64Flexible(encoded string) ([]byte, error) {
	clean := strings.TrimSpace(encoded)
	if strings.HasPrefix(clean, "data:") {
		if idx := strings.Index(clean, ","); idx > 0 {
			clean = strings.TrimSpace(clean[idx+1:])
		}
	}
	if raw, err := base64.StdEncoding.DecodeString(clean); err == nil {
		return raw, nil
	}
	return base64.RawStdEncoding.DecodeString(clean)
}

func parseRetryAfter(val string) time.Duration {
	val = strings.TrimSpace(val)
	if val == "" {
		return 0
	}
	if secs, err := strconv.Atoi(val); err == nil && secs > 0 {
		return time.Duration(secs) * time.Second
	}
	if t, err := http.ParseTime(val); err == nil {
		if d := time.Until(t); d > 0 {
			return d
		}
	}
	return 0
}

func stringParam(params map[string]any, keys ...string) string {
	for _, k := range keys {
		if v, ok := params[k]; ok {
			if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
				return strings.TrimSpace(s)
			}
		}
	}
	return ""
}

func boolParam(params map[string]any, keys ...string) (bool, bool) {
	for _, k := range keys {
		if v, ok := params[k]; ok {
			if b, ok := v.(bool); ok {
				return b, true
			}
		}
	}
	return false, false
}

func intParam(params map[string]any, keys ...string) (int, bool) {
	for _, k := range keys {
		if v, ok := params[k]; ok {
			switch n := v.(type) {
			case int:
				return n, true
			case int64:
				return int(n), true
			case float64:
				return int(n), true
			}
		}
	}
	return 0, false
}

// Compile-time interface checks.
var (
	_ Provider         = (*GeminiProvider)(nil)
	_ CostEstimator    = (*GeminiProvider)(nil)
	_ TimeoutEstimator = (*GeminiProvider)(nil)
)
