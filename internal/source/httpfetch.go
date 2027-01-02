package source

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
)

// Version is the ZenitCast version used in the User-Agent of source
// requests. The binary sets it at startup (default "dev").
var Version = "dev"

// DefaultUserAgent returns the neutral User-Agent of source requests,
// "ZenitCast/<version>".
func DefaultUserAgent() string { return "ZenitCast/" + Version }

// Defaults shared by the HTTP based plugins.
const (
	DefaultHTTPTimeout  = 30 * time.Second
	DefaultHTTPMaxBytes = 10 << 20
	// seenLimit bounds the remembered external ids in a cursor.
	seenLimit = 1000
)

// HTTPOptions configure an HTTP based source plugin.
type HTTPOptions struct {
	// HTTPClient (default: client with DefaultHTTPTimeout that refuses
	// loopback, link-local and metadata addresses, see newSourceClient).
	HTTPClient *http.Client
	// UserAgent sent with every request (default DefaultUserAgent()).
	UserAgent string
	// MaxBytes limits the response size (default DefaultHTTPMaxBytes).
	MaxBytes int64
	// Now is the clock (default time.Now).
	Now func() time.Time
}

func (o HTTPOptions) withDefaults() HTTPOptions {
	if o.HTTPClient == nil {
		o.HTTPClient = newSourceClient(DefaultHTTPTimeout)
	}
	if o.UserAgent == "" {
		o.UserAgent = DefaultUserAgent()
	}
	if o.MaxBytes <= 0 {
		o.MaxBytes = DefaultHTTPMaxBytes
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	return o
}

// httpRequest is one conditional GET.
type httpRequest struct {
	URL          string
	Accept       string
	Header       map[string]string
	ETag         string
	LastModified string
	// Label names the resource in German error messages, e.g. "Die Statusseite".
	Label string
}

type httpResponse struct {
	Body         []byte
	NotModified  bool
	ETag         string
	LastModified string
}

// get performs a conditional GET with a body size limit. Errors are
// *FetchError with UI-safe messages, or the context error.
func (o HTTPOptions) get(ctx context.Context, r httpRequest) (*httpResponse, error) {
	parsedURL, err := url.Parse(r.URL)
	if err != nil || (parsedURL.Scheme != "http" && parsedURL.Scheme != "https") || parsedURL.Host == "" {
		return nil, &FetchError{Message: r.Label + ": Die Adresse ist ungültig.", Err: err}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, parsedURL.String(), nil)
	if err != nil {
		return nil, &FetchError{Message: r.Label + ": Die Adresse ist ungültig.", Err: err}
	}
	req.Header.Set("User-Agent", o.UserAgent)
	if r.Accept != "" {
		req.Header.Set("Accept", r.Accept)
	}
	hasAuth := false
	for k, v := range r.Header {
		req.Header.Set(k, v)
		if strings.EqualFold(k, "Authorization") && v != "" {
			hasAuth = true
		}
	}
	if r.ETag != "" {
		req.Header.Set("If-None-Match", r.ETag)
	}
	if r.LastModified != "" {
		req.Header.Set("If-Modified-Since", r.LastModified)
	}
	client := o.HTTPClient
	if hasAuth && client != nil {
		c := *client
		c.CheckRedirect = stripAuthOnCrossOriginRedirect(client.CheckRedirect)
		client = &c
	}
	resp, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, &FetchError{Message: r.Label + " ist nicht erreichbar: " + hostOf(r.URL) + ".", Err: err}
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotModified {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
		return &httpResponse{NotModified: true}, nil
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
		return nil, &FetchError{Status: resp.StatusCode,
			Message: fmt.Sprintf("%s: Abruf fehlgeschlagen (HTTP %d).", r.Label, resp.StatusCode)}
	}
	if resp.ContentLength > o.MaxBytes {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
		return nil, &FetchError{Message: r.Label + " ist zu groß."}
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, o.MaxBytes+1))
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, &FetchError{Message: r.Label + " konnte nicht vollständig gelesen werden.", Err: err}
	}
	if int64(len(body)) > o.MaxBytes {
		return nil, &FetchError{Message: r.Label + " ist zu groß."}
	}
	return &httpResponse{
		Body:         body,
		ETag:         resp.Header.Get("ETag"),
		LastModified: resp.Header.Get("Last-Modified"),
	}, nil
}

// stripAuthOnCrossOriginRedirect wraps next so that Authorization headers are
// never forwarded across origins (scheme, host, or port changes, including
// subdomain hops and HTTPS-to-HTTP downgrades).
func stripAuthOnCrossOriginRedirect(next func(*http.Request, []*http.Request) error) func(*http.Request, []*http.Request) error {
	return func(req *http.Request, via []*http.Request) error {
		if next != nil {
			if err := next(req, via); err != nil {
				return err
			}
		} else if len(via) >= 10 {
			return fmt.Errorf("stopped after 10 redirects")
		}
		if len(via) > 0 && !sameOrigin(via[0].URL, req.URL) {
			req.Header.Del("Authorization")
		}
		return nil
	}
}

func sameOrigin(a, b *url.URL) bool {
	if a == nil || b == nil {
		return false
	}
	return strings.EqualFold(a.Scheme, b.Scheme) && strings.EqualFold(a.Host, b.Host)
}

// seenCursor is the poll state shared by the changelog (GitHub), status and
// offers plugins.
type seenCursor struct {
	ETag         string `json:"etag,omitempty"`
	LastModified string `json:"lastModified,omitempty"`
	// URL is the address the validators belong to (context feeds only).
	URL string `json:"url,omitempty"`
	// Seen are the external ids of the last polls, newest first.
	Seen []string `json:"seen,omitempty"`
	// Initialized is set after the first successful fetch.
	Initialized bool `json:"initialized"`
}

func parseSeenCursor(raw Cursor) seenCursor {
	var c seenCursor
	if len(raw) > 0 && string(raw) != "null" {
		if err := json.Unmarshal(raw, &c); err != nil {
			return seenCursor{} // a broken cursor starts over
		}
	}
	return c
}

// limits are the initialItems/maxItems settings of a source config.
type limits struct {
	InitialItems *int `json:"initialItems,omitempty"`
	MaxItems     int  `json:"maxItems,omitempty"`
}

// selectNew returns the unseen items of all (newest first) oldest first,
// bounded by the limits, and the next cursor. Unseen items beyond maxItems
// stay unseen for the next poll. extraSeen are ids that are
// remembered as seen without being returned.
func selectNew(all []ItemDraft, cur seenCursor, l limits, resp *httpResponse, extraSeen []string) ([]ItemDraft, Cursor, error) {
	return selectNewWithLimit(all, cur, l, resp, extraSeen, seenLimit)
}

func selectNewWithLimit(all []ItemDraft, cur seenCursor, l limits, resp *httpResponse, extraSeen []string, maxSeen int) ([]ItemDraft, Cursor, error) {
	if maxSeen <= 0 {
		maxSeen = seenLimit
	}
	seen := make(map[string]bool, len(cur.Seen))
	for _, id := range cur.Seen {
		seen[id] = true
	}
	var fresh []ItemDraft
	inBatch := map[string]bool{}
	for _, it := range all {
		if !seen[it.ExternalID] && !inBatch[it.ExternalID] {
			inBatch[it.ExternalID] = true
			fresh = append(fresh, it)
		}
	}
	limit := l.MaxItems
	if limit <= 0 {
		limit = DefaultRSSMaxItems
	}
	if !cur.Initialized {
		initial := DefaultRSSInitialItems
		if l.InitialItems != nil {
			initial = *l.InitialItems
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
	for i, j := 0, len(fresh)-1; i < j; i, j = i+1, j-1 {
		fresh[i], fresh[j] = fresh[j], fresh[i]
	}

	next := seenCursor{Initialized: true}
	if resp != nil && len(deferred) == 0 {
		// Without validators the next poll gets the full document again.
		next.ETag, next.LastModified = resp.ETag, resp.LastModified
	}
	ids := make([]string, 0, len(all)+len(extraSeen)+len(cur.Seen))
	added := map[string]bool{}
	add := func(id string) {
		if !added[id] && !deferred[id] {
			added[id] = true
			ids = append(ids, id)
		}
	}
	for _, it := range all {
		add(it.ExternalID)
	}
	for _, id := range extraSeen {
		add(id)
	}
	for _, id := range cur.Seen {
		add(id)
	}
	if len(ids) > maxSeen {
		ids = ids[:maxSeen]
	}
	next.Seen = ids
	out, err := json.Marshal(next)
	if err != nil {
		return nil, nil, err
	}
	return fresh, out, nil
}

// decodeConfig validates cfgRaw against the plugin schema and decodes it.
func decodeConfig(p SourcePlugin, cfgRaw json.RawMessage, v any) error {
	if err := validateConfig(p, cfgRaw); err != nil {
		return err
	}
	if len(cfgRaw) == 0 || string(cfgRaw) == "null" {
		cfgRaw = json.RawMessage("{}")
	}
	if err := json.Unmarshal(cfgRaw, v); err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidConfig, err)
	}
	return nil
}

func rawJSON(m map[string]any) json.RawMessage {
	if len(m) == 0 {
		return nil
	}
	b, _ := json.Marshal(m)
	return b
}

// optionalTime decodes an optional JSON timestamp, ignoring empty, null, or
// malformed values so one bad date does not discard an entire feed response.
type optionalTime struct {
	t *time.Time
}

func (ot *optionalTime) UnmarshalJSON(data []byte) error {
	s := strings.TrimSpace(string(data))
	if s == "" || s == "null" {
		ot.t = nil
		return nil
	}
	var raw string
	if err := json.Unmarshal(data, &raw); err != nil {
		ot.t = nil
		return nil
	}
	raw = strings.TrimSpace(raw)
	if raw == "" {
		ot.t = nil
		return nil
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339} {
		if parsed, err := time.Parse(layout, raw); err == nil && !parsed.IsZero() {
			u := parsed.UTC()
			ot.t = &u
			return nil
		}
	}
	ot.t = nil
	return nil
}

func (ot optionalTime) TimePtr() *time.Time { return ot.t }

// sortNewestFirst orders items by PublishedAt descending (stable; undated
// items sort last).
func sortNewestFirst(items []ItemDraft) {
	sort.SliceStable(items, func(i, j int) bool {
		a, b := items[i].PublishedAt, items[j].PublishedAt
		switch {
		case a != nil && b != nil:
			return a.After(*b)
		case a != nil:
			return true
		default:
			return false
		}
	})
}
