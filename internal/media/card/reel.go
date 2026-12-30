package card

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/color"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"golang.org/x/image/font"
)

const (
	reelWidth          = 1080
	reelHeight         = 1920
	reelFPS            = 30
	reelFadeSecs       = 0.45
	maxReelBytes       = 25 << 20 // 25 MiB cap for deterministic 1080x1920 Reels
	maxReelStderrBytes = 16 << 10 // 16 KiB bounded stderr tail for ffmpeg encoders
	reelPadLeft        = 88
	reelPadRight       = 152 // clears Instagram Reels right-rail buttons
	reelContentW       = reelWidth - reelPadLeft - reelPadRight
	reelTopY           = 230  // clears Reels top header & notch
	reelBottomY        = 1520 // clears Reels bottom caption & audio bar
	reelProgressY      = 176
	reelFooterLine     = 1468
)

// boundedStderrBuffer retains at most the last max bytes written to it so a
// noisy ffmpeg process cannot grow memory unboundedly.
type boundedStderrBuffer struct {
	mu  sync.Mutex
	max int
	buf bytes.Buffer
}

func newBoundedStderrBuffer(max int) *boundedStderrBuffer {
	return &boundedStderrBuffer{max: max}
}

func (b *boundedStderrBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.max <= 0 {
		return len(p), nil
	}
	if len(p) >= b.max {
		b.buf.Reset()
		b.buf.Write(p[len(p)-b.max:])
		return len(p), nil
	}
	overflow := b.buf.Len() + len(p) - b.max
	if overflow > 0 {
		tail := append([]byte(nil), b.buf.Bytes()[overflow:]...)
		b.buf.Reset()
		b.buf.Write(tail)
	}
	b.buf.Write(p)
	return len(p), nil
}

func (b *boundedStderrBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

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
		bodyBottom:  captionPillTopY - 24, // stays strictly above 1368..1438 Reels caption bar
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

	accent := resolveSpecAccent(spec, p)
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
// an Instagram Reels-ready MP4 (1080x1920, H.264 yuv420p, 30fps, silent AAC
// 48kHz stereo, +faststart) via ffmpeg.
func RenderReel(ctx context.Context, spec Spec, theme Theme) (ReelResult, error) {
	return RenderReelWithOptions(ctx, spec, theme, ReelOptions{
		Audio: ReelAudioOptions{Mode: ReelAudioSilent},
	})
}

func computeReelSceneFrames(sceneCount, fadeFrames int, targetDurationSecs float64) ([]int, int) {
	durations := []float64{3.0, 3.8, 3.6, 2.6}
	if sceneCount == 3 {
		durations = []float64{3.4, 5.2, 3.0}
	}

	minDur := func(i int) int {
		if i == 0 || i == sceneCount-1 {
			return fadeFrames + 1
		}
		return 2*fadeFrames + 1
	}

	durFrames := make([]int, sceneCount)
	if target, ok := clampTargetReelDuration(targetDurationSecs); ok {
		targetTotalFrames := int(math.Round(target * reelFPS))
		targetSum := targetTotalFrames + (sceneCount-1)*fadeFrames
		baseSum := 0.0
		for _, d := range durations {
			baseSum += d
		}
		sum := 0
		for i, d := range durations {
			f := int(math.Round(float64(targetSum) * (d / baseSum)))
			if f < minDur(i) {
				f = minDur(i)
			}
			durFrames[i] = f
			sum += f
		}
		heroIdx := min(1, sceneCount-1)
		durFrames[heroIdx] += targetSum - sum
		if durFrames[heroIdx] < minDur(heroIdx) {
			deficit := minDur(heroIdx) - durFrames[heroIdx]
			durFrames[heroIdx] = minDur(heroIdx)
			for i := 0; i < sceneCount && deficit > 0; i++ {
				if i == heroIdx {
					continue
				}
				slack := durFrames[i] - minDur(i)
				if slack <= 0 {
					continue
				}
				take := min(slack, deficit)
				durFrames[i] -= take
				deficit -= take
			}
		}
		totalFrames := 0
		for i, f := range durFrames {
			totalFrames += f
			if i > 0 {
				totalFrames -= fadeFrames
			}
		}
		return durFrames, totalFrames
	}

	totalFrames := 0
	for i := range durations {
		durFrames[i] = max(minDur(i), int(math.Round(durations[i]*reelFPS)))
		totalFrames += durFrames[i]
		if i > 0 {
			totalFrames -= fadeFrames
		}
	}
	return durFrames, totalFrames
}

// RenderReelWithOptions encodes the deterministic @zenit.hosting storyboard
// keyframes into an Instagram Reels-ready MP4 with configurable audio mode
// (silent by default, clean ambient pad, or voiceover) and optional target
// duration scaling (10..25s).
func RenderReelWithOptions(ctx context.Context, spec Spec, theme Theme, opts ReelOptions) (ReelResult, error) {
	if err := ctx.Err(); err != nil {
		return ReelResult{}, err
	}
	audioOpts, err := normalizeReelAudioOptions(opts.Audio)
	if err != nil {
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

	fadeFrames := max(1, int(math.Round(reelFadeSecs*reelFPS)))
	durFrames, totalFrames := computeReelSceneFrames(len(scenes), fadeFrames, opts.TargetDurationSecs)
	totalDur := float64(totalFrames) / float64(reelFPS)

	tmpDir, err := os.MkdirTemp("", "zenit-reel-*")
	if err != nil {
		return ReelResult{}, fmt.Errorf("card: create reel temp dir: %w", err)
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()

	audioPath, isVoiceover, err := prepareReelAudio(tmpDir, totalDur, audioOpts)
	if err != nil {
		return ReelResult{}, err
	}
	outPath := filepath.Join(tmpDir, "reel.mp4")

	// Stream raw RGBA frames directly into single-threaded libx264 instead of
	// running ffmpeg xfade over 4 parallel -loop 1 PNG decoders (~1.26 GB RSS ->
	// ~320 MB RSS), keeping app pods well below memory limits without temp PNGs.
	args := reelFFmpegArgsWithAudio(audioPath, outPath, isVoiceover)

	encCtx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	cmd := exec.CommandContext(encCtx, ffmpegPath, args...)
	cmd.WaitDelay = 2 * time.Second
	stderr := newBoundedStderrBuffer(maxReelStderrBytes)
	cmd.Stderr = stderr
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return ReelResult{}, fmt.Errorf("card: ffmpeg stdin pipe: %w", err)
	}
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		return ReelResult{}, fmt.Errorf("card: start ffmpeg reel encoder: %w", err)
	}

	// Ensure ffmpeg is always terminated and reaped on any early return or panic
	// so no zombie processes or blocked goroutines remain.
	waited := false
	defer func() {
		if !waited {
			_ = stdin.Close()
			cancel()
			if cmd.Process != nil {
				_ = cmd.Process.Kill()
			}
			_ = cmd.Wait()
			waited = true
		}
	}()

	theme = theme.withDefaults(DefaultZenitTheme())
	p := resolvePalette(theme)
	accent := resolveSpecAccent(spec, p)
	m := reelLayoutMetrics()

	var captionFonts fontSet
	if len(opts.Captions) > 0 {
		if loaded, ferr := loadFonts(); ferr == nil {
			captionFonts = loaded
		}
	}

	frameBuf := make([]byte, reelWidth*reelHeight*4)
	defer func() {
		frameBuf = nil
		scenes = nil
	}()

	writeBuf := func(pix []byte) error {
		if err := encCtx.Err(); err != nil {
			return err
		}
		_, werr := stdin.Write(pix)
		return werr
	}

	sceneCount := len(scenes)
	frameIdx := 0
	var writeErr error
	for i := 0; i < len(scenes) && writeErr == nil; i++ {
		leadFade := 0
		if i > 0 {
			leadFade = fadeFrames
		}
		trailFade := 0
		if i < len(scenes)-1 {
			trailFade = fadeFrames
		}
		hold := max(1, durFrames[i]-leadFade-trailFade)
		pix := scenes[i].Pix
		for f := 0; f < hold && writeErr == nil; f++ {
			copy(frameBuf, pix)
			frameRGBA := &image.RGBA{Pix: frameBuf, Stride: reelWidth * 4, Rect: image.Rect(0, 0, reelWidth, reelHeight)}
			frac := float64(f+1) / float64(hold)
			drawReelProgressBarSmooth(frameRGBA, m, p, accent, i, len(scenes), frac)
			if len(opts.Captions) > 0 {
				if cue := activeCaptionText(opts.Captions, float64(frameIdx)/float64(reelFPS)); cue != "" {
					drawReelCaptionBar(frameRGBA, m, p, captionFonts, accent, cue)
				}
			}
			writeErr = writeBuf(frameBuf)
			frameIdx++
		}
		if writeErr != nil || i == len(scenes)-1 {
			scenes[i] = nil
			continue
		}
		next := scenes[i+1]
		isOutroFade := i == len(scenes)-2
		for f := 0; f < fadeFrames && writeErr == nil; f++ {
			t := easeInOutCubic(float64(f+1) / float64(fadeFrames+1))
			if isOutroFade {
				blendFrames(frameBuf, pix, next.Pix, t)
			} else {
				slideLeftFrames(frameBuf, pix, next.Pix, reelWidth, reelHeight, t)
			}
			if len(opts.Captions) > 0 {
				if cue := activeCaptionText(opts.Captions, float64(frameIdx)/float64(reelFPS)); cue != "" {
					drawReelCaptionBar(&image.RGBA{Pix: frameBuf, Stride: reelWidth * 4, Rect: image.Rect(0, 0, reelWidth, reelHeight)}, m, p, captionFonts, accent, cue)
				}
			}
			writeErr = writeBuf(frameBuf)
			frameIdx++
		}
		// Release finished scene buffer so Go GC can reclaim ~8.3 MB immediately.
		scenes[i] = nil
	}

	frameBuf = nil
	scenes = nil

	_ = stdin.Close()
	if writeErr != nil && encCtx.Err() != nil {
		cancel()
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
	}

	waitErr := cmd.Wait()
	waited = true
	if ctx.Err() != nil {
		return ReelResult{}, ctx.Err()
	}
	if waitErr != nil {
		msg := truncateRunes(strings.TrimSpace(stderr.String()), 400)
		return ReelResult{}, fmt.Errorf("card: ffmpeg reel encode failed: %w (%s)", waitErr, msg)
	}
	if writeErr != nil {
		return ReelResult{}, fmt.Errorf("card: write reel frame to ffmpeg: %w", writeErr)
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
		DurationMS: int64(math.Round(totalDur * 1000)),
		SceneCount: sceneCount,
		Spec:       spec,
	}, nil
}

func easeInOutCubic(t float64) float64 {
	if t <= 0 {
		return 0
	}
	if t >= 1 {
		return 1
	}
	if t < 0.5 {
		return 4 * t * t * t
	}
	u := -2*t + 2
	return 1 - (u*u*u)/2
}

func slideLeftFrames(dst, from, to []byte, w, h int, t float64) {
	shift := int(math.Round(t * float64(w)))
	if shift <= 0 {
		copy(dst, from)
		return
	}
	if shift >= w {
		copy(dst, to)
		return
	}
	stride := w * 4
	splitBytes := shift * 4
	remBytes := stride - splitBytes
	for y := 0; y < h; y++ {
		off := y * stride
		copy(dst[off:off+remBytes], from[off+splitBytes:off+stride])
		copy(dst[off+remBytes:off+stride], to[off:off+splitBytes])
	}
}

func blendFrames(dst, from, to []byte, t float64) {
	w := uint32(math.Round(t * 256))
	inv := 256 - w
	for i := 0; i < len(dst); i += 4 {
		dst[i] = byte((uint32(from[i])*inv + uint32(to[i])*w) >> 8)
		dst[i+1] = byte((uint32(from[i+1])*inv + uint32(to[i+1])*w) >> 8)
		dst[i+2] = byte((uint32(from[i+2])*inv + uint32(to[i+2])*w) >> 8)
		dst[i+3] = 255
	}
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
	case TemplateEvent:
		if len(spec.Specs) > 0 {
			return len(spec.Specs) > 2 || len(spec.Highlights) > 0
		}
		if spec.MetricValue != "" || spec.Price != "" || spec.PromoCode != "" {
			return len(spec.Highlights) > 0
		}
		return len(spec.Highlights) > 2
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
	drawReelProgressBarSmooth(dst, m, p, accent, activeIdx, total, 1.0)
}

func drawReelProgressBarSmooth(dst *image.RGBA, m layoutMetrics, p palette, accent color.RGBA, activeIdx, total int, activeFrac float64) {
	if total <= 0 {
		return
	}
	if activeFrac < 0 {
		activeFrac = 0
	} else if activeFrac > 1 {
		activeFrac = 1
	}
	gap := 12
	segW := (m.contentW - (total-1)*gap) / total
	barH := 5
	for i := 0; i < total; i++ {
		x0 := m.contentX + i*(segW+gap)
		x1 := x0 + segW
		fillRoundedRect(dst, image.Rect(x0, reelProgressY, x1, reelProgressY+barH), 2, p.hairline, 1.0)
		if i < activeIdx {
			fillRoundedRect(dst, image.Rect(x0, reelProgressY, x1, reelProgressY+barH), 2, accent, 1.0)
		} else if i == activeIdx && activeFrac > 0 {
			fw := max(4, int(math.Round(float64(segW)*activeFrac)))
			fillRoundedRect(dst, image.Rect(x0, reelProgressY, x0+fw, reelProgressY+barH), 2, accent, 1.0)
		}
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

	hasEyebrow := spec.Badge != "" || spec.EventDateLabel != ""
	totalH := (len(mainLines) + len(accLines)) * lineH
	if hasEyebrow {
		totalH += int(m.px(36)) + int(m.px(34))
	}
	if len(subLines) > 0 {
		totalH += int(m.px(28)) + len(subLines)*subLineH
	}

	availH := m.bodyBottom - m.bodyTop
	y := m.bodyTop + max(0, (availH-totalH)/2-24)

	if hasEyebrow {
		if spec.EventDateLabel != "" {
			y = drawEventBadgeRow(dst, m.contentX, m.contentW, y, spec.Badge, spec.EventDateLabel, p, fs, m, accent)
		} else {
			y = drawEyebrowTag(dst, m.contentX, y, spec.Badge, p, fs, m, accent)
		}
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

	case TemplateEvent:
		metricVal := strings.TrimSpace(spec.MetricValue)
		metricLbl := strings.TrimSpace(spec.MetricLabel)
		if metricVal == "" && spec.Price != "" {
			metricVal = strings.TrimSpace(spec.Price)
			if metricLbl == "" {
				metricLbl = strings.TrimSpace(spec.PriceNote)
			}
		}
		label := "Highlights"
		if spec.EventDateLabel != "" {
			label = spec.EventDateLabel
		} else if metricVal != "" || spec.PromoCode != "" {
			label = "Aktion"
		}
		y = drawReelSectionLabel(dst, m.contentX, y, label, p, fs, m, accent)
		if metricVal != "" {
			boxH := int(m.px(240))
			drawMetricCalloutBox(dst, image.Rect(m.contentX, y, m.contentX+m.contentW, y+boxH), metricVal, metricLbl, p, fs, m, accent)
			y += boxH + int(m.px(32))
		}
		y = drawPromoCodeAndValidity(dst, m.contentX, m.contentW, y, m.bodyBottom, spec, p, fs, m, accent)
		if len(spec.Specs) > 0 {
			end := min(2, len(spec.Specs))
			y = drawHairlineSpecRows(dst, m.contentX, m.contentW, y, m.bodyBottom, spec.Specs[:end], p, fs, m, accent)
		} else if metricVal == "" && spec.PromoCode == "" && len(spec.Highlights) > 0 {
			end := min(2, len(spec.Highlights))
			y = drawNumberedHairlineRows(dst, m.contentX, m.contentW, y, m.bodyBottom, spec.Highlights[:end], p, fs, m, accent, true)
		} else if metricVal == "" && spec.PromoCode == "" && spec.Subline != "" {
			sf := mustFace(fs.bodyRegular, m.px(28))
			defer sf.Close()
			lineH := int(m.px(28) * 1.44)
			asc := faceAscent(sf)
			for _, ln := range wrapText(sf, spec.Subline, m.contentW, 4) {
				if y+lineH > m.bodyBottom {
					break
				}
				drawText(dst, m.contentX, y+asc, ln, sf, p.text)
				y += lineH
			}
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
			y = drawNumberedHairlineRowsFrom(dst, m.contentX, m.contentW, y, m.bodyBottom, spec.Highlights[2:], p, fs, m, accent, true, 3)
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

	case TemplateEvent:
		hasHeroMetric := spec.MetricValue != "" || spec.Price != "" || spec.PromoCode != ""
		switch {
		case len(spec.Specs) > 2:
			y = drawReelSectionLabel(dst, m.contentX, y, "Im Detail", p, fs, m, accent)
			y = drawHairlineSpecRows(dst, m.contentX, m.contentW, y, m.bodyBottom, spec.Specs[2:], p, fs, m, accent)
			if len(spec.Highlights) > 0 {
				y += int(m.px(36))
				y = drawOutlinePills(dst, m.contentX, m.contentW, y, m.bodyBottom, spec.Highlights, p, fs, m)
			}
		case (len(spec.Specs) > 0 || hasHeroMetric) && len(spec.Highlights) > 0:
			y = drawReelSectionLabel(dst, m.contentX, y, "Highlights", p, fs, m, accent)
			allShort := true
			for _, h := range spec.Highlights {
				if len([]rune(h)) > 32 {
					allShort = false
					break
				}
			}
			if allShort {
				y = drawOutlinePills(dst, m.contentX, m.contentW, y, m.bodyBottom, spec.Highlights, p, fs, m)
			} else {
				y = drawNumberedHairlineRows(dst, m.contentX, m.contentW, y, m.bodyBottom, spec.Highlights, p, fs, m, accent, false)
			}
		case len(spec.Highlights) > 2:
			y = drawReelSectionLabel(dst, m.contentX, y, "Weitere Highlights", p, fs, m, accent)
			y = drawNumberedHairlineRowsFrom(dst, m.contentX, m.contentW, y, m.bodyBottom, spec.Highlights[2:], p, fs, m, accent, true, 3)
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
				y = drawNumberedHairlineRowsFrom(dst, m.contentX, m.contentW, y, m.bodyBottom, spec.Highlights[2:], p, fs, m, accent, true, 3)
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

	if spec.Template == TemplateEvent && spec.EventDateLabel != "" && spec.PromoCode == "" {
		dateFace := mustFace(fs.monoRegular, m.px(16))
		defer dateFace.Close()
		dateText := upperDE(spec.EventDateLabel)
		dateTracking := m.px(2.4)
		dw := measureTrackedText(dateFace, dateText, dateTracking)
		if dw <= m.contentW {
			drawTrackedText(dst, cx-dw/2, cy-174, dateText, dateFace, p.subtle, dateTracking)
		}
	}

	brandFace := mustFace(fs.monoSemiBold, m.px(32))
	defer brandFace.Close()
	tracking := m.px(4.0)
	brandRaw := upperDE(StripEmojis(theme.BrandName))
	if brandRaw == "" || brandRaw == "ZENIT HOSTING" {
		brandRaw = "ZENIT-HOSTING"
	}
	if measureTrackedText(brandFace, brandRaw, tracking) > m.contentW {
		brandRaw = fitEllipsis(brandFace, brandRaw, m.contentW)
	}
	totalBW := measureTrackedText(brandFace, brandRaw, tracking)
	bx := cx - totalBW/2
	by := cy - 120
	if idx := strings.IndexByte(brandRaw, '-'); idx > 0 && idx < len(brandRaw)-1 {
		left := brandRaw[:idx]
		right := brandRaw[idx+1:]
		w1 := drawTrackedText(dst, bx, by, left, brandFace, p.text, tracking)
		w2 := drawTrackedText(dst, bx+w1+int(tracking+0.5), by, "-", brandFace, accent, tracking)
		drawTrackedText(dst, bx+w1+w2+int(tracking*2+0.5), by, right, brandFace, p.text, tracking)
	} else {
		drawTrackedText(dst, bx, by, brandRaw, brandFace, p.text, tracking)
	}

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
	cta = fitEllipsis(ctaFace, cta, m.contentW)
	drawTextCentered(dst, cx, cy+84, cta, ctaFace, p.muted)

	if spec.Template == TemplateEvent && spec.PromoCode != "" {
		codeFace := mustFace(fs.monoSemiBold, m.px(20))
		defer codeFace.Close()
		codeText := fitEllipsis(codeFace, "CODE: "+strings.ToUpper(strings.TrimSpace(spec.PromoCode)), m.contentW-48)
		cw := measureText(codeFace, codeText)
		pillW := min(m.contentW, cw+44)
		pillH := int(m.px(48))
		pillY0 := cy + 126
		if pillY0+pillH <= m.bodyBottom {
			pillRect := image.Rect(cx-pillW/2, pillY0, cx+pillW/2, pillY0+pillH)
			pillFill := mixRGBA(p.surface, accent, 0.12)
			pillBdr := mixRGBA(p.surface, accent, 0.42)
			drawPanel(dst, pillRect, 10, pillFill, pillBdr)
			codeInk := EnsureContrast(accent, pillFill, 4.5)
			drawTextCentered(dst, cx, centerBaseline(pillRect.Min.Y, pillRect.Max.Y, codeFace), codeText, codeFace, codeInk)
		}
	}
}
