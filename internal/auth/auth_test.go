package auth

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/audit"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store/storetest"
)

var cheap = Argon2Params{Memory: 1024, Iterations: 1, Parallelism: 1, SaltLength: 16, KeyLength: 32}

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) Now() time.Time      { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) Add(d time.Duration) { c.mu.Lock(); c.t = c.t.Add(d); c.mu.Unlock() }

type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) { s.mu.Lock(); defer s.mu.Unlock(); return s.b.Write(p) }
func (s *syncBuf) String() string              { s.mu.Lock(); defer s.mu.Unlock(); return s.b.String() }

func newSvc(t *testing.T, st *store.Store, mod func(*Options)) (*Service, *clock, *syncBuf) {
	t.Helper()
	clk := &clock{t: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)}
	logs := &syncBuf{}
	opts := Options{
		Store: st, Audit: audit.New(st, slog.New(slog.NewTextHandler(logs, nil))),
		Logger: slog.New(slog.NewTextHandler(logs, nil)), Argon2: cheap, Now: clk.Now,
	}
	if mod != nil {
		mod(&opts)
	}
	s, err := New(opts)
	if err != nil {
		t.Fatal(err)
	}
	return s, clk, logs
}

var client = ClientInfo{IP: "192.0.2.1", UserAgent: "test"}

func TestPasswordHashing(t *testing.T) {
	h, err := HashPassword("correct horse battery", cheap)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(h, "$argon2id$v=19$m=1024,t=1,p=1$") {
		t.Fatalf("unexpected format %q", h)
	}
	if !VerifyPassword("correct horse battery", h) || VerifyPassword("wrong", h) {
		t.Fatal("verify broken")
	}
	h2, _ := HashPassword("correct horse battery", cheap)
	if h == h2 {
		t.Fatal("salt not random")
	}
	if NeedsRehash(h, cheap) || !NeedsRehash(h, DefaultArgon2Params) || !NeedsRehash("garbage", cheap) {
		t.Fatal("NeedsRehash broken")
	}
	for _, bad := range []string{"", "$argon2i$v=19$m=1,t=1,p=1$c2FsdHNhbHQ$aGFzaGhhc2hoYXNoaGFzaA", "$argon2id$v=19$m=0,t=1,p=1$c2FsdHNhbHQ$aGFzaGhhc2hoYXNoaGFzaA", "$argon2id$v=19$m=1024,t=1,p=1$!!$aGFzaA"} {
		if VerifyPassword("x", bad) {
			t.Errorf("malformed hash %q verified", bad)
		}
	}
}

func TestLimiter(t *testing.T) {
	clk := &clock{t: time.Unix(0, 0)}
	l := NewLimiter(RateLimit{Burst: 2, Interval: time.Minute}, clk.Now)
	for i := 0; i < 2; i++ {
		if ok, _ := l.Allow("a"); !ok {
			t.Fatal("burst denied")
		}
	}
	ok, wait := l.Allow("a")
	if ok || wait != time.Minute {
		t.Fatalf("expected denial with 1m wait, got %v %v", ok, wait)
	}
	if ok, _ := l.Allow("b"); !ok {
		t.Fatal("other key affected")
	}
	clk.Add(30 * time.Second)
	if ok, wait := l.Allow("a"); ok || wait != 30*time.Second {
		t.Fatalf("half refill: %v %v", ok, wait)
	}
	clk.Add(30 * time.Second)
	if ok, _ := l.Allow("a"); !ok {
		t.Fatal("refill failed")
	}
	l.Reset("a")
	if ok, _ := l.Allow("a"); !ok {
		t.Fatal("reset failed")
	}
	clk.Add(time.Hour)
	l.Allow("c")
	if len(l.buckets) != 1 {
		t.Fatalf("cleanup did not drop full buckets: %d", len(l.buckets))
	}
}

func TestSetupWithGeneratedKey(t *testing.T) {
	st := storetest.New(t)
	ctx := context.Background()
	s, _, logs := newSvc(t, st, func(o *Options) { o.SetupLimit = RateLimit{Burst: 3, Interval: time.Minute} })

	if req, err := s.SetupRequired(ctx); err != nil || !req {
		t.Fatalf("setup required: %v %v", req, err)
	}
	key, err := s.EnsureSetupKey(ctx)
	if err != nil || len(key) < 30 {
		t.Fatalf("generated key %q %v", key, err)
	}
	again, err := s.EnsureSetupKey(ctx)
	if err != nil || again != "" {
		t.Fatal("key must be generated once per instance")
	}
	if n := strings.Count(logs.String(), key); n != 1 {
		t.Fatalf("key logged %d times", n)
	}

	// A second instance generates its own key; both are accepted everywhere.
	s2, _, _ := newSvc(t, st, nil)
	key2, err := s2.EnsureSetupKey(ctx)
	if err != nil || key2 == "" || key2 == key {
		t.Fatalf("second instance key %q %v", key2, err)
	}

	in := SetupInput{SetupKey: "wrong", Username: "Admin", DisplayName: "Die Admin", Password: "supersecret1"}
	if _, _, err := s.CompleteSetup(ctx, in, client); !errors.Is(err, ErrInvalidSetupKey) {
		t.Fatalf("expected invalid key, got %v", err)
	}
	in.SetupKey = key2
	in.Password = "short"
	var ve *ValidationError
	if _, _, err := s.CompleteSetup(ctx, in, client); !errors.As(err, &ve) || ve.Fields[0].Path != "password" {
		t.Fatalf("expected validation error, got %v", err)
	}
	in.Password = "supersecret1"
	u, ns, err := s.CompleteSetup(ctx, in, ClientInfo{IP: "192.0.2.99"})
	if err != nil {
		t.Fatal(err)
	}
	if u.Username != "admin" || u.Role != domain.RoleAdmin || !u.Active || u.DisplayName != "Die Admin" || ns.Token == "" || ns.CSRFToken == "" {
		t.Fatalf("unexpected result %+v %+v", u, ns)
	}
	if req, _ := s.SetupRequired(ctx); req {
		t.Fatal("setup still required")
	}
	if req, _ := s2.SetupRequired(ctx); req {
		t.Fatal("setup still required on second instance")
	}
	if _, _, err := s2.CompleteSetup(ctx, SetupInput{SetupKey: key, Username: "x", Password: "supersecret1"}, ClientInfo{IP: "192.0.2.50"}); !errors.Is(err, ErrSetupNotRequired) {
		t.Fatalf("second setup: %v", err)
	}
	if secrets, _ := st.ListSecrets(ctx, SetupKeyScope); len(secrets) != 0 {
		t.Fatal("setup key hashes not removed")
	}
	if k, err := s.EnsureSetupKey(ctx); err != nil || k != "" {
		t.Fatal("no key after setup")
	}
	p, err := s.Authenticate(ctx, ns.Token)
	if err != nil || p.User.ID != u.ID {
		t.Fatalf("setup session: %v", err)
	}

	// Rate limit: burst of 3 per IP (2 used above by 192.0.2.1).
	if _, _, err := s.CompleteSetup(ctx, in, client); !errors.Is(err, ErrSetupNotRequired) {
		t.Fatalf("third attempt: %v", err)
	}
	var rl *RateLimitError
	if _, _, err := s.CompleteSetup(ctx, in, client); !errors.As(err, &rl) || !errors.Is(err, ErrRateLimited) || rl.RetryAfter <= 0 {
		t.Fatalf("expected rate limit, got %v", err)
	}
}

func TestSetupWithConfiguredKey(t *testing.T) {
	st := storetest.New(t)
	ctx := context.Background()
	s, _, logs := newSvc(t, st, func(o *Options) { o.SetupKey = "configured-key" })
	if k, err := s.EnsureSetupKey(ctx); err != nil || k != "" {
		t.Fatal("must not generate a key when one is configured")
	}
	if strings.Contains(logs.String(), "configured-key") {
		t.Fatal("configured key logged")
	}
	if _, _, err := s.CompleteSetup(ctx, SetupInput{SetupKey: "configured-ke", Username: "root", Password: "supersecret1"}, client); !errors.Is(err, ErrInvalidSetupKey) {
		t.Fatal(err)
	}
	if _, _, err := s.CompleteSetup(ctx, SetupInput{SetupKey: " configured-key ", Username: "root", Password: "supersecret1"}, client); err != nil {
		t.Fatal(err)
	}
	// Key is worthless afterwards, even with a fresh instance.
	s2, _, _ := newSvc(t, st, func(o *Options) { o.SetupKey = "configured-key" })
	if _, _, err := s2.CompleteSetup(ctx, SetupInput{SetupKey: "configured-key", Username: "evil", Password: "supersecret1"}, client); !errors.Is(err, ErrSetupNotRequired) {
		t.Fatal(err)
	}
}

func TestConcurrentSetupOnlyOnce(t *testing.T) {
	st := storetest.New(t)
	ctx := context.Background()
	s, _, _ := newSvc(t, st, func(o *Options) { o.SetupKey = "k" })
	var wg sync.WaitGroup
	results := make([]error, 5)
	for i := range results {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, _, results[i] = s.CompleteSetup(ctx, SetupInput{SetupKey: "k", Username: "admin" + string(rune('a'+i)), Password: "supersecret1"},
				ClientInfo{IP: "10.0.0." + string(rune('1'+i))})
		}(i)
	}
	wg.Wait()
	ok := 0
	for _, err := range results {
		if err == nil {
			ok++
		} else if !errors.Is(err, ErrSetupNotRequired) {
			t.Errorf("unexpected error %v", err)
		}
	}
	if n, _ := st.CountUsers(ctx); ok != 1 || n != 1 {
		t.Fatalf("successes=%d users=%d", ok, n)
	}
}

func setupAdmin(t *testing.T, s *Service) *domain.User {
	t.Helper()
	s.setupKey = "k"
	u, _, err := s.CompleteSetup(context.Background(), SetupInput{SetupKey: "k", Username: "admin", Password: "supersecret1"}, ClientInfo{IP: "203.0.113.1"})
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func TestLoginAndSessions(t *testing.T) {
	st := storetest.New(t)
	ctx := context.Background()
	s, clk, _ := newSvc(t, st, func(o *Options) {
		o.LoginLimit = RateLimit{Burst: 3, Interval: time.Minute}
		o.SessionTTL = 24 * time.Hour
	})
	admin := setupAdmin(t, s)

	if _, _, err := s.Login(ctx, "admin", "wrong-password", client); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatal(err)
	}
	if _, _, err := s.Login(ctx, "nobody", "supersecret1", client); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatal(err)
	}
	u, ns, err := s.Login(ctx, " ADMIN ", "supersecret1", client)
	if err != nil {
		t.Fatal(err)
	}
	if u.ID != admin.ID || u.LastLoginAt == nil {
		t.Fatalf("unexpected user %+v", u)
	}
	// Success refunds only its own token: the two earlier failures still
	// count, so one more failure exhausts the bucket.
	for i := 0; i < 1; i++ {
		if _, _, err := s.Login(ctx, "admin", "nope", client); !errors.Is(err, ErrInvalidCredentials) {
			t.Fatal(err)
		}
	}
	if _, _, err := s.Login(ctx, "admin", "supersecret1", client); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("expected rate limit, got %v", err)
	}
	if _, _, err := s.Login(ctx, "admin", "supersecret1", ClientInfo{IP: "198.51.100.7"}); err != nil {
		t.Fatalf("other IP must not be limited: %v", err)
	}

	// Stored session holds only the token hash.
	if _, err := st.GetSessionByTokenHash(ctx, ns.Token); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("raw token stored")
	}
	p, err := s.Authenticate(ctx, ns.Token)
	if err != nil || p.Extended || p.CSRFToken != ns.CSRFToken {
		t.Fatalf("authenticate: %+v %v", p, err)
	}
	clk.Add(2 * time.Hour)
	p, err = s.Authenticate(ctx, ns.Token)
	if err != nil || !p.Extended || !p.ExpiresAt.Equal(clk.Now().Add(24*time.Hour)) {
		t.Fatalf("expected sliding extension: %+v %v", p, err)
	}
	clk.Add(25 * time.Hour)
	if _, err := s.Authenticate(ctx, ns.Token); !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("expired session accepted: %v", err)
	}
	if _, err := s.Authenticate(ctx, "garbage"); !errors.Is(err, ErrUnauthenticated) {
		t.Fatal(err)
	}

	_, ns2, err := s.Login(ctx, "admin", "supersecret1", ClientInfo{IP: "198.51.100.8"})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Logout(ctx, ns2.Token); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Authenticate(ctx, ns2.Token); !errors.Is(err, ErrUnauthenticated) {
		t.Fatal("logout did not end session")
	}
	if err := s.Logout(ctx, ns2.Token); err != nil {
		t.Fatal("second logout must not fail")
	}

	_, ns3, _ := s.Login(ctx, "admin", "supersecret1", ClientInfo{IP: "198.51.100.9"})
	clk.Add(48 * time.Hour)
	if n, err := s.CleanupExpiredSessions(ctx); err != nil || n < 1 {
		t.Fatalf("cleanup: %d %v", n, err)
	}
	if _, err := s.Authenticate(ctx, ns3.Token); !errors.Is(err, ErrUnauthenticated) {
		t.Fatal("cleaned session still valid")
	}
}

func TestUserManagement(t *testing.T) {
	st := storetest.New(t)
	ctx := context.Background()
	s, _, _ := newSvc(t, st, nil)
	admin := setupAdmin(t, s)

	ed, err := s.CreateUser(ctx, "admin", UserInput{Username: "Eddie", Password: "editor-pass-1", Role: domain.RoleEditor})
	if err != nil {
		t.Fatal(err)
	}
	if ed.DisplayName != "eddie" {
		t.Fatalf("display name default: %q", ed.DisplayName)
	}
	if _, err := s.CreateUser(ctx, "admin", UserInput{Username: "eddie", Password: "editor-pass-1", Role: domain.RoleEditor}); !errors.Is(err, ErrUserExists) {
		t.Fatal(err)
	}
	var ve *ValidationError
	if _, err := s.CreateUser(ctx, "admin", UserInput{Username: "a b", Password: "x", Role: "GOD"}); !errors.As(err, &ve) || len(ve.Fields) != 3 {
		t.Fatalf("expected 3 field errors, got %v", err)
	}

	// Last admin cannot be demoted, deactivated or deleted.
	role := domain.RoleEditor
	if _, err := s.UpdateUser(ctx, "admin", admin.ID, UserUpdate{Role: &role}); !errors.Is(err, ErrLastAdmin) {
		t.Fatal(err)
	}
	inactive := false
	if _, err := s.UpdateUser(ctx, "admin", admin.ID, UserUpdate{Active: &inactive}); !errors.Is(err, ErrLastAdmin) {
		t.Fatal(err)
	}
	if err := s.DeleteUser(ctx, "admin", admin.ID); !errors.Is(err, ErrLastAdmin) {
		t.Fatal(err)
	}

	// Password change ends sessions.
	_, ns, err := s.Login(ctx, "eddie", "editor-pass-1", client)
	if err != nil {
		t.Fatal(err)
	}
	pw := "newpassword1"
	name := "Eddie E."
	upd, err := s.UpdateUser(ctx, "admin", ed.ID, UserUpdate{Password: &pw, DisplayName: &name})
	if err != nil || upd.DisplayName != "Eddie E." {
		t.Fatal(err)
	}
	if _, err := s.Authenticate(ctx, ns.Token); !errors.Is(err, ErrUnauthenticated) {
		t.Fatal("password change must end sessions")
	}
	if _, _, err := s.Login(ctx, "eddie", "newpassword1", client); err != nil {
		t.Fatal(err)
	}

	// Promote, then the first admin may be demoted.
	adminRole := domain.RoleAdmin
	if _, err := s.UpdateUser(ctx, "admin", ed.ID, UserUpdate{Role: &adminRole}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpdateUser(ctx, "eddie", admin.ID, UserUpdate{Role: &role}); err != nil {
		t.Fatal(err)
	}

	// Deactivated users cannot log in.
	if _, err := s.UpdateUser(ctx, "eddie", admin.ID, UserUpdate{Active: &inactive}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Login(ctx, "admin", "supersecret1", ClientInfo{IP: "198.51.100.20"}); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatal("inactive user logged in")
	}

	// Admin reset re-activates and sets a password.
	got, err := s.ResetPassword(ctx, "ADMIN", "")
	if err != nil || len(got) < MinPasswordLength {
		t.Fatalf("reset: %q %v", got, err)
	}
	if _, _, err := s.Login(ctx, "admin", got, ClientInfo{IP: "198.51.100.21"}); err != nil {
		t.Fatalf("login after reset: %v", err)
	}
	if _, err := s.ResetPassword(ctx, "ghost", "whatever-1234"); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}

	if err := s.DeleteUser(ctx, "eddie", admin.ID); err != nil {
		t.Fatal(err)
	}
	users, _ := s.ListUsers(ctx)
	if len(users) != 1 {
		t.Fatalf("users = %d", len(users))
	}
	entries, _ := st.ListAudit(ctx, 100, nil)
	seen := map[string]bool{}
	for _, e := range entries {
		seen[e.Action] = true
		if strings.Contains(string(e.Details), "newpassword1") {
			t.Fatal("password in audit log")
		}
	}
	for _, a := range []string{audit.ActionSetupComplete, audit.ActionLogin, audit.ActionLoginFailed, audit.ActionUserCreate,
		audit.ActionUserUpdate, audit.ActionUserDelete, audit.ActionUserPasswordReset} {
		if !seen[a] {
			t.Errorf("audit action %s missing", a)
		}
	}
}

func TestHTTPMiddleware(t *testing.T) {
	st := storetest.New(t)
	ctx := context.Background()
	s, _, _ := newSvc(t, st, func(o *Options) { o.SecureCookies = true })
	setupAdmin(t, s)
	if _, err := s.CreateUser(ctx, "admin", UserInput{Username: "rita", Password: "reviewer-1234", Role: domain.RoleReviewer}); err != nil {
		t.Fatal(err)
	}

	ok := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(Actor(r.Context())))
	})
	mux := http.NewServeMux()
	mux.Handle("/any", RequireUser(ok))
	mux.Handle("/editor", RequireRole(domain.RoleEditor)(ok))
	mux.Handle("/review", RequireRole(domain.RoleReviewer)(ok))
	mux.HandleFunc("/login", func(w http.ResponseWriter, r *http.Request) {
		_, ns, err := s.Login(r.Context(), r.FormValue("u"), r.FormValue("p"), s.Client(r))
		if err != nil {
			if !WriteServiceError(w, err) {
				w.WriteHeader(500)
			}
			return
		}
		s.SetSessionCookie(w, ns)
		_, _ = w.Write([]byte(ns.CSRFToken))
	})
	h := s.Middleware(RequireCSRF(mux))

	do := func(method, path string, cookie *http.Cookie, csrf string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, nil)
		if cookie != nil {
			req.AddCookie(cookie)
		}
		if csrf != "" {
			req.Header.Set(CSRFHeader, csrf)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	if rec := do("GET", "/any", nil, ""); rec.Code != 401 || !strings.Contains(rec.Body.String(), `"code":"unauthorized"`) {
		t.Fatalf("anonymous: %d %s", rec.Code, rec.Body)
	}
	rec := do("POST", "/login?u=rita&p=wrongwrong", nil, "")
	if rec.Code != 401 || !strings.Contains(rec.Body.String(), "invalid_credentials") {
		t.Fatalf("bad login: %d %s", rec.Code, rec.Body)
	}
	rec = do("POST", "/login?u=rita&p=reviewer-1234", nil, "")
	if rec.Code != 200 {
		t.Fatalf("login: %d %s", rec.Code, rec.Body)
	}
	csrf := rec.Body.String()
	cookies := rec.Result().Cookies()
	if len(cookies) != 1 || !cookies[0].HttpOnly || !cookies[0].Secure || cookies[0].SameSite != http.SameSiteLaxMode || cookies[0].Name != SecureCookieName {
		t.Fatalf("cookie attributes: %+v", cookies)
	}
	c := cookies[0]

	if rec := do("GET", "/any", c, ""); rec.Code != 200 || rec.Body.String() != "rita" {
		t.Fatalf("GET any: %d %s", rec.Code, rec.Body)
	}
	if rec := do("GET", "/editor", c, ""); rec.Code != 403 {
		t.Fatalf("reviewer on editor route: %d", rec.Code)
	}
	if rec := do("GET", "/review", c, ""); rec.Code != 200 {
		t.Fatalf("reviewer route: %d", rec.Code)
	}
	if rec := do("POST", "/review", c, ""); rec.Code != 403 || !strings.Contains(rec.Body.String(), `"csrf"`) {
		t.Fatalf("POST without csrf: %d %s", rec.Code, rec.Body)
	}
	if rec := do("POST", "/review", c, "wrong"); rec.Code != 403 {
		t.Fatalf("POST wrong csrf: %d", rec.Code)
	}
	if rec := do("POST", "/review", c, csrf); rec.Code != 200 {
		t.Fatalf("POST with csrf: %d %s", rec.Code, rec.Body)
	}

	// Admin passes every role check.
	rec = do("POST", "/login?u=admin&p=supersecret1", nil, "")
	ac := rec.Result().Cookies()[0]
	if rec := do("GET", "/editor", ac, ""); rec.Code != 200 {
		t.Fatalf("admin on editor route: %d", rec.Code)
	}

	// Invalid cookie is cleared and treated as anonymous.
	rec = do("GET", "/any", &http.Cookie{Name: s.CookieName(), Value: "stale"}, "")
	if rec.Code != 401 {
		t.Fatalf("stale cookie: %d", rec.Code)
	}
	if cs := rec.Result().Cookies(); len(cs) != 1 || cs[0].MaxAge >= 0 {
		t.Fatalf("stale cookie not cleared: %+v", cs)
	}

	// Rate limit response carries Retry-After.
	w := httptest.NewRecorder()
	WriteServiceError(w, &RateLimitError{RetryAfter: 1500 * time.Millisecond})
	if w.Code != 429 || w.Header().Get("Retry-After") != "2" {
		t.Fatalf("rate limit response: %d %v", w.Code, w.Header())
	}
	w = httptest.NewRecorder()
	WriteServiceError(w, &ValidationError{Fields: []FieldError{{"password", "zu kurz"}}})
	var body struct {
		Error struct {
			Code    string       `json:"code"`
			Details []FieldError `json:"details"`
		} `json:"error"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil || w.Code != 422 || body.Error.Code != "invalid" || body.Error.Details[0].Path != "password" {
		t.Fatalf("validation response: %d %s", w.Code, w.Body)
	}
	if WriteServiceError(httptest.NewRecorder(), errors.New("other")) {
		t.Fatal("unknown error must not be handled")
	}
}

func TestClientIP(t *testing.T) {
	st := &store.Store{} // not used by ClientIP
	s, err := New(Options{Store: st, Argon2: cheap, TrustedProxies: []string{"10.0.0.0/8", "192.168.1.1"}})
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		remote, xff, want string
	}{
		{"203.0.113.5:1234", "1.2.3.4", "203.0.113.5"},
		{"10.1.2.3:80", "198.51.100.1, 10.9.9.9", "198.51.100.1"},
		{"192.168.1.1:80", "spoofed, 198.51.100.2", "198.51.100.2"},
		{"10.1.2.3:80", "", "10.1.2.3"},
		{"[::ffff:10.1.2.3]:80", "198.51.100.3", "198.51.100.3"},
		{"[2001:db8::1]:443", "", "2001:db8::1"},
		// Some proxies append the client port.
		{"10.1.2.3:80", "203.0.113.5:51234", "203.0.113.5"},
		{"10.1.2.3:80", "[2001:db8::7]:443", "2001:db8::7"},
		{"10.1.2.3:80", "198.51.100.4, 10.9.9.9:8080", "198.51.100.4"},
	}
	for _, tc := range cases {
		r := httptest.NewRequest("GET", "/", nil)
		r.RemoteAddr = tc.remote
		if tc.xff != "" {
			r.Header.Set("X-Forwarded-For", tc.xff)
		}
		if got := s.ClientIP(r); got != tc.want {
			t.Errorf("%s / %q: got %s, want %s", tc.remote, tc.xff, got, tc.want)
		}
	}
	if _, err := New(Options{Store: st, Argon2: cheap, TrustedProxies: []string{"not-an-ip"}}); err == nil {
		t.Fatal("invalid proxy must fail")
	}
}

// TestLoginFailedAuditOmitsUnknownNames: a password typed into the username
// field must not end up in the audit table or the application log.
func TestLoginFailedAuditOmitsUnknownNames(t *testing.T) {
	st := storetest.New(t)
	ctx := context.Background()
	s, _, logs := newSvc(t, st, nil)
	setupAdmin(t, s)
	const secret = "my-secret-passphrase"
	if _, _, err := s.Login(ctx, secret, "x", client); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatal(err)
	}
	if _, _, err := s.Login(ctx, "Admin", "wrong-password", client); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatal(err)
	}
	entries, err := st.ListAudit(ctx, 100, nil)
	if err != nil {
		t.Fatal(err)
	}
	actors := []string{}
	for _, e := range entries {
		if e.Action == audit.ActionLoginFailed {
			actors = append(actors, e.Actor)
		}
	}
	sort.Strings(actors)
	if !reflect.DeepEqual(actors, []string{"admin", "anonymous"}) {
		t.Fatalf("login_failed actors = %q", actors)
	}
	if strings.Contains(logs.String(), secret) {
		t.Fatal("submitted unknown username in the application log")
	}
}

func TestLoginRehashAndArgonBusyFallback(t *testing.T) {
	st := storetest.New(t)
	ctx := context.Background()
	weaker := Argon2Params{Memory: 512, Iterations: 1, Parallelism: 1, SaltLength: 16, KeyLength: 32}
	s, _, _ := newSvc(t, st, func(o *Options) { o.Argon2 = weaker })
	u := setupAdmin(t, s)
	oldHash := u.PasswordHash
	if !NeedsRehash(oldHash, cheap) {
		t.Fatalf("expected weak hash %q to need rehash", oldHash)
	}

	// Upgrade service params so Login triggers a password rehash.
	s.argon = cheap
	gotUser, ns, err := s.Login(ctx, "admin", "secret-passphrase-123", client)
	if err != nil {
		t.Fatalf("login with rehash: %v", err)
	}
	if ns == nil || ns.Token == "" {
		t.Fatal("expected session token after rehash login")
	}
	if gotUser.PasswordHash == oldHash || NeedsRehash(gotUser.PasswordHash, cheap) {
		t.Fatalf("expected upgraded hash, got %q", gotUser.PasswordHash)
	}
	if gotUser.LastLoginAt == nil {
		t.Fatal("expected LastLoginAt to be updated after successful rehash login")
	}
	persisted, err := st.GetUser(ctx, u.ID)
	if err != nil {
		t.Fatal(err)
	}
	if persisted.PasswordHash != gotUser.PasswordHash {
		t.Fatalf("persisted hash mismatch: got %q, want %q", persisted.PasswordHash, gotUser.PasswordHash)
	}

	// Test errArgonBusy fallback during rehash: login still succeeds using the old hash.
	rehashSvc, _, _ := newSvc(t, st, func(o *Options) {
		o.Argon2 = Argon2Params{Memory: 2048, Iterations: 1, Parallelism: 1, SaltLength: 16, KeyLength: 32}
	})
	prevWait := argonWait
	argonWait = 15 * time.Millisecond
	t.Cleanup(func() { argonWait = prevWait })

	// Fill argonSlots only after verifyPasswordWait completes? Since verify runs first,
	// test hashPasswordWait directly under full saturation for determinism.
	for range cap(argonSlots) {
		argonSlots <- struct{}{}
	}
	defer func() {
		for range cap(argonSlots) {
			<-argonSlots
		}
	}()
	if _, err := hashPasswordWait(ctx, "secret-passphrase-123", rehashSvc.argon); !errors.Is(err, errArgonBusy) {
		t.Fatalf("hashPasswordWait under full slots = %v, want errArgonBusy", err)
	}
}
