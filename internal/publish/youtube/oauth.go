package youtube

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

// Token is the response of Google's OAuth 2.0 token endpoint.
type Token struct {
	AccessToken  string `json:"access_token"`
	ExpiresIn    int64  `json:"expires_in"`
	RefreshToken string `json:"refresh_token"`
	Scope        string `json:"scope"`
	TokenType    string `json:"token_type"`
}

func (t Token) credentials(now time.Time, prev Credentials) Credentials {
	c := Credentials{
		AccessToken:  t.AccessToken,
		RefreshToken: t.RefreshToken,
		Scope:        t.Scope,
		TokenType:    t.TokenType,
	}
	if t.ExpiresIn > 0 {
		at := now.Add(time.Duration(t.ExpiresIn) * time.Second).UTC()
		c.ExpiresAt = &at
	}
	if c.RefreshToken == "" {
		c.RefreshToken = prev.RefreshToken
	}
	if c.Scope == "" {
		c.Scope = prev.Scope
	}
	if c.TokenType == "" {
		c.TokenType = prev.TokenType
	}
	return c
}

// Pending is the secret state kept encrypted between BeginOAuth and CompleteOAuth.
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
		return ClientConfig{}, publish.Permanent(publish.CodeInvalidAccount, "YouTube-App-Zugangsdaten konnten nicht geladen werden.", nil)
	}
	cfg.ClientID = strings.TrimSpace(cfg.ClientID)
	cfg.ClientSecret = strings.TrimSpace(cfg.ClientSecret)
	if cfg.ClientID == "" {
		return ClientConfig{}, publish.Permanent(publish.CodeInvalidAccount, "Für YouTube ist keine Client-ID hinterlegt.", nil)
	}
	return cfg, nil
}

// AuthorizeURL builds the Google OAuth 2.0 consent URL with PKCE S256,
// access_type=offline and prompt=consent so Google returns a refresh token.
func (c *Connector) AuthorizeURL(clientID, redirectURI, state, codeChallenge string) string {
	q := url.Values{
		"response_type":         {"code"},
		"client_id":             {clientID},
		"redirect_uri":          {redirectURI},
		"scope":                 {c.scopes},
		"state":                 {state},
		"code_challenge":        {codeChallenge},
		"code_challenge_method": {"S256"},
		"access_type":           {"offline"},
		"prompt":                {"consent"},
	}
	return c.authBase + "/o/oauth2/v2/auth?" + q.Encode()
}

func (c *Connector) token(ctx context.Context, cfg ClientConfig, form url.Values, secrets ...string) (Token, error) {
	form.Set("client_id", cfg.ClientID)
	if cfg.ClientSecret != "" {
		form.Set("client_secret", cfg.ClientSecret)
		secrets = append(secrets, cfg.ClientSecret)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.tokenBase+"/token", strings.NewReader(form.Encode()))
	if err != nil {
		return Token{}, publish.Permanent(publish.CodeInvalidAccount, "Anfrage konnte nicht erstellt werden.", nil)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	var tok Token
	if _, err := c.http.Do(req, &tok, secrets...); err != nil {
		return Token{}, err
	}
	if tok.AccessToken == "" {
		return Token{}, publish.Permanent(publish.CodeInvalidResponse, "YouTube hat kein Zugriffstoken geliefert.", nil)
	}
	return tok, nil
}

// ExchangeCode trades an authorization code and its PKCE verifier for tokens.
func (c *Connector) ExchangeCode(ctx context.Context, redirectURI, code, codeVerifier string) (Token, error) {
	cfg, err := c.clientConfig(ctx)
	if err != nil {
		return Token{}, err
	}
	form := url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"redirect_uri":  {redirectURI},
		"code_verifier": {codeVerifier},
	}
	return c.token(ctx, cfg, form, code, codeVerifier)
}

func (c *Connector) refreshTokens(ctx context.Context, creds Credentials) (Credentials, error) {
	if creds.RefreshToken == "" {
		return Credentials{}, publish.Permanent(publish.CodeAuth, "Das YouTube-Zugriffstoken ist abgelaufen. Verbinde das Konto neu.", nil)
	}
	c.refreshMu.Lock()
	defer c.refreshMu.Unlock()
	now := c.now()
	for k, r := range c.rotated {
		if now.Sub(r.at) > rotatedTTL {
			delete(c.rotated, k)
		}
	}
	if r, ok := c.rotated[creds.RefreshToken]; ok &&
		r.creds.AccessToken != creds.AccessToken &&
		(r.creds.ExpiresAt == nil || now.Add(refreshLeeway).Before(*r.creds.ExpiresAt)) {
		return r.creds, nil
	}
	cfg, err := c.clientConfig(ctx)
	if err != nil {
		return Credentials{}, err
	}
	form := url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {creds.RefreshToken},
	}
	tok, err := c.token(ctx, cfg, form, creds.RefreshToken, creds.AccessToken)
	if err != nil {
		var pe *publish.Error
		if errors.As(err, &pe) && (pe.Status == http.StatusBadRequest || pe.Status == http.StatusUnauthorized) {
			return Credentials{}, &publish.Error{
				Kind:    publish.KindPermanent,
				Code:    publish.CodeAuth,
				Status:  pe.Status,
				Message: "YouTube hat die Token-Erneuerung abgelehnt. Verbinde das Konto neu.",
				Err:     pe,
			}
		}
		return Credentials{}, err
	}
	nc := tok.credentials(now, creds)
	c.rotated[creds.RefreshToken] = rotation{creds: nc, at: now}
	return nc, nil
}

// RefreshToken implements publish.TokenRefresher: it renews the account's
// access token and returns the updated OAuthResult for persistence.
func (c *Connector) RefreshToken(ctx context.Context, acc publish.Account) (publish.OAuthResult, error) {
	var creds Credentials
	if err := acc.DecodeCredentials(&creds); err != nil {
		return publish.OAuthResult{}, err
	}
	nc, err := c.refreshAccount(ctx, acc, creds)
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

// BeginOAuth implements publish.OAuthConnector. Optional settings (visibility,
// categoryId, madeForKids) are validated and kept for CompleteOAuth.
func (c *Connector) BeginOAuth(ctx context.Context, settings json.RawMessage, redirectURI, state string) (publish.OAuthBegin, error) {
	var st Settings
	if err := (publish.Account{Settings: settings}).DecodeSettings(&st); err != nil {
		return publish.OAuthBegin{}, err
	}
	if strings.TrimSpace(st.Visibility) != "" {
		if !validVisibility(st.Visibility) {
			return publish.OAuthBegin{}, publish.Permanent(publish.CodeInvalidAccount,
				"Ungültige Standard-Sichtbarkeit für YouTube (erlaubt: public, unlisted, private).", nil)
		}
		st.Visibility = strings.ToLower(strings.TrimSpace(st.Visibility))
	}
	st.CategoryID = strings.TrimSpace(st.CategoryID)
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

// CompleteOAuth implements publish.OAuthConnector: it exchanges the code with
// the PKCE verifier, verifies the user's YouTube channel via
// GET /youtube/v3/channels?part=snippet&mine=true and returns Credentials,
// Settings and the channel title as DisplayName.
func (c *Connector) CompleteOAuth(ctx context.Context, settings, pending json.RawMessage, redirectURI, code string) (publish.OAuthResult, error) {
	var st Settings
	if err := (publish.Account{Settings: settings}).DecodeSettings(&st); err != nil {
		return publish.OAuthResult{}, err
	}
	var p Pending
	if err := (publish.Account{Credentials: pending}).DecodeCredentials(&p); err != nil {
		return publish.OAuthResult{}, err
	}
	if p.CodeVerifier == "" {
		return publish.OAuthResult{}, publish.Permanent(publish.CodeInvalidAccount,
			"Der Anmeldevorgang ist unvollständig. Verbinde das Konto erneut.", nil)
	}
	tok, err := c.ExchangeCode(ctx, redirectURI, code, p.CodeVerifier)
	if err != nil {
		return publish.OAuthResult{}, err
	}
	creds := tok.credentials(c.now(), Credentials{})
	ch, err := c.myChannel(ctx, &session{creds: creds, refreshed: true})
	if err != nil {
		return publish.OAuthResult{}, err
	}
	st.ChannelID = ch.ID
	st.ChannelTitle = ch.Title
	st.CustomURL = ch.CustomURL
	if st.Visibility == "" {
		st.Visibility = DefaultVisibility
	}
	if st.CategoryID == "" {
		st.CategoryID = DefaultCategoryID
	}
	return publish.OAuthResult{
		Credentials: mustJSON(creds),
		Settings:    mustJSON(st),
		DisplayName: ch.Title,
		ExpiresAt:   creds.ExpiresAt,
	}, nil
}
