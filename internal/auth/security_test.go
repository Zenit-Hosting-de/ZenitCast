package auth

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store/storetest"
)

func TestRateKey(t *testing.T) {
	for in, want := range map[string]string{
		"192.0.2.1":            "192.0.2.1",
		"::ffff:192.0.2.1":     "192.0.2.1",
		"2001:db8:1:2:3:4:5:6": "2001:db8:1:2::/64",
		"2001:db8:1:2:ffff::1": "2001:db8:1:2::/64",
		"2001:db8:1:3::1":      "2001:db8:1:3::/64",
		"not-an-ip":            "not-an-ip",
		"":                     "",
	} {
		if got := rateKey(in); got != want {
			t.Errorf("rateKey(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestLoginRateLimitPerIPv6Prefix(t *testing.T) {
	st := storetest.New(t)
	ctx := context.Background()
	s, _, _ := newSvc(t, st, func(o *Options) { o.LoginLimit = RateLimit{Burst: 2, Interval: time.Hour} })
	setupAdmin(t, s)
	// Rotating the interface identifier within one /64 does not help.
	for i, ip := range []string{"2001:db8:0:1::a", "2001:db8:0:1::b"} {
		if _, _, err := s.Login(ctx, "admin", "wrong-password", ClientInfo{IP: ip}); !errors.Is(err, ErrInvalidCredentials) {
			t.Fatalf("attempt %d: %v", i, err)
		}
	}
	if _, _, err := s.Login(ctx, "admin", "supersecret1", ClientInfo{IP: "2001:db8:0:1::c"}); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("same /64 must be limited: %v", err)
	}
	if _, _, err := s.Login(ctx, "admin", "supersecret1", ClientInfo{IP: "2001:db8:0:2::a"}); err != nil {
		t.Fatalf("other /64 must not be limited: %v", err)
	}
}

func TestLoginSuccessDoesNotClearFailuresForOtherAccounts(t *testing.T) {
	st := storetest.New(t)
	ctx := context.Background()
	s, _, _ := newSvc(t, st, func(o *Options) { o.LoginLimit = RateLimit{Burst: 3, Interval: time.Hour} })
	setupAdmin(t, s)
	if _, err := s.CreateUser(ctx, "admin", UserInput{Username: "insider", Password: "insider-pass-1", Role: domain.RoleEditor}); err != nil {
		t.Fatal(err)
	}
	ip := ClientInfo{IP: "192.0.2.50"}
	// Two guesses against admin, then a valid login to the own account.
	for i := 0; i < 2; i++ {
		if _, _, err := s.Login(ctx, "admin", "guess", ip); !errors.Is(err, ErrInvalidCredentials) {
			t.Fatalf("guess %d: %v", i, err)
		}
	}
	if _, _, err := s.Login(ctx, "insider", "insider-pass-1", ip); err != nil {
		t.Fatal(err)
	}
	// The earlier guesses must still count.
	if _, _, err := s.Login(ctx, "admin", "guess", ip); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatal(err)
	}
	if _, _, err := s.Login(ctx, "admin", "guess", ip); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("own login must not clear guesses at other accounts: %v", err)
	}
}

func TestPasswordMinLength(t *testing.T) {
	st := storetest.New(t)
	ctx := context.Background()
	s, _, _ := newSvc(t, st, nil)
	setupAdmin(t, s)
	_, err := s.CreateUser(ctx, "admin", UserInput{Username: "kurz", Password: "elf-zeichen", Role: domain.RoleEditor})
	var verr *ValidationError
	if !errors.As(err, &verr) || len(verr.Fields) != 1 || verr.Fields[0].Path != "password" ||
		verr.Fields[0].Message != "Das Passwort muss mindestens 12 Zeichen lang sein." {
		t.Fatalf("11 characters accepted or wrong message: %v", err)
	}
	// Characters, not bytes, count.
	if _, err := s.CreateUser(ctx, "admin", UserInput{Username: "umlaut", Password: strings.Repeat("ä", 11), Role: domain.RoleEditor}); !errors.As(err, &verr) {
		t.Fatalf("11 umlauts accepted: %v", err)
	}
	if _, err := s.CreateUser(ctx, "admin", UserInput{Username: "lang", Password: "zwoelf-zeich", Role: domain.RoleEditor}); err != nil {
		t.Fatalf("12 characters rejected: %v", err)
	}
	if _, err := s.ResetPassword(ctx, "lang", "elf-zeichen"); !errors.As(err, &verr) {
		t.Fatalf("reset with 11 characters: %v", err)
	}
}

func TestCookieName(t *testing.T) {
	st := storetest.New(t)
	plain, _, _ := newSvc(t, st, nil)
	if plain.CookieName() != DefaultCookieName {
		t.Fatalf("plain: %q", plain.CookieName())
	}
	secure, _, _ := newSvc(t, st, func(o *Options) { o.SecureCookies = true })
	if secure.CookieName() != SecureCookieName || !strings.HasPrefix(SecureCookieName, "__Host-") {
		t.Fatalf("secure: %q", secure.CookieName())
	}
	custom, _, _ := newSvc(t, st, func(o *Options) { o.SecureCookies = true; o.CookieName = "own" })
	if custom.CookieName() != "own" {
		t.Fatalf("custom: %q", custom.CookieName())
	}
}

func TestLoginCreatesFreshSessionAndLogoutInvalidates(t *testing.T) {
	st := storetest.New(t)
	ctx := context.Background()
	s, _, _ := newSvc(t, st, nil)
	setupAdmin(t, s)
	_, a, err := s.Login(ctx, "admin", "supersecret1", client)
	if err != nil {
		t.Fatal(err)
	}
	_, b, err := s.Login(ctx, "admin", "supersecret1", client)
	if err != nil {
		t.Fatal(err)
	}
	if a.Token == b.Token || a.CSRFToken == b.CSRFToken || a.Token == a.CSRFToken {
		t.Fatal("login must issue new, distinct tokens")
	}
	if err := s.Logout(ctx, a.Token); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Authenticate(ctx, a.Token); !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("token valid after logout: %v", err)
	}
	if _, err := s.Authenticate(ctx, b.Token); err != nil {
		t.Fatalf("other session ended by logout: %v", err)
	}
}

func TestArgon2ConcurrencyIsCapped(t *testing.T) {
	p := Argon2Params{Memory: 8, Iterations: 1, Parallelism: 1, SaltLength: 8, KeyLength: 16}
	h, err := HashPassword("pw", p)
	if err != nil {
		t.Fatal(err)
	}
	// Occupy every slot; a further verification must wait.
	for i := 0; i < cap(argonSlots); i++ {
		argonSlots <- struct{}{}
	}
	done := make(chan bool, 1)
	go func() { done <- VerifyPassword("pw", h) }()
	select {
	case <-done:
		t.Fatal("argon2 ran although all slots were taken")
	case <-time.After(100 * time.Millisecond):
	}
	for i := 0; i < cap(argonSlots); i++ {
		<-argonSlots
	}
	select {
	case ok := <-done:
		if !ok {
			t.Fatal("verification failed")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("verification did not resume after slots were freed")
	}
}

func TestLoginRateLimitPerUsername(t *testing.T) {
	st := storetest.New(t)
	ctx := context.Background()
	s, _, _ := newSvc(t, st, func(o *Options) { o.LoginUserLimit = RateLimit{Burst: 2, Interval: time.Hour} })
	setupAdmin(t, s)
	// Rotating IPv4 addresses does not help against one account; case and
	// spaces map to the same name.
	for i, name := range []string{"admin", " ADMIN "} {
		if _, _, err := s.Login(ctx, name, "guess", ClientInfo{IP: fmt.Sprintf("198.51.100.%d", i+1)}); !errors.Is(err, ErrInvalidCredentials) {
			t.Fatalf("guess %d: %v", i, err)
		}
	}
	if _, _, err := s.Login(ctx, "admin", "supersecret1", ClientInfo{IP: "198.51.100.9"}); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("account must be limited across IPs: %v", err)
	}
	// Unknown names are limited the same way (no account enumeration).
	for i := 0; i < 2; i++ {
		if _, _, err := s.Login(ctx, "nobody", "guess", ClientInfo{IP: fmt.Sprintf("203.0.113.%d", i+1)}); !errors.Is(err, ErrInvalidCredentials) {
			t.Fatalf("unknown %d: %v", i, err)
		}
	}
	if _, _, err := s.Login(ctx, "nobody", "guess", ClientInfo{IP: "203.0.113.9"}); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("unknown name must be limited too: %v", err)
	}
}

func TestLoginUserLimitDoesNotSpendIPToken(t *testing.T) {
	st := storetest.New(t)
	ctx := context.Background()
	s, _, _ := newSvc(t, st, func(o *Options) {
		o.LoginLimit = RateLimit{Burst: 2, Interval: time.Hour}
		o.LoginUserLimit = RateLimit{Burst: 1, Interval: time.Hour}
	})
	setupAdmin(t, s)
	ip := ClientInfo{IP: "192.0.2.77"}
	if _, _, err := s.Login(ctx, "admin", "guess", ip); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatal(err)
	}
	if _, _, err := s.Login(ctx, "admin", "guess", ip); !errors.Is(err, ErrRateLimited) {
		t.Fatal(err)
	}
	// The IP still has its second token for another account.
	if _, _, err := s.Login(ctx, "other", "guess", ip); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("per-user rejection must not spend the IP token: %v", err)
	}
}

func TestLoginBusyHashingAnswersRateLimited(t *testing.T) {
	st := storetest.New(t)
	ctx := context.Background()
	s, _, _ := newSvc(t, st, func(o *Options) { o.LoginUserLimit = RateLimit{Burst: 1, Interval: time.Hour} })
	setupAdmin(t, s)
	old := argonWait
	argonWait = 20 * time.Millisecond
	t.Cleanup(func() { argonWait = old })
	// Occupy every slot.
	for i := 0; i < cap(argonSlots); i++ {
		argonSlots <- struct{}{}
	}
	_, _, err := s.Login(ctx, "admin", "supersecret1", client)
	for i := 0; i < cap(argonSlots); i++ {
		<-argonSlots
	}
	var rl *RateLimitError
	if !errors.As(err, &rl) || rl.RetryAfter != argonWait {
		t.Fatalf("busy hashing must answer rate limited: %v", err)
	}
	// The busy attempt did not count: the single per-user token is back.
	if _, _, err := s.Login(ctx, "admin", "supersecret1", client); err != nil {
		t.Fatalf("login after busy: %v", err)
	}
}

func TestLimiterCapsBuckets(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	lim := NewLimiter(RateLimit{Burst: 1, Interval: time.Minute}, clock)
	lim.maxBuckets = 10

	// Fill with depleted keys and push well past the cap.
	for i := range 50 {
		now = now.Add(time.Millisecond)
		key := fmt.Sprintf("ip-%d", i)
		if ok, _ := lim.Allow(key); !ok {
			t.Fatalf("fresh key %s rejected", key)
		}
		if len(lim.buckets) > lim.maxBuckets {
			t.Fatalf("buckets grew to %d > %d", len(lim.buckets), lim.maxBuckets)
		}
	}

	// Refill makes existing buckets full; inserting a new key must evict full
	// buckets instead of dropping a fresh depleted key.
	now = now.Add(2 * time.Minute)
	if ok, _ := lim.Allow("fresh-active"); !ok {
		t.Fatal("fresh-active rejected")
	}
	if len(lim.buckets) > lim.maxBuckets {
		t.Fatalf("buckets after refill: %d > %d", len(lim.buckets), lim.maxBuckets)
	}
	if _, ok := lim.buckets["fresh-active"]; !ok {
		t.Fatal("active bucket should remain")
	}
}
