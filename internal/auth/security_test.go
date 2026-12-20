package auth

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store/storetest"
)

func TestRateKey(t *testing.T) {
	for in, want := range map[string]string{
		"192.0.2.1":             "192.0.2.1",
		"::ffff:192.0.2.1":      "192.0.2.1",
		"::ffff:192.0.2.1%eth0": "192.0.2.1",
		"2001:db8:1:2:3:4:5:6":  "2001:db8:1:2::/64",
		"2001:db8:1:2:ffff::1":  "2001:db8:1:2::/64",
		"2001:db8:1:2::1%eth0":  "2001:db8:1:2::/64",
		"2001:db8:1:3::1":       "2001:db8:1:3::/64",
		"64:ff9b::192.0.2.1":    "192.0.2.1",
		"::ffff:0:192.0.2.1":    "192.0.2.1",
		"2002:c000:0201::1":     "192.0.2.1",
		"not-an-ip":             "not-an-ip",
		"":                      "",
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
	taken := 0
	release := func() {
		for ; taken > 0; taken-- {
			<-argonSlots
		}
	}
	defer release()
	for i := 0; i < cap(argonSlots); i++ {
		argonSlots <- struct{}{}
		taken++
	}
	done := make(chan bool, 1)
	go func() { done <- VerifyPassword("pw", h) }()
	select {
	case <-done:
		t.Fatal("argon2 ran although all slots were taken")
	case <-time.After(100 * time.Millisecond):
	}
	release()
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
	taken := 0
	release := func() {
		for ; taken > 0; taken-- {
			<-argonSlots
		}
	}
	defer release()
	for i := 0; i < cap(argonSlots); i++ {
		argonSlots <- struct{}{}
		taken++
	}
	_, _, err := s.Login(ctx, "admin", "supersecret1", client)
	release()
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

func TestDecodeHashStrict(t *testing.T) {
	bad := []string{
		"junk$argon2id$v=19$m=1024,t=1,p=1$c2FsdHNhbHQ$aGFzaGhhc2hoYXNoaGFzaA",
		"$argon2id$v=19x$m=1024,t=1,p=1$c2FsdHNhbHQ$aGFzaGhhc2hoYXNoaGFzaA",
		"$argon2id$v=19$m=1024,t=1,p=1x$c2FsdHNhbHQ$aGFzaGhhc2hoYXNoaGFzaA",
		"$argon2id$v=18$m=1024,t=1,p=1$c2FsdHNhbHQ$aGFzaGhhc2hoYXNoaGFzaA",
		"$argon2id$v=19$m=1024,t=101,p=1$c2FsdHNhbHQ$aGFzaGhhc2hoYXNoaGFzaA",
		"$argon2id$v=19$m=1024,t=1,p=0$c2FsdHNhbHQ$aGFzaGhhc2hoYXNoaGFzaA",
		"$argon2id$v=19$m=1024,t=1,p=1$c2FsdA$aGFzaGhhc2hoYXNoaGFzaA",
		"$argon2id$v=19$m=1024,t=1,p=1$c2FsdHNhbHQ$c2hvcnQ",
		"$argon2id$v=19$m=1024,t=1,p=1$c2Fs\ndHNhbHQ$aGFzaGhhc2hoYXNoaGFzaA",
		"$argon2id$v=19$m=1024,t=1,p=1$c2FsdHNhbHR$aGFzaGhhc2hoYXNoaGFzaA", // non-zero trailing padding bits
		"$argon2id$v=19$m=1024,t=1,p=1$" + base64.RawStdEncoding.EncodeToString(make([]byte, 1025)) + "$aGFzaGhhc2hoYXNoaGFzaA",
		"$argon2id$v=19$m=1024,t=1,p=1$c2FsdHNhbHQ$" + base64.RawStdEncoding.EncodeToString(make([]byte, 1025)),
	}
	for _, encoded := range bad {
		if _, _, _, err := decodeHash(encoded); !errors.Is(err, ErrInvalidHash) {
			t.Errorf("decodeHash(%q) err = %v, want ErrInvalidHash", encoded, err)
		}
		if VerifyPassword("pw", encoded) {
			t.Errorf("VerifyPassword accepted malformed hash %q", encoded)
		}
	}
}

func TestRequireCSRFEdgeCases(t *testing.T) {
	called := false
	h := RequireCSRF(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
		w.WriteHeader(http.StatusOK)
	}))

	// Empty CSRF token on Principal must never pass even with non-empty header.
	pEmpty := &Principal{User: domain.User{Role: domain.RoleAdmin}, CSRFToken: ""}
	req := httptest.NewRequest(http.MethodPost, "/x", nil)
	req = req.WithContext(WithPrincipal(req.Context(), pEmpty))
	req.Header.Set(CSRFHeader, "anything")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden || called {
		t.Fatalf("empty session CSRF token allowed: code=%d called=%v", rec.Code, called)
	}

	// Unknown / lowercase methods fail closed and require CSRF.
	p := &Principal{User: domain.User{Role: domain.RoleAdmin}, CSRFToken: "tok-123"}
	for _, method := range []string{"PROPFIND", "get", http.MethodPut, http.MethodPatch, http.MethodDelete} {
		called = false
		r := httptest.NewRequest(method, "/x", nil)
		r = r.WithContext(WithPrincipal(r.Context(), p))
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != http.StatusForbidden || called {
			t.Errorf("method %q without CSRF allowed: code=%d called=%v", method, w.Code, called)
		}
	}

	// Matching token succeeds on non-safe method.
	called = false
	r := httptest.NewRequest(http.MethodDelete, "/x", nil)
	r = r.WithContext(WithPrincipal(r.Context(), p))
	r.Header.Set(CSRFHeader, "tok-123")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusOK || !called {
		t.Fatalf("valid CSRF rejected: code=%d called=%v", w.Code, called)
	}
}

func TestLimiterClockSkewAndRefund(t *testing.T) {
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	l := NewLimiter(RateLimit{Burst: 2, Interval: time.Minute}, func() time.Time { return now })

	// Refund on unknown key is a safe no-op.
	l.Refund("missing")
	if len(l.buckets) != 0 {
		t.Fatalf("Refund created bucket for missing key")
	}

	if ok, _ := l.Allow("k"); !ok {
		t.Fatal("first token denied")
	}
	// Clock moves backwards: must not panic or grant extra tokens.
	now = now.Add(-10 * time.Minute)
	if ok, _ := l.Allow("k"); !ok {
		t.Fatal("second token denied")
	}
	if ok, _ := l.Allow("k"); ok {
		t.Fatal("third token allowed after backward clock jump")
	}
	// Multiple refunds must never exceed Burst.
	for range 5 {
		l.Refund("k")
	}
	if l.buckets["k"].tokens != 2 {
		t.Fatalf("tokens after repeated refunds = %v, want 2", l.buckets["k"].tokens)
	}
}

func TestClientIPEdgeCases(t *testing.T) {
	s, err := New(Options{Store: &store.Store{}, Argon2: cheap, TrustedProxies: []string{"10.0.0.0/8"}})
	if err != nil {
		t.Fatal(err)
	}
	// Trailing empty hop fails closed to proxy IP.
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.RemoteAddr = "10.1.2.3:8080"
	r.Header.Set("X-Forwarded-For", "198.51.100.1, ")
	if got := s.ClientIP(r); got != "10.1.2.3" {
		t.Fatalf("trailing empty hop: got %q, want 10.1.2.3", got)
	}
	// Multiple X-Forwarded-For headers are joined in order; right-most untrusted wins.
	r = httptest.NewRequest(http.MethodGet, "/", nil)
	r.RemoteAddr = "[::ffff:10.1.2.3]:8080"
	r.Header.Add("X-Forwarded-For", "198.51.100.1")
	r.Header.Add("X-Forwarded-For", "203.0.113.9, 10.9.9.9")
	if got := s.ClientIP(r); got != "203.0.113.9" {
		t.Fatalf("multiple XFF headers: got %q, want 203.0.113.9", got)
	}
	// Malformed hop after untrusted spoofed entry fails closed to proxy IP.
	r = httptest.NewRequest(http.MethodGet, "/", nil)
	r.RemoteAddr = "10.1.2.3:8080"
	r.Header.Set("X-Forwarded-For", "198.51.100.1, garbage")
	if got := s.ClientIP(r); got != "10.1.2.3" {
		t.Fatalf("malformed hop: got %q, want 10.1.2.3", got)
	}
}

func TestSetupKeyCorruptSecretRejected(t *testing.T) {
	st := storetest.New(t)
	ctx := context.Background()
	s, _, _ := newSvc(t, st, nil)
	// Store a corrupt/short hash row directly.
	if err := st.PutSecret(ctx, &store.Secret{
		Scope: SetupKeyScope, Name: "corrupt", ValueEnc: []byte("short"), Nonce: []byte("salt"),
	}); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.checkSetupKey(ctx, ""); err != nil || ok {
		t.Fatalf("empty key matched corrupt secret: ok=%v err=%v", ok, err)
	}
	if ok, err := s.checkSetupKey(ctx, "anything"); err != nil || ok {
		t.Fatalf("wrong key matched corrupt secret: ok=%v err=%v", ok, err)
	}
}

func TestHashPasswordRejectsIncompleteParams(t *testing.T) {
	for _, p := range []Argon2Params{
		{SaltLength: 16, KeyLength: 32, Iterations: 1, Parallelism: 1}, // Memory 0
		{SaltLength: 16, KeyLength: 32, Memory: 1024, Parallelism: 1},  // Iterations 0
		{SaltLength: 16, KeyLength: 32, Memory: 1024, Iterations: 1},   // Parallelism 0
		{SaltLength: 16, Memory: 1024, Iterations: 1, Parallelism: 1},  // KeyLength 0
	} {
		if _, err := HashPassword("pw", p); err == nil {
			t.Errorf("HashPassword(%+v) succeeded, want error", p)
		}
	}
}

func TestClientIPMappedProxyAndZoneStripping(t *testing.T) {
	s, err := New(Options{
		Store:          &store.Store{},
		Argon2:         cheap,
		TrustedProxies: []string{"::ffff:10.0.0.1", "::ffff:10.2.0.0/104", "fe80::/10"},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ remote, xff, want string }{
		{"10.0.0.1:8080", "198.51.100.5", "198.51.100.5"},
		{"10.2.3.4:8080", "198.51.100.6", "198.51.100.6"},
		{"[fe80::1%eth0]:8080", "2001:db8::9%fakezone", "2001:db8::9"},
		{"[fe80::1%eth0]:8080", "", "fe80::1"},
	} {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.RemoteAddr = tc.remote
		if tc.xff != "" {
			r.Header.Set("X-Forwarded-For", tc.xff)
		}
		if got := s.ClientIP(r); got != tc.want {
			t.Errorf("%s / %q: got %q, want %q", tc.remote, tc.xff, got, tc.want)
		}
	}
}

func TestSetSessionCookieExpiredUsesNegativeMaxAge(t *testing.T) {
	st := storetest.New(t)
	s, clk, _ := newSvc(t, st, nil)
	rec := httptest.NewRecorder()
	s.SetSessionCookie(rec, &NewSession{Token: "t", ExpiresAt: clk.Now().Add(-time.Minute)})
	cs := rec.Result().Cookies()
	if len(cs) != 1 || cs[0].MaxAge != -1 {
		t.Fatalf("expired cookie = %+v, want MaxAge -1", cs)
	}
}

func TestChangePasswordRejectsInactiveUser(t *testing.T) {
	st := storetest.New(t)
	ctx := context.Background()
	s, _, _ := newSvc(t, st, nil)
	setupAdmin(t, s)
	ed, err := s.CreateUser(ctx, "admin", UserInput{Username: "eddie", Password: "editor-pass-1", Role: domain.RoleEditor})
	if err != nil {
		t.Fatal(err)
	}
	_, cur, err := s.Login(ctx, "eddie", "editor-pass-1", client)
	if err != nil {
		t.Fatal(err)
	}
	p, err := s.Authenticate(ctx, cur.Token)
	if err != nil {
		t.Fatal(err)
	}
	u, _ := st.GetUser(ctx, ed.ID)
	u.Active = false
	if err := st.UpdateUser(ctx, u); err != nil {
		t.Fatal(err)
	}
	if err := s.ChangePassword(ctx, p, cur.Token, "editor-pass-1", "brand-new-pass-1", client); !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("inactive user changed password: %v", err)
	}
}

func TestHashPasswordWait(t *testing.T) {
	p := Argon2Params{Memory: 8, Iterations: 1, Parallelism: 1, SaltLength: 8, KeyLength: 16}
	h, err := hashPasswordWait(context.Background(), "pw", p)
	if err != nil {
		t.Fatalf("hashPasswordWait: %v", err)
	}
	if !VerifyPassword("pw", h) {
		t.Fatal("hashPasswordWait produced unverifiable hash")
	}

	old := argonWait
	argonWait = 20 * time.Millisecond
	t.Cleanup(func() { argonWait = old })

	taken := 0
	release := func() {
		for ; taken > 0; taken-- {
			<-argonSlots
		}
	}
	defer release()
	for i := 0; i < cap(argonSlots); i++ {
		argonSlots <- struct{}{}
		taken++
	}

	if _, err := hashPasswordWait(context.Background(), "pw", p); !errors.Is(err, errArgonBusy) {
		t.Fatalf("expected errArgonBusy when slots full, got %v", err)
	}

	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := hashPasswordWait(canceled, "pw", p); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
}
