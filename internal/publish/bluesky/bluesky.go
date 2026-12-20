// Package bluesky implements the Bluesky connector on top of the official AT
// Protocol XRPC API: sessions from handle + app password
// (com.atproto.server.createSession/refreshSession), posts via
// com.atproto.repo.createRecord (app.bsky.feed.post) with link and hashtag
// facets and an external link card, and metrics from app.bsky.feed.getPosts.
//
// Accounts carry a configurable service URL (PDS or entryway, default
// https://bsky.social). Credentials.AuthType leaves room for AT Protocol
// OAuth; until it is implemented only app passwords are accepted.
package bluesky

import (
	"bytes"
	"container/list"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
)

// Limits of app.bsky.feed.post.
const (
	MaxLength      = 300  // graphemes
	MaxTextBytes   = 3000 // UTF-8 bytes
	MaxThumbBytes  = 1_000_000
	MaxImages      = 4
	MaxImageBytes  = 1_000_000
	MaxVideoBytes  = 100 * 1024 * 1024
	DefaultService = "https://bsky.social"
	DefaultWebURL  = "https://bsky.app"
	// PostCollection is the NSID of post records.
	PostCollection = "app.bsky.feed.post"
	// AuthAppPassword is the publish.AuthKind of Bluesky accounts: they are
	// connected with handle + app password, not via OAuth or webhook.
	AuthAppPassword = publish.AuthAppPassword
)

// Settings are the non-secret settings of a Bluesky account.
type Settings struct {
	// ServiceURL is the PDS or entryway, default DefaultService.
	ServiceURL string `json:"serviceUrl,omitempty"`
	// AppViewURL optionally reads metrics from a public AppView (e.g.
	// https://public.api.bsky.app) without authentication. Empty means the
	// PDS proxies app.bsky.feed.getPosts with the account session.
	AppViewURL string `json:"appViewUrl,omitempty"`
	// Languages are BCP-47 codes stored as "langs" on each post.
	Languages []string `json:"languages,omitempty"`
	// LinkCard toggles the external link card embed (default true).
	LinkCard *bool `json:"linkCard,omitempty"`
	// ShortenLinks displays long links shortened (default true); the
	// facet always points to the full URL.
	ShortenLinks *bool `json:"shortenLinks,omitempty"`
	// DID and Handle are filled after connecting (informational).
	DID    string `json:"did,omitempty"`
	Handle string `json:"handle,omitempty"`
}

// Credentials is the decrypted credential blob of a Bluesky account.
type Credentials struct {
	// AuthType is AuthTypeAppPassword (default when empty) or, later,
	// AuthTypeOAuth.
	AuthType string `json:"authType,omitempty"`
	// Identifier is the handle, DID or e-mail used to log in.
	Identifier string `json:"identifier,omitempty"`
	// AppPassword is kept to log in again when the refresh token expired.
	AppPassword string `json:"appPassword,omitempty"`
	AccessJwt   string `json:"accessJwt,omitempty"`
	RefreshJwt  string `json:"refreshJwt,omitempty"`
	DID         string `json:"did,omitempty"`
	Handle      string `json:"handle,omitempty"`
}

// LinkCard is the preview shown for a link. Thumb (optional) is uploaded as
// a blob when it is an image of at most MaxThumbBytes.
type LinkCard struct {
	Title       string
	Description string
	Thumb       []byte
	ThumbMIME   string
}

// LinkPreviewer supplies link card metadata, e.g. from the page's Open Graph
// tags. Without one, cards show the link's host as title.
type LinkPreviewer interface {
	Preview(ctx context.Context, link string) (LinkCard, error)
}

// SessionUpdateFunc is called after a session was created or refreshed with
// the new credential blob, which the caller should store encrypted on the
// account. Refresh tokens rotate, so persisting them avoids new logins.
type SessionUpdateFunc func(ctx context.Context, accountID uuid.UUID, credentials json.RawMessage)

// Options configure the connector.
type Options struct {
	// HTTP is the shared client; nil creates one with RateLimitTransport.
	HTTP *publish.HTTP
	// AllowInsecureHTTP permits http:// service URLs and, when HTTP is nil,
	// turns off the address guard of the default client so loopback
	// services are reachable (tests only).
	AllowInsecureHTTP bool
	// DefaultServiceURL is used when an account has no ServiceURL.
	DefaultServiceURL string
	// WebURL is the base of post links, default DefaultWebURL.
	WebURL string
	// Previewer fills link cards (optional).
	Previewer LinkPreviewer
	// OnSessionUpdate persists renewed credentials (optional).
	OnSessionUpdate SessionUpdateFunc
	// Now is the clock, default time.Now.
	Now func() time.Time
}

// Connector talks to AT Protocol services. Safe for concurrent use.
type Connector struct {
	http           *publish.HTTP
	allowHTTP      bool
	defaultService string
	webURL         string
	previewer      LinkPreviewer
	onUpdate       SessionUpdateFunc
	now            func() time.Time

	mu          sync.Mutex
	sessions    map[uuid.UUID]*sessionEntry
	sessionList *list.List
	attempts    map[string]*list.Element // idempotency key → attemptEntry
	attemptList *list.List
}

type attemptEntry struct {
	key       string
	createdAt string
}

var (
	_ publish.Connector        = (*Connector)(nil)
	_ publish.ConnectionTester = (*Connector)(nil)
	_ publish.Renderer         = (*Connector)(nil)
	_ publish.AccountValidator = (*Connector)(nil)

	_ publish.AppPasswordConnector = (*Connector)(nil)
)

// New returns a Bluesky connector.
func New(o Options) *Connector {
	if o.HTTP == nil {
		var rt http.RoundTripper
		if o.AllowInsecureHTTP {
			rt = publish.NewTransport(publish.HTTPOptions{AllowInternalAddresses: true})
		}
		o.HTTP = publish.NewHTTP(publish.HTTPOptions{Transport: RateLimitTransport(rt)})
	}
	if o.DefaultServiceURL == "" {
		o.DefaultServiceURL = DefaultService
	}
	if o.WebURL == "" {
		o.WebURL = DefaultWebURL
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	return &Connector{
		http: o.HTTP, allowHTTP: o.AllowInsecureHTTP, defaultService: o.DefaultServiceURL,
		webURL: strings.TrimRight(o.WebURL, "/"), previewer: o.Previewer, onUpdate: o.OnSessionUpdate, now: o.Now,
		sessions: map[uuid.UUID]*sessionEntry{}, sessionList: list.New(),
		attempts: map[string]*list.Element{}, attemptList: list.New(),
	}
}

func (c *Connector) Platform() string { return domain.PlatformBluesky }

func (c *Connector) Capabilities() publish.Capabilities {
	return publish.Capabilities{
		DisplayName: "Bluesky",
		MaxLength:   MaxLength,
		Media:       true,
		MaxMedia:    MaxImages,
		Metrics:     true,
		OAuth:       false,
		Auth:        AuthAppPassword,
	}
}

// Render returns the post text with long links shortened for display.
func (c *Connector) Render(pc publish.PostContent) string {
	return BuildRichText(pc.Render(), true).Text
}

func (c *Connector) Validate(pc publish.PostContent) []publish.Issue {
	return validate(pc, true)
}

// CapabilitiesFor implements publish.AccountValidator; the capabilities do
// not depend on the account.
func (c *Connector) CapabilitiesFor(context.Context, publish.Account) publish.Capabilities {
	return c.Capabilities()
}

// ValidateFor implements publish.AccountValidator: like Validate, but long
// links count in full when the account disables link shortening, as they do
// in Publish.
func (c *Connector) ValidateFor(_ context.Context, acc publish.Account, pc publish.PostContent) []publish.Issue {
	var st Settings
	if err := acc.DecodeSettings(&st); err != nil {
		return c.Validate(pc)
	}
	return validate(pc, boolOr(st.ShortenLinks, true))
}

func validate(pc publish.PostContent, shorten bool) []publish.Issue {
	issues := validateText(BuildRichText(pc.Render(), shorten).Text)
	if l := strings.TrimSpace(pc.LinkURL); l != "" && !publish.ValidLink(l, false) {
		issues = append(issues, publish.Issue{Code: publish.IssueLink, Message: "Der Link ist keine gültige http(s)-Adresse."})
	}
	issues = append(issues, validateMedia(pc.Media)...)
	return issues
}

func validateMedia(media []publish.MediaAttachment) []publish.Issue {
	if len(media) == 0 {
		return nil
	}
	issues := publish.ValidateMedia(media, publish.MediaCapabilities{
		MaxItems:      MaxImages,
		Kinds:         []string{"image", "video"},
		MaxImageBytes: MaxImageBytes,
		MaxVideoBytes: MaxVideoBytes,
	})
	videos, images := 0, 0
	for _, m := range media {
		switch m.Kind {
		case "video":
			videos++
		case "image":
			images++
		}
	}
	if videos > 0 && (videos > 1 || images > 0) {
		issues = append(issues, publish.Issue{
			Code:    publish.IssueMediaInvalid,
			Message: "Bluesky erlaubt entweder bis zu 4 Bilder oder genau 1 Video pro Beitrag.",
		})
	}
	return issues
}

// validateText checks the 300 grapheme and 3000 byte limits.
func validateText(text string) []publish.Issue {
	var issues []publish.Issue
	n := GraphemeLen(text)
	if strings.TrimSpace(text) == "" {
		issues = append(issues, publish.Issue{Code: publish.IssueEmpty, Message: "Der Beitrag ist leer."})
	}
	if n > MaxLength {
		issues = append(issues, publish.Issue{
			Code: publish.IssueTooLong,
			Message: fmt.Sprintf("Der Beitrag ist %d Zeichen lang, Bluesky erlaubt höchstens %d. Kürze ihn um %d Zeichen.",
				n, MaxLength, n-MaxLength),
		})
	} else if len(text) > MaxTextBytes {
		issues = append(issues, publish.Issue{
			Code:    publish.IssueTooLong,
			Message: fmt.Sprintf("Der Beitrag ist %d Bytes groß, Bluesky erlaubt höchstens %d.", len(text), MaxTextBytes),
		})
	}
	return issues
}

// NormalizeServiceURL turns "bsky.social" or "https://bsky.social/" into
// "https://bsky.social". An empty value yields def. http:// is only accepted
// when allowHTTP is set.
func NormalizeServiceURL(raw, def string, allowHTTP bool) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		raw = def
	}
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", publish.Permanent(publish.CodeInvalidAccount, "Die Adresse des Bluesky-Servers ist ungültig.", nil)
	}
	switch u.Scheme {
	case "https":
	case "http":
		if !allowHTTP {
			return "", publish.Permanent(publish.CodeInvalidAccount, "Der Bluesky-Server muss per https erreichbar sein.", nil)
		}
	default:
		return "", publish.Permanent(publish.CodeInvalidAccount, "Die Adresse des Bluesky-Servers ist ungültig.", nil)
	}
	return u.Scheme + "://" + strings.ToLower(u.Host), nil
}

// NormalizeIdentifier strips whitespace and a leading '@' from a handle.
func NormalizeIdentifier(id string) string {
	return strings.TrimPrefix(strings.TrimSpace(id), "@")
}

type config struct {
	base     string
	settings Settings
	creds    Credentials
}

func (c *Connector) config(acc publish.Account) (config, error) {
	var cfg config
	if err := acc.DecodeSettings(&cfg.settings); err != nil {
		return config{}, err
	}
	if err := acc.DecodeCredentials(&cfg.creds); err != nil {
		return config{}, err
	}
	base, err := NormalizeServiceURL(cfg.settings.ServiceURL, c.defaultService, c.allowHTTP)
	if err != nil {
		return config{}, err
	}
	cfg.base = base
	if cfg.creds.AppPassword == "" && cfg.creds.RefreshJwt == "" && cfg.creds.AccessJwt == "" {
		return config{}, publish.Permanent(publish.CodeAuth, "Für das Bluesky-Konto sind keine Zugangsdaten hinterlegt.", nil)
	}
	return cfg, nil
}

func boolOr(b *bool, def bool) bool {
	if b == nil {
		return def
	}
	return *b
}

// External is the app.bsky.embed.external#external object.
type External struct {
	URI         string          `json:"uri"`
	Title       string          `json:"title"`
	Description string          `json:"description"`
	Thumb       json.RawMessage `json:"thumb,omitempty"`
}

// AspectRatio is the optional width/height hint for image and video embeds.
type AspectRatio struct {
	Width  int `json:"width"`
	Height int `json:"height"`
}

// EmbedImage is one entry of app.bsky.embed.images.
type EmbedImage struct {
	Alt         string          `json:"alt"`
	Image       json.RawMessage `json:"image"`
	AspectRatio *AspectRatio    `json:"aspectRatio,omitempty"`
}

// Embed represents an AT Protocol post embed (external link card, images, or video).
type Embed struct {
	Type        string          `json:"$type"`
	External    *External       `json:"external,omitempty"`
	Images      []EmbedImage    `json:"images,omitempty"`
	Video       json.RawMessage `json:"video,omitempty"`
	Alt         string          `json:"alt,omitempty"`
	AspectRatio *AspectRatio    `json:"aspectRatio,omitempty"`
}

// Post is the app.bsky.feed.post record ZenitCast writes.
type Post struct {
	Type      string   `json:"$type"`
	Text      string   `json:"text"`
	CreatedAt string   `json:"createdAt"`
	Facets    []Facet  `json:"facets,omitempty"`
	Langs     []string `json:"langs,omitempty"`
	Embed     *Embed   `json:"embed,omitempty"`
}

type createRecordInput struct {
	Repo       string `json:"repo"`
	Collection string `json:"collection"`
	Record     Post   `json:"record"`
}

type recordRef struct {
	URI string `json:"uri"`
	CID string `json:"cid"`
}

// Publish creates an app.bsky.feed.post record. The AT Protocol has no
// idempotency header: when an attempt with the same idempotencyKey ended
// with a transient error (the record may exist), the retry first looks for
// a recent record with identical text and createdAt and returns it;
// otherwise it posts with a fresh createdAt. The createdAt is persisted via
// publish.Attempt (SaveState) when available, so this also works across
// instances and restarts.
func (c *Connector) Publish(ctx context.Context, acc publish.Account, pc publish.PostContent, idempotencyKey string) (publish.PublishResult, error) {
	cfg, err := c.config(acc)
	if err != nil {
		return publish.PublishResult{}, err
	}
	rt := BuildRichText(pc.Render(), boolOr(cfg.settings.ShortenLinks, true))
	if issues := validateText(rt.Text); len(issues) > 0 {
		return publish.PublishResult{}, publish.Permanent(publish.CodeInvalidContent, issues[0].Message, nil)
	}
	if issues := validateMedia(pc.Media); len(issues) > 0 {
		return publish.PublishResult{}, publish.Permanent(publish.CodeInvalidContent, issues[0].Message, nil)
	}
	cardLink := strings.TrimSpace(pc.LinkURL)
	if !publish.ValidLink(cardLink, false) {
		cardLink = ""
		if len(rt.Links) > 0 && publish.ValidLink(rt.Links[0], false) {
			cardLink = rt.Links[0]
		}
	}

	createdAt, retry, err := c.beginAttempt(ctx, idempotencyKey)
	if err != nil {
		return publish.PublishResult{}, err
	}
	var (
		res   publish.PublishResult
		found bool
	)
	if retry {
		err = c.withSession(ctx, acc, cfg, func(s *authState) error {
			ref, ferr := c.findRecord(ctx, s, rt.Text, createdAt)
			if ferr != nil {
				return ferr
			}
			if ref != nil {
				res = c.result(s, *ref)
				found = true
			}
			return nil
		})
		if err == nil && !found {
			// The earlier attempt created nothing: post with the current
			// time so that a post delayed by backoff is not backdated.
			createdAt, err = c.restartAttempt(ctx, idempotencyKey)
		}
	}
	if err == nil && !found {
		var baseEmbed *Embed
		var thumb *thumbUpload
		if len(pc.Media) == 0 && cardLink != "" && boolOr(cfg.settings.LinkCard, true) {
			baseEmbed, thumb = c.buildLinkEmbed(ctx, cardLink)
		}
		var cache blobCache
		err = c.withSession(ctx, acc, cfg, func(s *authState) error {
			if derr := requireDID(s); derr != nil {
				return derr
			}
			cache.resetIfDIDChanged(s.creds.DID)
			post := Post{Type: PostCollection, Text: rt.Text, CreatedAt: createdAt, Facets: rt.Facets, Langs: cfg.settings.Languages}
			if len(pc.Media) > 0 {
				emb, merr := c.uploadMediaEmbed(ctx, s, pc.Media, &cache)
				if merr != nil {
					return merr
				}
				post.Embed = emb
			} else if baseEmbed != nil {
				emb := *baseEmbed
				if emb.External != nil && thumb != nil {
					extCopy := *emb.External
					blob := cache.thumb
					var berr error
					if len(blob) == 0 {
						blob, berr = c.uploadThumb(ctx, s, *thumb)
						if isExpiredToken(berr) {
							return berr
						}
						if berr == nil && len(blob) > 0 {
							cache.thumb = blob
						}
					}
					if berr == nil && len(blob) > 0 {
						extCopy.Thumb = blob
					}
					emb.External = &extCopy
				}
				post.Embed = &emb
			}
			var ref recordRef
			in := createRecordInput{Repo: s.creds.DID, Collection: PostCollection, Record: post}
			if xerr := c.xrpc(ctx, http.MethodPost, s.base, "com.atproto.repo.createRecord", nil, in, s.access, &ref, s.secrets()...); xerr != nil {
				return xerr
			}
			if ref.URI == "" {
				return publish.Permanent(publish.CodeInvalidResponse, "Bluesky hat keine Beitrags-URI zurückgegeben.", nil)
			}
			res = c.result(s, ref)
			return nil
		})
	}
	c.endAttempt(ctx, idempotencyKey, err)
	if err != nil {
		return publish.PublishResult{}, err
	}
	return res, nil
}

// maxAttempts bounds the in-memory idempotency map.
const maxAttempts = 1000

// attemptState is the connector state persisted with publish.Attempt.
type attemptState struct {
	// CreatedAt of the record the latest attempt created or tried to
	// create.
	CreatedAt string `json:"createdAt"`
}

// persistentAttempt returns the attempt from ctx if its state can be
// persisted.
func persistentAttempt(ctx context.Context, key string) (publish.Attempt, bool) {
	at, ok := publish.AttemptFrom(ctx)
	return at, ok && key != "" && at.SaveState != nil
}

func (c *Connector) timestamp() string {
	return c.now().UTC().Format("2006-01-02T15:04:05.000Z")
}

// saveAttempt persists createdAt before the record is created, so that a
// retry on any instance can look for it. Without it a lost response could
// lead to a duplicate post, so a failure aborts the attempt.
func saveAttempt(ctx context.Context, at publish.Attempt, createdAt string) error {
	b, err := json.Marshal(attemptState{CreatedAt: createdAt})
	if err == nil {
		err = at.SaveState(ctx, b)
	}
	if err != nil {
		return publish.Transient(publish.CodeServer, "Bluesky: Versuchsstatus konnte nicht gespeichert werden.", err)
	}
	return nil
}

// beginAttempt returns the createdAt to use and whether an earlier attempt
// with the same key may have created the record. The createdAt is kept in
// the attempt state (publish.Attempt) when the caller can persist it,
// otherwise in memory.
func (c *Connector) beginAttempt(ctx context.Context, key string) (string, bool, error) {
	now := c.timestamp()
	if at, ok := persistentAttempt(ctx, key); ok {
		var st attemptState
		if len(at.State) > 0 && json.Unmarshal(at.State, &st) == nil && st.CreatedAt != "" {
			return st.CreatedAt, true, nil
		}
		return now, false, saveAttempt(ctx, at, now)
	}
	if key == "" {
		return now, false, nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.attempts == nil {
		c.attempts = map[string]*list.Element{}
	}
	if c.attemptList == nil {
		c.attemptList = list.New()
	}
	if el, ok := c.attempts[key]; ok {
		c.attemptList.MoveToBack(el)
		return el.Value.(*attemptEntry).createdAt, true, nil
	}
	for len(c.attempts) >= maxAttempts && c.attemptList.Len() > 0 {
		oldest := c.attemptList.Front()
		c.attemptList.Remove(oldest)
		delete(c.attempts, oldest.Value.(*attemptEntry).key)
	}
	el := c.attemptList.PushBack(&attemptEntry{key: key, createdAt: now})
	c.attempts[key] = el
	return now, false, nil
}

// restartAttempt records a new createdAt for key after a retry found no
// record of the earlier attempt, and returns it.
func (c *Connector) restartAttempt(ctx context.Context, key string) (string, error) {
	now := c.timestamp()
	if at, ok := persistentAttempt(ctx, key); ok {
		return now, saveAttempt(ctx, at, now)
	}
	if key == "" {
		return now, nil
	}
	c.mu.Lock()
	if c.attempts == nil {
		c.attempts = map[string]*list.Element{}
	}
	if c.attemptList == nil {
		c.attemptList = list.New()
	}
	if el, ok := c.attempts[key]; ok {
		el.Value.(*attemptEntry).createdAt = now
		c.attemptList.MoveToBack(el)
	} else {
		for len(c.attempts) >= maxAttempts && c.attemptList.Len() > 0 {
			oldest := c.attemptList.Front()
			c.attemptList.Remove(oldest)
			delete(c.attempts, oldest.Value.(*attemptEntry).key)
		}
		c.attempts[key] = c.attemptList.PushBack(&attemptEntry{key: key, createdAt: now})
	}
	c.mu.Unlock()
	return now, nil
}

// endAttempt forgets the in-memory attempt unless it failed transiently, in
// which case the request may have reached the server. Persisted attempt
// state is kept: a later retry (e.g. after a manual retry of a failed
// entry) still looks for the record first.
func (c *Connector) endAttempt(ctx context.Context, key string, err error) {
	if _, ok := persistentAttempt(ctx, key); ok || key == "" || (err != nil && publish.IsTransient(err)) {
		return
	}
	c.mu.Lock()
	if el, ok := c.attempts[key]; ok {
		c.attemptList.Remove(el)
		delete(c.attempts, key)
	}
	c.mu.Unlock()
}

func requireDID(s *authState) error {
	if s.creds.DID == "" {
		return publish.Permanent(publish.CodeInvalidAccount, "Für das Bluesky-Konto ist keine DID hinterlegt.", nil)
	}
	return nil
}

// findRecord looks for a recent post with exactly this text and createdAt.
func (c *Connector) findRecord(ctx context.Context, s *authState, text, createdAt string) (*recordRef, error) {
	if err := requireDID(s); err != nil {
		return nil, err
	}
	q := url.Values{"repo": {s.creds.DID}, "collection": {PostCollection}, "limit": {"25"}}
	var out struct {
		Records []struct {
			URI   string `json:"uri"`
			CID   string `json:"cid"`
			Value struct {
				Text      string `json:"text"`
				CreatedAt string `json:"createdAt"`
			} `json:"value"`
		} `json:"records"`
	}
	if err := c.xrpc(ctx, http.MethodGet, s.base, "com.atproto.repo.listRecords", q, nil, s.access, &out, s.secrets()...); err != nil {
		return nil, err
	}
	for _, r := range out.Records {
		if r.Value.CreatedAt == createdAt && r.Value.Text == text {
			return &recordRef{URI: r.URI, CID: r.CID}, nil
		}
	}
	return nil, nil
}

type thumbUpload struct {
	data []byte
	mime string
}

type blobCache struct {
	did   string
	media map[int]json.RawMessage
	thumb json.RawMessage
}

func (bc *blobCache) resetIfDIDChanged(did string) {
	if bc.did != did {
		bc.did = did
		bc.media = nil
		bc.thumb = nil
	}
}

func (bc *blobCache) setMedia(i int, blob json.RawMessage) {
	if bc.media == nil {
		bc.media = map[int]json.RawMessage{}
	}
	bc.media[i] = blob
}

func normalizeImageMIME(raw string) string {
	mime := strings.ToLower(strings.TrimSpace(strings.Split(raw, ";")[0]))
	if strings.HasPrefix(mime, "image/") && len(mime) > len("image/") {
		return mime
	}
	return ""
}

func readMediaBytes(m publish.MediaAttachment, maxBytes int64, tooLargeMsg string) ([]byte, error) {
	if len(m.Data) > 0 {
		if int64(len(m.Data)) > maxBytes {
			return nil, publish.Permanent(publish.CodeInvalidContent, tooLargeMsg, nil)
		}
		return m.Data, nil
	}
	path := strings.TrimSpace(m.Path)
	if path == "" {
		return nil, publish.Permanent(publish.CodeInvalidContent, "Der Medienanhang enthält keine Daten.", nil)
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, publish.Permanent(publish.CodeInvalidContent, "Die Mediendatei konnte nicht gelesen werden.", nil)
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() {
		return nil, publish.Permanent(publish.CodeInvalidContent, "Die Mediendatei konnte nicht gelesen werden.", nil)
	}
	if fi.Size() > maxBytes {
		return nil, publish.Permanent(publish.CodeInvalidContent, tooLargeMsg, nil)
	}
	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, publish.Permanent(publish.CodeInvalidContent, "Die Mediendatei konnte nicht gelesen werden.", nil)
	}
	if int64(len(data)) > maxBytes {
		return nil, publish.Permanent(publish.CodeInvalidContent, tooLargeMsg, nil)
	}
	return data, nil
}

// buildLinkEmbed fetches link card metadata without holding the account
// session lock. Preview failures degrade to a card without metadata.
func (c *Connector) buildLinkEmbed(ctx context.Context, link string) (*Embed, *thumbUpload) {
	ext := External{URI: link, Title: link}
	if u, err := url.Parse(link); err == nil && u.Host != "" {
		ext.Title = strings.TrimPrefix(u.Hostname(), "www.")
	}
	var thumb *thumbUpload
	if c.previewer != nil {
		if card, err := c.previewer.Preview(ctx, link); err == nil {
			if t := strings.TrimSpace(card.Title); t != "" {
				ext.Title = t
			}
			ext.Description = strings.TrimSpace(card.Description)
			if thumbMIME := normalizeImageMIME(card.ThumbMIME); len(card.Thumb) > 0 && len(card.Thumb) <= MaxThumbBytes && thumbMIME != "" {
				thumb = &thumbUpload{data: card.Thumb, mime: thumbMIME}
			}
		}
	}
	return &Embed{Type: "app.bsky.embed.external", External: &ext}, thumb
}

func (c *Connector) uploadMediaEmbed(ctx context.Context, s *authState, media []publish.MediaAttachment, cache *blobCache) (*Embed, error) {
	if len(media) == 1 && media[0].Kind == "video" {
		m := media[0]
		blob := cache.media[0]
		if len(blob) == 0 {
			data, err := readMediaBytes(m, MaxVideoBytes, "Das Video überschreitet die maximale Dateigröße für Bluesky.")
			if err != nil {
				return nil, err
			}
			blob, err = c.uploadBlob(ctx, s, data, m.ContentType())
			if err != nil {
				return nil, err
			}
			cache.setMedia(0, blob)
		}
		emb := &Embed{Type: "app.bsky.embed.video", Video: blob, Alt: strings.TrimSpace(m.AltText)}
		if m.Width > 0 && m.Height > 0 {
			emb.AspectRatio = &AspectRatio{Width: m.Width, Height: m.Height}
		}
		return emb, nil
	}
	images := make([]EmbedImage, 0, len(media))
	for i, m := range media {
		blob := cache.media[i]
		if len(blob) == 0 {
			data, err := readMediaBytes(m, MaxImageBytes, "Das Bild überschreitet die maximale Dateigröße für Bluesky (1 MB).")
			if err != nil {
				return nil, err
			}
			blob, err = c.uploadBlob(ctx, s, data, m.ContentType())
			if err != nil {
				return nil, err
			}
			cache.setMedia(i, blob)
		}
		img := EmbedImage{Alt: strings.TrimSpace(m.AltText), Image: blob}
		if m.Width > 0 && m.Height > 0 {
			img.AspectRatio = &AspectRatio{Width: m.Width, Height: m.Height}
		}
		images = append(images, img)
	}
	return &Embed{Type: "app.bsky.embed.images", Images: images}, nil
}

func (c *Connector) uploadThumb(ctx context.Context, s *authState, thumb thumbUpload) (json.RawMessage, error) {
	return c.uploadBlob(ctx, s, thumb.data, thumb.mime)
}

func (c *Connector) uploadBlob(ctx context.Context, s *authState, data []byte, contentType string) (json.RawMessage, error) {
	var out struct {
		Blob json.RawMessage `json:"blob"`
	}
	if err := c.xrpc(ctx, http.MethodPost, s.base, "com.atproto.repo.uploadBlob", nil,
		rawBody{data: data, contentType: contentType}, s.access, &out, s.secrets()...); err != nil {
		return nil, err
	}
	trimmed := bytes.TrimSpace(out.Blob)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) || bytes.Equal(trimmed, []byte("{}")) {
		return nil, publish.Permanent(publish.CodeInvalidResponse, "Bluesky hat keinen Medien-Blob zurückgegeben.", nil)
	}
	return trimmed, nil
}

func (c *Connector) result(s *authState, ref recordRef) publish.PublishResult {
	res := publish.PublishResult{ExternalID: ref.URI}
	if _, _, rkey, ok := ParseURI(ref.URI); ok {
		actor := s.creds.Handle
		if actor == "" {
			actor = s.creds.DID
		}
		res.URL = c.webURL + "/profile/" + url.PathEscape(actor) + "/post/" + url.PathEscape(rkey)
	}
	return res
}

// ParseURI splits "at://<did>/<collection>/<rkey>".
func ParseURI(uri string) (repo, collection, rkey string, ok bool) {
	rest, found := strings.CutPrefix(uri, "at://")
	if !found {
		return "", "", "", false
	}
	parts := strings.Split(rest, "/")
	if len(parts) != 3 || parts[0] == "" || parts[1] == "" || parts[2] == "" || strings.ContainsAny(rest, "?# ") {
		return "", "", "", false
	}
	return parts[0], parts[1], parts[2], true
}

type postView struct {
	URI         string `json:"uri"`
	LikeCount   int64  `json:"likeCount"`
	RepostCount int64  `json:"repostCount"`
	ReplyCount  int64  `json:"replyCount"`
	QuoteCount  int64  `json:"quoteCount"`
}

// FetchMetrics reads app.bsky.feed.getPosts: likes as Likes, reposts plus
// quotes as Shares and replies as Comments. Raw holds all four counters. A
// deleted post yields a permanent CodeNotFound error.
func (c *Connector) FetchMetrics(ctx context.Context, acc publish.Account, externalID string) (*publish.Metrics, error) {
	if _, coll, _, ok := ParseURI(externalID); !ok || coll != PostCollection {
		return nil, publish.Permanent(publish.CodeNotFound, "Ungültige Bluesky-Beitrags-URI.", nil)
	}
	cfg, err := c.config(acc)
	if err != nil {
		return nil, err
	}
	q := url.Values{"uris": {externalID}}
	var out struct {
		Posts []postView `json:"posts"`
	}
	if cfg.settings.AppViewURL != "" {
		appView, err := NormalizeServiceURL(cfg.settings.AppViewURL, "", c.allowHTTP)
		if err != nil {
			return nil, err
		}
		err = c.xrpc(ctx, http.MethodGet, appView, "app.bsky.feed.getPosts", q, nil, "", &out)
		if err != nil {
			return nil, err
		}
	} else {
		err = c.withSession(ctx, acc, cfg, func(s *authState) error {
			return c.xrpc(ctx, http.MethodGet, s.base, "app.bsky.feed.getPosts", q, nil, s.access, &out, s.secrets()...)
		})
		if err != nil {
			return nil, err
		}
	}
	var p *postView
	for i := range out.Posts {
		if out.Posts[i].URI == externalID {
			p = &out.Posts[i]
		}
	}
	if p == nil {
		return nil, publish.Permanent(publish.CodeNotFound, "Der Bluesky-Beitrag wurde nicht gefunden.", nil)
	}
	raw, _ := json.Marshal(map[string]int64{
		"likeCount": p.LikeCount, "repostCount": p.RepostCount, "replyCount": p.ReplyCount, "quoteCount": p.QuoteCount,
	})
	likes, shares, comments := p.LikeCount, p.RepostCount+p.QuoteCount, p.ReplyCount
	return &publish.Metrics{Likes: &likes, Shares: &shares, Comments: &comments, Raw: raw}, nil
}

// TestConnection checks the session with com.atproto.server.getSession:
// "Verbunden als @handle".
func (c *Connector) TestConnection(ctx context.Context, acc publish.Account) (string, error) {
	cfg, err := c.config(acc)
	if err != nil {
		return "", err
	}
	var out sessionResponse
	err = c.withSession(ctx, acc, cfg, func(s *authState) error {
		return c.xrpc(ctx, http.MethodGet, s.base, "com.atproto.server.getSession", nil, nil, s.access, &out, s.secrets()...)
	})
	if err != nil {
		return "", err
	}
	if out.Handle == "" {
		return "", publish.Permanent(publish.CodeInvalidResponse, "Bluesky hat kein Konto zurückgegeben.", nil)
	}
	return "Verbunden als @" + out.Handle, nil
}

// Connect logs in with handle (or DID/e-mail) and app password and returns
// the credentials and settings to store on a new account. settings may set
// serviceUrl and the other Settings fields; identifier and appPassword come
// from the UI form. The result has the shape of an OAuth result so account
// creation can treat both alike; ExpiresAt is nil because sessions are
// renewed automatically.
func (c *Connector) Connect(ctx context.Context, settings json.RawMessage, identifier, appPassword string) (publish.OAuthResult, error) {
	var st Settings
	if err := (publish.Account{Settings: settings}).DecodeSettings(&st); err != nil {
		return publish.OAuthResult{}, err
	}
	base, err := NormalizeServiceURL(st.ServiceURL, c.defaultService, c.allowHTTP)
	if err != nil {
		return publish.OAuthResult{}, err
	}
	if strings.TrimSpace(st.AppViewURL) != "" {
		appView, err := NormalizeServiceURL(st.AppViewURL, "", c.allowHTTP)
		if err != nil {
			return publish.OAuthResult{}, err
		}
		st.AppViewURL = appView
	}
	identifier = NormalizeIdentifier(identifier)
	appPassword = strings.TrimSpace(appPassword)
	if identifier == "" || appPassword == "" {
		return publish.OAuthResult{}, publish.Permanent(publish.CodeInvalidAccount, "Gib Handle und App-Passwort an.", nil)
	}
	resp, err := c.createSession(ctx, base, identifier, appPassword)
	if err != nil {
		return publish.OAuthResult{}, err
	}
	st.ServiceURL, st.DID, st.Handle = base, resp.DID, resp.Handle
	creds := Credentials{
		AuthType: AuthTypeAppPassword, Identifier: identifier, AppPassword: appPassword,
		AccessJwt: resp.AccessJwt, RefreshJwt: resp.RefreshJwt, DID: resp.DID, Handle: resp.Handle,
	}
	stJSON, _ := json.Marshal(st)
	credJSON, _ := json.Marshal(creds)
	name := "@" + resp.Handle
	if resp.Handle == "" {
		name = resp.DID
	}
	return publish.OAuthResult{Credentials: credJSON, Settings: stJSON, DisplayName: name}, nil
}
