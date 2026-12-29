package web

import (
	"context"
	"net/http"
	"strings"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/auth"
)

const (
	auditActionMediaBrowserCreds = "media.browser.credentials"
	auditActionMediaBrowserTest  = "media.browser.test"
	auditTargetMediaBrowser      = "media_browser"
	maxBrowserSecretLen          = 4096
)

// BrowserCaptureStatus describes the live headless-Chrome capture readiness
// without exposing secret values.
type BrowserCaptureStatus struct {
	Enabled           bool     `json:"enabled"`
	CDPConfigured     bool     `json:"cdpConfigured"`
	AuthMode          string   `json:"authMode"`
	SiteBaseURL       string   `json:"siteBaseUrl"`
	APIBaseURL        string   `json:"apiBaseUrl"`
	LoginEmail        string   `json:"loginEmail,omitempty"`
	LoginURL          string   `json:"loginUrl,omitempty"`
	AllowPrivate      bool     `json:"allowPrivate"`
	AllowedHosts      []string `json:"allowedHosts"`
	MaskPII           bool     `json:"maskPii"`
	HasSyntheticToken bool     `json:"hasSyntheticToken"`
	HasLoginPassword  bool     `json:"hasLoginPassword"`
	HasCookieHeader   bool     `json:"hasCookieHeader"`
}

// BrowserCaptureTestRequest asks the server to probe Chrome capture in
// anonymous and/or authenticated mode.
type BrowserCaptureTestRequest struct {
	URL      string `json:"url"`
	AuthMode string `json:"authMode,omitempty"` // anonymous | authenticated | auto
}

// BrowserCaptureTestResult summarizes one live browser capture probe.
type BrowserCaptureTestResult struct {
	OK            bool   `json:"ok"`
	URL           string `json:"url"`
	DisplayPath   string `json:"displayPath,omitempty"`
	Title         string `json:"title,omitempty"`
	Authenticated bool   `json:"authenticated"`
	Width         int    `json:"width,omitempty"`
	Height        int    `json:"height,omitempty"`
	DurationMS    int64  `json:"durationMs"`
	Error         string `json:"error,omitempty"`
}

// BrowserCaptureService is implemented by the wire adapter wrapping
// internal/media/browser.
type BrowserCaptureService interface {
	Status(ctx context.Context) BrowserCaptureStatus
	Test(ctx context.Context, req BrowserCaptureTestRequest) BrowserCaptureTestResult
}

func (s *Server) mediaBrowserStatus(w http.ResponseWriter, r *http.Request) {
	if s.opts.BrowserCapture == nil {
		s.fail(w, r, errUnavailable)
		return
	}
	writeJSON(w, http.StatusOK, s.opts.BrowserCapture.Status(r.Context()))
}

func (s *Server) putMediaBrowserCredentials(w http.ResponseWriter, r *http.Request) {
	if s.vault == nil {
		s.fail(w, r, errUnavailable)
		return
	}
	var in struct {
		SyntheticToken *string `json:"syntheticToken,omitempty"`
		LoginPassword  *string `json:"loginPassword,omitempty"`
		CookieHeader   *string `json:"cookieHeader,omitempty"`
	}
	if err := s.decode(w, r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	changed := map[string]any{}
	if in.SyntheticToken != nil {
		val := strings.TrimSpace(*in.SyntheticToken)
		if len(val) > maxBrowserSecretLen || hasControlChar(val) {
			s.fail(w, r, invalid("syntheticToken", "Ungültiges Session-Token."))
			return
		}
		if err := s.vault.SetBrowserCredential(r.Context(), mediaBrowserSyntheticName, val); err != nil {
			s.fail(w, r, err)
			return
		}
		changed["hasSyntheticToken"] = val != ""
	}
	if in.LoginPassword != nil {
		val := strings.TrimSpace(*in.LoginPassword)
		if len(val) > maxBrowserSecretLen || hasControlChar(val) {
			s.fail(w, r, invalid("loginPassword", "Ungültiges Passwort."))
			return
		}
		if err := s.vault.SetBrowserCredential(r.Context(), mediaBrowserPasswordName, val); err != nil {
			s.fail(w, r, err)
			return
		}
		changed["hasLoginPassword"] = val != ""
	}
	if in.CookieHeader != nil {
		val := strings.TrimSpace(*in.CookieHeader)
		if len(val) > maxBrowserSecretLen || hasControlChar(val) {
			s.fail(w, r, invalid("cookieHeader", "Ungültiger Cookie-Header."))
			return
		}
		if err := s.vault.SetBrowserCredential(r.Context(), mediaBrowserCookieHeaderName, val); err != nil {
			s.fail(w, r, err)
			return
		}
		changed["hasCookieHeader"] = val != ""
	}
	if len(changed) > 0 && s.opts.Audit != nil {
		_ = s.opts.Audit.Log(r.Context(), auth.Actor(r.Context()), auditActionMediaBrowserCreds, auditTargetMediaBrowser, "credentials", changed)
	}
	noContent(w)
}

func (s *Server) testMediaBrowser(w http.ResponseWriter, r *http.Request) {
	if s.opts.BrowserCapture == nil {
		s.fail(w, r, errUnavailable)
		return
	}
	if !s.allowStorageProbe(w, r) {
		return
	}
	var in BrowserCaptureTestRequest
	if r.Body != nil && r.ContentLength != 0 {
		if err := s.decode(w, r, &in); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	res := s.opts.BrowserCapture.Test(r.Context(), in)
	if s.opts.Audit != nil {
		_ = s.opts.Audit.Log(r.Context(), auth.Actor(r.Context()), auditActionMediaBrowserTest, auditTargetMediaBrowser, "probe", map[string]any{
			"ok":            res.OK,
			"authenticated": res.Authenticated,
			"durationMs":    res.DurationMS,
		})
	}
	writeJSON(w, http.StatusOK, res)
}
