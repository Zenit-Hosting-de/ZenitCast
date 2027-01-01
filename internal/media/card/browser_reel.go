package card

import (
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	xdraw "golang.org/x/image/draw"
)

const (
	browserFrameTopY   = 312
	browserFrameBotY   = 1384
	browserTitleBarH   = 48
	browserFrameRadius = 20.0
	browserMaxScreens  = 3
)

// BrowserReelScreen holds one live-captured page image to animate inside a
// branded Instagram Reel browser frame.
type BrowserReelScreen struct {
	Image         *image.RGBA
	DisplayURL    string
	Label         string
	Authenticated bool
}

// RenderBrowserReel encodes a @zenit.hosting 9:16 (1080x1920, 30fps, H.264
// yuv420p + silent AAC 48kHz stereo, +faststart) motion Reel featuring a hook
// card, 1..3 live Chrome walkthrough scenes with smooth cubic-eased vertical
// scroll inside a rounded dark-tech browser frame, and an outro CTA.
func RenderBrowserReel(ctx context.Context, spec Spec, theme Theme, screens []BrowserReelScreen) (ReelResult, error) {
	return RenderBrowserReelWithOptions(ctx, spec, theme, screens, ReelOptions{
		Audio: ReelAudioOptions{Mode: ReelAudioSilent},
	})
}

func computeBrowserReelFrames(screenCount, fadeFrames int, targetDurationSecs float64) (hookFrames int, screenFrames []int, outroFrames int, totalFrames int) {
	totalScenes := screenCount + 2
	// Default durations guaranteed strictly within 10-15s for Instagram Reels:
	//   1 screen:  2.6 + 7.8 + 2.5 - 0.90 = 12.00s
	//   2 screens: 2.5 + 4.8 + 4.8 + 2.4 - 1.35 = 13.15s
	//   3 screens: 2.3 + 3*3.8 + 2.3 - 1.80 = 14.20s
	hookFrames = int(math.Round(2.5 * reelFPS))
	defaultScreenFrames := int(math.Round(4.8 * reelFPS))
	outroFrames = int(math.Round(2.4 * reelFPS))
	switch screenCount {
	case 1:
		hookFrames = int(math.Round(2.6 * reelFPS))
		defaultScreenFrames = int(math.Round(7.8 * reelFPS))
		outroFrames = int(math.Round(2.5 * reelFPS))
	case 3:
		hookFrames = int(math.Round(2.3 * reelFPS))
		defaultScreenFrames = int(math.Round(3.8 * reelFPS))
		outroFrames = int(math.Round(2.3 * reelFPS))
	}

	screenFrames = make([]int, screenCount)
	if target, ok := clampTargetReelDuration(targetDurationSecs); ok {
		targetTotalFrames := int(math.Round(target * reelFPS))
		targetSum := targetTotalFrames + (totalScenes-1)*fadeFrames

		defaultTotal := hookFrames + outroFrames + screenCount*defaultScreenFrames - (totalScenes-1)*fadeFrames
		scale := float64(targetTotalFrames) / float64(max(1, defaultTotal))

		minCardFrames := max(fadeFrames+1, int(math.Round(2.3*reelFPS)))
		maxCardFrames := int(math.Round(2.8 * reelFPS))
		hookFrames = min(maxCardFrames, max(minCardFrames, int(math.Round(float64(hookFrames)*scale))))
		outroFrames = min(maxCardFrames, max(minCardFrames, int(math.Round(float64(outroFrames)*scale))))

		minScreen := 2*fadeFrames + 1
		remForScreens := targetSum - hookFrames - outroFrames
		if remForScreens < screenCount*minScreen {
			remForScreens = screenCount * minScreen
		}
		baseScreen := remForScreens / screenCount
		extra := remForScreens % screenCount
		for i := 0; i < screenCount; i++ {
			screenFrames[i] = baseScreen
			if i < extra {
				screenFrames[i]++
			}
		}
	} else {
		for i := 0; i < screenCount; i++ {
			screenFrames[i] = max(2*fadeFrames+1, defaultScreenFrames)
		}
		hookFrames = max(fadeFrames+1, hookFrames)
		outroFrames = max(fadeFrames+1, outroFrames)
	}

	sumScreens := 0
	for _, f := range screenFrames {
		sumScreens += f
	}
	totalFrames = hookFrames + outroFrames + sumScreens - (totalScenes-1)*fadeFrames
	return hookFrames, screenFrames, outroFrames, totalFrames
}

// RenderBrowserReelWithOptions encodes a @zenit.hosting 9:16 motion Reel with
// configurable audio mode (silent by default, clean ambient pad, or voiceover)
// and optional target duration scaling (10..25s).
func RenderBrowserReelWithOptions(ctx context.Context, spec Spec, theme Theme, screens []BrowserReelScreen, opts ReelOptions) (ReelResult, error) {
	if err := ctx.Err(); err != nil {
		return ReelResult{}, err
	}
	audioOpts, err := normalizeReelAudioOptions(opts.Audio)
	if err != nil {
		return ReelResult{}, err
	}
	if len(screens) == 0 {
		return ReelResult{}, errors.New("card: at least one browser screen is required")
	}
	validScreens := make([]BrowserReelScreen, 0, min(len(screens), browserMaxScreens))
	for _, sc := range screens {
		if sc.Image == nil || sc.Image.Bounds().Empty() {
			continue
		}
		validScreens = append(validScreens, sc)
		if len(validScreens) >= browserMaxScreens {
			break
		}
	}
	if len(validScreens) == 0 {
		return ReelResult{}, errors.New("card: no non-empty browser screen images")
	}

	ffmpegPath, err := exec.LookPath("ffmpeg")
	if err != nil {
		return ReelResult{}, fmt.Errorf("card: ffmpeg not found for browser reel encoding: %w", err)
	}

	fs, err := loadFonts()
	if err != nil {
		return ReelResult{}, err
	}

	spec.AspectRatio = "9:16"
	spec.Normalize(TemplateSpotlight)
	if spec.Badge == "" {
		if validScreens[0].Authenticated {
			spec.Badge = "Kundenpanel"
		} else if spec.Template == TemplateChangelog {
			spec.Badge = "Aktuell"
		} else {
			spec.Badge = "Live-Einblick"
		}
	}

	theme = theme.withDefaults(DefaultZenitTheme())
	p := resolvePalette(theme)
	accent := resolveSpecAccent(spec, p)
	m := reelLayoutMetrics()

	totalScenes := len(validScreens) + 2 // Hook + N browser walkthroughs + Outro
	fadeFrames := max(1, int(math.Round(reelFadeSecs*reelFPS)))

	hookFrames, screenFrames, outroFrames, totalFrames := computeBrowserReelFrames(len(validScreens), fadeFrames, opts.TargetDurationSecs)
	totalDur := float64(totalFrames) / float64(reelFPS)

	// Prepare static Hook canvas now; Outro is built just before the final
	// transition to keep peak live heap ~8.3 MB lower during browser scrolling.
	hookCanvas := newReelCanvas(p, accent, spec.BackgroundImage)
	drawReelChrome(hookCanvas, m, spec, theme, p, fs, accent, 0, totalScenes)
	drawReelHookScene(hookCanvas, m, spec, p, fs, accent)
	var outroCanvas *image.RGBA

	// Prepare browser walkthrough geometry. When lower-third voiceover captions
	// are active, lift the bottom edge cleanly above the 1368..1438 caption bar
	// so the browser frame and captions never overlap.
	frameBotY := browserFrameBotY
	if len(opts.Captions) > 0 {
		frameBotY = captionPillTopY - 16
	}
	frameRect := image.Rect(m.contentX, browserFrameTopY, m.contentX+m.contentW, frameBotY)
	vpRect := image.Rect(frameRect.Min.X+1, frameRect.Min.Y+browserTitleBarH, frameRect.Max.X-1, frameRect.Max.Y-1)
	vpW := vpRect.Dx()
	vpH := vpRect.Dy()

	// Precompute bottom-corner alpha mask for the viewport so scrolled content
	// stays neatly clipped inside the rounded browser frame.
	vpCornerMask := buildViewportCornerMask(vpW, vpH, browserFrameRadius-1.0)

	tmpDir, err := os.MkdirTemp("", "zenit-breel-*")
	if err != nil {
		return ReelResult{}, fmt.Errorf("card: create browser reel temp dir: %w", err)
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()

	audioPath, isVoiceover, err := prepareReelAudio(tmpDir, totalDur, audioOpts)
	if err != nil {
		return ReelResult{}, err
	}
	outPath := filepath.Join(tmpDir, "reel.mp4")

	args := reelFFmpegArgsWithAudio(audioPath, outPath, isVoiceover)

	encCtx, cancel := context.WithTimeout(ctx, 120*time.Second)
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
		return ReelResult{}, fmt.Errorf("card: start ffmpeg browser reel encoder: %w", err)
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

	frameBuf := make([]byte, reelWidth*reelHeight*4)
	renderBuf := image.NewRGBA(image.Rect(0, 0, reelWidth, reelHeight))

	writeBuf := func(pix []byte) error {
		if err := encCtx.Err(); err != nil {
			return err
		}
		_, werr := stdin.Write(pix)
		return werr
	}

	// Build first screen base canvas and pre-scaled screenshot so we can slide
	// smoothly from Hook -> Screen 1 top frame.
	type preparedScreen struct {
		base     *image.RGBA
		scaled   *image.RGBA
		maxOffY  int
		firstPix *image.RGBA
		lastPix  *image.RGBA
	}
	releasePrepared := func(ps *preparedScreen) {
		if ps == nil {
			return
		}
		ps.base = nil
		ps.scaled = nil
		ps.firstPix = nil
		ps.lastPix = nil
	}
	prepare := func(idx int, sc BrowserReelScreen) *preparedScreen {
		base := newReelCanvas(p, accent, spec.BackgroundImage)
		drawReelChrome(base, m, spec, theme, p, fs, accent, idx+1, totalScenes)
		drawBrowserFrameChrome(base, frameRect, sc, p, fs, m, accent)
		if len(opts.Captions) == 0 {
			drawBrowserCaption(base, m, frameRect, sc, p, fs)
		}

		scaled := scaleWidthRGBA(sc.Image, vpW)
		maxOffY := max(0, scaled.Bounds().Dy()-vpH)

		first := image.NewRGBA(base.Bounds())
		copy(first.Pix, base.Pix)
		blitViewport(first, vpRect, scaled, 0, vpCornerMask, p.surface)

		last := image.NewRGBA(base.Bounds())
		copy(last.Pix, base.Pix)
		blitViewport(last, vpRect, scaled, maxOffY, vpCornerMask, p.surface)

		return &preparedScreen{
			base:     base,
			scaled:   scaled,
			maxOffY:  maxOffY,
			firstPix: first,
			lastPix:  last,
		}
	}

	var writeErr error
	var prevScreen *preparedScreen
	defer func() {
		releasePrepared(prevScreen)
		prevScreen = nil
		hookCanvas = nil
		outroCanvas = nil
		frameBuf = nil
		renderBuf = nil
		vpCornerMask = nil
	}()

	if err := encCtx.Err(); err != nil {
		writeErr = err
	} else {
		prevScreen = prepare(0, validScreens[0])
		validScreens[0].Image = nil
	}

	// 1. Hook hold (with smooth 30fps top progress bar) + slideLeft into Screen 1
	frameIdx := 0
	drawCap := func(dst *image.RGBA) {
		if len(opts.Captions) > 0 {
			if cue := activeCaptionText(opts.Captions, float64(frameIdx)/float64(reelFPS)); cue != "" {
				drawReelCaptionBar(dst, m, p, fs, accent, cue)
			}
		}
	}
	hookHold := max(1, hookFrames-fadeFrames)
	for f := 0; f < hookHold && writeErr == nil; f++ {
		copy(renderBuf.Pix, hookCanvas.Pix)
		drawReelProgressBarSmooth(renderBuf, m, p, accent, 0, totalScenes, float64(f+1)/float64(hookHold))
		drawCap(renderBuf)
		writeErr = writeBuf(renderBuf.Pix)
		frameIdx++
	}
	for f := 0; f < fadeFrames && writeErr == nil; f++ {
		t := easeInOutCubic(float64(f+1) / float64(fadeFrames+1))
		slideLeftFrames(frameBuf, hookCanvas.Pix, prevScreen.firstPix.Pix, reelWidth, reelHeight, t)
		drawCap(&image.RGBA{Pix: frameBuf, Stride: reelWidth * 4, Rect: image.Rect(0, 0, reelWidth, reelHeight)})
		writeErr = writeBuf(frameBuf)
		frameIdx++
	}
	hookCanvas = nil

	// 2. Live Chrome walkthrough screens with smooth scrolling, subtle edge
	// vignette, animated scroll pill, and continuous progress bar.
	for i := 0; i < len(validScreens) && writeErr == nil; i++ {
		ps := prevScreen
		prevScreen = nil

		innerFrames := max(1, screenFrames[i]-2*fadeFrames)
		holdTop := max(1, int(math.Round(0.45*reelFPS)))
		holdBot := max(1, int(math.Round(0.55*reelFPS)))
		scrollFrames := max(1, innerFrames-holdTop-holdBot)
		if innerFrames <= holdTop+holdBot {
			holdTop = innerFrames / 3
			holdBot = innerFrames / 3
			scrollFrames = max(1, innerFrames-holdTop-holdBot)
		}
		totalInner := max(1, holdTop+scrollFrames+holdBot)
		stepIdx := 0

		// Hold at top.
		for f := 0; f < holdTop && writeErr == nil; f++ {
			stepIdx++
			copy(renderBuf.Pix, ps.firstPix.Pix)
			drawBrowserViewportVignette(renderBuf, vpRect, p.surface)
			drawBrowserScrollIndicator(renderBuf, vpRect, ps.maxOffY, 0, accent)
			drawReelProgressBarSmooth(renderBuf, m, p, accent, i+1, totalScenes, float64(stepIdx)/float64(totalInner))
			drawCap(renderBuf)
			writeErr = writeBuf(renderBuf.Pix)
			frameIdx++
		}
		// Smooth cubic-eased scroll.
		for f := 0; f < scrollFrames && writeErr == nil; f++ {
			stepIdx++
			eased := easeInOutCubic(float64(f+1) / float64(scrollFrames))
			if ps.maxOffY == 0 {
				copy(renderBuf.Pix, ps.firstPix.Pix)
			} else {
				offY := int(math.Round(eased * float64(ps.maxOffY)))
				copy(renderBuf.Pix, ps.base.Pix)
				blitViewport(renderBuf, vpRect, ps.scaled, offY, vpCornerMask, p.surface)
			}
			drawBrowserViewportVignette(renderBuf, vpRect, p.surface)
			drawBrowserScrollIndicator(renderBuf, vpRect, ps.maxOffY, eased, accent)
			drawReelProgressBarSmooth(renderBuf, m, p, accent, i+1, totalScenes, float64(stepIdx)/float64(totalInner))
			drawCap(renderBuf)
			writeErr = writeBuf(renderBuf.Pix)
			frameIdx++
		}
		// Hold at bottom.
		for f := 0; f < holdBot && writeErr == nil; f++ {
			stepIdx++
			copy(renderBuf.Pix, ps.lastPix.Pix)
			drawBrowserViewportVignette(renderBuf, vpRect, p.surface)
			drawBrowserScrollIndicator(renderBuf, vpRect, ps.maxOffY, 1.0, accent)
			drawReelProgressBarSmooth(renderBuf, m, p, accent, i+1, totalScenes, float64(stepIdx)/float64(totalInner))
			drawCap(renderBuf)
			writeErr = writeBuf(renderBuf.Pix)
			frameIdx++
		}

		// Release intermediate buffers before preparing the next screen or Outro
		// so only ps.lastPix (~8.3 MB) overlaps with the next screen's allocations.
		ps.base = nil
		ps.scaled = nil
		ps.firstPix = nil

		var nextPS *preparedScreen
		if writeErr == nil && i < len(validScreens)-1 {
			if err := encCtx.Err(); err != nil {
				releasePrepared(ps)
				writeErr = err
				break
			}
			nextPS = prepare(i+1, validScreens[i+1])
			validScreens[i+1].Image = nil
		}

		// Transition to next screen or Outro.
		if nextPS != nil {
			for f := 0; f < fadeFrames && writeErr == nil; f++ {
				t := easeInOutCubic(float64(f+1) / float64(fadeFrames+1))
				slideLeftFrames(frameBuf, ps.lastPix.Pix, nextPS.firstPix.Pix, reelWidth, reelHeight, t)
				drawCap(&image.RGBA{Pix: frameBuf, Stride: reelWidth * 4, Rect: image.Rect(0, 0, reelWidth, reelHeight)})
				writeErr = writeBuf(frameBuf)
				frameIdx++
			}
		} else if writeErr == nil {
			outroCanvas = newReelCanvas(p, accent, spec.BackgroundImage)
			drawReelProgressBar(outroCanvas, m, p, accent, totalScenes-1, totalScenes)
			drawReelOutroScene(outroCanvas, m, spec, theme, p, fs, accent)
			for f := 0; f < fadeFrames && writeErr == nil; f++ {
				t := easeInOutCubic(float64(f+1) / float64(fadeFrames+1))
				blendFrames(frameBuf, ps.lastPix.Pix, outroCanvas.Pix, t)
				drawCap(&image.RGBA{Pix: frameBuf, Stride: reelWidth * 4, Rect: image.Rect(0, 0, reelWidth, reelHeight)})
				writeErr = writeBuf(frameBuf)
				frameIdx++
			}
		}
		releasePrepared(ps)
		prevScreen = nextPS
	}
	releasePrepared(prevScreen)
	prevScreen = nil

	// 3. Outro hold (with smooth 30fps top progress bar).
	if writeErr == nil && outroCanvas == nil {
		outroCanvas = newReelCanvas(p, accent, spec.BackgroundImage)
		drawReelProgressBar(outroCanvas, m, p, accent, totalScenes-1, totalScenes)
		drawReelOutroScene(outroCanvas, m, spec, theme, p, fs, accent)
	}
	outroHold := max(1, outroFrames-fadeFrames)
	for f := 0; f < outroHold && writeErr == nil; f++ {
		copy(renderBuf.Pix, outroCanvas.Pix)
		drawReelProgressBarSmooth(renderBuf, m, p, accent, totalScenes-1, totalScenes, float64(f+1)/float64(outroHold))
		drawCap(renderBuf)
		writeErr = writeBuf(renderBuf.Pix)
		frameIdx++
	}

	// Free all large frame buffers before waiting/reading the encoded MP4.
	outroCanvas = nil
	frameBuf = nil
	renderBuf = nil
	vpCornerMask = nil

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
		return ReelResult{}, fmt.Errorf("card: ffmpeg browser reel encode failed: %w (%s)", waitErr, msg)
	}
	if writeErr != nil {
		return ReelResult{}, fmt.Errorf("card: write browser reel frame to ffmpeg: %w", writeErr)
	}

	f, err := os.Open(outPath)
	if err != nil {
		return ReelResult{}, fmt.Errorf("card: open browser reel mp4: %w", err)
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxReelBytes+1))
	if err != nil {
		return ReelResult{}, fmt.Errorf("card: read browser reel mp4: %w", err)
	}
	if len(data) == 0 || len(data) > maxReelBytes {
		return ReelResult{}, fmt.Errorf("card: browser reel mp4 size %d out of range", len(data))
	}

	return ReelResult{
		Data:       data,
		MIMEType:   "video/mp4",
		Width:      reelWidth,
		Height:     reelHeight,
		DurationMS: int64(math.Round(totalDur * 1000)),
		SceneCount: totalScenes,
		Spec:       spec,
	}, nil
}

func drawBrowserFrameChrome(dst *image.RGBA, frameRect image.Rectangle, sc BrowserReelScreen, p palette, fs fontSet, m layoutMetrics, accent color.RGBA) {
	// Outer dark frame shell + crisp 1px border.
	shellBg := color.RGBA{R: 0x0D, G: 0x0E, B: 0x12, A: 255}
	fillRoundedRect(dst, frameRect, browserFrameRadius, shellBg, 1.0)
	strokeRoundedRect(dst, frameRect, browserFrameRadius, 1.2, p.hairline, 1.0)

	// Hairline separating title bar from viewport.
	sepY := frameRect.Min.Y + browserTitleBarH - 1
	drawHairline(dst, frameRect.Min.X+1, frameRect.Max.X-1, sepY, p.hairline)

	// Left window dots.
	cy := float64(frameRect.Min.Y + browserTitleBarH/2)
	fillCircle(dst, float64(frameRect.Min.X+28), cy, 5.0, accent)
	fillCircle(dst, float64(frameRect.Min.X+46), cy, 5.0, color.RGBA{R: 0x3A, G: 0x3D, B: 0x45, A: 255})
	fillCircle(dst, float64(frameRect.Min.X+64), cy, 5.0, color.RGBA{R: 0x3A, G: 0x3D, B: 0x45, A: 255})

	// Right compact mode badge ("Panel" or "Live").
	badgeText := "Live"
	badgeColor := accent
	badgeBg := color.RGBA{R: 0x24, G: 0x0B, B: 0x12, A: 255}
	if sc.Authenticated {
		badgeText = "Panel"
		badgeColor = color.RGBA{R: 0x34, G: 0xD3, B: 0x99, A: 255}
		badgeBg = color.RGBA{R: 0x0A, G: 0x24, B: 0x1B, A: 255}
	}
	badgeFace := mustFace(fs.monoSemiBold, m.px(13))
	defer badgeFace.Close()
	btW := measureText(badgeFace, badgeText)
	pillW := btW + 22
	pillH := 26
	pillX1 := frameRect.Max.X - 18
	pillX0 := pillX1 - pillW
	pillY0 := frameRect.Min.Y + (browserTitleBarH-pillH)/2
	pillRect := image.Rect(pillX0, pillY0, pillX1, pillY0+pillH)
	fillRoundedRect(dst, pillRect, float64(pillH)/2, badgeBg, 1.0)
	strokeRoundedRect(dst, pillRect, float64(pillH)/2, 1.0, badgeColor, 0.45)
	drawTextCentered(dst, (pillX0+pillX1)/2, centerBaseline(pillY0, pillY0+pillH, badgeFace), badgeText, badgeFace, badgeColor)

	// Center URL in JetBrains Mono.
	urlText := strings.TrimSpace(sc.DisplayURL)
	if urlText == "" {
		urlText = "zenit-hosting.de"
	}
	urlFace := mustFace(fs.monoRegular, m.px(15))
	defer urlFace.Close()
	leftBound := frameRect.Min.X + 86
	rightBound := pillX0 - 14
	maxURLW := max(80, rightBound-leftBound)
	urlText = fitEllipsis(urlFace, urlText, maxURLW)
	drawTextCentered(dst, (leftBound+rightBound)/2, centerBaseline(frameRect.Min.Y, sepY, urlFace), urlText, urlFace, p.muted)
}

func drawBrowserCaption(dst *image.RGBA, m layoutMetrics, frameRect image.Rectangle, sc BrowserReelScreen, p palette, fs fontSet) {
	label := strings.TrimSpace(sc.Label)
	if label == "" {
		if sc.Authenticated {
			label = "Eingeloggte Ansicht im Kundenpanel"
		} else {
			label = "Live-Ansicht auf zenit-hosting.de"
		}
	}
	capFace := mustFace(fs.bodyRegular, m.px(21))
	defer capFace.Close()
	label = fitEllipsis(capFace, label, m.contentW)
	baseY := centerBaseline(frameRect.Max.Y+10, m.footerY-6, capFace)
	drawTextCentered(dst, m.contentX+m.contentW/2, baseY, label, capFace, p.muted)
}

func scaleWidthRGBA(src *image.RGBA, targetW int) *image.RGBA {
	sb := src.Bounds()
	sw, sh := sb.Dx(), sb.Dy()
	if sw == targetW {
		out := image.NewRGBA(image.Rect(0, 0, sw, sh))
		draw.Draw(out, out.Bounds(), src, sb.Min, draw.Src)
		return out
	}
	targetH := max(1, int(math.Round(float64(sh)*float64(targetW)/float64(sw))))
	dst := image.NewRGBA(image.Rect(0, 0, targetW, targetH))
	xdraw.CatmullRom.Scale(dst, dst.Bounds(), src, sb, draw.Src, nil)
	return dst
}

// buildViewportCornerMask precomputes inside-corner pixel weights for the two
// bottom rounded corners of the browser viewport.
func buildViewportCornerMask(w, h int, radius float64) []uint8 {
	mask := make([]uint8, w*h)
	for i := range mask {
		mask[i] = 255
	}
	rad := int(math.Ceil(radius))
	if rad <= 0 || w < rad*2 || h < rad {
		return mask
	}
	for y := h - rad; y < h; y++ {
		dy := float64(y) + 0.5 - float64(h-rad)
		for x := 0; x < rad; x++ {
			dx := float64(rad) - (float64(x) + 0.5)
			d := math.Hypot(dx, dy) - radius
			if d >= 0.5 {
				mask[y*w+x] = 0
			} else if d > -0.5 {
				mask[y*w+x] = uint8(math.Round((0.5 - d) * 255))
			}
		}
		for x := w - rad; x < w; x++ {
			dx := (float64(x) + 0.5) - float64(w-rad)
			d := math.Hypot(dx, dy) - radius
			if d >= 0.5 {
				mask[y*w+x] = 0
			} else if d > -0.5 {
				mask[y*w+x] = uint8(math.Round((0.5 - d) * 255))
			}
		}
	}
	return mask
}

// drawBrowserViewportVignette adds subtle 20px top/bottom gradient fade bands
// inside the viewport so scrolled content enters and exits smoothly.
func drawBrowserViewportVignette(dst *image.RGBA, vpRect image.Rectangle, bg color.RGBA) {
	const bandH = 20
	for i := 0; i < bandH && i < vpRect.Dy(); i++ {
		t := 1.0 - float64(i)/float64(bandH)
		alpha := t * t * 0.42
		if alpha <= 0.01 {
			continue
		}
		fillRectAlpha(dst, image.Rect(vpRect.Min.X, vpRect.Min.Y+i, vpRect.Max.X, vpRect.Min.Y+i+1), bg, alpha)
	}
}

// drawBrowserScrollIndicator renders a sleek 3px crimson pill tracking scroll
// progress along the right inner edge of the viewport when the page overflows.
func drawBrowserScrollIndicator(dst *image.RGBA, vpRect image.Rectangle, maxOffY int, progress float64, accent color.RGBA) {
	if maxOffY <= 0 {
		return
	}
	if progress < 0 {
		progress = 0
	} else if progress > 1 {
		progress = 1
	}
	trackTop := vpRect.Min.Y + 24
	trackBot := vpRect.Max.Y - 28
	trackH := trackBot - trackTop
	if trackH < 60 {
		return
	}
	thumbH := max(36, min(140, trackH/4))
	travel := trackH - thumbH
	y0 := trackTop + int(math.Round(progress*float64(travel)))
	x1 := vpRect.Max.X - 6
	x0 := x1 - 4
	fillRoundedRect(dst, image.Rect(x0, trackTop, x1, trackBot), 2, color.RGBA{R: 255, G: 255, B: 255, A: 255}, 0.14)
	fillRoundedRect(dst, image.Rect(x0, y0, x1, y0+thumbH), 2, accent, 0.92)
}

func blitViewport(dst *image.RGBA, vpRect image.Rectangle, src *image.RGBA, offsetY int, mask []uint8, bg color.RGBA) {
	vpW := vpRect.Dx()
	vpH := vpRect.Dy()
	srcH := src.Bounds().Dy()
	if offsetY < 0 {
		offsetY = 0
	}
	copyH := min(vpH, srcH-offsetY)
	for y := 0; y < vpH; y++ {
		dstRow := (vpRect.Min.Y + y) * dst.Stride
		dstOff := dstRow + vpRect.Min.X*4
		if y >= copyH {
			// Fill remaining height below short page with calm surface color.
			if y >= vpH-int(browserFrameRadius)-2 {
				for x := 0; x < vpW; x++ {
					m := mask[y*vpW+x]
					if m == 0 {
						continue
					}
					px := dstOff + x*4
					if m == 255 {
						dst.Pix[px] = bg.R
						dst.Pix[px+1] = bg.G
						dst.Pix[px+2] = bg.B
						dst.Pix[px+3] = 255
					} else {
						a := uint32(m)
						inv := 255 - a
						dst.Pix[px] = byte((uint32(dst.Pix[px])*inv + uint32(bg.R)*a) / 255)
						dst.Pix[px+1] = byte((uint32(dst.Pix[px+1])*inv + uint32(bg.G)*a) / 255)
						dst.Pix[px+2] = byte((uint32(dst.Pix[px+2])*inv + uint32(bg.B)*a) / 255)
						dst.Pix[px+3] = 255
					}
				}
			} else {
				for x := 0; x < vpW; x++ {
					px := dstOff + x*4
					dst.Pix[px] = bg.R
					dst.Pix[px+1] = bg.G
					dst.Pix[px+2] = bg.B
					dst.Pix[px+3] = 255
				}
			}
			continue
		}

		srcRow := (offsetY + y) * src.Stride
		if y < vpH-int(browserFrameRadius)-2 {
			copy(dst.Pix[dstOff:dstOff+vpW*4], src.Pix[srcRow:srcRow+vpW*4])
			continue
		}
		// Bottom band: honor rounded corner mask.
		for x := 0; x < vpW; x++ {
			m := mask[y*vpW+x]
			if m == 0 {
				continue
			}
			sx := srcRow + x*4
			px := dstOff + x*4
			if m == 255 {
				dst.Pix[px] = src.Pix[sx]
				dst.Pix[px+1] = src.Pix[sx+1]
				dst.Pix[px+2] = src.Pix[sx+2]
				dst.Pix[px+3] = 255
			} else {
				a := uint32(m)
				inv := 255 - a
				dst.Pix[px] = byte((uint32(dst.Pix[px])*inv + uint32(src.Pix[sx])*a) / 255)
				dst.Pix[px+1] = byte((uint32(dst.Pix[px+1])*inv + uint32(src.Pix[sx+1])*a) / 255)
				dst.Pix[px+2] = byte((uint32(dst.Pix[px+2])*inv + uint32(src.Pix[sx+2])*a) / 255)
				dst.Pix[px+3] = 255
			}
		}
	}
}
