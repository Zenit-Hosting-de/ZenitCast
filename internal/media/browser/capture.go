package browser

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"image"
	"image/draw"
	_ "image/png"
	"math"
	"net"
	"net/netip"
	"net/url"
	"strings"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/netguard"
)

const (
	defaultViewportW      = 450
	defaultViewportH      = 760
	defaultScaleFactor    = 2.0
	defaultMaxScrollCSS   = 2000
	defaultWaitAfterLoad  = 1200 * time.Millisecond
	defaultCaptureTimeout = 65 * time.Second
	minPerURLBudget       = 12 * time.Second
	maxPerURLBudget       = 35 * time.Second
	maxScreensPerCapture  = 3

	// MaxCapturedPNGBytes caps the decoded PNG payload size per screenshot.
	MaxCapturedPNGBytes = 16 << 20
	// MaxCapturedImageDim caps each image axis (width/height) in pixels.
	MaxCapturedImageDim = 4096
	// MaxCapturedPixels caps total width*height pixels per captured screenshot.
	MaxCapturedPixels = 16_000_000

	maxCapturedPNGBytes = MaxCapturedPNGBytes
	maxCapturedImageDim = MaxCapturedImageDim
	maxCapturedPixels   = MaxCapturedPixels
)

// ErrCaptureTimeout indicates a browser capture or page navigation exceeded
// its allocated time budget.
var ErrCaptureTimeout = errors.New("browser: Zeitüberschreitung bei der Seitenaufnahme")

// CaptureRequest describes a live headless-Chrome capture batch (1..3 URLs).
type CaptureRequest struct {
	URLs              []string
	AuthMode          string // anonymous | authenticated | auto | synthetic_session | login_api | login_form | cookie
	CDPURL            string
	ChromeBin         string
	Auth              *AuthConfig
	ViewportWidth     int
	ViewportHeight    int
	DeviceScaleFactor float64
	MaxScrollHeight   int // CSS pixels
	MaskPII           bool
	AllowedHosts      []string
	AllowPrivate      bool
	WaitAfterLoad     time.Duration
	// allowLoopbackForTest bypasses loopback rejection in unit tests only.
	allowLoopbackForTest bool
}

// CapturedScreen represents one Retina RGBA screenshot captured from Chrome.
type CapturedScreen struct {
	URL              string
	DisplayPath      string
	Title            string
	Authenticated    bool
	Image            *image.RGBA
	ViewportHeightPx int
}

// CaptureResult holds all captured screens for a single Capture call.
type CaptureResult struct {
	Screens       []CapturedScreen
	Authenticated bool
	DurationMS    int64
}

// Capture opens an isolated headless-Chrome context, optionally authenticates
// (via synthetic session, login API, login form, or cookie header), navigates
// to each URL, cleans cookie/chat overlays, optionally masks PII, triggers lazy
// images, and returns Retina RGBA screenshots.
func Capture(ctx context.Context, req CaptureRequest) (CaptureResult, error) {
	started := time.Now()
	if len(req.URLs) == 0 {
		return CaptureResult{}, errors.New("browser: at least one url is required")
	}
	urls := make([]string, 0, min(len(req.URLs), maxScreensPerCapture))
	for _, raw := range req.URLs {
		u := strings.TrimSpace(raw)
		if u == "" {
			continue
		}
		if err := validateTargetURL(ctx, u, req.AllowedHosts, req.AllowPrivate, req.allowLoopbackForTest); err != nil {
			return CaptureResult{}, err
		}
		urls = append(urls, u)
		if len(urls) >= maxScreensPerCapture {
			break
		}
	}
	if len(urls) == 0 {
		return CaptureResult{}, errors.New("browser: no valid urls provided")
	}

	vw := req.ViewportWidth
	if vw <= 0 {
		vw = defaultViewportW
	}
	vh := req.ViewportHeight
	if vh <= 0 {
		vh = defaultViewportH
	}
	dsf := req.DeviceScaleFactor
	if dsf <= 0 {
		dsf = defaultScaleFactor
	}
	maxScroll := req.MaxScrollHeight
	if maxScroll <= 0 {
		maxScroll = defaultMaxScrollCSS
	}
	waitLoad := req.WaitAfterLoad
	if waitLoad <= 0 {
		waitLoad = defaultWaitAfterLoad
	}

	capCtx, cancel := context.WithTimeout(ctx, defaultCaptureTimeout)
	defer cancel()

	client, err := connectCDP(capCtx, req.CDPURL, req.ChromeBin)
	if err != nil {
		return CaptureResult{}, formatCaptureError(err, "", req.Auth)
	}
	defer func() { _ = client.Close() }()

	ic, err := client.newIsolatedContext(capCtx)
	if err != nil {
		return CaptureResult{}, formatCaptureError(fmt.Errorf("browser: create isolated context: %w", err), "", req.Auth)
	}
	defer ic.Close()

	// Enable required CDP domains.
	for _, domain := range []string{"Network.enable", "Page.enable", "Runtime.enable"} {
		if err := client.call(capCtx, ic.sessionID, domain, nil, nil); err != nil {
			return CaptureResult{}, formatCaptureError(fmt.Errorf("browser: %s: %w", domain, err), "", req.Auth)
		}
	}
	if err := client.call(capCtx, ic.sessionID, "Emulation.setDeviceMetricsOverride", map[string]any{
		"width":             vw,
		"height":            vh,
		"deviceScaleFactor": dsf,
		"mobile":            true,
	}, nil); err != nil {
		return CaptureResult{}, formatCaptureError(fmt.Errorf("browser: set viewport: %w", err), "", req.Auth)
	}
	_ = client.call(capCtx, ic.sessionID, "Emulation.setEmulatedMedia", map[string]any{
		"features": []map[string]string{
			{"name": "prefers-color-scheme", "value": "dark"},
		},
	}, nil)

	wantAuth := resolveShouldAuthenticate(req.AuthMode, urls, req.Auth)
	if wantAuth {
		authCfg := req.Auth
		if authCfg != nil {
			cp := *authCfg
			if !cp.AllowPrivate {
				cp.AllowPrivate = req.AllowPrivate
			}
			authCfg = &cp
		}
		if authCfg != nil && authCfg.effectiveStrategy() == AuthSyntheticSession {
			_ = client.call(capCtx, ic.sessionID, "Network.setUserAgentOverride", map[string]any{
				"userAgent": syntheticUserAgent,
			}, nil)
		}
		authCleanup, err := acquireAuth(capCtx, ic, urls[0], authCfg)
		if err != nil {
			return CaptureResult{}, formatCaptureError(err, displayPathForURL(urls[0]), req.Auth)
		}
		defer authCleanup()
	}

	screens := make([]CapturedScreen, 0, len(urls))
	var (
		lastTimeoutErr    error
		lastTimeoutTarget string
	)
	for idx, rawURL := range urls {
		targetLabel := displayPathForURL(rawURL)
		if err := capCtx.Err(); err != nil {
			if len(screens) > 0 && errors.Is(err, context.DeadlineExceeded) {
				break
			}
			return CaptureResult{}, formatCaptureError(err, targetLabel, req.Auth)
		}

		urlCtx := capCtx
		var urlCancel context.CancelFunc
		if deadline, ok := capCtx.Deadline(); ok {
			rem := time.Until(deadline)
			if rem <= 0 {
				if len(screens) > 0 {
					break
				}
				return CaptureResult{}, formatCaptureError(context.DeadlineExceeded, targetLabel, req.Auth)
			}
			budget := computePerURLBudget(rem, len(urls)-idx)
			urlCtx, urlCancel = context.WithTimeout(capCtx, budget)
		}

		screen, err := captureSingleURL(urlCtx, client, ic, rawURL, vw, vh, dsf, maxScroll, waitLoad, wantAuth, req.MaskPII)
		if urlCancel != nil {
			urlCancel()
		}
		if err != nil {
			isTimeout := errors.Is(err, ErrCaptureTimeout) || errors.Is(err, context.DeadlineExceeded)
			if isTimeout {
				// Preserve already-captured screens if the overall capture
				// deadline expired while working on a subsequent URL.
				if capCtx.Err() != nil {
					if len(screens) > 0 && errors.Is(capCtx.Err(), context.DeadlineExceeded) {
						break
					}
					return CaptureResult{}, formatCaptureError(err, targetLabel, req.Auth)
				}
				// If a single URL hit its per-URL budget while the overall capture
				// still has time left and additional URLs remain, stop loading and
				// continue so one slow page does not starve subsequent screens.
				if len(urls) > 1 {
					stopCtx, stopCancel := context.WithTimeout(context.Background(), 2*time.Second)
					_ = client.call(stopCtx, ic.sessionID, "Page.stopLoading", nil, nil)
					stopCancel()
					lastTimeoutErr = err
					lastTimeoutTarget = targetLabel
					continue
				}
			}
			return CaptureResult{}, formatCaptureError(err, targetLabel, req.Auth)
		}

		screens = append(screens, screen)
	}

	if len(screens) == 0 {
		if lastTimeoutErr != nil {
			return CaptureResult{}, formatCaptureError(lastTimeoutErr, lastTimeoutTarget, req.Auth)
		}
		return CaptureResult{}, formatCaptureError(ErrCaptureTimeout, "", req.Auth)
	}

	return CaptureResult{
		Screens:       screens,
		Authenticated: wantAuth,
		DurationMS:    time.Since(started).Milliseconds(),
	}, nil
}

func captureSingleURL(
	ctx context.Context,
	client *cdpClient,
	ic *isolatedContext,
	rawURL string,
	vw, vh int,
	dsf float64,
	maxScroll int,
	waitLoad time.Duration,
	wantAuth, maskPII bool,
) (CapturedScreen, error) {
	if err := navigateAndSettle(ctx, ic, rawURL, waitLoad); err != nil {
		return CapturedScreen{}, fmt.Errorf("browser: navigate %s: %w", displayPathForURL(rawURL), err)
	}

	curURL, _ := ic.evalString(ctx, "location.href")
	if curURL == "" {
		curURL = rawURL
	}
	if wantAuth && !looksLikeLoginURL(rawURL) && looksLikeLoginURL(curURL) {
		return CapturedScreen{}, fmt.Errorf("%w: Weiterleitung auf %s", ErrAuthRequired, displayPathForURL(curURL))
	}

	// Wait for Angular @defer / lazy chunks and skeleton loaders before cleaning overlays.
	if waited, _ := ic.evalString(ctx, waitForContentReadyScript); waited == "ready" || waited == "waited" {
		if err := waitContext(ctx, 250*time.Millisecond); err != nil {
			return CapturedScreen{}, err
		}
	}

	// Hide cookie banners/chat widgets, trigger lazy images, wait briefly,
	// and optionally mask PII inside authenticated views.
	_, _ = ic.evalString(ctx, cleanupDOMScript(maskPII && wantAuth))
	_, _ = ic.evalString(ctx, scrollLazyLoadScript)
	if err := waitContext(ctx, 350*time.Millisecond); err != nil {
		return CapturedScreen{}, err
	}
	_, _ = ic.evalString(ctx, "window.scrollTo(0, 0); 'ok'")
	// Re-run wait + cleanup after scroll so late-mounted @defer blocks, onboarding dialogs, or fixed bottom bars settle cleanly.
	_, _ = ic.evalString(ctx, waitForContentReadyScript)
	_, _ = ic.evalString(ctx, cleanupDOMScript(maskPII && wantAuth))

	var dims struct {
		ScrollHeight float64 `json:"scrollHeight"`
		Title        string  `json:"title"`
	}
	_ = ic.evalJSON(ctx, `({
		scrollHeight: Math.max(document.documentElement ? document.documentElement.scrollHeight : 0, document.body ? document.body.scrollHeight : 0),
		title: document.title || ''
	})`, &dims)

	clipH := clampClipHeight(vh, vw, dims.ScrollHeight, maxScroll, dsf)

	var shotRes struct {
		Data string `json:"data"`
	}
	if err := client.call(ctx, ic.sessionID, "Page.captureScreenshot", map[string]any{
		"format":                "png",
		"fromSurface":           true,
		"captureBeyondViewport": true,
		"clip": map[string]any{
			"x":      0,
			"y":      0,
			"width":  float64(vw),
			"height": clipH,
			"scale":  1,
		},
	}, &shotRes); err != nil {
		return CapturedScreen{}, fmt.Errorf("browser: capture screenshot: %w", err)
	}
	if shotRes.Data == "" {
		return CapturedScreen{}, errors.New("browser: empty screenshot payload")
	}
	if len(shotRes.Data) > base64.StdEncoding.EncodedLen(maxCapturedPNGBytes) {
		shotRes.Data = ""
		return CapturedScreen{}, errors.New("browser: screenshot payload exceeds limit")
	}
	pngBytes, err := base64.StdEncoding.DecodeString(shotRes.Data)
	shotRes.Data = ""
	if err != nil {
		return CapturedScreen{}, fmt.Errorf("browser: decode screenshot base64: %w", err)
	}
	if len(pngBytes) > maxCapturedPNGBytes {
		pngBytes = nil
		return CapturedScreen{}, errors.New("browser: screenshot PNG exceeds size limit")
	}
	rgba, err := decodeGuardedPNG(pngBytes)
	shotRes.Data = ""
	pngBytes = nil
	if err != nil {
		return CapturedScreen{}, err
	}

	return CapturedScreen{
		URL:              curURL,
		DisplayPath:      displayPathForURL(curURL),
		Title:            strings.TrimSpace(dims.Title),
		Authenticated:    wantAuth,
		Image:            rgba,
		ViewportHeightPx: int(float64(vh) * dsf),
	}, nil
}

// clampClipHeight bounds the CSS capture height so the resulting Retina PNG
// stays within both maxScroll and MaxCapturedImageDim/MaxCapturedPixels before
// requesting Page.captureScreenshot from Chrome.
func clampClipHeight(vh, vw int, scrollHeight float64, maxScroll int, dsf float64) float64 {
	maxClipH := float64(maxScroll)
	if dsf > 0 {
		if dimCap := math.Floor(float64(MaxCapturedImageDim) / dsf); dimCap > 0 && dimCap < maxClipH {
			maxClipH = dimCap
		}
		if pxW := float64(vw) * dsf; pxW > 0 {
			if pixCap := math.Floor(float64(MaxCapturedPixels) / (pxW * dsf)); pixCap > 0 && pixCap < maxClipH {
				maxClipH = pixCap
			}
		}
	}
	clipH := float64(vh)
	if scrollHeight > clipH {
		clipH = scrollHeight
	}
	if clipH > maxClipH {
		clipH = maxClipH
	}
	if clipH < 1 {
		clipH = 1
	}
	return clipH
}

// computeNavWait couples the loadEventFired wait to the remaining per-URL
// context budget so a slow page never consumes the entire URL deadline before
// fonts, cleanup, and screenshot capture can run.
func computeNavWait(ctx context.Context) time.Duration {
	const defaultNavWait = 15 * time.Second
	deadline, ok := ctx.Deadline()
	if !ok {
		return defaultNavWait
	}
	rem := time.Until(deadline)
	if rem <= 0 {
		return 0
	}
	half := rem / 2
	if half < defaultNavWait {
		return half
	}
	return defaultNavWait
}

// computePerURLBudget divides the remaining capture deadline fairly across
// remaining URLs, bounded to [12s, 35s] and never exceeding remaining.
func computePerURLBudget(remaining time.Duration, remainingURLs int) time.Duration {
	if remaining <= 0 {
		return 0
	}
	if remainingURLs <= 0 {
		remainingURLs = 1
	}
	budget := remaining / time.Duration(remainingURLs)
	if budget < minPerURLBudget {
		budget = minPerURLBudget
	}
	if budget > maxPerURLBudget {
		budget = maxPerURLBudget
	}
	if budget > remaining {
		budget = remaining
	}
	return budget
}

func waitContext(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

func formatCaptureError(err error, target string, authCfg *AuthConfig) error {
	if err == nil {
		return nil
	}
	var secrets []string
	if authCfg != nil {
		secrets = append(secrets, authCfg.Password, authCfg.SyntheticToken, authCfg.CookieHeader)
	}

	switch {
	case errors.Is(err, ErrCaptureTimeout) || errors.Is(err, context.DeadlineExceeded):
		if target != "" {
			return fmt.Errorf("%w: Seite %s hat das Zeitbudget überschritten", ErrCaptureTimeout, target)
		}
		return fmt.Errorf("%w: Die Seitenaufnahme hat das Zeitbudget überschritten", ErrCaptureTimeout)
	case errors.Is(err, context.Canceled):
		return context.Canceled
	case errors.Is(err, ErrAuthRequired):
		if target != "" && strings.Contains(err.Error(), "Weiterleitung auf ") {
			return fmt.Errorf("%w: Anmeldung erforderlich (Weiterleitung von %s auf Anmeldeseite)", ErrAuthRequired, target)
		}
		return fmt.Errorf("%w: Anmeldung für die geschützte Ansicht fehlgeschlagen – bitte Zugangsdaten oder Session-Konfiguration prüfen", ErrAuthRequired)
	case errors.Is(err, ErrChromeUnavailable):
		return fmt.Errorf("%w: Headless-Chrome ist derzeit nicht erreichbar oder konnte nicht gestartet werden", ErrChromeUnavailable)
	default:
		msg := redactSecret(err.Error(), secrets...)
		if nl := strings.IndexByte(msg, '\n'); nl >= 0 {
			msg = strings.TrimSpace(msg[:nl])
		}
		if runes := []rune(msg); len(runes) > 240 {
			msg = string(runes[:240])
		}
		return errors.New(msg)
	}
}

func navigateAndSettle(ctx context.Context, ic *isolatedContext, rawURL string, waitAfterLoad time.Duration) error {
	loaded, cancelWait := ic.client.waitEvent(ic.sessionID, "Page.loadEventFired")
	defer cancelWait()

	var navRes struct {
		ErrorText string `json:"errorText"`
	}
	if err := ic.client.call(ctx, ic.sessionID, "Page.navigate", map[string]any{
		"url": rawURL,
	}, &navRes); err != nil {
		return err
	}
	if navRes.ErrorText != "" {
		return fmt.Errorf("navigation error: %s", navRes.ErrorText)
	}

	navWait := computeNavWait(ctx)
	if navWait <= 0 {
		if err := ctx.Err(); err != nil {
			return err
		}
	} else {
		navTimer := time.NewTimer(navWait)
		defer navTimer.Stop()
		select {
		case <-loaded:
		case <-navTimer.C:
		case <-ctx.Done():
			return ctx.Err()
		}
	}

	// Wait for document fonts & brief Angular hydration settle.
	_, _ = ic.evalString(ctx, `(async () => {
		try {
			if (document.fonts && document.fonts.ready) {
				await Promise.race([document.fonts.ready, new Promise(r => setTimeout(r, 1500))]);
			}
		} catch (_) {}
		return document.readyState;
	})()`)

	if waitAfterLoad > 0 {
		if err := waitContext(ctx, waitAfterLoad); err != nil {
			return err
		}
	}
	return nil
}

func decodeGuardedPNG(data []byte) (*image.RGBA, error) {
	if len(data) == 0 {
		return nil, errors.New("browser: empty screenshot payload")
	}
	if len(data) > maxCapturedPNGBytes {
		return nil, errors.New("browser: screenshot PNG exceeds size limit")
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("browser: decode screenshot config: %w", err)
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > maxCapturedImageDim || cfg.Height > maxCapturedImageDim || int64(cfg.Width)*int64(cfg.Height) > maxCapturedPixels {
		return nil, fmt.Errorf("browser: screenshot dimensions %dx%d exceed limits", cfg.Width, cfg.Height)
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("browser: decode screenshot png: %w", err)
	}
	b := img.Bounds()
	if b.Dx() <= 0 || b.Dy() <= 0 || b.Dx() > maxCapturedImageDim || b.Dy() > maxCapturedImageDim || int64(b.Dx())*int64(b.Dy()) > maxCapturedPixels {
		return nil, fmt.Errorf("browser: decoded screenshot dimensions %dx%d exceed limits", b.Dx(), b.Dy())
	}
	if rgba, ok := img.(*image.RGBA); ok && b.Min == (image.Point{}) {
		return rgba, nil
	}
	rgba := image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	draw.Draw(rgba, rgba.Bounds(), img, b.Min, draw.Src)
	return rgba, nil
}

func validateTargetURL(ctx context.Context, rawURL string, allowedHosts []string, allowPrivate, allowLoopbackForTest bool) error {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return fmt.Errorf("browser: invalid url: %w", err)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return fmt.Errorf("browser: unsupported url scheme %q", u.Scheme)
	}
	host := strings.ToLower(u.Hostname())
	if host == "" {
		return errors.New("browser: url missing hostname")
	}

	if len(allowedHosts) > 0 {
		matched := false
		for _, h := range allowedHosts {
			h = strings.ToLower(strings.TrimSpace(h))
			if h == "" {
				continue
			}
			if host == h || strings.HasSuffix(host, "."+h) {
				matched = true
				break
			}
		}
		if !matched {
			return fmt.Errorf("browser: host %q is not in allowedHosts", host)
		}
	}

	if ip, err := netip.ParseAddr(host); err == nil {
		if allowLoopbackForTest && ip.IsLoopback() {
			return nil
		}
		if err := netguard.Check(netip.AddrPortFrom(ip, 443), !allowPrivate); err != nil {
			return fmt.Errorf("browser: host %q blocked: %w", host, err)
		}
		return nil
	}

	if allowLoopbackForTest && host == "localhost" {
		return nil
	}
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return fmt.Errorf("browser: host %q blocked: %w", host, netguard.ErrBlocked)
	}

	resCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	addrs, err := net.DefaultResolver.LookupNetIP(resCtx, "ip", host)
	if err != nil {
		if !allowPrivate && len(allowedHosts) == 0 {
			return fmt.Errorf("browser: host %q lookup failed: %w", host, err)
		}
		return nil
	}
	for _, addr := range addrs {
		if allowLoopbackForTest && addr.IsLoopback() {
			continue
		}
		if err := netguard.Check(netip.AddrPortFrom(addr, 443), !allowPrivate); err != nil {
			return fmt.Errorf("browser: host %q resolved to blocked address: %w", host, err)
		}
	}
	return nil
}

func displayPathForURL(rawURL string) string {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return rawURL
	}
	host := strings.TrimPrefix(strings.ToLower(u.Hostname()), "www.")
	p := strings.TrimRight(u.Path, "/")
	if p == "" {
		return host
	}
	out := host + p
	if len([]rune(out)) > 48 {
		r := []rune(out)
		return string(r[:45]) + "..."
	}
	return out
}

const waitForContentReadyScript = `(async () => {
	const deadline = Date.now() + 5000;
	let waited = false;
	while (Date.now() < deadline) {
		const busy = document.querySelector('z-skeleton, .prf-placeholder, [aria-busy="true"], app-load-state[state="loading"]');
		if (!busy) return waited ? 'waited' : 'ok';
		waited = true;
		await new Promise(r => setTimeout(r, 150));
	}
	return 'timeout';
})()`

const scrollLazyLoadScript = `(async () => {
	const h = Math.min(document.documentElement ? document.documentElement.scrollHeight : 0, 2200);
	for (let y = 0; y <= h; y += 520) {
		window.scrollTo(0, y);
		await new Promise(r => setTimeout(r, 90));
	}
	window.scrollTo(0, 0);
	return 'ok';
})()`

func cleanupDOMScript(maskPII bool) string {
	maskJS := ""
	if maskPII {
		maskJS = `
		try {
			const emailRe = /[a-zA-Z0-9._%+-]+@[a-zA-Z0-9.-]+\.[a-zA-Z]{2,}/g;
			const ibanRe = /\b[A-Z]{2}\d{2}(?:\s?\d{4}){3,5}\b/g;
			const synthUserRe = /zenit-synthetic/gi;
			const walker = document.createTreeWalker(document.body, NodeFilter.SHOW_TEXT);
			let node;
			while ((node = walker.nextNode())) {
				const t = node.nodeValue || '';
				const hasEmail = t.includes('@');
				const hasSynth = /zenit-synthetic/i.test(t);
				const hasIban = ibanRe.test(t);
				ibanRe.lastIndex = 0;
				if (!hasEmail && !hasSynth && !hasIban) continue;
				let next = t
					.replace(emailRe, 'demo@zenit-hosting.de')
					.replace(ibanRe, 'DE** **** **** **** ****')
					.replace(synthUserRe, 'demo-kunde');
				if (next !== t) node.nodeValue = next;
			}
		} catch (_) {}`
	}
	return fmt.Sprintf(`(() => {
		try {
			const emojiRe = /\p{Extended_Pictographic}\uFE0F?/gu;
			const emojiWalker = document.createTreeWalker(document.body, NodeFilter.SHOW_TEXT);
			let enode;
			while ((enode = emojiWalker.nextNode())) {
				const t = enode.nodeValue || '';
				const next = t.replace(emojiRe, '').replace(/  +/g, ' ');
				if (next !== t) enode.nodeValue = next;
			}
		} catch (_) {}
		try {
			if (!document.getElementById('zenitcast-capture-cleanup-style')) {
				const style = document.createElement('style');
				style.id = 'zenitcast-capture-cleanup-style';
				style.textContent = [
					'app-cookie-banner, [id*="cookie" i], [class*="cookie" i], [id*="consent" i], [class*="consent" i],',
					'[aria-label*="cookie" i], [aria-label*="consent" i], [aria-label*="einwilligung" i],',
					'.cdk-overlay-container [class*="cookie" i], .crisp-client, #hubspot-messages-iframe-container,',
					'#intercom-container, [id*="tawk" i], [class*="chat-widget" i], .z-toast-container,',
					'app-tutorial-overlay, [class*="tutorial-overlay" i], [class*="onboarding" i], [data-placement="bottom-sheet"],',
					'z-bottom-nav, [class*="bottom-nav" i], [class*="tab-bar" i] {',
					'  display: none !important; visibility: hidden !important; opacity: 0 !important;',
					'}',
					'html, body { scrollbar-width: none !important; }',
					'::-webkit-scrollbar { display: none !important; }'
				].join('\n');
				(document.head || document.documentElement).appendChild(style);
			}
		} catch (_) {}
		try {
			document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', code: 'Escape', bubbles: true }));
			document.querySelectorAll('[role="dialog"][aria-modal="true"], dialog[open]').forEach((el) => {
				if (typeof el.close === 'function') {
					try { el.close(); } catch (_) {}
				}
				el.style.setProperty('display', 'none', 'important');
				el.style.setProperty('visibility', 'hidden', 'important');
			});
			const vh = window.innerHeight || 0;
			if (vh > 0) {
				document.querySelectorAll('nav, [role="navigation"], div, footer, section, aside, z-bottom-nav').forEach((el) => {
					const cs = getComputedStyle(el);
					if (cs.position !== 'fixed') return;
					const rect = el.getBoundingClientRect();
					if (rect.height > 0 && rect.height <= 120 && rect.bottom >= vh - 24 && rect.top >= vh - 150) {
						el.style.setProperty('display', 'none', 'important');
						el.style.setProperty('visibility', 'hidden', 'important');
					}
				});
			}
		} catch (_) {}
		%s
		return 'ok';
	})()`, maskJS)
}
