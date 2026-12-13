package x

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

// Token is the response of the X token endpoint.
type Token struct {
	TokenType    string `json:"token_type"`
	AccessToken  string `json:"access_token"`
	ExpiresIn    int64  `json:"expires_in"`
	RefreshToken string `json:"refresh_token"`
	Scope        string `json:"scope"`
}

// credentials converts the token into stored credentials. A missing refresh
// token or scope keeps prev's.
func (t Token) credentials(now time.Time, prev Credentials) Credentials {
	c := Credentials{AccessToken: t.AccessToken, RefreshToken: t.RefreshToken, Scope: t.Scope}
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
	return c
}

// Pending is the secret state kept between BeginOAuth and CompleteOAuth.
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
		return ClientConfig{}, publish.Permanent(publish.CodeInvalidAccount, "X-App-Zugangsdaten konnten nicht geladen werden.", nil)
	}
	if cfg.ClientID == "" {
		return ClientConfig{}, publish.Permanent(publish.CodeInvalidAccount, "Für X ist keine Client-ID hinterlegt.", nil)
	}
	return cfg, nil
}

// AuthorizeURL builds the URL the browser is sent to.
func (c *Connector) AuthorizeURL(clientID, redirectURI, state, codeChallenge string) string {
	q := url.Values{
		"response_type":         {"code"},
		"client_id":             {clientID},
		"redirect_uri":          {redirectURI},
		"scope":                 {c.scopes},
		"state":                 {state},
		"code_challenge":        {codeChallenge},
		"code_challenge_method": {"S256"},
	}
	return c.authBase + "/i/oauth2/authorize?" + q.Encode()
}

// token calls the token endpoint. Confidential clients authenticate with
// HTTP Basic auth, public clients send client_id in the form.
func (c *Connector) token(ctx context.Context, cfg ClientConfig, form url.Values, secrets ...string) (Token, error) {
	if cfg.ClientSecret == "" {
		form.Set("client_id", cfg.ClientID)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.apiBase+"/2/oauth2/token", strings.NewReader(form.Encode()))
	if err != nil {
		return Token{}, publish.Permanent(publish.CodeInvalidAccount, "Anfrage konnte nicht erstellt werden.", nil)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if cfg.ClientSecret != "" {
		req.SetBasicAuth(url.QueryEscape(cfg.ClientID), url.QueryEscape(cfg.ClientSecret))
	}
	var tok Token
	if _, err := c.http.Do(req, &tok, append(secrets, cfg.ClientSecret)...); err != nil {
		return Token{}, err
	}
	if tok.AccessToken == "" {
		return Token{}, publish.Permanent(publish.CodeInvalidResponse, "X hat kein Zugriffstoken geliefert.", nil)
	}
	return tok, nil
}

// ExchangeCode trades an authorization code and its PKCE verifier for
// tokens.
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

// refreshToken renews the access token. X rotates refresh tokens: the
// returned credentials carry a new refresh token and the old one becomes
// invalid. Concurrent refreshes with the same refresh token are serialized
// and share one result. A rejected refresh token (HTTP 400/401) is a
// permanent CodeAuth error: the account must be reconnected.
func (c *Connector) refreshToken(ctx context.Context, creds Credentials) (Credentials, error) {
	if creds.RefreshToken == "" {
		return Credentials{}, publish.Permanent(publish.CodeAuth, "Das X-Zugriffstoken ist abgelaufen. Verbinde das Konto neu.", nil)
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
			return Credentials{}, &publish.Error{Kind: publish.KindPermanent, Code: publish.CodeAuth, Status: pe.Status,
				Message: "X hat die Token-Erneuerung abgelehnt. Verbinde das Konto neu.", Err: pe}
		}
		return Credentials{}, err
	}
	nc := tok.credentials(now, creds)
	c.rotated[creds.RefreshToken] = rotation{creds: nc, at: now}
	return nc, nil
}

// RefreshToken implements publish.TokenRefresher: renews the account's tokens
// and returns the result to store.
func (c *Connector) RefreshToken(ctx context.Context, acc publish.Account) (publish.OAuthResult, error) {
	var creds Credentials
	if err := acc.DecodeCredentials(&creds); err != nil {
		return publish.OAuthResult{}, err
	}
	nc, err := c.refreshAccount(ctx, acc, creds)
	if err != nil {
		return publish.OAuthResult{}, err
	}
	return publish.OAuthResult{Credentials: mustJSON(nc), Settings: acc.Settings, DisplayName: acc.DisplayName, ExpiresAt: nc.ExpiresAt}, nil
}

// RefreshCredentials renews the account's tokens and returns the result to
// store, e.g. from a background job that refreshes tokens before expiry.
func (c *Connector) RefreshCredentials(ctx context.Context, acc publish.Account) (publish.OAuthResult, error) {
	return c.RefreshToken(ctx, acc)
}

// BeginOAuth implements publish.OAuthConnector. It creates a PKCE verifier
// and returns it as Pending (store it encrypted with state); settings are
// ignored.
func (c *Connector) BeginOAuth(ctx context.Context, _ json.RawMessage, redirectURI, state string) (publish.OAuthBegin, error) {
	cfg, err := c.clientConfig(ctx)
	if err != nil {
		return publish.OAuthBegin{}, err
	}
	verifier, err := NewCodeVerifier()
	if err != nil {
		return publish.OAuthBegin{}, publish.Transient(publish.CodeNetwork, "Zufallswert für die Anmeldung konnte nicht erzeugt werden.", nil)
	}
	return publish.OAuthBegin{
		AuthorizeURL: c.AuthorizeURL(cfg.ClientID, redirectURI, state, CodeChallenge(verifier)),
		Settings:     mustJSON(Settings{}),
		Pending:      mustJSON(Pending{CodeVerifier: verifier}),
	}, nil
}

// CompleteOAuth implements publish.OAuthConnector: it exchanges the code
// with the PKCE verifier from pending, reads the user and returns
// Credentials and Settings for the account.
func (c *Connector) CompleteOAuth(ctx context.Context, _, pending json.RawMessage, redirectURI, code string) (publish.OAuthResult, error) {
	var p Pending
	if err := (publish.Account{Credentials: pending}).DecodeCredentials(&p); err != nil {
		return publish.OAuthResult{}, err
	}
	if p.CodeVerifier == "" {
		return publish.OAuthResult{}, publish.Permanent(publish.CodeInvalidAccount, "Der Anmeldevorgang ist unvollständig. Verbinde das Konto erneut.", nil)
	}
	tok, err := c.ExchangeCode(ctx, redirectURI, code, p.CodeVerifier)
	if err != nil {
		return publish.OAuthResult{}, err
	}
	creds := tok.credentials(c.now(), Credentials{})
	u, err := c.me(ctx, &session{creds: creds, refreshed: true})
	if err != nil {
		return publish.OAuthResult{}, err
	}
	st := Settings{UserID: u.ID, Username: u.Username, Name: u.Name}
	return publish.OAuthResult{Credentials: mustJSON(creds), Settings: mustJSON(st), DisplayName: "@" + u.Username, ExpiresAt: creds.ExpiresAt}, nil
}
