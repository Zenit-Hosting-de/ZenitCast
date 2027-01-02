package source

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"html"
	"io"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

// TypeSitemap is the source type of XML sitemaps and sitemap indexes.
const TypeSitemap = "sitemap"

const sitemapSchema = `{
  "$schema": "https://json-schema.org/draft/2020-12/schema",
  "title": "XML-Sitemap",
  "description": "Liest eine XML-Sitemap (<urlset>) oder einen Sitemap-Index (<sitemapindex>), filtert optional nach Pfadpräfixen und extrahiert für neue Seiten Titel und Meta-Beschreibung.",
  "type": "object",
  "required": ["url"],
  "additionalProperties": false,
  "properties": {
    "url": {
      "type": "string",
      "title": "Sitemap-Adresse",
      "pattern": "^https?://\\S+$",
      "maxLength": 2048
    },
    "pathPrefix": {
      "type": "string",
      "title": "Pfadpräfix einschließen",
      "description": "Optional: Nur URLs übernehmen, deren Pfad mit diesem Präfix beginnt (z. B. /blog/).",
      "maxLength": 512
    },
    "excludePrefix": {
      "type": "string",
      "title": "Pfadpräfix ausschließen",
      "description": "Optional: URLs ausschließen, deren Pfad mit diesem Präfix beginnt (z. B. /legal/).",
      "maxLength": 512
    },
    "fetchMeta": {
      "type": "boolean",
      "title": "Titel & Beschreibung abrufen",
      "description": "Ruft für neu entdeckte Seiten <title> und Meta-Beschreibung ab (max. 10 Abrufe pro Lauf).",
      "default": true
    },
    "initialItems": {
      "type": "integer",
      "title": "Einträge beim ersten Abruf",
      "description": "Wie viele der neuesten Einträge beim ersten Abruf übernommen werden. Ältere Einträge gelten als bekannt.",
      "minimum": 0,
      "maximum": 50,
      "default": 3
    },
    "maxItems": {
      "type": "integer",
      "title": "Höchstens neue Einträge pro Abruf",
      "minimum": 1,
      "maximum": 50,
      "default": 20
    }
  }
}`

// Bounds and defaults of the sitemap plugin.
const (
	DefaultSitemapInitialItems = 3
	DefaultSitemapMaxItems     = 20
	MaxSitemapItemsPerFetch    = 50
	MaxSitemapChildren         = 20
	MaxSitemapMetaFetches      = 10
	MaxSitemapXMLBytes         = 5 << 20
	MaxSitemapMetaBytes        = 512 << 10
	MaxSitemapSeen             = 10000
	SitemapMetaTimeout         = 5 * time.Second
)

// SitemapConfig is the config of a sitemap source.
type SitemapConfig struct {
	URL           string `json:"url"`
	PathPrefix    string `json:"pathPrefix,omitempty"`
	ExcludePrefix string `json:"excludePrefix,omitempty"`
	FetchMeta     *bool  `json:"fetchMeta,omitempty"`
	InitialItems  *int   `json:"initialItems,omitempty"`
	MaxItems      int    `json:"maxItems,omitempty"`
}

// SitemapCursor is the poll state of a sitemap source.
type SitemapCursor struct {
	ETag         string   `json:"etag,omitempty"`
	LastModified string   `json:"lastModified,omitempty"`
	URL          string   `json:"url,omitempty"`
	Seen         []string `json:"seen,omitempty"`
	Initialized  bool     `json:"initialized"`
}

// Sitemap fetches XML sitemaps (<urlset> and bounded <sitemapindex>).
type Sitemap struct {
	opts   HTTPOptions
	schema *jsonschema.Schema
}

// NewSitemap returns the sitemap plugin.
func NewSitemap(opts HTTPOptions) *Sitemap {
	o := opts.withDefaults()
	if o.MaxBytes <= 0 || o.MaxBytes > MaxSitemapXMLBytes {
		o.MaxBytes = MaxSitemapXMLBytes
	}
	return &Sitemap{opts: o, schema: compileSchema(TypeSitemap, []byte(sitemapSchema))}
}

// Type implements SourcePlugin.
func (*Sitemap) Type() string { return TypeSitemap }

// ConfigSchema implements SourcePlugin.
func (s *Sitemap) ConfigSchema() *jsonschema.Schema { return s.schema }

// ConfigSchemaJSON implements SchemaDocument.
func (*Sitemap) ConfigSchemaJSON() json.RawMessage { return json.RawMessage(sitemapSchema) }

type sitemapEntry struct {
	loc     string
	lastMod *time.Time
	rawMod  string
}

type xmlSitemapIndex struct {
	Sitemaps []struct {
		Loc     string `xml:"loc"`
		LastMod string `xml:"lastmod"`
	} `xml:"sitemap"`
}

type xmlURLSet struct {
	URLs []struct {
		Loc     string `xml:"loc"`
		LastMod string `xml:"lastmod"`
	} `xml:"url"`
}

// Fetch implements SourcePlugin. It returns new sitemap items oldest first.
func (s *Sitemap) Fetch(ctx context.Context, cfgRaw json.RawMessage, cursorRaw Cursor) ([]ItemDraft, Cursor, error) {
	var cfg SitemapConfig
	if err := decodeConfig(s, cfgRaw, &cfg); err != nil {
		return nil, nil, err
	}
	cur := parseSitemapCursor(cursorRaw)

	hreq := httpRequest{
		URL:    cfg.URL,
		Accept: "application/xml, text/xml;q=0.9, */*;q=0.5",
		Label:  "Die Sitemap",
	}
	if cur.Initialized && cur.URL == cfg.URL {
		hreq.ETag, hreq.LastModified = cur.ETag, cur.LastModified
	}
	resp, err := s.opts.get(ctx, hreq)
	if err != nil {
		return nil, nil, err
	}
	if resp.NotModified {
		return nil, cursorRaw, nil
	}

	entries, err := s.loadEntries(ctx, cfg.URL, resp.Body)
	if err != nil {
		return nil, nil, err
	}

	filtered := filterSitemapEntries(entries, cfg.PathPrefix, cfg.ExcludePrefix)
	sortSitemapEntries(filtered)

	allDrafts := make([]ItemDraft, 0, len(filtered))
	for _, e := range filtered {
		var raw json.RawMessage
		if e.rawMod != "" {
			raw = rawJSON(map[string]any{"lastmod": e.rawMod})
		}
		allDrafts = append(allDrafts, ItemDraft{
			ExternalID:  Truncate(e.loc, 1000),
			Title:       titleFromURL(e.loc),
			URL:         e.loc,
			PublishedAt: e.lastMod,
			Raw:         raw,
		})
	}

	maxItems := cfg.MaxItems
	if maxItems <= 0 {
		maxItems = DefaultSitemapMaxItems
	}
	if maxItems > MaxSitemapItemsPerFetch {
		maxItems = MaxSitemapItemsPerFetch
	}
	initialItems := cfg.InitialItems
	if initialItems == nil {
		d := DefaultSitemapInitialItems
		initialItems = &d
	}

	seenCur := seenCursor{
		ETag:         cur.ETag,
		LastModified: cur.LastModified,
		URL:          cur.URL,
		Seen:         cur.Seen,
		Initialized:  cur.Initialized,
	}
	fresh, nextRaw, err := selectNewWithLimit(allDrafts, seenCur, limits{
		InitialItems: initialItems,
		MaxItems:     maxItems,
	}, resp, nil, MaxSitemapSeen)
	if err != nil {
		return nil, nil, err
	}

	nextCur := parseSeenCursor(nextRaw)
	outCursor, err := json.Marshal(SitemapCursor{
		ETag:         nextCur.ETag,
		LastModified: nextCur.LastModified,
		URL:          cfg.URL,
		Seen:         nextCur.Seen,
		Initialized:  nextCur.Initialized,
	})
	if err != nil {
		return nil, nil, err
	}

	fetchMeta := cfg.FetchMeta == nil || *cfg.FetchMeta
	if fetchMeta && len(fresh) > 0 {
		s.enrichMeta(ctx, fresh)
	}

	return fresh, outCursor, nil
}

func (s *Sitemap) loadEntries(ctx context.Context, baseURL string, body []byte) ([]sitemapEntry, error) {
	body, err := maybeGunzip(body, s.opts.MaxBytes)
	if err != nil {
		return nil, err
	}
	root, err := detectXMLRoot(body)
	if err != nil {
		return nil, &FetchError{Message: "Die Sitemap ist kein gültiges XML-Dokument.", Err: err}
	}
	switch root {
	case "urlset":
		return parseURLSet(baseURL, body)
	case "sitemapindex":
		children, err := parseSitemapIndex(baseURL, body)
		if err != nil {
			return nil, err
		}
		if len(children) > MaxSitemapChildren {
			children = children[:MaxSitemapChildren]
		}
		var (
			all     []sitemapEntry
			lastErr error
			okCount int
		)
		for _, childURL := range children {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			resp, gerr := s.opts.get(ctx, httpRequest{
				URL:    childURL,
				Accept: "application/xml, text/xml;q=0.9, */*;q=0.5",
				Label:  "Die Kind-Sitemap",
			})
			if gerr != nil {
				lastErr = gerr
				continue
			}
			childBody, zerr := maybeGunzip(resp.Body, s.opts.MaxBytes)
			if zerr != nil {
				lastErr = zerr
				continue
			}
			sub, perr := parseURLSet(childURL, childBody)
			if perr != nil {
				lastErr = perr
				continue
			}
			okCount++
			all = append(all, sub...)
		}
		if okCount == 0 && len(children) > 0 {
			if lastErr != nil {
				return nil, lastErr
			}
			return nil, &FetchError{Message: "Keine Kind-Sitemap konnte gelesen werden."}
		}
		return all, nil
	default:
		return nil, &FetchError{Message: "Die Sitemap enthält weder <urlset> noch <sitemapindex>."}
	}
}

func maybeGunzip(body []byte, maxBytes int64) ([]byte, error) {
	if len(body) < 2 || body[0] != 0x1f || body[1] != 0x8b {
		return body, nil
	}
	if maxBytes <= 0 {
		maxBytes = MaxSitemapXMLBytes
	}
	gz, err := gzip.NewReader(bytes.NewReader(body))
	if err != nil {
		return nil, &FetchError{Message: "Die komprimierte Sitemap konnte nicht entpackt werden.", Err: err}
	}
	defer gz.Close()
	out, err := io.ReadAll(io.LimitReader(gz, maxBytes+1))
	if err != nil {
		return nil, &FetchError{Message: "Die komprimierte Sitemap konnte nicht entpackt werden.", Err: err}
	}
	if int64(len(out)) > maxBytes {
		return nil, &FetchError{Message: "Die entpackte Sitemap ist zu groß."}
	}
	return out, nil
}

func detectXMLRoot(body []byte) (string, error) {
	dec := xml.NewDecoder(bytes.NewReader(body))
	for {
		tok, err := dec.Token()
		if err != nil {
			return "", err
		}
		if se, ok := tok.(xml.StartElement); ok {
			return strings.ToLower(se.Name.Local), nil
		}
	}
}

func parseSitemapIndex(baseURL string, body []byte) ([]string, error) {
	var idx xmlSitemapIndex
	if err := xml.Unmarshal(body, &idx); err != nil {
		return nil, &FetchError{Message: "Der Sitemap-Index konnte nicht gelesen werden.", Err: err}
	}
	type child struct {
		loc     string
		lastMod *time.Time
	}
	var list []child
	seen := make(map[string]bool, len(idx.Sitemaps))
	for _, sm := range idx.Sitemaps {
		loc := resolveLink(baseURL, strings.TrimSpace(sm.Loc))
		if loc == "" || seen[loc] {
			continue
		}
		seen[loc] = true
		lm, _ := parseSitemapLastMod(sm.LastMod)
		list = append(list, child{loc: loc, lastMod: lm})
	}
	sort.SliceStable(list, func(i, j int) bool {
		a, b := list[i].lastMod, list[j].lastMod
		switch {
		case a != nil && b != nil:
			return a.After(*b)
		case a != nil:
			return true
		default:
			return false
		}
	})
	out := make([]string, 0, len(list))
	for _, c := range list {
		out = append(out, c.loc)
	}
	return out, nil
}

func parseURLSet(baseURL string, body []byte) ([]sitemapEntry, error) {
	var us xmlURLSet
	if err := xml.Unmarshal(body, &us); err != nil {
		return nil, &FetchError{Message: "Die Sitemap konnte nicht gelesen werden.", Err: err}
	}
	entries := make([]sitemapEntry, 0, len(us.URLs))
	seen := make(map[string]bool, len(us.URLs))
	for _, u := range us.URLs {
		loc := resolveLink(baseURL, strings.TrimSpace(u.Loc))
		if loc == "" || seen[loc] {
			continue
		}
		seen[loc] = true
		lm, norm := parseSitemapLastMod(u.LastMod)
		entries = append(entries, sitemapEntry{
			loc:     loc,
			lastMod: lm,
			rawMod:  norm,
		})
	}
	return entries, nil
}

func parseSitemapLastMod(raw string) (*time.Time, string) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil, ""
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02T15:04:05-0700", "2006-01-02"} {
		if t, err := time.Parse(layout, s); err == nil && !t.IsZero() {
			u := t.UTC()
			if layout == "2006-01-02" {
				return &u, u.Format("2006-01-02")
			}
			return &u, u.Format(time.RFC3339)
		}
	}
	return nil, s
}

func filterSitemapEntries(entries []sitemapEntry, pathPrefix, excludePrefix string) []sitemapEntry {
	inc := strings.TrimSpace(pathPrefix)
	exc := strings.TrimSpace(excludePrefix)
	if inc == "" && exc == "" {
		return entries
	}
	out := make([]sitemapEntry, 0, len(entries))
	for _, e := range entries {
		u, err := url.Parse(e.loc)
		if err != nil {
			continue
		}
		p := u.Path
		if p == "" {
			p = "/"
		}
		if inc != "" && !strings.HasPrefix(p, inc) {
			continue
		}
		if exc != "" && strings.HasPrefix(p, exc) {
			continue
		}
		out = append(out, e)
	}
	return out
}

func sortSitemapEntries(entries []sitemapEntry) {
	sort.SliceStable(entries, func(i, j int) bool {
		a, b := entries[i].lastMod, entries[j].lastMod
		switch {
		case a != nil && b != nil:
			if !a.Equal(*b) {
				return a.After(*b)
			}
			return false
		case a != nil:
			return true
		default:
			return false
		}
	})
}

func parseSitemapCursor(raw Cursor) SitemapCursor {
	var c SitemapCursor
	if len(raw) > 0 && string(raw) != "null" {
		if err := json.Unmarshal(raw, &c); err != nil {
			return SitemapCursor{}
		}
	}
	return c
}

func (s *Sitemap) enrichMeta(ctx context.Context, items []ItemDraft) {
	metaOpts := HTTPOptions{
		HTTPClient: s.opts.HTTPClient,
		UserAgent:  s.opts.UserAgent,
		MaxBytes:   MaxSitemapMetaBytes,
		Now:        s.opts.Now,
	}
	fetched := 0
	// items is ordered oldest-first; iterate backwards so newest items are enriched first.
	for i := len(items) - 1; i >= 0; i-- {
		if fetched >= MaxSitemapMetaFetches || ctx.Err() != nil {
			break
		}
		if items[i].URL == "" {
			continue
		}
		fetched++
		fctx, cancel := context.WithTimeout(ctx, SitemapMetaTimeout)
		body, err := fetchMetaHTML(fctx, metaOpts, items[i].URL)
		cancel()
		if err != nil {
			if errors.Is(err, context.Canceled) {
				break
			}
			continue
		}
		title, desc := extractHTMLMeta(body)
		if title != "" {
			items[i].Title = Truncate(title, maxTitleRunes)
		}
		if desc != "" {
			items[i].Summary = Truncate(desc, maxSummaryRunes)
			items[i].Content = Truncate(desc, maxContentRunes)
		}
	}
}

func fetchMetaHTML(ctx context.Context, opts HTTPOptions, rawURL string) ([]byte, error) {
	parsedURL, err := url.Parse(rawURL)
	if err != nil || (parsedURL.Scheme != "http" && parsedURL.Scheme != "https") || parsedURL.Host == "" {
		return nil, &FetchError{Message: "Ungültige Seiten-Adresse."}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, parsedURL.String(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", opts.UserAgent)
	req.Header.Set("Accept", "text/html,application/xhtml+xml;q=0.9,*/*;q=0.1")
	resp, err := opts.HTTPClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 16<<10))
		return nil, &FetchError{Status: resp.StatusCode, Message: "Meta-Abruf fehlgeschlagen."}
	}
	if ct := strings.ToLower(resp.Header.Get("Content-Type")); ct != "" && !strings.Contains(ct, "html") && !strings.Contains(ct, "xml") {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 16<<10))
		return nil, nil
	}
	return io.ReadAll(io.LimitReader(resp.Body, opts.MaxBytes))
}

var (
	htmlHeadRe      = regexp.MustCompile(`(?is)<\s*head[^>]*>(.*?)<\s*/\s*head\s*>`)
	htmlTitleRe     = regexp.MustCompile(`(?is)<\s*title[^>]*>(.*?)<\s*/\s*title\s*>`)
	htmlMetaTagRe   = regexp.MustCompile(`(?is)<\s*meta\s+([^>]*?)/?>`)
	htmlAttrRe      = regexp.MustCompile(`(?is)([a-zA-Z_:][a-zA-Z0-9_.:-]*)\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s"'=<>` + "`" + `]+))`)
	titleSplitChars = strings.NewReplacer("-", " ", "_", " ")
)

func extractHTMLMeta(body []byte) (title, description string) {
	if len(body) == 0 {
		return "", ""
	}
	s := string(body)
	scope := s
	if m := htmlHeadRe.FindStringSubmatch(s); len(m) > 1 {
		scope = m[1]
	} else if len(scope) > 64<<10 {
		scope = scope[:64<<10]
	}
	if m := htmlTitleRe.FindStringSubmatch(scope); len(m) > 1 {
		title = cleanMetaText(m[1])
	}
	var ogTitle, ogDesc string
	for _, m := range htmlMetaTagRe.FindAllStringSubmatch(scope, 100) {
		attrs := parseMetaAttrs(m[1])
		name := strings.ToLower(attrs["name"])
		prop := strings.ToLower(attrs["property"])
		content := cleanMetaText(attrs["content"])
		if content == "" {
			continue
		}
		if name == "description" && description == "" {
			description = content
		} else if prop == "og:description" && ogDesc == "" {
			ogDesc = content
		} else if prop == "og:title" && ogTitle == "" {
			ogTitle = content
		}
	}
	if title == "" {
		title = ogTitle
	}
	if description == "" {
		description = ogDesc
	}
	return title, description
}

func parseMetaAttrs(raw string) map[string]string {
	out := map[string]string{}
	for _, m := range htmlAttrRe.FindAllStringSubmatch(raw, 16) {
		key := strings.ToLower(m[1])
		val := m[2]
		if val == "" {
			val = m[3]
		}
		if val == "" {
			val = m[4]
		}
		out[key] = val
	}
	return out
}

func cleanMetaText(s string) string {
	s = html.UnescapeString(s)
	s = strings.ReplaceAll(s, "\u00a0", " ")
	return strings.TrimSpace(wsRe.ReplaceAllString(s, " "))
}

func titleFromURL(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil {
		return rawURL
	}
	p := strings.TrimRight(u.Path, "/")
	if p == "" {
		return strings.TrimPrefix(strings.ToLower(u.Hostname()), "www.")
	}
	base := path.Base(p)
	base = strings.TrimSuffix(base, path.Ext(base))
	if unesc, err := url.PathUnescape(base); err == nil {
		base = unesc
	}
	base = strings.TrimSpace(wsRe.ReplaceAllString(titleSplitChars.Replace(base), " "))
	if base == "" {
		return rawURL
	}
	return Truncate(base, maxTitleRunes)
}
