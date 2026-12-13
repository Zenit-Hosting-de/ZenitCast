package tiktok

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
)

func TestCapabilitiesAndValidation(t *testing.T) {
	c := New(Options{})
	if c.Platform() != "tiktok" {
		t.Fatalf("platform = %q", c.Platform())
	}
	caps := c.Capabilities()
	if caps.DisplayName != "TikTok" || caps.MaxLength != 2200 || !caps.Media || caps.MaxMedia != 35 || !caps.Metrics || !caps.OAuth || caps.Auth != publish.AuthOAuth {
		t.Fatalf("caps = %+v", caps)
	}

	// Missing media
	issues := c.Validate(publish.PostContent{Text: "Hallo TikTok"})
	if len(issues) != 1 || issues[0].Code != IssueMediaRequired {
		t.Fatalf("missing media issues = %+v", issues)
	}

	// Valid video URL
	issues = c.Validate(publish.PostContent{
		Text:  "Neues Video",
		Media: []publish.MediaItem{{Kind: publish.MediaVideo, URL: "https://cdn.example.com/v.mp4"}},
	})
	if len(issues) != 0 {
		t.Fatalf("valid video issues = %+v", issues)
	}

	// Valid 35 photos
	photos := make([]publish.MediaItem, 35)
	for i := range photos {
		photos[i] = publish.MediaItem{Kind: publish.MediaImage, URL: "https://cdn.example.com/p.jpg"}
	}
	if is := c.Validate(publish.PostContent{Text: "Fotos", Media: photos}); len(is) != 0 {
		t.Fatalf("35 photos issues = %+v", is)
	}

	// 36 photos -> invalid
	photos36 := append(photos, publish.MediaItem{Kind: publish.MediaImage, URL: "https://cdn.example.com/36.jpg"})
	if is := c.Validate(publish.PostContent{Text: "Zu viele", Media: photos36}); len(is) == 0 || is[0].Code != IssueMediaInvalid {
		t.Fatalf("36 photos issues = %+v", is)
	}

	// Mixed video + photo -> invalid
	mixed := []publish.MediaItem{
		{Kind: publish.MediaVideo, URL: "https://cdn.example.com/v.mp4"},
		{Kind: publish.MediaImage, URL: "https://cdn.example.com/p.jpg"},
	}
	if is := c.Validate(publish.PostContent{Text: "Mix", Media: mixed}); len(is) == 0 || is[0].Code != IssueMediaInvalid {
		t.Fatalf("mixed issues = %+v", is)
	}

	// Caption too long
	longText := strings.Repeat("a", MaxLength+1)
	if is := c.Validate(publish.PostContent{
		Text:  longText,
		Media: []publish.MediaItem{{Kind: publish.MediaVideo, URL: "https://cdn.example.com/v.mp4"}},
	}); len(is) != 1 || is[0].Code != publish.IssueTooLong {
		t.Fatalf("too long issues = %+v", is)
	}

	// ValidateFor with fallback Settings.VideoURL
	acc := testAccount(t, Settings{VideoURL: "https://cdn.example.com/default.mp4"}, validCreds())
	if is := c.ValidateFor(context.Background(), acc, publish.PostContent{Text: "Mit Fallback"}); len(is) != 0 {
		t.Fatalf("fallback video issues = %+v", is)
	}
}

func TestPublishVideoPullFromURLAndPolling(t *testing.T) {
	pollCount := 0
	var savedState json.RawMessage
	f := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v2/post/publish/creator_info/query/":
			_, _ = w.Write([]byte(`{
				"data":{"creator_username":"zenit_de","privacy_level_options":["PUBLIC_TO_EVERYONE","SELF_ONLY"]},
				"error":{"code":"ok"}
			}`))
		case "/v2/post/publish/video/init/":
			var req struct {
				PostInfo   map[string]any `json:"post_info"`
				SourceInfo map[string]any `json:"source_info"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			if req.SourceInfo["source"] != "PULL_FROM_URL" || req.SourceInfo["video_url"] != "https://cdn.example.com/reel.mp4" {
				t.Errorf("unexpected source_info: %+v", req.SourceInfo)
			}
			if req.PostInfo["privacy_level"] != PrivacyPublicToEveryone {
				t.Errorf("privacy = %v", req.PostInfo["privacy_level"])
			}
			_, _ = w.Write([]byte(`{"data":{"publish_id":"v_pub_123"},"error":{"code":"ok"}}`))
		case "/v2/post/publish/status/fetch/":
			pollCount++
			if pollCount == 1 {
				_, _ = w.Write([]byte(`{"data":{"status":"PROCESSING_DOWNLOAD"},"error":{"code":"ok"}}`))
				return
			}
			_, _ = w.Write([]byte(`{"data":{"status":"PUBLISH_COMPLETE","publicaly_available_post_id":["741234567890"]},"error":{"code":"ok"}}`))
		default:
			http.NotFound(w, r)
		}
	})

	ctx := publish.WithAttempt(context.Background(), publish.Attempt{
		Number: 1,
		SaveState: func(_ context.Context, st json.RawMessage) error {
			savedState = append([]byte(nil), st...)
			return nil
		},
	})
	acc := testAccount(t, Settings{Username: "zenit_de"}, validCreds())
	res, err := f.c.Publish(ctx, acc, publish.PostContent{
		Text:     "Hallo Welt",
		Hashtags: []string{"zenit"},
		Media:    []publish.MediaItem{{Kind: publish.MediaVideo, URL: "https://cdn.example.com/reel.mp4"}},
	}, "idem-1")
	if err != nil {
		t.Fatalf("Publish: %v", err)
	}
	if res.ExternalID != "741234567890" || res.URL != "https://www.tiktok.com/@zenit_de/video/741234567890" {
		t.Fatalf("res = %+v", res)
	}
	if pollCount != 2 {
		t.Fatalf("pollCount = %d", pollCount)
	}
	if !strings.Contains(string(savedState), "v_pub_123") {
		t.Fatalf("savedState = %s", savedState)
	}
}

func TestPublishVideoFileUploadChunks(t *testing.T) {
	var ranges []string
	var uploaded []byte
	var f *fixture
	f = newFixture(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v2/post/publish/creator_info/query/":
			_, _ = w.Write([]byte(`{"data":{"privacy_level_options":["SELF_ONLY"]},"error":{"code":"ok"}}`))
		case "/v2/post/publish/video/init/":
			var req struct {
				SourceInfo struct {
					Source          string `json:"source"`
					VideoSize       int    `json:"video_size"`
					ChunkSize       int    `json:"chunk_size"`
					TotalChunkCount int    `json:"total_chunk_count"`
				} `json:"source_info"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			if req.SourceInfo.Source != "FILE_UPLOAD" || req.SourceInfo.VideoSize != 12 || req.SourceInfo.ChunkSize != 5 || req.SourceInfo.TotalChunkCount != 3 {
				t.Errorf("unexpected file upload source_info: %+v", req.SourceInfo)
			}
			_, _ = w.Write([]byte(`{"data":{"publish_id":"v_file_1","upload_url":"` + f.srv.URL + `/upload/chunk"},"error":{"code":"ok"}}`))
		case "/upload/chunk":
			if r.Method != http.MethodPut {
				t.Errorf("method = %s", r.Method)
			}
			ranges = append(ranges, r.Header.Get("Content-Range"))
			b, _ := io.ReadAll(r.Body)
			uploaded = append(uploaded, b...)
			w.WriteHeader(http.StatusCreated)
		case "/v2/post/publish/status/fetch/":
			_, _ = w.Write([]byte(`{"data":{"status":"SEND_TO_USER_INBOX"},"error":{"code":"ok"}}`))
		default:
			http.NotFound(w, r)
		}
	})

	// Test reading from LocalPath too
	tmp := filepath.Join(t.TempDir(), "clip.mp4")
	if err := os.WriteFile(tmp, []byte("0123456789AB"), 0o600); err != nil {
		t.Fatal(err)
	}
	acc := testAccount(t, Settings{}, validCreds())
	res, err := f.c.Publish(context.Background(), acc, publish.PostContent{
		Text:  "Lokales Video",
		Media: []publish.MediaItem{{Kind: publish.MediaVideo, LocalPath: tmp, MimeType: "video/mp4"}},
	}, "")
	if err != nil {
		t.Fatalf("Publish file upload: %v", err)
	}
	if res.ExternalID != "v_file_1" {
		t.Fatalf("res = %+v", res)
	}
	if string(uploaded) != "0123456789AB" {
		t.Fatalf("uploaded = %q", string(uploaded))
	}
	wantRanges := []string{"bytes 0-4/12", "bytes 5-9/12", "bytes 10-11/12"}
	if strings.Join(ranges, ",") != strings.Join(wantRanges, ",") {
		t.Fatalf("ranges = %v, want %v", ranges, wantRanges)
	}
}

func TestPublishPhotosDirectPost(t *testing.T) {
	var seenMediaType, seenPostMode string
	var seenPhotos []string
	f := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v2/post/publish/creator_info/query/":
			_, _ = w.Write([]byte(`{"data":{"privacy_level_options":["PUBLIC_TO_EVERYONE","FOLLOWER_OF_CREATOR"]},"error":{"code":"ok"}}`))
		case "/v2/post/publish/content/init/":
			var req struct {
				PostMode   string `json:"post_mode"`
				MediaType  string `json:"media_type"`
				SourceInfo struct {
					PhotoImages []string `json:"photo_images"`
				} `json:"source_info"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			seenPostMode = req.PostMode
			seenMediaType = req.MediaType
			seenPhotos = req.SourceInfo.PhotoImages
			_, _ = w.Write([]byte(`{"data":{"publish_id":"p_pub_42"},"error":{"code":"ok"}}`))
		case "/v2/post/publish/status/fetch/":
			_, _ = w.Write([]byte(`{"data":{"status":"PUBLISH_COMPLETE","publicaly_available_post_id":["74999"]},"error":{"code":"ok"}}`))
		default:
			http.NotFound(w, r)
		}
	})

	acc := testAccount(t, Settings{PrivacyLevel: PrivacyFollowerOfCreator, Username: "zenit"}, validCreds())
	res, err := f.c.Publish(context.Background(), acc, publish.PostContent{
		Text: "Foto-Karussell",
		Media: []publish.MediaItem{
			{Kind: publish.MediaImage, URL: "https://cdn.example.com/1.jpg"},
			{Kind: publish.MediaImage, URL: "https://cdn.example.com/2.jpg"},
		},
	}, "")
	if err != nil {
		t.Fatalf("Publish photos: %v", err)
	}
	if seenMediaType != "PHOTO" || seenPostMode != "DIRECT_POST" || len(seenPhotos) != 2 {
		t.Fatalf("photo init = %s / %s / %v", seenMediaType, seenPostMode, seenPhotos)
	}
	if res.ExternalID != "74999" {
		t.Fatalf("res = %+v", res)
	}
}

func TestPublishAttemptResumptionAndTimeout(t *testing.T) {
	initCalls := 0
	statusCalls := 0
	f := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v2/post/publish/creator_info/query/":
			_, _ = w.Write([]byte(`{"data":{"privacy_level_options":["PUBLIC_TO_EVERYONE"]},"error":{"code":"ok"}}`))
		case "/v2/post/publish/video/init/":
			initCalls++
			_, _ = w.Write([]byte(`{"data":{"publish_id":"v_resume_1"},"error":{"code":"ok"}}`))
		case "/v2/post/publish/status/fetch/":
			statusCalls++
			if statusCalls <= 4 {
				_, _ = w.Write([]byte(`{"data":{"status":"PROCESSING_UPLOAD"},"error":{"code":"ok"}}`))
				return
			}
			_, _ = w.Write([]byte(`{"data":{"status":"PUBLISH_COMPLETE","publicaly_available_post_id":["888"]},"error":{"code":"ok"}}`))
		default:
			http.NotFound(w, r)
		}
	})

	var persisted json.RawMessage
	acc := testAccount(t, Settings{Username: "zenit"}, validCreds())
	pc := publish.PostContent{Text: "Retry-Test", Media: []publish.MediaItem{{Kind: publish.MediaVideo, URL: "https://cdn.example.com/a.mp4"}}}

	// Attempt 1 times out during polling -> transient error, state persisted
	ctx1 := publish.WithAttempt(context.Background(), publish.Attempt{
		Number: 1,
		SaveState: func(_ context.Context, st json.RawMessage) error {
			persisted = append([]byte(nil), st...)
			return nil
		},
	})
	_, err := f.c.Publish(ctx1, acc, pc, "k1")
	if !publish.IsTransient(err) || publish.ErrorCode(err) != publish.CodeServer {
		t.Fatalf("attempt 1 err = %v", err)
	}
	if initCalls != 1 || len(persisted) == 0 {
		t.Fatalf("initCalls=%d persisted=%s", initCalls, persisted)
	}

	// Attempt 2 resumes status polling directly without re-initializing upload
	ctx2 := publish.WithAttempt(context.Background(), publish.Attempt{
		Number: 2,
		State:  persisted,
	})
	res, err := f.c.Publish(ctx2, acc, pc, "k1")
	if err != nil {
		t.Fatalf("attempt 2 err = %v", err)
	}
	if initCalls != 1 || res.ExternalID != "888" {
		t.Fatalf("expected resume without re-init: initCalls=%d res=%+v", initCalls, res)
	}
}

func TestPublishErrorCodesAndFailReasons(t *testing.T) {
	cases := []struct {
		name      string
		httpCode  int
		body      string
		wantCode  string
		transient bool
		wantSub   string
	}{
		{
			name:      "rate limit",
			httpCode:  http.StatusTooManyRequests,
			body:      `{"error":{"code":"rate_limit_exceeded","message":"too fast"}}`,
			wantCode:  publish.CodeRateLimit,
			transient: true,
			wantSub:   "Rate-Limit",
		},
		{
			name:     "unaudited privacy",
			httpCode: http.StatusForbidden,
			body:     `{"error":{"code":"unaudited_client_can_only_post_to_private_accounts","message":"audit needed"}}`,
			wantCode: publish.CodeRejected,
			wantSub:  "SELF_ONLY",
		},
		{
			name:     "url unverified",
			httpCode: http.StatusBadRequest,
			body:     `{"error":{"code":"url_ownership_unverified","message":"verify domain"}}`,
			wantCode: publish.CodeRejected,
			wantSub:  "URL-Ownership",
		},
		{
			name:     "spam policy",
			httpCode: http.StatusOK,
			body:     `{"error":{"code":"spam_risk_user_banned_from_posting","message":"banned"}}`,
			wantCode: publish.CodeRejected,
			wantSub:  "Richtlinien",
		},
		{
			name:     "scope missing",
			httpCode: http.StatusUnauthorized,
			body:     `{"error":{"code":"scope_not_authorized","message":"no scope"}}`,
			wantCode: publish.CodeAuth,
			wantSub:  "Berechtigung",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/v2/post/publish/creator_info/query/" {
					_, _ = w.Write([]byte(`{"data":{"privacy_level_options":["PUBLIC_TO_EVERYONE"]},"error":{"code":"ok"}}`))
					return
				}
				w.WriteHeader(tc.httpCode)
				_, _ = w.Write([]byte(tc.body))
			})
			acc := testAccount(t, Settings{}, validCreds())
			_, err := f.c.Publish(context.Background(), acc, publish.PostContent{
				Text:  "Test",
				Media: []publish.MediaItem{{Kind: publish.MediaVideo, URL: "https://cdn.example.com/v.mp4"}},
			}, "")
			if publish.ErrorCode(err) != tc.wantCode || publish.IsTransient(err) != tc.transient {
				t.Fatalf("err = %v (code=%s transient=%v)", err, publish.ErrorCode(err), publish.IsTransient(err))
			}
			if !strings.Contains(err.Error(), tc.wantSub) {
				t.Fatalf("err = %q, want substring %q", err.Error(), tc.wantSub)
			}
		})
	}

	// Failed status with fail_reason
	f := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v2/post/publish/creator_info/query/":
			_, _ = w.Write([]byte(`{"data":{"privacy_level_options":["PUBLIC_TO_EVERYONE"]},"error":{"code":"ok"}}`))
		case "/v2/post/publish/video/init/":
			_, _ = w.Write([]byte(`{"data":{"publish_id":"v_fail"},"error":{"code":"ok"}}`))
		case "/v2/post/publish/status/fetch/":
			_, _ = w.Write([]byte(`{"data":{"status":"FAILED","fail_reason":"file_format_check_failed"},"error":{"code":"ok"}}`))
		}
	})
	_, err := f.c.Publish(context.Background(), testAccount(t, Settings{}, validCreds()), publish.PostContent{
		Text:  "Test",
		Media: []publish.MediaItem{{Kind: publish.MediaVideo, URL: "https://cdn.example.com/v.mp4"}},
	}, "")
	if publish.ErrorCode(err) != publish.CodeRejected || !strings.Contains(err.Error(), "Dateiformat") {
		t.Fatalf("fail_reason err = %v", err)
	}

	// Privacy mismatch against creator_info
	f2 := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"data":{"privacy_level_options":["SELF_ONLY"]},"error":{"code":"ok"}}`))
	})
	_, err = f2.c.Publish(context.Background(), testAccount(t, Settings{PrivacyLevel: PrivacyPublicToEveryone}, validCreds()), publish.PostContent{
		Text:  "Test",
		Media: []publish.MediaItem{{Kind: publish.MediaVideo, URL: "https://cdn.example.com/v.mp4"}},
	}, "")
	if publish.ErrorCode(err) != publish.CodeRejected || !strings.Contains(err.Error(), "Privatsphäre") {
		t.Fatalf("privacy mismatch err = %v", err)
	}
}

func TestFetchMetricsAndVerifyConnection(t *testing.T) {
	f := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v2/video/query/":
			_, _ = w.Write([]byte(`{
				"data":{"videos":[{"id":"vid-1","view_count":1500,"like_count":120,"comment_count":15,"share_count":30}]},
				"error":{"code":"ok"}
			}`))
		case "/v2/user/info/":
			_, _ = w.Write([]byte(`{
				"data":{"user":{"open_id":"open-123","username":"zenit_official","display_name":"Zenit"}},
				"error":{"code":"ok"}
			}`))
		default:
			http.NotFound(w, r)
		}
	})

	acc := testAccount(t, Settings{OpenID: "open-123"}, validCreds())
	m, err := f.c.FetchMetrics(context.Background(), acc, "vid-1")
	if err != nil {
		t.Fatalf("FetchMetrics: %v", err)
	}
	if *m.Impressions != 1500 || *m.Likes != 120 || *m.Comments != 15 || *m.Shares != 30 {
		t.Fatalf("metrics = %+v", m)
	}
	if _, err := f.c.FetchMetrics(context.Background(), acc, "missing"); publish.ErrorCode(err) != publish.CodeNotFound {
		t.Fatalf("missing video err = %v", err)
	}

	vr, err := f.c.VerifyConnection(context.Background(), acc)
	if err != nil || !vr.OK || vr.Status != publish.StatusConnected || vr.AccountName != "@zenit_official" || !vr.CanRefresh || vr.NeedsRefresh {
		t.Fatalf("VerifyConnection = %+v err=%v", vr, err)
	}
	msg, err := f.c.TestConnection(context.Background(), acc)
	if err != nil || msg != "Verbunden als @zenit_official (TikTok)" {
		t.Fatalf("TestConnection = %q err=%v", msg, err)
	}

	// Token close to expiry marks NeedsRefresh = true
	soon := testNow.Add(10 * time.Minute)
	cSoon := validCreds()
	cSoon.ExpiresAt = &soon
	vrSoon, err := f.c.VerifyConnection(context.Background(), testAccount(t, Settings{}, cSoon))
	if err != nil || !vrSoon.OK || !vrSoon.NeedsRefresh || !vrSoon.CanRefresh {
		t.Fatalf("vrSoon = %+v err=%v", vrSoon, err)
	}
}
