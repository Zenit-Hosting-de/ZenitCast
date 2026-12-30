package card

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"image/png"
	"strings"
)

// Result holds the rendered image bytes and metadata.
type Result struct {
	Data     []byte
	MIMEType string
	Width    int
	Height   int
	Spec     Spec
}

type layoutMetrics struct {
	w, h        int
	aspect      string
	isLandscape bool
	isTall      bool // 9:16
	padX        int
	padY        int
	contentX    int
	contentW    int
	headerTop   int
	headerH     int
	bodyTop     int
	bodyBottom  int
	footerY     int
	footerBot   int
	scaleFactor float64
}

func computeLayout(w, h int, aspect string) layoutMetrics {
	isLandscape := w > h
	isTall := aspect == "9:16"
	var padX, padY, headerTop, headerH, footerH int
	var sf float64

	switch {
	case isTall: // 1080x1920 — generous vertical safe zones for Reels/Stories UI
		padX = 88
		padY = 210
		headerTop = padY
		headerH = 44
		footerH = 74
		sf = 1.12
	case isLandscape: // 1280x720, 1200x900, 1200x960
		padX = 76
		padY = 52
		headerTop = padY
		headerH = 38
		footerH = 58
		if h <= 760 {
			sf = 0.80
		} else {
			sf = 0.90
		}
	case aspect == "1:1": // 1080x1080 — 135px (12.5%) side crop in IG 3:4 grid; 156px keeps >=21px breathing room
		padX = 156
		padY = 76
		headerTop = padY
		headerH = 40
		footerH = 68
		sf = 0.88
	default: // 4:5 (1080x1350), 3:4 (900x1200) — primary @zenit.hosting Instagram canvas
		padX = 88
		padY = 82
		headerTop = padY
		headerH = 42
		footerH = 72
		sf = 1.04
		if w < 1000 {
			padX = 72
			padY = 66
			headerTop = padY
			sf = 0.88
		}
	}

	contentX := padX
	contentW := w - 2*padX
	footerBot := h - padY
	footerY := footerBot - footerH
	bodyTop := headerTop + headerH + int(48*sf)
	bodyBottom := footerY - int(32*sf)

	return layoutMetrics{
		w:           w,
		h:           h,
		aspect:      aspect,
		isLandscape: isLandscape,
		isTall:      isTall,
		padX:        padX,
		padY:        padY,
		contentX:    contentX,
		contentW:    contentW,
		headerTop:   headerTop,
		headerH:     headerH,
		bodyTop:     bodyTop,
		bodyBottom:  bodyBottom,
		footerY:     footerY,
		footerBot:   footerBot,
		scaleFactor: sf,
	}
}

func (m layoutMetrics) px(base float64) float64 {
	return base * m.scaleFactor
}

// Render draws spec using theme and returns encoded PNG or JPEG bytes.
// If theme is empty, DefaultZenitTheme() is used.
func Render(spec Spec, theme Theme) (Result, error) {
	fs, err := loadFonts()
	if err != nil {
		return Result{}, err
	}
	spec.Normalize(TemplateSpotlight)
	theme = theme.withDefaults(DefaultZenitTheme())
	p := resolvePalette(theme)

	w, h := DimensionsForAspectRatio(spec.AspectRatio)
	m := computeLayout(w, h, spec.AspectRatio)

	accent := resolveSpecAccent(spec, p)

	// Full-bleed seamless canvas matching @zenit.hosting (no outer box, no grid,
	// no top stripe). Dark themes get the signature top-right radial crimson glow.
	canvas := image.NewRGBA(image.Rect(0, 0, w, h))
	drawCanvasBackground(canvas, p, accent, spec.BackgroundImage, m.isTall)

	// Minimal @zenit.hosting chrome: ZENIT-HOSTING (crimson hyphen) + category label.
	drawHeader(canvas, m, spec, theme, p, fs, accent)

	// Two-pass vertical balance: keep tall poster layouts anchored slightly above center.
	bm := m
	if spec.Template != TemplateHardware {
		if bodyH := measureTemplateBody(m, spec, p, fs, accent); bodyH > 0 {
			availH := m.bodyBottom - m.bodyTop
			if availH > bodyH+32 {
				shift := int(float64(availH-bodyH) * 0.42)
				bm.bodyTop = m.bodyTop + shift
			}
		}
	}

	dispatchTemplate(canvas, bm, spec, p, fs, accent)

	// Minimal footer: 1px hairline + bold domain left + muted tagline right (no web CTA button).
	drawFooter(canvas, m, spec, theme, p, fs)

	var buf bytes.Buffer
	mime := spec.OutputMIME
	if mime == "image/jpeg" {
		if err := jpeg.Encode(&buf, canvas, &jpeg.Options{Quality: 92}); err != nil {
			return Result{}, fmt.Errorf("card: encode jpeg: %w", err)
		}
	} else {
		mime = "image/png"
		enc := png.Encoder{CompressionLevel: png.BestSpeed}
		if err := enc.Encode(&buf, canvas); err != nil {
			return Result{}, fmt.Errorf("card: encode png: %w", err)
		}
	}

	return Result{
		Data:     buf.Bytes(),
		MIMEType: mime,
		Width:    w,
		Height:   h,
		Spec:     spec,
	}, nil
}

func drawCanvasBackground(dst *image.RGBA, p palette, accent color.RGBA, bgImg image.Image, isTall bool) {
	b := dst.Bounds()
	w, h := b.Dx(), b.Dy()
	fillRect(dst, b, p.surface)

	if bgImg != nil {
		covered := coverResize(bgImg, w, h)
		draw.Draw(dst, b, covered, image.Point{}, draw.Src)
		// Rich dark scrim preserves photo texture while guaranteeing WCAG AA >= 4.5:1.
		scrim := color.RGBA{R: 0x06, G: 0x06, B: 0x08, A: 255}
		fillRectAlpha(dst, b, scrim, 0.72)
		if !p.isLight {
			drawRadialGlow(dst, float64(w)*0.92, float64(h)*0.04, max(float64(w), float64(h))*0.60, accent, 0.16)
		}
		return
	}

	if !p.isLight {
		drawTopRightRadialGlow(dst, accent, isTall)
	}
}

func drawHeader(dst *image.RGBA, m layoutMetrics, spec Spec, theme Theme, p palette, fs fontSet, accent color.RGBA) {
	brandFace := mustFace(fs.monoSemiBold, m.px(19))
	defer brandFace.Close()
	catFace := mustFace(fs.monoRegular, m.px(17))
	defer catFace.Close()

	tracking := m.px(2.4)
	catTracking := m.px(2.2)
	baseY := centerBaseline(m.headerTop, m.headerTop+m.headerH, brandFace)

	brandRaw := upperDE(StripEmojis(theme.BrandName))
	if brandRaw == "" {
		brandRaw = "ZENIT-HOSTING"
	}
	// Match @zenit.hosting chrome: "ZENIT HOSTING" -> "ZENIT-HOSTING" with crimson hyphen.
	if brandRaw == "ZENIT HOSTING" {
		brandRaw = "ZENIT-HOSTING"
	}

	catText := upperDE(spec.Category)
	if spec.Template == TemplateChangelog && spec.Version != "" {
		catText = upperDE(spec.Version)
	}

	rightX := m.contentX + m.contentW
	catW := measureTrackedText(catFace, catText, catTracking)
	maxBrandW := m.contentW - catW - 28
	if maxBrandW < 120 {
		catText = ""
		maxBrandW = m.contentW
	}
	if measureTrackedText(brandFace, brandRaw, tracking) > maxBrandW {
		brandRaw = fitEllipsis(brandFace, brandRaw, max(80, maxBrandW))
	}

	// Render brand wordmark with crimson hyphen accent if present.
	if idx := strings.IndexByte(brandRaw, '-'); idx > 0 && idx < len(brandRaw)-1 {
		left := brandRaw[:idx]
		right := brandRaw[idx+1:]
		w1 := drawTrackedText(dst, m.contentX, baseY, left, brandFace, p.text, tracking)
		w2 := drawTrackedText(dst, m.contentX+w1+int(tracking+0.5), baseY, "-", brandFace, accent, tracking)
		drawTrackedText(dst, m.contentX+w1+w2+int(tracking*2+0.5), baseY, right, brandFace, p.text, tracking)
	} else {
		drawTrackedText(dst, m.contentX, baseY, brandRaw, brandFace, p.text, tracking)
	}

	if catText != "" {
		drawTrackedTextRight(dst, rightX, centerBaseline(m.headerTop, m.headerTop+m.headerH, catFace), catText, catFace, p.subtle, catTracking)
	}
}

func drawFooter(dst *image.RGBA, m layoutMetrics, spec Spec, theme Theme, p palette, fs fontSet) {
	drawHairline(dst, m.contentX, m.contentX+m.contentW, m.footerY, p.hairline)

	areaTop := m.footerY + 1
	areaBot := m.footerBot

	footerDomain := strings.TrimSpace(StripEmojis(theme.Domain))
	if footerDomain == "" {
		footerDomain = strings.TrimSpace(spec.FooterURL)
	}
	if spec.Template == TemplateChangelog && spec.FooterURL != "" && strings.HasPrefix(spec.FooterURL, "zenit-hosting.de") {
		footerDomain = spec.FooterURL
	}

	tagline := strings.TrimSpace(spec.CTA)
	domFace := mustFace(fs.displayBold, m.px(22))
	defer domFace.Close()
	tagFace := mustFace(fs.bodyRegular, m.px(19))
	defer tagFace.Close()

	rightX := m.contentX + m.contentW
	tagLeft := rightX
	if tagline != "" {
		maxTagW := int(float64(m.contentW) * 0.52)
		tagline = fitEllipsis(tagFace, tagline, max(80, maxTagW))
		tw := measureText(tagFace, tagline)
		tagLeft = rightX - tw
		drawTextRight(dst, rightX, centerBaseline(areaTop, areaBot, tagFace), tagline, tagFace, p.muted)
	}

	if footerDomain != "" {
		maxDomW := tagLeft - m.contentX - 24
		if tagline == "" {
			maxDomW = m.contentW
		}
		if maxDomW > 60 {
			footerDomain = fitEllipsis(domFace, footerDomain, maxDomW)
			drawText(dst, m.contentX, centerBaseline(areaTop, areaBot, domFace), footerDomain, domFace, p.text)
		}
	}
}

func dispatchTemplate(dst *image.RGBA, m layoutMetrics, spec Spec, p palette, fs fontSet, accent color.RGBA) int {
	switch spec.Template {
	case TemplateChangelog:
		return renderChangelog(dst, m, spec, p, fs, accent)
	case TemplateHardware:
		return renderHardware(dst, m, spec, p, fs, accent)
	case TemplatePricing:
		return renderPricing(dst, m, spec, p, fs, accent)
	case TemplateDiscount:
		return renderDiscount(dst, m, spec, p, fs, accent)
	case TemplateTip:
		return renderTip(dst, m, spec, p, fs, accent)
	case TemplateStatus:
		return renderStatus(dst, m, spec, p, fs, accent)
	case TemplateQuote:
		return renderQuote(dst, m, spec, p, fs, accent)
	case TemplateEvent:
		return renderEvent(dst, m, spec, p, fs, accent)
	default:
		return renderSpotlight(dst, m, spec, p, fs, accent)
	}
}

// resolveSpecAccent selects a contrast-safe accent color respecting status
// colors, explicit EventAccent overrides, and curated seasonal themes.
func resolveSpecAccent(spec Spec, p palette) color.RGBA {
	if spec.Template == TemplateStatus {
		return EnsureContrast(statusAccentColor(spec.StatusKind, p), p.surface, 4.5)
	}
	if isHexColor(spec.EventAccent) {
		return EnsureContrast(parseHex(spec.EventAccent, p.accentText), p.surface, 4.5)
	}
	switch strings.ToLower(strings.TrimSpace(spec.SeasonalTheme)) {
	case "easter", "ostern":
		return EnsureContrast(color.RGBA{R: 0x34, G: 0xd3, B: 0x99, A: 255}, p.surface, 4.5)
	case "christmas", "weihnachten":
		return EnsureContrast(color.RGBA{R: 0xe1, G: 0x1d, B: 0x48, A: 255}, p.surface, 4.5)
	case "newyear", "silvester", "neujahr":
		return EnsureContrast(color.RGBA{R: 0xf5, G: 0xb8, B: 0x2e, A: 255}, p.surface, 4.5)
	case "halloween":
		return EnsureContrast(color.RGBA{R: 0xfb, G: 0x92, B: 0x3c, A: 255}, p.surface, 4.5)
	case "blackfriday", "black-friday", "black_friday":
		return EnsureContrast(color.RGBA{R: 0xff, G: 0x29, B: 0x52, A: 255}, p.surface, 4.5)
	case "summer", "sommer":
		return EnsureContrast(color.RGBA{R: 0xf5, G: 0x9e, B: 0x0b, A: 255}, p.surface, 4.5)
	case "gaming":
		return EnsureContrast(color.RGBA{R: 0xa8, G: 0x55, B: 0xf7, A: 255}, p.surface, 4.5)
	default:
		return EnsureContrast(p.accentText, p.surface, 4.5)
	}
}

func measureTemplateBody(m layoutMetrics, spec Spec, p palette, fs fontSet, accent color.RGBA) int {
	scratch := image.NewRGBA(image.Rect(0, 0, 1, 1))
	endY := dispatchTemplate(scratch, m, spec, p, fs, accent)
	if endY <= m.bodyTop {
		return 0
	}
	return endY - m.bodyTop
}

func statusAccentColor(kind string, p palette) color.RGBA {
	switch normalizeStatusKind(kind) {
	case "incident":
		return p.danger
	case "maintenance":
		return p.warning
	case "resolved":
		return p.success
	default:
		return p.info
	}
}

func categoryAccentColor(cat string, p palette) color.RGBA {
	switch normalizeChangelogCategory(cat) {
	case "Neu":
		return p.success
	case "Verbessert":
		return p.info
	case "Behoben":
		return p.warning
	case "Sicherheit":
		return p.danger
	default:
		return p.accentText
	}
}
