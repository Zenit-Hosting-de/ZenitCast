package reddit

import (
	"errors"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
)

// sinkKey is the context key of the per-request headerSink.
type sinkKey struct{}

// headerSink receives the response headers of one request, including error
// responses, which publish.HTTP.Do does not return.
type headerSink struct {
	mu sync.Mutex
	h  http.Header
}

func (s *headerSink) set(h http.Header) {
	s.mu.Lock()
	s.h = h.Clone()
	s.mu.Unlock()
}

func (s *headerSink) get() http.Header {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.h
}

// captureTransport copies response headers into the request's headerSink.
type captureTransport struct{ base http.RoundTripper }

func (t captureTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	resp, err := t.base.RoundTrip(r)
	if err == nil && resp != nil {
		if s, ok := r.Context().Value(sinkKey{}).(*headerSink); ok {
			s.set(resp.Header)
		}
	}
	return resp, err
}

// baseTransport returns o.Transport or a transport with the same settings
// publish.NewHTTP uses by default.
func baseTransport(o publish.HTTPOptions) http.RoundTripper {
	if o.Transport != nil {
		return o.Transport
	}
	return publish.NewTransport(o)
}

// defaultRateLimitWait is used for a 429 without any reset information.
const defaultRateLimitWait = time.Minute

// maxRateLimitEntries bounds the in-memory per-account rate-limit map.
const maxRateLimitEntries = 1000

// rateLimits tracks exhausted rate-limit windows per account.
type rateLimits struct {
	mu    sync.Mutex
	until map[string]time.Time
}

func newRateLimits() *rateLimits { return &rateLimits{until: map[string]time.Time{}} }

func (r *rateLimits) block(key string, until time.Time) {
	r.blockAt(key, until, time.Time{})
}

func (r *rateLimits) blockAt(key string, until, now time.Time) {
	if key == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.until == nil {
		r.until = map[string]time.Time{}
	}
	if _, exists := r.until[key]; !exists && len(r.until) >= maxRateLimitEntries {
		if !now.IsZero() {
			for k, u := range r.until {
				if !now.Before(u) {
					delete(r.until, k)
				}
			}
		}
		for len(r.until) >= maxRateLimitEntries {
			var (
				minKey   string
				minUntil time.Time
				first    = true
			)
			for k, u := range r.until {
				if first || u.Before(minUntil) {
					minKey, minUntil, first = k, u, false
				}
			}
			delete(r.until, minKey)
		}
	}
	if until.After(r.until[key]) {
		r.until[key] = until
	}
}

// check returns a transient rate-limit error while key's window is
// exhausted.
func (r *rateLimits) check(key string, now time.Time) error {
	if key == "" {
		return nil
	}
	r.mu.Lock()
	until, ok := r.until[key]
	if ok && !now.Before(until) {
		delete(r.until, key)
		ok = false
	}
	r.mu.Unlock()
	if !ok {
		return nil
	}
	wait := until.Sub(now)
	e := publish.Transient(publish.CodeRateLimit,
		fmt.Sprintf("Reddit: Rate-Limit erschöpft, nächster Versuch in %s.", wait.Round(time.Second)), nil)
	e.RetryAfter = wait
	e.RetryAt = until
	return e
}

// parseResetHeader reads X-Ratelimit-Reset (seconds until the window resets),
// ignoring non-finite or absurd values and clamping to publish.MaxRetryWait.
func parseResetHeader(h http.Header) time.Duration {
	if h == nil {
		return 0
	}
	s, err := strconv.ParseFloat(strings.TrimSpace(h.Get("X-Ratelimit-Reset")), 64)
	if err != nil || math.IsNaN(s) || math.IsInf(s, 0) || s <= 0 || s >= 1e6 {
		return 0
	}
	d := time.Duration(s * float64(time.Second))
	if d > publish.MaxRetryWait {
		return publish.MaxRetryWait
	}
	return d
}

// parseRateHeaders reads X-Ratelimit-Remaining and X-Ratelimit-Reset
// (seconds until the window resets).
func parseRateHeaders(h http.Header) (remaining float64, reset time.Duration, ok bool) {
	if h == nil {
		return 0, 0, false
	}
	rem := strings.TrimSpace(h.Get("X-Ratelimit-Remaining"))
	if rem == "" {
		return 0, 0, false
	}
	f, err := strconv.ParseFloat(rem, 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
		return 0, 0, false
	}
	return f, parseResetHeader(h), true
}

// observe records the rate-limit headers of a response and adjusts err:
//   - an exhausted window (remaining < 1) blocks further requests of key
//     until it resets;
//   - an HTTP 429 without Retry-After gets RetryAfter from
//     X-Ratelimit-Reset (or defaultRateLimitWait);
//   - any other 4xx error while the window is exhausted becomes a transient
//     rate-limit error, except 401, 403 and 404: they keep their meaning
//     (expired token, banned or forbidden, deleted post) so that permanent
//     rejections are not retried.
func (r *rateLimits) observe(key string, h http.Header, now time.Time, err error) error {
	remaining, reset, ok := parseRateHeaders(h)
	exhausted := ok && remaining < 1
	if exhausted {
		wait := reset
		if wait <= 0 {
			wait = defaultRateLimitWait
		}
		r.blockAt(key, now.Add(wait), now)
	}
	if err == nil {
		return nil
	}
	var pe *publish.Error
	if !errors.As(err, &pe) {
		return err
	}
	switch {
	case pe.Status == http.StatusTooManyRequests:
		if pe.RetryAfter > publish.MaxRetryWait {
			pe.RetryAfter = publish.MaxRetryWait
			pe.RetryAt = now.Add(pe.RetryAfter)
		} else if pe.RetryAfter <= 0 {
			pe.RetryAfter = reset
			if pe.RetryAfter <= 0 {
				pe.RetryAfter = parseResetHeader(h)
			}
			if pe.RetryAfter <= 0 {
				pe.RetryAfter = defaultRateLimitWait
			}
			pe.RetryAt = now.Add(pe.RetryAfter)
		} else if pe.RetryAt.IsZero() {
			pe.RetryAt = now.Add(pe.RetryAfter)
		}
		r.blockAt(key, pe.RetryAt, now)
	case exhausted && pe.Status >= 400 && pe.Status < 500 && pe.Status != http.StatusUnauthorized &&
		pe.Status != http.StatusForbidden && pe.Status != http.StatusNotFound:
		wait := reset
		if wait <= 0 {
			wait = defaultRateLimitWait
		}
		return &publish.Error{Kind: publish.KindTransient, Code: publish.CodeRateLimit, Status: pe.Status,
			RetryAfter: wait, RetryAt: now.Add(wait),
			Message: "Reddit: Rate-Limit erschöpft (" + strings.TrimSuffix(pe.Message, ".") + ").", Err: pe.Err}
	}
	return err
}
