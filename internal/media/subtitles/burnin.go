package subtitles

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"unicode"
)

// ServiceOptions configure the subtitle processing service.
type ServiceOptions struct {
	// FFmpegBin is the executable name or path (default "ffmpeg").
	FFmpegBin string
	// LookPath resolves FFmpegBin (default exec.LookPath). Injectable in tests.
	LookPath func(file string) (string, error)
	// WorkDir holds temporary subtitle files (default os.TempDir()).
	WorkDir string
	// AllowedDir, when non-empty, confines input VideoPath and output
	// OutputVideoPath to this directory (symlinks resolved) to prevent
	// path traversal and arbitrary filesystem access.
	AllowedDir string
}

// Service generates SRT/WebVTT subtitles and optionally burns them into a
// video via ffmpeg with graceful fallback when ffmpeg is not installed.
type Service struct {
	ffmpegBin  string
	lookPath   func(string) (string, error)
	workDir    string
	allowedDir string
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
	return &Service{
		ffmpegBin:  bin,
		lookPath:   lp,
		workDir:    wd,
		allowedDir: strings.TrimSpace(opts.AllowedDir),
	}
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
	resolvedOut, err := s.burnInWithBinary(ctx, ffmpegPath, videoPath, res.SRT, outPath, req.Style)
	if err != nil {
		return Result{}, err
	}
	res.BurnedIn = true
	res.OutputVideoPath = resolvedOut
	return res, nil
}

// BurnIn burns srtContent into videoPath and writes the result to outputPath
// using readable 9:16 styling. Returns an error if ffmpeg is missing or fails.
func (s *Service) BurnIn(ctx context.Context, videoPath, srtContent, outputPath string, style Style) error {
	ffmpegPath, err := s.lookPath(s.ffmpegBin)
	if err != nil {
		return fmt.Errorf("subtitles: ffmpeg not available: %w", err)
	}
	_, err = s.burnInWithBinary(ctx, ffmpegPath, videoPath, srtContent, outputPath, style)
	return err
}

func (s *Service) burnInWithBinary(ctx context.Context, ffmpegPath, videoPath, srtContent, outputPath string, style Style) (string, error) {
	resolvedStyle, err := normalizeStyle(style)
	if err != nil {
		return "", err
	}
	realVideo, err := s.resolveInputVideo(videoPath)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(outputPath) == "" {
		outputPath = defaultBurnInOutputPath(realVideo)
	}
	realOut, err := s.resolveOutputVideo(outputPath, realVideo)
	if err != nil {
		return "", err
	}
	outDir := filepath.Dir(realOut)
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return "", fmt.Errorf("subtitles: create output directory: %w", err)
	}

	tmpDir, err := os.MkdirTemp(s.workDir, "zenitcast-sub-*")
	if err != nil {
		return "", fmt.Errorf("subtitles: create temp dir: %w", err)
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()

	srtPath := filepath.Join(tmpDir, "captions.srt")
	if err := os.WriteFile(srtPath, []byte(srtContent), 0o600); err != nil {
		return "", fmt.Errorf("subtitles: write temp srt: %w", err)
	}

	ext := filepath.Ext(realOut)
	if ext == "" {
		ext = ".mp4"
	}
	tmpOutFile, err := os.CreateTemp(outDir, ".zenitcast-sub-*"+ext)
	if err != nil {
		return "", fmt.Errorf("subtitles: create temp output: %w", err)
	}
	tmpOut := tmpOutFile.Name()
	_ = tmpOutFile.Close()
	committed := false
	defer func() {
		if !committed {
			_ = os.Remove(tmpOut)
		}
	}()

	vf := BuildFilter(srtPath, resolvedStyle)
	// Direct exec without shell interpolation; -nostdin avoids blocking on stdin.
	cmd := exec.CommandContext(ctx, ffmpegPath,
		"-nostdin",
		"-y",
		"-i", realVideo,
		"-vf", vf,
		"-c:v", "libx264",
		"-preset", "veryfast",
		"-crf", "23",
		"-c:a", "copy",
		"-movflags", "+faststart",
		tmpOut,
	)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		excerpt := strings.TrimSpace(stderr.String())
		if len(excerpt) > 400 {
			excerpt = excerpt[len(excerpt)-400:]
		}
		if excerpt != "" {
			return "", fmt.Errorf("subtitles: ffmpeg burn-in failed: %w (%s)", err, excerpt)
		}
		return "", fmt.Errorf("subtitles: ffmpeg burn-in failed: %w", err)
	}
	if err := os.Rename(tmpOut, realOut); err != nil {
		return "", fmt.Errorf("subtitles: finalize burn-in output: %w", err)
	}
	committed = true
	return realOut, nil
}

func (s *Service) resolveInputVideo(videoPath string) (string, error) {
	videoPath = strings.TrimSpace(videoPath)
	if videoPath == "" || strings.ContainsRune(videoPath, 0) || hasParentTraversal(videoPath) {
		return "", ErrPathNotAllowed
	}
	target := videoPath
	if s.allowedDir != "" && !filepath.IsAbs(target) {
		target = filepath.Join(s.allowedDir, target)
	}
	absVideo, err := filepath.Abs(target)
	if err != nil {
		return "", ErrPathNotAllowed
	}
	var absBase, realBase string
	if s.allowedDir != "" {
		absBase, err = filepath.Abs(s.allowedDir)
		if err != nil {
			return "", ErrPathNotAllowed
		}
		realBase = absBase
		if rb, rerr := filepath.EvalSymlinks(absBase); rerr == nil {
			realBase = rb
		}
		// Check lexical confinement BEFORE probing the filesystem so paths
		// outside AllowedDir cannot be probed for existence (allowing both the
		// logical AllowedDir and its symlink-resolved canonical path).
		if !isWithinDir(absBase, absVideo) && !isWithinDir(realBase, absVideo) {
			return "", ErrPathNotAllowed
		}
	}
	realVideo, err := filepath.EvalSymlinks(absVideo)
	if err != nil {
		return "", fmt.Errorf("%w: %s", ErrVideoNotAccessible, filepath.Base(absVideo))
	}
	if s.allowedDir != "" && !isWithinDir(realBase, realVideo) {
		return "", ErrPathNotAllowed
	}
	info, err := os.Stat(realVideo)
	if err != nil || !info.Mode().IsRegular() {
		return "", fmt.Errorf("%w: %s", ErrVideoNotAccessible, filepath.Base(absVideo))
	}
	return realVideo, nil
}

func (s *Service) resolveOutputVideo(outputPath, realVideo string) (string, error) {
	outputPath = strings.TrimSpace(outputPath)
	if outputPath == "" || strings.ContainsRune(outputPath, 0) || hasParentTraversal(outputPath) {
		return "", ErrPathNotAllowed
	}
	target := outputPath
	if s.allowedDir != "" && !filepath.IsAbs(target) {
		target = filepath.Join(s.allowedDir, target)
	}
	absOut, err := filepath.Abs(target)
	if err != nil {
		return "", ErrPathNotAllowed
	}
	var absBase, realBase string
	if s.allowedDir != "" {
		absBase, err = filepath.Abs(s.allowedDir)
		if err != nil {
			return "", ErrPathNotAllowed
		}
		realBase = absBase
		if rb, rerr := filepath.EvalSymlinks(absBase); rerr == nil {
			realBase = rb
		}
		// Check lexical confinement before touching the filesystem.
		if !isWithinDir(absBase, absOut) && !isWithinDir(realBase, absOut) {
			return "", ErrPathNotAllowed
		}
	}
	resolvedOut, err := resolvePathWithSymlinks(absOut)
	if err != nil {
		return "", ErrPathNotAllowed
	}
	if s.allowedDir != "" && !isWithinDir(realBase, resolvedOut) {
		return "", ErrPathNotAllowed
	}
	if resolvedOut == realVideo {
		return "", ErrPathNotAllowed
	}
	if info, err := os.Lstat(resolvedOut); err == nil && !info.Mode().IsRegular() {
		return "", ErrPathNotAllowed
	}
	return resolvedOut, nil
}

// resolvePathWithSymlinks resolves symlinks on the deepest existing ancestor of
// absPath and re-joins the remaining non-existent path components.
func resolvePathWithSymlinks(absPath string) (string, error) {
	cur := absPath
	var tail []string
	for {
		if resolved, err := filepath.EvalSymlinks(cur); err == nil {
			for i := len(tail) - 1; i >= 0; i-- {
				resolved = filepath.Join(resolved, tail[i])
			}
			return resolved, nil
		} else if !os.IsNotExist(err) {
			return "", err
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return absPath, nil
		}
		tail = append(tail, filepath.Base(cur))
		cur = parent
	}
}

func hasParentTraversal(p string) bool {
	for _, seg := range strings.FieldsFunc(p, func(r rune) bool { return r == '/' || r == '\\' }) {
		if seg == ".." {
			return true
		}
	}
	return false
}

func isWithinDir(base, target string) bool {
	rel, err := filepath.Rel(base, target)
	if err != nil {
		return false
	}
	return rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator)) && !filepath.IsAbs(rel)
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

const maxStyleValueRunes = 64

func sanitizeStyleValue(s string) string {
	var b strings.Builder
	count := 0
	for _, r := range strings.TrimSpace(s) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == ' ' || r == '-' || r == '_' || r == '.' {
			b.WriteRune(r)
			count++
			if count >= maxStyleValueRunes {
				break
			}
		}
	}
	return strings.TrimSpace(b.String())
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
