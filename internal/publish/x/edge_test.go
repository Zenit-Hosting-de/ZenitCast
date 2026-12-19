package x

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
)

func TestTokenExpiresInOverflowCapped(t *testing.T) {
	tok := Token{AccessToken: "edge-access-1", ExpiresIn: 1 << 60}
	creds := tok.credentials(fixedNow, Credentials{})
	if creds.ExpiresAt == nil {
		t.Fatal("expected ExpiresAt to be set")
	}
	wantMax := fixedNow.Add(time.Duration(maxExpiresInSeconds) * time.Second).UTC()
	if !creds.ExpiresAt.Equal(wantMax) {
		t.Fatalf("ExpiresAt = %v, want capped %v", *creds.ExpiresAt, wantMax)
	}
	if !creds.ExpiresAt.After(fixedNow) {
		t.Fatalf("ExpiresAt overflowed into the past: %v", *creds.ExpiresAt)
	}
}

func TestTokenSecretRedactionEncodedAndBasicAuth(t *testing.T) {
	specialSecret := "edge-cs-a+b/c=d&e f"
	specialCode := "edge-code-x+y/z=1"
	specialVerifier := "edge-ver-m+n/o=2"
	encSecret := url.QueryEscape(specialSecret)
	encCode := url.QueryEscape(specialCode)
	encVerifier := url.QueryEscape(specialVerifier)
	basicRaw := base64.StdEncoding.EncodeToString([]byte(url.QueryEscape("client-id") + ":" + encSecret))

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":"invalid_grant","error_description":"bad ` +
			specialSecret + ` ` + encSecret + ` ` +
			specialCode + ` ` + encCode + ` ` +
			specialVerifier + ` ` + encVerifier + ` ` +
			basicRaw + `"}`))
	}))
	defer srv.Close()

	c := New(Options{
		HTTP:         publish.NewHTTP(publish.HTTPOptions{Now: func() time.Time { return fixedNow }}),
		ClientID:     "client-id",
		ClientSecret: specialSecret,
		APIBaseURL:   srv.URL,
		AuthBaseURL:  srv.URL,
		Now:          func() time.Time { return fixedNow },
	})
	_, err := c.ExchangeCode(context.Background(), redirect, specialCode, specialVerifier)
	if publish.ErrorCode(err) != publish.CodeRejected {
		t.Fatalf("err = %v, want CodeRejected", err)
	}
	for _, secret := range []string{specialSecret, encSecret, specialCode, encCode, specialVerifier, encVerifier, basicRaw} {
		if strings.Contains(err.Error(), secret) {
			t.Fatalf("secret %q leaked in error: %v", secret, err)
		}
	}
}

func TestRefreshOn401BypassesSameTokenInRotationCache(t *testing.T) {
	var tokenCalls int32
	var tweetCalls int32
	f := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/2/oauth2/token":
			atomic.AddInt32(&tokenCalls, 1)
			_, _ = w.Write([]byte(`{"access_token":"edge-access-fresh","expires_in":7200,"refresh_token":"edge-rt-fresh"}`))
		case "/2/tweets":
			if atomic.AddInt32(&tweetCalls, 1) == 1 {
				checkAuth(t, r, "edge-access-cached")
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			checkAuth(t, r, "edge-access-fresh")
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"data":{"id":"55"}}`))
		default:
			t.Errorf("unexpected %s", r.URL)
		}
	})

	later := fixedNow.Add(time.Hour)
	f.c.storeRotated(refreshToken, Credentials{
		AccessToken:  "edge-access-cached",
		RefreshToken: refreshToken,
		ExpiresAt:    &later,
	}, fixedNow)

	acc := account(t, Credentials{
		AccessToken:  "edge-access-cached",
		RefreshToken: refreshToken,
		ExpiresAt:    &later,
	})
	res, err := f.c.Publish(context.Background(), acc, publish.PostContent{Text: "hi"}, "")
	if err != nil || res.ExternalID != "55" {
		t.Fatalf("res=%+v err=%v", res, err)
	}
	if tc, twc := atomic.LoadInt32(&tokenCalls), atomic.LoadInt32(&tweetCalls); tc != 1 || twc != 2 {
		t.Fatalf("tokenCalls=%d tweetCalls=%d, want 1 and 2", tc, twc)
	}
}

func TestRefreshReloadCachesForSameProcess(t *testing.T) {
	var tokenCalls int32
	var reloadCalls int32
	later := fixedNow.Add(time.Hour)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&tokenCalls, 1)
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":"invalid_request"}`))
	}))
	defer srv.Close()

	stored := Credentials{AccessToken: "edge-rotated-1", RefreshToken: "edge-rt-2", ExpiresAt: &later}
	c := New(Options{
		HTTP:       publish.NewHTTP(publish.HTTPOptions{Now: func() time.Time { return fixedNow }}),
		ClientID:   "client-id",
		APIBaseURL: srv.URL,
		Now:        func() time.Time { return fixedNow },
		Reload: func(_ context.Context, acc publish.Account) (publish.Account, error) {
			atomic.AddInt32(&reloadCalls, 1)
			acc.Credentials, _ = json.Marshal(stored)
			return acc, nil
		},
	})
	exp := fixedNow
	acc := account(t, Credentials{AccessToken: accessToken, RefreshToken: refreshToken, ExpiresAt: &exp})
	if _, err := c.RefreshCredentials(context.Background(), acc); err != nil {
		t.Fatal(err)
	}
	if _, err := c.RefreshCredentials(context.Background(), acc); err != nil {
		t.Fatal(err)
	}
	if tc, rc := atomic.LoadInt32(&tokenCalls), atomic.LoadInt32(&reloadCalls); tc != 1 || rc != 1 {
		t.Fatalf("tokenCalls=%d reloadCalls=%d, want 1 and 1", tc, rc)
	}
}

func TestPublishInvalidIDRejected(t *testing.T) {
	for _, badID := range []string{"", "../users/me", "not-numeric", "123?foo=bar"} {
		t.Run(badID, func(t *testing.T) {
			f := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusCreated)
				_, _ = w.Write([]byte(`{"data":{"id":"` + badID + `"}}`))
			})
			_, err := f.c.Publish(context.Background(), account(t, validCreds()), publish.PostContent{Text: "hi"}, "")
			if publish.ErrorCode(err) != publish.CodeInvalidResponse || publish.IsTransient(err) {
				t.Fatalf("badID=%q err=%v, want permanent CodeInvalidResponse", badID, err)
			}
		})
	}
}

type staticRespTransport struct {
	resp *http.Response
	err  error
}

func (s staticRespTransport) RoundTrip(*http.Request) (*http.Response, error) {
	return s.resp, s.err
}

func TestRateLimitTransportEdgeCases(t *testing.T) {
	req, _ := http.NewRequest(http.MethodGet, "https://example.test", nil)

	// Nil response from custom transport must not panic.
	rt := &RateLimitTransport{Base: staticRespTransport{resp: nil, err: nil}}
	if resp, err := rt.RoundTrip(req); resp != nil || err != nil {
		t.Fatalf("expected (nil, nil), got (%v, %v)", resp, err)
	}

	// Nil header on 429 must not panic.
	rt = &RateLimitTransport{Base: staticRespTransport{resp: &http.Response{StatusCode: http.StatusTooManyRequests}}}
	if resp, err := rt.RoundTrip(req); err != nil || resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("expected 429 without panic, got resp=%v err=%v", resp, err)
	}

	// Huge Unix timestamp must be capped to publish.MaxRetryWait without overflow.
	hugeHeader := http.Header{"X-Rate-Limit-Reset": {"99999999999999"}}
	rt = &RateLimitTransport{
		Now:  func() time.Time { return fixedNow },
		Base: staticRespTransport{resp: &http.Response{StatusCode: http.StatusTooManyRequests, Header: hugeHeader}},
	}
	resp, err := rt.RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	wantSecs := strconv.FormatInt(int64(publish.MaxRetryWait/time.Second), 10)
	if got := resp.Header.Get("Retry-After"); got != wantSecs {
		t.Fatalf("Retry-After = %q, want capped %q", got, wantSecs)
	}

	// Unix millisecond reset timestamp is converted properly.
	msReset := strconv.FormatInt(fixedNow.Add(45*time.Second).UnixMilli(), 10)
	msHeader := http.Header{"X-Rate-Limit-Reset": {msReset}}
	if d, ok := rateLimitWait(msHeader, fixedNow); !ok || d != 45*time.Second {
		t.Fatalf("rateLimitWait(ms) = (%v, %v), want (45s, true)", d, ok)
	}
}

func TestCompleteOAuthEmptyCode(t *testing.T) {
	f := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("unexpected request %s %s", r.Method, r.URL)
	})
	_, err := f.c.CompleteOAuth(context.Background(), nil, json.RawMessage(`{"codeVerifier":"v"}`), redirect, "   ")
	if publish.ErrorCode(err) != publish.CodeInvalidAccount {
		t.Fatalf("err = %v, want CodeInvalidAccount", err)
	}
}

func TestPublishErrorRedactsOldAccessTokenAfter401Refresh(t *testing.T) {
	var posts int32
	f := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/2/oauth2/token":
			_, _ = w.Write([]byte(`{"access_token":"edge-access-new","expires_in":7200,"refresh_token":"edge-rt-new"}`))
		case "/2/tweets":
			if atomic.AddInt32(&posts, 1) == 1 {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"detail":"old=` + accessToken + ` new=edge-access-new"}`))
		}
	})
	_, err := f.c.Publish(context.Background(), account(t, validCreds()), publish.PostContent{Text: "hi"}, "")
	if publish.ErrorCode(err) != publish.CodeServer {
		t.Fatalf("err = %v, want CodeServer", err)
	}
	if strings.Contains(err.Error(), accessToken) || strings.Contains(err.Error(), "edge-access-new") {
		t.Fatalf("token leaked after refresh retry: %v", err)
	}
}

func TestMarshalErrorInDo(t *testing.T) {
	f := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("unexpected request")
	})
	s := &session{creds: validCreds()}
	_, err := f.c.do(context.Background(), s, http.MethodPost, "/2/tweets", make(chan int), nil)
	if publish.ErrorCode(err) != publish.CodeInvalidContent || publish.IsTransient(err) {
		t.Fatalf("err = %v, want permanent CodeInvalidContent", err)
	}
	var pe *publish.Error
	if !errors.As(err, &pe) {
		t.Fatalf("expected *publish.Error, got %T", err)
	}
}

func TestResponseEdgeCasesAndOverflowCap(t *testing.T) {
	// Huge Unix millisecond timestamp must cap to publish.MaxRetryWait instead of overflowing negative to 1s.
	hugeMs := http.Header{"X-Rate-Limit-Reset": {"999999999999999999"}}
	if d, ok := rateLimitWait(hugeMs, fixedNow); !ok || d != publish.MaxRetryWait {
		t.Fatalf("rateLimitWait(overflow ms) = (%v, %v), want (%v, true)", d, ok, publish.MaxRetryWait)
	}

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
		{name: "truncated JSON 200", status: http.StatusOK, body: `{"data":{"id":"55`, wantCode: publish.CodeInvalidResponse},
		{name: "HTML 502", status: http.StatusBadGateway, body: `<html><body>Bad Gateway ` + accessToken + `</body></html>`, wantCode: publish.CodeServer, transient: true},
		{name: "HTML 503 with Retry-After", status: http.StatusServiceUnavailable, headers: map[string]string{"Retry-After": "19"}, body: `<html><body>Unavailable ` + accessToken + `</body></html>`, wantCode: publish.CodeServer, transient: true, wantWait: 19 * time.Second},
		{name: "empty 429 defaults wait", status: http.StatusTooManyRequests, body: "", wantCode: publish.CodeRateLimit, transient: true, wantWait: DefaultRateLimitWait},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
				for k, v := range tc.headers {
					w.Header().Set(k, v)
				}
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			})
			_, err := f.c.Publish(context.Background(), account(t, validCreds()), publish.PostContent{Text: "edge"}, "")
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
}
