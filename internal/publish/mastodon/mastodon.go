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
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
)

// Default limits of a stock Mastodon instance.
const (
	MaxLength               = 500
	LinkLength              = 23
	MaxMedia                = 4
	maxAltTextRunes         = 1500
	DefaultMediaPollEvery   = 2 * time.Second
	DefaultMediaPollAttempt = 10
)

var (
	mimeParamEscaper  = strings.NewReplacer("\\", "\\\\", `"`, `\"`, "\r", "", "\n", "")
	headerLineCleaner = strings.NewReplacer("\r", "", "\n", "")
)

// truncateRunes trims leading/trailing whitespace and caps s to at most max
// Unicode code points without splitting multi-byte UTF-8 sequences.
func truncateRunes(s string, max int) string {
	s = strings.TrimSpace(s)
	if max <= 0 || s == "" {
		return ""
	}
	n := 0
	for i := range s {
		if n == max {
			return strings.TrimSpace(s[:i])
		}
		n++
	}
	return s
}

// isValidID rejects empty, dot-segment, or delimiter-bearing identifiers that
// must not be interpolated into REST paths.
func isValidID(id string) bool {
	return id != "" && id != "." && id != ".." && !strings.ContainsAny(id, "/?#\\")
}

// redactError ensures none of secrets appear in err's message or wrapped cause
// while preserving *publish.Error metadata (Kind, Code, Status, RetryAfter,
// RetryAt).
func redactError(err error, secrets ...string) error {
	if err == nil || len(secrets) == 0 {
		return err
	}
	var pe *publish.Error
	if errors.As(err, &pe) {
		msg := publish.Redact(pe.Message, secrets...)
		var inner error
		changed := msg != pe.Message
		if pe.Err != nil {
			orig := pe.Err.Error()
			red := publish.Redact(orig, secrets...)
			if red != orig {
				inner = errors.New(red)
				changed = true
			} else {
				inner = pe.Err
			}
		}
		if !changed {
			return err
		}
		cp := *pe
		cp.Message = msg
		cp.Err = inner
		return &cp
	}
	orig := err.Error()
	if red := publish.Redact(orig, secrets...); red != orig {
		return errors.New(red)
	}
	return err
}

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
	// MediaPollInterval and MediaPollAttempts control waiting for async media
	// processing (HTTP 202 from POST /api/v2/media).
	MediaPollInterval time.Duration
	MediaPollAttempts int
	// Sleep waits between media polls, default a context-aware timer.
	Sleep func(ctx context.Context, d time.Duration) error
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
	mediaPollEvery     time.Duration
	mediaPollTries     int
	sleep              func(ctx context.Context, d time.Duration) error
	now                func() time.Time
	limits             limitsCache

	// appLocks serializes app registration and deletion per AppStore key so
	// concurrent connects to one instance register a single app. Entries are
	// ref-counted and removed when no caller holds or waits on them.
	appLocksMu sync.Mutex
	appLocks   map[appKey]*refMutex
}

type refMutex struct {
	mu   sync.Mutex
	refs int
}

var (
	_ publish.Connector        = (*Connector)(nil)
	_ publish.ConnectionTester = (*Connector)(nil)
	_ publish.OAuthConnector   = (*Connector)(nil)
	_ publish.AccountValidator = (*Connector)(nil)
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
	if o.MediaPollInterval <= 0 {
		o.MediaPollInterval = DefaultMediaPollEvery
	}
	if o.MediaPollAttempts <= 0 {
		o.MediaPollAttempts = DefaultMediaPollAttempt
	}
	if o.Sleep == nil {
		o.Sleep = func(ctx context.Context, d time.Duration) error {
			t := time.NewTimer(d)
			defer t.Stop()
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-t.C:
				return nil
			}
		}
	}
	return &Connector{
		http: o.HTTP, allowHTTP: o.AllowInsecureHTTP, clientName: o.ClientName, website: o.Website, scopes: o.Scopes,
		apps: o.Apps, instanceTTL: o.InstanceTTL, instanceFailureTTL: o.InstanceFailureTTL,
		mediaPollEvery: o.MediaPollInterval, mediaPollTries: o.MediaPollAttempts, sleep: o.Sleep, now: o.Now,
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
		Media:       true,
		MaxMedia:    MaxMedia,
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
	issues = append(issues, publish.ValidateMedia(pc.Media, publish.MediaCapabilities{
		MaxItems: MaxMedia,
		Kinds:    []string{"image", "video", "audio"},
	})...)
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
	token := strings.TrimSpace(creds.AccessToken)
	if token == "" {
		return session{}, publish.Permanent(publish.CodeAuth, "Für das Mastodon-Konto ist kein Zugriffstoken hinterlegt.", nil)
	}
	return session{base: base, token: token, settings: st}, nil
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
	Status     string   `json:"status"`
	Visibility string   `json:"visibility,omitempty"`
	Language   string   `json:"language,omitempty"`
	MediaIDs   []string `json:"media_ids,omitempty"`
}

func (c *Connector) uploadMedia(ctx context.Context, s session, m publish.MediaAttachment, idx int) (string, error) {
	data, err := m.Bytes()
	if err != nil {
		return "", redactError(err, s.token)
	}
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	h := make(textproto.MIMEHeader)
	filename := mimeParamEscaper.Replace(m.Filename(idx))
	contentType := strings.TrimSpace(headerLineCleaner.Replace(m.ContentType()))
	h.Set("Content-Disposition", fmt.Sprintf(`form-data; name="file"; filename="%s"`, filename))
	h.Set("Content-Type", contentType)
	part, err := mw.CreatePart(h)
	if err != nil {
		return "", publish.Permanent(publish.CodeInvalidContent, "Medienanhang konnte nicht vorbereitet werden.", redactError(err, s.token))
	}
	if _, err := part.Write(data); err != nil {
		return "", publish.Permanent(publish.CodeInvalidContent, "Medienanhang konnte nicht vorbereitet werden.", redactError(err, s.token))
	}
	if alt := truncateRunes(m.AltText, maxAltTextRunes); alt != "" {
		if err := mw.WriteField("description", alt); err != nil {
			return "", publish.Permanent(publish.CodeInvalidContent, "Alt-Text konnte nicht vorbereitet werden.", redactError(err, s.token))
		}
	}
	if err := mw.Close(); err != nil {
		return "", publish.Permanent(publish.CodeInvalidContent, "Medienanhang konnte nicht abgeschlossen werden.", redactError(err, s.token))
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.base+"/api/v2/media", &buf)
	if err != nil {
		return "", publish.Permanent(publish.CodeInvalidAccount, "Anfrage konnte nicht erstellt werden.", nil)
	}
	req.Header.Set("Authorization", "Bearer "+s.token)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	var media struct {
		ID string `json:"id"`
	}
	resp, err := c.http.Do(req, &media, s.token)
	if err != nil {
		return "", redactError(err, s.token)
	}
	mediaID := strings.TrimSpace(media.ID)
	if !isValidID(mediaID) {
		return "", publish.Permanent(publish.CodeInvalidResponse, "Mastodon hat keine gültige Medien-ID zurückgegeben.", nil)
	}
	if resp.Status == http.StatusAccepted {
		if err := c.waitForMedia(ctx, s, mediaID); err != nil {
			return "", redactError(err, s.token)
		}
	}
	return mediaID, nil
}

func (c *Connector) waitForMedia(ctx context.Context, s session, mediaID string) error {
	mediaID = strings.TrimSpace(mediaID)
	if !isValidID(mediaID) {
		return publish.Permanent(publish.CodeInvalidResponse, "Mastodon hat keine gültige Medien-ID zurückgegeben.", nil)
	}
	for i := 0; i < c.mediaPollTries; i++ {
		if err := ctx.Err(); err != nil {
			return publish.Transient(publish.CodeNetwork, "Warten auf Medienverarbeitung abgebrochen.", err)
		}
		if i > 0 {
			if err := c.sleep(ctx, c.mediaPollEvery); err != nil {
				return publish.Transient(publish.CodeNetwork, "Warten auf Medienverarbeitung abgebrochen.", err)
			}
		}
		req, err := s.request(ctx, http.MethodGet, "/api/v1/media/"+url.PathEscape(mediaID), nil)
		if err != nil {
			return err
		}
		resp, err := c.http.Do(req, nil, s.token)
		if err != nil {
			if publish.IsTransient(err) && publish.ErrorCode(err) != publish.CodeRateLimit && i < c.mediaPollTries-1 {
				continue
			}
			return redactError(err, s.token)
		}
		if resp.Status == http.StatusOK {
			return nil
		}
		if resp.Status != http.StatusPartialContent && resp.Status != http.StatusAccepted {
			return publish.Permanent(publish.CodeInvalidResponse, "Mastodon konnte das Medium nicht verarbeiten.", nil)
		}
	}
	return publish.Transient(publish.CodeServer,
		fmt.Sprintf("Mastodon verarbeitet das Medium noch (Zeitüberschreitung nach %d Abfragen).", c.mediaPollTries), nil)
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
	if issues := publish.ValidateMedia(pc.Media, publish.MediaCapabilities{
		MaxItems: MaxMedia,
		Kinds:    []string{"image", "video", "audio"},
	}); len(issues) > 0 {
		return publish.PublishResult{}, publish.Permanent(publish.CodeInvalidContent, issues[0].Message, nil)
	}
	// Past the instance's idempotency window the key no longer protects a
	// retry: look for a status an earlier attempt created before uploading
	// media so we do not leak orphaned attachments or burn upload rate limits.
	if at, ok := publish.AttemptFrom(ctx); ok && at.Number > 1 && !at.FirstAttemptAt.IsZero() &&
		c.now().Sub(at.FirstAttemptAt) > idempotencyWindow {
		res, found, err := c.findEarlier(ctx, s, text, at.FirstAttemptAt)
		if found {
			return res, nil
		}
		if err != nil {
			var pe *publish.Error
			if !errors.As(err, &pe) || pe.Status != http.StatusForbidden {
				// Only a 403 (e.g. a token without read scopes) permits
				// posting without a successful lookup; transient errors,
				// invalid responses and 401 abort to avoid duplicates or
				// masked auth failures.
				return publish.PublishResult{}, redactError(err, s.token)
			}
		}
	}
	var mediaIDs []string
	for i, m := range pc.Media {
		id, err := c.uploadMedia(ctx, s, m, i)
		if err != nil {
			return publish.PublishResult{}, err
		}
		mediaIDs = append(mediaIDs, id)
	}
	body, _ := json.Marshal(statusBody{
		Status:     text,
		Visibility: strings.TrimSpace(s.settings.Visibility),
		Language:   strings.TrimSpace(s.settings.Language),
		MediaIDs:   mediaIDs,
	})
	req, err := s.request(ctx, http.MethodPost, "/api/v1/statuses", body)
	if err != nil {
		return publish.PublishResult{}, err
	}
	if key := strings.TrimSpace(idempotencyKey); key != "" {
		req.Header.Set("Idempotency-Key", key)
	}
	var st status
	if _, err := c.http.Do(req, &st, s.token); err != nil {
		return publish.PublishResult{}, redactError(err, s.token)
	}
	stID := strings.TrimSpace(st.ID)
	if stID == "" {
		return publish.PublishResult{}, publish.Permanent(publish.CodeInvalidResponse, "Mastodon hat keine Status-ID zurückgegeben.", nil)
	}
	u := strings.TrimSpace(st.URL)
	if u == "" {
		u = strings.TrimSpace(st.URI)
	}
	return publish.PublishResult{ExternalID: stID, URL: u}, nil
}

// FetchMetrics reads favourites, reblogs and replies of a status as Likes,
// Shares and Comments. A deleted status yields a permanent CodeNotFound error.
func (c *Connector) FetchMetrics(ctx context.Context, acc publish.Account, externalID string) (*publish.Metrics, error) {
	s, err := c.session(acc)
	if err != nil {
		return nil, err
	}
	externalID = strings.TrimSpace(externalID)
	if !isValidID(externalID) {
		return nil, publish.Permanent(publish.CodeNotFound, "Ungültige Status-ID.", nil)
	}
	req, err := s.request(ctx, http.MethodGet, "/api/v1/statuses/"+url.PathEscape(externalID), nil)
	if err != nil {
		return nil, err
	}
	var st status
	if _, err := c.http.Do(req, &st, s.token); err != nil {
		return nil, redactError(err, s.token)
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
		return AccountInfo{}, redactError(err, s.token)
	}
	info.ID = strings.TrimSpace(info.ID)
	if !isValidID(info.ID) {
		return AccountInfo{}, publish.Permanent(publish.CodeInvalidResponse, "Mastodon hat kein Konto zurückgegeben.", nil)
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
