package media

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
)

// DefaultMaxAssetBytes is the default maximum size for a single stored asset (50 MiB).
const DefaultMaxAssetBytes int64 = 50 << 20

var assetIDPattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,63}$`)

var allowedMimeExtensions = map[string]string{
	"image/png":       ".png",
	"image/jpeg":      ".jpg",
	"image/webp":      ".webp",
	"image/gif":       ".gif",
	"video/mp4":       ".mp4",
	"video/webm":      ".webm",
	"video/quicktime": ".mov",
	"audio/mpeg":      ".mp3",
	"audio/mp3":       ".mp3",
	"audio/wav":       ".wav",
	"audio/x-wav":     ".wav",
	"audio/ogg":       ".ogg",
	"audio/webm":      ".weba",
	"audio/mp4":       ".m4a",
	"audio/aac":       ".aac",
	"audio/flac":      ".flac",
}

// SaveAssetInput holds the data and metadata required to store an asset.
type SaveAssetInput struct {
	ID         string
	ProviderID string
	Kind       Capability
	MimeType   string
	Data       io.Reader
}

// AssetStore persists generated media assets.
type AssetStore interface {
	Save(ctx context.Context, in SaveAssetInput) (Asset, error)
	Get(ctx context.Context, id string) (Asset, error)
	Open(ctx context.Context, id string) (io.ReadCloser, Asset, error)
	Delete(ctx context.Context, id string) error
	List(ctx context.Context) ([]Asset, error)
}

// LocalAssetStoreOptions configures a LocalAssetStore.
type LocalAssetStoreOptions struct {
	Dir           string
	MaxAssetBytes int64
	Now           func() time.Time
}

// LocalAssetStore safely persists generated assets and metadata sidecars under
// a single root directory with path-traversal protection, size limits and
// MIME/extension validation.
type LocalAssetStore struct {
	dir      string
	maxBytes int64
	now      func() time.Time
	mu       sync.RWMutex
}

// NewLocalAssetStore initializes a LocalAssetStore rooted at opts.Dir.
func NewLocalAssetStore(opts LocalAssetStoreOptions) (*LocalAssetStore, error) {
	dir := strings.TrimSpace(opts.Dir)
	if dir == "" {
		return nil, errors.New("media: Speicherverzeichnis darf nicht leer sein")
	}
	absDir, err := filepath.Abs(filepath.Clean(dir))
	if err != nil {
		return nil, fmt.Errorf("media: Speicherverzeichnis ungültig: %w", err)
	}
	if err := os.MkdirAll(absDir, 0o750); err != nil {
		return nil, fmt.Errorf("media: Speicherverzeichnis erstellen: %w", err)
	}
	maxBytes := opts.MaxAssetBytes
	if maxBytes <= 0 {
		maxBytes = DefaultMaxAssetBytes
	}
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	return &LocalAssetStore{
		dir:      absDir,
		maxBytes: maxBytes,
		now:      now,
	}, nil
}

// Dir returns the resolved root storage directory.
func (s *LocalAssetStore) Dir() string { return s.dir }

// MaxAssetBytes returns the configured byte limit per asset.
func (s *LocalAssetStore) MaxAssetBytes() int64 { return s.maxBytes }

// Save validates the asset input, enforces MaxAssetBytes and MIME allowlist,
// writes the binary and metadata sidecar atomically, and returns the Asset.
func (s *LocalAssetStore) Save(ctx context.Context, in SaveAssetInput) (Asset, error) {
	if err := ctx.Err(); err != nil {
		return Asset{}, err
	}
	if in.Data == nil {
		return Asset{}, errors.New("media: Asset-Daten fehlen")
	}
	id := strings.TrimSpace(in.ID)
	if id == "" {
		id = uuid.NewString()
	}
	if err := validateAssetID(id); err != nil {
		return Asset{}, err
	}

	// Read a small header for MIME sniffing if needed.
	head := make([]byte, 512)
	n, err := io.ReadFull(in.Data, head)
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return Asset{}, fmt.Errorf("media: Asset lesen: %w", err)
	}
	head = head[:n]

	mimeType := normalizeMimeType(in.MimeType)
	if mimeType == "" {
		mimeType = normalizeMimeType(http.DetectContentType(head))
	}
	ext, ok := allowedMimeExtensions[mimeType]
	if !ok {
		return Asset{}, fmt.Errorf("%w: %q", ErrUnsupportedMimeType, mimeType)
	}

	kind := in.Kind
	if !ValidCapability(kind) {
		kind = inferCapabilityFromMime(mimeType)
	}

	dataPath, err := s.safePath(id + ext)
	if err != nil {
		return Asset{}, err
	}
	metaPath, err := s.safePath(id + ".meta.json")
	if err != nil {
		return Asset{}, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	tmpFile, err := os.CreateTemp(s.dir, ".asset-tmp-*")
	if err != nil {
		return Asset{}, fmt.Errorf("media: temporäre Datei anlegen: %w", err)
	}
	tmpPath := tmpFile.Name()
	cleanupTmp := func() {
		_ = tmpFile.Close()
		_ = os.Remove(tmpPath)
	}

	reader := io.MultiReader(bytes.NewReader(head), in.Data)
	written, copyErr := io.Copy(tmpFile, io.LimitReader(reader, s.maxBytes+1))
	if copyErr != nil {
		cleanupTmp()
		return Asset{}, fmt.Errorf("media: Asset schreiben: %w", copyErr)
	}
	if written > s.maxBytes {
		cleanupTmp()
		return Asset{}, fmt.Errorf("%w (Limit: %d Bytes)", ErrAssetTooLarge, s.maxBytes)
	}
	if err := tmpFile.Chmod(0o640); err != nil {
		cleanupTmp()
		return Asset{}, fmt.Errorf("media: Dateirechte setzen: %w", err)
	}
	if err := tmpFile.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return Asset{}, fmt.Errorf("media: Asset schließen: %w", err)
	}
	if err := os.Rename(tmpPath, dataPath); err != nil {
		_ = os.Remove(tmpPath)
		return Asset{}, fmt.Errorf("media: Asset speichern: %w", err)
	}

	asset := Asset{
		ID:         id,
		ProviderID: in.ProviderID,
		Kind:       kind,
		MimeType:   mimeType,
		SizeBytes:  written,
		Path:       filepath.Base(dataPath),
		CreatedAt:  s.now().UTC(),
	}
	metaBytes, err := json.Marshal(asset)
	if err != nil {
		_ = os.Remove(dataPath)
		return Asset{}, err
	}
	if err := writeFileAtomic(s.dir, metaPath, metaBytes); err != nil {
		_ = os.Remove(dataPath)
		return Asset{}, fmt.Errorf("media: Metadaten speichern: %w", err)
	}
	return asset, nil
}

// Get returns the metadata of the stored asset with id.
func (s *LocalAssetStore) Get(ctx context.Context, id string) (Asset, error) {
	if err := ctx.Err(); err != nil {
		return Asset{}, err
	}
	if err := validateAssetID(id); err != nil {
		return Asset{}, err
	}
	metaPath, err := s.safePath(id + ".meta.json")
	if err != nil {
		return Asset{}, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return readAssetMeta(metaPath)
}

// Open opens the binary contents of the stored asset with id.
func (s *LocalAssetStore) Open(ctx context.Context, id string) (io.ReadCloser, Asset, error) {
	if err := ctx.Err(); err != nil {
		return nil, Asset{}, err
	}
	if err := validateAssetID(id); err != nil {
		return nil, Asset{}, err
	}
	metaPath, err := s.safePath(id + ".meta.json")
	if err != nil {
		return nil, Asset{}, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()

	asset, err := readAssetMeta(metaPath)
	if err != nil {
		return nil, Asset{}, err
	}
	dataPath, err := s.safePath(asset.Path)
	if err != nil {
		return nil, Asset{}, err
	}
	f, err := os.Open(dataPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, Asset{}, ErrAssetNotFound
		}
		return nil, Asset{}, err
	}
	return f, asset, nil
}

// Delete removes both the asset file and its metadata sidecar.
func (s *LocalAssetStore) Delete(ctx context.Context, id string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := validateAssetID(id); err != nil {
		return err
	}
	metaPath, err := s.safePath(id + ".meta.json")
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	asset, err := readAssetMeta(metaPath)
	if err != nil {
		return err
	}
	if asset.Path != "" {
		if dataPath, perr := s.safePath(asset.Path); perr == nil {
			_ = os.Remove(dataPath)
		}
	}
	if err := os.Remove(metaPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// List returns all stored assets sorted newest-first.
func (s *LocalAssetStore) List(ctx context.Context) ([]Asset, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()

	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return nil, err
	}
	out := []Asset{}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".meta.json") {
			continue
		}
		p, err := s.safePath(entry.Name())
		if err != nil {
			continue
		}
		asset, err := readAssetMeta(p)
		if err != nil {
			continue
		}
		out = append(out, asset)
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.After(out[j].CreatedAt)
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}

func (s *LocalAssetStore) safePath(name string) (string, error) {
	if name == "" || strings.ContainsAny(name, `/\`) || strings.Contains(name, "..") || strings.ContainsRune(name, 0) {
		return "", ErrInvalidAssetID
	}
	full := filepath.Clean(filepath.Join(s.dir, name))
	prefix := s.dir + string(os.PathSeparator)
	if !strings.HasPrefix(full, prefix) {
		return "", ErrInvalidAssetID
	}
	return full, nil
}

func validateAssetID(id string) error {
	if !assetIDPattern.MatchString(id) {
		return ErrInvalidAssetID
	}
	return nil
}

func readAssetMeta(path string) (Asset, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return Asset{}, ErrAssetNotFound
		}
		return Asset{}, err
	}
	var a Asset
	if err := json.Unmarshal(b, &a); err != nil {
		return Asset{}, err
	}
	return a, nil
}

func writeFileAtomic(dir, dst string, data []byte) error {
	f, err := os.CreateTemp(dir, ".meta-tmp-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Chmod(0o640); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, dst); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

func normalizeMimeType(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	mt, _, err := mime.ParseMediaType(raw)
	if err != nil {
		return strings.ToLower(raw)
	}
	return strings.ToLower(mt)
}

func inferCapabilityFromMime(mt string) Capability {
	switch {
	case strings.HasPrefix(mt, "image/"):
		return CapabilityImage
	case strings.HasPrefix(mt, "video/"):
		return CapabilityVideo
	case strings.HasPrefix(mt, "audio/"):
		return CapabilityAudio
	default:
		return CapabilityImage
	}
}
