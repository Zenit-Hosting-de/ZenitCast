package provider

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// buildTestPCMWAV synthesizes a valid 16-bit mono PCM WAV file.
// When amplitude == 0, all samples are zero (silent) for RMS rejection tests.
func buildTestPCMWAV(sampleRate, durationMS int, amplitude float64) []byte {
	numSamples := (sampleRate * durationMS) / 1000
	dataSize := numSamples * 2
	buf := bytes.NewBuffer(make([]byte, 0, 44+dataSize))

	// RIFF header
	buf.WriteString("RIFF")
	_ = binary.Write(buf, binary.LittleEndian, uint32(36+dataSize))
	buf.WriteString("WAVE")

	// fmt chunk (PCM, mono, 16-bit)
	buf.WriteString("fmt ")
	_ = binary.Write(buf, binary.LittleEndian, uint32(16))
	_ = binary.Write(buf, binary.LittleEndian, uint16(1))
	_ = binary.Write(buf, binary.LittleEndian, uint16(1))
	_ = binary.Write(buf, binary.LittleEndian, uint32(sampleRate))
	_ = binary.Write(buf, binary.LittleEndian, uint32(sampleRate*2))
	_ = binary.Write(buf, binary.LittleEndian, uint16(2))
	_ = binary.Write(buf, binary.LittleEndian, uint16(16))

	// data chunk
	buf.WriteString("data")
	_ = binary.Write(buf, binary.LittleEndian, uint32(dataSize))
	for i := 0; i < numSamples; i++ {
		val := amplitude * math.Sin(2*math.Pi*440.0*float64(i)/float64(sampleRate))
		sample := int16(val * 32767.0)
		_ = binary.Write(buf, binary.LittleEndian, sample)
	}
	return buf.Bytes()
}

type tarTestEntry struct {
	name     string
	typeflag byte
	body     []byte
	linkname string
	mode     int64
}

func buildTestTarGz(t *testing.T, entries []tarTestEntry) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, e := range entries {
		mode := e.mode
		if mode == 0 {
			if e.typeflag == tar.TypeDir {
				mode = 0o755
			} else {
				mode = 0o644
			}
		}
		hdr := &tar.Header{
			Name:     e.name,
			Typeflag: e.typeflag,
			Mode:     mode,
			Size:     int64(len(e.body)),
			Linkname: e.linkname,
		}
		if e.typeflag != tar.TypeReg && e.typeflag != tar.TypeRegA {
			hdr.Size = 0
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatalf("write tar header %q: %v", e.name, err)
		}
		if len(e.body) > 0 && (e.typeflag == tar.TypeReg || e.typeflag == tar.TypeRegA) {
			if _, err := tw.Write(e.body); err != nil {
				t.Fatalf("write tar body %q: %v", e.name, err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("close tar writer: %v", err)
	}
	if err := gz.Close(); err != nil {
		t.Fatalf("close gzip writer: %v", err)
	}
	return buf.Bytes()
}

func writeFakePiperInstall(t *testing.T, mgr *PiperManager, script string, installVoices ...string) {
	t.Helper()
	piperDir := filepath.Join(mgr.rootDir(), "piper")
	espeakDir := filepath.Join(piperDir, "espeak-ng-data")
	if err := os.MkdirAll(espeakDir, 0o755); err != nil {
		t.Fatalf("mkdir espeak dir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(espeakDir, "phontab"), []byte("ok"), 0o644); err != nil {
		t.Fatalf("write phontab: %v", err)
	}
	binPath := mgr.BinaryPath()
	if err := os.WriteFile(binPath, []byte(script), 0o755); err != nil {
		t.Fatalf("write fake piper binary: %v", err)
	}
	if err := os.MkdirAll(mgr.voicesDir(), 0o755); err != nil {
		t.Fatalf("mkdir voices dir: %v", err)
	}
	for _, vid := range installVoices {
		mp, cp := mgr.VoicePaths(vid)
		if err := os.WriteFile(mp, []byte("fake-onnx-model-"+vid), 0o644); err != nil {
			t.Fatalf("write fake voice model: %v", err)
		}
		if err := os.WriteFile(cp, []byte(`{"audio":{"sample_rate":22050}}`), 0o644); err != nil {
			t.Fatalf("write fake voice config: %v", err)
		}
	}
}

func assertNoTmpEntries(t *testing.T, rootDir string) {
	t.Helper()
	entries, err := os.ReadDir(rootDir)
	if errors.Is(err, os.ErrNotExist) {
		return
	}
	if err != nil {
		t.Fatalf("read dir %s: %v", rootDir, err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".tmp-") {
			t.Fatalf("unexpected leftover temp entry in %s: %s", rootDir, e.Name())
		}
	}
}

func TestPiperCatalogAndMetadata(t *testing.T) {
	if DefaultPiperVoiceID != "de_DE-thorsten-high" {
		t.Fatalf("DefaultPiperVoiceID = %q, want de_DE-thorsten-high", DefaultPiperVoiceID)
	}
	if len(PiperVoiceCatalog) != 4 {
		t.Fatalf("len(PiperVoiceCatalog) = %d, want 4", len(PiperVoiceCatalog))
	}

	wantDigests := map[string]struct {
		size   int64
		sha256 string
	}{
		"de_DE-thorsten-high":             {113895201, "9df1c43c61149ef9b39e618e2b861fbe41e1fcea9390b2dac62e8761573ea4f1"},
		"de_DE-thorsten-medium":           {63221984, "fd270eb3d1ebf91d763f8a0f949b1b1bebdfefaea18c3aaf8577dd34536e064f"},
		"de_DE-thorsten_emotional-medium": {76766131, "ac8452dff937ed5f796618f1752f808c725af386962248ad1f15413a4ffb09fc"},
		"de_DE-kerstin-low":               {63104526, "d352a7641892cebf2903859af94e9ba81a141110215fe3943bcda7f7da401b7a"},
	}

	for _, spec := range PiperVoiceCatalog {
		want, ok := wantDigests[spec.ID]
		if !ok {
			t.Fatalf("unexpected voice ID in catalog: %q", spec.ID)
		}
		if spec.ModelSizeBytes != want.size {
			t.Errorf("voice %s size = %d, want %d", spec.ID, spec.ModelSizeBytes, want.size)
		}
		if spec.ModelSHA256 != want.sha256 {
			t.Errorf("voice %s sha256 = %q, want %q", spec.ID, spec.ModelSHA256, want.sha256)
		}
		if !strings.HasPrefix(spec.ModelURL, "https://huggingface.co/") {
			t.Errorf("voice %s ModelURL must use https://huggingface.co/: %q", spec.ID, spec.ModelURL)
		}
		if !strings.HasPrefix(spec.ConfigURL, "https://huggingface.co/") || !strings.HasSuffix(spec.ConfigURL, ".onnx.json") {
			t.Errorf("voice %s ConfigURL invalid: %q", spec.ID, spec.ConfigURL)
		}
	}

	mgr := NewPiperManager(PiperManagerConfig{DataDir: t.TempDir()})
	if mp, cp := mgr.VoicePaths("../escape"); mp != "" || cp != "" {
		t.Fatalf("VoicePaths allowed traversal: %q, %q", mp, cp)
	}

	p := NewPiper(ProviderConfig{}, mgr, false)
	if p.ID() != "piper" {
		t.Fatalf("ID() = %q, want piper", p.ID())
	}
	if p.DisplayName() != "Piper (Lokale KI-Stimme DE)" {
		t.Fatalf("DisplayName() = %q", p.DisplayName())
	}
	caps := p.Capabilities()
	if !caps.SupportsVoices || len(caps.Kinds) != 1 || caps.Kinds[0] != KindAudio {
		t.Fatalf("unexpected capabilities: %+v", caps)
	}
	if len(caps.Models[KindAudio]) != 4 {
		t.Fatalf("Capabilities.Models[KindAudio] len = %d, want 4", len(caps.Models[KindAudio]))
	}
}

func TestPiperHostAllowlistAndHTTPS(t *testing.T) {
	mgr := NewPiperManager(PiperManagerConfig{DataDir: t.TempDir()})

	allowed := []string{
		"https://github.com/rhasspy/piper/releases/download/2023.11.14-2/piper_linux_x86_64.tar.gz",
		"https://objects.githubusercontent.com/github-production-release-asset/123",
		"https://release-assets.githubusercontent.com/abc",
		"https://huggingface.co/rhasspy/piper-voices/resolve/main/de/model.onnx",
		"https://cdn-lfs.hf.co/repos/abc",
		"https://cdn-lfs-us-1.hf.co/repos/abc",
		"https://cas-bridge.xethub.hf.co/xet-bridge-us/abc",
		"https://cdn.huggingface.co/models/abc",
	}
	for _, u := range allowed {
		if err := mgr.validateDownloadURL(u); err != nil {
			t.Errorf("expected %q to be allowed, got error: %v", u, err)
		}
	}

	rejected := []string{
		"http://github.com/rhasspy/piper/releases/download/2023.11.14-2/piper_linux_x86_64.tar.gz",
		"http://huggingface.co/rhasspy/piper-voices/resolve/main/model.onnx",
		"https://evil.example.com/piper.tar.gz",
		"https://github.com.evil.example.com/piper.tar.gz",
		"https://cdn-lfs.evil.hf.co/model.onnx",
		"https://user:pass@github.com/model.onnx",
		"file:///etc/passwd",
	}
	for _, u := range rejected {
		if err := mgr.validateDownloadURL(u); err == nil {
			t.Errorf("expected %q to be rejected", u)
		}
	}
}

func TestPiperGenerateAudioAndInterfaces(t *testing.T) {
	tmp := t.TempDir()
	sampleWAV := buildTestPCMWAV(22050, 500, 0.4)
	wavSource := filepath.Join(tmp, "fixture.wav")
	if err := os.WriteFile(wavSource, sampleWAV, 0o644); err != nil {
		t.Fatalf("write fixture wav: %v", err)
	}
	argsLog := filepath.Join(tmp, "args.log")
	stdinLog := filepath.Join(tmp, "stdin.log")
	envLog := filepath.Join(tmp, "env.log")

	script := fmt.Sprintf(`#!/bin/sh
set -eu
printf '%%s\n' "$@" > %q
printf '%%s' "$LD_LIBRARY_PATH" > %q
cat > %q
out=""
prev=""
for arg in "$@"; do
  if [ "$prev" = "--output_file" ]; then
    out="$arg"
    break
  fi
  prev="$arg"
done
cp %q "$out"
`, argsLog, envLog, stdinLog, wavSource)

	mgr := NewPiperManager(PiperManagerConfig{DataDir: tmp})
	writeFakePiperInstall(t, mgr, script, DefaultPiperVoiceID)

	p := NewPiper(ProviderConfig{}, mgr, false)

	// TestConnection succeeds with authMode "none" and installed model list.
	authMode, models, err := p.TestConnection(context.Background())
	if err != nil {
		t.Fatalf("TestConnection() error: %v", err)
	}
	if authMode != "none" {
		t.Fatalf("TestConnection() authMode = %q, want none", authMode)
	}
	if len(models) != 1 || models[0] != DefaultPiperVoiceID {
		t.Fatalf("TestConnection() models = %v, want [%s]", models, DefaultPiperVoiceID)
	}

	// ListVoices returns all 4 catalog voices with install flags.
	voices, err := p.ListVoices(context.Background())
	if err != nil {
		t.Fatalf("ListVoices() error: %v", err)
	}
	if len(voices) != 4 {
		t.Fatalf("ListVoices() len = %d, want 4", len(voices))
	}
	for _, v := range voices {
		wantInst := "false"
		if v.ID == DefaultPiperVoiceID {
			wantInst = "true"
		}
		if v.Labels["installed"] != wantInst {
			t.Errorf("voice %s installed label = %q, want %q", v.ID, v.Labels["installed"], wantInst)
		}
	}

	// SetTextNormalizer hook is invoked before synthesis.
	p.SetTextNormalizer(func(s string) string {
		return strings.TrimSpace(strings.ReplaceAll(s, "€", " Euro"))
	})

	out, err := p.GenerateAudio(context.Background(), AudioRequest{
		Text: "  Nur 1,98€ im Monat!  ",
		Mode: AudioTTS,
	})
	if err != nil {
		t.Fatalf("GenerateAudio() error: %v", err)
	}
	if out.Kind != KindAudio {
		t.Errorf("out.Kind = %q, want %q", out.Kind, KindAudio)
	}
	if out.MIMEType != "audio/wav" {
		t.Errorf("out.MIMEType = %q, want audio/wav", out.MIMEType)
	}
	if out.Extension != ".wav" {
		t.Errorf("out.Extension = %q, want .wav", out.Extension)
	}
	if out.Provider != "piper" {
		t.Errorf("out.Provider = %q, want piper", out.Provider)
	}
	if out.Model != DefaultPiperVoiceID {
		t.Errorf("out.Model = %q, want %q", out.Model, DefaultPiperVoiceID)
	}
	if out.CostHint != "piper:local" {
		t.Errorf("out.CostHint = %q, want piper:local", out.CostHint)
	}
	if out.DurationMS < 450 || out.DurationMS > 550 {
		t.Errorf("out.DurationMS = %d, want ~500", out.DurationMS)
	}
	if out.Transcript != "Nur 1,98 Euro im Monat!" {
		t.Errorf("out.Transcript = %q", out.Transcript)
	}
	if len(out.Data) < 44 || string(out.Data[:4]) != "RIFF" || string(out.Data[8:12]) != "WAVE" {
		t.Fatalf("output data is not valid RIFF/WAVE")
	}

	gotStdin, _ := os.ReadFile(stdinLog)
	if strings.TrimSpace(string(gotStdin)) != "Nur 1,98 Euro im Monat!" {
		t.Errorf("piper stdin = %q, want normalized text", string(gotStdin))
	}

	gotArgs, _ := os.ReadFile(argsLog)
	argsStr := string(gotArgs)
	for _, wantArg := range []string{"--model", "--espeak_data", "--length_scale\n0.96", "--noise_scale\n0.55", "--noise_w\n0.7", "--sentence_silence\n0.22", "--output_file"} {
		if !strings.Contains(argsStr, wantArg) {
			t.Errorf("missing expected arg %q in:\n%s", wantArg, argsStr)
		}
	}

	gotLD, _ := os.ReadFile(envLog)
	if !strings.Contains(string(gotLD), mgr.piperDir()) {
		t.Errorf("LD_LIBRARY_PATH = %q, want it to contain %q", string(gotLD), mgr.piperDir())
	}

	// Non-TTS mode is rejected with ErrNotSupported.
	if _, err := p.GenerateAudio(context.Background(), AudioRequest{Prompt: "boom", Mode: AudioSFX}); !errors.Is(err, ErrNotSupported) {
		t.Fatalf("expected ErrNotSupported for SFX mode, got %v", err)
	}

	// Resetting normalizer to nil restores strings.TrimSpace.
	p.SetTextNormalizer(nil)
	out2, err := p.GenerateAudio(context.Background(), AudioRequest{Text: "  Hallo Welt  "})
	if err != nil {
		t.Fatalf("GenerateAudio() after nil normalizer error: %v", err)
	}
	if out2.Transcript != "Hallo Welt" {
		t.Errorf("out2.Transcript = %q, want %q", out2.Transcript, "Hallo Welt")
	}

	assertNoTmpEntries(t, mgr.rootDir())
}

func TestPiperRejectsSilentWAV(t *testing.T) {
	tmp := t.TempDir()
	silentWAV := buildTestPCMWAV(22050, 300, 0.0)
	wavSource := filepath.Join(tmp, "silent.wav")
	if err := os.WriteFile(wavSource, silentWAV, 0o644); err != nil {
		t.Fatalf("write silent wav: %v", err)
	}

	script := fmt.Sprintf(`#!/bin/sh
prev=""
for arg in "$@"; do
  if [ "$prev" = "--output_file" ]; then
    cp %q "$arg"
    exit 0
  fi
  prev="$arg"
done
exit 1
`, wavSource)

	mgr := NewPiperManager(PiperManagerConfig{DataDir: tmp})
	writeFakePiperInstall(t, mgr, script, DefaultPiperVoiceID)
	p := NewPiper(ProviderConfig{}, mgr, false)

	_, err := p.GenerateAudio(context.Background(), AudioRequest{Text: "Stille"})
	if !errors.Is(err, ErrInvalidResponse) {
		t.Fatalf("expected ErrInvalidResponse for silent WAV, got %v", err)
	}
	if !strings.Contains(strings.ToLower(err.Error()), "zero audio energy") {
		t.Errorf("expected zero audio energy message, got: %v", err)
	}
}

func TestPiperGenerateAudioContextCancellationCleanup(t *testing.T) {
	tmp := t.TempDir()
	script := `#!/bin/sh
exec sleep 30
`
	mgr := NewPiperManager(PiperManagerConfig{DataDir: tmp})
	writeFakePiperInstall(t, mgr, script, DefaultPiperVoiceID)
	p := NewPiper(ProviderConfig{}, mgr, false)

	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()

	start := time.Now()
	_, err := p.GenerateAudio(ctx, AudioRequest{Text: "Abbruchtest"})
	elapsed := time.Since(start)

	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected context.DeadlineExceeded, got %v", err)
	}
	if elapsed > 4*time.Second {
		t.Fatalf("cancellation took too long: %s", elapsed)
	}
	assertNoTmpEntries(t, mgr.rootDir())
}

func TestPiperMissingBinaryReturnsErrNotConfigured(t *testing.T) {
	tmp := t.TempDir()
	mgr := NewPiperManager(PiperManagerConfig{DataDir: tmp})
	p := NewPiper(ProviderConfig{}, mgr, false)

	if _, err := p.GenerateAudio(context.Background(), AudioRequest{Text: "Hallo"}); !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("expected ErrNotConfigured when binary missing, got %v", err)
	}
	if mode, _, err := p.TestConnection(context.Background()); mode != "none" || !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("TestConnection() = (%q, %v), want (none, ErrNotConfigured)", mode, err)
	}

	// Binary installed, voice missing -> still ErrNotConfigured when autoInstall == false.
	writeFakePiperInstall(t, mgr, "#!/bin/sh\nexit 0\n")
	if _, err := p.GenerateAudio(context.Background(), AudioRequest{Text: "Hallo"}); !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("expected ErrNotConfigured when voice missing, got %v", err)
	}
}

func TestPiperManagerInstallValidAndSHA256(t *testing.T) {
	tmp := t.TempDir()
	sampleWAV := buildTestPCMWAV(22050, 400, 0.35)
	wavSource := filepath.Join(tmp, "auto.wav")
	if err := os.WriteFile(wavSource, sampleWAV, 0o644); err != nil {
		t.Fatalf("write fixture wav: %v", err)
	}

	fakePiperBin := fmt.Sprintf(`#!/bin/sh
prev=""
for arg in "$@"; do
  if [ "$prev" = "--output_file" ]; then
    cp %q "$arg"
    exit 0
  fi
  prev="$arg"
done
exit 1
`, wavSource)

	tarball := buildTestTarGz(t, []tarTestEntry{
		{name: "piper/", typeflag: tar.TypeDir, mode: 0o755},
		{name: "piper/piper", typeflag: tar.TypeReg, body: []byte(fakePiperBin), mode: 0o755},
		{name: "piper/libonnxruntime.so.1.14.1", typeflag: tar.TypeReg, body: []byte("fake-so"), mode: 0o644},
		{name: "piper/libonnxruntime.so", typeflag: tar.TypeSymlink, linkname: "libonnxruntime.so.1.14.1"},
		{name: "piper/espeak-ng-data/", typeflag: tar.TypeDir, mode: 0o755},
		{name: "piper/espeak-ng-data/phontab", typeflag: tar.TypeReg, body: []byte("phon"), mode: 0o644},
	})

	voiceBytes := []byte("verified-onnx-voice-payload-bytes")
	voiceSum := sha256.Sum256(voiceBytes)
	voiceSHA := hex.EncodeToString(voiceSum[:])
	voiceCfg := []byte(`{"audio":{"sample_rate":22050},"espeak":{"voice":"de"}}`)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, ".tar.gz"):
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(tarball)
		case strings.HasSuffix(r.URL.Path, ".onnx"):
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(voiceBytes)
		case strings.HasSuffix(r.URL.Path, ".onnx.json"):
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(voiceCfg)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	mgr := NewPiperManager(PiperManagerConfig{
		DataDir:           tmp,
		HTTPClient:        srv.Client(),
		ReleaseBaseURL:    srv.URL + "/releases",
		VoiceBaseURL:      srv.URL + "/voices",
		AllowInsecureHTTP: true,
		Arch:              "amd64",
	})
	mgr.catalog[0].ModelSHA256 = voiceSHA

	status, err := mgr.Install(context.Background(), DefaultPiperVoiceID)
	if err != nil {
		t.Fatalf("Install() error: %v", err)
	}
	if !status.Installed {
		t.Fatalf("expected status.Installed == true")
	}
	if status.Installing {
		t.Fatalf("expected status.Installing == false after completion")
	}
	if !mgr.InstalledVoices()[DefaultPiperVoiceID] {
		t.Fatalf("expected %s to be installed", DefaultPiperVoiceID)
	}

	// Verify internal relative symlink and espeak-ng-data survived extraction intact.
	linkTarget, err := os.Readlink(filepath.Join(mgr.piperDir(), "libonnxruntime.so"))
	if err != nil || linkTarget != "libonnxruntime.so.1.14.1" {
		t.Fatalf("expected preserved libonnxruntime.so symlink, got (%q, %v)", linkTarget, err)
	}
	if _, err := os.Stat(filepath.Join(mgr.espeakDataDir(), "phontab")); err != nil {
		t.Fatalf("expected espeak-ng-data/phontab to exist: %v", err)
	}

	// Verify autoInstall=true works cleanly on already-installed assets.
	p := NewPiper(ProviderConfig{}, mgr, true)
	out, err := p.GenerateAudio(context.Background(), AudioRequest{Text: "Willkommen bei Zenit Hosting."})
	if err != nil {
		t.Fatalf("GenerateAudio() after Install error: %v", err)
	}
	if out.MIMEType != "audio/wav" || out.DurationMS <= 0 {
		t.Fatalf("unexpected audio output: mime=%q durationMS=%d", out.MIMEType, out.DurationMS)
	}

	assertNoTmpEntries(t, mgr.rootDir())
}

func TestPiperManagerInstallSHA256MismatchRejectsCleanly(t *testing.T) {
	tmp := t.TempDir()
	tarball := buildTestTarGz(t, []tarTestEntry{
		{name: "piper/", typeflag: tar.TypeDir, mode: 0o755},
		{name: "piper/piper", typeflag: tar.TypeReg, body: []byte("#!/bin/sh\nexit 0\n"), mode: 0o755},
	})

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, ".tar.gz"):
			_, _ = w.Write(tarball)
		case strings.HasSuffix(r.URL.Path, ".onnx"):
			_, _ = w.Write([]byte("tampered-corrupt-model-data"))
		case strings.HasSuffix(r.URL.Path, ".onnx.json"):
			_, _ = w.Write([]byte(`{"audio":{"sample_rate":22050}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	mgr := NewPiperManager(PiperManagerConfig{
		DataDir:           tmp,
		HTTPClient:        srv.Client(),
		ReleaseBaseURL:    srv.URL + "/releases",
		VoiceBaseURL:      srv.URL + "/voices",
		AllowInsecureHTTP: true,
		Arch:              "amd64",
	})

	// Keep real pinned SHA-256 in catalog so tampered bytes MUST be rejected.
	_, err := mgr.Install(context.Background(), DefaultPiperVoiceID)
	if !errors.Is(err, ErrInvalidResponse) {
		t.Fatalf("expected ErrInvalidResponse on SHA-256 mismatch, got %v", err)
	}
	if !strings.Contains(err.Error(), "SHA-256 mismatch") {
		t.Errorf("expected SHA-256 mismatch error, got: %v", err)
	}

	mp, cp := mgr.VoicePaths(DefaultPiperVoiceID)
	if _, statErr := os.Stat(mp); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("partial voice model should not exist after SHA-256 failure: %v", statErr)
	}
	if _, statErr := os.Stat(cp); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("partial voice config should not exist after SHA-256 failure: %v", statErr)
	}
	assertNoTmpEntries(t, mgr.rootDir())
}

func TestPiperManagerInstallRejectsZipSlip(t *testing.T) {
	cases := []struct {
		name    string
		entries []tarTestEntry
	}{
		{
			name: "parent traversal",
			entries: []tarTestEntry{
				{name: "../evil.txt", typeflag: tar.TypeReg, body: []byte("pwned")},
				{name: "piper/piper", typeflag: tar.TypeReg, body: []byte("#!/bin/sh\n"), mode: 0o755},
			},
		},
		{
			name: "nested traversal",
			entries: []tarTestEntry{
				{name: "piper/../../evil.txt", typeflag: tar.TypeReg, body: []byte("pwned")},
			},
		},
		{
			name: "absolute path",
			entries: []tarTestEntry{
				{name: "/tmp/evil.txt", typeflag: tar.TypeReg, body: []byte("pwned")},
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tmp := t.TempDir()
			tarball := buildTestTarGz(t, tc.entries)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write(tarball)
			}))
			defer srv.Close()

			mgr := NewPiperManager(PiperManagerConfig{
				DataDir:           tmp,
				HTTPClient:        srv.Client(),
				ReleaseBaseURL:    srv.URL,
				VoiceBaseURL:      srv.URL,
				AllowInsecureHTTP: true,
				Arch:              "amd64",
			})

			_, err := mgr.Install(context.Background(), DefaultPiperVoiceID)
			if err == nil {
				t.Fatalf("expected zip-slip archive (%s) to be rejected", tc.name)
			}
			if mgr.binaryInstalled() {
				t.Fatalf("binary must not be installed after rejected archive")
			}
			if _, statErr := os.Stat(filepath.Join(mgr.rootDir(), "evil.txt")); !errors.Is(statErr, os.ErrNotExist) {
				t.Fatalf("zip-slip wrote evil.txt outside extraction root!")
			}
			assertNoTmpEntries(t, mgr.rootDir())
		})
	}
}

func TestPiperManagerInstallRejectsSymlinkEscapeAndSpecialFiles(t *testing.T) {
	cases := []struct {
		name    string
		entries []tarTestEntry
	}{
		{
			name: "relative symlink escape",
			entries: []tarTestEntry{
				{name: "piper/", typeflag: tar.TypeDir, mode: 0o755},
				{name: "piper/piper", typeflag: tar.TypeReg, body: []byte("#!/bin/sh\n"), mode: 0o755},
				{name: "piper/escape", typeflag: tar.TypeSymlink, linkname: "../../../etc/passwd"},
			},
		},
		{
			name: "absolute symlink target",
			entries: []tarTestEntry{
				{name: "piper/", typeflag: tar.TypeDir, mode: 0o755},
				{name: "piper/piper", typeflag: tar.TypeReg, body: []byte("#!/bin/sh\n"), mode: 0o755},
				{name: "piper/abs", typeflag: tar.TypeSymlink, linkname: "/etc/passwd"},
			},
		},
		{
			name: "fifo entry rejected",
			entries: []tarTestEntry{
				{name: "piper/", typeflag: tar.TypeDir, mode: 0o755},
				{name: "piper/pipe", typeflag: tar.TypeFifo, mode: 0o644},
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tmp := t.TempDir()
			tarball := buildTestTarGz(t, tc.entries)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write(tarball)
			}))
			defer srv.Close()

			mgr := NewPiperManager(PiperManagerConfig{
				DataDir:           tmp,
				HTTPClient:        srv.Client(),
				ReleaseBaseURL:    srv.URL,
				VoiceBaseURL:      srv.URL,
				AllowInsecureHTTP: true,
				Arch:              "amd64",
			})

			_, err := mgr.Install(context.Background(), DefaultPiperVoiceID)
			if err == nil {
				t.Fatalf("expected malicious tar (%s) to be rejected", tc.name)
			}
			if mgr.binaryInstalled() {
				t.Fatalf("binary must not be installed after rejected archive")
			}
			assertNoTmpEntries(t, mgr.rootDir())
		})
	}
}

func TestPiperManagerConcurrentInstallSingleflight(t *testing.T) {
	tmp := t.TempDir()
	tarball := buildTestTarGz(t, []tarTestEntry{
		{name: "piper/", typeflag: tar.TypeDir, mode: 0o755},
		{name: "piper/piper", typeflag: tar.TypeReg, body: []byte("#!/bin/sh\nexit 0\n"), mode: 0o755},
	})
	voiceBytes := []byte("singleflight-verified-voice-model-bytes")
	voiceSum := sha256.Sum256(voiceBytes)
	voiceSHA := hex.EncodeToString(voiceSum[:])
	voiceCfg := []byte(`{"audio":{"sample_rate":22050}}`)

	var binHits atomic.Int32
	var modelHits atomic.Int32
	var cfgHits atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(60 * time.Millisecond)
		switch {
		case strings.HasSuffix(r.URL.Path, ".tar.gz"):
			binHits.Add(1)
			_, _ = w.Write(tarball)
		case strings.HasSuffix(r.URL.Path, ".onnx"):
			modelHits.Add(1)
			_, _ = w.Write(voiceBytes)
		case strings.HasSuffix(r.URL.Path, ".onnx.json"):
			cfgHits.Add(1)
			_, _ = w.Write(voiceCfg)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	mgr := NewPiperManager(PiperManagerConfig{
		DataDir:           tmp,
		HTTPClient:        srv.Client(),
		ReleaseBaseURL:    srv.URL + "/releases",
		VoiceBaseURL:      srv.URL + "/voices",
		AllowInsecureHTTP: true,
		Arch:              "amd64",
	})
	mgr.catalog[0].ModelSHA256 = voiceSHA

	const workers = 8
	var wg sync.WaitGroup
	errs := make(chan error, workers)

	// Concurrently poll Status() while installs run to verify race safety.
	stopStatus := make(chan struct{})
	statusDone := make(chan struct{})
	go func() {
		defer close(statusDone)
		for {
			select {
			case <-stopStatus:
				return
			default:
				_ = mgr.Status(context.Background())
				time.Sleep(5 * time.Millisecond)
			}
		}
	}()

	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			st, err := mgr.Install(context.Background(), DefaultPiperVoiceID)
			if err != nil {
				errs <- err
				return
			}
			if !st.Installed {
				errs <- errors.New("expected status.Installed == true")
			}
		}()
	}

	wg.Wait()
	close(stopStatus)
	<-statusDone
	close(errs)

	for err := range errs {
		t.Fatalf("concurrent Install failed: %v", err)
	}
	if got := binHits.Load(); got != 1 {
		t.Fatalf("binary archive fetched %d times, want exactly 1 (singleflight)", got)
	}
	if got := modelHits.Load(); got != 1 {
		t.Fatalf("voice .onnx fetched %d times, want exactly 1 (singleflight)", got)
	}
	if got := cfgHits.Load(); got != 1 {
		t.Fatalf("voice .onnx.json fetched %d times, want exactly 1 (singleflight)", got)
	}

	finalStatus := mgr.Status(context.Background())
	if !finalStatus.Installed || finalStatus.Installing || finalStatus.Error != "" {
		t.Fatalf("unexpected final status: %+v", finalStatus)
	}
	assertNoTmpEntries(t, mgr.rootDir())
}

func TestPiperGenerateAudioConcurrencyCap(t *testing.T) {
	tmp := t.TempDir()
	sampleWAV := buildTestPCMWAV(22050, 200, 0.3)
	wavSource := filepath.Join(tmp, "cap.wav")
	if err := os.WriteFile(wavSource, sampleWAV, 0o644); err != nil {
		t.Fatalf("write wav: %v", err)
	}
	lockDir := filepath.Join(tmp, "active.lock")

	// Atomic mkdir fails if two piper invocations ever overlap.
	script := fmt.Sprintf(`#!/bin/sh
set -eu
if ! mkdir %q 2>/dev/null; then
  echo "concurrent piper execution detected" >&2
  exit 42
fi
sleep 0.08
rmdir %q
prev=""
for arg in "$@"; do
  if [ "$prev" = "--output_file" ]; then
    cp %q "$arg"
    exit 0
  fi
  prev="$arg"
done
exit 1
`, lockDir, lockDir, wavSource)

	mgr := NewPiperManager(PiperManagerConfig{DataDir: tmp})
	writeFakePiperInstall(t, mgr, script, DefaultPiperVoiceID)
	p := NewPiper(ProviderConfig{}, mgr, false)

	var wg sync.WaitGroup
	errs := make(chan error, 3)
	for i := 0; i < 3; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			_, err := p.GenerateAudio(context.Background(), AudioRequest{
				Text: fmt.Sprintf("Satz Nummer %d.", idx),
			})
			if err != nil {
				errs <- err
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent GenerateAudio failed (semaphore breach?): %v", err)
	}
	assertNoTmpEntries(t, mgr.rootDir())
}

func TestPiperManagerRejectsDisallowedRedirect(t *testing.T) {
	tmp := t.TempDir()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "https://evil.example.com/malicious.tar.gz", http.StatusFound)
	}))
	defer srv.Close()

	mgr := NewPiperManager(PiperManagerConfig{
		DataDir:           tmp,
		HTTPClient:        srv.Client(),
		ReleaseBaseURL:    srv.URL,
		VoiceBaseURL:      srv.URL,
		AllowInsecureHTTP: true,
		Arch:              "amd64",
	})

	_, err := mgr.Install(context.Background(), DefaultPiperVoiceID)
	if err == nil {
		t.Fatalf("expected redirect to disallowed host to be rejected")
	}
	if !strings.Contains(err.Error(), "not allowlisted") {
		t.Errorf("expected allowlist error, got: %v", err)
	}
	assertNoTmpEntries(t, mgr.rootDir())
}
