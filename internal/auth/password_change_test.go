package auth

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/audit"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/crypto"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store/storetest"
)

func TestSessionMaxAgeDefault(t *testing.T) {
	st := storetest.New(t)
	s, _, _ := newSvc(t, st, nil)
	if s.maxAge != DefaultSessionMaxAge || DefaultSessionMaxAge != 30*24*time.Hour {
		t.Fatalf("max age = %v", s.maxAge)
	}
}

func TestSessionAbsoluteLifetime(t *testing.T) {
	st := storetest.New(t)
	ctx := context.Background()
	s, clk, _ := newSvc(t, st, func(o *Options) {
		o.SessionTTL = 24 * time.Hour
		o.SessionMaxAge = 72 * time.Hour
	})
	setupAdmin(t, s)
	_, ns, err := s.Login(ctx, "admin", "supersecret1", client)
	if err != nil {
		t.Fatal(err)
	}
	created := clk.Now()
	limit := created.Add(72 * time.Hour)
	// Keep the session busy: sliding expiry moves forward, but never past
	// created+maxAge.
	for i := 0; i < 5; i++ {
		clk.Add(20 * time.Hour)
		p, err := s.Authenticate(ctx, ns.Token)
		if clk.Now().Sub(created) >= 72*time.Hour {
			if !errors.Is(err, ErrUnauthenticated) {
				t.Fatalf("session older than max age accepted at %v: %v", clk.Now().Sub(created), err)
			}
			break
		}
		if err != nil {
			t.Fatalf("step %d: %v", i, err)
		}
		if p.ExpiresAt.After(limit) {
			t.Fatalf("expiry %v past absolute limit %v", p.ExpiresAt, limit)
		}
		sess, err := st.GetSessionByTokenHash(ctx, crypto.HashToken(ns.Token))
		if err != nil {
			t.Fatal(err)
		}
		if sess.ExpiresAt.After(limit) {
			t.Fatalf("stored expiry %v past absolute limit %v", sess.ExpiresAt, limit)
		}
	}
	if _, err := st.GetSessionByTokenHash(ctx, crypto.HashToken(ns.Token)); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("over-age session not deleted: %v", err)
	}
}

func TestSessionMaxAgeRejectsEvenWithLaterExpiry(t *testing.T) {
	st := storetest.New(t)
	ctx := context.Background()
	s, clk, _ := newSvc(t, st, func(o *Options) {
		o.SessionTTL = 24 * time.Hour
		o.SessionMaxAge = 48 * time.Hour
	})
	setupAdmin(t, s)
	_, ns, err := s.Login(ctx, "admin", "supersecret1", client)
	if err != nil {
		t.Fatal(err)
	}
	// A row written by an older version that extended without a cap.
	sess, err := st.GetSessionByTokenHash(ctx, crypto.HashToken(ns.Token))
	if err != nil {
		t.Fatal(err)
	}
	if err := st.ExtendSession(ctx, sess.ID, clk.Now().Add(365*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	clk.Add(48 * time.Hour)
	if _, err := s.Authenticate(ctx, ns.Token); !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("over-age session accepted: %v", err)
	}
	if _, err := st.GetSessionByTokenHash(ctx, crypto.HashToken(ns.Token)); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("over-age session not deleted: %v", err)
	}
}

func TestSessionMaxAgeShorterThanTTL(t *testing.T) {
	st := storetest.New(t)
	ctx := context.Background()
	s, _, _ := newSvc(t, st, func(o *Options) {
		o.SessionTTL = 24 * time.Hour
		o.SessionMaxAge = 2 * time.Hour
	})
	setupAdmin(t, s)
	_, ns, err := s.Login(ctx, "admin", "supersecret1", client)
	if err != nil {
		t.Fatal(err)
	}
	if want := s.now().Add(2 * time.Hour); !ns.ExpiresAt.Equal(want) {
		t.Fatalf("new session expires %v, want %v", ns.ExpiresAt, want)
	}
}

func TestChangePassword(t *testing.T) {
	st := storetest.New(t)
	ctx := context.Background()
	s, _, _ := newSvc(t, st, func(o *Options) {
		o.LoginUserLimit = RateLimit{Burst: 3, Interval: time.Hour}
	})
	setupAdmin(t, s)
	if _, err := s.CreateUser(ctx, "admin", UserInput{Username: "eddie", Password: "editor-pass-1", Role: domain.RoleEditor}); err != nil {
		t.Fatal(err)
	}
	_, cur, err := s.Login(ctx, "eddie", "editor-pass-1", client)
	if err != nil {
		t.Fatal(err)
	}
	_, other, err := s.Login(ctx, "eddie", "editor-pass-1", ClientInfo{IP: "198.51.100.2"})
	if err != nil {
		t.Fatal(err)
	}
	_, adminSess, err := s.Login(ctx, "admin", "supersecret1", client)
	if err != nil {
		t.Fatal(err)
	}
	p, err := s.Authenticate(ctx, cur.Token)
	if err != nil {
		t.Fatal(err)
	}

	if err := s.ChangePassword(ctx, p, cur.Token, "wrong-password", "brand-new-pass-1", client); !errors.Is(err, ErrInvalidPassword) {
		t.Fatalf("wrong current password: %v", err)
	}
	var verr *ValidationError
	if err := s.ChangePassword(ctx, p, cur.Token, "editor-pass-1", "short", client); !errors.As(err, &verr) || verr.Fields[0].Path != "newPassword" {
		t.Fatalf("short new password: %v", err)
	}
	if err := s.ChangePassword(ctx, nil, cur.Token, "editor-pass-1", "brand-new-pass-1", client); !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("no principal: %v", err)
	}
	// A token of another session than the principal's is refused.
	if err := s.ChangePassword(ctx, p, other.Token, "editor-pass-1", "brand-new-pass-1", client); !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("foreign token: %v", err)
	}
	if err := s.ChangePassword(ctx, p, cur.Token, "editor-pass-1", "brand-new-pass-1", client); err != nil {
		t.Fatal(err)
	}

	if _, err := s.Authenticate(ctx, cur.Token); err != nil {
		t.Fatalf("current session ended: %v", err)
	}
	if _, err := s.Authenticate(ctx, other.Token); !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("other session still valid: %v", err)
	}
	if _, err := s.Authenticate(ctx, adminSess.Token); err != nil {
		t.Fatalf("sessions of other users must stay: %v", err)
	}
	if _, _, err := s.Login(ctx, "eddie", "editor-pass-1", client); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("old password still works: %v", err)
	}
	if _, _, err := s.Login(ctx, "eddie", "brand-new-pass-1", client); err != nil {
		t.Fatalf("new password: %v", err)
	}

	all, err := st.ListAudit(ctx, 100, nil)
	if err != nil {
		t.Fatal(err)
	}
	var entries []domain.AuditEntry
	for _, e := range all {
		if e.Action == audit.ActionUserPasswordChange {
			entries = append(entries, e)
		}
	}
	if len(entries) != 1 || entries[0].Actor != "eddie" || entries[0].TargetID != p.User.ID.String() {
		t.Fatalf("audit entries: %+v", entries)
	}
}

func TestChangePasswordIsRateLimitedPerUser(t *testing.T) {
	st := storetest.New(t)
	ctx := context.Background()
	s, _, _ := newSvc(t, st, func(o *Options) {
		o.LoginUserLimit = RateLimit{Burst: 2, Interval: time.Hour}
		o.PasswordLimit = RateLimit{Burst: 2, Interval: time.Hour}
	})
	setupAdmin(t, s)
	_, ns, err := s.Login(ctx, "admin", "supersecret1", client)
	if err != nil {
		t.Fatal(err)
	}
	p, err := s.Authenticate(ctx, ns.Token)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := s.ChangePassword(ctx, p, ns.Token, "guess-"+string(rune('a'+i)), "brand-new-pass-1", client); !errors.Is(err, ErrInvalidPassword) {
			t.Fatalf("attempt %d: %v", i, err)
		}
	}
	if err := s.ChangePassword(ctx, p, ns.Token, "supersecret1", "brand-new-pass-1", client); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("expected rate limit, got %v", err)
	}
	// Login uses its own bucket, so password-change guesses do not lock out login.
	if _, _, err := s.Login(ctx, "admin", "supersecret1", ClientInfo{IP: "198.51.100.3"}); err != nil {
		t.Fatalf("login must not be limited by password-change bucket: %v", err)
	}
}
