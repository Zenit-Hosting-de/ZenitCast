package auth

import (
	"fmt"
	"testing"
	"time"
)

func TestLimiterEvictFullPreservesOldestOrder(t *testing.T) {
	base := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	now := base
	lim := NewLimiter(RateLimit{Burst: 1, Interval: time.Hour}, func() time.Time { return now })
	lim.maxBuckets = 10

	// Insert 10 depleted buckets with strictly increasing timestamps.
	wantLast := make(map[string]time.Time, 10)
	for i := range 10 {
		now = base.Add(time.Duration(i) * time.Second)
		k := fmt.Sprintf("k-%d", i)
		if ok, _ := lim.Allow(k); !ok {
			t.Fatalf("bucket %s rejected unexpectedly", k)
		}
		wantLast[k] = now
	}

	// Advance time by less than Interval so no bucket is full.
	// Inserting a new key triggers evictFull(now) followed by evictOldest().
	// evictFull must not mutate surviving buckets' timestamps, so k-0 (the
	// oldest) is evicted deterministically and k-1..k-9 keep their original
	// last timestamps.
	now = base.Add(30 * time.Second)
	if ok, _ := lim.Allow("k-new"); !ok {
		t.Fatal("k-new rejected unexpectedly")
	}
	if _, exists := lim.buckets["k-0"]; exists {
		t.Fatal("oldest bucket k-0 should have been evicted")
	}
	if len(lim.buckets) != 10 {
		t.Fatalf("expected 10 buckets, got %d", len(lim.buckets))
	}
	for i := 1; i < 10; i++ {
		k := fmt.Sprintf("k-%d", i)
		b, exists := lim.buckets[k]
		if !exists {
			t.Fatalf("surviving bucket %s was evicted", k)
		}
		if !b.last.Equal(wantLast[k]) {
			t.Fatalf("bucket %s last mutated by evictFull: got %v, want %v", k, b.last, wantLast[k])
		}
		if b.tokens != 0 {
			t.Fatalf("bucket %s tokens mutated by evictFull: got %v, want 0", k, b.tokens)
		}
	}
}
