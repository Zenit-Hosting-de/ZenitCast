package media

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/media/card"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/media/provider"
)

func buildVoiceoverTestWAV(sampleRate, durationMS int, amplitude float64) []byte {
	numSamples := (sampleRate * durationMS) / 1000
	dataSize := numSamples * 2
	buf := bytes.NewBuffer(make([]byte, 0, 44+dataSize))
	buf.WriteString("RIFF")
	_ = binary.Write(buf, binary.LittleEndian, uint32(36+dataSize))
	buf.WriteString("WAVE")
	buf.WriteString("fmt ")
	_ = binary.Write(buf, binary.LittleEndian, uint32(16))
	_ = binary.Write(buf, binary.LittleEndian, uint16(1))
	_ = binary.Write(buf, binary.LittleEndian, uint16(1))
	_ = binary.Write(buf, binary.LittleEndian, uint32(sampleRate))
	_ = binary.Write(buf, binary.LittleEndian, uint32(sampleRate*2))
	_ = binary.Write(buf, binary.LittleEndian, uint16(2))
	_ = binary.Write(buf, binary.LittleEndian, uint16(16))
	buf.WriteString("data")
	_ = binary.Write(buf, binary.LittleEndian, uint32(dataSize))
	for i := 0; i < numSamples; i++ {
		val := amplitude * math.Sin(2*math.Pi*440.0*float64(i)/float64(sampleRate))
		sample := int16(val * 32767.0)
		_ = binary.Write(buf, binary.LittleEndian, sample)
	}
	return buf.Bytes()
}

func installFakePiper(t *testing.T, dataDir string, wavData []byte, stdinLogPath string, voiceIDs ...string) *provider.PiperManager {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("fake piper shell script requires POSIX /bin/sh")
	}
	mgr := provider.NewPiperManager(provider.PiperManagerConfig{DataDir: dataDir})

	fixtureWAV := filepath.Join(t.TempDir(), "voice.wav")
	if err := os.WriteFile(fixtureWAV, wavData, 0o600); err != nil {
		t.Fatalf("write fixture wav: %v", err)
	}

	binPath := mgr.BinaryPath()
	piperDir := filepath.Dir(binPath)
	espeakDir := filepath.Join(piperDir, "espeak-ng-data")
	if err := os.MkdirAll(espeakDir, 0o755); err != nil {
		t.Fatalf("mkdir espeak dir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(espeakDir, "phontab"), []byte("ok"), 0o644); err != nil {
		t.Fatalf("write phontab: %v", err)
	}

	var script string
	if stdinLogPath != "" {
		script = fmt.Sprintf(`#!/bin/sh
set -eu
cat > %q
out=""
while [ $# -gt 0 ]; do
  if [ "$1" = "--output_file" ]; then
    shift
    out="$1"
  fi
  shift
done
cp %q "$out"
`, stdinLogPath, fixtureWAV)
	} else {
		script = fmt.Sprintf(`#!/bin/sh
set -eu
cat >/dev/null
out=""
while [ $# -gt 0 ]; do
  if [ "$1" = "--output_file" ]; then
    shift
    out="$1"
  fi
  shift
done
cp %q "$out"
`, fixtureWAV)
	}
	if err := os.WriteFile(binPath, []byte(script), 0o755); err != nil {
		t.Fatalf("write fake piper binary: %v", err)
	}

	if len(voiceIDs) == 0 {
		voiceIDs = []string{provider.DefaultPiperVoiceID}
	}
	for _, vid := range voiceIDs {
		mp, cp := mgr.VoicePaths(vid)
		if err := os.MkdirAll(filepath.Dir(mp), 0o755); err != nil {
			t.Fatalf("mkdir voices dir: %v", err)
		}
		if err := os.WriteFile(mp, []byte("fake-onnx-"+vid), 0o644); err != nil {
			t.Fatalf("write fake voice model: %v", err)
		}
		if err := os.WriteFile(cp, []byte(`{"audio":{"sample_rate":22050}}`), 0o644); err != nil {
			t.Fatalf("write fake voice config: %v", err)
		}
	}
	return mgr
}

// pureS3FakeStorage simulates a pure S3 Storage backend whose Path(key) always
// returns ErrLocalPathUnsupported so mux helpers must materialize via Read().
type pureS3FakeStorage struct {
	mu      sync.RWMutex
	objects map[string][]byte
	meta    map[string]StoredFile
}

func newPureS3FakeStorage() *pureS3FakeStorage {
	return &pureS3FakeStorage{
		objects: make(map[string][]byte),
		meta:    make(map[string]StoredFile),
	}
}

func (s *pureS3FakeStorage) Put(_ context.Context, key string, kind domain.MediaKind, data []byte) (StoredFile, error) {
	info, err := InspectMedia(data)
	if err != nil {
		return StoredFile{}, err
	}
	if info.Kind != kind {
		return StoredFile{}, fmt.Errorf("%w: got %s want %s", ErrUnsupportedMIME, info.Kind, kind)
	}
	cp := append([]byte(nil), data...)
	sf := StoredFile{
		Key:        key,
		Kind:       kind,
		MIMEType:   info.MIMEType,
		Ext:        ExtensionForMIME(info.MIMEType),
		SizeBytes:  int64(len(cp)),
		SHA256:     sha256Hex(cp),
		Width:      info.Width,
		Height:     info.Height,
		DurationMS: info.DurationMS,
	}
	s.mu.Lock()
	s.objects[key] = cp
	s.meta[key] = sf
	s.mu.Unlock()
	return sf, nil
}

func (s *pureS3FakeStorage) Open(_ context.Context, key string) (io.ReadSeekCloser, os.FileInfo, error) {
	s.mu.RLock()
	data, ok := s.objects[key]
	s.mu.RUnlock()
	if !ok {
		return nil, nil, os.ErrNotExist
	}
	return nopSeekCloser{bytes.NewReader(data)}, s3FileInfo{name: filepath.Base(key), size: int64(len(data))}, nil
}

func (s *pureS3FakeStorage) Read(_ context.Context, key string, maxBytes int64) ([]byte, error) {
	s.mu.RLock()
	data, ok := s.objects[key]
	s.mu.RUnlock()
	if !ok {
		return nil, os.ErrNotExist
	}
	if maxBytes > 0 && int64(len(data)) > maxBytes {
		return nil, ErrTooLarge
	}
	return append([]byte(nil), data...), nil
}

func (s *pureS3FakeStorage) Delete(_ context.Context, key string) error {
	s.mu.Lock()
	delete(s.objects, key)
	delete(s.meta, key)
	s.mu.Unlock()
	return nil
}

func (s *pureS3FakeStorage) Path(_ string) (string, error) {
	return "", errors.New("media: s3 object has no local filesystem path")
}

type nopSeekCloser struct{ *bytes.Reader }

func (nopSeekCloser) Close() error { return nil }

func TestServicePiperStatusCapabilitiesAndListVoices(t *testing.T) {
	ctx := context.Background()
	dataDir := t.TempDir()

	// Intentionally supply a broken SecretResolver to verify piper is 100% keyless.
	brokenSecrets := &fakeSecrets{keyErr: errors.New("vault unavailable")}

	svc := NewService(ServiceOptions{
		DataDir: dataDir,
		Secrets: brokenSecrets,
		Muxer:   NewMuxer(WithFFmpegBinary("")),
		Config: func() Config {
			return Config{
				Providers: map[string]ProviderConfig{
					"piper": {Enabled: true},
				},
				Defaults: DefaultsConfig{
					DefaultVoiceID: "de_DE-thorsten-medium",
				},
			}
		},
	})
	defer svc.Close()

	st := svc.PiperStatus(ctx)
	if st.Installed {
		t.Fatalf("expected PiperStatus.Installed == false on empty DataDir")
	}
	if st.DefaultVoiceID != "de_DE-thorsten-medium" {
		t.Fatalf("PiperStatus.DefaultVoiceID = %q, want de_DE-thorsten-medium", st.DefaultVoiceID)
	}
	if len(st.Voices) != len(provider.PiperVoiceCatalog) {
		t.Fatalf("PiperStatus.Voices len = %d, want %d", len(st.Voices), len(provider.PiperVoiceCatalog))
	}

	// ListVoices must return the full catalog even when not installed and Secrets fails.
	voices, err := svc.ListVoices(ctx, "piper")
	if err != nil {
		t.Fatalf("ListVoices(piper) error = %v", err)
	}
	if len(voices) != len(provider.PiperVoiceCatalog) {
		t.Fatalf("ListVoices(piper) len = %d, want %d", len(voices), len(provider.PiperVoiceCatalog))
	}
	for _, v := range voices {
		if v.Labels["installed"] != "false" {
			t.Errorf("voice %s installed label = %q, want false", v.ID, v.Labels["installed"])
		}
	}

	// Capabilities reports piper with authType "none" and configured == false while uninstalled.
	caps := svc.Capabilities(ctx)
	var piperInfo *domain.MediaProviderInfo
	for i := range caps.Providers {
		if caps.Providers[i].ID == "piper" {
			piperInfo = &caps.Providers[i]
			break
		}
	}
	if piperInfo == nil {
		t.Fatal("expected piper in Capabilities().Providers")
	}
	if piperInfo.AuthType != "none" || !piperInfo.Enabled || piperInfo.Configured {
		t.Fatalf("unexpected piper info before install: %+v", *piperInfo)
	}

	// TestProvider reports authMode "none" and OK == false before install.
	probe := svc.TestProvider(ctx, "piper")
	if probe.OK || probe.AuthMode != "none" {
		t.Fatalf("TestProvider(piper) before install = %+v, want OK=false AuthMode=none", probe)
	}
}

func TestServiceInstallPiper(t *testing.T) {
	ctx := context.Background()
	dataDir := t.TempDir()

	arch := runtime.GOARCH
	var tarName string
	switch arch {
	case "amd64":
		tarName = "piper_linux_x86_64.tar.gz"
	case "arm64":
		tarName = "piper_linux_aarch64.tar.gz"
	default:
		arch = "amd64"
		tarName = "piper_linux_x86_64.tar.gz"
	}

	// Build a minimal valid tar.gz containing piper/piper and piper/espeak-ng-data/phontab.
	var tarBuf bytes.Buffer
	gz := gzip.NewWriter(&tarBuf)
	tw := tar.NewWriter(gz)
	entries := []struct {
		name     string
		typeflag byte
		mode     int64
		body     []byte
	}{
		{name: "piper/", typeflag: tar.TypeDir, mode: 0o755},
		{name: "piper/piper", typeflag: tar.TypeReg, mode: 0o755, body: []byte("#!/bin/sh\nexit 0\n")},
		{name: "piper/espeak-ng-data/", typeflag: tar.TypeDir, mode: 0o755},
		{name: "piper/espeak-ng-data/phontab", typeflag: tar.TypeReg, mode: 0o644, body: []byte("ok")},
	}
	for _, e := range entries {
		if err := tw.WriteHeader(&tar.Header{
			Name:     e.name,
			Typeflag: e.typeflag,
			Mode:     e.mode,
			Size:     int64(len(e.body)),
		}); err != nil {
			t.Fatalf("tar header %s: %v", e.name, err)
		}
		if len(e.body) > 0 {
			if _, err := tw.Write(e.body); err != nil {
				t.Fatalf("tar body %s: %v", e.name, err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("close tar: %v", err)
	}
	if err := gz.Close(); err != nil {
		t.Fatalf("close gzip: %v", err)
	}
	tarBytes := tarBuf.Bytes()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/"+tarName {
			w.Header().Set("Content-Type", "application/gzip")
			_, _ = w.Write(tarBytes)
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	mgr := provider.NewPiperManager(provider.PiperManagerConfig{
		DataDir:           dataDir,
		HTTPClient:        srv.Client(),
		ReleaseBaseURL:    srv.URL,
		AllowInsecureHTTP: true,
		Arch:              arch,
	})
	// Pre-seed the voice model files so Install only fetches the binary tarball from srv.
	mp, cp := mgr.VoicePaths(provider.DefaultPiperVoiceID)
	if err := os.MkdirAll(filepath.Dir(mp), 0o755); err != nil {
		t.Fatalf("mkdir voices: %v", err)
	}
	if err := os.WriteFile(mp, []byte("preinstalled-onnx"), 0o644); err != nil {
		t.Fatalf("write model: %v", err)
	}
	if err := os.WriteFile(cp, []byte(`{"audio":{"sample_rate":22050}}`), 0o644); err != nil {
		t.Fatalf("write config: %v", err)
	}

	svc := NewService(ServiceOptions{
		DataDir:      dataDir,
		PiperManager: mgr,
		Muxer:        NewMuxer(WithFFmpegBinary("")),
		Config: func() Config {
			return Config{
				Providers: map[string]ProviderConfig{
					"piper": {Enabled: true},
				},
			}
		},
	})
	defer svc.Close()

	if _, err := svc.InstallPiper(ctx, "does-not-exist"); err == nil {
		t.Fatal("expected InstallPiper with unknown voice to fail")
	}

	st, err := svc.InstallPiper(ctx, provider.DefaultPiperVoiceID)
	if err != nil {
		t.Fatalf("InstallPiper failed: %v", err)
	}
	if !st.Installed {
		t.Fatalf("expected st.Installed == true after InstallPiper")
	}
	foundInstalled := false
	for _, v := range st.Voices {
		if v.ID == provider.DefaultPiperVoiceID && v.Installed {
			foundInstalled = true
		}
	}
	if !foundInstalled {
		t.Fatalf("expected default voice %s to be marked installed", provider.DefaultPiperVoiceID)
	}

	probe := svc.TestProvider(ctx, "piper")
	if !probe.OK || probe.AuthMode != "none" || len(probe.Models) == 0 {
		t.Fatalf("TestProvider(piper) after install = %+v, want OK=true AuthMode=none", probe)
	}
}

func TestServicePreviewPiperVoiceAndNormalizer(t *testing.T) {
	ctx := context.Background()
	dataDir := t.TempDir()
	stdinLog := filepath.Join(t.TempDir(), "piper-stdin.txt")
	wavBytes := buildVoiceoverTestWAV(22050, 400, 0.35)
	mgr := installFakePiper(t, dataDir, wavBytes, stdinLog, provider.DefaultPiperVoiceID)

	svc := NewService(ServiceOptions{
		DataDir:      dataDir,
		PiperManager: mgr,
		Muxer:        NewMuxer(WithFFmpegBinary("")),
		Config: func() Config {
			return Config{
				Providers: map[string]ProviderConfig{
					"piper": {Enabled: true},
				},
			}
		},
	})
	defer svc.Close()

	// Empty or emoji-only preview text is rejected.
	if _, _, err := svc.PreviewPiperVoice(ctx, "   🔥🚀   ", ""); !errors.Is(err, ErrInvalidMedia) {
		t.Fatalf("PreviewPiperVoice(empty) err = %v, want ErrInvalidMedia", err)
	}

	data, mime, err := svc.PreviewPiperVoice(ctx, "🔥 10 Gbit/s ab 4,98 € bei @zenit.hosting! (Musik) #hosting", "")
	if err != nil {
		t.Fatalf("PreviewPiperVoice failed: %v", err)
	}
	if mime != "audio/wav" {
		t.Fatalf("PreviewPiperVoice mime = %q, want audio/wav", mime)
	}
	if len(data) < 44 || string(data[0:4]) != "RIFF" {
		t.Fatalf("PreviewPiperVoice returned invalid WAV (%d bytes)", len(data))
	}

	gotStdin, err := os.ReadFile(stdinLog)
	if err != nil {
		t.Fatalf("read piper stdin log: %v", err)
	}
	spoken := strings.TrimSpace(string(gotStdin))
	for _, wantSub := range []string{"10 Gigabit pro Sekunde", "4 Komma 98 Euro", "Zenit Hosting"} {
		if !strings.Contains(spoken, wantSub) {
			t.Errorf("normalized preview text %q missing %q", spoken, wantSub)
		}
	}
	for _, banned := range []string{"🔥", "(Musik)", "#hosting"} {
		if strings.Contains(spoken, banned) {
			t.Errorf("normalized preview text %q still contains %q", spoken, banned)
		}
	}

	// Verify 400-rune cap.
	longText := strings.Repeat("Hallo Welt. ", 80) // > 900 runes
	if _, _, err := svc.PreviewPiperVoice(ctx, longText, ""); err != nil {
		t.Fatalf("PreviewPiperVoice(long) failed: %v", err)
	}
	gotLong, err := os.ReadFile(stdinLog)
	if err != nil {
		t.Fatalf("read long stdin log: %v", err)
	}
	if n := len([]rune(strings.TrimSpace(string(gotLong)))); n > 401 {
		t.Fatalf("expected preview text to be capped at ~400 runes, got %d", n)
	}
}

func TestServiceBuildRegistryKeylessPiperWithNormalizer(t *testing.T) {
	ctx := context.Background()
	dataDir := t.TempDir()
	stdinLog := filepath.Join(t.TempDir(), "reg-piper-stdin.txt")
	wavBytes := buildVoiceoverTestWAV(22050, 400, 0.35)
	mgr := installFakePiper(t, dataDir, wavBytes, stdinLog, provider.DefaultPiperVoiceID)

	svc := NewService(ServiceOptions{
		DataDir:      dataDir,
		PiperManager: mgr,
		Secrets:      &fakeSecrets{keyErr: errors.New("secrets must not be queried for piper")},
		Muxer:        NewMuxer(WithFFmpegBinary("")),
	})
	defer svc.Close()

	cfg := Config{
		Providers: map[string]ProviderConfig{
			"piper": {Enabled: true},
		},
		Routing: provider.RoutingConfig{
			AudioTTS: []string{"piper"},
		},
	}
	reg, _, err := svc.buildRegistry(ctx, cfg)
	if err != nil {
		t.Fatalf("buildRegistry failed: %v", err)
	}

	out, err := reg.GenerateAudioWithFallback(ctx, "piper", provider.AudioRequest{
		Text: "🚀 24/7 NVMe Hosting ab 9 €!",
		Mode: provider.AudioTTS,
	})
	if err != nil {
		t.Fatalf("GenerateAudioWithFallback(piper) failed: %v", err)
	}
	if out.Provider != "piper" || out.MIMEType != "audio/wav" {
		t.Fatalf("unexpected piper output: provider=%q mime=%q", out.Provider, out.MIMEType)
	}
	gotStdin, err := os.ReadFile(stdinLog)
	if err != nil {
		t.Fatalf("read stdin log: %v", err)
	}
	spoken := strings.TrimSpace(string(gotStdin))
	if !strings.Contains(spoken, "rund um die Uhr") || !strings.Contains(spoken, "9 Euro") {
		t.Fatalf("expected buildRegistry piper to attach NormalizeGermanSpeechText, got %q", spoken)
	}
}

func TestServiceAddVoiceoverToAssetPreservesDurationAndSelectsNewAsset(t *testing.T) {
	ffmpegBin, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg not installed")
	}
	if _, err := exec.LookPath("ffprobe"); err != nil {
		t.Skip("ffprobe not installed")
	}

	ctx := context.Background()
	dataDir := t.TempDir()
	localSt, err := NewLocalStorage(dataDir)
	if err != nil {
		t.Fatalf("NewLocalStorage: %v", err)
	}

	// Create a real 4.0s MP4 video and upload it to storage.
	rawVideoPath := filepath.Join(t.TempDir(), "source.mp4")
	createSyntheticVideo(t, ffmpegBin, rawVideoPath, 4.0)
	videoBytes, err := os.ReadFile(rawVideoPath)
	if err != nil {
		t.Fatalf("read synthetic video: %v", err)
	}

	draftID := uuid.New()
	draft := &domain.PlatformDraft{
		ID:       draftID,
		Platform: "instagram",
		Text:     "🚀 Neuer NVMe VPS ab 4,98 € bei @zenit.hosting mit 10 Gbit/s Uplink!",
	}
	fStore := newFakeMediaStore(draft)

	origAssetID := uuid.New()
	origKey := buildStorageKey(draftID, origAssetID, ".mp4")
	storedOrig, err := localSt.Put(ctx, origKey, domain.MediaKindVideo, videoBytes)
	if err != nil {
		t.Fatalf("store original video: %v", err)
	}
	origAsset := &domain.MediaAsset{
		ID:          origAssetID,
		DraftID:     draftID,
		Kind:        domain.MediaKindVideo,
		Status:      domain.MediaStatusReady,
		Source:      domain.MediaSourceAI,
		Provider:    "social-card",
		Model:       "zenit-reel-v1",
		AltText:     "Zenit Reel",
		AspectRatio: "9:16",
		MIMEType:    storedOrig.MIMEType,
		SizeBytes:   storedOrig.SizeBytes,
		Width:       1080,
		Height:      1920,
		DurationMS:  4000,
		StorageKey:  storedOrig.Key,
		SHA256:      storedOrig.SHA256,
		Selected:    true,
		SortOrder:   0,
	}
	if err := fStore.CreateMediaAsset(ctx, origAsset); err != nil {
		t.Fatalf("CreateMediaAsset: %v", err)
	}

	// Fake Piper produces a 1.5s non-silent WAV (much shorter than the 4.0s video!).
	stdinLog := filepath.Join(t.TempDir(), "vo-stdin.txt")
	shortWAV := buildVoiceoverTestWAV(22050, 1500, 0.35)
	mgr := installFakePiper(t, dataDir, shortWAV, stdinLog, provider.DefaultPiperVoiceID)

	muxer := NewMuxer()
	svc := NewService(ServiceOptions{
		Storage:      localSt,
		DataDir:      dataDir,
		PiperManager: mgr,
		Muxer:        muxer,
		Config: func() Config {
			return Config{
				Providers: map[string]ProviderConfig{
					"piper": {Enabled: true},
				},
				Routing: provider.RoutingConfig{
					AudioTTS: []string{"piper"},
				},
				Defaults: DefaultsConfig{
					DefaultVoiceID: provider.DefaultPiperVoiceID,
				},
			}
		},
	}).withStore(fStore)
	defer svc.Close()

	// Call AddVoiceoverToAsset with empty Script to also verify draft.Text fallback + normalization!
	newAsset, err := svc.AddVoiceoverToAsset(ctx, origAssetID, VoiceoverRequest{
		Provider: "piper",
	}, "tester")
	if err != nil {
		t.Fatalf("AddVoiceoverToAsset failed: %v", err)
	}

	if newAsset.ID == origAssetID {
		t.Fatal("expected a new media asset ID, got original asset ID")
	}
	if newAsset.Kind != domain.MediaKindVideo || newAsset.Status != domain.MediaStatusReady {
		t.Fatalf("unexpected kind/status: %s/%s", newAsset.Kind, newAsset.Status)
	}
	if newAsset.Source != domain.MediaSourceMux {
		t.Fatalf("Source = %q, want %q", newAsset.Source, domain.MediaSourceMux)
	}
	if newAsset.SourceAssetID == nil || *newAsset.SourceAssetID != origAssetID {
		t.Fatalf("SourceAssetID = %v, want %s", newAsset.SourceAssetID, origAssetID)
	}
	if newAsset.Provider != "social-card" || newAsset.Model != "zenit-reel-v1" {
		t.Fatalf("Provider/Model = %q/%q, want social-card/zenit-reel-v1", newAsset.Provider, newAsset.Model)
	}
	if !newAsset.Selected {
		t.Fatal("expected new voiceover video asset to be Selected == true")
	}
	if newAsset.CreatedBy != "tester" {
		t.Fatalf("CreatedBy = %q, want tester", newAsset.CreatedBy)
	}

	// Verify prior video asset was deselected.
	reloadedOrig, err := fStore.GetMediaAsset(ctx, origAssetID)
	if err != nil {
		t.Fatalf("reload original asset: %v", err)
	}
	if reloadedOrig.Selected {
		t.Fatal("expected original video asset to be deselected after AddVoiceoverToAsset")
	}

	// Verify spoken text came from normalized draft.Text.
	gotStdin, err := os.ReadFile(stdinLog)
	if err != nil {
		t.Fatalf("read voiceover stdin: %v", err)
	}
	if !strings.Contains(string(gotStdin), "4 Komma 98 Euro") || !strings.Contains(string(gotStdin), "Zenit Hosting") {
		t.Fatalf("expected normalized draft text in piper stdin, got %q", string(gotStdin))
	}

	// Verify full video duration (~4.0s) was preserved (NOT truncated to 1.5s audio!).
	outPath, err := localSt.Path(newAsset.StorageKey)
	if err != nil {
		t.Fatalf("resolve stored muxed path: %v", err)
	}
	probedDur, err := muxer.ProbeDuration(ctx, outPath)
	if err != nil {
		t.Fatalf("ffprobe muxed output: %v", err)
	}
	if math.Abs(probedDur.Seconds()-4.0) > 0.35 {
		t.Fatalf("muxed video duration = %.2fs, want ~4.0s (full video duration preserved)", probedDur.Seconds())
	}

	// Verify non-video asset rejection and unavailable ffmpeg rejection.
	imgAsset := &domain.MediaAsset{
		ID:         uuid.New(),
		DraftID:    draftID,
		Kind:       domain.MediaKindImage,
		Status:     domain.MediaStatusReady,
		StorageKey: "drafts/fake/img.png",
	}
	_ = fStore.CreateMediaAsset(ctx, imgAsset)
	if _, err := svc.AddVoiceoverToAsset(ctx, imgAsset.ID, VoiceoverRequest{Script: "Test"}, "tester"); !errors.Is(err, ErrInvalidMedia) {
		t.Fatalf("AddVoiceoverToAsset(image) err = %v, want ErrInvalidMedia", err)
	}

	noFFmpegSvc := NewService(ServiceOptions{
		Storage: localSt,
		Muxer:   NewMuxer(WithFFmpegBinary("")),
	}).withStore(fStore)
	defer noFFmpegSvc.Close()
	if _, err := noFFmpegSvc.AddVoiceoverToAsset(ctx, origAssetID, VoiceoverRequest{Script: "Test"}, "tester"); !errors.Is(err, ErrFFmpegUnavailable) {
		t.Fatalf("AddVoiceoverToAsset(no ffmpeg) err = %v, want ErrFFmpegUnavailable", err)
	}
}

func TestPureS3MaterializeAndMuxHelpers(t *testing.T) {
	ffmpegBin, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg not installed")
	}
	if _, err := exec.LookPath("ffprobe"); err != nil {
		t.Skip("ffprobe not installed")
	}

	ctx := context.Background()
	s3St := newPureS3FakeStorage()
	draftID := uuid.New()
	draft := &domain.PlatformDraft{ID: draftID, Platform: "instagram", Text: "S3 Voiceover Test"}
	fStore := newFakeMediaStore(draft)

	// Upload synthetic 3.5s video and 1.2s audio into pure-S3 fake storage (Path() always fails).
	tmpSrc := t.TempDir()
	vidFile := filepath.Join(tmpSrc, "v.mp4")
	audFile := filepath.Join(tmpSrc, "a.wav")
	createSyntheticVideo(t, ffmpegBin, vidFile, 3.5)
	createSyntheticAudio(t, ffmpegBin, audFile, 1.2, 440)

	vidBytes, err := os.ReadFile(vidFile)
	if err != nil {
		t.Fatalf("read video: %v", err)
	}
	audBytes, err := os.ReadFile(audFile)
	if err != nil {
		t.Fatalf("read audio: %v", err)
	}

	vidID := uuid.New()
	vidKey := buildStorageKey(draftID, vidID, ".mp4")
	sfVid, err := s3St.Put(ctx, vidKey, domain.MediaKindVideo, vidBytes)
	if err != nil {
		t.Fatalf("put video to s3 fake: %v", err)
	}
	vidAsset := &domain.MediaAsset{
		ID:         vidID,
		DraftID:    draftID,
		Kind:       domain.MediaKindVideo,
		Status:     domain.MediaStatusReady,
		MIMEType:   sfVid.MIMEType,
		StorageKey: sfVid.Key,
		Width:      320,
		Height:     240,
		DurationMS: 3500,
	}
	_ = fStore.CreateMediaAsset(ctx, vidAsset)

	audID := uuid.New()
	audKey := buildStorageKey(draftID, audID, ".wav")
	sfAud, err := s3St.Put(ctx, audKey, domain.MediaKindAudio, audBytes)
	if err != nil {
		t.Fatalf("put audio to s3 fake: %v", err)
	}
	audAsset := &domain.MediaAsset{
		ID:         audID,
		DraftID:    draftID,
		Kind:       domain.MediaKindAudio,
		Status:     domain.MediaStatusReady,
		MIMEType:   sfAud.MIMEType,
		StorageKey: sfAud.Key,
	}
	_ = fStore.CreateMediaAsset(ctx, audAsset)

	// Verify materializeAssetPath writes a 0o600 temp file when Storage.Path returns ErrLocalPathUnsupported.
	matDir := t.TempDir()
	matPath, err := materializeAssetPath(ctx, s3St, audAsset, matDir, "audio", DefaultMaxAudioBytes)
	if err != nil {
		t.Fatalf("materializeAssetPath(s3): %v", err)
	}
	info, err := os.Stat(matPath)
	if err != nil {
		t.Fatalf("stat materialized file: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("materialized file mode = %o, want 0600", info.Mode().Perm())
	}

	muxer := NewMuxer()
	svc := NewService(ServiceOptions{
		Storage: s3St,
		Muxer:   muxer,
	}).withStore(fStore)
	defer svc.Close()

	// Test runMuxOnly on pure S3 storage preserves full 3.5s video duration.
	muxOut, err := svc.runMuxOnly(ctx, draftID, GenerateInput{
		Kind:               domain.MediaKindVideo,
		SourceAssetID:      &vidID,
		AttachAudioAssetID: &audID,
		MuxWithVideo:       true,
	}, Config{})
	if err != nil {
		t.Fatalf("runMuxOnly(pure S3): %v", err)
	}
	if math.Abs(float64(muxOut.DurationMS)/1000.0-3.5) > 0.35 {
		t.Fatalf("runMuxOnly duration = %dms, want ~3500ms", muxOut.DurationMS)
	}

	// Test tryMuxGeneratedVideo on pure S3 storage preserves full 3.5s video duration.
	tryOut, err := svc.tryMuxGeneratedVideo(ctx, provider.Output{
		Kind:     provider.KindVideo,
		Data:     vidBytes,
		MIMEType: "video/mp4",
	}, audID, Config{})
	if err != nil {
		t.Fatalf("tryMuxGeneratedVideo(pure S3): %v", err)
	}
	if tryOut == nil || len(tryOut.Data) == 0 {
		t.Fatal("expected non-empty muxed output from tryMuxGeneratedVideo")
	}
	if math.Abs(float64(tryOut.DurationMS)/1000.0-3.5) > 0.35 {
		t.Fatalf("tryMuxGeneratedVideo duration = %dms, want ~3500ms", tryOut.DurationMS)
	}
}

func TestSocialCardReelAudioModeAndOptions(t *testing.T) {
	// Unit-check mode normalization in service.go.
	cases := []struct {
		raw     string
		hasPath bool
		want    string
	}{
		{"", false, "silent"},
		{"silence", false, "silent"},
		{"silent", false, "silent"},
		{"voiceover", false, "silent"},
		{"voiceover", true, "voiceover"},
		{"ambient", false, "ambient"},
		{"unknown", false, "silent"},
	}
	for _, tc := range cases {
		if got := normalizeSocialCardReelAudioMode(tc.raw, tc.hasPath); got != tc.want {
			t.Errorf("normalizeSocialCardReelAudioMode(%q, %v) = %q, want %q", tc.raw, tc.hasPath, got, tc.want)
		}
	}

	// Verify invokeRegistry injects clean reelAudioMode for social-card without mutating caller map.
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed")
	}
	ctx := context.Background()
	sc := provider.NewSocialCard(provider.ProviderConfig{Enabled: true})

	spec := card.Spec{
		Template:       card.TemplateTip,
		Category:       "HOSTING",
		Badge:          "Tipp",
		Headline:       "Sauberer Reel-Ton.",
		HeadlineAccent: "Kein Brummen.",
		Highlights:     []string{"48 kHz Stille", "Klarer Sprecher", "-14 LUFS"},
		CTA:            "zenit-hosting.de",
	}

	// Passing "voiceover" without voiceoverPath must fall back cleanly to silent (no error) and respect targetDurationSecs.
	out, err := sc.GenerateVideo(ctx, provider.VideoRequest{
		Prompt: "Zenit Reel",
		Params: map[string]any{
			"cardSpec":           spec,
			"reelAudioMode":      "voiceover",
			"targetDurationSecs": 10.5,
		},
	})
	if err != nil {
		t.Fatalf("SocialCard.GenerateVideo(voiceover without path): %v", err)
	}
	if out.MIMEType != "video/mp4" || out.Width != 1080 || out.Height != 1920 {
		t.Fatalf("unexpected social-card video output: mime=%s %dx%d", out.MIMEType, out.Width, out.Height)
	}
	if math.Abs(float64(out.DurationMS)/1000.0-10.5) > 0.5 {
		t.Fatalf("social-card video duration = %dms, want ~10500ms", out.DurationMS)
	}

	// Passing explicit "ambient" also renders cleanly.
	outAmb, err := sc.GenerateVideo(ctx, provider.VideoRequest{
		Prompt: "Zenit Ambient Reel",
		Params: map[string]any{
			"cardSpec":      spec,
			"reelAudioMode": "ambient",
		},
	})
	if err != nil {
		t.Fatalf("SocialCard.GenerateVideo(ambient): %v", err)
	}
	if outAmb.MIMEType != "video/mp4" || len(outAmb.Data) == 0 {
		t.Fatalf("unexpected ambient video output: mime=%s bytes=%d", outAmb.MIMEType, len(outAmb.Data))
	}

	// Verify invokeRegistry end-to-end with social-card + Defaults.ReelAudioMode="voiceover".
	svc := NewService(ServiceOptions{Muxer: NewMuxer()})
	defer svc.Close()
	cfg := Config{
		Providers: map[string]ProviderConfig{
			"social-card": {Enabled: true},
		},
		Routing: provider.RoutingConfig{
			Video: []string{"social-card"},
		},
		Defaults: DefaultsConfig{
			ReelAudioMode: "voiceover",
		},
	}
	reg, _, err := svc.buildRegistry(ctx, cfg)
	if err != nil {
		t.Fatalf("buildRegistry: %v", err)
	}
	callerParams := map[string]any{
		"cardSpec":           spec,
		"targetDurationSecs": 10.0,
	}
	vidOut, err := svc.invokeRegistry(ctx, reg, GenerateInput{
		Kind:     domain.MediaKindVideo,
		Provider: "social-card",
		Prompt:   "Zenit Reel via invokeRegistry",
		Params:   callerParams,
	}, cfg)
	if err != nil {
		t.Fatalf("invokeRegistry(social-card video): %v", err)
	}
	if vidOut.MIMEType != "video/mp4" || len(vidOut.Data) == 0 {
		t.Fatalf("unexpected invokeRegistry output: mime=%s len=%d", vidOut.MIMEType, len(vidOut.Data))
	}
	if _, mutated := callerParams["reelAudioMode"]; mutated {
		t.Fatal("expected invokeRegistry not to mutate caller's Params map")
	}
}
