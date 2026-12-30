package card

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/image/font/opentype"
	"golang.org/x/image/font/sfnt"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
)

func TestEmbeddedFontsParseAndCoverGermanGlyphs(t *testing.T) {
	if UsingFallbackFonts() {
		t.Fatalf("expected embedded SIL OFL fonts to load without fallback")
	}
	const requiredRunes = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789äöüÄÖÜß€„“–…·/:,-+%"
	var buf sfnt.Buffer
	for _, path := range FontFiles() {
		raw, err := embeddedFonts.ReadFile(path)
		if err != nil {
			t.Fatalf("read embedded font %s: %v", path, err)
		}
		f, err := opentype.Parse(raw)
		if err != nil {
			t.Fatalf("parse embedded font %s: %v", path, err)
		}
		var missing []string
		for _, r := range requiredRunes {
			idx, err := f.GlyphIndex(&buf, r)
			if err != nil || idx == 0 {
				missing = append(missing, string(r))
			}
		}
		if len(missing) > 0 {
			t.Errorf("font %s is missing glyphs: %v", path, missing)
		}
	}
}

func TestStripEmojisPreservesGermanAndNewlines(t *testing.T) {
	in := "Neu 🚀: ÄÖÜ äöüß 1,98 € „schnell“ – inkl. DDoS-Schutz!\nZweite Zeile ✅🔥"
	got := StripEmojis(in)
	for _, want := range []string{"ÄÖÜ", "äöüß", "1,98 €", "„schnell“", "–", "\nZweite Zeile"} {
		if !strings.Contains(got, want) {
			t.Errorf("StripEmojis lost %q; got %q", want, got)
		}
	}
	for _, bad := range []rune{'🚀', '✅', '🔥'} {
		if strings.ContainsRune(got, bad) {
			t.Errorf("StripEmojis kept emoji %q in %q", bad, got)
		}
	}
}

func TestWrapTextCompoundsAndNewlines(t *testing.T) {
	fs, err := loadFonts()
	if err != nil {
		t.Fatalf("loadFonts: %v", err)
	}
	face := mustFace(fs.bodyRegular, 22)
	defer face.Close()

	// Explicit newline preserved.
	lines := wrapText(face, "Erste Zeile\nZweite Zeile", 600, 4)
	if len(lines) != 2 || lines[0] != "Erste Zeile" || lines[1] != "Zweite Zeile" {
		t.Fatalf("newline not preserved: %#v", lines)
	}

	// German compound with hyphen / en-dash / slash breaks cleanly at delimiter.
	compound := "Hochverfügbarkeits-Cluster/DDoS–Schutz-Architektur"
	wrapped := wrapText(face, compound, 240, 4)
	if len(wrapped) < 2 {
		t.Fatalf("expected German compound to wrap across multiple lines, got %#v", wrapped)
	}
	for _, ln := range wrapped {
		if measureText(face, ln) > 240 {
			t.Errorf("wrapped line %q exceeds maxWidth 240 (got %d)", ln, measureText(face, ln))
		}
	}
}

func TestWCAGContrastSafeguard(t *testing.T) {
	// Default Zenit theme must already pass WCAG AA >= 4.5 for text/muted/subtle/onAccent.
	zenit := resolvePalette(DefaultZenitTheme())
	checks := []struct {
		name string
		fg   color.RGBA
		bg   color.RGBA
		min  float64
	}{
		{"text on surface", zenit.text, zenit.surface, 4.5},
		{"text on surfaceRaised", zenit.text, zenit.surfaceRaised, 4.5},
		{"muted on surface", zenit.muted, zenit.surface, 4.5},
		{"subtle on surface", zenit.subtle, zenit.surface, 4.5},
		{"accentText on surface", zenit.accentText, zenit.surface, 4.5},
		{"onAccent on accent", zenit.onAccent, zenit.accent, 4.5},
	}
	for _, c := range checks {
		ratio := ContrastRatio(c.fg, c.bg)
		if ratio < c.min {
			t.Errorf("Zenit default %s contrast = %.2f, want >= %.2f", c.name, ratio, c.min)
		}
	}

	// Custom light theme with deliberately poor low-contrast text gets auto-corrected.
	lightBS := &domain.BrandStyleProfile{
		ColorRoles: &domain.BrandColorRoles{
			Background: "#f8fafc",
			Surface:    "#ffffff",
			Accent:     "#facc15", // bright yellow — white text would fail contrast!
			Text:       "#e2e8f0", // very light gray on white — fails contrast!
		},
	}
	lightTheme := ThemeFromBrandStyle(DefaultZenitTheme(), lightBS)
	lp := resolvePalette(lightTheme)
	if !lp.isLight {
		t.Fatalf("expected light theme detection")
	}
	if r := ContrastRatio(lp.text, lp.surface); r < 4.5 {
		t.Errorf("light theme text contrast = %.2f, want >= 4.5", r)
	}
	if r := ContrastRatio(lp.onAccent, lp.accent); r < 4.5 {
		t.Errorf("light theme onAccent contrast = %.2f, want >= 4.5", r)
	}
	if r := ContrastRatio(lp.muted, lp.surface); r < 4.5 {
		t.Errorf("light theme muted contrast = %.2f, want >= 4.5", r)
	}
}

func TestRenderAllTemplatesAndAspectRatios(t *testing.T) {
	specs := map[string]Spec{
		TemplateChangelog: {
			Template:      TemplateChangelog,
			Version:       "v2.4.0",
			ChangelogSlug: "2026-12-update",
			Headline:      "Schnellere Backups & neue Mod-Verwaltung",
			Subline:       "Alle Änderungen für dein Panel und deine Game-Server im Überblick.",
			Entries: []ChangelogEntry{
				{Category: "Neu", Text: "Inkrementelle NVMe-Snapshots mit 1-Klick-Wiederherstellung"},
				{Category: "Verbessert", Text: "SFTP-Durchsatz um bis zu 35 % gesteigert"},
				{Category: "Behoben", Text: "Zeitstempel in der Konsolen-Ansicht für MEZ/MESZ korrigiert"},
				{Category: "Sicherheit", Text: "TLS-1.3-Standard für alle API-Endpunkte verschärft"},
			},
			CTA: "Changelog lesen",
		},
		TemplateHardware: {
			Template: TemplateHardware,
			Headline: "Dedicated Performance in Frankfurt",
			Subline:  "Echte Eckdaten ohne Marketing-Floskeln.",
			Location: "Frankfurt am Main, DE · AS215364",
			Specs: []SpecItem{
				{Label: "CPU", Value: "Ryzen 9 9950X"},
				{Label: "Takt", Value: "bis 5,7 GHz"},
				{Label: "RAM", Value: "DDR5 ECC"},
				{Label: "NVMe", Value: "PCIe 5.0 RAID-1"},
				{Label: "Netz", Value: "10 Gbit/s"},
				{Label: "DDoS", Value: "L3–L7 Filter"},
			},
			CTA: "Server konfigurieren",
		},
		TemplatePricing: {
			Template:  TemplatePricing,
			Headline:  "Minecraft Hosting Starter",
			Subline:   "Ohne Mindestlaufzeit direkt startklar für Paper, Fabric oder Forge.",
			Price:     "ab 1,98 €",
			PriceUnit: "/ Monat",
			PriceNote: "inkl. MwSt. · monatlich kündbar · sofort aktiv",
			Highlights: []string{
				"Dedicated Ryzen-CPU-Leistung ohne verstecktes Overbooking",
				"Automatische tägliche Backups auf separatem Storage",
				"DDoS-Schutz dauerhaft inklusive",
			},
			CTA: "Tarif ansehen",
		},
		TemplateDiscount: {
			Template:    TemplateDiscount,
			Headline:    "Winter-Aktion auf Game-Server",
			Subline:     "Gilt für alle neuen Tarife ab 4 GB RAM.",
			MetricValue: "20 %",
			MetricLabel: "auf den ersten Monat",
			PromoCode:   "ZENIT20",
			ValidUntil:  "Gültig bis 31.12.2026",
			CTA:         "Code einlösen",
		},
		TemplateTip: {
			Template: TemplateTip,
			Headline: "TPS-Einbrüche bei Minecraft-Modpacks sauber beheben",
			Subline:  "Vier konkrete Schritte für ruhige 20 TPS auch mit vielen Spielern.",
			Highlights: []string{
				"Chunks vorab mit Chunky vorgenerieren, um IO-Spitzen zu vermeiden",
				"Aikar's Flags korrekt an den gebuchten RAM anpassen",
				"Mit Spark ein 60-Sekunden-Profil unter echter Last erstellen",
				"Sichtweite auf 8–10 Chunks begrenzen",
			},
			CTA: "Guide im Wiki",
		},
		TemplateStatus: {
			Template:     TemplateStatus,
			StatusKind:   "maintenance",
			StatusWindow: "29.12.2026 · 02:00–04:00 MEZ",
			Headline:     "Geplante Wartung am Standort Frankfurt",
			Subline:      "Wir aktualisieren den Core-Router für noch stabilere Latenzen.",
			Highlights: []string{
				"Kurze Unterbrechungen von unter 5 Minuten möglich",
				"Alle laufenden Server starten danach automatisch weiter",
			},
			CTA: "Statusseite",
		},
		TemplateSpotlight: {
			Template: TemplateSpotlight,
			Headline: "Neues Panel-Design mit „Dark-Tech“-Oberfläche",
			Subline:  "Weniger Ablenkung, klarere Zahlen und deutlich schnellere Navigation für deinen Alltag.",
			Highlights: []string{
				"Klare Monospace-Typografie für IPs, Ports und Ressourcen",
				"Vollständige Tastaturnavigation und verbesserte Kontraste",
				"Mobile Ansicht komplett überarbeitet",
			},
			CTA: "Jetzt ansehen",
		},
		TemplateQuote: {
			Template:    TemplateQuote,
			QuoteText:   "„Seit dem Wechsel zu Zenit laufen unsere Community-Events ohne einen einzigen spürbaren Lag.“",
			QuoteAuthor: "Lukas M.",
			QuoteRole:   "Admin · Nordlicht SMP (120 aktive Spieler)",
			CTA:         "Erfahrungen lesen",
		},
		TemplateEvent: {
			Template:       TemplateEvent,
			Badge:          "Oster-Wochenende",
			EventDateLabel: "3.–6. Apr. 2026",
			SeasonalTheme:  "easter",
			Headline:       "Vier Tage volle Power",
			HeadlineAccent: "für deinen Gameserver",
			Subline:        "Starte mit Freunden in neue Welten – mit Flex-Tarifen und Backups.",
			MetricValue:    "20 %",
			MetricLabel:    "Rabatt auf Flex",
			PromoCode:      "OSTERN26",
			Highlights:     []string{"NVMe-Speicher", "DDoS-Schutz", "Sofort startklar"},
			CTA:            "Jetzt starten",
		},
	}

	ratios := []string{"4:5", "1:1", "9:16", "16:9"}
	theme := DefaultZenitTheme()

	for _, tpl := range AllTemplates {
		baseSpec, ok := specs[tpl]
		if !ok {
			t.Fatalf("missing test spec for template %q", tpl)
		}
		for _, ar := range ratios {
			sp := baseSpec
			sp.AspectRatio = ar
			res, err := Render(sp, theme)
			if err != nil {
				t.Fatalf("Render(%s, %s): %v", tpl, ar, err)
			}
			wantW, wantH := DimensionsForAspectRatio(ar)
			if res.Width != wantW || res.Height != wantH {
				t.Errorf("Render(%s, %s) dims = %dx%d, want %dx%d", tpl, ar, res.Width, res.Height, wantW, wantH)
			}
			if res.MIMEType != "image/png" {
				t.Errorf("Render(%s, %s) mime = %q, want image/png", tpl, ar, res.MIMEType)
			}
			img, err := png.Decode(bytes.NewReader(res.Data))
			if err != nil {
				t.Fatalf("decode png (%s, %s): %v", tpl, ar, err)
			}
			if img.Bounds().Dx() != wantW || img.Bounds().Dy() != wantH {
				t.Errorf("decoded (%s, %s) bounds = %v, want %dx%d", tpl, ar, img.Bounds(), wantW, wantH)
			}
		}
	}

	// Alias "promo" normalizes to "discount".
	promoRes, err := Render(Spec{Template: "promo", AspectRatio: "4:5", MetricValue: "15 %", Headline: "Test"}, theme)
	if err != nil {
		t.Fatalf("Render(promo): %v", err)
	}
	if promoRes.Spec.Template != TemplateDiscount {
		t.Errorf("promo normalized to %q, want %q", promoRes.Spec.Template, TemplateDiscount)
	}

	// Header collision protection test (very long badge + very long brand name).
	longTheme := DefaultZenitTheme()
	longTheme.BrandName = "Zenit Hosting Infrastruktur GmbH Deutschland"
	if _, err := Render(Spec{
		Template:    TemplateChangelog,
		AspectRatio: "1:1",
		Badge:       "Sehr langes Changelog-Release-Badge",
		Version:     "v2026.12.28-rc1",
		Headline:    "Kollisionsschutz im Header",
		OutputMIME:  "image/jpeg",
	}, longTheme); err != nil {
		t.Fatalf("Render collision test: %v", err)
	}

	// Save visual inspection samples (not inside repo!).
	sampleDir := "/tmp/zenit-card-samples"
	if err := os.MkdirAll(sampleDir, 0o755); err == nil {
		for _, tpl := range AllTemplates {
			sp := specs[tpl]
			sp.AspectRatio = "4:5"
			if tpl == TemplateDiscount || tpl == TemplateChangelog {
				for _, ar := range []string{"4:5", "1:1", "9:16", "16:9"} {
					spCopy := sp
					spCopy.AspectRatio = ar
					if res, err := Render(spCopy, theme); err == nil {
						name := tpl + "-" + strings.ReplaceAll(ar, ":", "x") + ".png"
						_ = os.WriteFile(filepath.Join(sampleDir, name), res.Data, 0o644)
					}
				}
				continue
			}
			if res, err := Render(sp, theme); err == nil {
				_ = os.WriteFile(filepath.Join(sampleDir, tpl+"-4x5.png"), res.Data, 0o644)
			}
		}
		// One hybrid sample over a detailed server-rack/geometric scene so scrim clarity is visible.
		scene := image.NewRGBA(image.Rect(0, 0, 1080, 1350))
		fillRect(scene, scene.Bounds(), color.RGBA{18, 22, 34, 255})
		for gx := 0; gx < 1080; gx += 135 {
			fillRect(scene, image.Rect(gx, 0, gx+2, 1350), color.RGBA{72, 84, 118, 255})
		}
		for gy := 0; gy < 1350; gy += 90 {
			fillRect(scene, image.Rect(0, gy, 1080, gy+2), color.RGBA{60, 70, 98, 255})
		}
		// Bright server rack indicator bays and diagonal light beams.
		for row := 0; row < 12; row++ {
			ry := 60 + row*104
			fillRect(scene, image.Rect(90, ry, 480, ry+54), color.RGBA{46, 56, 82, 255})
			fillRect(scene, image.Rect(560, ry, 990, ry+54), color.RGBA{56, 42, 62, 255})
			for led := 0; led < 8; led++ {
				fillCircle(scene, float64(130+led*44), float64(ry+27), 8, color.RGBA{225, 45, 79, 255})
				fillCircle(scene, float64(600+led*48), float64(ry+27), 8, color.RGBA{108, 182, 255, 255})
			}
		}
		hybrid := specs[TemplateSpotlight]
		hybrid.AspectRatio = "4:5"
		hybrid.BackgroundImage = scene
		if res, err := Render(hybrid, theme); err == nil {
			_ = os.WriteFile(filepath.Join(sampleDir, "spotlight-hybrid-4x5.png"), res.Data, 0o644)
		}
	}

	// Render targeted @zenit.hosting Instagram v2 visual QA samples.
	igDir := "/tmp/zenit-card-ig-v2"
	if err := os.MkdirAll(igDir, 0o755); err == nil {
		igSamples := map[string]Spec{
			"zenit-flex-pricing-4x5.png": {
				Template:       TemplatePricing,
				AspectRatio:    "4:5",
				Category:       "ZENIT FLEX",
				Badge:          "Zenit Flex",
				Headline:       "Gameserver nach Stunde.",
				HeadlineAccent: "Mit Monatsdeckel.",
				Subline:        "Budget-Tarif mit 3 GB RAM am Standort Nürnberg. Erster Start 60 Minuten frei.",
				Price:          "0,038 €",
				PriceUnit:      "/ Std.",
				PriceNote:      "1,00 € / Monat Grundbetrag · gedeckelt bei 4,75 € / Monat",
				Specs: []SpecItem{
					{Label: "Grundbetrag", Value: "1,00 € / Monat"},
					{Label: "Monatsdeckel (3 GB RAM)", Value: "4,75 € / Monat", Featured: true},
					{Label: "RAM-Bereich", Value: "2 bis 16 GB DDR4 ECC"},
					{Label: "Anbindung & Speicher", Value: "1 Gbit/s · NVMe"},
				},
				Highlights: []string{
					"DDoS-Schutz inklusive",
					"3 Backups (30 Tage)",
					"Standort Nürnberg",
				},
				CTA: "Erster Start 60 Min. frei",
			},
			"zenit-flex-hardware-4x5.png": {
				Template:       TemplateHardware,
				AspectRatio:    "4:5",
				Category:       "TECHNIK",
				Badge:          "Zenit Flex",
				Headline:       "Zahlen statt Floskeln.",
				HeadlineAccent: "Aus Nürnberg.",
				Subline:        "Budget-Tarif mit 3 GB RAM. Stundenweise abgerechnet mit festem Monatsdeckel.",
				Specs: []SpecItem{
					{Label: "Stundenpreis", Value: "0,038 € / Std.", Subtext: "Im Budget-Tarif (3 GB RAM)"},
					{Label: "Monatsdeckel", Value: "4,75 € / Monat", Subtext: "1,00 € Grundbetrag inkl.", Featured: true},
					{Label: "RAM (Flex)", Value: "2 bis 16 GB", Subtext: "DDR4 ECC Arbeitsspeicher"},
					{Label: "Speicher", Value: "NVMe-SSD", Subtext: "Schnelle Ladezeiten"},
					{Label: "Anbindung", Value: "1 Gbit/s", Subtext: "DDoS-Schutz inklusive"},
					{Label: "Backups", Value: "3 Backups", Subtext: "30 Tage Aufbewahrung"},
				},
				CTA: "Link in der Bio",
			},
			"changelog-4x5.png": {
				Template:       TemplateChangelog,
				AspectRatio:    "4:5",
				Version:        "v0.327",
				Badge:          "Changelog",
				Headline:       "Was sich geändert hat.",
				HeadlineAccent: "Kurz und klar.",
				Subline:        "Alle Neuerungen direkt im Überblick.",
				Entries: []ChangelogEntry{
					{Category: "Neu", Text: "Öffentliches Changelog unter zenit-hosting.de/changelog"},
					{Category: "Verbessert", Text: "Schnellere Server-Installation und stabilere Updates"},
					{Category: "Behoben", Text: "Filter und Datumsanzeige in der Admin-Übersicht"},
					{Category: "Sicherheit", Text: "Striktere Token-Prüfung auf allen Integrations-Pfaden"},
				},
				CTA: "Weiterwischen",
			},
			"discount-4x5.png": {
				Template:       TemplateDiscount,
				AspectRatio:    "4:5",
				Category:       "AKTION",
				Badge:          "Aufladebonus",
				Headline:       "Mehr Guthaben.",
				HeadlineAccent: "Automatisch dazu.",
				Subline:        "Bei jeder Aufladung ab 50,00 € direkt auf deinem Konto.",
				MetricValue:    "+20 %",
				MetricLabel:    "Bonus ab 50,00 € Aufladung",
				Highlights:     []string{"ab 10,00 € +5 %", "ab 25,00 € +15 %", "Kein Code nötig"},
				CTA:            "Link in der Bio",
			},
			"tip-4x5.png": {
				Template:       TemplateTip,
				AspectRatio:    "4:5",
				Category:       "WIKI",
				Badge:          "So geht's",
				Headline:       "Modpacks ohne FTP.",
				HeadlineAccent: "In drei Schritten.",
				Subline:        "Minecraft-Server direkt im Webinterface einrichten.",
				Highlights: []string{
					"Loader und Version direkt im Panel auswählen",
					"Modpack suchen und mit einem Klick installieren",
					"Server starten und Konsole live mitlesen",
				},
				CTA: "Guide im Wiki",
			},
			"spotlight-1x1.png": {
				Template:       TemplateSpotlight,
				AspectRatio:    "1:1",
				Category:       "GAMESERVER",
				Badge:          "Nürnberg",
				Headline:       "Eigener Gameserver.",
				HeadlineAccent: "In Minuten online.",
				Subline:        "Voller Zugriff auf Dateien, Mods und Konsole.",
				Highlights: []string{
					"DDR4 ECC und NVMe-Speicher ohne versteckte Gebühren",
					"1 Gbit/s Anbindung und DDoS-Schutz inklusive",
				},
				CTA: "Spiel wählen",
			},
		}
		for name, sp := range igSamples {
			if res, err := Render(sp, theme); err == nil {
				_ = os.WriteFile(filepath.Join(igDir, name), res.Data, 0o644)
			}
		}
	}
}

func TestRenderHybridBackgroundScrim(t *testing.T) {
	// Pure white background image must be darkened significantly by scrim so text stays legible.
	white := image.NewRGBA(image.Rect(0, 0, 400, 400))
	fillRect(white, white.Bounds(), color.RGBA{255, 255, 255, 255})

	res, err := Render(Spec{
		Template:        TemplateSpotlight,
		AspectRatio:     "1:1",
		Headline:        "Hybrid-Modus über hellem Foto",
		BackgroundImage: white,
	}, DefaultZenitTheme())
	if err != nil {
		t.Fatalf("Render hybrid: %v", err)
	}
	img, err := png.Decode(bytes.NewReader(res.Data))
	if err != nil {
		t.Fatalf("decode hybrid png: %v", err)
	}
	// Outer background pixel (top-left corner) should be dark due to ~78% #060608 scrim.
	r, g, b, _ := img.At(10, 10).RGBA()
	sample := color.RGBA{R: uint8(r >> 8), G: uint8(g >> 8), B: uint8(b >> 8), A: 255}
	whiteText := color.RGBA{0xf2, 0xf2, 0xf3, 255}
	if ratio := ContrastRatio(whiteText, sample); ratio < 4.5 {
		t.Errorf("hybrid scrim contrast = %.2f (bg=%v), want >= 4.5", ratio, sample)
	}
}

func TestSpecFromPrompt(t *testing.T) {
	sp := SpecFromPrompt("Release v3.1 🚀\nDas steckt im neuen Update.\n- Neu: Schnelleres Backup\n- Perf: Schnelleres SFTP\n- Behoben: Zeitzone\n- Security: TLS 1.3", "16:9", "changelog")
	if sp.Template != TemplateChangelog {
		t.Errorf("template = %q, want changelog", sp.Template)
	}
	if sp.Version != "v3.1" {
		t.Errorf("version = %q, want v3.1", sp.Version)
	}
	if sp.AspectRatio != "16:9" {
		t.Errorf("aspectRatio = %q, want 16:9", sp.AspectRatio)
	}
	if len(sp.Entries) != 4 || sp.Entries[0].Category != "Neu" || sp.Entries[1].Category != "Verbessert" || sp.Entries[2].Category != "Behoben" || sp.Entries[3].Category != "Sicherheit" {
		t.Errorf("unexpected changelog entries: %#v", sp.Entries)
	}
	if strings.Contains(sp.Headline, "🚀") {
		t.Errorf("expected emoji stripped from headline: %q", sp.Headline)
	}

	// Hardware extraction (Location + Label: Value specs).
	hw := SpecFromPrompt("Ryzen Performance\nStandort: Frankfurt am Main\n- CPU: Ryzen 9 9950X\n- RAM: DDR5 ECC\n- NVMe: PCIe 5.0", "4:5", "hardware")
	if hw.Location != "Frankfurt am Main" || len(hw.Specs) != 3 || hw.Specs[0].Label != "CPU" {
		t.Errorf("unexpected hardware spec: loc=%q specs=%#v", hw.Location, hw.Specs)
	}

	// Pricing extraction (Price + PriceUnit + PriceNote).
	pr := SpecFromPrompt("Starter Tarif\n- ab 1,98 € / Monat\n- inkl. MwSt. · monatlich kündbar\n- DDoS-Schutz inklusive", "4:5", "pricing")
	if pr.Price != "ab 1,98 €" || pr.PriceUnit != "/ Monat" || pr.PriceNote == "" || len(pr.Highlights) != 1 {
		t.Errorf("unexpected pricing spec: price=%q unit=%q note=%q hl=%#v", pr.Price, pr.PriceUnit, pr.PriceNote, pr.Highlights)
	}

	// Discount extraction (MetricValue + MetricLabel + PromoCode + ValidUntil).
	dc := SpecFromPrompt("Winter-Aktion\n20 % auf den ersten Monat\n- Code: ZENIT20\n- Gültig bis 31.12.2026", "4:5", "promo")
	if dc.Template != TemplateDiscount || dc.MetricValue != "20 %" || dc.PromoCode != "ZENIT20" || dc.ValidUntil != "Gültig bis 31.12.2026" {
		t.Errorf("unexpected discount spec: %#v", dc)
	}
}

func TestHardeningBoundsAndNilSafety(t *testing.T) {
	// coverResize handles nil source and zero/negative target dimensions safely.
	_ = coverResize(nil, 100, 100)
	_ = coverResize(image.NewRGBA(image.Rect(0, 0, 10, 10)), 0, 0)
	_ = coverResize(image.NewRGBA(image.Rect(0, 0, 10000, 1)), 10, 1000)

	// fillRectAlpha handles non-zero image Bounds().Min offsets safely.
	offset := image.NewRGBA(image.Rect(50, 50, 100, 100))
	fillRectAlpha(offset, image.Rect(40, 40, 110, 110), color.RGBA{255, 0, 0, 255}, 0.5)

	// fitEllipsis handles empty / zero maxWidth.
	fs, err := loadFonts()
	if err != nil {
		t.Fatalf("loadFonts: %v", err)
	}
	face := mustFace(fs.bodyRegular, 18)
	defer face.Close()
	if got := fitEllipsis(face, "Test", 0); got != "" {
		t.Errorf("fitEllipsis(maxWidth=0) = %q, want empty", got)
	}
	if got := fitEllipsis(face, "", 200); got != "" {
		t.Errorf("fitEllipsis(empty) = %q, want empty", got)
	}

	// wrapText with empty paragraphs never exceeds maxLines and always appends ellipsis when truncated.
	lines := wrapText(face, "a\n\nb\n\nc\n\nd", 200, 2)
	if len(lines) > 2 {
		t.Errorf("wrapText exceeded maxLines=2: %#v", lines)
	}
	if len(lines) == 0 || !strings.HasSuffix(lines[len(lines)-1], "…") {
		t.Errorf("expected truncated wrapText to end with ellipsis, got %#v", lines)
	}
}

func TestRenderLightBrandStyleHonorsAccentAndWCAGContrast(t *testing.T) {
	lightBS := &domain.BrandStyleProfile{
		ColorRoles: &domain.BrandColorRoles{
			Background: "#f8fafc",
			Surface:    "#ffffff",
			Accent:     "#2563eb", // blue accent — must NOT fall back to Zenit #ff2d4f
			Text:       "#e2e8f0", // poor contrast on white — Render must auto-darken to dark ink
		},
	}
	lightTheme := ThemeFromBrandStyle(DefaultZenitTheme(), lightBS)
	// Confirm Render's internal withDefaults does NOT clobber cleared derived tokens.
	wd := lightTheme.withDefaults(DefaultZenitTheme())
	if wd.SurfaceRaised != "" || wd.Border != "" || wd.AccentText != "" || wd.OnAccent != "" {
		t.Fatalf("withDefaults clobbered derived tokens: SurfaceRaised=%q Border=%q AccentText=%q OnAccent=%q",
			wd.SurfaceRaised, wd.Border, wd.AccentText, wd.OnAccent)
	}

	res, err := Render(Spec{
		Template:    TemplateSpotlight,
		AspectRatio: "1:1",
		Headline:    "Helles Theme Test",
		Subline:     "Dunkler Text auf weißem Hintergrund",
		CTA:         "Mehr erfahren",
	}, lightTheme)
	if err != nil {
		t.Fatalf("Render(lightTheme): %v", err)
	}
	img, err := png.Decode(bytes.NewReader(res.Data))
	if err != nil {
		t.Fatalf("decode lightTheme png: %v", err)
	}

	// Verify frame surface is white (#ffffff).
	fr, fg, fb, _ := img.At(120, 200).RGBA()
	surface := color.RGBA{R: uint8(fr >> 8), G: uint8(fg >> 8), B: uint8(fb >> 8), A: 255}
	if RelativeLuminance(surface) < 0.85 {
		t.Fatalf("expected light card surface, got %v", surface)
	}

	// Verify top accent bar uses custom blue (#2563eb), NOT Zenit crimson (#e11d48).
	// On the full-bleed poster design, the eyebrow tag fill/text and wordmark hyphen carry the custom accent.
	foundBlueAccent := false
	for y := 70; y < 700; y += 2 {
		for x := 70; x < 980; x += 2 {
			r, g, b, _ := img.At(x, y).RGBA()
			px := color.RGBA{R: uint8(r >> 8), G: uint8(g >> 8), B: uint8(b >> 8), A: 255}
			if int(px.B)-int(px.R) > 35 {
				foundBlueAccent = true
				break
			}
		}
		if foundBlueAccent {
			break
		}
	}
	if !foundBlueAccent {
		t.Errorf("expected custom blue accent pixels on light theme poster card")
	}

	// Scan the body headline band for dark ink pixels (contrast >= 4.5 against white surface).
	foundDarkText := false
	for y := 260; y < 700; y += 2 {
		for x := 100; x < 980; x += 2 {
			r, g, b, _ := img.At(x, y).RGBA()
			px := color.RGBA{R: uint8(r >> 8), G: uint8(g >> 8), B: uint8(b >> 8), A: 255}
			if ContrastRatio(px, surface) >= 4.5 && RelativeLuminance(px) < 0.2 {
				foundDarkText = true
				break
			}
		}
		if foundDarkText {
			break
		}
	}
	if !foundDarkText {
		t.Errorf("expected dark high-contrast text rendered on white surface (theme text clobbered?)")
	}
}

func TestSpecFromPromptV21(t *testing.T) {
	// URLs and hashtags stripped cleanly from lines and bullets.
	sp := SpecFromPrompt(
		"Zenit Flex Budget-Tarif https://zenit-hosting.de/flex #ZenitHosting #Gameserver\n- ab 0,038 € / Std.\n- Grundbetrag 1,00 € / Monat, gedeckelt bei 4,75 €\n- RAM-Bereich: 2 bis 16 GB DDR4 ECC #Flex\n- DDoS-Schutz inklusive https://zenit-hosting.de/preise",
		"4:5",
		"pricing",
	)
	if strings.Contains(sp.Headline, "http") || strings.Contains(sp.Headline, "#") {
		t.Errorf("headline leaked URL or hashtag: %q", sp.Headline)
	}
	if sp.Category != "ZENIT FLEX" {
		t.Errorf("category = %q, want ZENIT FLEX", sp.Category)
	}
	if sp.Price != "ab 0,038 €" || sp.PriceUnit != "/ Std." {
		t.Errorf("price/unit = %q %q", sp.Price, sp.PriceUnit)
	}
	if !strings.Contains(sp.PriceNote, "Grundbetrag") {
		t.Errorf("expected expanded PriceNote match, got %q", sp.PriceNote)
	}
	if len(sp.Specs) != 1 || sp.Specs[0].Label != "RAM-Bereich" || strings.Contains(sp.Specs[0].Value, "#") {
		t.Errorf("unexpected specs: %#v", sp.Specs)
	}
	if len(sp.Highlights) != 1 || strings.Contains(sp.Highlights[0], "http") {
		t.Errorf("unexpected highlights: %#v", sp.Highlights)
	}

	// Discount key:value spec extraction + category auto-detect.
	dc := SpecFromPrompt(
		"Aufladebonus sichern\n+20 % ab 50,00 €\n- ab 10,00 €: +5 % Bonus\n- ab 25,00 €: +15 % Bonus\n- Kein Code nötig",
		"4:5",
		"discount",
	)
	if dc.Category != "RABATTE" || len(dc.Specs) != 2 || len(dc.Highlights) != 1 {
		t.Errorf("unexpected discount v21 spec: cat=%q specs=%#v hl=%#v", dc.Category, dc.Specs, dc.Highlights)
	}

	// Spotlight key:value spec extraction + category auto-detect.
	sl := SpecFromPrompt(
		"Custom Discord Bots\nVier Laufzeiten sofort startklar.\n- TypeScript: Bun\n- JavaScript: Node.js\n- Standort: Nürnberg\n- DDoS-Schutz inklusive",
		"4:5",
		"spotlight",
	)
	if sl.Category != "DISCORD BOTS" || sl.Location != "Nürnberg" || len(sl.Specs) != 2 || len(sl.Highlights) != 1 {
		t.Errorf("unexpected spotlight v21 spec: cat=%q loc=%q specs=%#v hl=%#v", sl.Category, sl.Location, sl.Specs, sl.Highlights)
	}

	// Category auto-detect for Minecraft & Sicherheit.
	if got := autoCategoryFromPrompt("Minecraft-Server mit PaperMC"); got != "MINECRAFT" {
		t.Errorf("minecraft category = %q", got)
	}
	if got := autoCategoryFromPrompt("2FA im Konto aktivieren"); got != "SICHERHEIT" {
		t.Errorf("security category = %q", got)
	}

	// Markdown stripping, [label](url), numbered & emoji bullets, timestamp skip, long paragraph split.
	md := SpecFromPrompt(
		"## **Minecraft-Server** in 5 Minuten [Wiki](https://zenit-hosting.de/wiki)\n1. Loader direkt im Panel wählen\n✅ Modpack per Klick installieren\n→ Starten und loslegen",
		"4:5",
		"tip",
	)
	if strings.Contains(md.Headline, "#") || strings.Contains(md.Headline, "*") || strings.Contains(md.Headline, "[") || strings.Contains(md.Headline, "http") {
		t.Errorf("markdown/link leaked in headline: %q", md.Headline)
	}
	if len(md.Highlights) != 3 {
		t.Errorf("expected 3 numbered/emoji bullets parsed, got %#v", md.Highlights)
	}

	tsSpecs, tsRem, _ := extractKeyValueSpecs([]string{"Wartung: 02:00 bis 04:00 Uhr", "RAM: 16 GB DDR4 ECC", "Hinweis: Bitte erst die Welt sichern, damit beim Neustart nichts verloren geht."}, 5)
	if len(tsSpecs) != 1 || tsSpecs[0].Label != "RAM" || len(tsRem) != 2 {
		t.Errorf("unexpected timestamp/prose filter: specs=%#v rem=%#v", tsSpecs, tsRem)
	}

	q := SpecFromPrompt("Echte Zahlen statt Werbesprechen.\nGrundbetrag im Monat und fester Monatsdeckel für alle Flex-Server weltweit.", "4:5", "quote")
	if q.QuoteAuthor != "" || !strings.Contains(q.QuoteText, "Grundbetrag") {
		t.Errorf("expected long second line merged into QuoteText, got author=%q text=%q", q.QuoteAuthor, q.QuoteText)
	}

	// Category priority: promo/rabatt beats generic DDoS-Schutz mention.
	if got := autoCategoryFromPrompt("Zwei Rabattaktionen aktiv mit DDoS-Schutz inklusive."); got != "RABATTE" {
		t.Errorf("expected RABATTE above SICHERHEIT, got %q", got)
	}

	// Pricing without € price falls back to discount when % or promo keyword exists;
	// post-bullet prose never hijacks Subline or pills.
	fb := SpecFromPrompt(
		"Bei Zenit-Hosting sind zwei Rabattaktionen aktiv: 10 % Dev-Aktion und 15 % VIP-Pool.\nOb du einen Gameserver mit DDoS-Schutz suchst.\n\nWenn du Fragen hast, hilft unser Support direkt weiter.",
		"4:5",
		"pricing",
	)
	if fb.Template != TemplateDiscount {
		t.Errorf("expected pricing->discount fallback, got %q", fb.Template)
	}
	if fb.Category != "RABATTE" {
		t.Errorf("expected RABATTE category, got %q", fb.Category)
	}
	if len(fb.Highlights) != 0 {
		t.Errorf("expected long prose paragraph NOT dumped into highlights pills, got %#v", fb.Highlights)
	}
	if fb.CTA == "" {
		t.Errorf("expected default footer CTA set")
	}

	// Post-bullet closing paragraph must NOT overwrite Subline on tip cards.
	tip := SpecFromPrompt(
		"Mit vier Schritten installierst du Mods sicher auf deinem Minecraft-Server.\n\n1. Backup vor jeder Änderung erstellen: Sichere deine Welt und Configs.\n2. Quellen prüfen: Lade Mods nur von offiziellen Seiten.\n\nAuf unseren Gameservern in Deutschland unterstützen dich automatische Backups.",
		"4:5",
		"tip",
	)
	if strings.Contains(tip.Subline, "automatische Backups") {
		t.Errorf("post-bullet closing prose leaked into tip Subline: %q", tip.Subline)
	}
	if len(tip.Highlights) != 2 || tip.CTA != "Guide im Wiki" {
		t.Errorf("unexpected tip highlights/CTA: hl=%#v cta=%q", tip.Highlights, tip.CTA)
	}
}

func TestRenderV21TemplatesWithSpecsAndHighlights(t *testing.T) {
	theme := DefaultZenitTheme()
	cases := []struct {
		name string
		spec Spec
	}{
		{
			name: "discount-with-specs",
			spec: Spec{
				Template:       TemplateDiscount,
				AspectRatio:    "4:5",
				Category:       "RABATTE",
				Badge:          "Aufladebonus",
				Headline:       "Guthaben aufladen.",
				HeadlineAccent: "Bonus erhalten.",
				MetricValue:    "+20 %",
				MetricLabel:    "Bonus ab 50,00 € Aufladung",
				Specs: []SpecItem{
					{Label: "ab 10,00 €", Value: "+5 % Bonus"},
					{Label: "ab 25,00 €", Value: "+15 % Bonus"},
					{Label: "ab 50,00 €", Value: "+20 % Bonus", Featured: true},
				},
				Highlights: []string{"Kein Gutscheincode nötig", "Direkt im Guthaben"},
			},
		},
		{
			name: "spotlight-with-specs",
			spec: Spec{
				Template:       TemplateSpotlight,
				AspectRatio:    "4:5",
				Category:       "DISCORD BOTS",
				Badge:          "Bot-Hosting",
				Headline:       "Custom Discord Bots.",
				HeadlineAccent: "Vier Laufzeiten.",
				Specs: []SpecItem{
					{Label: "TypeScript / JS", Value: "Bun"},
					{Label: "JavaScript", Value: "Node.js"},
					{Label: "Python", Value: "Python"},
					{Label: "Java", Value: "Java / JDA", Featured: true},
				},
				Highlights: []string{"NVMe & DDR4 ECC", "DDoS-Schutz inklusive"},
			},
		},
		{
			name: "tip-with-specs",
			spec: Spec{
				Template:    TemplateTip,
				AspectRatio: "4:5",
				Category:    "SICHERHEIT",
				Badge:       "Anleitung",
				Headline:    "Konto absichern.",
				Highlights:  []string{"2FA aktivieren", "QR-Code scannen", "Recovery-Codes sichern"},
				Specs:       []SpecItem{{Label: "Aufwand", Value: "unter 2 Min.", Featured: true}},
			},
		},
		{
			name: "quote-with-highlights",
			spec: Spec{
				Template:    TemplateQuote,
				AspectRatio: "4:5",
				Category:    "PRINZIP",
				Badge:       "Zenit Hosting",
				QuoteText:   "Echte Zahlen statt Werbeversprechen.",
				QuoteAuthor: "Zenit Hosting",
				QuoteRole:   "Standort Nürnberg",
				Highlights:  []string{"DDR4 ECC & NVMe", "DDoS-Schutz inklusive"},
			},
		},
	}
	for _, tc := range cases {
		res, err := Render(tc.spec, theme)
		if err != nil {
			t.Fatalf("Render(%s): %v", tc.name, err)
		}
		if res.Width != 1080 || res.Height != 1350 || len(res.Data) == 0 {
			t.Errorf("Render(%s) unexpected result: %dx%d bytes=%d", tc.name, res.Width, res.Height, len(res.Data))
		}
		if _, err := png.Decode(bytes.NewReader(res.Data)); err != nil {
			t.Fatalf("decode png (%s): %v", tc.name, err)
		}
	}
}
