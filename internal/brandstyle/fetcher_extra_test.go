package brandstyle

import (
	"context"
	"encoding/json"
	"errors"
	"image/color"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestFetcherInstagramAppSecretProofBioPagingAnd4Slides(t *testing.T) {
	imgBytes := makeSolidPNG(t, 400, 500, color.RGBA{R: 225, G: 29, B: 72, A: 255}, false)
	cdnSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(imgBytes)
	}))
	defer cdnSrv.Close()

	const (
		token     = "IG-TEST-TOKEN"
		appSecret = "meta-app-secret-42"
	)
	wantProof := appSecretProof(appSecret, token)

	var seenProofs []string
	var sawBioCall, sawPage2Call bool
	var apiSrv *httptest.Server
	apiSrv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenProofs = append(seenProofs, r.URL.Query().Get("appsecret_proof"))
		if strings.HasSuffix(r.URL.Path, "/178414000000") && r.URL.Query().Get("fields") != "" && strings.Contains(r.URL.Query().Get("fields"), "biography") {
			sawBioCall = true
			_ = json.NewEncoder(w).Encode(map[string]any{
				"biography": "Echte Hardware. Kein Geschwafel.",
				"username":  "zenithosting",
			})
			return
		}
		if r.URL.Query().Get("page") == "2" {
			sawPage2Call = true
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": []map[string]any{
					{
						"id":                 "reel-1",
						"caption":            "Reel Test",
						"media_type":         "VIDEO",
						"media_product_type": "REELS",
						"media_url":          "https://cdn.example/video.mp4",
						"thumbnail_url":      cdnSrv.URL + "/reel-thumb.png",
						"timestamp":          "2026-12-09T10:00:00+0000",
						"like_count":         50,
					},
				},
			})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": []map[string]any{
				{
					"id":         "car-1",
					"caption":    "Karussell mit 4 Slides",
					"media_type": "CAROUSEL_ALBUM",
					"media_url":  cdnSrv.URL + "/s1.png",
					"timestamp":  "2026-12-10T10:00:00+0000",
					"like_count": 100,
					"children": map[string]any{
						"data": []map[string]any{
							{"id": "c1", "media_type": "IMAGE", "media_url": cdnSrv.URL + "/s1.png"},
							{"id": "c2", "media_type": "IMAGE", "media_url": cdnSrv.URL + "/s2.png"},
							{"id": "c3", "media_type": "IMAGE", "media_url": cdnSrv.URL + "/s3.png"},
							{"id": "c4", "media_type": "IMAGE", "media_url": cdnSrv.URL + "/s4.png"},
							{"id": "c5", "media_type": "IMAGE", "media_url": cdnSrv.URL + "/s5.png"},
						},
					},
				},
			},
			"paging": map[string]any{
				"next": apiSrv.URL + "/" + GraphAPIVersion + "/178414000000/media?page=2",
			},
		})
	}))
	defer apiSrv.Close()

	accountID := uuid.New()
	stJSON, _ := json.Marshal(metaSettings{
		Target:            "instagram",
		InstagramUserID:   "178414000000",
		InstagramUsername: "zenithosting",
	})
	credJSON, _ := json.Marshal(map[string]any{"accessToken": token})

	f := newFetcher(apiSrv.Client(), apiSrv.URL)
	posts, platform, handle, bio, warnings, err := f.FetchPostsDetailed(context.Background(), AccountRecord{
		ID:          accountID,
		Platform:    "meta",
		DisplayName: "Zenit IG",
		Status:      "connected",
		Settings:    stJSON,
		Credentials: credJSON,
		AppSecret:   appSecret,
	}, 5)
	if err != nil {
		t.Fatalf("FetchPostsDetailed failed: %v", err)
	}
	if platform != "instagram" || handle != "zenithosting" {
		t.Fatalf("unexpected platform/handle: %q / %q", platform, handle)
	}
	if !sawBioCall || bio != "Echte Hardware. Kein Geschwafel." {
		t.Fatalf("expected bio fetched, saw=%v bio=%q warnings=%v", sawBioCall, bio, warnings)
	}
	if !sawPage2Call || len(posts) != 2 {
		t.Fatalf("expected paging.next to load 2 posts, sawPage2=%v len=%d", sawPage2Call, len(posts))
	}
	if len(posts[0].ExtraImageURLs) != 3 || len(posts[0].ExtraImages) != 3 {
		t.Fatalf("expected 3 extra carousel slides (4 total), got urls=%d imgs=%d", len(posts[0].ExtraImageURLs), len(posts[0].ExtraImages))
	}
	if posts[1].ImageURL != cdnSrv.URL+"/reel-thumb.png" || !posts[1].IsReel {
		t.Fatalf("expected Reel thumbnail, got isReel=%v url=%q", posts[1].IsReel, posts[1].ImageURL)
	}
	if len(seenProofs) == 0 {
		t.Fatal("expected appsecret_proof query parameter on Graph calls")
	}
	for i, got := range seenProofs {
		if got != wantProof {
			t.Fatalf("call #%d: got appsecret_proof %q, want %q", i, got, wantProof)
		}
	}
}

func TestImportFromAccountDetailedSurfacesVisionError(t *testing.T) {
	v := &stubVisionAnalyzer{
		ready:    true,
		provider: "openai",
		err:      errors.New("timeout calling vision api"),
	}
	svc, accountID, cleanup := newTestInstagramService(t, v, nil)
	defer cleanup()

	res, err := svc.ImportFromAccountDetailed(context.Background(), ImportRequest{
		AccountID: &accountID,
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.VisionError == "" || !strings.Contains(res.VisionError, "timeout calling vision api") {
		t.Fatalf("expected VisionError surfaced, got %q", res.VisionError)
	}
	if len(res.Warnings) == 0 {
		t.Fatal("expected warning surfaced when vision fails")
	}
	_ = time.Second
}
