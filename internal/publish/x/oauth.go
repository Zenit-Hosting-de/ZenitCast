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
		secs := min(t.ExpiresIn, maxExpiresInSeconds)
		at := now.Add(time.Duration(secs) * time.Second).UTC()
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

// expandSecrets returns each non-empty secret along with its form-encoded
// representation so echoed query-escaped values are redacted as well.
func expandSecrets(secrets ...string) []string {
	out := make([]string, 0, len(secrets)*2)
	for _, s := range secrets {
		if s == "" {
			continue
		}
		out = append(out, s)
		if enc := url.QueryEscape(s); enc != s {
			out = append(out, enc)
		}
	}
	return out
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
	redactList := expandSecrets(secrets...)
	if cfg.ClientSecret != "" {
		req.SetBasicAuth(url.QueryEscape(cfg.ClientID), url.QueryEscape(cfg.ClientSecret))
		redactList = append(redactList, expandSecrets(cfg.ClientSecret)...)
		if raw := strings.TrimPrefix(req.Header.Get("Authorization"), "Basic "); raw != "" {
			redactList = append(redactList, raw)
		}
	}
	var tok Token
	if _, err := c.http.Do(req, &tok, redactList...); err != nil {
		var pe *publish.Error
		if errors.As(err, &pe) && pe.Code == publish.CodeRateLimit && pe.RetryAfter == 0 {
			pe.RetryAfter = DefaultRateLimitWait
			pe.RetryAt = c.now().Add(pe.RetryAfter)
		}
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

func (c *Connector) lockRefreshToken(ctx context.Context, token string) (func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, publish.Transient(publish.CodeNetwork, "Token-Erneuerung wurde abgebrochen.", err)
	}
	c.refreshLocksMu.Lock()
	tl := c.refreshLocks[token]
	if tl == nil {
		tl = &tokenLock{mu: make(chan struct{}, 1)}
		c.refreshLocks[token] = tl
	}
	tl.refs++
	c.refreshLocksMu.Unlock()

	releaseRef := func() {
		c.refreshLocksMu.Lock()
		tl.refs--
		if tl.refs == 0 {
			delete(c.refreshLocks, token)
		}
		c.refreshLocksMu.Unlock()
	}

	select {
	case tl.mu <- struct{}{}:
		return func() {
			<-tl.mu
			releaseRef()
		}, nil
	case <-ctx.Done():
		releaseRef()
		return nil, publish.Transient(publish.CodeNetwork, "Token-Erneuerung wurde abgebrochen.", ctx.Err())
	}
}

func (c *Connector) lookupRotated(oldToken string, now time.Time) (Credentials, bool) {
	c.rotatedMu.Lock()
	defer c.rotatedMu.Unlock()
	for k, r := range c.rotated {
		if now.Sub(r.at) > rotatedTTL {
			delete(c.rotated, k)
		}
	}
	if r, ok := c.rotated[oldToken]; ok &&
		(r.creds.ExpiresAt == nil || now.Add(refreshLeeway).Before(*r.creds.ExpiresAt)) {
		return r.creds, true
	}
	return Credentials{}, false
}

func (c *Connector) storeRotated(oldToken string, creds Credentials, now time.Time) {
	c.rotatedMu.Lock()
	defer c.rotatedMu.Unlock()
	c.rotated[oldToken] = rotation{creds: creds, at: now}
	for len(c.rotated) > maxRotatedEntries {
		var oldestKey string
		var oldestAt time.Time
		first := true
		for k, r := range c.rotated {
			if first || r.at.Before(oldestAt) {
				oldestKey, oldestAt, first = k, r.at, false
			}
		}
		if first {
			break
		}
		delete(c.rotated, oldestKey)
	}
}

// RefreshToken renews the access token. X rotates refresh tokens: the
// returned credentials carry a new refresh token and the old one becomes
// invalid. Concurrent refreshes with the same refresh token are serialized
// and share one result; refreshes for different tokens run concurrently. A
// rejected refresh token (HTTP 400/401) is a permanent CodeAuth error: the
// account must be reconnected.
func (c *Connector) RefreshToken(ctx context.Context, creds Credentials) (Credentials, error) {
	return c.refreshToken(ctx, creds, "")
}

func (c *Connector) refreshToken(ctx context.Context, creds Credentials, staleAccess string) (Credentials, error) {
	if creds.RefreshToken == "" {
		return Credentials{}, publish.Permanent(publish.CodeAuth, "Das X-Zugriffstoken ist abgelaufen. Verbinde das Konto neu.", nil)
	}
	unlock, err := c.lockRefreshToken(ctx, creds.RefreshToken)
	if err != nil {
		return Credentials{}, err
	}
	defer unlock()
	now := c.now()
	if nc, ok := c.lookupRotated(creds.RefreshToken, now); ok && (staleAccess == "" || nc.AccessToken != staleAccess) {
		return nc, nil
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
	c.storeRotated(creds.RefreshToken, nc, now)
	return nc, nil
}

// RefreshCredentials renews the account's tokens and returns the result to
// store, e.g. from a background job that refreshes tokens before expiry.
func (c *Connector) RefreshCredentials(ctx context.Context, acc publish.Account) (publish.OAuthResult, error) {
	var creds Credentials
	if err := acc.DecodeCredentials(&creds); err != nil {
		return publish.OAuthResult{}, err
	}
	nc, err := c.refreshAccount(ctx, acc, creds)
	if err != nil {
		return publish.OAuthResult{}, err
	}
	return publish.OAuthResult{Credentials: publish.MustJSON(nc), Settings: acc.Settings, DisplayName: acc.DisplayName, ExpiresAt: nc.ExpiresAt}, nil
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
		Settings:     publish.MustJSON(Settings{}),
		Pending:      publish.MustJSON(Pending{CodeVerifier: verifier}),
	}, nil
}

// CompleteOAuth implements publish.OAuthConnector: it exchanges the code
// with the PKCE verifier from pending, reads the user and returns
// Credentials and Settings for the account.
func (c *Connector) CompleteOAuth(ctx context.Context, _, pending json.RawMessage, redirectURI, code string) (publish.OAuthResult, error) {
	if strings.TrimSpace(code) == "" {
		return publish.OAuthResult{}, publish.Permanent(publish.CodeInvalidAccount, "Der Anmeldevorgang ist unvollständig. Verbinde das Konto erneut.", nil)
	}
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
	return publish.OAuthResult{Credentials: publish.MustJSON(creds), Settings: publish.MustJSON(st), DisplayName: "@" + u.Username, ExpiresAt: creds.ExpiresAt}, nil
}
