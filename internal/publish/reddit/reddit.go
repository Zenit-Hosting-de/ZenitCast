// Package reddit implements the Reddit connector: link and self posts to a
// configured subreddit through the official OAuth API (POST /api/submit),
// metrics from /api/info (score, comments, upvote ratio) and account
// connection through the OAuth 2.0 web app flow with permanent refresh
// tokens.
//
// Reddit requires a unique, descriptive User-Agent for every API client
// ("<platform>:<app id>:<version> (by /u/<username>)"); it is taken from the
// account settings. Rate-limit headers (X-Ratelimit-Remaining/-Reset) are
// tracked per account: an exhausted window yields transient rate-limit
// errors with RetryAfter until it resets.
package reddit

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
)

// Limits and defaults.
const (
	// MaxTitleLength is Reddit's limit for post titles.
	MaxTitleLength = 300
	// MaxBodyLength is Reddit's limit for self post text.
	MaxBodyLength = 40000
	// MaxUserAgentLength is the maximum accepted User-Agent header length.
	MaxUserAgentLength = 256
	// MaxFlairIDLength is the maximum accepted flair template ID length.
	MaxFlairIDLength = 64
	// MaxFlairTextLength is Reddit's maximum post flair text length (runes).
	MaxFlairTextLength = 64
	// maxErrorDetailRunes bounds sanitized platform error snippets.
	maxErrorDetailRunes = 300
	// DefaultAPIBaseURL is the OAuth API base.
	DefaultAPIBaseURL = "https://oauth.reddit.com"
	// DefaultAuthBaseURL serves the authorize and token endpoints.
	DefaultAuthBaseURL = "https://www.reddit.com"
	// DefaultScopes are requested when connecting an account.
	DefaultScopes = "submit identity read"
	// DuplicateWindow bounds the duplicate check before submitting: a post
	// by the same user with the same title in the same subreddit that is
	// younger than this is treated as the result of an earlier attempt.
	DuplicateWindow = 24 * time.Hour
	// refreshLeeway refreshes access tokens shortly before they expire.
	refreshLeeway = 2 * time.Minute
)

// Post kinds (Settings.Kind).
const (
	KindAuto = "auto" // link post when the text is only title and link, else self post
	KindSelf = "self" // text post; the link stays in the text
	KindLink = "link" // link post; text besides the title is dropped
)

// Title sources (Settings.TitleSource).
const (
	// TitleFirstLine uses the first non-empty line as title (default).
	TitleFirstLine = "first-line"
	// TitleFirstSentence uses the first sentence of the first line.
	TitleFirstSentence = "first-sentence"
)

// Settings are the non-secret settings of a Reddit account.
type Settings struct {
	// Subreddit to post to ("zenit", "r/zenit" or a reddit.com/r/… URL are
	// accepted). Empty at connect time selects the user's profile ("u_name").
	Subreddit string `json:"subreddit"`
	// UserAgent is the descriptive User-Agent Reddit requires, e.g.
	// "web:de.example.zenitcast:1.0 (by /u/name)".
	UserAgent string `json:"userAgent"`
	// Kind is auto (default), self or link.
	Kind string `json:"kind,omitempty"`
	// TitleSource is first-line (default) or first-sentence.
	TitleSource string `json:"titleSource,omitempty"`
	// KeepTitleInBody keeps the title text at the start of a self post.
	KeepTitleInBody bool `json:"keepTitleInBody,omitempty"`
	// FlairID and FlairText select a post flair (some subreddits require one).
	FlairID   string `json:"flairId,omitempty"`
	FlairText string `json:"flairText,omitempty"`
	// NSFW and Spoiler mark new posts.
	NSFW    bool `json:"nsfw,omitempty"`
	Spoiler bool `json:"spoiler,omitempty"`
	// DisableReplies turns off inbox replies for new posts.
	DisableReplies bool `json:"disableReplies,omitempty"`
	// Username is filled after connecting (informational, duplicate check).
	Username string `json:"username,omitempty"`
}

// Credentials is the decrypted credential blob of a Reddit account.
type Credentials struct {
	AccessToken  string     `json:"accessToken"`
	ExpiresAt    *time.Time `json:"expiresAt,omitempty"`
	RefreshToken string     `json:"refreshToken,omitempty"`
	Scope        string     `json:"scope,omitempty"`
}

// ClientConfig is the OAuth client ("web app") registered at
// reddit.com/prefs/apps. Both values are entered in the UI and stored
// encrypted.
type ClientConfig struct {
	ClientID     string
	ClientSecret string
}

// RefreshFunc persists credentials renewed during Publish, FetchMetrics or
// TestConnection. res.Credentials replaces the account's stored credentials.
type RefreshFunc func(ctx context.Context, acc publish.Account, res publish.OAuthResult) error

// Options configure the connector.
type Options struct {
	// HTTP configures the HTTP client. The connector builds its own
	// publish.HTTP from it so that it can read rate-limit headers of error
	// responses; HTTP.Transport (if set) is wrapped, not replaced.
	HTTP publish.HTTPOptions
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
	// UserAgent is used when an account has none configured. Leave empty to
	// require a User-Agent per account.
	UserAgent string
	// Scopes requested on connect, default DefaultScopes.
	Scopes string
	// APIBaseURL and AuthBaseURL override the endpoints (tests only).
	APIBaseURL  string
	AuthBaseURL string
	// Now is the clock, default time.Now.
	Now func() time.Time
}

// Connector talks to the Reddit API. Safe for concurrent use.
type Connector struct {
	http      *publish.HTTP
	client    func(ctx context.Context) (ClientConfig, error)
	onRefresh RefreshFunc
	userAgent string
	scopes    string
	apiBase   string
	authBase  string
	now       func() time.Time
	limits    *rateLimits
}

var (
	_ publish.Connector        = (*Connector)(nil)
	_ publish.ConnectionTester = (*Connector)(nil)
	_ publish.OAuthConnector   = (*Connector)(nil)
	_ publish.Renderer         = (*Connector)(nil)
	_ publish.AccountValidator = (*Connector)(nil)
)

// New returns a Reddit connector.
func New(o Options) *Connector {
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
	if o.Now == nil {
		o.Now = time.Now
	}
	hopts := o.HTTP
	hopts.Transport = captureTransport{base: baseTransport(hopts)}
	if hopts.Now == nil {
		hopts.Now = o.Now
	}
	return &Connector{
		http:      publish.NewHTTP(hopts),
		client:    o.Client,
		onRefresh: o.OnRefresh,
		userAgent: strings.TrimSpace(o.UserAgent),
		scopes:    o.Scopes,
		apiBase:   strings.TrimRight(o.APIBaseURL, "/"),
		authBase:  strings.TrimRight(o.AuthBaseURL, "/"),
		now:       o.Now,
		limits:    newRateLimits(),
	}
}

func (c *Connector) Platform() string { return domain.PlatformReddit }

func (c *Connector) Capabilities() publish.Capabilities {
	return publish.Capabilities{
		DisplayName: "Reddit",
		MaxLength:   MaxBodyLength,
		Media:       false, // image upload not implemented
		Metrics:     true,
		OAuth:       true,
		Auth:        publish.AuthOAuth,
		Delete:      false,
	}
}

// Render returns title and body as posted, separated by a blank line. For
// link posts the body is empty and the link is the post URL.
func (c *Connector) Render(pc publish.PostContent) string {
	return c.renderFor(Settings{}, pc)
}

func (c *Connector) renderFor(st Settings, pc publish.PostContent) string {
	p := compose(pc, st)
	if p.Kind == KindLink {
		return joinNonEmpty(p.Title, p.URL)
	}
	return joinNonEmpty(p.Title, p.Body)
}

func joinNonEmpty(a, b string) string {
	switch {
	case a == "":
		return b
	case b == "":
		return a
	}
	return a + "\n\n" + b
}

// Validate checks the content with default settings (auto kind, title from
// the first line).
func (c *Connector) Validate(pc publish.PostContent) []publish.Issue {
	return validate(compose(pc, Settings{}), pc)
}

// ValidateFor checks the content with the account's settings. It performs
// no I/O.
func (c *Connector) ValidateFor(_ context.Context, acc publish.Account, pc publish.PostContent) []publish.Issue {
	var st Settings
	if acc.DecodeSettings(&st) != nil {
		return c.Validate(pc)
	}
	return validate(compose(pc, st), pc)
}

// CapabilitiesFor returns the static capabilities; limits do not depend on
// the account.
func (c *Connector) CapabilitiesFor(context.Context, publish.Account) publish.Capabilities {
	return c.Capabilities()
}

var (
	subredditRe        = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_]{1,20}$`)
	profileSubredditRe = regexp.MustCompile(`^u_[A-Za-z0-9_-]{2,20}$`)
	flairIDRe          = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
	fullnameRe         = regexp.MustCompile(`^t3_[a-z0-9]{1,13}$`)
	idRe               = regexp.MustCompile(`^[a-z0-9]{1,13}$`)
)

var redditHosts = map[string]bool{
	"reddit.com":     true,
	"www.reddit.com": true,
	"old.reddit.com": true,
	"new.reddit.com": true,
	"np.reddit.com":  true,
	"m.reddit.com":   true,
	"sh.reddit.com":  true,
}

func parseSubredditURL(raw string) (string, bool, error) {
	hasScheme := strings.Contains(raw, "://")
	looksLikeURL := hasScheme
	if !looksLikeURL {
		lower := strings.ToLower(raw)
		for host := range redditHosts {
			if strings.HasPrefix(lower, host+"/") {
				looksLikeURL = true
				break
			}
		}
	}
	if !looksLikeURL {
		return "", false, nil
	}
	if !hasScheme {
		raw = "https://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || u.User != nil {
		return "", true, publish.Permanent(publish.CodeInvalidAccount, "Der Subreddit-Name ist ungültig.", nil)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", true, publish.Permanent(publish.CodeInvalidAccount, "Der Subreddit-Name ist ungültig.", nil)
	}
	if !redditHosts[strings.ToLower(u.Hostname())] {
		return "", true, publish.Permanent(publish.CodeInvalidAccount, "Der Subreddit-Name ist ungültig.", nil)
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(parts) != 2 || parts[1] == "" {
		return "", true, publish.Permanent(publish.CodeInvalidAccount, "Der Subreddit-Name ist ungültig.", nil)
	}
	switch strings.ToLower(parts[0]) {
	case "r":
		return parts[1], true, nil
	case "u", "user":
		return "u_" + parts[1], true, nil
	default:
		return "", true, publish.Permanent(publish.CodeInvalidAccount, "Der Subreddit-Name ist ungültig.", nil)
	}
}

// NormalizeSubreddit accepts "zenit", "r/zenit", "/r/zenit/" or
// "https://www.reddit.com/r/zenit/" and returns "zenit". Profile subreddits
// ("u_name", "u/name", or reddit.com/u/name URLs) are accepted as well.
func NormalizeSubreddit(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if parsed, isURL, err := parseSubredditURL(raw); isURL {
		if err != nil {
			return "", err
		}
		raw = parsed
	} else {
		raw = strings.Trim(raw, "/")
		lower := strings.ToLower(raw)
		switch {
		case strings.HasPrefix(lower, "r/"):
			raw = raw[2:]
		case strings.HasPrefix(lower, "u/"):
			raw = "u_" + raw[2:]
		}
	}
	if strings.HasPrefix(raw, "u_") {
		if !profileSubredditRe.MatchString(raw) {
			return "", publish.Permanent(publish.CodeInvalidAccount, "Der Subreddit-Name ist ungültig.", nil)
		}
		return raw, nil
	}
	if !subredditRe.MatchString(raw) {
		return "", publish.Permanent(publish.CodeInvalidAccount, "Der Subreddit-Name ist ungültig.", nil)
	}
	return raw, nil
}

// validateFlair validates optional account FlairID and FlairText settings.
func validateFlair(st Settings) error {
	if id := strings.TrimSpace(st.FlairID); id != "" {
		if len(id) > MaxFlairIDLength || !flairIDRe.MatchString(id) {
			return publish.Permanent(publish.CodeInvalidAccount, "Die Reddit-Flair-ID ist ungültig.", nil)
		}
	}
	if txt := strings.TrimSpace(st.FlairText); txt != "" {
		if utf8.RuneCountInString(txt) > MaxFlairTextLength {
			return publish.Permanent(publish.CodeInvalidAccount, "Der Reddit-Flair-Text ist zu lang (max. 64 Zeichen).", nil)
		}
		for _, r := range txt {
			if unicode.IsControl(r) {
				return publish.Permanent(publish.CodeInvalidAccount, "Der Reddit-Flair-Text ist ungültig.", nil)
			}
		}
	}
	return nil
}

// sanitizeErrorDetail redacts secrets, collapses whitespace/control characters
// and bounds length for UI and log safety.
func sanitizeErrorDetail(s string, secrets ...string) string {
	s = publish.Redact(s, secrets...)
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s)
	s = strings.Join(strings.Fields(s), " ")
	runes := []rune(s)
	if len(runes) > maxErrorDetailRunes {
		return string(runes[:maxErrorDetailRunes]) + "…"
	}
	return s
}

// NormalizeFullname turns "abc123", "t3_abc123" into "t3_abc123".
func NormalizeFullname(id string) (string, error) {
	id = strings.ToLower(strings.TrimSpace(id))
	if idRe.MatchString(id) {
		id = "t3_" + id
	}
	if !fullnameRe.MatchString(id) {
		return "", publish.Permanent(publish.CodeNotFound, "Ungültige Reddit-Beitrags-ID.", nil)
	}
	return id, nil
}

// session holds the decoded account state of one call.
type session struct {
	acc       publish.Account
	settings  Settings
	subreddit string
	ua        string
	creds     Credentials
	refreshed bool
	limitKey  string
}

// DefaultUserAgent returns the installation-wide fallback User-Agent
// "web:<host>:zenitcast:<version>" for Options.UserAgent. host is taken
// from publicURL (ZENITCAST_PUBLIC_URL, port dropped; "localhost" when it
// is empty or invalid), version defaults to "dev". Characters other than
// letters, digits, '.', '-' and '_' are replaced so that the result is a
// valid header value.
func DefaultUserAgent(publicURL, version string) string {
	host := ""
	if u, err := url.Parse(strings.TrimSpace(publicURL)); err == nil {
		host = u.Hostname()
	}
	if host == "" {
		host = "localhost"
	}
	version = strings.TrimSpace(version)
	if version == "" {
		version = "dev"
	}
	hostToken := uaToken(host)
	if len(hostToken) > 100 {
		hostToken = hostToken[:100]
	}
	versionToken := uaToken(version)
	if len(versionToken) > 64 {
		versionToken = versionToken[:64]
	}
	return "web:" + hostToken + ":zenitcast:" + versionToken
}

func uaToken(s string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '.', r == '-', r == '_':
			return r
		}
		return '_'
	}, s)
}

func validateUserAgent(ua string) (string, error) {
	ua = strings.TrimSpace(ua)
	if ua == "" {
		return "", publish.Permanent(publish.CodeInvalidAccount,
			"Für Reddit ist kein User-Agent hinterlegt (Format: plattform:app-id:version (by /u/name)).", nil)
	}
	if len(ua) > MaxUserAgentLength {
		return "", publish.Permanent(publish.CodeInvalidAccount, "Der Reddit-User-Agent ist ungültig.", nil)
	}
	for i := 0; i < len(ua); i++ {
		if ua[i] < 0x20 || ua[i] > 0x7e {
			return "", publish.Permanent(publish.CodeInvalidAccount, "Der Reddit-User-Agent ist ungültig.", nil)
		}
	}
	return ua, nil
}

func (c *Connector) resolveUserAgent(st Settings) (string, error) {
	ua := strings.TrimSpace(st.UserAgent)
	if ua == "" {
		ua = c.userAgent
	}
	return validateUserAgent(ua)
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
	sr, err := NormalizeSubreddit(st.Subreddit)
	if err != nil {
		return nil, err
	}
	ua, err := c.resolveUserAgent(st)
	if err != nil {
		return nil, err
	}
	s := &session{acc: acc, settings: st, subreddit: sr, ua: ua, creds: creds, limitKey: acc.ID.String()}
	expired := creds.ExpiresAt != nil && !c.now().Add(refreshLeeway).Before(*creds.ExpiresAt)
	if creds.AccessToken == "" || expired {
		if creds.RefreshToken == "" {
			return nil, publish.Permanent(publish.CodeAuth,
				"Das Reddit-Zugriffstoken ist abgelaufen. Verbinde das Konto neu.", nil)
		}
		if err := c.refreshSession(ctx, s); err != nil {
			return nil, err
		}
	}
	return s, nil
}

func (c *Connector) refreshSession(ctx context.Context, s *session) error {
	creds, err := c.refreshToken(ctx, s.ua, s.creds)
	if err != nil {
		return err
	}
	s.creds = creds
	s.refreshed = true
	if c.onRefresh != nil {
		res := publish.OAuthResult{Credentials: publish.MustJSON(creds), Settings: s.acc.Settings,
			DisplayName: s.acc.DisplayName, ExpiresAt: creds.ExpiresAt}
		// A failed save does not invalidate the new token: Reddit keeps the
		// permanent refresh token valid, so the next call can refresh again.
		_ = c.onRefresh(ctx, s.acc, res)
	}
	return nil
}

// do sends an API request. form is sent url-encoded for POST requests. A
// 401 triggers one token refresh and a retry when a refresh token exists.
func (c *Connector) do(ctx context.Context, s *session, method, pathAndQuery string, form url.Values, out any) (*publish.Response, error) {
	var prevAccess string
	for attempt := 0; ; attempt++ {
		if err := c.limits.check(s.limitKey, c.now()); err != nil {
			return nil, err
		}
		var body io.Reader
		if form != nil {
			body = strings.NewReader(form.Encode())
		}
		sink := &headerSink{}
		req, err := http.NewRequestWithContext(context.WithValue(ctx, sinkKey{}, sink), method, c.apiBase+pathAndQuery, body)
		if err != nil {
			return nil, publish.Permanent(publish.CodeInvalidAccount, "Anfrage konnte nicht erstellt werden.", nil)
		}
		req.Header.Set("Authorization", "bearer "+s.creds.AccessToken)
		req.Header.Set("User-Agent", s.ua)
		if body != nil {
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
		resp, err := c.http.Do(req, out, s.creds.AccessToken, s.creds.RefreshToken, prevAccess)
		err = c.limits.observe(s.limitKey, sink.get(), c.now(), err)
		var pe *publish.Error
		if err != nil && attempt == 0 && !s.refreshed && errors.As(err, &pe) &&
			pe.Status == http.StatusUnauthorized && s.creds.RefreshToken != "" {
			prevAccess = s.creds.AccessToken
			if rerr := c.refreshSession(ctx, s); rerr != nil {
				return nil, rerr
			}
			continue
		}
		return resp, err
	}
}

// submitResponse is the api_type=json response of /api/submit.
type submitResponse struct {
	JSON struct {
		Errors    [][]any  `json:"errors"`
		Ratelimit *float64 `json:"ratelimit"`
		Data      struct {
			URL  string `json:"url"`
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"data"`
	} `json:"json"`
}

// Publish submits a link or self post to the configured subreddit. Reddit
// has no idempotency key: when idempotencyKey is set and the account's
// username is known, a retry (see publish.Attempt) first checks the
// subreddit's newest posts and returns a post by the same user with the same
// title created since the first attempt (publish.Attempt.FirstAttemptAt;
// without it, within DuplicateWindow) instead of posting again. A first attempt
// cannot have posted anything and skips the check, so that a recurring draft
// is not mistaken for one of its earlier repetitions.
func (c *Connector) Publish(ctx context.Context, acc publish.Account, pc publish.PostContent, idempotencyKey string) (publish.PublishResult, error) {
	var st Settings
	if err := acc.DecodeSettings(&st); err != nil {
		return publish.PublishResult{}, err
	}
	p := compose(pc, st)
	if issues := validate(p, pc); len(issues) > 0 {
		return publish.PublishResult{}, publish.Permanent(publish.CodeInvalidContent, issues[0].Message, nil)
	}
	if err := validateFlair(st); err != nil {
		return publish.PublishResult{}, err
	}
	s, err := c.session(ctx, acc)
	if err != nil {
		return publish.PublishResult{}, err
	}
	if at, ok := publish.AttemptFrom(ctx); idempotencyKey != "" && s.settings.Username != "" && (!ok || at.Number > 1) {
		res, found, err := c.findExisting(ctx, s, p.Title, at.FirstAttemptAt)
		switch {
		case found:
			return res, nil
		case publish.IsTransient(err):
			return publish.PublishResult{}, err
		}
	}
	form := url.Values{
		"api_type":    {"json"},
		"sr":          {s.subreddit},
		"kind":        {p.Kind},
		"title":       {p.Title},
		"resubmit":    {"true"},
		"sendreplies": {strconv.FormatBool(!s.settings.DisableReplies)},
		"raw_json":    {"1"},
	}
	if p.Kind == KindLink {
		form.Set("url", p.URL)
	} else {
		form.Set("text", p.Body)
	}
	if s.settings.NSFW {
		form.Set("nsfw", "true")
	}
	if s.settings.Spoiler {
		form.Set("spoiler", "true")
	}
	if v := strings.TrimSpace(s.settings.FlairID); v != "" {
		form.Set("flair_id", v)
	}
	if v := strings.TrimSpace(s.settings.FlairText); v != "" {
		form.Set("flair_text", v)
	}
	guard, err := publish.BeginAttemptGuard(ctx, c.now,
		"Der vorherige Sendeversuch an Reddit hat möglicherweise bereits funktioniert. Prüfe das Subreddit vor einem erneuten Senden.")
	if err != nil {
		return publish.PublishResult{}, err
	}
	var resp submitResponse
	_, err = c.do(guard.TraceContext(ctx), s, http.MethodPost, "/api/submit", form, &resp)
	guard.Finish(ctx, err)
	if err != nil {
		return publish.PublishResult{}, err
	}
	now := c.now()
	if err := submitError(resp, now, s.creds.AccessToken, s.creds.RefreshToken); err != nil {
		if pe := (*publish.Error)(nil); errors.As(err, &pe) && pe.Code == publish.CodeRateLimit && pe.RetryAfter > 0 {
			c.limits.blockAt(s.limitKey, pe.RetryAt, now)
		}
		return publish.PublishResult{}, err
	}
	d := resp.JSON.Data
	name := d.Name
	if name == "" && d.ID != "" {
		name = "t3_" + d.ID
	}
	if name == "" {
		return publish.PublishResult{}, publish.Permanent(publish.CodeInvalidResponse, "Reddit hat keine Beitrags-ID zurückgegeben.", nil)
	}
	u := strings.TrimSpace(d.URL)
	if p.Kind == KindLink || !publish.ValidLink(u, true) {
		// For link posts data.url may be the linked page; fall back to the
		// canonical permalink for link posts or invalid/non-https URLs.
		u = "https://www.reddit.com/comments/" + url.PathEscape(strings.TrimPrefix(name, "t3_")) + "/"
	}
	return publish.PublishResult{ExternalID: name, URL: u}, nil
}

var retryInRe = regexp.MustCompile(`(?i)(\d+)\s*(second|minute|hour)`)

// submitError maps the errors array of a 200 response to *publish.Error.
func submitError(resp submitResponse, now time.Time, secrets ...string) error {
	if len(resp.JSON.Errors) == 0 {
		return nil
	}
	e := resp.JSON.Errors[0]
	code, msg := "", ""
	if len(e) > 0 {
		code, _ = e[0].(string)
	}
	if len(e) > 1 {
		msg, _ = e[1].(string)
	}
	detail := code
	if msg != "" {
		detail = code + ": " + msg
	}
	detail = sanitizeErrorDetail(detail, secrets...)
	switch code {
	case "RATELIMIT":
		pe := publish.Transient(publish.CodeRateLimit, "Reddit: Rate-Limit erreicht ("+detail+")", nil)
		if r := resp.JSON.Ratelimit; r != nil && !math.IsNaN(*r) && !math.IsInf(*r, 0) && *r > 0 {
			maxSec := float64(publish.MaxRetryWait / time.Second)
			if *r >= maxSec {
				pe.RetryAfter = publish.MaxRetryWait
			} else {
				pe.RetryAfter = time.Duration(*r * float64(time.Second))
			}
		} else if m := retryInRe.FindStringSubmatch(msg); m != nil {
			n, err := strconv.ParseInt(m[1], 10, 64)
			unit := time.Second
			switch strings.ToLower(m[2]) {
			case "minute":
				unit = time.Minute
			case "hour":
				unit = time.Hour
			}
			if err != nil || n > int64(publish.MaxRetryWait/unit) {
				pe.RetryAfter = publish.MaxRetryWait
			} else if n > 0 {
				pe.RetryAfter = time.Duration(n) * unit
			}
		}
		if pe.RetryAfter > 0 {
			pe.RetryAt = now.Add(pe.RetryAfter)
		}
		return pe
	case "USER_REQUIRED", "NOT_AUTHORIZED":
		return publish.Permanent(publish.CodeAuth, "Reddit: Zugriff verweigert ("+detail+"). Verbinde das Konto neu.", nil)
	case "SUBREDDIT_NOEXIST", "SUBREDDIT_NOTALLOWED", "SUBREDDIT_REQUIRED":
		return publish.Permanent(publish.CodeRejected, "Reddit: Subreddit nicht verfügbar ("+detail+").", nil)
	}
	return publish.Permanent(publish.CodeRejected, "Reddit hat den Beitrag abgelehnt ("+detail+").", nil)
}

type listing struct {
	Data struct {
		Children []struct {
			Kind string   `json:"kind"`
			Data postData `json:"data"`
		} `json:"children"`
	} `json:"data"`
}

type postData struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Author      string   `json:"author"`
	Title       string   `json:"title"`
	Subreddit   string   `json:"subreddit"`
	Permalink   string   `json:"permalink"`
	CreatedUTC  float64  `json:"created_utc"`
	Score       *int64   `json:"score"`
	Ups         *int64   `json:"ups"`
	NumComments *int64   `json:"num_comments"`
	UpvoteRatio *float64 `json:"upvote_ratio"`
	RemovedBy   *string  `json:"removed_by_category"`
}

func permalinkURL(p string) string {
	if p == "" || !strings.HasPrefix(p, "/") || strings.HasPrefix(p, "//") {
		return ""
	}
	return "https://www.reddit.com" + p
}

// findExisting looks for a post with the same title by the account's user
// among the subreddit's newest posts. Only posts created since firstAttempt
// (minus publish.FirstAttemptSkew) count; without a first attempt time, posts
// within DuplicateWindow. Lookup errors are returned so callers can abort on
// transient failures.
func (c *Connector) findExisting(ctx context.Context, s *session, title string, firstAttempt time.Time) (publish.PublishResult, bool, error) {
	var l listing
	path := "/r/" + url.PathEscape(s.subreddit) + "/new?limit=50&raw_json=1"
	if _, err := c.do(ctx, s, http.MethodGet, path, nil, &l); err != nil {
		return publish.PublishResult{}, false, err
	}
	cutoff := c.now().Add(-DuplicateWindow)
	if !firstAttempt.IsZero() {
		cutoff = firstAttempt.Add(-publish.FirstAttemptSkew)
	}
	for _, ch := range l.Data.Children {
		d := ch.Data
		if !strings.EqualFold(d.Author, s.settings.Username) || d.Title != title || d.Name == "" {
			continue
		}
		if d.CreatedUTC > 0 && time.Unix(int64(d.CreatedUTC), 0).Before(cutoff) {
			continue
		}
		u := permalinkURL(d.Permalink)
		if u == "" {
			u = "https://www.reddit.com/comments/" + url.PathEscape(d.ID) + "/"
		}
		return publish.PublishResult{ExternalID: d.Name, URL: u}, true, nil
	}
	return publish.PublishResult{}, false, nil
}

// FetchMetrics reads score (as Likes) and num_comments (as Comments) from
// /api/info; Raw additionally holds ups and upvote_ratio. A post that no
// longer exists yields a permanent CodeNotFound error.
func (c *Connector) FetchMetrics(ctx context.Context, acc publish.Account, externalID string) (*publish.Metrics, error) {
	name, err := NormalizeFullname(externalID)
	if err != nil {
		return nil, err
	}
	s, err := c.session(ctx, acc)
	if err != nil {
		return nil, err
	}
	var l listing
	if _, err := c.do(ctx, s, http.MethodGet, "/api/info?raw_json=1&id="+url.QueryEscape(name), nil, &l); err != nil {
		return nil, err
	}
	for _, ch := range l.Data.Children {
		d := ch.Data
		if d.Name != name {
			continue
		}
		raw := map[string]any{}
		if d.Score != nil {
			raw["score"] = *d.Score
		}
		if d.Ups != nil {
			raw["ups"] = *d.Ups
		}
		if d.NumComments != nil {
			raw["num_comments"] = *d.NumComments
		}
		if d.UpvoteRatio != nil {
			raw["upvote_ratio"] = *d.UpvoteRatio
		}
		if d.RemovedBy != nil && *d.RemovedBy != "" {
			raw["removed_by_category"] = *d.RemovedBy
		}
		return &publish.Metrics{Likes: d.Score, Comments: d.NumComments, Raw: publish.MustJSON(raw)}, nil
	}
	return nil, publish.Permanent(publish.CodeNotFound, "Der Reddit-Beitrag wurde nicht gefunden.", nil)
}

// Me is the result of /api/v1/me.
type Me struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

func (c *Connector) me(ctx context.Context, s *session) (Me, error) {
	var m Me
	if _, err := c.do(ctx, s, http.MethodGet, "/api/v1/me?raw_json=1", nil, &m); err != nil {
		return Me{}, err
	}
	if m.Name == "" {
		return Me{}, publish.Permanent(publish.CodeInvalidResponse, "Reddit hat kein Konto zurückgegeben.", nil)
	}
	return m, nil
}

// TestConnection verifies the token: "Verbunden als u/name (r/subreddit)".
func (c *Connector) TestConnection(ctx context.Context, acc publish.Account) (string, error) {
	s, err := c.session(ctx, acc)
	if err != nil {
		return "", err
	}
	m, err := c.me(ctx, s)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("Verbunden als u/%s (%s)", m.Name, subredditLabel(s.subreddit)), nil
}

func subredditLabel(sr string) string {
	if strings.HasPrefix(sr, "u_") {
		return "u/" + strings.TrimPrefix(sr, "u_")
	}
	return "r/" + sr
}
