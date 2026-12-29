package card

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"golang.org/x/image/font"
)

const (
	reelWidth      = 1080
	reelHeight     = 1920
	reelFPS        = 30
	reelFadeSecs   = 0.45
	maxReelBytes   = 25 << 20 // 25 MiB cap for deterministic 1080x1920 Reels
	reelPadLeft    = 88
	reelPadRight   = 152 // clears Instagram Reels right-rail buttons
	reelContentW   = reelWidth - reelPadLeft - reelPadRight
	reelTopY       = 230  // clears Reels top header & notch
	reelBottomY    = 1520 // clears Reels bottom caption & audio bar
	reelProgressY  = 176
	reelFooterLine = 1468
)

// ReelResult holds the encoded Instagram Reel MP4 bytes and metadata.
type ReelResult struct {
	Data       []byte
	MIMEType   string
	Width      int
	Height     int
	DurationMS int64
	SceneCount int
	Spec       Spec
}

func reelLayoutMetrics() layoutMetrics {
	return layoutMetrics{
		w:           reelWidth,
		h:           reelHeight,
		aspect:      "9:16",
		isTall:      true,
		padX:        reelPadLeft,
		padY:        reelTopY,
		contentX:    reelPadLeft,
		contentW:    reelContentW,
		headerTop:   reelTopY,
		headerH:     44,
		bodyTop:     reelTopY + 44 + 62,
		bodyBottom:  reelFooterLine - 38,
		footerY:     reelFooterLine,
		footerBot:   reelBottomY,
		scaleFactor: 1.06,
	}
}

// RenderReelScenes generates 3 or 4 crisp 1080x1920 @zenit.hosting storyboard
// keyframes inside Instagram Reels UI safe zones (left=88, right=152,
// top=230, bottom=1520).
func RenderReelScenes(spec Spec, theme Theme) ([]*image.RGBA, error) {
	fs, err := loadFonts()
	if err != nil {
		return nil, err
	}
	spec.AspectRatio = "9:16"
	spec.Normalize(TemplateSpotlight)
	theme = theme.withDefaults(DefaultZenitTheme())
	p := resolvePalette(theme)

	accent := p.accentText
	if spec.Template == TemplateStatus {
		accent = EnsureContrast(statusAccentColor(spec.StatusKind, p), p.surface, 4.5)
	}
	m := reelLayoutMetrics()

	hasScene3 := reelHasDetailsScene(spec)
	totalScenes := 3
	if hasScene3 {
		totalScenes = 4
	}

	scenes := make([]*image.RGBA, 0, totalScenes)

	// Scene 1: Hook
	s1 := newReelCanvas(p, accent, spec.BackgroundImage)
	drawReelChrome(s1, m, spec, theme, p, fs, accent, 0, totalScenes)
	drawReelHookScene(s1, m, spec, p, fs, accent)
	scenes = append(scenes, s1)

	// Scene 2: Hero / Core facts (vertically centered via two-pass measure)
	s2 := newReelCanvas(p, accent, spec.BackgroundImage)
	drawReelChrome(s2, m, spec, theme, p, fs, accent, 1, totalScenes)
	drawReelCenteredBody(s2, m, func(dst *image.RGBA, startY int) int {
		return drawReelHeroScene(dst, m, startY, spec, p, fs, accent)
	})
	scenes = append(scenes, s2)

	// Scene 3: Remaining details & feature pills (when present, vertically centered)
	if hasScene3 {
		s3 := newReelCanvas(p, accent, spec.BackgroundImage)
		drawReelChrome(s3, m, spec, theme, p, fs, accent, 2, totalScenes)
		drawReelCenteredBody(s3, m, func(dst *image.RGBA, startY int) int {
			return drawReelDetailsScene(dst, m, startY, spec, p, fs, accent)
		})
		scenes = append(scenes, s3)
	}

	// Final Scene: Outro CTA
	outro := newReelCanvas(p, accent, spec.BackgroundImage)
	drawReelProgressBar(outro, m, p, accent, totalScenes-1, totalScenes)
	drawReelOutroScene(outro, m, spec, theme, p, fs, accent)
	scenes = append(scenes, outro)

	return scenes, nil
}

// RenderReel encodes the deterministic @zenit.hosting storyboard keyframes into
// an Instagram Reels-ready MP4 (1080x1920, H.264 yuv420p, 30fps, AAC 48kHz
// stereo, +faststart) via ffmpeg.
func RenderReel(ctx context.Context, spec Spec, theme Theme) (ReelResult, error) {
	if err := ctx.Err(); err != nil {
		return ReelResult{}, err
	}
	ffmpegPath, err := exec.LookPath("ffmpeg")
	if err != nil {
		return ReelResult{}, fmt.Errorf("card: ffmpeg not found for reel encoding: %w", err)
	}

	spec.AspectRatio = "9:16"
	spec.Normalize(TemplateSpotlight)

	scenes, err := RenderReelScenes(spec, theme)
	if err != nil {
		return ReelResult{}, err
	}

	durations := []float64{2.6, 3.0, 2.8, 2.2}
	if len(scenes) == 3 {
		durations = []float64{2.8, 3.6, 2.4}
	}

	tmpDir, err := os.MkdirTemp("", "zenit-reel-*")
	if err != nil {
		return ReelResult{}, fmt.Errorf("card: create reel temp dir: %w", err)
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()

	args := make([]string, 0, 48)
	args = append(args, "-y", "-hide_banner", "-loglevel", "error")

	enc := png.Encoder{CompressionLevel: png.BestSpeed}
	for i, img := range scenes {
		path := filepath.Join(tmpDir, fmt.Sprintf("scene_%d.png", i))
		f, err := os.Create(path)
		if err != nil {
			return ReelResult{}, fmt.Errorf("card: create scene png: %w", err)
		}
		if err := enc.Encode(f, img); err != nil {
			_ = f.Close()
			return ReelResult{}, fmt.Errorf("card: encode scene png: %w", err)
		}
		if err := f.Close(); err != nil {
			return ReelResult{}, fmt.Errorf("card: close scene png: %w", err)
		}
		args = append(args,
			"-loop", "1",
			"-t", strconv.FormatFloat(durations[i], 'f', 2, 64),
			"-framerate", strconv.Itoa(reelFPS),
			"-i", path,
		)
	}

	// Calculate xfade timeline offsets and total duration.
	totalDur := durations[0]
	var filterParts []string
	for i := range scenes {
		filterParts = append(filterParts, fmt.Sprintf("[%d:v]format=yuv420p,setsar=1[v%d]", i, i))
	}
	prev := "v0"
	for i := 1; i < len(scenes); i++ {
		offset := totalDur - reelFadeSecs
		outLabel := fmt.Sprintf("x%d", i)
		trans := "smoothleft"
		if i == len(scenes)-1 {
			trans = "fade"
		}
		filterParts = append(filterParts, fmt.Sprintf("[%s][v%d]xfade=transition=%s:duration=%.2f:offset=%.2f[%s]", prev, i, trans, reelFadeSecs, offset, outLabel))
		prev = outLabel
		totalDur = offset + durations[i]
	}

	// Subtle dark-tech ambient pulse audio bed so Instagram Graph API always receives
	// a valid 48kHz stereo AAC audio stream without external asset dependencies.
	audioExpr := `0.014*sin(2*PI*110*t)*exp(-0.22*mod(t\,2.5))+0.007*sin(2*PI*165*t)*exp(-0.25*mod(t\,2.5))`
	args = append(args,
		"-f", "lavfi",
		"-i", fmt.Sprintf("aevalsrc=%s:s=48000:d=%.2f", audioExpr, totalDur),
	)
	audioIdx := len(scenes)
	fadeOutStart := max(0.5, totalDur-0.6)
	filterParts = append(filterParts, fmt.Sprintf("[%d:a]afade=t=in:d=0.4,afade=t=out:st=%.2f:d=0.6[aout]", audioIdx, fadeOutStart))

	outPath := filepath.Join(tmpDir, "reel.mp4")
	args = append(args,
		"-filter_complex", strings.Join(filterParts, ";"),
		"-map", "["+prev+"]",
		"-map", "[aout]",
		"-c:v", "libx264",
		"-preset", "veryfast",
		"-crf", "22",
		"-profile:v", "high",
		"-level", "4.0",
		"-pix_fmt", "yuv420p",
		"-r", strconv.Itoa(reelFPS),
		"-c:a", "aac",
		"-b:a", "128k",
		"-ar", "48000",
		"-ac", "2",
		"-movflags", "+faststart",
		"-shortest",
		outPath,
	)

	encCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(encCtx, ffmpegPath, args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if len(msg) > 400 {
			msg = msg[:400]
		}
		return ReelResult{}, fmt.Errorf("card: ffmpeg reel encode failed: %w (%s)", err, msg)
	}

	f, err := os.Open(outPath)
	if err != nil {
		return ReelResult{}, fmt.Errorf("card: open reel mp4: %w", err)
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxReelBytes+1))
	if err != nil {
		return ReelResult{}, fmt.Errorf("card: read reel mp4: %w", err)
	}
	if len(data) == 0 || len(data) > maxReelBytes {
		return ReelResult{}, fmt.Errorf("card: reel mp4 size %d out of range", len(data))
	}

	return ReelResult{
		Data:       data,
		MIMEType:   "video/mp4",
		Width:      reelWidth,
		Height:     reelHeight,
		DurationMS: int64(totalDur * 1000),
		SceneCount: len(scenes),
		Spec:       spec,
	}, nil
}

func reelHasDetailsScene(spec Spec) bool {
	switch spec.Template {
	case TemplateHardware:
		return len(spec.Specs) > 3 || len(spec.Highlights) > 0
	case TemplateTip:
		return len(spec.Highlights) > 2 || len(spec.Specs) > 0
	case TemplateChangelog:
		return len(spec.Entries) > 3 || len(spec.Highlights) > 0
	case TemplatePricing, TemplateDiscount:
		return len(spec.Specs) > 2 || len(spec.Highlights) > 0
	case TemplateQuote:
		return len(spec.Highlights) > 0
	default:
		return len(spec.Specs) > 3 || (len(spec.Specs) > 0 && len(spec.Highlights) > 0) || len(spec.Highlights) > 2
	}
}

func newReelCanvas(p palette, accent color.RGBA, bgImg image.Image) *image.RGBA {
	c := image.NewRGBA(image.Rect(0, 0, reelWidth, reelHeight))
	drawCanvasBackground(c, p, accent, bgImg, true)
	return c
}

func drawReelProgressBar(dst *image.RGBA, m layoutMetrics, p palette, accent color.RGBA, activeIdx, total int) {
	if total <= 0 {
		return
	}
	gap := 12
	segW := (m.contentW - (total-1)*gap) / total
	barH := 5
	for i := 0; i < total; i++ {
		x0 := m.contentX + i*(segW+gap)
		x1 := x0 + segW
		col := p.hairline
		if i <= activeIdx {
			col = accent
		}
		fillRoundedRect(dst, image.Rect(x0, reelProgressY, x1, reelProgressY+barH), 2, col, 1.0)
	}
}

func drawReelChrome(dst *image.RGBA, m layoutMetrics, spec Spec, theme Theme, p palette, fs fontSet, accent color.RGBA, activeIdx, total int) {
	drawReelProgressBar(dst, m, p, accent, activeIdx, total)
	drawHeader(dst, m, spec, theme, p, fs, accent)
	drawFooter(dst, m, spec, theme, p, fs)
}

func drawReelHookScene(dst *image.RGBA, m layoutMetrics, spec Spec, p palette, fs fontSet, accent color.RGBA) {
	// Measure height to vertically center the hook cleanly inside safe zone.
	mainText, accentText := splitHeadlineAccent(spec.Headline, spec.HeadlineAccent)
	headSize := m.px(66)
	if len([]rune(mainText))+len([]rune(accentText)) > 36 {
		headSize *= 0.88
	}
	headFace := mustFace(fs.displayBold, headSize)
	defer headFace.Close()
	lineH := int(headSize * 1.10)

	mainLines := wrapText(headFace, mainText, m.contentW, 3)
	var accLines []string
	if accentText != "" {
		accLines = wrapText(headFace, accentText, m.contentW, 2)
	}

	subFace := mustFace(fs.bodyRegular, m.px(26))
	defer subFace.Close()
	subLineH := int(m.px(26) * 1.44)
	var subLines []string
	if spec.Subline != "" {
		subLines = wrapText(subFace, spec.Subline, m.contentW, 3)
	}

	totalH := (len(mainLines) + len(accLines)) * lineH
	if spec.Badge != "" {
		totalH += int(m.px(36)) + int(m.px(34))
	}
	if len(subLines) > 0 {
		totalH += int(m.px(28)) + len(subLines)*subLineH
	}

	availH := m.bodyBottom - m.bodyTop
	y := m.bodyTop + max(0, (availH-totalH)/2-24)

	if spec.Badge != "" {
		y = drawEyebrowTag(dst, m.contentX, y, spec.Badge, p, fs, m, accent)
		y += int(m.px(34))
	}
	asc := faceAscent(headFace)
	for _, ln := range mainLines {
		drawText(dst, m.contentX, y+asc, ln, headFace, p.text)
		y += lineH
	}
	accInk := EnsureContrast(accent, p.surface, 4.5)
	for _, ln := range accLines {
		drawText(dst, m.contentX, y+asc, ln, headFace, accInk)
		y += lineH
	}
	if len(subLines) > 0 {
		y += int(m.px(28))
		sAsc := faceAscent(subFace)
		for _, ln := range subLines {
			drawText(dst, m.contentX, y+sAsc, ln, subFace, p.muted)
			y += subLineH
		}
	}
}

func drawReelSectionLabel(dst *image.RGBA, x, y int, label string, p palette, fs fontSet, m layoutMetrics, accent color.RGBA) int {
	return drawEyebrowTag(dst, x, y, label, p, fs, m, accent) + int(m.px(34))
}

func drawReelCenteredBody(dst *image.RGBA, m layoutMetrics, drawFn func(target *image.RGBA, startY int) int) {
	scratch := image.NewRGBA(dst.Bounds())
	endY := drawFn(scratch, m.bodyTop)
	bodyH := endY - m.bodyTop
	availH := m.bodyBottom - m.bodyTop
	startY := m.bodyTop
	if bodyH > 0 && availH > bodyH+24 {
		startY = m.bodyTop + int(float64(availH-bodyH)*0.46)
	}
	drawFn(dst, startY)
}

func drawReelHeroScene(dst *image.RGBA, m layoutMetrics, y int, spec Spec, p palette, fs fontSet, accent color.RGBA) int {
	switch spec.Template {
	case TemplatePricing:
		y = drawReelSectionLabel(dst, m.contentX, y, "Überblick", p, fs, m, accent)
		price := spec.Price
		if price == "" {
			price = spec.MetricValue
		}
		if price != "" {
			y = drawReelHeroPrice(dst, m, price, spec.PricePrefix, spec.PriceUnit, spec.PriceNote, y, p, fs, accent)
			y += int(m.px(42))
		}
		if len(spec.Specs) > 0 {
			end := min(2, len(spec.Specs))
			y = drawHairlineSpecRows(dst, m.contentX, m.contentW, y, m.bodyBottom, spec.Specs[:end], p, fs, m, accent)
		} else if len(spec.Highlights) > 0 {
			y = drawOutlinePills(dst, m.contentX, m.contentW, y, m.bodyBottom, spec.Highlights, p, fs, m)
		}

	case TemplateDiscount:
		y = drawReelSectionLabel(dst, m.contentX, y, "Vorteil", p, fs, m, accent)
		metricVal := spec.MetricValue
		if metricVal == "" {
			metricVal = spec.Price
		}
		if metricVal != "" {
			boxH := int(m.px(260))
			drawMetricCalloutBox(dst, image.Rect(m.contentX, y, m.contentX+m.contentW, y+boxH), metricVal, spec.MetricLabel, p, fs, m, accent)
			y += boxH + int(m.px(38))
		}
		y = drawPromoCodeAndValidity(dst, m.contentX, m.contentW, y, m.bodyBottom, spec, p, fs, m, accent)
		if len(spec.Specs) > 0 {
			end := min(2, len(spec.Specs))
			y = drawHairlineSpecRows(dst, m.contentX, m.contentW, y, m.bodyBottom, spec.Specs[:end], p, fs, m, accent)
		}

	case TemplateHardware:
		y = drawReelSectionLabel(dst, m.contentX, y, "Eckdaten", p, fs, m, accent)
		end := min(3, len(spec.Specs))
		if end > 0 {
			y = drawReelStackedTiles(dst, m, y, spec.Specs[:end], p, fs, accent)
		}

	case TemplateTip:
		y = drawReelSectionLabel(dst, m.contentX, y, "Schritte", p, fs, m, accent)
		end := min(2, len(spec.Highlights))
		if end > 0 {
			y = drawNumberedHairlineRows(dst, m.contentX, m.contentW, y, m.bodyBottom, spec.Highlights[:end], p, fs, m, accent, true)
		}

	case TemplateChangelog:
		y = drawReelSectionLabel(dst, m.contentX, y, "Änderungen", p, fs, m, accent)
		end := min(3, len(spec.Entries))
		if end > 0 {
			sub := spec
			sub.Entries = spec.Entries[:end]
			y = drawReelChangelogRows(dst, m, y, sub.Entries, p, fs)
		}

	case TemplateQuote:
		qMarkFace := mustFace(fs.displayBold, m.px(110))
		defer qMarkFace.Close()
		drawText(dst, m.contentX, y+int(m.px(54)), "„", qMarkFace, accent)
		y += int(m.px(90))
		qText := spec.QuoteText
		if qText == "" {
			qText = spec.Headline
		}
		qFace := mustFace(fs.displayBold, m.px(46))
		defer qFace.Close()
		lineH := int(m.px(46) * 1.22)
		asc := faceAscent(qFace)
		for _, ln := range wrapText(qFace, qText, m.contentW, 6) {
			drawText(dst, m.contentX, y+asc, ln, qFace, p.text)
			y += lineH
		}
		y += int(m.px(34))
		fillRect(dst, image.Rect(m.contentX, y, m.contentX+60, y+3), accent)
		y += int(m.px(24))
		if spec.QuoteAuthor != "" {
			af := mustFace(fs.bodySemiBold, m.px(26))
			defer af.Close()
			drawText(dst, m.contentX, y+faceAscent(af), spec.QuoteAuthor, af, p.text)
			y += int(m.px(36))
		}
		if spec.QuoteRole != "" {
			rf := mustFace(fs.bodyRegular, m.px(20))
			defer rf.Close()
			drawText(dst, m.contentX, y+faceAscent(rf), spec.QuoteRole, rf, p.muted)
			y += int(m.px(28))
		}

	default: // spotlight / status
		y = drawReelSectionLabel(dst, m.contentX, y, "Details", p, fs, m, accent)
		if len(spec.Specs) > 0 {
			end := min(3, len(spec.Specs))
			y = drawHairlineSpecRows(dst, m.contentX, m.contentW, y, m.bodyBottom, spec.Specs[:end], p, fs, m, accent)
		} else if len(spec.Highlights) > 0 {
			end := min(2, len(spec.Highlights))
			y = drawNumberedHairlineRows(dst, m.contentX, m.contentW, y, m.bodyBottom, spec.Highlights[:end], p, fs, m, accent, true)
		}
	}
	return y
}

func drawReelDetailsScene(dst *image.RGBA, m layoutMetrics, y int, spec Spec, p palette, fs fontSet, accent color.RGBA) int {
	switch spec.Template {
	case TemplateHardware:
		y = drawReelSectionLabel(dst, m.contentX, y, "Weitere Fakten", p, fs, m, accent)
		if len(spec.Specs) > 3 {
			y = drawReelStackedTiles(dst, m, y, spec.Specs[3:], p, fs, accent)
			y += int(m.px(28))
		}
		if len(spec.Highlights) > 0 {
			y = drawOutlinePills(dst, m.contentX, m.contentW, y, m.bodyBottom, spec.Highlights, p, fs, m)
		}

	case TemplateTip:
		y = drawReelSectionLabel(dst, m.contentX, y, "Nächste Schritte", p, fs, m, accent)
		if len(spec.Highlights) > 2 {
			y = drawNumberedHairlineRows(dst, m.contentX, m.contentW, y, m.bodyBottom, spec.Highlights[2:], p, fs, m, accent, true)
			y += int(m.px(32))
		}
		if len(spec.Specs) > 0 {
			y = drawHairlineSpecRows(dst, m.contentX, m.contentW, y, m.bodyBottom, spec.Specs, p, fs, m, accent)
		}

	case TemplateChangelog:
		y = drawReelSectionLabel(dst, m.contentX, y, "Außerdem", p, fs, m, accent)
		if len(spec.Entries) > 3 {
			y = drawReelChangelogRows(dst, m, y, spec.Entries[3:], p, fs)
			y += int(m.px(28))
		}
		if len(spec.Highlights) > 0 {
			y = drawOutlinePills(dst, m.contentX, m.contentW, y, m.bodyBottom, spec.Highlights, p, fs, m)
		}

	case TemplatePricing, TemplateDiscount:
		y = drawReelSectionLabel(dst, m.contentX, y, "Im Detail", p, fs, m, accent)
		if len(spec.Specs) > 2 {
			y = drawHairlineSpecRows(dst, m.contentX, m.contentW, y, m.bodyBottom, spec.Specs[2:], p, fs, m, accent)
			y += int(m.px(38))
		}
		if len(spec.Highlights) > 0 {
			y = drawOutlinePills(dst, m.contentX, m.contentW, y, m.bodyBottom, spec.Highlights, p, fs, m)
		}

	case TemplateQuote:
		y = drawReelSectionLabel(dst, m.contentX, y, "Eckdaten", p, fs, m, accent)
		if len(spec.Highlights) > 0 {
			y = drawNumberedHairlineRows(dst, m.contentX, m.contentW, y, m.bodyBottom, spec.Highlights, p, fs, m, accent, false)
		}

	default:
		y = drawReelSectionLabel(dst, m.contentX, y, "Außerdem", p, fs, m, accent)
		if len(spec.Specs) > 3 {
			y = drawHairlineSpecRows(dst, m.contentX, m.contentW, y, m.bodyBottom, spec.Specs[3:], p, fs, m, accent)
			y += int(m.px(30))
		}
		if len(spec.Highlights) > 0 {
			if len(spec.Specs) > 0 {
				y = drawOutlinePills(dst, m.contentX, m.contentW, y, m.bodyBottom, spec.Highlights, p, fs, m)
			} else if len(spec.Highlights) > 2 {
				y = drawNumberedHairlineRows(dst, m.contentX, m.contentW, y, m.bodyBottom, spec.Highlights[2:], p, fs, m, accent, true)
			}
		}
	}
	return y
}

func drawReelHeroPrice(dst *image.RGBA, m layoutMetrics, price, prefix, unit, note string, y int, p palette, fs fontSet, accent color.RGBA) int {
	prefFace := mustFace(fs.bodyRegular, m.px(28))
	defer prefFace.Close()
	unitFace := mustFace(fs.bodyRegular, m.px(28))
	defer unitFace.Close()
	prefW := 0
	if prefix != "" {
		prefW = measureText(prefFace, prefix) + 14
	}
	unitW := 0
	if unit != "" {
		unitW = measureText(unitFace, unit) + 16
	}
	priceFace := fitFace(func(sz float64) font.Face {
		return mustFace(fs.displayBold, sz)
	}, price, max(120, m.contentW-prefW-unitW), m.px(110), m.px(44), 4)
	defer priceFace.Close()

	baseY := y + faceAscent(priceFace)
	curX := m.contentX
	if prefix != "" {
		drawText(dst, curX, baseY, prefix, prefFace, p.muted)
		curX += prefW
	}
	drawText(dst, curX, baseY, price, priceFace, accent)
	curX += measureText(priceFace, price)
	if unit != "" {
		drawText(dst, curX+16, baseY, unit, unitFace, p.muted)
	}
	y += faceAscent(priceFace) + faceDescent(priceFace) + int(m.px(22))
	if note != "" {
		nf := mustFace(fs.bodyRegular, m.px(22))
		defer nf.Close()
		for _, ln := range wrapText(nf, note, m.contentW, 2) {
			drawText(dst, m.contentX, y+faceAscent(nf), ln, nf, p.muted)
			y += int(m.px(32))
		}
	}
	return y
}

func drawReelStackedTiles(dst *image.RGBA, m layoutMetrics, y int, items []SpecItem, p palette, fs fontSet, accent color.RGBA) int {
	gap := 24
	tileH := 190
	pad := 34
	lblFace := mustFace(fs.bodyRegular, m.px(19))
	defer lblFace.Close()
	subFace := mustFace(fs.bodyRegular, m.px(19))
	defer subFace.Close()

	for _, it := range items {
		if y+tileH > m.bodyBottom {
			break
		}
		rect := image.Rect(m.contentX, y, m.contentX+m.contentW, y+tileH)
		fill, bdr := p.surfaceRaised, p.border
		if it.Featured {
			fill, bdr = p.featuredFill, p.featuredBdr
		}
		drawPanel(dst, rect, 16, fill, bdr)

		valFace := fitFace(func(sz float64) font.Face {
			return mustFace(fs.displayBold, sz)
		}, it.Value, m.contentW-2*pad, m.px(44), m.px(26), 2)
		valAsc := faceAscent(valFace)
		valH := valAsc + faceDescent(valFace)

		secondText := it.Subtext
		secondFace := subFace
		if secondText == "" {
			secondText = it.Label
			secondFace = lblFace
		}
		secH := faceAscent(secondFace) + faceDescent(secondFace)
		blockH := valH + 12 + secH
		startY := rect.Min.Y + (tileH-blockH)/2
		drawText(dst, rect.Min.X+pad, startY+valAsc, fitEllipsis(valFace, it.Value, m.contentW-2*pad), valFace, p.text)
		drawText(dst, rect.Min.X+pad, startY+valH+12+faceAscent(secondFace), fitEllipsis(secondFace, secondText, m.contentW-2*pad), secondFace, p.muted)
		_ = valFace.Close()
		y += tileH + gap
	}
	return y
}

func drawReelChangelogRows(dst *image.RGBA, m layoutMetrics, y int, entries []ChangelogEntry, p palette, fs fontSet) int {
	catFace := mustFace(fs.monoSemiBold, m.px(15))
	defer catFace.Close()
	txtFace := mustFace(fs.bodyRegular, m.px(24))
	defer txtFace.Close()
	lineH := int(m.px(24) * 1.38)
	rowPadY := 28
	pillH := 34
	catColW := 160

	for i, e := range entries {
		lines := wrapText(txtFace, e.Text, m.contentW-catColW-24, 3)
		if len(lines) == 0 {
			continue
		}
		rowH := max(pillH, len(lines)*lineH) + 2*rowPadY
		if y+rowH > m.bodyBottom {
			break
		}
		if i == 0 {
			drawHairline(dst, m.contentX, m.contentX+m.contentW, y, p.hairline)
		}
		catColor := categoryAccentColor(e.Category, p)
		pillBg := mixRGBA(p.surface, catColor, 0.16)
		pillInk := EnsureContrast(mixRGBA(catColor, p.text, 0.20), pillBg, 4.8)
		pillRect := image.Rect(m.contentX, y+rowPadY, m.contentX+catColW, y+rowPadY+pillH)
		fillRoundedRect(dst, pillRect, 6, pillBg, 1.0)
		drawTextCentered(dst, (pillRect.Min.X+pillRect.Max.X)/2, centerBaseline(pillRect.Min.Y, pillRect.Max.Y, catFace), e.Category, catFace, pillInk)

		tx := m.contentX + catColW + 24
		ty := y + rowPadY
		asc := faceAscent(txtFace)
		for _, ln := range lines {
			drawText(dst, tx, ty+asc, ln, txtFace, p.text)
			ty += lineH
		}
		y += rowH
		drawHairline(dst, m.contentX, m.contentX+m.contentW, y, p.hairline)
	}
	return y
}

func drawReelOutroScene(dst *image.RGBA, m layoutMetrics, spec Spec, theme Theme, p palette, fs fontSet, accent color.RGBA) {
	cx := m.contentX + m.contentW/2
	cy := (m.bodyTop + m.bodyBottom) / 2

	brandFace := mustFace(fs.monoSemiBold, m.px(32))
	defer brandFace.Close()
	tracking := m.px(4.0)
	brandRaw := "ZENIT-HOSTING"
	totalBW := measureTrackedText(brandFace, brandRaw, tracking)
	bx := cx - totalBW/2
	by := cy - 120
	w1 := drawTrackedText(dst, bx, by, "ZENIT", brandFace, p.text, tracking)
	w2 := drawTrackedText(dst, bx+w1+int(tracking+0.5), by, "-", brandFace, accent, tracking)
	drawTrackedText(dst, bx+w1+w2+int(tracking*2+0.5), by, "HOSTING", brandFace, p.text, tracking)

	fillRect(dst, image.Rect(cx-44, cy-68, cx+44, cy-64), accent)

	domain := strings.TrimSpace(theme.Domain)
	if domain == "" {
		domain = "zenit-hosting.de"
	}
	domFace := fitFace(func(sz float64) font.Face {
		return mustFace(fs.displayBold, sz)
	}, domain, m.contentW, m.px(62), m.px(34), 2)
	defer domFace.Close()
	drawTextCentered(dst, cx, cy+16, domain, domFace, p.text)

	cta := strings.TrimSpace(spec.CTA)
	if cta == "" {
		cta = "Link in der Bio"
	}
	ctaFace := mustFace(fs.bodyRegular, m.px(26))
	defer ctaFace.Close()
	drawTextCentered(dst, cx, cy+84, cta, ctaFace, p.muted)
}
