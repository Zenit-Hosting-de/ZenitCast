package brandstyle

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	_ "golang.org/x/image/webp"
	"image"
	"image/color"
	_ "image/gif"
	"image/jpeg"
	_ "image/png"
	"io"
	"math"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/netguard"
)

const (
	visionDefaultTimeout   = 35 * time.Second
	visionMaxResponseBytes = 512 << 10 // 512 KiB
	visionMaxImages        = 6
	visionMaxDecodeDim     = 4096
	visionMaxDecodePixels  = 16_000_000 // 16 MP
	visionMaxEdge          = 768
	visionJPEGQuality      = 78

	defaultGeminiBaseURL = "https://generativelanguage.googleapis.com"
	defaultGeminiModel   = "gemini-3-flash-preview"
	defaultGCPLocation   = "us-central1"

	defaultOpenAIBaseURL = "https://api.openai.com"
	defaultOpenAIModel   = "gpt-5-mini"

	visionMaxStyleRunes   = 500
	visionMaxElementRunes = 120
	visionMaxElements     = 12
	visionMaxGuideRunes   = 2000
	visionMaxRuleRunes    = 500
	visionMaxRules        = 20
)

var (
	reGCPProjectID = regexp.MustCompile(`^[a-z][a-z0-9-]{4,29}$`)
	reGCPLocation  = regexp.MustCompile(`^[a-z0-9-]{2,32}$`)
	reHexColor     = regexp.MustCompile(`^#[0-9A-Fa-f]{6}$`)

	reVisionBearer       = regexp.MustCompile(`(?i)(bearer\s+)[^\s"',;}]+`)
	reVisionHeaderSecret = regexp.MustCompile(`(?i)((?:xi-api-key|x-goog-api-key|x-api-key|proxy-authorization|authorization)\s*[:=]\s*(?:(?:basic|bearer|digest|token)\s+)?)[^\s"',;}]+`)
	reVisionQuerySecret  = regexp.MustCompile(`(?i)([?&](?:api_?key|key|token|access_token)=)[^&\s"',;}]+`)
	reVisionSKToken      = regexp.MustCompile(`\bsk-[A-Za-z0-9_-]{12,}\b`)
	reVisionAIzaToken    = regexp.MustCompile(`\bAIza[A-Za-z0-9_-]{12,}\b`)
)

var visionSensitiveHeaders = []string{
	"Authorization",
	"Proxy-Authorization",
	"Cookie",
	"x-goog-api-key",
	"x-goog-user-project",
	"x-api-key",
}

// VisionConfig configures the multimodal Vision-AI backend for style analysis.
type VisionConfig struct {
	Provider     string // "gemini" or "openai"
	APIKey       string
	BearerToken  string
	BaseURL      string
	GCPProjectID string
	GCPLocation  string
	Model        string
	AllowPrivate bool
}

// VisionRequest carries fetched posts and local measurements into Vision-AI.
type VisionRequest struct {
	Posts          []FetchedPost
	Palette        []string
	StyleNotes     string
	SourcePlatform string
	SourceHandle   string
	ProfileBio     string
}

// VisionResult holds structured visual-design analysis returned by Vision-AI.
type VisionResult struct {
	Provider           string
	AnalyzedImages     int
	LayoutPattern      string
	GraphicStyle       string
	TypographyStyle    string
	TextOverlayStyle   string
	BackgroundStyle    string
	VideoStyle         string
	VisualElements     []string
	ColorRoles         *domain.BrandColorRoles
	ImagePromptGuide   string
	VideoPromptGuide   string
	VisualStyleSummary string
	DoRules            []string
	DontRules          []string
}

// VisionAnalyzer inspects post images/thumbnails with a multimodal AI model.
type VisionAnalyzer interface {
	Status(ctx context.Context) (ready bool, provider string)
	Analyze(ctx context.Context, req VisionRequest) (VisionResult, error)
}

// VisionConfigResolver resolves the active Vision-AI provider config at runtime.
type VisionConfigResolver func(ctx context.Context) (VisionConfig, error)

// VisionOption customizes the VisionAnalyzer client.
type VisionOption func(*visionClient)

// WithVisionHTTPClient overrides the HTTP client used by the VisionAnalyzer (for unit tests).
func WithVisionHTTPClient(c *http.Client) VisionOption {
	return func(v *visionClient) {
		v.httpClient = c
	}
}

type visionClient struct {
	resolver   VisionConfigResolver
	httpClient *http.Client
	timeout    time.Duration
}

// NewVisionAnalyzer returns a VisionAnalyzer backed by resolver.
func NewVisionAnalyzer(resolver VisionConfigResolver, opts ...VisionOption) VisionAnalyzer {
	v := &visionClient{
		resolver: resolver,
		timeout:  visionDefaultTimeout,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(v)
		}
	}
	return v
}

// Status reports whether a usable Vision-AI provider configuration is active.
func (v *visionClient) Status(ctx context.Context) (bool, string) {
	if v == nil || v.resolver == nil {
		return false, ""
	}
	cfg, err := v.resolver(ctx)
	if err != nil {
		return false, ""
	}
	provider := strings.ToLower(strings.TrimSpace(cfg.Provider))
	switch provider {
	case "gemini":
		if strings.TrimSpace(cfg.APIKey) != "" || strings.TrimSpace(cfg.BearerToken) != "" {
			return true, "gemini"
		}
		return false, ""
	case "openai":
		if strings.TrimSpace(cfg.APIKey) != "" {
			return true, "openai"
		}
		return false, ""
	default:
		return false, ""
	}
}

// Analyze selects diverse post images, downscales them in pure Go, invokes the
// configured multimodal AI provider, and returns a sanitized VisionResult.
func (v *visionClient) Analyze(ctx context.Context, req VisionRequest) (VisionResult, error) {
	if v == nil || v.resolver == nil {
		return VisionResult{}, errors.New("kein Vision-AI-Provider konfiguriert")
	}
	cfg, err := v.resolver(ctx)
	if err != nil {
		return VisionResult{}, fmt.Errorf("Vision-AI-Konfiguration fehlgeschlagen: %s", redactVision(err.Error()))
	}
	provider := strings.ToLower(strings.TrimSpace(cfg.Provider))
	secrets := visionSecrets(cfg)

	switch provider {
	case "gemini":
		if strings.TrimSpace(cfg.APIKey) == "" && strings.TrimSpace(cfg.BearerToken) == "" {
			return VisionResult{}, errors.New("kein Gemini-API-Key oder OAuth-Token für die Vision-Analyse konfiguriert")
		}
	case "openai":
		if strings.TrimSpace(cfg.APIKey) == "" {
			return VisionResult{}, errors.New("kein OpenAI-API-Key für die Vision-Analyse konfiguriert")
		}
	default:
		return VisionResult{}, errors.New("nicht unterstützter oder fehlender Vision-AI-Provider")
	}

	images := prepareVisionImages(req.Posts)
	if len(images) == 0 {
		return VisionResult{}, errors.New("keine auswertbaren Bilder für die Vision-Analyse")
	}

	prompt := buildVisionPrompt(req, len(images))
	client := v.clientForConfig(cfg)
	if v.httpClient == nil {
		defer client.CloseIdleConnections()
	}

	var rawText string
	switch provider {
	case "gemini":
		rawText, err = v.callGemini(ctx, client, cfg, prompt, images, secrets)
	case "openai":
		rawText, err = v.callOpenAI(ctx, client, cfg, prompt, images, secrets)
	}
	if err != nil {
		return VisionResult{}, err
	}

	vr, err := parseVisionResult(rawText, provider, len(images))
	if err != nil {
		return VisionResult{}, fmt.Errorf("Vision-AI-Antwort ungültig: %s", redactVision(err.Error(), secrets...))
	}
	return vr, nil
}

func (v *visionClient) clientForConfig(cfg VisionConfig) *http.Client {
	if v.httpClient != nil {
		if v.httpClient.Timeout > 0 {
			return v.httpClient
		}
		cp := *v.httpClient
		cp.Timeout = v.timeout
		return &cp
	}
	return newVisionHTTPClient(v.timeout, cfg.AllowPrivate)
}

func newVisionHTTPClient(timeout time.Duration, allowPrivate bool) *http.Client {
	if timeout <= 0 {
		timeout = visionDefaultTimeout
	}
	tr := &http.Transport{
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          10,
		IdleConnTimeout:       30 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: timeout,
		ExpectContinueTimeout: 1 * time.Second,
	}
	dialer := &net.Dialer{
		Timeout:   10 * time.Second,
		KeepAlive: 30 * time.Second,
	}
	netguard.Guard(tr, dialer, func(ap netip.AddrPort) error {
		return netguard.Check(ap, !allowPrivate)
	})
	return &http.Client{
		Transport: tr,
		Timeout:   timeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return errors.New("zu viele Weiterleitungen")
			}
			if len(via) > 0 && strings.EqualFold(via[len(via)-1].URL.Scheme, "https") && !strings.EqualFold(req.URL.Scheme, "https") {
				return errors.New("weiterleitung von HTTPS auf HTTP ist nicht erlaubt")
			}
			if len(via) > 0 && !sameOrigin(via[0].URL, req.URL) {
				for _, h := range visionSensitiveHeaders {
					req.Header.Del(h)
				}
			}
			return nil
		},
	}
}

func visionSecrets(cfg VisionConfig) []string {
	var out []string
	if s := strings.TrimSpace(cfg.APIKey); s != "" {
		out = append(out, s)
	}
	if s := strings.TrimSpace(cfg.BearerToken); s != "" {
		out = append(out, s)
	}
	return out
}

func redactVision(s string, secrets ...string) string {
	if s == "" {
		return ""
	}
	clean := make([]string, 0, len(secrets)*3)
	seen := make(map[string]struct{}, len(secrets)*3)
	for _, sec := range secrets {
		if sec == "" {
			continue
		}
		for _, candidate := range []string{sec, url.QueryEscape(sec), url.PathEscape(sec)} {
			if candidate == "" {
				continue
			}
			if _, ok := seen[candidate]; ok {
				continue
			}
			seen[candidate] = struct{}{}
			clean = append(clean, candidate)
		}
	}
	sort.Slice(clean, func(i, j int) bool {
		return len(clean[i]) > len(clean[j])
	})
	for _, sec := range clean {
		s = strings.ReplaceAll(s, sec, "[REDACTED]")
	}
	s = reVisionBearer.ReplaceAllString(s, "${1}[REDACTED]")
	s = reVisionHeaderSecret.ReplaceAllString(s, "${1}[REDACTED]")
	s = reVisionQuerySecret.ReplaceAllString(s, "${1}[REDACTED]")
	s = reVisionSKToken.ReplaceAllString(s, "[REDACTED]")
	s = reVisionAIzaToken.ReplaceAllString(s, "[REDACTED]")
	return s
}

func validateVisionBaseURL(raw string, stripSuffixes ...string) (string, error) {
	trimmed := strings.TrimRight(strings.TrimSpace(raw), "/")
	if trimmed == "" {
		return "", errors.New("leere Basis-URL")
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return "", errors.New("ungültige Basis-URL")
	}
	if (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", errors.New("Basis-URL muss http oder https mit Host verwenden")
	}
	if u.User != nil {
		return "", errors.New("Basis-URL darf keine eingebetteten Zugangsdaten enthalten")
	}
	p := strings.TrimRight(u.Path, "/")
	for _, suf := range stripSuffixes {
		if strings.HasSuffix(strings.ToLower(p), strings.ToLower(suf)) {
			p = strings.TrimRight(p[:len(p)-len(suf)], "/")
			break
		}
	}
	u.Path = p
	u.RawPath = ""
	return strings.TrimRight(u.String(), "/"), nil
}

func isDefaultGeminiBaseURL(raw string) bool {
	trimmed := strings.TrimRight(strings.TrimSpace(raw), "/")
	if trimmed == "" {
		return true
	}
	base, err := validateVisionBaseURL(trimmed, "/v1beta", "/v1")
	if err != nil {
		return false
	}
	return strings.EqualFold(base, defaultGeminiBaseURL)
}

func (v *visionClient) callGemini(ctx context.Context, client *http.Client, cfg VisionConfig, prompt string, images []string, secrets []string) (string, error) {
	model := strings.TrimSpace(cfg.Model)
	if model == "" {
		model = defaultGeminiModel
	}
	bearer := strings.TrimSpace(cfg.BearerToken)
	apiKey := strings.TrimSpace(cfg.APIKey)
	project := strings.TrimSpace(cfg.GCPProjectID)
	rawBase := strings.TrimSpace(cfg.BaseURL)

	var endpoint string
	headers := map[string]string{
		"Content-Type": "application/json",
		"Accept":       "application/json",
	}

	if bearer != "" && project != "" && (rawBase == "" || isDefaultGeminiBaseURL(rawBase)) {
		if !reGCPProjectID.MatchString(project) {
			return "", errors.New("ungültige GCP-Projekt-ID für Vertex AI")
		}
		loc := strings.TrimSpace(cfg.GCPLocation)
		if loc == "" {
			loc = defaultGCPLocation
		}
		if !reGCPLocation.MatchString(loc) {
			return "", errors.New("ungültige GCP-Location für Vertex AI")
		}
		endpoint = fmt.Sprintf(
			"https://%s-aiplatform.googleapis.com/v1/projects/%s/locations/%s/publishers/google/models/%s:generateContent",
			loc, url.PathEscape(project), url.PathEscape(loc), url.PathEscape(model),
		)
		headers["Authorization"] = "Bearer " + bearer
		headers["x-goog-user-project"] = project
	} else {
		if rawBase == "" {
			rawBase = defaultGeminiBaseURL
		}
		base, err := validateVisionBaseURL(rawBase, "/v1beta", "/v1")
		if err != nil {
			return "", fmt.Errorf("Gemini-Konfiguration: %s", redactVision(err.Error(), secrets...))
		}
		endpoint = fmt.Sprintf("%s/v1beta/models/%s:generateContent", base, url.PathEscape(model))
		if bearer != "" {
			headers["Authorization"] = "Bearer " + bearer
		} else {
			headers["x-goog-api-key"] = apiKey
		}
	}

	parts := make([]map[string]any, 0, len(images)+1)
	parts = append(parts, map[string]any{"text": prompt})
	for _, b64 := range images {
		parts = append(parts, map[string]any{
			"inline_data": map[string]any{
				"mime_type": "image/jpeg",
				"data":      b64,
			},
		})
	}

	payload := map[string]any{
		"contents": []map[string]any{
			{
				"role":  "user",
				"parts": parts,
			},
		},
		"generationConfig": map[string]any{
			"responseMimeType": "application/json",
			"temperature":      0.2,
		},
	}

	respBytes, err := postVisionJSON(ctx, client, endpoint, headers, payload, secrets)
	if err != nil {
		return "", err
	}

	var parsed struct {
		Candidates []struct {
			Content struct {
				Parts []struct {
					Text string `json:"text"`
				} `json:"parts"`
			} `json:"content"`
		} `json:"candidates"`
	}
	if err := json.Unmarshal(respBytes, &parsed); err != nil {
		return "", fmt.Errorf("Gemini-Antwort konnte nicht geparst werden: %s", redactVision(err.Error(), secrets...))
	}
	if len(parsed.Candidates) == 0 {
		return "", errors.New("Gemini-Antwort enthält keine Kandidaten")
	}
	var sb strings.Builder
	for _, part := range parsed.Candidates[0].Content.Parts {
		if part.Text != "" {
			sb.WriteString(part.Text)
		}
	}
	text := strings.TrimSpace(sb.String())
	if text == "" {
		return "", errors.New("Gemini-Antwort enthält keinen Text")
	}
	return text, nil
}

func (v *visionClient) callOpenAI(ctx context.Context, client *http.Client, cfg VisionConfig, prompt string, images []string, secrets []string) (string, error) {
	model := strings.TrimSpace(cfg.Model)
	if model == "" {
		model = defaultOpenAIModel
	}
	rawBase := strings.TrimSpace(cfg.BaseURL)
	if rawBase == "" {
		rawBase = defaultOpenAIBaseURL
	}
	base, err := validateVisionBaseURL(rawBase, "/v1")
	if err != nil {
		return "", fmt.Errorf("OpenAI-Konfiguration: %s", redactVision(err.Error(), secrets...))
	}
	endpoint := base + "/v1/chat/completions"
	headers := map[string]string{
		"Content-Type":  "application/json",
		"Accept":        "application/json",
		"Authorization": "Bearer " + strings.TrimSpace(cfg.APIKey),
	}

	content := make([]map[string]any, 0, len(images)+1)
	content = append(content, map[string]any{
		"type": "text",
		"text": prompt,
	})
	for _, b64 := range images {
		content = append(content, map[string]any{
			"type": "image_url",
			"image_url": map[string]any{
				"url":    "data:image/jpeg;base64," + b64,
				"detail": "high",
			},
		})
	}

	payload := map[string]any{
		"model":       model,
		"temperature": 0.2,
		"response_format": map[string]any{
			"type": "json_object",
		},
		"messages": []map[string]any{
			{
				"role":    "user",
				"content": content,
			},
		},
	}

	respBytes, err := postVisionJSON(ctx, client, endpoint, headers, payload, secrets)
	if err != nil {
		return "", err
	}

	var parsed struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(respBytes, &parsed); err != nil {
		return "", fmt.Errorf("OpenAI-Antwort konnte nicht geparst werden: %s", redactVision(err.Error(), secrets...))
	}
	if len(parsed.Choices) == 0 {
		return "", errors.New("OpenAI-Antwort enthält keine Choices")
	}
	text := strings.TrimSpace(parsed.Choices[0].Message.Content)
	if text == "" {
		return "", errors.New("OpenAI-Antwort enthält keinen Inhalt")
	}
	return text, nil
}

func postVisionJSON(ctx context.Context, client *http.Client, endpoint string, headers map[string]string, payload any, secrets []string) ([]byte, error) {
	u, err := url.Parse(endpoint)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
		return nil, errors.New("ungültige Ziel-URL für Vision-AI")
	}
	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("Vision-AI-Request konnte nicht serialisiert werden: %s", redactVision(err.Error(), secrets...))
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), bytes.NewReader(bodyBytes))
	if err != nil {
		return nil, fmt.Errorf("Vision-AI-Request konnte nicht erstellt werden: %s", redactVision(err.Error(), secrets...))
	}
	req.Header.Set("User-Agent", "ZenitCast-BrandStyle/2.0")
	for k, val := range headers {
		req.Header.Set(k, val)
	}

	resp, err := client.Do(req)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return nil, err
		}
		return nil, fmt.Errorf("Vision-AI-Anfrage fehlgeschlagen: %s", redactVision(err.Error(), secrets...))
	}
	defer resp.Body.Close()

	data, err := readVisionCapped(resp.Body, visionMaxResponseBytes)
	if err != nil {
		return nil, fmt.Errorf("Vision-AI-Antwort zu groß oder nicht lesbar: %s", redactVision(err.Error(), secrets...))
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		msg := extractVisionErrorMessage(data)
		return nil, fmt.Errorf("Vision-AI HTTP %d: %s", resp.StatusCode, redactVision(msg, secrets...))
	}
	return data, nil
}

func readVisionCapped(r io.Reader, limit int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("exceeded %d bytes", limit)
	}
	return data, nil
}

func extractVisionErrorMessage(body []byte) string {
	trimmed := strings.TrimSpace(string(body))
	if trimmed == "" {
		return "empty error response"
	}
	var env struct {
		Error   any    `json:"error"`
		Message string `json:"message"`
	}
	if json.Unmarshal(body, &env) == nil {
		switch e := env.Error.(type) {
		case string:
			if e != "" {
				return e
			}
		case map[string]any:
			if m, ok := e["message"].(string); ok && m != "" {
				return m
			}
		}
		if env.Message != "" {
			return env.Message
		}
	}
	if len(trimmed) > 300 {
		trimmed = trimmed[:300]
	}
	return trimmed
}

func prepareVisionImages(posts []FetchedPost) []string {
	type rankedPost struct {
		post  FetchedPost
		score int64
		index int
	}

	buckets := map[string][]rankedPost{
		"image":    {},
		"carousel": {},
		"video":    {},
	}

	for i, p := range posts {
		if len(p.ImageBytes) == 0 && len(p.ExtraImages) == 0 {
			continue
		}
		mt := strings.ToLower(strings.TrimSpace(p.MediaType))
		switch mt {
		case "carousel":
		case "video":
		default:
			mt = "image"
		}
		buckets[mt] = append(buckets[mt], rankedPost{
			post:  p,
			score: p.Likes + p.Comments*2,
			index: i,
		})
	}

	sortBucket := func(list []rankedPost) {
		sort.SliceStable(list, func(i, j int) bool {
			if list[i].score != list[j].score {
				return list[i].score > list[j].score
			}
			if !list[i].post.Timestamp.Equal(list[j].post.Timestamp) {
				return list[i].post.Timestamp.After(list[j].post.Timestamp)
			}
			return list[i].index < list[j].index
		})
	}

	order := []string{"image", "carousel", "video"}
	for _, k := range order {
		sortBucket(buckets[k])
	}

	result := make([]string, 0, visionMaxImages)
	offsets := map[string]int{"image": 0, "carousel": 0, "video": 0}
	var topCarouselExtras [][]byte
	if len(buckets["carousel"]) > 0 && len(buckets["carousel"][0].post.ExtraImages) > 0 {
		topCarouselExtras = buckets["carousel"][0].post.ExtraImages
	}

	// Round-robin across image, carousel, video until visionMaxImages valid images are collected.
	for len(result) < visionMaxImages {
		progressed := false
		for _, k := range order {
			if len(result) >= visionMaxImages {
				break
			}
			list := buckets[k]
			for offsets[k] < len(list) {
				candidate := list[offsets[k]].post.ImageBytes
				offsets[k]++
				if b64, ok := decodeDownscaleJPEG(candidate); ok {
					result = append(result, b64)
					progressed = true
					break
				}
			}
		}
		if !progressed {
			break
		}
	}

	// Include 1 ExtraImages slide from top carousel if slots remain.
	if len(result) < visionMaxImages && len(topCarouselExtras) > 0 {
		for _, extra := range topCarouselExtras {
			if b64, ok := decodeDownscaleJPEG(extra); ok {
				result = append(result, b64)
				break
			}
		}
	}

	return result
}

func decodeDownscaleJPEG(raw []byte) (string, bool) {
	if len(raw) == 0 {
		return "", false
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil {
		return "", false
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > visionMaxDecodeDim || cfg.Height > visionMaxDecodeDim {
		return "", false
	}
	if int64(cfg.Width)*int64(cfg.Height) > visionMaxDecodePixels {
		return "", false
	}

	src, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return "", false
	}

	dst := downscaleImage(src, visionMaxEdge)
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, dst, &jpeg.Options{Quality: visionJPEGQuality}); err != nil {
		return "", false
	}
	return base64.StdEncoding.EncodeToString(buf.Bytes()), true
}

func downscaleImage(src image.Image, maxEdge int) image.Image {
	b := src.Bounds()
	srcW := b.Dx()
	srcH := b.Dy()
	if srcW <= 0 || srcH <= 0 {
		return src
	}
	longest := srcW
	if srcH > longest {
		longest = srcH
	}
	if longest <= maxEdge {
		return src
	}

	scale := float64(maxEdge) / float64(longest)
	dstW := int(math.Round(float64(srcW) * scale))
	dstH := int(math.Round(float64(srcH) * scale))
	if dstW < 1 {
		dstW = 1
	}
	if dstH < 1 {
		dstH = 1
	}

	dst := image.NewRGBA(image.Rect(0, 0, dstW, dstH))
	xRatio := float64(srcW-1) / float64(maxInt(dstW-1, 1))
	yRatio := float64(srcH-1) / float64(maxInt(dstH-1, 1))

	for y := 0; y < dstH; y++ {
		sy := float64(y) * yRatio
		y0 := int(math.Floor(sy))
		y1 := y0 + 1
		if y1 >= srcH {
			y1 = srcH - 1
		}
		fy := sy - float64(y0)
		for x := 0; x < dstW; x++ {
			sx := float64(x) * xRatio
			x0 := int(math.Floor(sx))
			x1 := x0 + 1
			if x1 >= srcW {
				x1 = srcW - 1
			}
			fx := sx - float64(x0)

			c00 := src.At(b.Min.X+x0, b.Min.Y+y0)
			c10 := src.At(b.Min.X+x1, b.Min.Y+y0)
			c01 := src.At(b.Min.X+x0, b.Min.Y+y1)
			c11 := src.At(b.Min.X+x1, b.Min.Y+y1)

			dst.SetRGBA(x, y, bilerpRGBA(c00, c10, c01, c11, fx, fy))
		}
	}
	return dst
}

func bilerpRGBA(c00, c10, c01, c11 color.Color, fx, fy float64) color.RGBA {
	r00, g00, b00, a00 := c00.RGBA()
	r10, g10, b10, a10 := c10.RGBA()
	r01, g01, b01, a01 := c01.RGBA()
	r11, g11, b11, a11 := c11.RGBA()

	interp := func(v00, v10, v01, v11 uint32) uint8 {
		top := float64(v00)*(1-fx) + float64(v10)*fx
		bot := float64(v01)*(1-fx) + float64(v11)*fx
		val := (top*(1-fy) + bot*fy) / 257.0
		if val < 0 {
			return 0
		}
		if val > 255 {
			return 255
		}
		return uint8(math.Round(val))
	}

	return color.RGBA{
		R: interp(r00, r10, r01, r11),
		G: interp(g00, g10, g01, g11),
		B: interp(b00, b10, b01, b11),
		A: interp(a00, a10, a01, a11),
	}
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func buildVisionPrompt(req VisionRequest, imageCount int) string {
	var sb strings.Builder
	sb.WriteString("Analyze these ")
	sb.WriteString(fmt.Sprintf("%d", imageCount))
	sb.WriteString(" social media post images/thumbnails from ")
	if p := strings.TrimSpace(req.SourcePlatform); p != "" {
		sb.WriteString(p)
	} else {
		sb.WriteString("a social account")
	}
	if h := strings.TrimSpace(req.SourceHandle); h != "" {
		sb.WriteString(" (@")
		sb.WriteString(strings.TrimPrefix(h, "@"))
		sb.WriteString(")")
	}
	sb.WriteString(".\n")
	if bio := strings.TrimSpace(req.ProfileBio); bio != "" {
		sb.WriteString("Account bio: ")
		sb.WriteString(bio)
		sb.WriteString("\n")
	}
	if len(req.Palette) > 0 {
		sb.WriteString("Locally measured dominant hex palette: ")
		sb.WriteString(strings.Join(req.Palette, ", "))
		sb.WriteString(".\n")
	}
	if notes := strings.TrimSpace(req.StyleNotes); notes != "" {
		sb.WriteString("Brand owner style notes: ")
		sb.WriteString(notes)
		sb.WriteString("\n")
	}
	sb.WriteString(`
Return ONLY a single valid JSON object (no markdown fences, no commentary) with these exact keys:
{
  "layoutPattern": "German description of layout, framing, whitespace, split/grid/card structure",
  "graphicStyle": "German description of graphic vs. photographic vs. illustration style",
  "typographyStyle": "German description of typography feel (serif/sans, bold/minimal, alignment)",
  "textOverlayStyle": "German description of text overlays, badges, banners, headline cards",
  "backgroundStyle": "German description of backgrounds (solid, gradient, studio, real-world, textured)",
  "videoStyle": "German description of video/reel framing and pacing inferred from thumbnails (empty if none)",
  "visualElements": ["recurring motifs, icons, shapes, frames, textures in German (max 12)"],
  "colorRoles": {
    "background": "#RRGGBB",
    "surface": "#RRGGBB",
    "accent": "#RRGGBB",
    "text": "#RRGGBB"
  },
  "imagePromptGuide": "Concrete English prompt guide for AI image generation (e.g. Nano Banana, Antigravity, GPT Image) capturing exact visual DNA",
  "videoPromptGuide": "Concrete English prompt guide for Veo 3.1 video generation capturing camera, lighting, motion, mood",
  "visualStyleSummary": "Cohesive German summary of the brand visual identity for prompts",
  "doRules": ["German Do-rules for visual consistency (max 20)"],
  "dontRules": ["German Dont-rules to avoid off-brand visuals (max 20)"]
}
Only include valid #RRGGBB hex codes in colorRoles; omit or leave empty any unknown role.`)
	return sb.String()
}

type visionJSONPayload struct {
	LayoutPattern    string   `json:"layoutPattern"`
	GraphicStyle     string   `json:"graphicStyle"`
	TypographyStyle  string   `json:"typographyStyle"`
	TextOverlayStyle string   `json:"textOverlayStyle"`
	BackgroundStyle  string   `json:"backgroundStyle"`
	VideoStyle       string   `json:"videoStyle"`
	VisualElements   []string `json:"visualElements"`
	ColorRoles       *struct {
		Background string `json:"background"`
		Surface    string `json:"surface"`
		Accent     string `json:"accent"`
		Text       string `json:"text"`
	} `json:"colorRoles"`
	ImagePromptGuide   string   `json:"imagePromptGuide"`
	VideoPromptGuide   string   `json:"videoPromptGuide"`
	VisualStyleSummary string   `json:"visualStyleSummary"`
	DoRules            []string `json:"doRules"`
	DontRules          []string `json:"dontRules"`
}

func parseVisionResult(raw, provider string, analyzedImages int) (VisionResult, error) {
	cleaned := stripCodeFences(raw)
	if cleaned == "" {
		return VisionResult{}, errors.New("leere JSON-Antwort")
	}
	var payload visionJSONPayload
	if err := json.Unmarshal([]byte(cleaned), &payload); err != nil {
		return VisionResult{}, err
	}

	res := VisionResult{
		Provider:           provider,
		AnalyzedImages:     analyzedImages,
		LayoutPattern:      sanitizeVisionText(payload.LayoutPattern, visionMaxStyleRunes),
		GraphicStyle:       sanitizeVisionText(payload.GraphicStyle, visionMaxStyleRunes),
		TypographyStyle:    sanitizeVisionText(payload.TypographyStyle, visionMaxStyleRunes),
		TextOverlayStyle:   sanitizeVisionText(payload.TextOverlayStyle, visionMaxStyleRunes),
		BackgroundStyle:    sanitizeVisionText(payload.BackgroundStyle, visionMaxStyleRunes),
		VideoStyle:         sanitizeVisionText(payload.VideoStyle, visionMaxStyleRunes),
		VisualElements:     sanitizeVisionList(payload.VisualElements, visionMaxElements, visionMaxElementRunes),
		ImagePromptGuide:   sanitizeVisionText(payload.ImagePromptGuide, visionMaxGuideRunes),
		VideoPromptGuide:   sanitizeVisionText(payload.VideoPromptGuide, visionMaxGuideRunes),
		VisualStyleSummary: sanitizeVisionText(payload.VisualStyleSummary, visionMaxGuideRunes),
		DoRules:            sanitizeVisionList(payload.DoRules, visionMaxRules, visionMaxRuleRunes),
		DontRules:          sanitizeVisionList(payload.DontRules, visionMaxRules, visionMaxRuleRunes),
	}

	if payload.ColorRoles != nil {
		cr := &domain.BrandColorRoles{
			Background: normalizeHexColor(payload.ColorRoles.Background),
			Surface:    normalizeHexColor(payload.ColorRoles.Surface),
			Accent:     normalizeHexColor(payload.ColorRoles.Accent),
			Text:       normalizeHexColor(payload.ColorRoles.Text),
		}
		if cr.Background != "" || cr.Surface != "" || cr.Accent != "" || cr.Text != "" {
			res.ColorRoles = cr
		}
	}

	return res, nil
}

func stripCodeFences(raw string) string {
	s := strings.TrimSpace(raw)
	if strings.HasPrefix(s, "```") {
		if idx := strings.IndexByte(s, '\n'); idx >= 0 {
			s = s[idx+1:]
		} else {
			s = strings.TrimPrefix(s, "```")
		}
		if end := strings.LastIndex(s, "```"); end >= 0 {
			s = s[:end]
		}
		s = strings.TrimSpace(s)
	}
	return s
}

func sanitizeVisionText(raw string, maxRunes int) string {
	cleaned := strings.Map(func(r rune) rune {
		if r == '\n' || r == '\r' || r == '\t' {
			return ' '
		}
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, raw)
	cleaned = strings.Join(strings.Fields(cleaned), " ")
	if maxRunes > 0 && utf8.RuneCountInString(cleaned) > maxRunes {
		cleaned = strings.TrimSpace(string([]rune(cleaned)[:maxRunes]))
	}
	return cleaned
}

func sanitizeVisionList(in []string, maxItems, maxRunes int) []string {
	if len(in) == 0 {
		return nil
	}
	out := make([]string, 0, minInt(len(in), maxItems))
	seen := make(map[string]struct{}, len(in))
	for _, raw := range in {
		item := sanitizeVisionText(raw, maxRunes)
		if item == "" {
			continue
		}
		key := strings.ToLower(item)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, item)
		if len(out) >= maxItems {
			break
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func normalizeHexColor(raw string) string {
	s := strings.TrimSpace(raw)
	if !reHexColor.MatchString(s) {
		return ""
	}
	return strings.ToUpper(s)
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// MergeVision overlays structured Vision-AI design insights onto an existing
// BrandStyleProfile while preserving all locally measured stats.
func MergeVision(profile domain.BrandStyleProfile, vr VisionResult, notes string) domain.BrandStyleProfile {
	out := profile
	out.VisionAnalyzedImages = vr.AnalyzedImages
	out.VisionProvider = sanitizeVisionText(vr.Provider, 64)

	if vr.LayoutPattern != "" {
		out.LayoutPattern = vr.LayoutPattern
	}
	if vr.GraphicStyle != "" {
		out.GraphicStyle = vr.GraphicStyle
	}
	if vr.TypographyStyle != "" {
		out.TypographyStyle = vr.TypographyStyle
	}
	if vr.TextOverlayStyle != "" {
		out.TextOverlayStyle = vr.TextOverlayStyle
	}
	if vr.BackgroundStyle != "" {
		out.BackgroundStyle = vr.BackgroundStyle
	}
	if vr.VideoStyle != "" {
		out.VideoStyle = vr.VideoStyle
	}
	if len(vr.VisualElements) > 0 {
		out.VisualElements = append([]string(nil), vr.VisualElements...)
	}
	if vr.ColorRoles != nil {
		var merged domain.BrandColorRoles
		if out.ColorRoles != nil {
			merged = *out.ColorRoles
		}
		if vr.ColorRoles.Background != "" {
			merged.Background = vr.ColorRoles.Background
		}
		if vr.ColorRoles.Surface != "" {
			merged.Surface = vr.ColorRoles.Surface
		}
		if vr.ColorRoles.Accent != "" {
			merged.Accent = vr.ColorRoles.Accent
		}
		if vr.ColorRoles.Text != "" {
			merged.Text = vr.ColorRoles.Text
		}
		if merged.Background != "" || merged.Surface != "" || merged.Accent != "" || merged.Text != "" {
			out.ColorRoles = &merged
		}
	}
	if vr.ImagePromptGuide != "" {
		out.ImagePromptGuide = vr.ImagePromptGuide
	}
	if vr.VideoPromptGuide != "" {
		out.VideoPromptGuide = vr.VideoPromptGuide
	}

	cleanNotes := sanitizeVisionText(notes, visionMaxGuideRunes)
	if vr.VisualStyleSummary != "" {
		summary := vr.VisualStyleSummary
		if cleanNotes != "" && !strings.Contains(strings.ToLower(summary), strings.ToLower(cleanNotes)) {
			summary = sanitizeVisionText(summary+" "+cleanNotes, visionMaxGuideRunes)
		}
		out.VisualStyle = summary
	}

	out.DoRules = mergeUniqueRules(out.DoRules, vr.DoRules, visionMaxRules)
	out.DontRules = mergeUniqueRules(out.DontRules, vr.DontRules, visionMaxRules)
	return out
}

func mergeUniqueRules(existing, extra []string, maxItems int) []string {
	out := make([]string, 0, minInt(len(existing)+len(extra), maxItems))
	seen := make(map[string]struct{}, len(existing)+len(extra))
	add := func(list []string) {
		for _, r := range list {
			item := sanitizeVisionText(r, visionMaxRuleRunes)
			if item == "" {
				continue
			}
			key := strings.ToLower(item)
			if _, ok := seen[key]; ok {
				continue
			}
			seen[key] = struct{}{}
			out = append(out, item)
			if len(out) >= maxItems {
				return
			}
		}
	}
	add(existing)
	if len(out) < maxItems {
		add(extra)
	}
	return out
}
