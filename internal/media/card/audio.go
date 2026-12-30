package card

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// ReelAudioMode selects the audio bed muxed into rendered 9:16 Reels.
type ReelAudioMode string

const (
	// ReelAudioSilent muxes a crystal-clean 48 kHz stereo silent AAC-LC track
	// (default for Reels so social platforms can attach native trending audio
	// without background hum or clicks).
	ReelAudioSilent ReelAudioMode = "silent"
	// ReelAudioAmbient muxes a gentle, click-free harmonic chord pad (>= 220 Hz)
	// with raised-cosine fades.
	ReelAudioAmbient ReelAudioMode = "ambient"
	// ReelAudioVoiceover muxes a caller-supplied voiceover audio file, padded
	// with trailing silence so the video Outro is never clipped by -shortest.
	ReelAudioVoiceover ReelAudioMode = "voiceover"
)

// ReelAudioOptions configures the audio track for rendered Reels.
type ReelAudioOptions struct {
	Mode          ReelAudioMode
	VoiceoverPath string
}

// ReelOptions configures optional duration scaling and audio generation for
// storyboard and browser-walkthrough Reels.
type ReelOptions struct {
	TargetDurationSecs float64
	Audio              ReelAudioOptions
}

const (
	reelAudioSampleRate    = 48000
	reelAudioChannels      = 2
	reelAudioBitsPerSample = 16
	reelAudioBytesPerFrame = reelAudioChannels * (reelAudioBitsPerSample / 8)
	reelAudioChunkFrames   = 4096 // 16 KiB per chunk

	minReelDurationSecs = 10.0
	maxReelDurationSecs = 25.0
)

func normalizeReelAudioOptions(opts ReelAudioOptions) (ReelAudioOptions, error) {
	if opts.Mode == "" {
		opts.Mode = ReelAudioSilent
	}
	switch opts.Mode {
	case ReelAudioSilent, ReelAudioAmbient:
		return opts, nil
	case ReelAudioVoiceover:
		voPath, err := validateVoiceoverPath(opts.VoiceoverPath)
		if err != nil {
			return ReelAudioOptions{}, err
		}
		opts.VoiceoverPath = voPath
		return opts, nil
	default:
		return ReelAudioOptions{}, fmt.Errorf("card: unsupported reel audio mode %q", opts.Mode)
	}
}

func prepareReelAudio(tmpDir string, totalDur float64, opts ReelAudioOptions) (audioPath string, isVoiceover bool, err error) {
	norm, err := normalizeReelAudioOptions(opts)
	if err != nil {
		return "", false, err
	}
	switch norm.Mode {
	case ReelAudioSilent:
		audioPath = filepath.Join(tmpDir, "silence.wav")
		if err := writeSilenceWAV(audioPath, totalDur); err != nil {
			return "", false, fmt.Errorf("card: write silence wav: %w", err)
		}
		return audioPath, false, nil
	case ReelAudioAmbient:
		audioPath = filepath.Join(tmpDir, "ambient.wav")
		if err := writeCleanAmbientWAV(audioPath, totalDur); err != nil {
			return "", false, fmt.Errorf("card: write ambient wav: %w", err)
		}
		return audioPath, false, nil
	case ReelAudioVoiceover:
		return norm.VoiceoverPath, true, nil
	default:
		return "", false, fmt.Errorf("card: unsupported reel audio mode %q", norm.Mode)
	}
}

func clampTargetReelDuration(targetDurationSecs float64) (float64, bool) {
	if math.IsNaN(targetDurationSecs) || targetDurationSecs <= 0 {
		return 0, false
	}
	if math.IsInf(targetDurationSecs, 1) || targetDurationSecs > maxReelDurationSecs {
		return maxReelDurationSecs, true
	}
	if targetDurationSecs < minReelDurationSecs {
		return minReelDurationSecs, true
	}
	return targetDurationSecs, true
}

func wavSampleCount(durationSecs float64) int {
	if math.IsNaN(durationSecs) || math.IsInf(durationSecs, 0) || durationSecs <= 0 {
		return 1
	}
	return max(1, int(math.Round(durationSecs*reelAudioSampleRate)))
}

func buildPCM16WAVHeader(numSamples int) ([44]byte, error) {
	if numSamples < 1 {
		numSamples = 1
	}
	dataSize64 := int64(numSamples) * reelAudioBytesPerFrame
	if dataSize64 > math.MaxUint32-36 {
		return [44]byte{}, fmt.Errorf("card: wav data size %d exceeds RIFF limit", dataSize64)
	}
	dataSize := uint32(dataSize64)
	var hdr [44]byte
	copy(hdr[0:4], "RIFF")
	binary.LittleEndian.PutUint32(hdr[4:8], 36+dataSize)
	copy(hdr[8:12], "WAVE")
	copy(hdr[12:16], "fmt ")
	binary.LittleEndian.PutUint32(hdr[16:20], 16)
	binary.LittleEndian.PutUint16(hdr[20:22], 1) // PCM
	binary.LittleEndian.PutUint16(hdr[22:24], reelAudioChannels)
	binary.LittleEndian.PutUint32(hdr[24:28], reelAudioSampleRate)
	binary.LittleEndian.PutUint32(hdr[28:32], reelAudioSampleRate*reelAudioBytesPerFrame)
	binary.LittleEndian.PutUint16(hdr[32:34], reelAudioBytesPerFrame)
	binary.LittleEndian.PutUint16(hdr[34:36], reelAudioBitsPerSample)
	copy(hdr[36:40], "data")
	binary.LittleEndian.PutUint32(hdr[40:44], dataSize)
	return hdr, nil
}

// writeSilenceWAV writes a valid 48 kHz stereo 16-bit PCM WAV containing pure
// digital silence (all zero samples) using fixed-size chunk writes.
func writeSilenceWAV(path string, durationSecs float64) error {
	numSamples := wavSampleCount(durationSecs)
	hdr, err := buildPCM16WAVHeader(numSamples)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(hdr[:]); err != nil {
		_ = f.Close()
		return err
	}

	zeros := make([]byte, reelAudioChunkFrames*reelAudioBytesPerFrame)
	remaining := numSamples * reelAudioBytesPerFrame
	for remaining > 0 {
		n := min(len(zeros), remaining)
		if _, err := f.Write(zeros[:n]); err != nil {
			_ = f.Close()
			return err
		}
		remaining -= n
	}
	return f.Close()
}

// writeCleanAmbientWAV writes a subtle, warm, strictly musical 48 kHz stereo
// 16-bit PCM WAV chord pad (fundamental >= 220 Hz, slow <= 0.15 Hz LFO, zero
// modular discontinuities, raised-cosine fades, peak <= 0.028 ~ -31 dBFS).
func writeCleanAmbientWAV(path string, durationSecs float64) error {
	numSamples := wavSampleCount(durationSecs)
	hdr, err := buildPCM16WAVHeader(numSamples)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(hdr[:]); err != nil {
		_ = f.Close()
		return err
	}

	totalDur := float64(numSamples) / float64(reelAudioSampleRate)
	fadeIn := min(1.0, totalDur/2)
	fadeOut := min(1.2, totalDur/2)

	// Pure harmonic A-major chord pad (A3=220, C#4=277.18, E4=329.63, A4=440).
	// Amplitude sum = 0.024 (~ -32.4 dBFS <= 0.028), with continuous LFO in [0.70, 1.00].
	const (
		twoPi   = 2 * math.Pi
		freqA3  = 220.0
		freqCs4 = 277.1826309768721
		freqE4  = 329.6275569128699
		freqA4  = 440.0
		lfoFreq = 0.12
	)

	chunk := make([]byte, reelAudioChunkFrames*reelAudioBytesPerFrame)
	sampleIdx := 0
	for sampleIdx < numSamples {
		batch := min(reelAudioChunkFrames, numSamples-sampleIdx)
		off := 0
		for j := 0; j < batch; j++ {
			i := sampleIdx + j
			t := float64(i) / float64(reelAudioSampleRate)

			env := 1.0
			if fadeIn > 0 && t < fadeIn {
				env = 0.5 * (1.0 - math.Cos(math.Pi*t/fadeIn))
			} else if rem := totalDur - t; fadeOut > 0 && rem < fadeOut {
				if rem <= 0 {
					env = 0
				} else {
					env = 0.5 * (1.0 - math.Cos(math.Pi*rem/fadeOut))
				}
			}

			pad := 0.009*math.Sin(twoPi*freqA3*t) +
				0.006*math.Sin(twoPi*freqCs4*t) +
				0.006*math.Sin(twoPi*freqE4*t) +
				0.003*math.Sin(twoPi*freqA4*t)

			lfoPhase := twoPi * lfoFreq * t
			lfoL := 0.85 + 0.15*math.Sin(lfoPhase)
			lfoR := 0.85 + 0.15*math.Cos(lfoPhase)

			vL := int16(max(-32767.0, min(32767.0, math.Round(pad*lfoL*env*32767.0))))
			vR := int16(max(-32767.0, min(32767.0, math.Round(pad*lfoR*env*32767.0))))

			binary.LittleEndian.PutUint16(chunk[off:off+2], uint16(vL))
			binary.LittleEndian.PutUint16(chunk[off+2:off+4], uint16(vR))
			off += 4
		}
		if _, err := f.Write(chunk[:off]); err != nil {
			_ = f.Close()
			return err
		}
		sampleIdx += batch
	}
	return f.Close()
}

// validateVoiceoverPath resolves and validates a local voiceover audio file,
// rejecting ffmpeg flag injection, protocol prefixes, non-regular files, and
// empty files.
func validateVoiceoverPath(p string) (string, error) {
	raw := strings.TrimSpace(p)
	if raw == "" {
		return "", errors.New("card: voiceover path is required")
	}
	if strings.ContainsRune(raw, 0) {
		return "", errors.New("card: voiceover path contains NUL byte")
	}
	if strings.HasPrefix(raw, "-") {
		return "", fmt.Errorf("card: invalid voiceover path %q: leading dash not allowed", raw)
	}
	if hasFFmpegProtocolPrefix(raw) {
		return "", fmt.Errorf("card: invalid voiceover path %q: protocol prefixes not allowed", raw)
	}
	abs, err := filepath.Abs(raw)
	if err != nil {
		return "", fmt.Errorf("card: resolve voiceover path: %w", err)
	}
	if strings.HasPrefix(abs, "-") || hasFFmpegProtocolPrefix(abs) {
		return "", fmt.Errorf("card: invalid resolved voiceover path %q", abs)
	}
	info, err := os.Stat(abs)
	if err != nil {
		return "", fmt.Errorf("card: stat voiceover file: %w", err)
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("card: voiceover path %q is not a regular file", abs)
	}
	if info.Size() == 0 {
		return "", fmt.Errorf("card: voiceover file %q is empty", abs)
	}
	return abs, nil
}

func hasFFmpegProtocolPrefix(p string) bool {
	if strings.Contains(p, "://") {
		return true
	}
	colon := strings.IndexByte(p, ':')
	if colon < 0 {
		return false
	}
	sep := strings.IndexAny(p, `/\`)
	if sep >= 0 && sep < colon {
		return false
	}
	// Allow Windows drive letters like C:\path or C:/path.
	if colon == 1 && len(p) >= 3 && (p[2] == '\\' || p[2] == '/') {
		c := p[0]
		if (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') {
			return false
		}
	}
	return true
}

// reelFFmpegArgsWithAudio builds the shared ffmpeg arguments for both
// storyboard and browser-walkthrough 9:16 Reels with explicit BT.709
// conversion/VUI tags, closed 2s GOP, VBV rate cap, Apple-compatible
// avc1/aac_low tags, and +faststart moov placement. When isVoiceover is true,
// -af apad is enabled so -shortest always terminates at the end of the video
// stream rather than clipping the Outro on shorter voiceovers.
func reelFFmpegArgsWithAudio(audioPath, outPath string, isVoiceover bool) []string {
	fps := strconv.Itoa(reelFPS)
	args := []string{
		"-y", "-hide_banner", "-loglevel", "error",
		"-f", "rawvideo",
		"-pix_fmt", "rgba",
		"-s", fmt.Sprintf("%dx%d", reelWidth, reelHeight),
		"-r", fps,
		"-i", "pipe:0",
		"-i", audioPath,
		"-map", "0:v:0",
		"-map", "1:a:0",
		"-vf", "scale=in_range=full:out_color_matrix=bt709:out_range=tv,format=yuv420p,setparams=color_primaries=bt709:color_trc=bt709:colorspace=bt709:range=tv",
		"-c:v", "libx264",
		"-preset", "veryfast",
		"-crf", "22",
		"-profile:v", "high",
		"-level", "4.0",
		"-tag:v", "avc1",
		"-pix_fmt", "yuv420p",
		"-colorspace", "bt709",
		"-color_primaries", "bt709",
		"-color_trc", "bt709",
		"-color_range", "tv",
		"-r", fps,
		"-g", "60",
		"-maxrate", "8M",
		"-bufsize", "16M",
		"-threads", "1",
		"-x264-params", "threads=1:rc-lookahead=10:sync-lookahead=0:ref=1:bframes=2:keyint=60:min-keyint=30:open-gop=0",
	}
	if isVoiceover {
		args = append(args, "-af", "apad")
	}
	args = append(args,
		"-c:a", "aac",
		"-profile:a", "aac_low",
		"-b:a", "128k",
		"-ar", "48000",
		"-ac", "2",
		"-movflags", "+faststart",
		"-shortest",
		outPath,
	)
	return args
}
