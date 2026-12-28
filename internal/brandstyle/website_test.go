package brandstyle

import (
	"context"
	"image/color"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestImportFromWebsite_ExtractsZenitTokens(t *testing.T) {
	ogPNG := makeTestPNG(t, 1200, 630, color.RGBA{R: 14, G: 14, B: 17, A: 255})

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte(`<!doctype html>
<html lang="de">
<head>
  <meta charset="utf-8">
  <meta name="theme-color" content="#060608">
  <meta property="og:title" content="Zenit Hosting">
  <meta name="description" content="Gameserver und Cloud-Hosting in Deutschland">
  <meta property="og:image" content="/assets/og.png">
  <link rel="stylesheet" href="https://fonts.googleapis.com/css2?family=Space+Grotesk:wght@600;700&family=Inter:wght@400;600&display=swap">
  <link rel="stylesheet" href="/assets/tokens.css">
  <style>:root { --accent-alias: var(--accent); }</style>
</head>
<body><h1>Zenit</h1></body>
</html>`))
		case "/assets/tokens.css":
			w.Header().Set("Content-Type", "text/css")
			_, _ = w.Write([]byte(`
:root {
  --bg: #060608;
  --surface: #0e0e11;
  --surface-raised: #15151a;
  --border: #26262c;
  --accent: #e11d48;
  --accent-text: #ff2d4f;
  --text: #f2f2f3;
  --text-muted: #9ca3af;
  --font-display: "Space Grotesk", sans-serif;
  --font-body: "Inter", sans-serif;
  --font-mono: "JetBrains Mono", monospace;
}`))
		case "/assets/og.png":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(ogPNG)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	svc := NewService(Options{
		WebsiteHTTPClient: srv.Client(),
		Now:               func() time.Time { return now },
	})

	useVision := false
	res, err := svc.ImportFromWebsite(context.Background(), WebsiteImportRequest{
		URL:          srv.URL,
		StyleNotes:   "Ruhiger Dark-Tech-Stil",
		UseVision:    &useVision,
		AllowPrivate: true,
	})
	if err != nil {
		t.Fatalf("ImportFromWebsite failed: %v", err)
	}
	p := res.Profile
	if p.SourcePlatform != "website" {
		t.Fatalf("got SourcePlatform %q, want website", p.SourcePlatform)
	}
	if p.ColorRoles == nil {
		t.Fatal("expected ColorRoles to be extracted")
	}
	if p.ColorRoles.Background != "#060608" {
		t.Fatalf("got Background %q, want #060608", p.ColorRoles.Background)
	}
	if p.ColorRoles.Surface != "#0E0E11" {
		t.Fatalf("got Surface %q, want #0E0E11", p.ColorRoles.Surface)
	}
	if p.ColorRoles.Accent != "#E11D48" {
		t.Fatalf("got Accent %q, want #E11D48", p.ColorRoles.Accent)
	}
	if p.ColorRoles.Text != "#F2F2F3" {
		t.Fatalf("got Text %q, want #F2F2F3", p.ColorRoles.Text)
	}
	if p.LightingMood != "Dunkel & kontrastreich" {
		t.Fatalf("got LightingMood %q, want Dunkel & kontrastreich", p.LightingMood)
	}
	if !strings.Contains(p.TypographyStyle, "Space Grotesk") ||
		!strings.Contains(p.TypographyStyle, "Inter") ||
		!strings.Contains(p.TypographyStyle, "JetBrains Mono") {
		t.Fatalf("expected all 3 fonts in TypographyStyle, got %q", p.TypographyStyle)
	}
	if p.AnalyzedImages != 1 {
		t.Fatalf("expected og:image analyzed (1), got %d", p.AnalyzedImages)
	}
}

func TestImportFromWebsite_SSRFBlocksLoopback(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`<html><head><meta name="theme-color" content="#000000"></head></html>`))
	}))
	defer srv.Close()

	// Do NOT pass WebsiteHTTPClient so the real netguard-protected client runs.
	svc := NewService(Options{})
	_, err := svc.ImportFromWebsite(context.Background(), WebsiteImportRequest{
		URL:          srv.URL,
		AllowPrivate: false,
	})
	if err == nil {
		t.Fatal("expected SSRF guard to block loopback URL when AllowPrivate is false")
	}
}

func TestImportFromWebsite_RejectsInvalidURLs(t *testing.T) {
	svc := NewService(Options{})
	for _, raw := range []string{"", "ftp://example.com", "file:///etc/passwd", "https://user:pass@example.com"} {
		if _, err := svc.ImportFromWebsite(context.Background(), WebsiteImportRequest{URL: raw}); err == nil {
			t.Fatalf("expected error for invalid URL %q", raw)
		}
	}
}

func TestImportFromWebsite_RejectsOversizedHTML(t *testing.T) {
	big := strings.Repeat("a", MaxWebsiteHTMLBytes+1024)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(big))
	}))
	defer srv.Close()

	svc := NewService(Options{WebsiteHTTPClient: srv.Client()})
	_, err := svc.ImportFromWebsite(context.Background(), WebsiteImportRequest{
		URL:          srv.URL,
		AllowPrivate: true,
	})
	if err == nil {
		t.Fatal("expected error for oversized HTML document")
	}
}

func TestNormalizeCSSColorAndVarResolution(t *testing.T) {
	props := map[string]string{
		"--base":   "#e11d48",
		"--accent": "var(--base)",
		"--rgb":    "rgb(14, 14, 17)",
		"--short":  "#fff",
	}
	if got := normalizeCSSColorToHex(resolveCSSVarValue(props["--accent"], props, 0)); got != "#E11D48" {
		t.Fatalf("got %q, want #E11D48", got)
	}
	if got := normalizeCSSColorToHex(props["--rgb"]); got != "#0E0E11" {
		t.Fatalf("got %q, want #0E0E11", got)
	}
	if got := normalizeCSSColorToHex(props["--short"]); got != "#FFFFFF" {
		t.Fatalf("got %q, want #FFFFFF", got)
	}
}

func TestImportFromWebsite_BlocksCrossOriginCSSRedirect(t *testing.T) {
	evil := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/css")
		_, _ = w.Write([]byte(`:root { --accent: #123456; }`))
	}))
	defer evil.Close()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte(`<html><head><link rel="stylesheet" href="/redir.css"></head></html>`))
		case "/redir.css":
			http.Redirect(w, r, evil.URL+"/secret.css", http.StatusFound)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	svc := NewService(Options{WebsiteHTTPClient: srv.Client()})
	useVision := false
	res, err := svc.ImportFromWebsite(context.Background(), WebsiteImportRequest{
		URL:          srv.URL,
		UseVision:    &useVision,
		AllowPrivate: true,
	})
	if err != nil {
		t.Fatalf("expected graceful warning on blocked CSS redirect, got err=%v", err)
	}
	if len(res.Warnings) == 0 {
		t.Fatal("expected warning when cross-origin stylesheet redirect is blocked")
	}
	if res.Profile.ColorRoles != nil && res.Profile.ColorRoles.Accent == "#123456" {
		t.Fatal("cross-origin redirected stylesheet must not be loaded")
	}
}

func TestSanitizeWebsiteTextAndPropsCap(t *testing.T) {
	if got := sanitizeWebsiteText("Hello\x00\x07World\n\tTest\xff", 50); got != "HelloWorld Test" {
		t.Fatalf("unexpected sanitized text: %q", got)
	}
	var sb strings.Builder
	for i := 0; i < maxWebsiteCSSProps+200; i++ {
		sb.WriteString("--tok")
		sb.WriteString(strings.Repeat("x", 1))
		sb.WriteString(string(rune('a' + (i % 26))))
		sb.WriteString("-")
		sb.WriteRune(rune('0' + (i / 26 % 10)))
		sb.WriteRune(rune('0' + (i / 260 % 10)))
		sb.WriteRune(rune('0' + (i / 2600 % 10)))
		sb.WriteString(": #112233; ")
	}
	props := extractCSSCustomProperties([]string{sb.String()})
	if len(props) > maxWebsiteCSSProps {
		t.Fatalf("props map exceeded cap %d: got %d", maxWebsiteCSSProps, len(props))
	}
}
