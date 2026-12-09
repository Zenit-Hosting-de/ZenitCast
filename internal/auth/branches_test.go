package auth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/crypto"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store/storetest"
)

func TestWriteServiceErrorMapping(t *testing.T) {
	cases := []struct {
		name       string
		err        error
		status     int
		code       string
		retryAfter string
	}{
		{"rate limit rounds up", &RateLimitError{RetryAfter: 1500 * time.Millisecond}, 429, "rate_limited", "2"},
		{"rate limit at least one second", &RateLimitError{RetryAfter: 0}, 429, "rate_limited", "1"},
		{"wrapped rate limit", fmt.Errorf("ctx: %w", &RateLimitError{RetryAfter: 30 * time.Second}), 429, "rate_limited", "30"},
		{"validation", &ValidationError{Fields: []FieldError{{"username", "x"}}}, 422, "invalid", ""},
		{"credentials", ErrInvalidCredentials, 401, "invalid_credentials", ""},
		{"current password", ErrInvalidPassword, 422, "invalid_password", ""},
		{"setup key", ErrInvalidSetupKey, 401, "invalid_setup_key", ""},
		{"unauthenticated", ErrUnauthenticated, 401, "unauthorized", ""},
		{"setup done", ErrSetupNotRequired, 409, "setup_completed", ""},
		{"user exists", ErrUserExists, 409, "conflict", ""},
		{"last admin", fmt.Errorf("tx: %w", ErrLastAdmin), 409, "last_admin", ""},
		{"not found", ErrNotFound, 404, "not_found", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			if !WriteServiceError(w, tc.err) {
				t.Fatal("error not handled")
			}
			var body errorBody
			if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
				t.Fatal(err)
			}
			if w.Code != tc.status || body.Error.Code != tc.code || body.Error.Message == "" {
				t.Fatalf("got %d %+v, want %d %s", w.Code, body.Error, tc.status, tc.code)
			}
			if got := w.Header().Get("Retry-After"); got != tc.retryAfter {
				t.Fatalf("Retry-After = %q, want %q", got, tc.retryAfter)
			}
			if w.Header().Get("Cache-Control") != "no-store" {
				t.Fatal("error responses must not be cached")
			}
		})
	}
}

func TestTruncateKeepsValidUTF8(t *testing.T) {
	cases := []struct {
		in   string
		n    int
		want string
	}{
		{"abc", 5, "abc"},
		{"abc", 3, "abc"},
		{"abcdef", 3, "abc"},
		{"aä", 2, "a"}, // "ä" is two bytes: must not be cut in half
		{"€uro", 2, ""},
		{"ab€", 4, "ab"},
		{"ab€", 5, "ab€"},
	}
	for _, tc := range cases {
		got := truncate(tc.in, tc.n)
		if got != tc.want || !utf8.ValidString(got) || len(got) > tc.n {
			t.Errorf("truncate(%q, %d) = %q, want %q", tc.in, tc.n, got, tc.want)
		}
	}
}

func TestSessionUserAgentIsTruncated(t *testing.T) {
	st := storetest.New(t)
	ctx := context.Background()
	s, _, _ := newSvc(t, st, nil)
	setupAdmin(t, s)
	ua := strings.Repeat("ü", 400) // 800 bytes
	_, ns, err := s.Login(ctx, "admin", "supersecret1", ClientInfo{IP: "192.0.2.9", UserAgent: ua})
	if err != nil {
		t.Fatal(err)
	}
	sess, err := st.GetSessionByTokenHash(ctx, crypto.HashToken(ns.Token))
	if err != nil {
		t.Fatal(err)
	}
	if len(sess.UserAgent) > 512 || !utf8.ValidString(sess.UserAgent) {
		t.Fatalf("user agent stored with %d bytes, valid=%v", len(sess.UserAgent), utf8.ValidString(sess.UserAgent))
	}
}

func fieldPaths(err error) []string {
	var ve *ValidationError
	if !errors.As(err, &ve) {
		return nil
	}
	out := make([]string, len(ve.Fields))
	for i, f := range ve.Fields {
		out[i] = f.Path
	}
	return out
}

func TestCreateUserValidation(t *testing.T) {
	st := storetest.New(t)
	ctx := context.Background()
	s, _, _ := newSvc(t, st, nil)
	setupAdmin(t, s)
	cases := []struct {
		name string
		in   UserInput
		want []string // invalid field paths; nil: success
	}{
		{"display name at limit", UserInput{Username: "dn-ok", DisplayName: strings.Repeat("ö", MaxDisplayName), Password: "long-enough-1", Role: domain.RoleEditor}, nil},
		{"display name too long", UserInput{Username: "dn-long", DisplayName: strings.Repeat("ö", MaxDisplayName+1), Password: "long-enough-1", Role: domain.RoleEditor}, []string{"displayName"}},
		{"display name trimmed before check", UserInput{Username: "dn-trim", DisplayName: "  " + strings.Repeat("x", MaxDisplayName) + "  ", Password: "long-enough-1", Role: domain.RoleEditor}, nil},
		{"password at max", UserInput{Username: "pw-max", Password: strings.Repeat("p", MaxPasswordLength), Role: domain.RoleReviewer}, nil},
		{"password too long", UserInput{Username: "pw-long", Password: strings.Repeat("p", MaxPasswordLength+1), Role: domain.RoleReviewer}, []string{"password"}},
		{"username too short", UserInput{Username: "a", Password: "long-enough-1", Role: domain.RoleEditor}, []string{"username"}},
		{"username leading dot", UserInput{Username: ".dot", Password: "long-enough-1", Role: domain.RoleEditor}, []string{"username"}},
		{"username too long", UserInput{Username: strings.Repeat("u", 65), Password: "long-enough-1", Role: domain.RoleEditor}, []string{"username"}},
		{"username non-ascii", UserInput{Username: "jürgen", Password: "long-enough-1", Role: domain.RoleEditor}, []string{"username"}},
		{"empty role", UserInput{Username: "norole", Password: "long-enough-1"}, []string{"role"}},
		{"lowercase role", UserInput{Username: "lower", Password: "long-enough-1", Role: "admin"}, []string{"role"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			u, err := s.CreateUser(ctx, "admin", tc.in)
			if tc.want == nil {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				if u.DisplayName != strings.TrimSpace(tc.in.DisplayName) && tc.in.DisplayName != "" {
					t.Fatalf("display name %q not trimmed", u.DisplayName)
				}
				return
			}
			if got := fieldPaths(err); strings.Join(got, ",") != strings.Join(tc.want, ",") {
				t.Fatalf("fields = %v (err %v), want %v", got, err, tc.want)
			}
		})
	}
}

func TestUpdateUserBranches(t *testing.T) {
	st := storetest.New(t)
	ctx := context.Background()
	s, _, _ := newSvc(t, st, nil)
	setupAdmin(t, s)
	ed, err := s.CreateUser(ctx, "admin", UserInput{Username: "eddie", DisplayName: "Eddie", Password: "editor-pass-1", Role: domain.RoleEditor})
	if err != nil {
		t.Fatal(err)
	}
	str := func(s string) *string { return &s }
	role := func(r domain.Role) *domain.Role { return &r }

	cases := []struct {
		name    string
		id      uuid.UUID
		upd     UserUpdate
		fields  []string
		wantErr error
	}{
		{"invalid role", ed.ID, UserUpdate{Role: role("ROOT")}, []string{"role"}, nil},
		{"display name too long", ed.ID, UserUpdate{DisplayName: str(strings.Repeat("d", MaxDisplayName+1))}, []string{"displayName"}, nil},
		{"short password", ed.ID, UserUpdate{Password: str("short")}, []string{"password"}, nil},
		{"all invalid at once", ed.ID, UserUpdate{Role: role(""), Password: str(""), DisplayName: str(strings.Repeat("d", MaxDisplayName+1))}, []string{"displayName", "role", "password"}, nil},
		{"unknown user", uuid.New(), UserUpdate{DisplayName: str("x")}, nil, ErrNotFound},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := s.UpdateUser(ctx, "admin", tc.id, tc.upd)
			if tc.wantErr != nil {
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("err = %v, want %v", err, tc.wantErr)
				}
				return
			}
			if got := fieldPaths(err); strings.Join(got, ",") != strings.Join(tc.fields, ",") {
				t.Fatalf("fields = %v (err %v), want %v", got, err, tc.fields)
			}
		})
	}
	// Invalid updates must not have changed anything.
	got, err := s.GetUser(ctx, ed.ID)
	if err != nil || got.Role != domain.RoleEditor || got.DisplayName != "Eddie" || !VerifyPassword("editor-pass-1", got.PasswordHash) {
		t.Fatalf("rejected update changed the user: %+v %v", got, err)
	}

	// A blank display name falls back to the username.
	upd, err := s.UpdateUser(ctx, "admin", ed.ID, UserUpdate{DisplayName: str("   ")})
	if err != nil || upd.DisplayName != "eddie" {
		t.Fatalf("blank display name: %+v %v", upd, err)
	}

	// Deactivating ends all sessions; re-activating does not revive them.
	_, ns, err := s.Login(ctx, "eddie", "editor-pass-1", client)
	if err != nil {
		t.Fatal(err)
	}
	off, on := false, true
	if _, err := s.UpdateUser(ctx, "admin", ed.ID, UserUpdate{Active: &off}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpdateUser(ctx, "admin", ed.ID, UserUpdate{Active: &on}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Authenticate(ctx, ns.Token); !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("session survived deactivation: %v", err)
	}
}

func TestDeleteUserBranches(t *testing.T) {
	st := storetest.New(t)
	ctx := context.Background()
	s, _, _ := newSvc(t, st, nil)
	admin := setupAdmin(t, s)
	ed, err := s.CreateUser(ctx, "admin", UserInput{Username: "eddie", Password: "editor-pass-1", Role: domain.RoleEditor})
	if err != nil {
		t.Fatal(err)
	}
	_, ns, err := s.Login(ctx, "eddie", "editor-pass-1", client)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteUser(ctx, "admin", uuid.New()); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown user: %v", err)
	}
	if err := s.DeleteUser(ctx, "admin", ed.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Authenticate(ctx, ns.Token); !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("session of deleted user still valid: %v", err)
	}
	if _, err := s.GetUser(ctx, ed.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("deleted user still found: %v", err)
	}
	// An inactive admin does not count as the last admin and can go.
	other, err := s.CreateUser(ctx, "admin", UserInput{Username: "admin2", Password: "admin-pass-12", Role: domain.RoleAdmin})
	if err != nil {
		t.Fatal(err)
	}
	off := false
	if _, err := s.UpdateUser(ctx, "admin", other.ID, UserUpdate{Active: &off}); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteUser(ctx, "admin", admin.ID); !errors.Is(err, ErrLastAdmin) {
		t.Fatalf("only active admin deleted: %v", err)
	}
	if err := s.DeleteUser(ctx, "admin", other.ID); err != nil {
		t.Fatalf("inactive admin: %v", err)
	}
}

func TestAuthenticateRejectsInactiveUserAndExpiryBoundary(t *testing.T) {
	st := storetest.New(t)
	ctx := context.Background()
	s, clk, _ := newSvc(t, st, func(o *Options) { o.SessionTTL = 2 * time.Hour })
	setupAdmin(t, s)
	ed, err := s.CreateUser(ctx, "admin", UserInput{Username: "eddie", Password: "editor-pass-1", Role: domain.RoleEditor})
	if err != nil {
		t.Fatal(err)
	}
	_, ns, err := s.Login(ctx, "eddie", "editor-pass-1", client)
	if err != nil {
		t.Fatal(err)
	}
	// Deactivated behind the service's back (e.g. by another instance
	// whose session cleanup failed): the session must still be refused.
	u, _ := st.GetUser(ctx, ed.ID)
	u.Active = false
	if err := st.UpdateUser(ctx, u); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Authenticate(ctx, ns.Token); !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("inactive user authenticated: %v", err)
	}
	u.Active = true
	if err := st.UpdateUser(ctx, u); err != nil {
		t.Fatal(err)
	}

	// Less than an hour old: no extension. Exactly at ExpiresAt: expired
	// and removed.
	clk.Add(59 * time.Minute)
	p, err := s.Authenticate(ctx, ns.Token)
	if err != nil || p.Extended {
		t.Fatalf("young session: %+v %v", p, err)
	}
	clk.Add(time.Hour + time.Minute)
	if _, err := s.Authenticate(ctx, ns.Token); !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("session accepted at its expiry instant: %v", err)
	}
	if _, err := st.GetSessionByTokenHash(ctx, crypto.HashToken(ns.Token)); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("expired session not deleted: %v", err)
	}
	if _, err := s.Authenticate(ctx, ""); !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("empty token: %v", err)
	}
	if err := s.Logout(ctx, ""); err != nil {
		t.Fatalf("logout without token: %v", err)
	}
}

func TestLoginRehashesOutdatedPasswordHash(t *testing.T) {
	st := storetest.New(t)
	ctx := context.Background()
	old, _, _ := newSvc(t, st, nil)
	setupAdmin(t, old)
	stronger := cheap
	stronger.Iterations = 2
	s, _, _ := newSvc(t, st, func(o *Options) { o.Argon2 = stronger })
	if _, _, err := s.Login(ctx, "admin", "wrong-password", client); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatal(err)
	}
	u, _ := st.GetUserByUsername(ctx, "admin")
	if !NeedsRehash(u.PasswordHash, stronger) {
		t.Fatal("failed login must not rehash")
	}
	if _, _, err := s.Login(ctx, "admin", "supersecret1", client); err != nil {
		t.Fatal(err)
	}
	u, _ = st.GetUserByUsername(ctx, "admin")
	if NeedsRehash(u.PasswordHash, stronger) || !VerifyPassword("supersecret1", u.PasswordHash) {
		t.Fatalf("hash not upgraded: %s", u.PasswordHash)
	}
	if _, _, err := s.Login(ctx, "admin", "supersecret1", client); err != nil {
		t.Fatalf("login after rehash: %v", err)
	}
}

func TestSetupRequiredFalseWhenUsersExistWithoutSetupState(t *testing.T) {
	st := storetest.New(t)
	ctx := context.Background()
	// A user created by other means (e.g. a restore) ends setup mode even
	// though the setup state was never written.
	if err := st.CreateUser(ctx, &domain.User{Username: "restored", DisplayName: "restored", PasswordHash: "x",
		Role: domain.RoleAdmin, Active: true, CreatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	s, _, _ := newSvc(t, st, func(o *Options) { o.SetupKey = "k" })
	if req, err := s.SetupRequired(ctx); err != nil || req {
		t.Fatalf("SetupRequired = %v, %v", req, err)
	}
	_, _, err := s.CompleteSetup(ctx, SetupInput{SetupKey: "k", Username: "intruder", Password: "intruder-pass"}, client)
	if !errors.Is(err, ErrSetupNotRequired) {
		t.Fatalf("setup over existing users: %v", err)
	}
	if key, err := s.EnsureSetupKey(ctx); err != nil || key != "" {
		t.Fatalf("EnsureSetupKey after setup: %q %v", key, err)
	}
}

func TestSetupRejectsEmptyAndWrongKeys(t *testing.T) {
	st := storetest.New(t)
	ctx := context.Background()
	s, _, _ := newSvc(t, st, func(o *Options) { o.SetupLimit = RateLimit{Burst: 10, Interval: time.Hour} })
	if _, err := s.EnsureSetupKey(ctx); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"", "   ", "wrong"} {
		_, _, err := s.CompleteSetup(ctx, SetupInput{SetupKey: key, Username: "admin", Password: "supersecret1"}, client)
		if !errors.Is(err, ErrInvalidSetupKey) {
			t.Fatalf("key %q: %v", key, err)
		}
	}
	if n, _ := st.CountUsers(ctx); n != 0 {
		t.Fatalf("users created with an invalid key: %d", n)
	}
}

func TestMiddlewareRefreshesExtendedSessionCookie(t *testing.T) {
	st := storetest.New(t)
	s, clk, _ := newSvc(t, st, func(o *Options) { o.SessionTTL = 4 * time.Hour })
	setupAdmin(t, s)
	_, ns, err := s.Login(context.Background(), "admin", "supersecret1", client)
	if err != nil {
		t.Fatal(err)
	}
	h := s.Middleware(RequireRole(domain.RoleEditor)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {})))
	do := func() *httptest.ResponseRecorder {
		req := httptest.NewRequest("GET", "/", nil)
		req.AddCookie(&http.Cookie{Name: s.CookieName(), Value: ns.Token})
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	if rec := do(); rec.Code != 200 || len(rec.Result().Cookies()) != 0 {
		t.Fatalf("fresh session: %d %v", rec.Code, rec.Result().Cookies())
	}
	clk.Add(90 * time.Minute)
	rec := do()
	cs := rec.Result().Cookies()
	if rec.Code != 200 || len(cs) != 1 || cs[0].Value != ns.Token || cs[0].MaxAge != int((4*time.Hour).Seconds()) || !cs[0].HttpOnly {
		t.Fatalf("extended session cookie: %d %+v", rec.Code, cs)
	}

	// RequireRole without any session: 401, not 403.
	rec = httptest.NewRecorder()
	RequireRole(domain.RoleEditor)(http.NotFoundHandler()).ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))
	if rec.Code != 401 {
		t.Fatalf("anonymous on role route: %d", rec.Code)
	}
	if (*Principal)(nil).HasRole(domain.RoleAdmin) {
		t.Fatal("nil principal has a role")
	}
	if Actor(context.Background()) != "anonymous" {
		t.Fatal("actor without user")
	}
	for m, safe := range map[string]bool{"GET": true, "HEAD": true, "OPTIONS": true, "TRACE": true, "POST": false, "PUT": false, "PATCH": false, "DELETE": false} {
		if IsSafeMethod(m) != safe {
			t.Errorf("IsSafeMethod(%s) != %v", m, safe)
		}
	}
}

func TestNewLimiterDefaults(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	l := NewLimiter(RateLimit{Burst: -1, Interval: -time.Second}, func() time.Time { return now })
	if ok, _ := l.Allow("k"); !ok {
		t.Fatal("first attempt must pass")
	}
	ok, wait := l.Allow("k")
	if ok || wait <= 0 || wait > time.Second {
		t.Fatalf("burst default 1 / interval 1s: ok=%v wait=%v", ok, wait)
	}
	if ok, _ := l.Allow("other"); !ok {
		t.Fatal("keys must be independent")
	}
	if NewLimiter(RateLimit{}, nil).now == nil {
		t.Fatal("nil clock not defaulted")
	}
}

func TestParseProxies(t *testing.T) {
	cases := []struct {
		in      []string
		want    []string
		wantErr bool
	}{
		{[]string{" 10.0.0.0/8 ", "", "192.168.1.7"}, []string{"10.0.0.0/8", "192.168.1.7/32"}, false},
		{[]string{"10.1.2.3/8"}, []string{"10.0.0.0/8"}, false}, // masked
		{[]string{"2001:db8::1"}, []string{"2001:db8::1/128"}, false},
		{[]string{"10.0.0.0/33"}, nil, true},
		{[]string{"proxy.local"}, nil, true},
	}
	for _, tc := range cases {
		got, err := parseProxies(tc.in)
		if (err != nil) != tc.wantErr {
			t.Fatalf("%v: err = %v", tc.in, err)
		}
		var s []string
		for _, p := range got {
			s = append(s, p.String())
		}
		if strings.Join(s, ",") != strings.Join(tc.want, ",") {
			t.Fatalf("%v: got %v, want %v", tc.in, s, tc.want)
		}
	}
	if _, err := New(Options{}); err == nil {
		t.Fatal("New without store must fail")
	}
}
