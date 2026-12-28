package card

import (
	"fmt"
	"image"
	"image/color"
	"strings"

	"golang.org/x/image/font"
)

// drawHeadlineBlock draws the headline and optional subline and returns the new Y cursor.
func drawHeadlineBlock(dst *image.RGBA, x, maxW, y, maxY int, headline, subline string, p palette, fs fontSet, m layoutMetrics, headBase float64, headMaxLines, subMaxLines int) int {
	headSize := m.px(headBase)
	runeCount := len([]rune(headline))
	if runeCount > 52 {
		headSize *= 0.84
	}
	if runeCount > 85 {
		headSize *= 0.88
	}
	headFace := mustFace(fs.displayBold, headSize)
	defer headFace.Close()
	lineH := int(headSize * 1.18)
	asc := faceAscent(headFace)

	lines := wrapText(headFace, headline, maxW, headMaxLines)
	for _, ln := range lines {
		if y+lineH > maxY {
			break
		}
		if ln == "" {
			y += lineH / 2
			continue
		}
		drawText(dst, x, y+asc, ln, headFace, p.text)
		y += lineH
	}

	if subline != "" && y+int(m.px(24)) < maxY {
		y += int(m.px(16))
		subSize := m.px(24)
		subFace := mustFace(fs.bodyRegular, subSize)
		defer subFace.Close()
		subLineH := int(subSize * 1.40)
		subAsc := faceAscent(subFace)
		subLines := wrapText(subFace, subline, maxW, subMaxLines)
		for _, ln := range subLines {
			if y+subLineH > maxY {
				break
			}
			if ln == "" {
				y += subLineH / 2
				continue
			}
			drawText(dst, x, y+subAsc, ln, subFace, p.muted)
			y += subLineH
		}
	}
	return y
}

// drawHighlightRows renders up to 4 bordered highlight rows allowing 2-line wrapping.
func drawHighlightRows(dst *image.RGBA, x, maxW, y, maxY int, items []string, p palette, fs fontSet, m layoutMetrics, bulletColor color.RGBA, numbered bool) int {
	if len(items) == 0 || y+48 > maxY {
		return y
	}
	txtSize := m.px(21)
	txtFace := mustFace(fs.bodyRegular, txtSize)
	defer txtFace.Close()
	numFace := mustFace(fs.monoSemiBold, m.px(16))
	defer numFace.Close()

	lineH := int(txtSize * 1.35)
	// Give tall portrait layouts a subtle vertical cushion so cards feel balanced.
	rowPadY := int(m.px(14))
	if !m.isLandscape {
		rowPadY = int(m.px(18))
	}
	rowPadX := int(m.px(20))
	gap := int(m.px(14))
	prefixW := int(m.px(22))
	if numbered {
		prefixW = int(m.px(44))
	}

	for i, item := range items {
		lines := wrapText(txtFace, item, maxW-2*rowPadX-prefixW, 2)
		if len(lines) == 0 {
			continue
		}
		rowH := len(lines)*lineH + 2*rowPadY
		if y+rowH > maxY {
			break
		}
		rect := image.Rect(x, y, x+maxW, y+rowH)
		drawPanel(dst, rect, 10, p.surfaceRaised, p.border)

		if numbered {
			chip := image.Rect(x+rowPadX, y+rowPadY, x+rowPadX+int(m.px(32)), y+rowPadY+int(m.px(28)))
			chipBg := mixRGBA(p.surface, bulletColor, 0.20)
			chipCol := EnsureContrast(mixRGBA(bulletColor, p.text, 0.28), chipBg, 6.2)
			drawPanel(dst, chip, 6, chipBg, mixRGBA(p.border, bulletColor, 0.6))
			drawTextCentered(dst, (chip.Min.X+chip.Max.X)/2, centerBaseline(chip.Min.Y, chip.Max.Y, numFace), fmt.Sprintf("%02d", i+1), numFace, chipCol)
		} else {
			sq := max(6, int(m.px(7)))
			sqY := y + rowPadY + (lineH-sq)/2
			fillRect(dst, image.Rect(x+rowPadX, sqY, x+rowPadX+sq, sqY+sq), bulletColor)
		}

		ty := y + rowPadY
		asc := faceAscent(txtFace)
		for _, ln := range lines {
			drawText(dst, x+rowPadX+prefixW, ty+asc, ln, txtFace, p.text)
			ty += lineH
		}
		y += rowH + gap
	}
	return y - gap
}

// 1. CHANGELOG: version pill (header) + headline + category-grouped rows + /changelog/{slug} footer.
func renderChangelog(dst *image.RGBA, m layoutMetrics, spec Spec, p palette, fs fontSet) int {
	headBase := 52.0
	if m.isLandscape {
		headBase = 42.0
	}
	subMax := 2
	if m.isLandscape {
		subMax = 1
	}
	y := drawHeadlineBlock(dst, m.contentX, m.contentW, m.bodyTop, m.bodyBottom, spec.Headline, spec.Subline, p, fs, m, headBase, 2, subMax)
	y += int(m.px(26))

	entries := spec.Entries
	if len(entries) == 0 && len(spec.Highlights) > 0 {
		for _, h := range spec.Highlights {
			cat, txt := splitCategoryPrefix(h)
			entries = append(entries, ChangelogEntry{Category: cat, Text: txt})
		}
	}
	if len(entries) == 0 {
		return y
	}

	catFace := mustFace(fs.monoSemiBold, m.px(14))
	defer catFace.Close()
	txtSize := m.px(20)
	txtFace := mustFace(fs.bodyRegular, txtSize)
	defer txtFace.Close()

	lineH := int(txtSize * 1.34)
	rowPadY := int(m.px(14))
	if !m.isLandscape {
		rowPadY = int(m.px(18))
	}
	rowPadX := int(m.px(18))
	gap := int(m.px(12))

	// Fixed category pill column width for crisp vertical alignment.
	catColW := 0
	for _, e := range entries {
		cw := measureText(catFace, e.Category) + int(m.px(22))
		if cw > catColW {
			catColW = cw
		}
	}
	catColW = min(catColW, int(m.px(138)))
	pillH := int(m.px(28))

	for _, e := range entries {
		textMaxW := m.contentW - 2*rowPadX - catColW - int(m.px(16))
		lines := wrapText(txtFace, e.Text, textMaxW, 2)
		if len(lines) == 0 {
			continue
		}
		textH := len(lines) * lineH
		rowH := max(pillH, textH) + 2*rowPadY
		if y+rowH > m.bodyBottom {
			break
		}
		rect := image.Rect(m.contentX, y, m.contentX+m.contentW, y+rowH)
		drawPanel(dst, rect, 10, p.surfaceRaised, p.border)

		catColor := categoryAccentColor(e.Category, p)
		pillBg := mixRGBA(p.surface, catColor, 0.18)
		// Gently lift tinted pill label luminance so Neu / Sicherheit stay crisp and accessible.
		pillTextCol := EnsureContrast(mixRGBA(catColor, p.text, 0.25), pillBg, 6.2)
		pillTop := y + rowPadY
		pillRect := image.Rect(m.contentX+rowPadX, pillTop, m.contentX+rowPadX+catColW, pillTop+pillH)
		drawPanel(dst, pillRect, 6, pillBg, mixRGBA(p.border, catColor, 0.62))
		drawTextCentered(dst, (pillRect.Min.X+pillRect.Max.X)/2, centerBaseline(pillRect.Min.Y, pillRect.Max.Y, catFace), e.Category, catFace, pillTextCol)

		tx := m.contentX + rowPadX + catColW + int(m.px(16))
		ty := y + rowPadY
		if len(lines) == 1 {
			drawText(dst, tx, centerBaseline(pillTop, pillTop+pillH, txtFace), lines[0], txtFace, p.text)
		} else {
			asc := faceAscent(txtFace)
			for _, ln := range lines {
				drawText(dst, tx, ty+asc, ln, txtFace, p.text)
				ty += lineH
			}
		}
		y += rowH + gap
	}
	return y - gap
}

// 2. HARDWARE: location line + headline + 2x2 / 2x3 spec grid in JetBrains Mono.
func renderHardware(dst *image.RGBA, m layoutMetrics, spec Spec, p palette, fs fontSet) int {
	y := m.bodyTop
	if spec.Location != "" {
		locFace := mustFace(fs.monoRegular, m.px(16))
		defer locFace.Close()
		dotR := max(4.0, m.px(4.5))
		fillCircle(dst, float64(m.contentX)+dotR, float64(y)+float64(faceAscent(locFace))*0.55, dotR, p.success)
		drawText(dst, m.contentX+int(dotR*2)+10, y+faceAscent(locFace), spec.Location, locFace, p.muted)
		y += int(m.px(32))
	}

	headBase := 50.0
	if m.isLandscape {
		headBase = 40.0
	}
	y = drawHeadlineBlock(dst, m.contentX, m.contentW, y, m.bodyBottom, spec.Headline, spec.Subline, p, fs, m, headBase, 2, 1)
	y += int(m.px(26))

	specs := spec.Specs
	if len(specs) == 0 && len(spec.Highlights) > 0 {
		for _, h := range spec.Highlights {
			if k, v, ok := strings.Cut(h, ":"); ok {
				specs = append(specs, SpecItem{Label: strings.TrimSpace(k), Value: strings.TrimSpace(v)})
			} else {
				specs = append(specs, SpecItem{Label: "Detail", Value: h})
			}
		}
	}
	if len(specs) == 0 {
		return y
	}

	cols := 2
	if m.isLandscape && len(specs) >= 5 {
		cols = 3
	}
	rows := (len(specs) + cols - 1) / cols
	gap := int(m.px(14))
	availH := m.bodyBottom - y
	cellW := (m.contentW - (cols-1)*gap) / cols
	maxCellH := int(m.px(148))
	if m.isTall {
		maxCellH = int(m.px(210))
	}
	cellH := min(maxCellH, (availH-(rows-1)*gap)/rows)
	if cellH < 64 {
		return y
	}

	lblFace := mustFace(fs.bodySemiBold, m.px(15))
	defer lblFace.Close()
	for i, it := range specs {
		r := i / cols
		c := i % cols
		cx := m.contentX + c*(cellW+gap)
		cy := y + r*(cellH+gap)
		rect := image.Rect(cx, cy, cx+cellW, cy+cellH)
		drawPanel(dst, rect, 12, p.surfaceRaised, p.border)

		// Left 3px accent bar clipped cleanly to the rounded tile corners.
		fillLeftAccentBar(dst, rect, 12, 3, p.accent)

		pad := int(m.px(22))
		lblText := fitEllipsis(lblFace, it.Label, cellW-2*pad)
		lblY := cy + pad + faceAscent(lblFace)
		drawText(dst, cx+pad, lblY, lblText, lblFace, p.subtle)

		valFace := fitFace(func(sz float64) font.Face {
			return mustFace(fs.monoSemiBold, sz)
		}, it.Value, cellW-2*pad, m.px(30), m.px(17), 2)
		valY := cy + cellH - pad - faceDescent(valFace)
		drawTightMono(dst, cx+pad, valY, it.Value, valFace, p.text)
		_ = valFace.Close()
	}
	return y + rows*cellH + (rows-1)*gap
}

// 3. PRICING: tariff headline + prominent mono price block + feature rows + CTA.
func renderPricing(dst *image.RGBA, m layoutMetrics, spec Spec, p palette, fs fontSet) int {
	headBase := 52.0
	if m.isLandscape {
		headBase = 42.0
	}
	y := drawHeadlineBlock(dst, m.contentX, m.contentW, m.bodyTop, m.bodyBottom, spec.Headline, spec.Subline, p, fs, m, headBase, 2, 2)
	y += int(m.px(26))

	price := spec.Price
	if price == "" && spec.MetricValue != "" {
		price = spec.MetricValue
	}
	if price != "" {
		blockH := int(m.px(140))
		if m.isLandscape {
			blockH = int(m.px(110))
		}
		if spec.PriceNote != "" {
			blockH += int(m.px(24))
		}
		if y+blockH < m.bodyBottom {
			rect := image.Rect(m.contentX, y, m.contentX+m.contentW, y+blockH)
			drawPanel(dst, rect, 12, p.surfaceRaised, p.border)
			// Clipped cleanly to the rounded left corners of the price panel.
			fillLeftAccentBar(dst, rect, 12, 4, p.accent)

			padX := int(m.px(28))
			unit := spec.PriceUnit
			unitFace := mustFace(fs.bodyRegular, m.px(22))
			defer unitFace.Close()
			unitW := 0
			if unit != "" {
				unitW = measureText(unitFace, " "+unit)
			}
			priceFace := fitFace(func(sz float64) font.Face {
				return mustFace(fs.monoSemiBold, sz)
			}, price, m.contentW-2*padX-unitW, m.px(60), m.px(28), 3)

			baseY := rect.Min.Y + int(m.px(26)) + faceAscent(priceFace)
			if spec.PriceNote == "" {
				baseY = centerBaseline(rect.Min.Y, rect.Max.Y, priceFace)
			}
			pw := drawTightMono(dst, rect.Min.X+padX, baseY, price, priceFace, p.text)
			if unit != "" {
				drawText(dst, rect.Min.X+padX+pw+10, baseY, unit, unitFace, p.muted)
			}
			if spec.PriceNote != "" {
				noteFace := mustFace(fs.bodyRegular, m.px(17))
				defer noteFace.Close()
				drawText(dst, rect.Min.X+padX, rect.Max.Y-int(m.px(22))-faceDescent(noteFace), spec.PriceNote, noteFace, p.subtle)
			}
			_ = priceFace.Close()
			y += blockH + int(m.px(22))
		}
	}

	return drawHighlightRows(dst, m.contentX, m.contentW, y, m.bodyBottom, spec.Highlights, p, fs, m, p.success, false)
}

// 4. DISCOUNT / PROMO: auto-scaled metric callout rendered on ALL aspect ratios
// + optional promo code pill + validUntil.
func renderDiscount(dst *image.RGBA, m layoutMetrics, spec Spec, p palette, fs fontSet) int {
	metricVal := spec.MetricValue
	if metricVal == "" && spec.Price != "" {
		metricVal = spec.Price
	}

	if m.isLandscape && metricVal != "" {
		boxW := int(float64(m.contentW) * 0.36)
		boxW = max(300, min(420, boxW))
		leftW := m.contentW - boxW - int(m.px(36))

		y := drawHeadlineBlock(dst, m.contentX, leftW, m.bodyTop, m.bodyBottom, spec.Headline, spec.Subline, p, fs, m, 44, 3, 2)
		y += int(m.px(20))
		y = drawPromoCodeAndValidity(dst, m.contentX, leftW, y, m.bodyBottom, spec, p, fs, m)

		boxH := min(m.bodyBottom-m.bodyTop, int(m.px(270)))
		boxRect := image.Rect(m.contentX+m.contentW-boxW, m.bodyTop, m.contentX+m.contentW, m.bodyTop+boxH)
		drawMetricCalloutBox(dst, boxRect, metricVal, spec.MetricLabel, p, fs, m)
		return max(y, boxRect.Max.Y)
	}

	// Portrait & square (4:5, 1:1, 9:16, 3:4): prominent full-width callout above headline!
	y := m.bodyTop
	if metricVal != "" {
		boxH := int(m.px(240))
		if m.isTall {
			boxH = int(m.px(280))
		}
		boxRect := image.Rect(m.contentX, y, m.contentX+m.contentW, y+boxH)
		drawMetricCalloutBox(dst, boxRect, metricVal, spec.MetricLabel, p, fs, m)
		y += boxH + int(m.px(34))
	}

	y = drawHeadlineBlock(dst, m.contentX, m.contentW, y, m.bodyBottom, spec.Headline, spec.Subline, p, fs, m, 50, 3, 2)
	y += int(m.px(24))
	y = drawPromoCodeAndValidity(dst, m.contentX, m.contentW, y, m.bodyBottom, spec, p, fs, m)
	if len(spec.Highlights) > 0 && y+60 < m.bodyBottom {
		y += int(m.px(12))
		y = drawHighlightRows(dst, m.contentX, m.contentW, y, m.bodyBottom, spec.Highlights, p, fs, m, p.accent, false)
	}
	return y
}

func drawMetricCalloutBox(dst *image.RGBA, r image.Rectangle, value, label string, p palette, fs fontSet, m layoutMetrics) {
	drawPanel(dst, r, 14, p.surfaceRaised, mixRGBA(p.border, p.accent, 0.7))
	// Solid top accent strip clipped cleanly to the rounded callout corners.
	fillTopAccentBar(dst, r, 14, 5, p.accent)

	pad := int(m.px(26))
	valFace := fitFace(func(sz float64) font.Face {
		return mustFace(fs.monoSemiBold, sz)
	}, value, r.Dx()-2*pad, m.px(88), m.px(34), 4)
	defer valFace.Close()

	cx := (r.Min.X + r.Max.X) / 2
	if label == "" {
		drawTightMonoCentered(dst, cx, centerBaseline(r.Min.Y, r.Max.Y, valFace), value, valFace, p.accentText)
		return
	}
	lblFace := mustFace(fs.bodyRegular, m.px(20))
	defer lblFace.Close()
	lblLines := wrapText(lblFace, label, r.Dx()-2*pad, 2)

	valH := faceAscent(valFace)
	lblH := len(lblLines) * int(m.px(26))
	totalH := valH + int(m.px(16)) + lblH
	startY := r.Min.Y + (r.Dy()-totalH)/2
	drawTightMonoCentered(dst, cx, startY+valH, value, valFace, p.accentText)
	ly := startY + valH + int(m.px(16))
	asc := faceAscent(lblFace)
	for _, ln := range lblLines {
		drawTextCentered(dst, cx, ly+asc, ln, lblFace, p.muted)
		ly += int(m.px(26))
	}
}

func drawPromoCodeAndValidity(dst *image.RGBA, x, maxW, y, maxY int, spec Spec, p palette, fs fontSet, m layoutMetrics) int {
	if spec.PromoCode != "" && y+int(m.px(56)) <= maxY {
		lblFace := mustFace(fs.bodyRegular, m.px(17))
		defer lblFace.Close()
		codeFace := mustFace(fs.monoSemiBold, m.px(22))
		defer codeFace.Close()
		prefix := "Code: "
		pw := measureText(lblFace, prefix)
		cw := measureText(codeFace, spec.PromoCode)
		padX := int(m.px(20))
		pillW := min(maxW, pw+cw+2*padX)
		pillH := int(m.px(52))
		rect := image.Rect(x, y, x+pillW, y+pillH)
		drawPanel(dst, rect, 10, p.surfaceRaised, p.border)
		drawDashedRoundedRect(dst, rect, 10, p.accent)
		drawText(dst, rect.Min.X+padX, centerBaseline(rect.Min.Y, rect.Max.Y, lblFace), prefix, lblFace, p.muted)
		codeText := fitEllipsis(codeFace, spec.PromoCode, max(40, pillW-2*padX-pw))
		drawText(dst, rect.Min.X+padX+pw, centerBaseline(rect.Min.Y, rect.Max.Y, codeFace), codeText, codeFace, p.text)
		y += pillH + int(m.px(16))
	}
	if spec.ValidUntil != "" && y+int(m.px(28)) <= maxY {
		vf := mustFace(fs.monoRegular, m.px(16))
		defer vf.Close()
		drawText(dst, x, y+faceAscent(vf), fitEllipsis(vf, spec.ValidUntil, maxW), vf, p.subtle)
		y += int(m.px(32))
	}
	return y
}

// 5. TIP: 4px solid left accent bar + structured numbered guide steps.
func renderTip(dst *image.RGBA, m layoutMetrics, spec Spec, p palette, fs fontSet) int {
	y := m.bodyTop
	barX := m.contentX
	textX := m.contentX + 24
	textW := m.contentW - 24

	endY := drawHeadlineBlock(dst, textX, textW, y, m.bodyBottom, spec.Headline, spec.Subline, p, fs, m, 50, 3, 2)
	fillRect(dst, image.Rect(barX, y+2, barX+4, max(y+40, endY)), p.accent)

	y = endY + int(m.px(28))
	return drawHighlightRows(dst, m.contentX, m.contentW, y, m.bodyBottom, spec.Highlights, p, fs, m, p.accent, true)
}

// 6. STATUS: status indicator word (header dot+pill) + time window card + headline + updates.
func renderStatus(dst *image.RGBA, m layoutMetrics, spec Spec, p palette, fs fontSet, statusCol color.RGBA) int {
	y := m.bodyTop

	// Crisp status banner with indicator dot and time window.
	winH := int(m.px(58))
	if spec.StatusWindow != "" {
		winRect := image.Rect(m.contentX, y, m.contentX+m.contentW, y+winH)
		drawPanel(dst, winRect, 10, p.surfaceRaised, mixRGBA(p.border, statusCol, 0.55))
		fillLeftAccentBar(dst, winRect, 10, 4, statusCol)

		dotR := max(5.0, m.px(6))
		fillCircle(dst, float64(winRect.Min.X+22)+dotR, float64(winRect.Min.Y+winRect.Max.Y)/2.0, dotR, statusCol)

		statusFace := mustFace(fs.bodySemiBold, m.px(18))
		defer statusFace.Close()
		word := statusLabel(spec.StatusKind)
		wordX := winRect.Min.X + 22 + int(dotR*2) + 12
		drawText(dst, wordX, centerBaseline(winRect.Min.Y, winRect.Max.Y, statusFace), word, statusFace, EnsureContrast(statusCol, p.surfaceRaised, 5.5))

		winFace := mustFace(fs.monoRegular, m.px(17))
		defer winFace.Close()
		availW := winRect.Max.X - 20 - (wordX + measureText(statusFace, word) + 20)
		if availW > 80 {
			drawTextRight(dst, winRect.Max.X-20, centerBaseline(winRect.Min.Y, winRect.Max.Y, winFace), fitEllipsis(winFace, spec.StatusWindow, availW), winFace, p.text)
		}
		y += winH + int(m.px(28))
	}

	headBase := 50.0
	if m.isLandscape {
		headBase = 42.0
	}
	y = drawHeadlineBlock(dst, m.contentX, m.contentW, y, m.bodyBottom, spec.Headline, spec.Subline, p, fs, m, headBase, 3, 2)
	y += int(m.px(26))
	return drawHighlightRows(dst, m.contentX, m.contentW, y, m.bodyBottom, spec.Highlights, p, fs, m, statusCol, false)
}

// 7. SPOTLIGHT: clean editorial announcement with generous spacing and up to 4 highlight rows.
func renderSpotlight(dst *image.RGBA, m layoutMetrics, spec Spec, p palette, fs fontSet) int {
	headBase := 58.0
	if m.isLandscape {
		headBase = 46.0
	}
	y := drawHeadlineBlock(dst, m.contentX, m.contentW, m.bodyTop, m.bodyBottom, spec.Headline, spec.Subline, p, fs, m, headBase, 3, 3)

	if len(spec.Highlights) > 0 && y+int(m.px(60)) < m.bodyBottom {
		y += int(m.px(24))
		fillRect(dst, image.Rect(m.contentX, y, m.contentX+int(m.px(64)), y+3), p.accent)
		y += int(m.px(24))
		y = drawHighlightRows(dst, m.contentX, m.contentW, y, m.bodyBottom, spec.Highlights, p, fs, m, p.accent, false)
	}
	return y
}

// 8. QUOTE: typographic quote block + German opening „ mark + attribution.
func renderQuote(dst *image.RGBA, m layoutMetrics, spec Spec, p palette, fs fontSet) int {
	y := m.bodyTop
	qMarkFace := mustFace(fs.bodyBold, m.px(108))
	defer qMarkFace.Close()
	drawText(dst, m.contentX-int(m.px(4)), y+int(m.px(56)), "„", qMarkFace, p.accent)
	y += int(m.px(88))

	qText := spec.QuoteText
	if qText == "" {
		qText = spec.Headline
	}
	qSize := m.px(44)
	if m.isLandscape {
		qSize = m.px(36)
	}
	if len([]rune(qText)) > 110 {
		qSize *= 0.84
	}
	qFace := mustFace(fs.displaySemiBold, qSize)
	defer qFace.Close()
	lineH := int(qSize * 1.28)
	asc := faceAscent(qFace)

	maxLines := 6
	if m.isLandscape {
		maxLines = 4
	}
	lines := wrapText(qFace, qText, m.contentW, maxLines)
	for _, ln := range lines {
		if y+lineH > m.bodyBottom-int(m.px(88)) {
			break
		}
		if ln == "" {
			y += lineH / 2
			continue
		}
		drawText(dst, m.contentX, y+asc, ln, qFace, p.text)
		y += lineH
	}

	// Attribution divider + author/role.
	y += int(m.px(28))
	if y+int(m.px(60)) <= m.bodyBottom {
		fillRect(dst, image.Rect(m.contentX, y, m.contentX+int(m.px(52)), y+3), p.accent)
		y += int(m.px(20))
		if spec.QuoteAuthor != "" {
			af := mustFace(fs.bodySemiBold, m.px(24))
			defer af.Close()
			drawText(dst, m.contentX, y+faceAscent(af), fitEllipsis(af, spec.QuoteAuthor, m.contentW), af, p.text)
			y += int(m.px(32))
		}
		if spec.QuoteRole != "" && y+int(m.px(24)) <= m.bodyBottom {
			rf := mustFace(fs.bodyRegular, m.px(19))
			defer rf.Close()
			drawText(dst, m.contentX, y+faceAscent(rf), fitEllipsis(rf, spec.QuoteRole, m.contentW), rf, p.muted)
			y += int(m.px(24))
		}
	}
	return y
}
