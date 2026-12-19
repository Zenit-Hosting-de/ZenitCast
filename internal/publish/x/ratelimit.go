package x

import (
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
)

// DefaultRateLimitWait is used as RetryAfter for an HTTP 429 that carries no
// usable reset information. X rate-limit windows are 15 minutes.
const DefaultRateLimitWait = 15 * time.Minute

// RateLimitTransport is an http.RoundTripper that translates the X rate-limit
// headers of an HTTP 429 response into a Retry-After header, which the
// shared publish.HTTP client understands:
//   - x-user-limit-24hour-reset when x-user-limit-24hour-remaining is 0
//     (daily post cap of the user),
//   - otherwise x-rate-limit-reset (Unix seconds, end of the 15 min window).
//
// A Retry-After already sent by X is left untouched.
type RateLimitTransport struct {
	// Base performs the request; nil selects a transport with the same
	// timeouts as publish.NewHTTP.
	Base http.RoundTripper
	// Now is the clock, default time.Now.
	Now func() time.Time
}

var (
	defaultTransportOnce sync.Once
	cachedTransport      http.RoundTripper
)

func defaultTransport() http.RoundTripper {
	defaultTransportOnce.Do(func() {
		cachedTransport = publish.NewTransport(publish.HTTPOptions{})
	})
	return cachedTransport
}

// RoundTrip implements http.RoundTripper.
func (t *RateLimitTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	base := t.Base
	if base == nil {
		base = defaultTransport()
	}
	resp, err := base.RoundTrip(req)
	if err != nil || resp == nil || resp.StatusCode != http.StatusTooManyRequests || resp.Header == nil || resp.Header.Get("Retry-After") != "" {
		return resp, err
	}
	now := time.Now
	if t.Now != nil {
		now = t.Now
	}
	if d, ok := rateLimitWait(resp.Header, now()); ok {
		secs := int64((d + time.Second - 1) / time.Second)
		resp.Header.Set("Retry-After", strconv.FormatInt(secs, 10))
	}
	return resp, nil
}

// rateLimitWait derives the wait from X rate-limit headers.
func rateLimitWait(h http.Header, now time.Time) (time.Duration, bool) {
	if strings.TrimSpace(h.Get("X-User-Limit-24hour-Remaining")) == "0" {
		if t, ok := unixHeader(h.Get("X-User-Limit-24hour-Reset")); ok {
			return clampUntil(t, now), true
		}
	}
	if t, ok := unixHeader(h.Get("X-Rate-Limit-Reset")); ok {
		return clampUntil(t, now), true
	}
	return 0, false
}

func unixHeader(v string) (time.Time, bool) {
	n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
	if err != nil || n < 1e9 {
		return time.Time{}, false
	}
	if n > 1e12 {
		return time.UnixMilli(n), true
	}
	return time.Unix(n, 0), true
}

func clampUntil(t, now time.Time) time.Duration {
	if !t.After(now.Add(time.Second)) {
		return time.Second
	}
	if t.After(now.Add(publish.MaxRetryWait)) {
		return publish.MaxRetryWait
	}
	return t.Sub(now)
}
