package publish

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"
)

// failingBody returns some bytes and then an error, like a connection that
// drops mid-body.
type failingBody struct {
	data string
	err  error
	done bool
}

func (b *failingBody) Read(p []byte) (int, error) {
	if !b.done {
		b.done = true
		return copy(p, b.data), nil
	}
	return 0, b.err
}

func (b *failingBody) Close() error { return nil }

type staticTransport struct {
	status int
	header http.Header
	body   func() io.ReadCloser
}

func (s staticTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	h := s.header
	if h == nil {
		h = http.Header{}
	}
	return &http.Response{StatusCode: s.status, Header: h, Body: s.body(), Request: r}, nil
}

func TestDoBodyErrors(t *testing.T) {
	const secret = "tok-SECRET-abcdef"
	readErr := errors.New("read tcp: connection reset, token " + secret)
	tests := []struct {
		name      string
		status    int
		header    http.Header
		body      func() io.ReadCloser
		maxBody   int64
		out       bool
		wantErr   bool
		code      string
		transient bool
		status0   int
	}{
		{name: "2xx body cut off", status: 200, out: true,
			body:    func() io.ReadCloser { return &failingBody{data: `{"id":`, err: readErr} },
			wantErr: true, code: CodeInvalidResponse},
		{name: "2xx body cut off without out", status: 201,
			body:    func() io.ReadCloser { return &failingBody{data: `{"id":`, err: readErr} },
			wantErr: true, code: CodeInvalidResponse},
		{name: "5xx body cut off keeps status class", status: 503,
			body:    func() io.ReadCloser { return &failingBody{data: `{"error":"down`, err: readErr} },
			wantErr: true, code: CodeServer, transient: true, status0: 503},
		{name: "429 body cut off keeps rate limit", status: 429, header: http.Header{"Retry-After": {"30"}},
			body:    func() io.ReadCloser { return &failingBody{data: `{"retry_after":`, err: readErr} },
			wantErr: true, code: CodeRateLimit, transient: true, status0: 429},
		{name: "2xx over body limit is unreadable", status: 200, out: true, maxBody: 8,
			body:    func() io.ReadCloser { return io.NopCloser(strings.NewReader(`{"id":"1234567890"}`)) },
			wantErr: true, code: CodeInvalidResponse},
		{name: "2xx non-JSON without out is fine", status: 204,
			body: func() io.ReadCloser { return io.NopCloser(strings.NewReader("ok")) }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := NewHTTP(HTTPOptions{Transport: staticTransport{status: tt.status, header: tt.header, body: tt.body}, MaxBodyBytes: tt.maxBody})
			req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, "https://api.example/v1/x?access_token="+secret, nil)
			var out map[string]any
			var dst any
			if tt.out {
				dst = &out
			}
			resp, err := h.Do(req, dst, secret)
			if !tt.wantErr {
				if err != nil || resp == nil || resp.Status != tt.status {
					t.Fatalf("resp %+v err %v", resp, err)
				}
				return
			}
			e := asError(t, err)
			if e.Code != tt.code || IsTransient(err) != tt.transient || e.Status != tt.status0 {
				t.Fatalf("got %+v (%v), want code %s transient %v status %d", e, err, tt.code, tt.transient, tt.status0)
			}
			if strings.Contains(err.Error(), secret) {
				t.Fatalf("secret leaked: %v", err)
			}
		})
	}
}

func TestDoCanceledContextIsTransient(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "https://api.example/hook/secret-path-123", nil)
	_, err := NewHTTP(HTTPOptions{}).Do(req, nil)
	e := asError(t, err)
	if e.Code != CodeNetwork || !IsTransient(err) || !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v", err)
	}
	if strings.Contains(err.Error(), "secret-path-123") {
		t.Fatalf("path leaked: %v", err)
	}
}

func TestPlatformMessage(t *testing.T) {
	long := strings.Repeat("ä", 310)
	tests := []struct {
		name string
		body string
		want string
	}{
		{"empty", "  \n", ""},
		{"error_description wins", `{"error":"invalid_grant","error_description":"Token expired"}`, "Token expired"},
		{"error string", `{"error":"invalid_grant"}`, "invalid_grant"},
		{"message", `{"message":"Text too long"}`, "Text too long"},
		{"detail", `{"detail":"Unauthorized"}`, "Unauthorized"},
		{"nested error object ignored", `{"error":{"message":"x"}}`, ""},
		{"empty strings skipped", `{"error":"","message":"m"}`, "m"},
		{"json without known keys", `{"code":17}`, ""},
		{"json array", `["a"]`, `["a"]`},
		{"html page", "<html><body>502 Bad Gateway</body></html>", ""},
		{"plain text whitespace collapsed", "upstream \n\t timeout", "upstream timeout"},
		{"long text truncated by runes", long, strings.Repeat("ä", 300) + "…"},
		{"exactly 300 runes untouched", strings.Repeat("b", 300), strings.Repeat("b", 300)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := platformMessage([]byte(tt.body)); got != tt.want {
				t.Fatalf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestErrorFormatting(t *testing.T) {
	cause := errors.New("cause")
	tests := []struct {
		name string
		err  *Error
		want string
	}{
		{"message only", &Error{Message: "m"}, "m"},
		{"message and cause", &Error{Message: "m", Err: cause}, "m: cause"},
		{"cause only", &Error{Err: cause}, "cause"},
		{"empty", &Error{}, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.err.Error(); got != tt.want {
				t.Fatalf("got %q, want %q", got, tt.want)
			}
		})
	}
	if !errors.Is(Permanent(CodeAuth, "m", cause), cause) {
		t.Fatal("Unwrap must expose the cause")
	}
	if KindTransient.String() != "transient" || KindPermanent.String() != "permanent" || Kind(7).String() != "permanent" {
		t.Fatal("Kind.String")
	}
	if ErrorCode(errors.New("x")) != "" || ErrorCode(nil) != "" || ErrorCode(fmt.Errorf("w: %w", Transient(CodeServer, "", nil))) != CodeServer {
		t.Fatal("ErrorCode")
	}
}

func TestHTTPOptionsAndDefaults(t *testing.T) {
	h := NewHTTP(HTTPOptions{})
	o := h.Options()
	if o.Timeout != 30*time.Second || o.DialTimeout != 10*time.Second || o.HeaderTimeout != 20*time.Second ||
		o.UserAgent != "ZenitCast" || o.MaxBodyBytes != 1<<20 || o.Now == nil || o.Transport == nil {
		t.Fatalf("unexpected effective options: %+v", o)
	}
}

func TestRedactExpandedQueryTokens(t *testing.T) {
	in := "fb_exchange_token=AAA&refresh_token=BBB&id_token=CCC&code_verifier=DDD&appsecret_proof=EEE&access_token=FFF"
	got := Redact(in)
	for _, leak := range []string{"AAA", "BBB", "CCC", "DDD", "EEE", "FFF"} {
		if strings.Contains(got, leak) {
			t.Fatalf("%q leaked in %q", leak, got)
		}
	}
}

func TestDo2xxOverLimitWithoutOutAndNon2xxTruncated(t *testing.T) {
	// Valid JSON larger than maxBodyBytes must still fail on 2xx even without out.
	h := NewHTTP(HTTPOptions{
		MaxBodyBytes: 8,
		Transport: staticTransport{
			status: 200,
			body:   func() io.ReadCloser { return io.NopCloser(strings.NewReader(`{"ok":true}`)) },
		},
	})
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, "https://api.example/big", nil)
	_, err := h.Do(req, nil)
	e := asError(t, err)
	if e.Code != CodeInvalidResponse || IsTransient(err) || !strings.Contains(e.Message, "zu groß") {
		t.Fatalf("got %+v", e)
	}

	// Non-2xx larger than maxBodyBytes is truncated and keeps status classification.
	h = NewHTTP(HTTPOptions{
		MaxBodyBytes: 12,
		Transport: staticTransport{
			status: 422,
			body:   func() io.ReadCloser { return io.NopCloser(strings.NewReader("0123456789ABCDEF")) },
		},
	})
	req, _ = http.NewRequestWithContext(context.Background(), http.MethodGet, "https://api.example/err", nil)
	_, err = h.Do(req, nil)
	e = asError(t, err)
	if e.Code != CodeRejected || e.Status != 422 || strings.Contains(e.Message, "CDEF") {
		t.Fatalf("got %+v", e)
	}
}

func TestDoDoesNotMutateCallerSecretsSlice(t *testing.T) {
	h := NewHTTP(HTTPOptions{
		Transport: staticTransport{
			status: 200,
			body:   func() io.ReadCloser { return io.NopCloser(strings.NewReader(`{}`)) },
		},
	})
	backing := make([]string, 1, 8)
	backing[0] = "caller-secret"
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, "https://api.example/path?a=1", nil)
	req.Header.Set("Authorization", "Bearer topsecret")
	if _, err := h.Do(req, nil, backing...); err != nil {
		t.Fatal(err)
	}
	full := backing[:cap(backing)]
	for i := 1; i < len(full); i++ {
		if full[i] != "" {
			t.Fatalf("caller backing array mutated at index %d: %q", i, full[i])
		}
	}
}

func TestRetryAfterX24HourLimitAndParseResetOverflow(t *testing.T) {
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	h := NewHTTP(HTTPOptions{Now: func() time.Time { return now }})

	hdr := http.Header{}
	hdr.Set("X-User-Limit-24hour-Remaining", "0")
	hdr.Set("X-User-Limit-24hour-Reset", strconv.FormatInt(now.Add(5*time.Hour).Unix(), 10))
	hdr.Set("X-Rate-Limit-Reset", strconv.FormatInt(now.Add(time.Minute).Unix(), 10))
	if got := h.retryAfter(hdr, nil); got != 5*time.Hour {
		t.Fatalf("24h reset = %v, want 5h", got)
	}

	hdr = http.Header{}
	hdr.Set("X-User-Limit-24hour-Remaining", "0")
	hdr.Set("X-User-Limit-24hour-Reset", "bad")
	hdr.Set("X-Rate-Limit-Reset", strconv.FormatInt(now.Add(2*time.Minute).Unix(), 10))
	if got := h.retryAfter(hdr, nil); got != 2*time.Minute {
		t.Fatalf("24h fallback = %v, want 2m", got)
	}

	for _, huge := range []string{"1e30", "1e18", "1e15", "99999999999999999", "99999999999", "999999999"} {
		d, ok := parseReset(huge, now)
		if !ok || d != MaxRetryWait {
			t.Fatalf("parseReset(%s) = (%v, %v), want (%v, true)", huge, d, ok, MaxRetryWait)
		}
	}
}

func TestParseSecondsRejectsNaNAndInf(t *testing.T) {
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	h := NewHTTP(HTTPOptions{Now: func() time.Time { return now }})

	for _, bad := range []string{"NaN", "nan", "Inf", "+Inf", "-Inf", "-1"} {
		if d, ok := parseSeconds(bad); ok || d != 0 {
			t.Fatalf("parseSeconds(%q) = (%v, %v), want (0, false)", bad, d, ok)
		}
	}
	for _, hdr := range []http.Header{
		{"Retry-After": {"NaN"}},
		{"X-RateLimit-Reset-After": {"NaN"}},
		{"RateLimit": {"limit=10, remaining=0, reset=NaN"}},
	} {
		if got := h.retryAfter(hdr, nil); got != 0 {
			t.Fatalf("retryAfter(%v) = %v, want 0", hdr, got)
		}
	}
}

func TestRedactEscapedVariantsAndTruncatedSecret(t *testing.T) {
	sec := "tok+a/b=c&d<e>f g"
	qEnc := "tok%2Ba%2Fb%3Dc%26d%3Ce%3Ef+g"
	pEnc := "tok+a%2Fb=c&d%3Ce%3Ef%20g"
	jEnc := `tok+a/b=c\u0026d\u003ce\u003ef g`
	sEnc := `tok+a\/b=c\u0026d\u003ce\u003ef g`
	msg := "err " + sec + " | " + qEnc + " | " + pEnc + " | " + jEnc + " | " + sEnc
	got := Redact(msg, sec)
	for _, leak := range []string{"tok+a", "tok%2Ba", `tok+a\/b`, `\u0026`, `\u003c`} {
		if strings.Contains(got, leak) {
			t.Fatalf("leak %q remained in %q", leak, got)
		}
	}

	// Secret spanning the 300-rune platformMessage truncation boundary must be
	// redacted completely rather than leaving an unredacted prefix.
	boundarySecret := "BOUNDARY_SECRET_TOKEN_XYZ_987654321"
	body := `{"error":"` + strings.Repeat("x", 290) + boundarySecret + `"}`
	h := NewHTTP(HTTPOptions{
		Transport: staticTransport{
			status: http.StatusBadRequest,
			body:   func() io.ReadCloser { return io.NopCloser(strings.NewReader(body)) },
		},
	})
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, "https://api.example/v1/post", nil)
	_, err := h.Do(req, nil, boundarySecret)
	if err == nil {
		t.Fatal("expected error")
	}
	if strings.Contains(err.Error(), "BOUNDARY_SEC") {
		t.Fatalf("truncated secret prefix leaked: %v", err)
	}
	if !strings.Contains(err.Error(), Redacted) {
		t.Fatalf("expected %s in %v", Redacted, err)
	}

	// Bare echo of Authorization credential is redacted even without passing it
	// explicitly in secrets.
	authCred := "opaque-bearer-cred-012345"
	h = NewHTTP(HTTPOptions{
		Transport: staticTransport{
			status: http.StatusUnauthorized,
			body:   func() io.ReadCloser { return io.NopCloser(strings.NewReader(`{"error":"rejected ` + authCred + `"}`)) },
		},
	})
	req, _ = http.NewRequestWithContext(context.Background(), http.MethodGet, "https://api.example/v1/me", nil)
	req.Header.Set("Authorization", "Bearer "+authCred)
	_, err = h.Do(req, nil)
	if err == nil || strings.Contains(err.Error(), authCred) {
		t.Fatalf("bare Authorization credential leaked: %v", err)
	}
}
