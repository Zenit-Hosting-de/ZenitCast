package provider

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"image"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func setFastRetryBackoff(t *testing.T, d time.Duration) {
	t.Helper()
	prev := retryBaseBackoff
	retryBaseBackoff = d
	t.Cleanup(func() { retryBaseBackoff = prev })
}

func TestDoWithRetry_RetryAfterAndRecovery(t *testing.T) {
	setFastRetryBackoff(t, 5*time.Millisecond)
	var attempts atomic.Int32
	var seenBodies []string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		seenBodies = append(seenBodies, string(body))
		n := attempts.Add(1)
		if n == 1 {
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"error":"busy"}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()

	// Opt-in retryable POST replays exact body via req.GetBody.
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, srv.URL+"/job", bytes.NewReader([]byte(`{"prompt":"hi"}`)))
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	resp, err := doWithRetry(context.Background(), srv.Client(), req, true)
	if err != nil {
		t.Fatalf("doWithRetry error: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 after retry, got %d", resp.StatusCode)
	}
	if attempts.Load() != 2 {
		t.Fatalf("expected 2 attempts, got %d", attempts.Load())
	}
	if len(seenBodies) != 2 || seenBodies[0] != `{"prompt":"hi"}` || seenBodies[1] != `{"prompt":"hi"}` {
		t.Fatalf("POST body not replayed properly: %#v", seenBodies)
	}
}

func TestDoWithRetry_Exhausted429RedactsAndWraps(t *testing.T) {
	setFastRetryBackoff(t, 1*time.Millisecond)
	const secret = "sk-retry-secret-999999"
	var attempts atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts.Add(1)
		w.Header().Set("Retry-After", "0")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"error":"rate limit for ` + secret + `"}`))
	}))
	defer srv.Close()

	// GET is idempotent, so doJSONRequest retries maxHTTPRetries (2) times => 3 total attempts.
	_, _, err := doJSONRequest(context.Background(), srv.Client(), "testprov", http.MethodGet,
		srv.URL+"/status", map[string]string{"Authorization": "Bearer " + secret}, nil, 4096, secret)
	if !errors.Is(err, ErrRateLimited) {
		t.Fatalf("expected ErrRateLimited, got %v", err)
	}
	if strings.Contains(err.Error(), secret) {
		t.Fatalf("API key leaked in error: %v", err)
	}
	if attempts.Load() != 1+maxHTTPRetries {
		t.Fatalf("expected %d attempts, got %d", 1+maxHTTPRetries, attempts.Load())
	}
	var pe *ProviderError
	if !errors.As(err, &pe) || pe.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("expected ProviderError with status 429, got %#v", err)
	}
}

func TestDoWithRetry_Transient5xxAndNonRetryablePost(t *testing.T) {
	setFastRetryBackoff(t, 1*time.Millisecond)
	var getAttempts atomic.Int32
	var postAttempts atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/media.png":
			n := getAttempts.Add(1)
			if n == 1 {
				w.WriteHeader(http.StatusBadGateway)
				return
			}
			if n == 2 {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(testPNG)
		case "/create":
			postAttempts.Add(1)
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"error":"no retry on post"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	data, mime, err := downloadMedia(context.Background(), srv.Client(), srv.URL+"/media.png", 1<<20, KindImage)
	if err != nil || mime != "image/png" || len(data) == 0 {
		t.Fatalf("downloadMedia retry failed: mime=%q len=%d err=%v", mime, len(data), err)
	}
	if getAttempts.Load() != 3 {
		t.Fatalf("expected 3 GET attempts (502 -> 503 -> 200), got %d", getAttempts.Load())
	}

	_, _, err = doJSONRequest(context.Background(), srv.Client(), "testprov", http.MethodPost,
		srv.URL+"/create", nil, map[string]any{"p": "x"}, 4096)
	if !errors.Is(err, ErrRateLimited) {
		t.Fatalf("expected ErrRateLimited on POST, got %v", err)
	}
	if postAttempts.Load() != 1 {
		t.Fatalf("expected non-idempotent POST not to retry, got %d attempts", postAttempts.Load())
	}
}

func TestDoWithRetry_ContextCancelAbortsSleepImmediately(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "10")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer srv.Close()

	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(25 * time.Millisecond)
		cancel()
	}()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/slow", nil)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	start := time.Now()
	_, err = doWithRetry(ctx, srv.Client(), req, true)
	elapsed := time.Since(start)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
	if elapsed > 1*time.Second {
		t.Fatalf("expected prompt cancel abort, took %s", elapsed)
	}
}

func TestParseRetryAfter(t *testing.T) {
	cases := []struct {
		in     string
		want   time.Duration
		wantOK bool
	}{
		{"", 0, false},
		{"abc", 0, false},
		{"-5", 0, false},
		{"0", 0, true},
		{"3", 3 * time.Second, true},
		{"999999", maxRetryAfterWait, true},
	}
	for _, tc := range cases {
		got, ok := parseRetryAfter(tc.in)
		if ok != tc.wantOK || got != tc.want {
			t.Errorf("parseRetryAfter(%q) = (%s, %t), want (%s, %t)", tc.in, got, ok, tc.want, tc.wantOK)
		}
	}
}

func buildTestPNG(w, h int) []byte {
	var buf bytes.Buffer
	_ = png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, w, h)))
	return buf.Bytes()
}

func buildTestJPEG(sofMarker byte, w, h int) []byte {
	var buf bytes.Buffer
	// SOI
	buf.Write([]byte{0xff, 0xd8})
	// APP0 JFIF segment
	app0 := []byte{'J', 'F', 'I', 'F', 0x00, 0x01, 0x01, 0x00, 0x00, 0x01, 0x00, 0x01, 0x00, 0x00}
	buf.Write([]byte{0xff, 0xe0})
	_ = binary.Write(&buf, binary.BigEndian, uint16(len(app0)+2))
	buf.Write(app0)
	// Extra fill byte before SOF
	buf.WriteByte(0xff)
	buf.Write([]byte{0xff, sofMarker})
	// Length = 2 (len) + 1 (prec) + 2 (H) + 2 (W) + 1 (components) + 3 = 11
	_ = binary.Write(&buf, binary.BigEndian, uint16(11))
	buf.WriteByte(8)
	_ = binary.Write(&buf, binary.BigEndian, uint16(h))
	_ = binary.Write(&buf, binary.BigEndian, uint16(w))
	buf.Write([]byte{1, 1, 0x11, 0})
	// EOI
	buf.Write([]byte{0xff, 0xd9})
	return buf.Bytes()
}

func buildTestGIF(version string, w, h int) []byte {
	out := make([]byte, 13)
	copy(out[0:6], version)
	binary.LittleEndian.PutUint16(out[6:8], uint16(w))
	binary.LittleEndian.PutUint16(out[8:10], uint16(h))
	out[10] = 0x80
	return out
}

func buildTestWebPVP8(w, h int) []byte {
	payload := make([]byte, 10)
	payload[0] = 0x00 // keyframe bit = 0
	payload[3], payload[4], payload[5] = 0x9d, 0x01, 0x2a
	binary.LittleEndian.PutUint16(payload[6:8], uint16(w)|0x4000) // upper 2 scale bits masked off
	binary.LittleEndian.PutUint16(payload[8:10], uint16(h)|0x8000)
	return wrapRIFFWebP("VP8 ", payload)
}

func buildTestWebPVP8L(w, h int) []byte {
	payload := make([]byte, 5)
	payload[0] = 0x2f
	bits := uint32(w-1) | (uint32(h-1) << 14)
	binary.LittleEndian.PutUint32(payload[1:5], bits)
	return wrapRIFFWebP("VP8L", payload)
}

func buildTestWebPVP8X(w, h int) []byte {
	payload := make([]byte, 10)
	wm := uint32(w - 1)
	hm := uint32(h - 1)
	payload[4], payload[5], payload[6] = byte(wm), byte(wm>>8), byte(wm>>16)
	payload[7], payload[8], payload[9] = byte(hm), byte(hm>>8), byte(hm>>16)
	return wrapRIFFWebP("VP8X", payload)
}

func wrapRIFFWebP(chunkID string, payload []byte) []byte {
	var buf bytes.Buffer
	buf.WriteString("RIFF")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(4+8+len(payload)))
	buf.WriteString("WEBP")
	buf.WriteString(chunkID)
	_ = binary.Write(&buf, binary.LittleEndian, uint32(len(payload)))
	buf.Write(payload)
	return buf.Bytes()
}

func TestExtractImageDimensions(t *testing.T) {
	cases := []struct {
		name  string
		data  []byte
		wantW int
		wantH int
	}{
		{"png-1x1", testPNG, 1, 1},
		{"png-320x240", buildTestPNG(320, 240), 320, 240},
		{"jpeg-sof0", buildTestJPEG(0xc0, 640, 480), 640, 480},
		{"jpeg-sof2", buildTestJPEG(0xc2, 1920, 1080), 1920, 1080},
		{"gif87a", buildTestGIF("GIF87a", 128, 64), 128, 64},
		{"gif89a", buildTestGIF("GIF89a", 500, 300), 500, 300},
		{"webp-vp8", buildTestWebPVP8(800, 600), 800, 600},
		{"webp-vp8l", buildTestWebPVP8L(1024, 768), 1024, 768},
		{"webp-vp8x", buildTestWebPVP8X(2048, 1536), 2048, 1536},
		// Malformed / truncated inputs must return (0, 0) without panicking.
		{"empty", nil, 0, 0},
		{"png-truncated", testPNG[:16], 0, 0},
		{"png-bad-chunk", append([]byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 0, 0, 0, 13, 'B', 'A', 'D', 'C'}, make([]byte, 12)...), 0, 0},
		{"jpeg-truncated", []byte{0xff, 0xd8, 0xff, 0xc0, 0x00, 0x04}, 0, 0},
		{"jpeg-no-sof", []byte{0xff, 0xd8, 0xff, 0xda, 0x00, 0x02}, 0, 0},
		{"gif-truncated", []byte("GIF89a\x01\x00"), 0, 0},
		{"webp-vp8-truncated", wrapRIFFWebP("VP8 ", []byte{0, 0, 0}), 0, 0},
		{"webp-vp8l-badsig", wrapRIFFWebP("VP8L", []byte{0x00, 1, 2, 3, 4}), 0, 0},
		{"webp-vp8x-truncated", wrapRIFFWebP("VP8X", []byte{0, 0, 0, 0}), 0, 0},
		{"html", []byte("<html>not an image</html>"), 0, 0},
	}
	for _, tc := range cases {
		w, h := extractImageDimensions(tc.data)
		if w != tc.wantW || h != tc.wantH {
			t.Errorf("%s: extractImageDimensions() = (%d, %d), want (%d, %d)", tc.name, w, h, tc.wantW, tc.wantH)
		}
	}
}

func buildMP4WithMVHD(version byte, timescale uint32, duration uint64) []byte {
	ftyp := mp4Box("ftyp", []byte{'i', 's', 'o', 'm', 0, 0, 2, 0, 'i', 's', 'o', 'm'})
	var mvhdPayload []byte
	if version == 0 {
		mvhdPayload = make([]byte, 100)
		mvhdPayload[0] = 0
		binary.BigEndian.PutUint32(mvhdPayload[12:16], timescale)
		binary.BigEndian.PutUint32(mvhdPayload[16:20], uint32(duration))
	} else {
		mvhdPayload = make([]byte, 112)
		mvhdPayload[0] = version
		binary.BigEndian.PutUint32(mvhdPayload[20:24], timescale)
		binary.BigEndian.PutUint64(mvhdPayload[24:32], duration)
	}
	moov := mp4Box("moov", mp4Box("mvhd", mvhdPayload))
	var buf bytes.Buffer
	buf.Write(ftyp)
	buf.Write(moov)
	return buf.Bytes()
}

func TestExtractMediaDurationMS(t *testing.T) {
	// Odd-sized junk chunk before data chunk exercises RIFF word-alignment padding.
	wavWithJunk := func() []byte {
		base := buildMinimalWAV(16000, 1, 16, 8000) // 500ms
		var out bytes.Buffer
		out.Write(base[:36])
		out.WriteString("JUNK")
		_ = binary.Write(&out, binary.LittleEndian, uint32(3))
		out.Write([]byte{'a', 'b', 'c', 0}) // 3 bytes + 1 pad byte
		out.Write(base[36:])
		binary.LittleEndian.PutUint32(out.Bytes()[4:8], uint32(out.Len()-8))
		return out.Bytes()
	}()

	cases := []struct {
		name string
		data []byte
		want int64
	}{
		{"wav-250ms", buildMinimalWAV(16000, 1, 16, 4000), 250},
		{"wav-1000ms", buildMinimalWAV(16000, 1, 16, 16000), 1000},
		{"wav-with-odd-junk-500ms", wavWithJunk, 500},
		{"mp4-stub-1000ms", testMP4, 1000},
		{"mp4-mvhd-v0-2500ms", buildMP4WithMVHD(0, 90000, 225000), 2500},
		{"mp4-mvhd-v1-7500ms", buildMP4WithMVHD(1, 1000, 7500), 7500},
		// Malformed / edge cases must return 0 safely.
		{"empty", nil, 0},
		{"wav-truncated", buildMinimalWAV(16000, 1, 16, 4000)[:20], 0},
		{"mp4-zero-timescale", buildMP4WithMVHD(0, 0, 1000), 0},
		{"mp4-unknown-v0", buildMP4WithMVHD(0, 1000, 0xffffffff), 0},
		{"mp4-unknown-v1", buildMP4WithMVHD(1, 1000, 0xffffffffffffffff), 0},
		{"mp4-bad-box-size", []byte{0xff, 0xff, 0xff, 0xff, 'f', 't', 'y', 'p', 'i', 's', 'o', 'm'}, 0},
		{"mp4-truncated-mvhd", append(mp4Box("ftyp", []byte("isom\x00\x00\x00\x00isom")), mp4Box("moov", mp4Box("mvhd", []byte{1, 0, 0, 0, 0, 0, 0, 0}))...), 0},
		{"mp4-unknown-version", buildMP4WithMVHD(2, 1000, 1000), 0},
	}
	for _, tc := range cases {
		if got := extractMediaDurationMS(tc.data); got != tc.want {
			t.Errorf("%s: extractMediaDurationMS() = %d, want %d", tc.name, got, tc.want)
		}
	}
}

func TestEnrichOutput(t *testing.T) {
	imgOut := Output{Kind: KindImage, Data: buildTestPNG(120, 80), Provider: "openart", Model: "flux-1.1-pro"}
	enrichOutput(&imgOut)
	if imgOut.MIMEType != "image/png" || imgOut.Extension != ".png" || imgOut.Width != 120 || imgOut.Height != 80 {
		t.Fatalf("unexpected enriched image output: %+v", imgOut)
	}
	if imgOut.CostHint != "openart:flux-1.1-pro" {
		t.Fatalf("unexpected CostHint: %q", imgOut.CostHint)
	}

	audOut := Output{Kind: KindAudio, Data: buildMinimalWAV(16000, 1, 16, 4000), Provider: "stub", Model: "stub-audio-v1"}
	enrichOutput(&audOut)
	if audOut.DurationMS != 250 || audOut.CostHint != "stub:free" {
		t.Fatalf("unexpected enriched audio output: %+v", audOut)
	}

	// Existing fields must not be overwritten.
	preset := Output{Kind: KindImage, Data: buildTestPNG(120, 80), Width: 512, Height: 512, CostHint: "custom-hint"}
	enrichOutput(&preset)
	if preset.Width != 512 || preset.Height != 512 || preset.CostHint != "custom-hint" {
		t.Fatalf("enrichOutput overwrote preset fields: %+v", preset)
	}
}
