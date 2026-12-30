package card

import (
	"fmt"
	"image"
	"image/color"
	"strings"

	"golang.org/x/image/font"
)

// upperDE uppercases German text safely, converting lowercase "ß" to "SS"
// (Go's strings.ToUpper leaves "ß" lowercase).
func upperDE(s string) string {
	return strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(s), "ß", "ss"))
}

// drawEyebrowTag renders the signature borderless dark-crimson rounded-rect
// eyebrow badge directly above the hero headline.
func drawEyebrowTag(dst *image.RGBA, x, y int, label string, p palette, fs fontSet, m layoutMetrics, accent color.RGBA) int {
	text := upperDE(label)
	if text == "" {
		return y
	}
	tagFace := mustFace(fs.monoSemiBold, m.px(16))
	defer tagFace.Close()
	tracking := m.px(2.0)
	padX := int(m.px(16))
	tagH := int(m.px(36))
	tw := measureTrackedText(tagFace, text, tracking)
	maxW := m.contentW
	if tw+2*padX > maxW {
		text = fitEllipsis(tagFace, text, max(60, maxW-2*padX))
		tw = measureTrackedText(tagFace, text, tracking)
	}
	rect := image.Rect(x, y, x+tw+2*padX, y+tagH)
	var fill color.RGBA
	if p.isLight {
		fill = mixRGBA(p.surface, accent, 0.12)
	} else {
		fill = mixRGBA(p.surface, accent, 0.15)
	}
	ink := EnsureContrast(accent, fill, 4.5)
	fillRoundedRect(dst, rect, 7, fill, 1.0)
	drawTrackedText(dst, rect.Min.X+padX, centerBaseline(rect.Min.Y, rect.Max.Y, tagFace), text, tagFace, ink, tracking)
	return rect.Max.Y
}

// drawPosterHeadline renders the eyebrow tag + massive bold two-tone Space Grotesk
// headline (white + crimson accent punchline) + muted lead subline.
func drawPosterHeadline(dst *image.RGBA, x, maxW, y, maxY int, spec Spec, p palette, fs fontSet, m layoutMetrics, accent color.RGBA, headBase float64, headMaxLines, subMaxLines int) int {
	if spec.Badge != "" {
		y = drawEyebrowTag(dst, x, y, spec.Badge, p, fs, m, accent)
		y += int(m.px(28))
	}

	mainText, accentText := splitHeadlineAccent(spec.Headline, spec.HeadlineAccent)
	combinedLen := len([]rune(mainText)) + len([]rune(accentText))
	headSize := m.px(headBase)
	if combinedLen > 42 {
		headSize *= 0.88
	}
	if combinedLen > 68 {
		headSize *= 0.86
	}
	headFace := mustFace(fs.displayBold, headSize)
	defer headFace.Close()
	lineH := int(headSize * 1.08)
	asc := faceAscent(headFace)

	linesUsed := 0
	if mainText != "" {
		mainLines := wrapText(headFace, mainText, maxW, headMaxLines)
		for _, ln := range mainLines {
			if y+lineH > maxY {
				break
			}
			if ln == "" {
				y += lineH / 2
				continue
			}
			drawText(dst, x, y+asc, ln, headFace, p.text)
			y += lineH
			linesUsed++
		}
	}

	if accentText != "" && linesUsed < headMaxLines+1 {
		remLines := max(1, headMaxLines+1-linesUsed)
		accLines := wrapText(headFace, accentText, maxW, remLines)
		accInk := EnsureContrast(accent, p.surface, 4.5)
		for _, ln := range accLines {
			if y+lineH > maxY {
				break
			}
			if ln == "" {
				y += lineH / 2
				continue
			}
			drawText(dst, x, y+asc, ln, headFace, accInk)
			y += lineH
		}
	}

	if spec.Subline != "" && y+int(m.px(24)) < maxY {
		y += int(m.px(20))
		subSize := m.px(25)
		subFace := mustFace(fs.bodyRegular, subSize)
		defer subFace.Close()
		subLineH := int(subSize * 1.42)
		subAsc := faceAscent(subFace)
		subLines := wrapText(subFace, spec.Subline, maxW, subMaxLines)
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

// drawHairlineSpecRows renders clean full-width key/value rows separated by 1px hairlines.
func drawHairlineSpecRows(dst *image.RGBA, x, maxW, y, maxY int, items []SpecItem, p palette, fs fontSet, m layoutMetrics, accent color.RGBA) int {
	if len(items) == 0 || y+44 > maxY {
		return y
	}
	lblFace := mustFace(fs.bodyRegular, m.px(21))
	defer lblFace.Close()
	subFace := mustFace(fs.bodyRegular, m.px(16))
	defer subFace.Close()
	valFace := mustFace(fs.monoSemiBold, m.px(22))
	defer valFace.Close()

	rowH := int(m.px(64))
	for i, it := range items {
		rh := rowH
		if it.Subtext != "" {
			rh = int(m.px(80))
		}
		if y+rh > maxY {
			break
		}
		if i == 0 {
			drawHairline(dst, x, x+maxW, y, p.hairline)
		}
		valInk := p.text
		if it.Featured {
			valInk = EnsureContrast(accent, p.surface, 4.5)
		}
		maxValW := int(float64(maxW) * 0.56)
		valStr := fitEllipsis(valFace, it.Value, maxValW)
		valW := measureTightMono(valFace, valStr)
		maxLblW := max(80, maxW-valW-28)
		lbl := fitEllipsis(lblFace, it.Label, maxLblW)

		if it.Subtext != "" {
			drawText(dst, x, y+int(m.px(20))+faceAscent(lblFace), lbl, lblFace, p.text)
			drawText(dst, x, y+int(m.px(48))+faceAscent(subFace), fitEllipsis(subFace, it.Subtext, maxLblW), subFace, p.subtle)
		} else {
			drawText(dst, x, centerBaseline(y, y+rh, lblFace), lbl, lblFace, p.muted)
		}
		drawTightMonoRight(dst, x+maxW, centerBaseline(y, y+rh, valFace), valStr, valFace, valInk)
		y += rh
		drawHairline(dst, x, x+maxW, y, p.hairline)
	}
	return y
}

// drawOutlinePills renders wrapping rounded (999px) feature chips with subtle 1px borders.
func drawOutlinePills(dst *image.RGBA, x, maxW, y, maxY int, items []string, p palette, fs fontSet, m layoutMetrics) int {
	if len(items) == 0 || y+int(m.px(42)) > maxY {
		return y
	}
	face := mustFace(fs.bodyRegular, m.px(18))
	defer face.Close()
	pillH := int(m.px(42))
	padX := int(m.px(20))
	gapX := int(m.px(12))
	gapY := int(m.px(12))

	cx := x
	cy := y
	for _, raw := range items {
		txt := strings.TrimSpace(raw)
		if txt == "" {
			continue
		}
		pw := measureText(face, txt) + 2*padX
		if pw > maxW {
			txt = fitEllipsis(face, txt, max(60, maxW-2*padX))
			pw = measureText(face, txt) + 2*padX
		}
		if cx > x && cx+pw > x+maxW {
			cx = x
			cy += pillH + gapY
		}
		if cy+pillH > maxY {
			break
		}
		rect := image.Rect(cx, cy, cx+pw, cy+pillH)
		drawOutlinePill(dst, rect, p.pillBorder)
		drawTextCentered(dst, (rect.Min.X+rect.Max.X)/2, centerBaseline(rect.Min.Y, rect.Max.Y, face), txt, face, p.text)
		cx += pw + gapX
	}
	return cy + pillH
}

// drawNumberedHairlineRows renders clean hairline-separated rows with crimson monospace 01/02/03 indices.
func drawNumberedHairlineRows(dst *image.RGBA, x, maxW, y, maxY int, items []string, p palette, fs fontSet, m layoutMetrics, accent color.RGBA, numbered bool) int {
	return drawNumberedHairlineRowsFrom(dst, x, maxW, y, maxY, items, p, fs, m, accent, numbered, 1)
}

func drawNumberedHairlineRowsFrom(dst *image.RGBA, x, maxW, y, maxY int, items []string, p palette, fs fontSet, m layoutMetrics, accent color.RGBA, numbered bool, startNum int) int {
	if len(items) == 0 || y+48 > maxY {
		return y
	}
	txtSize := m.px(24)
	txtFace := mustFace(fs.bodyRegular, txtSize)
	defer txtFace.Close()
	numFace := mustFace(fs.monoSemiBold, m.px(22))
	defer numFace.Close()

	lineH := int(txtSize * 1.38)
	rowPadY := int(m.px(26))
	prefixW := int(m.px(56))
	if !numbered {
		prefixW = int(m.px(26))
	}

	for i, item := range items {
		lines := wrapText(txtFace, item, maxW-prefixW, 2)
		if len(lines) == 0 {
			continue
		}
		rowH := len(lines)*lineH + 2*rowPadY
		if y+rowH > maxY {
			break
		}
		if i == 0 {
			drawHairline(dst, x, x+maxW, y, p.hairline)
		}
		if numbered {
			numInk := EnsureContrast(accent, p.surface, 4.5)
			drawText(dst, x, y+rowPadY+faceAscent(txtFace), fmt.Sprintf("%02d", startNum+i), numFace, numInk)
		} else {
			dotR := max(3.5, m.px(4.0))
			fillCircle(dst, float64(x)+dotR, float64(y+rowPadY)+float64(lineH)*0.48, dotR, accent)
		}
		ty := y + rowPadY
		asc := faceAscent(txtFace)
		for _, ln := range lines {
			drawText(dst, x+prefixW, ty+asc, ln, txtFace, p.text)
			ty += lineH
		}
		y += rowH
		drawHairline(dst, x, x+maxW, y, p.hairline)
	}
	return y
}

// 1. PRICING: eyebrow + giant two-tone headline + massive hero price + hairline rows + outline pills.
func renderPricing(dst *image.RGBA, m layoutMetrics, spec Spec, p palette, fs fontSet, accent color.RGBA) int {
	headBase := 66.0
	if m.isLandscape {
		headBase = 48.0
	}
	y := drawPosterHeadline(dst, m.contentX, m.contentW, m.bodyTop, m.bodyBottom, spec, p, fs, m, accent, headBase, 2, 2)
	y += int(m.px(36))

	price := spec.Price
	if price == "" && spec.MetricValue != "" {
		price = spec.MetricValue
	}
	if price != "" {
		prefix := spec.PricePrefix
		unit := spec.PriceUnit
		prefFace := mustFace(fs.bodyRegular, m.px(26))
		defer prefFace.Close()
		unitFace := mustFace(fs.bodyRegular, m.px(26))
		defer unitFace.Close()

		prefW := 0
		if prefix != "" {
			prefW = measureText(prefFace, prefix+" ")
		}
		unitW := 0
		if unit != "" {
			unitW = measureText(unitFace, " "+unit)
		}
		priceSize := m.px(108)
		if m.isLandscape {
			priceSize = m.px(74)
		}
		priceFace := fitFace(func(sz float64) font.Face {
			return mustFace(fs.displayBold, sz)
		}, price, max(120, m.contentW-prefW-unitW-12), priceSize, m.px(44), 4)
		defer priceFace.Close()

		asc := faceAscent(priceFace)
		desc := faceDescent(priceFace)
		baseY := y + asc
		if baseY+desc <= m.bodyBottom {
			curX := m.contentX
			if prefix != "" {
				drawText(dst, curX, baseY, prefix, prefFace, p.muted)
				curX += prefW
			}
			drawText(dst, curX, baseY, price, priceFace, p.text)
			curX += measureText(priceFace, price)
			if unit != "" {
				drawText(dst, curX+int(m.px(12)), baseY, unit, unitFace, p.muted)
			}
			// Generous vertical clearance below baseline guarantees comma descenders never collide.
			y = baseY + desc + int(m.px(24))
		}
		if spec.PriceNote != "" && y+int(m.px(28)) <= m.bodyBottom {
			noteFace := mustFace(fs.bodyRegular, m.px(21))
			defer noteFace.Close()
			noteLines := wrapText(noteFace, spec.PriceNote, m.contentW, 2)
			noteLineH := int(m.px(29))
			for _, ln := range noteLines {
				if y+noteLineH > m.bodyBottom {
					break
				}
				drawText(dst, m.contentX, y+faceAscent(noteFace), ln, noteFace, p.muted)
				y += noteLineH
			}
			y += int(m.px(28))
		} else {
			y += int(m.px(18))
		}
	}

	// Structured rows (hairline-separated) + optional outline feature pills.
	if len(spec.Specs) > 0 {
		y = drawHairlineSpecRows(dst, m.contentX, m.contentW, y, m.bodyBottom, spec.Specs, p, fs, m, accent)
		if len(spec.Highlights) > 0 && y+int(m.px(28))+int(m.px(42)) <= m.bodyBottom {
			y += int(m.px(28))
			y = drawOutlinePills(dst, m.contentX, m.contentW, y, m.bodyBottom, spec.Highlights, p, fs, m)
		}
		return y
	}

	if len(spec.Highlights) > 0 {
		y = drawOutlinePills(dst, m.contentX, m.contentW, y, m.bodyBottom, spec.Highlights, p, fs, m)
	}
	return y
}

// 2. HARDWARE: eyebrow + massive two-tone headline + 2x3 portrait spec grid (zero left bars).
func renderHardware(dst *image.RGBA, m layoutMetrics, spec Spec, p palette, fs fontSet, accent color.RGBA) int {
	headBase := 64.0
	if m.isLandscape {
		headBase = 44.0
	}
	y := drawPosterHeadline(dst, m.contentX, m.contentW, m.bodyTop, m.bodyBottom, spec, p, fs, m, accent, headBase, 2, 2)
	y += int(m.px(38))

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
	gap := int(m.px(18))
	availH := m.bodyBottom - y
	cellW := (m.contentW - (cols-1)*gap) / cols
	maxCellH := int(m.px(178))
	if m.isTall {
		maxCellH = int(m.px(230))
	} else if m.isLandscape {
		maxCellH = int(m.px(150))
	}
	cellH := min(maxCellH, (availH-(rows-1)*gap)/rows)
	if cellH < 72 {
		return y
	}

	// Highlight only explicitly featured card; if none marked, keep all neutral
	// (matching @zenit.hosting's restraint: at most 1 crimson-tinted card).
	lblFace := mustFace(fs.bodyRegular, m.px(19))
	defer lblFace.Close()
	subFace := mustFace(fs.bodyRegular, m.px(18))
	defer subFace.Close()

	for i, it := range specs {
		r := i / cols
		c := i % cols
		cx := m.contentX + c*(cellW+gap)
		cy := y + r*(cellH+gap)
		rect := image.Rect(cx, cy, cx+cellW, cy+cellH)

		fill := p.surfaceRaised
		bdr := p.border
		if it.Featured {
			fill = p.featuredFill
			bdr = p.featuredBdr
		}
		drawPanel(dst, rect, 14, fill, bdr)

		pad := int(m.px(26))
		valFace := fitFace(func(sz float64) font.Face {
			return mustFace(fs.displayBold, sz)
		}, it.Value, cellW-2*pad, m.px(36), m.px(20), 2)
		valAsc := faceAscent(valFace)
		valDesc := faceDescent(valFace)
		valH := valAsc + valDesc

		// Vertically center value + subtext/label inside each tile (matches Df7zKGhkb1o slide 6).
		if it.Subtext != "" {
			subGap := int(m.px(12))
			subLineH := int(m.px(24))
			subLines := wrapText(subFace, it.Subtext, cellW-2*pad, 2)
			subH := 0
			if len(subLines) > 0 {
				subH = (len(subLines)-1)*subLineH + faceAscent(subFace) + faceDescent(subFace)
			}
			blockH := valH
			if subH > 0 {
				blockH += subGap + subH
			}
			startY := cy + max(pad/2, (cellH-blockH)/2)
			drawText(dst, cx+pad, startY+valAsc, fitEllipsis(valFace, it.Value, cellW-2*pad), valFace, p.text)
			sy := startY + valH + subGap
			for _, ln := range subLines {
				if sy+faceAscent(subFace) > cy+cellH-pad/2 {
					break
				}
				drawText(dst, cx+pad, sy+faceAscent(subFace), ln, subFace, p.muted)
				sy += subLineH
			}
		} else {
			lblGap := int(m.px(12))
			lblH := faceAscent(lblFace) + faceDescent(lblFace)
			blockH := valH + lblGap + lblH
			startY := cy + max(pad/2, (cellH-blockH)/2)
			drawText(dst, cx+pad, startY+valAsc, fitEllipsis(valFace, it.Value, cellW-2*pad), valFace, p.text)
			lblText := fitEllipsis(lblFace, it.Label, cellW-2*pad)
			drawText(dst, cx+pad, startY+valH+lblGap+faceAscent(lblFace), lblText, lblFace, p.muted)
		}
		_ = valFace.Close()
	}
	return y + rows*cellH + (rows-1)*gap
}

// 3. CHANGELOG: eyebrow + two-tone headline + clean hairline entries with category badges.
func renderChangelog(dst *image.RGBA, m layoutMetrics, spec Spec, p palette, fs fontSet, accent color.RGBA) int {
	headBase := 64.0
	if m.isLandscape {
		headBase = 46.0
	}
	subMax := 2
	if m.isLandscape {
		subMax = 1
	}
	y := drawPosterHeadline(dst, m.contentX, m.contentW, m.bodyTop, m.bodyBottom, spec, p, fs, m, accent, headBase, 2, subMax)
	y += int(m.px(36))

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
	txtSize := m.px(21)
	txtFace := mustFace(fs.bodyRegular, txtSize)
	defer txtFace.Close()

	lineH := int(txtSize * 1.36)
	rowPadY := int(m.px(24))
	catColW := 0
	for _, e := range entries {
		cw := measureText(catFace, e.Category) + int(m.px(30))
		if cw > catColW {
			catColW = cw
		}
	}
	catColW = min(catColW, int(m.px(154)))
	pillH := int(m.px(30))

	for i, e := range entries {
		textMaxW := m.contentW - catColW - int(m.px(22))
		lines := wrapText(txtFace, e.Text, textMaxW, 2)
		if len(lines) == 0 {
			continue
		}
		textH := len(lines) * lineH
		rowH := max(pillH, textH) + 2*rowPadY
		if y+rowH > m.bodyBottom {
			break
		}
		if i == 0 {
			drawHairline(dst, m.contentX, m.contentX+m.contentW, y, p.hairline)
		}

		catColor := categoryAccentColor(e.Category, p)
		pillBg := mixRGBA(p.surface, catColor, 0.16)
		pillInk := EnsureContrast(mixRGBA(catColor, p.text, 0.20), pillBg, 4.8)
		pillTop := y + rowPadY
		pillRect := image.Rect(m.contentX, pillTop, m.contentX+catColW, pillTop+pillH)
		fillRoundedRect(dst, pillRect, 6, pillBg, 1.0)
		drawTextCentered(dst, (pillRect.Min.X+pillRect.Max.X)/2, centerBaseline(pillRect.Min.Y, pillRect.Max.Y, catFace), e.Category, catFace, pillInk)

		tx := m.contentX + catColW + int(m.px(22))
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
		y += rowH
		drawHairline(dst, m.contentX, m.contentX+m.contentW, y, p.hairline)
	}
	return y
}

// 4. DISCOUNT / PROMO: poster headline + featured crimson metric callout + dashed code box.
func renderDiscount(dst *image.RGBA, m layoutMetrics, spec Spec, p palette, fs fontSet, accent color.RGBA) int {
	metricVal := spec.MetricValue
	if metricVal == "" && spec.Price != "" {
		metricVal = spec.Price
	}
	if m.isLandscape && metricVal != "" {
		boxW := max(290, min(400, int(float64(m.contentW)*0.36)))
		leftW := m.contentW - boxW - int(m.px(40))
		y := drawPosterHeadline(dst, m.contentX, leftW, m.bodyTop, m.bodyBottom, spec, p, fs, m, accent, 48, 3, 2)
		y += int(m.px(24))
		y = drawPromoCodeAndValidity(dst, m.contentX, leftW, y, m.bodyBottom, spec, p, fs, m, accent)
		boxH := min(m.bodyBottom-m.bodyTop, int(m.px(260)))
		boxRect := image.Rect(m.contentX+m.contentW-boxW, m.bodyTop, m.contentX+m.contentW, m.bodyTop+boxH)
		drawMetricCalloutBox(dst, boxRect, metricVal, spec.MetricLabel, p, fs, m, accent)
		return max(y, boxRect.Max.Y)
	}

	y := drawPosterHeadline(dst, m.contentX, m.contentW, m.bodyTop, m.bodyBottom, spec, p, fs, m, accent, 64, 3, 2)
	y += int(m.px(36))
	if metricVal != "" && y+int(m.px(236)) <= m.bodyBottom {
		boxH := int(m.px(236))
		boxRect := image.Rect(m.contentX, y, m.contentX+m.contentW, y+boxH)
		drawMetricCalloutBox(dst, boxRect, metricVal, spec.MetricLabel, p, fs, m, accent)
		y += boxH + int(m.px(30))
	}
	y = drawPromoCodeAndValidity(dst, m.contentX, m.contentW, y, m.bodyBottom, spec, p, fs, m, accent)
	if len(spec.Specs) > 0 && y+int(m.px(70)) <= m.bodyBottom {
		y = drawHairlineSpecRows(dst, m.contentX, m.contentW, y, m.bodyBottom, spec.Specs, p, fs, m, accent)
		if len(spec.Highlights) > 0 && y+int(m.px(22))+int(m.px(42)) <= m.bodyBottom {
			y += int(m.px(22))
			y = drawOutlinePills(dst, m.contentX, m.contentW, y, m.bodyBottom, spec.Highlights, p, fs, m)
		}
	} else if len(spec.Highlights) > 0 && y+int(m.px(56)) <= m.bodyBottom {
		y += int(m.px(16))
		y = drawNumberedHairlineRows(dst, m.contentX, m.contentW, y, m.bodyBottom, spec.Highlights, p, fs, m, accent, false)
	}
	return y
}

func drawMetricCalloutBox(dst *image.RGBA, r image.Rectangle, value, label string, p palette, fs fontSet, m layoutMetrics, accent color.RGBA) {
	var boxFill, boxBdr color.RGBA
	if p.isLight {
		boxFill = mixRGBA(p.surface, accent, 0.08)
		boxBdr = mixRGBA(p.surface, accent, 0.40)
	} else {
		boxFill = mixRGBA(p.surface, accent, 0.09)
		boxBdr = mixRGBA(p.surface, accent, 0.36)
	}
	drawPanel(dst, r, 16, boxFill, boxBdr)
	valInk := EnsureContrast(accent, boxFill, 4.5)
	pad := int(m.px(28))
	valFace := fitFace(func(sz float64) font.Face {
		return mustFace(fs.displayBold, sz)
	}, value, r.Dx()-2*pad, m.px(96), m.px(36), 4)
	defer valFace.Close()

	cx := (r.Min.X + r.Max.X) / 2
	if label == "" {
		drawTextCentered(dst, cx, centerBaseline(r.Min.Y, r.Max.Y, valFace), value, valFace, valInk)
		return
	}
	lblFace := mustFace(fs.bodyRegular, m.px(22))
	defer lblFace.Close()
	lblInk := EnsureContrast(p.muted, boxFill, 4.5)
	lblLines := wrapText(lblFace, label, r.Dx()-2*pad, 2)
	valH := faceAscent(valFace)
	lblH := len(lblLines) * int(m.px(28))
	totalH := valH + int(m.px(18)) + lblH
	startY := r.Min.Y + (r.Dy()-totalH)/2
	drawTextCentered(dst, cx, startY+valH, value, valFace, valInk)
	ly := startY + valH + int(m.px(18))
	asc := faceAscent(lblFace)
	for _, ln := range lblLines {
		drawTextCentered(dst, cx, ly+asc, ln, lblFace, lblInk)
		ly += int(m.px(28))
	}
}

func drawPromoCodeAndValidity(dst *image.RGBA, x, maxW, y, maxY int, spec Spec, p palette, fs fontSet, m layoutMetrics, accent color.RGBA) int {
	if spec.PromoCode != "" && y+int(m.px(56)) <= maxY {
		lblFace := mustFace(fs.bodyRegular, m.px(18))
		defer lblFace.Close()
		codeFace := mustFace(fs.monoSemiBold, m.px(23))
		defer codeFace.Close()
		prefix := "Code: "
		pw := measureText(lblFace, prefix)
		cw := measureText(codeFace, spec.PromoCode)
		padX := int(m.px(22))
		pillW := min(maxW, pw+cw+2*padX)
		pillH := int(m.px(54))
		rect := image.Rect(x, y, x+pillW, y+pillH)
		drawPanel(dst, rect, 10, p.surfaceRaised, p.border)
		drawDashedRoundedRect(dst, rect, 10, accent)
		drawText(dst, rect.Min.X+padX, centerBaseline(rect.Min.Y, rect.Max.Y, lblFace), prefix, lblFace, p.muted)
		drawText(dst, rect.Min.X+padX+pw, centerBaseline(rect.Min.Y, rect.Max.Y, codeFace), fitEllipsis(codeFace, spec.PromoCode, max(40, pillW-2*padX-pw)), codeFace, p.text)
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

// 5. TIP: eyebrow + massive two-tone headline + crimson numbered 01/02/03 hairline rows.
func renderTip(dst *image.RGBA, m layoutMetrics, spec Spec, p palette, fs fontSet, accent color.RGBA) int {
	headBase := 64.0
	if m.isLandscape {
		headBase = 46.0
	}
	y := drawPosterHeadline(dst, m.contentX, m.contentW, m.bodyTop, m.bodyBottom, spec, p, fs, m, accent, headBase, 3, 2)
	y += int(m.px(36))
	y = drawNumberedHairlineRows(dst, m.contentX, m.contentW, y, m.bodyBottom, spec.Highlights, p, fs, m, accent, true)
	if len(spec.Specs) > 0 && y+int(m.px(70)) <= m.bodyBottom {
		y += int(m.px(24))
		y = drawHairlineSpecRows(dst, m.contentX, m.contentW, y, m.bodyBottom, spec.Specs, p, fs, m, accent)
	}
	return y
}

// 6. STATUS: eyebrow + time window pill + two-tone headline + clean updates.
func renderStatus(dst *image.RGBA, m layoutMetrics, spec Spec, p palette, fs fontSet, statusCol color.RGBA) int {
	headBase := 62.0
	if m.isLandscape {
		headBase = 46.0
	}
	y := drawPosterHeadline(dst, m.contentX, m.contentW, m.bodyTop, m.bodyBottom, spec, p, fs, m, statusCol, headBase, 3, 2)
	y += int(m.px(28))

	if spec.StatusWindow != "" && y+int(m.px(60)) <= m.bodyBottom {
		winH := int(m.px(58))
		winRect := image.Rect(m.contentX, y, m.contentX+m.contentW, y+winH)
		drawPanel(dst, winRect, 12, mixRGBA(p.surface, statusCol, 0.10), mixRGBA(p.surface, statusCol, 0.36))
		winFace := mustFace(fs.monoSemiBold, m.px(18))
		defer winFace.Close()
		drawText(dst, winRect.Min.X+int(m.px(22)), centerBaseline(winRect.Min.Y, winRect.Max.Y, winFace), fitEllipsis(winFace, spec.StatusWindow, winRect.Dx()-int(m.px(44))), winFace, p.text)
		y += winH + int(m.px(26))
	}
	return drawNumberedHairlineRows(dst, m.contentX, m.contentW, y, m.bodyBottom, spec.Highlights, p, fs, m, statusCol, false)
}

// 7. SPOTLIGHT: editorial poster layout with massive two-tone headline and optional hairline rows.
func renderSpotlight(dst *image.RGBA, m layoutMetrics, spec Spec, p palette, fs fontSet, accent color.RGBA) int {
	headBase := 72.0
	if m.isLandscape {
		headBase = 50.0
	}
	y := drawPosterHeadline(dst, m.contentX, m.contentW, m.bodyTop, m.bodyBottom, spec, p, fs, m, accent, headBase, 3, 3)
	if len(spec.Specs) > 0 && y+int(m.px(70)) <= m.bodyBottom {
		y += int(m.px(32))
		y = drawHairlineSpecRows(dst, m.contentX, m.contentW, y, m.bodyBottom, spec.Specs, p, fs, m, accent)
		if len(spec.Highlights) > 0 && y+int(m.px(24))+int(m.px(42)) <= m.bodyBottom {
			y += int(m.px(24))
			y = drawOutlinePills(dst, m.contentX, m.contentW, y, m.bodyBottom, spec.Highlights, p, fs, m)
		}
	} else if len(spec.Highlights) > 0 && y+int(m.px(64)) <= m.bodyBottom {
		y += int(m.px(36))
		y = drawNumberedHairlineRows(dst, m.contentX, m.contentW, y, m.bodyBottom, spec.Highlights, p, fs, m, accent, true)
	}
	return y
}

// 8. QUOTE: eyebrow + German opening „ mark + bold Space Grotesk quote + attribution hairline.
func renderQuote(dst *image.RGBA, m layoutMetrics, spec Spec, p palette, fs fontSet, accent color.RGBA) int {
	y := m.bodyTop
	if spec.Badge != "" {
		y = drawEyebrowTag(dst, m.contentX, y, spec.Badge, p, fs, m, accent)
		y += int(m.px(26))
	}
	qMarkFace := mustFace(fs.displayBold, m.px(110))
	defer qMarkFace.Close()
	drawText(dst, m.contentX-int(m.px(4)), y+int(m.px(54)), "„", qMarkFace, accent)
	y += int(m.px(82))

	qText := spec.QuoteText
	if qText == "" {
		qText = spec.Headline
	}
	qSize := m.px(48)
	if m.isLandscape {
		qSize = m.px(36)
	}
	if len([]rune(qText)) > 110 {
		qSize *= 0.84
	}
	qFace := mustFace(fs.displayBold, qSize)
	defer qFace.Close()
	lineH := int(qSize * 1.18)
	asc := faceAscent(qFace)
	maxLines := 6
	if m.isLandscape {
		maxLines = 4
	}
	lines := wrapText(qFace, qText, m.contentW, maxLines)
	for _, ln := range lines {
		if y+lineH > m.bodyBottom-int(m.px(96)) {
			break
		}
		if ln == "" {
			y += lineH / 2
			continue
		}
		drawText(dst, m.contentX, y+asc, ln, qFace, p.text)
		y += lineH
	}

	y += int(m.px(34))
	if y+int(m.px(64)) <= m.bodyBottom {
		fillRect(dst, image.Rect(m.contentX, y, m.contentX+int(m.px(56)), y+3), accent)
		y += int(m.px(22))
		if spec.QuoteAuthor != "" {
			af := mustFace(fs.bodySemiBold, m.px(24))
			defer af.Close()
			drawText(dst, m.contentX, y+faceAscent(af), fitEllipsis(af, spec.QuoteAuthor, m.contentW), af, p.text)
			y += int(m.px(34))
		}
		if spec.QuoteRole != "" && y+int(m.px(24)) <= m.bodyBottom {
			rf := mustFace(fs.bodyRegular, m.px(19))
			defer rf.Close()
			drawText(dst, m.contentX, y+faceAscent(rf), fitEllipsis(rf, spec.QuoteRole, m.contentW), rf, p.muted)
			y += int(m.px(26))
		}
	}
	if len(spec.Highlights) > 0 && y+int(m.px(24))+int(m.px(42)) <= m.bodyBottom {
		y += int(m.px(24))
		y = drawOutlinePills(dst, m.contentX, m.contentW, y, m.bodyBottom, spec.Highlights, p, fs, m)
	}
	return y
}

// drawEventBadgeRow renders a refined editorial eyebrow row combining the
// primary event badge pill with an optional hairline-bordered event date chip
// (or gracefully merging into a single pill when width is tight).
func drawEventBadgeRow(dst *image.RGBA, x, maxW, y int, badge, dateLabel string, p palette, fs fontSet, m layoutMetrics, accent color.RGBA) int {
	bTrim := strings.TrimSpace(badge)
	dTrim := strings.TrimSpace(dateLabel)
	if bTrim == "" && dTrim == "" {
		return y
	}
	if dTrim == "" {
		return drawEyebrowTag(dst, x, y, bTrim, p, fs, m, accent)
	}
	if bTrim == "" || strings.Contains(strings.ToLower(bTrim), strings.ToLower(dTrim)) {
		lbl := bTrim
		if lbl == "" {
			lbl = dTrim
		}
		return drawEyebrowTag(dst, x, y, lbl, p, fs, m, accent)
	}

	tagFace := mustFace(fs.monoSemiBold, m.px(16))
	defer tagFace.Close()
	dateFace := mustFace(fs.monoRegular, m.px(15))
	defer dateFace.Close()

	tracking := m.px(2.0)
	dateTracking := m.px(1.6)
	padX := int(m.px(16))
	tagH := int(m.px(36))
	gap := int(m.px(12))
	dotSize := 6
	dotGap := int(m.px(10))

	bText := upperDE(bTrim)
	dText := upperDE(dTrim)
	bW := measureTrackedText(tagFace, bText, tracking) + 2*padX
	dW := measureTrackedText(dateFace, dText, dateTracking) + 2*padX + dotSize + dotGap

	if bW+gap+dW > maxW {
		return drawEyebrowTag(dst, x, y, bTrim+" · "+dTrim, p, fs, m, accent)
	}

	// Left primary accent-tinted eyebrow tag.
	bRect := image.Rect(x, y, x+bW, y+tagH)
	var bFill color.RGBA
	if p.isLight {
		bFill = mixRGBA(p.surface, accent, 0.12)
	} else {
		bFill = mixRGBA(p.surface, accent, 0.15)
	}
	bInk := EnsureContrast(accent, bFill, 4.5)
	fillRoundedRect(dst, bRect, 7, bFill, 1.0)
	drawTrackedText(dst, bRect.Min.X+padX, centerBaseline(bRect.Min.Y, bRect.Max.Y, tagFace), bText, tagFace, bInk, tracking)

	// Right hairline-bordered event date chip with subtle accent dot.
	dRect := image.Rect(bRect.Max.X+gap, y, bRect.Max.X+gap+dW, y+tagH)
	dFill := p.surfaceRaised
	dBdr := mixRGBA(p.pillBorder, accent, 0.28)
	drawPanel(dst, dRect, 7, dFill, dBdr)
	dotCX := float64(dRect.Min.X+padX) + float64(dotSize)/2.0
	dotCY := float64(dRect.Min.Y+dRect.Max.Y) / 2.0
	fillCircle(dst, dotCX, dotCY, float64(dotSize)/2.0, EnsureContrast(accent, dFill, 3.0))
	dInk := EnsureContrast(p.muted, dFill, 4.5)
	drawTrackedText(dst, dRect.Min.X+padX+dotSize+dotGap, centerBaseline(dRect.Min.Y, dRect.Max.Y, dateFace), dText, dateFace, dInk, dateTracking)

	return bRect.Max.Y
}

// renderEvent renders a clean @zenit.hosting pitch-black editorial luxury card
// for seasonal and live Zenit-Hosting events (Ostern, Weihnachten, Silvester,
// Halloween, Black Friday, game releases, community specials).
func renderEvent(dst *image.RGBA, m layoutMetrics, spec Spec, p palette, fs fontSet, accent color.RGBA) int {
	metricVal := strings.TrimSpace(spec.MetricValue)
	metricLbl := strings.TrimSpace(spec.MetricLabel)
	if metricVal == "" && spec.Price != "" {
		metricVal = strings.TrimSpace(spec.Price)
		if metricLbl == "" {
			metricLbl = strings.TrimSpace(spec.PriceNote)
		}
	}

	specNoBadge := spec
	specNoBadge.Badge = ""

	if m.isLandscape && metricVal != "" {
		boxW := max(290, min(400, int(float64(m.contentW)*0.36)))
		leftW := m.contentW - boxW - int(m.px(40))
		y := m.bodyTop
		if spec.Badge != "" || spec.EventDateLabel != "" {
			y = drawEventBadgeRow(dst, m.contentX, leftW, y, spec.Badge, spec.EventDateLabel, p, fs, m, accent)
			y += int(m.px(24))
		}
		y = drawPosterHeadline(dst, m.contentX, leftW, y, m.bodyBottom, specNoBadge, p, fs, m, accent, 46, 3, 2)
		if spec.PromoCode != "" || spec.ValidUntil != "" {
			y += int(m.px(22))
			y = drawPromoCodeAndValidity(dst, m.contentX, leftW, y, m.bodyBottom, spec, p, fs, m, accent)
		}
		boxH := min(m.bodyBottom-m.bodyTop, int(m.px(260)))
		boxRect := image.Rect(m.contentX+m.contentW-boxW, m.bodyTop, m.contentX+m.contentW, m.bodyTop+boxH)
		drawMetricCalloutBox(dst, boxRect, metricVal, metricLbl, p, fs, m, accent)
		return max(y, boxRect.Max.Y)
	}

	headBase := 62.0
	headMaxLines := 3
	subMaxLines := 2
	if m.isLandscape {
		headBase = 46.0
		headMaxLines = 2
		subMaxLines = 1
	} else if metricVal != "" && (len(spec.Specs) > 0 || len(spec.Highlights) > 0) {
		headBase = 58.0
	}

	y := m.bodyTop
	if spec.Badge != "" || spec.EventDateLabel != "" {
		y = drawEventBadgeRow(dst, m.contentX, m.contentW, y, spec.Badge, spec.EventDateLabel, p, fs, m, accent)
		y += int(m.px(28))
	}
	y = drawPosterHeadline(dst, m.contentX, m.contentW, y, m.bodyBottom, specNoBadge, p, fs, m, accent, headBase, headMaxLines, subMaxLines)

	hasDetails := false
	if metricVal != "" {
		boxH := int(m.px(204))
		if len(spec.Specs) > 0 || len(spec.Highlights) > 0 || spec.PromoCode != "" {
			boxH = int(m.px(184))
		}
		if y+int(m.px(30))+boxH <= m.bodyBottom {
			y += int(m.px(30))
			drawMetricCalloutBox(dst, image.Rect(m.contentX, y, m.contentX+m.contentW, y+boxH), metricVal, metricLbl, p, fs, m, accent)
			y += boxH
			hasDetails = true
		}
	}

	if spec.PromoCode != "" || spec.ValidUntil != "" {
		gap := int(m.px(30))
		if hasDetails {
			gap = int(m.px(24))
		}
		if y+gap+int(m.px(28)) <= m.bodyBottom {
			y += gap
			nextY := drawPromoCodeAndValidity(dst, m.contentX, m.contentW, y, m.bodyBottom, spec, p, fs, m, accent)
			if nextY > y {
				y = nextY
				hasDetails = true
			}
		}
	}

	if len(spec.Specs) > 0 {
		gap := int(m.px(30))
		if hasDetails {
			gap = int(m.px(16))
		}
		if y+gap+int(m.px(58)) <= m.bodyBottom {
			y += gap
			y = drawHairlineSpecRows(dst, m.contentX, m.contentW, y, m.bodyBottom, spec.Specs, p, fs, m, accent)
			hasDetails = true
		}
		if len(spec.Highlights) > 0 && y+int(m.px(24))+int(m.px(42)) <= m.bodyBottom {
			y += int(m.px(24))
			y = drawOutlinePills(dst, m.contentX, m.contentW, y, m.bodyBottom, spec.Highlights, p, fs, m)
		}
	} else if len(spec.Highlights) > 0 {
		if metricVal != "" || spec.PromoCode != "" {
			gap := int(m.px(22))
			if y+gap+int(m.px(42)) <= m.bodyBottom {
				y += gap
				y = drawOutlinePills(dst, m.contentX, m.contentW, y, m.bodyBottom, spec.Highlights, p, fs, m)
				hasDetails = true
			}
		} else {
			gap := int(m.px(34))
			if hasDetails {
				gap = int(m.px(20))
			}
			if y+gap+int(m.px(56)) <= m.bodyBottom {
				y += gap
				y = drawNumberedHairlineRows(dst, m.contentX, m.contentW, y, m.bodyBottom, spec.Highlights, p, fs, m, accent, false)
				hasDetails = true
			}
		}
	}

	if !hasDetails && y+int(m.px(36)) <= m.bodyBottom {
		y += int(m.px(32))
		fillRect(dst, image.Rect(m.contentX, y, m.contentX+int(m.px(56)), y+3), accent)
		y += 3
	}
	return y
}
