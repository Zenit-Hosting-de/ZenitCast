package subtitles

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// ServiceOptions configure the subtitle processing service.
type ServiceOptions struct {
	// FFmpegBin is the executable name or path (default "ffmpeg").
	FFmpegBin string
	// LookPath resolves FFmpegBin (default exec.LookPath). Injectable in tests.
	LookPath func(file string) (string, error)
	// WorkDir holds temporary subtitle files and default burned-in videos
	// (default os.TempDir()).
	WorkDir string
}

// Service generates SRT/WebVTT subtitles and optionally burns them into a
// video via ffmpeg with graceful fallback when ffmpeg is not installed.
type Service struct {
	ffmpegBin string
	lookPath  func(string) (string, error)
	workDir   string
}

// NewService returns a subtitle Service with defaults applied.
func NewService(opts ServiceOptions) *Service {
	bin := strings.TrimSpace(opts.FFmpegBin)
	if bin == "" {
		bin = "ffmpeg"
	}
	lp := opts.LookPath
	if lp == nil {
		lp = exec.LookPath
	}
	wd := strings.TrimSpace(opts.WorkDir)
	if wd == "" {
		wd = os.TempDir()
	}
	return &Service{ffmpegBin: bin, lookPath: lp, workDir: wd}
}

// FFmpegAvailable reports whether the configured ffmpeg binary is installed.
func (s *Service) FFmpegAvailable() bool {
	_, err := s.lookPath(s.ffmpegBin)
	return err == nil
}

// Process generates SRT/VTT subtitles and, when req.BurnIn is true, attempts
// ffmpeg burn-in. If ffmpeg is not installed, Process does NOT fail; instead
// it returns BurnedIn=false, FallbackReason="ffmpeg_not_found" and the
// generated subtitle attachment.
func (s *Service) Process(ctx context.Context, req Request) (Result, error) {
	res, err := Generate(req)
	if err != nil {
		return Result{}, err
	}
	ffmpegPath, lookErr := s.lookPath(s.ffmpegBin)
	res.FFmpegAvailable = lookErr == nil

	if !req.BurnIn {
		return res, nil
	}
	if lookErr != nil {
		res.BurnedIn = false
		res.FallbackReason = FallbackFFmpegNotFound
		return res, nil
	}
	videoPath := strings.TrimSpace(req.VideoPath)
	if videoPath == "" {
		res.BurnedIn = false
		res.FallbackReason = FallbackVideoPathMissing
		return res, nil
	}
	outPath := strings.TrimSpace(req.OutputVideoPath)
	if outPath == "" {
		outPath = defaultBurnInOutputPath(videoPath)
	}
	if err := s.burnInWithBinary(ctx, ffmpegPath, videoPath, res.SRT, outPath, req.Style); err != nil {
		return Result{}, err
	}
	res.BurnedIn = true
	res.OutputVideoPath = outPath
	return res, nil
}

// BurnIn burns srtContent into videoPath and writes the result to outputPath
// using readable 9:16 styling. Returns an error if ffmpeg is missing or fails.
func (s *Service) BurnIn(ctx context.Context, videoPath, srtContent, outputPath string, style Style) error {
	ffmpegPath, err := s.lookPath(s.ffmpegBin)
	if err != nil {
		return fmt.Errorf("subtitles: ffmpeg not available: %w", err)
	}
	return s.burnInWithBinary(ctx, ffmpegPath, videoPath, srtContent, outputPath, style)
}

func (s *Service) burnInWithBinary(ctx context.Context, ffmpegPath, videoPath, srtContent, outputPath string, style Style) error {
	resolvedStyle, err := normalizeStyle(style)
	if err != nil {
		return err
	}
	cleanVideo := filepath.Clean(videoPath)
	info, err := os.Stat(cleanVideo)
	if err != nil || info.IsDir() {
		return fmt.Errorf("subtitles: input video not accessible: %s", cleanVideo)
	}
	cleanOut := filepath.Clean(outputPath)
	if err := os.MkdirAll(filepath.Dir(cleanOut), 0o755); err != nil {
		return fmt.Errorf("subtitles: create output directory: %w", err)
	}

	tmpDir, err := os.MkdirTemp(s.workDir, "zenitcast-sub-*")
	if err != nil {
		return fmt.Errorf("subtitles: create temp dir: %w", err)
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()

	srtPath := filepath.Join(tmpDir, "captions.srt")
	if err := os.WriteFile(srtPath, []byte(srtContent), 0o600); err != nil {
		return fmt.Errorf("subtitles: write temp srt: %w", err)
	}

	vf := BuildFilter(srtPath, resolvedStyle)
	// Direct exec without shell interpolation.
	cmd := exec.CommandContext(ctx, ffmpegPath,
		"-y",
		"-i", cleanVideo,
		"-vf", vf,
		"-c:v", "libx264",
		"-preset", "veryfast",
		"-crf", "23",
		"-c:a", "copy",
		"-movflags", "+faststart",
		cleanOut,
	)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		excerpt := strings.TrimSpace(stderr.String())
		if len(excerpt) > 400 {
			excerpt = excerpt[len(excerpt)-400:]
		}
		if excerpt != "" {
			return fmt.Errorf("subtitles: ffmpeg burn-in failed: %w (%s)", err, excerpt)
		}
		return fmt.Errorf("subtitles: ffmpeg burn-in failed: %w", err)
	}
	return nil
}

// BuildFilter constructs the ffmpeg libass subtitles video filter expression
// with safe path escaping and high-contrast 9:16 vertical video styling.
func BuildFilter(srtPath string, style Style) string {
	st, err := normalizeStyle(style)
	if err != nil {
		st = defaultStyle(PresetShorts)
	}
	// ASS colour format is &HAABBGGRR (alpha 00 = opaque, 80 = ~50% translucent).
	forceStyle := strings.Join([]string{
		"FontName=" + sanitizeStyleValue(st.FontName),
		fmt.Sprintf("FontSize=%d", st.FontSize),
		"Bold=1",
		"PrimaryColour=&H00FFFFFF",
		"OutlineColour=&H00000000",
		"BackColour=&H80000000",
		"BorderStyle=3",
		"Outline=2",
		"Shadow=1",
		"Alignment=2",
		fmt.Sprintf("MarginV=%d", st.MarginV),
		"MarginL=24",
		"MarginR=24",
	}, ",")
	return fmt.Sprintf("subtitles='%s':force_style='%s'", escapeFFmpegFilterPath(srtPath), forceStyle)
}

func defaultStyle(preset Preset) Style {
	switch preset {
	case PresetReels:
		return Style{Preset: PresetReels, FontName: "DejaVu Sans", FontSize: 20, MarginV: 84}
	case PresetTikTok:
		return Style{Preset: PresetTikTok, FontName: "DejaVu Sans", FontSize: 22, MarginV: 92}
	default:
		return Style{Preset: PresetShorts, FontName: "DejaVu Sans", FontSize: 20, MarginV: 72}
	}
}

func normalizeStyle(st Style) (Style, error) {
	p := Preset(strings.ToLower(strings.TrimSpace(string(st.Preset))))
	if p == "" {
		p = PresetShorts
	}
	switch p {
	case PresetShorts, PresetReels, PresetTikTok:
	default:
		return Style{}, ErrInvalidPreset
	}
	out := defaultStyle(p)
	if fn := sanitizeStyleValue(st.FontName); fn != "" {
		out.FontName = fn
	}
	if st.FontSize > 0 {
		out.FontSize = clampInt(st.FontSize, 10, 72)
	}
	if st.MarginV > 0 {
		out.MarginV = clampInt(st.MarginV, 0, 400)
	}
	return out, nil
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func sanitizeStyleValue(s string) string {
	s = strings.TrimSpace(s)
	replacer := strings.NewReplacer("'", "", ",", "", ":", "", ";", "", "\n", "", "\r", "")
	return replacer.Replace(s)
}

func escapeFFmpegFilterPath(p string) string {
	p = filepath.ToSlash(filepath.Clean(p))
	r := strings.NewReplacer(
		`\`, `\\`,
		`:`, `\:`,
		`'`, `\'`,
		`[`, `\[`,
		`]`, `\]`,
		`,`, `\,`,
		`;`, `\;`,
	)
	return r.Replace(p)
}

func defaultBurnInOutputPath(videoPath string) string {
	clean := filepath.Clean(videoPath)
	ext := filepath.Ext(clean)
	if ext == "" {
		ext = ".mp4"
	}
	stem := strings.TrimSuffix(clean, filepath.Ext(clean))
	return stem + "_subtitled" + ext
}
