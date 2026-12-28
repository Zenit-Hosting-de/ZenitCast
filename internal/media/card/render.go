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
	frame       image.Rectangle
	padX        int
	padY        int
	contentX    int
	contentW    int
	headerTop   int
	headerH     int
	bodyTop     int
	bodyBottom  int
	footerY     int
	scaleFactor float64
}

func computeLayout(w, h int, aspect string) layoutMetrics {
	isLandscape := w > h
	isTall := aspect == "9:16"
	var outerX, outerY, padX, padY, headerH, footerH int
	var sf float64

	switch {
	case isTall: // 1080x1920 — generous vertical safe zones for Reels/Stories UI
		outerX, outerY = 52, 168
		padX, padY = 64, 72
		headerH = 62
		footerH = 100
		sf = 1.22
	case isLandscape: // 1280x720, 1200x900, 1200x960
		outerX, outerY = 40, 32
		padX, padY = 52, 42
		headerH = 48
		footerH = 74
		if h <= 760 {
			sf = 0.88
		} else {
			sf = 0.96
		}
	case aspect == "1:1": // 1080x1080
		outerX, outerY = 48, 48
		padX, padY = 58, 52
		headerH = 52
		footerH = 84
		sf = 1.0
	default: // 4:5 (1080x1350), 3:4 (900x1200)
		outerX, outerY = 46, 54
		padX, padY = 60, 58
		headerH = 56
		footerH = 90
		sf = 1.08
		if w < 1000 {
			outerX, outerY = 40, 44
			padX, padY = 48, 46
			sf = 0.92
		}
	}

	frame := image.Rect(outerX, outerY, w-outerX, h-outerY)
	contentX := frame.Min.X + padX
	contentW := frame.Dx() - 2*padX
	headerTop := frame.Min.Y + padY
	footerY := frame.Max.Y - padY - footerH + 14
	bodyTop := headerTop + headerH + int(42*sf)
	bodyBottom := footerY - int(28*sf)

	return layoutMetrics{
		w:           w,
		h:           h,
		aspect:      aspect,
		isLandscape: isLandscape,
		isTall:      isTall,
		frame:       frame,
		padX:        padX,
		padY:        padY,
		contentX:    contentX,
		contentW:    contentW,
		headerTop:   headerTop,
		headerH:     headerH,
		bodyTop:     bodyTop,
		bodyBottom:  bodyBottom,
		footerY:     footerY,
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

	canvas := image.NewRGBA(image.Rect(0, 0, w, h))
	drawCanvasBackground(canvas, p, spec.BackgroundImage)

	// Flat outer card container with crisp 1px border (no gradients, no shadows).
	if spec.BackgroundImage != nil {
		// Rich dark scrim over the frame lets photo texture breathe subtly while
		// guaranteeing WCAG AA >= 4.5:1 text contrast.
		fillRoundedRect(canvas, m.frame, 18, p.surface, 0.72)
		strokeRoundedRect(canvas, m.frame, 18, 1.0, mixRGBA(p.border, p.text, 0.14), 0.9)
	} else {
		drawPanel(canvas, m.frame, 18, p.surface, p.border)
	}

	// Solid 4px top accent rule clipped cleanly to the rounded frame corners.
	accentRule := p.accent
	if spec.Template == TemplateStatus {
		accentRule = statusAccentColor(spec.StatusKind, p)
	}
	fillTopAccentBar(canvas, m.frame, 18, 5, accentRule)

	// Header row with collision protection between left pills and right brand mark.
	drawHeader(canvas, m, spec, theme, p, fs, accentRule)

	// Two-pass vertical balance: measure body height on a throwaway layout pass,
	// then shift bodyTop downward so tall 4:5 / 9:16 cards sit optically balanced.
	bm := m
	if spec.Template != TemplateHardware {
		if bodyH := measureTemplateBody(m, spec, p, fs, accentRule); bodyH > 0 {
			availH := m.bodyBottom - m.bodyTop
			if availH > bodyH+24 {
				// Optical center slightly above geometric center (0.42).
				shift := int(float64(availH-bodyH) * 0.42)
				bm.bodyTop = m.bodyTop + shift
			}
		}
	}

	// Template body.
	dispatchTemplate(canvas, bm, spec, p, fs, accentRule)

	// Footer divider, URL/domain, and optional CTA pill.
	drawFooter(canvas, m, spec, theme, p, fs, accentRule)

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

func drawCanvasBackground(dst *image.RGBA, p palette, bgImg image.Image) {
	b := dst.Bounds()
	w, h := b.Dx(), b.Dy()
	fillRect(dst, b, p.bg)

	if bgImg != nil {
		covered := coverResize(bgImg, w, h)
		draw.Draw(dst, b, covered, image.Point{}, draw.Src)
		// Dark #060608 scrim at 68% on the outer background keeps the photo visibly
		// textured while guaranteeing WCAG AA >= 4.5:1 even over pure white.
		scrim := color.RGBA{R: 0x06, G: 0x06, B: 0x08, A: 255}
		fillRectAlpha(dst, b, scrim, 0.68)
		return
	}

	// Ultra-subtle flat architectural grid lines on default background only
	// (no gradients, no glows).
	step := 64
	gridCol := mixRGBA(p.bg, p.border, 0.35)
	for x := step; x < w; x += step {
		fillRect(dst, image.Rect(x, 0, x+1, h), gridCol)
	}
	for y := step; y < h; y += step {
		fillRect(dst, image.Rect(0, y, w, y+1), gridCol)
	}
}

func drawHeader(dst *image.RGBA, m layoutMetrics, spec Spec, theme Theme, p palette, fs fontSet, accent color.RGBA) {
	pillH := int(m.px(40))
	if pillH > m.headerH {
		pillH = m.headerH
	}
	pillTop := m.headerTop + (m.headerH-pillH)/2
	pillBot := pillTop + pillH

	// Measure right side first so left pills can never collide with it.
	brandName := strings.TrimSpace(StripEmojis(theme.BrandName))
	markSize := int(m.px(36))
	brandFace := mustFace(fs.displaySemiBold, m.px(21))
	defer brandFace.Close()

	brandTextW := 0
	if brandName != "" {
		brandTextW = measureText(brandFace, brandName)
	}
	brandRight := m.contentX + m.contentW
	brandTotalW := markSize
	if brandTextW > 0 {
		brandTotalW += 12 + brandTextW
	}
	minGap := 24
	badgeFont := mustFace(fs.monoSemiBold, m.px(16))
	defer badgeFont.Close()

	// Draw left badge pill (normal casing!).
	badgeText := spec.Badge
	if spec.Template == TemplateStatus {
		badgeText = statusLabel(spec.StatusKind)
	}
	extraDotW := 0
	if spec.Template == TemplateStatus {
		extraDotW = 18
	}
	padH := int(m.px(16))
	maxLeftW := m.contentW - brandTotalW - minGap
	if maxLeftW < 140 {
		// Hide brand text on very tight headers; keep crisp emblem mark.
		brandTextW = 0
		brandTotalW = markSize
		maxLeftW = m.contentW - brandTotalW - minGap
	}

	badgeW := measureText(badgeFont, badgeText) + 2*padH + extraDotW
	if badgeW > maxLeftW {
		badgeText = fitEllipsis(badgeFont, badgeText, max(40, maxLeftW-2*padH-extraDotW))
		badgeW = measureText(badgeFont, badgeText) + 2*padH + extraDotW
	}

	badgeRect := image.Rect(m.contentX, pillTop, m.contentX+badgeW, pillBot)
	badgeBg := mixRGBA(p.surfaceRaised, accent, 0.16)
	badgeBorder := mixRGBA(p.border, accent, 0.58)
	badgeTextCol := EnsureContrast(accent, badgeBg, 5.8)
	drawPanel(dst, badgeRect, 8, badgeBg, badgeBorder)

	textX := badgeRect.Min.X + padH
	if spec.Template == TemplateStatus {
		dotR := max(4.5, m.px(5))
		fillCircle(dst, float64(textX)+dotR, float64(pillTop+pillBot)/2.0, dotR, accent)
		textX += extraDotW
	}
	drawText(dst, textX, centerBaseline(pillTop, pillBot, badgeFont), badgeText, badgeFont, badgeTextCol)

	leftEnd := badgeRect.Max.X

	// Optional mono version pill for changelog (if space permits without collision).
	if spec.Version != "" && spec.Template == TemplateChangelog {
		verFace := mustFace(fs.monoRegular, m.px(16))
		defer verFace.Close()
		verText := spec.Version
		verPad := int(m.px(14))
		verW := measureText(verFace, verText) + 2*verPad
		avail := brandRight - brandTotalW - minGap - (leftEnd + 10)
		if verW <= avail {
			verRect := image.Rect(leftEnd+10, pillTop, leftEnd+10+verW, pillBot)
			drawPanel(dst, verRect, 8, p.surfaceRaised, p.border)
			drawText(dst, verRect.Min.X+verPad, centerBaseline(pillTop, pillBot, verFace), verText, verFace, p.text)
			leftEnd = verRect.Max.X
		}
	}

	// Draw right side brand emblem + name (guaranteed no overlap with leftEnd).
	markY := m.headerTop + (m.headerH-markSize)/2
	if brandTextW > 0 && leftEnd+minGap+brandTotalW <= m.contentX+m.contentW {
		brandX := brandRight - brandTextW
		markX := brandX - 12 - markSize
		drawZenitEmblem(dst, markX, markY, markSize, p)
		drawText(dst, brandX, centerBaseline(markY, markY+markSize, brandFace), brandName, brandFace, p.text)
	} else {
		markX := brandRight - markSize
		drawZenitEmblem(dst, markX, markY, markSize, p)
	}
}

func drawFooter(dst *image.RGBA, m layoutMetrics, spec Spec, theme Theme, p palette, fs fontSet, accent color.RGBA) {
	// Crisp 1px divider line.
	fillRect(dst, image.Rect(m.contentX, m.footerY, m.contentX+m.contentW, m.footerY+1), p.border)

	areaTop := m.footerY + 1
	areaBot := m.frame.Max.Y - m.padY + 14
	if areaBot-areaTop < 44 {
		areaBot = areaTop + 44
	}

	ctaText := strings.TrimSpace(spec.CTA)
	ctaRight := m.contentX + m.contentW
	ctaLeft := ctaRight
	if ctaText != "" {
		ctaFace := mustFace(fs.bodySemiBold, m.px(18))
		defer ctaFace.Close()
		ctaPadX := int(m.px(22))
		ctaH := min(int(m.px(44)), areaBot-areaTop)
		ctaTop := areaTop + (areaBot-areaTop-ctaH)/2
		ctaBot := ctaTop + ctaH
		maxCTAW := m.contentW / 2
		cw := measureText(ctaFace, ctaText)
		if cw+2*ctaPadX > maxCTAW {
			ctaText = fitEllipsis(ctaFace, ctaText, max(60, maxCTAW-2*ctaPadX))
			cw = measureText(ctaFace, ctaText)
		}
		ctaW := cw + 2*ctaPadX
		ctaRect := image.Rect(ctaRight-ctaW, ctaTop, ctaRight, ctaBot)
		ctaLeft = ctaRect.Min.X
		fillRoundedRect(dst, ctaRect, 8, accent, 1.0)
		// Ensure WCAG AA contrast against the active button fill (e.g. dark ink on amber Wartung CTA).
		ctaTextCol := EnsureContrast(p.onAccent, accent, 4.5)
		drawTextCentered(dst, (ctaRect.Min.X+ctaRect.Max.X)/2, centerBaseline(ctaTop, ctaBot, ctaFace), ctaText, ctaFace, ctaTextCol)
	}

	footerText := strings.TrimSpace(spec.FooterURL)
	if footerText == "" {
		footerText = strings.TrimSpace(StripEmojis(theme.Domain))
	}
	if footerText == "" {
		footerText = strings.TrimSpace(StripEmojis(theme.BrandName))
	}
	if footerText != "" {
		domFace := mustFace(fs.monoRegular, m.px(17))
		defer domFace.Close()
		maxDomW := ctaLeft - m.contentX - 16
		if ctaText == "" {
			maxDomW = m.contentW
		}
		if maxDomW > 60 {
			footerText = fitEllipsis(domFace, footerText, maxDomW)
			drawText(dst, m.contentX, centerBaseline(areaTop, areaBot, domFace), footerText, domFace, p.muted)
		}
	}
}

func dispatchTemplate(dst *image.RGBA, m layoutMetrics, spec Spec, p palette, fs fontSet, accent color.RGBA) int {
	switch spec.Template {
	case TemplateChangelog:
		return renderChangelog(dst, m, spec, p, fs)
	case TemplateHardware:
		return renderHardware(dst, m, spec, p, fs)
	case TemplatePricing:
		return renderPricing(dst, m, spec, p, fs)
	case TemplateDiscount:
		return renderDiscount(dst, m, spec, p, fs)
	case TemplateTip:
		return renderTip(dst, m, spec, p, fs)
	case TemplateStatus:
		return renderStatus(dst, m, spec, p, fs, accent)
	case TemplateQuote:
		return renderQuote(dst, m, spec, p, fs)
	default:
		return renderSpotlight(dst, m, spec, p, fs)
	}
}

func measureTemplateBody(m layoutMetrics, spec Spec, p palette, fs fontSet, accent color.RGBA) int {
	// Render onto a lightweight 1x1-clipped scratch canvas so exact height is
	// measured without duplicating any template wrapping logic.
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
