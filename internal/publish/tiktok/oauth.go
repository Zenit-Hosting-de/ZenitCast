package tiktok

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
)

// Token is the response of TikTok's /v2/oauth/token/ endpoint.
type Token struct {
	OpenID           string `json:"open_id"`
	Scope            string `json:"scope"`
	AccessToken      string `json:"access_token"`
	ExpiresIn        int64  `json:"expires_in"`
	RefreshToken     string `json:"refresh_token"`
	RefreshExpiresIn int64  `json:"refresh_expires_in"`
	TokenType        string `json:"token_type"`
	Error            string `json:"error"`
	ErrorDescription string `json:"error_description"`
}

func (t Token) credentials(now time.Time, prev Credentials) Credentials {
	c := Credentials{
		AccessToken:  t.AccessToken,
		RefreshToken: t.RefreshToken,
		OpenID:       t.OpenID,
		Scope:        t.Scope,
	}
	if t.ExpiresIn > 0 {
		at := now.Add(time.Duration(t.ExpiresIn) * time.Second).UTC()
		c.ExpiresAt = &at
	}
	if t.RefreshToken != "" {
		if t.RefreshExpiresIn > 0 {
			at := now.Add(time.Duration(t.RefreshExpiresIn) * time.Second).UTC()
			c.RefreshExpiresAt = &at
		}
	} else {
		c.RefreshToken = prev.RefreshToken
		c.RefreshExpiresAt = prev.RefreshExpiresAt
	}
	if c.OpenID == "" {
		c.OpenID = prev.OpenID
	}
	if c.Scope == "" {
		c.Scope = prev.Scope
	}
	return c
}

// Pending is the secret state stored encrypted between BeginOAuth and CompleteOAuth.
type Pending struct {
	CodeVerifier string `json:"codeVerifier"`
}

// NewCodeVerifier returns a random PKCE code verifier (43 characters).
func NewCodeVerifier() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// CodeChallenge returns the S256 PKCE challenge of verifier.
func CodeChallenge(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func (c *Connector) clientConfig(ctx context.Context) (ClientConfig, error) {
	cfg, err := c.client(ctx)
	if err != nil {
		return ClientConfig{}, publish.Permanent(publish.CodeInvalidAccount, "TikTok-App-Zugangsdaten konnten nicht geladen werden.", nil)
	}
	if cfg.ClientID == "" || cfg.ClientSecret == "" {
		return ClientConfig{}, publish.Permanent(publish.CodeInvalidAccount,
			"Für TikTok sind kein Client-Key und kein Client-Secret hinterlegt.", nil)
	}
	return cfg, nil
}

// AuthorizeURL builds the TikTok OAuth2 v2 authorization URL with PKCE.
func (c *Connector) AuthorizeURL(clientKey, redirectURI, state, codeChallenge string) string {
	q := url.Values{
		"client_key":            {clientKey},
		"scope":                 {c.scopes},
		"response_type":         {"code"},
		"redirect_uri":          {redirectURI},
		"state":                 {state},
		"code_challenge":        {codeChallenge},
		"code_challenge_method": {"S256"},
	}
	return c.authBase + "/v2/auth/authorize/?" + q.Encode()
}

func (c *Connector) token(ctx context.Context, form url.Values, secrets ...string) (Token, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.apiBase+"/v2/oauth/token/", strings.NewReader(form.Encode()))
	if err != nil {
		return Token{}, publish.Permanent(publish.CodeInvalidAccount, "Anfrage konnte nicht erstellt werden.", nil)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	var tok Token
	if _, err := c.http.Do(req, &tok, secrets...); err != nil {
		return Token{}, err
	}
	if tok.Error != "" {
		return Token{}, mapAPIError(apiError{Code: tok.Error, Message: tok.ErrorDescription}, http.StatusUnauthorized, secrets...)
	}
	if tok.AccessToken == "" {
		return Token{}, publish.Permanent(publish.CodeInvalidResponse, "TikTok hat kein Zugriffstoken geliefert.", nil)
	}
	return tok, nil
}

// ExchangeCode trades an authorization code and its PKCE verifier for TikTok tokens.
func (c *Connector) ExchangeCode(ctx context.Context, redirectURI, code, codeVerifier string) (Token, error) {
	cfg, err := c.clientConfig(ctx)
	if err != nil {
		return Token{}, err
	}
	form := url.Values{
		"client_key":    {cfg.ClientID},
		"client_secret": {cfg.ClientSecret},
		"code":          {code},
		"grant_type":    {"authorization_code"},
		"redirect_uri":  {redirectURI},
	}
	if codeVerifier != "" {
		form.Set("code_verifier", codeVerifier)
	}
	return c.token(ctx, form, code, codeVerifier, cfg.ClientSecret)
}

func (c *Connector) refreshToken(ctx context.Context, creds Credentials) (Credentials, error) {
	if creds.RefreshToken == "" {
		return Credentials{}, publish.Permanent(publish.CodeAuth,
			"Das TikTok-Zugriffstoken ist abgelaufen und es ist kein Refresh-Token hinterlegt. Verbinde das Konto neu.", nil)
	}
	if creds.RefreshExpiresAt != nil && !c.now().Before(*creds.RefreshExpiresAt) {
		return Credentials{}, publish.Permanent(publish.CodeAuth,
			"Das TikTok-Refresh-Token ist abgelaufen. Verbinde das Konto neu.", nil)
	}
	cfg, err := c.clientConfig(ctx)
	if err != nil {
		return Credentials{}, err
	}
	form := url.Values{
		"client_key":    {cfg.ClientID},
		"client_secret": {cfg.ClientSecret},
		"grant_type":    {"refresh_token"},
		"refresh_token": {creds.RefreshToken},
	}
	tok, err := c.token(ctx, form, creds.RefreshToken, creds.AccessToken, cfg.ClientSecret)
	if err != nil {
		var pe *publish.Error
		if errors.As(err, &pe) && (pe.Status == http.StatusBadRequest || pe.Status == http.StatusUnauthorized) {
			return Credentials{}, &publish.Error{
				Kind:    publish.KindPermanent,
				Code:    publish.CodeAuth,
				Status:  pe.Status,
				Message: "TikTok hat die Token-Erneuerung abgelehnt. Verbinde das Konto neu.",
				Err:     pe,
			}
		}
		return Credentials{}, err
	}
	return tok.credentials(c.now(), creds), nil
}

// RefreshToken implements publish.TokenRefresher.
func (c *Connector) RefreshToken(ctx context.Context, acc publish.Account) (publish.OAuthResult, error) {
	var creds Credentials
	if err := acc.DecodeCredentials(&creds); err != nil {
		return publish.OAuthResult{}, err
	}
	nc, err := c.refreshToken(ctx, creds)
	if err != nil {
		return publish.OAuthResult{}, err
	}
	return publish.OAuthResult{
		Credentials: mustJSON(nc),
		Settings:    acc.Settings,
		DisplayName: acc.DisplayName,
		ExpiresAt:   nc.ExpiresAt,
	}, nil
}

// BeginOAuth implements publish.OAuthConnector. It generates a PKCE code
// verifier, validates optional settings (e.g. privacyLevel), and returns the
// TikTok authorize URL.
func (c *Connector) BeginOAuth(ctx context.Context, settings json.RawMessage, redirectURI, state string) (publish.OAuthBegin, error) {
	var st Settings
	if err := (publish.Account{Settings: settings}).DecodeSettings(&st); err != nil {
		return publish.OAuthBegin{}, err
	}
	if st.PrivacyLevel != "" && !validPrivacyLevel(st.PrivacyLevel) {
		return publish.OAuthBegin{}, publish.Permanent(publish.CodeInvalidAccount,
			"Ungültige TikTok-Privatsphäre-Einstellung.", nil)
	}
	cfg, err := c.clientConfig(ctx)
	if err != nil {
		return publish.OAuthBegin{}, err
	}
	verifier, err := NewCodeVerifier()
	if err != nil {
		return publish.OAuthBegin{}, publish.Transient(publish.CodeNetwork,
			"Zufallswert für die Anmeldung konnte nicht erzeugt werden.", nil)
	}
	return publish.OAuthBegin{
		AuthorizeURL: c.AuthorizeURL(cfg.ClientID, redirectURI, state, CodeChallenge(verifier)),
		Settings:     mustJSON(st),
		Pending:      mustJSON(Pending{CodeVerifier: verifier}),
	}, nil
}

// CompleteOAuth implements publish.OAuthConnector: exchanges the authorization
// code with the PKCE verifier, queries /v2/user/info/, and returns Credentials
// and Settings.
func (c *Connector) CompleteOAuth(ctx context.Context, settings, pending json.RawMessage, redirectURI, code string) (publish.OAuthResult, error) {
	var st Settings
	if err := (publish.Account{Settings: settings}).DecodeSettings(&st); err != nil {
		return publish.OAuthResult{}, err
	}
	var p Pending
	if len(pending) > 0 && string(pending) != "null" {
		if err := (publish.Account{Credentials: pending}).DecodeCredentials(&p); err != nil {
			return publish.OAuthResult{}, err
		}
	}
	tok, err := c.ExchangeCode(ctx, redirectURI, code, p.CodeVerifier)
	if err != nil {
		return publish.OAuthResult{}, err
	}
	creds := tok.credentials(c.now(), Credentials{})
	s := &session{creds: creds, settings: st, refreshed: true}
	user, err := c.userInfo(ctx, s)
	if err != nil {
		return publish.OAuthResult{}, err
	}
	if user.OpenID != "" {
		st.OpenID = user.OpenID
		creds.OpenID = user.OpenID
	} else {
		st.OpenID = creds.OpenID
	}
	st.Username = user.Username
	st.DisplayName = user.DisplayName
	display := user.label()
	if display == "" {
		display = "TikTok"
	}
	return publish.OAuthResult{
		Credentials: mustJSON(creds),
		Settings:    mustJSON(st),
		DisplayName: display,
		ExpiresAt:   creds.ExpiresAt,
	}, nil
}
