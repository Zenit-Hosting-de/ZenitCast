package provider

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	piperDefaultLengthScale     = 0.96
	piperDefaultNoiseScale      = 0.55
	piperDefaultNoiseW          = 0.7
	piperDefaultSentenceSilence = 0.22
	piperMaxStderrBytes         = 16 << 10
	piperWaitDelay              = 2 * time.Second
)

// Piper implements local offline neural German TTS synthesis via the Piper CLI.
type Piper struct {
	cfg         ProviderConfig
	mgr         *PiperManager
	autoInstall bool
	sem         chan struct{}

	normMu     sync.RWMutex
	normalizer func(string) string
}

var (
	_ Provider       = (*Piper)(nil)
	_ AudioGenerator = (*Piper)(nil)
	_ VoiceLister    = (*Piper)(nil)
)

// NewPiper constructs a local Piper TTS provider backed by mgr.
// When autoInstall is true, GenerateAudio automatically downloads the Piper
// binary and requested voice model if not yet installed locally.
func NewPiper(cfg ProviderConfig, mgr *PiperManager, autoInstall bool) *Piper {
	if cfg.ID == "" {
		cfg.ID = "piper"
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = DefaultTimeout
	}
	var sem chan struct{}
	if mgr != nil && mgr.synthSem != nil {
		sem = mgr.synthSem
	} else {
		sem = make(chan struct{}, 1)
	}
	return &Piper{
		cfg:         cfg,
		mgr:         mgr,
		autoInstall: autoInstall,
		sem:         sem,
		normalizer:  strings.TrimSpace,
	}
}

// SetTextNormalizer sets the text pre-processing hook applied to TTS input
// before passing it to Piper. Passing nil resets to strings.TrimSpace.
func (p *Piper) SetTextNormalizer(fn func(string) string) {
	p.normMu.Lock()
	defer p.normMu.Unlock()
	if fn == nil {
		p.normalizer = strings.TrimSpace
		return
	}
	p.normalizer = fn
}

func (p *Piper) normalizeText(raw string) string {
	p.normMu.RLock()
	fn := p.normalizer
	p.normMu.RUnlock()
	if fn == nil {
		return strings.TrimSpace(raw)
	}
	return strings.TrimSpace(fn(raw))
}

func (p *Piper) ID() string          { return "piper" }
func (p *Piper) DisplayName() string { return "Piper (Lokale KI-Stimme DE)" }

func (p *Piper) catalogSpecs() []PiperVoiceSpec {
	if p.mgr != nil && len(p.mgr.catalog) > 0 {
		return p.mgr.catalog
	}
	return PiperVoiceCatalog
}

func (p *Piper) Capabilities() Capabilities {
	specs := p.catalogSpecs()
	models := make([]string, 0, len(specs))
	for _, spec := range specs {
		models = append(models, spec.ID)
	}
	return Capabilities{
		ID:                 p.ID(),
		DisplayName:        p.DisplayName(),
		Kinds:              []string{KindAudio},
		Models:             map[string][]string{KindAudio: models},
		MaxDurationSeconds: 120,
		SupportsVoices:     true,
	}
}

// TestConnection verifies local Piper readiness without downloading assets or
// generating audio. Auth mode is always "none" (no API key required).
func (p *Piper) TestConnection(ctx context.Context) (string, []string, error) {
	if err := ctx.Err(); err != nil {
		return "none", nil, err
	}
	if p.mgr == nil {
		return "none", nil, newProviderError(p.ID(), 0, "piper manager not configured", ErrNotConfigured)
	}
	status := p.mgr.Status(ctx)
	if !status.Installed {
		return "none", nil, newProviderError(p.ID(), 0, "piper binary is not installed", ErrNotConfigured)
	}
	installed := make([]string, 0, len(status.Voices))
	for _, v := range status.Voices {
		if v.Installed {
			installed = append(installed, v.ID)
		}
	}
	if len(installed) == 0 {
		return "none", nil, newProviderError(p.ID(), 0, "no piper voice model installed", ErrNotConfigured)
	}
	return "none", installed, nil
}

// ListVoices returns the catalog of German Piper neural voices with local
// install status in Labels["installed"].
func (p *Piper) ListVoices(ctx context.Context) ([]Voice, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var installed map[string]bool
	if p.mgr != nil {
		installed = p.mgr.InstalledVoices()
	}
	specs := p.catalogSpecs()
	out := make([]Voice, 0, len(specs))
	for _, spec := range specs {
		out = append(out, Voice{
			ID:       spec.ID,
			Name:     spec.Name,
			Language: spec.Language,
			Labels: map[string]string{
				"gender":      spec.Gender,
				"quality":     spec.Quality,
				"description": spec.Description,
				"installed":   strconv.FormatBool(installed[spec.ID]),
			},
		})
	}
	return out, nil
}

// GenerateAudio synthesizes German speech locally using the Piper CLI and
// returns a verified, non-silent WAV audio payload.
func (p *Piper) GenerateAudio(ctx context.Context, req AudioRequest) (Output, error) {
	if err := ctx.Err(); err != nil {
		return Output{}, err
	}
	mode := strings.ToLower(strings.TrimSpace(req.Mode))
	if mode != "" && mode != AudioTTS {
		return Output{}, fmt.Errorf("%w: piper supports tts audio only (got %q)", ErrNotSupported, mode)
	}
	if p.mgr == nil {
		return Output{}, newProviderError(p.ID(), 0, "piper manager not configured", ErrNotConfigured)
	}

	rawText := strings.TrimSpace(req.Text)
	if rawText == "" {
		rawText = strings.TrimSpace(req.Prompt)
	}
	text := strings.ReplaceAll(p.normalizeText(rawText), "\x00", "")
	if text == "" {
		return Output{}, fmt.Errorf("%w: piper tts text is empty", ErrInvalidResponse)
	}

	voiceID := p.resolveVoiceID(req)
	spec, ok := p.mgr.ResolveVoice(voiceID)
	if !ok {
		return Output{}, newProviderError(p.ID(), 0, fmt.Sprintf("unknown piper voice %q", voiceID), ErrInvalidResponse)
	}

	var (
		binPath   string
		modelPath string
		err       error
	)
	if p.autoInstall {
		binPath, modelPath, err = p.mgr.EnsureInstalled(ctx, spec.ID)
		if err != nil {
			if isContextErr(err) {
				return Output{}, err
			}
			return Output{}, newProviderError(p.ID(), 0, err.Error(), err)
		}
	} else {
		if !p.mgr.binaryInstalled() {
			return Output{}, newProviderError(p.ID(), 0, "piper binary is not installed", ErrNotConfigured)
		}
		if !p.mgr.voiceInstalled(spec.ID) {
			return Output{}, newProviderError(p.ID(), 0, fmt.Sprintf("piper voice %q is not installed", spec.ID), ErrNotConfigured)
		}
		binPath = p.mgr.BinaryPath()
		modelPath, _ = p.mgr.VoicePaths(spec.ID)
	}

	// Acquire concurrency semaphore (size 1) so Piper never OOMs alongside ffmpeg.
	select {
	case p.sem <- struct{}{}:
		defer func() { <-p.sem }()
	case <-ctx.Done():
		return Output{}, ctx.Err()
	}

	timeout := p.cfg.Timeout
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	tmpBase := ""
	if root := p.mgr.rootDir(); isDir(root) {
		tmpBase = root
	}
	tmpDir, err := os.MkdirTemp(tmpBase, ".tmp-synth-*")
	if err != nil {
		return Output{}, newProviderError(p.ID(), 0, "create temp wav dir: "+err.Error(), err)
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()

	outWAV := filepath.Join(tmpDir, "speech.wav")

	lengthScale := piperParamFloat(req.Params, "length_scale", piperDefaultLengthScale, 0.5, 2.0)
	noiseScale := piperParamFloat(req.Params, "noise_scale", piperDefaultNoiseScale, 0.0, 2.0)
	noiseW := piperParamFloat(req.Params, "noise_w", piperDefaultNoiseW, 0.0, 2.0)
	sentenceSilence := piperParamFloat(req.Params, "sentence_silence", piperDefaultSentenceSilence, 0.0, 2.0)

	args := []string{"--model", modelPath}
	if espeakDir := p.mgr.espeakDataDir(); isDir(espeakDir) {
		args = append(args, "--espeak_data", espeakDir)
	}
	args = append(args,
		"--length_scale", strconv.FormatFloat(lengthScale, 'f', -1, 64),
		"--noise_scale", strconv.FormatFloat(noiseScale, 'f', -1, 64),
		"--noise_w", strconv.FormatFloat(noiseW, 'f', -1, 64),
		"--sentence_silence", strconv.FormatFloat(sentenceSilence, 'f', -1, 64),
		"--output_file", outWAV,
	)

	cmd := exec.CommandContext(runCtx, binPath, args...)
	cmd.WaitDelay = piperWaitDelay
	cmd.Env = buildPiperEnv(p.mgr.piperDir())
	cmd.Stdin = strings.NewReader(text + "\n")
	cmd.Stdout = io.Discard
	stderrBuf := &limitedBuffer{max: piperMaxStderrBytes}
	cmd.Stderr = stderrBuf

	if err := cmd.Run(); err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return Output{}, ctxErr
		}
		if errors.Is(runCtx.Err(), context.DeadlineExceeded) {
			return Output{}, context.DeadlineExceeded
		}
		detail := strings.TrimSpace(stderrBuf.String())
		if detail == "" {
			detail = err.Error()
		}
		return Output{}, newProviderError(p.ID(), 0, "piper synthesis failed: "+detail, ErrInvalidResponse)
	}

	data, err := readFileCapped(outWAV, DefaultMaxAudioBytes)
	if err != nil {
		return Output{}, newProviderError(p.ID(), 0, "read piper wav output: "+err.Error(), err)
	}
	mime, err := validatePiperWAV(data)
	if err != nil {
		return Output{}, newProviderError(p.ID(), 0, err.Error(), err)
	}

	out := Output{
		Kind:       KindAudio,
		Data:       data,
		MIMEType:   mime,
		Provider:   p.ID(),
		Model:      spec.ID,
		CostHint:   "piper:local",
		Transcript: text,
		Extension:  ExtensionForMIME(mime),
	}
	enrichOutput(&out)
	return out, nil
}

func (p *Piper) resolveVoiceID(req AudioRequest) string {
	if v := strings.TrimSpace(req.VoiceID); v != "" {
		return v
	}
	if m := strings.TrimSpace(req.Model); m != "" {
		if _, ok := p.mgr.ResolveVoice(m); ok {
			return m
		}
	}
	if v := strings.TrimSpace(p.cfg.DefaultVoiceID); v != "" {
		return v
	}
	return DefaultPiperVoiceID
}

func piperParamFloat(params map[string]any, key string, def, minVal, maxVal float64) float64 {
	if params == nil {
		return def
	}
	raw, ok := params[key]
	if !ok || raw == nil {
		return def
	}
	var v float64
	switch n := raw.(type) {
	case float64:
		v = n
	case float32:
		v = float64(n)
	case int:
		v = float64(n)
	default:
		return def
	}
	if math.IsNaN(v) || math.IsInf(v, 0) || v < minVal || v > maxVal {
		return def
	}
	return v
}

func buildPiperEnv(piperDir string) []string {
	absDir := piperDir
	if a, err := filepath.Abs(piperDir); err == nil {
		absDir = a
	}
	env := make([]string, 0, 8)
	keep := []string{"PATH", "HOME", "LANG", "LC_ALL", "TZ"}
	for _, k := range keep {
		if v := os.Getenv(k); v != "" {
			env = append(env, k+"="+v)
		}
	}
	ldPath := absDir
	if existing := strings.TrimSpace(os.Getenv("LD_LIBRARY_PATH")); existing != "" {
		ldPath = absDir + string(os.PathListSeparator) + existing
	}
	env = append(env, "LD_LIBRARY_PATH="+ldPath)
	return env
}

func isDir(p string) bool {
	info, err := os.Stat(p)
	return err == nil && info.IsDir()
}

func readFileCapped(path string, maxBytes int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return readCapped(f, maxBytes)
}

// validatePiperWAV checks that data is a valid non-empty RIFF/WAVE file with
// non-zero PCM audio energy (RMS > 0).
func validatePiperWAV(data []byte) (string, error) {
	if len(data) < 44 || string(data[0:4]) != "RIFF" || string(data[8:12]) != "WAVE" {
		return "", fmt.Errorf("%w: piper output is not a valid RIFF/WAVE file", ErrInvalidResponse)
	}
	mime, err := validateMediaBytes(data, KindAudio)
	if err != nil {
		return "", err
	}

	var (
		haveFmt       bool
		audioFormat   uint16
		numChannels   uint16
		sampleRate    uint32
		bitsPerSample uint16
		pcmData       []byte
	)

	n := len(data)
	for pos := 12; pos+8 <= n; {
		id := string(data[pos : pos+4])
		size := uint64(binary.LittleEndian.Uint32(data[pos+4 : pos+8]))
		payloadStart := pos + 8
		avail := uint64(n - payloadStart)
		switch id {
		case "fmt ":
			if size >= 16 && avail >= 16 {
				p := data[payloadStart : payloadStart+16]
				audioFormat = binary.LittleEndian.Uint16(p[0:2])
				numChannels = binary.LittleEndian.Uint16(p[2:4])
				sampleRate = binary.LittleEndian.Uint32(p[4:8])
				bitsPerSample = binary.LittleEndian.Uint16(p[14:16])
				haveFmt = true
			}
		case "data":
			take := size
			if take > avail {
				take = avail
			}
			pcmData = data[payloadStart : payloadStart+int(take)]
		}
		step := 8 + size + (size & 1)
		if step > uint64(n-pos) {
			break
		}
		pos += int(step)
	}

	if !haveFmt || sampleRate == 0 || numChannels == 0 || len(pcmData) == 0 {
		return "", fmt.Errorf("%w: piper wav missing valid fmt/data chunks", ErrInvalidResponse)
	}

	rms := computePCMRMS(pcmData, audioFormat, bitsPerSample)
	if !(rms > 0) {
		return "", fmt.Errorf("%w: piper wav output has zero audio energy (silent)", ErrInvalidResponse)
	}
	return mime, nil
}

func computePCMRMS(pcm []byte, audioFormat, bitsPerSample uint16) float64 {
	var sumSq float64
	var samples int

	switch bitsPerSample {
	case 16:
		for i := 0; i+1 < len(pcm); i += 2 {
			s := int16(binary.LittleEndian.Uint16(pcm[i : i+2]))
			v := float64(s) / 32768.0
			sumSq += v * v
			samples++
		}
	case 8:
		for _, b := range pcm {
			v := float64(int(b)-128) / 128.0
			sumSq += v * v
			samples++
		}
	case 24:
		for i := 0; i+2 < len(pcm); i += 3 {
			raw := int32(pcm[i]) | int32(pcm[i+1])<<8 | int32(pcm[i+2])<<16
			if raw&0x800000 != 0 {
				raw |= ^0xffffff
			}
			v := float64(raw) / 8388608.0
			sumSq += v * v
			samples++
		}
	case 32:
		for i := 0; i+3 < len(pcm); i += 4 {
			var v float64
			if audioFormat == 3 {
				f := math.Float32frombits(binary.LittleEndian.Uint32(pcm[i : i+4]))
				if math.IsNaN(float64(f)) || math.IsInf(float64(f), 0) {
					continue
				}
				v = float64(f)
			} else {
				s := int32(binary.LittleEndian.Uint32(pcm[i : i+4]))
				v = float64(s) / 2147483648.0
			}
			sumSq += v * v
			samples++
		}
	default:
		return 0
	}

	if samples == 0 {
		return 0
	}
	return math.Sqrt(sumSq / float64(samples))
}

type limitedBuffer struct {
	buf bytes.Buffer
	max int
}

func (l *limitedBuffer) Write(p []byte) (int, error) {
	origLen := len(p)
	if l.max <= 0 {
		return origLen, nil
	}
	rem := l.max - l.buf.Len()
	if rem > 0 {
		if len(p) > rem {
			p = p[:rem]
		}
		_, _ = l.buf.Write(p)
	}
	return origLen, nil
}

func (l *limitedBuffer) String() string {
	return l.buf.String()
}
