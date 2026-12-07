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
