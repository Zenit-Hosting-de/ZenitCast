package media

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
)

const (
	// defaultOrphanMinAge guards in-flight writes when SweepOrphans is called
	// with a zero or negative olderThan duration.
	defaultOrphanMinAge = 5 * time.Minute

	unsafePrefixScanBytes = 4096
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
	meta, err := InspectMedia(data)
	if err != nil {
		return StoredFile{}, err
	}
	if meta.Kind != kind {
		return StoredFile{}, fmt.Errorf("%w: detected %s (%s) does not match requested kind %s", ErrUnsupportedMIME, meta.MIMEType, meta.Kind, kind)
	}

	dir := filepath.Dir(full)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return StoredFile{}, s.sanitizeErr("create parent dir", err)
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
		return StoredFile{}, s.sanitizeErr("create temp file", err)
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
		return StoredFile{}, s.sanitizeErr("write temp file", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return StoredFile{}, s.sanitizeErr("sync temp file", err)
	}
	if err := tmp.Close(); err != nil {
		return StoredFile{}, s.sanitizeErr("close temp file", err)
	}
	if err := os.Rename(tmpPath, full); err != nil {
		return StoredFile{}, s.sanitizeErr("commit file", err)
	}
	cleanup = false

	return StoredFile{
		Key:        key,
		Kind:       kind,
		MIMEType:   meta.MIMEType,
		Ext:        ExtensionForMIME(meta.MIMEType),
		SizeBytes:  int64(len(data)),
		SHA256:     digest,
		Width:      meta.Width,
		Height:     meta.Height,
		DurationMS: meta.DurationMS,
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
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil, fmt.Errorf("media: local object %q: %w", key, os.ErrNotExist)
		}
		return nil, nil, s.sanitizeErr("open local object", err)
	}
	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil, fmt.Errorf("media: local object %q: %w", key, os.ErrNotExist)
		}
		return nil, nil, s.sanitizeErr("stat local object", err)
	}
	if info.IsDir() {
		_ = f.Close()
		return nil, nil, fmt.Errorf("%w: key points to a directory", ErrInvalidMedia)
	}
	return f, info, nil
}

// Read returns the full bytes of key, enforcing maxBytes (defaulting to
// s.maxOpenBytes() when maxBytes <= 0).
func (s *LocalStorage) Read(ctx context.Context, key string, maxBytes int64) ([]byte, error) {
	f, info, err := s.Open(ctx, key)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	if maxBytes <= 0 {
		maxBytes = s.maxOpenBytes()
	}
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

func (s *LocalStorage) maxOpenBytes() int64 {
	maxBytes := s.limits.ForKind(domain.MediaKindImage)
	if v := s.limits.ForKind(domain.MediaKindVideo); v > maxBytes {
		maxBytes = v
	}
	if a := s.limits.ForKind(domain.MediaKindAudio); a > maxBytes {
		maxBytes = a
	}
	return maxBytes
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
	if err := os.Remove(full); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("media: local object %q: %w", key, os.ErrNotExist)
		}
		return s.sanitizeErr("delete local object", err)
	}
	return nil
}

// Path validates key and returns its safe absolute filesystem path (for tools
// such as ffmpeg).
func (s *LocalStorage) Path(key string) (string, error) {
	return s.resolveKey(key)
}

// SweepOrphans deletes stale temporary (.tmp-*) files and files whose
// normalized relative key is not present in validKeys, provided their
// modification time is strictly older than olderThan. Empty subdirectories left
// behind are removed as well. Symlinks and paths resolving outside s.root are
// never followed or deleted.
func (s *LocalStorage) SweepOrphans(ctx context.Context, validKeys map[string]struct{}, olderThan time.Duration) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if olderThan <= 0 {
		olderThan = defaultOrphanMinAge
	}
	cutoff := time.Now().Add(-olderThan)

	var dirs []string
	deleted := 0

	err := filepath.WalkDir(s.root, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			if errors.Is(walkErr, os.ErrNotExist) {
				return nil
			}
			return s.sanitizeErr("walk storage", walkErr)
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if path == s.root {
			return nil
		}
		// Never follow symlinks.
		if d.Type()&os.ModeSymlink != 0 {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}

		rel, err := filepath.Rel(s.root, path)
		if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}

		if d.IsDir() {
			if err := s.checkContained(path); err != nil {
				return filepath.SkipDir
			}
			dirs = append(dirs, path)
			return nil
		}

		if !d.Type().IsRegular() {
			return nil
		}

		info, err := d.Info()
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil
			}
			return s.sanitizeErr("stat orphan candidate", err)
		}
		if !info.ModTime().Before(cutoff) {
			return nil
		}

		key := filepath.ToSlash(rel)
		isTemp := strings.HasPrefix(d.Name(), ".tmp-")
		_, referenced := validKeys[key]
		if !isTemp && referenced {
			return nil
		}

		if err := os.Remove(path); err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil
			}
			return s.sanitizeErr(fmt.Sprintf("remove orphan %q", key), err)
		}
		deleted++
		return nil
	})
	if err != nil {
		return deleted, err
	}

	// Remove empty subdirectories deepest-first.
	for i := len(dirs) - 1; i >= 0; i-- {
		if err := ctx.Err(); err != nil {
			return deleted, err
		}
		_ = os.Remove(dirs[i])
	}

	return deleted, nil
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
			return s.sanitizeErr("inspect path", err)
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return fmt.Errorf("%w: cannot resolve path", ErrPathTraversal)
		}
		cur = parent
	}
}

func (s *LocalStorage) sanitizeErr(op string, err error) error {
	if err == nil {
		return nil
	}
	msg := err.Error()
	if s.root != "" {
		msg = strings.ReplaceAll(msg, s.root, "<media-root>")
		if slash := filepath.ToSlash(s.root); slash != s.root {
			msg = strings.ReplaceAll(msg, slash, "<media-root>")
		}
	}
	return &redactedError{
		msg: fmt.Sprintf("media: %s: %s", op, msg),
		raw: err,
	}
}

func isASCIIAlpha(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

// InspectMedia validates payload safety (rejecting empty/truncated payloads,
// SVG/HTML/script prefixes, and image decompression bombs), detects the media
// MIME type and kind from magic bytes, and extracts image dimensions or
// WAV/MP4 duration in pure Go without decoding full media streams.
func InspectMedia(data []byte) (MediaMeta, error) {
	if len(data) == 0 {
		return MediaMeta{}, fmt.Errorf("%w: empty media payload", ErrInvalidMedia)
	}
	if err := rejectUnsafeMarkupPrefix(data); err != nil {
		return MediaMeta{}, err
	}
	if len(data) < 3 {
		return MediaMeta{}, fmt.Errorf("%w: truncated media payload", ErrInvalidMedia)
	}

	mime := DetectMIME(data)
	if mime == "" {
		return MediaMeta{}, fmt.Errorf("%w: unrecognized media format", ErrUnsupportedMIME)
	}
	kind, ok := KindForMIME(mime)
	if !ok {
		return MediaMeta{}, fmt.Errorf("%w: unsupported media type %s", ErrUnsupportedMIME, mime)
	}

	meta := MediaMeta{
		Kind:     kind,
		MIMEType: mime,
	}

	switch mime {
	case "image/png":
		w, h, err := parsePNGDimensions(data)
		if err != nil {
			return MediaMeta{}, err
		}
		meta.Width, meta.Height = w, h
	case "image/jpeg":
		w, h := parseJPEGDimensions(data)
		meta.Width, meta.Height = w, h
	case "image/gif":
		w, h := parseGIFDimensions(data)
		meta.Width, meta.Height = w, h
	case "image/webp":
		w, h, err := parseWebPDimensions(data)
		if err != nil {
			return MediaMeta{}, err
		}
		meta.Width, meta.Height = w, h
	case "audio/wav":
		meta.DurationMS = parseWAVDurationMS(data)
	case "video/mp4", "audio/mp4":
		meta.DurationMS = parseMP4DurationMS(data)
	}

	if kind == domain.MediaKindImage && (meta.Width > 0 || meta.Height > 0) {
		if err := checkImageLimits(uint64(meta.Width), uint64(meta.Height)); err != nil {
			return MediaMeta{}, err
		}
	}

	return meta, nil
}

func rejectUnsafeMarkupPrefix(data []byte) error {
	limit := len(data)
	if limit > unsafePrefixScanBytes {
		limit = unsafePrefixScanBytes
	}
	prefix := data[:limit]
	// Strip UTF-8 BOM if present.
	prefix = bytes.TrimPrefix(prefix, []byte{0xef, 0xbb, 0xbf})
	trimmed := bytes.TrimLeft(prefix, " \t\r\n\f\v")
	if len(trimmed) == 0 {
		return nil
	}
	lower := bytes.ToLower(trimmed)

	if bytes.HasPrefix(lower, []byte("<svg")) {
		return fmt.Errorf("%w: SVG content is not allowed", ErrUnsafeMedia)
	}
	if bytes.HasPrefix(lower, []byte("<?xml")) && bytes.Contains(lower, []byte("<svg")) {
		return fmt.Errorf("%w: XML SVG content is not allowed", ErrUnsafeMedia)
	}
	for _, p := range [][]byte{
		[]byte("<!doctype html"),
		[]byte("<html"),
		[]byte("<script"),
		[]byte("<iframe"),
	} {
		if bytes.HasPrefix(lower, p) {
			return fmt.Errorf("%w: HTML or script payload is not allowed", ErrUnsafeMedia)
		}
	}
	// Also reject <!doctype   html with extra whitespace.
	if bytes.HasPrefix(lower, []byte("<!doctype")) {
		rest := bytes.TrimLeft(lower[len("<!doctype"):], " \t\r\n\f\v")
		if bytes.HasPrefix(rest, []byte("html")) {
			return fmt.Errorf("%w: HTML or script payload is not allowed", ErrUnsafeMedia)
		}
	}
	return nil
}

func checkImageLimits(w, h uint64) error {
	if w > MaxImageDimension || h > MaxImageDimension || (w > 0 && h > MaxImagePixels/w) {
		return fmt.Errorf("%w: image dimensions %dx%d exceed safety limits", ErrUnsafeMedia, w, h)
	}
	return nil
}

// parsePNGDimensions reads width and height from the leading IHDR chunk.
func parsePNGDimensions(data []byte) (int, int, error) {
	// 8-byte signature + 4-byte length + 4-byte "IHDR" + 4-byte width + 4-byte height.
	if len(data) < 24 {
		return 0, 0, nil
	}
	if binary.BigEndian.Uint32(data[8:12]) < 13 || string(data[12:16]) != "IHDR" {
		return 0, 0, nil
	}
	w := uint64(binary.BigEndian.Uint32(data[16:20]))
	h := uint64(binary.BigEndian.Uint32(data[20:24]))
	if err := checkImageLimits(w, h); err != nil {
		return 0, 0, err
	}
	return int(w), int(h), nil
}

// parseJPEGDimensions scans JPEG markers for the first SOF frame header.
func parseJPEGDimensions(data []byte) (int, int) {
	n := len(data)
	if n < 4 || data[0] != 0xff || data[1] != 0xd8 {
		return 0, 0
	}
	i := 2
	for i < n {
		// Find marker prefix 0xFF.
		if data[i] != 0xff {
			return 0, 0
		}
		// Skip fill bytes (0xFF).
		for i < n && data[i] == 0xff {
			i++
		}
		if i >= n {
			return 0, 0
		}
		marker := data[i]
		i++

		// Standalone markers without a length field.
		if marker == 0x00 || marker == 0x01 || marker == 0xd8 || (marker >= 0xd0 && marker <= 0xd7) {
			continue
		}
		// EOI or SOS: stop scanning.
		if marker == 0xd9 || marker == 0xda {
			return 0, 0
		}

		if i+2 > n {
			return 0, 0
		}
		segLen := int(binary.BigEndian.Uint16(data[i : i+2]))
		if segLen < 2 || i+segLen > n {
			return 0, 0
		}

		// SOF0..SOF3, SOF5..SOF7, SOF9..SOF11, SOF13..SOF15.
		if isJPEGSOFMarker(marker) {
			if segLen < 7 {
				return 0, 0
			}
			h := int(binary.BigEndian.Uint16(data[i+3 : i+5]))
			w := int(binary.BigEndian.Uint16(data[i+5 : i+7]))
			return w, h
		}

		i += segLen
	}
	return 0, 0
}

func isJPEGSOFMarker(m byte) bool {
	if m < 0xc0 || m > 0xcf {
		return false
	}
	return m != 0xc4 && m != 0xc8 && m != 0xcc
}

// parseGIFDimensions reads logical screen width and height from the GIF header.
func parseGIFDimensions(data []byte) (int, int) {
	if len(data) < 10 {
		return 0, 0
	}
	w := int(binary.LittleEndian.Uint16(data[6:8]))
	h := int(binary.LittleEndian.Uint16(data[8:10]))
	return w, h
}

// parseWebPDimensions reads dimensions from VP8, VP8L, or VP8X chunks and
// checks every encountered dimension chunk against safety limits so a benign
// VP8X header cannot mask an oversized VP8/VP8L frame.
func parseWebPDimensions(data []byte) (int, int, error) {
	n := uint64(len(data))
	if n < 20 {
		return 0, 0, nil
	}
	var retW, retH int
	var haveDims bool
	offset := uint64(12)
	for offset+8 <= n {
		fourCC := string(data[offset : offset+4])
		chunkSize := uint64(binary.LittleEndian.Uint32(data[offset+4 : offset+8]))
		payloadStart := offset + 8
		if chunkSize > n-payloadStart {
			return retW, retH, nil
		}
		p := data[payloadStart : payloadStart+chunkSize]

		switch fourCC {
		case "VP8 ":
			if len(p) < 10 {
				return retW, retH, nil
			}
			// Key frame check and VP8 start code 0x9D 0x01 0x2A.
			if (p[0]&0x01) != 0 || p[3] != 0x9d || p[4] != 0x01 || p[5] != 0x2a {
				return retW, retH, nil
			}
			w := uint64(binary.LittleEndian.Uint16(p[6:8]) & 0x3fff)
			h := uint64(binary.LittleEndian.Uint16(p[8:10]) & 0x3fff)
			if err := checkImageLimits(w, h); err != nil {
				return 0, 0, err
			}
			if !haveDims {
				retW, retH, haveDims = int(w), int(h), true
			}
		case "VP8L":
			if len(p) < 5 || p[0] != 0x2f {
				return retW, retH, nil
			}
			bits := binary.LittleEndian.Uint32(p[1:5])
			w := uint64(bits&0x3fff) + 1
			h := uint64((bits>>14)&0x3fff) + 1
			if err := checkImageLimits(w, h); err != nil {
				return 0, 0, err
			}
			if !haveDims {
				retW, retH, haveDims = int(w), int(h), true
			}
		case "VP8X":
			if len(p) < 10 {
				return retW, retH, nil
			}
			w := uint64(uint32(p[4])|uint32(p[5])<<8|uint32(p[6])<<16) + 1
			h := uint64(uint32(p[7])|uint32(p[8])<<8|uint32(p[9])<<16) + 1
			if err := checkImageLimits(w, h); err != nil {
				return 0, 0, err
			}
			if !haveDims {
				retW, retH, haveDims = int(w), int(h), true
			}
		}

		next := payloadStart + chunkSize + (chunkSize & 1)
		if next <= offset {
			return retW, retH, nil
		}
		offset = next
	}
	return retW, retH, nil
}

// parseWAVDurationMS calculates WAV duration in milliseconds from fmt and data chunks.
func parseWAVDurationMS(data []byte) int64 {
	n := uint64(len(data))
	if n < 12 {
		return 0
	}
	var byteRate uint64
	var dataSize uint64
	var hasData bool

	offset := uint64(12)
	for offset+8 <= n {
		chunkID := string(data[offset : offset+4])
		chunkSize := uint64(binary.LittleEndian.Uint32(data[offset+4 : offset+8]))
		payloadStart := offset + 8
		avail := n - payloadStart

		switch chunkID {
		case "fmt ":
			if chunkSize >= 16 && avail >= 16 {
				p := data[payloadStart : payloadStart+16]
				br := uint64(binary.LittleEndian.Uint32(p[8:12]))
				if br == 0 {
					channels := uint64(binary.LittleEndian.Uint16(p[2:4]))
					sampleRate := uint64(binary.LittleEndian.Uint32(p[4:8]))
					bitsPerSample := uint64(binary.LittleEndian.Uint16(p[14:16]))
					if channels > 0 && sampleRate > 0 && bitsPerSample > 0 {
						br = (sampleRate * channels * bitsPerSample) / 8
					}
				}
				byteRate = br
			}
		case "data":
			if chunkSize > avail {
				dataSize = avail
			} else {
				dataSize = chunkSize
			}
			hasData = true
		}

		if byteRate > 0 && hasData {
			break
		}
		if chunkSize > avail {
			break
		}
		next := payloadStart + chunkSize + (chunkSize & 1)
		if next <= offset {
			break
		}
		offset = next
	}

	if byteRate == 0 || !hasData || dataSize == 0 {
		return 0
	}
	secs := dataSize / byteRate
	rem := dataSize % byteRate
	if secs > uint64(math.MaxInt64/1000) {
		return 0
	}
	ms := secs*1000 + (rem*1000)/byteRate
	if ms > uint64(math.MaxInt64) {
		return 0
	}
	return int64(ms)
}

// parseMP4DurationMS calculates duration in milliseconds from moov/mvhd (v0 or v1).
func parseMP4DurationMS(data []byte) int64 {
	n := uint64(len(data))
	offset := uint64(0)
	for offset < n {
		boxType, payloadStart, boxEnd, ok := readMP4Box(data, offset, n)
		if !ok {
			return 0
		}
		if boxType == "moov" {
			return parseMP4MoovDurationMS(data, payloadStart, boxEnd)
		}
		offset = boxEnd
	}
	return 0
}

func parseMP4MoovDurationMS(data []byte, start, end uint64) int64 {
	offset := start
	for offset < end {
		boxType, payloadStart, boxEnd, ok := readMP4Box(data, offset, end)
		if !ok {
			return 0
		}
		if boxType == "mvhd" {
			return parseMP4MVHDDurationMS(data[payloadStart:boxEnd])
		}
		offset = boxEnd
	}
	return 0
}

func parseMP4MVHDDurationMS(p []byte) int64 {
	if len(p) < 4 {
		return 0
	}
	var timescale, duration uint64
	switch p[0] {
	case 0:
		if len(p) < 20 {
			return 0
		}
		timescale = uint64(binary.BigEndian.Uint32(p[12:16]))
		duration = uint64(binary.BigEndian.Uint32(p[16:20]))
	case 1:
		if len(p) < 32 {
			return 0
		}
		timescale = uint64(binary.BigEndian.Uint32(p[20:24]))
		duration = binary.BigEndian.Uint64(p[24:32])
	default:
		return 0
	}
	if timescale == 0 || duration == 0 {
		return 0
	}
	secs := duration / timescale
	rem := duration % timescale
	if secs > uint64(math.MaxInt64/1000) {
		return 0
	}
	ms := secs*1000 + (rem*1000)/timescale
	if ms > uint64(math.MaxInt64) {
		return 0
	}
	return int64(ms)
}

func readMP4Box(data []byte, start, end uint64) (boxType string, payloadStart, boxEnd uint64, ok bool) {
	if start >= end || end-start < 8 {
		return "", 0, 0, false
	}
	size := uint64(binary.BigEndian.Uint32(data[start : start+4]))
	boxType = string(data[start+4 : start+8])
	headerSize := uint64(8)

	switch size {
	case 0:
		size = end - start
	case 1:
		if end-start < 16 {
			return "", 0, 0, false
		}
		size = binary.BigEndian.Uint64(data[start+8 : start+16])
		headerSize = 16
	}
	if size < headerSize || size > end-start {
		return "", 0, 0, false
	}
	return boxType, start + headerSize, start + size, true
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
