package auth

import (
	"math"
	"net/netip"
	"sync"
	"time"
)

// RateLimit is a token bucket: Burst attempts at once, then one more every
// Interval.
type RateLimit struct {
	Burst    int
	Interval time.Duration
}

// Default limits per client IP, and for logins also per username (so an
// attacker rotating IP addresses still gets only a few guesses per account).
var (
	DefaultLoginLimit     = RateLimit{Burst: 10, Interval: 30 * time.Second}
	DefaultLoginUserLimit = RateLimit{Burst: 20, Interval: time.Minute}
	DefaultSetupLimit     = RateLimit{Burst: 5, Interval: time.Minute}
)

type bucket struct {
	tokens float64
	last   time.Time
}

// Limiter is an in-memory per-key token-bucket limiter (per instance).
type Limiter struct {
	mu      sync.Mutex
	limit   RateLimit
	buckets map[string]*bucket
	now     func() time.Time
	sweep   time.Time
}

// NewLimiter creates a limiter. now may be nil (time.Now).
func NewLimiter(l RateLimit, now func() time.Time) *Limiter {
	if l.Burst <= 0 {
		l.Burst = 1
	}
	if l.Interval <= 0 {
		l.Interval = time.Second
	}
	if now == nil {
		now = time.Now
	}
	return &Limiter{limit: l, buckets: map[string]*bucket{}, now: now}
}

// Allow consumes one token for key. When none is left it returns false and
// the time until the next token.
func (l *Limiter) Allow(key string) (bool, time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	l.cleanup(now)
	b, ok := l.buckets[key]
	if !ok {
		b = &bucket{tokens: float64(l.limit.Burst), last: now}
		l.buckets[key] = b
	}
	b.refill(now, l.limit)
	if b.tokens >= 1 {
		b.tokens--
		return true, 0
	}
	wait := time.Duration((1 - b.tokens) * float64(l.limit.Interval))
	return false, wait
}

// Refund gives back the token of one allowed attempt, e.g. after a
// successful login. Unlike Reset it keeps the tokens spent on earlier
// failures, which may have targeted other accounts.
func (l *Limiter) Refund(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if b, ok := l.buckets[key]; ok {
		b.refill(l.now(), l.limit)
		b.tokens = math.Min(float64(l.limit.Burst), b.tokens+1)
	}
}

// Reset forgets key (e.g. after a successful login).
func (l *Limiter) Reset(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.buckets, key)
}

func (b *bucket) refill(now time.Time, l RateLimit) {
	elapsed := now.Sub(b.last)
	if elapsed > 0 {
		b.tokens = math.Min(float64(l.Burst), b.tokens+float64(elapsed)/float64(l.Interval))
		b.last = now
	}
}

// cleanup drops full buckets now and then so the map does not grow forever.
func (l *Limiter) cleanup(now time.Time) {
	if now.Sub(l.sweep) < 5*time.Minute {
		return
	}
	l.sweep = now
	for k, b := range l.buckets {
		b.refill(now, l.limit)
		if b.tokens >= float64(l.limit.Burst) {
			delete(l.buckets, k)
		}
	}
}

// rateKey returns the limiter key of a client IP. IPv6 clients are limited
// per /64, the smallest prefix a single host usually gets: otherwise one
// attacker could rotate through 2^64 addresses. IPv4 and unparsable values
// are used as they are.
func rateKey(ip string) string {
	a, err := netip.ParseAddr(ip)
	if err != nil {
		return ip
	}
	a = a.Unmap()
	if a.Is4() {
		return a.String()
	}
	p, err := a.Prefix(64)
	if err != nil {
		return ip
	}
	return p.String()
}
