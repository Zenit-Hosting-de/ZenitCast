// Package inbox implements ZenitCast's automatic Media-Inbox for rendered
// Google Flow / Veo-3 assets (MP4, WebM, PNG, JPG). It supports both a
// configurable watch folder (ZENITCAST_MEDIA_INBOX_DIR) and HTTP uploads,
// validates magic bytes, size limits and SHA-256 duplicate hashes, extracts
// pure-Go media metadata, links assets to open drafts/campaigns and runs
// optional automation triggers (ElevenLabs voiceover, captions/hashtags and
// review/publishing queue submission).
package inbox

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
)

// Validation and ingest sentinel errors.
var (
	ErrEmptyFile            = errors.New("inbox: empty file")
	ErrFileTooLarge         = errors.New("inbox: file exceeds maximum allowed size")
	ErrUnsupportedMedia     = errors.New("inbox: unsupported media type (allowed: MP4, WebM, PNG, JPG)")
	ErrDuplicate            = errors.New("inbox: duplicate file hash")
	ErrInvalidInput         = errors.New("inbox: invalid input")
	ErrWatchDirUnconfigured = errors.New("inbox: watch folder is not configured")
)

// DuplicateError wraps ErrDuplicate and identifies the existing inbox item.
type DuplicateError struct {
	ExistingID uuid.UUID
	SHA256Hash string
}

func (e *DuplicateError) Error() string {
	return fmt.Sprintf("inbox: duplicate file (sha256=%s, existingId=%s)", e.SHA256Hash, e.ExistingID)
}

func (e *DuplicateError) Unwrap() error { return ErrDuplicate }

// MediaMetadata holds extracted technical properties of an image or video.
type MediaMetadata struct {
	Width       int
	Height      int
	DurationSec float64
	AspectRatio string
}

// SupportedMimeTypes lists the canonical MIME types accepted by the inbox.
var SupportedMimeTypes = []string{
	"video/mp4",
	"video/webm",
	"image/png",
	"image/jpeg",
}

// IsSupportedMimeType reports whether mimeType is one of the canonical
// media types accepted and served inline by the inbox.
func IsSupportedMimeType(mimeType string) bool {
	for _, m := range SupportedMimeTypes {
		if m == mimeType {
			return true
		}
	}
	return false
}

var nonMP4Brands = map[string]bool{
	"avif": true,
	"avis": true,
	"heic": true,
	"heix": true,
	"hevc": true,
	"hevx": true,
	"mif1": true,
	"msf1": true,
	"M4A ": true,
	"M4B ": true,
	"M4P ": true,
}

// DetectMediaType inspects magic bytes (never trusting file extension or HTTP
// Content-Type) and returns the canonical MIME type, file extension and kind.
func DetectMediaType(header []byte) (mimeType, ext string, kind domain.MediaKind, err error) {
	if len(header) == 0 {
		return "", "", "", ErrEmptyFile
	}
	// PNG: 89 50 4E 47 0D 0A 1A 0A
	if len(header) >= 8 && bytes.Equal(header[:8], []byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a}) {
		return "image/png", ".png", domain.MediaKindImage, nil
	}
	// JPEG: FF D8 FF
	if len(header) >= 3 && header[0] == 0xff && header[1] == 0xd8 && header[2] == 0xff {
		return "image/jpeg", ".jpg", domain.MediaKindImage, nil
	}
	// MP4 / ISO-BMFF: [size:4][ftyp:4][major_brand:4] (or 64-bit extended size when size == 1).
	if len(header) >= 12 && bytes.Equal(header[4:8], []byte("ftyp")) {
		boxSize := binary.BigEndian.Uint32(header[:4])
		brandOff := 8
		validSize := boxSize == 0 || boxSize >= 12
		if boxSize == 1 {
			brandOff = 16
			validSize = len(header) >= 20
		}
		if validSize && len(header) >= brandOff+4 {
			brand := header[brandOff : brandOff+4]
			if isPrintableASCII(brand) && !nonMP4Brands[string(brand)] {
				return "video/mp4", ".mp4", domain.MediaKindVideo, nil
			}
		}
	}
	// WebM: EBML header 1A 45 DF A3 with "webm" DocType inside the EBML header.
	if len(header) >= 4 && bytes.Equal(header[:4], []byte{0x1a, 0x45, 0xdf, 0xa3}) {
		scanLen := len(header)
		if scanLen > 512 {
			scanLen = 512
		}
		if bytes.Contains(bytes.ToLower(header[:scanLen]), []byte("webm")) {
			return "video/webm", ".webm", domain.MediaKindVideo, nil
		}
	}
	return "", "", "", ErrUnsupportedMedia
}

func isPrintableASCII(b []byte) bool {
	for _, c := range b {
		if c < 0x20 || c > 0x7e {
			return false
		}
	}
	return true
}

// stagedFile is a validated file written safely into a temporary location in
// StorageDir before final rename.
type stagedFile struct {
	tempPath  string
	mimeType  string
	ext       string
	kind      domain.MediaKind
	sizeBytes int64
	sha256Hex string
}

// stageAndValidate streams r to a temp file in storageDir while enforcing
// maxBytes, computing SHA-256 and validating magic bytes.
func stageAndValidate(r io.Reader, storageDir string, maxBytes int64) (*stagedFile, error) {
	if err := os.MkdirAll(storageDir, 0o750); err != nil {
		return nil, fmt.Errorf("inbox: create storage dir: %w", err)
	}
	tmp, err := os.CreateTemp(storageDir, ".ingest-*")
	if err != nil {
		return nil, fmt.Errorf("inbox: create temp file: %w", err)
	}
	tmpPath := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
	}

	// Read leading bytes first to validate magic bytes early.
	headerBuf := make([]byte, 512)
	nHead, readErr := io.ReadFull(r, headerBuf)
	if readErr != nil && !errors.Is(readErr, io.EOF) && !errors.Is(readErr, io.ErrUnexpectedEOF) {
		cleanup()
		return nil, fmt.Errorf("inbox: read header: %w", readErr)
	}
	header := headerBuf[:nHead]
	if len(header) == 0 {
		cleanup()
		return nil, ErrEmptyFile
	}
	mimeType, ext, kind, err := DetectMediaType(header)
	if err != nil {
		cleanup()
		return nil, err
	}

	hasher := sha256.New()
	if _, err := tmp.Write(header); err != nil {
		cleanup()
		return nil, fmt.Errorf("inbox: write header: %w", err)
	}
	_, _ = hasher.Write(header)
	written := int64(len(header))

	if written > maxBytes {
		cleanup()
		return nil, ErrFileTooLarge
	}

	if readErr == nil {
		remaining := maxBytes - written
		limited := io.LimitReader(r, remaining+1)
		nRest, copyErr := io.Copy(io.MultiWriter(tmp, hasher), limited)
		if copyErr != nil {
			cleanup()
			return nil, fmt.Errorf("inbox: write body: %w", copyErr)
		}
		written += nRest
		if written > maxBytes {
			cleanup()
			return nil, ErrFileTooLarge
		}
	}

	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return nil, fmt.Errorf("inbox: close temp file: %w", err)
	}

	return &stagedFile{
		tempPath:  tmpPath,
		mimeType:  mimeType,
		ext:       ext,
		kind:      kind,
		sizeBytes: written,
		sha256Hex: hex.EncodeToString(hasher.Sum(nil)),
	}, nil
}

// ExtractMetadata extracts resolution, duration and aspect ratio from a stored
// PNG, JPEG, MP4 or WebM file without requiring external binaries.
func ExtractMetadata(path, mimeType string) MediaMetadata {
	var meta MediaMetadata
	switch mimeType {
	case "image/png", "image/jpeg":
		f, err := os.Open(path)
		if err != nil {
			return meta
		}
		defer f.Close()
		if cfg, _, err := image.DecodeConfig(f); err == nil {
			meta.Width, meta.Height = cfg.Width, cfg.Height
		}
	case "video/mp4":
		meta = parseMP4Metadata(path)
	case "video/webm":
		meta = parseWebMMetadata(path)
	}
	if meta.Width > 0 && meta.Height > 0 {
		meta.AspectRatio = FormatAspectRatio(meta.Width, meta.Height)
	}
	if !math.IsNaN(meta.DurationSec) && !math.IsInf(meta.DurationSec, 0) && meta.DurationSec > 0 {
		meta.DurationSec = math.Round(meta.DurationSec*100) / 100
	} else {
		meta.DurationSec = 0
	}
	return meta
}

// FormatAspectRatio maps pixel dimensions to standard video/image ratios
// ("9:16", "16:9", "1:1", "4:5", "4:3") or a reduced "W:H" string.
func FormatAspectRatio(w, h int) string {
	if w <= 0 || h <= 0 {
		return ""
	}
	ratio := float64(w) / float64(h)
	type named struct {
		label string
		val   float64
	}
	standards := []named{
		{"9:16", 9.0 / 16.0},
		{"16:9", 16.0 / 9.0},
		{"1:1", 1.0},
		{"4:5", 4.0 / 5.0},
		{"4:3", 4.0 / 3.0},
	}
	for _, s := range standards {
		if math.Abs(ratio-s.val) <= 0.03 {
			return s.label
		}
	}
	g := gcd(w, h)
	return fmt.Sprintf("%d:%d", w/g, h/g)
}

func gcd(a, b int) int {
	for b != 0 {
		a, b = b, a%b
	}
	if a <= 0 {
		return 1
	}
	return a
}

// sanitizeFilename strips directory components and unsafe characters for
// display/reference while keeping a readable filename.
func sanitizeFilename(name, canonicalExt string) string {
	base := filepath.Base(strings.ReplaceAll(name, "\\", "/"))
	base = strings.TrimSpace(base)
	if base == "" || base == "." || base == "/" {
		base = "media" + canonicalExt
	}
	var sb strings.Builder
	for _, r := range base {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '.', r == '-', r == '_':
			sb.WriteRune(r)
		case r == ' ':
			sb.WriteByte('_')
		}
	}
	out := strings.Trim(sb.String(), "._")
	if out == "" {
		out = "media"
	}
	if !strings.HasSuffix(strings.ToLower(out), canonicalExt) {
		ext := filepath.Ext(out)
		if ext != "" && len(ext) <= 6 {
			out = strings.TrimSuffix(out, ext)
		}
		out += canonicalExt
	}
	if len(out) > 120 {
		out = out[:120-len(canonicalExt)] + canonicalExt
	}
	return out
}

// --- pure-Go MP4 box metadata parser ----------------------------------------

func parseMP4Metadata(path string) MediaMetadata {
	f, err := os.Open(path)
	if err != nil {
		return MediaMetadata{}
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return MediaMetadata{}
	}
	var meta MediaMetadata
	walkMP4Boxes(f, 0, st.Size(), 0, &meta)
	return meta
}

func walkMP4Boxes(r io.ReaderAt, offset, end int64, depth int, meta *MediaMetadata) {
	if depth > 6 || offset >= end {
		return
	}
	var hdr [16]byte
	for pos := offset; pos+8 <= end; {
		if _, err := r.ReadAt(hdr[:8], pos); err != nil {
			return
		}
		size := int64(binary.BigEndian.Uint32(hdr[:4]))
		boxType := string(hdr[4:8])
		headerSize := int64(8)
		if size == 1 {
			if pos+16 > end {
				return
			}
			if _, err := r.ReadAt(hdr[8:16], pos+8); err != nil {
				return
			}
			rawSize := binary.BigEndian.Uint64(hdr[8:16])
			if rawSize > math.MaxInt64 {
				return
			}
			size = int64(rawSize)
			headerSize = 16
		} else if size == 0 {
			size = end - pos
		}
		if size < headerSize || size > end-pos {
			return
		}
		bodyStart := pos + headerSize
		bodyEnd := pos + size
		switch boxType {
		case "moov", "trak":
			walkMP4Boxes(r, bodyStart, bodyEnd, depth+1, meta)
		case "mvhd":
			parseMP4Mvhd(r, bodyStart, bodyEnd, meta)
		case "tkhd":
			parseMP4Tkhd(r, bodyStart, bodyEnd, meta)
		}
		pos = bodyEnd
	}
}

func parseMP4Mvhd(r io.ReaderAt, start, end int64, meta *MediaMetadata) {
	if end-start < 20 {
		return
	}
	var buf [32]byte
	n := end - start
	if n > int64(len(buf)) {
		n = int64(len(buf))
	}
	if _, err := r.ReadAt(buf[:n], start); err != nil {
		return
	}
	version := buf[0]
	var timescale uint32
	var duration uint64
	if version == 0 && n >= 20 {
		timescale = binary.BigEndian.Uint32(buf[12:16])
		duration = uint64(binary.BigEndian.Uint32(buf[16:20]))
	} else if version == 1 && n >= 32 {
		timescale = binary.BigEndian.Uint32(buf[20:24])
		duration = binary.BigEndian.Uint64(buf[24:32])
	}
	if timescale > 0 && duration > 0 {
		meta.DurationSec = float64(duration) / float64(timescale)
	}
}

func parseMP4Tkhd(r io.ReaderAt, start, end int64, meta *MediaMetadata) {
	var buf [96]byte
	n := end - start
	if n < 84 {
		return
	}
	if n > int64(len(buf)) {
		n = int64(len(buf))
	}
	if _, err := r.ReadAt(buf[:n], start); err != nil {
		return
	}
	version := buf[0]
	var mOff, wOff, hOff int
	if version == 0 && n >= 84 {
		mOff, wOff, hOff = 40, 76, 80
	} else if version == 1 && n >= 96 {
		mOff, wOff, hOff = 52, 88, 92
	} else {
		return
	}
	w := int(binary.BigEndian.Uint32(buf[wOff:wOff+4]) >> 16)
	h := int(binary.BigEndian.Uint32(buf[hOff:hOff+4]) >> 16)
	// Respect 90°/270° display rotation matrix [a, b, u, c, d, v, x, y, w].
	a := binary.BigEndian.Uint32(buf[mOff : mOff+4])
	b := binary.BigEndian.Uint32(buf[mOff+4 : mOff+8])
	c := binary.BigEndian.Uint32(buf[mOff+12 : mOff+16])
	d := binary.BigEndian.Uint32(buf[mOff+16 : mOff+20])
	if a == 0 && d == 0 && b != 0 && c != 0 {
		w, h = h, w
	}
	if w > 0 && h > 0 && (meta.Width == 0 || int64(w)*int64(h) > int64(meta.Width)*int64(meta.Height)) {
		meta.Width, meta.Height = w, h
	}
}

// --- pure-Go WebM / EBML metadata parser ------------------------------------

func parseWebMMetadata(path string) MediaMetadata {
	f, err := os.Open(path)
	if err != nil {
		return MediaMetadata{}
	}
	defer f.Close()
	// Metadata (Segment -> Info & Tracks) sits in the first 256 KiB of WebM files.
	buf := make([]byte, 256<<10)
	n, err := io.ReadFull(f, buf)
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return MediaMetadata{}
	}
	data := buf[:n]
	var meta MediaMetadata
	var timecodeScale uint64 = 1_000_000 // default 1ms in ns
	var rawDuration float64
	walkEBML(data, 0, &meta, &timecodeScale, &rawDuration)
	if !math.IsNaN(rawDuration) && !math.IsInf(rawDuration, 0) && rawDuration > 0 && timecodeScale > 0 {
		meta.DurationSec = (rawDuration * float64(timecodeScale)) / 1e9
	}
	return meta
}

func walkEBML(data []byte, depth int, meta *MediaMetadata, tcScale *uint64, rawDur *float64) {
	if depth > 6 {
		return
	}
	pos := 0
	for pos < len(data) {
		id, idLen := readEBMLID(data[pos:])
		if idLen == 0 {
			return
		}
		pos += idLen
		size, sizeLen, unknown := readEBMLSize(data[pos:])
		if sizeLen == 0 {
			return
		}
		pos += sizeLen
		rem := uint64(len(data) - pos)
		var body []byte
		if unknown || size > rem {
			body = data[pos:]
		} else {
			body = data[pos : pos+int(size)]
		}
		switch id {
		case 0x18538067, // Segment
			0x1549a966, // Info
			0x1654ae6b, // Tracks
			0xae,       // TrackEntry
			0xe0:       // Video
			walkEBML(body, depth+1, meta, tcScale, rawDur)
		case 0x2ad7b1: // TimecodeScale
			if v, ok := readEBMLUint(body); ok && v > 0 {
				*tcScale = v
			}
		case 0x4489: // Duration (float32 or float64)
			if v, ok := readEBMLFloat(body); ok && !math.IsNaN(v) && !math.IsInf(v, 0) && v > 0 {
				*rawDur = v
			}
		case 0xb0: // PixelWidth
			if v, ok := readEBMLUint(body); ok && v > 0 && v <= math.MaxInt32 {
				meta.Width = int(v)
			}
		case 0xba: // PixelHeight
			if v, ok := readEBMLUint(body); ok && v > 0 && v <= math.MaxInt32 {
				meta.Height = int(v)
			}
		}
		if unknown || size > rem {
			return
		}
		pos += int(size)
	}
}

func readEBMLID(b []byte) (uint32, int) {
	if len(b) == 0 || b[0] == 0 {
		return 0, 0
	}
	mask := byte(0x80)
	length := 1
	for length <= 4 && (b[0]&mask) == 0 {
		mask >>= 1
		length++
	}
	if length > 4 || len(b) < length {
		return 0, 0
	}
	var id uint32
	for i := 0; i < length; i++ {
		id = (id << 8) | uint32(b[i])
	}
	return id, length
}

func readEBMLSize(b []byte) (uint64, int, bool) {
	if len(b) == 0 || b[0] == 0 {
		return 0, 0, false
	}
	mask := byte(0x80)
	length := 1
	for length <= 8 && (b[0]&mask) == 0 {
		mask >>= 1
		length++
	}
	if length > 8 || len(b) < length {
		return 0, 0, false
	}
	val := uint64(b[0] & (mask - 1))
	allOnes := val == uint64(mask-1)
	for i := 1; i < length; i++ {
		val = (val << 8) | uint64(b[i])
		if b[i] != 0xff {
			allOnes = false
		}
	}
	return val, length, allOnes
}

func readEBMLUint(b []byte) (uint64, bool) {
	if len(b) == 0 || len(b) > 8 {
		return 0, false
	}
	var v uint64
	for _, c := range b {
		v = (v << 8) | uint64(c)
	}
	return v, true
}

func readEBMLFloat(b []byte) (float64, bool) {
	switch len(b) {
	case 4:
		return float64(math.Float32frombits(binary.BigEndian.Uint32(b))), true
	case 8:
		return math.Float64frombits(binary.BigEndian.Uint64(b)), true
	default:
		return 0, false
	}
}
