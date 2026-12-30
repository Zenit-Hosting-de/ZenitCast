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
	maxScreensPerCapture  = 3
	maxCapturedPNGBytes   = 16 << 20
	maxCapturedImageDim   = 4096
	maxCapturedPixels     = 16_000_000
)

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
		return CaptureResult{}, err
	}
	defer func() { _ = client.Close() }()

	ic, err := client.newIsolatedContext(capCtx)
	if err != nil {
		return CaptureResult{}, fmt.Errorf("browser: create isolated context: %w", err)
	}
	defer ic.Close()

	// Enable required CDP domains.
	for _, domain := range []string{"Network.enable", "Page.enable", "Runtime.enable"} {
		if err := client.call(capCtx, ic.sessionID, domain, nil, nil); err != nil {
			return CaptureResult{}, fmt.Errorf("browser: %s: %w", domain, err)
		}
	}
	if err := client.call(capCtx, ic.sessionID, "Emulation.setDeviceMetricsOverride", map[string]any{
		"width":             vw,
		"height":            vh,
		"deviceScaleFactor": dsf,
		"mobile":            true,
	}, nil); err != nil {
		return CaptureResult{}, fmt.Errorf("browser: set viewport: %w", err)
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
			return CaptureResult{}, err
		}
		defer authCleanup()
	}

	screens := make([]CapturedScreen, 0, len(urls))
	for _, rawURL := range urls {
		if err := navigateAndSettle(capCtx, ic, rawURL, waitLoad); err != nil {
			return CaptureResult{}, fmt.Errorf("browser: navigate %s: %w", displayPathForURL(rawURL), err)
		}

		curURL, _ := ic.evalString(capCtx, "location.href")
		if curURL == "" {
			curURL = rawURL
		}
		if wantAuth && !looksLikeLoginURL(rawURL) && looksLikeLoginURL(curURL) {
			return CaptureResult{}, fmt.Errorf("%w: redirected to %s", ErrAuthRequired, displayPathForURL(curURL))
		}

		// Wait for Angular @defer / lazy chunks and skeleton loaders before cleaning overlays.
		if waited, _ := ic.evalString(capCtx, waitForContentReadyScript); waited == "ready" || waited == "waited" {
			select {
			case <-capCtx.Done():
				return CaptureResult{}, capCtx.Err()
			case <-time.After(250 * time.Millisecond):
			}
		}

		// Hide cookie banners/chat widgets, trigger lazy images, wait briefly,
		// and optionally mask PII inside authenticated views.
		_, _ = ic.evalString(capCtx, cleanupDOMScript(req.MaskPII && wantAuth))
		_, _ = ic.evalString(capCtx, scrollLazyLoadScript)
		select {
		case <-capCtx.Done():
			return CaptureResult{}, capCtx.Err()
		case <-time.After(350 * time.Millisecond):
		}
		_, _ = ic.evalString(capCtx, "window.scrollTo(0, 0); 'ok'")
		// Re-run wait + cleanup after scroll so late-mounted @defer blocks, onboarding dialogs, or fixed bottom bars settle cleanly.
		_, _ = ic.evalString(capCtx, waitForContentReadyScript)
		_, _ = ic.evalString(capCtx, cleanupDOMScript(req.MaskPII && wantAuth))

		var dims struct {
			ScrollHeight float64 `json:"scrollHeight"`
			Title        string  `json:"title"`
		}
		_ = ic.evalJSON(capCtx, `({
			scrollHeight: Math.max(document.documentElement ? document.documentElement.scrollHeight : 0, document.body ? document.body.scrollHeight : 0),
			title: document.title || ''
		})`, &dims)

		clipH := float64(vh)
		if dims.ScrollHeight > clipH {
			clipH = dims.ScrollHeight
		}
		if clipH > float64(maxScroll) {
			clipH = float64(maxScroll)
		}

		var shotRes struct {
			Data string `json:"data"`
		}
		if err := client.call(capCtx, ic.sessionID, "Page.captureScreenshot", map[string]any{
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
			return CaptureResult{}, fmt.Errorf("browser: capture screenshot: %w", err)
		}
		if shotRes.Data == "" {
			return CaptureResult{}, errors.New("browser: empty screenshot payload")
		}
		if len(shotRes.Data) > maxCapturedPNGBytes*2 {
			return CaptureResult{}, errors.New("browser: screenshot payload exceeds limit")
		}
		pngBytes, err := base64.StdEncoding.DecodeString(shotRes.Data)
		if err != nil {
			return CaptureResult{}, fmt.Errorf("browser: decode screenshot base64: %w", err)
		}
		if len(pngBytes) > maxCapturedPNGBytes {
			return CaptureResult{}, errors.New("browser: screenshot PNG exceeds size limit")
		}
		rgba, err := decodeGuardedPNG(pngBytes)
		if err != nil {
			return CaptureResult{}, err
		}

		screens = append(screens, CapturedScreen{
			URL:              curURL,
			DisplayPath:      displayPathForURL(curURL),
			Title:            strings.TrimSpace(dims.Title),
			Authenticated:    wantAuth,
			Image:            rgba,
			ViewportHeightPx: int(float64(vh) * dsf),
		})
	}

	return CaptureResult{
		Screens:       screens,
		Authenticated: wantAuth,
		DurationMS:    time.Since(started).Milliseconds(),
	}, nil
}

func navigateAndSettle(ctx context.Context, ic *isolatedContext, rawURL string, waitAfterLoad time.Duration) error {
	loaded := ic.client.waitEvent(ic.sessionID, "Page.loadEventFired")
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

	navTimer := time.NewTimer(15 * time.Second)
	defer navTimer.Stop()
	select {
	case <-loaded:
	case <-navTimer.C:
	case <-ctx.Done():
		return ctx.Err()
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
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(waitAfterLoad):
		}
	}
	return nil
}

func decodeGuardedPNG(data []byte) (*image.RGBA, error) {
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
	if err == nil {
		for _, addr := range addrs {
			if allowLoopbackForTest && addr.IsLoopback() {
				continue
			}
			if err := netguard.Check(netip.AddrPortFrom(addr, 443), !allowPrivate); err != nil {
				return fmt.Errorf("browser: host %q resolved to blocked address: %w", host, err)
			}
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
