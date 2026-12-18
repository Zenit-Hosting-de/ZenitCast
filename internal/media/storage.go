package media

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
)

// Storage persists and retrieves media asset blobs safely.
type Storage interface {
	Put(ctx context.Context, key string, kind domain.MediaKind, data []byte) (StoredFile, error)
	Open(ctx context.Context, key string) (io.ReadSeekCloser, os.FileInfo, error)
	Read(ctx context.Context, key string, maxBytes int64) ([]byte, error)
	Delete(ctx context.Context, key string) error
	Path(key string) (string, error)
}

// LocalStorage implements Storage on the local filesystem under <dataDir>/media.
type LocalStorage struct {
	root   string
	limits SizeLimits
}

// NewLocalStorage creates a LocalStorage rooted at <dataDir>/media.
func NewLocalStorage(dataDir string, limits ...SizeLimits) (*LocalStorage, error) {
	if strings.TrimSpace(dataDir) == "" {
		return nil, fmt.Errorf("%w: empty dataDir", ErrInvalidMedia)
	}
	root := filepath.Join(dataDir, "media")
	if err := os.MkdirAll(root, 0o750); err != nil {
		return nil, fmt.Errorf("media: create storage dir: %w", err)
	}
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return nil, fmt.Errorf("media: resolve storage dir: %w", err)
	}
	evalRoot, err := filepath.EvalSymlinks(absRoot)
	if err != nil {
		return nil, fmt.Errorf("media: eval storage dir: %w", err)
	}
	lim := DefaultMediaLimits()
	if len(limits) > 0 {
		lim = limits[0]
	}
	return &LocalStorage{
		root:   evalRoot,
		limits: lim,
	}, nil
}

// Put validates kind, size, and magic-byte MIME type, then atomically stores
// data under key.
func (s *LocalStorage) Put(ctx context.Context, key string, kind domain.MediaKind, data []byte) (StoredFile, error) {
	if err := ctx.Err(); err != nil {
		return StoredFile{}, err
	}
	if !kind.Valid() {
		return StoredFile{}, fmt.Errorf("%w: unknown media kind %q", ErrInvalidMedia, kind)
	}
	full, err := s.resolveKey(key)
	if err != nil {
		return StoredFile{}, err
	}
	if len(data) == 0 {
		return StoredFile{}, fmt.Errorf("%w: empty media payload", ErrInvalidMedia)
	}
	maxBytes := s.limits.ForKind(kind)
	if int64(len(data)) > maxBytes {
		return StoredFile{}, fmt.Errorf("%w: %d bytes exceeds %s limit of %d bytes", ErrTooLarge, len(data), kind, maxBytes)
	}
	mime := DetectMIME(data)
	if mime == "" {
		return StoredFile{}, fmt.Errorf("%w: unrecognized media format", ErrUnsupportedMIME)
	}
	detectedKind, ok := KindForMIME(mime)
	if !ok || detectedKind != kind {
		return StoredFile{}, fmt.Errorf("%w: detected %s (%s) does not match requested kind %s", ErrUnsupportedMIME, mime, detectedKind, kind)
	}

	dir := filepath.Dir(full)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return StoredFile{}, fmt.Errorf("media: create parent dir: %w", err)
	}
	// Re-check resolved parent dir after MkdirAll to guard against symlink races.
	if err := s.checkContained(dir); err != nil {
		return StoredFile{}, err
	}
	// Re-check final target path in case the target itself is a symlink escaping root.
	if err := s.checkContained(full); err != nil {
		return StoredFile{}, err
	}

	sum := sha256.Sum256(data)
	digest := hex.EncodeToString(sum[:])

	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return StoredFile{}, fmt.Errorf("media: create temp file: %w", err)
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return StoredFile{}, fmt.Errorf("media: write temp file: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return StoredFile{}, fmt.Errorf("media: sync temp file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return StoredFile{}, fmt.Errorf("media: close temp file: %w", err)
	}
	if err := os.Rename(tmpPath, full); err != nil {
		return StoredFile{}, fmt.Errorf("media: commit file: %w", err)
	}
	cleanup = false

	return StoredFile{
		Key:       key,
		Kind:      kind,
		MIMEType:  mime,
		Ext:       ExtensionForMIME(mime),
		SizeBytes: int64(len(data)),
		SHA256:    digest,
	}, nil
}

// Open returns a seekable reader and FileInfo for the stored object at key.
func (s *LocalStorage) Open(ctx context.Context, key string) (io.ReadSeekCloser, os.FileInfo, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	full, err := s.resolveKey(key)
	if err != nil {
		return nil, nil, err
	}
	f, err := os.Open(full)
	if err != nil {
		return nil, nil, err
	}
	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, nil, err
	}
	if info.IsDir() {
		_ = f.Close()
		return nil, nil, fmt.Errorf("%w: key points to a directory", ErrInvalidMedia)
	}
	return f, info, nil
}

// Read returns the full bytes of key, enforcing maxBytes when maxBytes > 0.
func (s *LocalStorage) Read(ctx context.Context, key string, maxBytes int64) ([]byte, error) {
	f, info, err := s.Open(ctx, key)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	if maxBytes > 0 {
		if info.Size() > maxBytes {
			return nil, fmt.Errorf("%w: %d bytes exceeds read limit of %d bytes", ErrTooLarge, info.Size(), maxBytes)
		}
		data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
		if err != nil {
			return nil, err
		}
		if int64(len(data)) > maxBytes {
			return nil, fmt.Errorf("%w: exceeds read limit of %d bytes", ErrTooLarge, maxBytes)
		}
		return data, nil
	}
	return io.ReadAll(f)
}

// Delete removes the stored object at key.
func (s *LocalStorage) Delete(ctx context.Context, key string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	full, err := s.resolveKey(key)
	if err != nil {
		return err
	}
	return os.Remove(full)
}

// Path validates key and returns its safe absolute filesystem path (for tools
// such as ffmpeg).
func (s *LocalStorage) Path(key string) (string, error) {
	return s.resolveKey(key)
}

// resolveKey rejects traversal attempts and verifies symlink containment.
func (s *LocalStorage) resolveKey(key string) (string, error) {
	if strings.TrimSpace(key) == "" {
		return "", fmt.Errorf("%w: empty key", ErrPathTraversal)
	}
	if strings.ContainsRune(key, '\x00') {
		return "", fmt.Errorf("%w: null byte in key", ErrPathTraversal)
	}
	if strings.ContainsRune(key, '\\') {
		return "", fmt.Errorf("%w: backslash in key", ErrPathTraversal)
	}
	if strings.HasPrefix(key, "/") || filepath.IsAbs(key) || filepath.VolumeName(key) != "" {
		return "", fmt.Errorf("%w: absolute path not allowed", ErrPathTraversal)
	}
	// Reject Windows drive prefixes (e.g. "C:/foo") on non-Windows platforms too.
	if len(key) >= 2 && isASCIIAlpha(key[0]) && key[1] == ':' {
		return "", fmt.Errorf("%w: drive prefix not allowed", ErrPathTraversal)
	}

	parts := strings.Split(key, "/")
	for _, p := range parts {
		if p == "" || p == "." || p == ".." {
			return "", fmt.Errorf("%w: invalid path segment %q", ErrPathTraversal, p)
		}
	}

	elems := append([]string{s.root}, parts...)
	full := filepath.Join(elems...)
	full = filepath.Clean(full)

	rel, err := filepath.Rel(s.root, full)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", fmt.Errorf("%w: escapes storage root", ErrPathTraversal)
	}
	if err := s.checkContained(full); err != nil {
		return "", err
	}
	return full, nil
}

// checkContained verifies that target (or its deepest existing ancestor) does
// not resolve via symlinks outside s.root.
func (s *LocalStorage) checkContained(target string) error {
	cur := filepath.Clean(target)
	for {
		resolved, err := filepath.EvalSymlinks(cur)
		if err == nil {
			rel, relErr := filepath.Rel(s.root, resolved)
			if relErr != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
				return fmt.Errorf("%w: symlink escapes storage root", ErrPathTraversal)
			}
			return nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("media: inspect path: %w", err)
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return fmt.Errorf("%w: cannot resolve path", ErrPathTraversal)
		}
		cur = parent
	}
}

func isASCIIAlpha(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

// DetectMIME inspects magic bytes to identify supported image, video, and audio
// formats. It returns "" if data does not match a supported format.
func DetectMIME(data []byte) string {
	n := len(data)
	if n < 3 {
		return ""
	}

	// Images.
	if n >= 8 && bytes.Equal(data[:8], []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}) {
		return "image/png"
	}
	if data[0] == 0xff && data[1] == 0xd8 && data[2] == 0xff {
		return "image/jpeg"
	}
	if n >= 6 && (string(data[:6]) == "GIF87a" || string(data[:6]) == "GIF89a") {
		return "image/gif"
	}
	if n >= 12 && string(data[:4]) == "RIFF" {
		switch string(data[8:12]) {
		case "WEBP":
			return "image/webp"
		case "WAVE":
			return "audio/wav"
		}
	}

	// ISO BMFF (MP4 / M4A).
	if n >= 12 && string(data[4:8]) == "ftyp" {
		brand := string(data[8:12])
		switch brand {
		case "M4A ", "M4B ", "M4P ", "F4A ", "F4B ":
			return "audio/mp4"
		default:
			return "video/mp4"
		}
	}

	// WebM (EBML header with "webm" DocType).
	if n >= 4 && bytes.Equal(data[:4], []byte{0x1a, 0x45, 0xdf, 0xa3}) {
		limit := n
		if limit > 64 {
			limit = 64
		}
		if bytes.Contains(bytes.ToLower(data[:limit]), []byte("webm")) {
			return "video/webm"
		}
	}

	// Ogg container.
	if n >= 4 && string(data[:4]) == "OggS" {
		return "audio/ogg"
	}

	// MP3 with ID3v2 tag.
	if string(data[:3]) == "ID3" {
		return "audio/mpeg"
	}

	// ADTS AAC frame sync (12-bit 0xFFF, layer bits 00).
	if data[0] == 0xff && (data[1]&0xf6) == 0xf0 {
		return "audio/aac"
	}

	// MPEG audio frame sync (MP3 / Layer I-III): 11-bit sync, valid version, non-zero layer.
	if data[0] == 0xff && (data[1]&0xe0) == 0xe0 && (data[1]&0x18) != 0x08 && (data[1]&0x06) != 0x00 {
		return "audio/mpeg"
	}

	return ""
}

// KindForMIME maps a supported MIME type to its domain.MediaKind.
func KindForMIME(mime string) (domain.MediaKind, bool) {
	switch mime {
	case "image/png", "image/jpeg", "image/webp", "image/gif":
		return domain.MediaKindImage, true
	case "video/mp4", "video/webm":
		return domain.MediaKindVideo, true
	case "audio/mpeg", "audio/wav", "audio/ogg", "audio/mp4", "audio/aac":
		return domain.MediaKindAudio, true
	default:
		return "", false
	}
}

// ExtensionForMIME returns the canonical lowercase file extension (including
// leading dot) for a supported MIME type, or "" if unknown.
func ExtensionForMIME(mime string) string {
	switch mime {
	case "image/png":
		return ".png"
	case "image/jpeg":
		return ".jpg"
	case "image/webp":
		return ".webp"
	case "image/gif":
		return ".gif"
	case "video/mp4":
		return ".mp4"
	case "video/webm":
		return ".webm"
	case "audio/mpeg":
		return ".mp3"
	case "audio/wav":
		return ".wav"
	case "audio/ogg":
		return ".ogg"
	case "audio/mp4":
		return ".m4a"
	case "audio/aac":
		return ".aac"
	default:
		return ""
	}
}
