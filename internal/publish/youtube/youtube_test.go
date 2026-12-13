package youtube

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
)

func TestValidateShorts(t *testing.T) {
	conn := New(Options{})

	// Missing video + long duration + landscape aspect ratio + invalid visibility.
	issues := conn.Validate(publish.PostContent{
		Text:  "Kurzer Titel\nBeschreibung",
		MediaMeta: json.RawMessage(`{"durationSeconds":75,"aspectRatio":"16:9","visibility":"friends"}`),
	})
	codes := map[string]bool{}
	for _, i := range issues {
		codes[i.Code] = true
	}
	for _, want := range []string{IssueMediaRequired, IssueShortsDuration, IssueShortsAspect, IssueInvalidVisibility} {
		if !codes[want] {
			t.Errorf("expected issue %q, got %+v", want, issues)
		}
	}

	// Valid 9:16 Short under 60s.
	okIssues := conn.Validate(publish.PostContent{
		Text:  "3 Tipps für schnellere Builds\nSo sparst du täglich Zeit.",
		MediaMeta: json.RawMessage(`{"videoPath":"/tmp/short.mp4","durationSeconds":42,"aspectRatio":"9:16","visibility":"public"}`),
	})
	if len(okIssues) != 0 {
		t.Fatalf("expected no issues for valid short, got %+v", okIssues)
	}

	// Title over 100 runes produces title-too-long warning.
	longTitle := strings.Repeat("A", 105)
	titleIssues := conn.Validate(publish.PostContent{
		Text:  longTitle + "\nBody",
		MediaMeta: json.RawMessage(`{"videoPath":"/tmp/short.mp4","aspectRatio":"9:16"}`),
	})
	foundTitle := false
	for _, i := range titleIssues {
		if i.Code == IssueTitleTooLong {
			foundTitle = true
		}
	}
	if !foundTitle {
		t.Fatalf("expected %q, got %+v", IssueTitleTooLong, titleIssues)
	}
}

func TestResumableChunkedUploadAndScheduledPublish(t *testing.T) {
	now := time.Date(2026, 12, 13, 14, 0, 0, 0, time.UTC)
	scheduledAt := now.Add(48 * time.Hour)

	videoBytes := bytes.Repeat([]byte("0123456789abcdef"), 3) // 48 bytes
	tmpFile := filepath.Join(t.TempDir(), "short.mp4")
	if err := os.WriteFile(tmpFile, videoBytes, 0o600); err != nil {
		t.Fatal(err)
	}

	var (
		mu            sync.Mutex
		initBody      videoInsertBody
		received      []byte
		contentRanges []string
		initHeaders   http.Header
		savedStates   []json.RawMessage
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/upload/youtube/v3/videos":
			if r.URL.Query().Get("uploadType") != "resumable" || r.URL.Query().Get("part") != "snippet,status" {
				t.Errorf("unexpected init query: %s", r.URL.RawQuery)
			}
			initHeaders = r.Header.Clone()
			if err := json.NewDecoder(r.Body).Decode(&initBody); err != nil {
				t.Fatalf("decode init body: %v", err)
			}
			w.Header().Set("Location", "/upload-session/sess-1")
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodPut && r.URL.Path == "/upload-session/sess-1":
			cr := r.Header.Get("Content-Range")
			contentRanges = append(contentRanges, cr)
			chunk, _ := io.ReadAll(r.Body)
			received = append(received, chunk...)
			if len(received) < len(videoBytes) {
				w.Header().Set("Range", fmt.Sprintf("bytes=0-%d", len(received)-1))
				w.WriteHeader(http.StatusPermanentRedirect)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"ytShort123"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	conn := New(Options{
		UploadBaseURL: srv.URL,
		APIBaseURL:    srv.URL,
		ChunkSize:     16, // forces 3 chunks for 48 bytes
		Now:           func() time.Time { return now },
	})

	future := now.Add(time.Hour)
	acc := publish.Account{
		ID:          uuid.New(),
		Platform:    "youtube",
		Settings:    mustJSON(Settings{Visibility: VisibilityPublic, CategoryID: "28"}),
		Credentials: mustJSON(Credentials{AccessToken: "tok-valid", ExpiresAt: &future}),
	}
	media, _ := json.Marshal(map[string]any{
		"videoPath":       tmpFile,
		"durationSeconds": 35,
		"aspectRatio":     "9:16",
	})
	ctx := publish.WithAttempt(context.Background(), publish.Attempt{
		Number: 1,
		SaveState: func(_ context.Context, state json.RawMessage) error {
			savedStates = append(savedStates, append(json.RawMessage(nil), state...))
			return nil
		},
	})

	res, err := conn.Publish(ctx, acc, publish.PostContent{
		Text:        "Automatisierung in 30 Sekunden\nSo baust du deinen Workflow.",
		Hashtags:    []string{"#automation", "GoLang"},
		MediaMeta:       media,
		ScheduledAt: &scheduledAt,
	}, "idem-1")
	if err != nil {
		t.Fatalf("Publish: %v", err)
	}
	if res.ExternalID != "ytShort123" || res.URL != "https://youtube.com/shorts/ytShort123" {
		t.Fatalf("unexpected PublishResult: %+v", res)
	}
	if !bytes.Equal(received, videoBytes) {
		t.Fatalf("uploaded bytes mismatch: got %d bytes, want %d", len(received), len(videoBytes))
	}
	if len(contentRanges) != 3 ||
		contentRanges[0] != "bytes 0-15/48" ||
		contentRanges[1] != "bytes 16-31/48" ||
		contentRanges[2] != "bytes 32-47/48" {
		t.Fatalf("unexpected Content-Range sequence: %v", contentRanges)
	}
	if initHeaders.Get("X-Upload-Content-Length") != "48" || initHeaders.Get("X-Upload-Content-Type") != "video/mp4" {
		t.Fatalf("unexpected init headers: %v", initHeaders)
	}
	if initBody.Snippet.Title != "Automatisierung in 30 Sekunden" {
		t.Fatalf("Title = %q", initBody.Snippet.Title)
	}
	if !strings.Contains(initBody.Snippet.Description, "#Shorts") {
		t.Fatalf("Description missing #Shorts: %q", initBody.Snippet.Description)
	}
	if initBody.Snippet.CategoryID != "28" {
		t.Fatalf("CategoryID = %q, want 28", initBody.Snippet.CategoryID)
	}
	if initBody.Status.PrivacyStatus != VisibilityPrivate {
		t.Fatalf("scheduled publish must force privacyStatus=private, got %q", initBody.Status.PrivacyStatus)
	}
	if initBody.Status.PublishAt != scheduledAt.UTC().Format(time.RFC3339) {
		t.Fatalf("PublishAt = %q, want %q", initBody.Status.PublishAt, scheduledAt.UTC().Format(time.RFC3339))
	}
	if len(savedStates) < 2 {
		t.Fatalf("expected resumable attempt states persisted, got %d", len(savedStates))
	}
}

func TestResumableUploadRetryResumesFromServerOffset(t *testing.T) {
	now := time.Date(2026, 12, 13, 14, 0, 0, 0, time.UTC)
	videoBytes := []byte("0123456789abcdefFEDCBA9876543210") // 32 bytes
	tmpFile := filepath.Join(t.TempDir(), "resume.mp4")
	if err := os.WriteFile(tmpFile, videoBytes, 0o600); err != nil {
		t.Fatal(err)
	}

	var (
		initCount int
		putRanges []string
		received  = make([]byte, 32)
		failOnce  = true
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/upload/youtube/v3/videos":
			initCount++
			w.Header().Set("Location", "/upload-session/resume-1")
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodPut && r.URL.Path == "/upload-session/resume-1":
			cr := r.Header.Get("Content-Range")
			putRanges = append(putRanges, cr)
			if cr == "bytes */32" {
				w.Header().Set("Range", "bytes=0-15")
				w.WriteHeader(http.StatusPermanentRedirect)
				return
			}
			chunk, _ := io.ReadAll(r.Body)
			if cr == "bytes 0-15/32" {
				copy(received[0:16], chunk)
				w.Header().Set("Range", "bytes=0-15")
				w.WriteHeader(http.StatusPermanentRedirect)
				return
			}
			if cr == "bytes 16-31/32" && failOnce {
				failOnce = false
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			if cr == "bytes 16-31/32" {
				copy(received[16:32], chunk)
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"id":"resumedID99"}`))
				return
			}
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer srv.Close()

	conn := New(Options{
		UploadBaseURL: srv.URL,
		ChunkSize:     16,
		Now:           func() time.Time { return now },
	})
	future := now.Add(time.Hour)
	acc := publish.Account{
		ID:          uuid.New(),
		Platform:    "youtube",
		Credentials: mustJSON(Credentials{AccessToken: "tok", ExpiresAt: &future}),
	}
	media, _ := json.Marshal(map[string]any{
		"subtitles": map[string]any{"burnedIn": true, "outputVideoPath": tmpFile},
	})
	pc := publish.PostContent{Text: "Resume Test #Shorts", MediaMeta: media}

	// Attempt 1: uploads chunk 1, fails transiently on chunk 2.
	var persistedState json.RawMessage
	ctx1 := publish.WithAttempt(context.Background(), publish.Attempt{
		Number: 1,
		SaveState: func(_ context.Context, st json.RawMessage) error {
			persistedState = append(json.RawMessage(nil), st...)
			return nil
		},
	})
	_, err := conn.Publish(ctx1, acc, pc, "idem-resume")
	if !publish.IsTransient(err) {
		t.Fatalf("attempt 1 expected transient error, got %v", err)
	}
	if len(persistedState) == 0 {
		t.Fatal("expected attempt state to be saved before transient failure")
	}

	// Attempt 2: probes server offset and uploads only chunk 2 (no second init!).
	ctx2 := publish.WithAttempt(context.Background(), publish.Attempt{
		Number: 2,
		State:  persistedState,
		SaveState: func(_ context.Context, st json.RawMessage) error {
			persistedState = append(json.RawMessage(nil), st...)
			return nil
		},
	})
	res, err := conn.Publish(ctx2, acc, pc, "idem-resume")
	if err != nil {
		t.Fatalf("attempt 2 Publish: %v", err)
	}
	if res.ExternalID != "resumedID99" {
		t.Fatalf("ExternalID = %q", res.ExternalID)
	}
	if initCount != 1 {
		t.Fatalf("expected single upload init across retry, got %d", initCount)
	}
	if !bytes.Equal(received, videoBytes) {
		t.Fatalf("final bytes mismatch")
	}
}

func TestFetchMetrics(t *testing.T) {
	now := time.Date(2026, 12, 13, 14, 0, 0, 0, time.UTC)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/youtube/v3/videos" {
			id := r.URL.Query().Get("id")
			if id == "missingVid" {
				_, _ = w.Write([]byte(`{"items":[]}`))
				return
			}
			_, _ = w.Write([]byte(`{"items":[{"id":"vid123","statistics":{"viewCount":"15420","likeCount":"890","commentCount":"42"}}]}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	conn := New(Options{APIBaseURL: srv.URL, Now: func() time.Time { return now }})
	future := now.Add(time.Hour)
	acc := publish.Account{
		ID:          uuid.New(),
		Platform:    "youtube",
		Credentials: mustJSON(Credentials{AccessToken: "tok", ExpiresAt: &future}),
	}

	m, err := conn.FetchMetrics(context.Background(), acc, "vid123")
	if err != nil {
		t.Fatalf("FetchMetrics: %v", err)
	}
	if m.Impressions == nil || *m.Impressions != 15420 || m.Likes == nil || *m.Likes != 890 || m.Comments == nil || *m.Comments != 42 {
		t.Fatalf("unexpected metrics: %+v", m)
	}
	var raw map[string]any
	if err := json.Unmarshal(m.Raw, &raw); err != nil || raw["impressions_metric"] != "views" {
		t.Fatalf("raw missing impressions_metric=views: %s", m.Raw)
	}

	if _, err := conn.FetchMetrics(context.Background(), acc, "missingVid"); publish.ErrorCode(err) != publish.CodeNotFound {
		t.Fatalf("expected CodeNotFound for deleted video, got %v", err)
	}
	if _, err := conn.FetchMetrics(context.Background(), acc, "bad/id"); publish.ErrorCode(err) != publish.CodeNotFound {
		t.Fatalf("expected CodeNotFound for invalid id, got %v", err)
	}
}

func TestVideoURLDownloadNoTruncationAndSizeLimit(t *testing.T) {
	now := time.Date(2026, 12, 13, 14, 0, 0, 0, time.UTC)
	// Exceeds publish.HTTP's default 1 MiB JSON MaxBodyBytes limit.
	payload := bytes.Repeat([]byte("abcd1234"), 192*1024) // 1.5 MiB

	var uploaded int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/media/short.mp4":
			w.Header().Set("Content-Type", "video/mp4")
			_, _ = w.Write(payload)
		case r.Method == http.MethodPost && r.URL.Path == "/upload/youtube/v3/videos":
			w.Header().Set("Location", "/upload-session/big-1")
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodPut && r.URL.Path == "/upload-session/big-1":
			n, _ := io.Copy(io.Discard, r.Body)
			uploaded += n
			if uploaded < int64(len(payload)) {
				w.Header().Set("Range", fmt.Sprintf("bytes=0-%d", uploaded-1))
				w.WriteHeader(http.StatusPermanentRedirect)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"bigVid1"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	future := now.Add(time.Hour)
	acc := publish.Account{
		ID:          uuid.New(),
		Platform:    "youtube",
		Credentials: mustJSON(Credentials{AccessToken: "tok", ExpiresAt: &future}),
	}
	media, _ := json.Marshal(map[string]any{"videoUrl": srv.URL + "/media/short.mp4"})

	conn := New(Options{
		UploadBaseURL: srv.URL,
		ChunkSize:     512 * 1024,
		Now:           func() time.Time { return now },
	})
	res, err := conn.Publish(context.Background(), acc, publish.PostContent{Text: "Big Short #Shorts", MediaMeta: media}, "idem-big")
	if err != nil {
		t.Fatalf("Publish 1.5 MiB URL video: %v", err)
	}
	if res.ExternalID != "bigVid1" || uploaded != int64(len(payload)) {
		t.Fatalf("uploaded=%d want=%d res=%+v", uploaded, len(payload), res)
	}

	// Enforce MaxVideoBytes instead of silently truncating.
	smallConn := New(Options{
		UploadBaseURL: srv.URL,
		MaxVideoBytes: 1024,
		Now:           func() time.Time { return now },
	})
	if _, err := smallConn.Publish(context.Background(), acc, publish.PostContent{Text: "Too Big #Shorts", MediaMeta: media}, "idem-toobig"); publish.ErrorCode(err) != publish.CodeInvalidContent {
		t.Fatalf("expected CodeInvalidContent when video exceeds MaxVideoBytes, got %v", err)
	}
}

func TestUploadRejectsUntrustedLocationHostAndTamperedState(t *testing.T) {
	now := time.Date(2026, 12, 13, 14, 0, 0, 0, time.UTC)
	tmpFile := filepath.Join(t.TempDir(), "short.mp4")
	if err := os.WriteFile(tmpFile, []byte("video-data"), 0o600); err != nil {
		t.Fatal(err)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/upload/youtube/v3/videos" {
			w.Header().Set("Location", "https://evil.example/steal-token")
			w.WriteHeader(http.StatusOK)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	conn := New(Options{UploadBaseURL: srv.URL, Now: func() time.Time { return now }})
	future := now.Add(time.Hour)
	acc := publish.Account{
		ID:          uuid.New(),
		Platform:    "youtube",
		Credentials: mustJSON(Credentials{AccessToken: "secret-tok", ExpiresAt: &future}),
	}
	media, _ := json.Marshal(map[string]any{"videoPath": tmpFile})
	if _, err := conn.Publish(context.Background(), acc, publish.PostContent{Text: "Test #Shorts", MediaMeta: media}, "idem-evil"); publish.ErrorCode(err) != publish.CodeInvalidResponse {
		t.Fatalf("expected CodeInvalidResponse for untrusted Location host, got %v", err)
	}

	// Unit check validateUploadURL for googleapis.com subdomains and scheme downgrade.
	if _, err := validateUploadURL(DefaultUploadBaseURL, "https://upload.googleapis.com/upload/youtube/v3/videos?upload_id=1"); err != nil {
		t.Fatalf("expected googleapis.com subdomain allowed, got %v", err)
	}
	if _, err := validateUploadURL(DefaultUploadBaseURL, "http://www.googleapis.com/upload/youtube/v3/videos"); err == nil {
		t.Fatal("expected http downgrade rejected")
	}
	if _, err := validateUploadURL(DefaultUploadBaseURL, "https://googleapis.com.evil.example/upload"); err == nil {
		t.Fatal("expected lookalike host rejected")
	}
}

func TestAllowedMediaDirPreventsTraversalAndSymlinkEscape(t *testing.T) {
	now := time.Date(2026, 12, 13, 14, 0, 0, 0, time.UTC)
	root := t.TempDir()
	allowed := filepath.Join(root, "media")
	if err := os.MkdirAll(allowed, 0o755); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(root, "secret.txt")
	if err := os.WriteFile(outside, []byte("top-secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	escapeLink := filepath.Join(allowed, "escape.mp4")
	if err := os.Symlink(outside, escapeLink); err != nil {
		t.Fatal(err)
	}

	conn := New(Options{AllowedMediaDir: allowed, Now: func() time.Time { return now }})
	future := now.Add(time.Hour)
	acc := publish.Account{
		ID:          uuid.New(),
		Platform:    "youtube",
		Credentials: mustJSON(Credentials{AccessToken: "tok", ExpiresAt: &future}),
	}

	for _, bad := range []string{outside, "../secret.txt", filepath.Join(allowed, "..", "secret.txt"), escapeLink} {
		media, _ := json.Marshal(map[string]any{"videoPath": bad})
		if _, err := conn.Publish(context.Background(), acc, publish.PostContent{Text: "Test #Shorts", MediaMeta: media}, "idem-bad"); publish.ErrorCode(err) != publish.CodeInvalidContent {
			t.Errorf("path %q expected CodeInvalidContent, got %v", bad, err)
		}
	}
}

func TestScheduledPublishFallsBackToMediaScheduledAtWhenPlannedAtIsPast(t *testing.T) {
	now := time.Date(2026, 12, 13, 14, 0, 0, 0, time.UTC)
	pastPlanned := now.Add(-1 * time.Minute)
	futurePublish := now.Add(24 * time.Hour)

	payload := buildVideoPayload(
		publish.PostContent{
			Text:        "Geplanter Short",
			ScheduledAt: &pastPlanned,
		},
		mediaMetadata{
			ScheduledAt: &futurePublish,
			Description: "Beschreibung ohne Tag",
			Title:       "Titel mit #Shorts",
		},
		Settings{Visibility: VisibilityPublic},
		now,
	)
	if payload.Status.PrivacyStatus != VisibilityPrivate {
		t.Fatalf("PrivacyStatus = %q, want private", payload.Status.PrivacyStatus)
	}
	if payload.Status.PublishAt != futurePublish.UTC().Format(time.RFC3339) {
		t.Fatalf("PublishAt = %q, want %q", payload.Status.PublishAt, futurePublish.UTC().Format(time.RFC3339))
	}
	if !strings.Contains(payload.Snippet.Description, "#Shorts") {
		t.Fatalf("Description missing #Shorts: %q", payload.Snippet.Description)
	}
}

func TestValidateExplicitDescriptionLength(t *testing.T) {
	conn := New(Options{})
	media, _ := json.Marshal(map[string]any{
		"videoPath":   "/tmp/short.mp4",
		"aspectRatio": "9:16",
		"description": strings.Repeat("x", MaxDescriptionLength+10),
	})
	issues := conn.Validate(publish.PostContent{Text: "Kurzer Text", MediaMeta: media})
	found := false
	for _, iss := range issues {
		if iss.Code == publish.IssueTooLong {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected %q for long explicit description, got %+v", publish.IssueTooLong, issues)
	}
}

func TestVideoSourceTypeSeparationPreventsConfusedDeputy(t *testing.T) {
	now := time.Date(2026, 12, 13, 14, 0, 0, 0, time.UTC)
	dir := t.TempDir()
	localFile := filepath.Join(dir, "secret.mp4")
	if err := os.WriteFile(localFile, []byte("secret-bytes"), 0o600); err != nil {
		t.Fatal(err)
	}

	var httpHits int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		httpHits++
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	conn := New(Options{AllowedMediaDir: dir, UploadBaseURL: srv.URL, Now: func() time.Time { return now }})
	future := now.Add(time.Hour)
	acc := publish.Account{
		ID:          uuid.New(),
		Platform:    "youtube",
		Credentials: mustJSON(Credentials{AccessToken: "tok", ExpiresAt: &future}),
	}

	// videoUrl set to a local path MUST NOT read local disk and MUST fail validation & Publish.
	urlAsLocal, _ := json.Marshal(map[string]any{"videoUrl": localFile})
	issues := conn.Validate(publish.PostContent{Text: "Test #Shorts", MediaMeta: urlAsLocal})
	foundInvalid := false
	for _, iss := range issues {
		if iss.Code == IssueMediaInvalid {
			foundInvalid = true
		}
	}
	if !foundInvalid {
		t.Fatalf("expected %q for local path in videoUrl, got %+v", IssueMediaInvalid, issues)
	}
	if _, err := conn.Publish(context.Background(), acc, publish.PostContent{Text: "Test #Shorts", MediaMeta: urlAsLocal}, "idem-1"); publish.ErrorCode(err) != publish.CodeInvalidContent {
		t.Fatalf("expected CodeInvalidContent for local path in videoUrl, got %v", err)
	}

	// videoPath set to an http URL MUST NOT trigger an outbound HTTP request.
	pathAsURL, _ := json.Marshal(map[string]any{"videoPath": srv.URL + "/internal"})
	if _, err := conn.Publish(context.Background(), acc, publish.PostContent{Text: "Test #Shorts", MediaMeta: pathAsURL}, "idem-2"); publish.ErrorCode(err) != publish.CodeInvalidContent {
		t.Fatalf("expected CodeInvalidContent for URL in videoPath, got %v", err)
	}
	if httpHits != 0 {
		t.Fatalf("videoPath must never trigger HTTP requests, got %d hits", httpHits)
	}

	// Explicit description over MaxDescriptionLength must also be rejected in Publish.
	longDesc, _ := json.Marshal(map[string]any{
		"videoPath":   localFile,
		"description": strings.Repeat("d", MaxDescriptionLength+5),
	})
	if _, err := conn.Publish(context.Background(), acc, publish.PostContent{Text: "Kurz", MediaMeta: longDesc}, "idem-3"); publish.ErrorCode(err) != publish.CodeInvalidContent {
		t.Fatalf("expected CodeInvalidContent for oversized meta.Description, got %v", err)
	}
}

func TestAllowedMediaDirSymlinkedBaseAndNoExistenceOracle(t *testing.T) {
	root := t.TempDir()
	realMedia := filepath.Join(root, "real-media")
	if err := os.MkdirAll(realMedia, 0o755); err != nil {
		t.Fatal(err)
	}
	linkMedia := filepath.Join(root, "media-link")
	if err := os.Symlink(realMedia, linkMedia); err != nil {
		t.Fatal(err)
	}
	inside := filepath.Join(realMedia, "ok.mp4")
	if err := os.WriteFile(inside, []byte("vid"), 0o600); err != nil {
		t.Fatal(err)
	}
	outsideExisting := filepath.Join(root, "existing.txt")
	if err := os.WriteFile(outsideExisting, []byte("nope"), 0o600); err != nil {
		t.Fatal(err)
	}
	outsideMissing := filepath.Join(root, "missing.txt")

	conn := New(Options{AllowedMediaDir: linkMedia})
	// Both symlinked logical path and canonical path inside AllowedMediaDir succeed.
	if _, err := conn.resolveLocalVideoPath(filepath.Join(linkMedia, "ok.mp4")); err != nil {
		t.Fatalf("logical path inside symlinked AllowedMediaDir failed: %v", err)
	}
	if _, err := conn.resolveLocalVideoPath(inside); err != nil {
		t.Fatalf("canonical path inside symlinked AllowedMediaDir failed: %v", err)
	}
	// Existing and non-existing files outside AllowedMediaDir must produce identical errors (no existence oracle).
	_, errExist := conn.resolveLocalVideoPath(outsideExisting)
	_, errMiss := conn.resolveLocalVideoPath(outsideMissing)
	if errExist == nil || errMiss == nil || errExist.Error() != errMiss.Error() {
		t.Fatalf("existence oracle detected: exist=%v miss=%v", errExist, errMiss)
	}
}

func TestRangeParsingTagsAndUploadURLHardening(t *testing.T) {
	if n, ok := parseResumeRange("bytes=0-15"); !ok || n != 16 {
		t.Fatalf("parseResumeRange(bytes=0-15) = (%d, %v)", n, ok)
	}
	for _, bad := range []string{"", "invalid", "bytes=5-15", "bytes=0-abc", "bytes=0--1"} {
		if n, ok := parseResumeRange(bad); ok {
			t.Errorf("parseResumeRange(%q) unexpectedly succeeded with %d", bad, n)
		}
	}
	if _, err := validateUploadURL(DefaultUploadBaseURL, "https://user:pass@www.googleapis.com/upload"); err == nil {
		t.Fatal("expected userinfo in upload URL rejected")
	}

	tags := collectTags([]string{"<script>", "go>lang", strings.Repeat("a", 300), strings.Repeat("b", 300)}, []string{"#shorts", "video"})
	joined := strings.Join(tags, ",")
	if strings.ContainsAny(joined, "<>") {
		t.Fatalf("tags must not contain angle brackets: %v", tags)
	}
	if len([]rune(joined)) > maxTotalTagsRunes {
		t.Fatalf("tags exceed %d runes: %d", maxTotalTagsRunes, len([]rune(joined)))
	}
	if len(tags) == 0 || tags[0] != "Shorts" {
		t.Fatalf("expected Shorts preserved in tags: %v", tags)
	}
}
