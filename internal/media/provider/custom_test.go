package provider

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestCustomProviderSyncAsyncAndBinary(t *testing.T) {
	const apiKey = "custom-local-secret-42"
	var polls atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Comfy-Key") != "Token "+apiKey {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":"bad token ` + r.Header.Get("X-Comfy-Key") + `"}`))
			return
		}
		switch r.URL.Path {
		case "/generate/image":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"image_base64": base64.StdEncoding.EncodeToString(testPNG),
			})
		case "/generate/video":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"job_id": "j9", "status": "running"})
		case "/status/j9":
			if polls.Add(1) < 2 {
				_ = json.NewEncoder(w).Encode(map[string]any{"status": "running"})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"status": "done", "output_url": "http://" + r.Host + "/out.mp4"})
		case "/out.mp4":
			w.Header().Set("Content-Type", "video/mp4")
			_, _ = w.Write(testMP4)
		case "/generate/audio":
			w.Header().Set("Content-Type", "audio/wav")
			_, _ = w.Write(testWAV)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	p := NewCustom(ProviderConfig{
		BaseURL:      srv.URL,
		APIKey:       apiKey,
		AllowPrivate: true,
		Extra: map[string]any{
			"authHeader": "X-Comfy-Key",
			"authPrefix": "Token",
		},
	}, WithHTTPClient(srv.Client()), WithPollConfig(fastPoll()))

	// Sync base64 image
	img, err := p.GenerateImage(context.Background(), ImageRequest{Prompt: "studio"})
	if err != nil || img.MIMEType != "image/png" {
		t.Fatalf("custom image failed: %+v err=%v", img, err)
	}

	// Async polled video
	vid, err := p.GenerateVideo(context.Background(), VideoRequest{Prompt: "spin", SourceImage: testPNG})
	if err != nil || vid.MIMEType != "video/mp4" || polls.Load() < 2 {
		t.Fatalf("custom video failed: %+v err=%v polls=%d", vid, err, polls.Load())
	}

	// Direct binary audio response
	aud, err := p.GenerateAudio(context.Background(), AudioRequest{Text: "test"})
	if err != nil || aud.MIMEType != "audio/wav" {
		t.Fatalf("custom binary audio failed: %+v err=%v", aud, err)
	}

	// Unauthorized error redacts API key
	bad := NewCustom(ProviderConfig{BaseURL: srv.URL, APIKey: "wrong-key-999", Extra: map[string]any{"authHeader": "X-Comfy-Key"}},
		WithHTTPClient(srv.Client()))
	_, err = bad.GenerateImage(context.Background(), ImageRequest{Prompt: "x"})
	if err == nil || strings.Contains(err.Error(), "wrong-key-999") || !strings.Contains(err.Error(), "[REDACTED]") {
		t.Fatalf("expected redacted auth error containing [REDACTED], got: %v", err)
	}

	// Missing base URL -> ErrNotConfigured
	unconf := NewCustom(ProviderConfig{})
	_, err = unconf.GenerateImage(context.Background(), ImageRequest{Prompt: "x"})
	if !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("expected ErrNotConfigured, got %v", err)
	}
}

func TestCustomJobIDValidationAndEscaping(t *testing.T) {
	var lastURI atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"status":"pending","job_id":"` + body["prompt"].(string) + `"}`))
			return
		}
		lastURI.Store(r.URL.RequestURI())
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"done","b64_json":"` + base64.StdEncoding.EncodeToString(testPNG) + `"}`))
	}))
	defer srv.Close()

	p := NewCustom(ProviderConfig{BaseURL: srv.URL, Extra: map[string]any{"statusPath": "/jobs/{id}?ref={id}"}},
		WithHTTPClient(srv.Client()), WithPollConfig(fastPoll()))

	for _, bad := range []string{".", "..", "   "} {
		if _, err := p.GenerateImage(context.Background(), ImageRequest{Prompt: bad}); !errors.Is(err, ErrInvalidResponse) {
			t.Fatalf("expected ErrInvalidResponse for bad jobID %q, got %v", bad, err)
		}
	}
	if _, err := p.GenerateImage(context.Background(), ImageRequest{Prompt: "a/b c"}); err != nil {
		t.Fatalf("expected escaped jobID to succeed, got %v", err)
	}
	got, _ := lastURI.Load().(string)
	if got != "/jobs/a%2Fb%20c?ref=a%2Fb+c" {
		t.Fatalf("unexpected escaped poll URI: %q", got)
	}
}
