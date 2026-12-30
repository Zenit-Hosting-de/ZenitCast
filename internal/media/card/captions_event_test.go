package card

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"math"
	"os/exec"
	"strings"
	"testing"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
)

func TestBuildCaptionCues(t *testing.T) {
	t.Run("punctuation breaks and timing continuity", func(t *testing.T) {
		script := "Silvester steht vor der Tür! Starte deinen eigenen Gameserver mit Zenit Flex und stabilen Backups."
		cues := BuildCaptionCues(script, 0.35, 8.0)
		if len(cues) < 3 {
			t.Fatalf("expected >= 3 cues, got %d: %+v", len(cues), cues)
		}
		if cues[0].StartSec != 0.35 {
			t.Errorf("first cue start = %.2f, want 0.35", cues[0].StartSec)
		}
		if got := cues[len(cues)-1].EndSec; math.Abs(got-8.35) > 1e-6 {
			t.Errorf("last cue end = %.6f, want 8.35", got)
		}
		if !strings.HasSuffix(cues[0].Text, "!") {
			t.Errorf("expected first cue to break cleanly on sentence exclamation, got %q", cues[0].Text)
		}
		for i, c := range cues {
			if rc := len([]rune(c.Text)); rc == 0 || rc > captionMaxChunkRunes {
				t.Errorf("cue %d rune length %d out of 1..%d: %q", i, rc, captionMaxChunkRunes, c.Text)
			}
			if c.EndSec <= c.StartSec {
				t.Errorf("cue %d invalid interval: %.4f..%.4f", i, c.StartSec, c.EndSec)
			}
			if i > 0 && math.Abs(c.StartSec-cues[i-1].EndSec) > 1e-9 {
				t.Errorf("timing discontinuity between cue %d (end=%.6f) and %d (start=%.6f)", i-1, cues[i-1].EndSec, i, c.StartSec)
			}
		}
		if got := activeCaptionText(cues, 0.10); got != "" {
			t.Errorf("expected no cue during lead-in, got %q", got)
		}
		if got := activeCaptionText(cues, cues[0].StartSec); got != cues[0].Text {
			t.Errorf("at start of cue 0 got %q, want %q", got, cues[0].Text)
		}
		if got := activeCaptionText(cues, 0.50); got == "" {
			t.Errorf("expected active cue at 0.50s")
		}
		if got := activeCaptionText(cues, 8.36); got != "" {
			t.Errorf("expected no cue after end, got %q", got)
		}
	})

	t.Run("long German compound words hyphenated and unhyphenated", func(t *testing.T) {
		hyphenated := "Hochverfügbarkeits-Gameserver-Infrastruktur-Automatisierung läuft zuverlässig."
		cues := BuildCaptionCues(hyphenated, 0.2, 6.0)
		if len(cues) < 2 {
			t.Fatalf("expected hyphenated compound to split into >= 2 cues, got %+v", cues)
		}
		for i, c := range cues {
			if rc := len([]rune(c.Text)); rc > captionMaxChunkRunes {
				t.Errorf("hyphenated cue %d exceeds %d runes (%d): %q", i, captionMaxChunkRunes, rc, c.Text)
			}
		}
		joined := strings.Join(func() []string {
			out := make([]string, len(cues))
			for i, c := range cues {
				out[i] = c.Text
			}
			return out
		}(), " ")
		for _, part := range []string{"Hochverfügbarkeits-", "Gameserver-", "Infrastruktur-", "Automatisierung", "zuverlässig."} {
			if !strings.Contains(joined, part) {
				t.Errorf("compound segment %q lost in cues %q", part, joined)
			}
		}

		megaWord := "Donaudampfschifffahrtsgesellschaftskapitänsmützenhersteller startet heute."
		megaCues := BuildCaptionCues(megaWord, 0.0, 4.0)
		if len(megaCues) < 2 {
			t.Fatalf("expected mega-word + trailing words to produce >= 2 cues, got %+v", megaCues)
		}
		if rc := len([]rune(megaCues[0].Text)); rc > captionMaxChunkRunes {
			t.Errorf("unhyphenated mega-word cue exceeds %d runes (%d): %q", captionMaxChunkRunes, rc, megaCues[0].Text)
		}
		if !strings.HasSuffix(megaCues[0].Text, "…") {
			t.Errorf("expected clamped mega-word cue to end with ellipsis, got %q", megaCues[0].Text)
		}
		if !strings.Contains(megaCues[len(megaCues)-1].Text, "startet heute.") {
			t.Errorf("expected trailing words preserved, got %+v", megaCues)
		}
	})

	t.Run("empty invalid duration and negative lead-in guards", func(t *testing.T) {
		if got := BuildCaptionCues("", 0.3, 5.0); got != nil {
			t.Errorf("empty script = %+v, want nil", got)
		}
		if got := BuildCaptionCues("   \n\t  ", 0.3, 5.0); got != nil {
			t.Errorf("whitespace script = %+v, want nil", got)
		}
		if got := BuildCaptionCues("🚀🔥✨", 0.3, 5.0); got != nil {
			t.Errorf("emoji-only script = %+v, want nil", got)
		}
		if got := BuildCaptionCues("Hallo Welt.", 0.3, 0.05); got != nil {
			t.Errorf("too-short duration = %+v, want nil", got)
		}
		if got := BuildCaptionCues("Hallo Welt.", 0.3, math.NaN()); got != nil {
			t.Errorf("NaN duration = %+v, want nil", got)
		}
		cues := BuildCaptionCues("Hallo Zenit Community!", -2.0, 4.0)
		if len(cues) == 0 || cues[0].StartSec != 0 || math.Abs(cues[len(cues)-1].EndSec-4.0) > 1e-6 {
			t.Errorf("negative lead-in should clamp to 0..4.0, got %+v", cues)
		}
	})
}

func TestDrawReelCaptionBarSafeZoneAndContrast(t *testing.T) {
	fs, err := loadFonts()
	if err != nil {
		t.Fatalf("loadFonts: %v", err)
	}

	lightBS := &domain.BrandStyleProfile{
		ColorRoles: &domain.BrandColorRoles{
			Background: "#f8fafc",
			Surface:    "#ffffff",
			Accent:     "#facc15", // bright yellow accent
			Text:       "#e2e8f0", // deliberately low-contrast light gray
		},
	}
	themes := []struct {
		name  string
		theme Theme
	}{
		{"dark-zenit", DefaultZenitTheme()},
		{"light-custom", ThemeFromBrandStyle(DefaultZenitTheme(), lightBS)},
	}
	texts := []struct {
		name string
		text string
	}{
		{"short", "Frohe Ostern!"},
		{"standard", "Starte deinen Gameserver mit Zenit Flex."},
		{"long-german-compound", "Donaudampfschifffahrtsgesellschaftskapitänsmützenherstellungsbetrieb für Hochverfügbarkeitsclusterinfrastruktur"},
	}

	for _, th := range themes {
		p := resolvePalette(th.theme)
		accent := resolveSpecAccent(Spec{Template: TemplateEvent, SeasonalTheme: "newyear"}, p)

		// Verify WCAG contrast >= 4.5:1 for caption text on both dark and light themes.
		bg, _, pip, ink := captionBarColors(p, accent)
		if r := ContrastRatio(ink, bg); r < 4.5 {
			t.Errorf("%s: caption ink/bg contrast = %.2f, want >= 4.5", th.name, r)
		}
		blendedBg := mixRGBA(p.surface, bg, 0.94)
		if r := ContrastRatio(ink, blendedBg); r < 4.5 {
			t.Errorf("%s: caption ink/blendedBg contrast = %.2f, want >= 4.5", th.name, r)
		}
		if r := ContrastRatio(pip, bg); r < 3.0 {
			t.Errorf("%s: caption pip/bg contrast = %.2f, want >= 3.0", th.name, r)
		}

		// Test both standard reelLayoutMetrics and an oversized unclamped layoutMetrics.
		metricsList := []struct {
			name string
			m    layoutMetrics
		}{
			{"standard-reel", reelLayoutMetrics()},
			{"oversized-metrics", func() layoutMetrics {
				ov := reelLayoutMetrics()
				ov.contentX = 0
				ov.contentW = reelWidth
				return ov
			}()},
		}

		for _, ml := range metricsList {
			for _, tc := range texts {
				canvas := image.NewRGBA(image.Rect(0, 0, reelWidth, reelHeight))
				sentinel := color.RGBA{R: 0x22, G: 0x33, B: 0x44, A: 255}
				fillRect(canvas, canvas.Bounds(), sentinel)

				drawReelCaptionBar(canvas, ml.m, p, fs, accent, tc.text)

				minX, minY := reelWidth, reelHeight
				maxX, maxY := -1, -1
				painted := 0
				for y := 0; y < reelHeight; y++ {
					row := y * canvas.Stride
					for x := 0; x < reelWidth; x++ {
						off := row + x*4
						if canvas.Pix[off] != sentinel.R || canvas.Pix[off+1] != sentinel.G || canvas.Pix[off+2] != sentinel.B {
							painted++
							if x < minX {
								minX = x
							}
							if x > maxX {
								maxX = x
							}
							if y < minY {
								minY = y
							}
							if y > maxY {
								maxY = y
							}
						}
					}
				}
				if painted < 1000 {
					t.Fatalf("%s/%s/%s: expected visible caption pill, only %d pixels painted", th.name, ml.name, tc.name, painted)
				}
				if minX < 88 || maxX >= 928 {
					t.Errorf("%s/%s/%s: horizontal paint [%d..%d] breached Instagram Reels safe zone [88..928)", th.name, ml.name, tc.name, minX, maxX)
				}
				if minY < 1368 || maxY >= 1438 {
					t.Errorf("%s/%s/%s: vertical paint [%d..%d] breached Instagram Reels safe zone [1368..1438) (footer=%d bottom=%d)", th.name, ml.name, tc.name, minY, maxY, reelFooterLine, reelBottomY)
				}
			}
		}
	}
}

func TestResolveSpecAccentSeasonalContrast(t *testing.T) {
	darkPalette := resolvePalette(DefaultZenitTheme())
	lightTheme := ThemeFromBrandStyle(DefaultZenitTheme(), &domain.BrandStyleProfile{
		ColorRoles: &domain.BrandColorRoles{
			Background: "#ffffff",
			Surface:    "#ffffff",
			Accent:     "#e11d48",
			Text:       "#09090b",
		},
	})
	lightPalette := resolvePalette(lightTheme)

	seasonalThemes := []string{
		"easter",
		"christmas",
		"newyear",
		"halloween",
		"blackfriday",
		"summer",
		"gaming",
		"ostern",
		"weihnachten",
		"silvester",
		"black-friday",
		"",
	}
	for _, st := range seasonalThemes {
		spec := Spec{Template: TemplateEvent, SeasonalTheme: st}
		accDark := resolveSpecAccent(spec, darkPalette)
		if r := ContrastRatio(accDark, darkPalette.surface); r < 4.5 {
			t.Errorf("dark surface seasonal=%q accent=%s contrast=%.2f, want >= 4.5", st, ColorHex(accDark), r)
		}
		boxFill := mixRGBA(darkPalette.surface, accDark, 0.09)
		if r := ContrastRatio(EnsureContrast(accDark, boxFill, 4.5), boxFill); r < 4.5 {
			t.Errorf("dark metric box seasonal=%q contrast=%.2f, want >= 4.5", st, r)
		}

		accLight := resolveSpecAccent(spec, lightPalette)
		if r := ContrastRatio(accLight, lightPalette.surface); r < 4.5 {
			t.Errorf("light surface seasonal=%q accent=%s contrast=%.2f, want >= 4.5", st, ColorHex(accLight), r)
		}
	}

	// Explicit low-contrast EventAccent overrides must also be contrast-guarded.
	for _, hex := range []string{"#111111", "#1e3a8a", "#3b0764", "#facc15"} {
		spec := Spec{Template: TemplateEvent, EventAccent: hex}
		accDark := resolveSpecAccent(spec, darkPalette)
		if r := ContrastRatio(accDark, darkPalette.surface); r < 4.5 {
			t.Errorf("dark surface override=%s resolved=%s contrast=%.2f, want >= 4.5", hex, ColorHex(accDark), r)
		}
		accLight := resolveSpecAccent(spec, lightPalette)
		if r := ContrastRatio(accLight, lightPalette.surface); r < 4.5 {
			t.Errorf("light surface override=%s resolved=%s contrast=%.2f, want >= 4.5", hex, ColorHex(accLight), r)
		}
	}
}

func TestRenderEventCardAndSeasonalAccent(t *testing.T) {
	theme := DefaultZenitTheme()
	cases := []struct {
		name           string
		spec           Spec
		wantReelScenes int
	}{
		{
			name: "easter",
			spec: Spec{
				Template:       TemplateEvent,
				Badge:          "Oster-Wochenende",
				EventDateLabel: "3.–6. Apr. 2026",
				SeasonalTheme:  "easter",
				Headline:       "Vier Tage volle Power",
				HeadlineAccent: "für deinen Gameserver",
				Subline:        "Starte mit Freunden in neue Welten – mit Flex-Tarifen und Backups.",
				PromoCode:      "OSTERN26",
				ValidUntil:     "Gültig bis 06.04.2026",
				MetricValue:    "20 %",
				MetricLabel:    "Rabatt auf Zenit Flex",
				Highlights:     []string{"NVMe-Speicher", "DDoS-Schutz", "Sofort startklar"},
				CTA:            "Jetzt starten",
			},
			wantReelScenes: 4,
		},
		{
			name: "christmas",
			spec: Spec{
				Template:       TemplateEvent,
				Badge:          "Weihnachten",
				EventDateLabel: "24.–26. Dez. 2026",
				SeasonalTheme:  "christmas",
				Headline:       "Ruhige Feiertage.",
				HeadlineAccent: "Stabile Welten.",
				Subline:        "Unsere Systeme in Nürnberg laufen durchgehend überwacht für deine Community.",
				Specs: []SpecItem{
					{Label: "Standort", Value: "Nürnberg, DE"},
					{Label: "Backups", Value: "Automatisch täglich", Featured: true},
					{Label: "Anbindung", Value: "1 Gbit/s · DDoS-Schutz"},
				},
				Highlights: []string{"24/7 Monitoring", "NVMe & DDR4 ECC"},
				CTA:        "Frohe Weihnachten",
			},
			wantReelScenes: 4,
		},
		{
			name: "newyear",
			spec: Spec{
				Template:       TemplateEvent,
				Badge:          "Silvester",
				EventDateLabel: "31. Dez. 2026",
				SeasonalTheme:  "newyear",
				Headline:       "Danke für ein starkes Jahr.",
				HeadlineAccent: "Auf ein stabiles 2027.",
				Subline:        "Neue Features, volle Transparenz und starke Performance.",
				Highlights: []string{
					"Zenit Flex mit minutengenauer Abrechnung und Monatsdeckel",
					"Automatisierte Backups und DDoS-Schutz inklusive",
					"Direkter Support ohne Umwege",
				},
				CTA: "Auf 2027",
			},
			wantReelScenes: 4,
		},
		{
			name: "halloween",
			spec: Spec{
				Template:       TemplateEvent,
				Badge:          "Halloween-Nacht",
				EventDateLabel: "31. Okt. 2026",
				SeasonalTheme:  "halloween",
				Headline:       "Keine Angst vor Lags.",
				HeadlineAccent: "Nur vor Monstern.",
				Subline:        "Dedizierte Leistung für Horror-Modpacks und Community-Events.",
				MetricValue:    "15 %",
				MetricLabel:    "Event-Rabatt auf neue Server",
				PromoCode:      "SPOOKY15",
				Highlights:     []string{"Modpacks per Klick", "NVMe-SSDs"},
				CTA:            "Code einlösen",
			},
			wantReelScenes: 4,
		},
		{
			name: "blackfriday",
			spec: Spec{
				Template:       TemplateEvent,
				Badge:          "Black Friday",
				EventDateLabel: "27.–30. Nov. 2026",
				SeasonalTheme:  "blackfriday",
				Headline:       "Maximale Leistung.",
				HeadlineAccent: "Minimaler Preis.",
				Subline:        "Starke Hardware in Deutschland – jetzt zeitlich begrenzt reduziert.",
				MetricValue:    "-30 %",
				MetricLabel:    "auf den ersten Monat",
				PromoCode:      "BFZENIT30",
				ValidUntil:     "Gültig bis 30.11.2026",
				Specs: []SpecItem{
					{Label: "Speicher", Value: "NVMe-SSD"},
					{Label: "Arbeitsspeicher", Value: "DDR4 ECC", Featured: true},
				},
				Highlights: []string{"Sofort online", "Monatlich kündbar"},
				CTA:        "Angebot sichern",
			},
			wantReelScenes: 4,
		},
		{
			name: "zenit-live-promo",
			spec: Spec{
				Template:       TemplateEvent,
				Category:       "ZENIT AKTION",
				Badge:          "Live-Aktion",
				EventDateLabel: "Nur diese Woche",
				Headline:       "Zenit Flex starten.",
				HeadlineAccent: "60 Min. gratis testen.",
				Subline:        "Stundenweise abgerechnet mit festem Monatsdeckel am Standort Nürnberg.",
				MetricValue:    "+20 %",
				MetricLabel:    "Aufladebonus ab 50,00 €",
				Specs: []SpecItem{
					{Label: "Stundenpreis", Value: "0,038 € / Std."},
					{Label: "Monatsdeckel", Value: "4,75 € / Monat", Featured: true},
				},
				CTA: "Link in der Bio",
			},
			wantReelScenes: 3, // <=2 specs and no highlights -> clean 3-scene Reel
		},
	}

	for _, tc := range cases {
		for _, ar := range []string{"4:5", "9:16", "16:9"} {
			sp := tc.spec
			sp.AspectRatio = ar
			res, err := Render(sp, theme)
			if err != nil {
				t.Fatalf("Render(%s, %s): %v", tc.name, ar, err)
			}
			wantW, wantH := DimensionsForAspectRatio(ar)
			if res.Width != wantW || res.Height != wantH || len(res.Data) == 0 {
				t.Fatalf("Render(%s, %s) = %dx%d (%d bytes), want %dx%d", tc.name, ar, res.Width, res.Height, len(res.Data), wantW, wantH)
			}
			img, err := png.Decode(bytes.NewReader(res.Data))
			if err != nil {
				t.Fatalf("decode png (%s, %s): %v", tc.name, ar, err)
			}
			if img.Bounds().Dx() != wantW || img.Bounds().Dy() != wantH {
				t.Errorf("decoded (%s, %s) bounds = %v, want %dx%d", tc.name, ar, img.Bounds(), wantW, wantH)
			}
		}

		scenes, err := RenderReelScenes(tc.spec, theme)
		if err != nil {
			t.Fatalf("RenderReelScenes(%s): %v", tc.name, err)
		}
		if len(scenes) != tc.wantReelScenes {
			t.Errorf("RenderReelScenes(%s) scene count = %d, want %d", tc.name, len(scenes), tc.wantReelScenes)
		}
		for i, sc := range scenes {
			if sc.Bounds().Dx() != reelWidth || sc.Bounds().Dy() != reelHeight {
				t.Errorf("%s scene %d bounds = %v, want %dx%d", tc.name, i, sc.Bounds(), reelWidth, reelHeight)
			}
		}
	}

	for _, p := range []string{
		"Ostern 2026: Vier Tage volle Power für deinen Server",
		"Weihnachten bei Zenit-Hosting",
		"Silvester Rückblick und Jahreswechsel",
		"Halloween Horror-Modpack Event",
		"Black Friday Special auf Gameserver",
	} {
		if tpl := detectTemplateFromPrompt(p); tpl != TemplateEvent {
			t.Errorf("detectTemplateFromPrompt(%q) = %q, want %q", p, tpl, TemplateEvent)
		}
	}
}

func TestRenderReelWithCaptionsAndEventTemplate(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed")
	}
	spec := Spec{
		Template:       TemplateEvent,
		Badge:          "Silvester",
		EventDateLabel: "31. Dez. 2026",
		SeasonalTheme:  "newyear",
		Headline:       "Danke für ein starkes Jahr",
		HeadlineAccent: "auf ein stabiles 2027",
		Subline:        "Neue Welten, starke Performance und eine großartige Community.",
		PromoCode:      "NEWYEAR27",
		Highlights:     []string{"99,9 % Zielverfügbarkeit", "DDoS-Schutz", "Automatisierte Backups"},
	}
	cues := BuildCaptionCues("Danke für ein starkes Jahr mit Zenit Hosting. Auf ein stabiles Jahr 2027!", 0.35, 8.0)
	res, err := RenderReelWithOptions(context.Background(), spec, DefaultZenitTheme(), ReelOptions{
		TargetDurationSecs: 10.0,
		Audio:              ReelAudioOptions{Mode: ReelAudioVoiceoverBed},
		Captions:           cues,
	})
	if err != nil {
		t.Fatalf("RenderReelWithOptions event+captions: %v", err)
	}
	if res.Width != 1080 || res.Height != 1920 || len(res.Data) == 0 {
		t.Fatalf("unexpected reel output: %dx%d bytes=%d", res.Width, res.Height, len(res.Data))
	}
	assertReelMP4Metadata(t, res.Data)
}
