package provider

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

// DefaultPiperVoiceID is the default German neural voice model for Piper TTS.
const DefaultPiperVoiceID = "de_DE-thorsten-high"

const (
	defaultPiperReleaseBaseURL = "https://github.com/rhasspy/piper/releases/download/2023.11.14-2"
	defaultPiperVoiceBaseURL   = "https://huggingface.co/rhasspy/piper-voices/resolve/main"

	piperBinaryFileAMD64   = "piper_linux_x86_64.tar.gz"
	piperBinarySizeAMD64   = int64(26460462)
	piperBinarySHA256AMD64 = "a50cb45f355b7af1f6d758c1b360717877ba0a398cc8cbe6d2a7a3a26e225992"
	piperBinaryFileARM64   = "piper_linux_aarch64.tar.gz"
	piperBinarySizeARM64   = int64(26004717)

	piperDownloadTimeout   = 10 * time.Minute
	maxBinaryTarballBytes  = int64(100 << 20)
	maxTarExtractBytes     = int64(250 << 20)
	maxTarEntries          = 4096
	maxVoiceModelBytes     = int64(250 << 20)
	maxVoiceConfigBytes    = int64(4 << 20)
	maxPiperRedirects      = 10
	maxSymlinkResolveDepth = 16
)

// PiperVoiceSpec describes a verified Piper neural voice model and its config.
type PiperVoiceSpec struct {
	ID             string
	Name           string
	Language       string
	Gender         string
	Quality        string
	Description    string
	ModelURL       string
	ModelSHA256    string
	ConfigURL      string
	ModelSizeBytes int64
}

// PiperVoiceCatalog lists all verified German Piper voices with pinned SHA-256 digests.
var PiperVoiceCatalog = []PiperVoiceSpec{
	{
		ID:             "de_DE-thorsten-high",
		Name:           "Thorsten — Studio-Qualität",
		Language:       "de",
		Gender:         "male",
		Quality:        "high",
		Description:    "Natürliche deutsche Sprecherstimme in höchster Studio-Qualität (Standard).",
		ModelURL:       "https://huggingface.co/rhasspy/piper-voices/resolve/main/de/de_DE/thorsten/high/de_DE-thorsten-high.onnx",
		ModelSHA256:    "9df1c43c61149ef9b39e618e2b861fbe41e1fcea9390b2dac62e8761573ea4f1",
		ConfigURL:      "https://huggingface.co/rhasspy/piper-voices/resolve/main/de/de_DE/thorsten/high/de_DE-thorsten-high.onnx.json",
		ModelSizeBytes: 113895201,
	},
	{
		ID:             "de_DE-thorsten-medium",
		Name:           "Thorsten — Schnell",
		Language:       "de",
		Gender:         "male",
		Quality:        "medium",
		Description:    "Ausgewogene deutsche Stimme mit schnellem Rendering und geringerem Speicherbedarf.",
		ModelURL:       "https://huggingface.co/rhasspy/piper-voices/resolve/main/de/de_DE/thorsten/medium/de_DE-thorsten-medium.onnx",
		ModelSHA256:    "fd270eb3d1ebf91d763f8a0f949b1b1bebdfefaea18c3aaf8577dd34536e064f",
		ConfigURL:      "https://huggingface.co/rhasspy/piper-voices/resolve/main/de/de_DE/thorsten/medium/de_DE-thorsten-medium.onnx.json",
		ModelSizeBytes: 63221984,
	},
	{
		ID:             "de_DE-thorsten_emotional-medium",
		Name:           "Thorsten — Dynamisch",
		Language:       "de",
		Gender:         "male",
		Quality:        "medium",
		Description:    "Ausdrucksstarke, dynamische deutsche Stimme für lebendige Social-Media-Hooks.",
		ModelURL:       "https://huggingface.co/rhasspy/piper-voices/resolve/main/de/de_DE/thorsten_emotional/medium/de_DE-thorsten_emotional-medium.onnx",
		ModelSHA256:    "ac8452dff937ed5f796618f1752f808c725af386962248ad1f15413a4ffb09fc",
		ConfigURL:      "https://huggingface.co/rhasspy/piper-voices/resolve/main/de/de_DE/thorsten_emotional/medium/de_DE-thorsten_emotional-medium.onnx.json",
		ModelSizeBytes: 76766131,
	},
	{
		ID:             "de_DE-kerstin-low",
		Name:           "Kerstin — Klar & kompakt",
		Language:       "de",
		Gender:         "female",
		Quality:        "low",
		Description:    "Klare weibliche deutsche Stimme mit kompakter Dateigröße und sehr schneller Synthese.",
		ModelURL:       "https://huggingface.co/rhasspy/piper-voices/resolve/main/de/de_DE/kerstin/low/de_DE-kerstin-low.onnx",
		ModelSHA256:    "d352a7641892cebf2903859af94e9ba81a141110215fe3943bcda7f7da401b7a",
		ConfigURL:      "https://huggingface.co/rhasspy/piper-voices/resolve/main/de/de_DE/kerstin/low/de_DE-kerstin-low.onnx.json",
		ModelSizeBytes: 63104526,
	},
}

// PiperVoiceStatus reports metadata and local install state for a Piper voice.
type PiperVoiceStatus struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Language    string `json:"language"`
	Gender      string `json:"gender"`
	Quality     string `json:"quality"`
	Description string `json:"description"`
	Installed   bool   `json:"installed"`
	SizeBytes   int64  `json:"sizeBytes"`
}

// PiperStatus reports overall local Piper binary and voice readiness.
type PiperStatus struct {
	Installed      bool               `json:"installed"`
	BinaryPath     string             `json:"binaryPath"`
	Arch           string             `json:"arch"`
	DefaultVoiceID string             `json:"defaultVoiceId"`
	Voices         []PiperVoiceStatus `json:"voices"`
	Installing     bool               `json:"installing"`
	Error          string             `json:"error,omitempty"`
}

// PiperManagerConfig configures a PiperManager instance.
// ReleaseBaseURL, VoiceBaseURL, and AllowInsecureHTTP are test-only overrides
// for httptest.Server unit tests; leave them empty/false in production.
type PiperManagerConfig struct {
	DataDir           string
	HTTPClient        *http.Client
	Logger            *slog.Logger
	ReleaseBaseURL    string
	VoiceBaseURL      string
	AllowInsecureHTTP bool
	Arch              string
}

type inflightInstall struct {
	done    chan struct{}
	err     error
	mu      sync.Mutex
	waiters int
	cancel  context.CancelFunc
}

// PiperManager manages local installation, SHA-256 verification, and lifecycle
// of the Piper TTS binary and German ONNX voice models under <dataDir>/tools/piper/.
type PiperManager struct {
	dataDir           string
	arch              string
	logger            *slog.Logger
	releaseBaseURL    string
	voiceBaseURL      string
	allowInsecureHTTP bool
	httpClient        *http.Client

	// catalog defaults to a copy of PiperVoiceCatalog (overridable in package tests).
	catalog []PiperVoiceSpec

	// synthSem caps concurrent Piper subprocess invocations to 1 to prevent OOM
	// alongside ffmpeg inside memory-constrained pods.
	synthSem chan struct{}

	// stateMu guards installing count and lastErr for lock-free Status reads.
	stateMu        sync.RWMutex
	activeInstalls int
	lastErr        string

	// flightMu deduplicates concurrent binary and voice installs (singleflight).
	flightMu sync.Mutex
	inflight map[string]*inflightInstall
}

// NewPiperManager creates a PiperManager rooted at <cfg.DataDir>/tools/piper/.
func NewPiperManager(cfg PiperManagerConfig) *PiperManager {
	dataDir := strings.TrimSpace(cfg.DataDir)
	if dataDir == "" {
		dataDir = "./data"
	}
	dataDir = filepath.Clean(dataDir)

	arch := normalizePiperArch(cfg.Arch)
	logger := cfg.Logger
	if logger == nil {
		logger = slog.Default()
	}

	catalog := make([]PiperVoiceSpec, len(PiperVoiceCatalog))
	copy(catalog, PiperVoiceCatalog)

	m := &PiperManager{
		dataDir:           dataDir,
		arch:              arch,
		logger:            logger,
		releaseBaseURL:    strings.TrimRight(strings.TrimSpace(cfg.ReleaseBaseURL), "/"),
		voiceBaseURL:      strings.TrimRight(strings.TrimSpace(cfg.VoiceBaseURL), "/"),
		allowInsecureHTTP: cfg.AllowInsecureHTTP,
		catalog:           catalog,
		synthSem:          make(chan struct{}, 1),
		inflight:          make(map[string]*inflightInstall),
	}
	m.httpClient = m.buildHTTPClient(cfg.HTTPClient)
	return m
}

func normalizePiperArch(raw string) string {
	a := strings.ToLower(strings.TrimSpace(raw))
	if a == "" {
		a = runtime.GOARCH
	}
	switch a {
	case "x86_64", "amd64":
		return "amd64"
	case "aarch64", "arm64":
		return "arm64"
	default:
		return a
	}
}

func (m *PiperManager) rootDir() string {
	return filepath.Join(m.dataDir, "tools", "piper")
}

func (m *PiperManager) piperDir() string {
	return filepath.Join(m.rootDir(), "piper")
}

func (m *PiperManager) espeakDataDir() string {
	return filepath.Join(m.piperDir(), "espeak-ng-data")
}

func (m *PiperManager) voicesDir() string {
	return filepath.Join(m.rootDir(), "voices")
}

// BinaryPath returns the expected path to the installed piper executable.
func (m *PiperManager) BinaryPath() string {
	return filepath.Join(m.piperDir(), "piper")
}

// ResolveVoice looks up a voice specification in the catalog by ID.
func (m *PiperManager) ResolveVoice(voiceID string) (PiperVoiceSpec, bool) {
	id := strings.TrimSpace(voiceID)
	if id == "" {
		return PiperVoiceSpec{}, false
	}
	for _, spec := range m.catalog {
		if spec.ID == id {
			return spec, true
		}
	}
	return PiperVoiceSpec{}, false
}

// VoicePaths returns the local .onnx model and .onnx.json config paths for voiceID.
// Invalid or path-traversal voice IDs return empty paths.
func (m *PiperManager) VoicePaths(voiceID string) (modelPath, configPath string) {
	id := strings.TrimSpace(voiceID)
	if !isSafeVoiceID(id) {
		return "", ""
	}
	dir := m.voicesDir()
	return filepath.Join(dir, id+".onnx"), filepath.Join(dir, id+".onnx.json")
}

func isSafeVoiceID(id string) bool {
	if id == "" || id == "." || id == ".." {
		return false
	}
	if strings.ContainsAny(id, "/\\\x00") || strings.Contains(id, "..") {
		return false
	}
	return true
}

func (m *PiperManager) binaryInstalled() bool {
	info, err := os.Stat(m.BinaryPath())
	if err != nil || info.IsDir() || info.Size() == 0 {
		return false
	}
	return info.Mode()&0o111 != 0
}

func (m *PiperManager) voiceInstalled(voiceID string) bool {
	modelPath, configPath := m.VoicePaths(voiceID)
	if modelPath == "" || configPath == "" {
		return false
	}
	mi, err := os.Stat(modelPath)
	if err != nil || mi.IsDir() || mi.Size() == 0 {
		return false
	}
	ci, err := os.Stat(configPath)
	if err != nil || ci.IsDir() || ci.Size() == 0 {
		return false
	}
	return true
}

// InstalledVoices returns a map of catalog voice IDs to their local install state.
func (m *PiperManager) InstalledVoices() map[string]bool {
	out := make(map[string]bool, len(m.catalog))
	for _, spec := range m.catalog {
		out[spec.ID] = m.voiceInstalled(spec.ID)
	}
	return out
}

// Status reports current binary, voice, and installation status without blocking
// on an in-progress install.
func (m *PiperManager) Status(ctx context.Context) PiperStatus {
	_ = ctx
	installedMap := m.InstalledVoices()
	voices := make([]PiperVoiceStatus, 0, len(m.catalog))
	for _, spec := range m.catalog {
		inst := installedMap[spec.ID]
		sizeBytes := spec.ModelSizeBytes
		if inst {
			if mp, _ := m.VoicePaths(spec.ID); mp != "" {
				if info, err := os.Stat(mp); err == nil && info.Size() > 0 {
					sizeBytes = info.Size()
				}
			}
		}
		voices = append(voices, PiperVoiceStatus{
			ID:          spec.ID,
			Name:        spec.Name,
			Language:    spec.Language,
			Gender:      spec.Gender,
			Quality:     spec.Quality,
			Description: spec.Description,
			Installed:   inst,
			SizeBytes:   sizeBytes,
		})
	}

	m.stateMu.RLock()
	installing := m.activeInstalls > 0
	lastErr := m.lastErr
	m.stateMu.RUnlock()

	return PiperStatus{
		Installed:      m.binaryInstalled(),
		BinaryPath:     m.BinaryPath(),
		Arch:           m.arch,
		DefaultVoiceID: DefaultPiperVoiceID,
		Voices:         voices,
		Installing:     installing,
		Error:          lastErr,
	}
}

// Install ensures the Piper binary and requested voice (defaulting to
// DefaultPiperVoiceID when empty) are installed locally. Concurrent callers
// share in-flight downloads safely via singleflight deduplication.
func (m *PiperManager) Install(ctx context.Context, voiceID string) (PiperStatus, error) {
	if err := ctx.Err(); err != nil {
		return m.Status(ctx), err
	}
	id := strings.TrimSpace(voiceID)
	if id == "" {
		id = DefaultPiperVoiceID
	}
	spec, ok := m.ResolveVoice(id)
	if !ok {
		err := fmt.Errorf("%w: unknown piper voice %q", ErrInvalidResponse, id)
		return m.Status(ctx), err
	}

	m.beginInstall()
	ended := false
	finishInstall := func() {
		if !ended {
			ended = true
			m.endInstall()
		}
	}
	defer finishInstall()

	if !m.binaryInstalled() {
		if err := m.runSingleflight(ctx, "__binary__", func(callCtx context.Context) error {
			if m.binaryInstalled() {
				return nil
			}
			return m.installBinary(callCtx)
		}); err != nil {
			m.setLastError(err.Error())
			finishInstall()
			return m.Status(ctx), err
		}
	}

	if !m.voiceInstalled(spec.ID) {
		if err := m.runSingleflight(ctx, "voice:"+spec.ID, func(callCtx context.Context) error {
			if m.voiceInstalled(spec.ID) {
				return nil
			}
			return m.installVoice(callCtx, spec)
		}); err != nil {
			m.setLastError(err.Error())
			finishInstall()
			return m.Status(ctx), err
		}
	}

	m.setLastError("")
	finishInstall()
	return m.Status(ctx), nil
}

// EnsureInstalled returns paths to the Piper binary and voice model, installing
// any missing components on demand.
func (m *PiperManager) EnsureInstalled(ctx context.Context, voiceID string) (binaryPath, modelPath string, err error) {
	if err := ctx.Err(); err != nil {
		return "", "", err
	}
	id := strings.TrimSpace(voiceID)
	if id == "" {
		id = DefaultPiperVoiceID
	}
	spec, ok := m.ResolveVoice(id)
	if !ok {
		return "", "", fmt.Errorf("%w: unknown piper voice %q", ErrInvalidResponse, id)
	}

	if !m.binaryInstalled() || !m.voiceInstalled(spec.ID) {
		if _, err := m.Install(ctx, spec.ID); err != nil {
			return "", "", err
		}
	}

	mp, _ := m.VoicePaths(spec.ID)
	return m.BinaryPath(), mp, nil
}

func (m *PiperManager) beginInstall() {
	m.stateMu.Lock()
	m.activeInstalls++
	m.stateMu.Unlock()
}

func (m *PiperManager) endInstall() {
	m.stateMu.Lock()
	if m.activeInstalls > 0 {
		m.activeInstalls--
	}
	m.stateMu.Unlock()
}

func (m *PiperManager) setLastError(msg string) {
	m.stateMu.Lock()
	m.lastErr = msg
	m.stateMu.Unlock()
}

func (m *PiperManager) runSingleflight(ctx context.Context, key string, fn func(context.Context) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}

	m.flightMu.Lock()
	call, exists := m.inflight[key]
	if exists {
		call.mu.Lock()
		call.waiters++
		call.mu.Unlock()
		m.flightMu.Unlock()
	} else {
		callCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), piperDownloadTimeout)
		call = &inflightInstall{
			done:    make(chan struct{}),
			waiters: 1,
			cancel:  cancel,
		}
		m.inflight[key] = call
		m.flightMu.Unlock()

		go func() {
			defer func() {
				cancel()
				m.flightMu.Lock()
				delete(m.inflight, key)
				m.flightMu.Unlock()
				close(call.done)
			}()
			call.err = fn(callCtx)
		}()
	}

	select {
	case <-call.done:
		return call.err
	case <-ctx.Done():
		call.mu.Lock()
		call.waiters--
		shouldCancel := call.waiters <= 0
		call.mu.Unlock()
		if shouldCancel {
			call.cancel()
		}
		return ctx.Err()
	}
}

func (m *PiperManager) releaseBinarySpec() (rawURL string, expectedSize int64, expectedSHA string, enforceExact bool, err error) {
	var fileName string
	switch m.arch {
	case "amd64":
		fileName = piperBinaryFileAMD64
		expectedSize = piperBinarySizeAMD64
		expectedSHA = piperBinarySHA256AMD64
	case "arm64":
		fileName = piperBinaryFileARM64
		expectedSize = piperBinarySizeARM64
	default:
		return "", 0, "", false, fmt.Errorf("%w: unsupported piper architecture %q (supported: amd64, arm64)", ErrNotSupported, m.arch)
	}

	if m.releaseBaseURL != "" {
		return m.releaseBaseURL + "/" + fileName, 0, "", false, nil
	}
	return defaultPiperReleaseBaseURL + "/" + fileName, expectedSize, expectedSHA, true, nil
}

func (m *PiperManager) resolveVoiceURL(origURL string) string {
	if m.voiceBaseURL == "" {
		return origURL
	}
	if strings.HasPrefix(origURL, defaultPiperVoiceBaseURL) {
		return m.voiceBaseURL + strings.TrimPrefix(origURL, defaultPiperVoiceBaseURL)
	}
	return m.voiceBaseURL + "/" + path.Base(origURL)
}

func (m *PiperManager) installBinary(ctx context.Context) error {
	rawURL, expectedSize, expectedSHA, enforceExactSize, err := m.releaseBinarySpec()
	if err != nil {
		return err
	}
	if err := m.validateDownloadURL(rawURL); err != nil {
		return err
	}

	root := m.rootDir()
	if err := os.MkdirAll(root, 0o755); err != nil {
		return fmt.Errorf("create piper root dir: %w", err)
	}
	// Stage strictly inside <dataDir>/tools/piper/.tmp-* (same mount as destination; avoids EXDEV).
	stageDir, err := os.MkdirTemp(root, ".tmp-bin-*")
	if err != nil {
		return fmt.Errorf("create piper staging dir: %w", err)
	}
	defer func() { _ = os.RemoveAll(stageDir) }()

	tarPath := filepath.Join(stageDir, "piper.tar.gz")
	m.logger.Info("downloading piper binary archive",
		"component", "piper",
		"arch", m.arch,
		"url", rawURL,
	)

	n, gotSHA, err := m.downloadToFile(ctx, rawURL, tarPath, maxBinaryTarballBytes, expectedSize, enforceExactSize, expectedSHA != "")
	if err != nil {
		return fmt.Errorf("download piper binary: %w", err)
	}
	if n == 0 {
		return fmt.Errorf("%w: downloaded piper archive is empty", ErrInvalidResponse)
	}
	if enforceExactSize && n != expectedSize {
		return fmt.Errorf("%w: piper archive size mismatch (got %d bytes, want %d)", ErrInvalidResponse, n, expectedSize)
	}
	if expectedSHA != "" && subtle.ConstantTimeCompare([]byte(gotSHA), []byte(expectedSHA)) != 1 {
		return fmt.Errorf("%w: piper archive SHA-256 mismatch (got %s, want %s)", ErrInvalidResponse, gotSHA, expectedSHA)
	}

	extractDir := filepath.Join(stageDir, "extract")
	if err := os.MkdirAll(extractDir, 0o755); err != nil {
		return fmt.Errorf("create piper extract dir: %w", err)
	}
	if err := safeExtractTarGz(tarPath, extractDir); err != nil {
		return fmt.Errorf("extract piper archive: %w", err)
	}

	var srcPiperDir string
	nestedDir := filepath.Join(extractDir, "piper")
	nestedBin := filepath.Join(nestedDir, "piper")
	if info, statErr := os.Lstat(nestedBin); statErr == nil && info.Mode().IsRegular() {
		srcPiperDir = nestedDir
	} else if info, statErr := os.Lstat(nestedDir); statErr == nil && info.Mode().IsRegular() {
		// Flat archive layout containing piper binary directly at archive root.
		srcPiperDir = extractDir
	} else {
		return fmt.Errorf("%w: piper archive missing piper binary", ErrInvalidResponse)
	}

	binFile := filepath.Join(srcPiperDir, "piper")
	if err := os.Chmod(binFile, 0o755); err != nil {
		return fmt.Errorf("chmod piper binary: %w", err)
	}

	dstPiperDir := m.piperDir()
	var backupDir string
	if _, statErr := os.Lstat(dstPiperDir); statErr == nil {
		backupDir = filepath.Join(stageDir, "prev-piper")
		if err := os.Rename(dstPiperDir, backupDir); err != nil {
			return fmt.Errorf("move previous piper dir: %w", err)
		}
	}
	if err := os.Rename(srcPiperDir, dstPiperDir); err != nil {
		if backupDir != "" {
			_ = os.Rename(backupDir, dstPiperDir)
		}
		return fmt.Errorf("install piper dir: %w", err)
	}

	m.logger.Info("installed piper binary",
		"component", "piper",
		"arch", m.arch,
		"binaryPath", m.BinaryPath(),
	)
	return nil
}

func (m *PiperManager) installVoice(ctx context.Context, spec PiperVoiceSpec) error {
	expectedSHA := strings.ToLower(strings.TrimSpace(spec.ModelSHA256))
	if len(expectedSHA) != 64 {
		return fmt.Errorf("%w: piper voice %q missing valid SHA-256 digest", ErrInvalidResponse, spec.ID)
	}

	modelURL := m.resolveVoiceURL(spec.ModelURL)
	configURL := m.resolveVoiceURL(spec.ConfigURL)
	if err := m.validateDownloadURL(modelURL); err != nil {
		return err
	}
	if err := m.validateDownloadURL(configURL); err != nil {
		return err
	}

	modelDest, configDest := m.VoicePaths(spec.ID)
	if modelDest == "" || configDest == "" {
		return fmt.Errorf("%w: invalid piper voice id %q", ErrInvalidResponse, spec.ID)
	}

	root := m.rootDir()
	if err := os.MkdirAll(m.voicesDir(), 0o755); err != nil {
		return fmt.Errorf("create piper voices dir: %w", err)
	}
	// Stage inside <dataDir>/tools/piper/.tmp-* (same mount as voices/).
	stageDir, err := os.MkdirTemp(root, ".tmp-voice-*")
	if err != nil {
		return fmt.Errorf("create piper voice staging dir: %w", err)
	}
	defer func() { _ = os.RemoveAll(stageDir) }()

	stagedModel := filepath.Join(stageDir, spec.ID+".onnx")
	stagedConfig := filepath.Join(stageDir, spec.ID+".onnx.json")

	m.logger.Info("downloading piper voice model",
		"component", "piper",
		"voice", spec.ID,
		"url", modelURL,
	)

	modelBytes, gotSHA, err := m.downloadToFile(ctx, modelURL, stagedModel, maxVoiceModelBytes, 0, false, true)
	if err != nil {
		return fmt.Errorf("download piper voice %q model: %w", spec.ID, err)
	}
	if modelBytes == 0 {
		return fmt.Errorf("%w: piper voice %q model is empty", ErrInvalidResponse, spec.ID)
	}
	if subtle.ConstantTimeCompare([]byte(gotSHA), []byte(expectedSHA)) != 1 {
		return fmt.Errorf("%w: piper voice %q SHA-256 mismatch (got %s, want %s)", ErrInvalidResponse, spec.ID, gotSHA, expectedSHA)
	}

	cfgBytes, _, err := m.downloadToFile(ctx, configURL, stagedConfig, maxVoiceConfigBytes, 0, false, false)
	if err != nil {
		return fmt.Errorf("download piper voice %q config: %w", spec.ID, err)
	}
	if cfgBytes == 0 {
		return fmt.Errorf("%w: piper voice %q config is empty", ErrInvalidResponse, spec.ID)
	}
	rawCfg, err := os.ReadFile(stagedConfig)
	if err != nil {
		return fmt.Errorf("read staged piper voice config: %w", err)
	}
	if !json.Valid(rawCfg) {
		return fmt.Errorf("%w: piper voice %q config is not valid JSON", ErrInvalidResponse, spec.ID)
	}

	if err := os.Rename(stagedConfig, configDest); err != nil {
		return fmt.Errorf("install piper voice config: %w", err)
	}
	if err := os.Rename(stagedModel, modelDest); err != nil {
		_ = os.Remove(configDest)
		return fmt.Errorf("install piper voice model: %w", err)
	}

	m.logger.Info("installed piper voice",
		"component", "piper",
		"voice", spec.ID,
		"bytes", modelBytes,
	)
	return nil
}

func (m *PiperManager) buildHTTPClient(override *http.Client) *http.Client {
	allowPrivate := m.allowInsecureHTTP
	base := newGuardedClient(piperDownloadTimeout, allowPrivate, override)
	cp := *base
	if cp.Timeout <= 0 {
		cp.Timeout = piperDownloadTimeout
	}
	prevRedirect := cp.CheckRedirect
	cp.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= maxPiperRedirects {
			return fmt.Errorf("stopped after %d redirects", maxPiperRedirects)
		}
		if req.URL == nil {
			return fmt.Errorf("%w: redirect missing URL", ErrInvalidResponse)
		}
		if err := m.validateDownloadURL(req.URL.String()); err != nil {
			return err
		}
		for _, h := range defaultSensitiveHeaders {
			req.Header.Del(h)
		}
		if prevRedirect != nil {
			return prevRedirect(req, via)
		}
		return nil
	}
	return &cp
}

func (m *PiperManager) customAllowedHosts() []string {
	var hosts []string
	for _, raw := range []string{m.releaseBaseURL, m.voiceBaseURL} {
		if raw == "" {
			continue
		}
		if u, err := url.Parse(raw); err == nil && u.Hostname() != "" {
			hosts = append(hosts, strings.ToLower(u.Hostname()))
		}
	}
	return hosts
}

func (m *PiperManager) validateDownloadURL(rawURL string) error {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u.Host == "" || u.User != nil {
		return fmt.Errorf("%w: invalid piper download URL", ErrInvalidResponse)
	}
	scheme := strings.ToLower(u.Scheme)
	if m.allowInsecureHTTP {
		if scheme != "http" && scheme != "https" {
			return fmt.Errorf("%w: unsupported piper download scheme %q", ErrInvalidResponse, u.Scheme)
		}
	} else if scheme != "https" {
		return fmt.Errorf("%w: piper download URL must use https", ErrInvalidResponse)
	}

	host := strings.ToLower(u.Hostname())
	for _, custom := range m.customAllowedHosts() {
		if host == custom {
			return nil
		}
	}
	if !isAllowedPiperHost(host) {
		return fmt.Errorf("%w: piper download host %q is not allowlisted", ErrInvalidResponse, host)
	}
	return nil
}

func isAllowedPiperHost(host string) bool {
	h := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(host), "."))
	if h == "" {
		return false
	}
	switch h {
	case "github.com",
		"objects.githubusercontent.com",
		"release-assets.githubusercontent.com",
		"huggingface.co":
		return true
	}
	if strings.HasSuffix(h, ".huggingface.co") && len(h) > len(".huggingface.co") {
		return true
	}
	if strings.HasPrefix(h, "cdn-lfs") && strings.HasSuffix(h, ".hf.co") {
		mid := strings.TrimSuffix(strings.TrimPrefix(h, "cdn-lfs"), ".hf.co")
		if !strings.Contains(mid, ".") {
			return true
		}
	}
	if strings.HasSuffix(h, ".xethub.hf.co") && len(h) > len(".xethub.hf.co") {
		return true
	}
	return false
}

func (m *PiperManager) downloadToFile(
	ctx context.Context,
	rawURL string,
	destPath string,
	maxBytes int64,
	expectedSize int64,
	enforceExactSize bool,
	computeSHA bool,
) (written int64, shaHex string, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return 0, "", err
	}
	req.Header.Set("User-Agent", userAgent)

	resp, err := doWithRetry(ctx, m.httpClient, req, true)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return 0, "", ctxErr
		}
		return 0, "", err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		errBody, _ := readCapped(resp.Body, 2048)
		return 0, "", newProviderError("piper", resp.StatusCode, fmt.Sprintf("download returned HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(errBody))), ErrInvalidResponse)
	}
	if resp.ContentLength > maxBytes {
		return 0, "", fmt.Errorf("%w: download Content-Length %d exceeds limit %d", ErrMediaTooLarge, resp.ContentLength, maxBytes)
	}
	if enforceExactSize && resp.ContentLength > 0 && resp.ContentLength != expectedSize {
		return 0, "", fmt.Errorf("%w: download Content-Length %d does not match expected %d", ErrInvalidResponse, resp.ContentLength, expectedSize)
	}

	f, err := os.OpenFile(destPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return 0, "", err
	}
	defer func() {
		if f != nil {
			_ = f.Close()
		}
	}()

	var w io.Writer = f
	var hasher io.Writer
	h := sha256.New()
	if computeSHA {
		hasher = h
		w = io.MultiWriter(f, hasher)
	}

	n, copyErr := io.Copy(w, io.LimitReader(resp.Body, maxBytes+1))
	if copyErr != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return 0, "", ctxErr
		}
		return 0, "", copyErr
	}
	if n > maxBytes {
		return 0, "", fmt.Errorf("%w: download exceeded %d bytes", ErrMediaTooLarge, maxBytes)
	}
	if err := f.Sync(); err != nil {
		return 0, "", err
	}
	if err := f.Close(); err != nil {
		f = nil
		return 0, "", err
	}
	f = nil

	if computeSHA {
		shaHex = hex.EncodeToString(h.Sum(nil))
	}
	return n, shaHex, nil
}

// safeExtractTarGz extracts a gzip-compressed tar archive into destRoot while
// rejecting path traversal, absolute paths, escaping symlinks/hardlinks, special
// device/FIFO entries, excessive file counts, and excessive uncompressed bytes.
func safeExtractTarGz(tarGzPath, destRoot string) error {
	f, err := os.Open(tarGzPath)
	if err != nil {
		return err
	}
	defer f.Close()

	gz, err := gzip.NewReader(f)
	if err != nil {
		return fmt.Errorf("%w: invalid gzip archive: %v", ErrInvalidResponse, err)
	}
	defer gz.Close()

	cleanRoot := filepath.Clean(destRoot)
	tr := tar.NewReader(gz)

	var totalBytes int64
	var entryCount int

	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fmt.Errorf("%w: corrupt tar entry: %v", ErrInvalidResponse, err)
		}

		entryCount++
		if entryCount > maxTarEntries {
			return fmt.Errorf("%w: tar archive exceeds max entry count (%d)", ErrInvalidResponse, maxTarEntries)
		}

		// Ignore PAX global headers.
		if hdr.Typeflag == tar.TypeXGlobalHeader || hdr.Typeflag == tar.TypeXHeader {
			continue
		}

		relPath, skip, err := sanitizeTarPath(hdr.Name)
		if err != nil {
			return err
		}
		if skip {
			continue
		}

		destPath := filepath.Join(cleanRoot, filepath.FromSlash(relPath))
		if !isWithinDir(cleanRoot, destPath) {
			return fmt.Errorf("%w: tar entry escapes root: %q", ErrInvalidResponse, hdr.Name)
		}
		if err := ensureNoSymlinkInParents(cleanRoot, filepath.Dir(destPath)); err != nil {
			return err
		}

		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(destPath, 0o755); err != nil {
				return err
			}

		case tar.TypeReg:
			if hdr.Size < 0 || hdr.Size > maxTarExtractBytes {
				return fmt.Errorf("%w: tar file %q size %d exceeds limit", ErrInvalidResponse, hdr.Name, hdr.Size)
			}
			if err := os.MkdirAll(filepath.Dir(destPath), 0o755); err != nil {
				return err
			}
			if info, statErr := os.Lstat(destPath); statErr == nil && info.Mode()&os.ModeSymlink != 0 {
				return fmt.Errorf("%w: tar file overwrites symlink %q", ErrInvalidResponse, hdr.Name)
			}

			perm := fs.FileMode(0o644)
			if hdr.Mode&0o111 != 0 {
				perm = 0o755
			}
			outFile, err := os.OpenFile(destPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, perm)
			if err != nil {
				return err
			}
			remaining := maxTarExtractBytes - totalBytes
			n, copyErr := io.Copy(outFile, io.LimitReader(tr, remaining+1))
			closeErr := outFile.Close()
			if copyErr != nil {
				return copyErr
			}
			if closeErr != nil {
				return closeErr
			}
			totalBytes += n
			if totalBytes > maxTarExtractBytes {
				return fmt.Errorf("%w: tar extraction exceeded %d bytes", ErrMediaTooLarge, maxTarExtractBytes)
			}

		case tar.TypeSymlink:
			if err := validateTarSymlink(cleanRoot, destPath, hdr.Linkname); err != nil {
				return err
			}
			if err := os.MkdirAll(filepath.Dir(destPath), 0o755); err != nil {
				return err
			}
			_ = os.Remove(destPath)
			if err := os.Symlink(hdr.Linkname, destPath); err != nil {
				return err
			}

		case tar.TypeLink:
			targetRel, skipTarget, err := sanitizeTarPath(hdr.Linkname)
			if err != nil || skipTarget {
				return fmt.Errorf("%w: invalid tar hardlink target %q", ErrInvalidResponse, hdr.Linkname)
			}
			targetPath := filepath.Join(cleanRoot, filepath.FromSlash(targetRel))
			if !isWithinDir(cleanRoot, targetPath) {
				return fmt.Errorf("%w: tar hardlink escapes root: %q", ErrInvalidResponse, hdr.Linkname)
			}
			info, statErr := os.Lstat(targetPath)
			if statErr != nil || !info.Mode().IsRegular() {
				return fmt.Errorf("%w: tar hardlink target must be an existing regular file: %q", ErrInvalidResponse, hdr.Linkname)
			}
			if err := os.MkdirAll(filepath.Dir(destPath), 0o755); err != nil {
				return err
			}
			_ = os.Remove(destPath)
			if err := os.Link(targetPath, destPath); err != nil {
				return err
			}

		default:
			return fmt.Errorf("%w: unsupported tar entry type %q for %q", ErrInvalidResponse, hdr.Typeflag, hdr.Name)
		}
	}

	// Post-extraction verification: ensure no symlink chain escapes cleanRoot.
	return verifyExtractedSymlinks(cleanRoot)
}

func sanitizeTarPath(raw string) (clean string, skip bool, err error) {
	if raw == "" || strings.ContainsRune(raw, 0) {
		return "", false, fmt.Errorf("%w: invalid empty or NUL tar path", ErrInvalidResponse)
	}
	if strings.HasPrefix(raw, "/") || strings.Contains(raw, "\\") || filepath.IsAbs(raw) {
		return "", false, fmt.Errorf("%w: tar entry uses absolute or invalid path: %q", ErrInvalidResponse, raw)
	}
	cleaned := path.Clean(raw)
	if cleaned == "." {
		return "", true, nil
	}
	if cleaned == ".." || strings.HasPrefix(cleaned, "../") || strings.HasPrefix(cleaned, "/") {
		return "", false, fmt.Errorf("%w: tar entry traverses outside root: %q", ErrInvalidResponse, raw)
	}
	for _, seg := range strings.Split(cleaned, "/") {
		if seg == ".." {
			return "", false, fmt.Errorf("%w: tar entry contains traversal segment: %q", ErrInvalidResponse, raw)
		}
	}
	return cleaned, false, nil
}

func isWithinDir(root, candidate string) bool {
	rel, err := filepath.Rel(filepath.Clean(root), filepath.Clean(candidate))
	if err != nil {
		return false
	}
	if rel == "." {
		return false
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return false
	}
	return true
}

func ensureNoSymlinkInParents(root, dir string) error {
	cleanRoot := filepath.Clean(root)
	cleanDir := filepath.Clean(dir)
	if cleanDir == cleanRoot {
		return nil
	}
	rel, err := filepath.Rel(cleanRoot, cleanDir)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return fmt.Errorf("%w: path escapes extraction root", ErrInvalidResponse)
	}
	cur := cleanRoot
	for _, part := range strings.Split(rel, string(filepath.Separator)) {
		if part == "" || part == "." {
			continue
		}
		cur = filepath.Join(cur, part)
		info, statErr := os.Lstat(cur)
		if errors.Is(statErr, os.ErrNotExist) {
			return nil
		}
		if statErr != nil {
			return statErr
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("%w: tar extraction encountered symlink parent %q", ErrInvalidResponse, cur)
		}
	}
	return nil
}

func validateTarSymlink(root, linkPath, target string) error {
	if target == "" || strings.ContainsRune(target, 0) {
		return fmt.Errorf("%w: empty or NUL symlink target", ErrInvalidResponse)
	}
	if strings.HasPrefix(target, "/") || strings.Contains(target, "\\") || filepath.IsAbs(target) {
		return fmt.Errorf("%w: symlink target must be relative: %q", ErrInvalidResponse, target)
	}
	resolved := filepath.Clean(filepath.Join(filepath.Dir(linkPath), filepath.FromSlash(target)))
	if !isWithinDir(root, resolved) {
		return fmt.Errorf("%w: symlink escapes extraction root: %q -> %q", ErrInvalidResponse, linkPath, target)
	}
	return nil
}

func verifyExtractedSymlinks(root string) error {
	cleanRoot := filepath.Clean(root)
	return filepath.WalkDir(cleanRoot, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.Type()&os.ModeSymlink == 0 {
			return nil
		}
		cur := p
		for depth := 0; depth < maxSymlinkResolveDepth; depth++ {
			target, err := os.Readlink(cur)
			if err != nil {
				return err
			}
			if err := validateTarSymlink(cleanRoot, cur, target); err != nil {
				return err
			}
			next := filepath.Clean(filepath.Join(filepath.Dir(cur), filepath.FromSlash(target)))
			info, err := os.Lstat(next)
			if errors.Is(err, os.ErrNotExist) {
				// Dangling relative symlink still verified to resolve strictly within root.
				return nil
			}
			if err != nil {
				return err
			}
			if info.Mode()&os.ModeSymlink == 0 {
				return nil
			}
			cur = next
		}
		return fmt.Errorf("%w: symlink chain too deep at %q", ErrInvalidResponse, p)
	})
}
