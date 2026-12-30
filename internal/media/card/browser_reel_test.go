package card

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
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
	assertReelMP4Metadata(t, res.Data)
}

func TestRenderBrowserReelContextCancelAndCleanup(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell fake ffmpeg helper")
	}

	// 1. Pre-cancelled context returns immediately without touching temp dir.
	preCtx, preCancel := context.WithCancel(context.Background())
	preCancel()
	screens := []BrowserReelScreen{
		{
			Image:      makeSyntheticPage(200, 400, color.RGBA{R: 0xE1, G: 0x1D, B: 0x48, A: 255}),
			DisplayURL: "zenit-hosting.de/flex",
		},
	}
	if _, err := RenderBrowserReel(preCtx, Spec{Headline: "Test"}, DefaultZenitTheme(), screens); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled on pre-cancelled context, got %v", err)
	}

	// 2. Mid-encode context cancel terminates fake ffmpeg cleanly and removes tmpDir.
	fakeBinDir := t.TempDir()
	customTmp := t.TempDir()
	t.Setenv("TMPDIR", customTmp)
	t.Setenv("PATH", fakeBinDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	fakeFFmpeg := filepath.Join(fakeBinDir, "ffmpeg")
	// Fake ffmpeg blocks until killed (simulating slow encoder) without reading stdin.
	// Use exec so SIGKILL terminates sleep directly and closes inherited stderr immediately.
	script := "#!/bin/sh\nexec sleep 30\n"
	if err := os.WriteFile(fakeFFmpeg, []byte(script), 0o755); err != nil {
		t.Fatalf("write fake ffmpeg: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()

	start := time.Now()
	_, err := RenderBrowserReel(ctx, Spec{Headline: "Cancel Test"}, DefaultZenitTheme(), screens)
	elapsed := time.Since(start)
	if !errors.Is(err, context.DeadlineExceeded) && !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context error on mid-encode cancel, got %v", err)
	}
	if elapsed > 5*time.Second {
		t.Fatalf("RenderBrowserReel hung on cancel (%v)", elapsed)
	}

	entries, err := os.ReadDir(customTmp)
	if err != nil {
		t.Fatalf("readdir customTmp: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("expected tmpDir cleaned up on cancel, found leftover entries: %v", entries)
	}
}

func TestRenderBrowserReelPipeErrorAndCleanup(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell fake ffmpeg helper")
	}

	fakeBinDir := t.TempDir()
	customTmp := t.TempDir()
	t.Setenv("TMPDIR", customTmp)
	t.Setenv("PATH", fakeBinDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	fakeFFmpeg := filepath.Join(fakeBinDir, "ffmpeg")
	// Fake ffmpeg immediately fails with stderr output, closing stdin pipe early.
	script := "#!/bin/sh\necho 'simulated libx264 pipe error' >&2\nexit 1\n"
	if err := os.WriteFile(fakeFFmpeg, []byte(script), 0o755); err != nil {
		t.Fatalf("write fake ffmpeg: %v", err)
	}

	screens := []BrowserReelScreen{
		{
			Image:      makeSyntheticPage(200, 400, color.RGBA{R: 0x10, G: 0xB9, B: 0x81, A: 255}),
			DisplayURL: "zenit-hosting.de/user/dashboard",
		},
	}

	_, err := RenderBrowserReel(context.Background(), Spec{Headline: "Pipe Error"}, DefaultZenitTheme(), screens)
	if err == nil {
		t.Fatal("expected error when ffmpeg exits early with broken pipe")
	}
	if !strings.Contains(err.Error(), "simulated libx264 pipe error") && !strings.Contains(err.Error(), "ffmpeg") {
		t.Fatalf("expected ffmpeg error detail, got %v", err)
	}

	entries, rerr := os.ReadDir(customTmp)
	if rerr != nil {
		t.Fatalf("readdir customTmp: %v", rerr)
	}
	if len(entries) != 0 {
		t.Fatalf("expected tmpDir cleaned up on pipe error, found leftover entries: %v", entries)
	}
}
