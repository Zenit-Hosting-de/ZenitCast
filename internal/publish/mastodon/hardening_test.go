package mastodon

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
)

func TestTruncateRunes(t *testing.T) {
	tests := []struct {
		name string
		in   string
		max  int
		want string
	}{
		{name: "empty", in: "", max: 10, want: ""},
		{name: "whitespace only", in: "   \t\n  ", max: 10, want: ""},
		{name: "zero max", in: "hello", max: 0, want: ""},
		{name: "negative max", in: "hello", max: -3, want: ""},
		{name: "fits exactly", in: "  äöüß🎉  ", max: 5, want: "äöüß🎉"},
		{name: "trims trailing space at boundary", in: "abc def", max: 4, want: "abc"},
		{name: "umlauts preserved without split", in: strings.Repeat("ä", 10), max: 6, want: strings.Repeat("ä", 6)},
		{name: "emojis preserved without split", in: strings.Repeat("🎧", 8), max: 5, want: strings.Repeat("🎧", 5)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := truncateRunes(tt.in, tt.max)
			if got != tt.want {
				t.Fatalf("truncateRunes(%q, %d) = %q, want %q", tt.in, tt.max, got, tt.want)
			}
			if !utf8.ValidString(got) {
				t.Fatalf("result is not valid UTF-8: %q", got)
			}
			if tt.max > 0 && utf8.RuneCountInString(got) > tt.max {
				t.Fatalf("got %d runes, want <= %d", utf8.RuneCountInString(got), tt.max)
			}
		})
	}
}

func TestIsValidID(t *testing.T) {
	for _, ok := range []string{"1", "110123456789", "abc-123_XYZ"} {
		if !isValidID(ok) {
			t.Errorf("isValidID(%q) = false, want true", ok)
		}
	}
	for _, bad := range []string{"", " ", ".", "..", "a/b", "a?b", "a#b", `a\b`} {
		if isValidID(strings.TrimSpace(bad)) {
			t.Errorf("isValidID(%q) = true, want false", bad)
		}
	}
}

func TestUploadMediaAltTextUTF8TruncationAndHeaderSanitization(t *testing.T) {
	var (
		mu             sync.Mutex
		gotDesc        string
		gotHasDesc     bool
		gotDisposition string
		gotCT          string
	)

	c, acc, _ := setup(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v2/media":
			if err := r.ParseMultipartForm(1 << 20); err != nil {
				t.Errorf("parse multipart: %v", err)
			}
			_, hasDesc := r.MultipartForm.Value["description"]
			desc := r.FormValue("description")
			var disp, ct string
			if files := r.MultipartForm.File["file"]; len(files) == 1 {
				disp = files[0].Header.Get("Content-Disposition")
				ct = files[0].Header.Get("Content-Type")
			}
			mu.Lock()
			gotHasDesc = hasDesc
			gotDesc = desc
			gotDisposition = disp
			gotCT = ct
			mu.Unlock()
			_, _ = w.Write([]byte(`{"id":"m-alt-1"}`))
		case "/api/v1/statuses":
			_, _ = w.Write([]byte(`{"id":"s-1","url":"https://social.example/@me/s-1"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})

	// Alt-text with 1600 multi-byte runes (umlauts + emojis) must truncate cleanly to 1500 runes.
	longAlt := strings.Repeat("äöü🎉", 400) // 1600 runes
	if utf8.RuneCountInString(longAlt) != 1600 {
		t.Fatalf("expected 1600 runes, got %d", utf8.RuneCountInString(longAlt))
	}
	_, err := c.Publish(context.Background(), acc, publish.PostContent{
		Text: "Alt text test",
		Media: []publish.MediaAttachment{{
			Kind:     "image",
			MIMEType: "image/png\r\nX-Injected: 1",
			AltText:  longAlt,
			Path:     `img."evil` + "\r\n" + `.png`,
			Data:     []byte("png"),
		}},
	}, "k-alt")
	if err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	hasDesc, desc, disp, ct := gotHasDesc, gotDesc, gotDisposition, gotCT
	mu.Unlock()
	if !hasDesc {
		t.Fatal("expected description field to be sent")
	}
	if !utf8.ValidString(desc) {
		t.Fatal("sent description is invalid UTF-8")
	}
	if n := utf8.RuneCountInString(desc); n != maxAltTextRunes {
		t.Fatalf("description rune count = %d, want %d", n, maxAltTextRunes)
	}
	if strings.ContainsAny(disp, "\r\n") || strings.Contains(ct, "\r") || strings.Contains(ct, "\n") {
		t.Fatalf("header injection not stripped: disposition=%q ct=%q", disp, ct)
	}

	// Whitespace-only alt text omits the description field entirely.
	mu.Lock()
	gotHasDesc = true
	mu.Unlock()
	_, err = c.Publish(context.Background(), acc, publish.PostContent{
		Text: "No alt",
		Media: []publish.MediaAttachment{{
			Kind:     "image",
			MIMEType: "image/png",
			AltText:  "   \t\n  ",
			Data:     []byte("png"),
		}},
	}, "k-noalt")
	if err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	hasDesc = gotHasDesc
	mu.Unlock()
	if hasDesc {
		t.Fatal("whitespace-only alt text should omit description field")
	}
}

func TestUploadMediaInvalidIDAndWaitForMediaErrors(t *testing.T) {
	tests := []struct {
		name      string
		uploadID  string
		pollCode  int
		pollHdr   map[string]string
		pollBody  string
		wantCode  string
		transient bool
		wantPolls int
	}{
		{name: "whitespace media id", uploadID: "   ", wantCode: publish.CodeInvalidResponse},
		{name: "traversal media id", uploadID: "../admin", wantCode: publish.CodeInvalidResponse},
		{name: "poll 429 stops immediately with RetryAfter", uploadID: "m1", pollCode: http.StatusTooManyRequests,
			pollHdr: map[string]string{"Retry-After": "45"}, pollBody: `{"error":"rate limit for ` + accessToken + `"}`,
			wantCode: publish.CodeRateLimit, transient: true, wantPolls: 1},
		{name: "poll 422 rejected and redacted", uploadID: "m2", pollCode: http.StatusUnprocessableEntity,
			pollBody: `{"error":"bad media for ` + accessToken + `"}`,
			wantCode: publish.CodeRejected, transient: false, wantPolls: 1},
		{name: "poll unexpected 204", uploadID: "m3", pollCode: http.StatusNoContent,
			wantCode: publish.CodeInvalidResponse, transient: false, wantPolls: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var polls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.URL.Path == "/api/v2/instance" || r.URL.Path == "/api/v1/instance":
					w.WriteHeader(http.StatusNotFound)
				case r.Method == http.MethodPost && r.URL.Path == "/api/v2/media":
					if tt.pollCode != 0 {
						w.WriteHeader(http.StatusAccepted)
					}
					_, _ = w.Write([]byte(`{"id":"` + tt.uploadID + `"}`))
				case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/v1/media/"):
					polls.Add(1)
					for k, v := range tt.pollHdr {
						w.Header().Set(k, v)
					}
					w.WriteHeader(tt.pollCode)
					_, _ = w.Write([]byte(tt.pollBody))
				default:
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			t.Cleanup(srv.Close)

			c := New(Options{AllowInsecureHTTP: true, MediaPollInterval: time.Millisecond, MediaPollAttempts: 3})
			acc := accountFor(srv.URL)
			_, err := c.Publish(context.Background(), acc, publish.PostContent{
				Text:  "Test",
				Media: []publish.MediaAttachment{{Kind: "video", MIMEType: "video/mp4", Data: []byte("mp4")}},
			}, "k")
			if err == nil || publish.ErrorCode(err) != tt.wantCode || publish.IsTransient(err) != tt.transient {
				t.Fatalf("got err=%v code=%s transient=%v, want code=%s transient=%v",
					err, publish.ErrorCode(err), publish.IsTransient(err), tt.wantCode, tt.transient)
			}
			if int(polls.Load()) != tt.wantPolls {
				t.Fatalf("polls=%d, want %d", polls.Load(), tt.wantPolls)
			}
			if strings.Contains(err.Error(), accessToken) {
				t.Fatalf("token leaked in error: %v", err)
			}
			if tt.pollCode == http.StatusTooManyRequests {
				if d, ok := publish.RetryAfter(err); !ok || d != 45*time.Second {
					t.Fatalf("RetryAfter=%v ok=%v, want 45s", d, ok)
				}
			}
		})
	}

	// Direct waitForMedia with invalid ID performs zero HTTP requests.
	var called atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called.Store(true)
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)
	c := New(Options{AllowInsecureHTTP: true, MediaPollInterval: time.Millisecond, MediaPollAttempts: 2})
	if err := c.waitForMedia(context.Background(), session{base: srv.URL, token: accessToken}, "../x"); publish.ErrorCode(err) != publish.CodeInvalidResponse || called.Load() {
		t.Fatalf("invalid mediaID: err=%v called=%v", err, called.Load())
	}

	// Context cancellation during sleep between polls aborts cleanly.
	ctx, cancel := context.WithCancel(context.Background())
	c.sleep = func(context.Context, time.Duration) error {
		cancel()
		return context.Canceled
	}
	var pollCount atomic.Int32
	srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		pollCount.Add(1)
		w.WriteHeader(http.StatusPartialContent)
	}))
	t.Cleanup(srv2.Close)
	err := c.waitForMedia(ctx, session{base: srv2.URL, token: accessToken}, "m-sleep")
	if !publish.IsTransient(err) || publish.ErrorCode(err) != publish.CodeNetwork || pollCount.Load() != 1 {
		t.Fatalf("sleep cancel: err=%v polls=%d", err, pollCount.Load())
	}
}

func TestUploadMediaRedactsTokenInReadFileError(t *testing.T) {
	c, acc, _ := setup(t, func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("unexpected HTTP call %s %s", r.Method, r.URL.Path)
		w.WriteHeader(http.StatusInternalServerError)
	})
	missingPath := filepath.Join(t.TempDir(), "missing-"+accessToken+".png")
	_, err := c.Publish(context.Background(), acc, publish.PostContent{
		Text:  "Test",
		Media: []publish.MediaAttachment{{Kind: "image", MIMEType: "image/png", Path: missingPath}},
	}, "k-missing")
	if publish.ErrorCode(err) != publish.CodeInvalidContent {
		t.Fatalf("got %v, want CodeInvalidContent", err)
	}
	if strings.Contains(err.Error(), accessToken) {
		t.Fatalf("token leaked from path error: %v", err)
	}
}

func TestPublishRetryAfterWindowChecksBeforeMediaUpload(t *testing.T) {
	first := time.Date(2026, 5, 1, 10, 0, 0, 0, time.UTC)

	t.Run("found earlier skips media upload", func(t *testing.T) {
		var uploads, posts atomic.Int32
		c, acc, _ := setup(t, func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.Method == http.MethodGet && r.URL.Path == "/api/v1/accounts/verify_credentials":
				_, _ = w.Write([]byte(`{"id":"42","username":"me"}`))
			case r.Method == http.MethodGet && r.URL.Path == "/api/v1/accounts/42/statuses":
				_, _ = w.Write([]byte(`[{"id":"77","url":"https://social.example/@me/77","created_at":"` + first.Add(time.Minute).Format(time.RFC3339) + `","content":"<p>Hallo</p>"}]`))
			case r.URL.Path == "/api/v2/media":
				uploads.Add(1)
				_, _ = w.Write([]byte(`{"id":"m1"}`))
			case r.URL.Path == "/api/v1/statuses":
				posts.Add(1)
				_, _ = w.Write([]byte(`{"id":"99"}`))
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		})
		c.now = func() time.Time { return first.Add(2 * time.Hour) }
		ctx := publish.WithAttempt(context.Background(), publish.Attempt{Number: 2, FirstAttemptAt: first})
		res, err := c.Publish(ctx, acc, publish.PostContent{
			Text:  "Hallo",
			Media: []publish.MediaAttachment{{Kind: "image", MIMEType: "image/png", Data: []byte("png")}},
		}, "pub-dup-media")
		if err != nil || res.ExternalID != "77" {
			t.Fatalf("res=%+v err=%v", res, err)
		}
		if uploads.Load() != 0 || posts.Load() != 0 {
			t.Fatalf("uploads=%d posts=%d, want 0/0", uploads.Load(), posts.Load())
		}
	})

	t.Run("rate limited lookup skips media upload and preserves retry after", func(t *testing.T) {
		var uploads, posts atomic.Int32
		c, acc, _ := setup(t, func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.Method == http.MethodGet && r.URL.Path == "/api/v1/accounts/verify_credentials":
				w.Header().Set("Retry-After", "60")
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = w.Write([]byte(`{"error":"slow down ` + accessToken + `"}`))
			case r.URL.Path == "/api/v2/media":
				uploads.Add(1)
			case r.URL.Path == "/api/v1/statuses":
				posts.Add(1)
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		})
		c.now = func() time.Time { return first.Add(2 * time.Hour) }
		ctx := publish.WithAttempt(context.Background(), publish.Attempt{Number: 2, FirstAttemptAt: first})
		_, err := c.Publish(ctx, acc, publish.PostContent{
			Text:  "Hallo",
			Media: []publish.MediaAttachment{{Kind: "image", MIMEType: "image/png", Data: []byte("png")}},
		}, "pub-rl-media")
		if publish.ErrorCode(err) != publish.CodeRateLimit || !publish.IsTransient(err) {
			t.Fatalf("got %v, want transient rate-limit", err)
		}
		if d, ok := publish.RetryAfter(err); !ok || d != 60*time.Second {
			t.Fatalf("RetryAfter=%v ok=%v, want 60s", d, ok)
		}
		if strings.Contains(err.Error(), accessToken) {
			t.Fatalf("token leaked: %v", err)
		}
		if uploads.Load() != 0 || posts.Load() != 0 {
			t.Fatalf("uploads=%d posts=%d, want 0/0", uploads.Load(), posts.Load())
		}
	})
}

func TestFindEarlierSkipsEmptyText(t *testing.T) {
	var calls atomic.Int32
	c, _, base := setup(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusOK)
	})
	res, found, err := c.findEarlier(context.Background(), session{base: base, token: accessToken}, "   \n\t  ", time.Now().Add(-time.Hour))
	if err != nil || found || res.ExternalID != "" || calls.Load() != 0 {
		t.Fatalf("res=%+v found=%v err=%v calls=%d", res, found, err, calls.Load())
	}
}

func TestInstanceLimitsRateLimitSkipsV1Fallback(t *testing.T) {
	var v2Calls, v1Calls atomic.Int32
	base := instanceServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v2/instance":
			v2Calls.Add(1)
			w.Header().Set("Retry-After", "120")
			w.WriteHeader(http.StatusTooManyRequests)
		case "/api/v1/instance":
			v1Calls.Add(1)
			w.WriteHeader(http.StatusOK)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})
	c := New(Options{AllowInsecureHTTP: true, InstanceFailureTTL: time.Minute})
	l, err := c.InstanceLimits(context.Background(), base)
	if err != nil || l != DefaultLimits() || l.Known {
		t.Fatalf("limits=%+v err=%v", l, err)
	}
	if v2Calls.Load() != 1 || v1Calls.Load() != 0 {
		t.Fatalf("v2=%d v1=%d, want 1/0", v2Calls.Load(), v1Calls.Load())
	}
}

func TestSecretRedactionAndBlankValidationEdgeCases(t *testing.T) {
	const (
		fakeCode   = "auth-code-REDACTED-check"
		fakeSecret = "client-sec-REDACTED-check"
		fakeToken  = "oauth-tok-REDACTED-check"
	)

	// Whitespace-only access token rejected locally.
	c := New(Options{AllowInsecureHTTP: true})
	settings, _ := json.Marshal(Settings{InstanceURL: "http://example.invalid"})
	creds, _ := json.Marshal(Credentials{AccessToken: "   \t  "})
	if _, err := c.Publish(context.Background(), publish.Account{Settings: settings, Credentials: creds}, publish.PostContent{Text: "hi"}, "k"); publish.ErrorCode(err) != publish.CodeAuth {
		t.Fatalf("whitespace token: got %v, want CodeAuth", err)
	}

	// FetchMetrics rejects ".", "..", backslash, and whitespace-only IDs locally.
	c2, acc2, _ := setup(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"error":"missing ` + accessToken + `"}`))
	})
	for _, bad := range []string{"", "   ", ".", "..", `1\2`, "1/2", "1?x", "1#h"} {
		if _, err := c2.FetchMetrics(context.Background(), acc2, bad); publish.ErrorCode(err) != publish.CodeNotFound {
			t.Fatalf("FetchMetrics(%q): got %v, want CodeNotFound", bad, err)
		}
	}
	if _, err := c2.FetchMetrics(context.Background(), acc2, "999"); err == nil || strings.Contains(err.Error(), accessToken) {
		t.Fatalf("FetchMetrics leaked token: %v", err)
	}

	// ExchangeCode rejects blank code locally.
	var calls atomic.Int32
	store := NewMemoryAppStore()
	base := instanceServer(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		switch r.URL.Path {
		case "/oauth/token":
			_, _ = w.Write([]byte(`{"access_token":"` + fakeToken + `"}`))
		case "/api/v1/accounts/verify_credentials":
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":"leaked ` + fakeCode + ` ` + fakeSecret + ` ` + fakeToken + `"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})
	co := New(Options{AllowInsecureHTTP: true, Apps: store})
	if _, err := co.ExchangeCode(context.Background(), base, App{ClientID: "cid", ClientSecret: fakeSecret}, "https://zc.example/cb", "   "); publish.ErrorCode(err) != publish.CodeRejected || calls.Load() != 0 {
		t.Fatalf("blank code: err=%v calls=%d", err, calls.Load())
	}

	// CompleteOAuth rejects incomplete pending app without deleting cached app or hitting network.
	const redirect = "https://zc.example/cb"
	_ = store.PutApp(context.Background(), base, redirect, App{ClientID: "cached", ClientSecret: fakeSecret, Scopes: DefaultScopes})
	stJSON, _ := json.Marshal(Settings{InstanceURL: base})
	if _, err := co.CompleteOAuth(context.Background(), stJSON, json.RawMessage(`{"clientId":"cached"}`), redirect, fakeCode); publish.ErrorCode(err) != publish.CodeInvalidAccount || calls.Load() != 0 {
		t.Fatalf("incomplete pending: err=%v calls=%d", err, calls.Load())
	}
	if _, ok, _ := store.GetApp(context.Background(), base, redirect); !ok {
		t.Fatal("cached app should remain untouched on incomplete pending")
	}

	// CompleteOAuth redacts code, clientSecret, and accessToken even if verify_credentials echoes them.
	pending, _ := json.Marshal(App{ClientID: "cid", ClientSecret: fakeSecret, Scopes: DefaultScopes})
	_, err := co.CompleteOAuth(context.Background(), stJSON, pending, redirect, fakeCode)
	if publish.ErrorCode(err) != publish.CodeAuth {
		t.Fatalf("expected CodeAuth, got %v", err)
	}
	for _, s := range []string{fakeCode, fakeSecret, fakeToken} {
		if strings.Contains(err.Error(), s) {
			t.Fatalf("secret leaked in CompleteOAuth error: %v", err)
		}
	}

	// redactError preserves *publish.Error fields when redacting wrapped causes.
	orig := &publish.Error{
		Kind:       publish.KindTransient,
		Code:       publish.CodeRateLimit,
		Status:     http.StatusTooManyRequests,
		RetryAfter: 12 * time.Second,
		RetryAt:    time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC),
		Message:    "fail " + fakeToken,
		Err:        errors.New("cause " + fakeSecret),
	}
	red := redactError(orig, fakeToken, fakeSecret)
	if publish.ErrorCode(red) != publish.CodeRateLimit || !publish.IsTransient(red) {
		t.Fatalf("metadata lost: %v", red)
	}
	if d, ok := publish.RetryAfter(red); !ok || d != 12*time.Second {
		t.Fatalf("RetryAfter lost: %v %v", d, ok)
	}
	if strings.Contains(red.Error(), fakeToken) || strings.Contains(red.Error(), fakeSecret) {
		t.Fatalf("secret not redacted: %v", red)
	}
}

func TestResponseEdgeCasesAndEncodedSecretRedaction(t *testing.T) {
	cases := []struct {
		name      string
		status    int
		headers   map[string]string
		body      string
		wantCode  string
		transient bool
		wantWait  time.Duration
	}{
		{name: "empty 200", status: http.StatusOK, body: "", wantCode: publish.CodeInvalidResponse},
		{name: "truncated JSON 200", status: http.StatusOK, body: `{"id":"123`, wantCode: publish.CodeInvalidResponse},
		{name: "HTML 502", status: http.StatusBadGateway, body: `<html><body>Bad Gateway ` + accessToken + `</body></html>`, wantCode: publish.CodeServer, transient: true},
		{name: "HTML 503 with Retry-After", status: http.StatusServiceUnavailable, headers: map[string]string{"Retry-After": "14"}, body: `<html><body>Unavailable ` + accessToken + `</body></html>`, wantCode: publish.CodeServer, transient: true, wantWait: 14 * time.Second},
		{name: "empty 429 with Retry-After", status: http.StatusTooManyRequests, headers: map[string]string{"Retry-After": "22"}, body: "", wantCode: publish.CodeRateLimit, transient: true, wantWait: 22 * time.Second},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, acc, _ := setup(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/api/v1/statuses" {
					w.WriteHeader(http.StatusNotFound)
					return
				}
				for k, v := range tc.headers {
					w.Header().Set(k, v)
				}
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			})
			_, err := c.Publish(context.Background(), acc, publish.PostContent{Text: "edge"}, "k-edge")
			if publish.ErrorCode(err) != tc.wantCode || publish.IsTransient(err) != tc.transient {
				t.Fatalf("err=%v code=%s transient=%v, want code=%s transient=%v",
					err, publish.ErrorCode(err), publish.IsTransient(err), tc.wantCode, tc.transient)
			}
			if strings.Contains(err.Error(), accessToken) || strings.Contains(err.Error(), "<html>") {
				t.Fatalf("leaked sensitive or HTML content: %v", err)
			}
			if tc.wantWait > 0 {
				if d, ok := publish.RetryAfter(err); !ok || d != tc.wantWait {
					t.Fatalf("RetryAfter=(%v, %v), want %v", d, ok, tc.wantWait)
				}
			}
		})
	}

	specialSecret := "masto-cs-a+b/c=d"
	specialCode := "masto-code-x+y/z=1"
	encSecret := url.QueryEscape(specialSecret)
	encCode := url.QueryEscape(specialCode)
	base := instanceServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":"invalid_grant","error_description":"` + specialSecret + ` ` + encSecret + ` ` + specialCode + ` ` + encCode + `"}`))
	})
	co := New(Options{AllowInsecureHTTP: true})
	_, err := co.ExchangeCode(context.Background(), base, App{ClientID: "cid", ClientSecret: specialSecret}, "https://zc.example/cb", specialCode)
	if publish.ErrorCode(err) != publish.CodeRejected {
		t.Fatalf("ExchangeCode err=%v, want CodeRejected", err)
	}
	for _, s := range []string{specialSecret, encSecret, specialCode, encCode} {
		if strings.Contains(err.Error(), s) {
			t.Fatalf("secret %q leaked in ExchangeCode error: %v", s, err)
		}
	}
}
