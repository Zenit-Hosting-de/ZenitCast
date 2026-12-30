package web

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/audit"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/autopilot"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/crypto"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store/storetest"
)

type fakeMediaStorageService struct {
	mu     sync.Mutex
	status domain.StorageStatus
	probe  domain.StorageProbeResult
	err    error
	probed int
}

func (f *fakeMediaStorageService) StorageStatus(context.Context) domain.StorageStatus {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.status
}

func (f *fakeMediaStorageService) TestStorage(context.Context) (domain.StorageProbeResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.probed++
	return f.probe, f.err
}

type fakeInsightsService struct {
	mu              sync.Mutex
	report          domain.PostInsightsReport
	overview        domain.InsightsOverview
	breakdown       domain.InsightsBreakdown
	recommendations domain.InsightsRecommendations
	exportData      []byte
	exportCT        string
	exportFilename  string
	err             error
	lastDays        int
	lastPlatform    string
	lastLimit       int
	lastFormat      string
}

func (f *fakeInsightsService) Report(_ context.Context, windowDays int, platform string, topLimit int) (domain.PostInsightsReport, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lastDays = windowDays
	f.lastPlatform = platform
	f.lastLimit = topLimit
	return f.report, f.err
}

func (f *fakeInsightsService) Overview(_ context.Context, windowDays int, platform string) (domain.InsightsOverview, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lastDays = windowDays
	f.lastPlatform = platform
	return f.overview, f.err
}

func (f *fakeInsightsService) Breakdown(_ context.Context, windowDays int, platform string) (domain.InsightsBreakdown, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lastDays = windowDays
	f.lastPlatform = platform
	return f.breakdown, f.err
}

func (f *fakeInsightsService) Recommendations(_ context.Context, windowDays int, platform string) (domain.InsightsRecommendations, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lastDays = windowDays
	f.lastPlatform = platform
	return f.recommendations, f.err
}

func (f *fakeInsightsService) Export(_ context.Context, format string, windowDays int, platform string) ([]byte, string, string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lastFormat = format
	f.lastDays = windowDays
	f.lastPlatform = platform
	return f.exportData, f.exportCT, f.exportFilename, f.err
}

type fakeInsightsSyncer struct {
	mu     sync.Mutex
	result domain.InsightsSyncResult
	err    error
	calls  int
}

func (f *fakeInsightsSyncer) SyncNow(context.Context) (domain.InsightsSyncResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	return f.result, f.err
}

type fakeAutopilotService struct {
	mu          sync.Mutex
	status      domain.AutopilotStatus
	run         domain.AutopilotRun
	runs        []domain.AutopilotRun
	err         error
	lastReq     autopilot.RunRequest
	lastActor   string
	lastLimit   int
	statusCalls int
}

func (f *fakeAutopilotService) Status(context.Context) (domain.AutopilotStatus, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.statusCalls++
	return f.status, f.err
}

func (f *fakeAutopilotService) RunNow(_ context.Context, req autopilot.RunRequest, actor string) (domain.AutopilotRun, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lastReq = req
	f.lastActor = actor
	return f.run, f.err
}

func (f *fakeAutopilotService) ListRuns(_ context.Context, limit int) ([]domain.AutopilotRun, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lastLimit = limit
	return f.runs, f.err
}

type memAuditInserter struct {
	mu      sync.Mutex
	entries []*domain.AuditEntry
}

func (m *memAuditInserter) InsertAudit(_ context.Context, e *domain.AuditEntry) error {
	cp := *e
	m.mu.Lock()
	m.entries = append(m.entries, &cp)
	m.mu.Unlock()
	return nil
}

func newTestInsightsServer(storage MediaStorageService, insights InsightsService, ap AutopilotService, aud *memAuditInserter) *Server {
	var audLogger *audit.Logger
	if aud != nil {
		audLogger = audit.New(aud, slog.New(slog.NewTextHandler(io.Discard, nil)))
	}
	s := &Server{
		opts: Options{
			MediaStorage: storage,
			Insights:     insights,
			Autopilot:    ap,
			Audit:        audLogger,
			MaxBodyBytes: DefaultMaxBodyBytes,
			Now:          time.Now,
		},
		log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		mux: http.NewServeMux(),
	}
	s.routes()
	return s
}

func TestStorageInsightsAutopilotUnavailable503(t *testing.T) {
	s := newTestInsightsServer(nil, nil, nil, nil)
	for _, tc := range []struct{ method, path, body string }{
		{"GET", "/api/media/storage/status", ""},
		{"POST", "/api/media/storage/test", ""},
		{"PUT", "/api/media/storage/credentials", `{"accessKeyId":"AKIA","secretAccessKey":"SECRET"}`},
		{"DELETE", "/api/media/storage/credentials", ""},
		{"GET", "/api/insights/posts", ""},
		{"GET", "/api/insights/overview", ""},
		{"GET", "/api/insights/breakdown", ""},
		{"GET", "/api/insights/recommendations", ""},
		{"GET", "/api/insights/export", ""},
		{"POST", "/api/insights/sync", ""},
		{"GET", "/api/autopilot/status", ""},
		{"POST", "/api/autopilot/run", `{}`},
		{"GET", "/api/autopilot/runs", ""},
	} {
		var body io.Reader
		if tc.body != "" {
			body = strings.NewReader(tc.body)
		}
		rec := httptest.NewRecorder()
		s.mux.ServeHTTP(rec, reqWithRole(tc.method, tc.path, body, domain.RoleAdmin))
		if rec.Code != http.StatusServiceUnavailable {
			t.Errorf("%s %s = %d %s, want 503", tc.method, tc.path, rec.Code, rec.Body.String())
		}
	}
}

func TestStorageInsightsAutopilotRBAC(t *testing.T) {
	storage := &fakeMediaStorageService{
		status: domain.StorageStatus{Backend: "hybrid", Configured: true, RetentionDays: 60},
		probe:  domain.StorageProbeResult{OK: true, Backend: "hybrid", LatencyMS: 12, Message: "OK"},
	}
	insights := &fakeInsightsService{
		report:          domain.PostInsightsReport{WindowDays: 60, TopPosts: []domain.TopPost{}},
		overview:        domain.InsightsOverview{WindowDays: 60, Timezone: "Europe/Berlin", Granularity: "day", Series: []domain.TrendSeriesPoint{}},
		breakdown:       domain.InsightsBreakdown{WindowDays: 60, Timezone: "Europe/Berlin", ByFormat: []domain.FormatPerformance{}, ByPillar: []domain.PillarPerformance{}, Heatmap: []domain.HeatmapSlot{}},
		recommendations: domain.InsightsRecommendations{WindowDays: 60, MinRecommendedSample: 5, Items: []domain.RecommendationItem{}, TopPosts: []domain.TopPost{}, FlopPosts: []domain.TopPost{}, Anomalies: []domain.PostAnomaly{}},
		exportData:      []byte("\xef\xbb\xbfpublication_id\n"),
		exportCT:        "text/csv; charset=utf-8",
		exportFilename:  "insights-60d.csv",
	}
	ap := &fakeAutopilotService{
		status: domain.AutopilotStatus{Enabled: true, DailyTime: "09:00", Timezone: "Europe/Berlin"},
		run:    domain.AutopilotRun{ID: uuid.New(), Status: domain.AutopilotRunCompleted, Trigger: domain.AutopilotTriggerManual},
		runs:   []domain.AutopilotRun{},
	}
	syncer := &fakeInsightsSyncer{
		result: domain.InsightsSyncResult{Checked: 3, Stored: 2, Skipped: 1, SyncedAt: time.Now().UTC()},
	}
	s := newTestInsightsServer(storage, insights, ap, &memAuditInserter{})
	s.opts.InsightsSyncer = syncer

	// Unauthenticated -> 401 for all 13 storage, insights and autopilot endpoints.
	for _, tc := range []struct{ method, path string }{
		{"GET", "/api/media/storage/status"},
		{"POST", "/api/media/storage/test"},
		{"PUT", "/api/media/storage/credentials"},
		{"DELETE", "/api/media/storage/credentials"},
		{"GET", "/api/insights/posts"},
		{"GET", "/api/insights/overview"},
		{"GET", "/api/insights/breakdown"},
		{"GET", "/api/insights/recommendations"},
		{"GET", "/api/insights/export"},
		{"POST", "/api/insights/sync"},
		{"GET", "/api/autopilot/status"},
		{"POST", "/api/autopilot/run"},
		{"GET", "/api/autopilot/runs"},
	} {
		rec := httptest.NewRecorder()
		s.mux.ServeHTTP(rec, reqWithRole(tc.method, tc.path, nil, ""))
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("unauth %s %s = %d, want 401", tc.method, tc.path, rec.Code)
		}
	}

	// REVIEWER can read status, insights, autopilot status & runs.
	for _, path := range []string{
		"/api/media/storage/status",
		"/api/insights/posts",
		"/api/insights/overview",
		"/api/insights/breakdown",
		"/api/insights/recommendations",
		"/api/insights/export",
		"/api/autopilot/status",
		"/api/autopilot/runs",
	} {
		rec := httptest.NewRecorder()
		s.mux.ServeHTTP(rec, reqWithRole("GET", path, nil, domain.RoleReviewer))
		if rec.Code != http.StatusOK {
			t.Errorf("reviewer GET %s = %d %s, want 200", path, rec.Code, rec.Body.String())
		}
	}

	// REVIEWER gets 403 on insights sync, autopilot run and admin storage endpoints.
	for _, tc := range []struct{ method, path, body string }{
		{"POST", "/api/insights/sync", ""},
		{"POST", "/api/autopilot/run", `{}`},
		{"POST", "/api/media/storage/test", ""},
		{"PUT", "/api/media/storage/credentials", `{"accessKeyId":"AK","secretAccessKey":"SK"}`},
		{"DELETE", "/api/media/storage/credentials", ""},
	} {
		var body io.Reader
		if tc.body != "" {
			body = strings.NewReader(tc.body)
		}
		rec := httptest.NewRecorder()
		s.mux.ServeHTTP(rec, reqWithRole(tc.method, tc.path, body, domain.RoleReviewer))
		if rec.Code != http.StatusForbidden {
			t.Errorf("reviewer %s %s = %d, want 403", tc.method, tc.path, rec.Code)
		}
	}

	// EDITOR can trigger insights sync and run autopilot, but gets 403 on admin storage endpoints.
	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithRole("POST", "/api/insights/sync", nil, domain.RoleEditor))
	if rec.Code != http.StatusOK {
		t.Fatalf("editor POST /api/insights/sync = %d %s, want 200", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithRole("POST", "/api/autopilot/run", strings.NewReader(`{}`), domain.RoleEditor))
	if rec.Code != http.StatusOK {
		t.Fatalf("editor POST /api/autopilot/run = %d %s, want 200", rec.Code, rec.Body.String())
	}
	for _, tc := range []struct{ method, path, body string }{
		{"POST", "/api/media/storage/test", ""},
		{"PUT", "/api/media/storage/credentials", `{"accessKeyId":"AK","secretAccessKey":"SK"}`},
		{"DELETE", "/api/media/storage/credentials", ""},
	} {
		var body io.Reader
		if tc.body != "" {
			body = strings.NewReader(tc.body)
		}
		r := httptest.NewRecorder()
		s.mux.ServeHTTP(r, reqWithRole(tc.method, tc.path, body, domain.RoleEditor))
		if r.Code != http.StatusForbidden {
			t.Errorf("editor %s %s = %d, want 403", tc.method, tc.path, r.Code)
		}
	}

	// ADMIN can trigger insights sync and test storage.
	rec = httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithRole("POST", "/api/insights/sync", nil, domain.RoleAdmin))
	if rec.Code != http.StatusOK {
		t.Fatalf("admin POST /api/insights/sync = %d %s, want 200", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithRole("POST", "/api/media/storage/test", nil, domain.RoleAdmin))
	if rec.Code != http.StatusOK {
		t.Fatalf("admin POST /api/media/storage/test = %d %s, want 200", rec.Code, rec.Body.String())
	}
}

func TestMediaStorageStatusAndTestAudit(t *testing.T) {
	aud := &memAuditInserter{}
	storage := &fakeMediaStorageService{
		status: domain.StorageStatus{
			Backend:       "hybrid",
			Configured:    true,
			Bucket:        "zenitcast-media",
			Endpoint:      "https://s3.example.org",
			Region:        "eu-central-1",
			Prefix:        "media",
			RetentionDays: 60,
			LocalMirror:   true,
			Healthy:       true,
			Message:       "Verbunden",
		},
		probe: domain.StorageProbeResult{
			OK:        true,
			Backend:   "hybrid",
			LatencyMS: 24,
			Message:   "Speichertest erfolgreich",
		},
	}
	s := newTestInsightsServer(storage, nil, nil, aud)

	// GET /api/media/storage/status must match the literal route, not /api/media/{id}.
	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithRole("GET", "/api/media/storage/status", nil, domain.RoleEditor))
	if rec.Code != http.StatusOK {
		t.Fatalf("storage status = %d %s, want 200", rec.Code, rec.Body.String())
	}
	var gotStatus domain.StorageStatus
	if err := json.Unmarshal(rec.Body.Bytes(), &gotStatus); err != nil {
		t.Fatalf("decode status: %v", err)
	}
	if gotStatus.Backend != "hybrid" || gotStatus.RetentionDays != 60 || !gotStatus.Configured {
		t.Fatalf("unexpected status: %+v", gotStatus)
	}

	// POST /api/media/storage/test returns probe result and writes audit entry.
	rec = httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithRole("POST", "/api/media/storage/test", nil, domain.RoleAdmin))
	if rec.Code != http.StatusOK {
		t.Fatalf("storage test = %d %s, want 200", rec.Code, rec.Body.String())
	}
	var gotProbe domain.StorageProbeResult
	if err := json.Unmarshal(rec.Body.Bytes(), &gotProbe); err != nil {
		t.Fatalf("decode probe: %v", err)
	}
	if !gotProbe.OK || gotProbe.Backend != "hybrid" || gotProbe.LatencyMS != 24 {
		t.Fatalf("unexpected probe: %+v", gotProbe)
	}
	if len(aud.entries) != 1 || aud.entries[0].Action != auditActionMediaStorageTest {
		t.Fatalf("expected audit action %q, got %+v", auditActionMediaStorageTest, aud.entries)
	}
}

func TestMediaStorageCredentialsValidation(t *testing.T) {
	storage := &fakeMediaStorageService{}
	aud := &memAuditInserter{}
	s := newTestInsightsServer(storage, nil, nil, aud)
	kr, err := crypto.NewKeyring(make([]byte, 32), nil)
	if err != nil {
		t.Fatal(err)
	}
	s.vault = NewVault(nil, kr)

	badBodies := []struct {
		name string
		body string
	}{
		{"empty_access_key", `{"accessKeyId":"","secretAccessKey":"SUPERSECRETVALUE"}`},
		{"whitespace_access_key", `{"accessKeyId":"   ","secretAccessKey":"SUPERSECRETVALUE"}`},
		{"empty_secret_key", `{"accessKeyId":"AKIAEXAMPLEKEY","secretAccessKey":""}`},
		{"control_char_access_key", `{"accessKeyId":"AKIA\nBAD","secretAccessKey":"SUPERSECRETVALUE"}`},
		{"control_char_secret_key", `{"accessKeyId":"AKIAEXAMPLEKEY","secretAccessKey":"SEC\r\nRET"}`},
		{"control_char_session_token", `{"accessKeyId":"AKIAEXAMPLEKEY","secretAccessKey":"SUPERSECRETVALUE","sessionToken":"TOK\u0000BAD"}`},
		{"oversize_access_key", `{"accessKeyId":"` + strings.Repeat("A", maxS3AccessKeyLen+1) + `","secretAccessKey":"SUPERSECRETVALUE"}`},
		{"oversize_secret_key", `{"accessKeyId":"AKIAEXAMPLEKEY","secretAccessKey":"` + strings.Repeat("S", maxS3SecretKeyLen+1) + `"}`},
		{"oversize_session_token", `{"accessKeyId":"AKIAEXAMPLEKEY","secretAccessKey":"SUPERSECRETVALUE","sessionToken":"` + strings.Repeat("T", maxS3SessionTokenLen+1) + `"}`},
		{"unknown_field", `{"accessKeyId":"AKIAEXAMPLEKEY","secretAccessKey":"SUPERSECRETVALUE","extra":"nope"}`},
	}
	for _, tc := range badBodies {
		rec := httptest.NewRecorder()
		s.mux.ServeHTTP(rec, reqWithRole("PUT", "/api/media/storage/credentials", strings.NewReader(tc.body), domain.RoleAdmin))
		if rec.Code != http.StatusUnprocessableEntity && rec.Code != http.StatusBadRequest {
			t.Errorf("%s: got %d %s, want 422/400", tc.name, rec.Code, rec.Body.String())
		}
		if strings.Contains(rec.Body.String(), "SUPERSECRETVALUE") || strings.Contains(rec.Body.String(), "AKIAEXAMPLEKEY") {
			t.Errorf("%s: secret echoed in response: %s", tc.name, rec.Body.String())
		}
	}
	if len(aud.entries) != 0 {
		t.Fatalf("failed validation must not write audit entries, got %+v", aud.entries)
	}
}

func TestMediaStorageCredentialsWriteOnlyAndAudit(t *testing.T) {
	ctx := context.Background()
	st := storetest.New(t)
	key, err := crypto.RandomBytes(32)
	if err != nil {
		t.Fatal(err)
	}
	kr, err := crypto.NewKeyring(key, nil)
	if err != nil {
		t.Fatal(err)
	}
	aud := &memAuditInserter{}
	storage := &fakeMediaStorageService{status: domain.StorageStatus{Backend: "s3", Configured: true}}
	s := newTestInsightsServer(storage, nil, nil, aud)
	s.vault = NewVault(st, kr)

	const (
		ak  = "AKIA_TEST_KEY_ID_999"
		sk  = "SECRET_VALUE_MUST_NOT_LEAK_XYZ"
		tok = "SESSION_TOKEN_MUST_NOT_LEAK_123"
	)
	body := `{"accessKeyId":"` + ak + `","secretAccessKey":"` + sk + `","sessionToken":"` + tok + `"}`
	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithRole("PUT", "/api/media/storage/credentials", strings.NewReader(body), domain.RoleAdmin))
	if rec.Code != http.StatusNoContent {
		t.Fatalf("PUT credentials = %d %s, want 204", rec.Code, rec.Body.String())
	}
	if rec.Body.Len() != 0 {
		t.Fatalf("PUT credentials must return empty body, got %q", rec.Body.String())
	}

	got, err := s.vault.MediaStorageCredentials(ctx)
	if err != nil {
		t.Fatalf("MediaStorageCredentials: %v", err)
	}
	if got.AccessKeyID != ak || got.SecretAccessKey != sk || got.SessionToken != tok {
		t.Fatalf("stored credentials mismatch")
	}

	if len(aud.entries) != 1 || aud.entries[0].Action != auditActionMediaStorageCreds {
		t.Fatalf("expected 1 audit entry, got %+v", aud.entries)
	}
	details := string(aud.entries[0].Details)
	for _, secret := range []string{ak, sk, tok} {
		if strings.Contains(details, secret) {
			t.Fatalf("audit details leaked secret: %s", details)
		}
	}
	if !strings.Contains(details, `"set":true`) || !strings.Contains(details, `"hasSessionToken":true`) {
		t.Fatalf("unexpected audit details: %s", details)
	}

	rec = httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithRole("DELETE", "/api/media/storage/credentials", nil, domain.RoleAdmin))
	if rec.Code != http.StatusNoContent {
		t.Fatalf("DELETE credentials = %d %s, want 204", rec.Code, rec.Body.String())
	}
	has, err := s.vault.HasMediaStorageCredentials(ctx)
	if err != nil || has {
		t.Fatalf("HasMediaStorageCredentials after delete = (%v, %v), want (false, nil)", has, err)
	}
	if len(aud.entries) != 2 || !strings.Contains(string(aud.entries[1].Details), `"set":false`) {
		t.Fatalf("unexpected delete audit entry: %+v", aud.entries)
	}
}

func TestPostInsightsEndpoint(t *testing.T) {
	insights := &fakeInsightsService{
		report: domain.PostInsightsReport{
			WindowDays:      30,
			Platform:        "bluesky",
			TotalPosts:      5,
			TopPosts:        []domain.TopPost{},
			ByPlatform:      []domain.PlatformPerformance{},
			ByMediaKind:     []domain.MediaKindPerformance{},
			ByProvider:      []domain.ProviderPerformance{},
			TopHashtags:     []domain.HashtagPerformance{},
			BestTimes:       []domain.BestTimeSlot{},
			DailyTrend:      []domain.DailyTrendPoint{},
			Recommendations: []string{"Mehr Video nutzen."},
		},
	}
	s := newTestInsightsServer(nil, insights, nil, nil)

	// Defaults: days=60, limit=15, platform="".
	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithRole("GET", "/api/insights/posts", nil, domain.RoleReviewer))
	if rec.Code != http.StatusOK {
		t.Fatalf("default insights = %d %s, want 200", rec.Code, rec.Body.String())
	}
	assertInsightsHeaders(t, rec)
	if insights.lastDays != 60 || insights.lastLimit != 15 || insights.lastPlatform != "" {
		t.Fatalf("default params = (%d, %q, %d), want (60, \"\", 15)", insights.lastDays, insights.lastPlatform, insights.lastLimit)
	}

	// Custom params and upper-bound clamping.
	rec = httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithRole("GET", "/api/insights/posts?days=900&platform=%20Bluesky%20&limit=500", nil, domain.RoleEditor))
	if rec.Code != http.StatusOK {
		t.Fatalf("custom insights = %d %s, want 200", rec.Code, rec.Body.String())
	}
	if insights.lastDays != 365 || insights.lastPlatform != "bluesky" || insights.lastLimit != 100 {
		t.Fatalf("clamped params = (%d, %q, %d), want (365, \"bluesky\", 100)", insights.lastDays, insights.lastPlatform, insights.lastLimit)
	}

	// Valid platform characters (digits, underscore, hyphen).
	rec = httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithRole("GET", "/api/insights/posts?platform=meta_ig-1", nil, domain.RoleEditor))
	if rec.Code != http.StatusOK || insights.lastPlatform != "meta_ig-1" {
		t.Fatalf("valid platform meta_ig-1 = %d platform=%q, want 200/meta_ig-1", rec.Code, insights.lastPlatform)
	}

	// Invalid query params -> 422 (including platform allowlist).
	for _, query := range []string{
		"?days=0",
		"?days=-5",
		"?days=abc",
		"?limit=0",
		"?limit=-1",
		"?limit=xyz",
		"?platform=" + strings.Repeat("p", maxPlatformParamLen+1),
		"?platform=../evil",
		"?platform=foo%20bar",
		"?platform=foo;bar",
		"?platform=foo%3Bbar",
		"?platform=foo/bar",
		"?platform=meta.ig",
	} {
		r := httptest.NewRecorder()
		s.mux.ServeHTTP(r, reqWithRole("GET", "/api/insights/posts"+query, nil, domain.RoleReviewer))
		if r.Code != http.StatusUnprocessableEntity {
			t.Errorf("GET /api/insights/posts%s = %d %s, want 422", query, r.Code, r.Body.String())
		}
	}

	// Service error -> 500.
	insights.err = errors.New("boom")
	rec = httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithRole("GET", "/api/insights/posts", nil, domain.RoleReviewer))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("insights error = %d, want 500", rec.Code)
	}
}

func TestInsightsOverviewBreakdownRecommendationsExportEndpoints(t *testing.T) {
	insights := &fakeInsightsService{
		overview: domain.InsightsOverview{
			WindowDays:       30,
			Platform:         "meta",
			Timezone:         "Europe/Berlin",
			Granularity:      "day",
			SampleSize:       10,
			LowSampleWarning: false,
			Series:           []domain.TrendSeriesPoint{},
		},
		breakdown: domain.InsightsBreakdown{
			WindowDays: 30,
			Platform:   "meta",
			Timezone:   "Europe/Berlin",
			ByFormat:   []domain.FormatPerformance{},
			ByPillar:   []domain.PillarPerformance{},
			Heatmap:    []domain.HeatmapSlot{},
			PipelineHealth: domain.PipelineHealthStats{
				MediaCostHints: []domain.MediaCostSummary{},
			},
		},
		recommendations: domain.InsightsRecommendations{
			WindowDays:           30,
			Platform:             "meta",
			SampleSize:           10,
			MinRecommendedSample: 5,
			Items:                []domain.RecommendationItem{},
			TopPosts:             []domain.TopPost{},
			FlopPosts:            []domain.TopPost{},
			Anomalies:            []domain.PostAnomaly{},
		},
		exportData: []byte("\xef\xbb\xbfpublication_id\n"),
		exportCT:   "text/csv; charset=utf-8",
	}
	s := newTestInsightsServer(nil, insights, nil, nil)

	// Overview happy path + query forwarding + security headers.
	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithRole("GET", "/api/insights/overview?days=30&platform=%20Meta%20", nil, domain.RoleReviewer))
	if rec.Code != http.StatusOK {
		t.Fatalf("overview = %d %s, want 200", rec.Code, rec.Body.String())
	}
	assertInsightsHeaders(t, rec)
	if insights.lastDays != 30 || insights.lastPlatform != "meta" {
		t.Fatalf("overview params = (%d, %q), want (30, meta)", insights.lastDays, insights.lastPlatform)
	}

	// Breakdown happy path + security headers.
	rec = httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithRole("GET", "/api/insights/breakdown?days=90", nil, domain.RoleEditor))
	if rec.Code != http.StatusOK || insights.lastDays != 90 || insights.lastPlatform != "" {
		t.Fatalf("breakdown = %d days=%d platform=%q", rec.Code, insights.lastDays, insights.lastPlatform)
	}
	assertInsightsHeaders(t, rec)

	// Recommendations happy path + security headers.
	rec = httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithRole("GET", "/api/insights/recommendations?days=14&platform=discord", nil, domain.RoleAdmin))
	if rec.Code != http.StatusOK || insights.lastDays != 14 || insights.lastPlatform != "discord" {
		t.Fatalf("recommendations = %d days=%d platform=%q", rec.Code, insights.lastDays, insights.lastPlatform)
	}
	assertInsightsHeaders(t, rec)

	// Export CSV default + strict Content-Type (ignores untrusted service contentType) + security headers.
	insights.exportCT = "text/html; charset=utf-8"
	rec = httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithRole("GET", "/api/insights/export?days=30&format=csv", nil, domain.RoleReviewer))
	if rec.Code != http.StatusOK {
		t.Fatalf("export csv = %d %s, want 200", rec.Code, rec.Body.String())
	}
	assertInsightsHeaders(t, rec)
	if insights.lastFormat != "csv" || insights.lastDays != 30 {
		t.Fatalf("export params = (%q, %d), want (csv, 30)", insights.lastFormat, insights.lastDays)
	}
	if got := rec.Header().Get("Content-Disposition"); got != `attachment; filename="insights-30d.csv"` {
		t.Fatalf("Content-Disposition = %q, want attachment; filename=\"insights-30d.csv\"", got)
	}
	if got := rec.Header().Get("Content-Type"); got != "text/csv; charset=utf-8" {
		t.Fatalf("Content-Type = %q, want text/csv; charset=utf-8", got)
	}

	// Export JSON + strict Content-Type (ignores untrusted service contentType) + security headers.
	insights.exportData = []byte(`{"posts":[]}`)
	insights.exportCT = "text/html; charset=utf-8"
	rec = httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithRole("GET", "/api/insights/export?days=90&format=json&platform=meta", nil, domain.RoleReviewer))
	if rec.Code != http.StatusOK {
		t.Fatalf("export json = %d %s, want 200", rec.Code, rec.Body.String())
	}
	assertInsightsHeaders(t, rec)
	if got := rec.Header().Get("Content-Disposition"); got != `attachment; filename="insights-90d.json"` {
		t.Fatalf("Content-Disposition = %q, want attachment; filename=\"insights-90d.json\"", got)
	}
	if got := rec.Header().Get("Content-Type"); got != "application/json; charset=utf-8" {
		t.Fatalf("Content-Type = %q, want application/json; charset=utf-8", got)
	}

	// Validation errors -> 422 across new endpoints (including platform allowlist).
	for _, path := range []string{
		"/api/insights/overview?days=0",
		"/api/insights/overview?days=-1",
		"/api/insights/overview?days=abc",
		"/api/insights/overview?platform=" + strings.Repeat("a", maxPlatformParamLen+1),
		"/api/insights/overview?platform=bad%0aname",
		"/api/insights/overview?platform=../evil",
		"/api/insights/breakdown?days=0",
		"/api/insights/breakdown?platform=foo%20bar",
		"/api/insights/recommendations?platform=bad%0dname",
		"/api/insights/recommendations?platform=foo;bar",
		"/api/insights/recommendations?platform=foo%3Bbar",
		"/api/insights/export?format=xlsx",
		"/api/insights/export?format=xml",
		"/api/insights/export?days=0",
		"/api/insights/export?platform=../evil",
	} {
		r := httptest.NewRecorder()
		s.mux.ServeHTTP(r, reqWithRole("GET", path, nil, domain.RoleReviewer))
		if r.Code != http.StatusUnprocessableEntity {
			t.Errorf("GET %s = %d %s, want 422", path, r.Code, r.Body.String())
		}
	}

	// Service error -> 500.
	insights.err = errors.New("db down")
	for _, path := range []string{
		"/api/insights/overview",
		"/api/insights/breakdown",
		"/api/insights/recommendations",
		"/api/insights/export?format=csv",
	} {
		r := httptest.NewRecorder()
		s.mux.ServeHTTP(r, reqWithRole("GET", path, nil, domain.RoleReviewer))
		if r.Code != http.StatusInternalServerError {
			t.Errorf("error GET %s = %d, want 500", path, r.Code)
		}
	}
}

func TestAutopilotEndpoints(t *testing.T) {
	runID := uuid.New()
	now := time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC)
	aud := &memAuditInserter{}
	ap := &fakeAutopilotService{
		status: domain.AutopilotStatus{
			Enabled:            true,
			DailyTime:          "09:00",
			Timezone:           "Europe/Berlin",
			LookbackDays:       60,
			MaxPostsPerDay:     1,
			TargetPlatforms:    []string{"bluesky"},
			PreferredMediaKind: "auto",
			NextRunAt:          &now,
			RecentRuns:         []domain.AutopilotRun{},
		},
		run: domain.AutopilotRun{
			ID:                runID,
			RunDate:           "2026-12-18",
			Trigger:           domain.AutopilotTriggerManual,
			Status:            domain.AutopilotRunCompleted,
			DraftIDs:          []uuid.UUID{uuid.New()},
			MediaAssetIDs:     []uuid.UUID{},
			SelectedMediaKind: "video",
			StartedAt:         now,
		},
		runs: nil, // verify nil normalized to []
	}
	s := newTestInsightsServer(nil, nil, ap, aud)

	// GET /api/autopilot/status
	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithRole("GET", "/api/autopilot/status", nil, domain.RoleReviewer))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"dailyTime":"09:00"`) {
		t.Fatalf("autopilot status = %d %s, want 200", rec.Code, rec.Body.String())
	}

	// GET /api/autopilot/runs defaults to limit=20 and returns empty JSON array (never null).
	rec = httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithRole("GET", "/api/autopilot/runs", nil, domain.RoleReviewer))
	if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != `{"items":[]}` {
		t.Fatalf("autopilot runs = %d %q, want 200 {\"items\":[]}", rec.Code, rec.Body.String())
	}
	if ap.lastLimit != 20 {
		t.Fatalf("default runs limit = %d, want 20", ap.lastLimit)
	}

	// GET /api/autopilot/runs clamps limit and rejects invalid values.
	rec = httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithRole("GET", "/api/autopilot/runs?limit=999", nil, domain.RoleReviewer))
	if rec.Code != http.StatusOK || ap.lastLimit != 200 {
		t.Fatalf("clamped runs = %d limit=%d, want 200/200", rec.Code, ap.lastLimit)
	}
	rec = httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithRole("GET", "/api/autopilot/runs?limit=0", nil, domain.RoleReviewer))
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("runs limit=0 = %d, want 422", rec.Code)
	}

	// POST /api/autopilot/run happy path returns {"run": ...} and audits.
	reqBody := `{"force":true,"platforms":[" Bluesky "],"mediaKind":"VIDEO","includeAudio":true,"topicHint":"  Release Notes  "}`
	rec = httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithRole("POST", "/api/autopilot/run", strings.NewReader(reqBody), domain.RoleEditor))
	if rec.Code != http.StatusOK {
		t.Fatalf("autopilot run = %d %s, want 200", rec.Code, rec.Body.String())
	}
	var runResp struct {
		Run domain.AutopilotRun `json:"run"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &runResp); err != nil {
		t.Fatalf("decode run: %v", err)
	}
	if runResp.Run.ID != runID || runResp.Run.SelectedMediaKind != "video" {
		t.Fatalf("unexpected run response: %+v", runResp.Run)
	}
	if !ap.lastReq.Force || ap.lastReq.MediaKind != "video" || ap.lastReq.TopicHint != "Release Notes" || len(ap.lastReq.Platforms) != 1 || ap.lastReq.Platforms[0] != "bluesky" {
		t.Fatalf("unexpected forwarded request: %+v", ap.lastReq)
	}
	if ap.lastReq.IncludeAudio == nil || !*ap.lastReq.IncludeAudio {
		t.Fatalf("includeAudio not forwarded: %+v", ap.lastReq)
	}
	if len(aud.entries) != 1 || aud.entries[0].Action != auditActionAutopilotRun {
		t.Fatalf("expected audit action %q, got %+v", auditActionAutopilotRun, aud.entries)
	}

	// Invalid mediaKind rejected before calling service.
	rec = httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithRole("POST", "/api/autopilot/run", strings.NewReader(`{"mediaKind":"pdf"}`), domain.RoleAdmin))
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("invalid mediaKind = %d %s, want 422", rec.Code, rec.Body.String())
	}

	// ErrAlreadyRunning -> 409 Conflict.
	ap.err = autopilot.ErrAlreadyRunning
	rec = httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithRole("POST", "/api/autopilot/run", strings.NewReader(`{}`), domain.RoleAdmin))
	if rec.Code != http.StatusConflict {
		t.Fatalf("already running = %d %s, want 409", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"already_running"`) {
		t.Fatalf("expected already_running code, got %s", rec.Body.String())
	}
}

func TestStorageProbeAndAutopilotRateLimiting(t *testing.T) {
	storage := &fakeMediaStorageService{
		probe: domain.StorageProbeResult{OK: true, Backend: "s3", LatencyMS: 10},
	}
	ap := &fakeAutopilotService{
		run: domain.AutopilotRun{ID: uuid.New(), Status: domain.AutopilotRunCompleted},
	}
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	s := newTestInsightsServer(storage, nil, ap, nil)
	s.opts.Now = func() time.Time { return now }

	// Storage probe burst = 3.
	for i := 0; i < storageProbeBurst; i++ {
		rec := httptest.NewRecorder()
		s.mux.ServeHTTP(rec, reqWithRole("POST", "/api/media/storage/test", nil, domain.RoleAdmin))
		if rec.Code != http.StatusOK {
			t.Fatalf("storage test %d = %d, want 200", i, rec.Code)
		}
	}
	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithRole("POST", "/api/media/storage/test", nil, domain.RoleAdmin))
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("storage test burst+1 = %d, want 429", rec.Code)
	}
	if rec.Header().Get("Retry-After") == "" {
		t.Fatalf("missing Retry-After header on storage test 429")
	}

	// Autopilot run burst = 2.
	for i := 0; i < autopilotBurst; i++ {
		r := httptest.NewRecorder()
		s.mux.ServeHTTP(r, reqWithRole("POST", "/api/autopilot/run", strings.NewReader(`{}`), domain.RoleEditor))
		if r.Code != http.StatusOK {
			t.Fatalf("autopilot run %d = %d, want 200", i, r.Code)
		}
	}
	rec = httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithRole("POST", "/api/autopilot/run", strings.NewReader(`{}`), domain.RoleEditor))
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("autopilot run burst+1 = %d, want 429", rec.Code)
	}
	if rec.Header().Get("Retry-After") == "" {
		t.Fatalf("missing Retry-After header on autopilot run 429")
	}

	// Different actor still allowed.
	rec = httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithRole("POST", "/api/autopilot/run", strings.NewReader(`{}`), domain.RoleAdmin))
	if rec.Code != http.StatusOK {
		t.Fatalf("other actor autopilot run = %d, want 200", rec.Code)
	}

	// DisableMediaRateLimit bypasses both limiters.
	sNoLimit := newTestInsightsServer(storage, nil, ap, nil)
	sNoLimit.opts.DisableMediaRateLimit = true
	for i := 0; i < storageProbeBurst+3; i++ {
		bypass := httptest.NewRecorder()
		sNoLimit.mux.ServeHTTP(bypass, reqWithRole("POST", "/api/media/storage/test", nil, domain.RoleAdmin))
		if bypass.Code != http.StatusOK {
			t.Fatalf("disabled limit storage test %d = %d, want 200", i, bypass.Code)
		}
	}
	for i := 0; i < autopilotBurst+3; i++ {
		bypass := httptest.NewRecorder()
		sNoLimit.mux.ServeHTTP(bypass, reqWithRole("POST", "/api/autopilot/run", strings.NewReader(`{}`), domain.RoleEditor))
		if bypass.Code != http.StatusOK {
			t.Fatalf("disabled limit autopilot run %d = %d, want 200", i, bypass.Code)
		}
	}
}

func assertInsightsHeaders(t *testing.T, rec *httptest.ResponseRecorder) {
	t.Helper()
	if got := rec.Header().Get("Cache-Control"); got != "private, no-store" {
		t.Errorf("Cache-Control = %q, want %q", got, "private, no-store")
	}
	if got := rec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
		t.Errorf("X-Content-Type-Options = %q, want %q", got, "nosniff")
	}
}

func TestInsightsSyncEndpoint(t *testing.T) {
	syncedAt := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)

	// 1. Nil syncer -> 503 unavailable.
	sNil := newTestInsightsServer(nil, nil, nil, nil)
	rec := httptest.NewRecorder()
	sNil.mux.ServeHTTP(rec, reqWithRole("POST", "/api/insights/sync", nil, domain.RoleEditor))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("nil syncer = %d %s, want 503", rec.Code, rec.Body.String())
	}

	// 2. RBAC, response payload, headers, audit log, cooldown Retry-After, and error handling.
	aud := &memAuditInserter{}
	syncer := &fakeInsightsSyncer{
		result: domain.InsightsSyncResult{
			Checked:    12,
			Stored:     9,
			Skipped:    2,
			Errors:     1,
			DurationMS: 420,
			SyncedAt:   syncedAt,
		},
	}
	now := syncedAt
	s := newTestInsightsServer(nil, nil, nil, aud)
	s.opts.InsightsSyncer = syncer
	s.opts.Now = func() time.Time { return now }

	// Unauthenticated -> 401.
	rec = httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithRole("POST", "/api/insights/sync", nil, ""))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauth sync = %d, want 401", rec.Code)
	}

	// Reviewer -> 403.
	rec = httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithRole("POST", "/api/insights/sync", nil, domain.RoleReviewer))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("reviewer sync = %d, want 403", rec.Code)
	}

	// Editor -> 200 OK with headers and audit log.
	rec = httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithRole("POST", "/api/insights/sync", nil, domain.RoleEditor))
	if rec.Code != http.StatusOK {
		t.Fatalf("editor sync = %d %s, want 200", rec.Code, rec.Body.String())
	}
	assertInsightsHeaders(t, rec)
	if got := rec.Header().Get("Retry-After"); got != "" {
		t.Fatalf("unexpected Retry-After without cooldown: %q", got)
	}
	var gotRes domain.InsightsSyncResult
	if err := json.Unmarshal(rec.Body.Bytes(), &gotRes); err != nil {
		t.Fatalf("decode sync result: %v", err)
	}
	if gotRes.Checked != 12 || gotRes.Stored != 9 || gotRes.Skipped != 2 || gotRes.Errors != 1 || gotRes.DurationMS != 420 {
		t.Fatalf("unexpected sync result: %+v", gotRes)
	}
	if len(aud.entries) != 1 || aud.entries[0].Action != auditActionInsightsSync || aud.entries[0].Actor != "editor" {
		t.Fatalf("unexpected audit entries: %+v", aud.entries)
	}

	// Cooldown response -> 200 OK + Retry-After header.
	syncer.result = domain.InsightsSyncResult{
		CooldownSeconds: 23,
		SyncedAt:        syncedAt,
	}
	rec = httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithRole("POST", "/api/insights/sync", nil, domain.RoleAdmin))
	if rec.Code != http.StatusOK {
		t.Fatalf("admin cooldown sync = %d %s, want 200", rec.Code, rec.Body.String())
	}
	assertInsightsHeaders(t, rec)
	if got := rec.Header().Get("Retry-After"); got != "23" {
		t.Fatalf("cooldown Retry-After = %q, want 23", got)
	}
	var cooldownRes domain.InsightsSyncResult
	if err := json.Unmarshal(rec.Body.Bytes(), &cooldownRes); err != nil {
		t.Fatalf("decode cooldown result: %v", err)
	}
	if cooldownRes.CooldownSeconds != 23 {
		t.Fatalf("cooldownSeconds = %d, want 23", cooldownRes.CooldownSeconds)
	}

	// Error response -> 500 via s.fail (and no new audit entry).
	prevAuditCount := len(aud.entries)
	syncer.err = errors.New("sync failed")
	rec = httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithRole("POST", "/api/insights/sync", nil, domain.RoleAdmin))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("sync error = %d %s, want 500", rec.Code, rec.Body.String())
	}
	if len(aud.entries) != prevAuditCount {
		t.Fatalf("failed sync must not write audit entry, got %d entries", len(aud.entries))
	}

	// 3. Per-actor rate limiting (burst = insightsSyncBurst = 2 -> 3rd returns 429 + Retry-After).
	syncer.err = nil
	syncer.result = domain.InsightsSyncResult{Checked: 1, Stored: 1, SyncedAt: syncedAt}
	sRL := newTestInsightsServer(nil, nil, nil, nil)
	sRL.opts.InsightsSyncer = syncer
	sRL.opts.Now = func() time.Time { return now }

	for i := 0; i < insightsSyncBurst; i++ {
		r := httptest.NewRecorder()
		sRL.mux.ServeHTTP(r, reqWithRole("POST", "/api/insights/sync", nil, domain.RoleEditor))
		if r.Code != http.StatusOK {
			t.Fatalf("insights sync %d = %d, want 200", i, r.Code)
		}
	}
	rec = httptest.NewRecorder()
	sRL.mux.ServeHTTP(rec, reqWithRole("POST", "/api/insights/sync", nil, domain.RoleEditor))
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("insights sync burst+1 = %d, want 429", rec.Code)
	}
	if rec.Header().Get("Retry-After") == "" {
		t.Fatalf("missing Retry-After header on insights sync 429")
	}

	// Different actor still allowed.
	rec = httptest.NewRecorder()
	sRL.mux.ServeHTTP(rec, reqWithRole("POST", "/api/insights/sync", nil, domain.RoleAdmin))
	if rec.Code != http.StatusOK {
		t.Fatalf("other actor insights sync = %d, want 200", rec.Code)
	}

	// 4. Verify POST /api/insights/sync is NOT CSRF-exempt.
	csrfChecked := false
	csrfHandler := csrfExempt(
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			csrfChecked = true
			w.WriteHeader(http.StatusOK)
		}),
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusAccepted)
		}),
	)
	rec = httptest.NewRecorder()
	csrfHandler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/insights/sync", nil))
	if !csrfChecked || rec.Code != http.StatusOK {
		t.Fatalf("POST /api/insights/sync must NOT be CSRF-exempt (checked=%v, code=%d)", csrfChecked, rec.Code)
	}
}

func TestInsightsExportRateLimiting(t *testing.T) {
	insights := &fakeInsightsService{
		exportData: []byte("publication_id\n"),
	}
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	s := newTestInsightsServer(nil, insights, nil, nil)
	s.opts.Now = func() time.Time { return now }

	for i := 0; i < insightsExportBurst; i++ {
		rec := httptest.NewRecorder()
		s.mux.ServeHTTP(rec, reqWithRole("GET", "/api/insights/export?format=csv", nil, domain.RoleReviewer))
		if rec.Code != http.StatusOK {
			t.Fatalf("insights export %d = %d, want 200", i, rec.Code)
		}
	}
	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithRole("GET", "/api/insights/export?format=csv", nil, domain.RoleReviewer))
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("insights export burst+1 = %d, want 429", rec.Code)
	}
	if rec.Header().Get("Retry-After") == "" {
		t.Fatalf("missing Retry-After header on insights export 429")
	}

	// Different actor still allowed.
	rec = httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithRole("GET", "/api/insights/export?format=csv", nil, domain.RoleEditor))
	if rec.Code != http.StatusOK {
		t.Fatalf("other actor insights export = %d, want 200", rec.Code)
	}
}

func TestSPACSPAllowsMediaSelfBlob(t *testing.T) {
	csp := spaCSP(nil, "https://zc.example.org")
	if !strings.Contains(csp, "media-src 'self' blob:;") {
		t.Fatalf("spaCSP missing media-src 'self' blob:; got: %s", csp)
	}
}
