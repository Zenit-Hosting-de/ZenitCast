package source

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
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
	// rssSeenLimit bounds the remembered external ids in the cursor.
	rssSeenLimit = 1000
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
	if err := validateConfig(r, cfgRaw); err != nil {
		return nil, nil, err
	}
	var cfg RSSConfig
	if err := json.Unmarshal(cfgRaw, &cfg); err != nil {
		return nil, nil, fmt.Errorf("%w: %v", ErrInvalidConfig, err)
	}
	var cur RSSCursor
	if len(cursorRaw) > 0 && string(cursorRaw) != "null" {
		if err := json.Unmarshal(cursorRaw, &cur); err != nil {
			cur = RSSCursor{} // a broken cursor starts over
		}
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, cfg.URL, nil)
	if err != nil {
		return nil, nil, &FetchError{Message: "Die Feed-Adresse ist ungültig.", Err: err}
	}
	req.Header.Set("User-Agent", r.opts.UserAgent)
	req.Header.Set("Accept", "application/rss+xml, application/atom+xml, application/feed+json, application/xml;q=0.9, text/xml;q=0.8, */*;q=0.5")
	if cur.ETag != "" {
		req.Header.Set("If-None-Match", cur.ETag)
	}
	if cur.LastModified != "" {
		req.Header.Set("If-Modified-Since", cur.LastModified)
	}
	resp, err := r.opts.HTTPClient.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, nil, ctx.Err()
		}
		return nil, nil, &FetchError{Message: "Der Feed ist nicht erreichbar: " + hostOf(cfg.URL) + ".", Err: err}
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotModified {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
		return nil, cursorRaw, nil
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
		return nil, nil, &FetchError{Status: resp.StatusCode,
			Message: fmt.Sprintf("Der Feed-Abruf ist fehlgeschlagen (HTTP %d).", resp.StatusCode)}
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, r.opts.MaxBytes+1))
	if err != nil {
		return nil, nil, &FetchError{Message: "Der Feed konnte nicht vollständig gelesen werden.", Err: err}
	}
	if int64(len(body)) > r.opts.MaxBytes {
		return nil, nil, &FetchError{Message: "Der Feed ist zu groß."}
	}
	feed, err := gofeed.NewParser().ParseString(string(body))
	if err != nil {
		return nil, nil, &FetchError{Message: "Der Feed ist kein gültiges RSS, Atom oder JSON Feed.", Err: err}
	}

	all := r.convert(feed, cfg.URL)
	seen := make(map[string]bool, len(cur.Seen))
	for _, id := range cur.Seen {
		seen[id] = true
	}
	var fresh []ItemDraft
	for _, it := range all {
		if !seen[it.ExternalID] {
			fresh = append(fresh, it)
		}
	}
	// all and fresh are newest first.
	limit := cfg.MaxItems
	if limit <= 0 {
		limit = DefaultRSSMaxItems
	}
	if !cur.Initialized {
		initial := DefaultRSSInitialItems
		if cfg.InitialItems != nil {
			initial = *cfg.InitialItems
		}
		limit = min(limit, initial)
	}
	// On the first poll older items count as known; later, items beyond
	// maxItems are deferred to the next poll.
	deferred := map[string]bool{}
	if len(fresh) > limit {
		if cur.Initialized {
			for _, it := range fresh[limit:] {
				deferred[it.ExternalID] = true
			}
		}
		fresh = fresh[:limit]
	}
	// Return oldest first, so ideas are created in publication order.
	for i, j := 0, len(fresh)-1; i < j; i, j = i+1, j-1 {
		fresh[i], fresh[j] = fresh[j], fresh[i]
	}

	next := RSSCursor{Initialized: true}
	if len(deferred) == 0 {
		// Without validators the next poll gets the full feed again.
		next.ETag, next.LastModified = resp.Header.Get("ETag"), resp.Header.Get("Last-Modified")
	}
	ids := make([]string, 0, len(all)+len(cur.Seen))
	added := map[string]bool{}
	for _, it := range all {
		if !added[it.ExternalID] && !deferred[it.ExternalID] {
			added[it.ExternalID] = true
			ids = append(ids, it.ExternalID)
		}
	}
	for _, id := range cur.Seen {
		if !added[id] {
			added[id] = true
			ids = append(ids, id)
		}
	}
	if len(ids) > rssSeenLimit {
		ids = ids[:rssSeenLimit]
	}
	next.Seen = ids
	out, err := json.Marshal(next)
	if err != nil {
		return nil, nil, err
	}
	return fresh, out, nil
}

// convert maps feed items to drafts, newest first, without duplicates.
func (r *RSS) convert(feed *gofeed.Feed, feedURL string) []ItemDraft {
	items, _ := convertFeedItems(feed, feedURL)
	return items
}

// convertFeedItems converts a parsed RSS/Atom/JSON feed into ItemDrafts,
// newest first, deduplicating repeated GUIDs/links within the document and
// returning the count of skipped duplicates.
func convertFeedItems(feed *gofeed.Feed, feedURL string) ([]ItemDraft, int) {
	type entry struct {
		item ItemDraft
		pos  int
	}
	entries := make([]entry, 0, len(feed.Items))
	dup := map[string]bool{}
	skipped := 0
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
		var published *time.Time
		switch {
		case it.PublishedParsed != nil:
			t := it.PublishedParsed.UTC()
			published = &t
		case it.UpdatedParsed != nil:
			t := it.UpdatedParsed.UTC()
			published = &t
		}
		id := strings.TrimSpace(it.GUID)
		if id == "" {
			id = link
		}
		if id == "" {
			id = "fp:" + Fingerprint(title, "", content)
		}
		if dup[id] {
			skipped++
			continue
		}
		dup[id] = true
		raw := map[string]any{}
		if len(it.Categories) > 0 {
			raw["categories"] = it.Categories
		}
		if len(it.Authors) > 0 && it.Authors[0] != nil && it.Authors[0].Name != "" {
			raw["author"] = it.Authors[0].Name
		}
		if feed.Title != "" {
			raw["feedTitle"] = feed.Title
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
	// Newest first by date; undated items keep their feed position (feeds
	// list newest first by convention).
	sort.SliceStable(entries, func(a, b int) bool {
		pa, pb := entries[a].item.PublishedAt, entries[b].item.PublishedAt
		if pa != nil && pb != nil && !pa.Equal(*pb) {
			return pa.After(*pb)
		}
		return entries[a].pos < entries[b].pos
	})
	out := make([]ItemDraft, len(entries))
	for i, e := range entries {
		out[i] = e.item
	}
	return out, skipped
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
	if u.Scheme != "http" && u.Scheme != "https" {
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
