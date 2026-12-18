package media

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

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
