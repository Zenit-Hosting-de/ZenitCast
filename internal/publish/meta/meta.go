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
// shares). Insights need read_insights / instagram_manage_insights; when
// they are not permitted the remaining numbers are still returned.
package meta

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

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
	// InstagramMaxMedia is the maximum number of items in a carousel post.
	InstagramMaxMedia = 10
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
	DefaultContainerPollInterval      = 2 * time.Second
	DefaultContainerPollAttempts      = 10
	DefaultVideoContainerPollInterval = 5 * time.Second
	DefaultVideoContainerPollAttempts = 30
	// refreshLeeway proactively refreshes long-lived user tokens shortly before expiry.
	refreshLeeway = 7 * 24 * time.Hour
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
	// PageAccessToken is the Page token used for the Page and the linked
	// Instagram account.
	PageAccessToken string `json:"pageAccessToken"`
	// UserAccessToken is the long-lived (~60 day) user token used to
	// automatically refresh tokens via fb_exchange_token and /me/accounts.
	UserAccessToken string `json:"userAccessToken,omitempty"`
	// UserTokenExpiresAt records when UserAccessToken expires.
	UserTokenExpiresAt *time.Time `json:"userTokenExpiresAt,omitempty"`
}

// RefreshFunc persists credentials renewed during API operations.
type RefreshFunc func(ctx context.Context, acc publish.Account, res publish.OAuthResult) error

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
	// ContainerPollInterval and ContainerPollAttempts control waiting for
	// an Instagram media container to become FINISHED.
	ContainerPollInterval time.Duration
	ContainerPollAttempts int
	// VideoContainerPollInterval and VideoContainerPollAttempts control
	// waiting for Instagram Reels/Video containers (which process slower).
	VideoContainerPollInterval time.Duration
	VideoContainerPollAttempts int
	// OnRefresh persists renewed tokens when automatic refresh runs.
	OnRefresh RefreshFunc
	// Now is the clock used for token expiry checks, default time.Now.
	// Now is the clock used to compute refreshed token expiry (default time.Now).
	Now func() time.Time
	// Sleep waits between container polls, default a context-aware timer.
	Sleep func(ctx context.Context, d time.Duration) error
}

// Connector talks to the Graph API. Safe for concurrent use.
type Connector struct {
	http           *publish.HTTP
	client         func(ctx context.Context) (ClientConfig, error)
	onRefresh      RefreshFunc
	now            func() time.Time
	scopes         string
	version        string
	graphBase      string
	dialogBase     string
	pageMet        []string
	igMet          []string
	pollEvery      time.Duration
	pollTries      int
	videoPollEvery time.Duration
	videoPollTries int
	sleep          func(ctx context.Context, d time.Duration) error
}

var (
	_ publish.Connector          = (*Connector)(nil)
	_ publish.ConnectionTester   = (*Connector)(nil)
	_ publish.ConnectionVerifier = (*Connector)(nil)
	_ publish.TokenRefresher     = (*Connector)(nil)
	_ publish.OAuthConnector     = (*Connector)(nil)
	_ publish.AccountValidator   = (*Connector)(nil)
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
		o.InstagramMetrics = []string{"views", "reach", "shares"}
	}
	if o.ContainerPollInterval <= 0 {
		o.ContainerPollInterval = DefaultContainerPollInterval
	}
	if o.ContainerPollAttempts <= 0 {
		o.ContainerPollAttempts = DefaultContainerPollAttempts
	}
	if o.VideoContainerPollInterval <= 0 {
		o.VideoContainerPollInterval = DefaultVideoContainerPollInterval
	}
	if o.VideoContainerPollAttempts <= 0 {
		o.VideoContainerPollAttempts = DefaultVideoContainerPollAttempts
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Sleep == nil {
		o.Sleep = sleepCtx
	}
	return &Connector{
		http:           newHTTP(o.HTTPOptions),
		client:         o.Client,
		onRefresh:      o.OnRefresh,
		now:            o.Now,
		scopes:         o.Scopes,
		version:        o.GraphVersion,
		graphBase:      strings.TrimRight(o.GraphBaseURL, "/"),
		dialogBase:     strings.TrimRight(o.DialogBaseURL, "/"),
		pageMet:        o.PageMetrics,
		igMet:          o.InstagramMetrics,
		pollEvery:      o.ContainerPollInterval,
		pollTries:      o.ContainerPollAttempts,
		videoPollEvery: o.VideoContainerPollInterval,
		videoPollTries: o.VideoContainerPollAttempts,
		sleep:          o.Sleep,
	}
}

func sleepCtx(ctx context.Context, d time.Duration) error {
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
		Media:       false, // media upload not implemented yet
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
		MaxMedia:    InstagramMaxMedia,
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
	if l := strings.TrimSpace(pc.LinkURL); l != "" && !validLink(l, false) {
		issues = append(issues, publish.Issue{Code: publish.IssueLink, Message: "Der Link ist keine gültige http(s)-Adresse."})
	}
	return issues
}

func instagramMedia(pc publish.PostContent, st Settings) []publish.MediaItem {
	if len(pc.Media) > 0 {
		return pc.Media
	}
	if img := strings.TrimSpace(st.ImageURL); img != "" {
		return []publish.MediaItem{{Kind: publish.MediaImage, URL: img}}
	}
	return nil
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
	if l := strings.TrimSpace(pc.LinkURL); l != "" && !validLink(l, false) {
		issues = append(issues, publish.Issue{Code: publish.IssueLink, Message: "Der Link ist keine gültige http(s)-Adresse."})
	}
	items := instagramMedia(pc, st)
	if len(items) == 0 {
		issues = append(issues, publish.Issue{
			Code: IssueMediaRequired,
			Message: "Instagram veröffentlicht nur Beiträge mit Bild oder Video. Hänge Medien an den Beitrag an oder hinterlege in den Kontoeinstellungen eine " +
				"öffentliche Bild-URL (https).",
		})
		return issues
	}
	if len(items) > InstagramMaxMedia {
		issues = append(issues, publish.Issue{
			Code:    IssueMediaInvalid,
			Message: fmt.Sprintf("Instagram erlaubt höchstens %d Medien pro Karussell-Beitrag.", InstagramMaxMedia),
		})
	}
	for _, m := range items {
		switch m.Kind {
		case publish.MediaImage, publish.MediaVideo:
			if !validLink(strings.TrimSpace(m.URL), true) {
				issues = append(issues, publish.Issue{
					Code:    IssueMediaInvalid,
					Message: "Die Medien-URL für Instagram muss eine öffentliche https-Adresse sein.",
				})
				return issues
			}
			if m.Kind == publish.MediaVideo && strings.TrimSpace(m.CoverURL) != "" && !validLink(strings.TrimSpace(m.CoverURL), true) {
				issues = append(issues, publish.Issue{
					Code:    IssueMediaInvalid,
					Message: "Die Cover-URL für Instagram-Reels muss eine öffentliche https-Adresse sein.",
				})
				return issues
			}
		default:
			issues = append(issues, publish.Issue{
				Code:    IssueMediaInvalid,
				Message: "Instagram unterstützt nur Bilder und Videos.",
			})
			return issues
		}
	}
	return issues
}

var hashtagRe = regexp.MustCompile(`(?:^|[^\p{L}\p{N}_&/])#[\p{L}\p{N}_]+`)

func countHashtags(s string) int { return len(hashtagRe.FindAllStringIndex(s, -1)) }

func validLink(l string, httpsOnly bool) bool {
	u, err := url.Parse(l)
	if err != nil || u.Host == "" {
		return false
	}
	return u.Scheme == "https" || (!httpsOnly && u.Scheme == "http")
}

var (
	idRe     = regexp.MustCompile(`^[0-9]{1,30}$`)
	postIDRe = regexp.MustCompile(`^[0-9]{1,30}(_[0-9]{1,30})?$`)
)

type session struct {
	acc       publish.Account
	settings  Settings
	creds     Credentials
	token     string
	proof     string
	refreshed bool
}

func (s *session) call(method, path string, params url.Values) graphCall {
	return graphCall{method: method, path: path, params: params, token: s.token, proof: s.proof}
}

// proof returns the appsecret_proof for token, or "" when no app secret is
// configured.
func (c *Connector) proof(ctx context.Context, token string) string {
	cfg, err := c.client(ctx)
	if err != nil || cfg.ClientSecret == "" {
		return ""
	}
	return appSecretProof(cfg.ClientSecret, token)
}

func (c *Connector) canRefresh(creds Credentials) bool {
	return strings.TrimSpace(creds.UserAccessToken) != ""
}

func (c *Connector) needsRefresh(creds Credentials) bool {
	if creds.UserTokenExpiresAt == nil {
		return false
	}
	return !c.now().Add(refreshLeeway).Before(*creds.UserTokenExpiresAt)
}

func (c *Connector) refreshSession(ctx context.Context, s *session) error {
	nc, err := c.refreshCredentials(ctx, s.settings, s.creds)
	if err != nil {
		return err
	}
	s.creds = nc
	s.token = nc.PageAccessToken
	s.proof = c.proof(ctx, nc.PageAccessToken)
	s.refreshed = true
	if c.onRefresh != nil {
		raw, _ := json.Marshal(nc)
		res := publish.OAuthResult{
			Credentials: raw,
			Settings:    s.acc.Settings,
			DisplayName: s.acc.DisplayName,
			ExpiresAt:   nc.UserTokenExpiresAt,
		}
		_ = c.onRefresh(ctx, s.acc, res)
	}
	return nil
}

// doSession sends a Graph API call with the session's token and retries once
// after refreshing the long-lived user/page tokens on a CodeAuth error.
func (c *Connector) doSession(ctx context.Context, s *session, method, path string, params url.Values, out any) (*publish.Response, error) {
	resp, err := c.do(ctx, s.call(method, path, params), out, s.creds.UserAccessToken)
	if err != nil && !s.refreshed && publish.ErrorCode(err) == publish.CodeAuth && c.canRefresh(s.creds) {
		if rerr := c.refreshSession(ctx, s); rerr != nil {
			return nil, rerr
		}
		return c.do(ctx, s.call(method, path, params), out, s.creds.UserAccessToken)
	}
	return resp, err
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
	st.Target = st.target()
	if !idRe.MatchString(st.PageID) {
		return nil, publish.Permanent(publish.CodeInvalidAccount, "Für das Meta-Konto ist keine gültige Seiten-ID hinterlegt.", nil)
	}
	if st.Target == TargetInstagram && !idRe.MatchString(st.InstagramUserID) {
		return nil, publish.Permanent(publish.CodeInvalidAccount,
			"Für das Meta-Konto ist kein Instagram-Konto hinterlegt. Verbinde das Konto neu.", nil)
	}
	s := &session{
		acc:      acc,
		settings: st,
		creds:    creds,
		token:    creds.PageAccessToken,
		proof:    c.proof(ctx, creds.PageAccessToken),
	}
	if creds.PageAccessToken == "" || (c.canRefresh(creds) && c.needsRefresh(creds)) {
		if !c.canRefresh(creds) {
			return nil, publish.Permanent(publish.CodeAuth, "Für das Meta-Konto ist kein Zugriffstoken hinterlegt.", nil)
		}
		if err := c.refreshSession(ctx, s); err != nil {
			return nil, err
		}
	}
	return s, nil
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

func (c *Connector) publishPage(ctx context.Context, s *session, pc publish.PostContent) (publish.PublishResult, error) {
	caps := c.Capabilities()
	caps.DisplayName = "Facebook"
	if issues := validatePage(pc, caps); len(issues) > 0 {
		return publish.PublishResult{}, publish.Permanent(publish.CodeInvalidContent, issues[0].Message, nil)
	}
	params := url.Values{"message": {pc.Render()}}
	if l := strings.TrimSpace(pc.LinkURL); l != "" {
		params.Set("link", l)
	}
	var res idResponse
	if _, err := c.doSession(ctx, s, http.MethodPost, "/"+s.settings.PageID+"/feed", params, &res); err != nil {
		return publish.PublishResult{}, err
	}
	if !postIDRe.MatchString(res.ID) {
		return publish.PublishResult{}, publish.Permanent(publish.CodeInvalidResponse, "Facebook hat keine Beitrags-ID zurückgegeben.", nil)
	}
	return publish.PublishResult{ExternalID: res.ID, URL: "https://www.facebook.com/" + res.ID}, nil
}

// igAttemptState is the Instagram state persisted with publish.Attempt.
type igAttemptState struct {
	// ContainerID of the media container (single image, Reel, or carousel parent)
	// the latest attempt created.
	ContainerID string `json:"containerId,omitempty"`
	// ChildIDs holds carousel child container IDs created during a carousel publish.
	ChildIDs []string `json:"childIds,omitempty"`
	// IsVideo records whether video polling parameters apply on resume.
	IsVideo bool `json:"isVideo,omitempty"`
}

// igFirstAttemptSkew tolerates clock differences to Instagram when
// comparing a media timestamp with publish.Attempt.FirstAttemptAt.
const igFirstAttemptSkew = time.Minute

func saveIGState(ctx context.Context, at publish.Attempt, st igAttemptState) error {
	if at.SaveState == nil {
		return nil
	}
	b, err := json.Marshal(st)
	if err == nil {
		err = at.SaveState(ctx, b)
	}
	if err != nil {
		return publish.Transient(publish.CodeServer, "Instagram: Versuchsstatus konnte nicht gespeichert werden.", err)
	}
	return nil
}

// publishInstagram creates media container(s) (single image, Reel/video, or
// 2..10-item carousel) and publishes them. Container state is persisted with
// publish.Attempt before media_publish so retries safely resume without
// creating duplicate posts.
func (c *Connector) publishInstagram(ctx context.Context, s *session, pc publish.PostContent) (publish.PublishResult, error) {
	if issues := validateInstagram(pc, s.settings); len(issues) > 0 {
		return publish.PublishResult{}, publish.Permanent(publish.CodeInvalidContent, issues[0].Message, nil)
	}
	igID := s.settings.InstagramUserID
	caption := pc.Render()
	items := instagramMedia(pc, s.settings)
	at, _ := publish.AttemptFrom(ctx)
	containerID, isVideo, res, done, err := c.resumeInstagram(ctx, s, at, caption)
	if err != nil || done {
		return res, err
	}
	if containerID == "" {
		switch {
		case len(items) == 1 && items[0].Kind == publish.MediaVideo:
			isVideo = true
			containerID, err = c.createReelContainer(ctx, s, igID, items[0], caption)
			if err != nil {
				return publish.PublishResult{}, err
			}
			if err := saveIGState(ctx, at, igAttemptState{ContainerID: containerID, IsVideo: true}); err != nil {
				return publish.PublishResult{}, err
			}
		case len(items) >= 2:
			var childIDs []string
			childIDs, isVideo, err = c.createCarouselChildren(ctx, s, igID, items)
			if err != nil {
				return publish.PublishResult{}, err
			}
			containerID, err = c.createCarouselContainer(ctx, s, igID, childIDs, caption)
			if err != nil {
				return publish.PublishResult{}, err
			}
			if err := saveIGState(ctx, at, igAttemptState{ContainerID: containerID, ChildIDs: childIDs, IsVideo: isVideo}); err != nil {
				return publish.PublishResult{}, err
			}
		default:
			containerID, err = c.createImageContainer(ctx, s, igID, items[0], caption)
			if err != nil {
				return publish.PublishResult{}, err
			}
			if err := saveIGState(ctx, at, igAttemptState{ContainerID: containerID}); err != nil {
				return publish.PublishResult{}, err
			}
		}
	}
	if err := c.waitForContainer(ctx, s, containerID, isVideo); err != nil {
		return publish.PublishResult{}, err
	}
	var media idResponse
	if _, err := c.doSession(ctx, s, http.MethodPost, "/"+igID+"/media_publish", url.Values{"creation_id": {containerID}}, &media); err != nil {
		return publish.PublishResult{}, err
	}
	if !idRe.MatchString(media.ID) {
		return publish.PublishResult{}, publish.Permanent(publish.CodeInvalidResponse, "Instagram hat keine Medien-ID zurückgegeben.", nil)
	}
	return c.instagramResult(ctx, s, media.ID), nil
}

func (c *Connector) createImageContainer(ctx context.Context, s *session, igID string, item publish.MediaItem, caption string) (string, error) {
	var container idResponse
	params := url.Values{"image_url": {strings.TrimSpace(item.URL)}, "caption": {caption}}
	if _, err := c.doSession(ctx, s, http.MethodPost, "/"+igID+"/media", params, &container); err != nil {
		return "", err
	}
	if !idRe.MatchString(container.ID) {
		return "", publish.Permanent(publish.CodeInvalidResponse, "Instagram hat keine Container-ID zurückgegeben.", nil)
	}
	return container.ID, nil
}

func (c *Connector) createReelContainer(ctx context.Context, s *session, igID string, item publish.MediaItem, caption string) (string, error) {
	var container idResponse
	params := url.Values{
		"media_type":    {"REELS"},
		"video_url":     {strings.TrimSpace(item.URL)},
		"caption":       {caption},
		"share_to_feed": {"true"},
	}
	if cover := strings.TrimSpace(item.CoverURL); cover != "" {
		params.Set("cover_url", cover)
	}
	if _, err := c.doSession(ctx, s, http.MethodPost, "/"+igID+"/media", params, &container); err != nil {
		return "", err
	}
	if !idRe.MatchString(container.ID) {
		return "", publish.Permanent(publish.CodeInvalidResponse, "Instagram hat keine Container-ID für das Reel zurückgegeben.", nil)
	}
	return container.ID, nil
}

func (c *Connector) createCarouselChildren(ctx context.Context, s *session, igID string, items []publish.MediaItem) ([]string, bool, error) {
	childIDs := make([]string, 0, len(items))
	hasVideo := false
	for _, item := range items {
		params := url.Values{"is_carousel_item": {"true"}}
		if item.Kind == publish.MediaVideo {
			hasVideo = true
			params.Set("media_type", "VIDEO")
			params.Set("video_url", strings.TrimSpace(item.URL))
			if cover := strings.TrimSpace(item.CoverURL); cover != "" {
				params.Set("cover_url", cover)
			}
		} else {
			params.Set("image_url", strings.TrimSpace(item.URL))
		}
		var child idResponse
		if _, err := c.doSession(ctx, s, http.MethodPost, "/"+igID+"/media", params, &child); err != nil {
			return nil, hasVideo, err
		}
		if !idRe.MatchString(child.ID) {
			return nil, hasVideo, publish.Permanent(publish.CodeInvalidResponse, "Instagram hat keine Container-ID für das Karussell-Element zurückgegeben.", nil)
		}
		if item.Kind == publish.MediaVideo {
			if err := c.waitForContainer(ctx, s, child.ID, true); err != nil {
				return nil, hasVideo, err
			}
		}
		childIDs = append(childIDs, child.ID)
	}
	return childIDs, hasVideo, nil
}

func (c *Connector) createCarouselContainer(ctx context.Context, s *session, igID string, childIDs []string, caption string) (string, error) {
	params := url.Values{
		"media_type": {"CAROUSEL"},
		"children":   {strings.Join(childIDs, ",")},
		"caption":    {caption},
	}
	var parent idResponse
	if _, err := c.doSession(ctx, s, http.MethodPost, "/"+igID+"/media", params, &parent); err != nil {
		return "", err
	}
	if !idRe.MatchString(parent.ID) {
		return "", publish.Permanent(publish.CodeInvalidResponse, "Instagram hat keine Container-ID für das Karussell zurückgegeben.", nil)
	}
	return parent.ID, nil
}

// instagramResult returns the result for the published media id. The
// permalink is best effort: the post exists, so a failure here must not turn
// the publication into an error.
func (c *Connector) instagramResult(ctx context.Context, s *session, id string) publish.PublishResult {
	res := publish.PublishResult{ExternalID: id}
	var pl struct {
		Permalink string `json:"permalink"`
	}
	if _, err := c.doSession(ctx, s, http.MethodGet, "/"+id, url.Values{"fields": {"permalink"}}, &pl); err == nil &&
		validLink(pl.Permalink, true) {
		res.URL = pl.Permalink
	}
	return res
}

// resumeInstagram checks the container an earlier attempt stored (see
// igAttemptState). It returns the container ID to publish if that container
// can still be published, whether video polling applies, the result (done) if
// it was already published, and nothing if a new container is needed (no
// stored container, or one that failed, expired or no longer exists).
func (c *Connector) resumeInstagram(ctx context.Context, s *session, at publish.Attempt, caption string) (string, bool, publish.PublishResult, bool, error) {
	var st igAttemptState
	if at.Number < 2 || len(at.State) == 0 || json.Unmarshal(at.State, &st) != nil || !idRe.MatchString(st.ContainerID) {
		return "", false, publish.PublishResult{}, false, nil
	}
	var cs struct {
		StatusCode string `json:"status_code"`
	}
	if _, err := c.doSession(ctx, s, http.MethodGet, "/"+st.ContainerID, url.Values{"fields": {"status_code,status"}}, &cs); err != nil {
		if publish.ErrorCode(err) == publish.CodeNotFound {
			return "", false, publish.PublishResult{}, false, nil
		}
		return "", false, publish.PublishResult{}, false, err
	}
	switch cs.StatusCode {
	case "PUBLISHED":
		id, err := c.findInstagramMedia(ctx, s, caption, at.FirstAttemptAt)
		if err != nil {
			return "", false, publish.PublishResult{}, false, err
		}
		return "", false, c.instagramResult(ctx, s, id), true, nil
	case "FINISHED", "IN_PROGRESS":
		return st.ContainerID, st.IsVideo, publish.PublishResult{}, false, nil
	}
	return "", false, publish.PublishResult{}, false, nil
}

// findInstagramMedia looks for the account's media with the given caption
// published since firstAttempt (minus igFirstAttemptSkew). It is used for a
// container that is PUBLISHED, so a miss is a permanent error rather than a
// reason to post again.
func (c *Connector) findInstagramMedia(ctx context.Context, s *session, caption string, firstAttempt time.Time) (string, error) {
	var resp struct {
		Data []struct {
			ID        string `json:"id"`
			Caption   string `json:"caption"`
			Timestamp string `json:"timestamp"`
		} `json:"data"`
	}
	params := url.Values{"fields": {"id,caption,timestamp"}, "limit": {"25"}}
	if _, err := c.doSession(ctx, s, http.MethodGet, "/"+s.settings.InstagramUserID+"/media", params, &resp); err != nil {
		return "", err
	}
	for _, m := range resp.Data {
		if !idRe.MatchString(m.ID) || strings.TrimSpace(m.Caption) != strings.TrimSpace(caption) {
			continue
		}
		if !firstAttempt.IsZero() {
			ts, err := time.Parse("2006-01-02T15:04:05-0700", m.Timestamp)
			if err != nil || ts.Before(firstAttempt.Add(-igFirstAttemptSkew)) {
				continue
			}
		}
		return m.ID, nil
	}
	return "", publish.Permanent(publish.CodeInvalidResponse,
		"Instagram hat den Beitrag bereits veröffentlicht, er wurde aber nicht gefunden.", nil)
}

// waitForContainer polls status_code until FINISHED. ERROR and EXPIRED are
// permanent; still IN_PROGRESS after all attempts is transient.
func (c *Connector) waitForContainer(ctx context.Context, s *session, id string, isVideo bool) error {
	pollTries, pollEvery := c.pollTries, c.pollEvery
	label := "das Bild"
	if isVideo {
		pollTries, pollEvery = c.videoPollTries, c.videoPollEvery
		label = "das Video"
	}
	for i := 0; i < pollTries; i++ {
		var st struct {
			StatusCode string `json:"status_code"`
			Status     string `json:"status"`
		}
		if _, err := c.doSession(ctx, s, http.MethodGet, "/"+id, url.Values{"fields": {"status_code,status"}}, &st); err != nil {
			return err
		}
		switch st.StatusCode {
		case "FINISHED", "PUBLISHED":
			return nil
		case "ERROR", "EXPIRED":
			msg := "Instagram konnte " + label + " nicht verarbeiten"
			if st.StatusCode == "EXPIRED" {
				msg = "Der Instagram-Container für " + label + " ist abgelaufen"
			}
			if d := strings.TrimSpace(st.Status); d != "" && utf8.RuneCountInString(d) < 300 {
				msg += ": " + strings.TrimSuffix(d, ".")
			}
			msg += "."
			return publish.Permanent(publish.CodeRejected, msg, nil)
		}
		if i < pollTries-1 {
			if err := c.sleep(ctx, pollEvery); err != nil {
				return publish.Transient(publish.CodeNetwork, "Warten auf Instagram abgebrochen.", err)
			}
		}
	}
	return publish.Transient(publish.CodeServer, "Instagram hat "+label+" noch nicht verarbeitet.", nil)
}

// VerifyConnection checks the Page or Instagram account via the Graph API and
// returns structured health information including token expiry and refresh status.
func (c *Connector) VerifyConnection(ctx context.Context, acc publish.Account) (publish.VerifyResult, error) {
	now := c.now().UTC()
	var rawCreds Credentials
	_ = acc.DecodeCredentials(&rawCreds)

	s, err := c.session(ctx, acc)
	if err != nil {
		return publish.VerifyResult{
			OK:             false,
			Status:         publish.VerifyStatusForError(err),
			Message:        publish.VerifyErrorMessage(err),
			AccountName:    acc.DisplayName,
			TokenExpiresAt: rawCreds.UserTokenExpiresAt,
			CanRefresh:     c.canRefresh(rawCreds),
			NeedsRefresh:   c.needsRefresh(rawCreds),
			CheckedAt:      now,
		}, err
	}
	if s.settings.Target == TargetInstagram {
		var ig struct {
			ID       string `json:"id"`
			Username string `json:"username"`
		}
		if _, err := c.doSession(ctx, s, http.MethodGet, "/"+s.settings.InstagramUserID, url.Values{"fields": {"id,username"}}, &ig); err != nil {
			return publish.VerifyResult{
				OK:             false,
				Status:         publish.VerifyStatusForError(err),
				Message:        publish.VerifyErrorMessage(err),
				AccountName:    acc.DisplayName,
				TokenExpiresAt: s.creds.UserTokenExpiresAt,
				CanRefresh:     c.canRefresh(s.creds),
				NeedsRefresh:   c.needsRefresh(s.creds),
				CheckedAt:      now,
			}, err
		}
		if ig.ID == "" {
			err := publish.Permanent(publish.CodeInvalidResponse, "Instagram hat kein Konto zurückgegeben.", nil)
			return publish.VerifyResult{
				OK:             false,
				Status:         publish.StatusError,
				Message:        err.Message,
				AccountName:    acc.DisplayName,
				TokenExpiresAt: s.creds.UserTokenExpiresAt,
				CanRefresh:     c.canRefresh(s.creds),
				NeedsRefresh:   c.needsRefresh(s.creds),
				CheckedAt:      now,
			}, err
		}
		name := "@" + ig.Username
		return publish.VerifyResult{
			OK:             true,
			Status:         publish.StatusConnected,
			Message:        fmt.Sprintf("Verbunden als %s (Instagram)", name),
			AccountName:    name,
			TokenExpiresAt: s.creds.UserTokenExpiresAt,
			CanRefresh:     c.canRefresh(s.creds),
			NeedsRefresh:   c.needsRefresh(s.creds),
			CheckedAt:      now,
		}, nil
	}
	var page struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	if _, err := c.doSession(ctx, s, http.MethodGet, "/"+s.settings.PageID, url.Values{"fields": {"id,name"}}, &page); err != nil {
		return publish.VerifyResult{
			OK:             false,
			Status:         publish.VerifyStatusForError(err),
			Message:        publish.VerifyErrorMessage(err),
			AccountName:    acc.DisplayName,
			TokenExpiresAt: s.creds.UserTokenExpiresAt,
			CanRefresh:     c.canRefresh(s.creds),
			NeedsRefresh:   c.needsRefresh(s.creds),
			CheckedAt:      now,
		}, err
	}
	if page.ID == "" {
		err := publish.Permanent(publish.CodeInvalidResponse, "Facebook hat keine Seite zurückgegeben.", nil)
		return publish.VerifyResult{
			OK:             false,
			Status:         publish.StatusError,
			Message:        err.Message,
			AccountName:    acc.DisplayName,
			TokenExpiresAt: s.creds.UserTokenExpiresAt,
			CanRefresh:     c.canRefresh(s.creds),
			NeedsRefresh:   c.needsRefresh(s.creds),
			CheckedAt:      now,
		}, err
	}
	return publish.VerifyResult{
		OK:             true,
		Status:         publish.StatusConnected,
		Message:        fmt.Sprintf("Verbunden mit der Facebook-Seite „%s“", page.Name),
		AccountName:    page.Name,
		TokenExpiresAt: s.creds.UserTokenExpiresAt,
		CanRefresh:     c.canRefresh(s.creds),
		NeedsRefresh:   c.needsRefresh(s.creds),
		CheckedAt:      now,
	}, nil
}

// TestConnection reads the Page or Instagram account the token belongs to.
func (c *Connector) TestConnection(ctx context.Context, acc publish.Account) (string, error) {
	res, err := c.VerifyConnection(ctx, acc)
	if err != nil {
		return "", err
	}
	return res.Message, nil
}
