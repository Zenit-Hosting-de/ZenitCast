package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/events"
)

func TestGetUpcomingEvents(t *testing.T) {
	t.Run("unconfigured_service_503", func(t *testing.T) {
		srv := newTestInsightsServer(nil, nil, nil, nil)
		srv.opts.Events = nil

		rec := httptest.NewRecorder()
		srv.mux.ServeHTTP(rec, reqWithRole(http.MethodGet, "/api/events/upcoming", nil, domain.RoleReviewer))
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("expected 503 when Events service is nil, got %d (%s)", rec.Code, rec.Body.String())
		}
	})

	srv := newTestInsightsServer(nil, nil, nil, nil)
	srv.opts.Events = events.New(events.Options{})

	t.Run("valid_days_365", func(t *testing.T) {
		rec := httptest.NewRecorder()
		srv.mux.ServeHTTP(rec, reqWithRole(http.MethodGet, "/api/events/upcoming?days=365", nil, domain.RoleReviewer))
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /api/events/upcoming?days=365 status = %d, body = %s", rec.Code, rec.Body.String())
		}
		var resp events.UpcomingResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("decode response: %v", err)
		}
		if len(resp.Events) < 10 {
			t.Fatalf("expected >= 10 seasonal events across 365 days, got %d", len(resp.Events))
		}
	})

	t.Run("valid_days_60", func(t *testing.T) {
		rec := httptest.NewRecorder()
		srv.mux.ServeHTTP(rec, reqWithRole(http.MethodGet, "/api/events/upcoming?days=60", nil, domain.RoleReviewer))
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /api/events/upcoming?days=60 status = %d, body = %s", rec.Code, rec.Body.String())
		}
		var resp events.UpcomingResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("decode response: %v", err)
		}
		if resp.Timezone == "" {
			t.Fatalf("expected non-empty timezone in response: %+v", resp)
		}
		if resp.Events == nil {
			t.Fatalf("expected non-nil events slice in response")
		}
	})

	t.Run("invalid_days_0", func(t *testing.T) {
		badRec := httptest.NewRecorder()
		srv.mux.ServeHTTP(badRec, reqWithRole(http.MethodGet, "/api/events/upcoming?days=0", nil, domain.RoleReviewer))
		if badRec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("expected 422 for days=0, got %d (%s)", badRec.Code, badRec.Body.String())
		}
	})

	t.Run("invalid_days_366", func(t *testing.T) {
		badRec := httptest.NewRecorder()
		srv.mux.ServeHTTP(badRec, reqWithRole(http.MethodGet, "/api/events/upcoming?days=366", nil, domain.RoleReviewer))
		if badRec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("expected 422 for days=366, got %d (%s)", badRec.Code, badRec.Body.String())
		}
	})
}
