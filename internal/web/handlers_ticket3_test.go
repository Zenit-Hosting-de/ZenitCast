package web

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/analytics"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/auth"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/media/subtitles"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish/connectors"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish/youtube"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store/storetest"
)

type stubPerfSource struct {
	samples []store.PerformanceSample
	lastQ   store.PerformanceQuery
}

func (s *stubPerfSource) ListPerformanceSamples(_ context.Context, q store.PerformanceQuery) ([]store.PerformanceSample, error) {
	s.lastQ = q
	return s.samples, nil
}

func TestPerformanceAnalyticsHandlerUnit(t *testing.T) {
	now := time.Date(2026, 12, 13, 18, 0, 0, 0, time.UTC)
	impr, likes, comments, shares, clicks := int64(5000), int64(320), int64(25), int64(18), int64(42)
	src := &stubPerfSource{
		samples: []store.PerformanceSample{
			{
				PublicationID: uuid.New(),
				DraftID:       uuid.New(),
				Platform:      domain.PlatformYouTube,
				PublishedAt:   now.Add(-24 * time.Hour),
				ExternalURL:   "https://youtube.com/shorts/demo1",
				DraftText:     "Warum automatisierst du deine Shorts noch nicht?\nMit Untertiteln verdoppelst du die Watchtime.",
				DraftMedia:    json.RawMessage(`{"videoPath":"/tmp/demo.mp4","aspectRatio":"9:16","subtitles":{"cueCount":3,"burnedIn":true}}`),
				IdeaTitle:     "Shorts Automatisierung",
				Metrics: &domain.MetricSnapshot{
					Impressions: &impr,
					Likes:       &likes,
					Comments:    &comments,
					Shares:      &shares,
					Clicks:      &clicks,
				},
			},
		},
	}

	s := &Server{
		opts:     Options{Now: func() time.Time { return now }},
		log:      slog.New(slog.NewTextHandler(io.Discard, nil)),
		feedback: analytics.NewFeedbackAnalyzer(analytics.FeedbackConfig{Source: src}),
	}

	// Valid request with query params.
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/analytics/performance?days=14&platform=youtube&limit=5", nil)
	s.performanceAnalytics(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if src.lastQ.Platform != "youtube" {
		t.Fatalf("expected platform filter youtube, got %q", src.lastQ.Platform)
	}

	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	for _, key := range []string{
		"windowDays", "platform", "generatedAt", "summary",
		"byPlatform", "byHookPattern", "byPostingTime", "byMediaFormat",
		"topPosts", "learnings", "promptPreview",
	} {
		if _, ok := body[key]; !ok {
			t.Errorf("response missing required key %q: %s", key, rec.Body.String())
		}
	}
	if body["windowDays"] != float64(14) || body["platform"] != "youtube" {
		t.Fatalf("unexpected windowDays/platform: %v / %v", body["windowDays"], body["platform"])
	}

	// Invalid days=0 -> 422.
	recBad := httptest.NewRecorder()
	s.performanceAnalytics(recBad, httptest.NewRequest(http.MethodGet, "/api/analytics/performance?days=0", nil))
	if recBad.Code != http.StatusUnprocessableEntity {
		t.Fatalf("days=0 status = %d, want 422", recBad.Code)
	}

	// Invalid limit=abc -> 422.
	recBadLimit := httptest.NewRecorder()
	s.performanceAnalytics(recBadLimit, httptest.NewRequest(http.MethodGet, "/api/analytics/performance?limit=abc", nil))
	if recBadLimit.Code != http.StatusUnprocessableEntity {
		t.Fatalf("limit=abc status = %d, want 422", recBadLimit.Code)
	}
}

func TestMergeDraftSubtitlesMediaPreservesExistingFields(t *testing.T) {
	now := time.Date(2026, 12, 13, 18, 0, 0, 0, time.UTC)
	existing := json.RawMessage(`{"videoPath":"/data/short.mp4","aspectRatio":"9:16","customKey":42}`)
	res := subtitles.Result{
		SRT:             "1\n00:00:00,000 --> 00:00:02,000\nHallo\n",
		VTT:             "WEBVTT\n\n00:00:00.000 --> 00:00:02.000\nHallo\n",
		CueCount:        1,
		BurnedIn:        false,
		FallbackReason:  subtitles.FallbackFFmpegNotFound,
		FFmpegAvailable: false,
		SubtitleAttachment: subtitles.Attachment{
			Format:   subtitles.FormatSRT,
			Filename: "draft-1.srt",
			Content:  "1\n00:00:00,000 --> 00:00:02,000\nHallo\n",
		},
	}

	merged, err := mergeDraftSubtitlesMedia(existing, res, now)
	if err != nil {
		t.Fatalf("mergeDraftSubtitlesMedia: %v", err)
	}
	var out map[string]any
	if err := json.Unmarshal(merged, &out); err != nil {
		t.Fatal(err)
	}
	if out["videoPath"] != "/data/short.mp4" || out["aspectRatio"] != "9:16" || out["customKey"] != float64(42) {
		t.Fatalf("existing media fields were lost: %s", merged)
	}
	sub, ok := out["subtitles"].(map[string]any)
	if !ok {
		t.Fatalf("missing subtitles block: %s", merged)
	}
	if sub["format"] != "srt" || sub["cueCount"] != float64(1) || sub["burnedIn"] != false ||
		sub["fallbackReason"] != subtitles.FallbackFFmpegNotFound || !strings.Contains(sub["srt"].(string), "Hallo") {
		t.Fatalf("unexpected subtitles metadata: %+v", sub)
	}
}

func TestBuildSubtitlesRequestDefaults(t *testing.T) {
	d := &domain.PlatformDraft{
		ID:       uuid.New(),
		Platform: domain.PlatformYouTube,
		Text:     "Fallback Draft Text",
		Media:    json.RawMessage(`{"videoPath":"/data/v.mp4"}`),
	}
	req := buildSubtitlesRequest(d, draftSubtitlesInput{BurnIn: true})
	if req.Script != "Fallback Draft Text" {
		t.Fatalf("Script = %q, want fallback draft.Text", req.Script)
	}
	if req.VideoPath != "/data/v.mp4" {
		t.Fatalf("VideoPath = %q, want /data/v.mp4", req.VideoPath)
	}
	if req.Style.Preset != subtitles.PresetShorts {
		t.Fatalf("Preset = %q, want shorts", req.Style.Preset)
	}

	// Fallback to attachments video path.
	d2 := &domain.PlatformDraft{
		ID:       uuid.New(),
		Platform: domain.PlatformMeta,
		Text:     "Reels Text",
		Media:    json.RawMessage(`{"attachments":[{"kind":"video","path":"/data/media/reel.mp4"}]}`),
	}
	req2 := buildSubtitlesRequest(d2, draftSubtitlesInput{BurnIn: true})
	if req2.VideoPath != "/data/media/reel.mp4" || req2.Style.Preset != subtitles.PresetReels {
		t.Fatalf("unexpected reels request: %+v", req2)
	}

	// JSON array draft.Media is preserved under attachments when merging subtitles.
	arrMerged, err := mergeDraftSubtitlesMedia(json.RawMessage(`[{"kind":"image","url":"https://cdn.example/1.jpg"}]`), subtitles.Result{
		CueCount:           1,
		SubtitleAttachment: subtitles.Attachment{Format: subtitles.FormatSRT, Filename: "x.srt"},
	}, time.Date(2026, 12, 13, 18, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	var arrObj map[string]any
	if err := json.Unmarshal(arrMerged, &arrObj); err != nil || arrObj["attachments"] == nil || arrObj["subtitles"] == nil {
		t.Fatalf("expected array preserved under attachments: %s", arrMerged)
	}

	// Top-level JSON array draft.Media extracts video path too.
	d3 := &domain.PlatformDraft{
		ID:       uuid.New(),
		Platform: domain.PlatformYouTube,
		Text:     "Array Media",
		Media:    json.RawMessage(`[{"kind":"video","path":"/data/media/arr.mp4"}]`),
	}
	req3 := buildSubtitlesRequest(d3, draftSubtitlesInput{BurnIn: true})
	if req3.VideoPath != "/data/media/arr.mp4" {
		t.Fatalf("VideoPath from array media = %q, want /data/media/arr.mp4", req3.VideoPath)
	}

	// Path errors map to 422 invalid on videoPath; context.Canceled passes through.
	if err := mapSubtitlesError(subtitles.ErrPathNotAllowed); err == nil {
		t.Fatal("expected mapped error for ErrPathNotAllowed")
	}
	if err := mapSubtitlesError(subtitles.ErrVideoNotAccessible); err == nil {
		t.Fatal("expected mapped error for ErrVideoNotAccessible")
	}
	if err := mapSubtitlesError(context.Canceled); err != context.Canceled {
		t.Fatalf("mapSubtitlesError(context.Canceled) = %v, want context.Canceled", err)
	}
}

func TestYouTubeOAuthConnectorInRegistry(t *testing.T) {
	reg := connectors.NewRegistry(connectors.Options{
		YouTube: youtube.Options{ClientID: "yt-cid", ClientSecret: "yt-sec"},
	})
	oc, ok := reg.OAuth(domain.PlatformYouTube)
	if !ok {
		t.Fatal("youtube must be registered as an OAuth connector")
	}
	begin, err := oc.BeginOAuth(context.Background(), json.RawMessage(`{}`), "https://app.example/api/oauth/youtube/callback", "st123")
	if err != nil {
		t.Fatalf("BeginOAuth: %v", err)
	}
	if !strings.Contains(begin.AuthorizeURL, "yt-cid") || !strings.Contains(begin.AuthorizeURL, "access_type=offline") {
		t.Fatalf("unexpected authorizeUrl: %q", begin.AuthorizeURL)
	}
	if _, ok := oc.(publish.TokenRefresher); !ok {
		t.Fatal("youtube connector must implement publish.TokenRefresher")
	}
}

// Integration tests (run when ZENITCAST_TEST_DATABASE_URL is configured).

func TestDraftSubtitlesAndPerformanceEndpointsIntegration(t *testing.T) {
	_ = storetest.URL(t)
	e := newEnv(t)
	// Replace subtitles service with one simulating missing ffmpeg so fallback is verified deterministically.
	e.srv.subtitles = subtitles.NewService(subtitles.ServiceOptions{
		LookPath: func(string) (string, error) { return "", exec.ErrNotFound },
	})

	ctx := context.Background()
	if _, err := e.auth.CreateUser(ctx, "admin", auth.UserInput{Username: "ed", DisplayName: "Ed", Password: "pass-editor-1234", Role: domain.RoleEditor}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.auth.CreateUser(ctx, "admin", auth.UserInput{Username: "rev", DisplayName: "Rev", Password: "pass-review-1234", Role: domain.RoleReviewer}); err != nil {
		t.Fatal(err)
	}
	_, edSess, err := e.auth.Login(ctx, "ed", "pass-editor-1234", auth.ClientInfo{IP: "127.0.0.2"})
	if err != nil {
		t.Fatal(err)
	}
	_, revSess, err := e.auth.Login(ctx, "rev", "pass-review-1234", auth.ClientInfo{IP: "127.0.0.3"})
	if err != nil {
		t.Fatal(err)
	}

	// Seed idea -> post -> draft with pre-existing media fields.
	idea := &domain.Idea{Title: "Shorts Idee", Status: domain.IdeaAccepted, Origin: domain.OriginManual, CreatedBy: "ed"}
	if err := e.st.CreateIdea(ctx, idea); err != nil {
		t.Fatal(err)
	}
	post := &domain.Post{IdeaID: idea.ID}
	if err := e.st.CreatePost(ctx, post); err != nil {
		t.Fatal(err)
	}
	draft := &domain.PlatformDraft{
		PostID:   post.ID,
		Platform: domain.PlatformYouTube,
		Text:     "Warum du Untertitel brauchst? Weil 70% ohne Ton schauen.",
		Media:    json.RawMessage(`{"videoPath":"/tmp/video.mp4","aspectRatio":"9:16"}`),
		Status:   domain.DraftDraft,
		Selected: true,
	}
	if err := e.st.CreateDraft(ctx, draft); err != nil {
		t.Fatal(err)
	}

	// Reviewer must get 403 on POST /api/drafts/{id}/subtitles (editor role required).
	if st, _, _ := e.reqAs(revSess.Token, revSess.CSRFToken, http.MethodPost, "/api/drafts/"+draft.ID.String()+"/subtitles", map[string]any{}, true); st != http.StatusForbidden {
		t.Fatalf("reviewer subtitles status = %d, want 403", st)
	}

	// Editor generates subtitles with burnIn=true -> graceful fallback without ffmpeg & persisted into draft.Media.
	st, raw, _ := e.reqAs(edSess.Token, edSess.CSRFToken, http.MethodPost, "/api/drafts/"+draft.ID.String()+"/subtitles",
		map[string]any{"burnIn": true, "durationSeconds": 8, "format": "srt"}, true)
	if st != http.StatusOK {
		t.Fatalf("editor subtitles status = %d, body = %s", st, raw)
	}
	var subRes subtitles.Result
	if err := json.Unmarshal(raw, &subRes); err != nil {
		t.Fatal(err)
	}
	if subRes.BurnedIn || subRes.FallbackReason != subtitles.FallbackFFmpegNotFound || subRes.CueCount == 0 {
		t.Fatalf("unexpected subtitles result: %+v", subRes)
	}

	updated, err := e.st.GetDraft(ctx, draft.ID)
	if err != nil {
		t.Fatal(err)
	}
	var mediaMap map[string]any
	if err := json.Unmarshal(updated.Media, &mediaMap); err != nil {
		t.Fatalf("unmarshal updated media: %v", err)
	}
	if mediaMap["videoPath"] != "/tmp/video.mp4" || mediaMap["subtitles"] == nil {
		t.Fatalf("expected merged media with subtitles, got %s", updated.Media)
	}

	// Reviewer (anyUser) can query GET /api/analytics/performance.
	if st, body, _ := e.reqAs(revSess.Token, revSess.CSRFToken, http.MethodGet, "/api/analytics/performance?days=30", nil, false); st != http.StatusOK {
		t.Fatalf("performance analytics status = %d, body = %s", st, body)
	}
}
