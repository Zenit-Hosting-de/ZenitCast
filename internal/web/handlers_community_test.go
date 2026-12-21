package web

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/audit"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/settings"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store"
)

type fakeCommunityService struct {
	mu sync.Mutex

	overview      domain.CommunityOverview
	vouchers      []domain.CommunityVoucher
	claims        []domain.CommunityVoucherClaim
	faqs          []domain.CommunityFAQ
	activity      []domain.CommunityInteractionLog
	applied       []string
	backendStatus domain.CommunityBackendStatus
	backendTest   domain.CommunityBackendTestResult
	backendSync   domain.CommunityBackendSyncResult

	err error

	lastActiveOnly bool
	lastVoucherID  uuid.UUID
	lastVoucher    domain.CommunityVoucher
	lastFAQ        domain.CommunityFAQ
	lastPlatform   string
	lastKind       string
	lastLimit      int
	lastDMUserID   string
	lastDMMessage  string
	lastChannelID  string
	lastMessageID  string
	lastEmojis     []string
}

func (f *fakeCommunityService) Overview(context.Context) (domain.CommunityOverview, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return domain.CommunityOverview{}, f.err
	}
	return f.overview, nil
}

func (f *fakeCommunityService) ListVouchers(_ context.Context, activeOnly bool) ([]domain.CommunityVoucher, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lastActiveOnly = activeOnly
	if f.err != nil {
		return nil, f.err
	}
	return f.vouchers, nil
}

func (f *fakeCommunityService) CreateVoucher(_ context.Context, v domain.CommunityVoucher) (domain.CommunityVoucher, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lastVoucher = v
	if f.err != nil {
		return domain.CommunityVoucher{}, f.err
	}
	if v.ID == uuid.Nil {
		v.ID = uuid.New()
	}
	f.vouchers = append(f.vouchers, v)
	return v, nil
}

func (f *fakeCommunityService) UpdateVoucher(_ context.Context, v domain.CommunityVoucher) (domain.CommunityVoucher, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lastVoucher = v
	if f.err != nil {
		return domain.CommunityVoucher{}, f.err
	}
	return v, nil
}

func (f *fakeCommunityService) DeleteVoucher(_ context.Context, id uuid.UUID) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lastVoucherID = id
	return f.err
}

func (f *fakeCommunityService) ListVoucherClaims(_ context.Context, voucherID uuid.UUID, limit int) ([]domain.CommunityVoucherClaim, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lastVoucherID = voucherID
	f.lastLimit = limit
	if f.err != nil {
		return nil, f.err
	}
	return f.claims, nil
}

func (f *fakeCommunityService) ListFAQs(_ context.Context, activeOnly bool) ([]domain.CommunityFAQ, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lastActiveOnly = activeOnly
	if f.err != nil {
		return nil, f.err
	}
	return f.faqs, nil
}

func (f *fakeCommunityService) CreateFAQ(_ context.Context, faq domain.CommunityFAQ) (domain.CommunityFAQ, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lastFAQ = faq
	if f.err != nil {
		return domain.CommunityFAQ{}, f.err
	}
	if faq.ID == uuid.Nil {
		faq.ID = uuid.New()
	}
	f.faqs = append(f.faqs, faq)
	return faq, nil
}

func (f *fakeCommunityService) UpdateFAQ(_ context.Context, faq domain.CommunityFAQ) (domain.CommunityFAQ, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lastFAQ = faq
	if f.err != nil {
		return domain.CommunityFAQ{}, f.err
	}
	return faq, nil
}

func (f *fakeCommunityService) DeleteFAQ(_ context.Context, id uuid.UUID) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lastVoucherID = id
	return f.err
}

func (f *fakeCommunityService) ListActivity(_ context.Context, platform, kind string, limit int) ([]domain.CommunityInteractionLog, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lastPlatform = platform
	f.lastKind = kind
	f.lastLimit = limit
	if f.err != nil {
		return nil, f.err
	}
	return f.activity, nil
}

func (f *fakeCommunityService) SendTestDM(_ context.Context, userID, message string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lastDMUserID = userID
	f.lastDMMessage = message
	return f.err
}

func (f *fakeCommunityService) SendTestReactions(_ context.Context, channelID, messageID string, emojis []string) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lastChannelID = channelID
	f.lastMessageID = messageID
	f.lastEmojis = emojis
	if f.err != nil {
		return nil, f.err
	}
	if f.applied != nil {
		return f.applied, nil
	}
	return emojis, nil
}

func (f *fakeCommunityService) BackendStatus(context.Context) (domain.CommunityBackendStatus, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return domain.CommunityBackendStatus{}, f.err
	}
	return f.backendStatus, nil
}

func (f *fakeCommunityService) TestBackendConnection(context.Context) (domain.CommunityBackendTestResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return domain.CommunityBackendTestResult{}, f.err
	}
	return f.backendTest, nil
}

func (f *fakeCommunityService) SyncBackendCampaigns(context.Context) (domain.CommunityBackendSyncResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return f.backendSync, f.err
	}
	return f.backendSync, nil
}

func newTestCommunityServer(svc CommunityService, aud *memAuditInserter, nowFn func() time.Time) *Server {
	var audLogger *audit.Logger
	if aud != nil {
		audLogger = audit.New(aud, slog.New(slog.NewTextHandler(io.Discard, nil)))
	}
	if nowFn == nil {
		nowFn = time.Now
	}
	s := &Server{
		opts: Options{
			Community:    svc,
			Audit:        audLogger,
			MaxBodyBytes: DefaultMaxBodyBytes,
			Now:          nowFn,
		},
		community: svc,
		log:       slog.New(slog.NewTextHandler(io.Discard, nil)),
		mux:       http.NewServeMux(),
	}
	s.routes()
	return s
}

func TestCommunityUnavailable503(t *testing.T) {
	s := newTestCommunityServer(nil, nil, nil)
	id := uuid.New().String()
	cases := []struct {
		method, path, body string
	}{
		{http.MethodGet, "/api/community/overview", ""},
		{http.MethodGet, "/api/community/vouchers", ""},
		{http.MethodPost, "/api/community/vouchers", `{"slug":"test","title":"Test","codeMode":"shared","sharedCode":"ABC"}`},
		{http.MethodPut, "/api/community/vouchers/" + id, `{"slug":"test","title":"Test","codeMode":"shared"}`},
		{http.MethodDelete, "/api/community/vouchers/" + id, ""},
		{http.MethodGet, "/api/community/vouchers/" + id + "/claims", ""},
		{http.MethodGet, "/api/community/faqs", ""},
		{http.MethodPost, "/api/community/faqs", `{"slug":"faq","question":"Frage?","answer":"Antwort."}`},
		{http.MethodPut, "/api/community/faqs/" + id, `{"slug":"faq","question":"Frage?","answer":"Antwort."}`},
		{http.MethodDelete, "/api/community/faqs/" + id, ""},
		{http.MethodGet, "/api/community/activity", ""},
		{http.MethodGet, "/api/community/settings", ""},
		{http.MethodPut, "/api/community/settings", `{"data":{},"version":1}`},
		{http.MethodPost, "/api/community/discord/dm-test", `{"userId":"123456789012345678","message":"Hallo"}`},
		{http.MethodPost, "/api/community/discord/react-test", `{"channelId":"123456789012345678","messageId":"234567890123456789","emojis":["🔥"]}`},
		{http.MethodGet, "/api/community/backend/status", ""},
		{http.MethodPut, "/api/community/backend/key", `{"apiKey":"test-key"}`},
		{http.MethodPost, "/api/community/backend/test", ""},
		{http.MethodPost, "/api/community/backend/sync", ""},
	}

	for _, tc := range cases {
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

func TestCommunityRBAC(t *testing.T) {
	svc := &fakeCommunityService{}
	s := newTestCommunityServer(svc, &memAuditInserter{}, nil)
	id := uuid.New().String()

	// Unauthenticated -> 401
	for _, path := range []string{"/api/community/overview", "/api/community/vouchers", "/api/community/faqs", "/api/community/activity", "/api/community/settings"} {
		rec := serveWithRole(s, http.MethodGet, path, "", false)
		assertErrorCode(t, rec, http.StatusUnauthorized, "unauthorized")
	}

	// REVIEWER can read overview, vouchers, faqs, activity
	for _, path := range []string{"/api/community/overview", "/api/community/vouchers", "/api/community/faqs", "/api/community/activity"} {
		rec := serveWithRole(s, http.MethodGet, path, domain.RoleReviewer, true)
		if rec.Code != http.StatusOK {
			t.Errorf("REVIEWER GET %s = %d %s, want 200", path, rec.Code, rec.Body.String())
		}
	}

	// REVIEWER must not write, delete, read claims, or run test actions -> 403
	for _, tc := range []struct{ method, path string }{
		{http.MethodPost, "/api/community/vouchers"},
		{http.MethodPut, "/api/community/vouchers/" + id},
		{http.MethodDelete, "/api/community/vouchers/" + id},
		{http.MethodGet, "/api/community/vouchers/" + id + "/claims"},
		{http.MethodPost, "/api/community/faqs"},
		{http.MethodPut, "/api/community/faqs/" + id},
		{http.MethodDelete, "/api/community/faqs/" + id},
		{http.MethodPut, "/api/community/settings"},
		{http.MethodPost, "/api/community/discord/dm-test"},
		{http.MethodPost, "/api/community/discord/react-test"},
	} {
		rec := serveWithRole(s, tc.method, tc.path, domain.RoleReviewer, true)
		assertErrorCode(t, rec, http.StatusForbidden, "forbidden")
	}

	// EDITOR must not delete vouchers/FAQs or update settings -> 403
	for _, tc := range []struct{ method, path string }{
		{http.MethodDelete, "/api/community/vouchers/" + id},
		{http.MethodDelete, "/api/community/faqs/" + id},
		{http.MethodPut, "/api/community/settings"},
	} {
		rec := serveWithRole(s, tc.method, tc.path, domain.RoleEditor, true)
		assertErrorCode(t, rec, http.StatusForbidden, "forbidden")
	}
}

func TestCommunityVoucherCRUDAndAuditRedaction(t *testing.T) {
	aud := &memAuditInserter{}
	svc := &fakeCommunityService{}
	s := newTestCommunityServer(svc, aud, nil)

	// Create shared voucher
	createBody := `{
		"slug": "welcome-10",
		"title": "Willkommensrabatt",
		"codeMode": "shared",
		"sharedCode": "SUPER-SECRET-CODE-123",
		"discountLabel": "10% Rabatt",
		"redeemUrl": "https://zenit-hosting.de/redeem",
		"maxClaims": 100,
		"perUserLimit": 1,
		"cooldownSeconds": 10,
		"active": true
	}`
	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithRole(http.MethodPost, "/api/community/vouchers", strings.NewReader(createBody), domain.RoleEditor))
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST voucher = %d %s, want 201", rec.Code, rec.Body.String())
	}
	var created domain.CommunityVoucher
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode created voucher: %v", err)
	}
	if created.ID == uuid.Nil || created.Slug != "welcome-10" {
		t.Fatalf("unexpected created voucher: %+v", created)
	}

	// Create unique_pool voucher
	poolBody := `{
		"slug": "pool-promo",
		"title": "Pool Rabatt",
		"codeMode": "unique_pool",
		"codePool": ["POOL-SECRET-A", "POOL-SECRET-B"],
		"active": true
	}`
	rec = httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithRole(http.MethodPost, "/api/community/vouchers", strings.NewReader(poolBody), domain.RoleEditor))
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST pool voucher = %d %s, want 201", rec.Code, rec.Body.String())
	}

	// List vouchers with activeOnly=true
	rec = httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithRole(http.MethodGet, "/api/community/vouchers?activeOnly=true", nil, domain.RoleReviewer))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET vouchers = %d %s, want 200", rec.Code, rec.Body.String())
	}
	if !svc.lastActiveOnly {
		t.Errorf("expected activeOnly=true forwarded to service")
	}

	// Invalid activeOnly -> 400
	rec = httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithRole(http.MethodGet, "/api/community/vouchers?activeOnly=maybe", nil, domain.RoleReviewer))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("GET vouchers bad activeOnly = %d %s, want 400", rec.Code, rec.Body.String())
	}

	// Update voucher
	updateBody := `{
		"slug": "welcome-10",
		"title": "Willkommensrabatt Neu",
		"codeMode": "shared",
		"sharedCode": "ANOTHER-SECRET-456",
		"active": false
	}`
	rec = httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithRole(http.MethodPut, "/api/community/vouchers/"+created.ID.String(), strings.NewReader(updateBody), domain.RoleEditor))
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT voucher = %d %s, want 200", rec.Code, rec.Body.String())
	}
	if svc.lastVoucher.ID != created.ID {
		t.Errorf("PUT voucher id = %s, want %s", svc.lastVoucher.ID, created.ID)
	}

	// Claims list
	svc.claims = []domain.CommunityVoucherClaim{{ID: uuid.New(), VoucherID: created.ID, VoucherSlug: "welcome-10", Platform: "discord", ExternalUserID: "123456789012345678", Username: "tester", DMSent: true}}
	rec = httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithRole(http.MethodGet, "/api/community/vouchers/"+created.ID.String()+"/claims?limit=25", nil, domain.RoleEditor))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET voucher claims = %d %s, want 200", rec.Code, rec.Body.String())
	}
	if svc.lastLimit != 25 || svc.lastVoucherID != created.ID {
		t.Errorf("claims args = (%s, %d), want (%s, 25)", svc.lastVoucherID, svc.lastLimit, created.ID)
	}

	// Delete voucher (ADMIN only)
	rec = httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithRole(http.MethodDelete, "/api/community/vouchers/"+created.ID.String(), nil, domain.RoleAdmin))
	if rec.Code != http.StatusNoContent {
		t.Fatalf("DELETE voucher = %d %s, want 204", rec.Code, rec.Body.String())
	}

	// Ensure NO raw voucher code or code pool leaked into audit entries
	aud.mu.Lock()
	defer aud.mu.Unlock()
	if len(aud.entries) != 4 {
		t.Fatalf("expected 4 audit entries (2 create, 1 update, 1 delete), got %d", len(aud.entries))
	}
	for _, entry := range aud.entries {
		details := string(entry.Details)
		for _, secret := range []string{"SUPER-SECRET-CODE-123", "POOL-SECRET-A", "POOL-SECRET-B", "ANOTHER-SECRET-456", "sharedCode", "codePool"} {
			if strings.Contains(details, secret) {
				t.Errorf("audit entry %s leaked %q in details: %s", entry.Action, secret, details)
			}
		}
	}
}

func TestCommunityFAQCRUD(t *testing.T) {
	aud := &memAuditInserter{}
	svc := &fakeCommunityService{}
	s := newTestCommunityServer(svc, aud, nil)

	// Invalid FAQ URL -> 400
	badBody := `{"slug":"bad-url","question":"Frage?","answer":"Antwort.","actionUrl":"javascript:alert(1)"}`
	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithRole(http.MethodPost, "/api/community/faqs", strings.NewReader(badBody), domain.RoleEditor))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("POST invalid FAQ = %d %s, want 400", rec.Code, rec.Body.String())
	}

	// Create FAQ
	createBody := `{
		"slug": "tarife",
		"topic": "preise",
		"question": "Welche Tarife bietet ihr an?",
		"answer": "Gameserver, VServer und Webhosting.",
		"keywords": ["tarif", "preis", " "],
		"actionLabel": "Zur Übersicht",
		"actionUrl": "https://zenit-hosting.de/preise",
		"priority": 10,
		"active": true
	}`
	rec = httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithRole(http.MethodPost, "/api/community/faqs", strings.NewReader(createBody), domain.RoleEditor))
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST FAQ = %d %s, want 201", rec.Code, rec.Body.String())
	}
	var created domain.CommunityFAQ
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode FAQ: %v", err)
	}
	if len(created.Keywords) != 2 {
		t.Errorf("keywords = %v, want 2 trimmed keywords", created.Keywords)
	}

	// List FAQs
	rec = httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithRole(http.MethodGet, "/api/community/faqs?activeOnly=true", nil, domain.RoleReviewer))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET FAQs = %d %s, want 200", rec.Code, rec.Body.String())
	}
	if !svc.lastActiveOnly {
		t.Errorf("expected activeOnly=true")
	}

	// Update FAQ
	updateBody := `{
		"slug": "tarife",
		"topic": "preise",
		"question": "Welche Tarife gibt es?",
		"answer": "Viele!",
		"active": true
	}`
	rec = httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithRole(http.MethodPut, "/api/community/faqs/"+created.ID.String(), strings.NewReader(updateBody), domain.RoleEditor))
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT FAQ = %d %s, want 200", rec.Code, rec.Body.String())
	}
	if svc.lastFAQ.ID != created.ID {
		t.Errorf("PUT FAQ id = %s, want %s", svc.lastFAQ.ID, created.ID)
	}

	// Delete FAQ (ADMIN)
	rec = httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithRole(http.MethodDelete, "/api/community/faqs/"+created.ID.String(), nil, domain.RoleAdmin))
	if rec.Code != http.StatusNoContent {
		t.Fatalf("DELETE FAQ = %d %s, want 204", rec.Code, rec.Body.String())
	}

	aud.mu.Lock()
	defer aud.mu.Unlock()
	if len(aud.entries) != 3 {
		t.Fatalf("expected 3 FAQ audit entries, got %d", len(aud.entries))
	}
}

func TestCommunityActivityAndErrorMapping(t *testing.T) {
	svc := &fakeCommunityService{
		activity: []domain.CommunityInteractionLog{
			{ID: uuid.New(), Platform: "discord", Kind: "voucher_claim", Action: "claim", Outcome: "ok"},
		},
	}
	s := newTestCommunityServer(svc, &memAuditInserter{}, nil)

	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithRole(http.MethodGet, "/api/community/activity?platform=Discord&kind=voucher_claim&limit=30", nil, domain.RoleReviewer))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET activity = %d %s, want 200", rec.Code, rec.Body.String())
	}
	if svc.lastPlatform != "discord" || svc.lastKind != "voucher_claim" || svc.lastLimit != 30 {
		t.Errorf("activity args = (%q, %q, %d), want (discord, voucher_claim, 30)", svc.lastPlatform, svc.lastKind, svc.lastLimit)
	}

	// Error mapping: NotFound -> 404, Conflict -> 409, VersionConflict -> 409, ValidationError -> 400
	for _, tc := range []struct {
		name string
		err  error
		want int
	}{
		{"not_found", store.ErrNotFound, http.StatusNotFound},
		{"conflict", store.ErrConflict, http.StatusConflict},
		{"version_conflict", settings.ErrVersionConflict, http.StatusConflict},
		{"validation", &settings.ValidationError{Key: "community", Fields: []settings.FieldError{{Path: "slug", Message: "ungültig"}}}, http.StatusBadRequest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc.err = tc.err
			rec := httptest.NewRecorder()
			s.mux.ServeHTTP(rec, reqWithRole(http.MethodGet, "/api/community/overview", nil, domain.RoleAdmin))
			if rec.Code != tc.want {
				t.Errorf("%s status = %d %s, want %d", tc.name, rec.Code, rec.Body.String(), tc.want)
			}
		})
	}
}

func TestCommunityDiscordTestActionsAndRateLimit(t *testing.T) {
	fixedNow := time.Date(2026, 12, 20, 18, 0, 0, 0, time.UTC)
	svc := &fakeCommunityService{applied: []string{"🔥", "🚀"}}
	s := newTestCommunityServer(svc, &memAuditInserter{}, func() time.Time { return fixedNow })

	// Invalid inputs -> 400 and must NOT consume rate-limit burst tokens
	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithRole(http.MethodPost, "/api/community/discord/dm-test", strings.NewReader(`{"userId":"not-a-snowflake","message":"Hi"}`), domain.RoleEditor))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("bad userId = %d %s, want 400", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithRole(http.MethodPost, "/api/community/discord/dm-test", strings.NewReader(`{"userId":"123456789012345678","message":"   "}`), domain.RoleEditor))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("empty message = %d %s, want 400", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithRole(http.MethodPost, "/api/community/discord/react-test", strings.NewReader(`{"channelId":"123456789012345678","messageId":"234567890123456789","emojis":[]}`), domain.RoleEditor))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("empty emojis = %d %s, want 400", rec.Code, rec.Body.String())
	}

	// Happy path DM test (1/4 burst)
	rec = httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithRole(http.MethodPost, "/api/community/discord/dm-test", strings.NewReader(`{"userId":"123456789012345678","message":"Test DM"}`), domain.RoleEditor))
	if rec.Code != http.StatusOK {
		t.Fatalf("DM test = %d %s, want 200", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"ok":true`) {
		t.Errorf("unexpected DM test body: %s", rec.Body.String())
	}
	if svc.lastDMUserID != "123456789012345678" || svc.lastDMMessage != "Test DM" {
		t.Errorf("DM args = (%q, %q)", svc.lastDMUserID, svc.lastDMMessage)
	}

	// Happy path React test (2/4 burst)
	rec = httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithRole(http.MethodPost, "/api/community/discord/react-test", strings.NewReader(`{"channelId":"123456789012345678","messageId":"234567890123456789","emojis":["🔥","🚀"]}`), domain.RoleEditor))
	if rec.Code != http.StatusOK {
		t.Fatalf("React test = %d %s, want 200", rec.Code, rec.Body.String())
	}
	var reactResp struct {
		OK      bool     `json:"ok"`
		Applied []string `json:"applied"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &reactResp); err != nil {
		t.Fatalf("decode react response: %v", err)
	}
	if !reactResp.OK || len(reactResp.Applied) != 2 {
		t.Errorf("unexpected react response: %+v", reactResp)
	}

	// Exhaust remaining burst (3/4 and 4/4) then verify 5th request gets 429
	for i := 0; i < 2; i++ {
		rec = httptest.NewRecorder()
		s.mux.ServeHTTP(rec, reqWithRole(http.MethodPost, "/api/community/discord/dm-test", strings.NewReader(`{"userId":"123456789012345678","message":"Hi"}`), domain.RoleEditor))
		if rec.Code != http.StatusOK {
			t.Fatalf("burst request %d = %d %s, want 200", i+3, rec.Code, rec.Body.String())
		}
	}
	rec = httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithRole(http.MethodPost, "/api/community/discord/dm-test", strings.NewReader(`{"userId":"123456789012345678","message":"Hi"}`), domain.RoleEditor))
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("rate limited request = %d %s, want 429", rec.Code, rec.Body.String())
	}
}

func TestCommunityBackendEndpointsAndLocalVoucherGuard(t *testing.T) {
	cfgSvc, err := settings.New(settings.Options{
		Redis: redis.NewClient(&redis.Options{Addr: "127.0.0.1:1"}),
	})
	if err != nil {
		t.Fatalf("settings.New: %v", err)
	}
	svc := &fakeCommunityService{
		backendStatus: domain.CommunityBackendStatus{
			Enabled:             true,
			Configured:          true,
			BaseURL:             "https://backend.zenit-hosting.de/api/zenitcast",
			AllowLocalVouchers:  false,
			SyncUTMCampaigns:    true,
			SyncIntervalMinutes: 15,
			CampaignsSynced:     2,
			UTMCampaignsSynced:  2,
		},
		backendTest: domain.CommunityBackendTestResult{
			OK:             true,
			CampaignsFound: 2,
			LatencyMs:      42,
			Message:        "OK",
		},
		backendSync: domain.CommunityBackendSyncResult{
			OK:                 true,
			CampaignsSynced:    2,
			UTMCampaignsSynced: 2,
			Message:            "Synchronisiert",
		},
	}
	s := newTestCommunityServer(svc, &memAuditInserter{}, nil)
	s.opts.Settings = cfgSvc

	id := uuid.New().String()
	// Default shipped settings have AllowLocalVouchers=false -> 403 on local voucher mutations.
	for _, tc := range []struct{ method, path, body string }{
		{http.MethodPost, "/api/community/vouchers", `{"slug":"local","title":"Lokal","codeMode":"shared","sharedCode":"LOCAL10"}`},
		{http.MethodPut, "/api/community/vouchers/" + id, `{"slug":"local","title":"Lokal","codeMode":"shared"}`},
		{http.MethodDelete, "/api/community/vouchers/" + id, ""},
	} {
		var body io.Reader
		if tc.body != "" {
			body = strings.NewReader(tc.body)
		}
		rec := httptest.NewRecorder()
		s.mux.ServeHTTP(rec, reqWithRole(tc.method, tc.path, body, domain.RoleAdmin))
		assertErrorCode(t, rec, http.StatusForbidden, "forbidden")
	}

	// Backend status readable by authenticated users (REVIEWER+).
	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithRole(http.MethodGet, "/api/community/backend/status", nil, domain.RoleReviewer))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET backend status = %d %s, want 200", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"campaignsSynced":2`) {
		t.Errorf("unexpected backend status body: %s", rec.Body.String())
	}

	// RBAC: REVIEWER forbidden on key/test/sync; EDITOR forbidden on key/test.
	for _, tc := range []struct {
		method, path string
		role         domain.Role
	}{
		{http.MethodPut, "/api/community/backend/key", domain.RoleReviewer},
		{http.MethodPost, "/api/community/backend/test", domain.RoleReviewer},
		{http.MethodPost, "/api/community/backend/sync", domain.RoleReviewer},
		{http.MethodPut, "/api/community/backend/key", domain.RoleEditor},
		{http.MethodPost, "/api/community/backend/test", domain.RoleEditor},
	} {
		rec := serveWithRole(s, tc.method, tc.path, tc.role, true)
		assertErrorCode(t, rec, http.StatusForbidden, "forbidden")
	}

	// ADMIN test connection -> 200
	rec = httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithRole(http.MethodPost, "/api/community/backend/test", nil, domain.RoleAdmin))
	if rec.Code != http.StatusOK {
		t.Fatalf("POST backend test = %d %s, want 200", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"campaignsFound":2`) {
		t.Errorf("unexpected backend test body: %s", rec.Body.String())
	}

	// EDITOR sync -> 200
	rec = httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithRole(http.MethodPost, "/api/community/backend/sync", nil, domain.RoleEditor))
	if rec.Code != http.StatusOK {
		t.Fatalf("POST backend sync = %d %s, want 200", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"campaignsSynced":2`) {
		t.Errorf("unexpected backend sync body: %s", rec.Body.String())
	}

	// Sync error -> 502 Bad Gateway
	svc.err = io.ErrUnexpectedEOF
	svc.backendSync = domain.CommunityBackendSyncResult{OK: false, Message: "backend unreachable"}
	rec = httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithRole(http.MethodPost, "/api/community/backend/sync", nil, domain.RoleEditor))
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("POST backend sync error = %d %s, want 502", rec.Code, rec.Body.String())
	}
}
