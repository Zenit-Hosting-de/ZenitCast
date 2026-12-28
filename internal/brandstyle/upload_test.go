package brandstyle

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"image"
	"image/color"
	"strings"
	"testing"
	"time"
)

// Valid 1x1 lossless WebP (VP8L) fixture (solid color).
const tinyVP8LWebPB64 = "UklGRh4AAABXRUJQVlA4TBEAAAAvAAAAAAfQ//73v/+BiOh/AAA="

func TestDecodeWebPSupportedInBrandstyle(t *testing.T) {
	raw, err := base64.StdEncoding.DecodeString(tinyVP8LWebPB64)
	if err != nil {
		t.Fatalf("decode base64 webp: %v", err)
	}
	mime, err := DetectAllowedImageMIME(raw)
	if err != nil || mime != "image/webp" {
		t.Fatalf("expected image/webp magic bytes, got (%q, %v)", mime, err)
	}
	img, format, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("image.Decode failed on WebP: %v", err)
	}
	if format != "webp" {
		t.Fatalf("expected format webp, got %q", format)
	}
	if img.Bounds().Dx() <= 0 || img.Bounds().Dy() <= 0 {
		t.Fatalf("invalid decoded WebP dimensions: %v", img.Bounds())
	}
	if _, _, _, ok := decodeGuardedImage(raw); !ok {
		t.Fatal("decodeGuardedImage failed on valid WebP")
	}
	if _, ok := decodeDownscaleJPEG(raw); !ok {
		t.Fatal("decodeDownscaleJPEG failed on valid WebP")
	}
}

func minimalWebPHeader() []byte {
	var b bytes.Buffer
	b.WriteString("RIFF")
	b.Write([]byte{0x10, 0x00, 0x00, 0x00})
	b.WriteString("WEBP")
	b.WriteString("VP8 ")
	b.Write([]byte{0x04, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00})
	return b.Bytes()
}

func TestDetectAllowedImageMIME(t *testing.T) {
	pngBytes := makeTestPNG(t, 10, 10, color.RGBA{R: 225, G: 29, B: 72, A: 255})
	jpegBytes := []byte{0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x10, 'J', 'F', 'I', 'F'}
	webpBytes := minimalWebPHeader()

	cases := []struct {
		name    string
		data    []byte
		want    string
		wantErr string
	}{
		{"png", pngBytes, "image/png", ""},
		{"jpeg", jpegBytes, "image/jpeg", ""},
		{"webp", webpBytes, "image/webp", ""},
		{"empty", nil, "", "leere Bilddatei"},
		{"svg_tag", []byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`), "", "svg"},
		{"xml_svg", []byte(`<?xml version="1.0"?><svg width="10" height="10"></svg>`), "", "svg"},
		{"html_doctype", []byte(`<!DOCTYPE html><html><body>x</body></html>`), "", "svg"},
		{"html_tag", []byte(`   <html><head></head></html>`), "", "svg"},
		{"script_tag", []byte(`<script>alert(1)</script>`), "", "svg"},
		{"plain_text", []byte("just some text"), "", "nicht unterstütztes"},
		{"gif_rejected", []byte("GIF89a\x01\x00\x01\x00"), "", "nicht unterstütztes"},
		{"bad_webp_fourcc", []byte("RIFF\x10\x00\x00\x00WEBPNOPE\x00\x00\x00\x00"), "", "WebP-Header"},
		{"polyglot_svg_after_padding", append(bytes.Repeat([]byte{' '}, 1024), []byte(`<svg onload=alert(1)>`)...), "", "svg"},
		{"too_large", make([]byte, MaxUploadImageBytes+1), "", "limit"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := DetectAllowedImageMIME(tc.data)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(strings.ToLower(err.Error()), strings.ToLower(tc.wantErr)) {
					t.Fatalf("expected error containing %q, got (%q, %v)", tc.wantErr, got, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tc.want {
				t.Fatalf("got MIME %q, want %q", got, tc.want)
			}
		})
	}
}

func TestImportFromImages(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	png1 := makeTestPNG(t, 400, 500, color.RGBA{R: 225, G: 29, B: 72, A: 255})
	png2 := makeTestPNG(t, 400, 500, color.RGBA{R: 21, G: 21, B: 26, A: 255})

	t.Run("rejects empty upload", func(t *testing.T) {
		svc := NewService(Options{Now: func() time.Time { return now }})
		if _, err := svc.ImportFromImages(ctx, ImagesImportRequest{}); err == nil {
			t.Fatal("expected error for empty images")
		}
	})

	t.Run("rejects more than 6 images", func(t *testing.T) {
		svc := NewService(Options{Now: func() time.Time { return now }})
		imgs := make([]UploadedImage, MaxUploadImages+1)
		for i := range imgs {
			imgs[i] = UploadedImage{Filename: "x.png", Data: png1}
		}
		if _, err := svc.ImportFromImages(ctx, ImagesImportRequest{Images: imgs}); err == nil {
			t.Fatal("expected error for >6 images")
		}
	})

	t.Run("rejects SVG disguised as png", func(t *testing.T) {
		svc := NewService(Options{Now: func() time.Time { return now }})
		_, err := svc.ImportFromImages(ctx, ImagesImportRequest{
			Images: []UploadedImage{{Filename: "fake.png", Data: []byte(`<svg></svg>`)}},
		})
		if err == nil || !strings.Contains(strings.ToLower(err.Error()), "svg") {
			t.Fatalf("expected SVG rejection error, got %v", err)
		}
	})

	t.Run("analyzes PNGs and merges Vision result", func(t *testing.T) {
		v := &stubVisionAnalyzer{
			ready:    true,
			provider: "gemini",
			result: VisionResult{
				Provider:       "gemini",
				AnalyzedImages: 2,
				LayoutPattern:  "Flache Dark-Tech-Karten",
				GraphicStyle:   "Minimalistisch",
			},
		}
		svc := NewService(Options{Vision: v, Now: func() time.Time { return now }})
		res, err := svc.ImportFromImages(ctx, ImagesImportRequest{
			Images: []UploadedImage{
				{Filename: "shot1.png", Data: png1},
				{Filename: "shot2.png", Data: png2},
			},
			StyleNotes: "Klare Kanten",
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.Profile.SourcePlatform != "upload" {
			t.Fatalf("got SourcePlatform %q, want upload", res.Profile.SourcePlatform)
		}
		if res.Profile.AnalyzedImages != 2 {
			t.Fatalf("got AnalyzedImages %d, want 2", res.Profile.AnalyzedImages)
		}
		if res.Profile.LayoutPattern != "Flache Dark-Tech-Karten" {
			t.Fatalf("expected merged Vision layoutPattern, got %q", res.Profile.LayoutPattern)
		}
		if res.VisionError != "" {
			t.Fatalf("unexpected VisionError: %q", res.VisionError)
		}
	})

	t.Run("surfaces Vision error visibly in VisionError and Warnings", func(t *testing.T) {
		v := &stubVisionAnalyzer{
			ready:    true,
			provider: "openai",
			err:      errors.New("quota exceeded Bearer sk-secret9999999999"),
		}
		svc := NewService(Options{Vision: v, Now: func() time.Time { return now }})
		res, err := svc.ImportFromImages(ctx, ImagesImportRequest{
			Images: []UploadedImage{{Filename: "shot1.png", Data: png1}},
		})
		if err != nil {
			t.Fatalf("expected graceful fallback, got err=%v", err)
		}
		if res.VisionError == "" {
			t.Fatal("expected VisionError to be populated")
		}
		if strings.Contains(res.VisionError, "sk-secret9999999999") {
			t.Fatalf("secret leaked in VisionError: %q", res.VisionError)
		}
		if len(res.Warnings) == 0 {
			t.Fatal("expected warning explaining Vision failure")
		}
	})
}
