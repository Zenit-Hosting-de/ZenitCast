package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/auth"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/autopilot"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store"
)

type stubAutopilotRunStore struct {
	latest    *domain.AutopilotRun
	latestErr error
	runs      []domain.AutopilotRun
	listErr   error
}

func (s *stubAutopilotRunStore) CreateAutopilotRun(context.Context, *domain.AutopilotRun) error {
	return nil
}

func (s *stubAutopilotRunStore) UpdateAutopilotRun(context.Context, *domain.AutopilotRun) error {
	return nil
}

func (s *stubAutopilotRunStore) ListAutopilotRuns(context.Context, int) ([]domain.AutopilotRun, error) {
	if s.listErr != nil {
		return nil, s.listErr
	}
	return s.runs, nil
}

func (s *stubAutopilotRunStore) LatestAutopilotRun(context.Context) (*domain.AutopilotRun, error) {
	if s.latestErr != nil {
		return nil, s.latestErr
	}
	return s.latest, nil
}

func (s *stubAutopilotRunStore) HasScheduledAutopilotRunOnDate(context.Context, string) (bool, error) {
	return false, nil
}

func newAutopilotServiceForTest(cfg autopilot.Config, runStore autopilot.RunStore, now time.Time) *autopilot.Service {
	return autopilot.New(autopilot.Options{
		Config: func() autopilot.Config { return cfg },
		Store:  runStore,
		Now:    func() time.Time { return now },
	})
}

func TestAutopilotStatusEmptyNoRunReturns200(t *testing.T) {
	fixedNow := time.Date(2026, 12, 18, 7, 30, 0, 0, time.UTC)

	tests := []struct {
		name    string
		enabled bool
	}{
		{name: "enabled_idle_no_runs", enabled: true},
		{name: "disabled_idle_no_runs", enabled: false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ap := newAutopilotServiceForTest(
				autopilot.Config{
					Enabled:            tc.enabled,
					DailyTime:          "09:00",
					Timezone:           "Europe/Berlin",
					LookbackDays:       60,
					MaxPostsPerDay:     1,
					TargetPlatforms:    []string{"bluesky", "instagram"},
					PreferredMediaKind: "auto",
				},
				&stubAutopilotRunStore{
					latestErr: store.ErrNotFound,
					runs:      nil,
				},
				fixedNow,
			)
			s := newTestInsightsServer(nil, nil, ap, &memAuditInserter{})

			rec := httptest.NewRecorder()
			s.mux.ServeHTTP(rec, reqWithRole(http.MethodGet, "/api/autopilot/status", nil, domain.RoleReviewer))
			if rec.Code != http.StatusOK {
				t.Fatalf("GET /api/autopilot/status = %d %s, want 200", rec.Code, rec.Body.String())
			}

			body := rec.Body.String()
			if strings.Contains(body, `"lastRun"`) {
				t.Fatalf("expected lastRun omitted when no run exists, got %s", body)
			}
			if !strings.Contains(body, `"recentRuns":[]`) {
				t.Fatalf("expected empty recentRuns JSON array, got %s", body)
			}

			var got domain.AutopilotStatus
			if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
				t.Fatalf("decode status: %v", err)
			}
			if got.Enabled != tc.enabled {
				t.Errorf("enabled = %v, want %v", got.Enabled, tc.enabled)
			}
			if got.LastRun != nil {
				t.Errorf("lastRun = %+v, want nil", got.LastRun)
			}
			if got.RecentRuns == nil || len(got.RecentRuns) != 0 {
				t.Errorf("recentRuns = %#v, want empty non-nil slice", got.RecentRuns)
			}
			if got.DailyTime != "09:00" || got.Timezone != "Europe/Berlin" {
				t.Errorf("schedule = %s %s, want 09:00 Europe/Berlin", got.DailyTime, got.Timezone)
			}
			if got.LookbackDays != 60 || got.MaxPostsPerDay != 1 || got.PreferredMediaKind != "auto" {
				t.Errorf("unexpected defaults: %+v", got)
			}
			if len(got.TargetPlatforms) != 2 || got.TargetPlatforms[0] != "bluesky" || got.TargetPlatforms[1] != "instagram" {
				t.Errorf("targetPlatforms = %v, want [bluesky instagram]", got.TargetPlatforms)
			}
			if tc.enabled && got.NextRunAt == nil {
				t.Errorf("expected nextRunAt to be populated when enabled")
			}
			if !tc.enabled && got.NextRunAt != nil {
				t.Errorf("expected nextRunAt nil when disabled, got %v", got.NextRunAt)
			}
		})
	}
}

func TestAutopilotStatusPopulatedRunReturns200(t *testing.T) {
	fixedNow := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	started := fixedNow.Add(-15 * time.Minute)
	finished := fixedNow.Add(-14 * time.Minute)
	runID := uuid.New()
	draftID := uuid.New()
	assetID := uuid.New()

	latest := domain.AutopilotRun{
		ID:                runID,
		RunDate:           "2026-12-18",
		Trigger:           domain.AutopilotTriggerSchedule,
		Status:            domain.AutopilotRunCompleted,
		DraftIDs:          []uuid.UUID{draftID},
		MediaAssetIDs:     []uuid.UUID{assetID},
		SelectedMediaKind: "video",
		Summary:           "Taeglicher Beitrag erstellt",
		TriggeredBy:       "autopilot",
		StartedAt:         started,
		FinishedAt:        &finished,
	}

	ap := newAutopilotServiceForTest(
		autopilot.Config{
			Enabled:            true,
			DailyTime:          "09:00",
			Timezone:           "Europe/Berlin",
			LookbackDays:       30,
			MaxPostsPerDay:     2,
			TargetPlatforms:    []string{"bluesky"},
			PreferredMediaKind: "video",
			IncludeAudio:       true,
		},
		&stubAutopilotRunStore{
			latest: &latest,
			runs:   []domain.AutopilotRun{latest},
		},
		fixedNow,
	)
	s := newTestInsightsServer(nil, nil, ap, &memAuditInserter{})

	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithRole(http.MethodGet, "/api/autopilot/status", nil, domain.RoleReviewer))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/autopilot/status = %d %s, want 200", rec.Code, rec.Body.String())
	}

	var got domain.AutopilotStatus
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode status: %v", err)
	}
	if !got.Enabled || !got.IncludeAudio || got.PreferredMediaKind != "video" || got.MaxPostsPerDay != 2 {
		t.Fatalf("unexpected config fields: %+v", got)
	}
	if got.LastRun == nil {
		t.Fatalf("expected non-nil lastRun")
	}
	if got.LastRun.ID != runID || got.LastRun.Status != domain.AutopilotRunCompleted || got.LastRun.Trigger != domain.AutopilotTriggerSchedule {
		t.Errorf("unexpected lastRun: %+v", got.LastRun)
	}
	if got.LastRun.SelectedMediaKind != "video" || got.LastRun.Summary != "Taeglicher Beitrag erstellt" {
		t.Errorf("unexpected lastRun details: %+v", got.LastRun)
	}
	if len(got.LastRun.DraftIDs) != 1 || got.LastRun.DraftIDs[0] != draftID {
		t.Errorf("unexpected lastRun draftIds: %v", got.LastRun.DraftIDs)
	}
	if len(got.LastRun.MediaAssetIDs) != 1 || got.LastRun.MediaAssetIDs[0] != assetID {
		t.Errorf("unexpected lastRun mediaAssetIds: %v", got.LastRun.MediaAssetIDs)
	}
	if len(got.RecentRuns) != 1 || got.RecentRuns[0].ID != runID {
		t.Errorf("unexpected recentRuns: %+v", got.RecentRuns)
	}
	if got.NextRunAt == nil {
		t.Errorf("expected nextRunAt to be set")
	}
}

func TestAutopilotAuthAndRBAC(t *testing.T) {
	ap := &fakeAutopilotService{
		status: domain.AutopilotStatus{
			Enabled:    false,
			DailyTime:  "09:00",
			Timezone:   "Europe/Berlin",
			RecentRuns: []domain.AutopilotRun{},
		},
		run: domain.AutopilotRun{
			ID:        uuid.New(),
			RunDate:   "2026-12-18",
			Trigger:   domain.AutopilotTriggerManual,
			Status:    domain.AutopilotRunCompleted,
			StartedAt: time.Now().UTC(),
		},
		runs: []domain.AutopilotRun{},
	}
	s := newTestInsightsServer(nil, nil, ap, &memAuditInserter{})
	s.opts.DisableMediaRateLimit = true

	// Unauthenticated -> 401 on all autopilot endpoints.
	for _, tc := range []struct{ method, path, body string }{
		{http.MethodGet, "/api/autopilot/status", ""},
		{http.MethodPost, "/api/autopilot/run", `{}`},
		{http.MethodGet, "/api/autopilot/runs", ""},
	} {
		var body *strings.Reader
		if tc.body != "" {
			body = strings.NewReader(tc.body)
			rec := httptest.NewRecorder()
			s.mux.ServeHTTP(rec, reqWithRole(tc.method, tc.path, body, ""))
			if rec.Code != http.StatusUnauthorized {
				t.Errorf("unauth %s %s = %d %s, want 401", tc.method, tc.path, rec.Code, rec.Body.String())
			}
			continue
		}
		rec := httptest.NewRecorder()
		s.mux.ServeHTTP(rec, reqWithRole(tc.method, tc.path, nil, ""))
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("unauth %s %s = %d %s, want 401", tc.method, tc.path, rec.Code, rec.Body.String())
		}
	}

	// Reviewer can read status and runs, but cannot trigger a run (403).
	for _, path := range []string{"/api/autopilot/status", "/api/autopilot/runs"} {
		rec := httptest.NewRecorder()
		s.mux.ServeHTTP(rec, reqWithRole(http.MethodGet, path, nil, domain.RoleReviewer))
		if rec.Code != http.StatusOK {
			t.Errorf("reviewer GET %s = %d %s, want 200", path, rec.Code, rec.Body.String())
		}
	}
	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithRole(http.MethodPost, "/api/autopilot/run", strings.NewReader(`{}`), domain.RoleReviewer))
	if rec.Code != http.StatusForbidden {
		t.Errorf("reviewer POST /api/autopilot/run = %d %s, want 403", rec.Code, rec.Body.String())
	}

	// Editor and Admin can trigger POST /api/autopilot/run.
	for _, role := range []domain.Role{domain.RoleEditor, domain.RoleAdmin} {
		rec := httptest.NewRecorder()
		s.mux.ServeHTTP(rec, reqWithRole(http.MethodPost, "/api/autopilot/run", strings.NewReader(`{}`), role))
		if rec.Code != http.StatusOK {
			t.Errorf("%s POST /api/autopilot/run = %d %s, want 200", role, rec.Code, rec.Body.String())
		}
	}

	// Nil service -> 503 on all autopilot endpoints.
	sNil := newTestInsightsServer(nil, nil, nil, nil)
	for _, tc := range []struct{ method, path string }{
		{http.MethodGet, "/api/autopilot/status"},
		{http.MethodPost, "/api/autopilot/run"},
		{http.MethodGet, "/api/autopilot/runs"},
	} {
		rec := httptest.NewRecorder()
		sNil.mux.ServeHTTP(rec, reqWithRole(tc.method, tc.path, nil, domain.RoleAdmin))
		if rec.Code != http.StatusServiceUnavailable {
			t.Errorf("nil svc %s %s = %d %s, want 503", tc.method, tc.path, rec.Code, rec.Body.String())
		}
	}
}

func TestAutopilotErrorPropagationNoLeak(t *testing.T) {
	const secretErr = "postgres://app:super-secret-pw@db.internal:5432/zenitcast"
	fixedNow := time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC)

	t.Run("real_service_latest_run_db_error", func(t *testing.T) {
		ap := newAutopilotServiceForTest(
			autopilot.Config{Enabled: true},
			&stubAutopilotRunStore{latestErr: errors.New(secretErr)},
			fixedNow,
		)
		s := newTestInsightsServer(nil, nil, ap, &memAuditInserter{})

		rec := httptest.NewRecorder()
		s.mux.ServeHTTP(rec, reqWithRole(http.MethodGet, "/api/autopilot/status", nil, domain.RoleReviewer))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("GET /api/autopilot/status = %d %s, want 500", rec.Code, rec.Body.String())
		}
		if strings.Contains(rec.Body.String(), secretErr) || strings.Contains(rec.Body.String(), "super-secret-pw") {
			t.Fatalf("response leaked internal error details: %s", rec.Body.String())
		}
	})

	t.Run("real_service_list_runs_db_error", func(t *testing.T) {
		ap := newAutopilotServiceForTest(
			autopilot.Config{Enabled: true},
			&stubAutopilotRunStore{
				latestErr: store.ErrNotFound,
				listErr:   errors.New(secretErr),
			},
			fixedNow,
		)
		s := newTestInsightsServer(nil, nil, ap, &memAuditInserter{})

		for _, path := range []string{"/api/autopilot/status", "/api/autopilot/runs"} {
			rec := httptest.NewRecorder()
			s.mux.ServeHTTP(rec, reqWithRole(http.MethodGet, path, nil, domain.RoleReviewer))
			if rec.Code != http.StatusInternalServerError {
				t.Fatalf("GET %s = %d %s, want 500", path, rec.Code, rec.Body.String())
			}
			if strings.Contains(rec.Body.String(), secretErr) || strings.Contains(rec.Body.String(), "super-secret-pw") {
				t.Fatalf("GET %s leaked internal error details: %s", path, rec.Body.String())
			}
		}
	})

	t.Run("fake_service_unexpected_errors_and_no_audit", func(t *testing.T) {
		aud := &memAuditInserter{}
		ap := &fakeAutopilotService{err: errors.New(secretErr)}
		s := newTestInsightsServer(nil, nil, ap, aud)
		s.opts.DisableMediaRateLimit = true

		for _, tc := range []struct{ method, path, body string }{
			{http.MethodGet, "/api/autopilot/status", ""},
			{http.MethodPost, "/api/autopilot/run", `{}`},
			{http.MethodGet, "/api/autopilot/runs", ""},
		} {
			var rec = httptest.NewRecorder()
			if tc.body != "" {
				s.mux.ServeHTTP(rec, reqWithRole(tc.method, tc.path, strings.NewReader(tc.body), domain.RoleAdmin))
			} else {
				s.mux.ServeHTTP(rec, reqWithRole(tc.method, tc.path, nil, domain.RoleAdmin))
			}
			if rec.Code != http.StatusInternalServerError {
				t.Fatalf("%s %s = %d %s, want 500", tc.method, tc.path, rec.Code, rec.Body.String())
			}
			if strings.Contains(rec.Body.String(), secretErr) || strings.Contains(rec.Body.String(), "super-secret-pw") {
				t.Fatalf("%s %s leaked internal error details: %s", tc.method, tc.path, rec.Body.String())
			}
		}
		if len(aud.entries) != 0 {
			t.Fatalf("expected no audit entries on failed run, got %+v", aud.entries)
		}
	})

	t.Run("already_running_conflict", func(t *testing.T) {
		aud := &memAuditInserter{}
		ap := &fakeAutopilotService{err: autopilot.ErrAlreadyRunning}
		s := newTestInsightsServer(nil, nil, ap, aud)
		s.opts.DisableMediaRateLimit = true

		rec := httptest.NewRecorder()
		s.mux.ServeHTTP(rec, reqWithRole(http.MethodPost, "/api/autopilot/run", strings.NewReader(`{}`), domain.RoleEditor))
		if rec.Code != http.StatusConflict {
			t.Fatalf("POST /api/autopilot/run conflict = %d %s, want 409", rec.Code, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), `"already_running"`) {
			t.Fatalf("expected already_running code, got %s", rec.Body.String())
		}
		if len(aud.entries) != 0 {
			t.Fatalf("expected no audit entries on 409 conflict, got %+v", aud.entries)
		}
	})
}

func TestAutopilotRunValidationEdgeCases(t *testing.T) {
	ap := &fakeAutopilotService{
		run: domain.AutopilotRun{
			ID:        uuid.New(),
			RunDate:   "2026-12-18",
			Trigger:   domain.AutopilotTriggerManual,
			Status:    domain.AutopilotRunCompleted,
			StartedAt: time.Now().UTC(),
		},
	}
	s := newTestInsightsServer(nil, nil, ap, &memAuditInserter{})
	s.opts.DisableMediaRateLimit = true

	tooLongHint := strings.Repeat("a", maxTopicHintRunes+1)
	tooLongPlatform := strings.Repeat("p", maxPlatformParamLen+1)
	tooLongEventID := strings.Repeat("e", 129)

	invalidBodies := []struct {
		name string
		body string
	}{
		{name: "invalid_media_kind", body: `{"mediaKind":"carousel"}`},
		{name: "topic_hint_too_long", body: `{"topicHint":"` + tooLongHint + `"}`},
		{name: "topic_hint_control_char", body: `{"topicHint":"line1\nline2"}`},
		{name: "event_id_too_long", body: `{"eventId":"` + tooLongEventID + `"}`},
		{name: "event_id_control_char_newline", body: `{"eventId":"seasonal:ostern-2026\nnext"}`},
		{name: "event_id_control_char_tab", body: `{"eventId":"seasonal:\tostern-2026"}`},
		{name: "event_id_control_char_nul", body: `{"eventId":"seasonal:ostern-2026\u0000"}`},
		{name: "platform_empty", body: `{"platforms":["   "]}`},
		{name: "platform_too_long", body: `{"platforms":["` + tooLongPlatform + `"]}`},
		{name: "platform_control_char", body: `{"platforms":["blue\tskiy"]}`},
	}
	for _, tc := range invalidBodies {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			s.mux.ServeHTTP(rec, reqWithRole(http.MethodPost, "/api/autopilot/run", strings.NewReader(tc.body), domain.RoleEditor))
			if rec.Code != http.StatusUnprocessableEntity {
				t.Fatalf("body %s = %d %s, want 422", tc.body, rec.Code, rec.Body.String())
			}
		})
	}

	// Valid edge case: mediaKind "none" is accepted.
	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithRole(http.MethodPost, "/api/autopilot/run", strings.NewReader(`{"mediaKind":"NONE"}`), domain.RoleEditor))
	if rec.Code != http.StatusOK {
		t.Fatalf("mediaKind NONE = %d %s, want 200", rec.Code, rec.Body.String())
	}
	if ap.lastReq.MediaKind != "none" {
		t.Fatalf("forwarded mediaKind = %q, want %q", ap.lastReq.MediaKind, "none")
	}

	// Valid eventId is trimmed and forwarded to the autopilot service.
	t.Run("valid_event_id_forwarded", func(t *testing.T) {
		rec := httptest.NewRecorder()
		s.mux.ServeHTTP(rec, reqWithRole(http.MethodPost, "/api/autopilot/run", strings.NewReader(`{"eventId":"  seasonal:ostern-2026  "}`), domain.RoleEditor))
		if rec.Code != http.StatusOK {
			t.Fatalf("eventId request = %d %s, want 200", rec.Code, rec.Body.String())
		}
		if ap.lastReq.EventID != "seasonal:ostern-2026" {
			t.Fatalf("forwarded eventId = %q, want %q", ap.lastReq.EventID, "seasonal:ostern-2026")
		}
	})

	// Boundary: exactly 128-char eventId is accepted.
	t.Run("valid_event_id_max_len_128", func(t *testing.T) {
		maxEventID := strings.Repeat("e", 128)
		rec := httptest.NewRecorder()
		s.mux.ServeHTTP(rec, reqWithRole(http.MethodPost, "/api/autopilot/run", strings.NewReader(`{"eventId":"`+maxEventID+`"}`), domain.RoleEditor))
		if rec.Code != http.StatusOK {
			t.Fatalf("128-char eventId = %d %s, want 200", rec.Code, rec.Body.String())
		}
		if ap.lastReq.EventID != maxEventID {
			t.Fatalf("forwarded 128-char eventId mismatch: got len=%d", len(ap.lastReq.EventID))
		}
	})
}

func TestAutopilotRunRateLimit(t *testing.T) {
	fixedNow := time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC)
	ap := &fakeAutopilotService{
		run: domain.AutopilotRun{
			ID:        uuid.New(),
			RunDate:   "2026-12-18",
			Trigger:   domain.AutopilotTriggerManual,
			Status:    domain.AutopilotRunCompleted,
			StartedAt: fixedNow,
		},
	}
	s := newTestInsightsServer(nil, nil, ap, &memAuditInserter{})
	s.opts.Now = func() time.Time { return fixedNow }
	s.opts.DisableMediaRateLimit = false

	actor := "rate-limited-editor"
	do := func() *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/autopilot/run", strings.NewReader(`{}`))
		req = req.WithContext(auth.WithPrincipal(req.Context(), &auth.Principal{
			User: domain.User{ID: uuid.New(), Username: actor, Role: domain.RoleEditor},
		}))
		rec := httptest.NewRecorder()
		s.mux.ServeHTTP(rec, req)
		return rec
	}

	// Exhaust burst.
	for i := range int(autopilotBurst) {
		rec := do()
		if rec.Code != http.StatusOK {
			t.Fatalf("request %d/%d = %d %s, want 200", i+1, int(autopilotBurst), rec.Code, rec.Body.String())
		}
	}
	rec := do()
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("over-burst request = %d %s, want 429", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("Retry-After") == "" {
		t.Fatalf("expected Retry-After header on 429 response")
	}
	if !strings.Contains(rec.Body.String(), `"rate_limited"`) {
		t.Fatalf("expected rate_limited error code, got %s", rec.Body.String())
	}
}
