package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/auth"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
)

type rbacRoute struct {
	pattern string
	level   access
}

func testPathForPattern(pattern string) (method, path string) {
	parts := strings.SplitN(pattern, " ", 2)
	method, path = parts[0], parts[1]
	repl := strings.NewReplacer(
		"{id}", uuid.Nil.String(),
		"{key}", "general",
		"{version}", "1",
		"{itemId}", uuid.Nil.String(),
		"{platform}", "bluesky",
		"{guildId}", "111111111111111111",
		"{channelId}", "200000000000000002",
		"{messageId}", "777777777777777777",
		"{token}", "test-discovery-token",
	)
	return method, repl.Replace(path)
}

func serveWithRole(s *Server, method, path string, role domain.Role, authed bool) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, nil)
	if authed {
		req = req.WithContext(auth.WithPrincipal(req.Context(), &auth.Principal{
			User:      domain.User{ID: uuid.New(), Username: string(role), Role: role},
			SessionID: uuid.New(),
		}))
	}
	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, req)
	return rec
}

func assertErrorCode(t *testing.T, rec *httptest.ResponseRecorder, wantStatus int, wantCode string) {
	t.Helper()
	if rec.Code != wantStatus {
		t.Fatalf("status = %d body = %s, want %d %s", rec.Code, rec.Body.String(), wantStatus, wantCode)
	}
	var b ErrorBody
	if err := json.Unmarshal(rec.Body.Bytes(), &b); err != nil {
		t.Fatalf("invalid error JSON %q: %v", rec.Body.String(), err)
	}
	if b.Error.Code != wantCode {
		t.Fatalf("error code = %q (body=%s), want %q", b.Error.Code, rec.Body.String(), wantCode)
	}
}

// TestRBACMatrixCompleteness parses every s.handle(...) declaration from
// routes.go and verifies that unauthenticated callers get 401 unauthorized and
// disallowed roles get 403 forbidden for every single protected endpoint.
func TestRBACMatrixCompleteness(t *testing.T) {
	src, err := os.ReadFile("routes.go")
	if err != nil {
		t.Fatalf("read routes.go: %v", err)
	}
	re := regexp.MustCompile(`s\.handle\("([^"]+)",\s*(public|anyUser|editor|reviewer|admin),`)
	matches := re.FindAllStringSubmatch(string(src), -1)
	if len(matches) < 130 {
		t.Fatalf("expected >=130 s.handle routes in routes.go, found %d", len(matches))
	}

	// Reject any raw s.mux.Handle* registration for /api or /api/* except the JSON 404 fallbacks.
	rawAPIRe := regexp.MustCompile(`s\.mux\.Handle(?:Func)?\("([^"]*\/api(?:\/[^"]*)?)"`)
	for _, m := range rawAPIRe.FindAllStringSubmatch(string(src), -1) {
		pattern := m[1]
		if pattern != "/api" && pattern != "/api/" {
			t.Fatalf("raw s.mux.Handle* bypasses RBAC helper for API route %q", pattern)
		}
	}

	levelByName := map[string]access{
		"public":   public,
		"anyUser":  anyUser,
		"editor":   editor,
		"reviewer": reviewer,
		"admin":    admin,
	}

	var routes []rbacRoute
	seen := make(map[string]bool, len(matches))
	for _, m := range matches {
		pattern, lvlName := m[1], m[2]
		lvl, ok := levelByName[lvlName]
		if !ok {
			t.Fatalf("unknown access level %q on route %q", lvlName, pattern)
		}
		if seen[pattern] {
			t.Fatalf("duplicate route pattern in routes.go: %s", pattern)
		}
		seen[pattern] = true
		routes = append(routes, rbacRoute{pattern: pattern, level: lvl})
	}

	s := &Server{
		opts: Options{
			Auth: &auth.Service{},
			Now:  time.Now,
		},
		mux: http.NewServeMux(),
	}
	s.routes()

	for _, rt := range routes {
		if rt.level == public {
			continue
		}
		method, path := testPathForPattern(rt.pattern)
		t.Run(rt.pattern, func(t *testing.T) {
			assertErrorCode(t, serveWithRole(s, method, path, "", false), http.StatusUnauthorized, "unauthorized")
			switch rt.level {
			case editor:
				assertErrorCode(t, serveWithRole(s, method, path, domain.RoleReviewer, true), http.StatusForbidden, "forbidden")
				assertErrorCode(t, serveWithRole(s, method, path, domain.Role("unknown"), true), http.StatusForbidden, "forbidden")
			case reviewer:
				assertErrorCode(t, serveWithRole(s, method, path, domain.RoleEditor, true), http.StatusForbidden, "forbidden")
				assertErrorCode(t, serveWithRole(s, method, path, domain.Role("unknown"), true), http.StatusForbidden, "forbidden")
			case admin:
				assertErrorCode(t, serveWithRole(s, method, path, domain.RoleEditor, true), http.StatusForbidden, "forbidden")
				assertErrorCode(t, serveWithRole(s, method, path, domain.RoleReviewer, true), http.StatusForbidden, "forbidden")
				assertErrorCode(t, serveWithRole(s, method, path, domain.Role("unknown"), true), http.StatusForbidden, "forbidden")
			}
		})
	}

	// Bare /api and unknown /api/* routes must return 404 JSON not_found.
	assertErrorCode(t, serveWithRole(s, http.MethodGet, "/api", domain.RoleAdmin, true), http.StatusNotFound, "not_found")
	assertErrorCode(t, serveWithRole(s, http.MethodGet, "/api/does-not-exist", domain.RoleAdmin, true), http.StatusNotFound, "not_found")
	// Public Discord interactions route with no service configured returns 503 unavailable (not 401/403).
	assertErrorCode(t, serveWithRole(s, http.MethodPost, "/api/discord/interactions", "", false), http.StatusServiceUnavailable, "unavailable")
	// Public signed media routes with no media service configured return 503 unavailable (not 401/403).
	assertErrorCode(t, serveWithRole(s, http.MethodGet, "/api/media/public/"+uuid.Nil.String(), "", false), http.StatusServiceUnavailable, "unavailable")
	if rec := serveWithRole(s, http.MethodHead, "/api/media/public/"+uuid.Nil.String(), "", false); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("HEAD /api/media/public/{id}: status = %d, want 503", rec.Code)
	}

	// HEAD /api/media/{id} is matched via GET /api/media/{id} in Go's ServeMux; verify 401 unauth explicitly.
	assertErrorCode(t, serveWithRole(s, http.MethodHead, "/api/media/"+uuid.Nil.String(), "", false), http.StatusUnauthorized, "unauthorized")

	// Explicit positive & negative RBAC checks for critical insights, media, and autopilot endpoints:
	// allowed roles must pass RBAC middleware (!= 401, != 403; here 503 because services are nil).
	for _, tc := range []struct {
		method    string
		path      string
		allowed   []domain.Role
		forbidden []domain.Role
	}{
		{
			method:    http.MethodPost,
			path:      "/api/insights/sync",
			allowed:   []domain.Role{domain.RoleEditor, domain.RoleAdmin},
			forbidden: []domain.Role{domain.RoleReviewer},
		},
		{
			method:  http.MethodGet,
			path:    "/api/events/upcoming",
			allowed: []domain.Role{domain.RoleReviewer, domain.RoleEditor, domain.RoleAdmin},
		},
		{
			method:  http.MethodGet,
			path:    "/api/insights/posts",
			allowed: []domain.Role{domain.RoleReviewer, domain.RoleEditor, domain.RoleAdmin},
		},
		{
			method:  http.MethodGet,
			path:    "/api/insights/overview",
			allowed: []domain.Role{domain.RoleReviewer, domain.RoleEditor, domain.RoleAdmin},
		},
		{
			method:  http.MethodGet,
			path:    "/api/insights/breakdown",
			allowed: []domain.Role{domain.RoleReviewer, domain.RoleEditor, domain.RoleAdmin},
		},
		{
			method:  http.MethodGet,
			path:    "/api/insights/recommendations",
			allowed: []domain.Role{domain.RoleReviewer, domain.RoleEditor, domain.RoleAdmin},
		},
		{
			method:  http.MethodGet,
			path:    "/api/insights/export",
			allowed: []domain.Role{domain.RoleReviewer, domain.RoleEditor, domain.RoleAdmin},
		},
		{
			method:  http.MethodGet,
			path:    "/api/media/" + uuid.Nil.String(),
			allowed: []domain.Role{domain.RoleReviewer, domain.RoleEditor, domain.RoleAdmin},
		},
		{
			method:  http.MethodHead,
			path:    "/api/media/" + uuid.Nil.String(),
			allowed: []domain.Role{domain.RoleReviewer, domain.RoleEditor, domain.RoleAdmin},
		},
		{
			method:    http.MethodPost,
			path:      "/api/drafts/" + uuid.Nil.String() + "/ai-comment",
			allowed:   []domain.Role{domain.RoleEditor, domain.RoleAdmin},
			forbidden: []domain.Role{domain.RoleReviewer},
		},
		{
			method:    http.MethodPost,
			path:      "/api/autopilot/run",
			allowed:   []domain.Role{domain.RoleEditor, domain.RoleAdmin},
			forbidden: []domain.Role{domain.RoleReviewer},
		},
		{
			method:    http.MethodPost,
			path:      "/api/media/storage/test",
			allowed:   []domain.Role{domain.RoleAdmin},
			forbidden: []domain.Role{domain.RoleEditor, domain.RoleReviewer},
		},
		{
			method:  http.MethodGet,
			path:    "/api/media/providers/elevenlabs/account",
			allowed: []domain.Role{domain.RoleReviewer, domain.RoleEditor, domain.RoleAdmin},
		},
		{
			method:  http.MethodGet,
			path:    "/api/media/tts/piper/status",
			allowed: []domain.Role{domain.RoleReviewer, domain.RoleEditor, domain.RoleAdmin},
		},
		{
			method:    http.MethodPost,
			path:      "/api/media/tts/piper/install",
			allowed:   []domain.Role{domain.RoleAdmin},
			forbidden: []domain.Role{domain.RoleEditor, domain.RoleReviewer},
		},
		{
			method:    http.MethodPost,
			path:      "/api/media/tts/piper/preview",
			allowed:   []domain.Role{domain.RoleEditor, domain.RoleAdmin},
			forbidden: []domain.Role{domain.RoleReviewer},
		},
		{
			method:    http.MethodPost,
			path:      "/api/media/" + uuid.Nil.String() + "/voiceover",
			allowed:   []domain.Role{domain.RoleEditor, domain.RoleAdmin},
			forbidden: []domain.Role{domain.RoleReviewer},
		},
	} {
		for _, role := range tc.allowed {
			rec := serveWithRole(s, tc.method, tc.path, role, true)
			if rec.Code == http.StatusUnauthorized || rec.Code == http.StatusForbidden {
				t.Errorf("positive RBAC %s %s as %s = %d, must pass RBAC", tc.method, tc.path, role, rec.Code)
			}
			if rec.Code != http.StatusServiceUnavailable {
				t.Errorf("positive RBAC %s %s as %s = %d, want 503 (unconfigured service)", tc.method, tc.path, role, rec.Code)
			}
		}
		for _, role := range tc.forbidden {
			assertErrorCode(t, serveWithRole(s, tc.method, tc.path, role, true), http.StatusForbidden, "forbidden")
		}
	}
}
