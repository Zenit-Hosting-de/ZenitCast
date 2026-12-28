package brandstyle

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"
)

const (
	// MaxUploadImages caps the number of screenshots/images accepted per upload import.
	MaxUploadImages = 6
	// MaxUploadImageBytes caps the raw size of a single uploaded image (8 MiB).
	MaxUploadImageBytes = 8 << 20
)

// UploadedImage represents a single raw image uploaded for brand style analysis.
type UploadedImage struct {
	Filename string
	Data     []byte
}

// ImagesImportRequest requests a brand style import from 1–6 uploaded PNG, JPEG, or WebP images.
type ImagesImportRequest struct {
	Images     []UploadedImage
	StyleNotes string
	UseVision  *bool
}

// DetectAllowedImageMIME validates image bytes using magic bytes only (never
// trusting filename or Content-Type headers). Only PNG, JPEG, and WebP are
// accepted; SVG, HTML, XML, GIF, and arbitrary binaries are rejected.
func DetectAllowedImageMIME(data []byte) (string, error) {
	if len(data) == 0 {
		return "", errors.New("leere Bilddatei")
	}
	if len(data) > MaxUploadImageBytes {
		return "", fmt.Errorf("Bilddatei überschreitet das Limit von %d MiB", MaxUploadImageBytes>>20)
	}

	// Explicitly reject SVG, HTML, XML, and script-bearing text payloads.
	prefix := bytes.TrimSpace(data)
	if len(prefix) > 512 {
		prefix = prefix[:512]
	}
	lowerPrefix := strings.ToLower(string(prefix))
	if strings.HasPrefix(lowerPrefix, "<svg") ||
		strings.HasPrefix(lowerPrefix, "<?xml") ||
		strings.HasPrefix(lowerPrefix, "<!doctype html") ||
		strings.HasPrefix(lowerPrefix, "<html") ||
		strings.HasPrefix(lowerPrefix, "<script") ||
		strings.Contains(lowerPrefix, "<svg") {
		return "", errors.New("SVG- und HTML-Dateien sind aus Sicherheitsgründen nicht erlaubt (nutze PNG, JPEG oder WebP)")
	}

	// PNG signature: 89 50 4E 47 0D 0A 1A 0A
	if len(data) >= 8 &&
		data[0] == 0x89 && data[1] == 0x50 && data[2] == 0x4E && data[3] == 0x47 &&
		data[4] == 0x0D && data[5] == 0x0A && data[6] == 0x1A && data[7] == 0x0A {
		return "image/png", nil
	}
	// JPEG signature: FF D8 FF
	if len(data) >= 3 && data[0] == 0xFF && data[1] == 0xD8 && data[2] == 0xFF {
		return "image/jpeg", nil
	}
	// WebP signature: "RIFF" <4 bytes> "WEBP"
	if len(data) >= 12 &&
		string(data[0:4]) == "RIFF" &&
		string(data[8:12]) == "WEBP" {
		return "image/webp", nil
	}

	return "", errors.New("nicht unterstütztes Bildformat (erlaubt sind nur PNG, JPEG und WebP)")
}

// ImportFromImages validates 1–6 uploaded images via magic bytes, runs pure-Go
// color/layout analysis, and optionally enriches the resulting profile with Vision-AI.
func (s *Service) ImportFromImages(ctx context.Context, req ImagesImportRequest) (ImportResult, error) {
	if len(req.Images) == 0 {
		return ImportResult{}, errors.New("lade mindestens 1 Bild (PNG, JPEG oder WebP) hoch")
	}
	if len(req.Images) > MaxUploadImages {
		return ImportResult{}, fmt.Errorf("es sind höchstens %d Bilder gleichzeitig erlaubt", MaxUploadImages)
	}

	styleNotes := sanitizeStyleNotes(req.StyleNotes)
	now := s.now()
	if now.IsZero() {
		now = time.Now().UTC()
	}

	posts := make([]FetchedPost, 0, len(req.Images))
	warnings := make([]string, 0)
	for i, img := range req.Images {
		if _, err := DetectAllowedImageMIME(img.Data); err != nil {
			name := strings.TrimSpace(img.Filename)
			if name == "" {
				name = fmt.Sprintf("Bild #%d", i+1)
			}
			return ImportResult{}, fmt.Errorf("%s: %w", name, err)
		}
		posts = append(posts, FetchedPost{
			ID:         fmt.Sprintf("upload-%d", i+1),
			MediaType:  "image",
			ImageBytes: img.Data,
			Timestamp:  now,
		})
	}

	profile := Analyze(posts, styleNotes, now)
	profile.SourcePlatform = "upload"
	profile.SourceHandle = fmt.Sprintf("%d Screenshot(s)", len(posts))
	profile.SampleCount = len(posts)

	if profile.AnalyzedImages < len(posts) {
		warnings = append(warnings, fmt.Sprintf("%d von %d hochgeladenen Bildern konnten nicht dekodiert werden.", len(posts)-profile.AnalyzedImages, len(posts)))
	}

	var visionErrMsg string
	useVision := req.UseVision == nil || *req.UseVision
	if useVision && s.vision != nil && profile.AnalyzedImages > 0 {
		if ready, _ := s.vision.Status(ctx); ready {
			vr, verr := s.vision.Analyze(ctx, VisionRequest{
				Posts:          posts,
				Palette:        profile.ColorPalette,
				StyleNotes:     styleNotes,
				SourcePlatform: "upload",
				SourceHandle:   profile.SourceHandle,
			})
			if verr == nil {
				profile = MergeVision(profile, vr, styleNotes)
			} else {
				visionErrMsg = sanitizeErrorForLog(verr)
				warnings = append(warnings, "Vision-KI-Analyse fehlgeschlagen: "+truncateRunes(visionErrMsg, 220))
				log := s.log
				if log == nil {
					log = slog.Default()
				}
				log.Warn("brand style image upload vision analysis failed",
					"error", visionErrMsg,
				)
			}
		} else {
			warnings = append(warnings, "Vision-KI ist derzeit nicht konfiguriert; es wurde nur die lokale Farb- und Layout-Analyse verwendet.")
		}
	}

	return ImportResult{
		Profile:     profile,
		Warnings:    warnings,
		VisionError: visionErrMsg,
	}, nil
}
