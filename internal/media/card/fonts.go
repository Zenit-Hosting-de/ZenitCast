// Package card provides a deterministic pure-Go social-card renderer aligned
// with the Zenit Design System tokens and embedded SIL OFL 1.1 typography.
package card

import (
	"embed"
	"fmt"
	"sync"

	"golang.org/x/image/font"
	"golang.org/x/image/font/gofont/gobold"
	"golang.org/x/image/font/gofont/gomono"
	"golang.org/x/image/font/gofont/goregular"
	"golang.org/x/image/font/opentype"
)

//go:embed fonts/*.ttf
var embeddedFonts embed.FS

type fontSet struct {
	displayBold     *opentype.Font
	displaySemiBold *opentype.Font
	bodyRegular     *opentype.Font
	bodySemiBold    *opentype.Font
	bodyBold        *opentype.Font
	monoRegular     *opentype.Font
	monoSemiBold    *opentype.Font
	usingFallback   bool
}

var (
	fontsOnce sync.Once
	fontsData fontSet
	fontsErr  error
)

func loadFonts() (fontSet, error) {
	fontsOnce.Do(func() {
		fs := fontSet{}
		var err error
		if fs.displayBold, err = parseEmbeddedFont("fonts/SpaceGrotesk-Bold.ttf"); err != nil {
			fs.displayBold, err = opentype.Parse(gobold.TTF)
			if err != nil {
				fontsErr = fmt.Errorf("card: parse display bold font: %w", err)
				return
			}
			fs.usingFallback = true
		}
		if fs.displaySemiBold, err = parseEmbeddedFont("fonts/SpaceGrotesk-SemiBold.ttf"); err != nil {
			fs.displaySemiBold = fs.displayBold
			fs.usingFallback = true
		}
		if fs.bodyRegular, err = parseEmbeddedFont("fonts/Inter-Regular.ttf"); err != nil {
			fs.bodyRegular, err = opentype.Parse(goregular.TTF)
			if err != nil {
				fontsErr = fmt.Errorf("card: parse body regular font: %w", err)
				return
			}
			fs.usingFallback = true
		}
		if fs.bodySemiBold, err = parseEmbeddedFont("fonts/Inter-SemiBold.ttf"); err != nil {
			fs.bodySemiBold = fs.bodyRegular
			fs.usingFallback = true
		}
		if fs.bodyBold, err = parseEmbeddedFont("fonts/Inter-Bold.ttf"); err != nil {
			fs.bodyBold, err = opentype.Parse(gobold.TTF)
			if err != nil {
				fs.bodyBold = fs.bodySemiBold
			}
			fs.usingFallback = true
		}
		if fs.monoRegular, err = parseEmbeddedFont("fonts/JetBrainsMono-Regular.ttf"); err != nil {
			fs.monoRegular, err = opentype.Parse(gomono.TTF)
			if err != nil {
				fontsErr = fmt.Errorf("card: parse mono regular font: %w", err)
				return
			}
			fs.usingFallback = true
		}
		if fs.monoSemiBold, err = parseEmbeddedFont("fonts/JetBrainsMono-SemiBold.ttf"); err != nil {
			fs.monoSemiBold = fs.monoRegular
			fs.usingFallback = true
		}
		fontsData = fs
	})
	return fontsData, fontsErr
}

func parseEmbeddedFont(path string) (*opentype.Font, error) {
	raw, err := embeddedFonts.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return opentype.Parse(raw)
}

func newFace(f *opentype.Font, size float64) (font.Face, error) {
	return opentype.NewFace(f, &opentype.FaceOptions{
		Size:    size,
		DPI:     72,
		Hinting: font.HintingFull,
	})
}

// mustFace constructs a font.Face for embedded fonts. Only returns an error if
// opentype rejects the size options, which cannot happen for positive sizes.
func mustFace(f *opentype.Font, size float64) font.Face {
	if size < 8 {
		size = 8
	}
	face, err := newFace(f, size)
	if err != nil {
		fallback, _ := newFace(f, 16)
		return fallback
	}
	return face
}

// UsingFallbackFonts reports whether any embedded font failed to load and fell
// back to golang.org/x/image/font/gofont.
func UsingFallbackFonts() bool {
	fs, err := loadFonts()
	if err != nil {
		return true
	}
	return fs.usingFallback
}

// FontFiles lists the embedded font asset paths relative to internal/media/card.
func FontFiles() []string {
	return []string{
		"fonts/SpaceGrotesk-Bold.ttf",
		"fonts/SpaceGrotesk-SemiBold.ttf",
		"fonts/Inter-Regular.ttf",
		"fonts/Inter-SemiBold.ttf",
		"fonts/Inter-Bold.ttf",
		"fonts/JetBrainsMono-Regular.ttf",
		"fonts/JetBrainsMono-SemiBold.ttf",
	}
}
