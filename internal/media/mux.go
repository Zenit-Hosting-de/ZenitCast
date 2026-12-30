package media

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// ErrFFmpegUnavailable is returned when the ffmpeg binary cannot be found or
// invoked on the host system.
var ErrFFmpegUnavailable = errors.New("media: ffmpeg is not available")

// Default FFmpeg execution limits.
const (
	DefaultMuxTimeout   = 2 * time.Minute
	DefaultMuxKillGrace = 2 * time.Second
	maxMuxStderrBytes   = 16 << 10 // 16 KiB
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

// WithMuxTimeout overrides the maximum duration of a single mux operation.
func WithMuxTimeout(d time.Duration) MuxerOption {
	return func(m *Muxer) {
		if d > 0 {
			m.timeout = d
		}
	}
}

// Muxer wraps the optional host ffmpeg binary to combine a video stream with an
// audio stream. All methods degrade gracefully when ffmpeg is not installed.
type Muxer struct {
	binarySet bool
	binary    string
	timeout   time.Duration

	lookOnce sync.Once
	resolved string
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
			path, err := exec.LookPath(m.binary)
			if err != nil {
				return
			}
			if info, statErr := os.Stat(path); statErr == nil && !info.IsDir() {
				m.resolved = path
			}
			return
		}
		path, err := exec.LookPath("ffmpeg")
		if err != nil {
			return
		}
		m.resolved = path
	})
	return m.resolved
}

// Available reports whether ffmpeg is present and usable.
func (m *Muxer) Available() bool {
	return m.resolvePath() != ""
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
	if strings.TrimSpace(videoPath) == "" || strings.TrimSpace(audioPath) == "" || strings.TrimSpace(outPath) == "" {
		return fmt.Errorf("%w: video, audio, and output paths are required", ErrInvalidMedia)
	}
	if !filepath.IsAbs(videoPath) || !filepath.IsAbs(audioPath) || !filepath.IsAbs(outPath) {
		// Guard against paths starting with "-" being interpreted as ffmpeg flags.
		return fmt.Errorf("%w: mux paths must be absolute", ErrInvalidMedia)
	}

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
	args := muxFFmpegArgs(videoPath, audioPath, tmpPath)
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
