package brandstyle

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image/color"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
)

type stubVisionAnalyzer struct {
	ready    bool
	provider string
	result   VisionResult
	err      error

	statusCalls  atomic.Int32
	analyzeCalls atomic.Int32
	lastReq      VisionRequest
}

func (s *stubVisionAnalyzer) Status(context.Context) (bool, string) {
	s.statusCalls.Add(1)
	return s.ready, s.provider
}

func (s *stubVisionAnalyzer) Analyze(_ context.Context, req VisionRequest) (VisionResult, error) {
	s.analyzeCalls.Add(1)
	s.lastReq = req
	if s.err != nil {
		return VisionResult{}, s.err
	}
	return s.result, nil
}

func newTestInstagramService(t *testing.T, vision VisionAnalyzer, log *slog.Logger) (*Service, uuid.UUID, func()) {
	t.Helper()
	imgBytes := makeSolidPNG(t, 400, 500, color.RGBA{R: 32, G: 64, B: 128, A: 255}, false)

	cdnSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(imgBytes)
	}))

	apiSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": []map[string]any{
				{
					"id":             "m1",
					"caption":        "Neuer Look für dich! #Style #Zenit",
					"media_type":     "IMAGE",
					"media_url":      cdnSrv.URL + "/1.png",
					"timestamp":      "2026-12-10T10:00:00+0000",
					"like_count":     120,
					"comments_count": 8,
					"permalink":      "https://instagram.com/p/m1",
				},
			},
		})
	}))

	accountID := uuid.New()
	settings, _ := json.Marshal(metaSettings{
		Target:            "instagram",
		InstagramUserID:   "178414000000",
		InstagramUsername: "@zenit_brand",
	})
	creds, _ := json.Marshal(map[string]any{"accessToken": "tok-test"})
	resolver := stubAccountResolver{
		accounts: []AccountRecord{
			{
				ID:          accountID,
				Platform:    "meta",
				DisplayName: "Zenit IG",
				Status:      "connected",
				Settings:    settings,
				Credentials: creds,
			},
		},
	}

	svc := NewService(Options{
		Accounts:     resolver,
		GraphBaseURL: apiSrv.URL,
		HTTPClient:   apiSrv.Client(),
		Now:          func() time.Time { return time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC) },
		Vision:       vision,
		Logger:       log,
	})

	cleanup := func() {
		apiSrv.Close()
		cdnSrv.Close()
	}
	return svc, accountID, cleanup
}

func TestVisionStatus(t *testing.T) {
	t.Run("nil vision returns false and empty provider", func(t *testing.T) {
		svc := NewService(Options{})
		ready, provider := svc.VisionStatus(context.Background())
		if ready || provider != "" {
			t.Fatalf("expected (false, \"\"), got (%v, %q)", ready, provider)
		}
	})

	t.Run("delegates to configured vision analyzer", func(t *testing.T) {
		v := &stubVisionAnalyzer{ready: true, provider: "openai"}
		svc := NewService(Options{Vision: v})
		ready, provider := svc.VisionStatus(context.Background())
		if !ready || provider != "openai" {
			t.Fatalf("expected (true, \"openai\"), got (%v, %q)", ready, provider)
		}
		if v.statusCalls.Load() != 1 {
			t.Fatalf("expected 1 status call, got %d", v.statusCalls.Load())
		}
	})
}

func TestImportFromAccount_VisionEnabledByDefaultMergesProfile(t *testing.T) {
	v := &stubVisionAnalyzer{
		ready:    true,
		provider: "openai",
		result: VisionResult{
			TypographyStyle:    "editorial serif",
			LayoutPattern:      "clean grid",
			VisualStyleSummary: "minimalistische Studiobilder",
			BackgroundStyle:    "kühles Blau",
			Provider:           "openai",
			AnalyzedImages:     1,
		},
	}
	svc, accountID, cleanup := newTestInstagramService(t, v, nil)
	defer cleanup()

	profile, err := svc.ImportFromAccount(context.Background(), ImportRequest{
		AccountID:  &accountID,
		StyleNotes: "bitte professionell",
		// UseVision intentionally nil (default on)
	})
	if err != nil {
		t.Fatalf("ImportFromAccount returned error: %v", err)
	}
	if v.statusCalls.Load() != 1 {
		t.Fatalf("expected 1 status call, got %d", v.statusCalls.Load())
	}
	if v.analyzeCalls.Load() != 1 {
		t.Fatalf("expected 1 analyze call, got %d", v.analyzeCalls.Load())
	}
	if profile.SourceAccountID == nil || *profile.SourceAccountID != accountID {
		t.Fatalf("expected SourceAccountID %s, got %v", accountID, profile.SourceAccountID)
	}
	if profile.SourcePlatform == "" {
		t.Fatalf("expected SourcePlatform to be set")
	}
	if profile.SourceHandle != "zenit_brand" {
		t.Fatalf("expected SourceHandle %q, got %q", "zenit_brand", profile.SourceHandle)
	}
	if profile.TypographyStyle != "editorial serif" {
		t.Fatalf("expected merged TypographyStyle %q, got %q", "editorial serif", profile.TypographyStyle)
	}
	if profile.LayoutPattern != "clean grid" {
		t.Fatalf("expected merged LayoutPattern %q, got %q", "clean grid", profile.LayoutPattern)
	}
	if v.lastReq.StyleNotes != "bitte professionell" {
		t.Fatalf("expected sanitized StyleNotes forwarded to Vision, got %q", v.lastReq.StyleNotes)
	}
	if len(v.lastReq.Posts) != 1 || len(v.lastReq.Posts[0].ImageBytes) == 0 {
		t.Fatalf("expected downloaded image bytes forwarded to Vision")
	}
}

func TestImportFromAccount_UseVisionFalseSkipsAnalyzer(t *testing.T) {
	v := &stubVisionAnalyzer{ready: true, provider: "openai"}
	svc, accountID, cleanup := newTestInstagramService(t, v, nil)
	defer cleanup()

	useVision := false
	profile, err := svc.ImportFromAccount(context.Background(), ImportRequest{
		AccountID: &accountID,
		UseVision: &useVision,
	})
	if err != nil {
		t.Fatalf("ImportFromAccount returned error: %v", err)
	}
	if v.statusCalls.Load() != 0 || v.analyzeCalls.Load() != 0 {
		t.Fatalf("expected vision analyzer to be skipped, got status=%d analyze=%d", v.statusCalls.Load(), v.analyzeCalls.Load())
	}
	if profile.SourceAccountID == nil || *profile.SourceAccountID != accountID {
		t.Fatalf("expected SourceAccountID %s, got %v", accountID, profile.SourceAccountID)
	}
}

func TestImportFromAccount_VisionErrorDegradesGracefully(t *testing.T) {
	var logBuf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelWarn}))
	v := &stubVisionAnalyzer{
		ready:    true,
		provider: "openai",
		err:      errors.New("upstream failed with Bearer sk-testsecret123456"),
	}
	svc, accountID, cleanup := newTestInstagramService(t, v, logger)
	defer cleanup()

	profile, err := svc.ImportFromAccount(context.Background(), ImportRequest{
		AccountID: &accountID,
	})
	if err != nil {
		t.Fatalf("expected graceful degradation with err == nil, got %v", err)
	}
	if v.analyzeCalls.Load() != 1 {
		t.Fatalf("expected 1 analyze call, got %d", v.analyzeCalls.Load())
	}
	if profile.SourceAccountID == nil || *profile.SourceAccountID != accountID {
		t.Fatalf("expected SourceAccountID %s, got %v", accountID, profile.SourceAccountID)
	}
	if profile.SampleCount != 1 {
		t.Fatalf("expected local structural profile SampleCount=1, got %d", profile.SampleCount)
	}
	logOut := logBuf.String()
	if !strings.Contains(logOut, "falling back to local profile") {
		t.Fatalf("expected warning log, got %q", logOut)
	}
	if strings.Contains(logOut, "sk-testsecret123456") {
		t.Fatalf("expected secret token to be redacted from log, got %q", logOut)
	}
}

func TestImportFromAccount_VisionNotReadySkipsAnalyze(t *testing.T) {
	v := &stubVisionAnalyzer{ready: false, provider: "openai"}
	svc, accountID, cleanup := newTestInstagramService(t, v, nil)
	defer cleanup()

	profile, err := svc.ImportFromAccount(context.Background(), ImportRequest{
		AccountID: &accountID,
	})
	if err != nil {
		t.Fatalf("ImportFromAccount returned error: %v", err)
	}
	if v.statusCalls.Load() != 1 {
		t.Fatalf("expected 1 status call, got %d", v.statusCalls.Load())
	}
	if v.analyzeCalls.Load() != 0 {
		t.Fatalf("expected Analyze to be skipped when not ready, got %d", v.analyzeCalls.Load())
	}
	if profile.SourceAccountID == nil || *profile.SourceAccountID != accountID {
		t.Fatalf("expected SourceAccountID %s, got %v", accountID, profile.SourceAccountID)
	}
}
