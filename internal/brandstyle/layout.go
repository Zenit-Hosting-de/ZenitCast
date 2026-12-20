package brandstyle

import (
	"fmt"
	"image"
	"math"
	"sort"
	"strings"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
)

// layoutAccumulator gathers pure-Go spatial, structural, and color-role
// metrics across decoded brand images without requiring external CV libraries.
type layoutAccumulator struct {
	imageCount int
	gridEnergy [3][3]float64

	flatPairs  int64
	totalPairs int64

	activeBuckets map[colorBucketKey]struct{}
	totalPixels   int64

	horizEdgeTop    int64
	horizEdgeMid    int64
	horizEdgeBot    int64
	horizSamplesTop int64
	horizSamplesMid int64
	horizSamplesBot int64

	borderBuckets     map[colorBucketKey]*colorBucket
	interiorNeutral   map[colorBucketKey]*colorBucket
	interiorSaturated map[colorBucketKey]*colorBucket
}

func newLayoutAccumulator() *layoutAccumulator {
	return &layoutAccumulator{
		activeBuckets:     make(map[colorBucketKey]struct{}),
		borderBuckets:     make(map[colorBucketKey]*colorBucket),
		interiorNeutral:   make(map[colorBucketKey]*colorBucket),
		interiorSaturated: make(map[colorBucketKey]*colorBucket),
	}
}

func (a *layoutAccumulator) addImage(img image.Image) {
	if img == nil {
		return
	}
	bounds := img.Bounds()
	w, h := bounds.Dx(), bounds.Dy()
	if w <= 0 || h <= 0 {
		return
	}

	a.imageCount++
	stepX := max(1, w/64)
	stepY := max(1, h/64)

	var cellEnergy [3][3]float64
	var cellCount [3][3]int64

	for y := bounds.Min.Y; y < bounds.Max.Y; y += stepY {
		ry := float64(y-bounds.Min.Y) / float64(h)
		row := min(2, int(ry*3))
		isBorderY := ry < 0.10 || ry >= 0.90

		for x := bounds.Min.X; x < bounds.Max.X; x += stepX {
			r, g, b, lum, sat, ok := samplePixelRGB(img, x, y)
			if !ok {
				continue
			}

			rx := float64(x-bounds.Min.X) / float64(w)
			col := min(2, int(rx*3))
			isBorder := isBorderY || rx < 0.10 || rx >= 0.90

			a.totalPixels++
			key := colorBucketKey{
				r: uint8(int(r) / 24),
				g: uint8(int(g) / 24),
				b: uint8(int(b) / 24),
			}
			a.activeBuckets[key] = struct{}{}

			if isBorder {
				addToColorBucket(a.borderBuckets, key, r, g, b)
			} else if sat >= 0.25 {
				addToColorBucket(a.interiorSaturated, key, r, g, b)
			} else {
				addToColorBucket(a.interiorNeutral, key, r, g, b)
			}

			var grad float64
			if x+stepX < bounds.Max.X {
				if _, _, _, lumR, _, okR := samplePixelRGB(img, x+stepX, y); okR {
					dx := math.Abs(lum - lumR)
					grad += dx
					a.totalPairs++
					if dx < 6 {
						a.flatPairs++
					}
					switch row {
					case 0:
						a.horizSamplesTop++
						if dx >= 35 {
							a.horizEdgeTop++
						}
					case 1:
						a.horizSamplesMid++
						if dx >= 35 {
							a.horizEdgeMid++
						}
					case 2:
						a.horizSamplesBot++
						if dx >= 35 {
							a.horizEdgeBot++
						}
					}
				}
			}
			if y+stepY < bounds.Max.Y {
				if _, _, _, lumD, _, okD := samplePixelRGB(img, x, y+stepY); okD {
					dy := math.Abs(lum - lumD)
					grad += dy
					a.totalPairs++
					if dy < 6 {
						a.flatPairs++
					}
				}
			}

			cellEnergy[row][col] += grad
			cellCount[row][col]++
		}
	}

	for r := 0; r < 3; r++ {
		for c := 0; c < 3; c++ {
			if cellCount[r][c] > 0 {
				a.gridEnergy[r][c] += cellEnergy[r][c] / float64(cellCount[r][c])
			}
		}
	}
}

func samplePixelRGB(img image.Image, x, y int) (r, g, b, lum, sat float64, ok bool) {
	r16, g16, b16, a16 := img.At(x, y).RGBA()
	if a16>>8 < 128 {
		return 0, 0, 0, 0, 0, false
	}
	r = float64(r16 >> 8)
	g = float64(g16 >> 8)
	b = float64(b16 >> 8)
	lum = 0.2126*r + 0.7152*g + 0.0722*b
	maxC := math.Max(r, math.Max(g, b))
	minC := math.Min(r, math.Min(g, b))
	if maxC > 0 {
		sat = (maxC - minC) / maxC
	}
	return r, g, b, lum, sat, true
}

func addToColorBucket(m map[colorBucketKey]*colorBucket, key colorBucketKey, r, g, b float64) {
	bk := m[key]
	if bk == nil {
		bk = &colorBucket{}
		m[key] = bk
	}
	bk.sumR += r
	bk.sumG += g
	bk.sumB += b
	bk.count++
}

func rankedBucketRGBs(m map[colorBucketKey]*colorBucket) []rgb {
	if len(m) == 0 {
		return nil
	}
	ranked := make([]colorBucket, 0, len(m))
	for _, bk := range m {
		ranked = append(ranked, *bk)
	}
	sort.Slice(ranked, func(i, j int) bool {
		if ranked[i].count != ranked[j].count {
			return ranked[i].count > ranked[j].count
		}
		ri := ranked[i].sumR / float64(ranked[i].count)
		rj := ranked[j].sumR / float64(ranked[j].count)
		return ri < rj
	})
	out := make([]rgb, 0, len(ranked))
	for _, bk := range ranked {
		out = append(out, rgb{
			r: bk.sumR / float64(bk.count),
			g: bk.sumG / float64(bk.count),
			b: bk.sumB / float64(bk.count),
		})
	}
	return out
}

func rgbToHex(c rgb) string {
	return fmt.Sprintf("#%02X%02X%02X", clampByte(c.r), clampByte(c.g), clampByte(c.b))
}

func rgbLuminance(c rgb) float64 {
	return 0.2126*c.r + 0.7152*c.g + 0.0722*c.b
}

func rgbSaturation(c rgb) float64 {
	maxC := math.Max(c.r, math.Max(c.g, c.b))
	minC := math.Min(c.r, math.Min(c.g, c.b))
	if maxC <= 0 {
		return 0
	}
	return (maxC - minC) / maxC
}

func (a *layoutAccumulator) normalizedGrid() [3][3]float64 {
	var g [3][3]float64
	if a.imageCount == 0 {
		return g
	}
	denom := float64(a.imageCount)
	for r := 0; r < 3; r++ {
		for c := 0; c < 3; c++ {
			g[r][c] = a.gridEnergy[r][c] / denom
		}
	}
	return g
}

func (a *layoutAccumulator) flatRatio() float64 {
	if a.totalPairs == 0 {
		return 0
	}
	return float64(a.flatPairs) / float64(a.totalPairs)
}

func (a *layoutAccumulator) edgeRatios() (top, mid, bot float64) {
	if a.horizSamplesTop > 0 {
		top = float64(a.horizEdgeTop) / float64(a.horizSamplesTop)
	}
	if a.horizSamplesMid > 0 {
		mid = float64(a.horizEdgeMid) / float64(a.horizSamplesMid)
	}
	if a.horizSamplesBot > 0 {
		bot = float64(a.horizEdgeBot) / float64(a.horizSamplesBot)
	}
	return top, mid, bot
}

func (a *layoutAccumulator) backgroundRGB() (rgb, bool) {
	if border := rankedBucketRGBs(a.borderBuckets); len(border) > 0 {
		return border[0], true
	}
	if neutral := rankedBucketRGBs(a.interiorNeutral); len(neutral) > 0 {
		return neutral[0], true
	}
	if sat := rankedBucketRGBs(a.interiorSaturated); len(sat) > 0 {
		return sat[0], true
	}
	return rgb{}, false
}

func (a *layoutAccumulator) colorRoles() *domain.BrandColorRoles {
	if a.imageCount == 0 {
		return nil
	}
	bg, ok := a.backgroundRGB()
	if !ok {
		return nil
	}

	bgLum := rgbLuminance(bg)
	textHex := "#111827"
	if bgLum < 140 {
		textHex = "#FFFFFF"
	}

	neutrals := rankedBucketRGBs(a.interiorNeutral)
	saturated := rankedBucketRGBs(a.interiorSaturated)

	surface := rgb{}
	hasSurface := false
	for _, c := range neutrals {
		if colorDistance(c, bg) >= 24 {
			surface = c
			hasSurface = true
			break
		}
	}
	if !hasSurface {
		// Derive a subtle tonal shift from the background for clean card/surface contrast.
		if bgLum < 140 {
			surface = rgb{
				r: math.Min(255, bg.r+18),
				g: math.Min(255, bg.g+18),
				b: math.Min(255, bg.b+22),
			}
		} else {
			surface = rgb{
				r: math.Max(0, bg.r-14),
				g: math.Max(0, bg.g-14),
				b: math.Max(0, bg.b-12),
			}
		}
	}

	accentHex := ""
	for _, c := range saturated {
		if colorDistance(c, bg) >= 36 && colorDistance(c, surface) >= 24 {
			accentHex = rgbToHex(c)
			break
		}
	}
	if accentHex == "" {
		for _, c := range saturated {
			if colorDistance(c, bg) >= 20 {
				accentHex = rgbToHex(c)
				break
			}
		}
	}

	return &domain.BrandColorRoles{
		Background: rgbToHex(bg),
		Surface:    rgbToHex(surface),
		Accent:     accentHex,
		Text:       textHex,
	}
}

func (a *layoutAccumulator) layoutPattern() string {
	if a.imageCount == 0 {
		return ""
	}
	g := a.normalizedGrid()
	center := g[1][1]
	topRow := (g[0][0] + g[0][1] + g[0][2]) / 3
	midRow := (g[1][0] + g[1][1] + g[1][2]) / 3
	botRow := (g[2][0] + g[2][1] + g[2][2]) / 3

	var outerSum, totalSum float64
	for r := 0; r < 3; r++ {
		for c := 0; c < 3; c++ {
			totalSum += g[r][c]
			if r != 1 || c != 1 {
				outerSum += g[r][c]
			}
		}
	}
	outerAvg := outerSum / 8
	overallAvg := totalSum / 9

	switch {
	case overallAvg < 1.0:
		return "Ruhige, minimalistische Vollfläche ohne harte Fokuszonen"
	case center > outerAvg*1.35 && center > 2.0:
		return "Zentriertes Hauptmotiv mit ruhigem Rahmen"
	case topRow > midRow*1.25 && botRow > midRow*1.25:
		return "Kopf-/Fußbereich mit starkem Kontrast und freier Mitte"
	case topRow > midRow*1.25 && topRow > botRow*1.15:
		return "Oben gewichtete Kopfzeile/Headline mit Motiv darunter"
	case botRow > midRow*1.25 && botRow > topRow*1.15:
		return "Unten gewichtete Fußzeile/Callout mit Hauptmotiv darüber"
	default:
		return "Ausgewogene Vollbild-Komposition"
	}
}

func (a *layoutAccumulator) graphicStyle() string {
	if a.imageCount == 0 {
		return ""
	}
	flat := a.flatRatio()
	buckets := len(a.activeBuckets)
	switch {
	case flat >= 0.72 && buckets <= 80:
		return "Clean Graphic / UI- & Karten-Ästhetik mit klaren Flächen"
	case flat >= 0.48:
		return "Hybrid aus Grafik-Elementen und Fotografie"
	default:
		return "Fotografisch & detailreich"
	}
}

func (a *layoutAccumulator) backgroundStyle() string {
	bg, ok := a.backgroundRGB()
	if !ok {
		return ""
	}
	hex := rgbToHex(bg)
	sat := rgbSaturation(bg)
	lum := rgbLuminance(bg)
	chroma := math.Max(bg.r, math.Max(bg.g, bg.b)) - math.Min(bg.r, math.Min(bg.g, bg.b))
	switch {
	case lum < 60 || (lum < 140 && chroma < 45):
		return fmt.Sprintf("Dunkler, ruhiger Hintergrund (%s)", hex)
	case sat >= 0.30:
		return fmt.Sprintf("Farbiger / kontrastreicher Hintergrund (%s)", hex)
	case lum < 140:
		return fmt.Sprintf("Dunkler, ruhiger Hintergrund (%s)", hex)
	default:
		return fmt.Sprintf("Heller, minimalistischer Hintergrund (%s)", hex)
	}
}

func (a *layoutAccumulator) textOverlayStyle() string {
	if a.imageCount == 0 {
		return ""
	}
	top, mid, bot := a.edgeRatios()
	hasTop := top >= 0.04
	hasMid := mid >= 0.04
	hasBot := bot >= 0.04
	flat := a.flatRatio()

	switch {
	case hasTop && hasBot && !hasMid:
		return "Kopf- und Fußzeilen-Overlays mit ruhigem Mittelbereich"
	case hasTop && !hasBot && flat >= 0.55:
		return "Klare Headline-Einblendung im oberen Drittel"
	case hasBot && !hasTop && flat >= 0.55:
		return "Caption- oder CTA-Banner im unteren Drittel"
	case hasTop || hasMid || hasBot:
		return "Punktuelle Text-/Grafik-Overlays mit hohem Kontrast"
	default:
		return "Minimalistisch ohne dominante Text-Overlays"
	}
}

func (a *layoutAccumulator) typographyStyle() string {
	if a.imageCount == 0 {
		return ""
	}
	top, mid, bot := a.edgeRatios()
	peak := math.Max(top, math.Max(mid, bot))
	flat := a.flatRatio()

	switch {
	case flat >= 0.65 && peak >= 0.03:
		return "Klare, kontrastreiche Sans-Serif-Typografie im UI-/Editorial-Look"
	case peak >= 0.05:
		return "Prägnante Display-Headlines mit starkem Hell-Dunkel-Kontrast"
	case flat >= 0.60:
		return "Zurückhaltende, aufgeräumte Typografie mit viel Weißraum"
	default:
		return "Redaktionell zurückhaltend, Fokus auf Bildsprache"
	}
}

func computeMediaCounts(posts []FetchedPost) (images, videos, carousels, reels int) {
	for _, p := range posts {
		switch strings.ToLower(strings.TrimSpace(p.MediaType)) {
		case "image":
			images++
		case "video":
			videos++
			if p.IsReel {
				reels++
			}
		case "carousel":
			carousels++
		default:
			if p.IsReel {
				reels++
			}
		}
	}
	return images, videos, carousels, reels
}

func synthesizeVideoStyle(videos, reels int, preferredRatio string) string {
	if videos == 0 && reels == 0 {
		return ""
	}
	ratioNote := ""
	if preferredRatio != "" {
		ratioNote = fmt.Sprintf(", Format %s", preferredRatio)
	}
	if reels > 0 {
		return fmt.Sprintf("Kurzvideo-/Reels-Fokus (%d Reels, %d Videos insgesamt)%s — dynamischer Einstiegsframe in den ersten 2 Sekunden und klare Schnittfolge.", reels, videos, ratioNote)
	}
	return fmt.Sprintf("Video-Beiträge (%d Videos)%s — ruhige, markenkonsistente Kameraführung mit starkem Eröffnungsbild.", videos, ratioNote)
}

func synthesizePromptGuides(p domain.BrandStyleProfile) (imageGuide, videoGuide string) {
	imgParts := make([]string, 0, 7)
	if p.PreferredAspectRatio != "" {
		imgParts = append(imgParts, fmt.Sprintf("Aspect ratio %s.", p.PreferredAspectRatio))
	}
	if p.ColorRoles != nil {
		colorBits := make([]string, 0, 4)
		if p.ColorRoles.Background != "" {
			colorBits = append(colorBits, "background "+p.ColorRoles.Background)
		}
		if p.ColorRoles.Surface != "" {
			colorBits = append(colorBits, "surface "+p.ColorRoles.Surface)
		}
		if p.ColorRoles.Accent != "" {
			colorBits = append(colorBits, "accent "+p.ColorRoles.Accent)
		}
		if p.ColorRoles.Text != "" {
			colorBits = append(colorBits, "text "+p.ColorRoles.Text)
		}
		if len(colorBits) > 0 {
			imgParts = append(imgParts, "Color roles: "+strings.Join(colorBits, ", ")+".")
		}
	} else if len(p.ColorPalette) > 0 {
		imgParts = append(imgParts, "Color palette: "+strings.Join(p.ColorPalette, ", ")+".")
	}
	if mood := lightingMoodEnglish(p.LightingMood); mood != "" {
		imgParts = append(imgParts, "Lighting mood: "+mood+".")
	}
	if p.GraphicStyle != "" {
		imgParts = append(imgParts, "Graphic style: "+graphicStyleEnglish(p.GraphicStyle)+".")
	}
	if p.LayoutPattern != "" {
		imgParts = append(imgParts, "Composition: "+layoutPatternEnglish(p.LayoutPattern)+".")
	}
	if p.TextOverlayStyle != "" {
		imgParts = append(imgParts, "Reserve clean negative space for brand typography; avoid cluttered text baked into the image.")
	}
	if len(imgParts) == 0 {
		imageGuide = "Modern, clean brand visual with cohesive palette, balanced negative space, and crisp editorial lighting."
	} else {
		imageGuide = strings.Join(imgParts, " ")
	}

	vidParts := make([]string, 0, 6)
	vidRatio := p.PreferredAspectRatio
	if p.VideoStyle != "" && strings.Contains(strings.ToLower(p.VideoStyle), "reel") && vidRatio == "" {
		vidRatio = "9:16"
	}
	if vidRatio != "" {
		vidParts = append(vidParts, fmt.Sprintf("Format %s.", vidRatio))
	}
	if p.VideoStyle != "" && strings.Contains(strings.ToLower(p.VideoStyle), "reel") {
		vidParts = append(vidParts, "Reels-style pacing with an attention-grabbing visual hook in the first 2 seconds and crisp transitions.")
	} else {
		vidParts = append(vidParts, "Steady, brand-consistent camera motion with clean cuts and a strong opening frame.")
	}
	if p.ColorRoles != nil {
		if p.ColorRoles.Background != "" && p.ColorRoles.Accent != "" {
			vidParts = append(vidParts, fmt.Sprintf("Color grading anchored in %s background with %s accent highlights.", p.ColorRoles.Background, p.ColorRoles.Accent))
		} else if p.ColorRoles.Background != "" {
			vidParts = append(vidParts, fmt.Sprintf("Color grading anchored in %s tone.", p.ColorRoles.Background))
		}
	} else if len(p.ColorPalette) > 0 {
		vidParts = append(vidParts, "Consistent color grading using "+strings.Join(p.ColorPalette, ", ")+".")
	}
	if mood := lightingMoodEnglish(p.LightingMood); mood != "" {
		vidParts = append(vidParts, "Lighting: "+mood+".")
	}
	if p.GraphicStyle != "" {
		vidParts = append(vidParts, "Visual aesthetic: "+graphicStyleEnglish(p.GraphicStyle)+".")
	}
	videoGuide = strings.Join(vidParts, " ")
	return imageGuide, videoGuide
}

func lightingMoodEnglish(mood string) string {
	switch mood {
	case "Dunkel & kontrastreich":
		return "dark, high-contrast"
	case "Hell & luftig":
		return "bright, airy, soft natural light"
	case "Kräftig & farbstark":
		return "vibrant, saturated lighting"
	case "Ruhig & minimalistisch":
		return "calm, minimalist diffused light"
	case "Ausgewogen & klar":
		return "balanced, crisp lighting"
	default:
		return mood
	}
}

func graphicStyleEnglish(style string) string {
	switch {
	case strings.Contains(style, "UI-"):
		return "clean flat UI and card-based graphic design with crisp shapes"
	case strings.Contains(style, "Hybrid"):
		return "hybrid of sharp graphic elements and clean photography"
	case strings.Contains(style, "Fotografisch"):
		return "detailed editorial photography with natural textures"
	default:
		return style
	}
}

func layoutPatternEnglish(pattern string) string {
	switch {
	case strings.Contains(pattern, "Zentriertes Hauptmotiv"):
		return "centered hero subject framed by calm negative space"
	case strings.Contains(pattern, "Kopf-/Fußbereich"):
		return "high-contrast header and footer bands with an open center"
	case strings.Contains(pattern, "Oben gewichtete"):
		return "top-weighted headline zone with main visual beneath"
	case strings.Contains(pattern, "Unten gewichtete"):
		return "main visual on top with bottom-weighted callout zone"
	case strings.Contains(pattern, "Vollfläche"):
		return "minimal full-bleed surface with subtle focus"
	default:
		return "balanced full-frame editorial composition"
	}
}
