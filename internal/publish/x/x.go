// Package x implements the X (formerly Twitter) connector: posting through
// the X API v2 (POST /2/tweets), reading public_metrics and connecting
// accounts through the OAuth 2.0 authorization code flow with PKCE and
// rotating refresh tokens.
//
// Only official APIs are used. X has no idempotency key; a retried post that
// X rejects as duplicate content is resolved to the original post when the
// user's recent posts can be read.
package x

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"log/slog"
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
	// MaxLength is the maximum weighted length of a post.
	MaxLength = 280
	// LinkLength is the weighted length of every URL (t.co wrapping).
	LinkLength = 23
	// DefaultAPIBaseURL is the API base (also hosts the token endpoint).
	DefaultAPIBaseURL = "https://api.x.com"
	// DefaultAuthBaseURL hosts the browser authorization page.
	DefaultAuthBaseURL = "https://x.com"
	// DefaultScopes are requested when connecting an account.
	DefaultScopes = "tweet.read tweet.write users.read offline.access"
	// refreshLeeway refreshes access tokens shortly before they expire
	// (X access tokens live two hours).
	refreshLeeway = 5 * time.Minute
	// rotatedTTL is how long a refresh result is remembered so that
	// concurrent calls holding the same (now consumed) refresh token reuse
	// it instead of failing.
	rotatedTTL = 2 * time.Hour
	// maxRotatedEntries caps the in-memory rotation cache size.
	maxRotatedEntries = 1000
	// maxExpiresInSeconds caps server-supplied token lifetimes to prevent
	// time.Duration overflow on bogus values (10 years).
	maxExpiresInSeconds int64 = 10 * 365 * 24 * 3600
)

// Settings are the non-secret settings of an X account, filled after
// connecting.
type Settings struct {
	UserID   string `json:"userId,omitempty"`
	Username string `json:"username,omitempty"`
	Name     string `json:"name,omitempty"`
}

// Credentials is the decrypted credential blob of an X account.
type Credentials struct {
	AccessToken  string     `json:"accessToken"`
	ExpiresAt    *time.Time `json:"expiresAt,omitempty"`
	RefreshToken string     `json:"refreshToken,omitempty"`
	Scope        string     `json:"scope,omitempty"`
}

// ClientConfig is the OAuth 2.0 client of the app registered in the X
// developer portal. ClientSecret is empty for public clients; confidential
// clients authenticate at the token endpoint with HTTP Basic auth.
type ClientConfig struct {
	ClientID     string
	ClientSecret string
}

// RefreshFunc persists credentials renewed during Publish, FetchMetrics or
// TestConnection. res.Credentials replaces the account's stored credentials.
// X rotates refresh tokens, so the new credentials must be stored: the old
// refresh token is no longer valid.
type RefreshFunc func(ctx context.Context, acc publish.Account, res publish.OAuthResult) error

// Options configure the connector.
type Options struct {
	// HTTP is the shared client. nil selects a client whose transport is
	// wrapped in RateLimitTransport, so that HTTP 429 responses carry the
	// reset time from X's rate-limit headers. With a client passed here,
	// a 429 without Retry-After waits DefaultRateLimitWait.
	HTTP *publish.HTTP
	// Client returns the OAuth client configured in the UI. It is called
	// for every OAuth operation so that changes take effect immediately.
	// When nil, ClientID and ClientSecret are used.
	Client       func(ctx context.Context) (ClientConfig, error)
	ClientID     string
	ClientSecret string
	// OnRefresh is called after an access token was refreshed so the
	// caller can store the new credentials.
	OnRefresh RefreshFunc
	// Reload returns the account as currently stored. When X rejects a
	// refresh token, the stored credentials are read again: another process
	// may already have rotated the token and saved the new one.
	Reload func(ctx context.Context, acc publish.Account) (publish.Account, error)
	// Scopes requested on connect, default DefaultScopes.
	Scopes string
	// APIBaseURL and AuthBaseURL override the endpoints (tests only).
	APIBaseURL  string
	AuthBaseURL string
	// Now is the clock, default time.Now.
	Now func() time.Time
}

// Connector talks to the X API v2. Safe for concurrent use.
type Connector struct {
	http      *publish.HTTP
	client    func(ctx context.Context) (ClientConfig, error)
	onRefresh RefreshFunc
	reload    func(ctx context.Context, acc publish.Account) (publish.Account, error)
	scopes    string
	apiBase   string
	authBase  string
	now       func() time.Time

	refreshLocksMu sync.Mutex
	refreshLocks   map[string]*tokenLock

	rotatedMu sync.Mutex
	rotated   map[string]rotation // keyed by the consumed refresh token
}

type tokenLock struct {
	mu   chan struct{}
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
)

// New returns an X connector.
func New(o Options) *Connector {
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.HTTP == nil {
		o.HTTP = publish.NewHTTP(publish.HTTPOptions{
			Now:       o.Now,
			Transport: &RateLimitTransport{Base: defaultTransport(), Now: o.Now},
		})
	}
	if o.Client == nil {
		cfg := ClientConfig{ClientID: o.ClientID, ClientSecret: o.ClientSecret}
		o.Client = func(context.Context) (ClientConfig, error) { return cfg, nil }
	}
	if o.Scopes == "" {
		o.Scopes = DefaultScopes
	}
	if o.APIBaseURL == "" {
		o.APIBaseURL = DefaultAPIBaseURL
	}
	if o.AuthBaseURL == "" {
		o.AuthBaseURL = DefaultAuthBaseURL
	}
	return &Connector{
		http:         o.HTTP,
		client:       o.Client,
		onRefresh:    o.OnRefresh,
		reload:       o.Reload,
		scopes:       o.Scopes,
		apiBase:      strings.TrimRight(o.APIBaseURL, "/"),
		authBase:     strings.TrimRight(o.AuthBaseURL, "/"),
		now:          o.Now,
		refreshLocks: map[string]*tokenLock{},
		rotated:      map[string]rotation{},
	}
}

func (c *Connector) Platform() string { return domain.PlatformX }

func (c *Connector) Capabilities() publish.Capabilities {
	return publish.Capabilities{
		DisplayName: "X",
		MaxLength:   MaxLength,
		LinkLength:  LinkLength,
		Media:       false, // media upload not implemented yet
		Metrics:     true,
		OAuth:       true,
		Auth:        publish.AuthOAuth,
	}
}

// Validate checks the weighted length (URLs count 23, CJK and emoji count
// twice), the link, and any attached media against X API v2 scope limits.
func (c *Connector) Validate(pc publish.PostContent) []publish.Issue {
	issues := validateLength(pc.Render())
	if l := strings.TrimSpace(pc.LinkURL); l != "" && !publish.ValidLink(l, false) {
		issues = append(issues, publish.Issue{Code: publish.IssueLink, Message: "Der Link ist keine gültige http(s)-Adresse."})
	}
	if len(pc.Media) > 0 {
		issues = append(issues, publish.Issue{
			Code:    publish.IssueMediaUnsupported,
			Message: "X unterstützt in diesem OAuth-2.0-Umfang derzeit keinen direkten Medien-Upload.",
		})
	}
	return issues
}

func validateLength(text string) []publish.Issue {
	var issues []publish.Issue
	if strings.TrimSpace(text) == "" {
		issues = append(issues, publish.Issue{Code: publish.IssueEmpty, Message: "Der Beitrag ist leer."})
	}
	if n := WeightedLength(text); n > MaxLength {
		issues = append(issues, publish.Issue{
			Code: publish.IssueTooLong,
			Message: fmt.Sprintf("Der Beitrag ist %d Zeichen lang, X erlaubt höchstens %d (Links zählen 23, CJK-Zeichen und Emoji doppelt). Kürze ihn um %d Zeichen.",
				n, MaxLength, n-MaxLength),
		})
	}
	return issues
}

var postIDRe = regexp.MustCompile(`^[0-9]{1,25}$`)

// PostURL returns the public URL of a post. username may be empty.
func PostURL(username, id string) string {
	if username == "" {
		return "https://x.com/i/web/status/" + id
	}
	return "https://x.com/" + url.PathEscape(username) + "/status/" + id
}

// session holds the decoded account state of one call.
type session struct {
	acc       publish.Account
	settings  Settings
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
	s := &session{acc: acc, settings: st, creds: creds}
	expired := creds.ExpiresAt != nil && !c.now().Add(refreshLeeway).Before(*creds.ExpiresAt)
	if creds.AccessToken == "" || expired {
		if creds.RefreshToken == "" {
			return nil, publish.Permanent(publish.CodeAuth, "Das X-Zugriffstoken ist abgelaufen. Verbinde das Konto neu.", nil)
		}
		if err := c.refreshSession(ctx, s); err != nil {
			return nil, err
		}
	}
	return s, nil
}

func (c *Connector) refreshSession(ctx context.Context, s *session) error {
	return c.refreshSessionExcluding(ctx, s, "")
}

func (c *Connector) refreshSessionExcluding(ctx context.Context, s *session, staleAccess string) error {
	creds, err := c.refreshAccountExcluding(ctx, s.acc, s.creds, staleAccess)
	if err != nil {
		return err
	}
	s.creds = creds
	s.refreshed = true
	if c.onRefresh != nil {
		res := publish.OAuthResult{Credentials: publish.MustJSON(creds), Settings: s.acc.Settings,
			DisplayName: s.acc.DisplayName, ExpiresAt: creds.ExpiresAt}
		// The current call can continue with the new token even if saving
		// fails; the in-memory rotation cache bridges until the next save.
		rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		if rerr := c.onRefresh(rctx, s.acc, res); rerr != nil {
			slog.Error("x oauth refresh persist failed", "account_id", s.acc.ID, "err", rerr)
		}
	}
	return nil
}

// refreshAccount refreshes creds of acc. When X rejects the refresh token
// and the stored credentials carry a different one, another process has
// rotated it meanwhile: its stored tokens are used (refreshed if needed)
// instead of failing.
func (c *Connector) refreshAccount(ctx context.Context, acc publish.Account, creds Credentials) (Credentials, error) {
	return c.refreshAccountExcluding(ctx, acc, creds, "")
}

func (c *Connector) refreshAccountExcluding(ctx context.Context, acc publish.Account, creds Credentials, staleAccess string) (Credentials, error) {
	nc, err := c.refreshToken(ctx, creds, staleAccess)
	if err == nil || c.reload == nil || publish.ErrorCode(err) != publish.CodeAuth {
		return nc, err
	}
	stored, rerr := c.reload(ctx, acc)
	if rerr != nil {
		return Credentials{}, err
	}
	var sc Credentials
	if stored.DecodeCredentials(&sc) != nil || sc.RefreshToken == "" || sc.RefreshToken == creds.RefreshToken {
		return Credentials{}, err
	}
	if sc.AccessToken != "" && sc.AccessToken != staleAccess && (sc.ExpiresAt == nil || c.now().Add(refreshLeeway).Before(*sc.ExpiresAt)) {
		c.storeRotated(creds.RefreshToken, sc, c.now())
		return sc, nil
	}
	nc, rerr = c.refreshToken(ctx, sc, staleAccess)
	if rerr == nil && nc.AccessToken != "" {
		c.storeRotated(creds.RefreshToken, nc, c.now())
	}
	return nc, rerr
}

// do sends an API request. A 401 triggers one token refresh and a retry
// when a refresh token is available.
func (c *Connector) do(ctx context.Context, s *session, method, pathAndQuery string, body any, out any) (*publish.Response, error) {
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
		req.Header.Set("Authorization", "Bearer "+s.creds.AccessToken)
		if payload != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := c.http.Do(req, out, s.creds.AccessToken, s.creds.RefreshToken, prevAccess)
		var pe *publish.Error
		if err != nil && !errors.As(err, &pe) {
			pe = nil
		}
		if pe != nil && attempt == 0 && !s.refreshed &&
			pe.Status == http.StatusUnauthorized && s.creds.RefreshToken != "" {
			prevAccess = s.creds.AccessToken
			if rerr := c.refreshSessionExcluding(ctx, s, prevAccess); rerr != nil {
				return nil, rerr
			}
			continue
		}
		if pe != nil && pe.Code == publish.CodeRateLimit && pe.RetryAfter == 0 {
			pe.RetryAfter = DefaultRateLimitWait
			pe.RetryAt = c.now().Add(pe.RetryAfter)
		}
		return resp, err
	}
}

// apiProblem is one entry of the "errors" array X returns with HTTP 200
// for partial failures (e.g. a deleted post).
type apiProblem struct {
	Type   string `json:"type"`
	Title  string `json:"title"`
	Detail string `json:"detail"`
}

func (p apiProblem) notFound() bool {
	return strings.HasSuffix(p.Type, "/resource-not-found") || strings.EqualFold(p.Title, "Not Found Error")
}

type tweet struct {
	ID            string          `json:"id"`
	Text          string          `json:"text"`
	CreatedAt     time.Time       `json:"created_at"`
	PublicMetrics json.RawMessage `json:"public_metrics,omitempty"`
	Entities      *struct {
		URLs []struct {
			URL         string `json:"url"`
			ExpandedURL string `json:"expanded_url"`
		} `json:"urls"`
	} `json:"entities,omitempty"`
}

// Publish creates a post with the rendered text. X has no idempotency key:
// when a retry (see publish.Attempt) is rejected as duplicate content (HTTP
// 403), the original post is looked up among the user's recent posts created
// since the first attempt and returned. A first attempt cannot have posted
// anything, so its duplicate rejection is returned as is; otherwise an
// earlier repetition of a recurring draft would be taken for this post.
func (c *Connector) Publish(ctx context.Context, acc publish.Account, pc publish.PostContent, _ string) (publish.PublishResult, error) {
	text := pc.Render()
	if issues := validateLength(text); len(issues) > 0 {
		return publish.PublishResult{}, publish.Permanent(publish.CodeInvalidContent, issues[0].Message, nil)
	}
	if l := strings.TrimSpace(pc.LinkURL); l != "" && !publish.ValidLink(l, false) {
		return publish.PublishResult{}, publish.Permanent(publish.CodeInvalidContent, "Der Link ist keine gültige http(s)-Adresse.", nil)
	}
	if len(pc.Media) > 0 {
		return publish.PublishResult{}, publish.Permanent(publish.CodeInvalidContent,
			"X unterstützt in diesem OAuth-2.0-Umfang derzeit keinen direkten Medien-Upload (nur Textbeiträge).", nil)
	}
	s, err := c.session(ctx, acc)
	if err != nil {
		return publish.PublishResult{}, err
	}
	guard, err := publish.BeginAttemptGuard(ctx, c.now,
		"Der vorherige Sendeversuch an X hat möglicherweise bereits funktioniert. Prüfe das Konto vor einem erneuten Senden.")
	if err != nil {
		return publish.PublishResult{}, err
	}
	var resp struct {
		Data tweet `json:"data"`
	}
	_, err = c.do(guard.TraceContext(ctx), s, http.MethodPost, "/2/tweets", map[string]string{"text": text}, &resp)
	guard.Finish(ctx, err)
	if err != nil {
		var pe *publish.Error
		if errors.As(err, &pe) && pe.Status == http.StatusForbidden && strings.Contains(strings.ToLower(pe.Message), "duplicate") {
			if at, ok := publish.AttemptFrom(ctx); !ok || at.Number > 1 {
				if id := c.findDuplicate(ctx, s, text, at.FirstAttemptAt); id != "" {
					return publish.PublishResult{ExternalID: id, URL: PostURL(s.settings.Username, id)}, nil
				}
			}
			// Duplicate content is a content problem, not an auth problem.
			return publish.PublishResult{}, &publish.Error{Kind: publish.KindPermanent, Code: publish.CodeRejected, Status: pe.Status,
				Message: "X hat den Beitrag als Duplikat abgelehnt (identischer Text wurde bereits gepostet).", Err: pe}
		}
		return publish.PublishResult{}, err
	}
	if !postIDRe.MatchString(resp.Data.ID) {
		if resp.Data.ID == "" {
			return publish.PublishResult{}, publish.Permanent(publish.CodeInvalidResponse, "X hat keine Beitrags-ID zurückgegeben.", nil)
		}
		return publish.PublishResult{}, publish.Permanent(publish.CodeInvalidResponse, "X hat eine ungültige Beitrags-ID zurückgegeben.", nil)
	}
	return publish.PublishResult{ExternalID: resp.Data.ID, URL: PostURL(s.settings.Username, resp.Data.ID)}, nil
}

// findDuplicate searches the user's recent posts for one whose text, with
// t.co links expanded, equals text. Unless firstAttempt is zero, only posts
// created since then (minus publish.FirstAttemptSkew) count. Any failure yields "".
func (c *Connector) findDuplicate(ctx context.Context, s *session, text string, firstAttempt time.Time) string {
	if !postIDRe.MatchString(s.settings.UserID) {
		return ""
	}
	var resp struct {
		Data []tweet `json:"data"`
	}
	path := "/2/users/" + s.settings.UserID + "/tweets?max_results=20&exclude=retweets,replies&tweet.fields=entities,created_at"
	if _, err := c.do(ctx, s, http.MethodGet, path, nil, &resp); err != nil {
		return ""
	}
	want := publish.NormalizeText(text)
	for _, t := range resp.Data {
		if !firstAttempt.IsZero() && (t.CreatedAt.IsZero() || t.CreatedAt.Before(firstAttempt.Add(-publish.FirstAttemptSkew))) {
			continue
		}
		got := html.UnescapeString(t.Text)
		if t.Entities != nil {
			for _, u := range t.Entities.URLs {
				if u.URL != "" && u.ExpandedURL != "" {
					got = strings.Replace(got, u.URL, u.ExpandedURL, 1)
				}
			}
		}
		if publish.NormalizeText(got) == want && postIDRe.MatchString(t.ID) {
			return t.ID
		}
	}
	return ""
}

type publicMetrics struct {
	RetweetCount    *int64 `json:"retweet_count"`
	ReplyCount      *int64 `json:"reply_count"`
	LikeCount       *int64 `json:"like_count"`
	QuoteCount      *int64 `json:"quote_count"`
	BookmarkCount   *int64 `json:"bookmark_count"`
	ImpressionCount *int64 `json:"impression_count"`
}

// FetchMetrics reads public_metrics of a post: likes, reposts plus quotes
// (Shares), replies (Comments) and impressions when provided. It returns
// (nil, nil) when the API access tier does not allow reading posts (HTTP 402
// or 403) or the response carries no metrics. A deleted post yields a
// permanent CodeNotFound error.
func (c *Connector) FetchMetrics(ctx context.Context, acc publish.Account, externalID string) (*publish.Metrics, error) {
	if !postIDRe.MatchString(externalID) {
		return nil, publish.Permanent(publish.CodeNotFound, "Ungültige X-Beitrags-ID.", nil)
	}
	s, err := c.session(ctx, acc)
	if err != nil {
		return nil, err
	}
	var resp struct {
		Data   *tweet       `json:"data"`
		Errors []apiProblem `json:"errors"`
	}
	if _, err := c.do(ctx, s, http.MethodGet, "/2/tweets/"+externalID+"?tweet.fields=public_metrics", nil, &resp); err != nil {
		var pe *publish.Error
		if errors.As(err, &pe) && (pe.Status == http.StatusForbidden || pe.Status == http.StatusPaymentRequired) {
			return nil, nil
		}
		return nil, err
	}
	if resp.Data == nil {
		for _, p := range resp.Errors {
			if p.notFound() {
				return nil, publish.Permanent(publish.CodeNotFound, "Der X-Beitrag wurde nicht gefunden, vielleicht wurde er gelöscht.", nil)
			}
		}
		return nil, nil
	}
	if len(resp.Data.PublicMetrics) == 0 || string(resp.Data.PublicMetrics) == "null" {
		return nil, nil
	}
	var pm publicMetrics
	if err := json.Unmarshal(resp.Data.PublicMetrics, &pm); err != nil {
		return nil, publish.Permanent(publish.CodeInvalidResponse, "X hat ungültige Metriken geliefert.", nil)
	}
	m := &publish.Metrics{Impressions: pm.ImpressionCount, Likes: pm.LikeCount, Comments: pm.ReplyCount, Raw: resp.Data.PublicMetrics}
	if pm.RetweetCount != nil || pm.QuoteCount != nil {
		var n int64
		if pm.RetweetCount != nil {
			n += *pm.RetweetCount
		}
		if pm.QuoteCount != nil {
			n += *pm.QuoteCount
		}
		m.Shares = &n
	}
	return m, nil
}

// User is the authenticated user from GET /2/users/me.
type User struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Username string `json:"username"`
}

func (c *Connector) me(ctx context.Context, s *session) (User, error) {
	var resp struct {
		Data User `json:"data"`
	}
	if _, err := c.do(ctx, s, http.MethodGet, "/2/users/me", nil, &resp); err != nil {
		return User{}, err
	}
	if resp.Data.ID == "" || resp.Data.Username == "" {
		return User{}, publish.Permanent(publish.CodeInvalidResponse, "X hat keinen Benutzer zurückgegeben.", nil)
	}
	return resp.Data, nil
}

// TestConnection verifies the token: "Verbunden als @username".
func (c *Connector) TestConnection(ctx context.Context, acc publish.Account) (string, error) {
	s, err := c.session(ctx, acc)
	if err != nil {
		return "", err
	}
	u, err := c.me(ctx, s)
	if err != nil {
		return "", err
	}
	return "Verbunden als @" + u.Username, nil
}
