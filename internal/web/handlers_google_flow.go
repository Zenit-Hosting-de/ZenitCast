package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/audit"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/auth"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/crypto"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/media/provider"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/settings"
)

var (
	googleFlowProjectIDRe = regexp.MustCompile(`^[a-z][a-z0-9-]{4,29}$`)
	googleFlowLocationRe  = regexp.MustCompile(`^[a-z0-9-]{2,32}$`)
)

const (
	googleFlowRatePerMin = 10
	googleFlowBurst      = 3

	auditActionGoogleOAuthClient  = "media.google_oauth.client"
	auditActionGoogleOAuthStart   = "media.google_oauth.start"
	auditActionGoogleOAuthConnect = "media.google_oauth.connect"
	auditActionGoogleOAuthDelete  = "media.google_oauth.delete"
	auditActionGoogleFlowStart    = "media.google_flow.start"
	auditTargetGoogleOAuth        = "google_oauth"

	maxGoogleClientIDLen     = 512
	maxGoogleClientSecretLen = 512
	maxGCPProjectIDLen       = 128
	maxGCPLocationLen        = 64
	googleOAuthTimeout       = 30 * time.Second
)

type pendingGoogleOAuth struct {
	CodeVerifierSealed *crypto.Sealed `json:"codeVerifierSealed,omitempty"`
	RedirectURI        string         `json:"redirectUri"`
	Actor              string         `json:"actor"`
	SessionID          string         `json:"sessionId,omitempty"`
	UserID             string         `json:"userId,omitempty"`
}

func (s *Server) requireGoogleFlow(w http.ResponseWriter, r *http.Request) GoogleFlowService {
	if s.opts.GoogleFlow == nil {
		s.fail(w, r, errUnavailable)
		return nil
	}
	return s.opts.GoogleFlow
}

func (s *Server) allowGoogleFlow(w http.ResponseWriter, r *http.Request) bool {
	s.googleFlowLimitOnce.Do(func() {
		s.googleFlowLimiter = newMediaLimiter(googleFlowRatePerMin, googleFlowBurst, mediaLimiterTTL, mediaLimiterMaxItems)
	})
	return s.allowMediaRequest(w, r, s.googleFlowLimiter)
}

func (s *Server) googleOAuthRedirectURI() string {
	base := strings.TrimRight(s.opts.PublicURL, "/")
	if base == "" {
		return ""
	}
	return base + "/api/media/google/oauth/callback"
}

func (s *Server) googleOAuthKey(state string) string {
	return s.opts.Prefix + "google:oauth:state:" + crypto.HashToken(state)
}

func (s *Server) googleOAuthRedirect(w http.ResponseWriter, r *http.Request, query string) {
	target := strings.TrimRight(s.opts.PublicURL, "/") + "/media-ai?" + query
	http.Redirect(w, r, target, http.StatusFound)
}

func googleOAuthErrorReason(code string) string {
	switch code {
	case "access_denied", "user_denied":
		return "access_denied"
	case "invalid_scope", "unauthorized_scope_error":
		return "invalid_scope"
	case "redirect_uri_mismatch":
		return "redirect_uri_mismatch"
	default:
		return "oauth_error"
	}
}

func (s *Server) googleOAuthStatus(w http.ResponseWriter, r *http.Request) {
	svc := s.requireGoogleFlow(w, r)
	if svc == nil {
		return
	}
	writeJSON(w, http.StatusOK, svc.GoogleOAuthStatus(r.Context(), s.googleOAuthRedirectURI()))
}

func (s *Server) putGoogleOAuthClient(w http.ResponseWriter, r *http.Request) {
	if s.requireGoogleFlow(w, r) == nil {
		return
	}
	if s.vault == nil {
		s.fail(w, r, errUnavailable)
		return
	}
	var in struct {
		ClientID     string  `json:"clientId"`
		ClientSecret *string `json:"clientSecret"`
		GCPProjectID *string `json:"gcpProjectId"`
		GCPLocation  *string `json:"gcpLocation"`
	}
	if err := s.decode(w, r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	clientID := strings.TrimSpace(in.ClientID)
	if clientID == "" || len(clientID) > maxGoogleClientIDLen || hasControlChar(clientID) {
		s.fail(w, r, invalid("clientId", "Gib eine gültige Google OAuth Client-ID ein."))
		return
	}
	cur, err := s.vault.GoogleOAuthClient(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	c := provider.GoogleOAuthClient{
		ClientID:     clientID,
		ClientSecret: cur.ClientSecret,
		GCPProjectID: cur.GCPProjectID,
		GCPLocation:  cur.GCPLocation,
	}
	secretChanged := false
	if in.ClientSecret != nil {
		sec := strings.TrimSpace(*in.ClientSecret)
		if len(sec) > maxGoogleClientSecretLen || hasControlChar(sec) {
			s.fail(w, r, invalid("clientSecret", "Gib ein gültiges Client Secret ein."))
			return
		}
		if sec != "" {
			c.ClientSecret = sec
			secretChanged = true
		}
	}
	if in.GCPProjectID != nil {
		proj := strings.TrimSpace(*in.GCPProjectID)
		if proj != "" && !googleFlowProjectIDRe.MatchString(proj) {
			s.fail(w, r, invalid("gcpProjectId", "Gib eine gültige GCP-Projekt-ID ein (5–30 Zeichen: Kleinbuchstaben, Ziffern, Bindestrich)."))
			return
		}
		c.GCPProjectID = proj
	}
	if in.GCPLocation != nil {
		loc := strings.TrimSpace(*in.GCPLocation)
		if loc != "" && !googleFlowLocationRe.MatchString(loc) {
			s.fail(w, r, invalid("gcpLocation", "Gib eine gültige GCP-Region ein (z. B. us-central1, europe-west4)."))
			return
		}
		c.GCPLocation = loc
	}
	if err := s.vault.SetGoogleOAuthClient(r.Context(), c); err != nil {
		s.fail(w, r, err)
		return
	}
	_ = s.opts.Audit.Log(r.Context(), auth.Actor(r.Context()), auditActionGoogleOAuthClient, auditTargetGoogleOAuth, "client",
		map[string]any{
			"secretChanged": secretChanged,
			"hasProject":    c.GCPProjectID != "",
			"location":      c.GCPLocation,
		})
	writeJSON(w, http.StatusOK, map[string]any{
		"clientId":    c.ClientID,
		"configured":  c.ClientID != "" && c.ClientSecret != "",
		"redirectUri": s.googleOAuthRedirectURI(),
	})
}

func (s *Server) startGoogleOAuth(w http.ResponseWriter, r *http.Request) {
	if s.requireGoogleFlow(w, r) == nil {
		return
	}
	if s.vault == nil || s.opts.Redis == nil || s.opts.Keyring == nil {
		s.fail(w, r, errUnavailable)
		return
	}
	if s.opts.PublicURL == "" {
		s.fail(w, r, newError(http.StatusServiceUnavailable, "unavailable", "ZENITCAST_PUBLIC_URL ist nicht gesetzt."))
		return
	}
	client, err := s.vault.GoogleOAuthClient(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if strings.TrimSpace(client.ClientID) == "" || strings.TrimSpace(client.ClientSecret) == "" {
		writeErr(w, http.StatusUnprocessableEntity, "not_configured", "Der Google OAuth-Client ist noch nicht konfiguriert.", nil)
		return
	}
	state, err := crypto.RandomToken(32)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	verifier, challenge, err := provider.GeneratePKCE()
	if err != nil {
		s.fail(w, r, err)
		return
	}
	sealedVerifier, err := s.opts.Keyring.Seal([]byte(verifier), []byte("google-oauth:"+state))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	redirectURI := s.googleOAuthRedirectURI()
	p := pendingGoogleOAuth{
		CodeVerifierSealed: &sealedVerifier,
		RedirectURI:        redirectURI,
		Actor:              auth.Actor(r.Context()),
	}
	if pr, ok := auth.PrincipalFrom(r.Context()); ok {
		if pr.SessionID != uuid.Nil {
			p.SessionID = pr.SessionID.String()
		}
		if pr.User.ID != uuid.Nil {
			p.UserID = pr.User.ID.String()
		}
	}
	raw, err := json.Marshal(p)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if err := s.opts.Redis.Set(r.Context(), s.googleOAuthKey(state), raw, OAuthStateTTL).Err(); err != nil {
		s.fail(w, r, err)
		return
	}
	authURL := provider.BuildGoogleAuthURL(client.ClientID, redirectURI, state, challenge, provider.DefaultGoogleOAuthScopes)
	_ = s.opts.Audit.Log(r.Context(), auth.Actor(r.Context()), auditActionGoogleOAuthStart, auditTargetGoogleOAuth, "oauth",
		map[string]any{"started": true})
	writeJSON(w, http.StatusOK, map[string]string{"authorizeUrl": authURL})
}

func (s *Server) googleOAuthCallback(w http.ResponseWriter, r *http.Request) {
	fail := func(reason string) {
		s.googleOAuthRedirect(w, r, "google=error&reason="+url.QueryEscape(reason))
	}
	if s.opts.Redis == nil || s.vault == nil || s.opts.Keyring == nil {
		fail("unavailable")
		return
	}
	q := r.URL.Query()
	state := q.Get("state")
	if state == "" {
		fail("invalid_state")
		return
	}
	raw, err := s.opts.Redis.GetDel(r.Context(), s.googleOAuthKey(state)).Bytes()
	if err != nil {
		fail("invalid_state")
		return
	}
	var p pendingGoogleOAuth
	if err := json.Unmarshal(raw, &p); err != nil || p.CodeVerifierSealed == nil {
		fail("invalid_state")
		return
	}
	pr, ok := auth.PrincipalFrom(r.Context())
	if p.SessionID == "" || p.UserID == "" || !ok || !pr.HasRole(domain.RoleAdmin) ||
		!crypto.Equal(pr.SessionID.String(), p.SessionID) ||
		!crypto.Equal(pr.User.ID.String(), p.UserID) {
		fail("session_mismatch")
		return
	}
	if errCode := q.Get("error"); errCode != "" {
		s.log.Warn("google oauth provider error", "error", truncateRunes(errCode, 64))
		fail(googleOAuthErrorReason(errCode))
		return
	}
	code := q.Get("code")
	if code == "" {
		fail("missing_code")
		return
	}
	verifierBytes, err := s.opts.Keyring.Open(*p.CodeVerifierSealed, []byte("google-oauth:"+state))
	if err != nil || len(verifierBytes) == 0 {
		fail("invalid_state")
		return
	}
	client, err := s.vault.GoogleOAuthClient(r.Context())
	if err != nil || strings.TrimSpace(client.ClientID) == "" || strings.TrimSpace(client.ClientSecret) == "" {
		fail("not_configured")
		return
	}
	redirectURI := p.RedirectURI
	if redirectURI == "" {
		redirectURI = s.googleOAuthRedirectURI()
	}
	ctx, cancel := context.WithTimeout(r.Context(), googleOAuthTimeout)
	defer cancel()
	tok, err := provider.ExchangeGoogleCode(ctx, client, code, redirectURI, string(verifierBytes), s.opts.GoogleOAuthOptions...)
	if err != nil {
		s.log.Warn("google oauth token exchange failed", "err", publish.Redact(err.Error(), code, client.ClientSecret, string(verifierBytes)))
		fail("exchange_failed")
		return
	}
	email, displayName, err := provider.FetchGoogleUserInfo(ctx, tok.AccessToken, s.opts.GoogleOAuthOptions...)
	if err != nil {
		s.log.Warn("google oauth userinfo fetch failed", "err", publish.Redact(err.Error(), tok.AccessToken))
	} else {
		tok.Email = email
		tok.DisplayName = displayName
	}
	if err := s.vault.SetGoogleOAuthToken(r.Context(), tok); err != nil {
		s.log.Error("store google oauth token", "err", publish.Redact(err.Error()))
		fail("store_failed")
		return
	}
	s.autoEnableGeminiProvider(r.Context(), p.Actor)
	_ = s.opts.Audit.Log(r.Context(), p.Actor, auditActionGoogleOAuthConnect, auditTargetGoogleOAuth, "token",
		map[string]any{"connected": true, "email": tok.Email})
	s.googleOAuthRedirect(w, r, "google=connected")
}

// autoEnableGeminiProvider turns on providers.gemini.enabled in the media
// configuration after a successful Google OAuth connection so users can
// generate images and videos immediately without editing JSON manually.
// Failures are logged and never fail the OAuth callback.
func (s *Server) autoEnableGeminiProvider(ctx context.Context, actor string) {
	if s.opts.Settings == nil {
		return
	}
	doc, err := s.opts.Settings.Get(ctx, "media")
	if err != nil {
		s.log.Warn("auto-enable gemini: load media config failed", "err", err)
		return
	}
	var cfg settings.MediaConfig
	if len(doc.Data) > 0 {
		if err := json.Unmarshal(doc.Data, &cfg); err != nil {
			s.log.Warn("auto-enable gemini: parse media config failed", "err", err)
			return
		}
	}
	if cfg.Providers == nil {
		cfg.Providers = make(map[string]settings.MediaProviderConfig)
	}
	g := cfg.Providers["gemini"]
	if g.Enabled {
		return
	}
	g.Enabled = true
	if strings.TrimSpace(g.BaseURL) == "" {
		g.BaseURL = "https://generativelanguage.googleapis.com/v1beta"
	}
	if strings.TrimSpace(g.DefaultImageModel) == "" {
		g.DefaultImageModel = "gemini-2.5-flash-image"
	}
	if strings.TrimSpace(g.DefaultVideoModel) == "" {
		g.DefaultVideoModel = "veo-3.1-generate-preview"
	}
	if g.TimeoutSeconds <= 0 {
		g.TimeoutSeconds = 300
	}
	cfg.Providers["gemini"] = g
	raw, err := json.Marshal(cfg)
	if err != nil {
		s.log.Warn("auto-enable gemini: marshal media config failed", "err", err)
		return
	}
	if _, err := s.opts.Settings.Save(ctx, "media", raw, doc.Version, actor, "Google Flow via OAuth verbunden"); err != nil {
		s.log.Warn("auto-enable gemini: save media config failed", "err", err)
		return
	}
	s.log.Info("auto-enabled gemini provider after google oauth login", "actor", actor)
}

func (s *Server) deleteGoogleOAuth(w http.ResponseWriter, r *http.Request) {
	if s.requireGoogleFlow(w, r) == nil {
		return
	}
	if s.vault == nil {
		s.fail(w, r, errUnavailable)
		return
	}
	if err := s.vault.DeleteGoogleOAuthToken(r.Context()); err != nil {
		s.fail(w, r, err)
		return
	}
	_ = s.opts.Audit.Log(r.Context(), auth.Actor(r.Context()), auditActionGoogleOAuthDelete, auditTargetGoogleOAuth, "token",
		map[string]any{"disconnected": true})
	noContent(w)
}

func (s *Server) startGoogleFlow(w http.ResponseWriter, r *http.Request) {
	svc := s.requireGoogleFlow(w, r)
	if svc == nil {
		return
	}
	if !s.allowGoogleFlow(w, r) {
		return
	}
	draftID, err := pathID(r, "id")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var req domain.GoogleFlowRequest
	if err := s.decode(w, r, &req); err != nil {
		s.fail(w, r, err)
		return
	}
	req.ImagePrompt = strings.TrimSpace(req.ImagePrompt)
	req.VideoPrompt = strings.TrimSpace(req.VideoPrompt)
	req.NegativePrompt = strings.TrimSpace(req.NegativePrompt)
	req.AltText = strings.TrimSpace(req.AltText)
	req.ImageModel = strings.TrimSpace(req.ImageModel)
	req.VideoModel = strings.TrimSpace(req.VideoModel)
	req.AspectRatio = strings.TrimSpace(req.AspectRatio)
	if req.ImagePrompt == "" {
		s.fail(w, r, invalid("imagePrompt", "Gib einen Prompt für das Keyframe-Bild ein."))
		return
	}
	if req.VideoPrompt == "" {
		s.fail(w, r, invalid("videoPrompt", "Gib einen Prompt für die Video-Bewegung ein."))
		return
	}
	res, err := svc.StartGoogleFlow(r.Context(), draftID, req, auth.Actor(r.Context()))
	if err != nil {
		s.mediaFail(w, r, err)
		return
	}
	_ = s.opts.Audit.Log(r.Context(), auth.Actor(r.Context()), auditActionGoogleFlowStart, audit.TargetDraft, draftID.String(),
		map[string]any{
			"jobId":           res.JobID,
			"keyframeAssetId": res.KeyframeAsset.ID.String(),
			"videoAssetId":    res.VideoAsset.ID.String(),
			"imageModel":      req.ImageModel,
			"videoModel":      req.VideoModel,
			"aspectRatio":     req.AspectRatio,
			"generateAudio":   req.GenerateAudio,
		})
	writeJSON(w, http.StatusAccepted, res)
}
