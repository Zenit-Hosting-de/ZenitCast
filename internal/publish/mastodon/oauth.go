package mastodon

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
)

// App is a client registered on one instance (POST /api/v1/apps). Both
// values are secret enough to be stored encrypted.
type App struct {
	ClientID     string `json:"clientId"`
	ClientSecret string `json:"clientSecret"`
	// Scopes the app was registered with; a cached app with other scopes
	// than the connector's is registered again.
	Scopes string `json:"scopes,omitempty"`
}

// Token is the result of the code exchange.
type Token struct {
	AccessToken string `json:"access_token"`
	TokenType   string `json:"token_type"`
	Scope       string `json:"scope"`
	CreatedAt   int64  `json:"created_at"`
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

func (c *Connector) postForm(ctx context.Context, endpoint string, form url.Values, out any, secrets ...string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return publish.Permanent(publish.CodeInvalidAccount, "Anfrage konnte nicht erstellt werden.", nil)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	_, err = c.http.Do(req, out, expandSecrets(secrets...)...)
	return err
}

// RegisterApp registers ZenitCast as an OAuth client on the instance.
// instanceURL is normalized first.
func (c *Connector) RegisterApp(ctx context.Context, instanceURL, redirectURI string) (App, error) {
	base, err := NormalizeInstanceURL(instanceURL, c.allowHTTP)
	if err != nil {
		return App{}, err
	}
	form := url.Values{
		"client_name":   {c.clientName},
		"redirect_uris": {redirectURI},
		"scopes":        {c.scopes},
	}
	if c.website != "" {
		form.Set("website", c.website)
	}
	var resp struct {
		ClientID     string `json:"client_id"`
		ClientSecret string `json:"client_secret"`
	}
	if err := c.postForm(ctx, base+"/api/v1/apps", form, &resp); err != nil {
		return App{}, err
	}
	resp.ClientID = strings.TrimSpace(resp.ClientID)
	resp.ClientSecret = strings.TrimSpace(resp.ClientSecret)
	if resp.ClientID == "" || resp.ClientSecret == "" {
		return App{}, publish.Permanent(publish.CodeInvalidResponse, "Die Instanz hat keine Client-Zugangsdaten geliefert.", nil)
	}
	return App{ClientID: resp.ClientID, ClientSecret: resp.ClientSecret, Scopes: c.scopes}, nil
}

func (c *Connector) lockApp(key appKey) func() {
	c.appLocksMu.Lock()
	if c.appLocks == nil {
		c.appLocks = map[appKey]*refMutex{}
	}
	rm, ok := c.appLocks[key]
	if !ok {
		rm = &refMutex{}
		c.appLocks[key] = rm
	}
	rm.refs++
	c.appLocksMu.Unlock()

	rm.mu.Lock()
	return func() {
		rm.mu.Unlock()
		c.appLocksMu.Lock()
		rm.refs--
		if rm.refs == 0 {
			delete(c.appLocks, key)
		}
		c.appLocksMu.Unlock()
	}
}

// app returns the cached app for (base, redirectURI) or registers and
// caches a new one. AppStore read/write failures fall back to registering
// without caching, so a broken store never blocks connecting.
func (c *Connector) app(ctx context.Context, base, redirectURI string) (App, error) {
	unlock := c.lockApp(appKey{base, redirectURI})
	defer unlock()

	if app, ok, err := c.apps.GetApp(ctx, base, redirectURI); err == nil && ok &&
		app.ClientID != "" && app.ClientSecret != "" && app.Scopes == c.scopes {
		return app, nil
	}
	app, err := c.RegisterApp(ctx, base, redirectURI)
	if err != nil {
		return App{}, err
	}
	_ = c.apps.PutApp(ctx, base, redirectURI, app)
	return app, nil
}

// AuthorizeURL builds the URL the browser is sent to.
func (c *Connector) AuthorizeURL(instanceURL, clientID, redirectURI, state string) (string, error) {
	base, err := NormalizeInstanceURL(instanceURL, c.allowHTTP)
	if err != nil {
		return "", err
	}
	q := url.Values{
		"response_type": {"code"},
		"client_id":     {clientID},
		"redirect_uri":  {redirectURI},
		"scope":         {c.scopes},
		"state":         {state},
	}
	return base + "/oauth/authorize?" + q.Encode(), nil
}

// ExchangeCode trades an authorization code for an access token.
func (c *Connector) ExchangeCode(ctx context.Context, instanceURL string, app App, redirectURI, code string) (Token, error) {
	base, err := NormalizeInstanceURL(instanceURL, c.allowHTTP)
	if err != nil {
		return Token{}, err
	}
	rawCode := code
	code = strings.TrimSpace(code)
	if code == "" {
		return Token{}, publish.Permanent(publish.CodeRejected, "Der Autorisierungscode fehlt.", nil)
	}
	form := url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"client_id":     {app.ClientID},
		"client_secret": {app.ClientSecret},
		"redirect_uri":  {redirectURI},
		"scope":         {c.scopes},
	}
	var tok Token
	redactList := expandSecrets(rawCode, code, app.ClientSecret)
	if err := c.postForm(ctx, base+"/oauth/token", form, &tok, redactList...); err != nil {
		return Token{}, redactError(err, redactList...)
	}
	tok.AccessToken = strings.TrimSpace(tok.AccessToken)
	if tok.AccessToken == "" {
		return Token{}, publish.Permanent(publish.CodeInvalidResponse, "Die Instanz hat kein Zugriffstoken geliefert.", nil)
	}
	return tok, nil
}

// BeginOAuth implements publish.OAuthConnector. settings must contain
// instanceUrl; the app registered on the instance (cached in the AppStore,
// registered on first use) is returned as Pending (store it encrypted with
// state).
func (c *Connector) BeginOAuth(ctx context.Context, settings json.RawMessage, redirectURI, state string) (publish.OAuthBegin, error) {
	var st Settings
	if err := (publish.Account{Settings: settings}).DecodeSettings(&st); err != nil {
		return publish.OAuthBegin{}, err
	}
	base, err := NormalizeInstanceURL(st.InstanceURL, c.allowHTTP)
	if err != nil {
		return publish.OAuthBegin{}, err
	}
	st.InstanceURL = base
	app, err := c.app(ctx, base, redirectURI)
	if err != nil {
		return publish.OAuthBegin{}, err
	}
	authURL, err := c.AuthorizeURL(base, app.ClientID, redirectURI, state)
	if err != nil {
		return publish.OAuthBegin{}, err
	}
	stJSON, _ := json.Marshal(st)
	pending, _ := json.Marshal(app)
	return publish.OAuthBegin{AuthorizeURL: authURL, Settings: stJSON, Pending: pending}, nil
}

// CompleteOAuth implements publish.OAuthConnector: it exchanges the code,
// verifies the token and returns Credentials and Settings for the account.
func (c *Connector) CompleteOAuth(ctx context.Context, settings, pending json.RawMessage, redirectURI, code string) (publish.OAuthResult, error) {
	var st Settings
	if err := (publish.Account{Settings: settings}).DecodeSettings(&st); err != nil {
		return publish.OAuthResult{}, err
	}
	var app App
	if err := (publish.Account{Credentials: pending}).DecodeCredentials(&app); err != nil {
		return publish.OAuthResult{}, err
	}
	base, err := NormalizeInstanceURL(st.InstanceURL, c.allowHTTP)
	if err != nil {
		return publish.OAuthResult{}, err
	}
	if strings.TrimSpace(app.ClientID) == "" || strings.TrimSpace(app.ClientSecret) == "" {
		return publish.OAuthResult{}, publish.Permanent(publish.CodeInvalidAccount, "Die gespeicherten App-Zugangsdaten sind unvollständig.", nil)
	}
	tok, err := c.ExchangeCode(ctx, base, app, redirectURI, code)
	if err != nil {
		if publish.ErrorCode(err) == publish.CodeAuth {
			// The instance rejected the client credentials (app deleted or
			// revoked): forget it so the next connect registers a new one.
			c.forgetApp(ctx, base, redirectURI, app)
		}
		return publish.OAuthResult{}, redactError(err, expandSecrets(code, app.ClientSecret)...)
	}
	info, err := c.verify(ctx, session{base: base, token: tok.AccessToken})
	if err != nil {
		return publish.OAuthResult{}, redactError(err, expandSecrets(code, app.ClientSecret, tok.AccessToken)...)
	}
	st.InstanceURL = base
	st.AccountID = info.ID
	st.Username = info.Username
	stJSON, _ := json.Marshal(st)
	creds, _ := json.Marshal(Credentials{AccessToken: tok.AccessToken, ClientID: app.ClientID, ClientSecret: app.ClientSecret})
	// Mastodon access tokens do not expire.
	return publish.OAuthResult{Credentials: creds, Settings: stJSON, DisplayName: info.Handle(base)}, nil
}

// forgetApp deletes the cached app for (base, redirectURI) if it is still
// the given one. It holds the same per-key lock as app to prevent races.
func (c *Connector) forgetApp(ctx context.Context, base, redirectURI string, app App) {
	unlock := c.lockApp(appKey{base, redirectURI})
	defer unlock()
	cached, ok, err := c.apps.GetApp(ctx, base, redirectURI)
	if err == nil && ok && cached.ClientID == app.ClientID {
		_ = c.apps.DeleteApp(ctx, base, redirectURI)
	}
}
