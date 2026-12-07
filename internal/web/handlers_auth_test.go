package web

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/auth"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
)

// loginAs creates a user with role and returns its session token and CSRF
// token.
func (e *testEnv) loginAs(name string, role domain.Role) (string, string, *domain.User) {
	e.t.Helper()
	ctx := context.Background()
	u, err := e.auth.CreateUser(ctx, "admin", auth.UserInput{Username: name, Password: name + "-passwort-123", Role: role})
	if err != nil {
		e.t.Fatal(err)
	}
	_, ns, err := e.auth.Login(ctx, name, name+"-passwort-123", auth.ClientInfo{IP: "127.0.0.9"})
	if err != nil {
		e.t.Fatal(err)
	}
	return ns.Token, ns.CSRFToken, u
}

func TestSetupEndpointsAfterSetup(t *testing.T) {
	e := newEnv(t)
	c, raw, _ := e.reqAs("", "", "GET", "/api/setup/status", nil, false)
	if c != 200 || strings.TrimSpace(string(raw)) != `{"setupRequired":false}` {
		t.Fatalf("setup status: %d %s", c, raw)
	}
	cases := []struct {
		name   string
		body   any
		status int
		code   string
	}{
		{"setup again with the right key", map[string]string{"setupKey": "setup-key-for-tests", "username": "second", "password": "second-passwort-1"}, 409, "setup_completed"},
		{"invalid json", "{", 400, "bad_request"},
		{"unknown field", map[string]string{"setupKey": "x", "role": "ADMIN"}, 400, "bad_request"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, raw, hdr := e.reqAs("", "", "POST", "/api/setup", tc.body, false)
			if c != tc.status {
				t.Fatalf("status %d %s", c, raw)
			}
			if cd, _ := code(t, raw); cd != tc.code {
				t.Fatalf("code %q", cd)
			}
			if len(hdr.Values("Set-Cookie")) != 0 {
				t.Fatal("failed setup must not set a session cookie")
			}
		})
	}
	users, _ := e.auth.ListUsers(context.Background())
	if len(users) != 1 {
		t.Fatalf("users after rejected setup: %d", len(users))
	}
}

func TestLogoutEndsSession(t *testing.T) {
	e := newEnv(t)
	tok, csrf, _ := e.loginAs("rita", domain.RoleReviewer)
	if c, raw, _ := e.reqAs(tok, csrf, "GET", "/api/auth/me", nil, false); c != 200 || !strings.Contains(string(raw), `"username":"rita"`) {
		t.Fatalf("me: %d %s", c, raw)
	}
	// Logout is a state change: CSRF is required.
	if c, _, _ := e.reqAs(tok, csrf, "POST", "/api/auth/logout", nil, false); c != 403 {
		t.Fatalf("logout without CSRF: %d", c)
	}
	c, raw, hdr := e.reqAs(tok, csrf, "POST", "/api/auth/logout", nil, true)
	if c != 204 {
		t.Fatalf("logout: %d %s", c, raw)
	}
	if sc := hdr.Get("Set-Cookie"); !strings.Contains(sc, "zc_session=;") || !strings.Contains(sc, "Max-Age=0") {
		t.Fatalf("cookie not cleared: %q", sc)
	}
	if c, _, _ := e.reqAs(tok, csrf, "GET", "/api/auth/me", nil, false); c != 401 {
		t.Fatalf("session valid after logout: %d", c)
	}
	if c, _, _ := e.reqAs(tok, csrf, "POST", "/api/auth/logout", nil, true); c != 401 {
		t.Fatalf("logout without session: %d", c)
	}
}

func TestUserEndpointsRequireAdmin(t *testing.T) {
	e := newEnv(t)
	edTok, edCSRF, _ := e.loginAs("eddi", domain.RoleEditor)
	rvTok, rvCSRF, _ := e.loginAs("rita", domain.RoleReviewer)
	id := "00000000-0000-0000-0000-000000000001"
	routes := []struct{ method, path string }{
		{"GET", "/api/users"},
		{"POST", "/api/users"},
		{"PATCH", "/api/users/" + id},
		{"DELETE", "/api/users/" + id},
		{"GET", "/api/config"},
		{"GET", "/api/config/export"},
		{"POST", "/api/config/import"},
		{"GET", "/api/config/general/history"},
		{"POST", "/api/config/general/restore/1"},
		{"GET", "/api/config/general/schema"},
		{"GET", "/api/audit"},
	}
	for _, rt := range routes {
		if c, _, _ := e.reqAs("", "", rt.method, rt.path, map[string]string{}, false); c != 401 {
			t.Errorf("anonymous %s %s: %d", rt.method, rt.path, c)
		}
		for who, s := range map[string][2]string{"editor": {edTok, edCSRF}, "reviewer": {rvTok, rvCSRF}} {
			if c, _, _ := e.reqAs(s[0], s[1], rt.method, rt.path, map[string]string{}, true); c != 403 {
				t.Errorf("%s %s %s: %d", who, rt.method, rt.path, c)
			}
		}
	}
}

func TestUserManagementEndpoints(t *testing.T) {
	e := newEnv(t)
	c, raw, _ := e.req("POST", "/api/users", map[string]string{"username": "Neu", "password": "neu-passwort-123", "role": "EDITOR"}, true)
	if c != 201 {
		t.Fatalf("create: %d %s", c, raw)
	}
	var created domain.User
	if err := json.Unmarshal(raw, &created); err != nil || created.Username != "neu" || strings.Contains(string(raw), "argon2") {
		t.Fatalf("created user %s (%v)", raw, err)
	}
	admin, err := e.st.GetUserByUsername(context.Background(), "admin")
	if err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name, method, path string
		body               any
		status             int
		code               string
	}{
		{"duplicate username", "POST", "/api/users", map[string]string{"username": "NEU", "password": "neu-passwort-123", "role": "EDITOR"}, 409, "conflict"},
		{"invalid input", "POST", "/api/users", map[string]string{"username": "x", "password": "kurz", "role": "BOSS"}, 422, "invalid"},
		{"patch bad id", "PATCH", "/api/users/not-a-uuid", map[string]string{}, 404, "not_found"},
		{"patch unknown user", "PATCH", "/api/users/00000000-0000-0000-0000-000000000001", map[string]string{"displayName": "x"}, 404, "not_found"},
		{"patch unknown field", "PATCH", "/api/users/" + created.ID.String(), map[string]string{"username": "umbenannt"}, 400, "bad_request"},
		{"patch short password", "PATCH", "/api/users/" + created.ID.String(), map[string]string{"password": "kurz"}, 422, "invalid"},
		{"demote last admin", "PATCH", "/api/users/" + admin.ID.String(), map[string]string{"role": "EDITOR"}, 409, "last_admin"},
		{"deactivate last admin", "PATCH", "/api/users/" + admin.ID.String(), map[string]bool{"active": false}, 409, "last_admin"},
		{"delete last admin", "DELETE", "/api/users/" + admin.ID.String(), nil, 409, "last_admin"},
		{"delete bad id", "DELETE", "/api/users/42", nil, 404, "not_found"},
		{"delete unknown user", "DELETE", "/api/users/00000000-0000-0000-0000-000000000001", nil, 404, "not_found"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, raw, _ := e.req(tc.method, tc.path, tc.body, true)
			if c != tc.status {
				t.Fatalf("status %d %s", c, raw)
			}
			if cd, _ := code(t, raw); cd != tc.code {
				t.Fatalf("code %q: %s", cd, raw)
			}
		})
	}

	c, raw, _ = e.req("PATCH", "/api/users/"+created.ID.String(), map[string]any{"displayName": "Neue", "role": "REVIEWER"}, true)
	if c != 200 || !strings.Contains(string(raw), `"role":"REVIEWER"`) || !strings.Contains(string(raw), `"displayName":"Neue"`) {
		t.Fatalf("update: %d %s", c, raw)
	}
	c, raw, _ = e.req("GET", "/api/users", nil, false)
	var users []domain.User
	if c != 200 || json.Unmarshal(raw, &users) != nil || len(users) != 2 {
		t.Fatalf("list: %d %s", c, raw)
	}
	if c, raw, _ := e.req("DELETE", "/api/users/"+created.ID.String(), nil, true); c != 204 {
		t.Fatalf("delete: %d %s", c, raw)
	}
	if c, _, _ := e.req("DELETE", "/api/users/"+created.ID.String(), nil, true); c != 404 {
		t.Fatalf("second delete: %d", c)
	}
	// User changes are audited with the acting admin.
	c, raw, _ = e.req("GET", "/api/audit?limit=100", nil, false)
	if c != 200 {
		t.Fatalf("audit: %d %s", c, raw)
	}
	for _, action := range []string{"user.create", "user.update", "user.delete"} {
		if !strings.Contains(string(raw), action) {
			t.Errorf("audit misses %s: %s", action, raw)
		}
	}
	if strings.Contains(string(raw), "neu-passwort-123") {
		t.Fatal("password in audit log")
	}
}

func TestAuditAndConfigQueryValidation(t *testing.T) {
	e := newEnv(t)
	cases := []struct {
		path   string
		status int
		detail string
	}{
		{"/api/audit?limit=-1", 422, "limit"},
		{"/api/audit?limit=zehn", 422, "limit"},
		{"/api/audit?before=gestern", 422, "before"},
		{"/api/audit?beforeId=nope", 422, "beforeId"},
		{"/api/audit?limit=5000", 200, ""}, // capped
		{"/api/audit?before=2099-01-01T00:00:00Z&limit=1", 200, ""},
		{"/api/config/unknown/history", 404, ""},
		{"/api/config/unknown/schema", 404, ""},
	}
	for _, tc := range cases {
		c, raw, _ := e.req("GET", tc.path, nil, false)
		if c != tc.status {
			t.Errorf("%s: %d %s", tc.path, c, raw)
			continue
		}
		if tc.detail != "" {
			if _, d := code(t, raw); len(d) == 0 || d[0].Path != tc.detail {
				t.Errorf("%s: details %+v", tc.path, d)
			}
		}
	}
	// Audit pages: before excludes newer entries.
	c, raw, _ := e.req("GET", "/api/audit?before=2000-01-01T00:00:00Z", nil, false)
	if c != 200 || strings.TrimSpace(string(raw)) != "[]" {
		t.Fatalf("audit before 2000: %d %s", c, raw)
	}
}

func TestConfigHistoryRestoreAndExport(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	doc, err := e.srv.opts.Settings.Get(ctx, "general")
	if err != nil {
		t.Fatal(err)
	}
	var data map[string]any
	if err := json.Unmarshal(doc.Data, &data); err != nil {
		t.Fatal(err)
	}
	origTZ, _ := data["timezone"].(string)
	if origTZ == "" || origTZ == "America/New_York" {
		t.Fatalf("unexpected seeded timezone %q", origTZ)
	}
	data["timezone"] = "America/New_York"
	if c, raw, _ := e.req("PUT", "/api/config/general", map[string]any{"data": data, "version": doc.Version, "comment": "NY"}, true); c != 200 {
		t.Fatalf("put: %d %s", c, raw)
	}
	if c, raw, _ := e.req("PUT", "/api/config/general", map[string]any{"version": doc.Version + 1}, true); c != 422 {
		t.Fatalf("put without data: %d %s", c, raw)
	}
	if c, raw, _ := e.req("PUT", "/api/config/general", `{"data":null,"version":2}`, true); c != 422 {
		t.Fatalf("put null data: %d %s", c, raw)
	}

	c, raw, _ := e.req("GET", "/api/config/general/history", nil, false)
	var hist []struct {
		Version   int    `json:"version"`
		ChangedBy string `json:"changedBy"`
		Comment   string `json:"comment"`
	}
	if c != 200 || json.Unmarshal(raw, &hist) != nil || len(hist) < 2 {
		t.Fatalf("history: %d %s", c, raw)
	}
	found := false
	for _, h := range hist {
		if h.Comment == "NY" && h.ChangedBy == "admin" {
			found = true
		}
	}
	if !found {
		t.Fatalf("history misses the change: %s", raw)
	}

	for _, tc := range []struct {
		path   string
		status int
	}{
		{"/api/config/general/restore/0", 404},
		{"/api/config/general/restore/x", 404},
		{"/api/config/general/restore/999", 404},
		{"/api/config/nope/restore/1", 404},
	} {
		if c, raw, _ := e.req("POST", tc.path, nil, true); c != tc.status {
			t.Errorf("%s: %d %s", tc.path, c, raw)
		}
	}
	c, raw, _ = e.req("POST", "/api/config/general/restore/"+itoa(doc.Version), nil, true)
	if c != 200 || !strings.Contains(string(raw), `"timezone":"`+origTZ+`"`) {
		t.Fatalf("restore: %d %s", c, raw)
	}

	c, raw, hdr := e.req("GET", "/api/config/general/schema", nil, false)
	if c != 200 || hdr.Get("Content-Type") != "application/schema+json" || !json.Valid(raw) {
		t.Fatalf("schema: %d %s %s", c, hdr.Get("Content-Type"), raw)
	}
	c, raw, hdr = e.req("GET", "/api/config/export", nil, false)
	if c != 200 || !strings.Contains(hdr.Get("Content-Disposition"), "attachment") || !strings.Contains(string(raw), `"general"`) {
		t.Fatalf("export: %d %v %s", c, hdr, raw)
	}
	c, raw, _ = e.req("GET", "/api/config", nil, false)
	if c != 200 || !strings.Contains(string(raw), `"key":"general"`) {
		t.Fatalf("list: %d %s", c, raw)
	}
	if c, raw, _ := e.req("POST", "/api/config/import", map[string]any{"documents": map[string]any{}}, true); c != 422 {
		t.Fatalf("empty import: %d %s", c, raw)
	}
}
