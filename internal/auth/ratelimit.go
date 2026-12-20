package auth

import (
	"math"
	"net/netip"
	"slices"
	"sync"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/netguard"
)

// RateLimit is a token bucket: Burst attempts at once, then one more every
// Interval.
type RateLimit struct {
	Burst    int
	Interval time.Duration
}

// Default limits per client IP, for logins also per username (so an attacker
// rotating IP addresses still gets only a few guesses per account), and for
// password changes per user ID.
var (
	DefaultLoginLimit     = RateLimit{Burst: 10, Interval: 30 * time.Second}
	DefaultLoginUserLimit = RateLimit{Burst: 20, Interval: time.Minute}
	DefaultPasswordLimit  = RateLimit{Burst: 10, Interval: time.Minute}
	DefaultSetupLimit     = RateLimit{Burst: 5, Interval: time.Minute}
)

const (
	// defaultMaxBuckets caps the number of tracked keys in a Limiter so
	// IP/username churn cannot exhaust memory.
	defaultMaxBuckets = 10000
	cleanupInterval   = 5 * time.Minute
)

type bucket struct {
	tokens float64
	last   time.Time
}

// Limiter is an in-memory per-key token-bucket limiter (per instance).
type Limiter struct {
	mu         sync.Mutex
	limit      RateLimit
	maxBuckets int
	buckets    map[string]*bucket
	now        func() time.Time
	sweep      time.Time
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
	return &Limiter{limit: l, maxBuckets: defaultMaxBuckets, buckets: map[string]*bucket{}, now: now}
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
		if l.maxBuckets > 0 && len(l.buckets) >= l.maxBuckets {
			l.evictFull(now)
			if len(l.buckets) >= l.maxBuckets {
				l.evictOldest()
			}
		}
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

func (b *bucket) projectedTokens(now time.Time, l RateLimit) float64 {
	elapsed := now.Sub(b.last)
	if elapsed <= 0 {
		return b.tokens
	}
	return math.Min(float64(l.Burst), b.tokens+float64(elapsed)/float64(l.Interval))
}

func (b *bucket) refill(now time.Time, l RateLimit) {
	if now.Sub(b.last) > 0 {
		b.tokens = b.projectedTokens(now, l)
		b.last = now
	}
}

// cleanup drops full buckets now and then so the map does not grow forever.
func (l *Limiter) cleanup(now time.Time) {
	if now.Sub(l.sweep) < cleanupInterval {
		return
	}
	l.evictFull(now)
}

func (l *Limiter) evictFull(now time.Time) {
	l.sweep = now
	for k, b := range l.buckets {
		if b.projectedTokens(now, l.limit) >= float64(l.limit.Burst) {
			delete(l.buckets, k)
		}
	}
}

// evictOldest drops the oldest 10% of buckets (at least 1) when every bucket
// is still depleted and the size cap is reached.
func (l *Limiter) evictOldest() {
	type entry struct {
		key  string
		last time.Time
	}
	entries := make([]entry, 0, len(l.buckets))
	for k, b := range l.buckets {
		entries = append(entries, entry{key: k, last: b.last})
	}
	slices.SortFunc(entries, func(a, b entry) int {
		return a.last.Compare(b.last)
	})
	drop := max(1, l.maxBuckets/10)
	if drop > len(entries) {
		drop = len(entries)
	}
	for _, e := range entries[:drop] {
		delete(l.buckets, e.key)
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
	a = netguard.Canonical(a)
	if a.Is4() {
		return a.String()
	}
	p, err := a.Prefix(64)
	if err != nil {
		return ip
	}
	return p.String()
}
