package linkedin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
)

// Token is the response of the LinkedIn token endpoint.
type Token struct {
	AccessToken           string `json:"access_token"`
	ExpiresIn             int64  `json:"expires_in"`
	RefreshToken          string `json:"refresh_token"`
	RefreshTokenExpiresIn int64  `json:"refresh_token_expires_in"`
	Scope                 string `json:"scope"`
}

// credentials converts the token into stored credentials. A missing refresh
// token keeps prev's (LinkedIn returns the same refresh token on refresh).
func (t Token) credentials(now time.Time, prev Credentials) Credentials {
	c := Credentials{AccessToken: t.AccessToken, Scope: t.Scope}
	if t.ExpiresIn > 0 {
		at := now.Add(time.Duration(t.ExpiresIn) * time.Second).UTC()
		c.ExpiresAt = &at
	}
	if t.RefreshToken != "" {
		c.RefreshToken = t.RefreshToken
		if t.RefreshTokenExpiresIn > 0 {
			at := now.Add(time.Duration(t.RefreshTokenExpiresIn) * time.Second).UTC()
			c.RefreshTokenExpiresAt = &at
		}
	} else {
		c.RefreshToken, c.RefreshTokenExpiresAt = prev.RefreshToken, prev.RefreshTokenExpiresAt
	}
	if c.Scope == "" {
		c.Scope = prev.Scope
	}
	return c
}

func (c *Connector) clientConfig(ctx context.Context) (ClientConfig, error) {
	cfg, err := c.client(ctx)
	if err != nil {
		return ClientConfig{}, publish.Permanent(publish.CodeInvalidAccount, "LinkedIn-App-Zugangsdaten konnten nicht geladen werden.", nil)
	}
	if cfg.ClientID == "" || cfg.ClientSecret == "" {
		return ClientConfig{}, publish.Permanent(publish.CodeInvalidAccount,
			"Für LinkedIn sind keine Client-ID und kein Client-Secret hinterlegt.", nil)
	}
	return cfg, nil
}

// AuthorizeURL builds the URL the browser is sent to.
func (c *Connector) AuthorizeURL(clientID, redirectURI, state string) string {
	q := url.Values{
		"response_type": {"code"},
		"client_id":     {clientID},
		"redirect_uri":  {redirectURI},
		"state":         {state},
		"scope":         {c.scopes},
	}
	return c.authBase + "/oauth/v2/authorization?" + q.Encode()
}

func (c *Connector) token(ctx context.Context, form url.Values, secrets ...string) (Token, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.authBase+"/oauth/v2/accessToken", strings.NewReader(form.Encode()))
	if err != nil {
		return Token{}, publish.Permanent(publish.CodeInvalidAccount, "Anfrage konnte nicht erstellt werden.", nil)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	var tok Token
	if _, err := c.http.Do(req, &tok, secrets...); err != nil {
		return Token{}, err
	}
	if tok.AccessToken == "" {
		return Token{}, publish.Permanent(publish.CodeInvalidResponse, "LinkedIn hat kein Zugriffstoken geliefert.", nil)
	}
	return tok, nil
}

// ExchangeCode trades an authorization code for tokens.
func (c *Connector) ExchangeCode(ctx context.Context, redirectURI, code string) (Token, error) {
	cfg, err := c.clientConfig(ctx)
	if err != nil {
		return Token{}, err
	}
	form := url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"client_id":     {cfg.ClientID},
		"client_secret": {cfg.ClientSecret},
		"redirect_uri":  {redirectURI},
	}
	return c.token(ctx, form, code, cfg.ClientSecret)
}

// refreshToken renews the access token with the refresh token (available
// to apps approved for programmatic refresh tokens). A rejected refresh
// token (HTTP 400/401) is a permanent CodeAuth error: the account must be
// reconnected.
func (c *Connector) refreshToken(ctx context.Context, creds Credentials) (Credentials, error) {
	if creds.RefreshToken == "" {
		return Credentials{}, publish.Permanent(publish.CodeAuth,
			"Das LinkedIn-Zugriffstoken ist abgelaufen. Verbinde das Konto neu.", nil)
	}
	cfg, err := c.clientConfig(ctx)
	if err != nil {
		return Credentials{}, err
	}
	form := url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {creds.RefreshToken},
		"client_id":     {cfg.ClientID},
		"client_secret": {cfg.ClientSecret},
	}
	tok, err := c.token(ctx, form, creds.RefreshToken, creds.AccessToken, cfg.ClientSecret)
	if err != nil {
		var pe *publish.Error
		if errors.As(err, &pe) && (pe.Status == http.StatusBadRequest || pe.Status == http.StatusUnauthorized) {
			return Credentials{}, &publish.Error{Kind: publish.KindPermanent, Code: publish.CodeAuth, Status: pe.Status,
				Message: "LinkedIn hat die Token-Erneuerung abgelehnt. Verbinde das Konto neu.", Err: pe}
		}
		return Credentials{}, err
	}
	return tok.credentials(c.now(), creds), nil
}

// RefreshToken implements publish.TokenRefresher: renews the account's tokens
// and returns the result to store.
func (c *Connector) RefreshToken(ctx context.Context, acc publish.Account) (publish.OAuthResult, error) {
	var creds Credentials
	if err := acc.DecodeCredentials(&creds); err != nil {
		return publish.OAuthResult{}, err
	}
	nc, err := c.refreshToken(ctx, creds)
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

// postingRoles may create organic posts for an organization.
var postingRoles = map[string]bool{"ADMINISTRATOR": true, "CONTENT_ADMINISTRATOR": true}

// errACLForbidden reports that the token may not read organization roles.
var errACLForbidden = errors.New("organization roles not readable")

// AdminOrganizations returns the ids of organizations the token's member
// may post for (approved ADMINISTRATOR or CONTENT_ADMINISTRATOR roles).
func (c *Connector) AdminOrganizations(ctx context.Context, accessToken string) ([]string, error) {
	s := &session{creds: Credentials{AccessToken: accessToken}, refreshed: true}
	var resp struct {
		Elements []struct {
			Organization       string `json:"organization"`
			OrganizationTarget string `json:"organizationTarget"`
			Role               string `json:"role"`
			State              string `json:"state"`
		} `json:"elements"`
	}
	hdr := http.Header{"X-Restli-Method": {"FINDER"}}
	if _, err := c.do(ctx, s, http.MethodGet, "/rest/organizationAcls?q=roleAssignee&state=APPROVED&count=100", nil, &resp, hdr); err != nil {
		var pe *publish.Error
		if errors.As(err, &pe) && pe.Status == http.StatusForbidden {
			return nil, errACLForbidden
		}
		return nil, err
	}
	seen := map[string]bool{}
	var ids []string
	for _, e := range resp.Elements {
		urn := e.Organization
		if urn == "" {
			urn = e.OrganizationTarget
		}
		if (e.State != "" && e.State != "APPROVED") || !postingRoles[e.Role] {
			continue
		}
		id, err := NormalizeOrganizationID(urn)
		if err != nil || seen[id] {
			continue
		}
		seen[id] = true
		ids = append(ids, id)
	}
	return ids, nil
}

// organizationName looks up the localized name; failures yield "".
func (c *Connector) organizationName(ctx context.Context, accessToken, id string) string {
	s := &session{creds: Credentials{AccessToken: accessToken}, refreshed: true}
	var org struct {
		LocalizedName string `json:"localizedName"`
	}
	if _, err := c.do(ctx, s, http.MethodGet, "/rest/organizations/"+url.PathEscape(id), nil, &org, nil); err != nil {
		return ""
	}
	return org.LocalizedName
}

// BeginOAuth implements publish.OAuthConnector. settings may contain
// organizationId; without it the organization is chosen in CompleteOAuth
// when the member administers exactly one. Nothing is pending: the client
// secret comes from Options.
func (c *Connector) BeginOAuth(ctx context.Context, settings json.RawMessage, redirectURI, state string) (publish.OAuthBegin, error) {
	var st Settings
	if err := (publish.Account{Settings: settings}).DecodeSettings(&st); err != nil {
		return publish.OAuthBegin{}, err
	}
	if strings.TrimSpace(st.OrganizationID) != "" {
		id, err := NormalizeOrganizationID(st.OrganizationID)
		if err != nil {
			return publish.OAuthBegin{}, err
		}
		st.OrganizationID = id
	}
	cfg, err := c.clientConfig(ctx)
	if err != nil {
		return publish.OAuthBegin{}, err
	}
	return publish.OAuthBegin{AuthorizeURL: c.AuthorizeURL(cfg.ClientID, redirectURI, state), Settings: mustJSON(st)}, nil
}

// CompleteOAuth implements publish.OAuthConnector: it exchanges the code,
// checks that the member may post for the organization (when LinkedIn lets
// the token read organization roles) and returns Credentials and Settings.
func (c *Connector) CompleteOAuth(ctx context.Context, settings, _ json.RawMessage, redirectURI, code string) (publish.OAuthResult, error) {
	var st Settings
	if err := (publish.Account{Settings: settings}).DecodeSettings(&st); err != nil {
		return publish.OAuthResult{}, err
	}
	tok, err := c.ExchangeCode(ctx, redirectURI, code)
	if err != nil {
		return publish.OAuthResult{}, err
	}
	creds := tok.credentials(c.now(), Credentials{})

	want := ""
	if strings.TrimSpace(st.OrganizationID) != "" {
		if want, err = NormalizeOrganizationID(st.OrganizationID); err != nil {
			return publish.OAuthResult{}, err
		}
	}
	orgs, err := c.AdminOrganizations(ctx, creds.AccessToken)
	switch {
	case errors.Is(err, errACLForbidden):
		if want == "" {
			return publish.OAuthResult{}, publish.Permanent(publish.CodeInvalidAccount,
				"Gib die LinkedIn-Organisations-ID an.", nil)
		}
	case err != nil:
		return publish.OAuthResult{}, err
	case want != "":
		found := false
		for _, id := range orgs {
			found = found || id == want
		}
		if !found {
			return publish.OAuthResult{}, publish.Permanent(publish.CodeAuth,
				fmt.Sprintf("Das LinkedIn-Konto darf für die Organisation %s nicht posten (Rolle Administrator oder Content-Administrator erforderlich).", want), nil)
		}
	case len(orgs) == 1:
		want = orgs[0]
	case len(orgs) == 0:
		return publish.OAuthResult{}, publish.Permanent(publish.CodeAuth,
			"Das LinkedIn-Konto verwaltet keine Organisationsseite.", nil)
	default:
		return publish.OAuthResult{}, publish.Permanent(publish.CodeInvalidAccount,
			fmt.Sprintf("Das LinkedIn-Konto verwaltet %d Organisationen. Gib die Organisations-ID an (%s).", len(orgs), strings.Join(orgs, ", ")), nil)
	}

	st.OrganizationID = want
	if name := c.organizationName(ctx, creds.AccessToken, want); name != "" {
		st.OrganizationName = name
	}
	display := st.OrganizationName
	if display == "" {
		display = "LinkedIn-Organisation " + want
	}
	return publish.OAuthResult{Credentials: mustJSON(creds), Settings: mustJSON(st), DisplayName: display, ExpiresAt: creds.ExpiresAt}, nil
}
