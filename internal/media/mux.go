package media

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ErrFFmpegUnavailable is returned when the ffmpeg binary cannot be found or
// invoked on the host system.
var ErrFFmpegUnavailable = errors.New("media: ffmpeg is not available")

// ErrFFprobeUnavailable is returned when the ffprobe binary cannot be found or
// invoked on the host system.
var ErrFFprobeUnavailable = errors.New("media: ffprobe is not available")

// Default FFmpeg and FFprobe execution limits.
const (
	DefaultMuxTimeout   = 2 * time.Minute
	DefaultProbeTimeout = 15 * time.Second
	DefaultMuxKillGrace = 2 * time.Second
	maxMuxStderrBytes   = 16 << 10 // 16 KiB
	maxProbeStdoutBytes = 4 << 10  // 4 KiB
)

// Voiceover mastering defaults and safe bounds.
const (
	defaultVoiceoverMaxTempo   = 1.15
	minVoiceoverMaxTempo       = 1.0
	maxVoiceoverMaxTempo       = 1.5
	defaultVoiceoverTargetLUFS = -14.0
	minVoiceoverTargetLUFS     = -24.0
	maxVoiceoverTargetLUFS     = -9.0
	maxVoiceoverLeadInMS       = 3000
	voiceoverSafetyMarginSec   = 0.15
	voiceoverMinAvailSec       = 1.0
	voiceoverMinTempo          = 1.01
	voiceoverFadeOutSec        = 0.35
	defaultVoiceoverBedGainDB  = -25.0
	minVoiceoverBedGainDB      = -36.0
	maxVoiceoverBedGainDB      = -16.0
)

// MuxerOption configures a Muxer.
type MuxerOption func(*Muxer)

// WithFFmpegBinary overrides the ffmpeg executable path (useful in tests or
// custom deployments). Passing an empty string disables the binary.
func WithFFmpegBinary(bin string) MuxerOption {
	return func(m *Muxer) {
		m.binarySet = true
		m.binary = strings.TrimSpace(bin)
	}
}

// WithFFprobeBinary overrides the ffprobe executable path (useful in tests or
// custom deployments). Passing an empty string disables ffprobe explicitly.
func WithFFprobeBinary(bin string) MuxerOption {
	return func(m *Muxer) {
		m.probeBinarySet = true
		m.probeBinary = strings.TrimSpace(bin)
	}
}

// WithMuxTimeout overrides the maximum duration of a single mux operation.
func WithMuxTimeout(d time.Duration) MuxerOption {
	return func(m *Muxer) {
		if d > 0 {
			m.timeout = d
		}
	}
}

// LoudnormMeasurement holds EBU R128 loudness stats returned by ffmpeg's
// loudnorm pass-1 analysis for optional 2-pass linear normalization.
type LoudnormMeasurement struct {
	InputI       string `json:"input_i"`
	InputTP      string `json:"input_tp"`
	InputLRA     string `json:"input_lra"`
	InputThresh  string `json:"input_thresh"`
	TargetOffset string `json:"target_offset"`
}

func (lm *LoudnormMeasurement) valid() bool {
	if lm == nil {
		return false
	}
	for _, raw := range []string{lm.InputI, lm.InputTP, lm.InputLRA, lm.InputThresh, lm.TargetOffset} {
		s := strings.TrimSpace(raw)
		if s == "" {
			return false
		}
		v, err := strconv.ParseFloat(s, 64)
		if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
			return false
		}
	}
	return true
}

func parseLoudnormMeasurement(stderr string) (*LoudnormMeasurement, bool) {
	idx := strings.LastIndex(stderr, `"input_i"`)
	if idx < 0 {
		return nil, false
	}
	start := strings.LastIndexByte(stderr[:idx], '{')
	if start < 0 {
		return nil, false
	}
	end := strings.IndexByte(stderr[idx:], '}')
	if end < 0 {
		return nil, false
	}
	blob := stderr[start : idx+end+1]
	var lm LoudnormMeasurement
	if err := json.Unmarshal([]byte(blob), &lm); err != nil {
		return nil, false
	}
	lm.InputI = strings.TrimSpace(lm.InputI)
	lm.InputTP = strings.TrimSpace(lm.InputTP)
	lm.InputLRA = strings.TrimSpace(lm.InputLRA)
	lm.InputThresh = strings.TrimSpace(lm.InputThresh)
	lm.TargetOffset = strings.TrimSpace(lm.TargetOffset)
	if !lm.valid() {
		return nil, false
	}
	return &lm, true
}

// MeasureLoudnorm runs ffmpeg loudnorm pass-1 analysis on audioPath and
// returns parsed EBU R128 measurements suitable for 2-pass linear loudnorm.
func (m *Muxer) MeasureLoudnorm(ctx context.Context, audioPath string, opts MuxVoiceoverOptions) (*LoudnormMeasurement, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := validateAbsoluteMediaPath(audioPath); err != nil {
		return nil, err
	}
	bin := m.resolvePath()
	if bin == "" {
		return nil, ErrFFmpegUnavailable
	}

	opts = normalizeVoiceoverOptions(opts)
	lra := "11"
	preChain := "highpass=f=80"
	if opts.StudioPolish {
		lra = "9"
		preChain = "highpass=f=80,lowpass=f=15000,acompressor=threshold=-18dB:ratio=2.2:attack=12:release=140:makeup=1.5"
	}
	filter := fmt.Sprintf("%s,loudnorm=I=%.1f:TP=-1.5:LRA=%s:print_format=json", preChain, opts.TargetLUFS, lra)

	timeout := DefaultProbeTimeout
	if m.timeout > 0 && m.timeout < timeout {
		timeout = m.timeout
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	args := []string{
		"-y", "-hide_banner", "-nostats",
		"-filter_threads", "1",
		"-i", audioPath,
		"-af", filter,
		"-f", "null", "-",
	}
	cmd := exec.Command(bin, args...)
	configureMuxCmd(cmd)
	cmd.WaitDelay = DefaultMuxKillGrace

	stderr := newTailBuffer(maxMuxStderrBytes)
	cmd.Stderr = stderr

	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("media: start ffmpeg loudnorm measure: %w", err)
	}
	waitCh := make(chan error, 1)
	go func() {
		waitCh <- cmd.Wait()
	}()

	select {
	case err := <-waitCh:
		if err != nil {
			tail := strings.TrimSpace(stderr.String())
			if tail != "" {
				return nil, fmt.Errorf("media: ffmpeg loudnorm measure failed: %w: %s", err, tail)
			}
			return nil, fmt.Errorf("media: ffmpeg loudnorm measure failed: %w", err)
		}
		lm, ok := parseLoudnormMeasurement(stderr.String())
		if !ok {
			return nil, fmt.Errorf("%w: invalid loudnorm measurement output", ErrInvalidMedia)
		}
		return lm, nil
	case <-runCtx.Done():
		killMuxProcess(cmd, waitCh, DefaultMuxKillGrace)
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if errors.Is(runCtx.Err(), context.DeadlineExceeded) {
			return nil, fmt.Errorf("media: ffmpeg loudnorm measure timed out after %s: %w", timeout, runCtx.Err())
		}
		return nil, runCtx.Err()
	}
}

// MuxVoiceoverOptions controls broadcast-grade voiceover mastering when muxing
// a video stream with an external speech track.
type MuxVoiceoverOptions struct {
	Loudnorm          bool
	TwoPassLoudnorm   bool
	StudioPolish      bool
	LeadInMS          int
	MaxTempo          float64
	TargetLUFS        float64
	KeepVideoDuration bool
	BedPath           string
	BedGainDB         float64
}

// Muxer wraps the optional host ffmpeg/ffprobe binaries to combine a video
// stream with an audio stream. All methods degrade gracefully when binaries are
// not installed.
type Muxer struct {
	binarySet      bool
	binary         string
	probeBinarySet bool
	probeBinary    string
	timeout        time.Duration

	lookOnce      sync.Once
	resolved      string
	probeLookOnce sync.Once
	probeResolved string
}

// NewMuxer constructs a Muxer with optional overrides. By default it resolves
// "ffmpeg" from PATH lazily and enforces a 2-minute timeout per mux invocation.
func NewMuxer(opts ...MuxerOption) *Muxer {
	m := &Muxer{
		timeout: DefaultMuxTimeout,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(m)
		}
	}
	return m
}

func lookupExecutable(bin string) string {
	path, err := exec.LookPath(bin)
	if err != nil {
		return ""
	}
	info, statErr := os.Stat(path)
	if statErr != nil || info.IsDir() {
		return ""
	}
	return path
}

// resolvePath returns the validated executable path for ffmpeg, or "" if
// unavailable. It never returns an error or panics.
func (m *Muxer) resolvePath() string {
	if m == nil {
		return ""
	}
	m.lookOnce.Do(func() {
		if m.binarySet {
			if m.binary == "" {
				return
			}
			m.resolved = lookupExecutable(m.binary)
			return
		}
		m.resolved = lookupExecutable("ffmpeg")
	})
	return m.resolved
}

// resolveProbePath returns the validated executable path for ffprobe, or "" if
// unavailable. It never returns an error or panics.
func (m *Muxer) resolveProbePath() string {
	if m == nil {
		return ""
	}
	m.probeLookOnce.Do(func() {
		if m.probeBinarySet {
			if m.probeBinary == "" {
				return
			}
			m.probeResolved = lookupExecutable(m.probeBinary)
			return
		}
		if m.binarySet && m.binary == "" {
			return
		}
		if ffmpegPath := m.resolvePath(); ffmpegPath != "" {
			siblingName := "ffprobe"
			if ext := filepath.Ext(ffmpegPath); strings.EqualFold(ext, ".exe") {
				siblingName += ext
			}
			sibling := filepath.Join(filepath.Dir(ffmpegPath), siblingName)
			if resolved := lookupExecutable(sibling); resolved != "" {
				m.probeResolved = resolved
				return
			}
		}
		m.probeResolved = lookupExecutable("ffprobe")
	})
	return m.probeResolved
}

// Available reports whether ffmpeg is present and usable.
func (m *Muxer) Available() bool {
	return m.resolvePath() != ""
}

// ProbeAvailable reports whether ffprobe is present and usable.
func (m *Muxer) ProbeAvailable() bool {
	return m.resolveProbePath() != ""
}

func validateAbsoluteMediaPath(p string) error {
	if strings.TrimSpace(p) == "" {
		return fmt.Errorf("%w: media path is required", ErrInvalidMedia)
	}
	// Guard against relative paths, flags starting with "-", protocol prefixes,
	// or embedded NUL bytes.
	if strings.HasPrefix(p, "-") || !filepath.IsAbs(p) || strings.ContainsRune(p, '\x00') {
		return fmt.Errorf("%w: media path must be absolute", ErrInvalidMedia)
	}
	return nil
}

// ProbeDuration inspects the container duration of mediaPath using ffprobe
// without invoking a shell.
func (m *Muxer) ProbeDuration(ctx context.Context, mediaPath string) (time.Duration, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if err := validateAbsoluteMediaPath(mediaPath); err != nil {
		return 0, err
	}
	bin := m.resolveProbePath()
	if bin == "" {
		return 0, ErrFFprobeUnavailable
	}

	timeout := DefaultProbeTimeout
	if m.timeout > 0 && m.timeout < timeout {
		timeout = m.timeout
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	// Pure argv list — never invoke a shell.
	args := []string{
		"-v", "error",
		"-show_entries", "format=duration",
		"-of", "default=noprint_wrappers=1:nokey=1",
		mediaPath,
	}
	cmd := exec.Command(bin, args...)
	configureMuxCmd(cmd)
	cmd.WaitDelay = DefaultMuxKillGrace

	stdout := newTailBuffer(maxProbeStdoutBytes)
	stderr := newTailBuffer(maxMuxStderrBytes)
	cmd.Stdout = stdout
	cmd.Stderr = stderr

	if err := cmd.Start(); err != nil {
		return 0, fmt.Errorf("media: start ffprobe: %w", err)
	}

	waitCh := make(chan error, 1)
	go func() {
		waitCh <- cmd.Wait()
	}()

	select {
	case err := <-waitCh:
		if err != nil {
			tail := strings.TrimSpace(stderr.String())
			if tail != "" {
				return 0, fmt.Errorf("media: ffprobe failed: %w: %s", err, tail)
			}
			return 0, fmt.Errorf("media: ffprobe failed: %w", err)
		}
		raw := strings.TrimSpace(stdout.String())
		if raw == "" || strings.EqualFold(raw, "N/A") {
			return 0, fmt.Errorf("%w: ffprobe returned no duration", ErrInvalidMedia)
		}
		secs, parseErr := strconv.ParseFloat(raw, 64)
		if parseErr != nil || math.IsNaN(secs) || math.IsInf(secs, 0) || secs <= 0 {
			return 0, fmt.Errorf("%w: invalid ffprobe duration %q", ErrInvalidMedia, raw)
		}
		dur := time.Duration(math.Round(secs * float64(time.Second)))
		if dur <= 0 {
			return 0, fmt.Errorf("%w: non-positive ffprobe duration %q", ErrInvalidMedia, raw)
		}
		return dur, nil
	case <-runCtx.Done():
		killMuxProcess(cmd, waitCh, DefaultMuxKillGrace)
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		if errors.Is(runCtx.Err(), context.DeadlineExceeded) {
			return 0, fmt.Errorf("media: ffprobe timed out after %s: %w", timeout, runCtx.Err())
		}
		return 0, runCtx.Err()
	}
}

// Mux combines videoPath and audioPath into outPath using ffmpeg without
// invoking a shell. It uses stream copy for video and AAC encoding for audio,
// truncating to the shorter stream (-shortest).
func (m *Muxer) Mux(ctx context.Context, videoPath, audioPath, outPath string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	bin := m.resolvePath()
	if bin == "" {
		return ErrFFmpegUnavailable
	}
	if err := validateMuxPaths(videoPath, audioPath, outPath); err != nil {
		return err
	}
	return m.execMux(ctx, bin, outPath, func(tmpPath string) []string {
		return muxFFmpegArgs(videoPath, audioPath, tmpPath)
	})
}

// MuxVoiceover combines videoPath and audioPath into outPath using ffmpeg with
// broadcast-grade audio mastering. When KeepVideoDuration is enabled and
// ffprobe is available, it preserves the full video duration by padding short
// speech with silence, smoothly time-fitting slightly long speech up to
// MaxTempo, and applying a clean fade-out when speech still exceeds the video.
func (m *Muxer) MuxVoiceover(ctx context.Context, videoPath, audioPath, outPath string, opts MuxVoiceoverOptions) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	bin := m.resolvePath()
	if bin == "" {
		return ErrFFmpegUnavailable
	}
	if err := validateMuxPaths(videoPath, audioPath, outPath); err != nil {
		return err
	}

	opts = normalizeVoiceoverOptions(opts)
	if strings.TrimSpace(opts.BedPath) != "" {
		if err := validateAbsoluteMediaPath(opts.BedPath); err != nil {
			return fmt.Errorf("%w: bed path must be absolute and valid", ErrInvalidMedia)
		}
		info, statErr := os.Stat(opts.BedPath)
		if statErr != nil || !info.Mode().IsRegular() || info.Size() == 0 {
			return fmt.Errorf("%w: bed path must be a non-empty regular file", ErrInvalidMedia)
		}
	}

	var videoDur, audioDur time.Duration
	if opts.KeepVideoDuration && m.ProbeAvailable() {
		if d, err := m.ProbeDuration(ctx, videoPath); err == nil && d > 0 {
			videoDur = d
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if d, err := m.ProbeDuration(ctx, audioPath); err == nil && d > 0 {
			audioDur = d
		}
		if err := ctx.Err(); err != nil {
			return err
		}
	}

	var meas *LoudnormMeasurement
	if opts.Loudnorm && opts.TwoPassLoudnorm {
		if lm, merr := m.MeasureLoudnorm(ctx, audioPath, opts); merr == nil && lm.valid() {
			meas = lm
		}
		if err := ctx.Err(); err != nil {
			return err
		}
	}

	return m.execMux(ctx, bin, outPath, func(tmpPath string) []string {
		return muxVoiceoverFFmpegArgsWithMeasurement(videoPath, audioPath, tmpPath, opts, videoDur, audioDur, meas)
	})
}

func validateMuxPaths(videoPath, audioPath, outPath string) error {
	if strings.TrimSpace(videoPath) == "" || strings.TrimSpace(audioPath) == "" || strings.TrimSpace(outPath) == "" {
		return fmt.Errorf("%w: video, audio, and output paths are required", ErrInvalidMedia)
	}
	if err := validateAbsoluteMediaPath(videoPath); err != nil {
		return fmt.Errorf("%w: mux paths must be absolute", ErrInvalidMedia)
	}
	if err := validateAbsoluteMediaPath(audioPath); err != nil {
		return fmt.Errorf("%w: mux paths must be absolute", ErrInvalidMedia)
	}
	if err := validateAbsoluteMediaPath(outPath); err != nil {
		return fmt.Errorf("%w: mux paths must be absolute", ErrInvalidMedia)
	}
	return nil
}

func (m *Muxer) execMux(ctx context.Context, bin, outPath string, buildArgs func(tmpPath string) []string) error {
	timeout := m.timeout
	if timeout <= 0 {
		timeout = DefaultMuxTimeout
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	ext := filepath.Ext(outPath)
	tmpFile, err := os.CreateTemp(filepath.Dir(outPath), ".mux-*"+ext)
	if err != nil {
		return fmt.Errorf("media: create temp mux file: %w", err)
	}
	tmpPath := tmpFile.Name()
	if err := tmpFile.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("media: close temp mux file: %w", err)
	}
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	// Pure argv list — never invoke a shell.
	args := buildArgs(tmpPath)
	cmd := exec.Command(bin, args...)
	configureMuxCmd(cmd)
	cmd.WaitDelay = DefaultMuxKillGrace

	stderr := newTailBuffer(maxMuxStderrBytes)
	cmd.Stderr = stderr

	if err := cmd.Start(); err != nil {
		return fmt.Errorf("media: start ffmpeg: %w", err)
	}

	waitCh := make(chan error, 1)
	go func() {
		waitCh <- cmd.Wait()
	}()

	select {
	case err := <-waitCh:
		if err != nil {
			tail := strings.TrimSpace(stderr.String())
			if tail != "" {
				return fmt.Errorf("media: ffmpeg mux failed: %w: %s", err, tail)
			}
			return fmt.Errorf("media: ffmpeg mux failed: %w", err)
		}
		if err := os.Rename(tmpPath, outPath); err != nil {
			return fmt.Errorf("media: commit mux output: %w", err)
		}
		cleanup = false
		return nil
	case <-runCtx.Done():
		killMuxProcess(cmd, waitCh, DefaultMuxKillGrace)
		if err := ctx.Err(); err != nil {
			return err
		}
		if errors.Is(runCtx.Err(), context.DeadlineExceeded) {
			return fmt.Errorf("media: ffmpeg mux timed out after %s: %w", timeout, runCtx.Err())
		}
		return runCtx.Err()
	}
}

func normalizeVoiceoverOptions(opts MuxVoiceoverOptions) MuxVoiceoverOptions {
	if math.IsNaN(opts.MaxTempo) || math.IsInf(opts.MaxTempo, 0) || opts.MaxTempo <= 0 {
		opts.MaxTempo = defaultVoiceoverMaxTempo
	} else if opts.MaxTempo < minVoiceoverMaxTempo {
		opts.MaxTempo = minVoiceoverMaxTempo
	} else if opts.MaxTempo > maxVoiceoverMaxTempo {
		opts.MaxTempo = maxVoiceoverMaxTempo
	}

	if math.IsNaN(opts.TargetLUFS) || math.IsInf(opts.TargetLUFS, 0) || opts.TargetLUFS == 0 {
		opts.TargetLUFS = defaultVoiceoverTargetLUFS
	} else if opts.TargetLUFS < minVoiceoverTargetLUFS {
		opts.TargetLUFS = minVoiceoverTargetLUFS
	} else if opts.TargetLUFS > maxVoiceoverTargetLUFS {
		opts.TargetLUFS = maxVoiceoverTargetLUFS
	}

	if opts.LeadInMS < 0 {
		opts.LeadInMS = 0
	} else if opts.LeadInMS > maxVoiceoverLeadInMS {
		opts.LeadInMS = maxVoiceoverLeadInMS
	}

	if strings.TrimSpace(opts.BedPath) != "" || opts.BedGainDB != 0 {
		if math.IsNaN(opts.BedGainDB) || math.IsInf(opts.BedGainDB, 0) || opts.BedGainDB == 0 {
			opts.BedGainDB = defaultVoiceoverBedGainDB
		} else if opts.BedGainDB < minVoiceoverBedGainDB {
			opts.BedGainDB = minVoiceoverBedGainDB
		} else if opts.BedGainDB > maxVoiceoverBedGainDB {
			opts.BedGainDB = maxVoiceoverBedGainDB
		}
	}

	return opts
}

func buildVoiceoverAudioFilter(opts MuxVoiceoverOptions, videoDur, audioDur time.Duration) string {
	return buildVoiceoverAudioFilterWithMeasurement(opts, videoDur, audioDur, nil)
}

func formatLoudnormFilter(targetLUFS float64, lra string, meas *LoudnormMeasurement) string {
	base := fmt.Sprintf("loudnorm=I=%.1f:TP=-1.5:LRA=%s", targetLUFS, lra)
	if meas.valid() {
		return fmt.Sprintf("%s:measured_I=%s:measured_TP=%s:measured_LRA=%s:measured_thresh=%s:offset=%s:linear=true",
			base, meas.InputI, meas.InputTP, meas.InputLRA, meas.InputThresh, meas.TargetOffset)
	}
	return base
}

func buildVoiceoverAudioFilterWithMeasurement(opts MuxVoiceoverOptions, videoDur, audioDur time.Duration, meas *LoudnormMeasurement) string {
	opts = normalizeVoiceoverOptions(opts)

	var filters []string
	var fadeFilter string

	if opts.KeepVideoDuration && videoDur > 0 && audioDur > 0 {
		videoSec := videoDur.Seconds()
		audioSec := audioDur.Seconds()
		leadInSec := float64(opts.LeadInMS) / 1000.0
		availSec := videoSec - leadInSec - voiceoverSafetyMarginSec

		appliedRatio := 1.0
		if audioSec > availSec && availSec > voiceoverMinAvailSec {
			ratio := audioSec / availSec
			if ratio > opts.MaxTempo {
				ratio = opts.MaxTempo
			}
			if ratio > voiceoverMinTempo {
				filters = append(filters, fmt.Sprintf("atempo=%.2f", ratio))
				appliedRatio = ratio
			}
		}

		effectiveAudioSec := audioSec/appliedRatio + leadInSec
		if effectiveAudioSec > videoSec {
			fadeStart := videoSec - voiceoverFadeOutSec
			if fadeStart < 0 {
				fadeStart = 0
			}
			fadeFilter = fmt.Sprintf("afade=t=out:st=%.3f:d=0.35", fadeStart)
		}
	}

	if opts.LeadInMS > 0 {
		filters = append(filters, fmt.Sprintf("adelay=%d|%d", opts.LeadInMS, opts.LeadInMS))
	}

	if opts.StudioPolish {
		filters = append(filters, "highpass=f=80,lowpass=f=15000,acompressor=threshold=-18dB:ratio=2.2:attack=12:release=140:makeup=1.5")
		if opts.Loudnorm {
			filters = append(filters, formatLoudnormFilter(opts.TargetLUFS, "9", meas))
		}
	} else if opts.Loudnorm {
		filters = append(filters, "highpass=f=80,"+formatLoudnormFilter(opts.TargetLUFS, "11", meas))
	}

	if opts.KeepVideoDuration && videoDur > 0 {
		filters = append(filters, fmt.Sprintf("apad=whole_dur=%.3f", videoDur.Seconds()))
	}

	if fadeFilter != "" {
		filters = append(filters, fadeFilter)
	}

	return strings.Join(filters, ",")
}

func muxVoiceoverFFmpegArgs(videoPath, audioPath, outPath string, opts MuxVoiceoverOptions, videoDur, audioDur time.Duration) []string {
	return muxVoiceoverFFmpegArgsWithMeasurement(videoPath, audioPath, outPath, opts, videoDur, audioDur, nil)
}

func muxVoiceoverFFmpegArgsWithMeasurement(videoPath, audioPath, outPath string, opts MuxVoiceoverOptions, videoDur, audioDur time.Duration, meas *LoudnormMeasurement) []string {
	opts = normalizeVoiceoverOptions(opts)

	if bedPath := strings.TrimSpace(opts.BedPath); bedPath != "" {
		voChain := buildVoiceoverAudioFilterWithMeasurement(opts, videoDur, audioDur, meas)
		if voChain == "" {
			voChain = "anull"
		}
		bedFadeOut := ""
		if videoDur > 0 {
			fs := max(0.0, videoDur.Seconds()-1.2)
			bedFadeOut = fmt.Sprintf(",afade=t=out:st=%.3f:d=1.2", fs)
		}
		bedChain := fmt.Sprintf("[2:a]volume=%.1fdB,afade=t=in:st=0:d=0.6%s[bed]", opts.BedGainDB, bedFadeOut)
		fc := fmt.Sprintf(
			"[1:a]%s,asplit=2[vo][vosc];%s;[bed][vosc]sidechaincompress=threshold=0.02:ratio=6:attack=25:release=350[bedduck];[vo][bedduck]amix=inputs=2:duration=first:normalize=0,alimiter=limit=0.95[aout]",
			voChain, bedChain,
		)
		args := []string{
			"-y",
			"-filter_complex_threads", "1",
			"-i", videoPath,
			"-i", audioPath,
			"-i", bedPath,
			"-filter_complex", fc,
			"-map", "0:v:0",
			"-map", "[aout]",
			"-c:v", "copy",
			"-threads", "2",
			"-c:a", "aac",
			"-profile:a", "aac_low",
			"-b:a", "128k",
			"-ar", "48000",
			"-ac", "2",
			"-movflags", "+faststart",
		}
		if opts.KeepVideoDuration && videoDur > 0 {
			args = append(args, "-t", fmt.Sprintf("%.3f", videoDur.Seconds()))
		} else {
			args = append(args, "-shortest")
		}
		args = append(args, outPath)
		return args
	}

	args := []string{
		"-y",
		"-filter_threads", "1",
		"-i", videoPath,
		"-i", audioPath,
		"-map", "0:v:0",
		"-map", "1:a:0",
		"-c:v", "copy",
		"-threads", "2",
	}
	if af := buildVoiceoverAudioFilterWithMeasurement(opts, videoDur, audioDur, meas); af != "" {
		args = append(args, "-af", af)
	}
	args = append(args,
		"-c:a", "aac",
		"-profile:a", "aac_low",
		"-b:a", "128k",
		"-ar", "48000",
		"-ac", "2",
		"-movflags", "+faststart",
	)
	if opts.KeepVideoDuration && videoDur > 0 {
		args = append(args, "-t", fmt.Sprintf("%.3f", videoDur.Seconds()))
	} else {
		args = append(args, "-shortest")
	}
	args = append(args, outPath)
	return args
}

// ProbeAudioDurationSecs determines the duration of in-memory audio bytes in
// seconds using ffprobe when available, falling back to a pure-Go PCM WAV
// header parse. Returns 0 if the duration cannot be determined safely.
func (m *Muxer) ProbeAudioDurationSecs(ctx context.Context, data []byte, mime string) float64 {
	if len(data) == 0 {
		return 0
	}
	if m != nil && m.ProbeAvailable() {
		ext := ExtensionForMIME(mime)
		if ext == "" {
			ext = ".wav"
		}
		tmpDir, err := os.MkdirTemp("", "zenitcast-aprobe-*")
		if err == nil {
			defer os.RemoveAll(tmpDir)
			p := filepath.Join(tmpDir, "audio"+ext)
			if werr := os.WriteFile(p, data, 0o600); werr == nil {
				if d, perr := m.ProbeDuration(ctx, p); perr == nil && d > 0 {
					return d.Seconds()
				}
			}
		}
	}
	return parsePCMWAVDurationSecs(data)
}

func parsePCMWAVDurationSecs(data []byte) float64 {
	if len(data) < 44 {
		return 0
	}
	if string(data[0:4]) != "RIFF" || string(data[8:12]) != "WAVE" {
		return 0
	}
	var byteRate uint32
	var dataSize uint32
	off := 12
	for off+8 <= len(data) {
		chunkID := string(data[off : off+4])
		chunkSize := binary.LittleEndian.Uint32(data[off+4 : off+8])
		off += 8
		if chunkID == "fmt " && chunkSize >= 16 && off+16 <= len(data) {
			byteRate = binary.LittleEndian.Uint32(data[off+8 : off+12])
		} else if chunkID == "data" {
			dataSize = chunkSize
			break
		}
		step := int(chunkSize)
		if step%2 == 1 {
			step++
		}
		if step < 0 || off+step > len(data) {
			break
		}
		off += step
	}
	if byteRate == 0 || dataSize == 0 {
		return 0
	}
	return float64(dataSize) / float64(byteRate)
}

// muxFFmpegArgs constructs the fixed ffmpeg argv list for muxing a video stream
// with an external audio track into a Safari/iOS-compatible faststart MP4.
func muxFFmpegArgs(videoPath, audioPath, outPath string) []string {
	return []string{
		"-y",
		"-i", videoPath,
		"-i", audioPath,
		"-map", "0:v:0",
		"-map", "1:a:0",
		"-c:v", "copy",
		"-threads", "2",
		"-c:a", "aac",
		"-profile:a", "aac_low",
		"-b:a", "128k",
		"-ar", "48000",
		"-ac", "2",
		"-movflags", "+faststart",
		"-shortest",
		outPath,
	}
}

// tailBuffer retains at most the last max bytes written to it.
type tailBuffer struct {
	mu  sync.Mutex
	max int
	buf bytes.Buffer
}

func newTailBuffer(max int) *tailBuffer {
	return &tailBuffer{max: max}
}

func (b *tailBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(p) >= b.max {
		b.buf.Reset()
		b.buf.Write(p[len(p)-b.max:])
		return len(p), nil
	}
	overflow := b.buf.Len() + len(p) - b.max
	if overflow > 0 {
		data := append([]byte(nil), b.buf.Bytes()[overflow:]...)
		b.buf.Reset()
		b.buf.Write(data)
	}
	b.buf.Write(p)
	return len(p), nil
}

func (b *tailBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}
