package reddit

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
)

// Token is the response of Reddit's token endpoint. Reddit reports some
// failures (e.g. an invalid code) with HTTP 200 and Error set.
type Token struct {
	AccessToken  string `json:"access_token"`
	TokenType    string `json:"token_type"`
	ExpiresIn    int64  `json:"expires_in"`
	RefreshToken string `json:"refresh_token"`
	Scope        string `json:"scope"`
	Error        string `json:"error"`
}

// maxExpiresInSeconds caps token expiry deltas to prevent int64 duration overflow.
const maxExpiresInSeconds = 10 * 365 * 24 * 60 * 60

// credentials converts the token into stored credentials. A missing refresh
// token keeps prev's (Reddit does not rotate permanent refresh tokens).
func (t Token) credentials(now time.Time, prev Credentials) Credentials {
	c := Credentials{AccessToken: t.AccessToken, RefreshToken: t.RefreshToken, Scope: t.Scope}
	if t.ExpiresIn > 0 {
		exp := t.ExpiresIn
		if exp > maxExpiresInSeconds {
			exp = maxExpiresInSeconds
		}
		at := now.Add(time.Duration(exp) * time.Second).UTC()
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

func (c *Connector) clientConfig(ctx context.Context) (ClientConfig, error) {
	cfg, err := c.client(ctx)
	if err != nil {
		return ClientConfig{}, publish.Permanent(publish.CodeInvalidAccount, "Reddit-App-Zugangsdaten konnten nicht geladen werden.", nil)
	}
	if cfg.ClientID == "" || cfg.ClientSecret == "" {
		return ClientConfig{}, publish.Permanent(publish.CodeInvalidAccount,
			"Für Reddit sind keine Client-ID und kein Client-Secret hinterlegt.", nil)
	}
	return cfg, nil
}

// AuthorizeURL builds the URL the browser is sent to. duration=permanent
// requests a refresh token.
func (c *Connector) AuthorizeURL(clientID, redirectURI, state string) string {
	q := url.Values{
		"client_id":     {clientID},
		"response_type": {"code"},
		"state":         {state},
		"redirect_uri":  {redirectURI},
		"duration":      {"permanent"},
		"scope":         {c.scopes},
	}
	return c.authBase + "/api/v1/authorize?" + q.Encode()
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

// token posts to the token endpoint with HTTP Basic client authentication.
func (c *Connector) token(ctx context.Context, ua string, form url.Values, secrets ...string) (Token, error) {
	ua, err := validateUserAgent(ua)
	if err != nil {
		return Token{}, err
	}
	cfg, err := c.clientConfig(ctx)
	if err != nil {
		return Token{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.authBase+"/api/v1/access_token", strings.NewReader(form.Encode()))
	if err != nil {
		return Token{}, publish.Permanent(publish.CodeInvalidAccount, "Anfrage konnte nicht erstellt werden.", nil)
	}
	req.SetBasicAuth(cfg.ClientID, cfg.ClientSecret)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("User-Agent", ua)
	var tok Token
	redactList := expandSecrets(append(append([]string(nil), secrets...), cfg.ClientSecret)...)
	if _, err := c.http.Do(req, &tok, redactList...); err != nil {
		return Token{}, err
	}
	if tok.Error != "" {
		redactList = expandSecrets(append(redactList, tok.AccessToken, tok.RefreshToken)...)
		return Token{}, publish.Permanent(publish.CodeAuth,
			"Reddit hat die Anmeldung abgelehnt ("+sanitizeErrorDetail(tok.Error, redactList...)+"). Verbinde das Konto neu.", nil)
	}
	if tok.AccessToken == "" {
		return Token{}, publish.Permanent(publish.CodeInvalidResponse, "Reddit hat kein Zugriffstoken geliefert.", nil)
	}
	return tok, nil
}

// ExchangeCode trades an authorization code for tokens.
func (c *Connector) ExchangeCode(ctx context.Context, userAgent, redirectURI, code string) (Token, error) {
	form := url.Values{
		"grant_type":   {"authorization_code"},
		"code":         {code},
		"redirect_uri": {redirectURI},
	}
	return c.token(ctx, userAgent, form, code)
}

// refreshToken renews the access token. A rejected refresh token is a
// permanent CodeAuth error: the account must be reconnected.
func (c *Connector) refreshToken(ctx context.Context, userAgent string, creds Credentials) (Credentials, error) {
	if creds.RefreshToken == "" {
		return Credentials{}, publish.Permanent(publish.CodeAuth,
			"Das Reddit-Zugriffstoken ist abgelaufen. Verbinde das Konto neu.", nil)
	}
	form := url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {creds.RefreshToken},
	}
	tok, err := c.token(ctx, userAgent, form, creds.RefreshToken, creds.AccessToken)
	if err != nil {
		var pe *publish.Error
		if errors.As(err, &pe) && (pe.Status == http.StatusBadRequest || pe.Status == http.StatusUnauthorized) {
			return Credentials{}, &publish.Error{Kind: publish.KindPermanent, Code: publish.CodeAuth, Status: pe.Status,
				Message: "Reddit hat die Token-Erneuerung abgelehnt. Verbinde das Konto neu.", Err: pe}
		}
		return Credentials{}, err
	}
	return tok.credentials(c.now(), creds), nil
}

// RefreshCredentials renews the account's tokens and returns the result to
// store, e.g. from a background job that refreshes tokens before expiry.
func (c *Connector) RefreshCredentials(ctx context.Context, acc publish.Account) (publish.OAuthResult, error) {
	var st Settings
	var creds Credentials
	if err := acc.DecodeSettings(&st); err != nil {
		return publish.OAuthResult{}, err
	}
	if err := acc.DecodeCredentials(&creds); err != nil {
		return publish.OAuthResult{}, err
	}
	ua, err := c.resolveUserAgent(st)
	if err != nil {
		return publish.OAuthResult{}, err
	}
	if err := validateFlair(st); err != nil {
		return publish.OAuthResult{}, err
	}
	st.FlairID = strings.TrimSpace(st.FlairID)
	st.FlairText = strings.TrimSpace(st.FlairText)
	nc, err := c.refreshToken(ctx, ua, creds)
	if err != nil {
		return publish.OAuthResult{}, err
	}
	return publish.OAuthResult{Credentials: publish.MustJSON(nc), Settings: acc.Settings, DisplayName: acc.DisplayName, ExpiresAt: nc.ExpiresAt}, nil
}

// BeginOAuth implements publish.OAuthConnector. settings must contain
// userAgent (unless Options.UserAgent is set) and may contain subreddit;
// both are validated and normalized. Nothing is pending: the client secret
// comes from Options.
func (c *Connector) BeginOAuth(ctx context.Context, settings json.RawMessage, redirectURI, state string) (publish.OAuthBegin, error) {
	var st Settings
	if err := (publish.Account{Settings: settings}).DecodeSettings(&st); err != nil {
		return publish.OAuthBegin{}, err
	}
	if strings.TrimSpace(st.Subreddit) != "" {
		sr, err := NormalizeSubreddit(st.Subreddit)
		if err != nil {
			return publish.OAuthBegin{}, err
		}
		st.Subreddit = sr
	}
	if _, err := c.resolveUserAgent(st); err != nil {
		return publish.OAuthBegin{}, err
	}
	if err := validateFlair(st); err != nil {
		return publish.OAuthBegin{}, err
	}
	st.UserAgent = strings.TrimSpace(st.UserAgent)
	st.FlairID = strings.TrimSpace(st.FlairID)
	st.FlairText = strings.TrimSpace(st.FlairText)
	cfg, err := c.clientConfig(ctx)
	if err != nil {
		return publish.OAuthBegin{}, err
	}
	return publish.OAuthBegin{AuthorizeURL: c.AuthorizeURL(cfg.ClientID, redirectURI, state), Settings: publish.MustJSON(st)}, nil
}

// CompleteOAuth implements publish.OAuthConnector: it exchanges the code,
// reads the user name (identity scope) and returns Credentials and
// Settings. Without a configured subreddit the user's profile is used.
func (c *Connector) CompleteOAuth(ctx context.Context, settings, _ json.RawMessage, redirectURI, code string) (publish.OAuthResult, error) {
	var st Settings
	if err := (publish.Account{Settings: settings}).DecodeSettings(&st); err != nil {
		return publish.OAuthResult{}, err
	}
	ua, err := c.resolveUserAgent(st)
	if err != nil {
		return publish.OAuthResult{}, err
	}
	if err := validateFlair(st); err != nil {
		return publish.OAuthResult{}, err
	}
	st.FlairID = strings.TrimSpace(st.FlairID)
	st.FlairText = strings.TrimSpace(st.FlairText)
	tok, err := c.ExchangeCode(ctx, ua, redirectURI, code)
	if err != nil {
		return publish.OAuthResult{}, err
	}
	creds := tok.credentials(c.now(), Credentials{})
	if creds.RefreshToken == "" {
		return publish.OAuthResult{}, publish.Permanent(publish.CodeAuth,
			"Reddit hat kein Refresh-Token geliefert (dauerhafter Zugriff erforderlich).", nil)
	}
	if !hasScope(creds.Scope, "submit") {
		return publish.OAuthResult{}, publish.Permanent(publish.CodeAuth,
			"Der Reddit-Zugriff erlaubt kein Veröffentlichen (Berechtigung „submit“ fehlt).", nil)
	}
	m, err := c.me(ctx, &session{ua: ua, creds: creds, refreshed: true})
	if err != nil {
		return publish.OAuthResult{}, err
	}
	st.Username = m.Name
	if strings.TrimSpace(st.Subreddit) == "" {
		st.Subreddit = "u_" + m.Name
	}
	sr, err := NormalizeSubreddit(st.Subreddit)
	if err != nil {
		return publish.OAuthResult{}, err
	}
	st.Subreddit = sr
	return publish.OAuthResult{
		Credentials: publish.MustJSON(creds),
		Settings:    publish.MustJSON(st),
		DisplayName: "u/" + m.Name + " → " + subredditLabel(sr),
		ExpiresAt:   creds.ExpiresAt,
	}, nil
}

// hasScope reports whether scope (space or comma separated) contains want.
// An empty scope is accepted: not every response lists it.
func hasScope(scope, want string) bool {
	if strings.TrimSpace(scope) == "" {
		return true
	}
	for _, s := range strings.FieldsFunc(scope, func(r rune) bool { return r == ' ' || r == ',' }) {
		if s == want || s == "*" {
			return true
		}
	}
	return false
}
