package provider

import (
	"reflect"
	"strings"
	"testing"
)

func TestValidVisualPreset(t *testing.T) {
	valid := []string{
		"",
		"   ",
		"none",
		"NONE",
		"photorealistic",
		" Photorealistic ",
		"reel-cinematic",
		"editorial",
		"product-studio",
		"social-graphic",
	}
	for _, in := range valid {
		if !ValidVisualPreset(in) {
			t.Errorf("ValidVisualPreset(%q) = false, want true", in)
		}
	}

	invalid := []string{"anime", "cartoon", "ultra", "auto", "cinematic"}
	for _, in := range invalid {
		if ValidVisualPreset(in) {
			t.Errorf("ValidVisualPreset(%q) = true, want false", in)
		}
	}
}

func TestExtractAndStripInternalParams(t *testing.T) {
	if got := ExtractVisualPreset(nil); got != "" {
		t.Fatalf("ExtractVisualPreset(nil) = %q, want empty", got)
	}
	if got := ExtractReelMode(nil); got {
		t.Fatalf("ExtractReelMode(nil) = true, want false")
	}
	if got := StripInternalParams(nil); got != nil {
		t.Fatalf("StripInternalParams(nil) = %v, want nil", got)
	}
	if got := StripInternalParams(map[string]any{}); got != nil {
		t.Fatalf("StripInternalParams(empty) = %v, want nil", got)
	}

	params := map[string]any{
		"visualPreset": "  Editorial ",
		"reelMode":     true,
		"seed":         42,
		"steps":        25,
	}
	if got := ExtractVisualPreset(params); got != VisualPresetEditorial {
		t.Fatalf("ExtractVisualPreset = %q, want %q", got, VisualPresetEditorial)
	}
	if got := ExtractReelMode(params); !got {
		t.Fatalf("ExtractReelMode = false, want true")
	}

	stripped := StripInternalParams(params)
	want := map[string]any{"seed": 42, "steps": 25}
	if !reflect.DeepEqual(stripped, want) {
		t.Fatalf("StripInternalParams = %v, want %v", stripped, want)
	}
	// Original map must remain unmodified.
	if _, ok := params["visualPreset"]; !ok {
		t.Fatalf("original params map was mutated")
	}
	if _, ok := params["reelMode"]; !ok {
		t.Fatalf("original params map was mutated")
	}

	onlyInternal := map[string]any{
		"visualPreset": "photorealistic",
		"reelMode":     false,
	}
	if got := StripInternalParams(onlyInternal); got != nil {
		t.Fatalf("StripInternalParams(onlyInternal) = %v, want nil", got)
	}

	if got := ExtractVisualPreset(map[string]any{"visualPreset": "unknown-style"}); got != "" {
		t.Fatalf("invalid preset returned %q, want empty", got)
	}
	if got := ExtractVisualPreset(map[string]any{"visualPreset": 123}); got != "" {
		t.Fatalf("non-string preset returned %q, want empty", got)
	}
	if got := ExtractReelMode(map[string]any{"reelMode": "true"}); got {
		t.Fatalf("non-bool reelMode returned true, want false")
	}
}

func TestEnhanceImagePromptPresetsAndAutoDetection(t *testing.T) {
	t.Run("preset none leaves inputs unchanged (trimmed)", func(t *testing.T) {
		p, neg := EnhanceImagePrompt("  raw sketch  ", "  bad art  ", "9:16", VisualPresetNone)
		if p != "raw sketch" || neg != "bad art" {
			t.Fatalf("got (%q, %q), want (%q, %q)", p, neg, "raw sketch", "bad art")
		}
	})

	t.Run("empty prompt stays empty", func(t *testing.T) {
		p, neg := EnhanceImagePrompt("   ", "watermark", "16:9", VisualPresetPhotorealistic)
		if p != "" || neg != "watermark" {
			t.Fatalf("got (%q, %q), want (\"\", \"watermark\")", p, neg)
		}
	})

	t.Run("auto picks photorealistic for non-9:16 photo prompt", func(t *testing.T) {
		p, neg := EnhanceImagePrompt("barista pouring espresso in a sunny cafe", "Watermark", "16:9", "")
		if !strings.Contains(p, "35mm full-frame camera") {
			t.Fatalf("expected photorealistic directive, got %q", p)
		}
		if strings.Contains(p, "UI safe zones") {
			t.Fatalf("did not expect 9:16 safe zone note for 16:9: %q", p)
		}
		if !strings.Contains(neg, "plastic skin") || !strings.Contains(neg, "stock photo cliché") {
			t.Fatalf("expected photo negative tokens, got %q", neg)
		}
		if strings.Count(strings.ToLower(neg), "watermark") != 1 {
			t.Fatalf("expected case-insensitive dedup of watermark, got %q", neg)
		}
	})

	t.Run("auto picks reel-cinematic for 9:16 photo prompt", func(t *testing.T) {
		p, neg := EnhanceImagePrompt("runner crossing a neon bridge at night", "", "9:16", "")
		if !strings.Contains(p, "Cinematic vertical 9:16 keyframe shot on 35mm cinema lens") {
			t.Fatalf("expected vertical reel-cinematic directive, got %q", p)
		}
		if !strings.Contains(p, "safe zone") {
			t.Fatalf("expected safe zone reference, got %q", p)
		}
		if !strings.Contains(neg, "extra fingers") {
			t.Fatalf("expected photo negative tokens, got %q", neg)
		}
	})

	t.Run("auto detects flat and graphic prompts as social-graphic", func(t *testing.T) {
		graphicPrompts := []string{
			"minimalist vector badge for podcast launch",
			"flat design illustration of analytics charts",
			"clean infographic showing cloud pricing tiers",
			"bold typography graphic card for quote post",
			"system architecture diagram with clean icons",
		}
		for _, gp := range graphicPrompts {
			p, neg := EnhanceImagePrompt(gp, "", "16:9", "")
			if !strings.Contains(p, "modern high-contrast editorial graphic composition") {
				t.Errorf("prompt %q did not auto-select social-graphic: %q", gp, p)
			}
			if strings.Contains(p, "35mm") || strings.Contains(p, "50mm") || strings.Contains(p, "85mm") {
				t.Errorf("flat/graphic prompt %q must not receive camera lens cues: %q", gp, p)
			}
			if !strings.Contains(neg, "illegible typography") || strings.Contains(neg, "plastic skin") {
				t.Errorf("prompt %q got wrong negative tokens: %q", gp, neg)
			}
		}
	})

	t.Run("flat lay photo still picks photorealistic", func(t *testing.T) {
		p, _ := EnhanceImagePrompt("flat lay of sourdough bread and butter on oak table", "", "1:1", "")
		if !strings.Contains(p, "35mm full-frame camera") {
			t.Fatalf("expected flat lay photo to stay photorealistic, got %q", p)
		}
	})

	t.Run("explicit presets apply expected directives", func(t *testing.T) {
		cases := []struct {
			preset string
			ar     string
			want   string
		}{
			{VisualPresetPhotorealistic, "9:16", "UI safe zones"},
			{VisualPresetReelCinematic, "16:9", "Cinematic keyframe shot on 35mm cinema lens"},
			{VisualPresetEditorial, "4:5", "shot on 50mm lens"},
			{VisualPresetProductStudio, "1:1", "85mm macro lens"},
			{VisualPresetSocialGraphic, "9:16", "modern high-contrast editorial graphic composition"},
		}
		for _, tc := range cases {
			p, _ := EnhanceImagePrompt("subject in frame!", "", tc.ar, tc.preset)
			if !strings.Contains(p, tc.want) {
				t.Errorf("preset=%q ar=%q missing %q in %q", tc.preset, tc.ar, tc.want, p)
			}
			if strings.Contains(p, "!.") {
				t.Errorf("unexpected double punctuation in %q", p)
			}
		}
	})

	t.Run("idempotency", func(t *testing.T) {
		for _, preset := range []string{
			"",
			VisualPresetPhotorealistic,
			VisualPresetReelCinematic,
			VisualPresetEditorial,
			VisualPresetProductStudio,
			VisualPresetSocialGraphic,
		} {
			p1, n1 := EnhanceImagePrompt("ceramic coffee mug on walnut desk", "watermark", "9:16", preset)
			p2, n2 := EnhanceImagePrompt(p1, n1, "9:16", preset)
			if p1 != p2 {
				t.Errorf("preset=%q prompt not idempotent:\n1: %s\n2: %s", preset, p1, p2)
			}
			if n1 != n2 {
				t.Errorf("preset=%q negativePrompt not idempotent:\n1: %s\n2: %s", preset, n1, n2)
			}
		}

		// User prompt already containing lens directive skips appending realism text.
		orig := "Portrait shot on 85mm lens with soft daylight"
		p, _ := EnhanceImagePrompt(orig, "", "4:5", VisualPresetEditorial)
		if p != orig {
			t.Errorf("expected existing camera directive prompt unchanged, got %q", p)
		}
	})
}

func TestEnhanceVideoPromptAndReelMode(t *testing.T) {
	t.Run("preset none without reelMode unchanged", func(t *testing.T) {
		p, neg := EnhanceVideoPrompt("raw clip", "bad", "16:9", VisualPresetNone, false)
		if p != "raw clip" || neg != "bad" {
			t.Fatalf("got (%q, %q), want unchanged", p, neg)
		}
	})

	t.Run("preset none with reelMode adds reel framing and anti-morphing tokens", func(t *testing.T) {
		p, neg := EnhanceVideoPrompt("quick product reveal", "", "16:9", VisualPresetNone, true)
		if !strings.Contains(p, "immediate visual hook in the first 1.5 seconds") {
			t.Fatalf("expected reel hook directive, got %q", p)
		}
		if strings.Contains(p, "35mm cinema lens") {
			t.Fatalf("did not expect base preset directive when preset=none: %q", p)
		}
		if !strings.Contains(neg, "morphing faces") || !strings.Contains(neg, "flickering textures") {
			t.Fatalf("expected anti-morphing negative tokens, got %q", neg)
		}
	})

	t.Run("default reelMode and 9:16 enrichment is idempotent", func(t *testing.T) {
		p1, n1 := EnhanceVideoPrompt("chef garnishing pasta", "garbled text", "9:16", "", false)
		for _, want := range []string{
			"cinematic motion continuity",
			"natural camera optics",
			"physically plausible motion",
			"immediate visual hook in the first 1.5 seconds",
			"UI safe zones",
		} {
			if !strings.Contains(p1, want) {
				t.Errorf("video prompt missing %q: %q", want, p1)
			}
		}
		for _, want := range []string{
			"morphing faces",
			"flickering textures",
			"jittery camera artifacts",
			"melted limbs",
			"synthetic CGI gloss",
			"watermark",
			"garbled text",
		} {
			if !strings.Contains(n1, want) {
				t.Errorf("video negative missing %q: %q", want, n1)
			}
		}
		if strings.Count(strings.ToLower(n1), "garbled text") != 1 {
			t.Errorf("expected deduped garbled text, got %q", n1)
		}

		p2, n2 := EnhanceVideoPrompt(p1, n1, "9:16", "", true)
		if p1 != p2 || n1 != n2 {
			t.Fatalf("EnhanceVideoPrompt not idempotent:\n1: %q | %q\n2: %q | %q", p1, n1, p2, n2)
		}
	})

	t.Run("16:9 without reelMode omits reel hook", func(t *testing.T) {
		p, _ := EnhanceVideoPrompt("drone glide over coastal cliffs", "", "16:9", VisualPresetEditorial, false)
		if !strings.Contains(p, "50mm lens") || !strings.Contains(p, "cinematic motion continuity") {
			t.Fatalf("expected editorial video directive, got %q", p)
		}
		if strings.Contains(p, "visual hook") {
			t.Fatalf("did not expect reel hook for 16:9 without reelMode: %q", p)
		}
	})
}

func TestUpgradeLegacyModel(t *testing.T) {
	cases := []struct {
		provider string
		kind     string
		in       string
		want     string
	}{
		{"gemini", KindImage, "imagen-3.0-generate-002", "gemini-nano-banana-3"},
		{"gemini", KindImage, "imagen-4.0-generate-001", "gemini-nano-banana-3"},
		{"gemini", KindImage, "imagen-4.0-ultra-generate-001", "gemini-nano-banana-3"},
		{"gemini", KindImage, "imagen-4.0-fast-generate-001", "gemini-nano-banana-3"},
		{"gemini", KindImage, "gemini-2.5-flash-image", "gemini-nano-banana-3"},
		{"gemini", KindImage, "gemini-3-pro-image-preview", "gemini-3-pro-image"},
		{"gemini", KindImage, "gemini-3.1-flash-image-preview", "gemini-3.1-flash-image"},
		{"GEMINI", "IMAGE", "  Imagen-4.0-Generate-001  ", "gemini-nano-banana-3"},
		{"gemini", KindVideo, "veo-2.0-generate-001", "veo-3.1-generate-preview"},
		{"gemini", KindVideo, "veo-3.0-generate-001", "veo-3.1-generate-preview"},
		{"antigravity", KindImage, "gemini-4-hydrogen-medium", "gemini-4-hydrogen-high"},
		{"antigravity", KindImage, "gemini-4-carbon-medium", "gemini-4-carbon-high"},
		{"antigravity", KindImage, "gemini-4-neon-medium", "gemini-4-neon-high"},
		{"antigravity", KindImage, "gemini-helium-medium", "gemini-helium-high"},
		{"openai", KindImage, "dall-e-3", "gpt-image-2.6-sunburst"},
		{"openai", KindImage, "gpt-image-1", "gpt-image-2.6-sunburst"},
		{"openai", KindImage, "gpt-image-1.5", "gpt-image-2.6-sunburst"},
		{"openai", KindVideo, "sora", "veo-3.1-generate-preview"},
		{"openai", KindVideo, "sora-2", "veo-3.1-generate-preview"},
		{"openai", KindVideo, "sora-2-pro", "veo-3.1-generate-preview"},
		{"openai", KindAudio, "tts-1", "gpt-realtime-2.1-mini"},
		{"openai", KindAudio, "tts-1-hd", "gpt-realtime-2.1-mini"},
		{"openai", KindAudio, "gpt-4o-mini-tts", "gpt-realtime-2.1-mini"},
		{"openart", KindImage, "sdxl", "flux-3-pro"},
		{"openart", KindImage, "flux-1.1-pro", "flux-3-pro"},
		{"openart", KindImage, "photorealistic", "flux-3-pro"},
		{"openart", KindVideo, "kling-1.6", "kling-4.5-preview"},
		{"openart", KindVideo, "runway-gen3", "kling-4.5-preview"},
		{"openart", KindVideo, "minimax-video-01", "kling-4.5-preview"},
		{"elevenlabs", KindAudio, "eleven_monolingual_v1", "eleven_v3"},
		{"elevenlabs", KindAudio, "eleven_multilingual_v1", "eleven_v3"},
		// Modern ElevenLabs models preserved verbatim.
		{"elevenlabs", KindAudio, "eleven_multilingual_v2", "eleven_multilingual_v2"},
		{"elevenlabs", KindAudio, "eleven_turbo_v2_5", "eleven_turbo_v2_5"},
		// Unmatched models preserved verbatim.
		{"gemini", KindImage, "Custom-Model-X", "Custom-Model-X"},
		{"unknown", KindImage, "dall-e-3", "dall-e-3"},
		{"gemini", KindVideo, "dall-e-3", "dall-e-3"},
	}

	for _, tc := range cases {
		if got := UpgradeLegacyModel(tc.provider, tc.kind, tc.in); got != tc.want {
			t.Errorf("UpgradeLegacyModel(%q, %q, %q) = %q, want %q", tc.provider, tc.kind, tc.in, got, tc.want)
		}
	}
}
