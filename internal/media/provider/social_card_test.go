package provider

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"reflect"
	"testing"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/media/card"
)

func TestSocialCardProviderBasics(t *testing.T) {
	p := NewSocialCard(ProviderConfig{})
	if p.ID() != "social-card" {
		t.Fatalf("ID() = %q, want social-card", p.ID())
	}
	caps := p.Capabilities()
	if !hasKind(caps.Kinds, KindImage) || len(caps.Kinds) != 1 {
		t.Fatalf("unexpected kinds: %v", caps.Kinds)
	}
	authMode, models, err := p.TestConnection(context.Background())
	if err != nil || authMode != "none" || len(models) == 0 {
		t.Fatalf("TestConnection() = (%q, %v, %v)", authMode, models, err)
	}
}

func TestSocialCardGenerateFromSpecAndPrompt(t *testing.T) {
	p := NewSocialCard(ProviderConfig{})
	ctx := context.Background()

	// Structured cardSpec + brandStyle + cardTheme.
	out, err := p.GenerateImage(ctx, ImageRequest{
		Prompt:      "ignored when cardSpec is supplied",
		AspectRatio: "4:5",
		Params: map[string]any{
			"cardSpec": card.Spec{
				Template:   card.TemplatePricing,
				Headline:   "VPS Pro NVMe",
				Price:      "ab 4,98 €",
				PriceUnit:  "/ Monat",
				Highlights: []string{"4 vCPU Ryzen", "16 GB DDR5 ECC"},
				CTA:        "Jetzt starten",
			},
			"brandStyle": &domain.BrandStyleProfile{
				ColorRoles: &domain.BrandColorRoles{
					Accent: "#e11d48",
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("GenerateImage(cardSpec): %v", err)
	}
	if out.MIMEType != "image/png" || out.Width != 1080 || out.Height != 1350 {
		t.Fatalf("unexpected output meta: mime=%s %dx%d", out.MIMEType, out.Width, out.Height)
	}
	if out.Provider != "social-card" || out.CostHint != "social-card:local" {
		t.Fatalf("unexpected provider/costHint: %s / %s", out.Provider, out.CostHint)
	}

	// Plain prompt + cardTemplate + hybrid SourceImage.
	src := image.NewRGBA(image.Rect(0, 0, 200, 200))
	for y := 0; y < 200; y++ {
		for x := 0; x < 200; x++ {
			src.SetRGBA(x, y, color.RGBA{220, 225, 230, 255})
		}
	}
	var srcBuf bytes.Buffer
	if err := png.Encode(&srcBuf, src); err != nil {
		t.Fatalf("encode source image: %v", err)
	}
	out2, err := p.GenerateImage(ctx, ImageRequest{
		Prompt:      "Winter-Aktion\n20 % auf den ersten Monat\n- Code ZENIT20\n- Gültig bis 31.12.2026",
		AspectRatio: "16:9",
		SourceImage: srcBuf.Bytes(),
		SourceMIME:  "image/png",
		Params: map[string]any{
			"cardTemplate": "discount",
		},
	})
	if err != nil {
		t.Fatalf("GenerateImage(hybrid prompt): %v", err)
	}
	if out2.Width != 1280 || out2.Height != 720 {
		t.Fatalf("unexpected hybrid dims: %dx%d", out2.Width, out2.Height)
	}
}

func TestStripInternalParamsStripsCardAndBrandKeys(t *testing.T) {
	params := map[string]any{
		"VisualPreset": "editorial",
		"REELMODE":     true,
		"CardSpec":     map[string]any{"template": "changelog"},
		"cardTemplate": "changelog",
		"cardTheme":    map[string]any{"accent": "#e11d48"},
		"BRANDSTYLE":   map[string]any{"tone": "ruhig"},
		"brandName":    "Zenit Hosting",
		"brandDomain":  "zenit-hosting.de",
		"seed":         7,
	}
	got := StripInternalParams(params)
	want := map[string]any{"seed": 7}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("StripInternalParams = %v, want %v", got, want)
	}
}

func TestSocialCardRejectsDecompressionBombDimensions(t *testing.T) {
	// Craft a minimal valid PNG IHDR claiming 10000x10000 pixels (exceeds 8192/40M cap).
	ihdr := []byte{
		0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n',
		0x00, 0x00, 0x00, 0x0d, 'I', 'H', 'D', 'R',
		0x00, 0x00, 0x27, 0x10, // width = 10000
		0x00, 0x00, 0x27, 0x10, // height = 10000
		0x08, 0x02, 0x00, 0x00, 0x00,
		0x00, 0x00, 0x00, 0x00,
	}
	p := NewSocialCard(ProviderConfig{})
	if _, err := p.GenerateImage(context.Background(), ImageRequest{
		Prompt:      "Test",
		SourceImage: ihdr,
		SourceMIME:  "image/png",
	}); err == nil {
		t.Fatalf("expected oversized SourceImage dimensions to be rejected")
	}
}

func TestIsGraphicPromptGermanTerms(t *testing.T) {
	german := []string{
		"Saubere Social-Card für den Release",
		"Übersicht aller Tarife als Preisliste",
		"Grafik mit Changelog v2.0",
		"Diagramm der Architektur",
		"Minimalistisches Layout für UI-Vorschau",
		"Screenshot eines Terminals",
		"Infokarte für Wartungsfenster",
	}
	for _, p := range german {
		if !isGraphicPrompt(p) {
			t.Errorf("isGraphicPrompt(%q) = false, want true", p)
		}
	}
}
