package web

import (
	"bytes"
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
	"github.com/redis/go-redis/v9"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/audit"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/auth"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/crypto"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/media"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/media/provider"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/settings"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store"
)

type fakePiperTTSService struct {
	mu sync.Mutex

	status         domain.PiperStatus
	installStatus  domain.PiperStatus
	installErr     error
	previewAudio   []byte
	previewMIME    string
	previewErr     error
	voiceoverAsset domain.MediaAsset
	voiceoverErr   error

	installCalls   int
	lastInstallVID string
	lastInstallDL  bool

	previewCalls   int
	lastPreviewTxt string
	lastPreviewVID string
	lastPreviewDL  bool

	voiceoverCalls   int
	lastVoiceoverID  uuid.UUID
	lastVoiceoverReq media.VoiceoverRequest
	lastVoiceoverAct string
	lastVoiceoverDL  bool
}

func (f *fakePiperTTSService) PiperStatus(context.Context) domain.PiperStatus {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.status
}

func (f *fakePiperTTSService) InstallPiper(ctx context.Context, voiceID string) (domain.PiperStatus, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.installCalls++
	f.lastInstallVID = voiceID
	_, f.lastInstallDL = ctx.Deadline()
	if f.installErr != nil {
		return domain.PiperStatus{}, f.installErr
	}
	return f.installStatus, nil
}

func (f *fakePiperTTSService) PreviewPiperVoice(ctx context.Context, text, voiceID string) ([]byte, string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.previewCalls++
	f.lastPreviewTxt = text
	f.lastPreviewVID = voiceID
	_, f.lastPreviewDL = ctx.Deadline()
	if f.previewErr != nil {
		return nil, "", f.previewErr
	}
	return f.previewAudio, f.previewMIME, nil
}

func (f *fakePiperTTSService) AddVoiceoverToAsset(ctx context.Context, assetID uuid.UUID, req media.VoiceoverRequest, actor string) (domain.MediaAsset, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.voiceoverCalls++
	f.lastVoiceoverID = assetID
	f.lastVoiceoverReq = req
	f.lastVoiceoverAct = actor
	_, f.lastVoiceoverDL = ctx.Deadline()
	if f.voiceoverErr != nil {
		return domain.MediaAsset{}, f.voiceoverErr
	}
	return f.voiceoverAsset, nil
}

type combinedMediaAndPiperService struct {
	*fakeMediaService
	*fakePiperTTSService
}

func newTestPiperServer(piper PiperTTSService, aud *memAuditInserter, disableRateLimit bool) *Server {
	var audLogger *audit.Logger
	if aud != nil {
		audLogger = audit.New(aud, slog.New(slog.NewTextHandler(io.Discard, nil)))
	}
	s := &Server{
		opts: Options{
			Media:                 &fakeMediaService{},
			PiperTTS:              piper,
			Audit:                 audLogger,
			MaxBodyBytes:          DefaultMaxBodyBytes,
			MaxUploadBytes:        DefaultMaxUploadBytes,
			DisableMediaRateLimit: disableRateLimit,
			Now:                   time.Now,
		},
		log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		mux: http.NewServeMux(),
	}
	s.routes()
	return s
}

func TestPiperAutoWireFromMediaInNew(t *testing.T) {
	key, err := crypto.RandomBytes(32)
	if err != nil {
		t.Fatal(err)
	}
	kr, err := crypto.NewKeyring(key, nil)
	if err != nil {
		t.Fatal(err)
	}

	combined := &combinedMediaAndPiperService{
		fakeMediaService: &fakeMediaService{},
		fakePiperTTSService: &fakePiperTTSService{
			status: domain.PiperStatus{
				Installed:      true,
				DefaultVoiceID: "de_DE-thorsten-high",
			},
		},
	}
	srv, err := New(Options{
		Store:    &store.Store{},
		Redis:    &redis.Client{},
		Auth:     &auth.Service{},
		Settings: &settings.Service{},
		Keyring:  kr,
		Media:    combined,
		Logger:   slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	if err != nil {
		t.Fatalf("web.New() error: %v", err)
	}
	if srv.opts.PiperTTS == nil {
		t.Fatal("expected web.New() to auto-wire PiperTTS from Media implementing PiperTTSService")
	}

	rec := httptest.NewRecorder()
	srv.mux.ServeHTTP(rec, reqWithRole(http.MethodGet, "/api/media/tts/piper/status", nil, domain.RoleReviewer))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d %s, want 200", rec.Code, rec.Body.String())
	}
	var got domain.PiperStatus
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if !got.Installed || got.DefaultVoiceID != "de_DE-thorsten-high" {
		t.Fatalf("unexpected auto-wired status: %+v", got)
	}
}

func TestPiperEndpointsUnavailableWhenNil(t *testing.T) {
	// fakeMediaService alone does NOT implement PiperTTSService -> 503 unavailable.
	s := newTestPiperServer(nil, nil, true)
	assetID := uuid.New().String()
	for _, tc := range []struct {
		method string
		path   string
		body   io.Reader
	}{
		{http.MethodGet, "/api/media/tts/piper/status", nil},
		{http.MethodPost, "/api/media/tts/piper/install", strings.NewReader(`{}`)},
		{http.MethodPost, "/api/media/tts/piper/preview", strings.NewReader(`{}`)},
		{http.MethodPost, "/api/media/" + assetID + "/voiceover", strings.NewReader(`{}`)},
	} {
		t.Run(tc.method+" "+tc.path, func(t *testing.T) {
			rec := httptest.NewRecorder()
			s.mux.ServeHTTP(rec, reqWithRole(tc.method, tc.path, tc.body, domain.RoleAdmin))
			assertErrorCode(t, rec, http.StatusServiceUnavailable, "unavailable")
		})
	}
}

func TestPiperEndpointsRBAC(t *testing.T) {
	fake := &fakePiperTTSService{
		status:        domain.PiperStatus{Installed: true},
		installStatus: domain.PiperStatus{Installed: true},
		previewAudio:  []byte("RIFFfakewavdata"),
		previewMIME:   "audio/wav",
		voiceoverAsset: domain.MediaAsset{
			ID:     uuid.New(),
			Kind:   domain.MediaKindVideo,
			Status: domain.MediaStatusReady,
		},
	}
	s := newTestPiperServer(fake, nil, true)
	assetID := uuid.New().String()

	type check struct {
		method string
		path   string
		role   domain.Role
		want   int
	}
	cases := []check{
		// Status: any authenticated user
		{http.MethodGet, "/api/media/tts/piper/status", "", http.StatusUnauthorized},
		{http.MethodGet, "/api/media/tts/piper/status", domain.RoleReviewer, http.StatusOK},
		{http.MethodGet, "/api/media/tts/piper/status", domain.RoleEditor, http.StatusOK},
		{http.MethodGet, "/api/media/tts/piper/status", domain.RoleAdmin, http.StatusOK},

		// Install: admin only
		{http.MethodPost, "/api/media/tts/piper/install", "", http.StatusUnauthorized},
		{http.MethodPost, "/api/media/tts/piper/install", domain.RoleReviewer, http.StatusForbidden},
		{http.MethodPost, "/api/media/tts/piper/install", domain.RoleEditor, http.StatusForbidden},
		{http.MethodPost, "/api/media/tts/piper/install", domain.RoleAdmin, http.StatusOK},

		// Preview: editor+
		{http.MethodPost, "/api/media/tts/piper/preview", "", http.StatusUnauthorized},
		{http.MethodPost, "/api/media/tts/piper/preview", domain.RoleReviewer, http.StatusForbidden},
		{http.MethodPost, "/api/media/tts/piper/preview", domain.RoleEditor, http.StatusOK},
		{http.MethodPost, "/api/media/tts/piper/preview", domain.RoleAdmin, http.StatusOK},

		// Voiceover: editor+
		{http.MethodPost, "/api/media/" + assetID + "/voiceover", "", http.StatusUnauthorized},
		{http.MethodPost, "/api/media/" + assetID + "/voiceover", domain.RoleReviewer, http.StatusForbidden},
		{http.MethodPost, "/api/media/" + assetID + "/voiceover", domain.RoleEditor, http.StatusCreated},
		{http.MethodPost, "/api/media/" + assetID + "/voiceover", domain.RoleAdmin, http.StatusCreated},
	}

	for _, tc := range cases {
		var body io.Reader
		if tc.method == http.MethodPost {
			body = strings.NewReader(`{}`)
		}
		rec := httptest.NewRecorder()
		s.mux.ServeHTTP(rec, reqWithRole(tc.method, tc.path, body, tc.role))
		if rec.Code != tc.want {
			t.Errorf("%s %s as %q = %d %s, want %d", tc.method, tc.path, tc.role, rec.Code, rec.Body.String(), tc.want)
		}
	}
}

func TestMediaPiperStatusHeadersAndShape(t *testing.T) {
	fake := &fakePiperTTSService{
		status: domain.PiperStatus{
			Installed:      true,
			BinaryPath:     "/var/lib/zenitcast/tools/piper/piper",
			Arch:           "amd64",
			DefaultVoiceID: "de_DE-thorsten-high",
			Voices:         nil, // handler should normalize to []
		},
	}
	s := newTestPiperServer(fake, nil, true)

	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithRole(http.MethodGet, "/api/media/tts/piper/status", nil, domain.RoleReviewer))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d %s, want 200", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Cache-Control"); got != "private, no-store" {
		t.Errorf("Cache-Control = %q, want %q", got, "private, no-store")
	}
	if got := rec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
		t.Errorf("X-Content-Type-Options = %q, want nosniff", got)
	}
	if !strings.Contains(rec.Body.String(), `"voices":[]`) {
		t.Errorf("expected non-null empty voices array in JSON: %s", rec.Body.String())
	}
}

func TestInstallMediaPiperValidationAuditErrorsAndRateLimit(t *testing.T) {
	aud := &memAuditInserter{}
	fake := &fakePiperTTSService{
		installStatus: domain.PiperStatus{
			Installed:      true,
			DefaultVoiceID: "de_DE-thorsten-high",
			Voices: []domain.PiperVoiceStatus{
				{ID: "de_DE-thorsten-high", Name: "Thorsten", Installed: true},
			},
		},
	}
	s := newTestPiperServer(fake, aud, true)

	// 1. Happy path with explicit voiceId.
	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithRole(http.MethodPost, "/api/media/tts/piper/install", strings.NewReader(`{"voiceId":"de_DE-thorsten-high"}`), domain.RoleAdmin))
	if rec.Code != http.StatusOK {
		t.Fatalf("install = %d %s, want 200", rec.Code, rec.Body.String())
	}
	if fake.lastInstallVID != "de_DE-thorsten-high" || !fake.lastInstallDL {
		t.Fatalf("install args: voiceID=%q hasDeadline=%v", fake.lastInstallVID, fake.lastInstallDL)
	}
	if got := rec.Header().Get("Cache-Control"); got != "private, no-store" {
		t.Errorf("Cache-Control = %q, want private, no-store", got)
	}
	if got := rec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
		t.Errorf("X-Content-Type-Options = %q, want nosniff", got)
	}
	if len(aud.entries) != 1 || aud.entries[0].Action != auditActionMediaPiperInstall {
		t.Fatalf("expected audit entry %q, got %+v", auditActionMediaPiperInstall, aud.entries)
	}

	// 2. Empty body succeeds (uses default voice).
	rec = httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithRole(http.MethodPost, "/api/media/tts/piper/install", nil, domain.RoleAdmin))
	if rec.Code != http.StatusOK {
		t.Fatalf("empty body install = %d %s, want 200", rec.Code, rec.Body.String())
	}
	if fake.lastInstallVID != "" {
		t.Errorf("expected empty voiceId for empty body, got %q", fake.lastInstallVID)
	}

	// 3. Invalid voiceId values rejected before calling service.
	prevCalls := fake.installCalls
	for _, bad := range []string{
		`{"voiceId":"../etc/passwd"}`,
		`{"voiceId":"voice with spaces"}`,
		`{"voiceId":"` + strings.Repeat("a", 81) + `"}`,
		`{"voiceId":"` + strings.Repeat("b", 125) + `"}`,
		`{"voiceId":"de_DE;rm -rf /"}`,
	} {
		rec = httptest.NewRecorder()
		s.mux.ServeHTTP(rec, reqWithRole(http.MethodPost, "/api/media/tts/piper/install", strings.NewReader(bad), domain.RoleAdmin))
		if rec.Code != http.StatusUnprocessableEntity {
			t.Errorf("bad voiceId %s = %d %s, want 422", bad, rec.Code, rec.Body.String())
		}
	}
	if fake.installCalls != prevCalls {
		t.Fatalf("service must not be called on invalid voiceId (calls %d -> %d)", prevCalls, fake.installCalls)
	}

	// 4. Error mapping: 409, 400, 422, 504, 502 (safe message without leaking upstream URL/secrets).
	for _, tc := range []struct {
		name       string
		err        error
		wantStatus int
		wantCode   string
	}{
		{"conflict", store.ErrConflict, http.StatusConflict, "conflict"},
		{"invalid_media", media.ErrInvalidMedia, http.StatusBadRequest, "invalid_media"},
		{"not_supported", provider.ErrNotSupported, http.StatusUnprocessableEntity, "not_supported"},
		{"not_configured", provider.ErrNotConfigured, http.StatusUnprocessableEntity, "not_configured"},
		{"timeout", context.DeadlineExceeded, http.StatusGatewayTimeout, "timeout"},
		{"upstream_download", errors.New("GET https://internal-mirror.local/secret-token-xyz: 503"), http.StatusBadGateway, "piper_install_failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fake.installErr = tc.err
			rec := httptest.NewRecorder()
			s.mux.ServeHTTP(rec, reqWithRole(http.MethodPost, "/api/media/tts/piper/install", strings.NewReader(`{}`), domain.RoleAdmin))
			assertErrorCode(t, rec, tc.wantStatus, tc.wantCode)
			if strings.Contains(rec.Body.String(), "secret-token-xyz") || strings.Contains(rec.Body.String(), "internal-mirror") {
				t.Fatalf("upstream error leaked raw details: %s", rec.Body.String())
			}
		})
	}
	fake.installErr = nil

	// 5. Rate limiting: burst=1 allows 1st call and rejects 2nd with 429 + Retry-After.
	sLimited := newTestPiperServer(fake, nil, false)
	rec1 := httptest.NewRecorder()
	sLimited.mux.ServeHTTP(rec1, reqWithRole(http.MethodPost, "/api/media/tts/piper/install", strings.NewReader(`{}`), domain.RoleAdmin))
	if rec1.Code != http.StatusOK {
		t.Fatalf("1st install = %d, want 200", rec1.Code)
	}
	rec2 := httptest.NewRecorder()
	sLimited.mux.ServeHTTP(rec2, reqWithRole(http.MethodPost, "/api/media/tts/piper/install", strings.NewReader(`{}`), domain.RoleAdmin))
	assertErrorCode(t, rec2, http.StatusTooManyRequests, "rate_limited")
	if rec2.Header().Get("Retry-After") == "" {
		t.Error("expected Retry-After header on 429")
	}
}

func TestPreviewMediaPiperDefaultsLengthCapMIMEAndErrors(t *testing.T) {
	wavBytes := []byte("RIFF\x24\x00\x00\x00WAVEfmt ")
	fake := &fakePiperTTSService{
		previewAudio: wavBytes,
		previewMIME:  "audio/wav",
	}
	s := newTestPiperServer(fake, nil, true)

	// 1. Default German sample text when body is empty.
	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithRole(http.MethodPost, "/api/media/tts/piper/preview", strings.NewReader(`{}`), domain.RoleEditor))
	if rec.Code != http.StatusOK {
		t.Fatalf("preview = %d %s, want 200", rec.Code, rec.Body.String())
	}
	if fake.lastPreviewTxt != defaultPiperPreviewText {
		t.Errorf("preview text = %q, want default %q", fake.lastPreviewTxt, defaultPiperPreviewText)
	}
	if !fake.lastPreviewDL {
		t.Error("expected context deadline on PreviewPiperVoice")
	}
	if !bytes.Equal(rec.Body.Bytes(), wavBytes) {
		t.Errorf("preview body mismatch")
	}
	if got := rec.Header().Get("Content-Type"); got != "audio/wav" {
		t.Errorf("Content-Type = %q, want audio/wav", got)
	}
	if got := rec.Header().Get("Cache-Control"); got != "private, no-store" {
		t.Errorf("Cache-Control = %q, want private, no-store", got)
	}
	if got := rec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
		t.Errorf("X-Content-Type-Options = %q, want nosniff", got)
	}
	if got := rec.Header().Get("Content-Disposition"); got != `inline; filename="piper-preview.wav"` {
		t.Errorf("Content-Disposition = %q, want inline; filename=\"piper-preview.wav\"", got)
	}

	// 2. Non-audio MIME from service is clamped safely to audio/wav; audio/mpeg is preserved.
	fake.previewMIME = "text/html; charset=utf-8"
	rec = httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithRole(http.MethodPost, "/api/media/tts/piper/preview", strings.NewReader(`{"text":"Test"}`), domain.RoleEditor))
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "audio/wav" {
		t.Fatalf("unsafe MIME clamping: code=%d ct=%q", rec.Code, rec.Header().Get("Content-Type"))
	}

	fake.previewMIME = "audio/mpeg"
	rec = httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithRole(http.MethodPost, "/api/media/tts/piper/preview", strings.NewReader(`{"text":"Test"}`), domain.RoleEditor))
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "audio/mpeg" {
		t.Fatalf("audio/mpeg pass-through: code=%d ct=%q", rec.Code, rec.Header().Get("Content-Type"))
	}
	fake.previewMIME = "audio/wav"

	// 3. Text length cap: 400 German runes allowed, 401 runes rejected.
	exactly400 := strings.Repeat("ä", 400)
	body400, _ := json.Marshal(map[string]string{"text": exactly400, "voiceId": "de_DE-thorsten-medium"})
	rec = httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithRole(http.MethodPost, "/api/media/tts/piper/preview", bytes.NewReader(body400), domain.RoleEditor))
	if rec.Code != http.StatusOK {
		t.Fatalf("400-rune preview = %d %s, want 200", rec.Code, rec.Body.String())
	}
	if fake.lastPreviewVID != "de_DE-thorsten-medium" {
		t.Errorf("voiceId = %q, want de_DE-thorsten-medium", fake.lastPreviewVID)
	}

	tooLong401 := strings.Repeat("ä", 401)
	body401, _ := json.Marshal(map[string]string{"text": tooLong401})
	prevCalls := fake.previewCalls
	rec = httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithRole(http.MethodPost, "/api/media/tts/piper/preview", bytes.NewReader(body401), domain.RoleEditor))
	assertErrorCode(t, rec, http.StatusUnprocessableEntity, "invalid")
	if fake.previewCalls != prevCalls {
		t.Fatal("PreviewPiperVoice must not be called when text exceeds 400 runes")
	}

	// 4. ErrNotConfigured -> 422 not_configured.
	fake.previewErr = provider.ErrNotConfigured
	rec = httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithRole(http.MethodPost, "/api/media/tts/piper/preview", strings.NewReader(`{}`), domain.RoleEditor))
	assertErrorCode(t, rec, http.StatusUnprocessableEntity, "not_configured")
	fake.previewErr = nil

	// 5. Rate limiting: burst=3 allows 3 calls and rejects 4th with 429.
	sLimited := newTestPiperServer(fake, nil, false)
	for i := 0; i < 3; i++ {
		r := httptest.NewRecorder()
		sLimited.mux.ServeHTTP(r, reqWithRole(http.MethodPost, "/api/media/tts/piper/preview", strings.NewReader(`{}`), domain.RoleEditor))
		if r.Code != http.StatusOK {
			t.Fatalf("preview %d = %d, want 200", i+1, r.Code)
		}
	}
	r4 := httptest.NewRecorder()
	sLimited.mux.ServeHTTP(r4, reqWithRole(http.MethodPost, "/api/media/tts/piper/preview", strings.NewReader(`{}`), domain.RoleEditor))
	assertErrorCode(t, r4, http.StatusTooManyRequests, "rate_limited")
}

func TestAddMediaVoiceoverValidationAuditAndErrorMapping(t *testing.T) {
	aud := &memAuditInserter{}
	sourceID := uuid.New()
	dubbedID := uuid.New()
	fake := &fakePiperTTSService{
		voiceoverAsset: domain.MediaAsset{
			ID:        dubbedID,
			DraftID:   uuid.New(),
			Kind:      domain.MediaKindVideo,
			Status:    domain.MediaStatusReady,
			MIMEType:  "video/mp4",
			CreatedBy: "editor",
		},
	}
	s := newTestPiperServer(fake, aud, true)

	// 1. Happy path -> 201 Created + audit log.
	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithRole(
		http.MethodPost,
		"/api/media/"+sourceID.String()+"/voiceover",
		strings.NewReader(`{"script":"Hallo Zenit Hosting!","voiceId":"de_DE-thorsten-high","provider":"Piper"}`),
		domain.RoleEditor,
	))
	if rec.Code != http.StatusCreated {
		t.Fatalf("voiceover = %d %s, want 201", rec.Code, rec.Body.String())
	}
	var got domain.MediaAsset
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode asset: %v", err)
	}
	if got.ID != dubbedID {
		t.Errorf("asset ID = %s, want %s", got.ID, dubbedID)
	}
	if fake.lastVoiceoverID != sourceID || fake.lastVoiceoverReq.Script != "Hallo Zenit Hosting!" ||
		fake.lastVoiceoverReq.VoiceID != "de_DE-thorsten-high" || fake.lastVoiceoverReq.Provider != "piper" ||
		fake.lastVoiceoverAct != "editor" || !fake.lastVoiceoverDL {
		t.Fatalf("unexpected voiceover call: id=%s req=%+v actor=%q hasDL=%v",
			fake.lastVoiceoverID, fake.lastVoiceoverReq, fake.lastVoiceoverAct, fake.lastVoiceoverDL)
	}
	if len(aud.entries) != 1 || aud.entries[0].Action != auditActionMediaVoiceover || aud.entries[0].TargetID != dubbedID.String() {
		t.Fatalf("unexpected audit entries: %+v", aud.entries)
	}

	// 2. Invalid UUID -> 400 invalid_id.
	rec = httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithRole(http.MethodPost, "/api/media/not-a-uuid/voiceover", strings.NewReader(`{}`), domain.RoleEditor))
	assertErrorCode(t, rec, http.StatusBadRequest, "invalid_id")

	// 3. Script length cap: 1200 runes allowed, 1201 runes rejected.
	okScript, _ := json.Marshal(map[string]string{"script": strings.Repeat("ü", 1200)})
	rec = httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithRole(http.MethodPost, "/api/media/"+sourceID.String()+"/voiceover", bytes.NewReader(okScript), domain.RoleEditor))
	if rec.Code != http.StatusCreated {
		t.Fatalf("1200-rune script = %d %s, want 201", rec.Code, rec.Body.String())
	}

	tooLongScript, _ := json.Marshal(map[string]string{"script": strings.Repeat("ü", 1201)})
	rec = httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithRole(http.MethodPost, "/api/media/"+sourceID.String()+"/voiceover", bytes.NewReader(tooLongScript), domain.RoleEditor))
	assertErrorCode(t, rec, http.StatusUnprocessableEntity, "invalid")

	// 4. Invalid voiceId / provider rejected.
	for _, body := range []string{
		`{"voiceId":"../evil"}`,
		`{"provider":"bad/provider!"}`,
	} {
		rec = httptest.NewRecorder()
		s.mux.ServeHTTP(rec, reqWithRole(http.MethodPost, "/api/media/"+sourceID.String()+"/voiceover", strings.NewReader(body), domain.RoleEditor))
		assertErrorCode(t, rec, http.StatusUnprocessableEntity, "invalid")
	}

	// 5. Error status mapping: 404, 422 ffmpeg_unavailable, 422 not_configured, 400 invalid_media.
	for _, tc := range []struct {
		name       string
		err        error
		wantStatus int
		wantCode   string
	}{
		{"not_found", store.ErrNotFound, http.StatusNotFound, "not_found"},
		{"ffmpeg_unavailable", media.ErrFFmpegUnavailable, http.StatusUnprocessableEntity, "ffmpeg_unavailable"},
		{"not_configured", provider.ErrNotConfigured, http.StatusUnprocessableEntity, "not_configured"},
		{"invalid_media", media.ErrInvalidMedia, http.StatusBadRequest, "invalid_media"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fake.voiceoverErr = tc.err
			rec := httptest.NewRecorder()
			s.mux.ServeHTTP(rec, reqWithRole(http.MethodPost, "/api/media/"+sourceID.String()+"/voiceover", strings.NewReader(`{}`), domain.RoleEditor))
			assertErrorCode(t, rec, tc.wantStatus, tc.wantCode)
		})
	}
	fake.voiceoverErr = nil

	// 6. Rate limiting via allowMediaGen (burst 6 -> 7th returns 429).
	sLimited := newTestPiperServer(fake, nil, false)
	for i := 0; i < mediaGenBurst; i++ {
		r := httptest.NewRecorder()
		sLimited.mux.ServeHTTP(r, reqWithRole(http.MethodPost, "/api/media/"+sourceID.String()+"/voiceover", strings.NewReader(`{}`), domain.RoleEditor))
		if r.Code != http.StatusCreated {
			t.Fatalf("voiceover %d = %d, want 201", i+1, r.Code)
		}
	}
	rOver := httptest.NewRecorder()
	sLimited.mux.ServeHTTP(rOver, reqWithRole(http.MethodPost, "/api/media/"+sourceID.String()+"/voiceover", strings.NewReader(`{}`), domain.RoleEditor))
	assertErrorCode(t, rOver, http.StatusTooManyRequests, "rate_limited")
}

func TestPiperAndVoiceoverRoutesRequireCSRF(t *testing.T) {
	assetID := uuid.New().String()
	paths := []string{
		"/api/media/tts/piper/install",
		"/api/media/tts/piper/preview",
		"/api/media/" + assetID + "/voiceover",
	}

	for _, path := range paths {
		t.Run("not_csrf_exempt_"+path, func(t *testing.T) {
			csrfChecked := false
			h := csrfExempt(
				http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					csrfChecked = true
					w.WriteHeader(http.StatusOK)
				}),
				http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					t.Fatalf("POST %s must NOT be CSRF-exempt", path)
				}),
			)
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{}`)))
			if !csrfChecked || rec.Code != http.StatusOK {
				t.Fatalf("POST %s csrfChecked=%v code=%d", path, csrfChecked, rec.Code)
			}
		})

		t.Run("require_csrf_rejects_missing_token_"+path, func(t *testing.T) {
			fake := &fakePiperTTSService{
				installStatus:  domain.PiperStatus{Installed: true},
				previewAudio:   []byte("RIFF"),
				previewMIME:    "audio/wav",
				voiceoverAsset: domain.MediaAsset{ID: uuid.New()},
			}
			s := newTestPiperServer(fake, nil, true)
			protected := csrfExempt(auth.RequireCSRF(s.mux), s.mux)

			req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{}`))
			req.Header.Set("Content-Type", "application/json")
			req = req.WithContext(auth.WithPrincipal(req.Context(), &auth.Principal{
				User:      domain.User{ID: uuid.New(), Username: "admin", Role: domain.RoleAdmin},
				SessionID: uuid.New(),
				CSRFToken: "expected-csrf-token",
			}))
			rec := httptest.NewRecorder()
			protected.ServeHTTP(rec, req)
			assertErrorCode(t, rec, http.StatusForbidden, "csrf")
		})
	}
}

func TestMediaProviderKeyRejectsPiper(t *testing.T) {
	s := newTestMediaServer(&fakeMediaService{})

	for _, tc := range []struct {
		method string
		body   io.Reader
	}{
		{http.MethodPut, strings.NewReader(`{"apiKey":"sk-should-be-rejected"}`)},
		{http.MethodDelete, nil},
	} {
		t.Run(tc.method, func(t *testing.T) {
			rec := httptest.NewRecorder()
			s.mux.ServeHTTP(rec, reqWithRole(tc.method, "/api/media/providers/piper/key", tc.body, domain.RoleAdmin))
			assertErrorCode(t, rec, http.StatusBadRequest, "invalid_provider")
		})
	}
}

func TestSetupGuideIncludesOptionalPiperLocalTTSWithoutChangingReadiness(t *testing.T) {
	baseServer := newTestStudioServer(nil, nil, nil, nil, nil)
	baseRec := httptest.NewRecorder()
	baseServer.mux.ServeHTTP(baseRec, reqWithRole(http.MethodGet, "/api/media/setup-guide", nil, domain.RoleReviewer))
	if baseRec.Code != http.StatusOK {
		t.Fatalf("base setup-guide = %d %s", baseRec.Code, baseRec.Body.String())
	}
	var baseGuide domain.SetupGuideResponse
	if err := json.Unmarshal(baseRec.Body.Bytes(), &baseGuide); err != nil {
		t.Fatalf("decode base guide: %v", err)
	}

	piperFake := &fakePiperTTSService{
		status: domain.PiperStatus{
			Installed: true,
			Voices: []domain.PiperVoiceStatus{
				{ID: "de_DE-thorsten-high", Installed: true},
			},
		},
	}
	piperServer := newTestStudioServer(nil, nil, nil, nil, func(o *Options) {
		o.PiperTTS = piperFake
	})
	piperRec := httptest.NewRecorder()
	piperServer.mux.ServeHTTP(piperRec, reqWithRole(http.MethodGet, "/api/media/setup-guide", nil, domain.RoleReviewer))
	if piperRec.Code != http.StatusOK {
		t.Fatalf("piper setup-guide = %d %s", piperRec.Code, piperRec.Body.String())
	}
	var piperGuide domain.SetupGuideResponse
	if err := json.Unmarshal(piperRec.Body.Bytes(), &piperGuide); err != nil {
		t.Fatalf("decode piper guide: %v", err)
	}

	if piperGuide.ReadinessPercent != baseGuide.ReadinessPercent || piperGuide.TotalSteps != baseGuide.TotalSteps {
		t.Fatalf("piper entry must not alter readiness (%d/%d vs %d/%d)",
			piperGuide.ReadinessPercent, piperGuide.TotalSteps, baseGuide.ReadinessPercent, baseGuide.TotalSteps)
	}

	var baseEntry, readyEntry *domain.BackendDataRequirement
	for i := range baseGuide.Requirements {
		if baseGuide.Requirements[i].ID == "piper_local_tts" {
			baseEntry = &baseGuide.Requirements[i]
		}
	}
	for i := range piperGuide.Requirements {
		if piperGuide.Requirements[i].ID == "piper_local_tts" {
			readyEntry = &piperGuide.Requirements[i]
		}
	}
	if baseEntry == nil || readyEntry == nil {
		t.Fatalf("missing piper_local_tts requirement (base=%v ready=%v)", baseEntry != nil, readyEntry != nil)
	}
	if baseEntry.Category != "providers_mcp" || baseEntry.Required || baseEntry.Configured {
		t.Fatalf("unexpected base piper_local_tts entry: %+v", *baseEntry)
	}
	if readyEntry.Category != "providers_mcp" || readyEntry.Required || !readyEntry.Configured {
		t.Fatalf("unexpected ready piper_local_tts entry: %+v", *readyEntry)
	}
}
