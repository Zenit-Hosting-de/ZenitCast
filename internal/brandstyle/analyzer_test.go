package brandstyle

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"strings"
	"testing"
	"time"
)

func makeSolidPNG(t *testing.T, w, h int, c color.RGBA, cornerWhite bool) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			px := c
			if cornerWhite && x < w/8 && y < h/8 {
				px = color.RGBA{R: 252, G: 252, B: 252, A: 255}
			}
			img.SetRGBA(x, y, px)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	return buf.Bytes()
}

func makeTwoToneJPEG(t *testing.T, w, h int, left, right color.RGBA) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			if x < w*3/5 {
				img.SetRGBA(x, y, left)
			} else {
				img.SetRGBA(x, y, right)
			}
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 95}); err != nil {
		t.Fatalf("encode jpeg: %v", err)
	}
	return buf.Bytes()
}

func TestAnalyzeImages_ColorPaletteMoodAndAspectRatio(t *testing.T) {
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)

	// 4:5 portrait bright airy image with dusty blue + near-white corner filtered out.
	portraitPosts := []FetchedPost{
		{
			ID:         "ig-1",
			MediaType:  "image",
			Caption:    "Klarer Start in die Woche mit ruhigem Design.",
			ImageBytes: makeSolidPNG(t, 400, 500, color.RGBA{R: 182, G: 206, B: 224, A: 255}, true),
			Likes:      120,
			Comments:   10,
			Timestamp:  now,
		},
		{
			ID:         "ig-2",
			MediaType:  "carousel",
			Caption:    "Sanfte Töne für deinen Feed.",
			ImageBytes: makeTwoToneJPEG(t, 800, 1000, color.RGBA{R: 215, G: 205, B: 192, A: 255}, color.RGBA{R: 170, G: 195, B: 210, A: 255}),
			Likes:      80,
			Comments:   5,
			Timestamp:  now.Add(-time.Hour),
		},
	}

	p := Analyze(portraitPosts, "Skandinavisch klar", now)
	if p.AnalyzedImages != 2 {
		t.Fatalf("expected 2 analyzed images, got %d", p.AnalyzedImages)
	}
	if p.PreferredAspectRatio != "4:5" {
		t.Fatalf("expected aspect ratio 4:5, got %q", p.PreferredAspectRatio)
	}
	if !strings.Contains(p.Composition, "4:5") {
		t.Fatalf("expected composition to mention 4:5, got %q", p.Composition)
	}
	if p.LightingMood != "Hell & luftig" {
		t.Fatalf("expected lighting mood 'Hell & luftig', got %q", p.LightingMood)
	}
	if len(p.ColorPalette) == 0 || len(p.ColorPalette) > 5 {
		t.Fatalf("expected 1..5 colors in palette, got %v", p.ColorPalette)
	}
	for _, hex := range p.ColorPalette {
		if len(hex) != 7 || hex[0] != '#' {
			t.Fatalf("invalid hex color %q", hex)
		}
		if hex == "#FCFCFC" || hex == "#FFFFFF" || hex == "#000000" {
			t.Fatalf("near-white/black should be filtered out, got %q", hex)
		}
	}
	if p.PreferredMediaKind != "image" {
		t.Fatalf("expected preferredMediaKind 'image', got %q", p.PreferredMediaKind)
	}
	if !strings.Contains(p.VisualStyle, "Skandinavisch klar") {
		t.Fatalf("expected visual style to include style notes, got %q", p.VisualStyle)
	}

	// 16:9 dark high-contrast image with deep charcoal/red contrast.
	landscapeDark := []FetchedPost{
		{
			ID:         "yt-1",
			MediaType:  "video",
			Caption:    "Abendlicht.",
			ImageBytes: makeTwoToneJPEG(t, 1280, 720, color.RGBA{R: 30, G: 32, B: 38, A: 255}, color.RGBA{R: 185, G: 60, B: 50, A: 255}),
			Likes:      500,
			Comments:   40,
			Timestamp:  now,
		},
		{
			ID:         "yt-2",
			MediaType:  "image",
			Caption:    "Still.",
			ImageBytes: makeSolidPNG(t, 640, 360, color.RGBA{R: 40, G: 44, B: 52, A: 255}, false),
			Likes:      10,
			Comments:   1,
			Timestamp:  now,
		},
	}

	dark := Analyze(landscapeDark, "", now)
	if dark.PreferredAspectRatio != "16:9" {
		t.Fatalf("expected aspect ratio 16:9, got %q", dark.PreferredAspectRatio)
	}
	if dark.LightingMood != "Dunkel & kontrastreich" {
		t.Fatalf("expected 'Dunkel & kontrastreich', got %q", dark.LightingMood)
	}
	if dark.PreferredMediaKind != "video" {
		t.Fatalf("expected video to win by engagement weight, got %q", dark.PreferredMediaKind)
	}
}

func TestAnalyzeImages_DeduplicatesCloseShadesAndSaturatedMood(t *testing.T) {
	now := time.Now().UTC()
	// Two very similar oranges plus one vibrant teal.
	posts := []FetchedPost{
		{
			ID:         "1",
			MediaType:  "image",
			ImageBytes: makeTwoToneJPEG(t, 400, 400, color.RGBA{R: 230, G: 110, B: 20, A: 255}, color.RGBA{R: 20, G: 180, B: 170, A: 255}),
		},
		{
			ID:         "2",
			MediaType:  "image",
			ImageBytes: makeSolidPNG(t, 400, 400, color.RGBA{R: 235, G: 115, B: 25, A: 255}, false),
		},
	}
	p := Analyze(posts, "", now)
	if p.LightingMood != "Kräftig & farbstark" {
		t.Fatalf("expected 'Kräftig & farbstark', got %q", p.LightingMood)
	}
	if p.PreferredAspectRatio != "1:1" {
		t.Fatalf("expected '1:1', got %q", p.PreferredAspectRatio)
	}
	if len(p.ColorPalette) != 2 {
		t.Fatalf("expected close orange shades to merge leaving 2 colors, got %v", p.ColorPalette)
	}
}

func TestAnalyzeCaptions_DuSieEmojiCTAAndHashtags(t *testing.T) {
	now := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)

	duPosts := []FetchedPost{
		{
			ID:        "p1",
			MediaType: "image",
			Caption:   "Hol dir jetzt deinen neuen Guide! 🚀✨ Wie gefällt dir das Design? Schreib es in die Kommentare #Branding #branding #DesignTipps #Minimalismus",
			Likes:     200,
			Comments:  50, // engagement = 300
			Timestamp: now,
		},
		{
			ID:        "p2",
			MediaType: "image",
			Caption:   "Hast du schon deine Farben festgelegt? Speicher dir den Beitrag für später! 💡 #DesignTipps #ContentMarketing",
			Likes:     100,
			Comments:  10, // engagement = 120
			Timestamp: now.Add(-time.Hour),
		},
		{
			ID:        "p3",
			MediaType: "image",
			Caption:   "Kurzer Tipp für euch: Link in Bio! #LowReach",
			Likes:     5,
			Comments:  0, // engagement = 5
			Timestamp: now.Add(-2 * time.Hour),
		},
	}

	du := Analyze(duPosts, "", now)
	if !strings.Contains(du.Tone, "per Du") {
		t.Fatalf("expected Du tone, got %q", du.Tone)
	}
	if du.EmojiUsage != "Sparsam" {
		t.Fatalf("expected emoji usage 'Sparsam' (3 emojis / 3 posts = 1.0), got %q", du.EmojiUsage)
	}
	if !strings.Contains(du.CTAStyle, "Kommentar") && !strings.Contains(du.CTAStyle, "Frage") && !strings.Contains(du.CTAStyle, "Speichern") {
		t.Fatalf("unexpected CTA style: %q", du.CTAStyle)
	}
	// #designtipps appears in p1 (300) + p2 (120) = 420 -> MUST rank #1!
	if len(du.SignatureHashtags) < 3 {
		t.Fatalf("expected >= 3 hashtags, got %v", du.SignatureHashtags)
	}
	if du.SignatureHashtags[0] != "#designtipps" {
		t.Fatalf("expected #designtipps first (deduped & engagement-weighted), got %v", du.SignatureHashtags)
	}
	if du.TopSamples[0].ID != "p1" || du.TopSamples[1].ID != "p2" {
		t.Fatalf("expected top samples ordered p1, p2, got %+v", du.TopSamples)
	}

	siePosts := []FetchedPost{
		{
			ID:        "s1",
			MediaType: "image",
			Caption:   "Entdecken Sie unsere neue Kollektion. Wir beraten Ihnen gerne persönlich zu Ihren Anforderungen. Weitere Informationen über den Link in Bio.",
			Likes:     50,
			Comments:  2,
			Timestamp: now,
		},
	}
	sie := Analyze(siePosts, "", now)
	if !strings.Contains(sie.Tone, "per Sie") {
		t.Fatalf("expected Sie tone, got %q", sie.Tone)
	}
	if sie.EmojiUsage != "Keine" {
		t.Fatalf("expected 'Keine' emoji usage, got %q", sie.EmojiUsage)
	}
	if !strings.Contains(sie.CTAStyle, "Link-Verweis") {
		t.Fatalf("expected 'Link-Verweis' CTA, got %q", sie.CTAStyle)
	}

	// Verify lively emoji density (> 3 per post).
	lively := Analyze([]FetchedPost{
		{ID: "e1", Caption: "Party heute! 🎉🔥🚀✨🙌 #Fun"},
	}, "", now)
	if lively.EmojiUsage != "Lebendig" {
		t.Fatalf("expected 'Lebendig' emoji usage, got %q", lively.EmojiUsage)
	}
}

func TestAnalyzeManual_FallbackAndJSONShape(t *testing.T) {
	now := time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC)
	profile := AnalyzeManual([]string{
		"  ",
		"So planst du deinen Feed entspannt vor! ✨ #ZenitCast #SocialMedia",
		"Welche Themen interessieren dich als Nächstes? Schreib es in die Kommentare! #ZenitCast",
	}, "Warme Erdtöne, minimalistische Fotografie", now)

	if profile.SourcePlatform != "manual" {
		t.Fatalf("expected sourcePlatform 'manual', got %q", profile.SourcePlatform)
	}
	if profile.SampleCount != 2 {
		t.Fatalf("expected 2 non-empty manual samples, got %d", profile.SampleCount)
	}
	if profile.AnalyzedImages != 0 {
		t.Fatalf("expected 0 analyzed images, got %d", profile.AnalyzedImages)
	}
	if !strings.Contains(profile.Tone, "per Du") {
		t.Fatalf("expected Du tone, got %q", profile.Tone)
	}
	if len(profile.SignatureHashtags) == 0 || profile.SignatureHashtags[0] != "#zenitcast" {
		t.Fatalf("expected #zenitcast first, got %v", profile.SignatureHashtags)
	}

	raw, err := json.Marshal(profile)
	if err != nil {
		t.Fatalf("marshal profile: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("unmarshal profile: %v", err)
	}
	for _, key := range []string{"sampleCount", "analyzedImages", "visualStyle", "colorPalette", "signatureHashtags", "doRules", "dontRules", "topSamples", "importedAt"} {
		if _, ok := m[key]; !ok {
			t.Fatalf("missing required JSON key %q in %s", key, string(raw))
		}
	}
}

func TestAnalyze_CorruptedImagesAndNegativeEngagement(t *testing.T) {
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	posts := []FetchedPost{
		{
			ID:         "corrupt",
			MediaType:  "image",
			Caption:    "Hallo Welt!",
			ImageBytes: []byte("not-a-valid-image"),
			Likes:      -10,
			Comments:   -5,
			Timestamp:  now,
		},
		{
			ID:         "valid",
			MediaType:  "image",
			Caption:    "Zweiter Beitrag.",
			ImageBytes: makeSolidPNG(t, 100, 100, color.RGBA{R: 120, G: 150, B: 180, A: 255}, false),
			Likes:      1,
			Comments:   0,
			Timestamp:  now.Add(-time.Hour),
		},
	}
	p := Analyze(posts, "", now)
	if p.AnalyzedImages != 1 {
		t.Fatalf("expected 1 valid analyzed image, got %d", p.AnalyzedImages)
	}
	if len(p.TopSamples) != 2 || p.TopSamples[0].ID != "valid" {
		t.Fatalf("expected valid post with positive engagement ranked first, got %+v", p.TopSamples)
	}
	if p.TopSamples[1].Likes != 0 || p.TopSamples[1].Comments != 0 {
		t.Fatalf("expected negative engagement clamped to 0, got %+v", p.TopSamples[1])
	}
}

func TestAnalyze_DecompressionBombAndURLSanitization(t *testing.T) {
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)

	// Minimal PNG header declaring 20000x20000 dimensions (> maxImageDimension / maxImagePixels).
	var bomb bytes.Buffer
	bomb.Write([]byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'})
	_ = binary.Write(&bomb, binary.BigEndian, uint32(13))
	bomb.WriteString("IHDR")
	_ = binary.Write(&bomb, binary.BigEndian, uint32(20000))
	_ = binary.Write(&bomb, binary.BigEndian, uint32(20000))
	bomb.Write([]byte{8, 2, 0, 0, 0, 0, 0, 0, 0})

	// Minimal PNG header declaring 4050x4000 = 16.2M pixels (> maxImagePixels, <= maxImageDimension).
	var pixelBomb bytes.Buffer
	pixelBomb.Write([]byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'})
	_ = binary.Write(&pixelBomb, binary.BigEndian, uint32(13))
	pixelBomb.WriteString("IHDR")
	_ = binary.Write(&pixelBomb, binary.BigEndian, uint32(4050))
	_ = binary.Write(&pixelBomb, binary.BigEndian, uint32(4000))
	pixelBomb.Write([]byte{8, 2, 0, 0, 0, 0, 0, 0, 0})

	// Minimal PNG header declaring 5000x100 (> maxImageDimension = 4096, < maxImagePixels).
	var wideBomb bytes.Buffer
	wideBomb.Write([]byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'})
	_ = binary.Write(&wideBomb, binary.BigEndian, uint32(13))
	wideBomb.WriteString("IHDR")
	_ = binary.Write(&wideBomb, binary.BigEndian, uint32(5000))
	_ = binary.Write(&wideBomb, binary.BigEndian, uint32(100))
	wideBomb.Write([]byte{8, 2, 0, 0, 0, 0, 0, 0, 0})

	posts := []FetchedPost{
		{ID: "dim-bomb", MediaType: "image", Permalink: "javascript:alert(1)", ImageBytes: bomb.Bytes(), Timestamp: now},
		{ID: "px-bomb", MediaType: "image", Permalink: "https://user:pass@example.com/p/2", ImageBytes: pixelBomb.Bytes(), Timestamp: now},
		{ID: "wide-bomb", MediaType: "image", Permalink: "https://example.com/p/wide", ImageBytes: wideBomb.Bytes(), Timestamp: now},
		{ID: "ok", MediaType: "image", Permalink: "https://example.com/p/3", Caption: "Clean post", Timestamp: now},
	}
	p := Analyze(posts, "", now)
	if p.AnalyzedImages != 0 {
		t.Fatalf("expected bomb images skipped, got analyzedImages=%d", p.AnalyzedImages)
	}
	permalinks := map[string]string{}
	for _, s := range p.TopSamples {
		permalinks[s.ID] = s.Permalink
	}
	if permalinks["dim-bomb"] != "" {
		t.Fatalf("expected javascript permalink stripped, got %q", permalinks["dim-bomb"])
	}
	if permalinks["px-bomb"] != "" {
		t.Fatalf("expected userinfo permalink stripped, got %q", permalinks["px-bomb"])
	}
	if permalinks["ok"] != "https://example.com/p/3" {
		t.Fatalf("expected valid https permalink kept, got %q", permalinks["ok"])
	}

	for _, badBase := range []string{
		"https://user:pass@mastodon.example",
		"http://:8080",
		"https://mastodon.example/has space",
	} {
		if _, err := normalizeBaseURL(badBase); err == nil {
			t.Errorf("normalizeBaseURL(%q) succeeded, want error", badBase)
		}
	}
}

func makeDarkTechCardPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	bg := color.RGBA{R: 15, G: 23, B: 42, A: 255}       // #0F172A dark slate border
	surface := color.RGBA{R: 38, G: 48, B: 68, A: 255}  // neutral elevated card
	accent := color.RGBA{R: 14, G: 165, B: 233, A: 255} // saturated cyan accent
	white := color.RGBA{R: 248, G: 250, B: 252, A: 255}

	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			c := bg
			if x >= w/6 && x < w*5/6 && y >= h/4 && y < h*3/4 {
				c = surface
			}
			// Centered high-contrast horizontal stripe band simulating headline/UI bars.
			if x >= w/4 && x < w*3/4 && y >= h*4/10 && y < h*5/10 {
				if (x/8)%2 == 0 {
					c = white
				} else {
					c = bg
				}
			}
			// Saturated accent badge inside the card.
			if x >= w/4 && x < w*3/4 && y >= h*58/100 && y < h*68/100 {
				c = accent
			}
			img.SetRGBA(x, y, c)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode dark tech card png: %v", err)
	}
	return buf.Bytes()
}

func makeBrightTexturedPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			// Deterministic pseudo-noise across a bright palette so flat ratio is low
			// and active color bucket count is high (photographic/detailed).
			seed := uint32(x*73856093) ^ uint32(y*19349663)
			r := uint8(170 + (seed % 75))
			g := uint8(165 + ((seed >> 5) % 80))
			b := uint8(160 + ((seed >> 11) % 85))
			if x < w/10 || x >= w*9/10 || y < h/10 || y >= h*9/10 {
				// Keep outer border clearly bright neutral.
				r, g, b = 240, 240, 238
			}
			img.SetRGBA(x, y, color.RGBA{R: r, G: g, B: b, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode bright textured png: %v", err)
	}
	return buf.Bytes()
}

func TestAnalyzeLayout_DarkTechUICard(t *testing.T) {
	now := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	posts := []FetchedPost{
		{
			ID:         "tech-1",
			MediaType:  "image",
			Caption:    "Neues Dashboard-Update.",
			ImageBytes: makeDarkTechCardPNG(t, 400, 500),
			Likes:      100,
			Comments:   5,
			Timestamp:  now,
		},
	}

	p := Analyze(posts, "", now)
	if p.ColorRoles == nil {
		t.Fatalf("expected non-nil ColorRoles")
	}
	if p.ColorRoles.Text != "#FFFFFF" {
		t.Fatalf("expected white WCAG text on dark bg, got %q (bg=%s)", p.ColorRoles.Text, p.ColorRoles.Background)
	}
	if p.ColorRoles.Background == "" || p.ColorRoles.Surface == "" || p.ColorRoles.Accent == "" {
		t.Fatalf("expected all ColorRoles populated, got %+v", p.ColorRoles)
	}
	if !strings.Contains(p.BackgroundStyle, "Dunkler") {
		t.Fatalf("expected dark BackgroundStyle, got %q", p.BackgroundStyle)
	}
	if p.LayoutPattern == "" {
		t.Fatalf("expected non-empty LayoutPattern")
	}
	if !strings.Contains(p.GraphicStyle, "UI-") && !strings.Contains(p.GraphicStyle, "Hybrid") {
		t.Fatalf("expected UI/graphic or hybrid GraphicStyle for tech card, got %q", p.GraphicStyle)
	}
	if !strings.Contains(p.ImagePromptGuide, p.ColorRoles.Background) || !strings.Contains(p.ImagePromptGuide, "4:5") {
		t.Fatalf("expected ImagePromptGuide to include bg hex & ratio, got %q", p.ImagePromptGuide)
	}
}

func TestAnalyzeLayout_BrightPhotographic(t *testing.T) {
	now := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	posts := []FetchedPost{
		{
			ID:         "photo-1",
			MediaType:  "image",
			Caption:    "Tageslicht-Porträt.",
			ImageBytes: makeBrightTexturedPNG(t, 320, 320),
			Likes:      50,
			Comments:   2,
			Timestamp:  now,
		},
	}

	p := Analyze(posts, "", now)
	if p.ColorRoles == nil {
		t.Fatalf("expected non-nil ColorRoles")
	}
	if p.ColorRoles.Text != "#111827" {
		t.Fatalf("expected dark WCAG text '#111827' on bright bg, got %q (bg=%s)", p.ColorRoles.Text, p.ColorRoles.Background)
	}
	if !strings.Contains(p.GraphicStyle, "Fotografisch") {
		t.Fatalf("expected photographic GraphicStyle for textured image, got %q", p.GraphicStyle)
	}
	if !strings.Contains(p.BackgroundStyle, "Heller") {
		t.Fatalf("expected light BackgroundStyle, got %q", p.BackgroundStyle)
	}
}

func TestAnalyzeMediaMix_ReelsExtraImagesAndTopSamples(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	slide := makeSolidPNG(t, 400, 500, color.RGBA{R: 50, G: 120, B: 200, A: 255}, false)
	posts := []FetchedPost{
		{
			ID:          "reel-1",
			MediaType:   "video",
			IsReel:      true,
			AspectRatio: "9:16",
			Caption:     "Kurzer Reel-Tipp.",
			Likes:       400,
			Comments:    30,
			Timestamp:   now,
		},
		{
			ID:          "car-1",
			MediaType:   "carousel",
			SlideCount:  4,
			Caption:     "Vier Schritte im Überblick.",
			ImageBytes:  makeSolidPNG(t, 400, 500, color.RGBA{R: 30, G: 40, B: 60, A: 255}, false),
			ExtraImages: [][]byte{slide, slide, slide}, // cap at 2 extra images
			Likes:       200,
			Comments:    10,
			Timestamp:   now.Add(-time.Hour),
		},
		{
			ID:         "img-1",
			MediaType:  "image",
			Caption:    "Einzelbild.",
			ImageBytes: makeSolidPNG(t, 400, 400, color.RGBA{R: 200, G: 210, B: 220, A: 255}, false),
			Likes:      50,
			Comments:   1,
			Timestamp:  now.Add(-2 * time.Hour),
		},
	}

	p := Analyze(posts, "", now)
	if p.ImageCount != 1 || p.VideoCount != 1 || p.CarouselCount != 1 {
		t.Fatalf("unexpected media mix counts: img=%d vid=%d car=%d", p.ImageCount, p.VideoCount, p.CarouselCount)
	}
	// Primary (car-1, img-1) + max 2 extra slides from car-1 = 4 analyzed images.
	if p.AnalyzedImages != 4 {
		t.Fatalf("expected 4 analyzed images (2 primary + 2 extra capped), got %d", p.AnalyzedImages)
	}
	if !strings.Contains(p.VideoStyle, "Reels") {
		t.Fatalf("expected VideoStyle to mention Reels, got %q", p.VideoStyle)
	}
	if p.VideoPromptGuide == "" {
		t.Fatalf("expected non-empty VideoPromptGuide")
	}
	if len(p.TopSamples) < 3 {
		t.Fatalf("expected 3 top samples, got %d", len(p.TopSamples))
	}
	if p.TopSamples[0].ID != "reel-1" || !p.TopSamples[0].IsReel || p.TopSamples[0].AspectRatio != "9:16" {
		t.Fatalf("expected reel-1 metadata on TopSamples[0], got %+v", p.TopSamples[0])
	}
	if p.TopSamples[1].ID != "car-1" || p.TopSamples[1].SlideCount != 4 || p.TopSamples[1].AspectRatio != "4:5" {
		t.Fatalf("expected car-1 slideCount/aspectRatio on TopSamples[1], got %+v", p.TopSamples[1])
	}
}

func TestAnalyzeLayout_NoImagesReturnsNilColorRoles(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	p := Analyze([]FetchedPost{
		{ID: "txt-1", MediaType: "text", Caption: "Nur Text.", Timestamp: now},
	}, "", now)
	if p.ColorRoles != nil {
		t.Fatalf("expected nil ColorRoles when no images analyzed, got %+v", p.ColorRoles)
	}
	if p.AnalyzedImages != 0 {
		t.Fatalf("expected 0 analyzed images, got %d", p.AnalyzedImages)
	}
}
