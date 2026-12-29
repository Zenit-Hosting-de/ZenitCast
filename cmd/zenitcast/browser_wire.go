package main

import (
	"context"
	"strings"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/media/browser"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/media/card"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/media/provider"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/settings"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/web"
)

// browserCaptureAdapter bridges env/settings/vault into internal/media/browser
// for both SocialCard (zenit-browser-reel-v1) and the admin probe API.
type browserCaptureAdapter struct {
	cdpURL    string
	chromeBin string
	cfg       *settings.Service
	vault     *web.Vault
}

func (b *browserCaptureAdapter) effectiveConfig() (settings.BrowserCaptureConfig, string) {
	var bc settings.BrowserCaptureConfig
	if b.cfg != nil {
		bc = b.cfg.Media().BrowserCapture
	}
	cdp := strings.TrimSpace(bc.CDPURL)
	if cdp == "" {
		cdp = strings.TrimSpace(b.cdpURL)
	}
	if strings.TrimSpace(bc.SiteBaseURL) == "" {
		bc.SiteBaseURL = "https://zenit-hosting.de"
	}
	if strings.TrimSpace(bc.APIBaseURL) == "" {
		bc.APIBaseURL = "https://api.zenit-hosting.de/api/v1"
	}
	if strings.TrimSpace(bc.AuthMode) == "" {
		bc.AuthMode = browser.AuthSyntheticSession
	}
	return bc, cdp
}

func resolveBrowserURL(base, raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if strings.HasPrefix(raw, "http://") || strings.HasPrefix(raw, "https://") {
		return raw
	}
	base = strings.TrimRight(strings.TrimSpace(base), "/")
	if !strings.HasPrefix(raw, "/") {
		raw = "/" + raw
	}
	return base + raw
}

func (b *browserCaptureAdapter) Status(ctx context.Context) web.BrowserCaptureStatus {
	bc, cdp := b.effectiveConfig()
	var hasSyn, hasPw, hasCk bool
	if b.vault != nil {
		hasSyn, hasPw, hasCk, _ = b.vault.BrowserCredentialsPresence(ctx)
	}
	allowed := bc.AllowedHosts
	if allowed == nil {
		allowed = []string{}
	}
	return web.BrowserCaptureStatus{
		Enabled:           bc.Enabled,
		CDPConfigured:     cdp != "",
		AuthMode:          bc.AuthMode,
		SiteBaseURL:       bc.SiteBaseURL,
		APIBaseURL:        bc.APIBaseURL,
		LoginEmail:        bc.LoginEmail,
		LoginURL:          bc.LoginURL,
		AllowPrivate:      bc.AllowPrivate,
		AllowedHosts:      allowed,
		MaskPII:           bc.ShouldMaskPII(),
		HasSyntheticToken: hasSyn,
		HasLoginPassword:  hasPw,
		HasCookieHeader:   hasCk,
	}
}

func (b *browserCaptureAdapter) capture(ctx context.Context, urls []string, authMode string, maskPII *bool) (browser.CaptureResult, error) {
	bc, cdp := b.effectiveConfig()
	fullURLs := make([]string, 0, len(urls))
	for _, u := range urls {
		if resolved := resolveBrowserURL(bc.SiteBaseURL, u); resolved != "" {
			fullURLs = append(fullURLs, resolved)
		}
	}
	if len(fullURLs) == 0 {
		fullURLs = []string{bc.SiteBaseURL}
	}
	var creds web.BrowserCredentials
	if b.vault != nil {
		creds, _ = b.vault.BrowserCredentials(ctx)
	}
	mask := bc.ShouldMaskPII()
	if maskPII != nil {
		mask = *maskPII
	}
	mode := strings.TrimSpace(authMode)
	if mode == "" {
		mode = browser.AuthAuto
	}
	return browser.Capture(ctx, browser.CaptureRequest{
		URLs:         fullURLs,
		AuthMode:     mode,
		CDPURL:       cdp,
		ChromeBin:    b.chromeBin,
		MaskPII:      mask,
		AllowedHosts: bc.AllowedHosts,
		AllowPrivate: bc.AllowPrivate,
		Auth: &browser.AuthConfig{
			Mode:           bc.AuthMode,
			APIBaseURL:     bc.APIBaseURL,
			LoginURL:       bc.LoginURL,
			Email:          bc.LoginEmail,
			Password:       creds.LoginPassword,
			SyntheticToken: creds.SyntheticToken,
			CookieHeader:   creds.CookieHeader,
			AllowPrivate:   bc.AllowPrivate,
		},
	})
}

// Runner satisfies provider.BrowserCaptureRunner for SocialCard.
func (b *browserCaptureAdapter) Runner(ctx context.Context, req provider.BrowserCaptureRequest) ([]card.BrowserReelScreen, bool, error) {
	res, err := b.capture(ctx, req.URLs, req.AuthMode, req.MaskPII)
	if err != nil {
		return nil, false, err
	}
	screens := make([]card.BrowserReelScreen, 0, len(res.Screens))
	for _, sc := range res.Screens {
		label := "Live-Ansicht auf " + sc.DisplayPath
		if sc.Authenticated {
			label = "Eingeloggt im Kundenpanel"
		}
		if t := strings.TrimSpace(sc.Title); t != "" {
			if idx := strings.IndexAny(t, "|–—"); idx > 0 {
				t = strings.TrimSpace(t[:idx])
			}
			if len([]rune(t)) > 0 && len([]rune(t)) <= 44 {
				label = t
			}
		}
		screens = append(screens, card.BrowserReelScreen{
			Image:         sc.Image,
			DisplayURL:    sc.DisplayPath,
			Label:         label,
			Authenticated: sc.Authenticated,
		})
	}
	return screens, res.Authenticated, nil
}

// Test satisfies web.BrowserCaptureService.
func (b *browserCaptureAdapter) Test(ctx context.Context, req web.BrowserCaptureTestRequest) web.BrowserCaptureTestResult {
	target := strings.TrimSpace(req.URL)
	if target == "" {
		if strings.EqualFold(strings.TrimSpace(req.AuthMode), browser.AuthAuthenticated) {
			target = "/user/dashboard"
		} else {
			target = "/flex"
		}
	}
	res, err := b.capture(ctx, []string{target}, req.AuthMode, nil)
	if err != nil {
		return web.BrowserCaptureTestResult{
			OK:    false,
			URL:   target,
			Error: err.Error(),
		}
	}
	if len(res.Screens) == 0 {
		return web.BrowserCaptureTestResult{
			OK:         false,
			URL:        target,
			DurationMS: res.DurationMS,
			Error:      "no screen captured",
		}
	}
	sc := res.Screens[0]
	return web.BrowserCaptureTestResult{
		OK:            true,
		URL:           sc.URL,
		DisplayPath:   sc.DisplayPath,
		Title:         sc.Title,
		Authenticated: sc.Authenticated,
		Width:         sc.Image.Bounds().Dx(),
		Height:        sc.Image.Bounds().Dy(),
		DurationMS:    res.DurationMS,
	}
}
