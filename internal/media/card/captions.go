package card

import (
	"image"
	"image/color"
	"math"
	"strings"
)

// CaptionCue represents one timed lower-third subtitle phrase displayed inside
// the Instagram Reels safe zone during voiceover playback.
type CaptionCue struct {
	StartSec float64 `json:"startSec"`
	EndSec   float64 `json:"endSec"`
	Text     string  `json:"text"`
}

const (
	captionMaxChunkRunes = 34
	captionMaxChunkWords = 6
	captionSafeLeftX     = reelPadLeft              // 88
	captionSafeRightX    = reelWidth - reelPadRight // 928
	captionPillTopY      = 1368
	captionPillBotY      = 1438
	captionPillRadius    = 14.0
)

// BuildCaptionCues splits a German voiceover script into readable lower-third
// phrases (3–6 words, <= 34 runes), breaking naturally at punctuation and
// German compound delimiters while clamping extra-long unbreakable words cleanly
// with ellipsis, and distributes them proportionally across
// [leadInSecs, leadInSecs+audioDurSecs].
func BuildCaptionCues(script string, leadInSecs, audioDurSecs float64) []CaptionCue {
	clean := strings.TrimSpace(StripEmojis(script))
	if clean == "" || math.IsNaN(audioDurSecs) || math.IsInf(audioDurSecs, 0) || audioDurSecs <= 0.1 {
		return nil
	}
	if math.IsNaN(leadInSecs) || math.IsInf(leadInSecs, 0) || leadInSecs < 0 {
		leadInSecs = 0
	}

	words := strings.Fields(clean)
	if len(words) == 0 {
		return nil
	}

	var chunks []string
	var cur strings.Builder
	curWords := 0
	curRunes := 0
	flush := func() {
		if curWords == 0 {
			return
		}
		if s := strings.TrimSpace(cur.String()); s != "" {
			chunks = append(chunks, s)
		}
		cur.Reset()
		curWords = 0
		curRunes = 0
	}

	appendPiece := func(piece string, attachNoSpace bool) {
		pRunes := len([]rune(piece))
		if pRunes == 0 {
			return
		}
		if pRunes > captionMaxChunkRunes {
			piece = truncateRunes(piece, captionMaxChunkRunes)
			pRunes = len([]rune(piece))
		}
		projected := curRunes + pRunes
		if curWords > 0 && !attachNoSpace {
			projected++ // space
		}
		if curWords > 0 && (projected > captionMaxChunkRunes || (!attachNoSpace && curWords >= captionMaxChunkWords)) {
			flush()
			attachNoSpace = false
		}
		if curWords > 0 && !attachNoSpace {
			cur.WriteByte(' ')
			curRunes++
		}
		cur.WriteString(piece)
		curRunes += pRunes
		if !attachNoSpace || curWords == 0 {
			curWords++
		}
	}

	for _, w := range words {
		wRunes := len([]rune(w))
		if wRunes > captionMaxChunkRunes {
			segs := splitCompoundSegments(w)
			if len(segs) > 1 {
				for si, seg := range segs {
					attach := si > 0 && curWords > 0 && stringsHasSuffixAny(cur.String(), "-", "–", "/")
					appendPiece(seg, attach)
				}
			} else {
				flush()
				appendPiece(w, false)
				flush()
				continue
			}
		} else {
			appendPiece(w, false)
		}

		// Break naturally after strong sentence punctuation, or after clause
		// punctuation once a phrase has enough weight.
		if curWords >= 2 && stringsHasSuffixAny(w, ".", "!", "?", ";", "…") {
			flush()
		} else if curWords >= 3 && curRunes >= 18 && stringsHasSuffixAny(w, ",", ":") {
			flush()
		}
	}
	flush()

	if len(chunks) == 0 {
		return nil
	}

	weights := make([]float64, len(chunks))
	totalWeight := 0.0
	for i, ch := range chunks {
		w := float64(max(4, len([]rune(ch))))
		// Slightly linger on sentence-ending and clause-ending cues.
		if stringsHasSuffixAny(ch, ".", "!", "?", "…") {
			w += 3.0
		} else if stringsHasSuffixAny(ch, ",", ";", ":") {
			w += 1.5
		}
		weights[i] = w
		totalWeight += w
	}

	cues := make([]CaptionCue, 0, len(chunks))
	t := leadInSecs
	for i, ch := range chunks {
		dur := audioDurSecs * (weights[i] / totalWeight)
		end := t + dur
		if i == len(chunks)-1 {
			end = leadInSecs + audioDurSecs
		}
		cues = append(cues, CaptionCue{
			StartSec: t,
			EndSec:   end,
			Text:     ch,
		})
		t = end
	}
	return cues
}

// activeCaptionText returns the subtitle text active at timeSec, or "".
func activeCaptionText(cues []CaptionCue, timeSec float64) string {
	for _, c := range cues {
		if timeSec >= c.StartSec && timeSec < c.EndSec {
			return strings.TrimSpace(c.Text)
		}
	}
	return ""
}

// captionBarColors resolves contrast-guarded surface, border, accent pip, and
// ink colors for drawReelCaptionBar across both dark and light themes.
func captionBarColors(p palette, accent color.RGBA) (bg, border, pip, ink color.RGBA) {
	if p.isLight {
		bg = color.RGBA{R: 0xf8, G: 0xf9, B: 0xfb, A: 255}
		border = mixRGBA(p.pillBorder, accent, 0.20)
	} else {
		bg = color.RGBA{R: 0x0b, G: 0x0c, B: 0x10, A: 255}
		border = mixRGBA(p.pillBorder, accent, 0.24)
	}
	pip = EnsureContrast(accent, bg, 3.0)
	ink = EnsureContrast(p.text, bg, 7.0)
	return bg, border, pip, ink
}

// drawReelCaptionBar renders a clean, high-contrast translucent editorial pill
// strictly inside the Instagram Reels safe zone (x in [88, 928], y = 1368..1438,
// above reelFooterLine = 1468 and reelBottomY = 1520).
func drawReelCaptionBar(dst *image.RGBA, m layoutMetrics, p palette, fs fontSet, accent color.RGBA, text string) {
	if dst == nil {
		return
	}
	text = cleanSingleLine(text, 120)
	if text == "" {
		return
	}

	safeLeft := max(captionSafeLeftX, m.contentX)
	safeRight := min(captionSafeRightX, m.contentX+m.contentW)
	safeW := safeRight - safeLeft
	if safeW < 120 {
		return
	}

	face := mustFace(fs.bodySemiBold, m.px(27))
	defer face.Close()

	padX := int(m.px(22))
	pipGap := int(m.px(14))
	pipSize := 10
	maxTextW := max(80, safeW-2*padX-pipSize-pipGap)
	label := fitEllipsis(face, text, maxTextW)
	if label == "" {
		return
	}
	tw := min(maxTextW, measureText(face, label))
	boxW := min(safeW, tw+2*padX+pipSize+pipGap)

	x0 := safeLeft + (safeW-boxW)/2
	x1 := min(safeRight, x0+boxW)
	rect := image.Rect(x0, captionPillTopY, x1, captionPillBotY)
	clippedRect := rect.Intersect(dst.Bounds())
	if clippedRect.Empty() {
		return
	}

	bg, border, pip, ink := captionBarColors(p, accent)
	fillRoundedRect(dst, rect, captionPillRadius, bg, 0.94)
	strokeRoundedRect(dst, rect, captionPillRadius, 1.5, border, 1.0)

	// Small contrast-checked accent pip on left edge.
	pipX := rect.Min.X + padX
	pipY := (rect.Min.Y + rect.Max.Y - pipSize) / 2
	fillRoundedRect(dst, image.Rect(pipX, pipY, pipX+pipSize, pipY+pipSize), 5, pip, 1.0)

	// Clip text drawing strictly to the pill rectangle so antialiasing pixels
	// can never bleed outside the Instagram Reels safe zone.
	textDst, ok := dst.SubImage(clippedRect).(*image.RGBA)
	if !ok {
		textDst = dst
	}
	drawText(textDst, pipX+pipSize+pipGap, centerBaseline(rect.Min.Y, rect.Max.Y, face), label, face, ink)
}

func stringsHasSuffixAny(s string, suffixes ...string) bool {
	for _, suf := range suffixes {
		if strings.HasSuffix(s, suf) {
			return true
		}
	}
	return false
}
