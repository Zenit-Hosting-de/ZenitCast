package publish

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func doStatus(t *testing.T, h *HTTP, handler http.HandlerFunc) error {
	t.Helper()
	srv := httptest.NewServer(handler)
	defer srv.Close()
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, srv.URL+"/api/webhooks/123/supersecrettoken", nil)
	_, err := h.Do(req, nil)
	return err
}

func asError(t *testing.T, err error) *Error {
	t.Helper()
	var e *Error
	if !errors.As(err, &e) {
		t.Fatalf("want *Error, got %T %v", err, err)
	}
	return e
}

func TestDoClassification(t *testing.T) {
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	h := NewHTTP(HTTPOptions{Now: func() time.Time { return now }})

	tests := []struct {
		name      string
		status    int
		header    map[string]string
		body      string
		transient bool
		code      string
		retry     time.Duration
	}{
		{"429 seconds", 429, map[string]string{"Retry-After": "7"}, "", true, CodeRateLimit, 7 * time.Second},
		{"429 date", 429, map[string]string{"Retry-After": now.Add(90 * time.Second).Format(http.TimeFormat)}, "", true, CodeRateLimit, 90 * time.Second},
		{"429 mastodon reset", 429, map[string]string{"X-RateLimit-Reset": now.Add(5 * time.Minute).Format(time.RFC3339)}, "", true, CodeRateLimit, 5 * time.Minute},
		{"429 discord body", 429, nil, `{"message":"You are being rate limited.","retry_after":1.5}`, true, CodeRateLimit, 1500 * time.Millisecond},
		{"429 discord reset-after", 429, map[string]string{"X-RateLimit-Reset-After": "2.25"}, "", true, CodeRateLimit, 2250 * time.Millisecond},
		{"500", 500, nil, "", true, CodeServer, 0},
		{"503 retry", 503, map[string]string{"Retry-After": "3"}, "", true, CodeServer, 3 * time.Second},
		{"401", 401, nil, `{"error":"The access token is invalid"}`, false, CodeAuth, 0},
		{"404", 404, nil, "", false, CodeNotFound, 0},
		{"422", 422, nil, `{"error":"Validation failed: Text is too long"}`, false, CodeRejected, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := doStatus(t, h, func(w http.ResponseWriter, r *http.Request) {
				for k, v := range tt.header {
					w.Header().Set(k, v)
				}
				w.WriteHeader(tt.status)
				_, _ = w.Write([]byte(tt.body))
			})
			e := asError(t, err)
			if IsTransient(err) != tt.transient || e.Code != tt.code || e.Status != tt.status {
				t.Fatalf("got transient=%v code=%s status=%d", IsTransient(err), e.Code, e.Status)
			}
			if d, _ := RetryAfter(err); d != tt.retry {
				t.Fatalf("retry after = %v, want %v", d, tt.retry)
			}
			if strings.Contains(err.Error(), "supersecrettoken") {
				t.Fatalf("token leaked: %v", err)
			}
		})
	}
}

func TestDoPlatformMessage(t *testing.T) {
	err := doStatus(t, DefaultHTTP(), func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(422)
		_, _ = w.Write([]byte(`{"error":"Text ist zu lang"}`))
	})
	if !strings.Contains(err.Error(), "Text ist zu lang") || !strings.Contains(err.Error(), "422") {
		t.Fatalf("got %v", err)
	}
}

func TestDoInvalidJSONIsPermanent(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("not json"))
	}))
	defer srv.Close()
	req, _ := http.NewRequest(http.MethodGet, srv.URL, nil)
	var out map[string]any
	_, err := DefaultHTTP().Do(req, &out)
	if e := asError(t, err); e.Code != CodeInvalidResponse || IsTransient(err) {
		t.Fatalf("got %v", err)
	}
}

func TestDoNetworkErrorRedactsURL(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	url := srv.URL
	srv.Close()
	req, _ := http.NewRequest(http.MethodPost, url+"/api/webhooks/42/topsecretvalue?wait=true", nil)
	_, err := NewHTTP(HTTPOptions{Timeout: 2 * time.Second}).Do(req, nil)
	if !IsTransient(err) || ErrorCode(err) != CodeNetwork {
		t.Fatalf("got %v", err)
	}
	if strings.Contains(err.Error(), "topsecretvalue") {
		t.Fatalf("secret leaked: %v", err)
	}
}

func TestDoTimeout(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(2 * time.Second):
		case <-r.Context().Done():
		}
	}))
	defer srv.Close()
	req, _ := http.NewRequest(http.MethodGet, srv.URL, nil)
	_, err := NewHTTP(HTTPOptions{Timeout: 100 * time.Millisecond}).Do(req, nil)
	if !IsTransient(err) {
		t.Fatalf("got %v", err)
	}
}

func TestDoNoRedirects(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "https://evil.invalid/", http.StatusFound)
	}))
	defer srv.Close()
	req, _ := http.NewRequest(http.MethodGet, srv.URL, nil)
	_, err := DefaultHTTP().Do(req, nil)
	if err == nil || IsTransient(err) {
		t.Fatalf("redirect must fail permanently, got %v", err)
	}
}

func TestRedact(t *testing.T) {
	s := Redact("POST https://discord.com/api/webhooks/123/abcDEF-_x failed; Authorization: Bearer abcdefghijk; ?access_token=zzz&x=1 mysecret",
		"mysecret")
	for _, leak := range []string{"abcDEF", "abcdefghijk", "zzz", "mysecret"} {
		if strings.Contains(s, leak) {
			t.Fatalf("%q leaked in %q", leak, s)
		}
	}
	if got := RedactURL("https://discord.com/api/webhooks/1/x?wait=true"); got != "https://discord.com/…" {
		t.Fatalf("RedactURL = %q", got)
	}
	if got := RedactURL("::"); got != Redacted {
		t.Fatalf("RedactURL invalid = %q", got)
	}
}

func TestIsTransient(t *testing.T) {
	if IsTransient(nil) || IsTransient(errors.New("x")) {
		t.Fatal("plain errors are permanent")
	}
	if !IsTransient(context.DeadlineExceeded) {
		t.Fatal("deadline is transient")
	}
	wrapped := errors.Join(errors.New("ctx"), Transient(CodeServer, "x", nil))
	if !IsTransient(wrapped) {
		t.Fatal("wrapped transient")
	}
}
