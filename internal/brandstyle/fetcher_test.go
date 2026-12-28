package brandstyle

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image/color"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/netguard"
)

type stubAccountResolver struct {
	accounts []AccountRecord
}

func (s stubAccountResolver) ListAccounts(context.Context) ([]AccountRecord, error) {
	return s.accounts, nil
}

func (s stubAccountResolver) ResolveAccount(_ context.Context, id uuid.UUID) (AccountRecord, error) {
	for _, a := range s.accounts {
		if a.ID == id {
			return a, nil
		}
	}
	return AccountRecord{}, errors.New("account not found")
}

func TestFetchInstagram_BearerOnlyAndDownloadsImages(t *testing.T) {
	secret := "ig-super-secret-token-xyz"
	imgBytes := makeSolidPNG(t, 400, 500, color.RGBA{R: 120, G: 160, B: 200, A: 255}, false)

	var cdnAuthSeen atomic.Bool
	cdnSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			cdnAuthSeen.Store(true)
		}
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(imgBytes)
	}))
	defer cdnSrv.Close()

	var apiCalled atomic.Bool
	apiSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		apiCalled.Store(true)
		if r.URL.Path == "/v24.0/178414000000" {
			_ = json.NewEncoder(w).Encode(map[string]any{"username": "zenitbrand"})
			return
		}
		if r.URL.Path != "/v24.0/178414000000/media" {
			t.Errorf("unexpected path: %s", r.URL.Path)
		}
		if strings.Contains(r.URL.RawQuery, secret) {
			t.Errorf("secret leaked in URL query: %s", r.URL.RawQuery)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer "+secret {
			t.Errorf("expected Bearer auth header, got %q", got)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": []map[string]any{
				{
					"id":             "m1",
					"caption":        "Neuer Look für dich! ✨ #Style",
					"media_type":     "IMAGE",
					"media_url":      cdnSrv.URL + "/1.png",
					"timestamp":      "2026-12-10T10:00:00+0000",
					"like_count":     150,
					"comments_count": 12,
					"permalink":      "https://instagram.com/p/m1",
				},
				{
					"id":             "m2",
					"caption":        "Reel Preview #Video",
					"media_type":     "VIDEO",
					"media_url":      cdnSrv.URL + "/video.mp4",
					"thumbnail_url":  cdnSrv.URL + "/thumb.png",
					"timestamp":      "2026-12-09T10:00:00+0000",
					"like_count":     300,
					"comments_count": 20,
					"permalink":      "https://instagram.com/reel/m2",
				},
				{
					"id":             "m3",
					"caption":        "Karussell",
					"media_type":     "CAROUSEL_ALBUM",
					"media_url":      cdnSrv.URL + "/c1.png",
					"timestamp":      "2026-12-08T10:00:00+0000",
					"like_count":     90,
					"comments_count": 4,
				},
			},
		})
	}))
	defer apiSrv.Close()

	igID := uuid.New()
	svc := NewService(Options{
		Accounts: stubAccountResolver{accounts: []AccountRecord{
			{
				ID:          igID,
				Platform:    "meta",
				DisplayName: "ZenitCast IG",
				Status:      "connected",
				Settings:    json.RawMessage(`{"target":"instagram","instagramUserId":"178414000000","instagramUsername":"zenitcast"}`),
				Credentials: json.RawMessage(fmt.Sprintf(`{"pageAccessToken":%q}`, secret)),
			},
		}},
		GraphBaseURL: apiSrv.URL,
		HTTPClient:   apiSrv.Client(),
		Now:          func() time.Time { return time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC) },
	})

	profile, err := svc.ImportFromAccount(context.Background(), ImportRequest{
		AccountID: &igID,
		Limit:     10,
	})
	if err != nil {
		t.Fatalf("ImportFromAccount failed: %v", err)
	}
	if !apiCalled.Load() {
		t.Fatal("expected Instagram API to be called")
	}
	if cdnAuthSeen.Load() {
		t.Fatal("Authorization header must NOT be sent to CDN image URLs")
	}
	if profile.SourcePlatform != "instagram" || profile.SourceHandle != "zenitcast" {
		t.Fatalf("unexpected source metadata: %+v", profile)
	}
	if profile.SampleCount != 3 || profile.AnalyzedImages != 3 {
		t.Fatalf("expected 3 samples & 3 analyzed images, got %d / %d", profile.SampleCount, profile.AnalyzedImages)
	}
	if profile.PreferredAspectRatio != "4:5" {
		t.Fatalf("expected 4:5 aspect ratio, got %q", profile.PreferredAspectRatio)
	}
	if profile.PreferredMediaKind != "video" {
		t.Fatalf("expected video to lead by engagement, got %q", profile.PreferredMediaKind)
	}
}

func TestFetchFacebookPage_BearerOnly(t *testing.T) {
	secret := "fb-page-secret-999"
	imgBytes := makeSolidPNG(t, 400, 300, color.RGBA{R: 90, G: 130, B: 170, A: 255}, false)

	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v24.0/123456/posts":
			if strings.Contains(r.URL.RawQuery, secret) {
				t.Errorf("secret leaked in URL query: %s", r.URL.RawQuery)
			}
			if r.Header.Get("Authorization") != "Bearer "+secret {
				t.Errorf("expected Bearer header, got %q", r.Header.Get("Authorization"))
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": []map[string]any{
					{
						"id":            "fb1",
						"message":       "Hallo Facebook! #Neuigkeiten",
						"created_time":  "2026-12-10T10:00:00+0000",
						"permalink_url": "https://facebook.com/fb1",
						"full_picture":  "https://" + r.Host + "/pic.png",
					},
				},
			})
		case "/pic.png":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(imgBytes)
		default:
			t.Errorf("unexpected path: %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	fb := newFetcher(srv.Client(), srv.URL)
	posts, source, handle, err := fb.FetchPosts(context.Background(), AccountRecord{
		Platform:    "meta",
		DisplayName: "Zenit Page",
		Settings:    json.RawMessage(`{"target":"page","pageId":"123456","pageName":"ZenitCast Page"}`),
		Credentials: json.RawMessage(fmt.Sprintf(`{"accessToken":%q}`, secret)),
	}, 5)
	if err != nil {
		t.Fatalf("FetchPosts failed: %v", err)
	}
	if source != "facebook" || handle != "ZenitCast Page" {
		t.Fatalf("unexpected source/handle: %q / %q", source, handle)
	}
	if len(posts) != 1 || len(posts[0].ImageBytes) == 0 {
		t.Fatalf("expected 1 post with downloaded image, got %+v", posts)
	}
}

func TestFetchBluesky_BearerOnly(t *testing.T) {
	secret := "bsky-jwt-secret-abc"
	imgBytes := makeSolidPNG(t, 640, 360, color.RGBA{R: 150, G: 110, B: 80, A: 255}, false)

	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/xrpc/app.bsky.feed.getAuthorFeed":
			if strings.Contains(r.URL.RawQuery, secret) {
				t.Errorf("secret leaked in URL query: %s", r.URL.RawQuery)
			}
			if r.Header.Get("Authorization") != "Bearer "+secret {
				t.Errorf("expected Bearer header, got %q", r.Header.Get("Authorization"))
			}
			if r.URL.Query().Get("actor") != "did:plc:zenit123" {
				t.Errorf("unexpected actor: %s", r.URL.Query().Get("actor"))
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"feed": []map[string]any{
					{
						"post": map[string]any{
							"uri":    "at://did:plc:zenit123/app.bsky.feed.post/3kxyz",
							"author": map[string]any{"handle": "zenit.bsky.social"},
							"record": map[string]any{
								"text":      "Neuer Post auf Bluesky! #IndieDev",
								"createdAt": "2026-12-15T12:00:00Z",
							},
							"embed": map[string]any{
								"$type": "app.bsky.embed.images#view",
								"images": []map[string]any{
									{"thumb": "https://" + r.Host + "/img.png"},
								},
							},
							"likeCount":  42,
							"replyCount": 6,
						},
					},
				},
			})
		case "/img.png":
			_, _ = w.Write(imgBytes)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	f := newFetcher(srv.Client(), "")
	posts, source, handle, err := f.FetchPosts(context.Background(), AccountRecord{
		Platform:    "bluesky",
		DisplayName: "Zenit Bluesky",
		Settings:    json.RawMessage(fmt.Sprintf(`{"serviceUrl":%q,"handle":"zenit.bsky.social"}`, srv.URL)),
		Credentials: json.RawMessage(fmt.Sprintf(`{"did":"did:plc:zenit123","accessJwt":%q}`, secret)),
	}, 5)
	if err != nil {
		t.Fatalf("FetchPosts failed: %v", err)
	}
	if source != "bluesky" || handle != "zenit.bsky.social" {
		t.Fatalf("unexpected source/handle: %q / %q", source, handle)
	}
	if len(posts) != 1 || posts[0].MediaType != "image" || len(posts[0].ImageBytes) == 0 {
		t.Fatalf("unexpected posts: %+v", posts)
	}
	if !strings.Contains(posts[0].Permalink, "bsky.app/profile/zenit.bsky.social/post/3kxyz") {
		t.Fatalf("unexpected permalink: %q", posts[0].Permalink)
	}
}

func TestFetchMastodon_BearerAndHTMLStrip(t *testing.T) {
	secret := "masto-token-secret-777"
	imgBytes := makeSolidPNG(t, 400, 400, color.RGBA{R: 70, G: 180, B: 140, A: 255}, false)

	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/accounts/verify_credentials":
			if r.Header.Get("Authorization") != "Bearer "+secret {
				t.Errorf("expected Bearer header, got %q", r.Header.Get("Authorization"))
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":       "42",
				"username": "zenitcast",
				"acct":     "zenitcast",
			})
		case "/api/v1/accounts/42/statuses":
			if strings.Contains(r.URL.RawQuery, secret) {
				t.Errorf("secret leaked in URL query: %s", r.URL.RawQuery)
			}
			if r.URL.Query().Get("exclude_replies") != "true" {
				t.Errorf("expected exclude_replies=true, got %s", r.URL.RawQuery)
			}
			if r.Header.Get("Authorization") != "Bearer "+secret {
				t.Errorf("expected Bearer header, got %q", r.Header.Get("Authorization"))
			}
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{
					"id":               "st1",
					"content":          "<p>Hallo &amp; willkommen!<br>#Fediverse #OpenSource</p>",
					"url":              "https://masto.example/@zenitcast/st1",
					"created_at":       "2026-12-16T08:30:00Z",
					"favourites_count": 19,
					"replies_count":    3,
					"media_attachments": []map[string]any{
						{"type": "image", "preview_url": "https://" + r.Host + "/m.png"},
					},
				},
			})
		case "/m.png":
			_, _ = w.Write(imgBytes)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	f := newFetcher(srv.Client(), "")
	posts, source, handle, err := f.FetchPosts(context.Background(), AccountRecord{
		Platform:    "mastodon",
		DisplayName: "Zenit Mastodon",
		Settings:    json.RawMessage(fmt.Sprintf(`{"instanceUrl":%q}`, srv.URL)),
		Credentials: json.RawMessage(fmt.Sprintf(`{"accessToken":%q}`, secret)),
	}, 5)
	if err != nil {
		t.Fatalf("FetchPosts failed: %v", err)
	}
	if source != "mastodon" || handle != "zenitcast" {
		t.Fatalf("unexpected source/handle: %q / %q", source, handle)
	}
	if len(posts) != 1 || posts[0].Caption != "Hallo & willkommen!\n#Fediverse #OpenSource" {
		t.Fatalf("unexpected stripped caption: %+v", posts)
	}
	if len(posts[0].ImageBytes) == 0 {
		t.Fatal("expected image bytes downloaded")
	}
}

func TestFetcher_ImageDownloadCapAndSecretRedaction(t *testing.T) {
	secret := "ultra-secret-token-401"
	imgBytes := makeSolidPNG(t, 64, 64, color.RGBA{R: 100, G: 150, B: 200, A: 255}, false)

	var imgHits atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/v24.0/igcap/media":
			items := make([]map[string]any, 0, 15)
			for i := 0; i < 15; i++ {
				items = append(items, map[string]any{
					"id":         fmt.Sprintf("m%d", i),
					"caption":    "Post",
					"media_type": "IMAGE",
					"media_url":  fmt.Sprintf("https://%s/img/%d.png", r.Host, i),
				})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"data": items})
		case strings.HasPrefix(r.URL.Path, "/img/"):
			imgHits.Add(1)
			_, _ = w.Write(imgBytes)
		case r.URL.Path == "/v24.0/ig401/media":
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = fmt.Fprintf(w, `{"error":{"message":"Invalid token %s"}}`, secret)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	f := newFetcher(srv.Client(), srv.URL)
	posts, _, _, err := f.FetchPosts(context.Background(), AccountRecord{
		Platform:    "meta",
		Settings:    json.RawMessage(`{"target":"instagram","instagramUserId":"igcap"}`),
		Credentials: json.RawMessage(`{"pageAccessToken":"ok-token"}`),
	}, 20)
	if err != nil {
		t.Fatalf("FetchPosts failed: %v", err)
	}
	if len(posts) != 15 {
		t.Fatalf("expected 15 posts, got %d", len(posts))
	}
	if imgHits.Load() != MaxDownloadedImages {
		t.Fatalf("expected image downloads capped at %d, got %d", MaxDownloadedImages, imgHits.Load())
	}

	_, _, _, err = f.FetchPosts(context.Background(), AccountRecord{
		Platform:    "meta",
		Settings:    json.RawMessage(`{"target":"instagram","instagramUserId":"ig401"}`),
		Credentials: json.RawMessage(fmt.Sprintf(`{"accessToken":%q}`, secret)),
	}, 5)
	if err == nil {
		t.Fatal("expected error on HTTP 401")
	}
	if strings.Contains(err.Error(), secret) {
		t.Fatalf("secret leaked in error message: %v", err)
	}
	if !strings.Contains(err.Error(), "[REDACTED]") {
		t.Fatalf("expected redacted placeholder in error message: %v", err)
	}
}

func TestFetcher_NetguardBlocksLoopbackWithoutTestClient(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("loopback server must NOT be reached when using guarded client")
		_, _ = w.Write([]byte(`{"data":[]}`))
	}))
	defer srv.Close()

	// HTTPClient is nil -> production netguard client must block 127.0.0.1.
	igID := uuid.New()
	svc := NewService(Options{
		Accounts: stubAccountResolver{accounts: []AccountRecord{
			{
				ID:          igID,
				Platform:    "meta",
				Settings:    json.RawMessage(`{"target":"instagram","instagramUserId":"123"}`),
				Credentials: json.RawMessage(`{"accessToken":"tok"}`),
			},
		}},
		GraphBaseURL: srv.URL,
	})

	_, err := svc.ImportFromAccount(context.Background(), ImportRequest{AccountID: &igID})
	if err == nil {
		t.Fatal("expected netguard to block loopback address")
	}
	if !strings.Contains(err.Error(), netguard.ErrBlocked.Error()) {
		t.Fatalf("expected %q in error, got: %v", netguard.ErrBlocked, err)
	}
}

func TestFetcher_MissingCredentialsAndUnsupportedPlatform(t *testing.T) {
	f := newFetcher(http.DefaultClient, "https://graph.facebook.com")

	_, _, _, err := f.FetchPosts(context.Background(), AccountRecord{
		Platform:    "meta",
		Settings:    json.RawMessage(`{"target":"instagram","instagramUserId":"123"}`),
		Credentials: json.RawMessage(`{}`),
	}, 5)
	if err == nil || !strings.Contains(err.Error(), "Access-Token") {
		t.Fatalf("expected German missing-token error, got %v", err)
	}

	_, _, _, err = f.FetchPosts(context.Background(), AccountRecord{
		Platform: "tiktok",
	}, 5)
	if err == nil || !strings.Contains(err.Error(), "nicht unterstützt") {
		t.Fatalf("expected German unsupported-platform error, got %v", err)
	}
}

func TestService_ListEligibleAccountsSortsInstagramFirst(t *testing.T) {
	fbID := uuid.New()
	bskyID := uuid.New()
	mastoID := uuid.New()
	igID := uuid.New()
	discordID := uuid.New()

	svc := NewService(Options{
		Accounts: stubAccountResolver{accounts: []AccountRecord{
			{ID: mastoID, Platform: "mastodon", DisplayName: "Mastodon", Status: "connected", Settings: json.RawMessage(`{"username":"masto"}`)},
			{ID: fbID, Platform: "meta", DisplayName: "Facebook Page", Status: "connected", Settings: json.RawMessage(`{"target":"page","pageName":"Zenit FB"}`)},
			{ID: discordID, Platform: "discord", DisplayName: "Discord", Status: "connected"},
			{ID: bskyID, Platform: "bluesky", DisplayName: "Bluesky", Status: "connected", Settings: json.RawMessage(`{"handle":"zenit.bsky.social"}`)},
			{ID: igID, Platform: "meta", DisplayName: "Instagram", Status: "connected", Settings: json.RawMessage(`{"target":"instagram","instagramUsername":"@zenitcast"}`)},
		}},
	})

	list, err := svc.ListEligibleAccounts(context.Background())
	if err != nil {
		t.Fatalf("ListEligibleAccounts failed: %v", err)
	}
	if len(list) != 4 {
		t.Fatalf("expected 4 eligible accounts (discord excluded), got %d: %+v", len(list), list)
	}
	if list[0].ID != igID || !list[0].Recommended || list[0].Target != "instagram" || list[0].Handle != "zenitcast" {
		t.Fatalf("expected Instagram account first and recommended, got %+v", list[0])
	}
	if list[1].ID != fbID {
		t.Fatalf("expected Facebook page second, got %+v", list[1])
	}
}

func TestService_ImportFromAccount_ManualFallback(t *testing.T) {
	svc := NewService(Options{})

	if _, err := svc.ImportFromAccount(context.Background(), ImportRequest{}); err == nil {
		t.Fatal("expected error when neither account nor manual input provided")
	}

	profile, err := svc.ImportFromAccount(context.Background(), ImportRequest{
		ManualCaptions: []string{"Zeig deinen Workflow! #Dev"},
		StyleNotes:     "Minimalistisch",
	})
	if err != nil {
		t.Fatalf("manual import failed: %v", err)
	}
	if profile.SourcePlatform != "manual" || profile.SampleCount != 1 {
		t.Fatalf("unexpected manual profile: %+v", profile)
	}
}

func TestFetcher_ResilienceEdgeCases(t *testing.T) {
	t.Run("malformed settings JSON returns German error", func(t *testing.T) {
		f := newFetcher(http.DefaultClient, "https://graph.facebook.com")
		for _, tc := range []struct {
			platform string
			want     string
		}{
			{"meta", "Meta-Kontoeinstellungen"},
			{"bluesky", "Bluesky-Kontoeinstellungen"},
			{"mastodon", "Mastodon-Kontoeinstellungen"},
		} {
			_, _, _, err := f.FetchPosts(context.Background(), AccountRecord{
				Platform: tc.platform,
				Settings: json.RawMessage(`{broken`),
			}, 5)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("%s: got %v, want containing %q", tc.platform, err, tc.want)
			}
		}
	})

	t.Run("invalid Mastodon and Bluesky base URLs rejected", func(t *testing.T) {
		f := newFetcher(http.DefaultClient, "https://graph.facebook.com")
		_, _, _, err := f.FetchPosts(context.Background(), AccountRecord{
			Platform:    "mastodon",
			Settings:    json.RawMessage(`{"instanceUrl":"ftp://masto.example"}`),
			Credentials: json.RawMessage(`{"accessToken":"tok"}`),
		}, 5)
		if err == nil || !strings.Contains(err.Error(), "Instanz-URL ungültig") {
			t.Errorf("mastodon invalid URL: got %v", err)
		}
		_, _, _, err = f.FetchPosts(context.Background(), AccountRecord{
			Platform:    "bluesky",
			Settings:    json.RawMessage(`{"serviceUrl":"not-a-url","handle":"alice.bsky.social"}`),
			Credentials: json.RawMessage(`{"accessJwt":"tok"}`),
		}, 5)
		if err == nil || !strings.Contains(err.Error(), "Service-URL ungültig") {
			t.Errorf("bluesky invalid URL: got %v", err)
		}
	})

	t.Run("large HTTP 401 body reports access denied and truncates UTF-8 safely", func(t *testing.T) {
		secret := "token-leak-check"
		bigErr := strings.Repeat("ä", 200) + " " + secret + " " + strings.Repeat("ü", 200)
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(bigErr))
		}))
		defer srv.Close()

		f := newFetcher(srv.Client(), srv.URL)
		_, _, _, err := f.FetchPosts(context.Background(), AccountRecord{
			Platform:    "meta",
			Settings:    json.RawMessage(`{"target":"instagram","instagramUserId":"123"}`),
			Credentials: json.RawMessage(fmt.Sprintf(`{"accessToken":%q}`, secret)),
		}, 5)
		if err == nil || !strings.Contains(err.Error(), "HTTP 401") {
			t.Fatalf("expected HTTP 401 error, got %v", err)
		}
		if strings.Contains(err.Error(), secret) {
			t.Fatalf("secret leaked: %v", err)
		}
		if !strings.Contains(err.Error(), "[REDACTED]") {
			t.Fatalf("expected [REDACTED], got %v", err)
		}
		if !utf8.ValidString(err.Error()) {
			t.Fatalf("truncated error is not valid UTF-8: %q", err.Error())
		}
	})

	t.Run("JSON content-length fast-fail", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Length", strconv.Itoa(MaxJSONBytes+100))
			w.WriteHeader(http.StatusOK)
		}))
		defer srv.Close()

		f := newFetcher(srv.Client(), srv.URL)
		var dst map[string]any
		err := f.getJSON(context.Background(), srv.URL+"/data", "", &dst)
		if err == nil || !strings.Contains(err.Error(), "4 MiB") {
			t.Fatalf("expected 4 MiB limit error, got %v", err)
		}
	})

	t.Run("HTML image response does not consume download cap and respects cancel", func(t *testing.T) {
		imgBytes := makeSolidPNG(t, 64, 64, color.RGBA{R: 100, G: 150, B: 200, A: 255}, false)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/html" {
				w.Header().Set("Content-Type", "text/html; charset=utf-8")
				_, _ = w.Write([]byte("<html>error</html>"))
				return
			}
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(imgBytes)
		}))
		defer srv.Close()

		f := newFetcher(srv.Client(), srv.URL)
		posts := make([]FetchedPost, 0, MaxDownloadedImages+1)
		posts = append(posts, FetchedPost{ID: "html-0", ImageURL: srv.URL + "/html"})
		for i := 0; i < MaxDownloadedImages; i++ {
			posts = append(posts, FetchedPost{ID: fmt.Sprintf("img-%d", i), ImageURL: srv.URL + "/img.png"})
		}
		f.downloadImages(context.Background(), posts)
		if len(posts[0].ImageBytes) != 0 {
			t.Fatal("HTML response must not be stored as image bytes")
		}
		if len(posts[MaxDownloadedImages].ImageBytes) == 0 {
			t.Fatal("HTML response wrongly consumed a MaxDownloadedImages slot")
		}

		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		cancelled := []FetchedPost{{ID: "c1", ImageURL: srv.URL + "/img.png"}}
		f.downloadImages(ctx, cancelled)
		if len(cancelled[0].ImageBytes) != 0 {
			t.Fatal("expected cancelled context to skip image download")
		}
	})

	t.Run("https required for base URL and bearer requests", func(t *testing.T) {
		if _, err := normalizeBaseURL("http://masto.example"); err == nil {
			t.Fatal("normalizeBaseURL must reject http://")
		}
		f := newFetcher(http.DefaultClient, "https://graph.facebook.com")
		var dst map[string]any
		if err := f.getJSON(context.Background(), "http://example.com/api", "secret", &dst); err == nil {
			t.Fatal("getJSON with bearerToken must reject http://")
		}
	})

	t.Run("CheckRedirect refuses https to http downgrade", func(t *testing.T) {
		c := NewGuardedHTTPClient(5 * time.Second)
		origReq, _ := http.NewRequest(http.MethodGet, "https://example.com/start", nil)
		nextReq, _ := http.NewRequest(http.MethodGet, "http://example.com/downgrade", nil)
		if err := c.CheckRedirect(nextReq, []*http.Request{origReq}); err == nil {
			t.Fatal("expected CheckRedirect to refuse https->http downgrade")
		}
		okReq, _ := http.NewRequest(http.MethodGet, "https://other.example/ok", nil)
		okReq.Header.Set("Authorization", "Bearer secret")
		if err := c.CheckRedirect(okReq, []*http.Request{origReq}); err != nil {
			t.Fatalf("unexpected error on https->https redirect: %v", err)
		}
		if okReq.Header.Get("Authorization") != "" {
			t.Fatal("expected Authorization header stripped on cross-origin redirect")
		}
	})

	t.Run("getJSON preserves context.Canceled and context.DeadlineExceeded", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			<-r.Context().Done()
		}))
		defer srv.Close()
		f := newFetcher(srv.Client(), srv.URL)
		var dst map[string]any

		canceledCtx, cancel := context.WithCancel(context.Background())
		cancel()
		if err := f.getJSON(canceledCtx, srv.URL+"/slow", "", &dst); !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v", err)
		}

		deadlineCtx, cancelDeadline := context.WithTimeout(context.Background(), 20*time.Millisecond)
		defer cancelDeadline()
		if err := f.getJSON(deadlineCtx, srv.URL+"/slow", "", &dst); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("expected context.DeadlineExceeded, got %v", err)
		}
	})

	t.Run("image download attempt cap stops after 2x MaxDownloadedImages", func(t *testing.T) {
		var hits atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			hits.Add(1)
			w.WriteHeader(http.StatusInternalServerError)
		}))
		defer srv.Close()

		f := newFetcher(srv.Client(), srv.URL)
		posts := make([]FetchedPost, MaxDownloadedImages*3)
		for i := range posts {
			posts[i] = FetchedPost{ID: fmt.Sprintf("fail-%d", i), ImageURL: srv.URL + "/fail.png"}
		}
		f.downloadImages(context.Background(), posts)
		if got, want := int(hits.Load()), MaxDownloadedImages*2; got != want {
			t.Fatalf("download attempts = %d, want %d", got, want)
		}
	})

	t.Run("manual captions and style notes sanitized and malformed account settings skipped", func(t *testing.T) {
		many := make([]string, 80)
		for i := range many {
			many[i] = strings.Repeat("ä", 5000)
		}
		caps := sanitizeManualCaptions(many)
		if len(caps) != maxManualCaptions {
			t.Fatalf("captions len = %d, want %d", len(caps), maxManualCaptions)
		}
		if utf8.RuneCountInString(caps[0]) != maxManualCaptionRunes {
			t.Fatalf("caption runes = %d, want %d", utf8.RuneCountInString(caps[0]), maxManualCaptionRunes)
		}
		notes := sanitizeStyleNotes("Zeile 1\n\x00\tZeile 2   " + strings.Repeat("x", 2500))
		if strings.ContainsAny(notes, "\n\r\t\x00") {
			t.Fatalf("style notes still contain control chars: %q", notes)
		}
		if utf8.RuneCountInString(notes) != maxStyleNotesRunes {
			t.Fatalf("style notes runes = %d, want %d", utf8.RuneCountInString(notes), maxStyleNotesRunes)
		}
		if _, ok := toStyleImportAccount(AccountRecord{ID: uuid.New(), Platform: "meta", Settings: json.RawMessage(`{bad`)}); ok {
			t.Fatal("malformed meta settings must be skipped")
		}
		if _, ok := toStyleImportAccount(AccountRecord{ID: uuid.New(), Platform: "bluesky", Settings: json.RawMessage(`{bad`)}); ok {
			t.Fatal("malformed bluesky settings must be skipped")
		}
		if _, ok := toStyleImportAccount(AccountRecord{ID: uuid.New(), Platform: "mastodon", Settings: json.RawMessage(`{bad`)}); ok {
			t.Fatal("malformed mastodon settings must be skipped")
		}
	})
}

func TestFetchInstagram_CarouselChildrenAndReels(t *testing.T) {
	img1 := makeSolidPNG(t, 120, 120, color.RGBA{R: 200, G: 80, B: 80, A: 255}, false)
	img2 := makeSolidPNG(t, 120, 120, color.RGBA{R: 80, G: 200, B: 80, A: 255}, false)
	img3 := makeSolidPNG(t, 120, 120, color.RGBA{R: 80, G: 80, B: 200, A: 255}, false)

	cdnSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		switch r.URL.Path {
		case "/slide1.png":
			_, _ = w.Write(img1)
		case "/slide2-thumb.png":
			_, _ = w.Write(img2)
		case "/slide3.png", "/slide4.png":
			_, _ = w.Write(img3)
		case "/reel-thumb.png", "/vid-thumb.png":
			_, _ = w.Write(img1)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer cdnSrv.Close()

	var gotFields string
	apiSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotFields = r.URL.Query().Get("fields")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": []map[string]any{
				{
					"id":         "c1",
					"caption":    "Carousel post",
					"media_type": "CAROUSEL_ALBUM",
					"like_count": 50,
					"children": map[string]any{
						"data": []map[string]any{
							{"id": "ch1", "media_type": "IMAGE", "media_url": cdnSrv.URL + "/slide1.png"},
							{"id": "ch2", "media_type": "VIDEO", "media_url": cdnSrv.URL + "/slide2.mp4", "thumbnail_url": cdnSrv.URL + "/slide2-thumb.png"},
							{"id": "ch3", "media_type": "IMAGE", "media_url": cdnSrv.URL + "/slide3.png"},
							{"id": "ch4", "media_type": "IMAGE", "media_url": cdnSrv.URL + "/slide4.png"},
							{"id": "ch5", "media_type": "IMAGE", "media_url": cdnSrv.URL + "/slide1.png"}, // duplicate of primary
						},
					},
				},
				{
					"id":                 "r1",
					"caption":            "Reel post",
					"media_type":         "VIDEO",
					"media_product_type": "REELS",
					"media_url":          cdnSrv.URL + "/reel.mp4",
					"thumbnail_url":      cdnSrv.URL + "/reel-thumb.png",
					"like_count":         120,
				},
				{
					"id":                 "v1",
					"caption":            "Regular video",
					"media_type":         "VIDEO",
					"media_product_type": "FEED",
					"media_url":          cdnSrv.URL + "/vid.mp4",
					"thumbnail_url":      cdnSrv.URL + "/vid-thumb.png",
					"like_count":         30,
				},
			},
		})
	}))
	defer apiSrv.Close()

	f := newFetcher(apiSrv.Client(), apiSrv.URL)
	posts, _, _, err := f.FetchPosts(context.Background(), AccountRecord{
		Platform:    "meta",
		Settings:    json.RawMessage(`{"target":"instagram","instagramUserId":"12345"}`),
		Credentials: json.RawMessage(`{"accessToken":"tok"}`),
	}, 10)
	if err != nil {
		t.Fatalf("FetchPosts failed: %v", err)
	}
	wantFields := "id,caption,media_type,media_product_type,media_url,thumbnail_url,timestamp,like_count,comments_count,permalink,children{id,media_type,media_url,thumbnail_url}"
	if gotFields != wantFields {
		t.Fatalf("fields = %q, want %q", gotFields, wantFields)
	}
	if len(posts) != 3 {
		t.Fatalf("expected 3 posts, got %d", len(posts))
	}

	car := posts[0]
	if car.SlideCount != 5 {
		t.Fatalf("carousel SlideCount = %d, want 5", car.SlideCount)
	}
	if car.ImageURL != cdnSrv.URL+"/slide1.png" {
		t.Fatalf("carousel primary ImageURL = %q, want %q", car.ImageURL, cdnSrv.URL+"/slide1.png")
	}
	if len(car.ExtraImageURLs) != 3 ||
		car.ExtraImageURLs[0] != cdnSrv.URL+"/slide2-thumb.png" ||
		car.ExtraImageURLs[1] != cdnSrv.URL+"/slide3.png" ||
		car.ExtraImageURLs[2] != cdnSrv.URL+"/slide4.png" {
		t.Fatalf("unexpected ExtraImageURLs: %#v", car.ExtraImageURLs)
	}
	if len(car.ImageBytes) == 0 {
		t.Fatal("expected carousel primary ImageBytes downloaded")
	}
	if len(car.ExtraImages) != 3 || len(car.ExtraImages[0]) == 0 {
		t.Fatalf("expected 3 extra carousel slides downloaded, got %d", len(car.ExtraImages))
	}

	reel := posts[1]
	if !reel.IsReel {
		t.Fatalf("expected reel IsReel=true, got false: %+v", reel)
	}
	vid := posts[2]
	if vid.IsReel {
		t.Fatalf("expected regular video IsReel=false, got true: %+v", vid)
	}
}

func TestDownloadImages_EngagementAndMediaDiversity(t *testing.T) {
	imgBytes := makeSolidPNG(t, 48, 48, color.RGBA{R: 100, G: 120, B: 140, A: 255}, false)
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(imgBytes)
	}))
	defer srv.Close()

	// 15 high-engagement images followed by 1 lower-engagement carousel and 1 video.
	posts := make([]FetchedPost, 0, 17)
	for i := 0; i < 15; i++ {
		posts = append(posts, FetchedPost{
			ID:        fmt.Sprintf("img-%d", i),
			MediaType: "image",
			ImageURL:  fmt.Sprintf("%s/img-%d.png", srv.URL, i),
			Likes:     int64(100 + i),
		})
	}
	posts = append(posts,
		FetchedPost{
			ID:             "car-top",
			MediaType:      "carousel",
			ImageURL:       srv.URL + "/car.png",
			ExtraImageURLs: []string{srv.URL + "/car-extra.png"},
			Likes:          10,
			Comments:       5,
		},
		FetchedPost{
			ID:        "vid-top",
			MediaType: "video",
			ImageURL:  srv.URL + "/vid.png",
			Likes:     5,
		},
	)

	f := newFetcher(srv.Client(), srv.URL)
	f.downloadImages(context.Background(), posts)

	if got := int(hits.Load()); got != MaxDownloadedImages {
		t.Fatalf("total downloads = %d, want %d", got, MaxDownloadedImages)
	}
	// Original slice order must NOT be mutated.
	if posts[0].ID != "img-0" || posts[15].ID != "car-top" || posts[16].ID != "vid-top" {
		t.Fatalf("posts slice order was mutated: first=%s [15]=%s [16]=%s", posts[0].ID, posts[15].ID, posts[16].ID)
	}
	// Top image (img-14), carousel (car-top), and video (vid-top) must all be downloaded.
	if len(posts[14].ImageBytes) == 0 {
		t.Fatal("expected highest-engagement image img-14 to be downloaded")
	}
	if len(posts[15].ImageBytes) == 0 {
		t.Fatal("expected carousel primary image to be downloaded for media-type diversity")
	}
	if len(posts[16].ImageBytes) == 0 {
		t.Fatal("expected video thumbnail to be downloaded for media-type diversity")
	}
	// Lowest-engagement images beyond the cap must be skipped.
	if len(posts[0].ImageBytes) != 0 {
		t.Fatal("expected lowest-engagement image img-0 to be skipped")
	}
}

func TestDownloadImage_RejectsVideoAndAudioContentType(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/video":
			w.Header().Set("Content-Type", "video/mp4")
			_, _ = w.Write([]byte("not-an-image"))
		case "/audio":
			w.Header().Set("Content-Type", "audio/mpeg")
			_, _ = w.Write([]byte("not-an-image"))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	f := newFetcher(srv.Client(), srv.URL)
	if _, err := f.downloadImage(context.Background(), srv.URL+"/video"); err == nil || !strings.Contains(err.Error(), "video/mp4") {
		t.Fatalf("expected video/mp4 rejection, got %v", err)
	}
	if _, err := f.downloadImage(context.Background(), srv.URL+"/audio"); err == nil || !strings.Contains(err.Error(), "audio/mpeg") {
		t.Fatalf("expected audio/mpeg rejection, got %v", err)
	}
}
