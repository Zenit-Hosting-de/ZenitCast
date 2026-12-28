package brandstyle

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
)

func makeTestPNG(t *testing.T, w, h int, c color.RGBA) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, c)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	return buf.Bytes()
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestVisionGeminiAPIKeyAndFenceStripping(t *testing.T) {
	var gotPath, gotAPIKey, gotAuth string
	var gotBody map[string]any

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAPIKey = r.Header.Get("x-goog-api-key")
		gotAuth = r.Header.Get("Authorization")
		if err := json.NewDecoder(r.Body).Decode(&gotBody); err != nil {
			t.Errorf("decode request: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		respJSON := "```json\n" + `{
			"layoutPattern": "Zentriertes Karten-Layout mit viel Weißraum",
			"graphicStyle": "Cleanes Editorial-Design",
			"typographyStyle": "Moderne Sans-Serif",
			"textOverlayStyle": "Kurze Headlines in Pill-Badges",
			"backgroundStyle": "Heller Verlauf",
			"videoStyle": "Ruhige Nahaufnahmen im 9:16-Format",
			"visualElements": ["Dünne Rahmen", "Zarte Verläufe"],
			"colorRoles": {
				"background": "#f5f5f5",
				"surface": "not-a-hex",
				"accent": "#ff6600",
				"text": "#111111"
			},
			"imagePromptGuide": "Clean editorial card layout, ample whitespace",
			"videoPromptGuide": "Slow vertical camera pan, soft studio lighting",
			"visualStyleSummary": "Minimalistischer Editorial-Look mit klaren Kontrasten.",
			"doRules": ["Viel Weißraum lassen"],
			"dontRules": ["Keine grellen Neon-Effekte"]
		}` + "\n```"
		_ = json.NewEncoder(w).Encode(map[string]any{
			"candidates": []any{
				map[string]any{
					"content": map[string]any{
						"parts": []any{
							map[string]any{"text": respJSON},
						},
					},
				},
			},
		})
	}))
	defer srv.Close()

	analyzer := NewVisionAnalyzer(func(ctx context.Context) (VisionConfig, error) {
		return VisionConfig{
			Provider: "gemini",
			APIKey:   "AIzaTestSecretKey1234567890",
			BaseURL:  srv.URL + "/v1beta",
		}, nil
	}, WithVisionHTTPClient(srv.Client()))

	img := makeTestPNG(t, 400, 500, color.RGBA{R: 26, G: 43, B: 60, A: 255})
	res, err := analyzer.Analyze(context.Background(), VisionRequest{
		Posts: []FetchedPost{
			{ID: "1", MediaType: "image", ImageBytes: img, Likes: 100},
		},
		Palette:        []string{"#1A2B3C"},
		SourcePlatform: "instagram",
		SourceHandle:   "@zenitbrand",
	})
	if err != nil {
		t.Fatalf("Analyze failed: %v", err)
	}
	if gotPath != "/v1beta/models/gemini-3-flash-preview:generateContent" {
		t.Fatalf("unexpected path: %s", gotPath)
	}
	if gotAPIKey != "AIzaTestSecretKey1234567890" {
		t.Fatalf("expected x-goog-api-key header, got %q", gotAPIKey)
	}
	if gotAuth != "" {
		t.Fatalf("expected empty Authorization header for API key mode, got %q", gotAuth)
	}
	if res.Provider != "gemini" || res.AnalyzedImages != 1 {
		t.Fatalf("unexpected result metadata: %+v", res)
	}
	if res.ColorRoles == nil {
		t.Fatalf("expected ColorRoles to be populated")
	}
	if res.ColorRoles.Background != "#F5F5F5" || res.ColorRoles.Surface != "" || res.ColorRoles.Accent != "#FF6600" || res.ColorRoles.Text != "#111111" {
		t.Fatalf("unexpected ColorRoles: %+v", res.ColorRoles)
	}

	// Verify inline JPEG was sent.
	contents, _ := gotBody["contents"].([]any)
	first, _ := contents[0].(map[string]any)
	parts, _ := first["parts"].([]any)
	if len(parts) != 2 {
		t.Fatalf("expected 2 parts (text + image), got %d", len(parts))
	}
	imgPart, _ := parts[1].(map[string]any)
	inlineData, _ := imgPart["inline_data"].(map[string]any)
	if inlineData["mime_type"] != "image/jpeg" {
		t.Fatalf("expected image/jpeg mime_type, got %v", inlineData["mime_type"])
	}
	b64, _ := inlineData["data"].(string)
	decoded, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		t.Fatalf("invalid base64 inline image: %v", err)
	}
	if _, err := jpeg.Decode(bytes.NewReader(decoded)); err != nil {
		t.Fatalf("inline image is not valid JPEG: %v", err)
	}
}

func TestVisionGeminiVertexAIRouting(t *testing.T) {
	var gotURL, gotAuth, gotProject string
	client := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			gotURL = r.URL.String()
			gotAuth = r.Header.Get("Authorization")
			gotProject = r.Header.Get("x-goog-user-project")
			body := `{"candidates":[{"content":{"parts":[{"text":"{\"layoutPattern\":\"Vertex-Layout\",\"colorRoles\":{\"accent\":\"#123456\"}}"}]}}]}`
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(body)),
			}, nil
		}),
	}

	analyzer := NewVisionAnalyzer(func(ctx context.Context) (VisionConfig, error) {
		return VisionConfig{
			Provider:     "gemini",
			BearerToken:  "ya29.test-oauth-token",
			GCPProjectID: "my-gcp-project-1",
			GCPLocation:  "europe-west3",
			Model:        "gemini-2.5-flash",
		}, nil
	}, WithVisionHTTPClient(client))

	img := makeTestPNG(t, 200, 200, color.RGBA{R: 18, G: 52, B: 86, A: 255})
	res, err := analyzer.Analyze(context.Background(), VisionRequest{
		Posts: []FetchedPost{{ID: "v1", MediaType: "image", ImageBytes: img}},
	})
	if err != nil {
		t.Fatalf("Analyze failed: %v", err)
	}

	wantURL := "https://europe-west3-aiplatform.googleapis.com/v1/projects/my-gcp-project-1/locations/europe-west3/publishers/google/models/gemini-2.5-flash:generateContent"
	if gotURL != wantURL {
		t.Fatalf("got URL %q, want %q", gotURL, wantURL)
	}
	if gotAuth != "Bearer ya29.test-oauth-token" {
		t.Fatalf("unexpected Authorization: %q", gotAuth)
	}
	if gotProject != "my-gcp-project-1" {
		t.Fatalf("unexpected x-goog-user-project: %q", gotProject)
	}
	if res.LayoutPattern != "Vertex-Layout" {
		t.Fatalf("unexpected layoutPattern: %q", res.LayoutPattern)
	}
}

func TestVisionOpenAIRequestResponse(t *testing.T) {
	var gotPath, gotAuth string
	var gotBody map[string]any

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		if err := json.NewDecoder(r.Body).Decode(&gotBody); err != nil {
			t.Errorf("decode request: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{
				map[string]any{
					"message": map[string]any{
						"content": `{"layoutPattern":"Split-Screen","graphicStyle":"Fotografisch","colorRoles":{"accent":"#00aa88"}}`,
					},
				},
			},
		})
	}))
	defer srv.Close()

	analyzer := NewVisionAnalyzer(func(ctx context.Context) (VisionConfig, error) {
		return VisionConfig{
			Provider: "openai",
			APIKey:   "sk-test1234567890abcdef",
			BaseURL:  srv.URL + "/v1",
		}, nil
	}, WithVisionHTTPClient(srv.Client()))

	img := makeTestPNG(t, 300, 300, color.RGBA{R: 0, G: 170, B: 136, A: 255})
	res, err := analyzer.Analyze(context.Background(), VisionRequest{
		Posts: []FetchedPost{{ID: "o1", MediaType: "image", ImageBytes: img}},
	})
	if err != nil {
		t.Fatalf("Analyze failed: %v", err)
	}
	if gotPath != "/v1/chat/completions" {
		t.Fatalf("unexpected path: %s", gotPath)
	}
	if gotBody["model"] != "gpt-5-mini" {
		t.Fatalf("unexpected default OpenAI model: %v", gotBody["model"])
	}
	if gotAuth != "Bearer sk-test1234567890abcdef" {
		t.Fatalf("unexpected Authorization header: %q", gotAuth)
	}
	if rf, _ := gotBody["response_format"].(map[string]any); rf["type"] != "json_object" {
		t.Fatalf("expected response_format.type=json_object, got %v", gotBody["response_format"])
	}
	msgs, _ := gotBody["messages"].([]any)
	m0, _ := msgs[0].(map[string]any)
	content, _ := m0["content"].([]any)
	if len(content) != 2 {
		t.Fatalf("expected 2 content parts, got %d", len(content))
	}
	imgPart, _ := content[1].(map[string]any)
	imgURL, _ := imgPart["image_url"].(map[string]any)
	uStr, _ := imgURL["url"].(string)
	if !strings.HasPrefix(uStr, "data:image/jpeg;base64,") {
		t.Fatalf("expected jpeg data URI, got prefix %q", uStr[:minInt(len(uStr), 40)])
	}
	if imgURL["detail"] != "high" {
		t.Fatalf("expected detail=high, got %v", imgURL["detail"])
	}
	if res.Provider != "openai" || res.LayoutPattern != "Split-Screen" || res.ColorRoles == nil || res.ColorRoles.Accent != "#00AA88" {
		t.Fatalf("unexpected result: %+v", res)
	}
}

func TestVisionDownscalingAndSelection(t *testing.T) {
	large := makeTestPNG(t, 1600, 1200, color.RGBA{R: 200, G: 100, B: 50, A: 255})
	b64, ok := decodeDownscaleJPEG(large)
	if !ok {
		t.Fatalf("expected valid downscaled JPEG")
	}
	raw, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		t.Fatalf("base64 decode: %v", err)
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("decode jpeg config: %v", err)
	}
	if cfg.Width > visionMaxEdge || cfg.Height > visionMaxEdge {
		t.Fatalf("expected longest edge <= %d, got %dx%d", visionMaxEdge, cfg.Width, cfg.Height)
	}
	if cfg.Width != 768 || cfg.Height != 576 {
		t.Fatalf("expected aspect-preserving 768x576, got %dx%d", cfg.Width, cfg.Height)
	}

	// Corrupt image should be skipped; empty result returns German error.
	small := makeTestPNG(t, 100, 100, color.RGBA{R: 10, G: 20, B: 30, A: 255})
	selected := prepareVisionImages([]FetchedPost{
		{ID: "bad", MediaType: "image", ImageBytes: []byte("not-an-image"), Likes: 999},
		{ID: "img1", MediaType: "image", ImageBytes: small, Likes: 50},
		{ID: "car1", MediaType: "carousel", ImageBytes: small, ExtraImages: [][]byte{small, small}, Likes: 40},
		{ID: "vid1", MediaType: "video", ImageBytes: small, Likes: 30},
	})
	if len(selected) != 4 {
		t.Fatalf("expected 3 primary + 1 carousel extra = 4 images, got %d", len(selected))
	}

	analyzer := NewVisionAnalyzer(func(ctx context.Context) (VisionConfig, error) {
		return VisionConfig{Provider: "openai", APIKey: "sk-1234567890abcdef"}, nil
	})
	_, err = analyzer.Analyze(context.Background(), VisionRequest{
		Posts: []FetchedPost{{ID: "bad", MediaType: "image", ImageBytes: []byte("corrupt")}},
	})
	if err == nil || !strings.Contains(err.Error(), "keine auswertbaren Bilder") {
		t.Fatalf("expected no-valid-images error, got %v", err)
	}
}

func TestVisionRedactsSecretsOnErrors(t *testing.T) {
	aizaKey := "AIzaSySecretLeakKey99999999"
	skKey := "sk-SecretLeakToken1234567890"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":{"message":"invalid key ` + aizaKey + ` and token ` + skKey + `"}}`))
	}))
	defer srv.Close()

	analyzer := NewVisionAnalyzer(func(ctx context.Context) (VisionConfig, error) {
		return VisionConfig{
			Provider: "gemini",
			APIKey:   aizaKey,
			BaseURL:  srv.URL,
		}, nil
	}, WithVisionHTTPClient(srv.Client()))

	img := makeTestPNG(t, 100, 100, color.RGBA{R: 1, G: 2, B: 3, A: 255})
	_, err := analyzer.Analyze(context.Background(), VisionRequest{
		Posts: []FetchedPost{{ID: "1", MediaType: "image", ImageBytes: img}},
	})
	if err == nil {
		t.Fatalf("expected error on HTTP 401")
	}
	if strings.Contains(err.Error(), aizaKey) || strings.Contains(err.Error(), skKey) {
		t.Fatalf("secret leaked in error message: %s", err.Error())
	}
	if !strings.Contains(err.Error(), "[REDACTED]") {
		t.Fatalf("expected [REDACTED] placeholder in error: %s", err.Error())
	}

	// Malformed JSON containing a token must also be redacted.
	badJSONSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"candidates": []any{
				map[string]any{
					"content": map[string]any{
						"parts": []any{
							map[string]any{"text": "{not valid json " + skKey},
						},
					},
				},
			},
		})
	}))
	defer badJSONSrv.Close()

	analyzer2 := NewVisionAnalyzer(func(ctx context.Context) (VisionConfig, error) {
		return VisionConfig{Provider: "gemini", APIKey: aizaKey, BaseURL: badJSONSrv.URL}, nil
	}, WithVisionHTTPClient(badJSONSrv.Client()))

	_, err = analyzer2.Analyze(context.Background(), VisionRequest{
		Posts: []FetchedPost{{ID: "1", MediaType: "image", ImageBytes: img}},
	})
	if err == nil {
		t.Fatalf("expected error on malformed JSON")
	}
	if strings.Contains(err.Error(), aizaKey) || strings.Contains(err.Error(), skKey) {
		t.Fatalf("secret leaked on malformed JSON error: %s", err.Error())
	}
}

func TestVisionAnalyzerStatus(t *testing.T) {
	ctx := context.Background()

	cases := []struct {
		name     string
		cfg      VisionConfig
		wantOK   bool
		wantProv string
	}{
		{"empty", VisionConfig{}, false, ""},
		{"gemini_no_creds", VisionConfig{Provider: "gemini"}, false, ""},
		{"gemini_apikey", VisionConfig{Provider: "gemini", APIKey: "k"}, true, "gemini"},
		{"gemini_bearer", VisionConfig{Provider: "gemini", BearerToken: "t"}, true, "gemini"},
		{"openai_no_key", VisionConfig{Provider: "openai"}, false, ""},
		{"openai_key", VisionConfig{Provider: "openai", APIKey: "sk-x"}, true, "openai"},
		{"unknown", VisionConfig{Provider: "other", APIKey: "k"}, false, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a := NewVisionAnalyzer(func(context.Context) (VisionConfig, error) {
				return tc.cfg, nil
			})
			ok, prov := a.Status(ctx)
			if ok != tc.wantOK || prov != tc.wantProv {
				t.Fatalf("got (%v, %q), want (%v, %q)", ok, prov, tc.wantOK, tc.wantProv)
			}
		})
	}
}

func TestMergeVision(t *testing.T) {
	accID := uuid.New()
	now := time.Now().UTC()
	base := domain.BrandStyleProfile{
		SourceAccountID:      &accID,
		SourcePlatform:       "instagram",
		SourceHandle:         "zenit",
		SampleCount:          12,
		AnalyzedImages:       10,
		VisualStyle:          "Alter Text",
		ColorPalette:         []string{"#112233", "#445566"},
		PreferredAspectRatio: "4:5",
		PreferredMediaKind:   "carousel",
		Tone:                 "Locker",
		WritingStyle:         "Kurz",
		EmojiUsage:           "Moderat",
		CTAStyle:             "Frage am Ende",
		SignatureHashtags:    []string{"#zenit"},
		DoRules:              []string{"Viel Weißraum", "Klare Kontraste"},
		DontRules:            []string{"Keine Wasserzeichen"},
		ImportedAt:           now,
	}

	vr := VisionResult{
		Provider:           "gemini",
		AnalyzedImages:     6,
		LayoutPattern:      "Karten-Grid",
		GraphicStyle:       "Minimalistisch",
		TypographyStyle:    "Geometrische Sans",
		TextOverlayStyle:   "Obere Headline-Box",
		BackgroundStyle:    "Weicher Farbverlauf",
		VideoStyle:         "Dynamische Schnitte",
		VisualElements:     []string{"Rahmen", "Icons"},
		ColorRoles:         &domain.BrandColorRoles{Background: "#112233", Accent: "#FF6600"},
		ImagePromptGuide:   "Minimal card grid",
		VideoPromptGuide:   "Smooth handheld motion",
		VisualStyleSummary: "Moderner Markenlook mit Karten-Grid.",
		DoRules:            []string{"viel weißraum", "Konsistente Typografie"},
		DontRules:          []string{"Keine Stock-Klischees"},
	}

	merged := MergeVision(base, vr, "Immer warmes Licht.")

	// Preserved measured fields.
	if merged.SampleCount != 12 || merged.AnalyzedImages != 10 || merged.PreferredAspectRatio != "4:5" || merged.Tone != "Locker" {
		t.Fatalf("measured fields were not preserved: %+v", merged)
	}
	if merged.VisionAnalyzedImages != 6 || merged.VisionProvider != "gemini" {
		t.Fatalf("vision metadata missing: %+v", merged)
	}
	if merged.LayoutPattern != "Karten-Grid" || merged.ImagePromptGuide != "Minimal card grid" || merged.VideoPromptGuide != "Smooth handheld motion" {
		t.Fatalf("vision design fields not applied: %+v", merged)
	}
	if merged.ColorRoles == nil || merged.ColorRoles.Background != "#112233" || merged.ColorRoles.Accent != "#FF6600" {
		t.Fatalf("color roles not merged: %+v", merged.ColorRoles)
	}
	if !strings.Contains(merged.VisualStyle, "Moderner Markenlook") || !strings.Contains(merged.VisualStyle, "Immer warmes Licht.") {
		t.Fatalf("expected summary + notes combined, got %q", merged.VisualStyle)
	}
	if len(merged.DoRules) != 3 {
		t.Fatalf("expected 3 deduplicated DoRules, got %v", merged.DoRules)
	}
	if len(merged.DontRules) != 2 {
		t.Fatalf("expected 2 DontRules, got %v", merged.DontRules)
	}
}

func TestBuildVisionPromptImageGuideNeutrality(t *testing.T) {
	prompt := buildVisionPrompt(VisionRequest{
		SourcePlatform: "instagram",
		SourceHandle:   "@zenitbrand",
	}, 2)
	if !strings.Contains(prompt, "AI image generation") {
		t.Fatalf("expected vision prompt to contain %q, got:\n%s", "AI image generation", prompt)
	}
	if !strings.Contains(prompt, "Antigravity") {
		t.Fatalf("expected vision prompt to contain %q, got:\n%s", "Antigravity", prompt)
	}
}
