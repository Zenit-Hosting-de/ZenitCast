package web

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/auth"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
)

func TestLoginEndsPreviousSession(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	if _, err := e.auth.CreateUser(ctx, "admin", auth.UserInput{Username: "eddi", DisplayName: "Eddi",
		Password: "eddi-passwort-123", Role: domain.RoleEditor}); err != nil {
		t.Fatal(err)
	}
	// The browser still holds the admin session and logs in as eddi.
	c, raw, hdr := e.reqAs(e.cookie, "", "POST", "/api/auth/login",
		map[string]string{"username": "eddi", "password": "eddi-passwort-123"}, false)
	if c != 200 {
		t.Fatalf("login: %d %s", c, raw)
	}
	var newToken string
	for _, ck := range (&http.Response{Header: hdr}).Cookies() {
		if ck.Name == "zc_session" {
			newToken = ck.Value
		}
	}
	if newToken == "" || newToken == e.cookie {
		t.Fatalf("no new session cookie: %v", hdr)
	}
	if _, err := e.auth.Authenticate(ctx, e.cookie); !errors.Is(err, auth.ErrUnauthenticated) {
		t.Fatalf("previous session still valid: %v", err)
	}
	if p, err := e.auth.Authenticate(ctx, newToken); err != nil || p.User.Username != "eddi" {
		t.Fatalf("new session: %+v %v", p, err)
	}

	// A failed login leaves the current session alone.
	if c, _, _ := e.reqAs(newToken, "", "POST", "/api/auth/login",
		map[string]string{"username": "eddi", "password": "falsches-passwort"}, false); c != 401 {
		t.Fatalf("wrong password: %d", c)
	}
	if _, err := e.auth.Authenticate(ctx, newToken); err != nil {
		t.Fatalf("session ended by a failed login: %v", err)
	}
}
