package browser

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/netguard"
)

// Authentication modes for browser captures.
const (
	AuthNone             = "none"
	AuthAnonymous        = "anonymous"
	AuthAuthenticated    = "authenticated"
	AuthBoth             = "both"
	AuthAuto             = "auto"
	AuthSyntheticSession = "synthetic_session"
	AuthLoginAPI         = "login_api"
	AuthLoginForm        = "login_form"
	AuthCookie           = "cookie"
)

const (
	syntheticUserAgent = "ZenitCastBrowser/1.0 (ZenitSyntheticCheck)"
)

var (
	// ErrAuthRequired indicates an authenticated capture either lacked
	// credentials or was redirected back to a login screen.
	ErrAuthRequired = errors.New("browser: authenticated session required")
)

// AuthConfig configures how authenticated captures acquire session cookies.
// Secret fields are never formatted into errors or logs.
type AuthConfig struct {
	Mode           string // synthetic_session | login_api | login_form | cookie | anonymous | none
	APIBaseURL     string
	LoginURL       string
	Email          string
	Password       string
	SyntheticToken string
	CookieHeader   string
	AllowPrivate   bool
	// httpClient overrides the guarded HTTP client in tests only.
	httpClient *http.Client
}

// String redacts all secret fields.
func (c AuthConfig) String() string {
	return fmt.Sprintf("AuthConfig{Mode:%q APIBaseURL:%q LoginURL:%q Email:%q hasPassword:%t hasSynthetic:%t hasCookie:%t}",
		c.Mode, c.APIBaseURL, c.LoginURL, c.Email,
		c.Password != "", c.SyntheticToken != "", c.CookieHeader != "")
}

// cdpCookie maps cleanly to CDP Network.setCookie parameters.
type cdpCookie struct {
	Name     string  `json:"name"`
	Value    string  `json:"value"`
	Domain   string  `json:"domain,omitempty"`
	Path     string  `json:"path,omitempty"`
	Secure   bool    `json:"secure,omitempty"`
	HTTPOnly bool    `json:"httpOnly,omitempty"`
	URL      string  `json:"url,omitempty"`
	SameSite string  `json:"sameSite,omitempty"`
	Expires  float64 `json:"expires,omitempty"`
}

func (c *AuthConfig) hasAnyCredentials() bool {
	if c == nil {
		return false
	}
	return strings.TrimSpace(c.SyntheticToken) != "" ||
		(strings.TrimSpace(c.Email) != "" && strings.TrimSpace(c.Password) != "") ||
		strings.TrimSpace(c.CookieHeader) != ""
}

func (c *AuthConfig) effectiveStrategy() string {
	if c == nil {
		return AuthAnonymous
	}
	switch strings.ToLower(strings.TrimSpace(c.Mode)) {
	case "", AuthNone, AuthAnonymous:
		if strings.TrimSpace(c.SyntheticToken) != "" {
			return AuthSyntheticSession
		}
		if strings.TrimSpace(c.CookieHeader) != "" {
			return AuthCookie
		}
		if strings.TrimSpace(c.Email) != "" && strings.TrimSpace(c.Password) != "" {
			return AuthLoginAPI
		}
		return AuthAnonymous
	case AuthSyntheticSession:
		return AuthSyntheticSession
	case AuthLoginAPI:
		return AuthLoginAPI
	case AuthLoginForm:
		return AuthLoginForm
	case AuthCookie:
		return AuthCookie
	case AuthAuthenticated, AuthBoth, AuthAuto:
		if strings.TrimSpace(c.SyntheticToken) != "" {
			return AuthSyntheticSession
		}
		if strings.TrimSpace(c.CookieHeader) != "" {
			return AuthCookie
		}
		if strings.TrimSpace(c.Email) != "" && strings.TrimSpace(c.Password) != "" {
			return AuthLoginAPI
		}
		return AuthAnonymous
	default:
		return strings.ToLower(strings.TrimSpace(c.Mode))
	}
}

func isProtectedRoute(rawURL string) bool {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return false
	}
	p := strings.ToLower(u.Path)
	for _, prefix := range []string{"/user", "/dashboard", "/panel", "/admin", "/account", "/settings"} {
		if p == prefix || strings.HasPrefix(p, prefix+"/") {
			return true
		}
	}
	return false
}

// resolveShouldAuthenticate returns whether this capture should run logged in.
func resolveShouldAuthenticate(requestedMode string, urls []string, authCfg *AuthConfig) bool {
	mode := strings.ToLower(strings.TrimSpace(requestedMode))
	switch mode {
	case AuthNone, AuthAnonymous:
		return false
	case AuthAuthenticated, AuthSyntheticSession, AuthLoginAPI, AuthLoginForm, AuthCookie:
		return true
	case "", AuthAuto:
		if !authCfg.hasAnyCredentials() {
			return false
		}
		for _, u := range urls {
			if isProtectedRoute(u) {
				return true
			}
		}
		return false
	default:
		return false
	}
}

func newGuardedHTTPClient(allowPrivate bool, override *http.Client) (*http.Client, func()) {
	if override != nil {
		return override, func() {}
	}
	tr := &http.Transport{
		ForceAttemptHTTP2:   true,
		MaxIdleConns:        10,
		IdleConnTimeout:     30 * time.Second,
		TLSHandshakeTimeout: 10 * time.Second,
	}
	dialer := &net.Dialer{Timeout: 15 * time.Second, KeepAlive: 15 * time.Second}
	netguard.Guard(tr, dialer, func(ap netip.AddrPort) error {
		return netguard.Check(ap, !allowPrivate)
	})
	return &http.Client{
		Transport: tr,
		Timeout:   25 * time.Second,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return errors.New("too many redirects")
			}
			return nil
		},
	}, tr.CloseIdleConnections
}

func redactSecret(msg string, secrets ...string) string {
	if msg == "" || len(secrets) == 0 {
		return msg
	}
	seen := make(map[string]struct{}, len(secrets)*4)
	candidates := make([]string, 0, len(secrets)*4)
	addCandidate := func(v string) {
		v = strings.TrimSpace(v)
		if len(v) < 4 {
			return
		}
		for _, variant := range []string{v, url.QueryEscape(v), url.PathEscape(v)} {
			if len(variant) < 4 {
				continue
			}
			if _, ok := seen[variant]; ok {
				continue
			}
			seen[variant] = struct{}{}
			candidates = append(candidates, variant)
		}
	}
	for _, s := range secrets {
		trimmed := strings.TrimSpace(s)
		if trimmed == "" {
			continue
		}
		addCandidate(trimmed)
		// Also redact individual cookie values when a full Cookie header
		// ("name=value; other=value2") is supplied.
		if strings.ContainsRune(trimmed, '=') {
			for _, part := range strings.Split(trimmed, ";") {
				kv := strings.SplitN(strings.TrimSpace(part), "=", 2)
				if len(kv) != 2 {
					continue
				}
				val := strings.Trim(strings.TrimSpace(kv[1]), `"`)
				addCandidate(val)
			}
		}
	}
	sort.Slice(candidates, func(i, j int) bool {
		return len(candidates[i]) > len(candidates[j])
	})
	out := msg
	for _, c := range candidates {
		out = strings.ReplaceAll(out, c, "[REDACTED]")
	}
	return out
}

// acquireAuth establishes session cookies inside ic and returns a cleanup
// function (e.g. DELETE /synthetic/session).
func acquireAuth(ctx context.Context, ic *isolatedContext, targetURL string, cfg *AuthConfig) (func(), error) {
	noop := func() {}
	if cfg == nil {
		return noop, fmt.Errorf("%w: no authentication config provided", ErrAuthRequired)
	}
	targetParsed, err := url.Parse(targetURL)
	if err != nil {
		return noop, fmt.Errorf("invalid target url: %w", err)
	}

	strategy := cfg.effectiveStrategy()
	switch strategy {
	case AuthSyntheticSession:
		tok := strings.TrimSpace(cfg.SyntheticToken)
		if tok == "" {
			return noop, fmt.Errorf("%w: synthetic session token not configured", ErrAuthRequired)
		}
		apiBase := strings.TrimRight(strings.TrimSpace(cfg.APIBaseURL), "/")
		if apiBase == "" {
			return noop, fmt.Errorf("%w: apiBaseUrl required for synthetic_session", ErrAuthRequired)
		}
		sessionURL := apiBase + "/synthetic/session"
		hc, closeIdle := newGuardedHTTPClient(cfg.AllowPrivate, cfg.httpClient)
		cleanupIdle := true
		defer func() {
			if cleanupIdle {
				closeIdle()
			}
		}()

		req, err := http.NewRequestWithContext(ctx, http.MethodPost, sessionURL, nil)
		if err != nil {
			return noop, fmt.Errorf("build synthetic session request: %s", redactSecret(err.Error(), tok))
		}
		req.Header.Set("X-Zenit-Synthetic-Token", tok)
		req.Header.Set("User-Agent", syntheticUserAgent)
		req.Header.Set("X-Zenit-Client", "zenitcast")

		resp, err := hc.Do(req)
		if err != nil {
			return noop, fmt.Errorf("synthetic session request failed: %s", redactSecret(err.Error(), tok))
		}
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusNoContent && resp.StatusCode != http.StatusOK {
			return noop, fmt.Errorf("%w: synthetic session HTTP %d: %s",
				ErrAuthRequired, resp.StatusCode, redactSecret(strings.TrimSpace(string(body)), tok))
		}

		cookies := parseSetCookies(resp.Cookies(), resp.Request.URL, targetParsed)
		if len(cookies) == 0 {
			return noop, fmt.Errorf("%w: synthetic session returned no cookies", ErrAuthRequired)
		}
		if err := setCDPCookies(ctx, ic, cookies); err != nil {
			return noop, fmt.Errorf("inject synthetic cookies: %w", err)
		}

		cleanupIdle = false
		closeFn := func() {
			defer closeIdle()
			delCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			delReq, err := http.NewRequestWithContext(delCtx, http.MethodDelete, sessionURL, nil)
			if err != nil {
				return
			}
			delReq.Header.Set("X-Zenit-Client", "zenitcast")
			delReq.Header.Set("User-Agent", syntheticUserAgent)
			for _, ck := range resp.Cookies() {
				delReq.AddCookie(ck)
			}
			if dr, err := hc.Do(delReq); err == nil {
				_ = dr.Body.Close()
			}
		}
		return closeFn, nil

	case AuthLoginAPI:
		email := strings.TrimSpace(cfg.Email)
		pass := cfg.Password
		if email == "" || pass == "" {
			return noop, fmt.Errorf("%w: email and password required for login_api", ErrAuthRequired)
		}
		loginURL := strings.TrimSpace(cfg.LoginURL)
		if loginURL == "" {
			apiBase := strings.TrimRight(strings.TrimSpace(cfg.APIBaseURL), "/")
			if apiBase == "" {
				return noop, fmt.Errorf("%w: loginUrl or apiBaseUrl required for login_api", ErrAuthRequired)
			}
			loginURL = apiBase + "/auth/login"
		}
		hc, closeIdle := newGuardedHTTPClient(cfg.AllowPrivate, cfg.httpClient)
		defer closeIdle()

		payload, _ := json.Marshal(map[string]string{
			"email":    email,
			"password": pass,
		})
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, loginURL, bytes.NewReader(payload))
		if err != nil {
			return noop, fmt.Errorf("build login request: %s", redactSecret(err.Error(), pass))
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json")
		req.Header.Set("X-Zenit-Client", "zenitcast")

		resp, err := hc.Do(req)
		if err != nil {
			return noop, fmt.Errorf("login_api request failed: %s", redactSecret(err.Error(), pass))
		}
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		_ = resp.Body.Close()
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return noop, fmt.Errorf("%w: login_api HTTP %d", ErrAuthRequired, resp.StatusCode)
		}

		cookies := parseSetCookies(resp.Cookies(), resp.Request.URL, targetParsed)
		if len(cookies) == 0 {
			// Some APIs return an accessToken JSON field instead of Set-Cookie.
			var tokResp struct {
				AccessToken string `json:"accessToken"`
				Token       string `json:"token"`
			}
			_ = json.Unmarshal(body, &tokResp)
			rawTok := strings.TrimSpace(tokResp.AccessToken)
			if rawTok == "" {
				rawTok = strings.TrimSpace(tokResp.Token)
			}
			if rawTok != "" {
				cookies = append(cookies, cdpCookie{
					Name:     "access_token",
					Value:    rawTok,
					Domain:   targetParsed.Hostname(),
					Path:     "/",
					Secure:   strings.EqualFold(targetParsed.Scheme, "https"),
					HTTPOnly: true,
				})
			}
		}
		if len(cookies) == 0 {
			return noop, fmt.Errorf("%w: login_api returned no session cookies or token", ErrAuthRequired)
		}
		if err := setCDPCookies(ctx, ic, cookies); err != nil {
			return noop, fmt.Errorf("inject login cookies: %w", err)
		}
		return noop, nil

	case AuthLoginForm:
		email := strings.TrimSpace(cfg.Email)
		pass := cfg.Password
		if email == "" || pass == "" {
			return noop, fmt.Errorf("%w: email and password required for login_form", ErrAuthRequired)
		}
		loginURL := strings.TrimSpace(cfg.LoginURL)
		if loginURL == "" {
			loginURL = targetParsed.Scheme + "://" + targetParsed.Host + "/login"
		}
		if err := navigateAndSettle(ctx, ic, loginURL, 1200*time.Millisecond); err != nil {
			return noop, fmt.Errorf("open login form: %w", err)
		}
		emailJSON, _ := json.Marshal(email)
		passJSON, _ := json.Marshal(pass)
		submitJS := fmt.Sprintf(`(() => {
			const e = document.querySelector('input[type="email"], input[name*="email" i], input[name*="user" i]');
			const p = document.querySelector('input[type="password"]');
			if (!e || !p) return 'missing-fields';
			const setVal = (el, val) => {
				const setter = Object.getOwnPropertyDescriptor(window.HTMLInputElement.prototype, 'value').set;
				setter.call(el, val);
				el.dispatchEvent(new Event('input', { bubbles: true }));
				el.dispatchEvent(new Event('change', { bubbles: true }));
			};
			setVal(e, %s);
			setVal(p, %s);
			const btn = document.querySelector('button[type="submit"], form button');
			if (!btn) return 'missing-submit';
			btn.click();
			return 'submitted';
		})()`, emailJSON, passJSON)
		res, err := ic.evalString(ctx, submitJS)
		if err != nil {
			return noop, fmt.Errorf("submit login form: %s", redactSecret(err.Error(), pass))
		}
		if res != "submitted" {
			return noop, fmt.Errorf("%w: login form %s", ErrAuthRequired, res)
		}
		// Wait up to 8s to leave /login.
		deadline := time.Now().Add(8 * time.Second)
		for time.Now().Before(deadline) {
			if ctx.Err() != nil {
				return noop, ctx.Err()
			}
			curURL, _ := ic.evalString(ctx, "location.href")
			if curURL != "" && !looksLikeLoginURL(curURL) {
				return noop, nil
			}
			select {
			case <-ctx.Done():
				return noop, ctx.Err()
			case <-time.After(350 * time.Millisecond):
			}
		}
		return noop, fmt.Errorf("%w: login_form remained on login page", ErrAuthRequired)

	case AuthCookie:
		hdr := strings.TrimSpace(cfg.CookieHeader)
		if hdr == "" {
			return noop, fmt.Errorf("%w: cookie header not configured", ErrAuthRequired)
		}
		cookies := parseCookieHeader(hdr, targetParsed)
		if len(cookies) == 0 {
			return noop, fmt.Errorf("%w: cookie header contained no valid cookies", ErrAuthRequired)
		}
		if err := setCDPCookies(ctx, ic, cookies); err != nil {
			return noop, fmt.Errorf("inject cookies: %w", err)
		}
		return noop, nil

	default:
		return noop, fmt.Errorf("%w: unsupported auth strategy %q", ErrAuthRequired, strategy)
	}
}

func parseSetCookies(raw []*http.Cookie, apiURL, target *url.URL) []cdpCookie {
	out := make([]cdpCookie, 0, len(raw)*2)
	targetHost := ""
	isHTTPS := false
	if target != nil {
		targetHost = target.Hostname()
		isHTTPS = strings.EqualFold(target.Scheme, "https")
	}
	apiHost := ""
	if apiURL != nil {
		apiHost = apiURL.Hostname()
		if strings.EqualFold(apiURL.Scheme, "https") {
			isHTTPS = true
		}
	}
	now := time.Now()
	for _, ck := range raw {
		if ck == nil || strings.TrimSpace(ck.Name) == "" {
			continue
		}
		// Skip deletion cookies (empty value or already expired).
		if ck.Value == "" || ck.MaxAge < 0 || (!ck.Expires.IsZero() && ck.Expires.Before(now)) {
			continue
		}
		path := ck.Path
		if path == "" {
			path = "/"
		}
		sameSite := ""
		switch ck.SameSite {
		case http.SameSiteLaxMode:
			sameSite = "Lax"
		case http.SameSiteStrictMode:
			sameSite = "Strict"
		case http.SameSiteNoneMode:
			sameSite = "None"
		}
		domains := []string{}
		if d := strings.TrimSpace(ck.Domain); d != "" {
			domains = append(domains, d)
		} else {
			if apiHost != "" {
				domains = append(domains, apiHost)
			}
			if targetHost != "" && !strings.EqualFold(targetHost, apiHost) {
				domains = append(domains, targetHost)
			}
		}
		for _, domain := range domains {
			c := cdpCookie{
				Name:     ck.Name,
				Value:    ck.Value,
				Domain:   domain,
				Path:     path,
				Secure:   ck.Secure && isHTTPS,
				HTTPOnly: ck.HttpOnly,
				SameSite: sameSite,
			}
			if !ck.Expires.IsZero() {
				c.Expires = float64(ck.Expires.Unix())
			}
			out = append(out, c)
		}
	}
	return out
}

func parseCookieHeader(header string, target *url.URL) []cdpCookie {
	parts := strings.Split(header, ";")
	out := make([]cdpCookie, 0, len(parts))
	origin := target.Scheme + "://" + target.Host + "/"
	isHTTPS := strings.EqualFold(target.Scheme, "https")
	for _, p := range parts {
		kv := strings.SplitN(strings.TrimSpace(p), "=", 2)
		if len(kv) != 2 {
			continue
		}
		name := strings.TrimSpace(kv[0])
		val := strings.TrimSpace(kv[1])
		if name == "" {
			continue
		}
		out = append(out, cdpCookie{
			Name:     name,
			Value:    val,
			URL:      origin,
			Path:     "/",
			Secure:   isHTTPS,
			HTTPOnly: true,
		})
	}
	return out
}

func setCDPCookies(ctx context.Context, ic *isolatedContext, cookies []cdpCookie) error {
	for _, ck := range cookies {
		var res struct {
			Success bool `json:"success"`
		}
		if err := ic.client.call(ctx, ic.sessionID, "Network.setCookie", ck, &res); err != nil {
			return err
		}
	}
	return nil
}

func looksLikeLoginURL(rawURL string) bool {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return false
	}
	p := strings.ToLower(strings.TrimRight(u.Path, "/"))
	return p == "/login" || p == "/anmelden" || p == "/signin" ||
		strings.HasPrefix(p, "/login/") || strings.HasSuffix(p, "/login")
}
