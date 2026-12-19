package reddit

import (
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
)

func TestRateLimitsObserve(t *testing.T) {
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	hdr := func(rem, reset string) http.Header {
		h := http.Header{}
		if rem != "" {
			h.Set("X-Ratelimit-Remaining", rem)
		}
		if reset != "" {
			h.Set("X-Ratelimit-Reset", reset)
		}
		return h
	}
	status := func(code int, retry time.Duration) error {
		kind := publish.KindPermanent
		if code == 429 || code >= 500 {
			kind = publish.KindTransient
		}
		return &publish.Error{Kind: kind, Code: "orig", Status: code, RetryAfter: retry, Message: "m"}
	}
	plain := errors.New("plain")
	tests := []struct {
		name      string
		h         http.Header
		err       error
		wantErr   error // identity check when set
		code      string
		transient bool
		retry     time.Duration
		blocked   time.Duration // 0: key must not be blocked afterwards
	}{
		{name: "no headers, no error", h: nil},
		{name: "quota left", h: hdr("12.0", "300")},
		{name: "unparsable remaining ignored", h: hdr("lots", "300")},
		{name: "exhausted blocks until reset", h: hdr("0.0", "42"), blocked: 42 * time.Second},
		{name: "exhausted without reset uses default", h: hdr("0", ""), blocked: defaultRateLimitWait},
		{name: "exhausted with absurd reset uses default", h: hdr("0.4", "9999999"), blocked: defaultRateLimitWait},
		{name: "plain error untouched", h: hdr("0", "10"), err: plain, wantErr: plain, blocked: 10 * time.Second},
		{name: "429 keeps own retry-after", h: hdr("5", "100"), err: status(429, 7*time.Second),
			code: "orig", transient: true, retry: 7 * time.Second, blocked: 7 * time.Second},
		{name: "429 without retry-after uses reset", h: hdr("0", "100"), err: status(429, 0),
			code: "orig", transient: true, retry: 100 * time.Second, blocked: 100 * time.Second},
		{name: "429 without any hint uses default", h: nil, err: status(429, 0),
			code: "orig", transient: true, retry: defaultRateLimitWait, blocked: defaultRateLimitWait},
		{name: "400 while exhausted becomes rate limit", h: hdr("0", "30"), err: status(400, 0),
			code: publish.CodeRateLimit, transient: true, retry: 30 * time.Second, blocked: 30 * time.Second},
		{name: "422 while exhausted without reset", h: hdr("0", ""), err: status(422, 0),
			code: publish.CodeRateLimit, transient: true, retry: defaultRateLimitWait, blocked: defaultRateLimitWait},
		{name: "400 with quota left stays permanent", h: hdr("3", "30"), err: status(400, 0), code: "orig"},
		{name: "401 while exhausted keeps auth meaning", h: hdr("0", "30"), err: status(401, 0), code: "orig", blocked: 30 * time.Second},
		{name: "403 while exhausted keeps meaning", h: hdr("0", "30"), err: status(403, 0), code: "orig", blocked: 30 * time.Second},
		{name: "404 while exhausted keeps meaning", h: hdr("0", "30"), err: status(404, 0), code: "orig", blocked: 30 * time.Second},
		{name: "500 while exhausted stays server error", h: hdr("0", "30"), err: status(500, 0), code: "orig", transient: true, blocked: 30 * time.Second},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := newRateLimits()
			err := r.observe("acc", tt.h, now, tt.err)
			if tt.err == nil {
				if err != nil {
					t.Fatalf("err %v", err)
				}
			} else if tt.wantErr != nil {
				if err != tt.wantErr {
					t.Fatalf("err %v, want %v", err, tt.wantErr)
				}
			} else {
				var pe *publish.Error
				if !errors.As(err, &pe) {
					t.Fatalf("err %T %v", err, err)
				}
				if pe.Code != tt.code || publish.IsTransient(err) != tt.transient || pe.RetryAfter != tt.retry {
					t.Fatalf("got %+v, want code %s transient %v retry %v", pe, tt.code, tt.transient, tt.retry)
				}
			}
			cerr := r.check("acc", now)
			if tt.blocked == 0 {
				if cerr != nil {
					t.Fatalf("unexpectedly blocked: %v", cerr)
				}
				return
			}
			if d, ok := publish.RetryAfter(cerr); !ok || d != tt.blocked || publish.ErrorCode(cerr) != publish.CodeRateLimit {
				t.Fatalf("check = %v (%v), want block %v", cerr, d, tt.blocked)
			}
			if r.check("acc", now.Add(tt.blocked)) != nil {
				t.Fatal("still blocked at reset time")
			}
			if r.check("other", now) != nil {
				t.Fatal("other key blocked")
			}
		})
	}
}

func TestRateLimitsBlock(t *testing.T) {
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	r := newRateLimits()
	r.block("", now.Add(time.Hour))
	if r.check("", now) != nil || len(r.until) != 0 {
		t.Fatal("empty key must never block")
	}
	r.block("k", now.Add(time.Minute))
	r.block("k", now.Add(time.Second)) // an earlier reset must not shorten the block
	if d, _ := publish.RetryAfter(r.check("k", now)); d != time.Minute {
		t.Fatalf("block shortened to %v", d)
	}
	r.block("k", now.Add(2*time.Minute))
	if d, _ := publish.RetryAfter(r.check("k", now)); d != 2*time.Minute {
		t.Fatalf("block not extended: %v", d)
	}
	if r.check("k", now.Add(2*time.Minute)) != nil {
		t.Fatal("expired block must clear")
	}
	if _, ok := r.until["k"]; ok {
		t.Fatal("expired block not removed")
	}
}

func TestRateLimitsRetryAtAndBound(t *testing.T) {
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	r := newRateLimits()

	// check sets RetryAt == until.
	until := now.Add(45 * time.Second)
	r.blockAt("k1", until, now)
	pe := r.check("k1", now).(*publish.Error)
	if pe.RetryAfter != 45*time.Second || !pe.RetryAt.Equal(until) {
		t.Fatalf("check: RetryAfter=%v RetryAt=%v", pe.RetryAfter, pe.RetryAt)
	}

	// observe 429 sets RetryAt.
	h := http.Header{"X-Ratelimit-Remaining": {"0"}, "X-Ratelimit-Reset": {"30"}}
	e429 := r.observe("k2", h, now, &publish.Error{Kind: publish.KindTransient, Code: publish.CodeRateLimit, Status: 429}).(*publish.Error)
	if e429.RetryAfter != 30*time.Second || !e429.RetryAt.Equal(now.Add(30*time.Second)) {
		t.Fatalf("429: RetryAfter=%v RetryAt=%v", e429.RetryAfter, e429.RetryAt)
	}

	// observe exhausted-4xx sets RetryAt.
	e400 := r.observe("k3", h, now, &publish.Error{Kind: publish.KindPermanent, Code: publish.CodeRejected, Status: 400}).(*publish.Error)
	if e400.RetryAfter != 30*time.Second || !e400.RetryAt.Equal(now.Add(30*time.Second)) {
		t.Fatalf("400 exhausted: RetryAfter=%v RetryAt=%v", e400.RetryAfter, e400.RetryAt)
	}

	// Bounding: expired entries are pruned first, then earliest-expiring evicted.
	r2 := newRateLimits()
	r2.blockAt("expired", now.Add(-time.Second), now)
	r2.blockAt("soonest", now.Add(time.Minute), now)
	for i := 0; i < maxRateLimitEntries-1; i++ {
		r2.blockAt("k-"+string(rune(i/100+'a'))+"-"+time.Duration(i).String(), now.Add(time.Hour), now)
	}
	if _, ok := r2.until["expired"]; ok {
		t.Fatal("expired entry not pruned")
	}
	if len(r2.until) != maxRateLimitEntries {
		t.Fatalf("len = %d, want %d", len(r2.until), maxRateLimitEntries)
	}
	// Adding one more active key must evict "soonest".
	r2.blockAt("overflow", now.Add(2*time.Hour), now)
	if len(r2.until) != maxRateLimitEntries {
		t.Fatalf("len after overflow = %d, want %d", len(r2.until), maxRateLimitEntries)
	}
	if _, ok := r2.until["soonest"]; ok {
		t.Fatal("earliest-expiring entry was not evicted")
	}
}

func TestRateLimitsHeaderEdgeCases(t *testing.T) {
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)

	// Non-finite X-Ratelimit-Remaining values are ignored.
	for _, rem := range []string{"NaN", "+Inf", "-Inf"} {
		if _, _, ok := parseRateHeaders(http.Header{"X-Ratelimit-Remaining": {rem}, "X-Ratelimit-Reset": {"30"}}); ok {
			t.Errorf("parseRateHeaders accepted remaining=%q", rem)
		}
	}
	// Non-finite X-Ratelimit-Reset values yield 0 (default wait used on exhaustion).
	for _, rst := range []string{"NaN", "+Inf", "-Inf", "-5", "1000000"} {
		if d := parseResetHeader(http.Header{"X-Ratelimit-Reset": {rst}}); d != 0 {
			t.Errorf("parseResetHeader(%q) = %v, want 0", rst, d)
		}
	}
	// Values between MaxRetryWait (7d) and 1e6 clamp to MaxRetryWait.
	if d := parseResetHeader(http.Header{"X-Ratelimit-Reset": {"900000"}}); d != publish.MaxRetryWait {
		t.Fatalf("parseResetHeader(900000) = %v, want %v", d, publish.MaxRetryWait)
	}

	// 429 with X-Ratelimit-Reset and no X-Ratelimit-Remaining uses X-Ratelimit-Reset.
	r := newRateLimits()
	e := r.observe("acc", http.Header{"X-Ratelimit-Reset": {"55"}}, now,
		&publish.Error{Kind: publish.KindTransient, Code: publish.CodeRateLimit, Status: 429}).(*publish.Error)
	if e.RetryAfter != 55*time.Second || !e.RetryAt.Equal(now.Add(55*time.Second)) {
		t.Fatalf("429 reset-only: RetryAfter=%v RetryAt=%v", e.RetryAfter, e.RetryAt)
	}
	if d, _ := publish.RetryAfter(r.check("acc", now)); d != 55*time.Second {
		t.Fatalf("account not blocked for 55s: %v", d)
	}

	// Oversized RetryAfter on 429 is clamped to MaxRetryWait.
	r2 := newRateLimits()
	e2 := r2.observe("acc2", nil, now,
		&publish.Error{Kind: publish.KindTransient, Code: publish.CodeRateLimit, Status: 429, RetryAfter: 30 * 24 * time.Hour}).(*publish.Error)
	if e2.RetryAfter != publish.MaxRetryWait || !e2.RetryAt.Equal(now.Add(publish.MaxRetryWait)) {
		t.Fatalf("oversized RetryAfter: RetryAfter=%v RetryAt=%v", e2.RetryAfter, e2.RetryAt)
	}
}
