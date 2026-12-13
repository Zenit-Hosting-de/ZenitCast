// Package tiktok implements the TikTok connector via the official TikTok Open
// API v2 (OAuth2 with PKCE, Content Posting API for video PULL_FROM_URL /
// FILE_UPLOAD and photo posts, publish status polling with Attempt resumption,
// video metrics, and connection verification).
package tiktok

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
)

// Limits and defaults.
const (
	// MaxLength is the maximum TikTok caption/description length.
	MaxLength = 2200
	// MaxTitleLength is the maximum photo post title length (UTF-16/runes).
	MaxTitleLength = 90
	// MaxPhotos is the maximum number of images in a TikTok photo post.
	MaxPhotos = 35
	// DefaultAuthBaseURL is the TikTok OAuth authorization base.
	DefaultAuthBaseURL = "https://www.tiktok.com"
	// DefaultAPIBaseURL is the TikTok Open API v2 base.
	DefaultAPIBaseURL = "https://open.tiktokapis.com"
	// DefaultScopes requested during OAuth connect.
	DefaultScopes = "user.info.basic,video.publish,video.upload,video.list"
	// DefaultPollInterval is the default delay between publish status polls.
	DefaultPollInterval = 3 * time.Second
	// DefaultPollAttempts is the default number of publish status poll attempts.
	DefaultPollAttempts = 20
	// DefaultChunkSize is the default FILE_UPLOAD chunk size (10 MiB).
	DefaultChunkSize = 10 * 1024 * 1024
	// refreshLeeway refreshes access tokens shortly before they expire.
	refreshLeeway = 5 * time.Minute
	// verifyRefreshThreshold marks a token as needing refresh in VerifyResult.
	verifyRefreshThreshold = 15 * time.Minute
)

// Privacy levels supported by TikTok Content Posting API.
const (
	PrivacyPublicToEveryone    = "PUBLIC_TO_EVERYONE"
	PrivacyMutualFollowFriends = "MUTUAL_FOLLOW_FRIENDS"
	PrivacyFollowerOfCreator   = "FOLLOWER_OF_CREATOR"
	PrivacySelfOnly            = "SELF_ONLY"
)

// Issue codes specific to TikTok validation.
const (
	IssueMediaRequired = "media-required"
	IssueMediaInvalid  = "invalid-media"
)

func validPrivacyLevel(v string) bool {
	switch strings.ToUpper(strings.TrimSpace(v)) {
	case PrivacyPublicToEveryone, PrivacyMutualFollowFriends, PrivacyFollowerOfCreator, PrivacySelfOnly:
		return true
	}
	return false
}

// Settings are the non-secret settings of a TikTok account.
type Settings struct {
	OpenID         string `json:"openId,omitempty"`
	Username       string `json:"username,omitempty"`
	DisplayName    string `json:"displayName,omitempty"`
	PrivacyLevel   string `json:"privacyLevel,omitempty"`
	DisableDuet    bool   `json:"disableDuet,omitempty"`
	DisableComment bool   `json:"disableComment,omitempty"`
	DisableStitch  bool   `json:"disableStitch,omitempty"`
	// VideoURL is an optional fallback HTTPS video URL when PostContent.Media is empty.
	VideoURL string `json:"videoUrl,omitempty"`
}

// Credentials is the decrypted credential blob of a TikTok account.
type Credentials struct {
	AccessToken      string     `json:"accessToken"`
	ExpiresAt        *time.Time `json:"expiresAt,omitempty"`
	RefreshToken     string     `json:"refreshToken,omitempty"`
	RefreshExpiresAt *time.Time `json:"refreshExpiresAt,omitempty"`
	OpenID           string     `json:"openId,omitempty"`
	Scope            string     `json:"scope,omitempty"`
}

// ClientConfig holds the TikTok app credentials (client_key as ClientID and
// client_secret as ClientSecret).
type ClientConfig struct {
	ClientID     string
	ClientSecret string
}

// RefreshFunc persists renewed tokens after an automatic refresh.
type RefreshFunc func(ctx context.Context, acc publish.Account, res publish.OAuthResult) error

// Options configure the TikTok connector.
type Options struct {
	HTTP         *publish.HTTP
	HTTPOptions  publish.HTTPOptions
	Client       func(ctx context.Context) (ClientConfig, error)
	ClientID     string
	ClientSecret string
	OnRefresh    RefreshFunc
	Scopes       string
	AuthBaseURL  string
	APIBaseURL   string
	PollInterval time.Duration
	PollAttempts int
	ChunkSize    int
	Sleep        func(ctx context.Context, d time.Duration) error
	Now          func() time.Time
}

// Connector talks to the TikTok Open API v2. Safe for concurrent use.
type Connector struct {
	http      *publish.HTTP
	client    func(ctx context.Context) (ClientConfig, error)
	onRefresh RefreshFunc
	scopes    string
	authBase  string
	apiBase   string
	pollEvery time.Duration
	pollTries int
	chunkSize int
	sleep     func(ctx context.Context, d time.Duration) error
	now       func() time.Time
}

var (
	_ publish.Connector          = (*Connector)(nil)
	_ publish.ConnectionTester   = (*Connector)(nil)
	_ publish.ConnectionVerifier = (*Connector)(nil)
	_ publish.TokenRefresher     = (*Connector)(nil)
	_ publish.OAuthConnector     = (*Connector)(nil)
	_ publish.AccountValidator   = (*Connector)(nil)
)

// New returns a TikTok connector.
func New(o Options) *Connector {
	if o.HTTP == nil {
		o.HTTP = newHTTP(o.HTTPOptions)
	}
	if o.Client == nil {
		cfg := ClientConfig{ClientID: o.ClientID, ClientSecret: o.ClientSecret}
		o.Client = func(context.Context) (ClientConfig, error) { return cfg, nil }
	}
	if o.Scopes == "" {
		o.Scopes = DefaultScopes
	}
	if o.AuthBaseURL == "" {
		o.AuthBaseURL = DefaultAuthBaseURL
	}
	if o.APIBaseURL == "" {
		o.APIBaseURL = DefaultAPIBaseURL
	}
	if o.PollInterval <= 0 {
		o.PollInterval = DefaultPollInterval
	}
	if o.PollAttempts <= 0 {
		o.PollAttempts = DefaultPollAttempts
	}
	if o.ChunkSize <= 0 {
		o.ChunkSize = DefaultChunkSize
	}
	if o.Sleep == nil {
		o.Sleep = sleepCtx
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	return &Connector{
		http:      o.HTTP,
		client:    o.Client,
		onRefresh: o.OnRefresh,
		scopes:    o.Scopes,
		authBase:  strings.TrimRight(o.AuthBaseURL, "/"),
		apiBase:   strings.TrimRight(o.APIBaseURL, "/"),
		pollEvery: o.PollInterval,
		pollTries: o.PollAttempts,
		chunkSize: o.ChunkSize,
		sleep:     o.Sleep,
		now:       o.Now,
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

func (c *Connector) Platform() string { return domain.PlatformTikTok }

func (c *Connector) Capabilities() publish.Capabilities {
	return publish.Capabilities{
		DisplayName: "TikTok",
		MaxLength:   MaxLength,
		Media:       true,
		MaxMedia:    MaxPhotos,
		Metrics:     true,
		OAuth:       true,
		Auth:        publish.AuthOAuth,
	}
}

func (c *Connector) CapabilitiesFor(_ context.Context, _ publish.Account) publish.Capabilities {
	return c.Capabilities()
}

func (c *Connector) Validate(pc publish.PostContent) []publish.Issue {
	return validateContent(pc, Settings{}, c.Capabilities())
}

func (c *Connector) ValidateFor(_ context.Context, acc publish.Account, pc publish.PostContent) []publish.Issue {
	var st Settings
	_ = acc.DecodeSettings(&st)
	return validateContent(pc, st, c.Capabilities())
}

func validateContent(pc publish.PostContent, st Settings, caps publish.Capabilities) []publish.Issue {
	issues := publish.ValidateLength(pc.Render(), caps)
	if l := strings.TrimSpace(pc.LinkURL); l != "" && !validURL(l, false) {
		issues = append(issues, publish.Issue{Code: publish.IssueLink, Message: "Der Link ist keine gültige http(s)-Adresse."})
	}
	items := effectiveMedia(pc, st)
	if len(items) == 0 {
		issues = append(issues, publish.Issue{
			Code:    IssueMediaRequired,
			Message: "TikTok benötigt ein Video oder 1 bis 35 Fotos.",
		})
		return issues
	}
	var videos, images int
	for _, m := range items {
		switch m.Kind {
		case publish.MediaVideo:
			videos++
			if len(m.Data) == 0 && strings.TrimSpace(m.LocalPath) == "" && !validURL(strings.TrimSpace(m.URL), true) {
				issues = append(issues, publish.Issue{
					Code:    IssueMediaInvalid,
					Message: "Für TikTok-Videos muss eine öffentliche https-URL oder eine lokale Videodatei angegeben werden.",
				})
			}
		case publish.MediaImage:
			images++
			if !validURL(strings.TrimSpace(m.URL), true) {
				issues = append(issues, publish.Issue{
					Code:    IssueMediaInvalid,
					Message: "TikTok-Foto-Beiträge erfordern öffentliche https-Bild-URLs.",
				})
			}
		default:
			issues = append(issues, publish.Issue{
				Code:    IssueMediaInvalid,
				Message: "TikTok unterstützt nur Video- oder Foto-Beiträge.",
			})
		}
	}
	if videos > 0 && images > 0 {
		issues = append(issues, publish.Issue{
			Code:    IssueMediaInvalid,
			Message: "TikTok erlaubt keine Kombination aus Video und Fotos im selben Beitrag.",
		})
	}
	if videos > 1 {
		issues = append(issues, publish.Issue{
			Code:    IssueMediaInvalid,
			Message: "TikTok erlaubt höchstens ein Video pro Beitrag.",
		})
	}
	if images > MaxPhotos {
		issues = append(issues, publish.Issue{
			Code:    IssueMediaInvalid,
			Message: fmt.Sprintf("TikTok erlaubt höchstens %d Fotos pro Beitrag.", MaxPhotos),
		})
	}
	return issues
}

func effectiveMedia(pc publish.PostContent, st Settings) []publish.MediaItem {
	if len(pc.Media) > 0 {
		return pc.Media
	}
	if u := strings.TrimSpace(st.VideoURL); u != "" {
		return []publish.MediaItem{{Kind: publish.MediaVideo, URL: u}}
	}
	return nil
}

func validURL(raw string, httpsOnly bool) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return false
	}
	return u.Scheme == "https" || (!httpsOnly && u.Scheme == "http")
}

// session holds decoded account state for one API operation.
type session struct {
	acc       publish.Account
	settings  Settings
	creds     Credentials
	refreshed bool
}

func (c *Connector) canRefresh(creds Credentials) bool {
	if creds.RefreshToken == "" {
		return false
	}
	return creds.RefreshExpiresAt == nil || c.now().Before(*creds.RefreshExpiresAt)
}

func (c *Connector) needsRefresh(creds Credentials) bool {
	if creds.AccessToken == "" {
		return true
	}
	return creds.ExpiresAt != nil && !c.now().Add(verifyRefreshThreshold).Before(*creds.ExpiresAt)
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
		if !c.canRefresh(creds) {
			return nil, publish.Permanent(publish.CodeAuth,
				"Das TikTok-Zugriffstoken ist abgelaufen. Verbinde das Konto neu.", nil)
		}
		if err := c.refreshSession(ctx, s); err != nil {
			return nil, err
		}
	}
	return s, nil
}

func (c *Connector) refreshSession(ctx context.Context, s *session) error {
	nc, err := c.refreshToken(ctx, s.creds)
	if err != nil {
		return err
	}
	s.creds = nc
	s.refreshed = true
	if c.onRefresh != nil {
		res := publish.OAuthResult{
			Credentials: mustJSON(nc),
			Settings:    s.acc.Settings,
			DisplayName: s.acc.DisplayName,
			ExpiresAt:   nc.ExpiresAt,
		}
		_ = c.onRefresh(ctx, s.acc, res)
	}
	return nil
}

// doJSON sends an authenticated JSON request to TikTok Open API v2, unwraps
// the standard {"data": ..., "error": {"code": "ok"}} envelope, and retries
// once after refreshing the token on authentication errors.
func (c *Connector) doJSON(ctx context.Context, s *session, method, pathAndQuery string, body any, dataOut any) error {
	var payload []byte
	if body != nil {
		payload, _ = json.Marshal(body)
	}
	for attempt := 0; ; attempt++ {
		var rd io.Reader
		if payload != nil {
			rd = bytes.NewReader(payload)
		}
		req, err := http.NewRequestWithContext(ctx, method, c.apiBase+pathAndQuery, rd)
		if err != nil {
			return publish.Permanent(publish.CodeInvalidAccount, "Anfrage konnte nicht erstellt werden.", nil)
		}
		req.Header.Set("Authorization", "Bearer "+s.creds.AccessToken)
		if payload != nil {
			req.Header.Set("Content-Type", "application/json; charset=UTF-8")
		}
		var env struct {
			Data  json.RawMessage `json:"data"`
			Error apiError        `json:"error"`
		}
		resp, err := c.http.Do(req, &env, s.creds.AccessToken, s.creds.RefreshToken)
		if err != nil {
			var pe *publish.Error
			if attempt == 0 && !s.refreshed && errors.As(err, &pe) &&
				pe.Status == http.StatusUnauthorized && c.canRefresh(s.creds) {
				if rerr := c.refreshSession(ctx, s); rerr != nil {
					return rerr
				}
				continue
			}
			return err
		}
		if !env.Error.isOK() {
			apiErr := mapAPIError(env.Error, resp.Status, s.creds.AccessToken, s.creds.RefreshToken)
			if attempt == 0 && !s.refreshed && publish.ErrorCode(apiErr) == publish.CodeAuth &&
				strings.EqualFold(env.Error.Code, "access_token_invalid") && c.canRefresh(s.creds) {
				if rerr := c.refreshSession(ctx, s); rerr != nil {
					return rerr
				}
				continue
			}
			return apiErr
		}
		if dataOut != nil && len(env.Data) > 0 && string(env.Data) != "null" {
			if err := json.Unmarshal(env.Data, dataOut); err != nil {
				return publish.Permanent(publish.CodeInvalidResponse, "Antwort von TikTok ist ungültig.", nil)
			}
		}
		return nil
	}
}

type creatorInfo struct {
	CreatorAvatarURL         string   `json:"creator_avatar_url"`
	CreatorUsername          string   `json:"creator_username"`
	CreatorNickname          string   `json:"creator_nickname"`
	PrivacyLevelOptions      []string `json:"privacy_level_options"`
	CommentDisabled          bool     `json:"comment_disabled"`
	DuetDisabled             bool     `json:"duet_disabled"`
	StitchDisabled           bool     `json:"stitch_disabled"`
	MaxVideoPostDurationSec  int      `json:"max_video_post_duration_sec"`
}

func (c *Connector) queryCreatorInfo(ctx context.Context, s *session) (creatorInfo, error) {
	var info creatorInfo
	if err := c.doJSON(ctx, s, http.MethodPost, "/v2/post/publish/creator_info/query/", map[string]any{}, &info); err != nil {
		return creatorInfo{}, err
	}
	return info, nil
}

func resolvePrivacyLevel(configured string, options []string) (string, error) {
	want := strings.ToUpper(strings.TrimSpace(configured))
	if want != "" {
		if !validPrivacyLevel(want) {
			return "", publish.Permanent(publish.CodeRejected,
				"TikTok: Die gewählte Privatsphäre-Einstellung ist ungültig.", nil)
		}
		if len(options) > 0 && !containsFold(options, want) {
			return "", publish.Permanent(publish.CodeRejected,
				fmt.Sprintf("TikTok: Die Privatsphäre-Einstellung „%s“ ist für dieses Konto nicht zulässig (erlaubt: %s).",
					want, strings.Join(options, ", ")), nil)
		}
		return want, nil
	}
	if len(options) == 0 {
		return PrivacyPublicToEveryone, nil
	}
	if containsFold(options, PrivacyPublicToEveryone) {
		return PrivacyPublicToEveryone, nil
	}
	if containsFold(options, PrivacySelfOnly) {
		return PrivacySelfOnly, nil
	}
	return options[0], nil
}

func containsFold(list []string, target string) bool {
	for _, s := range list {
		if strings.EqualFold(strings.TrimSpace(s), target) {
			return true
		}
	}
	return false
}

// attemptState persists publish_id across retries so status polling can resume
// safely without initiating a duplicate upload.
type attemptState struct {
	PublishID string `json:"publishId"`
	MediaType string `json:"mediaType,omitempty"`
}

// Publish uploads a video (PULL_FROM_URL or FILE_UPLOAD) or 1..35 photos
// (DIRECT_POST) via the TikTok Content Posting API and polls until completion.
func (c *Connector) Publish(ctx context.Context, acc publish.Account, pc publish.PostContent, _ string) (publish.PublishResult, error) {
	s, err := c.session(ctx, acc)
	if err != nil {
		return publish.PublishResult{}, err
	}
	if issues := validateContent(pc, s.settings, c.Capabilities()); len(issues) > 0 {
		return publish.PublishResult{}, publish.Permanent(publish.CodeInvalidContent, issues[0].Message, nil)
	}
	at, _ := publish.AttemptFrom(ctx)
	if at.Number >= 2 && len(at.State) > 0 {
		var saved attemptState
		if json.Unmarshal(at.State, &saved) == nil && saved.PublishID != "" {
			return c.pollPublishStatus(ctx, s, saved.PublishID)
		}
	}

	info, err := c.queryCreatorInfo(ctx, s)
	if err != nil {
		return publish.PublishResult{}, err
	}
	if info.CreatorUsername != "" && s.settings.Username == "" {
		s.settings.Username = info.CreatorUsername
	}
	privacy, err := resolvePrivacyLevel(s.settings.PrivacyLevel, info.PrivacyLevelOptions)
	if err != nil {
		return publish.PublishResult{}, err
	}

	items := effectiveMedia(pc, s.settings)
	caption := pc.Render()
	var publishID string
	var mediaType string

	if items[0].Kind == publish.MediaVideo {
		mediaType = "VIDEO"
		publishID, err = c.initAndUploadVideo(ctx, s, items[0], caption, privacy, info)
	} else {
		mediaType = "PHOTO"
		publishID, err = c.initPhotos(ctx, s, items, caption, privacy, info)
	}
	if err != nil {
		return publish.PublishResult{}, err
	}

	if at.SaveState != nil {
		b, err := json.Marshal(attemptState{PublishID: publishID, MediaType: mediaType})
		if err == nil {
			err = at.SaveState(ctx, b)
		}
		if err != nil {
			return publish.PublishResult{}, publish.Transient(publish.CodeServer,
				"TikTok: Versuchsstatus konnte nicht gespeichert werden.", err)
		}
	}
	return c.pollPublishStatus(ctx, s, publishID)
}

func (c *Connector) initAndUploadVideo(ctx context.Context, s *session, item publish.MediaItem, caption, privacy string, info creatorInfo) (string, error) {
	postInfo := map[string]any{
		"title":           caption,
		"privacy_level":   privacy,
		"disable_duet":    s.settings.DisableDuet || info.DuetDisabled,
		"disable_comment": s.settings.DisableComment || info.CommentDisabled,
		"disable_stitch":  s.settings.DisableStitch || info.StitchDisabled,
	}

	var data []byte
	var err error
	if len(item.Data) > 0 {
		data = item.Data
	} else if p := strings.TrimSpace(item.LocalPath); p != "" {
		data, err = os.ReadFile(p)
		if err != nil {
			return "", publish.Permanent(publish.CodeInvalidContent, "TikTok: Lokale Videodatei konnte nicht gelesen werden.", err)
		}
	}

	if len(data) > 0 {
		return c.uploadVideoChunks(ctx, s, postInfo, data, item.MimeType)
	}

	reqBody := map[string]any{
		"post_info": postInfo,
		"source_info": map[string]any{
			"source":    "PULL_FROM_URL",
			"video_url": strings.TrimSpace(item.URL),
		},
	}
	var resp struct {
		PublishID string `json:"publish_id"`
	}
	if err := c.doJSON(ctx, s, http.MethodPost, "/v2/post/publish/video/init/", reqBody, &resp); err != nil {
		return "", err
	}
	if resp.PublishID == "" {
		return "", publish.Permanent(publish.CodeInvalidResponse, "TikTok hat keine Publish-ID zurückgegeben.", nil)
	}
	return resp.PublishID, nil
}

func (c *Connector) uploadVideoChunks(ctx context.Context, s *session, postInfo map[string]any, data []byte, mimeType string) (string, error) {
	total := len(data)
	chunkSize := c.chunkSize
	if chunkSize <= 0 || chunkSize > total {
		chunkSize = total
	}
	totalChunks := total / chunkSize
	if totalChunks == 0 {
		totalChunks = 1
	}
	// TikTok requires total_chunk_count = floor(video_size / chunk_size) when
	// trailing bytes are merged into the final chunk, or exact ceil when
	// chunk_size divides evenly. Using exact chunk boundaries for clean
	// Content-Range uploads:
	if total%chunkSize != 0 {
		totalChunks = (total + chunkSize - 1) / chunkSize
	}
	reqBody := map[string]any{
		"post_info": postInfo,
		"source_info": map[string]any{
			"source":            "FILE_UPLOAD",
			"video_size":        total,
			"chunk_size":        chunkSize,
			"total_chunk_count": totalChunks,
		},
	}
	var resp struct {
		PublishID string `json:"publish_id"`
		UploadURL string `json:"upload_url"`
	}
	if err := c.doJSON(ctx, s, http.MethodPost, "/v2/post/publish/video/init/", reqBody, &resp); err != nil {
		return "", err
	}
	if resp.PublishID == "" || resp.UploadURL == "" {
		return "", publish.Permanent(publish.CodeInvalidResponse, "TikTok hat keine Upload-URL oder Publish-ID zurückgegeben.", nil)
	}
	if strings.TrimSpace(mimeType) == "" {
		mimeType = "video/mp4"
	}
	for i := 0; i < totalChunks; i++ {
		start := i * chunkSize
		end := start + chunkSize
		if end > total {
			end = total
		}
		chunk := data[start:end]
		req, err := http.NewRequestWithContext(ctx, http.MethodPut, resp.UploadURL, bytes.NewReader(chunk))
		if err != nil {
			return "", publish.Permanent(publish.CodeInvalidResponse, "TikTok: Upload-Anfrage konnte nicht erstellt werden.", nil)
		}
		req.ContentLength = int64(len(chunk))
		req.Header.Set("Content-Type", mimeType)
		req.Header.Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end-1, total))
		if _, err := c.http.Do(req, nil, resp.UploadURL, s.creds.AccessToken); err != nil {
			return "", err
		}
	}
	return resp.PublishID, nil
}

func (c *Connector) initPhotos(ctx context.Context, s *session, items []publish.MediaItem, caption, privacy string, info creatorInfo) (string, error) {
	urls := make([]string, 0, len(items))
	for _, m := range items {
		urls = append(urls, strings.TrimSpace(m.URL))
	}
	title := photoTitle(caption)
	reqBody := map[string]any{
		"post_info": map[string]any{
			"title":           title,
			"description":     caption,
			"privacy_level":   privacy,
			"disable_comment": s.settings.DisableComment || info.CommentDisabled,
		},
		"source_info": map[string]any{
			"source":            "PULL_FROM_URL",
			"photo_cover_index": 0,
			"photo_images":      urls,
		},
		"post_mode":  "DIRECT_POST",
		"media_type": "PHOTO",
	}
	var resp struct {
		PublishID string `json:"publish_id"`
	}
	if err := c.doJSON(ctx, s, http.MethodPost, "/v2/post/publish/content/init/", reqBody, &resp); err != nil {
		return "", err
	}
	if resp.PublishID == "" {
		return "", publish.Permanent(publish.CodeInvalidResponse, "TikTok hat keine Publish-ID für den Foto-Beitrag zurückgegeben.", nil)
	}
	return resp.PublishID, nil
}

func photoTitle(caption string) string {
	line := strings.TrimSpace(caption)
	if idx := strings.IndexByte(line, '\n'); idx >= 0 {
		line = strings.TrimSpace(line[:idx])
	}
	r := []rune(line)
	if len(r) > MaxTitleLength {
		return strings.TrimSpace(string(r[:MaxTitleLength-1])) + "…"
	}
	return line
}

type publishStatusData struct {
	Status                   string   `json:"status"`
	FailReason               string   `json:"fail_reason"`
	PubliclyAvailablePostID  []string `json:"publicaly_available_post_id"`
	PubliclyAvailablePostID2 []string `json:"publicly_available_post_id"`
	UploadedBytes            int64    `json:"uploaded_bytes"`
}

func (d publishStatusData) postID() string {
	if len(d.PubliclyAvailablePostID) > 0 && d.PubliclyAvailablePostID[0] != "" {
		return d.PubliclyAvailablePostID[0]
	}
	if len(d.PubliclyAvailablePostID2) > 0 && d.PubliclyAvailablePostID2[0] != "" {
		return d.PubliclyAvailablePostID2[0]
	}
	return ""
}

func (c *Connector) pollPublishStatus(ctx context.Context, s *session, publishID string) (publish.PublishResult, error) {
	for i := 0; i < c.pollTries; i++ {
		var st publishStatusData
		if err := c.doJSON(ctx, s, http.MethodPost, "/v2/post/publish/status/fetch/",
			map[string]string{"publish_id": publishID}, &st); err != nil {
			return publish.PublishResult{}, err
		}
		switch strings.ToUpper(strings.TrimSpace(st.Status)) {
		case "PUBLISH_COMPLETE":
			extID := st.postID()
			if extID == "" {
				extID = publishID
			}
			res := publish.PublishResult{ExternalID: extID}
			if s.settings.Username != "" && st.postID() != "" {
				res.URL = fmt.Sprintf("https://www.tiktok.com/@%s/video/%s", s.settings.Username, st.postID())
			}
			return res, nil
		case "SEND_TO_USER_INBOX":
			return publish.PublishResult{ExternalID: publishID}, nil
		case "FAILED":
			return publish.PublishResult{}, mapFailReason(st.FailReason)
		case "PROCESSING_UPLOAD", "PROCESSING_DOWNLOAD":
			// continue polling
		default:
			if st.Status == "" {
				return publish.PublishResult{}, publish.Permanent(publish.CodeInvalidResponse,
					"TikTok hat keinen Veröffentlichungsstatus zurückgegeben.", nil)
			}
		}
		if i < c.pollTries-1 {
			if err := c.sleep(ctx, c.pollEvery); err != nil {
				return publish.PublishResult{}, publish.Transient(publish.CodeNetwork,
					"Warten auf TikTok abgebrochen.", err)
			}
		}
	}
	return publish.PublishResult{}, publish.Transient(publish.CodeServer,
		"TikTok verarbeitet den Beitrag noch. Der Status wird beim nächsten Versuch erneut geprüft.", nil)
}

// FetchMetrics queries /v2/video/query/ for engagement numbers of a published video.
func (c *Connector) FetchMetrics(ctx context.Context, acc publish.Account, externalID string) (*publish.Metrics, error) {
	externalID = strings.TrimSpace(externalID)
	if externalID == "" {
		return nil, publish.Permanent(publish.CodeNotFound, "Ungültige TikTok-Video-ID.", nil)
	}
	s, err := c.session(ctx, acc)
	if err != nil {
		return nil, err
	}
	var resp struct {
		Videos []struct {
			ID           string `json:"id"`
			LikeCount    *int64 `json:"like_count"`
			CommentCount *int64 `json:"comment_count"`
			ShareCount   *int64 `json:"share_count"`
			ViewCount    *int64 `json:"view_count"`
		} `json:"videos"`
	}
	body := map[string]any{
		"filters": map[string]any{
			"video_ids": []string{externalID},
		},
	}
	path := "/v2/video/query/?fields=id,like_count,comment_count,share_count,view_count"
	if err := c.doJSON(ctx, s, http.MethodPost, path, body, &resp); err != nil {
		return nil, err
	}
	for _, v := range resp.Videos {
		if v.ID == externalID || (v.ID == "" && len(resp.Videos) == 1) {
			return &publish.Metrics{
				Impressions: v.ViewCount,
				Likes:       v.LikeCount,
				Comments:    v.CommentCount,
				Shares:      v.ShareCount,
				Raw:         mustJSON(v),
			}, nil
		}
	}
	return nil, publish.Permanent(publish.CodeNotFound, "Das TikTok-Video wurde nicht gefunden.", nil)
}

type userInfoData struct {
	OpenID      string `json:"open_id"`
	UnionID     string `json:"union_id"`
	DisplayName string `json:"display_name"`
	Username    string `json:"username"`
}

func (u userInfoData) label() string {
	if u.Username != "" {
		return "@" + strings.TrimPrefix(u.Username, "@")
	}
	return strings.TrimSpace(u.DisplayName)
}

func (c *Connector) userInfo(ctx context.Context, s *session) (userInfoData, error) {
	var resp struct {
		User userInfoData `json:"user"`
	}
	if err := c.doJSON(ctx, s, http.MethodGet, "/v2/user/info/?fields=open_id,union_id,display_name,username", nil, &resp); err != nil {
		return userInfoData{}, err
	}
	if resp.User.OpenID == "" && resp.User.Username == "" && resp.User.DisplayName == "" {
		return userInfoData{}, publish.Permanent(publish.CodeInvalidResponse, "TikTok hat kein Benutzerkonto zurückgegeben.", nil)
	}
	return resp.User, nil
}

// VerifyConnection checks the TikTok account via /v2/user/info/ and reports
// structured connection health including token expiry and refresh readiness.
func (c *Connector) VerifyConnection(ctx context.Context, acc publish.Account) (publish.VerifyResult, error) {
	now := c.now().UTC()
	var creds Credentials
	_ = acc.DecodeCredentials(&creds)

	s, err := c.session(ctx, acc)
	if err != nil {
		return publish.VerifyResult{
			OK:             false,
			Status:         publish.VerifyStatusForError(err),
			Message:        publish.VerifyErrorMessage(err),
			AccountName:    acc.DisplayName,
			TokenExpiresAt: creds.ExpiresAt,
			CanRefresh:     c.canRefresh(creds),
			NeedsRefresh:   c.needsRefresh(creds),
			CheckedAt:      now,
		}, err
	}
	u, err := c.userInfo(ctx, s)
	if err != nil {
		return publish.VerifyResult{
			OK:             false,
			Status:         publish.VerifyStatusForError(err),
			Message:        publish.VerifyErrorMessage(err),
			AccountName:    acc.DisplayName,
			TokenExpiresAt: s.creds.ExpiresAt,
			CanRefresh:     c.canRefresh(s.creds),
			NeedsRefresh:   c.needsRefresh(s.creds),
			CheckedAt:      now,
		}, err
	}
	name := u.label()
	if name == "" {
		name = acc.DisplayName
	}
	return publish.VerifyResult{
		OK:             true,
		Status:         publish.StatusConnected,
		Message:        fmt.Sprintf("Verbunden als %s (TikTok)", name),
		AccountName:    name,
		TokenExpiresAt: s.creds.ExpiresAt,
		CanRefresh:     c.canRefresh(s.creds),
		NeedsRefresh:   c.needsRefresh(s.creds),
		CheckedAt:      now,
	}, nil
}

// TestConnection delegates to VerifyConnection for backwards compatibility.
func (c *Connector) TestConnection(ctx context.Context, acc publish.Account) (string, error) {
	res, err := c.VerifyConnection(ctx, acc)
	if err != nil {
		return "", err
	}
	return res.Message, nil
}

func mustJSON(v any) json.RawMessage {
	b, _ := json.Marshal(v)
	return b
}
