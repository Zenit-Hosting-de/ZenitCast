package web

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/audit"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/auth"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/pipeline"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/schedule"
)

func TestAutopilotRoutePermissionsAndValidationUnit(t *testing.T) {
	s := &Server{
		mux: http.NewServeMux(),
		opts: Options{
			MaxBodyBytes: DefaultMaxBodyBytes,
			Metrics:      prometheus.NewRegistry(),
			Now:          time.Now,
		},
	}
	s.routes()

	call := func(method, path, body string, role domain.Role, authed bool) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, bytes.NewBufferString(body))
		if authed {
			req = req.WithContext(auth.WithPrincipal(req.Context(), &auth.Principal{
				User: domain.User{ID: uuid.New(), Username: "tester", Role: role, Active: true},
			}))
		}
		rec := httptest.NewRecorder()
		s.mux.ServeHTTP(rec, req)
		return rec
	}

	// Unauthenticated requests are rejected with 401.
	for _, tc := range []struct{ method, path string }{
		{http.MethodGet, "/api/autopilot/status"},
		{http.MethodPost, "/api/autopilot/token-refresh"},
		{http.MethodPost, "/api/autopilot/crosspost"},
		{http.MethodPost, "/api/autopilot/retry-failed"},
	} {
		if rec := call(tc.method, tc.path, `{}`, "", false); rec.Code != http.StatusUnauthorized {
			t.Errorf("%s %s unauthenticated = %d, want 401", tc.method, tc.path, rec.Code)
		}
	}

	// Role guards:
	// - token-refresh requires ADMIN
	if rec := call(http.MethodPost, "/api/autopilot/token-refresh", `{}`, domain.RoleEditor, true); rec.Code != http.StatusForbidden {
		t.Errorf("token-refresh as EDITOR = %d, want 403", rec.Code)
	}
	if rec := call(http.MethodPost, "/api/autopilot/token-refresh", `{}`, domain.RoleReviewer, true); rec.Code != http.StatusForbidden {
		t.Errorf("token-refresh as REVIEWER = %d, want 403", rec.Code)
	}
	// - crosspost requires EDITOR (ADMIN also permitted by auth.RequireRole)
	if rec := call(http.MethodPost, "/api/autopilot/crosspost", `{}`, domain.RoleReviewer, true); rec.Code != http.StatusForbidden {
		t.Errorf("crosspost as REVIEWER = %d, want 403", rec.Code)
	}
	// - retry-failed requires REVIEWER (ADMIN also permitted)
	if rec := call(http.MethodPost, "/api/autopilot/retry-failed", `{"all":true}`, domain.RoleEditor, true); rec.Code != http.StatusForbidden {
		t.Errorf("retry-failed as EDITOR = %d, want 403", rec.Code)
	}

	// Permitted roles reach handlers (503 because Schedule/Pipeline are nil in this lightweight unit server).
	if rec := call(http.MethodGet, "/api/autopilot/status", "", domain.RoleEditor, true); rec.Code != http.StatusServiceUnavailable {
		t.Errorf("status as EDITOR without schedule = %d, want 503", rec.Code)
	}
	if rec := call(http.MethodPost, "/api/autopilot/token-refresh", `{}`, domain.RoleAdmin, true); rec.Code != http.StatusServiceUnavailable {
		t.Errorf("token-refresh as ADMIN without schedule = %d, want 503", rec.Code)
	}
	if rec := call(http.MethodPost, "/api/autopilot/crosspost", `{}`, domain.RoleEditor, true); rec.Code != http.StatusServiceUnavailable {
		t.Errorf("crosspost as EDITOR without pipeline = %d, want 503", rec.Code)
	}
	if rec := call(http.MethodPost, "/api/autopilot/retry-failed", `{"all":true}`, domain.RoleReviewer, true); rec.Code != http.StatusServiceUnavailable {
		t.Errorf("retry-failed as REVIEWER without schedule = %d, want 503", rec.Code)
	}
}

func TestAutopilotEndpointsIntegration(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()

	// Create an expiring account and check GET /api/autopilot/status.
	soon := time.Now().UTC().Add(10 * time.Minute)
	acc := &domain.PlatformAccount{
		Platform:       "oauth",
		DisplayName:    "OAuth Demo",
		Status:         AccountConnected,
		TokenExpiresAt: &soon,
	}
	if err := e.vault.CreateAccount(ctx, acc, json.RawMessage(`{"accessToken":"tok"}`)); err != nil {
		t.Fatal(err)
	}

	code, raw, _ := e.req(http.MethodGet, "/api/autopilot/status", nil, false)
	if code != http.StatusOK {
		t.Fatalf("GET /api/autopilot/status = %d %s", code, raw)
	}
	var status schedule.AutopilotStatus
	if err := json.Unmarshal(raw, &status); err != nil {
		t.Fatalf("decode autopilot status: %v", err)
	}
	if !status.Enabled || len(status.PlatformHealth) == 0 {
		t.Fatalf("unexpected autopilot status: %+v", status)
	}

	// POST /api/autopilot/token-refresh (invalid accountId -> 422, valid -> 200 + audit).
	code, _, _ = e.req(http.MethodPost, "/api/autopilot/token-refresh", map[string]any{"accountId": "not-a-uuid"}, true)
	if code != http.StatusUnprocessableEntity {
		t.Fatalf("invalid accountId = %d, want 422", code)
	}
	code, raw, _ = e.req(http.MethodPost, "/api/autopilot/token-refresh", map[string]any{"force": true}, true)
	if code != http.StatusOK {
		t.Fatalf("POST /api/autopilot/token-refresh = %d %s", code, raw)
	}
	if rows := e.auditRows(audit.ActionAutopilotTokenRefresh); len(rows) != 1 {
		t.Fatalf("expected 1 token-refresh audit row, got %d", len(rows))
	}

	// POST /api/autopilot/retry-failed (empty body -> 422, all=true -> 200 + audit).
	code, _, _ = e.req(http.MethodPost, "/api/autopilot/retry-failed", map[string]any{}, true)
	if code != http.StatusUnprocessableEntity {
		t.Fatalf("empty retry-failed = %d, want 422", code)
	}
	code, raw, _ = e.req(http.MethodPost, "/api/autopilot/retry-failed", map[string]any{"all": true}, true)
	if code != http.StatusOK {
		t.Fatalf("POST /api/autopilot/retry-failed = %d %s", code, raw)
	}
	if rows := e.auditRows(audit.ActionAutopilotRetryFailed); len(rows) != 1 {
		t.Fatalf("expected 1 retry-failed audit row, got %d", len(rows))
	}

	// POST /api/autopilot/crosspost (202 + audit).
	code, raw, _ = e.req(http.MethodPost, "/api/autopilot/crosspost", pipeline.CrosspostRequest{
		Title:        "Autopilot Crosspost Test",
		Platforms:    []string{"mastodon", "tiktok"},
		AutoApprove:  true,
		AutoSchedule: true,
	}, true)
	if code != http.StatusAccepted {
		t.Fatalf("POST /api/autopilot/crosspost = %d %s", code, raw)
	}
	var cp pipeline.CrosspostResult
	if err := json.Unmarshal(raw, &cp); err != nil {
		t.Fatalf("decode crosspost result: %v", err)
	}
	if len(cp.Platforms) != 2 || cp.Platforms[1].AspectRatio != "9:16" {
		t.Fatalf("unexpected crosspost platforms: %+v", cp.Platforms)
	}
	if rows := e.auditRows(audit.ActionAutopilotCrosspost); len(rows) != 1 {
		t.Fatalf("expected 1 crosspost audit row, got %d", len(rows))
	}
}
