package router

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/jobs"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/jobs/jobstest"
)

func TestRedisStatePause(t *testing.T) {
	rdb, prefix := jobstest.Redis(t)
	st := NewRedisState(rdb, prefix)
	keys := jobs.Keys{Prefix: prefix}
	ctx := context.Background()
	future := time.Now().Add(time.Hour).Truncate(time.Millisecond)

	tests := []struct {
		name       string
		setup      func(t *testing.T, a string)
		wantPaused bool
		wantReason string
		wantErr    bool
	}{
		{name: "none", setup: func(*testing.T, string) {}},
		{name: "active", setup: func(t *testing.T, a string) {
			if err := st.Pause(ctx, a, future, "limit"); err != nil {
				t.Fatal(err)
			}
		}, wantPaused: true, wantReason: "limit"},
		{name: "past time is a no-op", setup: func(t *testing.T, a string) {
			if err := st.Pause(ctx, a, time.Now().Add(-time.Minute), "old"); err != nil {
				t.Fatal(err)
			}
			if n, _ := rdb.Exists(ctx, keys.Paused(a)).Result(); n != 0 {
				t.Fatal("pause key written for a past time")
			}
		}},
		{name: "corrupt value", setup: func(t *testing.T, a string) {
			rdb.Set(ctx, keys.Paused(a), "not json", time.Hour)
		}, wantErr: true},
		{name: "stored end already passed", setup: func(t *testing.T, a string) {
			rdb.Set(ctx, keys.Paused(a), `{"until":"2000-01-01T00:00:00Z","reason":"x"}`, time.Hour)
		}},
		{name: "unpaused", setup: func(t *testing.T, a string) {
			if err := st.Pause(ctx, a, future, "limit"); err != nil {
				t.Fatal(err)
			}
			if err := st.Unpause(ctx, a); err != nil {
				t.Fatal(err)
			}
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			a := "adapter-" + tc.name
			tc.setup(t, a)
			until, reason, err := st.PauseInfo(ctx, a)
			if tc.wantErr {
				var syn *json.SyntaxError
				if !errors.As(err, &syn) {
					t.Fatalf("PauseInfo err = %v, want wrapped *json.SyntaxError", err)
				}
				if n, _ := rdb.Exists(ctx, keys.Paused(a)).Result(); n != 0 {
					t.Fatal("corrupt pause key was not deleted")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if tc.wantPaused != !until.IsZero() || reason != tc.wantReason {
				t.Fatalf("PauseInfo = %v %q, want paused=%v reason %q", until, reason, tc.wantPaused, tc.wantReason)
			}
			if tc.wantPaused && !until.Equal(future) {
				t.Fatalf("until = %v, want %v", until, future)
			}
			p, err := st.PausedUntil(ctx, a)
			if err != nil || !p.Equal(until) {
				t.Fatalf("PausedUntil = %v %v", p, err)
			}
		})
	}
}

func TestRedisStatePauseDoesNotShortenActivePause(t *testing.T) {
	rdb, prefix := jobstest.Redis(t)
	st := NewRedisState(rdb, prefix)
	ctx := context.Background()
	longer := time.Now().Add(2 * time.Hour).Truncate(time.Millisecond)
	shorter := time.Now().Add(30 * time.Minute).Truncate(time.Millisecond)
	evenLonger := time.Now().Add(3 * time.Hour).Truncate(time.Millisecond)

	if err := st.Pause(ctx, "a", longer, "long limit"); err != nil {
		t.Fatal(err)
	}
	if err := st.Pause(ctx, "a", shorter, "short limit"); err != nil {
		t.Fatal(err)
	}
	until, reason, err := st.PauseInfo(ctx, "a")
	if err != nil || !until.Equal(longer) || reason != "long limit" {
		t.Fatalf("after shorter pause: %v %q err=%v, want %v %q", until, reason, err, longer, "long limit")
	}
	if err := st.Pause(ctx, "a", evenLonger, "extended limit"); err != nil {
		t.Fatal(err)
	}
	until, reason, err = st.PauseInfo(ctx, "a")
	if err != nil || !until.Equal(evenLonger) || reason != "extended limit" {
		t.Fatalf("after longer pause: %v %q err=%v, want %v %q", until, reason, err, evenLonger, "extended limit")
	}
}

func TestRedisStateHealth(t *testing.T) {
	rdb, prefix := jobstest.Redis(t)
	st := NewRedisState(rdb, prefix)
	ctx := context.Background()
	steps := []struct {
		set  domain.AdapterHealth
		want domain.AdapterHealth
	}{
		{domain.HealthUp, domain.HealthUp},
		{domain.HealthPaused, domain.HealthUp}, // the pause key carries PAUSED
		{domain.HealthNotLoggedIn, domain.HealthNotLoggedIn},
		{"", ""}, // deletes
	}
	if h, err := st.Health(ctx, "a"); err != nil || h != "" {
		t.Fatalf("unknown health = %q %v", h, err)
	}
	for _, s := range steps {
		if err := st.SetHealth(ctx, "a", s.set); err != nil {
			t.Fatal(err)
		}
		if h, err := st.Health(ctx, "a"); err != nil || h != s.want {
			t.Fatalf("after SetHealth(%q): %q %v, want %q", s.set, h, err, s.want)
		}
	}
}

func TestDefaultSleep(t *testing.T) {
	r := New(nil)
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	tests := []struct {
		name string
		ctx  context.Context
		d    time.Duration
		want error
		max  time.Duration
	}{
		{"zero", context.Background(), 0, nil, 100 * time.Millisecond},
		{"negative on canceled context", canceled, -time.Second, context.Canceled, 100 * time.Millisecond},
		{"short", context.Background(), 20 * time.Millisecond, nil, time.Second},
		{"canceled context ends a long sleep", canceled, time.Hour, context.Canceled, time.Second},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			start := time.Now()
			if err := r.sleep(tc.ctx, tc.d); !errors.Is(err, tc.want) {
				t.Fatalf("sleep = %v, want %v", err, tc.want)
			}
			if el := time.Since(start); el > tc.max || (tc.want == nil && el < tc.d) {
				t.Fatalf("slept %s", el)
			}
		})
	}
}

// A router without state skips health updates instead of panicking.
func TestSetHealthWithoutState(t *testing.T) {
	New(nil).setHealth(context.Background(), "a", domain.HealthUp)
}
