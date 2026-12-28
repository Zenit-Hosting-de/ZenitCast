package brandstyle

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/netguard"
)

const (
	// DefaultGraphBaseURL is the production Meta Graph API origin.
	DefaultGraphBaseURL = "https://graph.facebook.com"
	// GraphAPIVersion is the Meta Graph API version queried for posts/media.
	GraphAPIVersion = "v24.0"
	// DefaultBlueskyServiceURL is the default AT Protocol PDS origin.
	DefaultBlueskyServiceURL = "https://bsky.social"
	// DefaultFetchLimit is the default number of recent posts fetched.
	DefaultFetchLimit = 12
	// MaxFetchLimit caps the number of posts requested per import.
	MaxFetchLimit = 50
	// MaxJSONBytes caps JSON API responses read during import (4 MiB).
	MaxJSONBytes = 4 << 20
	// MaxImageBytes caps each downloaded image (4 MiB).
	MaxImageBytes = 4 << 20
	// MaxDownloadedImages caps the number of post images downloaded per import.
	MaxDownloadedImages = 12
	// MaxImageDownloadDuration caps the total time spent downloading images per import.
	MaxImageDownloadDuration = 45 * time.Second
	// DefaultRequestTimeout is the per-request HTTP timeout.
	DefaultRequestTimeout = 20 * time.Second
)

// FetchedPost holds a normalized post retrieved from a social platform, along
// with optional downloaded image bytes for visual style analysis.
type FetchedPost struct {
	ID             string
	Caption        string
	MediaType      string // "image" | "video" | "carousel" | "text"
	ImageURL       string
	Permalink      string
	Likes          int64
	Comments       int64
	Timestamp      time.Time
	ImageBytes     []byte
	IsReel         bool
	SlideCount     int
	ExtraImageURLs []string
	ExtraImages    [][]byte
	AspectRatio    string
}

// AccountRecord supplies the account metadata and decrypted credentials needed
// to fetch recent posts without importing internal/store.
type AccountRecord struct {
	ID          uuid.UUID
	Platform    string
	DisplayName string
	Status      string
	Settings    json.RawMessage
	Credentials json.RawMessage
	AppSecret   string // optional Meta app secret for appsecret_proof
}

type metaSettings struct {
	Target            string `json:"target,omitempty"`
	PageID            string `json:"pageId,omitempty"`
	PageName          string `json:"pageName,omitempty"`
	InstagramUserID   string `json:"instagramUserId,omitempty"`
	InstagramUsername string `json:"instagramUsername,omitempty"`
}

type metaCredentials struct {
	PageAccessToken string `json:"pageAccessToken,omitempty"`
	AccessToken     string `json:"accessToken,omitempty"`
	AppSecret       string `json:"appSecret,omitempty"`
}

type blueskySettings struct {
	ServiceURL string `json:"serviceUrl,omitempty"`
	AppViewURL string `json:"appViewUrl,omitempty"`
	DID        string `json:"did,omitempty"`
	Handle     string `json:"handle,omitempty"`
}

type blueskyCredentials struct {
	AccessJwt string `json:"accessJwt,omitempty"`
	DID       string `json:"did,omitempty"`
	Handle    string `json:"handle,omitempty"`
}

type mastodonSettings struct {
	InstanceURL string `json:"instanceUrl,omitempty"`
	AccountID   string `json:"accountId,omitempty"`
	Username    string `json:"username,omitempty"`
}

type mastodonCredentials struct {
	AccessToken string `json:"accessToken,omitempty"`
}

type fetcher struct {
	client       *http.Client
	graphBaseURL string
}

// NewGuardedHTTPClient returns an HTTP client whose transport blocks loopback,
// link-local, metadata, unspecified, multicast, and private address ranges.
func NewGuardedHTTPClient(timeout time.Duration) *http.Client {
	if timeout <= 0 {
		timeout = DefaultRequestTimeout
	}
	tr := &http.Transport{
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          10,
		IdleConnTimeout:       30 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: timeout,
		ExpectContinueTimeout: 1 * time.Second,
	}
	dialer := &net.Dialer{
		Timeout:   10 * time.Second,
		KeepAlive: 30 * time.Second,
	}
	netguard.Guard(tr, dialer, func(ap netip.AddrPort) error {
		return netguard.Check(ap, true)
	})
	return &http.Client{
		Transport: tr,
		Timeout:   timeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return errors.New("zu viele Weiterleitungen")
			}
			if len(via) > 0 && strings.EqualFold(via[len(via)-1].URL.Scheme, "https") && !strings.EqualFold(req.URL.Scheme, "https") {
				return errors.New("weiterleitung von HTTPS auf HTTP ist nicht erlaubt")
			}
			// Never forward bearer credentials across origins on redirect.
			if len(via) > 0 && !sameOrigin(via[0].URL, req.URL) {
				req.Header.Del("Authorization")
			}
			return nil
		},
	}
}

func sameOrigin(a, b *url.URL) bool {
	if a == nil || b == nil {
		return false
	}
	return strings.EqualFold(a.Scheme, b.Scheme) && strings.EqualFold(a.Host, b.Host)
}

func newFetcher(client *http.Client, graphBaseURL string) *fetcher {
	if client == nil {
		client = NewGuardedHTTPClient(DefaultRequestTimeout)
	}
	base := strings.TrimRight(strings.TrimSpace(graphBaseURL), "/")
	if base == "" {
		base = DefaultGraphBaseURL
	}
	return &fetcher{
		client:       client,
		graphBaseURL: base,
	}
}

func clampLimit(limit int) int {
	if limit <= 0 {
		return DefaultFetchLimit
	}
	if limit > MaxFetchLimit {
		return MaxFetchLimit
	}
	return limit
}

func appSecretProof(appSecret, token string) string {
	mac := hmac.New(sha256.New, []byte(appSecret))
	mac.Write([]byte(token))
	return hex.EncodeToString(mac.Sum(nil))
}

func appendAppSecretProof(rawURL, appSecret, token string) string {
	appSecret = strings.TrimSpace(appSecret)
	token = strings.TrimSpace(token)
	if appSecret == "" || token == "" {
		return rawURL
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return rawURL
	}
	q := u.Query()
	q.Set("appsecret_proof", appSecretProof(appSecret, token))
	u.RawQuery = q.Encode()
	return u.String()
}

// FetchPosts retrieves recent posts and up to MaxDownloadedImages images for
// the given account. It returns the posts, source platform label, and handle.
func (f *fetcher) FetchPosts(ctx context.Context, acc AccountRecord, limit int) ([]FetchedPost, string, string, error) {
	posts, sourcePlatform, handle, _, _, err := f.FetchPostsDetailed(ctx, acc, limit)
	return posts, sourcePlatform, handle, err
}

// FetchPostsDetailed retrieves recent posts, profile bio (when available), and
// non-fatal warnings encountered while fetching extra pages, bio, or media.
func (f *fetcher) FetchPostsDetailed(ctx context.Context, acc AccountRecord, limit int) ([]FetchedPost, string, string, string, []string, error) {
	limit = clampLimit(limit)
	platform := strings.ToLower(strings.TrimSpace(acc.Platform))

	var (
		posts          []FetchedPost
		sourcePlatform string
		handle         string
		profileBio     string
		warnings       []string
		err            error
	)

	switch platform {
	case "meta":
		var s metaSettings
		if len(bytes.TrimSpace(acc.Settings)) > 0 {
			if err := json.Unmarshal(acc.Settings, &s); err != nil {
				return nil, "", "", "", nil, errors.New("Meta-Kontoeinstellungen konnten nicht gelesen werden")
			}
		}
		if strings.EqualFold(strings.TrimSpace(s.Target), "instagram") {
			sourcePlatform = "instagram"
			posts, handle, profileBio, warnings, err = f.fetchInstagram(ctx, acc, s, limit)
		} else {
			sourcePlatform = "facebook"
			posts, handle, warnings, err = f.fetchFacebookPage(ctx, acc, s, limit)
		}
	case "bluesky":
		sourcePlatform = "bluesky"
		posts, handle, err = f.fetchBluesky(ctx, acc, limit)
	case "mastodon":
		sourcePlatform = "mastodon"
		posts, handle, err = f.fetchMastodon(ctx, acc, limit)
	default:
		return nil, "", "", "", nil, fmt.Errorf("plattform %q wird für den Stil-Import noch nicht unterstützt", acc.Platform)
	}
	if err != nil {
		return nil, sourcePlatform, handle, profileBio, warnings, err
	}

	f.downloadImages(ctx, posts)
	return posts, sourcePlatform, handle, profileBio, warnings, nil
}

func (f *fetcher) fetchInstagram(ctx context.Context, acc AccountRecord, s metaSettings, limit int) ([]FetchedPost, string, string, []string, error) {
	var c metaCredentials
	if err := json.Unmarshal(acc.Credentials, &c); err != nil && len(acc.Credentials) > 0 {
		return nil, "", "", nil, errors.New("Instagram-Zugangsdaten konnten nicht gelesen werden")
	}
	token := firstNonEmpty(c.AccessToken, c.PageAccessToken)
	if token == "" {
		return nil, "", "", nil, errors.New("für diesen Instagram-Account fehlt ein gültiges Access-Token")
	}
	igUserID := strings.TrimSpace(s.InstagramUserID)
	if igUserID == "" {
		return nil, "", "", nil, errors.New("für diesen Instagram-Account fehlt die Instagram-User-ID in den Kontoeinstellungen")
	}
	appSecret := firstNonEmpty(acc.AppSecret, c.AppSecret)
	var warnings []string

	// Best-effort profile bio fetch.
	profileBio := ""
	bioURL := appendAppSecretProof(
		fmt.Sprintf("%s/%s/%s?fields=biography,username,name,followers_count,media_count", f.graphBaseURL, GraphAPIVersion, url.PathEscape(igUserID)),
		appSecret,
		token,
	)
	var bioResp struct {
		Biography string `json:"biography"`
		Username  string `json:"username"`
	}
	if err := f.getJSON(ctx, bioURL, token, &bioResp); err == nil {
		profileBio = strings.TrimSpace(bioResp.Biography)
	} else {
		warnings = append(warnings, "Profil-Bio konnte nicht abgerufen werden (wird übersprungen).")
	}

	q := url.Values{}
	q.Set("fields", "id,caption,media_type,media_product_type,media_url,thumbnail_url,timestamp,like_count,comments_count,permalink,children{id,media_type,media_url,thumbnail_url}")
	q.Set("limit", strconv.Itoa(limit))
	endpoint := appendAppSecretProof(
		fmt.Sprintf("%s/%s/%s/media?%s", f.graphBaseURL, GraphAPIVersion, url.PathEscape(igUserID), q.Encode()),
		appSecret,
		token,
	)
	baseParsed, _ := url.Parse(f.graphBaseURL)

	type igChild struct {
		ID           string `json:"id"`
		MediaType    string `json:"media_type"`
		MediaURL     string `json:"media_url"`
		ThumbnailURL string `json:"thumbnail_url"`
	}
	type igMediaItem struct {
		ID               string `json:"id"`
		Caption          string `json:"caption"`
		MediaType        string `json:"media_type"`
		MediaProductType string `json:"media_product_type"`
		MediaURL         string `json:"media_url"`
		ThumbnailURL     string `json:"thumbnail_url"`
		Timestamp        string `json:"timestamp"`
		LikeCount        int64  `json:"like_count"`
		CommentsCount    int64  `json:"comments_count"`
		Permalink        string `json:"permalink"`
		Children         struct {
			Data []igChild `json:"data"`
		} `json:"children"`
	}
	type igMediaPage struct {
		Data   []igMediaItem `json:"data"`
		Paging struct {
			Next string `json:"next"`
		} `json:"paging"`
	}

	posts := make([]FetchedPost, 0, limit)
	seenIDs := make(map[string]bool)
	nextURL := endpoint
	for page := 0; page < 5 && nextURL != "" && len(posts) < limit; page++ {
		var payload igMediaPage
		if err := f.getJSON(ctx, nextURL, token, &payload); err != nil {
			if page == 0 {
				return nil, "", "", nil, fmt.Errorf("Instagram-Beiträge konnten nicht abgerufen werden: %w", err)
			}
			warnings = append(warnings, "Weitere Instagram-Seiten (paging.next) konnten nicht vollständig geladen werden.")
			break
		}
		for _, item := range payload.Data {
			if len(posts) >= limit {
				break
			}
			if item.ID != "" && seenIDs[item.ID] {
				continue
			}
			if item.ID != "" {
				seenIDs[item.ID] = true
			}
			mediaType := normalizeMetaMediaType(item.MediaType, item.MediaURL, item.ThumbnailURL)
			isReel := strings.EqualFold(strings.TrimSpace(item.MediaProductType), "REELS") ||
				strings.EqualFold(strings.TrimSpace(item.MediaType), "REELS")
			imageURL := strings.TrimSpace(item.MediaURL)
			if mediaType == "video" || isReel {
				imageURL = strings.TrimSpace(item.ThumbnailURL)
			} else if imageURL == "" {
				imageURL = strings.TrimSpace(item.ThumbnailURL)
			}

			var (
				slideCount     int
				extraImageURLs []string
			)
			if mediaType == "carousel" && len(item.Children.Data) > 0 {
				slideCount = len(item.Children.Data)
				for _, child := range item.Children.Data {
					childMediaType := normalizeMetaMediaType(child.MediaType, child.MediaURL, child.ThumbnailURL)
					childURL := ""
					if childMediaType == "video" {
						childURL = strings.TrimSpace(child.ThumbnailURL)
					} else {
						childURL = firstNonEmpty(child.MediaURL, child.ThumbnailURL)
					}
					if childURL == "" {
						continue
					}
					if imageURL == "" {
						imageURL = childURL
						continue
					}
					if childURL == imageURL || containsString(extraImageURLs, childURL) {
						continue
					}
					// Up to 3 extra slides (+ 1 primary = 4 total carousel slides).
					if len(extraImageURLs) < 3 {
						extraImageURLs = append(extraImageURLs, childURL)
					}
				}
			}

			posts = append(posts, FetchedPost{
				ID:             item.ID,
				Caption:        strings.TrimSpace(item.Caption),
				MediaType:      mediaType,
				ImageURL:       imageURL,
				Permalink:      sanitizeHTTPURL(item.Permalink),
				Likes:          item.LikeCount,
				Comments:       item.CommentsCount,
				Timestamp:      parseSocialTime(item.Timestamp),
				IsReel:         isReel,
				SlideCount:     slideCount,
				ExtraImageURLs: extraImageURLs,
			})
		}
		candidateNext := strings.TrimSpace(payload.Paging.Next)
		if candidateNext == "" || candidateNext == nextURL {
			break
		}
		parsedNext, err := url.Parse(candidateNext)
		if err != nil || !sameOrigin(baseParsed, parsedNext) {
			break
		}
		nextURL = appendAppSecretProof(candidateNext, appSecret, token)
	}

	handle := strings.TrimPrefix(strings.TrimSpace(firstNonEmpty(s.InstagramUsername, bioResp.Username)), "@")
	if handle == "" {
		handle = strings.TrimSpace(acc.DisplayName)
	}
	return posts, handle, profileBio, warnings, nil
}

func (f *fetcher) fetchFacebookPage(ctx context.Context, acc AccountRecord, s metaSettings, limit int) ([]FetchedPost, string, []string, error) {
	var c metaCredentials
	if err := json.Unmarshal(acc.Credentials, &c); err != nil && len(acc.Credentials) > 0 {
		return nil, "", nil, errors.New("Facebook-Zugangsdaten konnten nicht gelesen werden")
	}
	token := firstNonEmpty(c.AccessToken, c.PageAccessToken)
	if token == "" {
		return nil, "", nil, errors.New("für diese Facebook-Seite fehlt ein gültiges Access-Token")
	}
	pageID := strings.TrimSpace(s.PageID)
	if pageID == "" {
		return nil, "", nil, errors.New("für diese Facebook-Seite fehlt die Page-ID in den Kontoeinstellungen")
	}
	appSecret := firstNonEmpty(acc.AppSecret, c.AppSecret)
	var warnings []string

	q := url.Values{}
	q.Set("fields", "id,message,created_time,permalink_url,full_picture")
	q.Set("limit", strconv.Itoa(limit))
	endpoint := appendAppSecretProof(
		fmt.Sprintf("%s/%s/%s/posts?%s", f.graphBaseURL, GraphAPIVersion, url.PathEscape(pageID), q.Encode()),
		appSecret,
		token,
	)
	baseParsed, _ := url.Parse(f.graphBaseURL)

	type fbItem struct {
		ID           string `json:"id"`
		Message      string `json:"message"`
		CreatedTime  string `json:"created_time"`
		PermalinkURL string `json:"permalink_url"`
		FullPicture  string `json:"full_picture"`
	}
	type fbPage struct {
		Data   []fbItem `json:"data"`
		Paging struct {
			Next string `json:"next"`
		} `json:"paging"`
	}

	posts := make([]FetchedPost, 0, limit)
	seenIDs := make(map[string]bool)
	nextURL := endpoint
	for page := 0; page < 5 && nextURL != "" && len(posts) < limit; page++ {
		var payload fbPage
		if err := f.getJSON(ctx, nextURL, token, &payload); err != nil {
			if page == 0 {
				return nil, "", nil, fmt.Errorf("Facebook-Beiträge konnten nicht abgerufen werden: %w", err)
			}
			warnings = append(warnings, "Weitere Facebook-Seiten (paging.next) konnten nicht vollständig geladen werden.")
			break
		}
		for _, item := range payload.Data {
			if len(posts) >= limit {
				break
			}
			if item.ID != "" && seenIDs[item.ID] {
				continue
			}
			if item.ID != "" {
				seenIDs[item.ID] = true
			}
			mediaType := "text"
			if strings.TrimSpace(item.FullPicture) != "" {
				mediaType = "image"
			}
			posts = append(posts, FetchedPost{
				ID:        item.ID,
				Caption:   strings.TrimSpace(item.Message),
				MediaType: mediaType,
				ImageURL:  strings.TrimSpace(item.FullPicture),
				Permalink: sanitizeHTTPURL(item.PermalinkURL),
				Timestamp: parseSocialTime(item.CreatedTime),
			})
		}
		candidateNext := strings.TrimSpace(payload.Paging.Next)
		if candidateNext == "" || candidateNext == nextURL {
			break
		}
		parsedNext, err := url.Parse(candidateNext)
		if err != nil || !sameOrigin(baseParsed, parsedNext) {
			break
		}
		nextURL = appendAppSecretProof(candidateNext, appSecret, token)
	}
	handle := firstNonEmpty(s.PageName, acc.DisplayName)
	return posts, handle, warnings, nil
}

func (f *fetcher) fetchBluesky(ctx context.Context, acc AccountRecord, limit int) ([]FetchedPost, string, error) {
	var s blueskySettings
	if len(bytes.TrimSpace(acc.Settings)) > 0 {
		if err := json.Unmarshal(acc.Settings, &s); err != nil {
			return nil, "", errors.New("Bluesky-Kontoeinstellungen konnten nicht gelesen werden")
		}
	}
	var c blueskyCredentials
	if err := json.Unmarshal(acc.Credentials, &c); err != nil && len(acc.Credentials) > 0 {
		return nil, "", errors.New("Bluesky-Zugangsdaten konnten nicht gelesen werden")
	}

	token := strings.TrimSpace(c.AccessJwt)
	if token == "" {
		return nil, "", errors.New("für diesen Bluesky-Account fehlt ein gültiges Access-JWT")
	}
	did := firstNonEmpty(c.DID, s.DID, c.Handle, s.Handle)
	if did == "" {
		return nil, "", errors.New("für diesen Bluesky-Account fehlt die DID bzw. der Handle")
	}

	serviceURL, err := normalizeBaseURL(firstNonEmpty(s.ServiceURL, DefaultBlueskyServiceURL))
	if err != nil {
		return nil, "", errors.New("für diesen Bluesky-Account ist die Service-URL ungültig")
	}
	q := url.Values{}
	q.Set("actor", did)
	q.Set("limit", strconv.Itoa(limit))
	endpoint := fmt.Sprintf("%s/xrpc/app.bsky.feed.getAuthorFeed?%s", serviceURL, q.Encode())

	var payload struct {
		Feed []struct {
			Post struct {
				URI    string `json:"uri"`
				Author struct {
					Handle string `json:"handle"`
				} `json:"author"`
				Record struct {
					Text      string `json:"text"`
					CreatedAt string `json:"createdAt"`
				} `json:"record"`
				Embed      json.RawMessage `json:"embed"`
				LikeCount  int64           `json:"likeCount"`
				ReplyCount int64           `json:"replyCount"`
			} `json:"post"`
		} `json:"feed"`
	}
	if err := f.getJSON(ctx, endpoint, token, &payload); err != nil {
		return nil, "", fmt.Errorf("Bluesky-Beiträge konnten nicht abgerufen werden: %w", err)
	}

	posts := make([]FetchedPost, 0, len(payload.Feed))
	handle := firstNonEmpty(c.Handle, s.Handle, acc.DisplayName)
	for _, entry := range payload.Feed {
		p := entry.Post
		authorHandle := firstNonEmpty(p.Author.Handle, handle)
		if handle == "" {
			handle = authorHandle
		}
		mediaType, imageURL := extractBlueskyMedia(p.Embed)
		posts = append(posts, FetchedPost{
			ID:        p.URI,
			Caption:   strings.TrimSpace(p.Record.Text),
			MediaType: mediaType,
			ImageURL:  imageURL,
			Permalink: blueskyPermalink(p.URI, authorHandle),
			Likes:     p.LikeCount,
			Comments:  p.ReplyCount,
			Timestamp: parseSocialTime(p.Record.CreatedAt),
		})
	}
	return posts, strings.TrimPrefix(handle, "@"), nil
}

func extractBlueskyMedia(raw json.RawMessage) (string, string) {
	if len(raw) == 0 {
		return "text", ""
	}
	var env struct {
		Type   string `json:"$type"`
		Images []struct {
			Thumb    string `json:"thumb"`
			Fullsize string `json:"fullsize"`
		} `json:"images"`
		Thumbnail string `json:"thumbnail"`
		External  struct {
			Thumb string `json:"thumb"`
		} `json:"external"`
		Media json.RawMessage `json:"media"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return "text", ""
	}
	switch env.Type {
	case "app.bsky.embed.images#view":
		if len(env.Images) > 0 {
			imgURL := firstNonEmpty(env.Images[0].Thumb, env.Images[0].Fullsize)
			if len(env.Images) > 1 {
				return "carousel", imgURL
			}
			return "image", imgURL
		}
	case "app.bsky.embed.video#view":
		return "video", strings.TrimSpace(env.Thumbnail)
	case "app.bsky.embed.external#view":
		if thumb := strings.TrimSpace(env.External.Thumb); thumb != "" {
			return "image", thumb
		}
	case "app.bsky.embed.recordWithMedia#view":
		return extractBlueskyMedia(env.Media)
	default:
		if len(env.Images) > 0 {
			return "image", firstNonEmpty(env.Images[0].Thumb, env.Images[0].Fullsize)
		}
		if thumb := strings.TrimSpace(env.Thumbnail); thumb != "" {
			return "video", thumb
		}
	}
	return "text", ""
}

func blueskyPermalink(uri, handle string) string {
	if !strings.HasPrefix(uri, "at://") || handle == "" {
		return ""
	}
	parts := strings.Split(strings.TrimPrefix(uri, "at://"), "/")
	if len(parts) < 3 {
		return ""
	}
	return fmt.Sprintf("https://bsky.app/profile/%s/post/%s", url.PathEscape(handle), url.PathEscape(parts[len(parts)-1]))
}

func (f *fetcher) fetchMastodon(ctx context.Context, acc AccountRecord, limit int) ([]FetchedPost, string, error) {
	var s mastodonSettings
	if len(bytes.TrimSpace(acc.Settings)) > 0 {
		if err := json.Unmarshal(acc.Settings, &s); err != nil {
			return nil, "", errors.New("Mastodon-Kontoeinstellungen konnten nicht gelesen werden")
		}
	}
	var c mastodonCredentials
	if err := json.Unmarshal(acc.Credentials, &c); err != nil && len(acc.Credentials) > 0 {
		return nil, "", errors.New("Mastodon-Zugangsdaten konnten nicht gelesen werden")
	}

	rawInstanceURL := strings.TrimSpace(s.InstanceURL)
	if rawInstanceURL == "" {
		return nil, "", errors.New("für diesen Mastodon-Account fehlt die Instanz-URL")
	}
	instanceURL, err := normalizeBaseURL(rawInstanceURL)
	if err != nil {
		return nil, "", errors.New("für diesen Mastodon-Account ist die Instanz-URL ungültig")
	}
	token := strings.TrimSpace(c.AccessToken)
	if token == "" {
		return nil, "", errors.New("für diesen Mastodon-Account fehlt ein gültiges Access-Token")
	}

	var account struct {
		ID       string `json:"id"`
		Username string `json:"username"`
		Acct     string `json:"acct"`
	}
	verifyURL := instanceURL + "/api/v1/accounts/verify_credentials"
	if err := f.getJSON(ctx, verifyURL, token, &account); err != nil {
		return nil, "", fmt.Errorf("Mastodon-Konto konnte nicht verifiziert werden: %w", err)
	}
	accountID := firstNonEmpty(account.ID, s.AccountID)
	if accountID == "" {
		return nil, "", errors.New("mastodon hat keine Account-ID zurückgegeben")
	}

	q := url.Values{}
	q.Set("limit", strconv.Itoa(limit))
	q.Set("exclude_replies", "true")
	statusURL := fmt.Sprintf("%s/api/v1/accounts/%s/statuses?%s", instanceURL, url.PathEscape(accountID), q.Encode())

	var statuses []struct {
		ID               string `json:"id"`
		Content          string `json:"content"`
		URL              string `json:"url"`
		CreatedAt        string `json:"created_at"`
		FavouritesCount  int64  `json:"favourites_count"`
		RepliesCount     int64  `json:"replies_count"`
		MediaAttachments []struct {
			Type       string `json:"type"`
			URL        string `json:"url"`
			PreviewURL string `json:"preview_url"`
		} `json:"media_attachments"`
	}
	if err := f.getJSON(ctx, statusURL, token, &statuses); err != nil {
		return nil, "", fmt.Errorf("Mastodon-Beiträge konnten nicht abgerufen werden: %w", err)
	}

	posts := make([]FetchedPost, 0, len(statuses))
	for _, st := range statuses {
		mediaType := "text"
		imageURL := ""
		if len(st.MediaAttachments) > 0 {
			att := st.MediaAttachments[0]
			switch strings.ToLower(att.Type) {
			case "video", "gifv":
				mediaType = "video"
				imageURL = strings.TrimSpace(att.PreviewURL)
			case "image":
				if len(st.MediaAttachments) > 1 {
					mediaType = "carousel"
				} else {
					mediaType = "image"
				}
				imageURL = firstNonEmpty(att.PreviewURL, att.URL)
			}
		}
		posts = append(posts, FetchedPost{
			ID:        st.ID,
			Caption:   stripHTML(st.Content),
			MediaType: mediaType,
			ImageURL:  imageURL,
			Permalink: sanitizeHTTPURL(st.URL),
			Likes:     st.FavouritesCount,
			Comments:  st.RepliesCount,
			Timestamp: parseSocialTime(st.CreatedAt),
		})
	}
	handle := strings.TrimPrefix(firstNonEmpty(account.Acct, account.Username, s.Username, acc.DisplayName), "@")
	return posts, handle, nil
}

func (f *fetcher) getJSON(ctx context.Context, rawURL, bearerToken string, dst any) error {
	parsed, err := url.Parse(rawURL)
	if err != nil || (parsed.Scheme != "https" && parsed.Scheme != "http") || parsed.Host == "" {
		return errors.New("ungültige API-URL")
	}
	if bearerToken != "" && parsed.Scheme != "https" {
		return errors.New("API-Aufrufe mit Zugangsdaten erfordern HTTPS")
	}

	reqCtx, cancel := context.WithTimeout(ctx, DefaultRequestTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, parsed.String(), nil)
	if err != nil {
		return errors.New(redactSecret(err.Error(), bearerToken))
	}
	req.Header.Set("Accept", "application/json")
	if bearerToken != "" {
		req.Header.Set("Authorization", "Bearer "+bearerToken)
	}

	resp, err := f.client.Do(req)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(ctx.Err(), context.Canceled) {
			return context.Canceled
		}
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) || errors.Is(reqCtx.Err(), context.DeadlineExceeded) {
			return context.DeadlineExceeded
		}
		return errors.New(redactSecret(err.Error(), bearerToken))
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		errBody, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		snippet := truncateRunes(strings.TrimSpace(redactSecret(string(errBody), bearerToken)), 300)
		if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
			if snippet != "" {
				return fmt.Errorf("zugriff verweigert (HTTP %d): %s", resp.StatusCode, snippet)
			}
			return fmt.Errorf("zugriff verweigert (HTTP %d): bitte Konto neu verbinden", resp.StatusCode)
		}
		if snippet != "" {
			return fmt.Errorf("HTTP %d: %s", resp.StatusCode, snippet)
		}
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	if resp.ContentLength > MaxJSONBytes {
		return errors.New("API-Antwort überschreitet das Größenlimit von 4 MiB")
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, MaxJSONBytes+1))
	if err != nil {
		return errors.New(redactSecret(err.Error(), bearerToken))
	}
	if len(body) > MaxJSONBytes {
		return errors.New("API-Antwort überschreitet das Größenlimit von 4 MiB")
	}
	if err := json.Unmarshal(body, dst); err != nil {
		return fmt.Errorf("ungültige JSON-Antwort: %s", redactSecret(err.Error(), bearerToken))
	}
	return nil
}

func (f *fetcher) downloadImages(ctx context.Context, posts []FetchedPost) {
	dlCtx, cancel := context.WithTimeout(ctx, MaxImageDownloadDuration)
	defer cancel()

	order := buildImageDownloadOrder(posts)

	downloaded := 0
	attempts := 0
	maxAttempts := MaxDownloadedImages * 2
	for _, idx := range order {
		if dlCtx.Err() != nil || downloaded >= MaxDownloadedImages || attempts >= maxAttempts {
			return
		}
		rawURL := strings.TrimSpace(posts[idx].ImageURL)
		if rawURL == "" {
			continue
		}
		attempts++
		data, err := f.downloadImage(dlCtx, rawURL)
		if err != nil || len(data) == 0 {
			continue
		}
		posts[idx].ImageBytes = data
		downloaded++
	}

	// If budget remains after primary images, fetch up to 3 extra slides per top carousel (4 total).
	for _, idx := range order {
		if dlCtx.Err() != nil || downloaded >= MaxDownloadedImages || attempts >= maxAttempts {
			return
		}
		if posts[idx].MediaType != "carousel" || len(posts[idx].ExtraImageURLs) == 0 {
			continue
		}
		addedForCarousel := 0
		for _, rawURL := range posts[idx].ExtraImageURLs {
			if addedForCarousel >= 3 || dlCtx.Err() != nil || downloaded >= MaxDownloadedImages || attempts >= maxAttempts {
				break
			}
			safeURL := sanitizeHTTPURL(rawURL)
			if safeURL == "" {
				continue
			}
			attempts++
			data, err := f.downloadImage(dlCtx, safeURL)
			if err != nil || len(data) == 0 {
				continue
			}
			posts[idx].ExtraImages = append(posts[idx].ExtraImages, data)
			downloaded++
			addedForCarousel++
		}
	}
}

func buildImageDownloadOrder(posts []FetchedPost) []int {
	buckets := map[string][]int{
		"image":    nil,
		"carousel": nil,
		"video":    nil,
		"other":    nil,
	}
	bucketOrder := []string{"image", "carousel", "video", "other"}

	for i := range posts {
		if strings.TrimSpace(posts[i].ImageURL) == "" {
			continue
		}
		switch posts[i].MediaType {
		case "image", "carousel", "video":
			buckets[posts[i].MediaType] = append(buckets[posts[i].MediaType], i)
		default:
			buckets["other"] = append(buckets["other"], i)
		}
	}

	total := 0
	for _, key := range bucketOrder {
		b := buckets[key]
		if len(b) == 0 {
			continue
		}
		total += len(b)
		sort.SliceStable(b, func(i, j int) bool {
			ei := postEngagement(posts[b[i]])
			ej := postEngagement(posts[b[j]])
			if ei != ej {
				return ei > ej
			}
			return b[i] < b[j]
		})
	}

	order := make([]int, 0, total)
	for round := 0; len(order) < total; round++ {
		progressed := false
		for _, key := range bucketOrder {
			b := buckets[key]
			if round < len(b) {
				order = append(order, b[round])
				progressed = true
			}
		}
		if !progressed {
			break
		}
	}
	return order
}

func containsString(items []string, target string) bool {
	for _, s := range items {
		if s == target {
			return true
		}
	}
	return false
}

func (f *fetcher) downloadImage(ctx context.Context, rawURL string) ([]byte, error) {
	safeURL := sanitizeHTTPURL(rawURL)
	if safeURL == "" {
		return nil, errors.New("ungültige Bild-URL")
	}

	reqCtx, cancel := context.WithTimeout(ctx, DefaultRequestTimeout)
	defer cancel()

	// Do not attach Authorization headers when fetching CDN media assets.
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, safeURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "image/*,*/*;q=0.5")

	resp, err := f.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "" {
		if mediaType, _, err := mime.ParseMediaType(ct); err == nil {
			if strings.HasPrefix(mediaType, "text/") ||
				strings.HasPrefix(mediaType, "video/") ||
				strings.HasPrefix(mediaType, "audio/") ||
				mediaType == "application/json" ||
				mediaType == "application/xml" {
				return nil, fmt.Errorf("unerwarteter Inhaltstyp %q", mediaType)
			}
		}
	}
	if resp.ContentLength > MaxImageBytes {
		return nil, errors.New("bild überschreitet 4 MiB")
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, MaxImageBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > MaxImageBytes {
		return nil, errors.New("bild überschreitet 4 MiB")
	}
	return data, nil
}

func normalizeBaseURL(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.ContainsAny(trimmed, " \t\r\n") {
		return "", errors.New("ungültige Basis-URL")
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Scheme != "https" || parsed.Hostname() == "" || parsed.User != nil {
		return "", errors.New("ungültige Basis-URL")
	}
	parsed.RawQuery = ""
	parsed.Fragment = ""
	return strings.TrimRight(parsed.String(), "/"), nil
}

// sanitizeHTTPURL returns a trimmed http/https URL without whitespace or
// embedded userinfo, or "" if the input is unsafe or malformed.
func sanitizeHTTPURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.ContainsAny(trimmed, " \t\r\n") {
		return ""
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || (parsed.Scheme != "https" && parsed.Scheme != "http") || parsed.Hostname() == "" || parsed.User != nil {
		return ""
	}
	return parsed.String()
}

func truncateRunes(s string, maxRunes int) string {
	if maxRunes <= 0 || utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	r := []rune(s)
	return string(r[:maxRunes]) + "..."
}

func normalizeMetaMediaType(raw, mediaURL, thumbURL string) string {
	switch strings.ToUpper(strings.TrimSpace(raw)) {
	case "VIDEO", "REELS":
		return "video"
	case "CAROUSEL_ALBUM":
		return "carousel"
	case "IMAGE":
		return "image"
	default:
		if strings.TrimSpace(mediaURL) != "" || strings.TrimSpace(thumbURL) != "" {
			return "image"
		}
		return "text"
	}
}

func parseSocialTime(raw string) time.Time {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}
	}
	layouts := []string{
		time.RFC3339Nano,
		time.RFC3339,
		"2006-01-02T15:04:05-0700",
		"2006-01-02T15:04:05+0000",
		"2006-01-02 15:04:05",
	}
	for _, layout := range layouts {
		if t, err := time.Parse(layout, raw); err == nil {
			return t.UTC()
		}
	}
	return time.Time{}
}

func redactSecret(msg string, secrets ...string) string {
	out := msg
	for _, s := range secrets {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		out = strings.ReplaceAll(out, s, "[REDACTED]")
		escaped := url.QueryEscape(s)
		if escaped != s {
			out = strings.ReplaceAll(out, escaped, "[REDACTED]")
		}
	}
	return out
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

var (
	htmlBreakRe = regexp.MustCompile(`(?i)<(?:br\s*/?|/p\s*)>`)
	htmlTagRe   = regexp.MustCompile(`<[^>]+>`)
)

func stripHTML(raw string) string {
	if raw == "" {
		return ""
	}
	s := htmlBreakRe.ReplaceAllString(raw, "\n")
	s = htmlTagRe.ReplaceAllString(s, "")
	s = html.UnescapeString(s)
	lines := strings.Split(s, "\n")
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		out = append(out, strings.TrimSpace(line))
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}
