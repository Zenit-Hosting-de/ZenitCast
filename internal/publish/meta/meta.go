// Package meta implements the Meta connector for Facebook Pages and Instagram
// professional (business/creator) accounts via the official Graph API.
//
// Target: each account is either a Facebook Page or the Instagram account
// linked to a Page, chosen by Settings.Target ("page", the default, or
// "instagram"). Both are connected through Facebook Login (OAuth): the code is
// exchanged for a user token, that is exchanged for a long-lived user token,
// and the long-lived token is used to read the Page access token from
// /me/accounts. Page tokens obtained this way do not expire; they become
// invalid when the user changes the password, removes the app or loses the
// Page role, which surfaces as publish.CodeAuth ("reconnect").
//
// Publishing:
//   - Facebook Page: POST /{page-id}/feed with message and link.
//   - Instagram: POST /{ig-user-id}/media (image_url + caption), wait until
//     the container is FINISHED, then POST /{ig-user-id}/media_publish.
//     Instagram cannot publish text-only posts. PostContent has no media yet,
//     so the image is taken from Settings.ImageURL (a public https JPEG, e.g.
//     a brand image). Without it ValidateFor reports IssueMediaRequired and
//     Publish fails permanently with publish.CodeInvalidContent.
//
// The Graph API has no idempotency key: a retry after a timeout whose request
// actually succeeded posts twice. The Graph API version is configurable
// (Options.GraphVersion).
//
// Metrics: reactions, comments and shares of Page posts plus the Page post
// insights in Options.PageMetrics (default post_media_view,
// post_total_media_view_unique); like_count and comments_count of Instagram media
// plus the media insights in Options.InstagramMetrics (default views, reach,
// shares, saved). Insights need read_insights / instagram_manage_insights; when
// they are not permitted the remaining numbers are still returned.
package meta

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
)

// Limits.
const (
	// FacebookMaxLength is the maximum length of a Page post message.
	FacebookMaxLength = 63206
	// InstagramMaxLength is the maximum caption length.
	InstagramMaxLength = 2200
	// InstagramMaxHashtags is the maximum number of hashtags in a caption.
	InstagramMaxHashtags = 30
)

// Defaults.
const (
	DefaultGraphVersion  = "v24.0"
	DefaultGraphBaseURL  = "https://graph.facebook.com"
	DefaultDialogBaseURL = "https://www.facebook.com"
	// DefaultScopes cover both targets: listing Pages, posting to and
	// reading insights of Pages, and publishing to and reading insights of
	// the linked Instagram account.
	DefaultScopes = "pages_show_list,pages_read_engagement,pages_manage_posts,read_insights," +
		"instagram_basic,instagram_content_publish,instagram_manage_insights,business_management"
	DefaultContainerPollInterval = 2 * time.Second
	DefaultContainerPollAttempts = 10
	DefaultContainerPollTimeout  = 45 * time.Second
)

// Account targets.
const (
	TargetPage      = "page"
	TargetInstagram = "instagram"
)

// Issue codes of this connector.
const (
	// IssueMediaRequired: Instagram needs an image and none is configured.
	IssueMediaRequired = "media-required"
	// IssueMediaInvalid: the configured image URL is not a public https URL.
	IssueMediaInvalid = "invalid-media"
	// IssueTooManyHashtags: Instagram allows at most 30 hashtags.
	IssueTooManyHashtags = "too-many-hashtags"
)

// Settings are the non-secret settings of a Meta account.
type Settings struct {
	// Target is TargetPage (default) or TargetInstagram.
	Target string `json:"target,omitempty"`
	// PageID selects the Page when connecting. When empty the first Page
	// the user manages is used; AvailablePages lists all of them so the UI
	// can offer a reconnect with another Page.
	PageID   string `json:"pageId,omitempty"`
	PageName string `json:"pageName,omitempty"`
	// InstagramUserID and InstagramUsername identify the Instagram account
	// linked to the Page (filled when connecting with TargetInstagram).
	InstagramUserID   string `json:"instagramUserId,omitempty"`
	InstagramUsername string `json:"instagramUsername,omitempty"`
	// ImageURL is the image every Instagram post uses (public https URL of
	// a JPEG). Required for TargetInstagram until media is supported.
	ImageURL string `json:"imageUrl,omitempty"`
	// AvailablePages is informational, filled when connecting.
	AvailablePages []PageRef `json:"availablePages,omitempty"`
}

// PageRef names a Page the user manages.
type PageRef struct {
	ID                string `json:"id"`
	Name              string `json:"name"`
	InstagramUsername string `json:"instagramUsername,omitempty"`
}

func (s Settings) target() string {
	if strings.EqualFold(strings.TrimSpace(s.Target), TargetInstagram) {
		return TargetInstagram
	}
	return TargetPage
}

// Credentials is the decrypted credential blob of a Meta account.
type Credentials struct {
	// PageAccessToken is the (non-expiring) Page token; it is used for the
	// Page and for the linked Instagram account.
	PageAccessToken string `json:"pageAccessToken"`
}

// ClientConfig is the Meta app (App ID and App Secret) entered in the UI.
type ClientConfig struct {
	ClientID     string
	ClientSecret string
}

// Options configure the connector.
type Options struct {
	// HTTPOptions configure the connector's HTTP client. The connector
	// builds its own publish.HTTP because it installs a transport that
	// classifies Graph API error codes (rate limits arrive as HTTP 400).
	HTTPOptions publish.HTTPOptions
	// Client returns the Meta app configured in the UI. It is called for
	// every operation so that changes take effect immediately. When nil,
	// ClientID and ClientSecret are used. The secret is also used for
	// appsecret_proof on API calls.
	Client       func(ctx context.Context) (ClientConfig, error)
	ClientID     string
	ClientSecret string
	// Scopes requested on connect (comma-separated), default DefaultScopes.
	Scopes string
	// GraphVersion like "v24.0", default DefaultGraphVersion.
	GraphVersion string
	// GraphBaseURL and DialogBaseURL override the endpoints (tests only).
	GraphBaseURL  string
	DialogBaseURL string
	// PageMetrics and InstagramMetrics are the insights metrics read by
	// FetchMetrics. Set to an empty non-nil slice to skip insights.
	PageMetrics      []string
	InstagramMetrics []string
	// ContainerPollInterval, ContainerPollAttempts and ContainerPollTimeout
	// control waiting for an Instagram media container to become FINISHED.
	ContainerPollInterval time.Duration
	ContainerPollAttempts int
	ContainerPollTimeout  time.Duration
	// Sleep waits between container polls, default a context-aware timer.
	Sleep func(ctx context.Context, d time.Duration) error
}

// Connector talks to the Graph API. Safe for concurrent use.
type Connector struct {
	http        *publish.HTTP
	client      func(ctx context.Context) (ClientConfig, error)
	scopes      string
	version     string
	graphBase   string
	dialogBase  string
	pageMet     []string
	igMet       []string
	pollEvery   time.Duration
	pollTries   int
	pollTimeout time.Duration
	sleep       func(ctx context.Context, d time.Duration) error
}

var (
	_ publish.Connector        = (*Connector)(nil)
	_ publish.ConnectionTester = (*Connector)(nil)
	_ publish.OAuthConnector   = (*Connector)(nil)
	_ publish.AccountValidator = (*Connector)(nil)
)

var graphVersionRe = regexp.MustCompile(`^v[0-9]{1,3}\.[0-9]{1,2}$`)

// New returns a Meta connector. An invalid GraphVersion falls back to
// DefaultGraphVersion.
func New(o Options) *Connector {
	if o.Client == nil {
		cfg := ClientConfig{ClientID: o.ClientID, ClientSecret: o.ClientSecret}
		o.Client = func(context.Context) (ClientConfig, error) { return cfg, nil }
	}
	if o.Scopes == "" {
		o.Scopes = DefaultScopes
	}
	if !graphVersionRe.MatchString(o.GraphVersion) {
		o.GraphVersion = DefaultGraphVersion
	}
	if o.GraphBaseURL == "" {
		o.GraphBaseURL = DefaultGraphBaseURL
	}
	if o.DialogBaseURL == "" {
		o.DialogBaseURL = DefaultDialogBaseURL
	}
	if o.PageMetrics == nil {
		// post_impressions and post_impressions_unique were removed by Meta
		// for all Graph versions; the views metrics replace them.
		o.PageMetrics = []string{"post_media_view", "post_total_media_view_unique"}
	}
	if o.InstagramMetrics == nil {
		o.InstagramMetrics = []string{"views", "reach", "shares", "saved"}
	}
	if o.ContainerPollInterval <= 0 {
		o.ContainerPollInterval = DefaultContainerPollInterval
	}
	if o.ContainerPollAttempts <= 0 {
		o.ContainerPollAttempts = DefaultContainerPollAttempts
	}
	if o.ContainerPollTimeout <= 0 {
		o.ContainerPollTimeout = DefaultContainerPollTimeout
	}
	if o.Sleep == nil {
		o.Sleep = sleepCtx
	}
	return &Connector{
		http:        newHTTP(o.HTTPOptions),
		client:      o.Client,
		scopes:      o.Scopes,
		version:     o.GraphVersion,
		graphBase:   strings.TrimRight(o.GraphBaseURL, "/"),
		dialogBase:  strings.TrimRight(o.DialogBaseURL, "/"),
		pageMet:     slices.Clone(o.PageMetrics),
		igMet:       slices.Clone(o.InstagramMetrics),
		pollEvery:   o.ContainerPollInterval,
		pollTries:   o.ContainerPollAttempts,
		pollTimeout: o.ContainerPollTimeout,
		sleep:       o.Sleep,
	}
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if d <= 0 {
		return nil
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

func (c *Connector) Platform() string { return domain.PlatformMeta }

// Capabilities returns the Facebook Page limits; see CapabilitiesFor for
// Instagram accounts.
func (c *Connector) Capabilities() publish.Capabilities {
	return publish.Capabilities{
		DisplayName: "Facebook/Instagram",
		MaxLength:   FacebookMaxLength,
		Media:       true,
		MaxMedia:    1,
		Metrics:     true,
		OAuth:       true,
		Auth:        publish.AuthOAuth,
	}
}

func instagramCaps() publish.Capabilities {
	return publish.Capabilities{
		DisplayName: "Instagram",
		MaxLength:   InstagramMaxLength,
		Media:       true,
		MaxMedia:    1,
		Metrics:     true,
		OAuth:       true,
		Auth:        publish.AuthOAuth,
	}
}

// CapabilitiesFor returns the Instagram limits for Instagram accounts and the
// Facebook Page limits otherwise. It performs no I/O.
func (c *Connector) CapabilitiesFor(_ context.Context, acc publish.Account) publish.Capabilities {
	var st Settings
	if acc.DecodeSettings(&st) == nil && st.target() == TargetInstagram {
		return instagramCaps()
	}
	caps := c.Capabilities()
	caps.DisplayName = "Facebook"
	return caps
}

// Validate checks content against the Facebook Page limits without I/O.
func (c *Connector) Validate(pc publish.PostContent) []publish.Issue {
	return validatePage(pc, c.Capabilities())
}

// ValidateFor checks content against the limits of the account's target,
// including the Instagram image requirement. It performs no I/O.
func (c *Connector) ValidateFor(_ context.Context, acc publish.Account, pc publish.PostContent) []publish.Issue {
	var st Settings
	if err := acc.DecodeSettings(&st); err != nil {
		return c.Validate(pc)
	}
	if st.target() == TargetInstagram {
		return validateInstagram(pc, st)
	}
	caps := c.Capabilities()
	caps.DisplayName = "Facebook"
	return validatePage(pc, caps)
}

func validatePage(pc publish.PostContent, caps publish.Capabilities) []publish.Issue {
	issues := publish.ValidateLength(pc.Render(), caps)
	if l := strings.TrimSpace(pc.LinkURL); l != "" && !publish.ValidLink(l, false) {
		issues = append(issues, publish.Issue{Code: publish.IssueLink, Message: "Der Link ist keine gültige http(s)-Adresse."})
	}
	mediaIssues := publish.ValidateMedia(pc.Media, publish.MediaCapabilities{
		MaxItems: 1,
		Kinds:    []string{"image", "video"},
	})
	issues = append(issues, mediaIssues...)
	if len(pc.Media) == 1 && len(mediaIssues) == 0 {
		m := pc.Media[0]
		path := strings.TrimSpace(m.Path)
		switch {
		case len(m.Data) == 0 && path == "":
			issues = append(issues, publish.Issue{
				Code:    IssueMediaInvalid,
				Message: "Der Medienanhang für Facebook enthält weder Dateidaten noch einen Dateipfad. Lade eine Bild- oder Videodatei hoch.",
			})
		case len(m.Data) == 0 && publish.ValidLink(path, false):
			issues = append(issues, publish.Issue{
				Code:    IssueMediaInvalid,
				Message: "Facebook-Seiten benötigen binäre Mediendaten für den Upload (keine reine URL). Lade die Datei hoch oder stelle Data bereit.",
			})
		}
	}
	return issues
}

func validateInstagram(pc publish.PostContent, st Settings) []publish.Issue {
	text := pc.Render()
	issues := publish.ValidateLength(text, instagramCaps())
	if n := countHashtags(text); n > InstagramMaxHashtags {
		issues = append(issues, publish.Issue{
			Code:    IssueTooManyHashtags,
			Message: fmt.Sprintf("Instagram erlaubt höchstens %d Hashtags, der Beitrag enthält %d.", InstagramMaxHashtags, n),
		})
	}
	if l := strings.TrimSpace(pc.LinkURL); l != "" && !publish.ValidLink(l, false) {
		issues = append(issues, publish.Issue{Code: publish.IssueLink, Message: "Der Link ist keine gültige http(s)-Adresse."})
	}
	if len(pc.Media) > 0 {
		mediaIssues := publish.ValidateMedia(pc.Media, publish.MediaCapabilities{
			MaxItems: 1,
			Kinds:    []string{"image", "video"},
		})
		issues = append(issues, mediaIssues...)
		if len(pc.Media) == 1 && len(mediaIssues) == 0 {
			m := pc.Media[0]
			mediaURL := strings.TrimSpace(m.PublicURL)
			if mediaURL == "" {
				mediaURL = strings.TrimSpace(m.Path)
			}
			if !publish.ValidLink(mediaURL, true) {
				var msg string
				switch {
				case len(m.Data) > 0 && mediaURL == "":
					msg = "Instagram unterstützt keinen direkten Upload von Rohdaten. Stelle stattdessen eine öffentliche https-URL bereit (für Binär-Uploads nutze eine Facebook-Seite)."
				case mediaURL == "":
					msg = "Für Instagram fehlt eine öffentliche https-URL zum Bild oder Reel (direkte Datei-Uploads werden nicht unterstützt)."
				case publish.ValidLink(mediaURL, false):
					msg = "Die Medien-URL für Instagram muss eine öffentliche https-URL sein (http wird nicht akzeptiert)."
				default:
					msg = "Instagram akzeptiert keine lokalen Dateipfade oder direkten Datei-Uploads, sondern benötigt eine öffentliche https-URL für Bild- oder Reel-Uploads (für Binär-Uploads nutze eine Facebook-Seite)."
				}
				issues = append(issues, publish.Issue{
					Code:    IssueMediaInvalid,
					Message: msg,
				})
			}
		}
		return issues
	}
	img := strings.TrimSpace(st.ImageURL)
	switch {
	case img == "":
		issues = append(issues, publish.Issue{
			Code: IssueMediaRequired,
			Message: "Instagram veröffentlicht nur Beiträge mit Bild oder Reel. Hänge eine öffentliche https-URL an " +
				"oder hinterlege in den Kontoeinstellungen eine Standard-Bild-URL (JPEG, https).",
		})
	case !publish.ValidLink(img, true):
		issues = append(issues, publish.Issue{Code: IssueMediaInvalid, Message: "Die Bild-URL für Instagram muss eine öffentliche https-Adresse sein."})
	}
	return issues
}

var hashtagRe = regexp.MustCompile(`(?:^|[^\p{L}\p{N}_&/])#[\p{L}\p{N}_]+`)

func countHashtags(s string) int { return len(hashtagRe.FindAllStringIndex(s, -1)) }

var (
	idRe     = regexp.MustCompile(`^[0-9]{1,30}$`)
	postIDRe = regexp.MustCompile(`^[0-9]{1,30}(_[0-9]{1,30})?$`)
)

type session struct {
	settings  Settings
	token     string
	proof     string
	appSecret string
}

func (s session) call(method, path string, params url.Values) graphCall {
	var redact []string
	if s.appSecret != "" {
		redact = []string{s.appSecret}
	}
	return graphCall{method: method, path: path, params: params, token: s.token, proof: s.proof, redact: redact}
}

// proofAndSecret returns the appsecret_proof for token and the app secret used
// to compute it, or empty strings when no app secret is configured. Errors from
// c.client are propagated so a vault/config outage does not silently drop
// appsecret_proof.
func (c *Connector) proofAndSecret(ctx context.Context, token string) (string, string, error) {
	cfg, err := c.client(ctx)
	if err != nil {
		var pe *publish.Error
		if errors.As(err, &pe) {
			return "", "", err
		}
		if ctxErr := ctx.Err(); ctxErr != nil {
			return "", "", publish.Transient(publish.CodeNetwork, "Die Meta-App-Konfiguration konnte nicht gelesen werden.", ctxErr)
		}
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return "", "", publish.Transient(publish.CodeNetwork, "Die Meta-App-Konfiguration konnte nicht gelesen werden.", err)
		}
		return "", "", publish.Transient(publish.CodeServer, "Die Meta-App-Konfiguration konnte nicht gelesen werden.", nil)
	}
	if cfg.ClientSecret == "" {
		return "", "", nil
	}
	return appSecretProof(cfg.ClientSecret, token), cfg.ClientSecret, nil
}

func (c *Connector) session(ctx context.Context, acc publish.Account) (session, error) {
	var st Settings
	var creds Credentials
	if err := acc.DecodeSettings(&st); err != nil {
		return session{}, err
	}
	if err := acc.DecodeCredentials(&creds); err != nil {
		return session{}, err
	}
	token := strings.TrimSpace(creds.PageAccessToken)
	if token == "" {
		return session{}, publish.Permanent(publish.CodeAuth, "Für das Meta-Konto ist kein Zugriffstoken hinterlegt.", nil)
	}
	st.Target = st.target()
	if !idRe.MatchString(st.PageID) {
		return session{}, publish.Permanent(publish.CodeInvalidAccount, "Für das Meta-Konto ist keine gültige Seiten-ID hinterlegt.", nil)
	}
	if st.Target == TargetInstagram && !idRe.MatchString(st.InstagramUserID) {
		return session{}, publish.Permanent(publish.CodeInvalidAccount,
			"Für das Meta-Konto ist kein Instagram-Konto hinterlegt. Verbinde das Konto neu.", nil)
	}
	proof, appSecret, err := c.proofAndSecret(ctx, token)
	if err != nil {
		return session{}, err
	}
	return session{settings: st, token: token, proof: proof, appSecret: appSecret}, nil
}

type idResponse struct {
	ID     string `json:"id"`
	PostID string `json:"post_id"`
}

// Publish posts to the Page feed or the Instagram account, depending on the
// account's target. The Graph API has no idempotency key, so
// idempotencyKey is not sent.
func (c *Connector) Publish(ctx context.Context, acc publish.Account, pc publish.PostContent, _ string) (publish.PublishResult, error) {
	s, err := c.session(ctx, acc)
	if err != nil {
		return publish.PublishResult{}, err
	}
	if s.settings.Target == TargetInstagram {
		return c.publishInstagram(ctx, s, pc)
	}
	return c.publishPage(ctx, s, pc)
}

func (c *Connector) publishPage(ctx context.Context, s session, pc publish.PostContent) (publish.PublishResult, error) {
	caps := c.Capabilities()
	caps.DisplayName = "Facebook"
	if issues := validatePage(pc, caps); len(issues) > 0 {
		return publish.PublishResult{}, publish.Permanent(publish.CodeInvalidContent, issues[0].Message, nil)
	}
	guard, err := publish.BeginAttemptGuard(ctx, nil,
		"Der vorherige Sendeversuch an Facebook hat möglicherweise bereits funktioniert. Prüfe die Seite vor einem erneuten Senden.")
	if err != nil {
		return publish.PublishResult{}, err
	}
	var res idResponse
	if len(pc.Media) > 0 {
		m := pc.Media[0]
		data, berr := m.Bytes()
		if berr != nil {
			guard.Finish(ctx, berr)
			return publish.PublishResult{}, berr
		}
		path := "/" + s.settings.PageID + "/photos"
		params := url.Values{"caption": {pc.Render()}}
		if alt := strings.TrimSpace(m.AltText); alt != "" {
			params.Set("alt_text_custom", alt)
		}
		if m.Kind == "video" {
			path = "/" + s.settings.PageID + "/videos"
			params = url.Values{"description": {pc.Render()}}
		}
		_, err = c.doMultipart(guard.TraceContext(ctx), s.call(http.MethodPost, path, params), "source", m.Filename(0), m.ContentType(), data, &res)
	} else {
		params := url.Values{"message": {pc.Render()}}
		if l := strings.TrimSpace(pc.LinkURL); l != "" {
			params.Set("link", l)
		}
		_, err = c.do(guard.TraceContext(ctx), s.call(http.MethodPost, "/"+s.settings.PageID+"/feed", params), &res)
	}
	guard.Finish(ctx, err)
	if err != nil {
		return publish.PublishResult{}, err
	}
	id := res.PostID
	if id == "" {
		id = res.ID
	}
	if !postIDRe.MatchString(id) {
		return publish.PublishResult{}, publish.Permanent(publish.CodeInvalidResponse, "Facebook hat keine Beitrags-ID zurückgegeben.", nil)
	}
	return publish.PublishResult{ExternalID: id, URL: "https://www.facebook.com/" + id}, nil
}

// igAttemptState is the Instagram state persisted with publish.Attempt.
type igAttemptState struct {
	// ContainerID of the media container the latest attempt created.
	ContainerID string `json:"containerId"`
}

// publishInstagram creates a media container and publishes it. The
// container ID is persisted with publish.Attempt before media_publish, so
// that a retry after an error that Instagram may nevertheless have
// published on (e.g. a transient error or a timeout) reuses the container
// instead of posting a second time; a container that is already PUBLISHED
// is resolved to its media.
func (c *Connector) publishInstagram(ctx context.Context, s session, pc publish.PostContent) (publish.PublishResult, error) {
	if issues := validateInstagram(pc, s.settings); len(issues) > 0 {
		return publish.PublishResult{}, publish.Permanent(publish.CodeInvalidContent, issues[0].Message, nil)
	}
	igID := s.settings.InstagramUserID
	caption := pc.Render()
	at, _ := publish.AttemptFrom(ctx)
	containerID, res, done, err := c.resumeInstagram(ctx, s, at, caption)
	if err != nil || done {
		return res, err
	}
	if containerID == "" {
		var container idResponse
		params := url.Values{"caption": {caption}}
		if len(pc.Media) > 0 {
			m := pc.Media[0]
			mediaURL := strings.TrimSpace(m.PublicURL)
			if mediaURL == "" {
				mediaURL = strings.TrimSpace(m.Path)
			}
			if !publish.ValidLink(mediaURL, true) {
				return publish.PublishResult{}, publish.Permanent(publish.CodeInvalidContent,
					"Instagram unterstützt keinen direkten Upload von Rohdaten. Stelle eine öffentliche https-URL für Bild- oder Reel-Uploads bereit (für Binär-Uploads nutze eine Facebook-Seite).", nil)
			}
			if m.Kind == "video" {
				params.Set("media_type", "REELS")
				params.Set("video_url", mediaURL)
			} else {
				params.Set("image_url", mediaURL)
				if alt := strings.TrimSpace(m.AltText); alt != "" {
					params.Set("alt_text", alt)
				}
			}
		} else {
			params.Set("image_url", strings.TrimSpace(s.settings.ImageURL))
		}
		if _, err := c.do(ctx, s.call(http.MethodPost, "/"+igID+"/media", params), &container); err != nil {
			return publish.PublishResult{}, err
		}
		if !idRe.MatchString(container.ID) {
			return publish.PublishResult{}, publish.Permanent(publish.CodeInvalidResponse, "Instagram hat keine Container-ID zurückgegeben.", nil)
		}
		containerID = container.ID
		if at.SaveState != nil {
			b, err := json.Marshal(igAttemptState{ContainerID: containerID})
			if err == nil {
				err = at.SaveState(ctx, b)
			}
			if err != nil {
				return publish.PublishResult{}, publish.Transient(publish.CodeServer, "Instagram: Versuchsstatus konnte nicht gespeichert werden.", err)
			}
		}
	}
	isVideo := len(pc.Media) > 0 && pc.Media[0].Kind == "video"
	alreadyPublished, err := c.waitForContainer(ctx, s, containerID, isVideo)
	if err != nil {
		return publish.PublishResult{}, err
	}
	if alreadyPublished {
		id, err := c.findInstagramMedia(ctx, s, caption, at.FirstAttemptAt)
		if err != nil {
			return publish.PublishResult{}, err
		}
		return c.instagramResult(ctx, s, id), nil
	}
	var media idResponse
	if _, err := c.do(ctx, s.call(http.MethodPost, "/"+igID+"/media_publish", url.Values{"creation_id": {containerID}}), &media); err != nil {
		return publish.PublishResult{}, err
	}
	if !idRe.MatchString(media.ID) {
		return publish.PublishResult{}, publish.Permanent(publish.CodeInvalidResponse, "Instagram hat keine Medien-ID zurückgegeben.", nil)
	}
	return c.instagramResult(ctx, s, media.ID), nil
}

// instagramResult returns the result for the published media id. The
// permalink is best effort: the post exists, so a failure here must not turn
// the publication into an error.
func (c *Connector) instagramResult(ctx context.Context, s session, id string) publish.PublishResult {
	res := publish.PublishResult{ExternalID: id}
	var pl struct {
		Permalink string `json:"permalink"`
	}
	if _, err := c.do(ctx, s.call(http.MethodGet, "/"+id, url.Values{"fields": {"permalink"}}), &pl); err == nil &&
		publish.ValidLink(pl.Permalink, true) {
		res.URL = pl.Permalink
	}
	return res
}

// resumeInstagram checks the container an earlier attempt stored (see
// igAttemptState). It returns the container ID to publish if that container
// can still be published, the result (done) if it was already published, and
// nothing if a new container is needed (no stored container, or one that
// failed, expired or no longer exists).
func (c *Connector) resumeInstagram(ctx context.Context, s session, at publish.Attempt, caption string) (string, publish.PublishResult, bool, error) {
	var st igAttemptState
	if at.Number < 2 || len(at.State) == 0 || json.Unmarshal(at.State, &st) != nil || !idRe.MatchString(st.ContainerID) {
		return "", publish.PublishResult{}, false, nil
	}
	var cs struct {
		StatusCode string `json:"status_code"`
	}
	if _, err := c.do(ctx, s.call(http.MethodGet, "/"+st.ContainerID, url.Values{"fields": {"status_code,status"}}), &cs); err != nil {
		if publish.ErrorCode(err) == publish.CodeNotFound {
			return "", publish.PublishResult{}, false, nil
		}
		return "", publish.PublishResult{}, false, err
	}
	switch cs.StatusCode {
	case "PUBLISHED":
		id, err := c.findInstagramMedia(ctx, s, caption, at.FirstAttemptAt)
		if err != nil {
			return "", publish.PublishResult{}, false, err
		}
		return "", c.instagramResult(ctx, s, id), true, nil
	case "FINISHED", "IN_PROGRESS":
		return st.ContainerID, publish.PublishResult{}, false, nil
	}
	return "", publish.PublishResult{}, false, nil
}

// findInstagramMedia looks for the account's media with the given caption
// published since firstAttempt (minus publish.FirstAttemptSkew). It is used for a
// container that is PUBLISHED, so a miss is a permanent error rather than a
// reason to post again.
func (c *Connector) findInstagramMedia(ctx context.Context, s session, caption string, firstAttempt time.Time) (string, error) {
	var resp struct {
		Data []struct {
			ID        string `json:"id"`
			Caption   string `json:"caption"`
			Timestamp string `json:"timestamp"`
		} `json:"data"`
	}
	params := url.Values{"fields": {"id,caption,timestamp"}, "limit": {"25"}}
	if _, err := c.do(ctx, s.call(http.MethodGet, "/"+s.settings.InstagramUserID+"/media", params), &resp); err != nil {
		return "", err
	}
	for _, m := range resp.Data {
		if !idRe.MatchString(m.ID) || strings.TrimSpace(m.Caption) != strings.TrimSpace(caption) {
			continue
		}
		if !firstAttempt.IsZero() {
			ts, err := time.Parse("2006-01-02T15:04:05-0700", m.Timestamp)
			if err != nil || ts.Before(firstAttempt.Add(-publish.FirstAttemptSkew)) {
				continue
			}
		}
		return m.ID, nil
	}
	return "", publish.Permanent(publish.CodeInvalidResponse,
		"Instagram hat den Beitrag bereits veröffentlicht, er wurde aber nicht gefunden.", nil)
}

// waitForContainer polls status_code until FINISHED or PUBLISHED (returning
// alreadyPublished=true for PUBLISHED so callers resolve the existing media
// instead of calling media_publish again). ERROR and EXPIRED are permanent;
// still IN_PROGRESS after all attempts (images) or poll timeout (videos) is
// transient.
func (c *Connector) waitForContainer(ctx context.Context, s session, id string, isVideo bool) (bool, error) {
	mediaName := "das Bild"
	if isVideo {
		mediaName = "das Video"
	}
	pollCtx := ctx
	var cancel context.CancelFunc
	if c.pollTimeout > 0 {
		pollCtx, cancel = context.WithTimeout(ctx, c.pollTimeout)
		defer cancel()
	}
	for i := 0; isVideo || i < c.pollTries; i++ {
		if err := ctx.Err(); err != nil {
			return false, publish.Transient(publish.CodeNetwork, "Warten auf Instagram abgebrochen.", err)
		}
		if err := pollCtx.Err(); err != nil {
			return false, publish.Transient(publish.CodeServer,
				fmt.Sprintf("Instagram hat %s innerhalb der maximalen Wartezeit nicht verarbeitet.", mediaName), err)
		}
		var st struct {
			StatusCode string `json:"status_code"`
			Status     string `json:"status"`
		}
		if _, err := c.do(pollCtx, s.call(http.MethodGet, "/"+id, url.Values{"fields": {"status_code,status"}}), &st); err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return false, publish.Transient(publish.CodeNetwork, "Warten auf Instagram abgebrochen.", ctxErr)
			}
			if pollErr := pollCtx.Err(); pollErr != nil {
				return false, publish.Transient(publish.CodeServer,
					fmt.Sprintf("Instagram hat %s innerhalb der maximalen Wartezeit nicht verarbeitet.", mediaName), pollErr)
			}
			return false, err
		}
		switch st.StatusCode {
		case "FINISHED":
			return false, nil
		case "PUBLISHED":
			return true, nil
		case "ERROR", "EXPIRED":
			msg := fmt.Sprintf("Instagram konnte %s nicht verarbeiten", mediaName)
			if st.StatusCode == "EXPIRED" {
				msg = "Der Instagram-Medien-Container ist abgelaufen"
			}
			if d := cleanStatusDetail(st.Status, s); d != "" {
				msg += ": " + d
			}
			msg += "."
			return false, publish.Permanent(publish.CodeRejected, msg, nil)
		}
		if isVideo || i < c.pollTries-1 {
			if err := c.sleep(pollCtx, c.pollEvery); err != nil {
				if ctxErr := ctx.Err(); ctxErr != nil {
					return false, publish.Transient(publish.CodeNetwork, "Warten auf Instagram abgebrochen.", ctxErr)
				}
				return false, publish.Transient(publish.CodeServer,
					fmt.Sprintf("Instagram hat %s innerhalb der maximalen Wartezeit nicht verarbeitet.", mediaName), err)
			}
		}
	}
	return false, publish.Transient(publish.CodeServer, fmt.Sprintf("Instagram hat %s noch nicht verarbeitet.", mediaName), nil)
}

func cleanStatusDetail(raw string, s session) string {
	d := strings.Join(strings.Fields(raw), " ")
	if d == "" {
		return ""
	}
	d = publish.Redact(d, s.token, s.proof, s.appSecret)
	d = redactMetaText(d)
	d = strings.TrimSuffix(d, ".")
	if r := []rune(d); len(r) > 300 {
		d = string(r[:300]) + "…"
	}
	return d
}

// TestConnection reads the Page or Instagram account the token belongs to.
func (c *Connector) TestConnection(ctx context.Context, acc publish.Account) (string, error) {
	s, err := c.session(ctx, acc)
	if err != nil {
		return "", err
	}
	if s.settings.Target == TargetInstagram {
		var ig struct {
			ID       string `json:"id"`
			Username string `json:"username"`
		}
		gc := s.call(http.MethodGet, "/"+s.settings.InstagramUserID, url.Values{"fields": {"id,username"}})
		if _, err := c.do(ctx, gc, &ig); err != nil {
			return "", err
		}
		if ig.ID == "" {
			return "", publish.Permanent(publish.CodeInvalidResponse, "Instagram hat kein Konto zurückgegeben.", nil)
		}
		return fmt.Sprintf("Verbunden als @%s (Instagram)", ig.Username), nil
	}
	var page struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	if _, err := c.do(ctx, s.call(http.MethodGet, "/"+s.settings.PageID, url.Values{"fields": {"id,name"}}), &page); err != nil {
		return "", err
	}
	if page.ID == "" {
		return "", publish.Permanent(publish.CodeInvalidResponse, "Facebook hat keine Seite zurückgegeben.", nil)
	}
	return fmt.Sprintf("Verbunden mit der Facebook-Seite „%s“", page.Name), nil
}
