package meta

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
)

// Token is a response of the /oauth/access_token endpoint.
type Token struct {
	AccessToken string `json:"access_token"`
	TokenType   string `json:"token_type"`
	ExpiresIn   int64  `json:"expires_in"`
}

// Page is one entry of /me/accounts.
type Page struct {
	ID                       string `json:"id"`
	Name                     string `json:"name"`
	AccessToken              string `json:"access_token"`
	InstagramBusinessAccount *struct {
		ID                string `json:"id"`
		Username          string `json:"username"`
		Name              string `json:"name,omitempty"`
		ProfilePictureURL string `json:"profile_picture_url,omitempty"`
		FollowersCount    int    `json:"followers_count,omitempty"`
		MediaCount        int    `json:"media_count,omitempty"`
	} `json:"instagram_business_account"`
}

func (c *Connector) clientConfig(ctx context.Context) (ClientConfig, error) {
	cfg, err := c.client(ctx)
	if err != nil {
		return ClientConfig{}, publish.Permanent(publish.CodeInvalidAccount, "Die Meta-App-Konfiguration konnte nicht gelesen werden.", nil)
	}
	if cfg.ClientID == "" || cfg.ClientSecret == "" {
		return ClientConfig{}, publish.Permanent(publish.CodeInvalidAccount,
			"Für Meta sind keine App-ID und kein App-Secret hinterlegt.", nil)
	}
	return cfg, nil
}

// AuthorizeURL builds the Facebook Login dialog URL.
func (c *Connector) AuthorizeURL(clientID, redirectURI, state string) string {
	return c.AuthorizeURLWithOptions(clientID, redirectURI, state, false)
}

// AuthorizeURLWithOptions builds the Facebook Login dialog URL, optionally
// adding auth_type=rerequest so previously declined permissions or Pages are
// requested again.
func (c *Connector) AuthorizeURLWithOptions(clientID, redirectURI, state string, rerequest bool) string {
	q := url.Values{
		"client_id":     {clientID},
		"redirect_uri":  {redirectURI},
		"state":         {state},
		"response_type": {"code"},
		"scope":         {c.scopes},
	}
	if rerequest {
		q.Set("auth_type", "rerequest")
	}
	return c.dialogBase + "/" + c.version + "/dialog/oauth?" + q.Encode()
}

// ExchangeCode trades the authorization code for a (short-lived) user token.
func (c *Connector) ExchangeCode(ctx context.Context, cfg ClientConfig, redirectURI, code string) (Token, error) {
	params := url.Values{
		"client_id":     {cfg.ClientID},
		"client_secret": {cfg.ClientSecret},
		"redirect_uri":  {redirectURI},
		"code":          {code},
	}
	return c.tokenCall(ctx, params, code, cfg.ClientSecret)
}

// ExchangeLongLived trades a user token for a long-lived (about 60 days)
// user token. Page tokens read with it do not expire.
func (c *Connector) ExchangeLongLived(ctx context.Context, cfg ClientConfig, userToken string) (Token, error) {
	params := url.Values{
		"grant_type":        {"fb_exchange_token"},
		"client_id":         {cfg.ClientID},
		"client_secret":     {cfg.ClientSecret},
		"fb_exchange_token": {userToken},
	}
	return c.tokenCall(ctx, params, userToken, cfg.ClientSecret)
}

func (c *Connector) tokenCall(ctx context.Context, params url.Values, secrets ...string) (Token, error) {
	var tok Token
	if _, err := c.do(ctx, graphCall{method: http.MethodPost, path: "/oauth/access_token", params: params}, &tok, secrets...); err != nil {
		return Token{}, err
	}
	if tok.AccessToken == "" {
		return Token{}, publish.Permanent(publish.CodeInvalidResponse, "Meta hat kein Zugriffstoken geliefert.", nil)
	}
	return tok, nil
}

// Pages lists the Pages the user token can manage, with their Page tokens
// and linked Instagram accounts.
func (c *Connector) Pages(ctx context.Context, cfg ClientConfig, userToken string) ([]Page, error) {
	var pages []Page
	params := url.Values{
		"fields": {"id,name,access_token,instagram_business_account{id,username,name,profile_picture_url,followers_count,media_count}"},
		"limit":  {"100"},
	}
	var proof string
	var redact []string
	if cfg.ClientSecret != "" {
		proof = appSecretProof(cfg.ClientSecret, userToken)
		redact = []string{cfg.ClientSecret}
	}
	path := "/me/accounts"
	prevAfter := ""
	for i := 0; i < 10 && path != ""; i++ {
		var resp struct {
			Data   []Page `json:"data"`
			Paging struct {
				Cursors struct {
					After string `json:"after"`
				} `json:"cursors"`
				Next string `json:"next"`
			} `json:"paging"`
		}
		gc := graphCall{method: http.MethodGet, path: path, params: params, token: userToken, proof: proof, redact: redact}
		if _, err := c.do(ctx, gc, &resp); err != nil {
			return nil, err
		}
		pages = append(pages, resp.Data...)
		after := resp.Paging.Cursors.After
		if resp.Paging.Next == "" || after == "" || after == prevAfter {
			break
		}
		prevAfter = after
		params.Set("after", after)
	}
	return pages, nil
}

// BeginOAuth implements publish.OAuthConnector. settings may contain target,
// pageId and imageUrl; they are normalized and returned. No pending secret
// is needed.
func (c *Connector) BeginOAuth(ctx context.Context, settings json.RawMessage, redirectURI, state string) (publish.OAuthBegin, error) {
	st, err := c.beginSettings(settings)
	if err != nil {
		return publish.OAuthBegin{}, err
	}
	cfg, err := c.clientConfig(ctx)
	if err != nil {
		return publish.OAuthBegin{}, err
	}
	stJSON, _ := json.Marshal(st)
	return publish.OAuthBegin{AuthorizeURL: c.AuthorizeURL(cfg.ClientID, redirectURI, state), Settings: stJSON}, nil
}

func (c *Connector) beginSettings(raw json.RawMessage) (Settings, error) {
	var st Settings
	if err := (publish.Account{Settings: raw}).DecodeSettings(&st); err != nil {
		return Settings{}, err
	}
	st.Target = st.target()
	st.PageID = strings.TrimSpace(st.PageID)
	if st.PageID != "" && !idRe.MatchString(st.PageID) {
		return Settings{}, publish.Permanent(publish.CodeInvalidAccount, "Die Seiten-ID ist ungültig.", nil)
	}
	st.ImageURL = strings.TrimSpace(st.ImageURL)
	return st, nil
}

// DiscoverPages exchanges an OAuth authorization code for a short-lived user
// token, upgrades it to a long-lived user token, and returns all accessible
// Pages with their linked Instagram professional account metadata.
func (c *Connector) DiscoverPages(ctx context.Context, redirectURI, code string) ([]Page, error) {
	cfg, err := c.clientConfig(ctx)
	if err != nil {
		return nil, err
	}
	short, err := c.ExchangeCode(ctx, cfg, redirectURI, code)
	if err != nil {
		return nil, err
	}
	long, err := c.ExchangeLongLived(ctx, cfg, short.AccessToken)
	if err != nil {
		return nil, err
	}
	return c.Pages(ctx, cfg, long.AccessToken)
}

// CompleteOAuth implements publish.OAuthConnector: code → user token →
// long-lived user token → Page token of the selected Page (Settings.PageID,
// or the first Page). For TargetInstagram the Page must have a linked
// Instagram professional account.
func (c *Connector) CompleteOAuth(ctx context.Context, settings, _ json.RawMessage, redirectURI, code string) (publish.OAuthResult, error) {
	st, err := c.beginSettings(settings)
	if err != nil {
		return publish.OAuthResult{}, err
	}
	pages, err := c.DiscoverPages(ctx, redirectURI, code)
	if err != nil {
		return publish.OAuthResult{}, err
	}
	page, err := selectPage(pages, st)
	if err != nil {
		return publish.OAuthResult{}, err
	}

	st.PageID, st.PageName = page.ID, page.Name
	st.InstagramUserID, st.InstagramUsername = "", ""
	if ig := page.InstagramBusinessAccount; ig != nil && idRe.MatchString(ig.ID) {
		st.InstagramUserID, st.InstagramUsername = ig.ID, ig.Username
	}
	st.AvailablePages = make([]PageRef, 0, len(pages))
	for _, p := range pages {
		ref := PageRef{ID: p.ID, Name: p.Name}
		if p.InstagramBusinessAccount != nil {
			ref.InstagramUsername = p.InstagramBusinessAccount.Username
		}
		st.AvailablePages = append(st.AvailablePages, ref)
	}

	display := page.Name
	if st.Target == TargetInstagram {
		if st.InstagramUserID == "" {
			return publish.OAuthResult{}, publish.Permanent(publish.CodeInvalidAccount,
				fmt.Sprintf("Mit der Facebook-Seite „%s“ ist kein Instagram-Business- oder Creator-Konto verknüpft.", page.Name), nil)
		}
		display = "@" + st.InstagramUsername
	}
	stJSON, _ := json.Marshal(st)
	creds, _ := json.Marshal(Credentials{PageAccessToken: page.AccessToken})
	// Page tokens derived from a long-lived user token do not expire.
	return publish.OAuthResult{Credentials: creds, Settings: stJSON, DisplayName: display, ExpiresAt: nil}, nil
}

func selectPage(pages []Page, st Settings) (Page, error) {
	usable := pages[:0:0]
	for _, p := range pages {
		if idRe.MatchString(p.ID) && p.AccessToken != "" {
			usable = append(usable, p)
		}
	}
	if len(usable) == 0 {
		return Page{}, publish.Permanent(publish.CodeInvalidAccount,
			"Das Facebook-Konto verwaltet keine Seite, für die ZenitCast freigegeben wurde.", nil)
	}
	if st.PageID != "" {
		for _, p := range usable {
			if p.ID == st.PageID {
				return p, nil
			}
		}
		return Page{}, publish.Permanent(publish.CodeInvalidAccount,
			"Die gewählte Facebook-Seite wurde bei der Anmeldung nicht freigegeben.", nil)
	}
	if st.target() == TargetInstagram {
		for _, p := range usable {
			if p.InstagramBusinessAccount != nil && idRe.MatchString(p.InstagramBusinessAccount.ID) {
				return p, nil
			}
		}
	}
	return usable[0], nil
}
