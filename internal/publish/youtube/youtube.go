// Package youtube implements the YouTube Shorts connector using the official
// YouTube Data API v3: OAuth 2.0 with PKCE and offline refresh tokens,
// resumable video upload for 9:16 Shorts (with automatic #Shorts tagging,
// visibility and scheduled publishAt) and video statistics retrieval.
package youtube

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
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
)

// Limits and defaults.
const (
	MaxTitleLength       = 100
	MaxDescriptionLength = 5000
	MaxShortsDurationSec = 60

	DefaultAuthBaseURL   = "https://accounts.google.com"
	DefaultTokenBaseURL  = "https://oauth2.googleapis.com"
	DefaultAPIBaseURL    = "https://www.googleapis.com"
	DefaultUploadBaseURL = "https://www.googleapis.com"
	DefaultScopes        = "https://www.googleapis.com/auth/youtube.upload https://www.googleapis.com/auth/youtube.readonly"
	DefaultCategoryID    = "22"
	DefaultVisibility    = VisibilityPublic
	DefaultMimeType      = "video/mp4"
	DefaultChunkSize     = 8 * 1024 * 1024 // 8 MiB (multiple of 256 KiB as recommended by Google)
	DefaultMaxVideoBytes = 256 << 20       // 256 MiB max YouTube Short download/upload size

	refreshLeeway = 5 * time.Minute
	rotatedTTL    = 2 * time.Hour
)

// Visibility values supported by YouTube Data API v3.
const (
	VisibilityPublic   = "public"
	VisibilityUnlisted = "unlisted"
	VisibilityPrivate  = "private"
)

// Issue codes specific to YouTube Shorts validation.
const (
	IssueTitleTooLong      = "title-too-long"
	IssueMediaRequired     = "media-required"
	IssueMediaInvalid      = "invalid-media"
	IssueShortsDuration    = "shorts-duration"
	IssueShortsAspect      = "shorts-aspect-ratio"
	IssueInvalidVisibility = "invalid-visibility"
)

// Settings are the non-secret settings of a YouTube account.
type Settings struct {
	ChannelID    string `json:"channelId,omitempty"`
	ChannelTitle string `json:"channelTitle,omitempty"`
	CustomURL    string `json:"customUrl,omitempty"`
	Visibility   string `json:"visibility,omitempty"`  // public | unlisted | private
	CategoryID   string `json:"categoryId,omitempty"`  // default "22"
	MadeForKids  *bool  `json:"madeForKids,omitempty"` // default false
}

// Credentials is the decrypted credential blob of a YouTube account.
type Credentials struct {
	AccessToken  string     `json:"accessToken"`
	RefreshToken string     `json:"refreshToken,omitempty"`
	ExpiresAt    *time.Time `json:"expiresAt,omitempty"`
	Scope        string     `json:"scope,omitempty"`
	TokenType    string     `json:"tokenType,omitempty"`
}

// ClientConfig is the Google OAuth 2.0 client configured in the UI.
type ClientConfig struct {
	ClientID     string
	ClientSecret string
}

// RefreshFunc persists credentials renewed during API operations.
type RefreshFunc func(ctx context.Context, acc publish.Account, res publish.OAuthResult) error

// Options configure the YouTube connector.
type Options struct {
	// HTTP is the shared HTTP client; nil selects publish.DefaultHTTP().
	HTTP *publish.HTTP
	// Client returns the OAuth client configured in the UI. When nil,
	// ClientID and ClientSecret are used.
	Client       func(ctx context.Context) (ClientConfig, error)
	ClientID     string
	ClientSecret string
	// OnRefresh persists refreshed access/refresh tokens to the vault.
	OnRefresh RefreshFunc
	// Reload reads the latest stored account when a refresh token is
	// rejected, in case another process already rotated it.
	Reload func(ctx context.Context, acc publish.Account) (publish.Account, error)
	// Scopes requested on connect, default DefaultScopes.
	Scopes string
	// Endpoint overrides (tests only).
	AuthBaseURL   string
	TokenBaseURL  string
	APIBaseURL    string
	UploadBaseURL string
	// ChunkSize controls the resumable upload chunk size in bytes
	// (default DefaultChunkSize).
	ChunkSize int
	// MaxVideoBytes caps downloaded or local video size in bytes
	// (default DefaultMaxVideoBytes).
	MaxVideoBytes int64
	// AllowedMediaDir, when non-empty, confines local video paths in
	// PostContent.Media to this directory (symlinks resolved) to prevent
	// arbitrary local file reads.
	AllowedMediaDir string
	// Now is the clock, default time.Now.
	Now func() time.Time
}

// Connector talks to the YouTube Data API v3. Safe for concurrent use.
type Connector struct {
	http            *publish.HTTP
	client          func(ctx context.Context) (ClientConfig, error)
	onRefresh       RefreshFunc
	reload          func(ctx context.Context, acc publish.Account) (publish.Account, error)
	scopes          string
	authBase        string
	tokenBase       string
	apiBase         string
	uploadBase      string
	chunkSize       int
	maxVideoBytes   int64
	allowedMediaDir string
	now             func() time.Time

	refreshMu sync.Mutex
	rotated   map[string]rotation
}

type rotation struct {
	creds Credentials
	at    time.Time
}

var (
	_ publish.Connector          = (*Connector)(nil)
	_ publish.OAuthConnector     = (*Connector)(nil)
	_ publish.ConnectionTester   = (*Connector)(nil)
	_ publish.ConnectionVerifier = (*Connector)(nil)
	_ publish.TokenRefresher     = (*Connector)(nil)
)

// New returns a YouTube Shorts connector.
func New(o Options) *Connector {
	if o.HTTP == nil {
		o.HTTP = publish.DefaultHTTP()
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Client == nil {
		cfg := ClientConfig{ClientID: o.ClientID, ClientSecret: o.ClientSecret}
		o.Client = func(context.Context) (ClientConfig, error) { return cfg, nil }
	}
	if strings.TrimSpace(o.Scopes) == "" {
		o.Scopes = DefaultScopes
	}
	if o.AuthBaseURL == "" {
		o.AuthBaseURL = DefaultAuthBaseURL
	}
	if o.TokenBaseURL == "" {
		o.TokenBaseURL = DefaultTokenBaseURL
	}
	if o.APIBaseURL == "" {
		o.APIBaseURL = DefaultAPIBaseURL
	}
	if o.UploadBaseURL == "" {
		o.UploadBaseURL = DefaultUploadBaseURL
	}
	if o.ChunkSize <= 0 {
		o.ChunkSize = DefaultChunkSize
	}
	if o.MaxVideoBytes <= 0 {
		o.MaxVideoBytes = DefaultMaxVideoBytes
	}
	return &Connector{
		http:            o.HTTP,
		client:          o.Client,
		onRefresh:       o.OnRefresh,
		reload:          o.Reload,
		scopes:          o.Scopes,
		authBase:        strings.TrimRight(o.AuthBaseURL, "/"),
		tokenBase:       strings.TrimRight(o.TokenBaseURL, "/"),
		apiBase:         strings.TrimRight(o.APIBaseURL, "/"),
		uploadBase:      strings.TrimRight(o.UploadBaseURL, "/"),
		chunkSize:       o.ChunkSize,
		maxVideoBytes:   o.MaxVideoBytes,
		allowedMediaDir: strings.TrimSpace(o.AllowedMediaDir),
		now:             o.Now,
		rotated:         map[string]rotation{},
	}
}

func (c *Connector) Platform() string { return domain.PlatformYouTube }

func (c *Connector) Capabilities() publish.Capabilities {
	return publish.Capabilities{
		DisplayName: "YouTube Shorts",
		MaxLength:   MaxDescriptionLength,
		Media:       true,
		MaxMedia:    1,
		Metrics:     true,
		OAuth:       true,
		Auth:        publish.AuthOAuth,
	}
}

// ShortsURL returns the public YouTube Shorts URL for a video ID.
func ShortsURL(videoID string) string {
	return "https://youtube.com/shorts/" + url.PathEscape(videoID)
}

var (
	videoIDRe   = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
	shortsTagRe = regexp.MustCompile(`(?i)(?:^|[^\p{L}\p{N}_])#shorts(?:$|[^\p{L}\p{N}_])`)
)

// Validate checks text length, title length, link syntax and Shorts video
// metadata without performing I/O.
func (c *Connector) Validate(pc publish.PostContent) []publish.Issue {
	rendered := pc.Render()
	issues := publish.ValidateLength(rendered, c.Capabilities())
	if l := strings.TrimSpace(pc.LinkURL); l != "" && !validLink(l) {
		issues = append(issues, publish.Issue{Code: publish.IssueLink, Message: "Der Link ist keine gültige http(s)-Adresse."})
	}
	meta := parseMediaMetadata(pc.MediaMeta)
	if desc := strings.TrimSpace(meta.Description); desc != "" {
		if n := utf8.RuneCountInString(desc); n > MaxDescriptionLength {
			issues = append(issues, publish.Issue{
				Code: publish.IssueTooLong,
				Message: fmt.Sprintf("Die YouTube-Beschreibung ist %d Zeichen lang, YouTube Shorts erlaubt höchstens %d. Kürze sie um %d Zeichen.",
					n, MaxDescriptionLength, n-MaxDescriptionLength),
			})
		}
	}
	if title := strings.TrimSpace(meta.Title); title != "" {
		if n := utf8.RuneCountInString(title); n > MaxTitleLength {
			issues = append(issues, publish.Issue{
				Code:    IssueTitleTooLong,
				Message: fmt.Sprintf("Der YouTube-Titel ist %d Zeichen lang (höchstens %d Zeichen erlaubt).", n, MaxTitleLength),
			})
		}
	} else if first := firstLine(pc.Text); utf8.RuneCountInString(first) > MaxTitleLength {
		issues = append(issues, publish.Issue{
			Code:    IssueTitleTooLong,
			Message: fmt.Sprintf("Die erste Zeile (YouTube-Titel) ist %d Zeichen lang und wird auf %d Zeichen gekürzt.", utf8.RuneCountInString(first), MaxTitleLength),
		})
	}
	src := meta.resolveVideoSource()
	if src.empty() {
		issues = append(issues, publish.Issue{
			Code:    IssueMediaRequired,
			Message: "Für YouTube Shorts wird ein Video (9:16 Hochformat, max. 60 Sekunden) benötigt.",
		})
	} else if src.kind == videoSourceURL && !validLink(src.value) {
		issues = append(issues, publish.Issue{
			Code:    IssueMediaInvalid,
			Message: "Die Video-URL für YouTube Shorts ist keine gültige http(s)-Adresse.",
		})
	}
	if meta.DurationSeconds > MaxShortsDurationSec {
		issues = append(issues, publish.Issue{
			Code:    IssueShortsDuration,
			Message: fmt.Sprintf("Das Video ist %.0f Sekunden lang; YouTube Shorts dürfen höchstens %d Sekunden lang sein.", meta.DurationSeconds, MaxShortsDurationSec),
		})
	}
	if !meta.validShortsAspect() {
		issues = append(issues, publish.Issue{
			Code:    IssueShortsAspect,
			Message: "YouTube Shorts sollten im 9:16-Hochformat vorliegen.",
		})
	}
	if v := strings.TrimSpace(meta.Visibility); v != "" && !validVisibility(v) {
		issues = append(issues, publish.Issue{
			Code:    IssueInvalidVisibility,
			Message: "Ungültige Sichtbarkeit. Erlaubt sind public, unlisted oder private.",
		})
	}
	return issues
}

func validLink(l string) bool {
	u, err := url.Parse(l)
	return err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Host != ""
}

func validVisibility(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case VisibilityPublic, VisibilityUnlisted, VisibilityPrivate:
		return true
	default:
		return false
	}
}

func normalizeVisibility(v string) string {
	v = strings.ToLower(strings.TrimSpace(v))
	if validVisibility(v) {
		return v
	}
	return DefaultVisibility
}

// session holds the decoded account state for a single call.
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
	now := c.now()
	expired := creds.ExpiresAt != nil && !now.Before(*creds.ExpiresAt)
	needsRefresh := creds.ExpiresAt != nil && !now.Add(refreshLeeway).Before(*creds.ExpiresAt)
	if creds.AccessToken == "" || expired || (needsRefresh && creds.RefreshToken != "") {
		if creds.RefreshToken == "" {
			return nil, publish.Permanent(publish.CodeAuth, "Das YouTube-Zugriffstoken ist abgelaufen. Verbinde das Konto neu.", nil)
		}
		if err := c.refreshSession(ctx, s); err != nil {
			return nil, err
		}
	}
	return s, nil
}

func (c *Connector) refreshSession(ctx context.Context, s *session) error {
	creds, err := c.refreshAccount(ctx, s.acc, s.creds)
	if err != nil {
		return err
	}
	s.creds = creds
	s.refreshed = true
	if c.onRefresh != nil {
		res := publish.OAuthResult{
			Credentials: mustJSON(creds),
			Settings:    s.acc.Settings,
			DisplayName: s.acc.DisplayName,
			ExpiresAt:   creds.ExpiresAt,
		}
		_ = c.onRefresh(ctx, s.acc, res)
	}
	return nil
}

func (c *Connector) refreshAccount(ctx context.Context, acc publish.Account, creds Credentials) (Credentials, error) {
	nc, err := c.refreshTokens(ctx, creds)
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
	if sc.AccessToken != "" && (sc.ExpiresAt == nil || c.now().Add(refreshLeeway).Before(*sc.ExpiresAt)) {
		return sc, nil
	}
	return c.refreshTokens(ctx, sc)
}

// do sends a JSON request to the YouTube Data API v3. On HTTP 401 with an
// available refresh token it refreshes once and retries.
func (c *Connector) do(ctx context.Context, s *session, method, pathAndQuery string, body any, out any) (*publish.Response, error) {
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
			return nil, publish.Permanent(publish.CodeInvalidAccount, "Anfrage konnte nicht erstellt werden.", nil)
		}
		req.Header.Set("Authorization", "Bearer "+s.creds.AccessToken)
		if payload != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := c.http.Do(req, out, s.creds.AccessToken, s.creds.RefreshToken)
		var pe *publish.Error
		if err != nil && !errors.As(err, &pe) {
			pe = nil
		}
		if pe != nil && attempt == 0 && !s.refreshed &&
			pe.Status == http.StatusUnauthorized && s.creds.RefreshToken != "" {
			if rerr := c.refreshSession(ctx, s); rerr != nil {
				return nil, rerr
			}
			continue
		}
		return resp, err
	}
}

func mustJSON(v any) json.RawMessage {
	b, _ := json.Marshal(v)
	return b
}

// Channel is the authenticated YouTube channel from GET /youtube/v3/channels.
type Channel struct {
	ID        string
	Title     string
	CustomURL string
}

func (c *Connector) myChannel(ctx context.Context, s *session) (Channel, error) {
	var resp struct {
		Items []struct {
			ID      string `json:"id"`
			Snippet struct {
				Title     string `json:"title"`
				CustomURL string `json:"customUrl"`
			} `json:"snippet"`
		} `json:"items"`
	}
	if _, err := c.do(ctx, s, http.MethodGet, "/youtube/v3/channels?part=snippet&mine=true", nil, &resp); err != nil {
		return Channel{}, err
	}
	if len(resp.Items) == 0 || resp.Items[0].ID == "" {
		return Channel{}, publish.Permanent(publish.CodeInvalidAccount,
			"Für dieses Google-Konto wurde kein YouTube-Kanal gefunden.", nil)
	}
	item := resp.Items[0]
	title := strings.TrimSpace(item.Snippet.Title)
	if title == "" {
		title = strings.TrimSpace(item.Snippet.CustomURL)
	}
	if title == "" {
		title = "YouTube-Kanal " + item.ID
	}
	return Channel{ID: item.ID, Title: title, CustomURL: strings.TrimSpace(item.Snippet.CustomURL)}, nil
}

// VerifyConnection implements publish.ConnectionVerifier.
func (c *Connector) VerifyConnection(ctx context.Context, acc publish.Account) (publish.VerifyResult, error) {
	now := c.now().UTC()
	var creds Credentials
	_ = acc.DecodeCredentials(&creds)
	canRefresh := creds.RefreshToken != ""
	needsRefresh := creds.ExpiresAt != nil && !creds.ExpiresAt.After(now.Add(refreshLeeway))

	s, err := c.session(ctx, acc)
	if err != nil {
		return publish.VerifyResult{
			OK:             false,
			Status:         publish.VerifyStatusForError(err),
			Message:        publish.VerifyErrorMessage(err),
			AccountName:    acc.DisplayName,
			TokenExpiresAt: creds.ExpiresAt,
			CanRefresh:     canRefresh,
			NeedsRefresh:   needsRefresh,
			CheckedAt:      now,
		}, err
	}
	ch, err := c.myChannel(ctx, s)
	if err != nil {
		return publish.VerifyResult{
			OK:             false,
			Status:         publish.VerifyStatusForError(err),
			Message:        publish.VerifyErrorMessage(err),
			AccountName:    acc.DisplayName,
			TokenExpiresAt: s.creds.ExpiresAt,
			CanRefresh:     s.creds.RefreshToken != "",
			NeedsRefresh:   s.creds.ExpiresAt != nil && !s.creds.ExpiresAt.After(now.Add(refreshLeeway)),
			CheckedAt:      now,
		}, err
	}
	return publish.VerifyResult{
		OK:             true,
		Status:         publish.StatusConnected,
		Message:        fmt.Sprintf("Verbunden mit YouTube-Kanal „%s“", ch.Title),
		AccountName:    ch.Title,
		TokenExpiresAt: s.creds.ExpiresAt,
		CanRefresh:     s.creds.RefreshToken != "",
		NeedsRefresh:   s.creds.ExpiresAt != nil && !s.creds.ExpiresAt.After(now.Add(refreshLeeway)),
		CheckedAt:      now,
	}, nil
}

// TestConnection verifies the token and checks the linked YouTube channel.
func (c *Connector) TestConnection(ctx context.Context, acc publish.Account) (string, error) {
	res, err := c.VerifyConnection(ctx, acc)
	if err != nil {
		return "", err
	}
	return res.Message, nil
}

// FetchMetrics reads video statistics via GET /youtube/v3/videos?part=statistics&id={externalID}.
// viewCount is stored as Impressions with raw.impressions_metric = "views".
func (c *Connector) FetchMetrics(ctx context.Context, acc publish.Account, externalID string) (*publish.Metrics, error) {
	if !videoIDRe.MatchString(externalID) {
		return nil, publish.Permanent(publish.CodeNotFound, "Ungültige YouTube-Video-ID.", nil)
	}
	s, err := c.session(ctx, acc)
	if err != nil {
		return nil, err
	}
	var resp struct {
		Items []struct {
			ID         string `json:"id"`
			Statistics struct {
				ViewCount     string `json:"viewCount"`
				LikeCount     string `json:"likeCount"`
				CommentCount  string `json:"commentCount"`
				FavoriteCount string `json:"favoriteCount"`
			} `json:"statistics"`
		} `json:"items"`
	}
	path := "/youtube/v3/videos?part=statistics&id=" + url.QueryEscape(externalID)
	if _, err := c.do(ctx, s, http.MethodGet, path, nil, &resp); err != nil {
		return nil, err
	}
	if len(resp.Items) == 0 {
		return nil, publish.Permanent(publish.CodeNotFound, "Das YouTube-Video wurde nicht gefunden, vielleicht wurde es gelöscht.", nil)
	}
	st := resp.Items[0].Statistics
	views := parseStatInt(st.ViewCount)
	likes := parseStatInt(st.LikeCount)
	comments := parseStatInt(st.CommentCount)
	raw := map[string]any{
		"impressions_metric": "views",
		"viewCount":          st.ViewCount,
		"likeCount":          st.LikeCount,
		"commentCount":       st.CommentCount,
	}
	if st.FavoriteCount != "" {
		raw["favoriteCount"] = st.FavoriteCount
	}
	return &publish.Metrics{
		Impressions: views,
		Likes:       likes,
		Comments:    comments,
		Raw:         mustJSON(raw),
	}, nil
}

func parseStatInt(s string) *int64 {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil || n < 0 {
		return nil
	}
	return &n
}
