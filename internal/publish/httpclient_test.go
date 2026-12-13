package publish

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

// TestMain lets the client reach httptest servers on loopback; the tests of
// the address guard switch it back on.
func TestMain(m *testing.M) {
	TestingAllowInternalAddresses.Store(true)
	os.Exit(m.Run())
}

// withAddressGuard turns the production address guard on for one test.
func withAddressGuard(t *testing.T) {
	t.Helper()
	TestingAllowInternalAddresses.Store(false)
	t.Cleanup(func() { TestingAllowInternalAddresses.Store(true) })
}

// Account URLs pointing at the server itself or the cloud metadata
// endpoint are refused before a connection is made, with a permanent error.
func TestDoRefusesInternalAddresses(t *testing.T) {
	var hits int
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hits++ }))
	defer srv.Close()
	withAddressGuard(t)
	h := NewHTTP(HTTPOptions{DialTimeout: 2 * time.Second})
	for _, u := range []string{
		"https://127.0.0.1/api/v1/statuses",
		"http://169.254.169.254/latest/meta-data/",
		"http://0.0.0.0/",
		srv.URL + "/api/webhooks/123/supersecrettoken",
	} {
		req, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, u, nil)
		_, err := h.Do(req, nil)
		var e *Error
		if !errors.As(err, &e) || e.Code != CodeInvalidAccount || IsTransient(err) ||
			e.Message != "Die Adresse des Servers ist nicht erlaubt (lokale oder interne Adresse)." {
			t.Fatalf("%s: err = %#v", u, err)
		}
		if strings.Contains(err.Error(), "supersecrettoken") {
			t.Fatalf("token leaked: %v", err)
		}
	}
	if hits != 0 {
		t.Fatalf("internal server got %d requests", hits)
	}
}

// Public and private addresses pass the guard: self-hosted instances on a
// LAN must keep working.
func TestCheckAddrAllowsPublicAndPrivate(t *testing.T) {
	withAddressGuard(t)
	for _, a := range []string{"93.184.216.34", "2606:2800:220:1::", "10.0.0.5", "192.168.1.10", "fd12::1"} {
		if err := checkAddr(netip.AddrPortFrom(netip.MustParseAddr(a), 443)); err != nil {
			t.Errorf("%s: %v", a, err)
		}
	}
	for _, a := range []string{"127.0.0.1", "169.254.169.254", "::ffff:127.0.0.1", "fd00:ec2::254"} {
		if err := checkAddr(netip.AddrPortFrom(netip.MustParseAddr(a), 443)); err == nil {
			t.Errorf("%s allowed", a)
		}
	}
}

// AllowInternalAddresses turns the guard off for one client only.
func TestNewHTTPAllowInternalAddresses(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{}`)) }))
	defer srv.Close()
	withAddressGuard(t)
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, srv.URL, nil)
	if _, err := NewHTTP(HTTPOptions{AllowInternalAddresses: true}).Do(req, nil); err != nil {
		t.Fatal(err)
	}
}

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
			if at, ok := RetryAt(err, time.Time{}); tt.retry > 0 && (!ok || !at.Equal(now.Add(tt.retry))) {
				t.Fatalf("retry at = %v %v, want %v", at, ok, now.Add(tt.retry))
			} else if tt.retry == 0 && ok {
				t.Fatalf("retry at = %v, want none", at)
			}
			if strings.Contains(err.Error(), "supersecrettoken") {
				t.Fatalf("token leaked: %v", err)
			}
		})
	}
}

func TestDoRateLimitHeaders(t *testing.T) {
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	h := NewHTTP(HTTPOptions{Now: func() time.Time { return now }})
	epoch := func(d time.Duration) string { return strconv.FormatInt(now.Add(d).Unix(), 10) }

	tests := []struct {
		name   string
		status int
		header map[string]string
		retry  time.Duration
	}{
		{"retry-after seconds", 429, map[string]string{"Retry-After": "120"}, 2 * time.Minute},
		{"retry-after date", 429, map[string]string{"Retry-After": now.Add(10 * time.Minute).Format(http.TimeFormat)}, 10 * time.Minute},
		{"retry-after date in past", 429, map[string]string{"Retry-After": now.Add(-time.Minute).Format(http.TimeFormat)}, 0},
		{"retry-after wins", 429, map[string]string{"Retry-After": "5", "X-RateLimit-Reset": epoch(time.Hour)}, 5 * time.Second},
		{"ratelimit-reset delta", 429, map[string]string{"RateLimit-Reset": "42"}, 42 * time.Second},
		{"ratelimit-reset epoch", 429, map[string]string{"RateLimit-Reset": epoch(3 * time.Minute)}, 3 * time.Minute},
		{"ratelimit structured reset", 429, map[string]string{"RateLimit": "limit=100, remaining=0, reset=17"}, 17 * time.Second},
		{"ratelimit structured t", 429, map[string]string{"RateLimit": `"default";r=0;t=25`}, 25 * time.Second},
		{"x-ratelimit-reset epoch", 429, map[string]string{"X-RateLimit-Reset": epoch(4 * time.Minute)}, 4 * time.Minute},
		{"x-ratelimit-reset epoch ms", 429, map[string]string{"X-RateLimit-Reset": strconv.FormatInt(now.Add(90*time.Second).UnixMilli(), 10)}, 90 * time.Second},
		{"x-ratelimit-reset fractional epoch", 429, map[string]string{"X-RateLimit-Reset": strconv.FormatInt(now.Unix()+2, 10) + ".5"}, 2500 * time.Millisecond},
		{"x-ratelimit-reset delta", 429, map[string]string{"X-RateLimit-Reset": "60"}, time.Minute},
		{"x-ratelimit-reset iso", 429, map[string]string{"X-RateLimit-Reset": now.Add(2 * time.Minute).Format(time.RFC3339Nano)}, 2 * time.Minute},
		{"x-ratelimit-reset past epoch", 429, map[string]string{"X-RateLimit-Reset": epoch(-time.Minute)}, 0},
		{"x x-rate-limit-reset", 429, map[string]string{"x-rate-limit-reset": epoch(15 * time.Minute)}, 15 * time.Minute},
		{"503 ratelimit-reset", 503, map[string]string{"RateLimit-Reset": "9"}, 9 * time.Second},
		{"503 ratelimit-reset exhausted", 503, map[string]string{"RateLimit-Reset": "9", "RateLimit-Remaining": "0"}, 9 * time.Second},
		{"503 x reset with quota left", 503, map[string]string{"x-rate-limit-reset": epoch(14 * time.Minute), "x-rate-limit-remaining": "95"}, 0},
		{"503 ratelimit-reset with quota left", 503, map[string]string{"RateLimit-Reset": "3600", "RateLimit-Remaining": "4999"}, 0},
		{"503 structured with quota left", 503, map[string]string{"RateLimit": "limit=100, remaining=7, reset=600"}, 0},
		{"503 retry-after with quota left", 503, map[string]string{"Retry-After": "4", "X-RateLimit-Reset": epoch(time.Hour), "X-RateLimit-Remaining": "3"}, 4 * time.Second},
		{"capped", 429, map[string]string{"X-RateLimit-Reset": epoch(30 * 24 * time.Hour)}, maxRetryWait},
		{"garbage", 429, map[string]string{"Retry-After": "soon", "RateLimit-Reset": "-3", "X-Rate-Limit-Reset": "NaN"}, 0},
		{"500 ignores headers", 500, map[string]string{"Retry-After": "9"}, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := doStatus(t, h, func(w http.ResponseWriter, r *http.Request) {
				for k, v := range tt.header {
					w.Header()[k] = []string{v} // keep the exact header spelling
				}
				w.WriteHeader(tt.status)
			})
			e := asError(t, err)
			if !IsTransient(err) {
				t.Fatalf("want transient, got %v", e)
			}
			if e.RetryAfter != tt.retry {
				t.Fatalf("retry after = %v, want %v", e.RetryAfter, tt.retry)
			}
			at, ok := RetryAt(err, now.Add(time.Hour))
			if tt.retry == 0 {
				if ok || !e.RetryAt.IsZero() {
					t.Fatalf("retry at = %v, want none", at)
				}
				return
			}
			if !ok || !at.Equal(now.Add(tt.retry)) {
				t.Fatalf("retry at = %v, want %v", at, now.Add(tt.retry))
			}
		})
	}
}

func TestRetryAtFallsBackToRetryAfter(t *testing.T) {
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	err := fmt.Errorf("wrapped: %w", &Error{Kind: KindTransient, RetryAfter: time.Minute})
	if at, ok := RetryAt(err, now); !ok || !at.Equal(now.Add(time.Minute)) {
		t.Fatalf("got %v %v", at, ok)
	}
	if _, ok := RetryAt(errors.New("plain"), now); ok {
		t.Fatal("plain error has no retry time")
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

type failingReadCloser struct{ err error }

func (f failingReadCloser) Read([]byte) (int, error) { return 0, f.err }
func (f failingReadCloser) Close() error             { return nil }

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestDownloadTransientReadAndSizeLimit(t *testing.T) {
	c := NewHTTP(HTTPOptions{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode:    http.StatusOK,
				Header:        http.Header{},
				ContentLength: -1,
				Body:          failingReadCloser{err: io.ErrUnexpectedEOF},
				Request:       r,
			}, nil
		}),
	})
	req, _ := http.NewRequest(http.MethodGet, "https://cdn.example/video.mp4?token=supersecret", nil)
	var dst bytes.Buffer
	_, _, err := c.Download(req, &dst, 1024)
	if !IsTransient(err) {
		t.Fatalf("expected transient error on mid-stream EOF, got %v", err)
	}
	if strings.Contains(err.Error(), "supersecret") {
		t.Fatalf("query secret leaked in error: %v", err)
	}

	// Exceeding maxBytes without Content-Length must fail permanently with CodeInvalidContent.
	c2 := NewHTTP(HTTPOptions{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode:    http.StatusOK,
				Header:        http.Header{},
				ContentLength: -1,
				Body:          io.NopCloser(strings.NewReader(strings.Repeat("x", 20))),
				Request:       r,
			}, nil
		}),
	})
	req2, _ := http.NewRequest(http.MethodGet, "https://cdn.example/big.mp4", nil)
	dst.Reset()
	if _, _, err := c2.Download(req2, &dst, 10); ErrorCode(err) != CodeInvalidContent {
		t.Fatalf("expected CodeInvalidContent when streamed size exceeds maxBytes, got %v", err)
	}
}
