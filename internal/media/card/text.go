package card

import (
	"image"
	"image/color"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/image/font"
	"golang.org/x/image/math/fixed"
)

// StripEmojis removes Unicode emoji, pictographs, variation selectors, ZWJ
// sequences, skin-tone modifiers, and regional indicator flags so fonts never
// render .notdef tofu boxes. German umlauts, ß, €, quotes, dashes, and common
// typographic punctuation are preserved.
func StripEmojis(s string) string {
	if s == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if isEmojiRune(r) {
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

func isEmojiRune(r rune) bool {
	switch {
	case r == '\u200D', // Zero-Width Joiner
		r == '\u200B', // Zero-Width Space
		r == '\uFE0E', // Text presentation selector
		r == '\uFE0F', // Emoji presentation selector
		r == '\u20E3': // Combining enclosing keycap
		return true
	case r >= 0x1F000 && r <= 0x1FAFF: // All SMP emojis, symbols, pictographs, flags, skin tones
		return true
	case r >= 0x2600 && r <= 0x27BF: // Miscellaneous Symbols & Dingbats
		// Preserve check/bullet/dash-free text symbols; strip pictorial symbols.
		return true
	case r >= 0x2300 && r <= 0x23FF: // Misc technical emoji (watch, hourglass, etc.)
		return true
	case r >= 0x2B00 && r <= 0x2BFF: // Misc arrows/stars/squares
		return true
	case r >= 0x2190 && r <= 0x21FF: // Arrows often rendered as emoji
		return true
	case r == 0x203C || r == 0x2049 || r == 0x2122 || r == 0x2139:
		return true
	case r >= 0xFE00 && r <= 0xFE0F: // Variation Selectors
		return true
	case r >= 0xE0020 && r <= 0xE007F: // Tag characters
		return true
	case unicode.Is(unicode.So, r) && r > 0x00FF && r != '€' && r != '™' && r != '°' && r != '§' && r != '©' && r != '®':
		return true
	}
	return false
}

func cleanSingleLine(s string, maxRunes int) string {
	s = StripEmojis(s)
	s = strings.Join(strings.Fields(s), " ")
	return truncateRunes(s, maxRunes)
}

// cleanMultiline strips emojis and normalizes horizontal whitespace per line
// while preserving explicit newline breaks.
func cleanMultiline(s string, maxRunes int) string {
	s = StripEmojis(s)
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	rawLines := strings.Split(s, "\n")
	out := make([]string, 0, len(rawLines))
	for _, ln := range rawLines {
		norm := strings.Join(strings.Fields(ln), " ")
		if norm == "" {
			if len(out) > 0 && out[len(out)-1] != "" {
				out = append(out, "")
			}
			continue
		}
		out = append(out, norm)
	}
	for len(out) > 0 && out[len(out)-1] == "" {
		out = out[:len(out)-1]
	}
	return truncateRunes(strings.Join(out, "\n"), maxRunes)
}

func truncateRunes(s string, maxRunes int) string {
	if maxRunes <= 0 || utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	r := []rune(s)
	return strings.TrimSpace(string(r[:maxRunes-1])) + "…"
}

func measureText(face font.Face, s string) int {
	return font.MeasureString(face, s).Ceil()
}

func faceAscent(face font.Face) int {
	return face.Metrics().Ascent.Ceil()
}

func faceDescent(face font.Face) int {
	return face.Metrics().Descent.Ceil()
}

// centerBaseline returns the Y baseline coordinate that optically centers text
// vertically inside [topY, bottomY].
func centerBaseline(topY, bottomY int, face font.Face) int {
	asc := float64(face.Metrics().Ascent) / 64.0
	desc := float64(face.Metrics().Descent) / 64.0
	capH := asc * 0.72
	mid := float64(topY+bottomY) / 2.0
	_ = desc
	return int(mid + capH/2.0 + 0.5)
}

func drawText(dst *image.RGBA, x, baselineY int, s string, face font.Face, col color.RGBA) {
	if s == "" {
		return
	}
	d := &font.Drawer{
		Dst:  dst,
		Src:  image.NewUniform(col),
		Face: face,
		Dot:  fixed.P(x, baselineY),
	}
	d.DrawString(s)
}

func drawTextRight(dst *image.RGBA, rightX, baselineY int, s string, face font.Face, col color.RGBA) {
	w := measureText(face, s)
	drawText(dst, rightX-w, baselineY, s, face, col)
}

func drawTextCentered(dst *image.RGBA, centerX, baselineY int, s string, face font.Face, col color.RGBA) {
	w := measureText(face, s)
	drawText(dst, centerX-w/2, baselineY, s, face, col)
}

// measureTightMono measures text rendered with narrowed inter-word spaces
// (0.28× glyph height instead of a full 0.6× monospace cell) so expressions
// like "20 %" or "1,98 €" read crisply at large display sizes.
func measureTightMono(face font.Face, s string) int {
	parts := strings.Split(s, " ")
	if len(parts) <= 1 {
		return measureText(face, s)
	}
	spaceW := max(4, int(float64(face.Metrics().Ascent)/64.0*0.26))
	total := 0
	for i, p := range parts {
		if i > 0 {
			total += spaceW
		}
		total += measureText(face, p)
	}
	return total
}

func drawTightMono(dst *image.RGBA, x, baselineY int, s string, face font.Face, col color.RGBA) int {
	parts := strings.Split(s, " ")
	if len(parts) <= 1 {
		drawText(dst, x, baselineY, s, face, col)
		return measureText(face, s)
	}
	spaceW := max(4, int(float64(face.Metrics().Ascent)/64.0*0.26))
	curX := x
	for i, p := range parts {
		if i > 0 {
			curX += spaceW
		}
		drawText(dst, curX, baselineY, p, face, col)
		curX += measureText(face, p)
	}
	return curX - x
}

func drawTightMonoCentered(dst *image.RGBA, centerX, baselineY int, s string, face font.Face, col color.RGBA) {
	w := measureTightMono(face, s)
	drawTightMono(dst, centerX-w/2, baselineY, s, face, col)
}

// wrapText wraps text to maxWidth and maxLines, preserving explicit "\n" line
// breaks and breaking long German compound words at "-", "–", or "/".
func wrapText(face font.Face, text string, maxWidth, maxLines int) []string {
	if maxWidth <= 0 || maxLines <= 0 {
		return nil
	}
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	paragraphs := strings.Split(text, "\n")

	var lines []string
	truncated := false
	for pIdx, para := range paragraphs {
		if len(lines) >= maxLines {
			if strings.TrimSpace(para) != "" {
				truncated = true
			}
			break
		}
		words := strings.Fields(para)
		if len(words) == 0 {
			if pIdx > 0 && len(lines) > 0 && len(lines) < maxLines-1 {
				lines = append(lines, "")
			}
			continue
		}
		cur := ""
		for _, word := range words {
			pieces := splitTokenIfNeeded(face, word, maxWidth)
			for _, piece := range pieces {
				if cur == "" {
					cur = piece
					continue
				}
				sep := " "
				if strings.HasSuffix(cur, "-") || strings.HasSuffix(cur, "–") || strings.HasSuffix(cur, "/") {
					// If piece came from a compound break right after hyphen/slash, don't add space.
					if isCompoundContinuation(word, cur, piece) {
						sep = ""
					}
				}
				cand := cur + sep + piece
				if measureText(face, cand) <= maxWidth {
					cur = cand
					continue
				}
				lines = append(lines, cur)
				if len(lines) >= maxLines {
					truncated = true
					break
				}
				cur = piece
			}
			if truncated {
				break
			}
		}
		if truncated {
			break
		}
		if cur != "" {
			lines = append(lines, cur)
			if len(lines) >= maxLines && pIdx < len(paragraphs)-1 {
				// Check if any non-empty paragraph remains.
				for _, rem := range paragraphs[pIdx+1:] {
					if strings.TrimSpace(rem) != "" {
						truncated = true
						break
					}
				}
				break
			}
		}
	}

	if len(lines) == 0 {
		return nil
	}
	if truncated {
		last := len(lines) - 1
		lines[last] = forceEllipsis(face, lines[last], maxWidth)
	}
	return lines
}

// isCompoundContinuation reports whether cur and piece are adjacent fragments
// of the same compound word.
func isCompoundContinuation(originalWord, cur, piece string) bool {
	if piece == "" {
		return false
	}
	return strings.Contains(originalWord, cur+piece) || strings.HasSuffix(originalWord, piece) && strings.Contains(originalWord, "-") || strings.Contains(originalWord, "/") || strings.Contains(originalWord, "–")
}

// splitTokenIfNeeded keeps word intact if it fits in maxWidth; otherwise splits
// German compound words after '-', '–', or '/', falling back to rune-level
// splitting only when an individual segment still exceeds maxWidth.
func splitTokenIfNeeded(face font.Face, word string, maxWidth int) []string {
	if measureText(face, word) <= maxWidth {
		return []string{word}
	}
	segments := splitCompoundSegments(word)
	var out []string
	for _, seg := range segments {
		if measureText(face, seg) <= maxWidth {
			out = append(out, seg)
			continue
		}
		out = append(out, splitByRunes(face, seg, maxWidth)...)
	}
	return out
}

func splitCompoundSegments(word string) []string {
	var out []string
	start := 0
	runes := []rune(word)
	for i, r := range runes {
		if (r == '-' || r == '–' || r == '/') && i < len(runes)-1 {
			out = append(out, string(runes[start:i+1]))
			start = i + 1
		}
	}
	if start < len(runes) {
		out = append(out, string(runes[start:]))
	}
	return out
}

func splitByRunes(face font.Face, s string, maxWidth int) []string {
	runes := []rune(s)
	if len(runes) == 0 {
		return nil
	}
	var out []string
	cur := string(runes[0])
	for i := 1; i < len(runes); i++ {
		cand := cur + string(runes[i])
		if measureText(face, cand) <= maxWidth {
			cur = cand
			continue
		}
		out = append(out, cur)
		cur = string(runes[i])
	}
	if cur != "" {
		out = append(out, cur)
	}
	return out
}

func fitEllipsis(face font.Face, s string, maxWidth int) string {
	s = strings.TrimRight(s, " ")
	if s == "" || maxWidth <= 0 {
		return ""
	}
	if measureText(face, s) <= maxWidth {
		return s
	}
	return forceEllipsis(face, s, maxWidth)
}

func forceEllipsis(face font.Face, s string, maxWidth int) string {
	s = strings.TrimRight(s, " -–/,.")
	if maxWidth <= 0 {
		return ""
	}
	if s == "" {
		return "…"
	}
	if measureText(face, s+"…") <= maxWidth {
		return s + "…"
	}
	r := []rune(s)
	for len(r) > 1 && measureText(face, string(r)+"…") > maxWidth {
		r = r[:len(r)-1]
	}
	return strings.TrimRight(string(r), " -–/,.") + "…"
}

// fitFace returns a font.Face sized at startSize down to minSize so text fits
// within maxWidth on a single line. Both bounds and iterations are capped to
// prevent excessive font allocations.
func fitFace(f fontLoader, text string, maxWidth int, startSize, minSize, step float64) font.Face {
	if startSize > 256 {
		startSize = 256
	}
	if startSize < 8 {
		startSize = 8
	}
	if minSize < 8 {
		minSize = 8
	}
	if minSize > startSize {
		minSize = startSize
	}
	if step <= 0 {
		step = 2
	}
	const maxIters = 200
	iters := 0
	for sz := startSize; sz >= minSize && iters < maxIters; sz -= step {
		iters++
		face := f(sz)
		if measureText(face, text) <= maxWidth {
			return face
		}
		_ = face.Close()
	}
	return f(minSize)
}

type fontLoader func(size float64) font.Face
