package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"math"
	"strings"

	_ "golang.org/x/image/webp"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/media/card"
)

// BrowserCaptureRequest describes live Chrome pages requested by the
// zenit-browser-reel-v1 video model.
type BrowserCaptureRequest struct {
	URLs     []string
	AuthMode string
	MaskPII  *bool
}

// BrowserCaptureRunner captures live web pages as Retina RGBA screens for
// RenderBrowserReel. It returns (screens, authenticated, error).
type BrowserCaptureRunner func(ctx context.Context, req BrowserCaptureRequest) ([]card.BrowserReelScreen, bool, error)

// SocialCard is a deterministic pure-Go image/video provider backed by
// internal/media/card (and optionally headless Chrome for browser Reels).
type SocialCard struct {
	cfg            ProviderConfig
	browserCapture BrowserCaptureRunner
}

// NewSocialCard constructs the deterministic social-card provider.
func NewSocialCard(cfg ProviderConfig, opts ...Option) *SocialCard {
	if cfg.ID == "" {
		cfg.ID = "social-card"
	}
	var po providerOptions
	for _, opt := range opts {
		if opt != nil {
			opt(&po)
		}
	}
	return &SocialCard{cfg: cfg, browserCapture: po.browserCapture}
}

// WithSocialCardBrowserCapture attaches a live Chrome capture runner to
// SocialCard for the zenit-browser-reel-v1 model.
func WithSocialCardBrowserCapture(fn BrowserCaptureRunner) Option {
	return func(o *providerOptions) {
		o.browserCapture = fn
	}
}

func (s *SocialCard) ID() string          { return "social-card" }
func (s *SocialCard) DisplayName() string { return "Zenit Social-Card (Deterministisch)" }

func (s *SocialCard) Capabilities() Capabilities {
	return Capabilities{
		ID:          s.ID(),
		DisplayName: s.DisplayName(),
		Kinds:       []string{KindImage, KindVideo},
		Models: map[string][]string{
			KindImage: {"zenit-card-v1"},
			KindVideo: {"zenit-reel-v1", "zenit-browser-reel-v1"},
		},
		AspectRatios:       []string{"1:1", "4:5", "5:4", "16:9", "9:16", "4:3", "3:4"},
		MaxDurationSeconds: 15,
	}
}

// TestConnection succeeds immediately without network access because rendering
// happens locally in pure Go (and ffmpeg for 9:16 Reels).
func (s *SocialCard) TestConnection(ctx context.Context) (string, []string, error) {
	if err := ctx.Err(); err != nil {
		return "none", nil, err
	}
	return "none", []string{"zenit-card-v1", "zenit-reel-v1", "zenit-browser-reel-v1"}, nil
}

func (s *SocialCard) buildSpecAndTheme(prompt, aspectRatio string, params map[string]any, sourceImage []byte) (card.Spec, card.Theme, error) {
	theme := card.DefaultZenitTheme()
	if s.cfg.Extra != nil {
		if bn := s.cfg.extraString("brandName"); bn != "" {
			theme.BrandName = bn
		}
		if bd := s.cfg.extraString("brandDomain"); bd != "" {
			theme.Domain = bd
		}
	}

	// Optional brandStyle overlay (accepts *domain.BrandStyleProfile, domain.BrandStyleProfile, or JSON map).
	if rawBS, ok := params["brandStyle"]; ok && rawBS != nil {
		if bs, err := decodeBrandStyle(rawBS); err == nil && bs != nil {
			theme = card.ThemeFromBrandStyle(theme, bs)
		}
	}

	// Optional explicit cardTheme overlay.
	if rawTheme, ok := params["cardTheme"]; ok && rawTheme != nil {
		if override, err := decodeCardTheme(rawTheme); err == nil {
			theme = mergeCardTheme(theme, override)
		}
	}
	if bn := paramString(params, "brandName"); bn != "" {
		theme.BrandName = bn
	}
	if bd := paramString(params, "brandDomain"); bd != "" {
		theme.Domain = bd
	}

	// Cap prompt runes before parsing to guard against oversized CPU input.
	if r := []rune(prompt); len(r) > 4000 {
		prompt = string(r[:4000])
	}

	templateHint := paramString(params, "cardTemplate")
	var spec card.Spec
	if rawSpec, ok := params["cardSpec"]; ok && rawSpec != nil {
		decoded, err := decodeCardSpec(rawSpec)
		if err != nil {
			return card.Spec{}, card.Theme{}, newProviderError(s.ID(), 0, fmt.Sprintf("invalid cardSpec: %v", err), ErrInvalidResponse)
		}
		spec = decoded
		if spec.AspectRatio == "" && aspectRatio != "" {
			spec.AspectRatio = aspectRatio
		}
		if spec.Template == "" && templateHint != "" {
			spec.Template = templateHint
		}
	} else {
		spec = card.SpecFromPrompt(prompt, aspectRatio, templateHint)
	}

	if spec.EventDateLabel == "" {
		if dl := paramString(params, "eventDateLabel"); dl != "" {
			spec.EventDateLabel = dl
		}
	}
	if spec.SeasonalTheme == "" {
		if st := paramString(params, "seasonalTheme"); st != "" {
			spec.SeasonalTheme = st
		}
	}
	if spec.EventAccent == "" {
		if ea := paramString(params, "eventAccent"); ea != "" {
			spec.EventAccent = ea
		}
	}

	if aspectRatio != "" && spec.AspectRatio == "" {
		spec.AspectRatio = aspectRatio
	}

	// Optional hybrid background image (dimension- and size-guarded against decompression bombs).
	if len(sourceImage) > 0 && spec.BackgroundImage == nil {
		const (
			maxSourceImageDim    = 8192
			maxSourceImagePixels = 40_000_000
		)
		if int64(len(sourceImage)) > DefaultMaxImageBytes {
			return card.Spec{}, card.Theme{}, newProviderError(s.ID(), 0, "source background image exceeds size limit", ErrMediaTooLarge)
		}
		imgCfg, _, err := image.DecodeConfig(bytes.NewReader(sourceImage))
		if err != nil {
			return card.Spec{}, card.Theme{}, newProviderError(s.ID(), 0, fmt.Sprintf("decode source background config: %v", err), ErrInvalidResponse)
		}
		if imgCfg.Width <= 0 || imgCfg.Height <= 0 || imgCfg.Width > maxSourceImageDim || imgCfg.Height > maxSourceImageDim || int64(imgCfg.Width)*int64(imgCfg.Height) > maxSourceImagePixels {
			return card.Spec{}, card.Theme{}, newProviderError(s.ID(), 0, "source background image dimensions exceed limit", ErrInvalidResponse)
		}
		img, _, err := image.Decode(bytes.NewReader(sourceImage))
		if err != nil {
			return card.Spec{}, card.Theme{}, newProviderError(s.ID(), 0, fmt.Sprintf("decode source background image: %v", err), ErrInvalidResponse)
		}
		spec.BackgroundImage = img
	}
	return spec, theme, nil
}

// GenerateImage renders a deterministic social card from req.Params or
// synthesizes one directly from req.Prompt. It NEVER calls EnhanceImagePrompt.
func (s *SocialCard) GenerateImage(ctx context.Context, req ImageRequest) (Output, error) {
	if err := ctx.Err(); err != nil {
		return Output{}, err
	}
	spec, theme, err := s.buildSpecAndTheme(req.Prompt, req.AspectRatio, req.Params, req.SourceImage)
	if err != nil {
		return Output{}, err
	}
	res, err := card.Render(spec, theme)
	if err != nil {
		return Output{}, newProviderError(s.ID(), 0, err.Error(), err)
	}

	model := strings.TrimSpace(req.Model)
	if model == "" {
		model = "zenit-card-v1"
	}
	out := Output{
		Kind:      KindImage,
		Data:      res.Data,
		MIMEType:  res.MIMEType,
		Width:     res.Width,
		Height:    res.Height,
		Provider:  s.ID(),
		Model:     model,
		CostHint:  "social-card:local",
		Extension: ExtensionForMIME(res.MIMEType),
	}
	enrichOutput(&out)
	return out, nil
}

// GenerateVideo renders a deterministic 9:16 (1080x1920) animated Instagram Reel
// MP4 (zenit-reel-v1) or a live headless-Chrome scrolling walkthrough Reel
// (zenit-browser-reel-v1).
func (s *SocialCard) GenerateVideo(ctx context.Context, req VideoRequest) (Output, error) {
	if err := ctx.Err(); err != nil {
		return Output{}, err
	}
	spec, theme, err := s.buildSpecAndTheme(req.Prompt, "9:16", req.Params, req.SourceImage)
	if err != nil {
		return Output{}, err
	}
	spec.AspectRatio = "9:16"

	reelOpts := reelOptionsFromParams(req.Params)

	model := strings.TrimSpace(req.Model)
	browserURLs := paramStringSlice(req.Params, "browserUrls")
	wantBrowser := strings.EqualFold(model, "zenit-browser-reel-v1") || len(browserURLs) > 0
	if wantBrowser {
		allowFallback := paramBool(req.Params, "allowFallbackToCardReel")
		var screens []card.BrowserReelScreen
		var capErr error
		if s.browserCapture == nil {
			capErr = fmt.Errorf("browser capture runner not configured")
		} else {
			if len(browserURLs) == 0 {
				browserURLs = []string{"/"}
			}
			var maskPtr *bool
			if v, ok := req.Params["maskPii"].(bool); ok {
				maskPtr = &v
			}
			screens, _, capErr = s.browserCapture(ctx, BrowserCaptureRequest{
				URLs:     browserURLs,
				AuthMode: paramString(req.Params, "browserAuthMode"),
				MaskPII:  maskPtr,
			})
		}
		if capErr == nil && len(screens) > 0 {
			res, rerr := card.RenderBrowserReelWithOptions(ctx, spec, theme, screens, reelOpts)
			if rerr != nil {
				return Output{}, newProviderError(s.ID(), 0, rerr.Error(), rerr)
			}
			out := Output{
				Kind:       KindVideo,
				Data:       res.Data,
				MIMEType:   res.MIMEType,
				Width:      res.Width,
				Height:     res.Height,
				DurationMS: res.DurationMS,
				Provider:   s.ID(),
				Model:      "zenit-browser-reel-v1",
				CostHint:   "social-card:local-browser-reel",
				Extension:  ".mp4",
			}
			enrichOutput(&out)
			return out, nil
		}
		if !allowFallback {
			if capErr == nil {
				capErr = fmt.Errorf("browser capture returned no screens")
			}
			return Output{}, newProviderError(s.ID(), 0, capErr.Error(), capErr)
		}
		// Fallback to deterministic card Reel when requested (e.g. autopilot).
		model = "zenit-reel-v1"
	}

	res, err := card.RenderReelWithOptions(ctx, spec, theme, reelOpts)
	if err != nil {
		return Output{}, newProviderError(s.ID(), 0, err.Error(), err)
	}
	if model == "" {
		model = "zenit-reel-v1"
	}
	out := Output{
		Kind:       KindVideo,
		Data:       res.Data,
		MIMEType:   res.MIMEType,
		Width:      res.Width,
		Height:     res.Height,
		DurationMS: res.DurationMS,
		Provider:   s.ID(),
		Model:      model,
		CostHint:   "social-card:local-reel",
		Extension:  ".mp4",
	}
	enrichOutput(&out)
	return out, nil
}

func reelOptionsFromParams(params map[string]any) card.ReelOptions {
	rawMode := strings.ToLower(paramString(params, "reelAudioMode"))

	var audioOpts card.ReelAudioOptions
	switch rawMode {
	case string(card.ReelAudioAmbient):
		audioOpts = card.ReelAudioOptions{Mode: card.ReelAudioAmbient}
	case string(card.ReelAudioNone):
		audioOpts = card.ReelAudioOptions{Mode: card.ReelAudioNone}
	case string(card.ReelAudioVoiceover), string(card.ReelAudioVoiceoverBed):
		if paramBool(params, "skipSilentAudio") {
			audioOpts = card.ReelAudioOptions{Mode: card.ReelAudioNone}
		} else {
			// Inline voiceover (+ optional ducked bed) muxing runs via Service's MuxVoiceover after video render;
			// untrusted params["voiceoverPath"] / params["bedPath"] are intentionally ignored to prevent local file inclusion.
			audioOpts = card.ReelAudioOptions{Mode: card.ReelAudioSilent}
		}
	case "", string(card.ReelAudioSilent), "silence":
		// Inline voiceover (+ optional ducked bed) muxing runs via Service's MuxVoiceover after video render;
		// untrusted params["voiceoverPath"] / params["bedPath"] are intentionally ignored to prevent local file inclusion.
		audioOpts = card.ReelAudioOptions{Mode: card.ReelAudioSilent}
	default:
		audioOpts = card.ReelAudioOptions{Mode: card.ReelAudioSilent}
	}

	var captions []card.CaptionCue
	if script := paramString(params, "voiceoverCaptions"); script != "" {
		leadIn := paramFloat64(params, "voiceoverLeadInSecs")
		audioDur := paramFloat64(params, "voiceoverDurationSecs")
		if audioDur > 0 {
			captions = card.BuildCaptionCues(script, leadIn, audioDur)
		}
	}

	return card.ReelOptions{
		TargetDurationSecs: paramFloat64(params, "targetDurationSecs"),
		Audio:              audioOpts,
		Captions:           captions,
	}
}

func paramFloat64(params map[string]any, key string) float64 {
	if len(params) == 0 {
		return 0
	}
	var v float64
	switch n := params[key].(type) {
	case float64:
		v = n
	case float32:
		v = float64(n)
	case int:
		v = float64(n)
	case int64:
		v = float64(n)
	case json.Number:
		f, err := n.Float64()
		if err != nil {
			return 0
		}
		v = f
	default:
		return 0
	}
	if math.IsNaN(v) || math.IsInf(v, 0) || v <= 0 {
		return 0
	}
	return v
}

func paramBool(params map[string]any, key string) bool {
	if len(params) == 0 {
		return false
	}
	b, _ := params[key].(bool)
	return b
}

func paramStringSlice(params map[string]any, key string) []string {
	if len(params) == 0 {
		return nil
	}
	switch v := params[key].(type) {
	case []string:
		out := make([]string, 0, len(v))
		for _, s := range v {
			if s = strings.TrimSpace(s); s != "" {
				out = append(out, s)
			}
		}
		return out
	case []any:
		out := make([]string, 0, len(v))
		for _, item := range v {
			if s, ok := item.(string); ok {
				if s = strings.TrimSpace(s); s != "" {
					out = append(out, s)
				}
			}
		}
		return out
	case string:
		var out []string
		for _, part := range strings.Split(v, ",") {
			if part = strings.TrimSpace(part); part != "" {
				out = append(out, part)
			}
		}
		return out
	default:
		return nil
	}
}

func paramString(params map[string]any, key string) string {
	if len(params) == 0 {
		return ""
	}
	v, ok := params[key].(string)
	if !ok {
		return ""
	}
	return strings.TrimSpace(v)
}

func decodeCardSpec(raw any) (card.Spec, error) {
	switch v := raw.(type) {
	case card.Spec:
		return v, nil
	case *card.Spec:
		if v == nil {
			return card.Spec{}, nil
		}
		return *v, nil
	case json.RawMessage:
		var out card.Spec
		return out, json.Unmarshal(v, &out)
	case string:
		var out card.Spec
		return out, json.Unmarshal([]byte(v), &out)
	default:
		b, err := json.Marshal(v)
		if err != nil {
			return card.Spec{}, err
		}
		var out card.Spec
		return out, json.Unmarshal(b, &out)
	}
}

func decodeCardTheme(raw any) (card.Theme, error) {
	switch v := raw.(type) {
	case card.Theme:
		return v, nil
	case *card.Theme:
		if v == nil {
			return card.Theme{}, nil
		}
		return *v, nil
	case json.RawMessage:
		var out card.Theme
		return out, json.Unmarshal(v, &out)
	case string:
		var out card.Theme
		return out, json.Unmarshal([]byte(v), &out)
	default:
		b, err := json.Marshal(v)
		if err != nil {
			return card.Theme{}, err
		}
		var out card.Theme
		return out, json.Unmarshal(b, &out)
	}
}

func decodeBrandStyle(raw any) (*domain.BrandStyleProfile, error) {
	switch v := raw.(type) {
	case *domain.BrandStyleProfile:
		return v, nil
	case domain.BrandStyleProfile:
		cp := v
		return &cp, nil
	case json.RawMessage:
		var out domain.BrandStyleProfile
		if err := json.Unmarshal(v, &out); err != nil {
			return nil, err
		}
		return &out, nil
	case string:
		var out domain.BrandStyleProfile
		if err := json.Unmarshal([]byte(v), &out); err != nil {
			return nil, err
		}
		return &out, nil
	default:
		b, err := json.Marshal(v)
		if err != nil {
			return nil, err
		}
		var out domain.BrandStyleProfile
		if err := json.Unmarshal(b, &out); err != nil {
			return nil, err
		}
		return &out, nil
	}
}

func mergeCardTheme(base, override card.Theme) card.Theme {
	pick := func(v, fallback string) string {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
		return fallback
	}
	return card.Theme{
		BrandName:     pick(override.BrandName, base.BrandName),
		Domain:        pick(override.Domain, base.Domain),
		Background:    pick(override.Background, base.Background),
		Surface:       pick(override.Surface, base.Surface),
		SurfaceRaised: pick(override.SurfaceRaised, base.SurfaceRaised),
		Border:        pick(override.Border, base.Border),
		Accent:        pick(override.Accent, base.Accent),
		AccentText:    pick(override.AccentText, base.AccentText),
		OnAccent:      pick(override.OnAccent, base.OnAccent),
		Text:          pick(override.Text, base.Text),
		Muted:         pick(override.Muted, base.Muted),
		Subtle:        pick(override.Subtle, base.Subtle),
		Success:       pick(override.Success, base.Success),
		Warning:       pick(override.Warning, base.Warning),
		Danger:        pick(override.Danger, base.Danger),
		Info:          pick(override.Info, base.Info),
		McAccent:      pick(override.McAccent, base.McAccent),
	}
}
