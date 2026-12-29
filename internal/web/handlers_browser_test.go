package web

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/audit"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
)

type fakeBrowserCapture struct {
	status BrowserCaptureStatus
	res    BrowserCaptureTestResult
}

func (f *fakeBrowserCapture) Status(context.Context) BrowserCaptureStatus { return f.status }
func (f *fakeBrowserCapture) Test(_ context.Context, req BrowserCaptureTestRequest) BrowserCaptureTestResult {
	out := f.res
	out.URL = req.URL
	if req.AuthMode == "authenticated" {
		out.Authenticated = true
	}
	return out
}

func TestMediaBrowserEndpointsAndRBAC(t *testing.T) {
	bc := &fakeBrowserCapture{
		status: BrowserCaptureStatus{Enabled: true, CDPConfigured: true, AuthMode: "synthetic_session", SiteBaseURL: "https://zenit-hosting.de"},
		res:    BrowserCaptureTestResult{OK: true, DisplayPath: "zenit-hosting.de/flex", Width: 900, Height: 1800, DurationMS: 420},
	}
	aud := &memAuditInserter{}
	s := &Server{
		opts: Options{
			BrowserCapture:        bc,
			Audit:                 audit.New(aud, slog.New(slog.NewTextHandler(io.Discard, nil))),
			MaxBodyBytes:          DefaultMaxBodyBytes,
			DisableMediaRateLimit: true,
			Now:                   time.Now,
		},
		log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		mux: http.NewServeMux(),
	}
	s.routes()

	// Unauthenticated -> 401
	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, httptest.NewRequest("GET", "/api/media/browser/status", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauth GET status = %d, want 401", rec.Code)
	}

	// Editor can read status, forbidden from saving creds / running test
	rec = httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithRole("GET", "/api/media/browser/status", nil, domain.RoleEditor))
	if rec.Code != http.StatusOK {
		t.Fatalf("editor GET status = %d %s, want 200", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithRole("PUT", "/api/media/browser/credentials", strings.NewReader(`{"syntheticToken":"zst_abc"}`), domain.RoleEditor))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("editor PUT creds = %d, want 403", rec.Code)
	}
	rec = httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithRole("POST", "/api/media/browser/test", strings.NewReader(`{"url":"/flex","authMode":"anonymous"}`), domain.RoleEditor))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("editor POST test = %d, want 403", rec.Code)
	}

	// Admin can run probe
	rec = httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithRole("POST", "/api/media/browser/test", strings.NewReader(`{"url":"/user/dashboard","authMode":"authenticated"}`), domain.RoleAdmin))
	if rec.Code != http.StatusOK {
		t.Fatalf("admin POST test = %d %s, want 200", rec.Code, rec.Body.String())
	}
	var out BrowserCaptureTestResult
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode test result: %v", err)
	}
	if !out.OK || !out.Authenticated || out.Width != 900 {
		t.Fatalf("unexpected test result: %+v", out)
	}
	if len(aud.entries) != 1 || aud.entries[0].Action != auditActionMediaBrowserTest {
		t.Fatalf("expected browser test audit entry, got %+v", aud.entries)
	}
}
