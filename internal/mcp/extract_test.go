package mcp

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/netguard"
)

func minimalPNGBytes() []byte {
	return []byte{
		0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a,
		0x00, 0x00, 0x00, 0x0d, 'I', 'H', 'D', 'R',
		0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x01,
		0x08, 0x02, 0x00, 0x00, 0x00, 0x90, 0x77, 0x53, 0xde,
	}
}

func minimalWAVBytes() []byte {
	b := make([]byte, 44)
	copy(b[0:4], "RIFF")
	copy(b[8:12], "WAVE")
	copy(b[12:16], "fmt ")
	copy(b[36:40], "data")
	return b
}

func minimalMP4Bytes() []byte {
	b := make([]byte, 24)
	copy(b[4:8], "ftyp")
	copy(b[8:12], "isom")
	return b
}

func TestExtractBase64ImageAndAudio(t *testing.T) {
	png := minimalPNGBytes()
	wav := minimalWAVBytes()
	raw, _ := json.Marshal(map[string]any{
		"content": []map[string]any{
			{"type": "text", "text": "generated assets"},
			{"type": "image", "data": base64.StdEncoding.EncodeToString(png), "mimeType": "image/png", "name": "pic.png"},
			{"type": "audio", "data": "data:audio/wav;base64," + base64.StdEncoding.EncodeToString(wav), "mimeType": "audio/wav"},
		},
	})

	res, err := extractCallResult(context.Background(), raw, nil, DefaultMaxMediaBytes, nil)
	if err != nil {
		t.Fatalf("extractCallResult failed: %v", err)
	}
	if res.Text != "generated assets" {
		t.Fatalf("unexpected text: %q", res.Text)
	}
	if len(res.Media) != 2 {
		t.Fatalf("expected 2 media items, got %d", len(res.Media))
	}
	if res.Media[0].Kind != "image" || res.Media[0].MIMEType != "image/png" || res.Media[0].Filename != "pic.png" {
		t.Fatalf("unexpected media[0]: %+v", res.Media[0])
	}
	if res.Media[1].Kind != "audio" || res.Media[1].MIMEType != "audio/wav" {
		t.Fatalf("unexpected media[1]: %+v", res.Media[1])
	}
}

func TestExtractJSONURLsAndResourceLinks(t *testing.T) {
	png := minimalPNGBytes()
	mp4 := minimalMP4Bytes()
	wav := minimalWAVBytes()

	mediaSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/a.png":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(png)
		case "/b.mp4":
			w.Header().Set("Content-Type", "video/mp4")
			_, _ = w.Write(mp4)
		case "/c.wav":
			w.Header().Set("Content-Type", "audio/wav")
			_, _ = w.Write(wav)
		default:
			http.NotFound(w, r)
		}
	}))
	defer mediaSrv.Close()

	jsonText, _ := json.Marshal(map[string]any{
		"image_url": mediaSrv.URL + "/a.png?sig=SECRET_QUERY_TOKEN",
		"videos":    []string{mediaSrv.URL + "/b.mp4"},
	})
	raw, _ := json.Marshal(map[string]any{
		"content": []map[string]any{
			{"type": "text", "text": string(jsonText)},
			{"type": "resource_link", "uri": mediaSrv.URL + "/c.wav", "mimeType": "audio/wav"},
			{"type": "resource", "resource": map[string]any{
				"uri":      "file:///tmp/inline.png",
				"mimeType": "image/png",
				"blob":     base64.StdEncoding.EncodeToString(png),
			}},
		},
	})

	res, err := extractCallResult(context.Background(), raw, mediaSrv.Client(), DefaultMaxMediaBytes, []string{"SECRET_QUERY_TOKEN"})
	if err != nil {
		t.Fatalf("extractCallResult failed: %v", err)
	}
	if len(res.Media) != 4 {
		t.Fatalf("expected 4 media items, got %d", len(res.Media))
	}
	if strings.Contains(res.Media[0].SourceURL, "SECRET_QUERY_TOKEN") {
		t.Fatalf("SourceURL leaked query token: %q", res.Media[0].SourceURL)
	}
	if res.Media[0].MIMEType != "image/png" || res.Media[1].MIMEType != "video/mp4" || res.Media[2].MIMEType != "audio/wav" || res.Media[3].MIMEType != "image/png" {
		t.Fatalf("unexpected MIME types: %+v", res.Media)
	}
}

func TestExtractRejectsMismatchedMagicBytes(t *testing.T) {
	htmlBytes := []byte("<html><body>not an image</body></html>")
	raw, _ := json.Marshal(map[string]any{
		"content": []map[string]any{
			{"type": "image", "data": base64.StdEncoding.EncodeToString(htmlBytes), "mimeType": "image/png"},
		},
	})
	if _, err := extractCallResult(context.Background(), raw, nil, DefaultMaxMediaBytes, nil); !errors.Is(err, ErrInvalidResponse) {
		t.Fatalf("expected ErrInvalidResponse for HTML disguised as PNG, got %v", err)
	}

	// Valid WAV bytes claiming to be image/png.
	raw2, _ := json.Marshal(map[string]any{
		"content": []map[string]any{
			{"type": "image", "data": base64.StdEncoding.EncodeToString(minimalWAVBytes()), "mimeType": "image/png"},
		},
	})
	if _, err := extractCallResult(context.Background(), raw2, nil, DefaultMaxMediaBytes, nil); !errors.Is(err, ErrInvalidResponse) {
		t.Fatalf("expected ErrInvalidResponse for WAV disguised as image, got %v", err)
	}
}

func TestExtractEnforcesSizeCapAndNetguard(t *testing.T) {
	png := minimalPNGBytes()
	raw, _ := json.Marshal(map[string]any{
		"content": []map[string]any{
			{"type": "image", "data": base64.StdEncoding.EncodeToString(png), "mimeType": "image/png"},
		},
	})
	if _, err := extractCallResult(context.Background(), raw, nil, 10, nil); !errors.Is(err, ErrMediaTooLarge) {
		t.Fatalf("expected ErrMediaTooLarge for base64, got %v", err)
	}

	mediaSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(png)
	}))
	defer mediaSrv.Close()

	urlRaw, _ := json.Marshal(map[string]any{
		"content": []map[string]any{
			{"type": "text", "text": `{"image_url":"` + mediaSrv.URL + `/img.png"}`},
		},
	})
	if _, err := extractCallResult(context.Background(), urlRaw, mediaSrv.Client(), 10, nil); !errors.Is(err, ErrMediaTooLarge) {
		t.Fatalf("expected ErrMediaTooLarge for download, got %v", err)
	}

	// Guarded client with allowPrivate=false MUST block loopback download.
	guarded := newGuardedHTTPClient(DefaultTimeout, false, nil)
	_, err := extractCallResult(context.Background(), urlRaw, guarded, DefaultMaxMediaBytes, nil)
	if err == nil || (!strings.Contains(err.Error(), netguard.ErrBlocked.Error()) && !errors.Is(err, netguard.ErrBlocked)) {
		t.Fatalf("expected netguard block for loopback media download, got %v", err)
	}
}
