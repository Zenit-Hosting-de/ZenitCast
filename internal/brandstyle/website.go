package brandstyle

import (
	"context"
	"errors"
	"fmt"
	"html"
	"io"
	"log/slog"
	"math"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/netguard"
)

const (
	// MaxWebsiteHTMLBytes caps fetched HTML document size (2 MiB).
	MaxWebsiteHTMLBytes = 2 << 20
	// MaxWebsiteCSSBytes caps each fetched same-origin stylesheet (1 MiB).
	MaxWebsiteCSSBytes = 1 << 20
	// MaxWebsiteCSSFiles caps the number of same-origin CSS files fetched.
	MaxWebsiteCSSFiles = 3
	// WebsiteFetchTimeout bounds each website/CSS request.
	WebsiteFetchTimeout = 15 * time.Second

	maxWebsiteStyleTags = 64
	maxWebsiteLinkTags  = 256
	maxWebsiteMetaTags  = 256
	maxWebsiteCSSProps  = 2048
)

// WebsiteImportRequest requests extracting design tokens and visual brand signals
// from a public website URL (e.g. https://zenit-hosting.de).
type WebsiteImportRequest struct {
	URL          string
	StyleNotes   string
	UseVision    *bool
	AllowPrivate bool
}

var (
	styleTagRe        = regexp.MustCompile(`(?is)<style[^>]*>(.*?)</style>`)
	linkTagRe         = regexp.MustCompile(`(?is)<link\b[^>]*>`)
	metaTagRe         = regexp.MustCompile(`(?is)<meta\b[^>]*>`)
	attrRe            = regexp.MustCompile(`(?is)([a-zA-Z0-9_:-]+)\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s"'=<>` + "`" + `]+))`)
	cssCustomPropRe   = regexp.MustCompile(`(--[a-zA-Z0-9_-]+)\s*:\s*([^;{}]+)`)
	cssVarRefRe       = regexp.MustCompile(`var\(\s*(--[a-zA-Z0-9_-]+)\s*(?:,\s*([^)]+))?\)`)
	cssHexColorRe     = regexp.MustCompile(`#([0-9a-fA-F]{6}|[0-9a-fA-F]{3})\b`)
	cssRGBColorRe     = regexp.MustCompile(`(?i)rgba?\(\s*(\d{1,3})\s*[,\s]\s*(\d{1,3})\s*[,\s]\s*(\d{1,3})(?:\s*[,/]\s*([0-9.]+%?))?\s*\)`)
	googleFontParamRe = regexp.MustCompile(`(?i)family=([^&]+)`)
)

func newWebsiteHTTPClientWithPolicy(timeout time.Duration, allowPrivate, sameOriginRedirects bool) *http.Client {
	if timeout <= 0 {
		timeout = WebsiteFetchTimeout
	}
	tr := &http.Transport{
		DisableCompression:    true,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          10,
		IdleConnTimeout:       30 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: timeout,
		ExpectContinueTimeout: 1 * time.Second,
	}
	dialer := &net.Dialer{
		Timeout:   10 * time.Second,
		KeepAlive: 30 * time.Second,
	}
	netguard.Guard(tr, dialer, func(ap netip.AddrPort) error {
		return netguard.Check(ap, !allowPrivate)
	})
	return &http.Client{
		Transport: tr,
		Timeout:   timeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return errors.New("zu viele Weiterleitungen")
			}
			if req.URL.Scheme != "https" && req.URL.Scheme != "http" {
				return errors.New("nur HTTP(S)-Weiterleitungen sind erlaubt")
			}
			if req.URL.User != nil {
				return errors.New("weiterleitungen mit eingebetteten Zugangsdaten sind nicht erlaubt")
			}
			if len(via) > 0 && strings.EqualFold(via[len(via)-1].URL.Scheme, "https") && !strings.EqualFold(req.URL.Scheme, "https") {
				return errors.New("weiterleitung von HTTPS auf HTTP ist nicht erlaubt")
			}
			if sameOriginRedirects && len(via) > 0 && !sameOrigin(via[0].URL, req.URL) {
				return errors.New("weiterleitung zu einer anderen Origin ist nicht erlaubt")
			}
			return nil
		},
	}
}

func sanitizeWebsiteText(raw string, maxRunes int) string {
	s := strings.ToValidUTF8(raw, "")
	s = strings.Map(func(r rune) rune {
		if r == '\n' || r == '\r' || r == '\t' {
			return ' '
		}
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, s)
	s = strings.Join(strings.Fields(s), " ")
	if maxRunes > 0 {
		rs := []rune(s)
		if len(rs) > maxRunes {
			return strings.TrimSpace(string(rs[:maxRunes]))
		}
	}
	return s
}

func wrapSameOriginRedirectClient(base *http.Client) *http.Client {
	if base == nil {
		return newWebsiteHTTPClientWithPolicy(WebsiteFetchTimeout, false, true)
	}
	cp := *base
	prevCheck := base.CheckRedirect
	cp.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if prevCheck != nil {
			if err := prevCheck(req, via); err != nil {
				return err
			}
		} else if len(via) >= 10 {
			return errors.New("zu viele Weiterleitungen")
		}
		if req.URL.User != nil {
			return errors.New("weiterleitungen mit eingebetteten Zugangsdaten sind nicht erlaubt")
		}
		if len(via) > 0 && !sameOrigin(via[0].URL, req.URL) {
			return errors.New("weiterleitung zu einer anderen Origin ist nicht erlaubt")
		}
		return nil
	}
	return &cp
}

// ImportFromWebsite fetches a website's HTML and up to 3 same-origin stylesheets,
// extracts CSS design tokens, webfont hints, theme-color, og:image, and dark/light
// polarity, and maps them into a BrandStyleProfile.
func (s *Service) ImportFromWebsite(ctx context.Context, req WebsiteImportRequest) (ImportResult, error) {
	rawURL := strings.TrimSpace(req.URL)
	if rawURL == "" {
		return ImportResult{}, errors.New("bitte eine Website-URL (z. B. https://zenit-hosting.de) angeben")
	}
	parsedURL, err := url.Parse(rawURL)
	if err != nil || (parsedURL.Scheme != "https" && parsedURL.Scheme != "http") || parsedURL.Hostname() == "" || parsedURL.User != nil {
		return ImportResult{}, errors.New("gib eine gültige http(s)-URL ohne Zugangsdaten an")
	}

	client := s.websiteClient
	var cssClient *http.Client
	if client == nil {
		client = newWebsiteHTTPClientWithPolicy(WebsiteFetchTimeout, req.AllowPrivate, false)
		cssClient = newWebsiteHTTPClientWithPolicy(WebsiteFetchTimeout, req.AllowPrivate, true)
		defer client.CloseIdleConnections()
		defer cssClient.CloseIdleConnections()
	} else {
		cssClient = wrapSameOriginRedirectClient(client)
	}

	warnings := make([]string, 0)
	htmlBytes, finalURL, err := fetchWebsiteBytes(ctx, client, parsedURL.String(), MaxWebsiteHTMLBytes, "text/html,application/xhtml+xml;q=0.9,*/*;q=0.5")
	if err != nil {
		return ImportResult{}, fmt.Errorf("website konnte nicht abgerufen werden: %s", sanitizeErrorForLog(err))
	}
	htmlStr := strings.ToValidUTF8(string(htmlBytes), "")

	// Extract inline <style> blocks (capped).
	cssChunks := make([]string, 0, MaxWebsiteCSSFiles+4)
	for _, m := range styleTagRe.FindAllStringSubmatch(htmlStr, maxWebsiteStyleTags) {
		if len(m) > 1 && strings.TrimSpace(m[1]) != "" {
			cssChunks = append(cssChunks, m[1])
		}
	}

	// Extract <link> tags (same-origin stylesheets + Google/Bunny webfont links).
	sheetURLs := make([]string, 0, MaxWebsiteCSSFiles)
	fontFamilies := make([]string, 0, 6)
	seenFonts := make(map[string]bool)
	addFont := func(name string) {
		clean := cleanFontFamily(name)
		if clean == "" {
			return
		}
		key := strings.ToLower(clean)
		if seenFonts[key] {
			return
		}
		seenFonts[key] = true
		fontFamilies = append(fontFamilies, clean)
	}

	for _, tag := range linkTagRe.FindAllString(htmlStr, maxWebsiteLinkTags) {
		attrs := parseHTMLAttrs(tag)
		rel := strings.ToLower(attrs["rel"])
		href := strings.TrimSpace(html.UnescapeString(attrs["href"]))
		if href == "" {
			continue
		}
		if !strings.Contains(rel, "stylesheet") {
			continue
		}
		resolved, err := finalURL.Parse(href)
		if err != nil || (resolved.Scheme != "https" && resolved.Scheme != "http") {
			continue
		}
		hostLower := strings.ToLower(resolved.Hostname())
		if strings.Contains(hostLower, "fonts.googleapis.com") || strings.Contains(hostLower, "fonts.bunny.net") {
			for _, f := range extractWebFontFamilies(resolved.RawQuery) {
				addFont(f)
			}
			continue
		}
		if sameOrigin(finalURL, resolved) && len(sheetURLs) < MaxWebsiteCSSFiles {
			sURL := resolved.String()
			if !containsString(sheetURLs, sURL) {
				sheetURLs = append(sheetURLs, sURL)
			}
		}
	}

	for _, cssURL := range sheetURLs {
		cssBytes, _, err := fetchWebsiteBytes(ctx, cssClient, cssURL, MaxWebsiteCSSBytes, "text/css,*/*;q=0.5")
		if err != nil {
			warnings = append(warnings, fmt.Sprintf("Stylesheet %s konnte nicht geladen werden.", cssURL))
			continue
		}
		cssChunks = append(cssChunks, strings.ToValidUTF8(string(cssBytes), ""))
	}

	// Parse meta tags (theme-color, og:image, twitter:image, description, color-scheme).
	var themeColor, ogImageURL, pageTitle, metaDesc, colorScheme string
	for _, tag := range metaTagRe.FindAllString(htmlStr, maxWebsiteMetaTags) {
		attrs := parseHTMLAttrs(tag)
		name := strings.ToLower(strings.TrimSpace(attrs["name"]))
		prop := strings.ToLower(strings.TrimSpace(attrs["property"]))
		content := sanitizeWebsiteText(html.UnescapeString(attrs["content"]), 500)
		if content == "" {
			continue
		}
		switch {
		case name == "theme-color" && themeColor == "":
			themeColor = normalizeCSSColorToHex(content)
		case name == "color-scheme" && colorScheme == "":
			colorScheme = strings.ToLower(content)
		case (prop == "og:image" || name == "twitter:image") && ogImageURL == "":
			if u, err := finalURL.Parse(content); err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.User == nil {
				ogImageURL = u.String()
			}
		case prop == "og:title" && pageTitle == "":
			pageTitle = content
		case name == "description" && metaDesc == "":
			metaDesc = content
		}
	}

	// Parse CSS custom properties across all style chunks.
	props := extractCSSCustomProperties(cssChunks)
	resolve := func(names ...string) string {
		for _, n := range names {
			if v := resolveCSSVarValue(props[strings.ToLower(n)], props, 0); v != "" {
				return v
			}
		}
		return ""
	}

	bgHex := normalizeCSSColorToHex(resolve("--bg", "--background", "--color-bg", "--surface-canvas"))
	surfaceHex := normalizeCSSColorToHex(resolve("--surface", "--color-surface", "--card-bg"))
	surfaceRaisedHex := normalizeCSSColorToHex(resolve("--surface-raised", "--surface-elevated", "--color-surface-raised"))
	borderHex := normalizeCSSColorToHex(resolve("--border", "--color-border", "--border-color"))
	accentHex := normalizeCSSColorToHex(resolve("--accent", "--color-accent", "--primary", "--brand", "--color-primary"))
	accentTextHex := normalizeCSSColorToHex(resolve("--accent-text", "--color-accent-text", "--accent-light"))
	textHex := normalizeCSSColorToHex(resolve("--text", "--color-text", "--foreground", "--fg"))
	textMutedHex := normalizeCSSColorToHex(resolve("--text-muted", "--color-text-muted", "--muted"))

	if accentHex == "" && themeColor != "" {
		accentHex = themeColor
	}
	if bgHex == "" && themeColor != "" && !strings.EqualFold(themeColor, accentHex) {
		bgHex = themeColor
	}

	fontDisplay := cleanFontFamily(resolve("--font-display", "--font-heading", "--font-title"))
	fontBody := cleanFontFamily(resolve("--font-body", "--font-sans", "--font-base"))
	fontMono := cleanFontFamily(resolve("--font-mono", "--font-code"))

	if fontDisplay != "" {
		addFont(fontDisplay)
	}
	if fontBody != "" {
		addFont(fontBody)
	}
	if fontMono != "" {
		addFont(fontMono)
	}

	// Build color palette (deduplicated, ordered by visual prominence).
	palette := make([]string, 0, 8)
	addPalette := func(hex string) {
		if hex == "" || !reHexColor.MatchString(hex) {
			return
		}
		upper := strings.ToUpper(hex)
		if !containsString(palette, upper) && len(palette) < 8 {
			palette = append(palette, upper)
		}
	}
	addPalette(accentHex)
	addPalette(accentTextHex)
	addPalette(bgHex)
	addPalette(surfaceHex)
	addPalette(surfaceRaisedHex)
	addPalette(textHex)
	addPalette(textMutedHex)
	addPalette(borderHex)
	addPalette(themeColor)

	// Polarity detection from luminance of background/surface/theme-color or color-scheme.
	polarity := detectPolarity(bgHex, surfaceHex, themeColor, colorScheme)

	styleNotes := sanitizeStyleNotes(req.StyleNotes)
	now := s.now()
	if now.IsZero() {
		now = time.Now().UTC()
	}

	profile := domain.BrandStyleProfile{
		SourcePlatform:       "website",
		SourceHandle:         finalURL.Hostname(),
		SampleCount:          1 + len(sheetURLs),
		ColorPalette:         palette,
		SignatureHashtags:    []string{},
		DoRules:              []string{},
		DontRules:            []string{},
		TopSamples:           []domain.BrandStyleSample{},
		PreferredAspectRatio: "4:5",
		PreferredMediaKind:   "image",
		ImportedAt:           now,
	}

	if bgHex != "" || surfaceHex != "" || accentHex != "" || textHex != "" {
		profile.ColorRoles = &domain.BrandColorRoles{
			Background: bgHex,
			Surface:    surfaceHex,
			Accent:     accentHex,
			Text:       textHex,
		}
	}

	if polarity == "dark" {
		profile.LightingMood = "Dunkel & kontrastreich"
		profile.BackgroundStyle = "Flacher Dark-Tech-Hintergrund ohne unruhige Verläufe"
		if bgHex != "" {
			profile.BackgroundStyle = fmt.Sprintf("Dunkle Fläche (%s) mit klaren Trennlinien", bgHex)
		}
	} else if polarity == "light" {
		profile.LightingMood = "Hell & luftig"
		profile.BackgroundStyle = "Heller, reduzierter Hintergrund mit viel Weißraum"
		if bgHex != "" {
			profile.BackgroundStyle = fmt.Sprintf("Helle Fläche (%s) mit ruhigem Kontrast", bgHex)
		}
	}

	if fontDisplay != "" || fontBody != "" || fontMono != "" || len(fontFamilies) > 0 {
		parts := make([]string, 0, 3)
		if fontDisplay != "" {
			parts = append(parts, "Display: "+fontDisplay)
		}
		if fontBody != "" {
			parts = append(parts, "Fließtext: "+fontBody)
		}
		if fontMono != "" {
			parts = append(parts, "Zahlen/Code: "+fontMono)
		}
		if len(parts) == 0 {
			parts = append(parts, strings.Join(fontFamilies, ", "))
		}
		profile.TypographyStyle = strings.Join(parts, " · ")
	}

	if borderHex != "" || surfaceRaisedHex != "" {
		profile.LayoutPattern = "Klare Karten-Struktur mit feinen Rahmenlinien und konsistenten Abständen"
		profile.GraphicStyle = "Sachliche, moderne UI-/Editorial-Grafik aus den Website-Tokens"
	} else {
		profile.GraphicStyle = "Abgeleitet aus den Website-Design-Tokens"
	}

	// Build summary and rules.
	summaryParts := make([]string, 0, 5)
	summaryParts = append(summaryParts, fmt.Sprintf("Design-Tokens von %s", finalURL.Hostname()))
	if profile.LightingMood != "" {
		summaryParts = append(summaryParts, "Stimmung: "+profile.LightingMood)
	}
	if len(palette) > 0 {
		summaryParts = append(summaryParts, "Farben: "+strings.Join(palette[:min(5, len(palette))], ", "))
	}
	if profile.TypographyStyle != "" {
		summaryParts = append(summaryParts, "Typografie: "+profile.TypographyStyle)
	}
	if styleNotes != "" {
		summaryParts = append(summaryParts, "Hinweise: "+styleNotes)
	}
	profile.VisualStyle = strings.Join(summaryParts, ". ") + "."

	profile.DoRules, profile.DontRules = synthesizeRules(profile, styleNotes)
	if fontMono != "" {
		profile.DoRules = append(profile.DoRules, fmt.Sprintf("Preise, Zahlen und Versionsangaben in %s setzen.", fontMono))
	}
	if polarity == "dark" {
		profile.DontRules = append(profile.DontRules, "Keine hellen Standard-Templates ohne dunkle Basisfläche mischen.")
	}
	profile.ImagePromptGuide, profile.VideoPromptGuide = synthesizePromptGuides(profile)

	if len(props) == 0 && len(fontFamilies) == 0 && themeColor == "" {
		warnings = append(warnings, "Auf der Website wurden keine CSS-Design-Tokens (:root --*) oder theme-color-Angaben gefunden.")
	}

	// Optional og:image download & Vision-AI enrichment.
	var visionErrMsg string
	if ogImageURL != "" {
		imgData, _, imgErr := fetchWebsiteBytes(ctx, client, ogImageURL, MaxImageBytes, "image/*,*/*;q=0.5")
		if imgErr != nil {
			warnings = append(warnings, "og:image konnte nicht geladen werden.")
		} else if _, mimeErr := DetectAllowedImageMIME(imgData); mimeErr == nil {
			post := FetchedPost{
				ID:         "website-og-image",
				Caption:    strings.TrimSpace(pageTitle + "\n" + metaDesc),
				MediaType:  "image",
				ImageURL:   ogImageURL,
				ImageBytes: imgData,
				Permalink:  finalURL.String(),
				Timestamp:  now,
			}
			imgStats := analyzeImages([]FetchedPost{post})
			profile.AnalyzedImages = imgStats.analyzedImages
			if len(palette) == 0 && len(imgStats.palette) > 0 {
				profile.ColorPalette = imgStats.palette
			}
			useVision := req.UseVision == nil || *req.UseVision
			if useVision && s.vision != nil && imgStats.analyzedImages > 0 {
				if ready, _ := s.vision.Status(ctx); ready {
					vr, verr := s.vision.Analyze(ctx, VisionRequest{
						Posts:          []FetchedPost{post},
						Palette:        profile.ColorPalette,
						StyleNotes:     styleNotes,
						SourcePlatform: "website",
						SourceHandle:   finalURL.Hostname(),
					})
					if verr == nil {
						profile = MergeVision(profile, vr, styleNotes)
					} else {
						visionErrMsg = sanitizeErrorForLog(verr)
						warnings = append(warnings, "Vision-KI-Analyse des og:image fehlgeschlagen: "+truncateRunes(visionErrMsg, 220))
						log := s.log
						if log == nil {
							log = slog.Default()
						}
						log.Warn("brand style website og:image vision failed", "error", visionErrMsg)
					}
				}
			}
		} else {
			warnings = append(warnings, "og:image hat ein nicht unterstütztes Format und wurde übersprungen.")
		}
	}

	return ImportResult{
		Profile:     profile,
		Warnings:    warnings,
		VisionError: visionErrMsg,
	}, nil
}

func fetchWebsiteBytes(ctx context.Context, client *http.Client, rawURL string, maxBytes int64, accept string) ([]byte, *url.URL, error) {
	reqCtx, cancel := context.WithTimeout(ctx, WebsiteFetchTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, nil, err
	}
	req.Header.Set("User-Agent", "ZenitCast-BrandStyle/2.0")
	if accept != "" {
		req.Header.Set("Accept", accept)
	}

	resp, err := client.Do(req)
	if err != nil {
		return nil, nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	if resp.ContentLength > maxBytes {
		return nil, nil, fmt.Errorf("antwort überschreitet %d Bytes", maxBytes)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return nil, nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, nil, fmt.Errorf("antwort überschreitet %d Bytes", maxBytes)
	}
	final := resp.Request.URL
	if final == nil {
		final, _ = url.Parse(rawURL)
	}
	return data, final, nil
}

func parseHTMLAttrs(tag string) map[string]string {
	out := make(map[string]string)
	matches := attrRe.FindAllStringSubmatch(tag, -1)
	for _, m := range matches {
		key := strings.ToLower(m[1])
		val := m[2]
		if val == "" {
			val = m[3]
		}
		if val == "" {
			val = m[4]
		}
		out[key] = val
	}
	return out
}

func extractCSSCustomProperties(chunks []string) map[string]string {
	out := make(map[string]string)
	for _, css := range chunks {
		if len(out) >= maxWebsiteCSSProps {
			break
		}
		for _, m := range cssCustomPropRe.FindAllStringSubmatch(css, maxWebsiteCSSProps) {
			name := strings.ToLower(strings.TrimSpace(m[1]))
			val := sanitizeWebsiteText(strings.TrimSuffix(strings.TrimSpace(m[2]), "!important"), 200)
			if name == "" || val == "" {
				continue
			}
			// Prefer the first declared value (typically :root tokens).
			if _, exists := out[name]; !exists {
				if len(out) >= maxWebsiteCSSProps {
					break
				}
				out[name] = val
			}
		}
	}
	return out
}

func resolveCSSVarValue(raw string, props map[string]string, depth int) string {
	val := strings.TrimSpace(raw)
	if val == "" || depth > 4 {
		return val
	}
	m := cssVarRefRe.FindStringSubmatch(val)
	if m == nil {
		return val
	}
	ref := strings.ToLower(strings.TrimSpace(m[1]))
	if target, ok := props[ref]; ok && strings.TrimSpace(target) != "" {
		return resolveCSSVarValue(target, props, depth+1)
	}
	if len(m) > 2 && strings.TrimSpace(m[2]) != "" {
		return resolveCSSVarValue(m[2], props, depth+1)
	}
	return ""
}

func normalizeCSSColorToHex(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if m := cssHexColorRe.FindStringSubmatch(s); m != nil {
		h := strings.ToUpper(m[1])
		if len(h) == 3 {
			return "#" + string([]byte{h[0], h[0], h[1], h[1], h[2], h[2]})
		}
		if len(h) == 6 {
			return "#" + h
		}
	}
	if m := cssRGBColorRe.FindStringSubmatch(s); m != nil {
		r, err1 := strconv.Atoi(m[1])
		g, err2 := strconv.Atoi(m[2])
		b, err3 := strconv.Atoi(m[3])
		if err1 == nil && err2 == nil && err3 == nil && r <= 255 && g <= 255 && b <= 255 {
			return fmt.Sprintf("#%02X%02X%02X", r, g, b)
		}
	}
	return ""
}

func cleanFontFamily(raw string) string {
	s := sanitizeWebsiteText(raw, 120)
	if s == "" {
		return ""
	}
	first := strings.Split(s, ",")[0]
	first = strings.TrimSpace(strings.Trim(first, `"'`))
	if first == "" {
		return ""
	}
	lower := strings.ToLower(first)
	switch lower {
	case "inherit", "initial", "unset", "sans-serif", "serif", "monospace", "system-ui", "ui-sans-serif", "ui-monospace":
		return ""
	}
	if len([]rune(first)) > 80 {
		return ""
	}
	return first
}

func extractWebFontFamilies(rawQuery string) []string {
	var out []string
	for _, m := range googleFontParamRe.FindAllStringSubmatch(rawQuery, -1) {
		decoded, err := url.QueryUnescape(m[1])
		if err != nil {
			decoded = m[1]
		}
		// Google Fonts v2 format: Family+Name:wght@400;600
		name, _, _ := strings.Cut(decoded, ":")
		name = strings.TrimSpace(strings.ReplaceAll(name, "+", " "))
		if name != "" {
			out = append(out, name)
		}
	}
	return out
}

func detectPolarity(bgHex, surfaceHex, themeColor, colorScheme string) string {
	for _, hex := range []string{bgHex, surfaceHex, themeColor} {
		if hex == "" {
			continue
		}
		if lum, ok := hexRelativeLuminance(hex); ok {
			if lum < 0.35 {
				return "dark"
			}
			return "light"
		}
	}
	if strings.Contains(colorScheme, "dark") && !strings.Contains(colorScheme, "light dark") {
		return "dark"
	}
	if strings.Contains(colorScheme, "light") {
		return "light"
	}
	return ""
}

func hexRelativeLuminance(hex string) (float64, bool) {
	if !reHexColor.MatchString(hex) {
		return 0, false
	}
	r, err1 := strconv.ParseUint(hex[1:3], 16, 8)
	g, err2 := strconv.ParseUint(hex[3:5], 16, 8)
	b, err3 := strconv.ParseUint(hex[5:7], 16, 8)
	if err1 != nil || err2 != nil || err3 != nil {
		return 0, false
	}
	chanLum := func(c uint64) float64 {
		v := float64(c) / 255.0
		if v <= 0.03928 {
			return v / 12.92
		}
		return math.Pow((v+0.055)/1.055, 2.4)
	}
	return 0.2126*chanLum(r) + 0.7152*chanLum(g) + 0.0722*chanLum(b), true
}
