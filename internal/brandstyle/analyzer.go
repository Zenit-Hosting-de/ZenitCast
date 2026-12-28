package brandstyle

import (
	"bytes"
	"fmt"
	_ "golang.org/x/image/webp"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"math"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
)

type colorBucketKey struct {
	r, g, b uint8
}

type colorBucket struct {
	sumR, sumG, sumB float64
	count            int
}

type rgb struct {
	r, g, b float64
}

type aspectCandidate struct {
	label string
	ratio float64
}

var aspectCandidates = []aspectCandidate{
	{label: "1:1", ratio: 1.0},
	{label: "4:5", ratio: 4.0 / 5.0},
	{label: "16:9", ratio: 16.0 / 9.0},
	{label: "9:16", ratio: 9.0 / 16.0},
	{label: "4:3", ratio: 4.0 / 3.0},
}

var (
	hashtagRe   = regexp.MustCompile(`#([\p{L}\p{N}_]{2,40})`)
	urlRe       = regexp.MustCompile(`https?://\S+`)
	wordRe      = regexp.MustCompile(`[\p{L}\p{N}'’]+`)
	spaceRe     = regexp.MustCompile(`\s+`)
	sentenceRe  = regexp.MustCompile(`[.!?]+`)
	informalDe  = regexp.MustCompile(`(?i)\b(du|dich|dir|dein|deine|deinen|deinem|deiner|deines|euch|euer|eure|euren|eurem|eurer)\b`)
	formalDe    = regexp.MustCompile(`\b(Ihnen|Ihr|Ihre|Ihren|Ihrem|Ihrer|Ihres)\b`)
	midFormalDe = regexp.MustCompile(`[^\.\!\?\n]\s+\bSie\b`)
	englishYou  = regexp.MustCompile(`(?i)\b(you|your|you're|we're|let's)\b`)
)

// Analyze inspects fetched posts (captions, engagement, media types, and
// decoded image bytes) and synthesizes a prompt-ready German BrandStyleProfile.
func Analyze(posts []FetchedPost, styleNotes string, now time.Time) domain.BrandStyleProfile {
	if now.IsZero() {
		now = time.Now().UTC()
	} else {
		now = now.UTC()
	}
	notes := strings.TrimSpace(styleNotes)

	profile := domain.BrandStyleProfile{
		SampleCount:       len(posts),
		ColorPalette:      []string{},
		SignatureHashtags: []string{},
		DoRules:           []string{},
		DontRules:         []string{},
		TopSamples:        []domain.BrandStyleSample{},
		ImportedAt:        now,
	}

	// 1. Pure-Go image & spatial layout analysis across downloaded images.
	imgStats := analyzeImages(posts)
	profile.AnalyzedImages = imgStats.analyzedImages
	profile.ColorPalette = imgStats.palette
	profile.LightingMood = imgStats.lightingMood
	profile.PreferredAspectRatio = imgStats.preferredAspectRatio
	profile.Composition = imgStats.composition
	profile.ColorRoles = imgStats.colorRoles
	profile.LayoutPattern = imgStats.layoutPattern
	profile.GraphicStyle = imgStats.graphicStyle
	profile.TypographyStyle = imgStats.typographyStyle
	profile.TextOverlayStyle = imgStats.textOverlayStyle
	profile.BackgroundStyle = imgStats.backgroundStyle

	// 2. Media mix counts & engagement-weighted media type preference.
	images, videos, carousels, reels := computeMediaCounts(posts)
	profile.ImageCount = images
	profile.VideoCount = videos
	profile.CarouselCount = carousels
	profile.VideoStyle = synthesizeVideoStyle(videos, reels, profile.PreferredAspectRatio)
	profile.PreferredMediaKind = detectPreferredMediaKind(posts)

	// 3. Caption & hashtag analysis.
	capStats := analyzeCaptions(posts)
	profile.Tone = capStats.tone
	profile.WritingStyle = capStats.writingStyle
	profile.EmojiUsage = capStats.emojiUsage
	profile.CTAStyle = capStats.ctaStyle
	profile.SignatureHashtags = capStats.signatureHashtags

	// 4. Top 5 samples ranked by engagement (likes + comments*2).
	profile.TopSamples = rankTopSamples(posts, imgStats.aspectByIdx, 5)

	// 5. Synthesize prompt-ready VisualStyle, DoRules, DontRules & prompt guides.
	profile.VisualStyle = synthesizeVisualStyle(profile, notes)
	profile.DoRules, profile.DontRules = synthesizeRules(profile, notes)
	profile.ImagePromptGuide, profile.VideoPromptGuide = synthesizePromptGuides(profile)

	return profile
}

// AnalyzeManual builds a BrandStyleProfile from pasted caption samples and
// optional visual style notes when no social account is imported.
func AnalyzeManual(captions []string, styleNotes string, now time.Time) domain.BrandStyleProfile {
	if now.IsZero() {
		now = time.Now().UTC()
	} else {
		now = now.UTC()
	}
	posts := make([]FetchedPost, 0, len(captions))
	for i, raw := range captions {
		text := strings.TrimSpace(raw)
		if text == "" {
			continue
		}
		posts = append(posts, FetchedPost{
			ID:        fmt.Sprintf("manual-%d", i+1),
			Caption:   text,
			MediaType: "text",
			Timestamp: now,
		})
	}
	profile := Analyze(posts, styleNotes, now)
	profile.SourcePlatform = "manual"
	return profile
}

type imageAnalysisResult struct {
	analyzedImages       int
	palette              []string
	lightingMood         string
	preferredAspectRatio string
	composition          string
	colorRoles           *domain.BrandColorRoles
	layoutPattern        string
	graphicStyle         string
	typographyStyle      string
	textOverlayStyle     string
	backgroundStyle      string
	aspectByIdx          map[int]string
}

const (
	// maxImageDimension and maxImagePixels guard image.Decode against
	// decompression bombs (small compressed payloads expanding to huge bitmaps).
	maxImageDimension     = 4096
	maxImagePixels        = 16_000_000
	maxExtraImagesPerPost = 3
)

func decodeGuardedImage(raw []byte) (image.Image, int, int, bool) {
	if len(raw) == 0 {
		return nil, 0, 0, false
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 {
		return nil, 0, 0, false
	}
	if cfg.Width > maxImageDimension || cfg.Height > maxImageDimension ||
		int64(cfg.Width)*int64(cfg.Height) > maxImagePixels {
		return nil, 0, 0, false
	}
	img, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, 0, 0, false
	}
	bounds := img.Bounds()
	w, h := bounds.Dx(), bounds.Dy()
	if w <= 0 || h <= 0 {
		return nil, 0, 0, false
	}
	return img, w, h, true
}

func analyzeImages(posts []FetchedPost) imageAnalysisResult {
	res := imageAnalysisResult{
		palette:     []string{},
		aspectByIdx: make(map[int]string),
	}

	buckets := make(map[colorBucketKey]*colorBucket)
	aspectCounts := make(map[string]int)
	layout := newLayoutAccumulator()

	var (
		totalPixels int64
		sumLum      float64
		sumLumSq    float64
		sumSat      float64
	)

	sampleImage := func(img image.Image) {
		bounds := img.Bounds()
		w, h := bounds.Dx(), bounds.Dy()
		stepX := max(1, w/64)
		stepY := max(1, h/64)
		for y := bounds.Min.Y; y < bounds.Max.Y; y += stepY {
			for x := bounds.Min.X; x < bounds.Max.X; x += stepX {
				r16, g16, b16, a16 := img.At(x, y).RGBA()
				if a16>>8 < 128 {
					continue
				}
				r := float64(r16 >> 8)
				g := float64(g16 >> 8)
				b := float64(b16 >> 8)

				lum := 0.2126*r + 0.7152*g + 0.0722*b
				maxC := math.Max(r, math.Max(g, b))
				minC := math.Min(r, math.Min(g, b))
				var sat float64
				if maxC > 0 {
					sat = (maxC - minC) / maxC
				}

				totalPixels++
				sumLum += lum
				sumLumSq += lum * lum
				sumSat += sat

				// Exclude near-black and near-white pixels from dominant palette.
				if (r < 20 && g < 20 && b < 20) || maxC < 20 {
					continue
				}
				if (r > 240 && g > 240 && b > 240) || minC > 240 {
					continue
				}

				// Quantize RGB into buckets of width 24 and average pixels per bucket.
				key := colorBucketKey{
					r: uint8(int(r) / 24),
					g: uint8(int(g) / 24),
					b: uint8(int(b) / 24),
				}
				addToColorBucket(buckets, key, r, g, b)
			}
		}
		layout.addImage(img)
	}

	for idx, p := range posts {
		if img, w, h, ok := decodeGuardedImage(p.ImageBytes); ok {
			res.analyzedImages++
			ratio := nearestAspectRatio(float64(w) / float64(h))
			aspectCounts[ratio]++
			res.aspectByIdx[idx] = ratio
			sampleImage(img)
		} else if ratio := strings.TrimSpace(p.AspectRatio); ratio != "" {
			res.aspectByIdx[idx] = ratio
		}

		// Analyze up to 3 extra carousel/slide images (4 total slides) for richer color & layout signal.
		extraLimit := min(maxExtraImagesPerPost, len(p.ExtraImages))
		for i := 0; i < extraLimit; i++ {
			if extraImg, _, _, ok := decodeGuardedImage(p.ExtraImages[i]); ok {
				res.analyzedImages++
				sampleImage(extraImg)
			}
		}
	}

	if res.analyzedImages == 0 {
		return res
	}

	// Extract up to 5 distinct dominant #RRGGBB colors.
	ranked := make([]colorBucket, 0, len(buckets))
	for _, bk := range buckets {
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

	chosen := make([]rgb, 0, 5)
	for _, bk := range ranked {
		if len(chosen) >= 5 {
			break
		}
		c := rgb{
			r: bk.sumR / float64(bk.count),
			g: bk.sumG / float64(bk.count),
			b: bk.sumB / float64(bk.count),
		}
		tooClose := false
		for _, prev := range chosen {
			if colorDistance(c, prev) < 42 {
				tooClose = true
				break
			}
		}
		if tooClose {
			continue
		}
		chosen = append(chosen, c)
		res.palette = append(res.palette, fmt.Sprintf("#%02X%02X%02X",
			clampByte(c.r), clampByte(c.g), clampByte(c.b)))
	}

	if totalPixels > 0 {
		meanLum := sumLum / float64(totalPixels)
		variance := (sumLumSq / float64(totalPixels)) - (meanLum * meanLum)
		if variance < 0 {
			variance = 0
		}
		contrast := math.Sqrt(variance)
		meanSat := sumSat / float64(totalPixels)
		res.lightingMood = classifyLightingMood(meanLum, meanSat, contrast)
	}

	bestRatio := ""
	bestCount := -1
	for _, cand := range aspectCandidates {
		if c := aspectCounts[cand.label]; c > bestCount {
			bestCount = c
			bestRatio = cand.label
		}
	}
	res.preferredAspectRatio = bestRatio
	res.composition = describeComposition(bestRatio)
	res.colorRoles = layout.colorRoles()
	res.layoutPattern = layout.layoutPattern()
	res.graphicStyle = layout.graphicStyle()
	res.typographyStyle = layout.typographyStyle()
	res.textOverlayStyle = layout.textOverlayStyle()
	res.backgroundStyle = layout.backgroundStyle()
	return res
}

func nearestAspectRatio(ratio float64) string {
	best := aspectCandidates[0].label
	bestDist := math.MaxFloat64
	for _, cand := range aspectCandidates {
		dist := math.Abs(math.Log(ratio / cand.ratio))
		if dist < bestDist {
			bestDist = dist
			best = cand.label
		}
	}
	return best
}

func classifyLightingMood(meanLum, meanSat, contrast float64) string {
	switch {
	case (meanLum < 105 && contrast >= 38) || meanLum < 85:
		return "Dunkel & kontrastreich"
	case meanLum >= 165 && meanSat < 0.45:
		return "Hell & luftig"
	case meanSat >= 0.48:
		return "Kräftig & farbstark"
	case meanSat < 0.25 && contrast < 52:
		return "Ruhig & minimalistisch"
	default:
		return "Ausgewogen & klar"
	}
}

func describeComposition(aspect string) string {
	switch aspect {
	case "4:5":
		return "Hochformat (4:5) mit starkem Feed-Fokus und ruhigem Randbereich"
	case "9:16":
		return "Vertikal (9:16) für Reels & Stories mit klarem Mittelpunkt"
	case "16:9":
		return "Querformat (16:9) im modernen Editorial-Aufbau"
	case "4:3":
		return "Klassisches Querformat (4:3) mit ausgewogener Raumaufteilung"
	case "1:1":
		return "Quadratisch (1:1) und zentriert aufgebaut"
	default:
		return ""
	}
}

func colorDistance(a, b rgb) float64 {
	dr := a.r - b.r
	dg := a.g - b.g
	db := a.b - b.b
	return math.Sqrt(dr*dr + dg*dg + db*db)
}

func clampByte(v float64) uint8 {
	r := math.Round(v)
	if r < 0 {
		return 0
	}
	if r > 255 {
		return 255
	}
	return uint8(r)
}

func detectPreferredMediaKind(posts []FetchedPost) string {
	var videoScore, imageScore int64
	for _, p := range posts {
		w := postWeight(p)
		switch strings.ToLower(strings.TrimSpace(p.MediaType)) {
		case "video":
			videoScore += w
		case "image", "carousel":
			imageScore += w
		}
	}
	if videoScore == 0 && imageScore == 0 {
		return ""
	}
	if videoScore > imageScore {
		return "video"
	}
	return "image"
}

func postEngagement(p FetchedPost) int64 {
	likes := max(int64(0), p.Likes)
	comments := max(int64(0), p.Comments)
	return likes + comments*2
}

func postWeight(p FetchedPost) int64 {
	e := postEngagement(p)
	if e < 1 {
		return 1
	}
	return e
}

type captionAnalysisResult struct {
	tone              string
	writingStyle      string
	emojiUsage        string
	ctaStyle          string
	signatureHashtags []string
}

func analyzeCaptions(posts []FetchedPost) captionAnalysisResult {
	res := captionAnalysisResult{
		signatureHashtags: []string{},
	}

	type tagStat struct {
		weight int64
		count  int
	}
	tagStats := make(map[string]*tagStat)

	var (
		captionCount   int
		informalHits   int
		formalHits     int
		englishHits    int
		totalRunes     int
		totalWords     int
		totalSentences int
		totalEmojis    int
	)
	ctaScores := make(map[string]int)

	for _, p := range posts {
		caption := strings.TrimSpace(p.Caption)
		if caption == "" {
			continue
		}
		captionCount++

		// Engagement-weighted lowercase hashtags (dedup per post).
		w := postWeight(p)
		seenTags := make(map[string]bool)
		for _, m := range hashtagRe.FindAllStringSubmatch(caption, -1) {
			tag := "#" + strings.ToLower(m[1])
			if seenTags[tag] {
				continue
			}
			seenTags[tag] = true
			st := tagStats[tag]
			if st == nil {
				st = &tagStat{}
				tagStats[tag] = st
			}
			st.weight += w
			st.count++
		}

		// Strip URLs for tone & length measurements.
		clean := strings.TrimSpace(urlRe.ReplaceAllString(caption, ""))
		informalHits += len(informalDe.FindAllString(clean, -1))
		formalHits += len(formalDe.FindAllString(clean, -1))
		formalHits += len(midFormalDe.FindAllString(clean, -1))
		englishHits += len(englishYou.FindAllString(clean, -1))

		totalRunes += utf8.RuneCountInString(clean)
		words := wordRe.FindAllString(clean, -1)
		totalWords += len(words)
		sentences := countSentences(clean)
		totalSentences += sentences
		totalEmojis += countEmojis(clean)

		detectCTAs(caption, ctaScores)
	}

	// Build sorted top 10 hashtags.
	type rankedTag struct {
		tag    string
		weight int64
		count  int
	}
	ranked := make([]rankedTag, 0, len(tagStats))
	for tag, st := range tagStats {
		ranked = append(ranked, rankedTag{tag: tag, weight: st.weight, count: st.count})
	}
	sort.Slice(ranked, func(i, j int) bool {
		if ranked[i].weight != ranked[j].weight {
			return ranked[i].weight > ranked[j].weight
		}
		if ranked[i].count != ranked[j].count {
			return ranked[i].count > ranked[j].count
		}
		return ranked[i].tag < ranked[j].tag
	})
	limit := min(10, len(ranked))
	for i := 0; i < limit; i++ {
		res.signatureHashtags = append(res.signatureHashtags, ranked[i].tag)
	}

	if captionCount == 0 {
		return res
	}

	// Tone detection (Du vs. Sie vs. English).
	switch {
	case formalHits > informalHits && formalHits > 0:
		res.tone = "Professionell & seriös (per Sie)"
	case informalHits > formalHits && informalHits > 0:
		res.tone = "Direkt & persönlich (per Du)"
	case englishHits > 0 && informalHits == 0 && formalHits == 0:
		res.tone = "Persönlich & locker (englischsprachig)"
	default:
		res.tone = "Ausgewogen & markennah"
	}

	// Writing style from average caption length & sentence length.
	avgLen := float64(totalRunes) / float64(captionCount)
	var style string
	switch {
	case avgLen < 100:
		style = "Kurz & prägnant"
	case avgLen <= 260:
		style = "Mittellang & strukturiert"
	default:
		style = "Ausführlich & erklärend (Storytelling)"
	}
	if totalSentences > 0 {
		avgWordsPerSentence := float64(totalWords) / float64(totalSentences)
		if avgWordsPerSentence < 12 {
			style += ", knackige Sätze"
		} else if avgWordsPerSentence >= 18 {
			style += ", ruhige Sätze"
		}
	}
	res.writingStyle = style

	// Emoji density per caption.
	avgEmojis := float64(totalEmojis) / float64(captionCount)
	switch {
	case totalEmojis == 0:
		res.emojiUsage = "Keine"
	case avgEmojis <= 1.0:
		res.emojiUsage = "Sparsam"
	case avgEmojis <= 3.0:
		res.emojiUsage = "Ausgewogen"
	default:
		res.emojiUsage = "Lebendig"
	}

	res.ctaStyle = summarizeCTA(ctaScores)
	return res
}

func countSentences(text string) int {
	parts := sentenceRe.Split(text, -1)
	count := 0
	for _, p := range parts {
		if strings.TrimSpace(p) != "" {
			count++
		}
	}
	if count == 0 && strings.TrimSpace(text) != "" {
		return 1
	}
	return count
}

func countEmojis(s string) int {
	count := 0
	prevZWJ := false
	for _, r := range s {
		if r == 0x200D { // zero-width joiner glues multi-codepoint emoji
			prevZWJ = true
			continue
		}
		if r == 0xFE0F || (r >= 0x1F3FB && r <= 0x1F3FF) {
			continue
		}
		if isEmojiRune(r) {
			if !prevZWJ {
				count++
			}
			prevZWJ = false
			continue
		}
		prevZWJ = false
	}
	return count
}

func isEmojiRune(r rune) bool {
	switch {
	case r >= 0x1F300 && r <= 0x1F5FF: // Misc Symbols and Pictographs
		return true
	case r >= 0x1F600 && r <= 0x1F64F: // Emoticons
		return true
	case r >= 0x1F680 && r <= 0x1F6FF: // Transport and Map
		return true
	case r >= 0x1F700 && r <= 0x1FAFF: // Alchemical .. Symbols Extended-A
		return true
	case r >= 0x1F1E6 && r <= 0x1F1FF: // Regional Indicator Flags
		return true
	case r >= 0x2600 && r <= 0x26FF: // Misc Symbols
		return true
	case r >= 0x2700 && r <= 0x27BF: // Dingbats
		return true
	case r == 0x2B50 || r == 0x2B55 || r == 0x23F0 || r == 0x23F3 || r == 0x231A || r == 0x231B:
		return true
	}
	return false
}

func detectCTAs(caption string, scores map[string]int) {
	lower := strings.ToLower(caption)
	if containsAny(lower, "link in bio", "mehr unter", "jetzt lesen", "schau vorbei", "zum artikel", "check out", "http://", "https://") {
		scores["Link"]++
	}
	if containsAny(lower, "kommentar", "kommentier", "schreib uns", "schreib's", "schreib es", "comment", "was meinst du", "wie siehst du", "erzähl") {
		scores["Kommentar"]++
	}
	if containsAny(lower, "speicher", "merk dir", "bookmark", "save this", "teil den beitrag", "teilen") {
		scores["Speichern"]++
	}
	if strings.Contains(lower, "?") {
		scores["Frage"]++
	}
	if containsAny(lower, "jetzt ", "sicher dir", "starte", "hol dir", "entdecke", "book now", "shop now", "get started") {
		scores["Jetzt"]++
	}
}

func containsAny(s string, subs ...string) bool {
	for _, sub := range subs {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}

func summarizeCTA(scores map[string]int) string {
	if len(scores) == 0 {
		return "Zurückhaltend ohne direkten Call-to-Action"
	}
	type item struct {
		name  string
		score int
	}
	order := map[string]int{"Link": 0, "Kommentar": 1, "Speichern": 2, "Frage": 3, "Jetzt": 4}
	items := make([]item, 0, len(scores))
	for name, score := range scores {
		if score > 0 {
			items = append(items, item{name: name, score: score})
		}
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].score != items[j].score {
			return items[i].score > items[j].score
		}
		return order[items[i].name] < order[items[j].name]
	})
	if len(items) == 0 {
		return "Zurückhaltend ohne direkten Call-to-Action"
	}
	label := func(name string) string {
		switch name {
		case "Link":
			return "Link-Verweis"
		case "Kommentar":
			return "Kommentar-Aufruf"
		case "Speichern":
			return "Speichern & Teilen"
		case "Frage":
			return "Offene Frage"
		case "Jetzt":
			return "Direkte Handlungsaufforderung (Jetzt)"
		default:
			return name
		}
	}
	if len(items) == 1 {
		return label(items[0].name)
	}
	return label(items[0].name) + " & " + label(items[1].name)
}

func rankTopSamples(posts []FetchedPost, aspectByIdx map[int]string, limit int) []domain.BrandStyleSample {
	if len(posts) == 0 || limit <= 0 {
		return []domain.BrandStyleSample{}
	}
	type indexedPost struct {
		idx  int
		post FetchedPost
	}
	copied := make([]indexedPost, len(posts))
	for i, p := range posts {
		copied[i] = indexedPost{idx: i, post: p}
	}
	sort.SliceStable(copied, func(i, j int) bool {
		ei := postEngagement(copied[i].post)
		ej := postEngagement(copied[j].post)
		if ei != ej {
			return ei > ej
		}
		return copied[i].post.Timestamp.After(copied[j].post.Timestamp)
	})
	if len(copied) > limit {
		copied = copied[:limit]
	}
	samples := make([]domain.BrandStyleSample, 0, len(copied))
	for _, item := range copied {
		p := item.post
		aspect := strings.TrimSpace(p.AspectRatio)
		if aspect == "" {
			aspect = aspectByIdx[item.idx]
		}
		samples = append(samples, domain.BrandStyleSample{
			ID:             p.ID,
			MediaType:      p.MediaType,
			Permalink:      sanitizeHTTPURL(p.Permalink),
			CaptionPreview: truncatePreview(p.Caption, 140),
			Likes:          max(int64(0), p.Likes),
			Comments:       max(int64(0), p.Comments),
			Timestamp:      p.Timestamp,
			AspectRatio:    aspect,
			IsReel:         p.IsReel,
			SlideCount:     p.SlideCount,
		})
	}
	return samples
}

func truncatePreview(caption string, maxRunes int) string {
	cleaned := strings.TrimSpace(spaceRe.ReplaceAllString(caption, " "))
	if cleaned == "" {
		return ""
	}
	runes := []rune(cleaned)
	if len(runes) <= maxRunes {
		return cleaned
	}
	cut := strings.TrimRightFunc(string(runes[:maxRunes-1]), unicode.IsSpace)
	return cut + "…"
}

func synthesizeVisualStyle(p domain.BrandStyleProfile, notes string) string {
	parts := make([]string, 0, 5)
	if p.LightingMood != "" {
		parts = append(parts, fmt.Sprintf("Lichtstimmung: %s", p.LightingMood))
	}
	if len(p.ColorPalette) > 0 {
		parts = append(parts, fmt.Sprintf("Farbpalette: %s", strings.Join(p.ColorPalette, ", ")))
	}
	if p.Composition != "" {
		parts = append(parts, fmt.Sprintf("Bildaufbau: %s", p.Composition))
	}
	if p.PreferredMediaKind == "video" {
		parts = append(parts, "Schwerpunkt auf dynamische Kurzvideos/Reels mit klarem Einstiegsframe")
	} else if p.PreferredMediaKind == "image" {
		parts = append(parts, "Schwerpunkt auf hochwertige Einzelbilder/Karussells im einheitlichen Look")
	}
	if p.Tone != "" && p.WritingStyle != "" {
		parts = append(parts, fmt.Sprintf("Redaktioneller Stil: %s, %s", p.Tone, p.WritingStyle))
	} else if p.Tone != "" {
		parts = append(parts, fmt.Sprintf("Tonalität: %s", p.Tone))
	}
	if notes != "" {
		parts = append(parts, fmt.Sprintf("Zusätzliche Stilnotizen: %s", notes))
	}
	if len(parts) == 0 {
		return "Moderner, klarer Markenauftritt mit ruhiger Bildkomposition und konsistenter Farbwelt."
	}
	return strings.Join(parts, ". ") + "."
}

func synthesizeRules(p domain.BrandStyleProfile, notes string) ([]string, []string) {
	doRules := make([]string, 0, 6)
	dontRules := make([]string, 0, 5)

	if len(p.ColorPalette) > 0 {
		doRules = append(doRules, fmt.Sprintf("Akzente und Flächen konsequent an der Markenpalette (%s) ausrichten.", strings.Join(p.ColorPalette, ", ")))
		dontRules = append(dontRules, "Keine unruhigen, palettenfremden Neonfarben oder harten Stilbrüche mischen.")
	}
	if p.LightingMood != "" {
		doRules = append(doRules, fmt.Sprintf("Lichtstimmung konsistent als „%s“ halten.", p.LightingMood))
		switch p.LightingMood {
		case "Hell & luftig":
			dontRules = append(dontRules, "Düstere, stark unterbelichtete Motive vermeiden.")
		case "Dunkel & kontrastreich":
			dontRules = append(dontRules, "Verwaschene, flache Pastell-Überbelichtungen vermeiden.")
		case "Ruhig & minimalistisch":
			dontRules = append(dontRules, "Überladene Bildkompositionen mit zu vielen Requisiten vermeiden.")
		}
	}
	if p.PreferredAspectRatio != "" {
		doRules = append(doRules, fmt.Sprintf("Bevorzugtes Seitenverhältnis %s für konsistente Feed-Optik nutzen.", p.PreferredAspectRatio))
	}
	if p.Tone != "" {
		doRules = append(doRules, fmt.Sprintf("Texte einheitlich im Ton „%s“ formulieren.", p.Tone))
		if strings.Contains(p.Tone, "per Du") {
			dontRules = append(dontRules, "Nicht zwischen Du- und Sie-Anrede wechseln.")
		} else if strings.Contains(p.Tone, "per Sie") {
			dontRules = append(dontRules, "Keine zu saloppe Umgangssprache oder plötzlichen Wechsel ins Du.")
		}
	}
	if p.EmojiUsage != "" {
		switch p.EmojiUsage {
		case "Keine":
			dontRules = append(dontRules, "Keine Emojis in den Captions verwenden.")
		case "Sparsam":
			doRules = append(doRules, "Emojis höchstens punktuell (maximal 1 pro Beitrag) einsetzen.")
			dontRules = append(dontRules, "Keine Emoji-Ketten am Satzende anhäufen.")
		case "Ausgewogen":
			doRules = append(doRules, "1–3 thematisch passende Emojis als Leseführung einsetzen.")
		case "Lebendig":
			doRules = append(doRules, "Lebendige, markenpassende Emojis gezielt zur Betonung nutzen.")
		}
	}
	if len(p.SignatureHashtags) > 0 {
		sample := p.SignatureHashtags
		if len(sample) > 5 {
			sample = sample[:5]
		}
		doRules = append(doRules, fmt.Sprintf("Wiederkehrende Kern-Hashtags gezielt einbinden (%s).", strings.Join(sample, " ")))
	}
	if notes != "" {
		doRules = append(doRules, "Manuelle Stilnotizen bei jeder Bild- und Textgenerierung berücksichtigen.")
	}
	if len(doRules) == 0 {
		doRules = append(doRules, "Klare visuelle Hierarchie und einheitliche Markenansprache in jedem Beitrag wahren.")
	}
	if len(dontRules) == 0 {
		dontRules = append(dontRules, "Keine generischen Stock-Klischees oder unruhige Textüberlagerungen im Bild verwenden.")
	}
	return doRules, dontRules
}
