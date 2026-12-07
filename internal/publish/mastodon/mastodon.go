// Package mastodon implements the Mastodon connector: posting statuses with
// an Idempotency-Key, reading favourites/reblogs/replies and connecting
// accounts through OAuth with a per-instance app registration.
package mastodon

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
)

// Default limits of a stock Mastodon instance.
const (
	MaxLength  = 500
	LinkLength = 23
	MaxMedia   = 4
)

// DefaultScopes are requested when connecting an account.
const DefaultScopes = "read:accounts read:statuses write:statuses"

// Settings are the non-secret settings of a Mastodon account.
type Settings struct {
	// InstanceURL is the base URL, e.g. "https://mastodon.social".
	InstanceURL string `json:"instanceUrl"`
	// Visibility of new statuses: public (default), unlisted, private.
	Visibility string `json:"visibility,omitempty"`
	// Language is an ISO 639 code sent with each status (optional).
	Language string `json:"language,omitempty"`
	// AccountID, Username are filled after connecting (informational).
	AccountID string `json:"accountId,omitempty"`
	Username  string `json:"username,omitempty"`
}

// Credentials is the decrypted credential blob of a Mastodon account. The
// client id/secret belong to the app registered on the instance.
type Credentials struct {
	AccessToken  string `json:"accessToken"`
	ClientID     string `json:"clientId,omitempty"`
	ClientSecret string `json:"clientSecret,omitempty"`
}

// Options configure the connector.
type Options struct {
	// HTTP is the shared client; nil selects publish.DefaultHTTP().
	HTTP *publish.HTTP
	// AllowInsecureHTTP permits http:// instance URLs (tests only).
	AllowInsecureHTTP bool
	// ClientName and Website are sent when registering the app on an
	// instance. ClientName defaults to "ZenitCast".
	ClientName string
	Website    string
	// Scopes requested on connect, default DefaultScopes.
	Scopes string
}

// Connector talks to Mastodon instances.
type Connector struct {
	http       *publish.HTTP
	allowHTTP  bool
	clientName string
	website    string
	scopes     string
}

var (
	_ publish.Connector        = (*Connector)(nil)
	_ publish.ConnectionTester = (*Connector)(nil)
	_ publish.OAuthConnector   = (*Connector)(nil)
)

// New returns a Mastodon connector.
func New(o Options) *Connector {
	if o.HTTP == nil {
		o.HTTP = publish.DefaultHTTP()
	}
	if o.ClientName == "" {
		o.ClientName = "ZenitCast"
	}
	if o.Scopes == "" {
		o.Scopes = DefaultScopes
	}
	return &Connector{http: o.HTTP, allowHTTP: o.AllowInsecureHTTP, clientName: o.ClientName, website: o.Website, scopes: o.Scopes}
}

func (c *Connector) Platform() string { return domain.PlatformMastodon }

func (c *Connector) Capabilities() publish.Capabilities {
	return publish.Capabilities{
		DisplayName: "Mastodon",
		MaxLength:   MaxLength,
		LinkLength:  LinkLength,
		Media:       false, // media upload not implemented yet
		MaxMedia:    0,
		Metrics:     true,
		OAuth:       true,
		Auth:        publish.AuthOAuth,
	}
}

func (c *Connector) Validate(pc publish.PostContent) []publish.Issue {
	issues := publish.ValidateLength(pc.Render(), c.Capabilities())
	if l := strings.TrimSpace(pc.LinkURL); l != "" {
		if u, err := url.Parse(l); err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
			issues = append(issues, publish.Issue{Code: publish.IssueLink, Message: "Der Link ist keine gültige http(s)-URL."})
		}
	}
	return issues
}

// NormalizeInstanceURL turns "mastodon.social", "https://mastodon.social/" or
// "https://mastodon.social/@me" into "https://mastodon.social". http:// is
// only accepted when allowHTTP is set.
func NormalizeInstanceURL(raw string, allowHTTP bool) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", publish.Permanent(publish.CodeInvalidAccount, "Bitte gib die Adresse der Mastodon-Instanz an", nil)
	}
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil {
		return "", publish.Permanent(publish.CodeInvalidAccount, "Die Adresse der Mastodon-Instanz ist ungültig", nil)
	}
	switch u.Scheme {
	case "https":
	case "http":
		if !allowHTTP {
			return "", publish.Permanent(publish.CodeInvalidAccount, "Die Mastodon-Instanz muss per https erreichbar sein", nil)
		}
	default:
		return "", publish.Permanent(publish.CodeInvalidAccount, "Die Adresse der Mastodon-Instanz ist ungültig", nil)
	}
	return u.Scheme + "://" + strings.ToLower(u.Host), nil
}

type session struct {
	base     string
	token    string
	settings Settings
}

func (c *Connector) session(acc publish.Account) (session, error) {
	var st Settings
	var creds Credentials
	if err := acc.DecodeSettings(&st); err != nil {
		return session{}, err
	}
	if err := acc.DecodeCredentials(&creds); err != nil {
		return session{}, err
	}
	base, err := NormalizeInstanceURL(st.InstanceURL, c.allowHTTP)
	if err != nil {
		return session{}, err
	}
	if creds.AccessToken == "" {
		return session{}, publish.Permanent(publish.CodeAuth, "Für das Mastodon-Konto ist kein Zugriffstoken hinterlegt", nil)
	}
	return session{base: base, token: creds.AccessToken, settings: st}, nil
}

func (s session) request(ctx context.Context, method, path string, body []byte) (*http.Request, error) {
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, s.base+path, rd)
	if err != nil {
		return nil, publish.Permanent(publish.CodeInvalidAccount, "Anfrage konnte nicht erstellt werden", nil)
	}
	req.Header.Set("Authorization", "Bearer "+s.token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	return req, nil
}

type status struct {
	ID              string `json:"id"`
	URL             string `json:"url"`
	URI             string `json:"uri"`
	FavouritesCount int64  `json:"favourites_count"`
	ReblogsCount    int64  `json:"reblogs_count"`
	RepliesCount    int64  `json:"replies_count"`
}

type statusBody struct {
	Status     string `json:"status"`
	Visibility string `json:"visibility,omitempty"`
	Language   string `json:"language,omitempty"`
}

// Publish creates a status. idempotencyKey is sent as Idempotency-Key, so a
// retry within the instance's idempotency window (1 h on stock Mastodon)
// returns the original status instead of posting twice.
func (c *Connector) Publish(ctx context.Context, acc publish.Account, pc publish.PostContent, idempotencyKey string) (publish.PublishResult, error) {
	s, err := c.session(acc)
	if err != nil {
		return publish.PublishResult{}, err
	}
	text := pc.Render()
	if issues := publish.ValidateLength(text, c.Capabilities()); len(issues) > 0 {
		return publish.PublishResult{}, publish.Permanent(publish.CodeInvalidContent, issues[0].Message, nil)
	}
	body, _ := json.Marshal(statusBody{Status: text, Visibility: s.settings.Visibility, Language: s.settings.Language})
	req, err := s.request(ctx, http.MethodPost, "/api/v1/statuses", body)
	if err != nil {
		return publish.PublishResult{}, err
	}
	if idempotencyKey != "" {
		req.Header.Set("Idempotency-Key", idempotencyKey)
	}
	var st status
	if _, err := c.http.Do(req, &st, s.token); err != nil {
		return publish.PublishResult{}, err
	}
	if st.ID == "" {
		return publish.PublishResult{}, publish.Permanent(publish.CodeInvalidResponse, "Mastodon hat keine Status-ID zurückgegeben", nil)
	}
	u := st.URL
	if u == "" {
		u = st.URI
	}
	return publish.PublishResult{ExternalID: st.ID, URL: u}, nil
}

// FetchMetrics reads favourites, reblogs and replies of a status as Likes,
// Shares and Comments. A deleted status yields a permanent CodeNotFound error.
func (c *Connector) FetchMetrics(ctx context.Context, acc publish.Account, externalID string) (*publish.Metrics, error) {
	s, err := c.session(acc)
	if err != nil {
		return nil, err
	}
	if externalID == "" || strings.ContainsAny(externalID, "/?#") {
		return nil, publish.Permanent(publish.CodeNotFound, "Ungültige Status-ID", nil)
	}
	req, err := s.request(ctx, http.MethodGet, "/api/v1/statuses/"+url.PathEscape(externalID), nil)
	if err != nil {
		return nil, err
	}
	var st status
	if _, err := c.http.Do(req, &st, s.token); err != nil {
		return nil, err
	}
	raw, _ := json.Marshal(map[string]int64{
		"favourites_count": st.FavouritesCount,
		"reblogs_count":    st.ReblogsCount,
		"replies_count":    st.RepliesCount,
	})
	likes, shares, comments := st.FavouritesCount, st.ReblogsCount, st.RepliesCount
	return &publish.Metrics{Likes: &likes, Shares: &shares, Comments: &comments, Raw: raw}, nil
}

// AccountInfo is the result of verify_credentials.
type AccountInfo struct {
	ID          string `json:"id"`
	Username    string `json:"username"`
	Acct        string `json:"acct"`
	DisplayName string `json:"display_name"`
	URL         string `json:"url"`
}

// Handle returns "@user@host" for the instance base URL.
func (a AccountInfo) Handle(instanceURL string) string {
	host := instanceURL
	if u, err := url.Parse(instanceURL); err == nil && u.Host != "" {
		host = u.Host
	}
	return "@" + a.Username + "@" + host
}

// VerifyCredentials returns the account the token belongs to.
func (c *Connector) VerifyCredentials(ctx context.Context, acc publish.Account) (AccountInfo, error) {
	s, err := c.session(acc)
	if err != nil {
		return AccountInfo{}, err
	}
	return c.verify(ctx, s)
}

func (c *Connector) verify(ctx context.Context, s session) (AccountInfo, error) {
	req, err := s.request(ctx, http.MethodGet, "/api/v1/accounts/verify_credentials", nil)
	if err != nil {
		return AccountInfo{}, err
	}
	var info AccountInfo
	if _, err := c.http.Do(req, &info, s.token); err != nil {
		return AccountInfo{}, err
	}
	if info.ID == "" {
		return AccountInfo{}, publish.Permanent(publish.CodeInvalidResponse, "Mastodon hat kein Konto zurückgegeben", nil)
	}
	return info, nil
}

// TestConnection verifies the token: "Verbunden als @user@host".
func (c *Connector) TestConnection(ctx context.Context, acc publish.Account) (string, error) {
	s, err := c.session(acc)
	if err != nil {
		return "", err
	}
	info, err := c.verify(ctx, s)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("Verbunden als %s", info.Handle(s.base)), nil
}
