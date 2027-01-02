// Package linkedin implements the LinkedIn connector for organization pages:
// posting through the versioned Posts API (POST /rest/posts) as
// urn:li:organization:<id>, reading organizationalEntityShareStatistics and
// connecting accounts through the OAuth 2.0 authorization code flow with
// token refresh.
//
// Only official APIs are used. LinkedIn has no idempotency key; a retried
// post that LinkedIn rejects as a duplicate is resolved to the original post.
package linkedin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
)

// Limits and defaults.
const (
	// MaxLength is the maximum length of a post commentary.
	MaxLength = 3000
	// MaxTitleLength limits the generated article title.
	MaxTitleLength = 200
	// DefaultAPIVersion is sent as LinkedIn-Version (YYYYMM). LinkedIn
	// supports each version for about a year; override via Options.
	DefaultAPIVersion = "202610"
	// DefaultAPIBaseURL is the REST API base.
	DefaultAPIBaseURL = "https://api.linkedin.com"
	// DefaultAuthBaseURL is the OAuth base.
	DefaultAuthBaseURL = "https://www.linkedin.com"
	// DefaultScopes are requested when connecting an organization.
	DefaultScopes = "w_organization_social r_organization_social"
	// refreshLeeway refreshes access tokens shortly before they expire.
	refreshLeeway = 5 * time.Minute
	// rotatedTTL is how long a refresh result is remembered so that
	// concurrent calls holding the same refresh token reuse it instead of
	// issuing duplicate refresh requests.
	rotatedTTL = 2 * time.Hour
	// maxRotatedEntries caps the in-memory rotation cache size.
	maxRotatedEntries = 1000
	// maxExpiresInSeconds caps server-supplied token lifetimes to prevent
	// time.Duration overflow on bogus values (10 years).
	maxExpiresInSeconds int64 = 10 * 365 * 24 * 3600
)

// Settings are the non-secret settings of a LinkedIn organization account.
type Settings struct {
	// OrganizationID is the numeric organization id (also accepted as
	// "urn:li:organization:<id>" or a linkedin.com/company/<id> URL).
	OrganizationID string `json:"organizationId"`
	// OrganizationName is filled after connecting (informational).
	OrganizationName string `json:"organizationName,omitempty"`
	// Visibility of new posts: PUBLIC (default) or LOGGED_IN.
	Visibility string `json:"visibility,omitempty"`
}

// Credentials is the decrypted credential blob of a LinkedIn account.
type Credentials struct {
	AccessToken           string     `json:"accessToken"`
	ExpiresAt             *time.Time `json:"expiresAt,omitempty"`
	RefreshToken          string     `json:"refreshToken,omitempty"`
	RefreshTokenExpiresAt *time.Time `json:"refreshTokenExpiresAt,omitempty"`
	Scope                 string     `json:"scope,omitempty"`
}

// ClientConfig is the OAuth client (app) registered in the LinkedIn developer
// portal. Both values are entered in the UI and stored encrypted.
type ClientConfig struct {
	ClientID     string
	ClientSecret string
}

// RefreshFunc persists credentials renewed during Publish, FetchMetrics or
// TestConnection. res.Credentials replaces the account's stored credentials.
type RefreshFunc func(ctx context.Context, acc publish.Account, res publish.OAuthResult) error

// Options configure the connector.
type Options struct {
	// HTTP is the shared client; nil selects publish.DefaultHTTP().
	HTTP *publish.HTTP
	// Client returns the OAuth client configured in the UI. It is called
	// for every OAuth operation so that changes take effect immediately.
	// When nil, ClientID and ClientSecret are used.
	Client       func(ctx context.Context) (ClientConfig, error)
	ClientID     string
	ClientSecret string
	// OnRefresh is called after an access token was refreshed so the caller
	// can store the new credentials. Without it, refreshed tokens are used
	// for the current call only.
	OnRefresh RefreshFunc
	// Scopes requested on connect, default DefaultScopes.
	Scopes string
	// APIVersion is sent as LinkedIn-Version, default DefaultAPIVersion.
	APIVersion string
	// APIBaseURL and AuthBaseURL override the endpoints (tests only).
	APIBaseURL  string
	AuthBaseURL string
	// Now is the clock, default time.Now.
	Now func() time.Time
}

// Connector talks to the LinkedIn API. Safe for concurrent use.
type Connector struct {
	http       *publish.HTTP
	client     func(ctx context.Context) (ClientConfig, error)
	onRefresh  RefreshFunc
	scopes     string
	apiVersion string
	apiBase    string
	authBase   string
	now        func() time.Time

	refreshLocksMu sync.Mutex
	refreshLocks   map[string]*tokenLock

	rotatedMu sync.Mutex
	rotated   map[string]rotation
}

type tokenLock struct {
	ch   chan struct{}
	refs int
}

type rotation struct {
	creds Credentials
	at    time.Time
}

var (
	_ publish.Connector        = (*Connector)(nil)
	_ publish.ConnectionTester = (*Connector)(nil)
	_ publish.OAuthConnector   = (*Connector)(nil)
	_ publish.Renderer         = (*Connector)(nil)
)

// New returns a LinkedIn connector.
func New(o Options) *Connector {
	if o.HTTP == nil {
		o.HTTP = publish.DefaultHTTP()
	}
	if o.Client == nil {
		cfg := ClientConfig{ClientID: o.ClientID, ClientSecret: o.ClientSecret}
		o.Client = func(context.Context) (ClientConfig, error) { return cfg, nil }
	}
	if o.Scopes == "" {
		o.Scopes = DefaultScopes
	}
	if o.APIVersion == "" {
		o.APIVersion = DefaultAPIVersion
	}
	if o.APIBaseURL == "" {
		o.APIBaseURL = DefaultAPIBaseURL
	}
	if o.AuthBaseURL == "" {
		o.AuthBaseURL = DefaultAuthBaseURL
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	return &Connector{
		http:         o.HTTP,
		client:       o.Client,
		onRefresh:    o.OnRefresh,
		scopes:       o.Scopes,
		apiVersion:   o.APIVersion,
		apiBase:      strings.TrimRight(o.APIBaseURL, "/"),
		authBase:     strings.TrimRight(o.AuthBaseURL, "/"),
		now:          o.Now,
		refreshLocks: map[string]*tokenLock{},
		rotated:      map[string]rotation{},
	}
}

func (c *Connector) Platform() string { return domain.PlatformLinkedIn }

func (c *Connector) Capabilities() publish.Capabilities {
	return publish.Capabilities{
		DisplayName: "LinkedIn",
		MaxLength:   MaxLength,
		Media:       true,
		MaxMedia:    1,
		Metrics:     true,
		OAuth:       true,
		Auth:        publish.AuthOAuth,
	}
}

// Render returns the commentary text. Without media, the link is attached as
// article content, so it is only part of the text where LinkPlaceholder puts it.
func (c *Connector) Render(pc publish.PostContent) string {
	if len(pc.Media) == 0 && !strings.Contains(pc.Text, publish.LinkPlaceholder) {
		pc.LinkURL = ""
	}
	return pc.Render()
}

func (c *Connector) Validate(pc publish.PostContent) []publish.Issue {
	issues := publish.ValidateLength(EscapeCommentary(c.Render(pc)), c.Capabilities())
	if l := strings.TrimSpace(pc.LinkURL); l != "" && !publish.ValidLink(l, false) {
		issues = append(issues, publish.Issue{Code: publish.IssueLink, Message: "Der Link ist keine gültige http(s)-Adresse."})
	}
	issues = append(issues, publish.ValidateMedia(pc.Media, publish.MediaCapabilities{
		MaxItems: 1,
		Kinds:    []string{"image"},
	})...)
	return issues
}

var (
	orgIDRe      = regexp.MustCompile(`^[0-9]{1,20}$`)
	orgURLRe     = regexp.MustCompile(`linkedin\.com/company/([0-9]{1,20})(?:[/?#]|$)`)
	postURNRe    = regexp.MustCompile(`urn:li:(?:share|ugcPost):[0-9]+`)
	shareURNRe   = regexp.MustCompile(`^urn:li:share:[0-9]+$`)
	ugcPostURNRe = regexp.MustCompile(`^urn:li:ugcPost:[0-9]+$`)
	imageURNRe   = regexp.MustCompile(`^urn:li:(?:image|digitalmediaAsset):[A-Za-z0-9._-]+$`)
)

// NormalizeOrganizationID accepts "123", "urn:li:organization:123" or
// "https://www.linkedin.com/company/123/" and returns "123".
func NormalizeOrganizationID(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	raw = strings.TrimPrefix(raw, "urn:li:organization:")
	if m := orgURLRe.FindStringSubmatch(raw); m != nil {
		raw = m[1]
	}
	if !orgIDRe.MatchString(raw) {
		return "", publish.Permanent(publish.CodeInvalidAccount,
			"Die LinkedIn-Organisations-ID ist ungültig (erwartet wird die numerische ID).", nil)
	}
	return raw, nil
}

// OrganizationURN returns "urn:li:organization:<id>".
func OrganizationURN(id string) string { return "urn:li:organization:" + id }

// PostURL returns the public URL of a post URN.
func PostURL(urn string) string { return "https://www.linkedin.com/feed/update/" + urn + "/" }

// session holds the decoded account state of one call.
type session struct {
	acc       publish.Account
	settings  Settings
	orgID     string
	creds     Credentials
	refreshed bool
}

func (c *Connector) session(ctx context.Context, acc publish.Account) (*session, error) {
	var st Settings
	var creds Credentials
	if err := acc.DecodeSettings(&st); err != nil {
		return nil, err
	}
	if err := acc.DecodeCredentials(&creds); err != nil {
		return nil, err
	}
	orgID, err := NormalizeOrganizationID(st.OrganizationID)
	if err != nil {
		return nil, err
	}
	s := &session{acc: acc, settings: st, orgID: orgID, creds: creds}
	expired := creds.ExpiresAt != nil && !c.now().Add(refreshLeeway).Before(*creds.ExpiresAt)
	if creds.AccessToken == "" || expired {
		if !c.canRefresh(creds) {
			return nil, publish.Permanent(publish.CodeAuth,
				"Das LinkedIn-Zugriffstoken ist abgelaufen. Verbinde das Konto neu.", nil)
		}
		if err := c.refreshSession(ctx, s); err != nil {
			return nil, err
		}
	}
	return s, nil
}

func (c *Connector) canRefresh(creds Credentials) bool {
	if creds.RefreshToken == "" {
		return false
	}
	return creds.RefreshTokenExpiresAt == nil || c.now().Before(*creds.RefreshTokenExpiresAt)
}

func (c *Connector) refreshSession(ctx context.Context, s *session) error {
	return c.refreshSessionExcluding(ctx, s, "")
}

func (c *Connector) refreshSessionExcluding(ctx context.Context, s *session, staleAccess string) error {
	creds, err := c.refreshToken(ctx, s.creds, staleAccess)
	if err != nil {
		return err
	}
	s.creds = creds
	s.refreshed = true
	if c.onRefresh != nil {
		res := publish.OAuthResult{Credentials: publish.MustJSON(creds), Settings: s.acc.Settings,
			DisplayName: s.acc.DisplayName, ExpiresAt: creds.ExpiresAt}
		// Persist rotated/renewed credentials even if the caller's context
		// is canceled immediately after the token response.
		rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		_ = c.onRefresh(rctx, s.acc, res)
	}
	return nil
}

// do sends a REST request to the API. A 401 triggers one token refresh
// and a retry when a refresh token is available.
func (c *Connector) do(ctx context.Context, s *session, method, pathAndQuery string, body any, out any, extra http.Header) (*publish.Response, error) {
	var payload []byte
	if body != nil {
		var err error
		payload, err = json.Marshal(body)
		if err != nil {
			return nil, publish.Permanent(publish.CodeInvalidContent, "Anfrageinhalt konnte nicht codiert werden.", nil)
		}
	}
	var prevAccess string
	for attempt := 0; ; attempt++ {
		var rd io.Reader
		if payload != nil {
			rd = bytes.NewReader(payload)
		}
		req, err := http.NewRequestWithContext(ctx, method, c.apiBase+pathAndQuery, rd)
		if err != nil {
			return nil, publish.Permanent(publish.CodeInvalidAccount, "Anfrage konnte nicht erstellt werden.", nil)
		}
		for k, v := range extra.Clone() {
			req.Header[http.CanonicalHeaderKey(k)] = v
		}
		req.Header.Set("Authorization", "Bearer "+s.creds.AccessToken)
		req.Header.Set("LinkedIn-Version", c.apiVersion)
		req.Header.Set("X-Restli-Protocol-Version", "2.0.0")
		if payload != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := c.http.Do(req, out, s.creds.AccessToken, s.creds.RefreshToken, prevAccess)
		var pe *publish.Error
		if err != nil && attempt == 0 && !s.refreshed && asError(err, &pe) &&
			pe.Status == http.StatusUnauthorized && c.canRefresh(s.creds) {
			prevAccess = s.creds.AccessToken
			if rerr := c.refreshSessionExcluding(ctx, s, prevAccess); rerr != nil {
				return nil, rerr
			}
			continue
		}
		return resp, err
	}
}

func asError(err error, target **publish.Error) bool { return errors.As(err, target) }

type postBody struct {
	Author                    string       `json:"author"`
	Commentary                string       `json:"commentary"`
	Visibility                string       `json:"visibility"`
	Distribution              distribution `json:"distribution"`
	Content                   *postContent `json:"content,omitempty"`
	LifecycleState            string       `json:"lifecycleState"`
	IsReshareDisabledByAuthor bool         `json:"isReshareDisabledByAuthor"`
}

type distribution struct {
	FeedDistribution               string   `json:"feedDistribution"`
	TargetEntities                 []string `json:"targetEntities"`
	ThirdPartyDistributionChannels []string `json:"thirdPartyDistributionChannels"`
}

type postContent struct {
	Article *article    `json:"article,omitempty"`
	Media   *mediaEntry `json:"media,omitempty"`
}

type mediaEntry struct {
	ID      string `json:"id"`
	AltText string `json:"altText,omitempty"`
}

type article struct {
	Source string `json:"source"`
	Title  string `json:"title"`
}

// validUploadURL ensures we only send the Bearer token and image bytes to
// LinkedIn upload/CDN hosts over HTTPS, or to the configured API base host
// (allowing loopback http in tests).
func (c *Connector) validUploadURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil {
		return false
	}
	scheme := strings.ToLower(u.Scheme)
	host := strings.ToLower(u.Hostname())
	if base, berr := url.Parse(c.apiBase); berr == nil {
		baseScheme := strings.ToLower(base.Scheme)
		baseHost := strings.ToLower(base.Hostname())
		if baseHost != "" && host == baseHost {
			return scheme == "https" || (baseScheme == "http" && scheme == "http")
		}
	}
	if scheme != "https" {
		return false
	}
	return host == "linkedin.com" || strings.HasSuffix(host, ".linkedin.com") ||
		host == "licdn.com" || strings.HasSuffix(host, ".licdn.com")
}

// uploadImage uses LinkedIn's official Images API (initializeUpload + PUT).
func (c *Connector) uploadImage(ctx context.Context, s *session, m publish.MediaAttachment) (string, error) {
	if m.Kind != "image" {
		return "", publish.Permanent(publish.CodeInvalidContent,
			fmt.Sprintf("LinkedIn unterstützt aktuell nur Bildanhänge per API (erhalten: %s).", m.Kind), nil)
	}
	ct := m.ContentType()
	mimeBase := strings.ToLower(strings.TrimSpace(strings.Split(ct, ";")[0]))
	if !strings.HasPrefix(mimeBase, "image/") {
		return "", publish.Permanent(publish.CodeInvalidContent,
			"LinkedIn unterstützt für Bildanhänge nur image/*-MIME-Typen.", nil)
	}
	data, err := m.Bytes()
	if err != nil {
		var pe *publish.Error
		if asError(err, &pe) && pe.Err != nil {
			// Drop underlying os.PathError so local filesystem paths do not leak.
			return "", publish.Permanent(pe.Code, pe.Message, nil)
		}
		return "", err
	}
	if len(data) == 0 {
		return "", publish.Permanent(publish.CodeInvalidContent, "Der Medienanhang enthält keine Daten.", nil)
	}
	initReq := map[string]any{
		"initializeUploadRequest": map[string]string{
			"owner": OrganizationURN(s.orgID),
		},
	}
	var initResp struct {
		Value struct {
			UploadURL string `json:"uploadUrl"`
			Image     string `json:"image"`
		} `json:"value"`
	}
	if _, err := c.do(ctx, s, http.MethodPost, "/rest/images?action=initializeUpload", initReq, &initResp, nil); err != nil {
		return "", err
	}
	uploadURL := strings.TrimSpace(initResp.Value.UploadURL)
	imageURN := strings.TrimSpace(initResp.Value.Image)
	if uploadURL == "" || imageURN == "" {
		return "", publish.Permanent(publish.CodeInvalidResponse, "LinkedIn hat keine Upload-URL oder Bild-ID zurückgegeben.", nil)
	}
	if !imageURNRe.MatchString(imageURN) {
		return "", publish.Permanent(publish.CodeInvalidResponse, "LinkedIn hat eine ungültige Bild-ID zurückgegeben.", nil)
	}
	if !c.validUploadURL(uploadURL) {
		return "", publish.Permanent(publish.CodeInvalidResponse, "LinkedIn-Upload-URL ist ungültig.", nil)
	}
	putReq, err := http.NewRequestWithContext(ctx, http.MethodPut, uploadURL, bytes.NewReader(data))
	if err != nil {
		return "", publish.Permanent(publish.CodeInvalidResponse, "LinkedIn-Upload-URL ist ungültig.", nil)
	}
	putReq.Header.Set("Authorization", "Bearer "+s.creds.AccessToken)
	putReq.Header.Set("Content-Type", ct)
	if _, err := c.http.Do(putReq, nil, s.creds.AccessToken, s.creds.RefreshToken, uploadURL); err != nil {
		return "", err
	}
	return imageURN, nil
}

func (c *Connector) visibility(st Settings) string {
	if v := strings.ToUpper(strings.TrimSpace(st.Visibility)); v == "LOGGED_IN" || v == "CONNECTIONS" {
		return v
	}
	return "PUBLIC"
}

// Publish creates an organization post. The rendered text becomes the
// commentary (escaped as LinkedIn "little text"); LinkURL is attached as
// article content. LinkedIn has no idempotency key: when a retry (see
// publish.Attempt) is rejected as a duplicate (HTTP 422 naming the original
// post), that post is returned if it was created since the first attempt. A
// first attempt cannot have posted anything, so its duplicate rejection is
// returned as is; otherwise an earlier repetition of a recurring draft would
// be taken for this post.
func (c *Connector) Publish(ctx context.Context, acc publish.Account, pc publish.PostContent, _ string) (publish.PublishResult, error) {
	text := c.Render(pc)
	escaped := EscapeCommentary(text)
	if issues := publish.ValidateLength(escaped, c.Capabilities()); len(issues) > 0 {
		return publish.PublishResult{}, publish.Permanent(publish.CodeInvalidContent, issues[0].Message, nil)
	}
	link := strings.TrimSpace(pc.LinkURL)
	if link != "" && !publish.ValidLink(link, false) {
		return publish.PublishResult{}, publish.Permanent(publish.CodeInvalidContent, "Der Link ist keine gültige http(s)-Adresse.", nil)
	}
	s, err := c.session(ctx, acc)
	if err != nil {
		return publish.PublishResult{}, err
	}
	body := postBody{
		Author:     OrganizationURN(s.orgID),
		Commentary: escaped,
		Visibility: c.visibility(s.settings),
		Distribution: distribution{
			FeedDistribution:               "MAIN_FEED",
			TargetEntities:                 []string{},
			ThirdPartyDistributionChannels: []string{},
		},
		LifecycleState: "PUBLISHED",
	}
	if link != "" && len(pc.Media) == 0 {
		body.Content = &postContent{Article: &article{Source: link, Title: articleTitle(pc.Text, link)}}
	}
	if len(pc.Media) > 0 {
		if issues := publish.ValidateMedia(pc.Media, publish.MediaCapabilities{
			MaxItems: 1,
			Kinds:    []string{"image"},
		}); len(issues) > 0 {
			return publish.PublishResult{}, publish.Permanent(publish.CodeInvalidContent, issues[0].Message, nil)
		}
		imgURN, uerr := c.uploadImage(ctx, s, pc.Media[0])
		if uerr != nil {
			return publish.PublishResult{}, uerr
		}
		body.Content = &postContent{Media: &mediaEntry{ID: imgURN, AltText: strings.TrimSpace(pc.Media[0].AltText)}}
	}
	guard, err := publish.BeginAttemptGuard(ctx, c.now,
		"Der vorherige Sendeversuch an LinkedIn hat möglicherweise bereits funktioniert. Prüfe die Seite vor einem erneuten Senden.")
	if err != nil {
		return publish.PublishResult{}, err
	}
	resp, err := c.do(guard.TraceContext(ctx), s, http.MethodPost, "/rest/posts", body, nil, nil)
	guard.Finish(ctx, err)
	if err != nil {
		var pe *publish.Error
		if asError(err, &pe) && pe.Status == http.StatusUnprocessableEntity &&
			strings.Contains(strings.ToLower(pe.Message), "duplicate") {
			if at, ok := publish.AttemptFrom(ctx); ok && at.Number > 1 {
				if urn := postURNRe.FindString(pe.Message); urn != "" && c.createdSince(ctx, s, urn, at.FirstAttemptAt) {
					return publish.PublishResult{ExternalID: urn, URL: PostURL(urn)}, nil
				}
			}
		}
		return publish.PublishResult{}, err
	}
	urn := strings.TrimSpace(resp.Header.Get("X-Restli-Id"))
	if urn == "" {
		urn = strings.TrimSpace(resp.Header.Get("X-LinkedIn-Id"))
	}
	if urn == "" {
		var b struct {
			ID string `json:"id"`
		}
		_ = json.Unmarshal(resp.Body, &b)
		urn = strings.TrimSpace(b.ID)
	}
	if urn == "" {
		return publish.PublishResult{}, publish.Permanent(publish.CodeInvalidResponse, "LinkedIn hat keine Beitrags-ID zurückgegeben.", nil)
	}
	if !shareURNRe.MatchString(urn) && !ugcPostURNRe.MatchString(urn) {
		return publish.PublishResult{}, publish.Permanent(publish.CodeInvalidResponse, "LinkedIn hat eine ungültige Beitrags-ID zurückgegeben.", nil)
	}
	return publish.PublishResult{ExternalID: urn, URL: PostURL(urn)}, nil
}

// createdSince reports whether the post urn was created since firstAttempt
// (minus publish.FirstAttemptSkew). With a zero firstAttempt it reports true;
// when the post's createdAt cannot be read it fails closed (returns false).
func (c *Connector) createdSince(ctx context.Context, s *session, urn string, firstAttempt time.Time) bool {
	if firstAttempt.IsZero() {
		return true
	}
	var p struct {
		CreatedAt int64 `json:"createdAt"`
	}
	if _, err := c.do(ctx, s, http.MethodGet, "/rest/posts/"+url.QueryEscape(urn), nil, &p, nil); err != nil || p.CreatedAt <= 0 {
		return false
	}
	return !time.UnixMilli(p.CreatedAt).Before(firstAttempt.Add(-publish.FirstAttemptSkew))
}

// articleTitle derives a title for the article card from the first line of
// the text, falling back to the link host.
func articleTitle(text, link string) string {
	line := strings.TrimSpace(strings.ReplaceAll(text, publish.LinkPlaceholder, ""))
	if i := strings.IndexByte(line, '\n'); i >= 0 {
		line = line[:i]
	}
	line = strings.Join(strings.Fields(line), " ")
	if line == "" {
		if u, err := url.Parse(link); err == nil {
			line = u.Hostname()
		}
	}
	r := []rune(line)
	if len(r) > MaxTitleLength {
		line = strings.TrimSpace(string(r[:MaxTitleLength-1])) + "…"
	}
	return line
}

type shareStatistics struct {
	ImpressionCount        *int64 `json:"impressionCount"`
	UniqueImpressionsCount *int64 `json:"uniqueImpressionsCount"`
	LikeCount              *int64 `json:"likeCount"`
	ShareCount             *int64 `json:"shareCount"`
	CommentCount           *int64 `json:"commentCount"`
	ClickCount             *int64 `json:"clickCount"`
}

// FetchMetrics reads organizationalEntityShareStatistics of a post:
// impressions, unique impressions (Reach), likes, shares, comments and
// clicks. It returns (nil, nil) when LinkedIn denies statistics access
// (HTTP 403, e.g. missing r_organization_social or insufficient role).
func (c *Connector) FetchMetrics(ctx context.Context, acc publish.Account, externalID string) (*publish.Metrics, error) {
	var param string
	switch {
	case shareURNRe.MatchString(externalID):
		param = "shares"
	case ugcPostURNRe.MatchString(externalID):
		param = "ugcPosts"
	default:
		return nil, publish.Permanent(publish.CodeNotFound, "Ungültige LinkedIn-Beitrags-ID.", nil)
	}
	s, err := c.session(ctx, acc)
	if err != nil {
		return nil, err
	}
	q := "q=organizationalEntity&organizationalEntity=" + url.QueryEscape(OrganizationURN(s.orgID)) +
		"&" + param + "=List(" + url.QueryEscape(externalID) + ")"
	var resp struct {
		Elements []struct {
			TotalShareStatistics shareStatistics `json:"totalShareStatistics"`
		} `json:"elements"`
	}
	_, err = c.do(ctx, s, http.MethodGet, "/rest/organizationalEntityShareStatistics?"+q, nil, &resp, nil)
	if err != nil {
		var pe *publish.Error
		if asError(err, &pe) && pe.Status == http.StatusForbidden {
			return nil, nil
		}
		return nil, err
	}
	m := &publish.Metrics{Raw: json.RawMessage(`{}`)}
	if len(resp.Elements) > 0 {
		st := resp.Elements[0].TotalShareStatistics
		m.Impressions, m.Reach, m.Likes = st.ImpressionCount, st.UniqueImpressionsCount, st.LikeCount
		m.Shares, m.Comments, m.Clicks = st.ShareCount, st.CommentCount, st.ClickCount
		m.Raw = publish.MustJSON(st)
	}
	return m, nil
}

// TestConnection checks the token by reading the organization's latest
// post: "Verbunden mit LinkedIn-Organisation <name>".
func (c *Connector) TestConnection(ctx context.Context, acc publish.Account) (string, error) {
	s, err := c.session(ctx, acc)
	if err != nil {
		return "", err
	}
	q := "author=" + url.QueryEscape(OrganizationURN(s.orgID)) + "&q=author&count=1"
	hdr := http.Header{"X-Restli-Method": {"FINDER"}}
	if _, err := c.do(ctx, s, http.MethodGet, "/rest/posts?"+q, nil, nil, hdr); err != nil {
		return "", err
	}
	name := s.settings.OrganizationName
	if name == "" {
		name = s.orgID
	}
	return fmt.Sprintf("Verbunden mit LinkedIn-Organisation %s", name), nil
}
