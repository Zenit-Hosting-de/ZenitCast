// Package mastodon implements the Mastodon connector: posting statuses with
// an Idempotency-Key, reading favourites/reblogs/replies and connecting
// accounts through OAuth with a per-instance app registration.
//
// The character limit differs between instances. Validate and Capabilities
// report the stock limits (500 characters, URLs count as 23); callers that
// know the target account should use publish.ValidateFor and
// publish.CapabilitiesFor (implemented here as ValidateFor/CapabilitiesFor),
// which read configuration.statuses from GET /api/v2/instance (fallback
// /api/v1/instance, then the stock limits) and cache it per instance. Publish
// always checks against the instance limits.
//
// Registered OAuth apps are cached per (instance URL, redirect URI) in an
// AppStore (Options.Apps, in-memory by default) so BeginOAuth registers an
// app only once per instance.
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
	"sync"
	"time"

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
	// Apps caches registered OAuth apps; nil selects a MemoryAppStore.
	Apps AppStore
	// InstanceTTL is how long instance limits are cached, default
	// DefaultInstanceTTL. InstanceFailureTTL is how long the fallback limits
	// are cached after an instance could not be queried, default
	// DefaultInstanceFailureTTL.
	InstanceTTL        time.Duration
	InstanceFailureTTL time.Duration
	// Now is the clock used for cache expiry, default time.Now (tests).
	Now func() time.Time
}

// Connector talks to Mastodon instances.
type Connector struct {
	http       *publish.HTTP
	allowHTTP  bool
	clientName string
	website    string
	scopes     string
	apps       AppStore

	instanceTTL        time.Duration
	instanceFailureTTL time.Duration
	now                func() time.Time
	limits             limitsCache

	// appLocks serializes app registration per AppStore key so concurrent
	// connects to one instance register a single app.
	appLocks sync.Map // appKey -> *sync.Mutex
}

var (
	_ publish.Connector          = (*Connector)(nil)
	_ publish.ConnectionTester   = (*Connector)(nil)
	_ publish.ConnectionVerifier = (*Connector)(nil)
	_ publish.TokenRefresher     = (*Connector)(nil)
	_ publish.OAuthConnector     = (*Connector)(nil)
	_ publish.AccountValidator   = (*Connector)(nil)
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
	if o.Apps == nil {
		o.Apps = NewMemoryAppStore()
	}
	if o.InstanceTTL <= 0 {
		o.InstanceTTL = DefaultInstanceTTL
	}
	if o.InstanceFailureTTL <= 0 {
		o.InstanceFailureTTL = DefaultInstanceFailureTTL
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	return &Connector{
		http: o.HTTP, allowHTTP: o.AllowInsecureHTTP, clientName: o.ClientName, website: o.Website, scopes: o.Scopes,
		apps: o.Apps, instanceTTL: o.InstanceTTL, instanceFailureTTL: o.InstanceFailureTTL, now: o.Now,
	}
}

func (c *Connector) Platform() string { return domain.PlatformMastodon }

// Capabilities returns the stock limits (MaxLength, LinkLength); see
// CapabilitiesFor for the limits of a specific account's instance.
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

// Validate checks content against the stock limits without I/O. Use
// ValidateFor (or publish.ValidateFor) when the account is known.
func (c *Connector) Validate(pc publish.PostContent) []publish.Issue {
	return c.validate(pc, c.Capabilities())
}

func (c *Connector) validate(pc publish.PostContent, caps publish.Capabilities) []publish.Issue {
	issues := publish.ValidateLength(pc.Render(), caps)
	if l := strings.TrimSpace(pc.LinkURL); l != "" {
		if u, err := url.Parse(l); err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
			issues = append(issues, publish.Issue{Code: publish.IssueLink, Message: "Der Link ist keine gültige http(s)-Adresse."})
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
		return "", publish.Permanent(publish.CodeInvalidAccount, "Gib die Adresse der Mastodon-Instanz an.", nil)
	}
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil {
		return "", publish.Permanent(publish.CodeInvalidAccount, "Die Adresse der Mastodon-Instanz ist ungültig.", nil)
	}
	switch u.Scheme {
	case "https":
	case "http":
		if !allowHTTP {
			return "", publish.Permanent(publish.CodeInvalidAccount, "Die Mastodon-Instanz muss per https erreichbar sein.", nil)
		}
	default:
		return "", publish.Permanent(publish.CodeInvalidAccount, "Die Adresse der Mastodon-Instanz ist ungültig.", nil)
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
		return session{}, publish.Permanent(publish.CodeAuth, "Für das Mastodon-Konto ist kein Zugriffstoken hinterlegt.", nil)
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
		return nil, publish.Permanent(publish.CodeInvalidAccount, "Anfrage konnte nicht erstellt werden.", nil)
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
// returns the original status instead of posting twice. A retry more than
// 50 minutes after the first attempt first looks for a matching status
// created since the first attempt and returns it instead of posting.
func (c *Connector) Publish(ctx context.Context, acc publish.Account, pc publish.PostContent, idempotencyKey string) (publish.PublishResult, error) {
	s, err := c.session(acc)
	if err != nil {
		return publish.PublishResult{}, err
	}
	text := pc.Render()
	caps := capsWithLimits(c.Capabilities(), c.accountLimits(ctx, acc))
	if issues := publish.ValidateLength(text, caps); len(issues) > 0 {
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
	// Past the instance's idempotency window the key no longer protects a
	// retry: look for a status an earlier attempt created first.
	if at, ok := publish.AttemptFrom(ctx); ok && at.Number > 1 && !at.FirstAttemptAt.IsZero() &&
		c.now().Sub(at.FirstAttemptAt) > idempotencyWindow {
		res, found, err := c.findEarlier(ctx, s, text, at.FirstAttemptAt)
		switch {
		case found:
			return res, nil
		case publish.IsTransient(err):
			// Posting now could duplicate the status; try again later.
			return publish.PublishResult{}, err
		}
		// Not found, or the lookup is refused for good (e.g. a token
		// without read scopes): post.
	}
	var st status
	if _, err := c.http.Do(req, &st, s.token); err != nil {
		return publish.PublishResult{}, err
	}
	if st.ID == "" {
		return publish.PublishResult{}, publish.Permanent(publish.CodeInvalidResponse, "Mastodon hat keine Status-ID zurückgegeben.", nil)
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
		return nil, publish.Permanent(publish.CodeNotFound, "Ungültige Status-ID.", nil)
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
		return AccountInfo{}, publish.Permanent(publish.CodeInvalidResponse, "Mastodon hat kein Konto zurückgegeben.", nil)
	}
	return info, nil
}

// VerifyConnection verifies the Mastodon token via verify_credentials and
// returns structured health details.
func (c *Connector) VerifyConnection(ctx context.Context, acc publish.Account) (publish.VerifyResult, error) {
	now := c.now().UTC()
	s, err := c.session(acc)
	if err != nil {
		return publish.VerifyResult{
			OK:          false,
			Status:      publish.VerifyStatusForError(err),
			Message:     publish.VerifyErrorMessage(err),
			AccountName: acc.DisplayName,
			CanRefresh:  false,
			CheckedAt:   now,
		}, err
	}
	info, err := c.verify(ctx, s)
	if err != nil {
		return publish.VerifyResult{
			OK:          false,
			Status:      publish.VerifyStatusForError(err),
			Message:     publish.VerifyErrorMessage(err),
			AccountName: acc.DisplayName,
			CanRefresh:  false,
			CheckedAt:   now,
		}, err
	}
	handle := info.Handle(s.base)
	return publish.VerifyResult{
		OK:          true,
		Status:      publish.StatusConnected,
		Message:     fmt.Sprintf("Verbunden als %s", handle),
		AccountName: handle,
		CanRefresh:  false,
		CheckedAt:   now,
	}, nil
}

// TestConnection verifies the token: "Verbunden als @user@host".
func (c *Connector) TestConnection(ctx context.Context, acc publish.Account) (string, error) {
	res, err := c.VerifyConnection(ctx, acc)
	if err != nil {
		return "", err
	}
	return res.Message, nil
}

// SupportsRefresh reports false because Mastodon OAuth tokens do not expire.
func (*Connector) SupportsRefresh() bool { return false }

// RefreshToken implements publish.TokenRefresher: validates the static token
// and reports CodeRefreshUnsupported because Mastodon tokens do not expire.
func (c *Connector) RefreshToken(ctx context.Context, acc publish.Account) (publish.OAuthResult, error) {
	if _, err := c.VerifyConnection(ctx, acc); err != nil {
		return publish.OAuthResult{}, err
	}
	return publish.OAuthResult{}, publish.Permanent(publish.CodeRefreshUnsupported,
		"Mastodon-Zugriffstoken laufen nicht ab und benötigen keine Erneuerung.", nil)
}
