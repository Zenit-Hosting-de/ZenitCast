package media

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/media/provider"
)

type fakeGoogleOAuthResolver struct {
	mu        sync.Mutex
	token     provider.GoogleOAuthToken
	hasToken  bool
	tokenErr  error
	client    provider.GoogleOAuthClient
	hasClient bool
	clientErr error
}

func (f *fakeGoogleOAuthResolver) GoogleOAuthToken(_ context.Context) (provider.GoogleOAuthToken, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.tokenErr != nil {
		return provider.GoogleOAuthToken{}, f.tokenErr
	}
	return f.token, nil
}

func (f *fakeGoogleOAuthResolver) GoogleOAuthClient(_ context.Context) (provider.GoogleOAuthClient, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.clientErr != nil {
		return provider.GoogleOAuthClient{}, f.clientErr
	}
	return f.client, nil
}

func (f *fakeGoogleOAuthResolver) HasGoogleOAuthToken(_ context.Context) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.tokenErr != nil {
		return false, f.tokenErr
	}
	return f.hasToken, nil
}

func (f *fakeGoogleOAuthResolver) HasGoogleOAuthClient(_ context.Context) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.clientErr != nil {
		return false, f.clientErr
	}
	return f.hasClient, nil
}

func testMP4Bytes() []byte {
	// Minimal ftyp box recognized as video/mp4 by magic-byte detection.
	return []byte{
		0x00, 0x00, 0x00, 0x18,
		'f', 't', 'y', 'p',
		'i', 's', 'o', 'm',
		0x00, 0x00, 0x02, 0x00,
		'i', 's', 'o', 'm',
		'i', 's', 'o', '2',
	}
}

func waitForGoogleFlowTerminal(t *testing.T, svc *Service, keyframeID, videoID uuid.UUID) (domain.MediaAsset, domain.MediaAsset) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		kf, err := svc.GetAsset(context.Background(), keyframeID)
		if err != nil {
			t.Fatalf("GetAsset(keyframe): %v", err)
		}
		vid, err := svc.GetAsset(context.Background(), videoID)
		if err != nil {
			t.Fatalf("GetAsset(video): %v", err)
		}
		kfDone := kf.Status == domain.MediaStatusReady || kf.Status == domain.MediaStatusFailed
		vidDone := vid.Status == domain.MediaStatusReady || vid.Status == domain.MediaStatusFailed
		if kfDone && vidDone {
			return *kf, *vid
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatal("timed out waiting for google flow assets to reach terminal status")
	return domain.MediaAsset{}, domain.MediaAsset{}
}

func TestGoogleOAuthStatusModesAndCapabilities(t *testing.T) {
	exp := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	oauth := &fakeGoogleOAuthResolver{
		hasToken: true,
		token: provider.GoogleOAuthToken{
			AccessToken: "ya29.test-oauth-secret-token",
			Email:       "studio@example.com",
			DisplayName: "Zenit Studio",
			ExpiresAt:   exp,
		},
		hasClient: true,
		client: provider.GoogleOAuthClient{
			ClientID:     "client-id-123",
			ClientSecret: "client-secret-xyz",
			GCPProjectID: "client-project-id",
			GCPLocation:  "europe-west4",
		},
	}
	secrets := &fakeSecrets{
		keys: map[string]string{
			"gemini": "AIzaSyTestFallbackKey123456",
		},
	}
	cfgFn := func() Config {
		return Config{
			Providers: map[string]ProviderConfig{
				"gemini": {
					Enabled:      true,
					GCPProjectID: "config-project-id",
					GCPLocation:  "us-central1",
				},
			},
		}
	}

	svc := NewService(ServiceOptions{
		Config:      cfgFn,
		Secrets:     secrets,
		GoogleOAuth: oauth,
	})
	defer svc.Close()

	// Mode 1: OAuth (preferred over API key, client GCP overrides config GCP).
	st := svc.GoogleOAuthStatus(context.Background(), "https://app.example.com/api/media/google/oauth/callback")
	if !st.Connected || st.AuthMode != "oauth" || !st.ClientConfigured {
		t.Fatalf("expected oauth connected status, got %+v", st)
	}
	if st.Email != "studio@example.com" || st.DisplayName != "Zenit Studio" {
		t.Fatalf("unexpected oauth identity: %+v", st)
	}
	if st.GCPProjectID != "client-project-id" || st.GCPLocation != "europe-west4" {
		t.Fatalf("expected client GCP override, got project=%q location=%q", st.GCPProjectID, st.GCPLocation)
	}
	if st.ExpiresAt == nil || !st.ExpiresAt.Equal(exp) {
		t.Fatalf("expected ExpiresAt %v, got %v", exp, st.ExpiresAt)
	}
	if len(st.Models.Image) == 0 || len(st.Models.Video) == 0 {
		t.Fatalf("expected populated Nano Banana and Veo models, got %+v", st.Models)
	}

	// Capabilities marks gemini Configured when OAuth token is present even with empty API key.
	oauthOnlySvc := NewService(ServiceOptions{
		Config:      cfgFn,
		Secrets:     &fakeSecrets{},
		GoogleOAuth: oauth,
	})
	defer oauthOnlySvc.Close()
	caps := oauthOnlySvc.Capabilities(context.Background())
	var foundGemini *domain.MediaProviderInfo
	for i := range caps.Providers {
		if caps.Providers[i].ID == "gemini" {
			foundGemini = &caps.Providers[i]
			break
		}
	}
	if foundGemini == nil || !foundGemini.Configured {
		t.Fatalf("expected gemini Configured=true under OAuth-only, got %+v", foundGemini)
	}

	// Mode 2: API-key fallback when OAuth token is absent.
	oauth.hasToken = false
	oauth.hasClient = false
	st = svc.GoogleOAuthStatus(context.Background(), "https://app.example.com/api/media/google/oauth/callback")
	if !st.Connected || st.AuthMode != "api-key" || st.ClientConfigured {
		t.Fatalf("expected api-key fallback status, got %+v", st)
	}
	if st.GCPProjectID != "config-project-id" || st.GCPLocation != "us-central1" {
		t.Fatalf("expected config GCP fallback, got project=%q location=%q", st.GCPProjectID, st.GCPLocation)
	}

	// Mode 3: none when neither OAuth token nor API key is configured.
	delete(secrets.keys, "gemini")
	st = svc.GoogleOAuthStatus(context.Background(), "https://app.example.com/api/media/google/oauth/callback")
	if st.Connected || st.AuthMode != "none" {
		t.Fatalf("expected none status, got %+v", st)
	}
}

func TestStartGoogleFlowHappyPathAndReferenceImage(t *testing.T) {
	refPNG := makeValidPNG(16, 16)
	keyframePNG := makeValidPNG(32, 32)
	mp4Data := testMP4Bytes()

	var (
		mu             sync.Mutex
		gotAuthHeader  string
		gotImgParts    int
		gotRefBase64   string
		gotVideoModel  string
		gotVideoAudio  any
		gotVideoSource string
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		gotAuthHeader = r.Header.Get("Authorization")
		mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.Contains(r.URL.Path, ":generateContent"):
			var body struct {
				Contents []struct {
					Parts []struct {
						Text       string `json:"text"`
						InlineData *struct {
							MIMEType string `json:"mimeType"`
							Data     string `json:"data"`
						} `json:"inlineData"`
					} `json:"parts"`
				} `json:"contents"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			mu.Lock()
			if len(body.Contents) > 0 {
				gotImgParts = len(body.Contents[0].Parts)
				for _, part := range body.Contents[0].Parts {
					if part.InlineData != nil {
						gotRefBase64 = part.InlineData.Data
					}
				}
			}
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{
				"candidates": []map[string]any{
					{
						"content": map[string]any{
							"parts": []map[string]any{
								{
									"inlineData": map[string]any{
										"mimeType": "image/png",
										"data":     base64.StdEncoding.EncodeToString(keyframePNG),
									},
								},
							},
						},
					},
				},
			})

		case strings.Contains(r.URL.Path, ":predictLongRunning"):
			var body struct {
				Instances []struct {
					Prompt string `json:"prompt"`
					Image  *struct {
						BytesBase64Encoded string `json:"bytesBase64Encoded"`
						MIMEType           string `json:"mimeType"`
					} `json:"image"`
				} `json:"instances"`
				Parameters map[string]any `json:"parameters"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			mu.Lock()
			gotVideoModel = r.URL.Path
			gotVideoAudio = body.Parameters["generateAudio"]
			if len(body.Instances) > 0 && body.Instances[0].Image != nil {
				gotVideoSource = body.Instances[0].Image.BytesBase64Encoded
			}
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{
				"done": true,
				"response": map[string]any{
					"generateVideoResponse": map[string]any{
						"generatedVideos": []map[string]any{
							{
								"video": map[string]any{
									"bytesBase64Encoded": base64.StdEncoding.EncodeToString(mp4Data),
								},
							},
						},
					},
				},
			})

		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	draft := &domain.PlatformDraft{ID: uuid.New(), Platform: "linkedin"}
	fStore := newFakeMediaStore(draft)
	storage, err := NewLocalStorage(t.TempDir(), SizeLimits{})
	if err != nil {
		t.Fatal(err)
	}
	oauth := &fakeGoogleOAuthResolver{
		hasToken: true,
		token: provider.GoogleOAuthToken{
			AccessToken: "ya29.flow-happy-token",
		},
	}

	svc := NewService(ServiceOptions{
		Storage:     storage,
		GoogleOAuth: oauth,
		Config: func() Config {
			return Config{
				Providers: map[string]ProviderConfig{
					"gemini": {
						Enabled:      true,
						BaseURL:      srv.URL,
						AllowPrivate: true,
					},
				},
			}
		},
		ProviderOptions: []provider.Option{
			provider.WithHTTPClient(srv.Client()),
			provider.WithPollConfig(provider.PollConfig{InitialInterval: time.Millisecond, MaxInterval: 5 * time.Millisecond, MaxElapsed: time.Second}),
		},
	}).withStore(fStore)
	defer svc.Close()

	// Upload a reference image for Nano Banana.
	refAsset, err := svc.Upload(context.Background(), draft.ID, refPNG, domain.MediaKindImage, "ref", "tester")
	if err != nil {
		t.Fatalf("Upload reference: %v", err)
	}

	resp, err := svc.StartGoogleFlow(context.Background(), draft.ID, domain.GoogleFlowRequest{
		ImagePrompt:      "Clean minimalist studio product photo",
		VideoPrompt:      "Slow cinematic dolly push-in",
		ImageModel:       "gemini-nano-banana-3",
		VideoModel:       "veo-3.1-generate-preview",
		AspectRatio:      "16:9",
		DurationSeconds:  5,
		GenerateAudio:    true,
		ReferenceAssetID: &refAsset.ID,
	}, "editor")
	if err != nil {
		t.Fatalf("StartGoogleFlow: %v", err)
	}
	if resp.JobID == "" || resp.KeyframeAsset.JobID != resp.JobID || resp.VideoAsset.JobID != resp.JobID {
		t.Fatalf("expected shared JobID, got resp=%+v", resp)
	}
	if resp.VideoAsset.SourceAssetID == nil || *resp.VideoAsset.SourceAssetID != resp.KeyframeAsset.ID {
		t.Fatalf("expected video SourceAssetID to link to keyframe %s, got %v", resp.KeyframeAsset.ID, resp.VideoAsset.SourceAssetID)
	}
	if !resp.VideoAsset.Selected || resp.KeyframeAsset.Selected {
		t.Fatalf("expected video selected=true and keyframe selected=false, got kf=%t vid=%t", resp.KeyframeAsset.Selected, resp.VideoAsset.Selected)
	}

	kf, vid := waitForGoogleFlowTerminal(t, svc, resp.KeyframeAsset.ID, resp.VideoAsset.ID)
	if kf.Status != domain.MediaStatusReady || kf.MIMEType != "image/png" || kf.SHA256 == "" {
		t.Fatalf("expected ready PNG keyframe, got %+v", kf)
	}
	if vid.Status != domain.MediaStatusReady || vid.MIMEType != "video/mp4" || vid.SHA256 == "" {
		t.Fatalf("expected ready MP4 video, got %+v", vid)
	}

	mu.Lock()
	defer mu.Unlock()
	if gotAuthHeader != "Bearer ya29.flow-happy-token" {
		t.Fatalf("expected OAuth Bearer header, got %q", gotAuthHeader)
	}
	wantRefB64 := base64.StdEncoding.EncodeToString(refPNG)
	wantKeyframeB64 := base64.StdEncoding.EncodeToString(keyframePNG)
	if gotImgParts < 2 || gotRefBase64 != wantRefB64 {
		t.Fatalf("expected reference image inlineData forwarded to Nano Banana (parts=%d, match=%t)", gotImgParts, gotRefBase64 == wantRefB64)
	}
	if !strings.Contains(gotVideoModel, "veo-3.1-generate-preview") {
		t.Fatalf("expected veo-3.1-generate-preview endpoint, got %q", gotVideoModel)
	}
	if gotVideoAudio != true {
		t.Fatalf("expected generateAudio=true forwarded to Veo, got %v", gotVideoAudio)
	}
	if gotVideoSource != wantKeyframeB64 {
		t.Fatal("expected Stage 1 keyframe image bytes forwarded to Veo")
	}
	if fStore.syncCount() < 1 {
		t.Fatal("expected SyncDraftMedia to be called after completion")
	}
}

func TestStartGoogleFlowStage1AndStage2Failures(t *testing.T) {
	pngData := testPNGBytes(t)
	const secretToken = "ya29.super-secret-leak-check-token"

	cases := []struct {
		name           string
		failStage1     bool
		failStage2     bool
		wantKFStatus   domain.MediaStatus
		wantVidStatus  domain.MediaStatus
		wantErrContain string
	}{
		{
			name:          "stage 1 failure marks both failed and redacts secret",
			failStage1:    true,
			wantKFStatus:  domain.MediaStatusFailed,
			wantVidStatus: domain.MediaStatusFailed,
		},
		{
			name:          "stage 2 failure keeps keyframe ready",
			failStage2:    true,
			wantKFStatus:  domain.MediaStatusReady,
			wantVidStatus: domain.MediaStatusFailed,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch {
				case strings.Contains(r.URL.Path, ":generateContent"):
					if tc.failStage1 {
						w.WriteHeader(http.StatusInternalServerError)
						_, _ = w.Write([]byte(`{"error":{"message":"boom with token ` + secretToken + `"}}`))
						return
					}
					_ = json.NewEncoder(w).Encode(map[string]any{
						"candidates": []map[string]any{
							{
								"content": map[string]any{
									"parts": []map[string]any{
										{
											"inlineData": map[string]any{
												"mimeType": "image/png",
												"data":     base64.StdEncoding.EncodeToString(pngData),
											},
										},
									},
								},
							},
						},
					})
				case strings.Contains(r.URL.Path, ":predictLongRunning"):
					if tc.failStage2 {
						w.WriteHeader(http.StatusBadGateway)
						_, _ = w.Write([]byte(`{"error":{"message":"veo backend failed with token ` + secretToken + `"}}`))
						return
					}
				}
			}))
			defer srv.Close()

			draft := &domain.PlatformDraft{ID: uuid.New(), Platform: "linkedin"}
			fStore := newFakeMediaStore(draft)
			storage, err := NewLocalStorage(t.TempDir(), SizeLimits{})
			if err != nil {
				t.Fatal(err)
			}
			svc := NewService(ServiceOptions{
				Storage: storage,
				GoogleOAuth: &fakeGoogleOAuthResolver{
					hasToken: true,
					token:    provider.GoogleOAuthToken{AccessToken: secretToken},
				},
				Config: func() Config {
					return Config{
						Providers: map[string]ProviderConfig{
							"gemini": {Enabled: true, BaseURL: srv.URL, AllowPrivate: true},
						},
					}
				},
				ProviderOptions: []provider.Option{provider.WithHTTPClient(srv.Client())},
			}).withStore(fStore)
			defer svc.Close()

			resp, err := svc.StartGoogleFlow(context.Background(), draft.ID, domain.GoogleFlowRequest{
				ImagePrompt: "keyframe prompt",
				VideoPrompt: "motion prompt",
			}, "editor")
			if err != nil {
				t.Fatalf("StartGoogleFlow: %v", err)
			}

			kf, vid := waitForGoogleFlowTerminal(t, svc, resp.KeyframeAsset.ID, resp.VideoAsset.ID)
			if kf.Status != tc.wantKFStatus {
				t.Fatalf("keyframe status = %s, want %s (err=%q)", kf.Status, tc.wantKFStatus, kf.Error)
			}
			if vid.Status != tc.wantVidStatus {
				t.Fatalf("video status = %s, want %s (err=%q)", vid.Status, tc.wantVidStatus, vid.Error)
			}
			if strings.Contains(kf.Error, secretToken) || strings.Contains(vid.Error, secretToken) {
				t.Fatalf("secret leaked in error message: kf=%q vid=%q", kf.Error, vid.Error)
			}
		})
	}
}

func TestStartGoogleFlowValidation(t *testing.T) {
	draft := &domain.PlatformDraft{ID: uuid.New(), Platform: "linkedin"}
	fStore := newFakeMediaStore(draft)
	storage, err := NewLocalStorage(t.TempDir(), SizeLimits{})
	if err != nil {
		t.Fatal(err)
	}
	svc := NewService(ServiceOptions{
		Storage: storage,
		Config: func() Config {
			return Config{Defaults: DefaultsConfig{MaxAssetsPerDraft: 2}}
		},
	}).withStore(fStore)
	defer svc.Close()

	if _, err := svc.StartGoogleFlow(context.Background(), draft.ID, domain.GoogleFlowRequest{
		ImagePrompt: "",
		VideoPrompt: "move",
	}, "editor"); !errors.Is(err, ErrInvalidMedia) {
		t.Fatalf("expected ErrInvalidMedia for empty imagePrompt, got %v", err)
	}
	if _, err := svc.StartGoogleFlow(context.Background(), draft.ID, domain.GoogleFlowRequest{
		ImagePrompt: "still",
		VideoPrompt: "move",
	}, "editor"); !errors.Is(err, provider.ErrNotConfigured) {
		t.Fatalf("expected ErrNotConfigured without auth or stub, got %v", err)
	}

	// Fill 1 slot so only 1 remains (Google Flow requires room for 2).
	if _, err := svc.Upload(context.Background(), draft.ID, testPNGBytes(t), domain.MediaKindImage, "one", "editor"); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.StartGoogleFlow(context.Background(), draft.ID, domain.GoogleFlowRequest{
		ImagePrompt: "still",
		VideoPrompt: "move",
	}, "editor"); !errors.Is(err, ErrInvalidMedia) {
		t.Fatalf("expected ErrInvalidMedia when fewer than 2 asset slots remain, got %v", err)
	}
}

func TestStartGoogleFlowAntigravityReelFlow(t *testing.T) {
	keyframePNG := makeValidPNG(32, 32)
	mp4Data := testMP4Bytes()

	runner := &fakeAntigravityRunner{
		status: provider.AntigravityStatus{
			Installed:     true,
			Authenticated: true,
			Version:       "1.2.3",
		},
		imgData: keyframePNG,
	}

	var (
		mu             sync.Mutex
		gotAspectRatio string
		gotDuration    any
		gotAudio       any
		gotVideoSource string
		gotVideoPrompt string
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if !strings.Contains(r.URL.Path, ":predictLongRunning") {
			http.NotFound(w, r)
			return
		}
		var body struct {
			Instances []struct {
				Prompt string `json:"prompt"`
				Image  *struct {
					BytesBase64Encoded string `json:"bytesBase64Encoded"`
					MIMEType           string `json:"mimeType"`
				} `json:"image"`
			} `json:"instances"`
			Parameters map[string]any `json:"parameters"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		mu.Lock()
		gotAspectRatio, _ = body.Parameters["aspectRatio"].(string)
		gotDuration = body.Parameters["durationSeconds"]
		gotAudio = body.Parameters["generateAudio"]
		if len(body.Instances) > 0 {
			gotVideoPrompt = body.Instances[0].Prompt
			if body.Instances[0].Image != nil {
				gotVideoSource = body.Instances[0].Image.BytesBase64Encoded
			}
		}
		mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{
			"done": true,
			"response": map[string]any{
				"generateVideoResponse": map[string]any{
					"generatedVideos": []map[string]any{
						{
							"video": map[string]any{
								"bytesBase64Encoded": base64.StdEncoding.EncodeToString(mp4Data),
							},
						},
					},
				},
			},
		})
	}))
	defer srv.Close()

	draft := &domain.PlatformDraft{ID: uuid.New(), Platform: "instagram"}
	fStore := newFakeMediaStore(draft)
	storage, err := NewLocalStorage(t.TempDir(), SizeLimits{})
	if err != nil {
		t.Fatal(err)
	}

	svc := NewService(ServiceOptions{
		Storage:           storage,
		AntigravityRunner: runner,
		GoogleOAuth: &fakeGoogleOAuthResolver{
			hasToken: true,
			token:    provider.GoogleOAuthToken{AccessToken: "ya29.reel-flow-token"},
		},
		Config: func() Config {
			return Config{
				Providers: map[string]ProviderConfig{
					"antigravity": {Enabled: true, DefaultImageModel: "auto"},
					"gemini":      {Enabled: true, BaseURL: srv.URL, AllowPrivate: true},
				},
			}
		},
		ProviderOptions: []provider.Option{
			provider.WithHTTPClient(srv.Client()),
			provider.WithPollConfig(provider.PollConfig{InitialInterval: time.Millisecond, MaxInterval: 5 * time.Millisecond, MaxElapsed: time.Second}),
		},
	}).withStore(fStore)
	defer svc.Close()

	resp, err := svc.StartGoogleFlow(context.Background(), draft.ID, domain.GoogleFlowRequest{
		ImagePrompt:      "Vibrant coffee pour in morning light",
		VideoPrompt:      "Smooth vertical slow-motion reveal",
		KeyframeProvider: "antigravity",
		VideoProvider:    "gemini",
		ReelMode:         true,
	}, "editor")
	if err != nil {
		t.Fatalf("StartGoogleFlow(antigravity reel): %v", err)
	}
	if resp.KeyframeAsset.Provider != "antigravity" {
		t.Fatalf("keyframeAsset.Provider = %q, want antigravity", resp.KeyframeAsset.Provider)
	}
	if resp.VideoAsset.Provider != "gemini" {
		t.Fatalf("videoAsset.Provider = %q, want gemini", resp.VideoAsset.Provider)
	}
	if resp.KeyframeAsset.AspectRatio != "9:16" || resp.VideoAsset.AspectRatio != "9:16" {
		t.Fatalf("expected reel aspect ratio 9:16, got kf=%q vid=%q", resp.KeyframeAsset.AspectRatio, resp.VideoAsset.AspectRatio)
	}
	if resp.KeyframeAsset.CostHint != "antigravity:auto" || resp.VideoAsset.CostHint != "gemini:veo-3.1-generate-preview" {
		t.Fatalf("unexpected cost hints: kf=%q vid=%q", resp.KeyframeAsset.CostHint, resp.VideoAsset.CostHint)
	}

	kf, vid := waitForGoogleFlowTerminal(t, svc, resp.KeyframeAsset.ID, resp.VideoAsset.ID)
	if kf.Status != domain.MediaStatusReady || vid.Status != domain.MediaStatusReady {
		t.Fatalf("expected both assets ready, got kf=%s (%s) vid=%s (%s)", kf.Status, kf.Error, vid.Status, vid.Error)
	}
	if vid.SourceAssetID == nil || *vid.SourceAssetID != kf.ID {
		t.Fatalf("expected video SourceAssetID to link to keyframe %s, got %v", kf.ID, vid.SourceAssetID)
	}

	runner.mu.Lock()
	kfReq := runner.lastReq
	runner.mu.Unlock()
	if kfReq == nil || kfReq.AspectRatio != "9:16" {
		t.Fatalf("antigravity keyframe request = %+v, want aspectRatio 9:16", kfReq)
	}
	if !strings.Contains(strings.ToLower(kfReq.Prompt), "9:16") && !strings.Contains(strings.ToLower(kfReq.Prompt), "reel") && !strings.Contains(strings.ToLower(kfReq.Prompt), "cinematic") {
		t.Fatalf("expected reel-cinematic visual preset directive applied to AGY keyframe prompt, got %q", kfReq.Prompt)
	}

	mu.Lock()
	defer mu.Unlock()
	if gotAspectRatio != "9:16" {
		t.Fatalf("Veo aspectRatio = %q, want 9:16", gotAspectRatio)
	}
	if gotDuration != float64(6) {
		t.Fatalf("Veo durationSeconds = %v, want 6", gotDuration)
	}
	if gotAudio != true {
		t.Fatalf("Veo generateAudio = %v, want true in reelMode", gotAudio)
	}
	if gotVideoSource != base64.StdEncoding.EncodeToString(keyframePNG) {
		t.Fatal("expected AGY keyframe image bytes forwarded to Veo")
	}
	if gotVideoPrompt == "" {
		t.Fatal("expected video prompt forwarded to Veo")
	}
}

func TestStartGoogleFlowMultiProviderAndPresetValidation(t *testing.T) {
	draft := &domain.PlatformDraft{ID: uuid.New(), Platform: "instagram"}
	fStore := newFakeMediaStore(draft)
	storage, err := NewLocalStorage(t.TempDir(), SizeLimits{})
	if err != nil {
		t.Fatal(err)
	}
	svc := NewService(ServiceOptions{
		Storage: storage,
		AntigravityRunner: &fakeAntigravityRunner{
			status: provider.AntigravityStatus{Installed: false, Authenticated: false, Message: "agy missing"},
		},
	}).withStore(fStore)
	defer svc.Close()

	if _, err := svc.StartGoogleFlow(context.Background(), draft.ID, domain.GoogleFlowRequest{
		ImagePrompt:      "still",
		VideoPrompt:      "move",
		KeyframeProvider: "bogus",
	}, "editor"); !errors.Is(err, ErrInvalidMedia) {
		t.Fatalf("expected ErrInvalidMedia for invalid keyframeProvider, got %v", err)
	}
	if _, err := svc.StartGoogleFlow(context.Background(), draft.ID, domain.GoogleFlowRequest{
		ImagePrompt:   "still",
		VideoPrompt:   "move",
		VideoProvider: "antigravity",
	}, "editor"); !errors.Is(err, ErrInvalidMedia) {
		t.Fatalf("expected ErrInvalidMedia for invalid videoProvider, got %v", err)
	}
	if _, err := svc.StartGoogleFlow(context.Background(), draft.ID, domain.GoogleFlowRequest{
		ImagePrompt:  "still",
		VideoPrompt:  "move",
		VisualPreset: "unknown-preset",
	}, "editor"); !errors.Is(err, ErrInvalidMedia) {
		t.Fatalf("expected ErrInvalidMedia for invalid visualPreset, got %v", err)
	}
	if _, err := svc.StartGoogleFlow(context.Background(), draft.ID, domain.GoogleFlowRequest{
		ImagePrompt:      "still",
		VideoPrompt:      "move",
		KeyframeProvider: "antigravity",
		VideoProvider:    "gemini",
	}, "editor"); !errors.Is(err, provider.ErrNotConfigured) {
		t.Fatalf("expected ErrNotConfigured for unauthenticated antigravity, got %v", err)
	}
}
