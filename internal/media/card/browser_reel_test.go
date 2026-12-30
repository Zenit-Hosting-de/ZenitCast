package card

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"os/exec"
	"testing"
)

func makeSyntheticPage(w, h int, stripe color.RGBA) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		band := (y / 120) % 2
		c := color.RGBA{R: 0x0A, G: 0x0B, B: 0x10, A: 255}
		if band == 1 {
			c = color.RGBA{R: 0x14, G: 0x16, B: 0x1E, A: 255}
		}
		if y >= 200 && y < 260 {
			c = stripe
		}
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, c)
		}
	}
	return img
}

func TestRenderBrowserReelTwoModes(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed in test environment")
	}

	spec := Spec{
		Template:       TemplateSpotlight,
		Category:       "Live",
		Headline:       "So sieht dein Server im",
		HeadlineAccent: "Kundenpanel aus",
		Subline:        "Echte Ansicht direkt aus dem laufenden System.",
		CTA:            "Jetzt ansehen auf zenit-hosting.de",
	}
	screens := []BrowserReelScreen{
		{
			Image:         makeSyntheticPage(900, 2200, color.RGBA{R: 0xE1, G: 0x1D, B: 0x48, A: 255}),
			DisplayURL:    "zenit-hosting.de/flex",
			Label:         "Öffentliche Tarifseite live im Browser",
			Authenticated: false,
		},
		{
			Image:         makeSyntheticPage(900, 1800, color.RGBA{R: 0x10, G: 0xB9, B: 0x81, A: 255}),
			DisplayURL:    "zenit-hosting.de/user/dashboard",
			Label:         "Eingeloggtes Kundenpanel",
			Authenticated: true,
		},
	}

	res, err := RenderBrowserReel(context.Background(), spec, DefaultZenitTheme(), screens)
	if err != nil {
		t.Fatalf("RenderBrowserReel failed: %v", err)
	}
	if res.MIMEType != "video/mp4" {
		t.Fatalf("expected video/mp4, got %q", res.MIMEType)
	}
	if res.Width != 1080 || res.Height != 1920 {
		t.Fatalf("expected 1080x1920, got %dx%d", res.Width, res.Height)
	}
	if res.SceneCount != 4 {
		t.Fatalf("expected 4 scenes (hook + 2 chrome + outro), got %d", res.SceneCount)
	}
	if res.DurationMS < 10000 || res.DurationMS > 15000 {
		t.Fatalf("unexpected duration %dms (want 10000..15000)", res.DurationMS)
	}
	if len(res.Data) < 10_000 || !bytes.Contains(res.Data[:32], []byte("ftyp")) {
		t.Fatalf("invalid mp4 output (%d bytes)", len(res.Data))
	}
}
