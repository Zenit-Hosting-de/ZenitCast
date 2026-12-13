package subtitles

import (
	"context"
	"errors"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestGenerateFromSegments(t *testing.T) {
	res, err := Generate(Request{
		Segments: []Segment{
			{StartMs: 0, EndMs: 2500, Text: "Willkommen zu unserem neuen YouTube Short!"},
			{StartMs: 2500, EndMs: 6250, Text: "In drei Schritten zeigen wir dir, wie du deine Pipeline vollständig automatisierst und Zeit sparst."},
		},
		Format:       FormatVTT,
		FilenameBase: "draft-123",
	})
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	if res.CueCount < 2 {
		t.Fatalf("expected >= 2 cues, got %d", res.CueCount)
	}
	if !strings.Contains(res.SRT, "00:00:00,000 --> 00:00:02,500") {
		t.Fatalf("SRT missing exact timestamp:\n%s", res.SRT)
	}
	if !strings.HasPrefix(res.VTT, "WEBVTT\n") || !strings.Contains(res.VTT, "00:00:00.000 --> 00:00:02.500") {
		t.Fatalf("VTT invalid:\n%s", res.VTT)
	}
	if res.SubtitleAttachment.Format != FormatVTT || res.SubtitleAttachment.Filename != "draft-123.vtt" || res.SubtitleAttachment.Content != res.VTT {
		t.Fatalf("unexpected attachment: %+v", res.SubtitleAttachment)
	}
	for i, cue := range res.Cues {
		lines := strings.Split(cue.Text, "\n")
		if len(lines) > MaxLinesPerCue {
			t.Errorf("cue %d exceeds %d lines: %q", i, MaxLinesPerCue, cue.Text)
		}
		for _, l := range lines {
			if utf8.RuneCountInString(l) > MaxCharsPerLine {
				t.Errorf("cue %d line exceeds %d runes (%d): %q", i, MaxCharsPerLine, utf8.RuneCountInString(l), l)
			}
		}
		if cue.EndMs <= cue.StartMs {
			t.Errorf("cue %d invalid timing: %d..%d", i, cue.StartMs, cue.EndMs)
		}
		if i > 0 && cue.StartMs < res.Cues[i-1].EndMs {
			t.Errorf("cue %d overlaps previous cue", i)
		}
	}
}

func TestGenerateFromScriptDeterministic(t *testing.T) {
	req := Request{
		Script:          "Warum verlierst du Stunden beim Posten? Mit ZenitCast planst du Shorts, Reels und TikToks in einem Schritt. Starte noch heute!",
		DurationSeconds: 12.0,
		Format:          FormatSRT,
	}
	res1, err := Generate(req)
	if err != nil {
		t.Fatalf("Generate 1: %v", err)
	}
	res2, err := Generate(req)
	if err != nil {
		t.Fatalf("Generate 2: %v", err)
	}
	if res1.SRT != res2.SRT || res1.VTT != res2.VTT {
		t.Fatalf("output is not deterministic")
	}
	if res1.CueCount < 3 {
		t.Fatalf("expected at least 3 cues, got %d", res1.CueCount)
	}
	last := res1.Cues[len(res1.Cues)-1]
	if last.EndMs != 12000 {
		t.Fatalf("expected final cue end at 12000ms, got %d", last.EndMs)
	}
	if res1.SubtitleAttachment.Format != FormatSRT || res1.SubtitleAttachment.Filename != "subtitles.srt" {
		t.Fatalf("unexpected attachment: %+v", res1.SubtitleAttachment)
	}
}

func TestGenerateValidationErrors(t *testing.T) {
	if _, err := Generate(Request{}); !errors.Is(err, ErrEmptyInput) {
		t.Fatalf("expected ErrEmptyInput, got %v", err)
	}
	if _, err := Generate(Request{Script: "Hallo", Format: "ass"}); !errors.Is(err, ErrInvalidFormat) {
		t.Fatalf("expected ErrInvalidFormat, got %v", err)
	}
	if _, err := Generate(Request{Script: "Hallo", Style: Style{Preset: "cinema"}}); !errors.Is(err, ErrInvalidPreset) {
		t.Fatalf("expected ErrInvalidPreset, got %v", err)
	}
	if _, err := Generate(Request{Segments: []Segment{{StartMs: 2000, EndMs: 1000, Text: "Bad"}}}); !errors.Is(err, ErrInvalidTiming) {
		t.Fatalf("expected ErrInvalidTiming, got %v", err)
	}
}

func TestProcessGracefulFallbackWithoutFFmpeg(t *testing.T) {
	svc := NewService(ServiceOptions{
		FFmpegBin: "ffmpeg-nonexistent",
		LookPath:  func(string) (string, error) { return "", exec.ErrNotFound },
	})
	if svc.FFmpegAvailable() {
		t.Fatal("expected FFmpegAvailable() == false")
	}
	res, err := svc.Process(context.Background(), Request{
		Script:       "Hallo Shorts Welt! Das ist ein Test.",
		BurnIn:       true,
		VideoPath:    "/tmp/does-not-matter.mp4",
		Format:       FormatSRT,
		FilenameBase: "short-1",
	})
	if err != nil {
		t.Fatalf("Process must fall back gracefully without ffmpeg, got error: %v", err)
	}
	if res.BurnedIn {
		t.Fatal("expected BurnedIn=false")
	}
	if res.FFmpegAvailable {
		t.Fatal("expected FFmpegAvailable=false")
	}
	if res.FallbackReason != FallbackFFmpegNotFound {
		t.Fatalf("FallbackReason = %q, want %q", res.FallbackReason, FallbackFFmpegNotFound)
	}
	if res.CueCount == 0 || res.SubtitleAttachment.Content == "" || res.SubtitleAttachment.Filename != "short-1.srt" {
		t.Fatalf("expected SRT attachment on fallback: %+v", res.SubtitleAttachment)
	}
}

func TestProcessBurnInFalseAndMissingVideoPath(t *testing.T) {
	svc := NewService(ServiceOptions{
		LookPath: func(string) (string, error) { return "/usr/bin/ffmpeg", nil },
	})
	res, err := svc.Process(context.Background(), Request{
		Script: "Nur Untertitel ohne Burn-in.",
		BurnIn: false,
	})
	if err != nil {
		t.Fatalf("Process burnIn=false: %v", err)
	}
	if res.BurnedIn || res.FallbackReason != "" || !res.FFmpegAvailable {
		t.Fatalf("unexpected result: %+v", res)
	}

	res2, err := svc.Process(context.Background(), Request{
		Script: "Burn-in angefragt ohne Videopfad.",
		BurnIn: true,
	})
	if err != nil {
		t.Fatalf("Process missing videoPath: %v", err)
	}
	if res2.BurnedIn || res2.FallbackReason != FallbackVideoPathMissing {
		t.Fatalf("unexpected fallback result: %+v", res2)
	}
}

func TestBuildFilterStylingAndEscaping(t *testing.T) {
	vf := BuildFilter("/tmp/dir:1/sub's.srt", Style{Preset: PresetTikTok, FontSize: 24, MarginV: 110})
	for _, want := range []string{
		`subtitles='/tmp/dir\:1/sub\'s.srt'`,
		"FontSize=24",
		"MarginV=110",
		"PrimaryColour=&H00FFFFFF",
		"OutlineColour=&H00000000",
		"BorderStyle=3",
	} {
		if !strings.Contains(vf, want) {
			t.Errorf("filter %q missing %q", vf, want)
		}
	}
}

func TestProcessRealFFmpegBurnIn(t *testing.T) {
	ffmpegPath, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg not installed")
	}
	dir := t.TempDir()
	inVideo := filepath.Join(dir, "in.mp4")
	outVideo := filepath.Join(dir, "out.mp4")

	// Create a tiny 1-second 9:16 synthetic test video.
	gen := exec.Command(ffmpegPath, "-y", "-f", "lavfi", "-i", "color=c=black:s=180x320:d=1",
		"-c:v", "libx264", "-pix_fmt", "yuv420p", inVideo)
	if out, err := gen.CombinedOutput(); err != nil {
		t.Skipf("ffmpeg synthetic video generation unavailable: %v (%s)", err, string(out))
	}

	svc := NewService(ServiceOptions{FFmpegBin: ffmpegPath, WorkDir: dir})
	res, err := svc.Process(context.Background(), Request{
		Script:          "ZenitCast Auto-Untertitel Test!",
		DurationSeconds: 1.0,
		BurnIn:          true,
		VideoPath:       inVideo,
		OutputVideoPath: outVideo,
		Style:           Style{Preset: PresetShorts},
	})
	if err != nil {
		if strings.Contains(err.Error(), "No such filter: 'subtitles'") {
			t.Skipf("ffmpeg built without libass subtitles filter: %v", err)
		}
		t.Fatalf("Process with real ffmpeg failed: %v", err)
	}
	if !res.BurnedIn || !res.FFmpegAvailable || res.OutputVideoPath != outVideo || res.FallbackReason != "" {
		t.Fatalf("unexpected burn-in result: %+v", res)
	}
	info, err := os.Stat(outVideo)
	if err != nil || info.Size() == 0 {
		t.Fatalf("expected non-empty output video at %s (err=%v)", outVideo, err)
	}
}

func TestGenerateEdgeCases(t *testing.T) {
	// Invalid DurationSeconds (negative, NaN, Inf, excessive).
	for _, dur := range []float64{-1, math.NaN(), math.Inf(1), MaxDurationSeconds + 1} {
		if _, err := Generate(Request{Script: "Hallo", DurationSeconds: dur}); !errors.Is(err, ErrInvalidTiming) {
			t.Errorf("DurationSeconds=%v: got %v, want ErrInvalidTiming", dur, err)
		}
	}

	// Unsorted segments must be sorted chronologically and cue arrow tokens sanitized.
	res, err := Generate(Request{
		Segments: []Segment{
			{StartMs: 3000, EndMs: 5000, Text: "Zweiter Satz"},
			{StartMs: 0, EndMs: 2500, Text: "Schritt A --> Schritt B"},
		},
	})
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	if len(res.Cues) != 2 || res.Cues[0].StartMs != 0 || res.Cues[1].StartMs != 3000 {
		t.Fatalf("expected sorted cues, got %+v", res.Cues)
	}
	if strings.Contains(res.Cues[0].Text, "-->") {
		t.Fatalf("cue text must not contain literal '-->': %q", res.Cues[0].Text)
	}
}

func TestAllowedDirPreventsTraversalAndSymlinkEscape(t *testing.T) {
	root := t.TempDir()
	allowed := filepath.Join(root, "media")
	if err := os.MkdirAll(allowed, 0o755); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(root, "outside.mp4")
	if err := os.WriteFile(outside, []byte("not-a-video"), 0o600); err != nil {
		t.Fatal(err)
	}
	inside := filepath.Join(allowed, "inside.mp4")
	if err := os.WriteFile(inside, []byte("not-a-video"), 0o600); err != nil {
		t.Fatal(err)
	}
	escapeLink := filepath.Join(allowed, "link.mp4")
	if err := os.Symlink(outside, escapeLink); err != nil {
		t.Fatal(err)
	}

	svc := NewService(ServiceOptions{
		LookPath:   func(string) (string, error) { return "/usr/bin/ffmpeg", nil },
		AllowedDir: allowed,
	})

	for _, bad := range []string{outside, "../outside.mp4", filepath.Join(allowed, "..", "outside.mp4"), escapeLink} {
		if _, err := svc.Process(context.Background(), Request{
			Script:    "Hallo",
			BurnIn:    true,
			VideoPath: bad,
		}); !errors.Is(err, ErrPathNotAllowed) {
			t.Errorf("VideoPath=%q: got %v, want ErrPathNotAllowed", bad, err)
		}
	}

	// OutputVideoPath outside AllowedDir or equal to VideoPath must be rejected.
	if _, err := svc.Process(context.Background(), Request{
		Script:          "Hallo",
		BurnIn:          true,
		VideoPath:       inside,
		OutputVideoPath: filepath.Join(root, "escaped_out.mp4"),
	}); !errors.Is(err, ErrPathNotAllowed) {
		t.Fatalf("OutputVideoPath outside AllowedDir: got %v, want ErrPathNotAllowed", err)
	}
	if _, err := svc.Process(context.Background(), Request{
		Script:          "Hallo",
		BurnIn:          true,
		VideoPath:       inside,
		OutputVideoPath: inside,
	}); !errors.Is(err, ErrPathNotAllowed) {
		t.Fatalf("in-place OutputVideoPath: got %v, want ErrPathNotAllowed", err)
	}
}

func TestGenerateBoundsWPMAndSegmentEndMs(t *testing.T) {
	for _, wpm := range []float64{-10, 1e-20, 5, MaxWPM + 1, math.NaN(), math.Inf(1)} {
		if _, err := Generate(Request{Script: "Hallo Welt", WordsPerMinute: wpm}); !errors.Is(err, ErrInvalidTiming) {
			t.Errorf("WordsPerMinute=%v: got %v, want ErrInvalidTiming", wpm, err)
		}
	}
	if _, err := Generate(Request{Segments: []Segment{{StartMs: 0, EndMs: MaxDurationMs + 1, Text: "Zu lang"}}}); !errors.Is(err, ErrInvalidTiming) {
		t.Fatalf("expected ErrInvalidTiming for EndMs > MaxDurationMs, got %v", err)
	}
}

func TestSymlinkedAllowedDirDefaultOutputAndFontSanitization(t *testing.T) {
	root := t.TempDir()
	realMedia := filepath.Join(root, "real-media")
	if err := os.MkdirAll(realMedia, 0o755); err != nil {
		t.Fatal(err)
	}
	linkMedia := filepath.Join(root, "media-link")
	if err := os.Symlink(realMedia, linkMedia); err != nil {
		t.Fatal(err)
	}
	clip := filepath.Join(linkMedia, "clip.mp4")
	if err := os.WriteFile(clip, []byte("vid"), 0o600); err != nil {
		t.Fatal(err)
	}
	subDir := filepath.Join(realMedia, "existing-dir")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}

	svc := NewService(ServiceOptions{AllowedDir: linkMedia})
	realIn, err := svc.resolveInputVideo(clip)
	if err != nil {
		t.Fatalf("resolveInputVideo via symlinked AllowedDir: %v", err)
	}
	defaultOut := defaultBurnInOutputPath(realIn)
	if _, err := svc.resolveOutputVideo(defaultOut, realIn); err != nil {
		t.Fatalf("resolveOutputVideo for default output under symlinked AllowedDir failed: %v", err)
	}
	if _, err := svc.resolveOutputVideo(subDir, realIn); !errors.Is(err, ErrPathNotAllowed) {
		t.Fatalf("expected directory output target rejected, got %v", err)
	}

	// FontName must strip filtergraph/ASS injection characters.
	vf := BuildFilter("/tmp/a.srt", Style{FontName: `DejaVu\Sans=99[bad]:'evil'`})
	if !strings.Contains(vf, "FontName=DejaVuSans99badevil,") || strings.Contains(vf, `=99`) || strings.Contains(vf, `[bad]`) || strings.Contains(vf, `\`) {
		t.Fatalf("FontName was not sanitized properly: %s", vf)
	}
}
