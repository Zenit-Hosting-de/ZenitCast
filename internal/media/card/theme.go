package card

import (
	"image/color"
	"math"
	"strconv"
	"strings"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
)

// Theme defines semantic color and identity tokens for social-card rendering.
// All hex colors use #RRGGBB format.
type Theme struct {
	BrandName     string `json:"brandName,omitempty"`
	Domain        string `json:"domain,omitempty"`
	Background    string `json:"background,omitempty"`
	Surface       string `json:"surface,omitempty"`
	SurfaceRaised string `json:"surfaceRaised,omitempty"`
	Border        string `json:"border,omitempty"`
	Accent        string `json:"accent,omitempty"`
	AccentText    string `json:"accentText,omitempty"`
	OnAccent      string `json:"onAccent,omitempty"`
	Text          string `json:"text,omitempty"`
	Muted         string `json:"muted,omitempty"`
	Subtle        string `json:"subtle,omitempty"`
	Success       string `json:"success,omitempty"`
	Warning       string `json:"warning,omitempty"`
	Danger        string `json:"danger,omitempty"`
	Info          string `json:"info,omitempty"`
	McAccent      string `json:"mcAccent,omitempty"`
}

// DefaultZenitTheme returns the Zenit-Hosting social design tokens matching
// the pitch-black radial-glow editorial system used on @zenit.hosting.
func DefaultZenitTheme() Theme {
	return Theme{
		BrandName:     "ZENIT-HOSTING",
		Domain:        "zenit-hosting.de",
		Background:    "#060608",
		Surface:       "#060608",
		SurfaceRaised: "#0d0e12",
		Border:        "#1e2028",
		Accent:        "#e11d48",
		AccentText:    "#ff2952",
		OnAccent:      "#ffffff",
		Text:          "#f5f5f7",
		Muted:         "#9a9fa8",
		Subtle:        "#8a8f98",
		Success:       "#4caf50",
		Warning:       "#f5a524",
		Danger:        "#ff6b6b",
		Info:          "#6cb6ff",
		McAccent:      "#5fb84e",
	}
}

// ThemeFromBrandStyle overlays valid color roles from bs onto base (defaulting
// to DefaultZenitTheme when base is zero). Brand name and domain remain from
// base unless overridden elsewhere.
func ThemeFromBrandStyle(base Theme, bs *domain.BrandStyleProfile) Theme {
	out := base.withDefaults(DefaultZenitTheme())
	if bs == nil || bs.ColorRoles == nil {
		return out
	}
	roles := bs.ColorRoles
	if isHexColor(roles.Background) {
		out.Background = strings.ToLower(strings.TrimSpace(roles.Background))
		// On the full-bleed poster canvas, surface defaults to background when
		// no separate surface role is specified.
		if !isHexColor(roles.Surface) {
			out.Surface = out.Background
		}
	}
	if isHexColor(roles.Surface) {
		out.Surface = strings.ToLower(strings.TrimSpace(roles.Surface))
		if !strings.EqualFold(out.Surface, DefaultZenitTheme().Surface) {
			if strings.EqualFold(base.SurfaceRaised, DefaultZenitTheme().SurfaceRaised) || base.SurfaceRaised == "" {
				out.SurfaceRaised = ""
			}
			if strings.EqualFold(base.Border, DefaultZenitTheme().Border) || base.Border == "" {
				out.Border = ""
			}
		}
	}
	if isHexColor(roles.Accent) {
		out.Accent = strings.ToLower(strings.TrimSpace(roles.Accent))
		out.AccentText = ""
		out.OnAccent = ""
	}
	if isHexColor(roles.Text) {
		out.Text = strings.ToLower(strings.TrimSpace(roles.Text))
	}
	return out
}

func (t Theme) withDefaults(def Theme) Theme {
	pick := func(v, fallback string) string {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
		return fallback
	}
	pickHex := func(v, fallback string) string {
		if isHexColor(v) {
			return strings.ToLower(strings.TrimSpace(v))
		}
		return fallback
	}
	surface := pickHex(t.Surface, def.Surface)
	accent := pickHex(t.Accent, def.Accent)

	// Only inherit derived surface/accent tokens from def when the corresponding
	// base token still matches def; otherwise leave them empty so resolvePalette
	// computes light/dark- and accent-appropriate contrast tokens.
	surfaceRaised := ""
	border := ""
	if isHexColor(t.SurfaceRaised) {
		surfaceRaised = strings.ToLower(strings.TrimSpace(t.SurfaceRaised))
	} else if strings.EqualFold(surface, def.Surface) {
		surfaceRaised = def.SurfaceRaised
	}
	if isHexColor(t.Border) {
		border = strings.ToLower(strings.TrimSpace(t.Border))
	} else if strings.EqualFold(surface, def.Surface) {
		border = def.Border
	}

	accentText := ""
	onAccent := ""
	if isHexColor(t.AccentText) {
		accentText = strings.ToLower(strings.TrimSpace(t.AccentText))
	} else if strings.EqualFold(accent, def.Accent) {
		accentText = def.AccentText
	}
	if isHexColor(t.OnAccent) {
		onAccent = strings.ToLower(strings.TrimSpace(t.OnAccent))
	} else if strings.EqualFold(accent, def.Accent) {
		onAccent = def.OnAccent
	}

	return Theme{
		BrandName:     truncateRunes(pick(t.BrandName, def.BrandName), 80),
		Domain:        truncateRunes(pick(t.Domain, def.Domain), 120),
		Background:    pickHex(t.Background, def.Background),
		Surface:       surface,
		SurfaceRaised: surfaceRaised,
		Border:        border,
		Accent:        accent,
		AccentText:    accentText,
		OnAccent:      onAccent,
		Text:          pickHex(t.Text, def.Text),
		Muted:         pickHex(t.Muted, def.Muted),
		Subtle:        pickHex(t.Subtle, def.Subtle),
		Success:       pickHex(t.Success, def.Success),
		Warning:       pickHex(t.Warning, def.Warning),
		Danger:        pickHex(t.Danger, def.Danger),
		Info:          pickHex(t.Info, def.Info),
		McAccent:      pickHex(t.McAccent, def.McAccent),
	}
}

type palette struct {
	bg            color.RGBA
	surface       color.RGBA
	surfaceRaised color.RGBA
	featuredFill  color.RGBA
	featuredBdr   color.RGBA
	tagFill       color.RGBA
	hairline      color.RGBA
	pillBorder    color.RGBA
	border        color.RGBA
	accent        color.RGBA
	accentText    color.RGBA
	onAccent      color.RGBA
	text          color.RGBA
	muted         color.RGBA
	subtle        color.RGBA
	success       color.RGBA
	warning       color.RGBA
	danger        color.RGBA
	info          color.RGBA
	mcAccent      color.RGBA
	isLight       bool
}

// resolvePalette converts a Theme into concrete RGBA colors and applies
// automatic WCAG contrast safeguards for custom light/dark themes.
func resolvePalette(t Theme) palette {
	def := DefaultZenitTheme()
	bg := parseHex(t.Background, parseHex(def.Background, color.RGBA{6, 6, 8, 255}))
	surface := parseHex(t.Surface, parseHex(def.Surface, color.RGBA{6, 6, 8, 255}))
	isLight := RelativeLuminance(surface) > 0.45

	var surfaceRaised, border color.RGBA
	if isHexColor(t.SurfaceRaised) {
		surfaceRaised = parseHex(t.SurfaceRaised, surface)
	} else if isLight {
		surfaceRaised = mixRGBA(surface, color.RGBA{0, 0, 0, 255}, 0.05)
	} else {
		surfaceRaised = mixRGBA(surface, color.RGBA{255, 255, 255, 255}, 0.03)
	}
	if isHexColor(t.Border) {
		border = parseHex(t.Border, parseHex(def.Border, color.RGBA{30, 32, 40, 255}))
	} else if isLight {
		border = mixRGBA(surface, color.RGBA{0, 0, 0, 255}, 0.16)
	} else {
		border = mixRGBA(surface, color.RGBA{255, 255, 255, 255}, 0.10)
	}

	accent := parseHex(t.Accent, parseHex(def.Accent, color.RGBA{225, 29, 72, 255}))
	rawText := parseHex(t.Text, parseHex(def.Text, color.RGBA{245, 245, 247, 255}))
	text := EnsureContrast(rawText, surface, 4.5)
	text = EnsureContrast(text, surfaceRaised, 4.5)

	rawAccentText := parseHex(t.AccentText, accent)
	accentText := EnsureContrast(rawAccentText, surface, 4.5)

	rawOnAccent := parseHex(t.OnAccent, color.RGBA{255, 255, 255, 255})
	onAccent := EnsureContrast(rawOnAccent, accent, 4.5)

	rawMuted := parseHex(t.Muted, parseHex(def.Muted, color.RGBA{154, 159, 168, 255}))
	muted := EnsureContrast(rawMuted, surface, 4.5)

	rawSubtle := parseHex(t.Subtle, parseHex(def.Subtle, color.RGBA{138, 143, 152, 255}))
	subtle := EnsureContrast(rawSubtle, surface, 4.5)
	subtle = EnsureContrast(subtle, surfaceRaised, 4.5)

	success := EnsureContrast(parseHex(t.Success, parseHex(def.Success, color.RGBA{76, 175, 80, 255})), surface, 3.5)
	warning := EnsureContrast(parseHex(t.Warning, parseHex(def.Warning, color.RGBA{245, 165, 36, 255})), surface, 3.5)
	danger := EnsureContrast(parseHex(t.Danger, parseHex(def.Danger, color.RGBA{255, 107, 107, 255})), surface, 3.5)
	info := EnsureContrast(parseHex(t.Info, parseHex(def.Info, color.RGBA{108, 182, 255, 255})), surface, 3.5)
	mcAccent := EnsureContrast(parseHex(t.McAccent, parseHex(def.McAccent, color.RGBA{95, 184, 78, 255})), surface, 3.5)

	var featuredFill, featuredBdr, tagFill, hairline, pillBorder color.RGBA
	if isLight {
		featuredFill = mixRGBA(surface, accent, 0.08)
		featuredBdr = mixRGBA(surface, accent, 0.40)
		tagFill = mixRGBA(surface, accent, 0.12)
		hairline = mixRGBA(surface, color.RGBA{0, 0, 0, 255}, 0.12)
		pillBorder = mixRGBA(surface, color.RGBA{0, 0, 0, 255}, 0.18)
	} else {
		featuredFill = mixRGBA(surface, accent, 0.09)
		featuredBdr = mixRGBA(surface, accent, 0.36)
		tagFill = mixRGBA(surface, accent, 0.14)
		hairline = mixRGBA(surface, color.RGBA{255, 255, 255, 255}, 0.10)
		pillBorder = mixRGBA(surface, color.RGBA{255, 255, 255, 255}, 0.16)
		accentText = EnsureContrast(accentText, tagFill, 4.5)
	}

	return palette{
		bg:            bg,
		surface:       surface,
		surfaceRaised: surfaceRaised,
		featuredFill:  featuredFill,
		featuredBdr:   featuredBdr,
		tagFill:       tagFill,
		hairline:      hairline,
		pillBorder:    pillBorder,
		border:        border,
		accent:        accent,
		accentText:    accentText,
		onAccent:      onAccent,
		text:          text,
		muted:         muted,
		subtle:        subtle,
		success:       success,
		warning:       warning,
		danger:        danger,
		info:          info,
		mcAccent:      mcAccent,
		isLight:       isLight,
	}
}

// isHexColor validates #RRGGBB.
func isHexColor(s string) bool {
	s = strings.TrimSpace(s)
	if len(s) != 7 || s[0] != '#' {
		return false
	}
	_, err := strconv.ParseUint(s[1:], 16, 32)
	return err == nil
}

func parseHex(s string, fallback color.RGBA) color.RGBA {
	s = strings.TrimPrefix(strings.TrimSpace(s), "#")
	if len(s) != 6 {
		return fallback
	}
	v, err := strconv.ParseUint(s, 16, 32)
	if err != nil {
		return fallback
	}
	return color.RGBA{
		R: uint8(v >> 16),
		G: uint8((v >> 8) & 0xFF),
		B: uint8(v & 0xFF),
		A: 255,
	}
}

// RelativeLuminance calculates the WCAG 2.1 relative luminance of c in [0, 1].
func RelativeLuminance(c color.RGBA) float64 {
	lin := func(u uint8) float64 {
		v := float64(u) / 255.0
		if v <= 0.04045 {
			return v / 12.92
		}
		return math.Pow((v+0.055)/1.055, 2.4)
	}
	return 0.2126*lin(c.R) + 0.7152*lin(c.G) + 0.0722*lin(c.B)
}

// ContrastRatio returns the WCAG 2.1 contrast ratio between a and b in [1, 21].
func ContrastRatio(a, b color.RGBA) float64 {
	la := RelativeLuminance(a)
	lb := RelativeLuminance(b)
	if la < lb {
		la, lb = lb, la
	}
	return (la + 0.05) / (lb + 0.05)
}

// EnsureContrast guarantees that the returned foreground color achieves at least
// minRatio WCAG contrast against bg. When fg already passes, it is returned
// untouched; otherwise it is stepped toward the higher-contrast anchor (#f5f5f7
// or #060608) until the threshold is satisfied.
func EnsureContrast(fg, bg color.RGBA, minRatio float64) color.RGBA {
	if ContrastRatio(fg, bg) >= minRatio {
		return fg
	}
	light := color.RGBA{R: 0xf5, G: 0xf5, B: 0xf7, A: 255}
	dark := color.RGBA{R: 0x06, G: 0x06, B: 0x08, A: 255}
	anchor := light
	if ContrastRatio(dark, bg) > ContrastRatio(light, bg) {
		anchor = dark
	}
	for i := 1; i <= 10; i++ {
		cand := mixRGBA(fg, anchor, float64(i)/10.0)
		if ContrastRatio(cand, bg) >= minRatio {
			return cand
		}
	}
	if ContrastRatio(color.RGBA{255, 255, 255, 255}, bg) > ContrastRatio(color.RGBA{0, 0, 0, 255}, bg) {
		return color.RGBA{255, 255, 255, 255}
	}
	return color.RGBA{0, 0, 0, 255}
}

func mixRGBA(a, b color.RGBA, t float64) color.RGBA {
	t = max(0, min(1, t))
	return color.RGBA{
		R: uint8(math.Round(float64(a.R) + (float64(b.R)-float64(a.R))*t)),
		G: uint8(math.Round(float64(a.G) + (float64(b.G)-float64(a.G))*t)),
		B: uint8(math.Round(float64(a.B) + (float64(b.B)-float64(a.B))*t)),
		A: 255,
	}
}

// ColorHex formats c as lowercase #rrggbb.
func ColorHex(c color.RGBA) string {
	return "#" + strconv.FormatUint(uint64(c.R)<<16|uint64(c.G)<<8|uint64(c.B)|0x1000000, 16)[1:]
}
