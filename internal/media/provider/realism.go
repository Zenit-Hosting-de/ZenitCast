package provider

import (
	"maps"
	"regexp"
	"strings"
)

// Visual preset identifiers accepted in Request.Params["visualPreset"].
const (
	VisualPresetAuto           = ""
	VisualPresetNone           = "none"
	VisualPresetPhotorealistic = "photorealistic"
	VisualPresetReelCinematic  = "reel-cinematic"
	VisualPresetEditorial      = "editorial"
	VisualPresetProductStudio  = "product-studio"
	VisualPresetSocialGraphic  = "social-graphic"
)

const (
	internalParamVisualPreset = "visualPreset"
	internalParamReelMode     = "reelMode"

	directivePhotorealistic = "Captured as an authentic candid photograph on a 35mm full-frame camera, natural directional lighting, true-to-life skin and material textures, subtle organic depth of field, balanced natural colors, realistic shadows and reflections."
	directiveReelVertical   = "Cinematic vertical 9:16 keyframe shot on 35mm cinema lens, rich practical lighting, tactile real-world textures, shallow depth of field, crisp subject separation in the central safe zone."
	directiveReelGeneric    = "Cinematic keyframe shot on 35mm cinema lens, rich practical lighting, tactile real-world textures, shallow depth of field, crisp subject separation in the central safe zone."
	directiveEditorial      = "High-end editorial magazine photography, crisp natural daylight, deliberate architectural framing, authentic textures, refined understated color grading, shot on 50mm lens."
	directiveProductStudio  = "Premium commercial studio product photography on an 85mm macro lens, soft diffused key light, subtle rim lighting, razor-sharp material detail, clean grounded shadows, realistic surface reflections."
	directiveSocialGraphic  = "Clean modern high-contrast editorial graphic composition, crisp balanced layout, sharp legible shapes, cohesive color harmony, generous breathing room in the safe zone."
	directiveSafeZone916    = "Vertical 9:16 framing with key subject kept clear of top/bottom UI safe zones."

	directiveVideoBaseDefault = "Shot on 35mm cinema lens with cinematic motion continuity, natural camera optics, physically plausible motion, tactile real-world textures, authentic lighting, and subtle organic depth of field."
	directiveVideoEditorial   = "Editorial magazine cinematography shot on 50mm lens, crisp natural daylight, cinematic motion continuity, natural camera optics, physically plausible motion, authentic textures, refined understated color grading."
	directiveVideoProduct     = "Premium commercial studio product film shot on 85mm macro lens, soft diffused key light, subtle rim lighting, cinematic motion continuity, natural camera optics, physically plausible motion, razor-sharp material detail."
	directiveVideoGraphic     = "Clean modern high-contrast motion graphic animation, crisp balanced layout, sharp legible typography, cohesive color harmony, smooth physically plausible motion transitions."
	directiveVideoReelHook    = "Vertical 9:16 Reel framing with an immediate visual hook in the first 1.5 seconds, smooth continuous camera movement, subject centered inside UI safe zones, natural realistic ambient sound."
)

var (
	photoNegativeTokens = []string{
		"plastic skin",
		"waxy texture",
		"over-airbrushed",
		"oversaturated HDR",
		"artificial CGI sheen",
		"deformed hands",
		"extra fingers",
		"garbled text",
		"watermark",
		"stock photo cliché",
	}

	graphicNegativeTokens = []string{
		"blurry edges",
		"garbled text",
		"illegible typography",
		"cluttered layout",
		"watermark",
		"low resolution",
	}

	videoNegativeTokens = []string{
		"morphing faces",
		"flickering textures",
		"jittery camera artifacts",
		"melted limbs",
		"synthetic CGI gloss",
		"watermark",
		"garbled text",
	}

	imageRealismMarkers = []string{
		"35mm",
		"50mm",
		"85mm",
		"photorealistic",
		"editorial photography",
		"natural film grain",
		"cinematic lighting",
		"authentic candid photograph",
		"cinematic vertical 9:16 keyframe",
		"cinematic keyframe shot",
		"high-end editorial magazine photography",
		"commercial studio product photography",
		"modern high-contrast editorial graphic composition",
	}

	videoRealismMarkers = []string{
		"35mm",
		"50mm",
		"85mm",
		"photorealistic",
		"editorial photography",
		"natural film grain",
		"cinematic lighting",
		"cinematic motion continuity",
		"natural camera optics",
		"physically plausible motion",
	}

	reGraphicSignal = regexp.MustCompile(`(?i)(?:\b(?:vector|infographic|icons?|illustrations?|illustrated|typography|graphic\s+card|diagrams?|[a-zäöüß-]*karte|social-card|grafik|diagramm|preisliste|changelog|übersicht|layout|screenshot)\b|ui-)`)
	reFlatWord      = regexp.MustCompile(`(?i)\bflat\b`)
	reFlatPhotoTerm = regexp.MustCompile(`(?i)\bflat[\s-]+(lay|surface|ground|horizon|roof|bread)\b`)

	legacyModelUpgrades = map[string]map[string]map[string]string{
		"gemini": {
			KindImage: {
				"imagen-3.0-generate-002":        "gemini-nano-banana-3",
				"imagen-4.0-generate-001":        "gemini-nano-banana-3",
				"imagen-4.0-ultra-generate-001":  "gemini-nano-banana-3",
				"imagen-4.0-fast-generate-001":   "gemini-nano-banana-3",
				"gemini-2.5-flash-image":         "gemini-nano-banana-3",
				"gemini-3-pro-image-preview":     "gemini-3-pro-image",
				"gemini-3.1-flash-image-preview": "gemini-3.1-flash-image",
			},
			KindVideo: {
				"veo-2.0-generate-001": "veo-3.1-generate-preview",
				"veo-3.0-generate-001": "veo-3.1-generate-preview",
			},
		},
		"antigravity": {
			KindImage: {
				"gemini-4-hydrogen-medium": "gemini-4-hydrogen-high",
				"gemini-4-carbon-medium":   "gemini-4-carbon-high",
				"gemini-4-neon-medium":     "gemini-4-neon-high",
				"gemini-helium-medium":     "gemini-helium-high",
			},
		},
		"openai": {
			KindImage: {
				"dall-e-3":      "gpt-image-2.6-sunburst",
				"gpt-image-1":   "gpt-image-2.6-sunburst",
				"gpt-image-1.5": "gpt-image-2.6-sunburst",
			},
			KindVideo: {
				"sora":       "veo-3.1-generate-preview",
				"sora-2":     "veo-3.1-generate-preview",
				"sora-2-pro": "veo-3.1-generate-preview",
			},
			KindAudio: {
				"tts-1":           "gpt-realtime-2.1-mini",
				"tts-1-hd":        "gpt-realtime-2.1-mini",
				"gpt-4o-mini-tts": "gpt-realtime-2.1-mini",
			},
		},
		"openart": {
			KindImage: {
				"sdxl":           "flux-3-pro",
				"flux-1.1-pro":   "flux-3-pro",
				"photorealistic": "flux-3-pro",
			},
			KindVideo: {
				"kling-1.6":        "kling-4.5-preview",
				"runway-gen3":      "kling-4.5-preview",
				"minimax-video-01": "kling-4.5-preview",
			},
		},
		"elevenlabs": {
			KindAudio: {
				"eleven_monolingual_v1":  "eleven_v3",
				"eleven_multilingual_v1": "eleven_v3",
			},
		},
	}
)

// ValidVisualPreset reports whether s (after trimming and lowercasing) is a recognized visual preset.
func ValidVisualPreset(s string) bool {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case VisualPresetAuto,
		VisualPresetNone,
		VisualPresetPhotorealistic,
		VisualPresetReelCinematic,
		VisualPresetEditorial,
		VisualPresetProductStudio,
		VisualPresetSocialGraphic:
		return true
	default:
		return false
	}
}

// ExtractVisualPreset reads and validates params["visualPreset"] (case-insensitive),
// returning "" when absent or invalid.
func ExtractVisualPreset(params map[string]any) string {
	if len(params) == 0 {
		return VisualPresetAuto
	}
	for k, v := range params {
		if !strings.EqualFold(k, internalParamVisualPreset) {
			continue
		}
		raw, ok := v.(string)
		if !ok {
			return VisualPresetAuto
		}
		norm := strings.ToLower(strings.TrimSpace(raw))
		if !ValidVisualPreset(norm) {
			return VisualPresetAuto
		}
		return norm
	}
	return VisualPresetAuto
}

// ExtractReelMode reads params["reelMode"] (case-insensitive) as a bool.
func ExtractReelMode(params map[string]any) bool {
	if len(params) == 0 {
		return false
	}
	for k, v := range params {
		if !strings.EqualFold(k, internalParamReelMode) {
			continue
		}
		b, ok := v.(bool)
		return ok && b
	}
	return false
}

// StripInternalParams returns a shallow copy of params without internal keys
// ("visualPreset", "reelMode", and any "card*" or "brand*" keys, matched
// case-insensitively) so external AI providers never receive local renderer
// directives. It returns nil if params is empty or contains only internal keys.
func StripInternalParams(params map[string]any) map[string]any {
	if len(params) == 0 {
		return nil
	}
	out := maps.Clone(params)
	for k := range out {
		lk := strings.ToLower(k)
		if lk == strings.ToLower(internalParamVisualPreset) ||
			lk == strings.ToLower(internalParamReelMode) ||
			strings.HasPrefix(lk, "card") ||
			strings.HasPrefix(lk, "brand") {
			delete(out, k)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// EnhanceImagePrompt enriches an image prompt and negative prompt with preset-appropriate
// optical/lighting/texture realism directives and anti-artifact negative tokens idempotently.
func EnhanceImagePrompt(prompt, negativePrompt, aspectRatio, preset string) (string, string) {
	prompt = strings.TrimSpace(prompt)
	negativePrompt = strings.TrimSpace(negativePrompt)
	aspectRatio = strings.TrimSpace(aspectRatio)
	preset = strings.ToLower(strings.TrimSpace(preset))

	if preset == VisualPresetNone || prompt == "" {
		return prompt, negativePrompt
	}
	if !ValidVisualPreset(preset) {
		preset = VisualPresetAuto
	}

	if preset == VisualPresetAuto {
		switch {
		case isGraphicPrompt(prompt):
			preset = VisualPresetSocialGraphic
		case aspectRatio == "9:16":
			preset = VisualPresetReelCinematic
		default:
			preset = VisualPresetPhotorealistic
		}
	}

	lower := strings.ToLower(prompt)
	if !containsAnySubstring(lower, imageRealismMarkers) {
		directive := imageDirectiveForPreset(preset, aspectRatio)
		prompt = appendDirective(prompt, directive)
		lower = strings.ToLower(prompt)
	}

	if aspectRatio == "9:16" && !strings.Contains(lower, "safe zone") {
		prompt = appendDirective(prompt, directiveSafeZone916)
	}

	negTokens := photoNegativeTokens
	if preset == VisualPresetSocialGraphic {
		negTokens = graphicNegativeTokens
	}
	negativePrompt = mergeNegativeTokens(negativePrompt, negTokens)
	return prompt, negativePrompt
}

// EnhanceVideoPrompt enriches a video prompt and negative prompt with motion continuity,
// natural camera optics, optional vertical Reel framing/hook guidance, and anti-morphing
// negative tokens idempotently.
func EnhanceVideoPrompt(prompt, negativePrompt, aspectRatio, preset string, reelMode bool) (string, string) {
	prompt = strings.TrimSpace(prompt)
	negativePrompt = strings.TrimSpace(negativePrompt)
	aspectRatio = strings.TrimSpace(aspectRatio)
	preset = strings.ToLower(strings.TrimSpace(preset))

	if (preset == VisualPresetNone && !reelMode) || prompt == "" {
		return prompt, negativePrompt
	}
	if !ValidVisualPreset(preset) {
		preset = VisualPresetAuto
	}

	lower := strings.ToLower(prompt)
	if preset != VisualPresetNone && !containsAnySubstring(lower, videoRealismMarkers) {
		directive := videoDirectiveForPreset(preset)
		prompt = appendDirective(prompt, directive)
		lower = strings.ToLower(prompt)
	}

	if (reelMode || aspectRatio == "9:16") &&
		!strings.Contains(lower, "visual hook") &&
		!strings.Contains(lower, "ui safe zones") {
		prompt = appendDirective(prompt, directiveVideoReelHook)
	}

	negativePrompt = mergeNegativeTokens(negativePrompt, videoNegativeTokens)
	return prompt, negativePrompt
}

// UpgradeLegacyModel maps deprecated model identifiers to their current recommended
// replacements for a given provider and media kind. Unknown models are returned unchanged.
func UpgradeLegacyModel(providerID, kind, model string) string {
	p := strings.ToLower(strings.TrimSpace(providerID))
	k := strings.ToLower(strings.TrimSpace(kind))
	m := strings.ToLower(strings.TrimSpace(model))
	if byKind, ok := legacyModelUpgrades[p]; ok {
		if byModel, ok := byKind[k]; ok {
			if upgraded, ok := byModel[m]; ok {
				return upgraded
			}
		}
	}
	return model
}

func isGraphicPrompt(prompt string) bool {
	if reGraphicSignal.MatchString(prompt) {
		return true
	}
	cleaned := reFlatPhotoTerm.ReplaceAllString(prompt, " ")
	return reFlatWord.MatchString(cleaned)
}

func imageDirectiveForPreset(preset, aspectRatio string) string {
	switch preset {
	case VisualPresetReelCinematic:
		if aspectRatio == "9:16" {
			return directiveReelVertical
		}
		return directiveReelGeneric
	case VisualPresetEditorial:
		return directiveEditorial
	case VisualPresetProductStudio:
		return directiveProductStudio
	case VisualPresetSocialGraphic:
		return directiveSocialGraphic
	default:
		return directivePhotorealistic
	}
}

func videoDirectiveForPreset(preset string) string {
	switch preset {
	case VisualPresetEditorial:
		return directiveVideoEditorial
	case VisualPresetProductStudio:
		return directiveVideoProduct
	case VisualPresetSocialGraphic:
		return directiveVideoGraphic
	default:
		return directiveVideoBaseDefault
	}
}

func containsAnySubstring(lower string, markers []string) bool {
	for _, m := range markers {
		if strings.Contains(lower, m) {
			return true
		}
	}
	return false
}

func appendDirective(prompt, directive string) string {
	if directive == "" {
		return prompt
	}
	if prompt == "" {
		return directive
	}
	last := prompt[len(prompt)-1]
	if last == '.' || last == '!' || last == '?' {
		return prompt + " " + directive
	}
	return prompt + ". " + directive
}

func mergeNegativeTokens(existing string, additions []string) string {
	seen := make(map[string]struct{}, len(additions)+4)
	var out []string
	add := func(tok string) {
		tok = strings.TrimSpace(tok)
		if tok == "" {
			return
		}
		key := strings.ToLower(tok)
		if _, ok := seen[key]; ok {
			return
		}
		seen[key] = struct{}{}
		out = append(out, tok)
	}
	if existing != "" {
		for _, part := range strings.Split(existing, ",") {
			add(part)
		}
	}
	for _, tok := range additions {
		add(tok)
	}
	return strings.Join(out, ", ")
}
