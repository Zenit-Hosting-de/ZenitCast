package web

import (
	"context"
	"strings"
	"testing"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/audit"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/auth"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
)

func TestChangePasswordEndpoint(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	tok, csrf, u := e.loginAs("rita", domain.RoleReviewer)
	_, other, err := e.auth.Login(ctx, "rita", "rita-passwort-123", auth.ClientInfo{IP: "127.0.0.10"})
	if err != nil {
		t.Fatal(err)
	}
	body := map[string]string{"currentPassword": "rita-passwort-123", "newPassword": "rita-neues-passwort-1"}

	if c, _, _ := e.reqAs("", "", "POST", "/api/auth/password", body, false); c != 401 {
		t.Fatalf("anonymous: %d", c)
	}
	if c, raw, _ := e.reqAs(tok, csrf, "POST", "/api/auth/password", body, false); c != 403 {
		t.Fatalf("without CSRF: %d %s", c, raw)
	} else if cd, _ := code(t, raw); cd != "csrf" {
		t.Fatalf("code %q", cd)
	}

	wrong := map[string]string{"currentPassword": "falsch-falsch-1", "newPassword": "rita-neues-passwort-1"}
	c, raw, _ := e.reqAs(tok, csrf, "POST", "/api/auth/password", wrong, true)
	if c != 422 {
		t.Fatalf("wrong current password: %d %s", c, raw)
	}
	if cd, details := code(t, raw); cd != "invalid_password" || len(details) != 1 || details[0].Path != "currentPassword" {
		t.Fatalf("wrong current password body: %s", raw)
	}
	if !strings.Contains(string(raw), "Das aktuelle Passwort stimmt nicht.") {
		t.Fatalf("message: %s", raw)
	}

	short := map[string]string{"currentPassword": "rita-passwort-123", "newPassword": "kurz"}
	c, raw, _ = e.reqAs(tok, csrf, "POST", "/api/auth/password", short, true)
	if cd, details := code(t, raw); c != 422 || cd != "invalid" || len(details) != 1 || details[0].Path != "newPassword" {
		t.Fatalf("short password: %d %s", c, raw)
	}
	if c, raw, _ := e.reqAs(tok, csrf, "POST", "/api/auth/password", `{"currentPassword":"x","extra":1}`, true); c != 400 {
		t.Fatalf("unknown field: %d %s", c, raw)
	}

	if c, raw, _ := e.reqAs(tok, csrf, "POST", "/api/auth/password", body, true); c != 204 {
		t.Fatalf("change: %d %s", c, raw)
	}
	// The current session stays, the other one of the same user ends, the
	// admin's session is untouched.
	if c, _, _ := e.reqAs(tok, csrf, "GET", "/api/auth/me", nil, false); c != 200 {
		t.Fatalf("current session ended: %d", c)
	}
	if c, _, _ := e.reqAs(other.Token, other.CSRFToken, "GET", "/api/auth/me", nil, false); c != 401 {
		t.Fatalf("other session still valid: %d", c)
	}
	if c, _, _ := e.req("GET", "/api/auth/me", nil, false); c != 200 {
		t.Fatalf("admin session ended: %d", c)
	}
	if _, _, err := e.auth.Login(ctx, "rita", "rita-neues-passwort-1", auth.ClientInfo{IP: "127.0.0.11"}); err != nil {
		t.Fatalf("login with new password: %v", err)
	}

	entries, err := e.st.ListAudit(ctx, 200, nil)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, en := range entries {
		if en.Action == audit.ActionUserPasswordChange {
			n++
			if en.Actor != "rita" || en.TargetType != audit.TargetUser || en.TargetID != u.ID.String() {
				t.Fatalf("audit entry: %+v", en)
			}
			if strings.Contains(string(en.Details), "rita-neues-passwort-1") || strings.Contains(string(en.Details), "rita-passwort-123") {
				t.Fatalf("audit details leak the password: %s", en.Details)
			}
		}
	}
	if n != 1 {
		t.Fatalf("password change audit entries: %d", n)
	}
}
