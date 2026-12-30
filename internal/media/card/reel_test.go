package card

import (
	"bytes"
	"context"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestRenderReelScenesAllTemplates(t *testing.T) {
	theme := DefaultZenitTheme()
	cases := map[string]Spec{
		TemplatePricing: {
			Template:       TemplatePricing,
			Category:       "ZENIT FLEX",
			Badge:          "Zenit Flex Budget",
			Headline:       "Gameserver nach Stunde.",
			HeadlineAccent: "Mit Monatsdeckel.",
			Subline:        "3 GB RAM in Deutschland. Erster Start 60 Minuten frei.",
			Price:          "0,038 €",
			PriceUnit:      "/ Std.",
			PriceNote:      "1,00 € / Monat + Deckel 4,75 € (§ 19 UStG)",
			Specs: []SpecItem{
				{Label: "Grundbetrag", Value: "1,00 € / Monat"},
				{Label: "Monatsdeckel", Value: "4,75 € / Monat", Featured: true},
				{Label: "RAM-Bereich", Value: "2 bis 16 GB ECC"},
				{Label: "Netz & Speicher", Value: "1 Gbit/s · NVMe"},
			},
			Highlights: []string{"DDoS-Schutz", "3 Backups", "Deutschland"},
			CTA:        "Link in der Bio",
		},
		TemplateHardware: {
			Template:       TemplateHardware,
			Category:       "TECHNIK",
			Badge:          "Hardware",
			Headline:       "Technik ohne Floskeln.",
			HeadlineAccent: "Aus Deutschland.",
			Subline:        "Klare Eckdaten für deinen Gameserver.",
			Specs: []SpecItem{
				{Label: "RAM", Value: "DDR4 ECC", Subtext: "Fehlerkorrektur"},
				{Label: "Speicher", Value: "NVMe", Subtext: "Schnelle Zugriffe", Featured: true},
				{Label: "Netz", Value: "1 Gbit/s", Subtext: "Stabile Anbindung"},
				{Label: "Schutz", Value: "DDoS-Schutz", Subtext: "Automatisch inklusive"},
				{Label: "Backups", Value: "2 bis 3", Subtext: "Automatische Sicherung"},
				{Label: "Standort", Value: "Deutschland", Subtext: "Rechenzentrum DE"},
			},
			CTA: "Tarife vergleichen",
		},
		TemplateTip: {
			Template:       TemplateTip,
			Category:       "MINECRAFT",
			Badge:          "Anleitung",
			Headline:       "Modpacks sicher testen.",
			HeadlineAccent: "In drei Schritten.",
			Subline:        "Schütze deine Spielwelt vor jedem Update.",
			Highlights: []string{
				"Backup vor jeder Änderung anlegen",
				"Loader und Version sauber prüfen",
				"Neue Mods einzeln testen und Logs lesen",
			},
			CTA: "Guide im Wiki",
		},
		TemplateSpotlight: {
			Template:       TemplateSpotlight,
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
			Highlights: []string{"NVMe & ECC", "DDoS-Schutz", "Deutschland"},
		},
		TemplateDiscount: {
			Template:       TemplateDiscount,
			Category:       "RABATTE",
			Badge:          "Aufladebonus",
			Headline:       "Guthaben aufladen.",
			HeadlineAccent: "Bonus erhalten.",
			MetricValue:    "+20 %",
			MetricLabel:    "Bonus ab 50,00 €",
			Specs: []SpecItem{
				{Label: "ab 10,00 €", Value: "+5 % Bonus"},
				{Label: "ab 50,00 €", Value: "+20 % Bonus", Featured: true},
			},
			Highlights: []string{"Nur Stripe", "Ohne Code"},
		},
		TemplateQuote: {
			Template:    TemplateQuote,
			Category:    "ZENIT FLEX",
			Badge:       "Transparenz",
			QuoteText:   "Grundbetrag im Monat, minutengenau abgerechneter Stundenpreis und fester Monatsdeckel.",
			QuoteAuthor: "Zenit Hosting",
			QuoteRole:   "Standort Deutschland",
			Highlights:  []string{"DDR4 ECC & NVMe", "DDoS-Schutz"},
		},
	}
	for name, sp := range cases {
		scenes, err := RenderReelScenes(sp, theme)
		if err != nil {
			t.Fatalf("RenderReelScenes(%s): %v", name, err)
		}
		if len(scenes) < 3 || len(scenes) > 4 {
			t.Fatalf("RenderReelScenes(%s) got %d scenes, want 3..4", name, len(scenes))
		}
		for i, sc := range scenes {
			if sc.Bounds().Dx() != 1080 || sc.Bounds().Dy() != 1920 {
				t.Errorf("%s scene %d bounds = %v, want 1080x1920", name, i, sc.Bounds())
			}
		}
	}

	// Save keyframe previews for visual QA inspection.
	sampleDir := "/tmp/zenit-reel-qa"
	if err := os.MkdirAll(sampleDir, 0o755); err == nil {
		scenes, err := RenderReelScenes(cases[TemplatePricing], theme)
		if err == nil {
			for i, sc := range scenes {
				var buf bytes.Buffer
				if err := png.Encode(&buf, sc); err == nil {
					_ = os.WriteFile(filepath.Join(sampleDir, "reel-pricing-scene-"+string(rune('1'+i))+".png"), buf.Bytes(), 0o644)
				}
			}
		}
	}
}

func TestRenderReelMP4WithFFmpeg(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed")
	}
	res, err := RenderReel(context.Background(), Spec{
		Template:       TemplatePricing,
		Category:       "ZENIT FLEX",
		Badge:          "Zenit Flex Budget",
		Headline:       "Gameserver nach Stunde.",
		HeadlineAccent: "Mit Monatsdeckel.",
		Subline:        "3 GB RAM in Deutschland. Erster Start 60 Minuten frei.",
		Price:          "0,038 €",
		PriceUnit:      "/ Std.",
		PriceNote:      "1,00 € / Monat + Deckel 4,75 € (§ 19 UStG)",
		Specs: []SpecItem{
			{Label: "Grundbetrag", Value: "1,00 € / Monat"},
			{Label: "Monatsdeckel", Value: "4,75 € / Monat", Featured: true},
			{Label: "RAM-Bereich", Value: "2 bis 16 GB ECC"},
			{Label: "Netz & Speicher", Value: "1 Gbit/s · NVMe"},
		},
		Highlights: []string{"DDoS-Schutz", "3 Backups", "Deutschland"},
		CTA:        "Link in der Bio",
	}, DefaultZenitTheme())
	if err != nil {
		t.Fatalf("RenderReel: %v", err)
	}
	if res.MIMEType != "video/mp4" || res.Width != 1080 || res.Height != 1920 {
		t.Fatalf("unexpected reel meta: %+v", res)
	}
	if res.DurationMS < 10000 || res.DurationMS > 15000 {
		t.Fatalf("unexpected reel duration: %dms (want 10000..15000)", res.DurationMS)
	}
	if len(res.Data) < 8 || string(res.Data[4:8]) != "ftyp" {
		t.Fatalf("missing ftyp MP4 header, len=%d", len(res.Data))
	}

	if ffprobe, err := exec.LookPath("ffprobe"); err == nil {
		tmp := filepath.Join(t.TempDir(), "test.mp4")
		if err := os.WriteFile(tmp, res.Data, 0o644); err != nil {
			t.Fatal(err)
		}
		out, err := exec.Command(ffprobe, "-v", "error", "-show_entries", "stream=codec_type,codec_name,width,height,pix_fmt,sample_rate", "-of", "csv=p=0", tmp).Output()
		if err != nil {
			t.Fatalf("ffprobe: %v", err)
		}
		info := string(out)
		for _, want := range []string{"h264", "1080,1920", "yuv420p", "aac", "48000"} {
			if !strings.Contains(info, want) {
				t.Errorf("ffprobe missing %q in:\n%s", want, info)
			}
		}
	}
}

func TestUpperDEAndReelTipContinuation(t *testing.T) {
	if got := upperDE("Außerdem"); got != "AUSSERDEM" {
		t.Fatalf("upperDE(Außerdem) = %q, want AUSSERDEM", got)
	}
	if got := upperDE("  zenit groß  "); got != "ZENIT GROSS" {
		t.Fatalf("upperDE(zenit groß) = %q, want ZENIT GROSS", got)
	}
	scenes, err := RenderReelScenes(Spec{
		Template:       TemplateTip,
		Category:       "MINECRAFT",
		Badge:          "Anleitung",
		Headline:       "Server sicher updaten.",
		HeadlineAccent: "In vier Schritten.",
		Highlights: []string{
			"Backup vor jeder Änderung anlegen",
			"Loader und Version prüfen",
			"Neue Mods einzeln testen",
			"Logs nach dem Start kontrollieren",
		},
		CTA: "Guide im Wiki",
	}, DefaultZenitTheme())
	if err != nil {
		t.Fatalf("RenderReelScenes(tip-4): %v", err)
	}
	if len(scenes) != 4 {
		t.Fatalf("got %d scenes, want 4", len(scenes))
	}
}
