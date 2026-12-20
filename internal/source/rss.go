package source

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/mmcdole/gofeed"
	"github.com/santhosh-tekuri/jsonschema/v6"
)

// TypeRSS is the source type of RSS and Atom feeds.
const TypeRSS = "rss"

// rssSchema is the JSON schema of an rss source config.
const rssSchema = `{
  "$schema": "https://json-schema.org/draft/2020-12/schema",
  "title": "RSS- oder Atom-Feed",
  "type": "object",
  "required": ["url"],
  "additionalProperties": false,
  "properties": {
    "url": {
      "type": "string",
      "title": "Feed-Adresse",
      "pattern": "^https?://\\S+$",
      "maxLength": 2048
    },
    "initialItems": {
      "type": "integer",
      "title": "Einträge beim ersten Abruf",
      "description": "Wie viele der neuesten Einträge beim ersten Abruf übernommen werden. Ältere Einträge gelten als bekannt.",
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
    }
  }
}`

// Defaults of the rss plugin.
const (
	DefaultRSSInitialItems = 3
	DefaultRSSMaxItems     = 20
	DefaultRSSTimeout      = 30 * time.Second
	DefaultRSSMaxBytes     = 10 << 20
	// Content limits of stored items (runes).
	maxSummaryRunes = 2000
	maxContentRunes = 20000
	maxTitleRunes   = 500
)

// RSSConfig is the config of an rss source.
type RSSConfig struct {
	URL          string `json:"url"`
	InitialItems *int   `json:"initialItems,omitempty"`
	MaxItems     int    `json:"maxItems,omitempty"`
}

// RSSCursor is the poll state of an rss source.
type RSSCursor struct {
	ETag         string `json:"etag,omitempty"`
	LastModified string `json:"lastModified,omitempty"`
	// URL is the address the validators belong to.
	URL string `json:"url,omitempty"`
	// Seen are the external ids of the last polls, newest first.
	Seen []string `json:"seen,omitempty"`
	// Initialized is set after the first successful fetch.
	Initialized bool `json:"initialized"`
}

// RSSOptions configure the rss plugin.
type RSSOptions struct {
	// HTTPClient (default: client with DefaultRSSTimeout that refuses
	// loopback, link-local and metadata addresses, see newSourceClient).
	HTTPClient *http.Client
	// UserAgent sent with every request.
	UserAgent string
	// MaxBytes limits the feed size (default DefaultRSSMaxBytes).
	MaxBytes int64
	// Now is used for items without a date (default time.Now).
	Now func() time.Time
}

// RSS fetches RSS and Atom feeds with conditional requests (ETag and
// If-Modified-Since kept in the cursor).
type RSS struct {
	opts   RSSOptions
	schema *jsonschema.Schema
}

// NewRSS returns the rss plugin.
func NewRSS(opts RSSOptions) *RSS {
	if opts.HTTPClient == nil {
		opts.HTTPClient = newSourceClient(DefaultRSSTimeout)
	}
	if opts.UserAgent == "" {
		opts.UserAgent = DefaultUserAgent()
	}
	if opts.MaxBytes <= 0 {
		opts.MaxBytes = DefaultRSSMaxBytes
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	return &RSS{opts: opts, schema: compileSchema(TypeRSS, []byte(rssSchema))}
}

// Type implements SourcePlugin.
func (*RSS) Type() string { return TypeRSS }

// ConfigSchema implements SourcePlugin.
func (r *RSS) ConfigSchema() *jsonschema.Schema { return r.schema }

// ConfigSchemaJSON implements SchemaDocument.
func (*RSS) ConfigSchemaJSON() json.RawMessage { return json.RawMessage(rssSchema) }

// FetchError is a feed error with a German, UI-safe message.
type FetchError struct {
	Message string
	Status  int
	Err     error
}

func (e *FetchError) Error() string { return e.Message }
func (e *FetchError) Unwrap() error { return e.Err }

// Fetch implements SourcePlugin. It returns the new items oldest first.
func (r *RSS) Fetch(ctx context.Context, cfgRaw json.RawMessage, cursorRaw Cursor) ([]ItemDraft, Cursor, error) {
	var cfg RSSConfig
	if err := decodeConfig(r, cfgRaw, &cfg); err != nil {
		return nil, nil, err
	}
	cur := parseSeenCursor(cursorRaw)
	hreq := httpRequest{
		URL:    cfg.URL,
		Accept: "application/rss+xml, application/atom+xml, application/feed+json, application/xml;q=0.9, text/xml;q=0.8, */*;q=0.5",
		Label:  "Der Feed",
	}
	if cur.Initialized && cur.URL == cfg.URL {
		hreq.ETag, hreq.LastModified = cur.ETag, cur.LastModified
	}
	resp, err := HTTPOptions(r.opts).get(ctx, hreq)
	if err != nil {
		return nil, nil, err
	}
	if resp.NotModified {
		return nil, cursorRaw, nil
	}
	feed, err := gofeed.NewParser().Parse(bytes.NewReader(resp.Body))
	if err != nil || feed == nil {
		return nil, nil, &FetchError{Message: "Der Feed ist kein gültiges RSS, Atom oder JSON Feed.", Err: err}
	}
	all := r.convert(feed, cfg.URL)
	fresh, cursor, err := selectNew(all, cur, limits{InitialItems: cfg.InitialItems, MaxItems: cfg.MaxItems}, resp, nil)
	if err != nil {
		return nil, nil, err
	}
	cursor, err = withCursorURL(cursor, cfg.URL)
	return fresh, cursor, err
}

// convert maps feed items to drafts, newest first, without duplicates.
func (r *RSS) convert(feed *gofeed.Feed, feedURL string) []ItemDraft {
	type entry struct {
		item ItemDraft
		pos  int
	}
	entries := make([]entry, 0, len(feed.Items))
	dup := map[string]bool{}
	for i, it := range feed.Items {
		if it == nil {
			continue
		}
		link := resolveLink(feedURL, strings.TrimSpace(it.Link))
		if link == "" && len(it.Links) > 0 {
			link = resolveLink(feedURL, strings.TrimSpace(it.Links[0]))
		}
		title := Truncate(HTMLToText(it.Title), maxTitleRunes)
		content := HTMLToText(it.Content)
		summary := HTMLToText(it.Description)
		if summary == "" {
			summary = content
		}
		if content == "" {
			content = summary
		}
		if title == "" && summary == "" && content == "" {
			continue
		}
		var published *time.Time
		switch {
		case it.PublishedParsed != nil && !it.PublishedParsed.IsZero():
			t := it.PublishedParsed.UTC()
			published = &t
		case it.UpdatedParsed != nil && !it.UpdatedParsed.IsZero():
			t := it.UpdatedParsed.UTC()
			published = &t
		}
		id := strings.TrimSpace(it.GUID)
		if id == "" {
			id = link
		}
		if id == "" {
			id = "fp:" + Fingerprint("", "", title+"\n"+content)
		}
		if dup[id] {
			continue
		}
		dup[id] = true
		raw := map[string]any{}
		if len(it.Categories) > 0 {
			cats := make([]string, 0, len(it.Categories))
			for _, c := range it.Categories {
				if c = strings.TrimSpace(c); c != "" {
					cats = append(cats, c)
				}
			}
			if len(cats) > 0 {
				raw["categories"] = cats
			}
		}
		if len(it.Authors) > 0 && it.Authors[0] != nil {
			if author := strings.TrimSpace(it.Authors[0].Name); author != "" {
				raw["author"] = author
			}
		}
		if ft := strings.TrimSpace(feed.Title); ft != "" {
			raw["feedTitle"] = Truncate(ft, maxTitleRunes)
		}
		var rawJSON json.RawMessage
		if len(raw) > 0 {
			rawJSON, _ = json.Marshal(raw)
		}
		entries = append(entries, entry{pos: i, item: ItemDraft{
			ExternalID:  Truncate(id, 1000),
			Title:       title,
			URL:         link,
			Summary:     Truncate(summary, maxSummaryRunes),
			Content:     Truncate(content, maxContentRunes),
			PublishedAt: published,
			Raw:         rawJSON,
		}})
	}
	// Newest first by date; undated items sort last in their feed position
	// (keeping a strict weak ordering for sort.SliceStable).
	sort.SliceStable(entries, func(a, b int) bool {
		pa, pb := entries[a].item.PublishedAt, entries[b].item.PublishedAt
		switch {
		case pa != nil && pb != nil:
			if !pa.Equal(*pb) {
				return pa.After(*pb)
			}
			return entries[a].pos < entries[b].pos
		case pa != nil:
			return true
		case pb != nil:
			return false
		default:
			return entries[a].pos < entries[b].pos
		}
	})
	out := make([]ItemDraft, len(entries))
	for i, e := range entries {
		out[i] = e.item
	}
	return out
}

func resolveLink(base, link string) string {
	if link == "" {
		return ""
	}
	u, err := url.Parse(link)
	if err != nil {
		return ""
	}
	if !u.IsAbs() {
		b, err := url.Parse(base)
		if err != nil {
			return ""
		}
		u = b.ResolveReference(u)
	}
	if (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		return ""
	}
	return u.String()
}

func hostOf(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return "unbekannter Host"
	}
	return u.Host
}

// IsFetchError reports whether err is a FetchError and returns it.
func IsFetchError(err error) (*FetchError, bool) {
	var fe *FetchError
	ok := errors.As(err, &fe)
	return fe, ok
}
