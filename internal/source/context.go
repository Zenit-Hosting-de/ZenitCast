package source

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/mmcdole/gofeed"
	"github.com/santhosh-tekuri/jsonschema/v6"
	"github.com/santhosh-tekuri/jsonschema/v6/kind"

	"github.com/Zenit-Hosting-de/ZenitCast/defaults"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
)

// TypeContext is the source type of a context feed: a JSON document in the
// format ZenitCast defines (defaults/schemas/context-feed.v1.schema.json)
// that another system exposes over HTTP(S). Its items become posting
// triggers like feed entries; its context entries are background knowledge
// for the prompts. An optional access key is sent as
// "Authorization: Bearer <key>", only over HTTPS.
const TypeContext = "context"

// ContextFeedSchemaPath is the path of the published feed schema in
// defaults.FS.
const ContextFeedSchemaPath = "schemas/context-feed.v1.schema.json"

// Limits of the context feed plugin.
const (
	DefaultContextTimeout = 30 * time.Second
	// maxContextTimeoutSeconds is the upper bound of timeoutSeconds; the
	// shared HTTP client stops every request after DefaultHTTPTimeout.
	maxContextTimeoutSeconds = 30
)

const contextSchema = `{
  "$schema": "https://json-schema.org/draft/2020-12/schema",
  "title": "Kontext-Feed (JSON)",
  "description": "JSON-Endpunkt eines anderen Systems im Format „ZenitCast Kontext-Feed v1“ (siehe docs/CONTEXT_FEED.md). „items“ werden zu Ideen, „context“ ist Hintergrundwissen für die Prompts. Ein optionaler Zugangsschlüssel wird als Bearer-Token und nur über HTTPS gesendet.",
  "type": "object",
  "required": ["url"],
  "additionalProperties": false,
  "properties": {
    "url": {
      "type": "string",
      "title": "URL des Kontext-Feeds",
      "pattern": "^https?://\\S+$",
      "maxLength": 2048
    },
    "fallbackRssUrl": {
      "type": "string",
      "title": "Fallback-RSS-URL (RSS 2.0 / Atom)",
      "description": "Optionaler RSS-2.0-/Atom-Feed als automatischer Fallback, falls der primäre JSON-Kontext-Feed nicht erreichbar oder ungültig ist. Der Zugangsschlüssel wird niemals an die Fallback-URL gesendet.",
      "pattern": "^https?://\\S+$",
      "maxLength": 2048
    },
    "autoSuggestCampaigns": {
      "type": "boolean",
      "title": "Kampagnen-Vorschläge automatisch erstellen",
      "description": "Erstellt für neue Feed-Einträge automatisch passende Kampagnen-Vorschläge zur manuellen Freigabe.",
      "default": true
    },
    "initialItems": {
      "type": "integer",
      "title": "Einträge beim ersten Abruf",
      "description": "Wie viele der neuesten Einträge beim ersten Abruf zu Ideen werden. Ältere Einträge gelten als bekannt.",
      "minimum": 0,
      "maximum": 100,
      "default": 3
    },
    "maxItems": {
      "type": "integer",
      "title": "Höchstens neue Einträge pro Abruf",
      "minimum": 1,
      "maximum": 200,
      "default": 20
    },
    "timeoutSeconds": {
      "type": "integer",
      "title": "Zeitlimit des Abrufs (Sekunden)",
      "minimum": 1,
      "maximum": 30,
      "default": 30
    }
  }
}`

// ContextFeedConfig is the config of a context source.
type ContextFeedConfig struct {
	URL                  string `json:"url"`
	FallbackRSSURL       string `json:"fallbackRssUrl,omitempty"`
	AutoSuggestCampaigns *bool  `json:"autoSuggestCampaigns,omitempty"`
	TimeoutSeconds       int    `json:"timeoutSeconds,omitempty"`
	limits
}

// AutoSuggestEnabled reports whether automatic campaign suggestions are enabled
// for this context feed (default true).
func (c ContextFeedConfig) AutoSuggestEnabled() bool {
	return c.AutoSuggestCampaigns == nil || *c.AutoSuggestCampaigns
}

// contextFeedDoc is the decoded feed document (version 1). Unknown fields
// are ignored.
type contextFeedDoc struct {
	Version int `json:"version"`
	Items   []struct {
		ID          string   `json:"id"`
		Title       string   `json:"title"`
		Text        string   `json:"text"`
		URL         string   `json:"url"`
		PublishedAt string   `json:"publishedAt"`
		Tags        []string `json:"tags"`
	} `json:"items"`
	Context []struct {
		ID         string `json:"id"`
		Title      string `json:"title"`
		Text       string `json:"text"`
		URL        string `json:"url"`
		ValidUntil string `json:"validUntil"`
	} `json:"context"`
}

// ContextFeed reads context feeds.
type ContextFeed struct {
	opts       HTTPOptions
	schema     *jsonschema.Schema
	feedSchema *jsonschema.Schema
}

// NewContextFeed returns the context feed plugin.
func NewContextFeed(opts HTTPOptions) *ContextFeed {
	return &ContextFeed{opts: opts.withDefaults(), schema: compileSchema(TypeContext, []byte(contextSchema)),
		feedSchema: mustCompileFeedSchema()}
}

// ContextFeedSchemaJSON returns the published feed schema document.
func ContextFeedSchemaJSON() json.RawMessage {
	b, err := fs.ReadFile(defaults.FS, ContextFeedSchemaPath)
	if err != nil {
		panic(fmt.Sprintf("source: %s: %v", ContextFeedSchemaPath, err))
	}
	return b
}

// mustCompileFeedSchema compiles the feed schema with format assertions
// (date-time, uri), so a document is checked completely by the schema.
func mustCompileFeedSchema() *jsonschema.Schema {
	v, err := jsonschema.UnmarshalJSON(bytes.NewReader(ContextFeedSchemaJSON()))
	if err != nil {
		panic(fmt.Sprintf("source: %s: %v", ContextFeedSchemaPath, err))
	}
	c := jsonschema.NewCompiler()
	c.UseLoader(noSchemaLoader{})
	c.AssertFormat()
	const loc = "mem:///context-feed.v1.schema.json"
	if err := c.AddResource(loc, v); err != nil {
		panic(fmt.Sprintf("source: %s: %v", ContextFeedSchemaPath, err))
	}
	s, err := c.Compile(loc)
	if err != nil {
		panic(fmt.Sprintf("source: %s: %v", ContextFeedSchemaPath, err))
	}
	return s
}

type noSchemaLoader struct{}

func (noSchemaLoader) Load(u string) (any, error) {
	return nil, fmt.Errorf("loading %s is not allowed", u)
}

// Type implements SourcePlugin.
func (*ContextFeed) Type() string { return TypeContext }

// ConfigSchema implements SourcePlugin.
func (c *ContextFeed) ConfigSchema() *jsonschema.Schema { return c.schema }

// ConfigSchemaJSON implements SchemaDocument.
func (*ContextFeed) ConfigSchemaJSON() json.RawMessage { return json.RawMessage(contextSchema) }

// errKeyNeedsHTTPS is the German, UI-safe reason why a key is refused.
const errKeyNeedsHTTPS = "Ein Zugangsschlüssel wird nur über HTTPS gesendet. Verwende eine https://-Adresse oder entferne den Schlüssel."

// ValidateAccessKey implements AccessKeyPlugin: a key is only sent over
// HTTPS.
func (c *ContextFeed) ValidateAccessKey(cfgRaw json.RawMessage) error {
	var cfg ContextFeedConfig
	if err := decodeConfig(c, cfgRaw, &cfg); err != nil {
		return err
	}
	if !isHTTPS(cfg.URL) {
		return fmt.Errorf("%w: %s", ErrInvalidConfig, errKeyNeedsHTTPS)
	}
	return nil
}

func isHTTPS(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && strings.EqualFold(u.Scheme, "https") && u.Host != ""
}

// Fetch implements SourcePlugin without access key and background
// knowledge; the poller uses FetchRequest.
func (c *ContextFeed) Fetch(ctx context.Context, cfg json.RawMessage, cursor Cursor) ([]ItemDraft, Cursor, error) {
	res, err := c.FetchRequest(ctx, FetchRequest{Config: cfg, Cursor: cursor})
	if err != nil {
		return nil, nil, err
	}
	return res.Items, res.Cursor, nil
}

// FetchRequest implements RequestFetcher. It returns the new items oldest
// first and the complete background knowledge of the document (expired
// entries included; they are filtered where the knowledge is used). When the
// primary JSON-v1 feed fails and fallbackRssUrl is configured, it automatically
// falls back to the RSS 2.0 / Atom endpoint without ever forwarding the Bearer
// access key.
func (c *ContextFeed) FetchRequest(ctx context.Context, req FetchRequest) (FetchResult, error) {
	var cfg ContextFeedConfig
	if err := decodeConfig(c, req.Config, &cfg); err != nil {
		return FetchResult{}, err
	}
	key := strings.TrimSpace(req.AccessKey)
	if key != "" && !isHTTPS(cfg.URL) {
		return FetchResult{}, &FetchError{Message: errKeyNeedsHTTPS}
	}
	timeout := DefaultContextTimeout
	if cfg.TimeoutSeconds > 0 && cfg.TimeoutSeconds <= maxContextTimeoutSeconds {
		timeout = time.Duration(cfg.TimeoutSeconds) * time.Second
	}
	cur := parseSeenCursor(req.Cursor)
	res, primaryErr := c.fetchPrimary(ctx, cfg, cur, key, timeout)
	if primaryErr == nil {
		return res, nil
	}
	fallbackURL := strings.TrimSpace(cfg.FallbackRSSURL)
	if fallbackURL == "" || ctx.Err() != nil {
		return FetchResult{}, primaryErr
	}
	primaryErr = redactKey(primaryErr, key)
	primaryMsg := errorText(primaryErr)
	fbRes, fbErr := c.fetchFallbackRSS(ctx, cfg, fallbackURL, cur, timeout, primaryMsg)
	if fbErr != nil {
		fbErr = redactKey(fbErr, key)
		return FetchResult{}, &FetchError{
			Message: Truncate(primaryMsg+" Fallback-RSS fehlgeschlagen: "+errorText(fbErr), maxErrorRunes),
			Err:     fbErr,
		}
	}
	return fbRes, nil
}

func (c *ContextFeed) fetchPrimary(ctx context.Context, cfg ContextFeedConfig, cur seenCursor, key string, timeout time.Duration) (FetchResult, error) {
	hreq := httpRequest{URL: cfg.URL}
	// Validators are only sent to the URL they came from: after a URL
	// change (or fallback switch) the document is loaded completely.
	if cur.Initialized && cur.URL == cfg.URL {
		hreq.ETag, hreq.LastModified = cur.ETag, cur.LastModified
	}
	resp, err := c.fetch(ctx, hreq, key, timeout)
	if err != nil {
		return FetchResult{}, err
	}
	if resp.NotModified {
		// Unchanged document: no new items, the stored background knowledge
		// stays and counts as confirmed; the cursor is kept.
		return FetchResult{ContextUnchanged: true}, nil
	}
	doc, err := c.ParseDocument(resp.Body)
	if err != nil {
		return FetchResult{}, err
	}
	items, cursor, err := selectNew(doc.Items, cur, cfg.limits, resp, nil)
	if err != nil {
		return FetchResult{}, err
	}
	if cursor, err = withCursorURL(cursor, cfg.URL); err != nil {
		return FetchResult{}, err
	}
	return FetchResult{
		Items:        items,
		Cursor:       cursor,
		Context:      doc.Context,
		Deduplicated: doc.SkippedItems,
	}, nil
}

const rssFallbackAccept = "application/rss+xml, application/atom+xml, application/feed+json, application/xml;q=0.9, text/xml;q=0.8, */*;q=0.5"

// fetchFallbackRSS loads the configured fallbackRssUrl through the SSRF-guarded
// HTTP client without any Authorization header so a Bearer token can never leak
// to another origin or over plain HTTP.
func (c *ContextFeed) fetchFallbackRSS(ctx context.Context, cfg ContextFeedConfig, fallbackURL string, cur seenCursor, timeout time.Duration, primaryMsg string) (FetchResult, error) {
	if timeout <= 0 {
		timeout = DefaultContextTimeout
	}
	fctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	hreq := httpRequest{
		URL:    fallbackURL,
		Accept: rssFallbackAccept,
		Label:  "Der Fallback-RSS-Feed",
	}
	if cur.Initialized && cur.URL == fallbackURL {
		hreq.ETag, hreq.LastModified = cur.ETag, cur.LastModified
	}
	resp, err := c.opts.get(fctx, hreq)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return FetchResult{}, &FetchError{Message: "Der Fallback-RSS-Feed hat nicht rechtzeitig geantwortet."}
		}
		return FetchResult{}, err
	}
	if resp.NotModified {
		return FetchResult{
			ContextUnchanged: true,
			UsedFallback:     true,
			PrimaryError:     primaryMsg,
		}, nil
	}
	feed, err := gofeed.NewParser().ParseString(string(resp.Body))
	if err != nil {
		return FetchResult{}, &FetchError{Message: "Der Fallback-RSS-Feed ist kein gültiges RSS, Atom oder JSON Feed.", Err: err}
	}
	all, skipped := convertFeedItems(feed, fallbackURL)
	items, cursor, err := selectNew(all, cur, cfg.limits, resp, nil)
	if err != nil {
		return FetchResult{}, err
	}
	if cursor, err = withCursorURL(cursor, fallbackURL); err != nil {
		return FetchResult{}, err
	}
	return FetchResult{
		Items:        items,
		Cursor:       cursor,
		UsedFallback: true,
		PrimaryError: primaryMsg,
		Deduplicated: skipped,
	}, nil
}

// withCursorURL records the URL the validators of a cursor belong to.
func withCursorURL(raw Cursor, u string) (Cursor, error) {
	c := parseSeenCursor(raw)
	if c.ETag == "" && c.LastModified == "" {
		return raw, nil
	}
	c.URL = u
	return json.Marshal(c)
}

// FetchDocument loads a feed document from rawURL like the poller does:
// through the plugin's HTTP client (SSRF guard), with the response size
// limit and timeout (DefaultContextTimeout if timeout <= 0). A non-empty
// key is sent as Bearer token, only over HTTPS and never across a redirect
// to another origin. Errors are *FetchError with UI-safe messages that
// never contain the key.
func (c *ContextFeed) FetchDocument(ctx context.Context, rawURL, key string, timeout time.Duration) ([]byte, error) {
	resp, err := c.fetch(ctx, httpRequest{URL: rawURL}, key, timeout)
	if err != nil {
		return nil, err
	}
	return resp.Body, nil
}

// fetch performs the (conditional) GET of FetchDocument; hreq carries URL
// and validators.
func (c *ContextFeed) fetch(ctx context.Context, hreq httpRequest, key string, timeout time.Duration) (*httpResponse, error) {
	rawURL := hreq.URL
	key = strings.TrimSpace(key)
	if key != "" && !isHTTPS(rawURL) {
		return nil, &FetchError{Message: errKeyNeedsHTTPS}
	}
	if timeout <= 0 {
		timeout = DefaultContextTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	opts := c.opts
	hreq.Accept, hreq.Label = "application/json", "Der Kontext-Feed"
	if key != "" {
		hreq.Header = map[string]string{"Authorization": "Bearer " + key}
		// Never follow a redirect that would send the key elsewhere or
		// without TLS.
		client := *opts.HTTPClient
		client.CheckRedirect = keepKeyOnRedirect(opts.HTTPClient.CheckRedirect)
		opts.HTTPClient = &client
	}
	resp, err := opts.get(ctx, hreq)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return nil, &FetchError{Message: "Der Kontext-Feed hat nicht rechtzeitig geantwortet."}
		}
		return nil, redactKey(err, key)
	}
	return resp, nil
}

// ContextFeedDocument is a validated feed document as the poller uses it.
type ContextFeedDocument struct {
	// Items are the usable items, deduplicated by id, newest first.
	Items []ItemDraft
	// Context is the background knowledge, deduplicated by id, in document
	// order, expired entries included.
	Context []domain.ContextEntry
	// SkippedItems and SkippedContext count the entries of the document
	// that are ignored (repeated id, or empty after trimming spaces).
	SkippedItems, SkippedContext int
}

// ParseDocument validates body against the feed schema v1 and converts it
// exactly as a fetch does. Errors are *FetchError with German messages
// that name the position of a schema violation as JSON pointer.
func (c *ContextFeed) ParseDocument(body []byte) (*ContextFeedDocument, error) {
	doc, err := c.parse(body)
	if err != nil {
		return nil, err
	}
	out := &ContextFeedDocument{Items: make([]ItemDraft, 0, len(doc.Items)),
		Context: make([]domain.ContextEntry, 0, len(doc.Context))}
	dup := map[string]bool{}
	for _, it := range doc.Items {
		id := strings.TrimSpace(it.ID)
		title := Truncate(strings.TrimSpace(it.Title), maxTitleRunes)
		if id == "" || title == "" || dup[id] {
			out.SkippedItems++
			continue
		}
		dup[id] = true
		text := strings.TrimSpace(it.Text)
		var published *time.Time
		if t, ok := parseFeedTime(it.PublishedAt); ok {
			published = &t
		}
		raw := map[string]any{}
		if len(it.Tags) > 0 {
			raw["tags"] = it.Tags
		}
		out.Items = append(out.Items, ItemDraft{
			ExternalID:  id,
			Title:       title,
			URL:         strings.TrimSpace(it.URL),
			Summary:     Truncate(text, maxSummaryRunes),
			Content:     Truncate(text, maxContentRunes),
			PublishedAt: published,
			Raw:         rawJSON(raw),
		})
	}
	sortNewestFirst(out.Items)

	seen := map[string]bool{}
	for _, e := range doc.Context {
		id := strings.TrimSpace(e.ID)
		if id == "" || seen[id] {
			out.SkippedContext++
			continue
		}
		seen[id] = true
		entry := domain.ContextEntry{ID: id, Title: strings.TrimSpace(e.Title), Text: strings.TrimSpace(e.Text),
			URL: strings.TrimSpace(e.URL)}
		if e.ValidUntil != "" {
			t, ok := parseFeedTime(e.ValidUntil)
			if !ok {
				// Fail closed: an entry with a validUntil that cannot be
				// read counts as expired instead of valid forever.
				t = time.Unix(0, 0).UTC()
			}
			entry.ValidUntil = &t
		}
		out.Context = append(out.Context, entry)
	}
	return out, nil
}

// parseFeedTime parses an RFC 3339 date-time as the schema accepts it:
// also with lower-case "t"/"z" and with a leap second (":60", read as
// ":59"), which time.Parse refuses.
func parseFeedTime(s string) (time.Time, bool) {
	if s == "" {
		return time.Time{}, false
	}
	s = strings.ToUpper(s)
	t, err := time.Parse(time.RFC3339, s)
	if err != nil && len(s) >= 19 && s[16:19] == ":60" {
		t, err = time.Parse(time.RFC3339, s[:17]+"59"+s[19:])
	}
	if err != nil {
		return time.Time{}, false
	}
	return t.UTC(), true
}

// parse validates body against the feed schema and decodes it.
func (c *ContextFeed) parse(body []byte) (*contextFeedDoc, error) {
	v, err := jsonschema.UnmarshalJSON(bytes.NewReader(body))
	if err != nil {
		return nil, &FetchError{Message: "Der Kontext-Feed ist kein gültiges JSON.", Err: err}
	}
	if err := c.feedSchema.Validate(v); err != nil {
		return nil, &FetchError{Message: "Der Kontext-Feed entspricht nicht dem Format v1 (" + schemaViolation(err) + ").", Err: err}
	}
	var doc contextFeedDoc
	if err := json.Unmarshal(body, &doc); err != nil {
		return nil, &FetchError{Message: "Der Kontext-Feed ist kein gültiges JSON im erwarteten Format.", Err: err}
	}
	return &doc, nil
}

// schemaViolation describes the first schema violation in German: the
// position in the document and the violated rule.
func schemaViolation(err error) string {
	var ve *jsonschema.ValidationError
	if !errors.As(err, &ve) {
		return "unbekannter Fehler"
	}
	for len(ve.Causes) > 0 {
		ve = ve.Causes[0]
	}
	loc := jsonPointer(ve.InstanceLocation)
	rule := "?"
	if kp := ve.ErrorKind.KeywordPath(); len(kp) > 0 {
		rule = kp[len(kp)-1]
	}
	if req, ok := ve.ErrorKind.(*kind.Required); ok {
		return fmt.Sprintf("Stelle %s, Pflichtfeld fehlt: %s", loc, strings.Join(req.Missing, ", "))
	}
	return fmt.Sprintf("Stelle %s, Regel „%s“", loc, rule)
}

// jsonPointer formats an instance location as JSON pointer (RFC 6901).
func jsonPointer(tokens []string) string {
	if len(tokens) == 0 {
		return "/"
	}
	esc := strings.NewReplacer("~", "~0", "/", "~1")
	var b strings.Builder
	for _, t := range tokens {
		b.WriteByte('/')
		b.WriteString(esc.Replace(t))
	}
	return b.String()
}

// keepKeyOnRedirect allows redirects only to HTTPS on the same host, so the
// access key never leaves the configured origin or TLS.
func keepKeyOnRedirect(next func(*http.Request, []*http.Request) error) func(*http.Request, []*http.Request) error {
	return func(req *http.Request, via []*http.Request) error {
		if len(via) > 0 {
			first := via[0].URL
			if !strings.EqualFold(req.URL.Scheme, "https") || !strings.EqualFold(req.URL.Host, first.Host) {
				return errors.New("redirect to another origin refused because an access key is set")
			}
		}
		if next != nil {
			return next(req, via)
		}
		if len(via) >= 10 {
			return errors.New("stopped after 10 redirects")
		}
		return nil
	}
}

// redactKey removes the access key from an error, should any layer ever
// include it.
func redactKey(err error, key string) error {
	if err == nil || key == "" {
		return err
	}
	var fe *FetchError
	if errors.As(err, &fe) {
		out := &FetchError{Message: strings.ReplaceAll(fe.Message, key, "***"), Status: fe.Status}
		if fe.Err != nil {
			out.Err = errors.New(strings.ReplaceAll(fe.Err.Error(), key, "***"))
		}
		return out
	}
	if strings.Contains(err.Error(), key) {
		return errors.New(strings.ReplaceAll(err.Error(), key, "***"))
	}
	return err
}
