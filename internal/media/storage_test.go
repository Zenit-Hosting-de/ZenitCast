package media

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"image"
	"image/color"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
)

var (
	samplePNG  = []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 0, 0, 0, 13, 'I', 'H', 'D', 'R'}
	sampleJPEG = []byte{0xff, 0xd8, 0xff, 0xe0, 0x00, 0x10, 'J', 'F', 'I', 'F', 0}
	sampleWEBP = []byte{'R', 'I', 'F', 'F', 0x24, 0, 0, 0, 'W', 'E', 'B', 'P', 'V', 'P', '8', ' '}
	sampleGIF  = []byte("GIF89a\x01\x00\x01\x00\x00\x00\x00;")
	sampleMP4  = []byte{0, 0, 0, 0x18, 'f', 't', 'y', 'p', 'i', 's', 'o', 'm', 0, 0, 0, 0}
	sampleWEBM = []byte{0x1a, 0x45, 0xdf, 0xa3, 0x9f, 0x42, 0x82, 0x84, 'w', 'e', 'b', 'm', 0x00}
	sampleMP3  = []byte{'I', 'D', '3', 0x03, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00}
	sampleMP3F = []byte{0xff, 0xfb, 0x90, 0x00, 0x00, 0x00}
	sampleWAV  = []byte{'R', 'I', 'F', 'F', 0x24, 0, 0, 0, 'W', 'A', 'V', 'E', 'f', 'm', 't', ' '}
	sampleOGG  = []byte{'O', 'g', 'g', 'S', 0x00, 0x02, 0, 0, 0, 0}
	sampleM4A  = []byte{0, 0, 0, 0x18, 'f', 't', 'y', 'p', 'M', '4', 'A', ' ', 0, 0, 0, 0}
	sampleAAC  = []byte{0xff, 0xf1, 0x50, 0x80, 0x00, 0x1f, 0xfc}
)

func TestDetectMIMEAndHelpers(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name     string
		data     []byte
		wantMIME string
		wantKind domain.MediaKind
		wantExt  string
	}{
		{"png", samplePNG, "image/png", domain.MediaKindImage, ".png"},
		{"jpeg", sampleJPEG, "image/jpeg", domain.MediaKindImage, ".jpg"},
		{"webp", sampleWEBP, "image/webp", domain.MediaKindImage, ".webp"},
		{"gif", sampleGIF, "image/gif", domain.MediaKindImage, ".gif"},
		{"gif87a", []byte("GIF87a\x01\x00"), "image/gif", domain.MediaKindImage, ".gif"},
		{"mp4", sampleMP4, "video/mp4", domain.MediaKindVideo, ".mp4"},
		{"webm", sampleWEBM, "video/webm", domain.MediaKindVideo, ".webm"},
		{"mp3-id3", sampleMP3, "audio/mpeg", domain.MediaKindAudio, ".mp3"},
		{"mp3-sync", sampleMP3F, "audio/mpeg", domain.MediaKindAudio, ".mp3"},
		{"wav", sampleWAV, "audio/wav", domain.MediaKindAudio, ".wav"},
		{"ogg", sampleOGG, "audio/ogg", domain.MediaKindAudio, ".ogg"},
		{"m4a", sampleM4A, "audio/mp4", domain.MediaKindAudio, ".m4a"},
		{"aac", sampleAAC, "audio/aac", domain.MediaKindAudio, ".aac"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := DetectMIME(tc.data)
			if got != tc.wantMIME {
				t.Fatalf("DetectMIME() = %q, want %q", got, tc.wantMIME)
			}
			kind, ok := KindForMIME(got)
			if !ok || kind != tc.wantKind {
				t.Fatalf("KindForMIME(%q) = (%q, %v), want (%q, true)", got, kind, ok, tc.wantKind)
			}
			if ext := ExtensionForMIME(got); ext != tc.wantExt {
				t.Fatalf("ExtensionForMIME(%q) = %q, want %q", got, ext, tc.wantExt)
			}
		})
	}

	if got := DetectMIME([]byte("not a media file")); got != "" {
		t.Fatalf("DetectMIME(text) = %q, want empty", got)
	}
	if got := DetectMIME([]byte{0x1a, 0x45, 0xdf, 0xa3, 'm', 'a', 't', 'r', 'o', 's', 'k', 'a'}); got != "" {
		t.Fatalf("DetectMIME(matroska) = %q, want empty", got)
	}
	if got := DetectMIME([]byte{0x00}); got != "" {
		t.Fatalf("DetectMIME(short) = %q, want empty", got)
	}
}

func TestLocalStorageRoundTrip(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	st, err := NewLocalStorage(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	sum := sha256.Sum256(samplePNG)
	wantHash := hex.EncodeToString(sum[:])

	key := "2026/12/test-image.png"
	sf, err := st.Put(ctx, key, domain.MediaKindImage, samplePNG)
	if err != nil {
		t.Fatalf("Put: %v", err)
	}
	if sf.Key != key || sf.Kind != domain.MediaKindImage || sf.MIMEType != "image/png" ||
		sf.Ext != ".png" || sf.SizeBytes != int64(len(samplePNG)) || sf.SHA256 != wantHash {
		t.Fatalf("unexpected StoredFile: %+v", sf)
	}

	// Verify Path points under <dataDir>/media.
	p, err := st.Path(key)
	if err != nil {
		t.Fatalf("Path: %v", err)
	}
	if _, err := os.Stat(p); err != nil {
		t.Fatalf("stat Path(%q): %v", p, err)
	}

	// Open & Read.
	rc, info, err := st.Open(ctx, key)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if info.Size() != int64(len(samplePNG)) {
		t.Fatalf("info.Size() = %d, want %d", info.Size(), len(samplePNG))
	}
	gotOpen, err := io.ReadAll(rc)
	_ = rc.Close()
	if err != nil {
		t.Fatalf("ReadAll: %v", err)
	}
	if !bytes.Equal(gotOpen, samplePNG) {
		t.Fatalf("Open bytes mismatch")
	}

	gotRead, err := st.Read(ctx, key, 1024)
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if !bytes.Equal(gotRead, samplePNG) {
		t.Fatalf("Read bytes mismatch")
	}

	// Read limit enforcement.
	if _, err := st.Read(ctx, key, int64(len(samplePNG)-1)); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("Read over limit: got %v, want ErrTooLarge", err)
	}

	// Overwrite atomically.
	if _, err := st.Put(ctx, key, domain.MediaKindImage, sampleGIF); err != nil {
		t.Fatalf("overwrite Put: %v", err)
	}
	gotAfter, err := st.Read(ctx, key, 1024)
	if err != nil {
		t.Fatalf("Read after overwrite: %v", err)
	}
	if !bytes.Equal(gotAfter, sampleGIF) {
		t.Fatalf("expected overwritten GIF bytes")
	}

	// Delete.
	if err := st.Delete(ctx, key); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, err := st.Read(ctx, key, 1024); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Read after Delete: got %v, want ErrNotExist", err)
	}
}

func TestLocalStorageValidation(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	st, err := NewLocalStorage(dir, SizeLimits{
		MaxImageBytes: 10,
		MaxVideoBytes: 100,
		MaxAudioBytes: 100,
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	// Size cap exceeded.
	if _, err := st.Put(ctx, "big.png", domain.MediaKindImage, samplePNG); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("size cap: got %v, want ErrTooLarge", err)
	}

	// Empty payload.
	if _, err := st.Put(ctx, "empty.png", domain.MediaKindImage, nil); !errors.Is(err, ErrInvalidMedia) {
		t.Fatalf("empty payload: got %v, want ErrInvalidMedia", err)
	}

	// Unknown kind.
	if _, err := st.Put(ctx, "x.png", domain.MediaKind("pdf"), samplePNG); !errors.Is(err, ErrInvalidMedia) {
		t.Fatalf("unknown kind: got %v, want ErrInvalidMedia", err)
	}

	// Kind mismatch (PNG bytes uploaded as video).
	if _, err := st.Put(ctx, "wrong.mp4", domain.MediaKindVideo, samplePNG); !errors.Is(err, ErrUnsupportedMIME) {
		t.Fatalf("kind mismatch: got %v, want ErrUnsupportedMIME", err)
	}

	// Unrecognized format.
	if _, err := st.Put(ctx, "text.png", domain.MediaKindImage, []byte("plain")); !errors.Is(err, ErrUnsupportedMIME) {
		t.Fatalf("unknown mime: got %v, want ErrUnsupportedMIME", err)
	}
}

func TestLocalStoragePathTraversal(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	st, err := NewLocalStorage(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	badKeys := []string{
		"",
		"   ",
		"../evil.png",
		"a/../../b.png",
		"./a.png",
		"a/./b.png",
		"a//b.png",
		"a/",
		"/etc/passwd",
		"C:/Windows/System32/config",
		"C:evil.png",
		`..\evil.png`,
		`a\b.png`,
		"null\x00.png",
	}

	for _, key := range badKeys {
		t.Run(key, func(t *testing.T) {
			if _, err := st.Path(key); !errors.Is(err, ErrPathTraversal) {
				t.Fatalf("Path(%q) = %v, want ErrPathTraversal", key, err)
			}
			if _, err := st.Put(ctx, key, domain.MediaKindImage, samplePNG); !errors.Is(err, ErrPathTraversal) {
				t.Fatalf("Put(%q) = %v, want ErrPathTraversal", key, err)
			}
			if _, _, err := st.Open(ctx, key); !errors.Is(err, ErrPathTraversal) {
				t.Fatalf("Open(%q) = %v, want ErrPathTraversal", key, err)
			}
			if err := st.Delete(ctx, key); !errors.Is(err, ErrPathTraversal) {
				t.Fatalf("Delete(%q) = %v, want ErrPathTraversal", key, err)
			}
		})
	}
}

func TestLocalStorageSymlinkEscape(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	outside := t.TempDir()
	outsideFile := filepath.Join(outside, "secret.png")
	if err := os.WriteFile(outsideFile, samplePNG, 0o600); err != nil {
		t.Fatal(err)
	}

	st, err := NewLocalStorage(dir)
	if err != nil {
		t.Fatal(err)
	}

	linkPath := filepath.Join(dir, "media", "escape.png")
	if err := os.Symlink(outsideFile, linkPath); err != nil {
		t.Skipf("symlinks unavailable in this environment: %v", err)
	}

	if _, err := st.Path("escape.png"); !errors.Is(err, ErrPathTraversal) {
		t.Fatalf("Path(symlink escape) = %v, want ErrPathTraversal", err)
	}
	if _, _, err := st.Open(context.Background(), "escape.png"); !errors.Is(err, ErrPathTraversal) {
		t.Fatalf("Open(symlink escape) = %v, want ErrPathTraversal", err)
	}
	if _, err := st.Put(context.Background(), "escape.png", domain.MediaKindImage, samplePNG); !errors.Is(err, ErrPathTraversal) {
		t.Fatalf("Put(symlink escape) = %v, want ErrPathTraversal", err)
	}
}

func makePNGWithIHDR(w, h uint32) []byte {
	var buf bytes.Buffer
	buf.Write([]byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'})
	_ = binary.Write(&buf, binary.BigEndian, uint32(13))
	buf.WriteString("IHDR")
	_ = binary.Write(&buf, binary.BigEndian, w)
	_ = binary.Write(&buf, binary.BigEndian, h)
	buf.Write([]byte{8, 2, 0, 0, 0}) // bit depth, color type, compression, filter, interlace
	_ = binary.Write(&buf, binary.BigEndian, uint32(0))
	return buf.Bytes()
}

func makeJPEGWithSOF(marker byte, w, h uint16) []byte {
	var buf bytes.Buffer
	buf.Write([]byte{0xff, 0xd8}) // SOI
	// APP0 segment.
	buf.Write([]byte{0xff, 0xe0, 0x00, 0x10})
	buf.Write([]byte("JFIF\x00\x01\x01\x00\x00\x01\x00\x01\x00\x00"))
	// Fill byte before SOF.
	buf.Write([]byte{0xff, 0xff, marker})
	// Length = 8 (2 len + 1 precision + 2 height + 2 width + 1 components).
	_ = binary.Write(&buf, binary.BigEndian, uint16(8))
	buf.WriteByte(8) // precision
	_ = binary.Write(&buf, binary.BigEndian, h)
	_ = binary.Write(&buf, binary.BigEndian, w)
	buf.WriteByte(1) // 1 component
	buf.Write([]byte{0xff, 0xd9})
	return buf.Bytes()
}

func makeWebPVP8(w, h uint16) []byte {
	payload := []byte{
		0x30, 0x01, 0x00, // keyframe tag (bit 0 == 0)
		0x9d, 0x01, 0x2a, // VP8 start code
		0, 0, 0, 0,
	}
	binary.LittleEndian.PutUint16(payload[6:8], w&0x3fff)
	binary.LittleEndian.PutUint16(payload[8:10], h&0x3fff)
	var buf bytes.Buffer
	buf.WriteString("RIFF")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(4+8+len(payload)))
	buf.WriteString("WEBP")
	buf.WriteString("VP8 ")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(len(payload)))
	buf.Write(payload)
	return buf.Bytes()
}

func makeWebPVP8L(w, h uint32) []byte {
	bits := ((w - 1) & 0x3fff) | (((h - 1) & 0x3fff) << 14)
	payload := make([]byte, 5)
	payload[0] = 0x2f
	binary.LittleEndian.PutUint32(payload[1:5], bits)
	var buf bytes.Buffer
	buf.WriteString("RIFF")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(4+8+len(payload)+1))
	buf.WriteString("WEBP")
	buf.WriteString("VP8L")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(len(payload)))
	buf.Write(payload)
	buf.WriteByte(0) // padding byte for odd chunk size
	return buf.Bytes()
}

func makeWebPVP8X(w, h uint32) []byte {
	payload := make([]byte, 10)
	wm1 := w - 1
	hm1 := h - 1
	payload[4] = byte(wm1)
	payload[5] = byte(wm1 >> 8)
	payload[6] = byte(wm1 >> 16)
	payload[7] = byte(hm1)
	payload[8] = byte(hm1 >> 8)
	payload[9] = byte(hm1 >> 16)
	var buf bytes.Buffer
	buf.WriteString("RIFF")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(4+8+len(payload)))
	buf.WriteString("WEBP")
	buf.WriteString("VP8X")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(len(payload)))
	buf.Write(payload)
	return buf.Bytes()
}

func makeWAV(sampleRate uint32, channels, bitsPerSample uint16, pcmBytes int) []byte {
	byteRate := sampleRate * uint32(channels) * uint32(bitsPerSample) / 8
	blockAlign := channels * bitsPerSample / 8
	var buf bytes.Buffer
	buf.WriteString("RIFF")
	totalPayload := 4 + (8 + 16) + (8 + 3 + 1) + (8 + pcmBytes)
	_ = binary.Write(&buf, binary.LittleEndian, uint32(totalPayload))
	buf.WriteString("WAVE")
	// fmt chunk
	buf.WriteString("fmt ")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(16))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(1)) // PCM
	_ = binary.Write(&buf, binary.LittleEndian, channels)
	_ = binary.Write(&buf, binary.LittleEndian, sampleRate)
	_ = binary.Write(&buf, binary.LittleEndian, byteRate)
	_ = binary.Write(&buf, binary.LittleEndian, blockAlign)
	_ = binary.Write(&buf, binary.LittleEndian, bitsPerSample)
	// Odd-sized metadata chunk to exercise RIFF padding.
	buf.WriteString("JUNK")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(3))
	buf.Write([]byte{'a', 'b', 'c', 0})
	// data chunk
	buf.WriteString("data")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(pcmBytes))
	buf.Write(make([]byte, pcmBytes))
	return buf.Bytes()
}

func makeMP4WithMVHD(brand string, version byte, timescale uint32, duration uint64) []byte {
	var ftyp bytes.Buffer
	ftyp.WriteString("ftyp")
	ftyp.WriteString(brand)
	ftyp.Write([]byte{0, 0, 0, 0})

	var mvhd bytes.Buffer
	mvhd.WriteByte(version)
	mvhd.Write([]byte{0, 0, 0}) // flags
	if version == 0 {
		_ = binary.Write(&mvhd, binary.BigEndian, uint32(0)) // creation
		_ = binary.Write(&mvhd, binary.BigEndian, uint32(0)) // mod
		_ = binary.Write(&mvhd, binary.BigEndian, timescale)
		_ = binary.Write(&mvhd, binary.BigEndian, uint32(duration))
	} else {
		_ = binary.Write(&mvhd, binary.BigEndian, uint64(0)) // creation
		_ = binary.Write(&mvhd, binary.BigEndian, uint64(0)) // mod
		_ = binary.Write(&mvhd, binary.BigEndian, timescale)
		_ = binary.Write(&mvhd, binary.BigEndian, duration)
	}

	var out bytes.Buffer
	_ = binary.Write(&out, binary.BigEndian, uint32(4+ftyp.Len()))
	out.Write(ftyp.Bytes())

	mvhdBoxLen := uint32(8 + mvhd.Len())
	moovBoxLen := uint32(8 + mvhdBoxLen)
	_ = binary.Write(&out, binary.BigEndian, moovBoxLen)
	out.WriteString("moov")
	_ = binary.Write(&out, binary.BigEndian, mvhdBoxLen)
	out.WriteString("mvhd")
	out.Write(mvhd.Bytes())
	return out.Bytes()
}

func TestInspectMediaRejectsUnsafeMarkupAndSVG(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	st, err := NewLocalStorage(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	payloads := []struct {
		name string
		data []byte
	}{
		{"svg", []byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`)},
		{"svg-whitespace-case", []byte("  \r\n\t<SVG width='10' height='10'></SVG>")},
		{"svg-bom", append([]byte{0xef, 0xbb, 0xbf}, []byte(`<svg onload=alert(1)>`)...)},
		{"xml-svg", []byte(`<?xml version="1.0" encoding="UTF-8"?><svg xmlns="http://www.w3.org/2000/svg"></svg>`)},
		{"xml-comment-svg", []byte(`<?xml version="1.0"?><!-- comment --><svg></svg>`)},
		{"doctype-html", []byte(`<!DOCTYPE html><html><body>xss</body></html>`)},
		{"doctype-spaces-html", []byte(`<!doctype   html><script>alert(1)</script>`)},
		{"html", []byte(`<html><head></head><body>hi</body></html>`)},
		{"script", []byte(`<script>alert(1)</script>`)},
		{"iframe", []byte(`<iframe src="https://evil.example"></iframe>`)},
	}

	for _, tc := range payloads {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := InspectMedia(tc.data); !errors.Is(err, ErrUnsafeMedia) {
				t.Fatalf("InspectMedia(%s) = %v, want ErrUnsafeMedia", tc.name, err)
			}
			if _, err := st.Put(ctx, tc.name+".bin", domain.MediaKindImage, tc.data); !errors.Is(err, ErrUnsafeMedia) {
				t.Fatalf("Put(%s) = %v, want ErrUnsafeMedia", tc.name, err)
			}
		})
	}
}

func TestInspectMediaRejectsDecompressionBombs(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	st, err := NewLocalStorage(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	bombs := []struct {
		name string
		data []byte
	}{
		{"png-20000x20000", makePNGWithIHDR(20000, 20000)},
		{"png-12000x12000-pixels", makePNGWithIHDR(12000, 12000)},
		{"png-20000x1-dim", makePNGWithIHDR(20000, 1)},
		{"webp-vp8x-20000x20000", makeWebPVP8X(20000, 20000)},
		{"jpeg-sof0-12000x12000", makeJPEGWithSOF(0xc0, 12000, 12000)},
	}

	for _, tc := range bombs {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := InspectMedia(tc.data); !errors.Is(err, ErrUnsafeMedia) {
				t.Fatalf("InspectMedia(%s) = %v, want ErrUnsafeMedia", tc.name, err)
			}
			if _, err := st.Put(ctx, tc.name+".bin", domain.MediaKindImage, tc.data); !errors.Is(err, ErrUnsafeMedia) {
				t.Fatalf("Put(%s) = %v, want ErrUnsafeMedia", tc.name, err)
			}
		})
	}

	// Boundary: 10000x10000 == MaxImagePixels should be accepted.
	okBoundary := makePNGWithIHDR(10000, 10000)
	meta, err := InspectMedia(okBoundary)
	if err != nil {
		t.Fatalf("InspectMedia(10000x10000) unexpected error: %v", err)
	}
	if meta.Width != 10000 || meta.Height != 10000 {
		t.Fatalf("got %dx%d, want 10000x10000", meta.Width, meta.Height)
	}
}

func TestInspectMediaEmptyAndTruncatedSafe(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		data []byte
	}{
		{"nil", nil},
		{"empty", []byte{}},
		{"1byte", []byte{0x89}},
		{"2bytes", []byte{0xff, 0xd8}},
	} {
		if _, err := InspectMedia(tc.data); !errors.Is(err, ErrInvalidMedia) {
			t.Fatalf("InspectMedia(%s) = %v, want ErrInvalidMedia", tc.name, err)
		}
	}

	// Every prefix of valid PNG/JPEG/GIF/WebP/WAV/MP4 must not panic.
	fixtures := []struct {
		name string
		data []byte
	}{
		{"png", makePNGWithIHDR(64, 32)},
		{"jpeg", makeJPEGWithSOF(0xc2, 64, 32)},
		{"gif", []byte("GIF89a\x10\x00\x20\x00\x00\x00\x00;")},
		{"webp-vp8", makeWebPVP8(64, 32)},
		{"webp-vp8l", makeWebPVP8L(64, 32)},
		{"webp-vp8x", makeWebPVP8X(64, 32)},
		{"wav", makeWAV(8000, 1, 16, 4000)},
		{"mp4-v0", makeMP4WithMVHD("isom", 0, 1000, 3500)},
		{"mp4-v1", makeMP4WithMVHD("isom", 1, 90000, 180000)},
	}
	for _, f := range fixtures {
		t.Run(f.name, func(t *testing.T) {
			for i := 0; i < len(f.data); i++ {
				_, _ = InspectMedia(f.data[:i])
			}
		})
	}
}

func TestInspectMediaAndPutMetadata(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	st, err := NewLocalStorage(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	// Real encoded PNG.
	var pngBuf bytes.Buffer
	img := image.NewRGBA(image.Rect(0, 0, 137, 89))
	img.Set(0, 0, color.RGBA{R: 255, A: 255})
	if err := png.Encode(&pngBuf, img); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name       string
		key        string
		kind       domain.MediaKind
		data       []byte
		wantMIME   string
		wantWidth  int
		wantHeight int
		wantDurMS  int64
	}{
		{"png", "a.png", domain.MediaKindImage, pngBuf.Bytes(), "image/png", 137, 89, 0},
		{"jpeg-sof0", "a.jpg", domain.MediaKindImage, makeJPEGWithSOF(0xc0, 320, 240), "image/jpeg", 320, 240, 0},
		{"jpeg-sof2", "b.jpg", domain.MediaKindImage, makeJPEGWithSOF(0xc2, 640, 480), "image/jpeg", 640, 480, 0},
		{"gif89a", "a.gif", domain.MediaKindImage, []byte("GIF89a\x7b\x00\x2d\x00\x00\x00\x00;"), "image/gif", 123, 45, 0},
		{"gif87a", "b.gif", domain.MediaKindImage, []byte("GIF87a\x07\x00\x09\x00\x00\x00\x00;"), "image/gif", 7, 9, 0},
		{"webp-vp8", "a.webp", domain.MediaKindImage, makeWebPVP8(200, 150), "image/webp", 200, 150, 0},
		{"webp-vp8l", "b.webp", domain.MediaKindImage, makeWebPVP8L(321, 123), "image/webp", 321, 123, 0},
		{"webp-vp8x", "c.webp", domain.MediaKindImage, makeWebPVP8X(1024, 768), "image/webp", 1024, 768, 0},
		{"wav", "a.wav", domain.MediaKindAudio, makeWAV(8000, 1, 16, 12000), "audio/wav", 0, 0, 750},
		{"mp4-v0", "a.mp4", domain.MediaKindVideo, makeMP4WithMVHD("isom", 0, 1000, 4250), "video/mp4", 0, 0, 4250},
		{"mp4-v1", "b.mp4", domain.MediaKindVideo, makeMP4WithMVHD("isom", 1, 90000, 180000), "video/mp4", 0, 0, 2000},
		{"m4a-v0", "a.m4a", domain.MediaKindAudio, makeMP4WithMVHD("M4A ", 0, 48000, 72000), "audio/mp4", 0, 0, 1500},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			meta, err := InspectMedia(tc.data)
			if err != nil {
				t.Fatalf("InspectMedia: %v", err)
			}
			if meta.Kind != tc.kind || meta.MIMEType != tc.wantMIME ||
				meta.Width != tc.wantWidth || meta.Height != tc.wantHeight ||
				meta.DurationMS != tc.wantDurMS {
				t.Fatalf("InspectMedia = %+v, want kind=%s mime=%s %dx%d dur=%d",
					meta, tc.kind, tc.wantMIME, tc.wantWidth, tc.wantHeight, tc.wantDurMS)
			}

			sf, err := st.Put(ctx, tc.key, tc.kind, tc.data)
			if err != nil {
				t.Fatalf("Put: %v", err)
			}
			if sf.Width != tc.wantWidth || sf.Height != tc.wantHeight || sf.DurationMS != tc.wantDurMS {
				t.Fatalf("StoredFile = %+v, want %dx%d dur=%d", sf, tc.wantWidth, tc.wantHeight, tc.wantDurMS)
			}
		})
	}
}

func TestLocalStorageSweepOrphans(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	st, err := NewLocalStorage(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	staleTime := time.Now().Add(-2 * time.Hour)

	// 1. Referenced stale file -> must be kept.
	if _, err := st.Put(ctx, "2026/12/keep.png", domain.MediaKindImage, sampleGIF); err != nil {
		t.Fatal(err)
	}
	keepPath, _ := st.Path("2026/12/keep.png")
	if err := os.Chtimes(keepPath, staleTime, staleTime); err != nil {
		t.Fatal(err)
	}

	// 2. Stale orphan file in its own nested dir -> file and empty dirs must be removed.
	if _, err := st.Put(ctx, "2025/01/orphan.gif", domain.MediaKindImage, sampleGIF); err != nil {
		t.Fatal(err)
	}
	orphanPath, _ := st.Path("2025/01/orphan.gif")
	if err := os.Chtimes(orphanPath, staleTime, staleTime); err != nil {
		t.Fatal(err)
	}

	// 3. Stale .tmp-* file -> must be removed even if present in validKeys.
	tmpStale := filepath.Join(dir, "media", "2026", "12", ".tmp-stale123")
	if err := os.WriteFile(tmpStale, []byte("partial"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(tmpStale, staleTime, staleTime); err != nil {
		t.Fatal(err)
	}

	// 4. Fresh orphan file -> must be kept.
	if _, err := st.Put(ctx, "2026/12/fresh-orphan.gif", domain.MediaKindImage, sampleGIF); err != nil {
		t.Fatal(err)
	}
	freshOrphanPath, _ := st.Path("2026/12/fresh-orphan.gif")

	// 5. Fresh .tmp-* file -> must be kept.
	tmpFresh := filepath.Join(dir, "media", "2026", "12", ".tmp-fresh456")
	if err := os.WriteFile(tmpFresh, []byte("inflight"), 0o600); err != nil {
		t.Fatal(err)
	}

	// 6. Optional symlink escaping root -> must not delete target or escape.
	outside := t.TempDir()
	outsideFile := filepath.Join(outside, "outside.png")
	if err := os.WriteFile(outsideFile, sampleGIF, 0o600); err != nil {
		t.Fatal(err)
	}
	_ = os.Chtimes(outsideFile, staleTime, staleTime)
	_ = os.Symlink(outsideFile, filepath.Join(dir, "media", "escape-link.png"))

	validKeys := map[string]struct{}{
		"2026/12/keep.png":      {},
		"2026/12/.tmp-stale123": {},
	}

	deleted, err := st.SweepOrphans(ctx, validKeys, time.Hour)
	if err != nil {
		t.Fatalf("SweepOrphans: %v", err)
	}
	if deleted != 2 {
		t.Fatalf("SweepOrphans deleted = %d, want 2", deleted)
	}

	for _, mustExist := range []string{keepPath, freshOrphanPath, tmpFresh, outsideFile} {
		if _, err := os.Stat(mustExist); err != nil {
			t.Fatalf("expected %s to remain, got err: %v", mustExist, err)
		}
	}
	for _, mustGone := range []string{orphanPath, tmpStale, filepath.Join(dir, "media", "2025", "01"), filepath.Join(dir, "media", "2025")} {
		if _, err := os.Stat(mustGone); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("expected %s to be deleted, got err: %v", mustGone, err)
		}
	}

	// Zero olderThan uses default safety guard so fresh orphan is untouched.
	deleted2, err := st.SweepOrphans(ctx, validKeys, 0)
	if err != nil {
		t.Fatalf("SweepOrphans(0): %v", err)
	}
	if deleted2 != 0 {
		t.Fatalf("SweepOrphans(0) deleted = %d, want 0", deleted2)
	}
}

func TestLocalStorageReadDefaultsToMaxOpenBytes(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, err := NewLocalStorage(t.TempDir(), SizeLimits{
		MaxImageBytes: 1024,
		MaxVideoBytes: 4096,
		MaxAudioBytes: 2048,
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := st.maxOpenBytes(); got != 4096 {
		t.Fatalf("maxOpenBytes() = %d, want 4096", got)
	}

	// Write a valid file larger than maxOpenBytes directly into storage root.
	full, err := st.Path("oversize.bin")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, bytes.Repeat([]byte("a"), 5000), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Read(ctx, "oversize.bin", 0); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("Read(maxBytes=0) err = %v, want ErrTooLarge", err)
	}
	if _, err := st.Read(ctx, "oversize.bin", -1); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("Read(maxBytes=-1) err = %v, want ErrTooLarge", err)
	}
	// Smaller file within maxOpenBytes succeeds with maxBytes <= 0.
	smallPath, err := st.Path("small.bin")
	if err != nil {
		t.Fatal(err)
	}
	want := bytes.Repeat([]byte("b"), 512)
	if err := os.WriteFile(smallPath, want, 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := st.Read(ctx, "small.bin", 0)
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("Read(small, 0) err=%v len=%d, want %d", err, len(got), len(want))
	}
}
