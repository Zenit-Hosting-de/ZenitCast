// Package source fetches new items from content sources (RSS/Atom feeds,
// manual input, changelogs and GitHub releases, status pages, offers lists
// and context feeds) and stores them as
// source_item rows. A Poller polls every enabled source in its configured
// interval, deduplicates items and asks the pipeline to generate ideas for
// new items when the source has autoGenerateIdeas set.
package source

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"net"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/llm"
)

// Cursor is the opaque, plugin-defined poll state stored in source.cursor.
// A nil or empty cursor means "never polled".
type Cursor = json.RawMessage

// ItemDraft is one fetched item before it is stored. ExternalID must be
// stable across polls; it is the deduplication key per source.
type ItemDraft struct {
	ExternalID  string
	Title       string
	URL         string
	Summary     string
	Content     string
	PublishedAt *time.Time
	// Raw holds additional plugin data (categories, author, …).
	Raw json.RawMessage
}

// SourcePlugin is implemented once per source type.
type SourcePlugin interface {
	// Type is the source type stored in source.type ("rss", "manual", …).
	Type() string
	// ConfigSchema is the compiled JSON schema of source.config.
	ConfigSchema() *jsonschema.Schema
	// Fetch returns the items that are new since cursor and the cursor to
	// store for the next poll. On error the caller keeps the old cursor.
	Fetch(ctx context.Context, cfg json.RawMessage, cursor Cursor) ([]ItemDraft, Cursor, error)
}

// FetchRequest is the input of a RequestFetcher.
type FetchRequest struct {
	Config json.RawMessage
	Cursor Cursor
	// AccessKey is the optional, decrypted access key of the source. It must
	// never be logged or included in an error.
	AccessKey string
}

// FetchResult is the output of a RequestFetcher.
type FetchResult struct {
	Items  []ItemDraft
	Cursor Cursor
	// Context, when not nil, replaces the stored background knowledge of
	// the source (an empty, non-nil slice clears it).
	Context []domain.ContextEntry
	// ContextUnchanged reports that the document is unchanged since the
	// last poll (HTTP 304): the stored background knowledge stays and is
	// marked as confirmed now.
	ContextUnchanged bool
	// UsedFallback reports that the fetch succeeded via fallbackRssUrl after
	// the primary feed failed.
	UsedFallback bool
	// PrimaryError holds the UI-safe, redacted reason why the primary feed
	// failed when UsedFallback is true.
	PrimaryError string
	// Deduplicated counts items dropped as duplicates during parsing/selection.
	Deduplicated int
}

// RequestFetcher is implemented by plugins that need more than Fetch
// offers: an access key or background knowledge. The poller prefers it
// over Fetch.
type RequestFetcher interface {
	FetchRequest(ctx context.Context, req FetchRequest) (FetchResult, error)
}

// AccessKeyPlugin is implemented by plugins that accept an optional access
// key. ValidateAccessKey checks a (schema-valid) config for use with a key,
// e.g. that the key is only sent over HTTPS; the error text is German and
// UI-safe.
type AccessKeyPlugin interface {
	ValidateAccessKey(cfg json.RawMessage) error
}

// SchemaDocument is implemented by plugins that can return their config
// schema as a JSON document (e.g. for the UI).
type SchemaDocument interface {
	ConfigSchemaJSON() json.RawMessage
}

// Errors.
var (
	// ErrUnknownType means no plugin is registered for a source type.
	ErrUnknownType = errors.New("source: unknown source type")
	// ErrInvalidConfig wraps schema violations of a source config.
	ErrInvalidConfig = errors.New("source: invalid source config")
	// ErrPollInProgress means another instance holds the poll lock.
	ErrPollInProgress = errors.New("source: poll already in progress")
)

// Registry maps source types to plugins. Safe for concurrent use.
type Registry struct {
	mu      sync.RWMutex
	plugins map[string]SourcePlugin
}

// NewRegistry returns a registry with the given plugins. It panics on
// duplicate types (a programming error).
func NewRegistry(ps ...SourcePlugin) *Registry {
	r := &Registry{plugins: map[string]SourcePlugin{}}
	for _, p := range ps {
		if err := r.Register(p); err != nil {
			panic(err)
		}
	}
	return r
}

// RegistryOptions configure the built-in plugins.
type RegistryOptions struct {
	// HTTP is shared by every HTTP based plugin.
	HTTP HTTPOptions
	// GitHubToken (optional) is used by the changelog plugin for the
	// GitHub REST API. Operator configuration, never stored in a source.
	GitHubToken string
	// GitHubAPIBase (default DefaultGitHubAPIBase).
	GitHubAPIBase string
}

// DefaultRegistry returns a registry with the built-in plugins (rss,
// manual, changelog, status, offers, context) and default options.
func DefaultRegistry() *Registry { return NewDefaultRegistry(RegistryOptions{}) }

// NewDefaultRegistry returns a registry with the built-in plugins.
func NewDefaultRegistry(o RegistryOptions) *Registry {
	h := o.HTTP.withDefaults()
	return NewRegistry(
		NewRSS(RSSOptions(h)),
		Manual{},
		NewChangelog(ChangelogOptions{HTTPOptions: h, GitHubToken: o.GitHubToken, GitHubAPIBase: o.GitHubAPIBase}),
		NewStatus(h),
		NewOffers(h),
		NewContextFeed(h),
	)
}

// Register adds p; it fails if the type is taken.
func (r *Registry) Register(p SourcePlugin) error {
	t := p.Type()
	if t == "" {
		return errors.New("source: plugin without type")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.plugins[t]; ok {
		return fmt.Errorf("source: type %q already registered", t)
	}
	r.plugins[t] = p
	return nil
}

// Get returns the plugin of a type.
func (r *Registry) Get(typ string) (SourcePlugin, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	p, ok := r.plugins[typ]
	return p, ok
}

// Types returns the registered types, sorted.
func (r *Registry) Types() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]string, 0, len(r.plugins))
	for t := range r.plugins {
		out = append(out, t)
	}
	sort.Strings(out)
	return out
}

// ConfigSchemaJSON returns the config schema document of a type, if the
// plugin provides one.
func (r *Registry) ConfigSchemaJSON(typ string) (json.RawMessage, bool) {
	p, ok := r.Get(typ)
	if !ok {
		return nil, false
	}
	if sd, ok := p.(SchemaDocument); ok {
		return sd.ConfigSchemaJSON(), true
	}
	return nil, false
}

// ValidateConfig checks cfg against the schema of typ. Errors wrap
// ErrUnknownType or ErrInvalidConfig.
func (r *Registry) ValidateConfig(typ string, cfg json.RawMessage) error {
	p, ok := r.Get(typ)
	if !ok {
		return fmt.Errorf("%w %q", ErrUnknownType, typ)
	}
	return validateConfig(p, cfg)
}

// SupportsAccessKey reports whether sources of typ accept an access key.
func (r *Registry) SupportsAccessKey(typ string) bool {
	p, ok := r.Get(typ)
	if !ok {
		return false
	}
	_, ok = p.(AccessKeyPlugin)
	return ok
}

// ValidateAccessKey checks that cfg of typ may be used with an access key.
// Errors wrap ErrUnknownType or ErrInvalidConfig.
func (r *Registry) ValidateAccessKey(typ string, cfg json.RawMessage) error {
	p, ok := r.Get(typ)
	if !ok {
		return fmt.Errorf("%w %q", ErrUnknownType, typ)
	}
	kp, ok := p.(AccessKeyPlugin)
	if !ok {
		return fmt.Errorf("%w: %s", ErrInvalidConfig, "Dieser Quellentyp unterstützt keinen Zugangsschlüssel.")
	}
	if err := kp.ValidateAccessKey(cfg); err != nil {
		if errors.Is(err, ErrInvalidConfig) {
			return err
		}
		return fmt.Errorf("%w: %s", ErrInvalidConfig, err.Error())
	}
	return nil
}

func validateConfig(p SourcePlugin, cfg json.RawMessage) error {
	sch := p.ConfigSchema()
	if sch == nil {
		return nil
	}
	if len(cfg) == 0 || string(cfg) == "null" {
		cfg = json.RawMessage("{}")
	}
	v, err := jsonschema.UnmarshalJSON(strings.NewReader(string(cfg)))
	if err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidConfig, err)
	}
	if err := sch.Validate(v); err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidConfig, err)
	}
	return nil
}

func compileSchema(name string, doc []byte) *jsonschema.Schema {
	s, err := llm.CompileSchema(doc)
	if err != nil {
		panic(fmt.Sprintf("source: schema %s: %v", name, err))
	}
	return s
}

var wsRe = regexp.MustCompile(`\s+`)

// Fingerprint returns a content fingerprint (hex SHA-256) of an item from
// its normalised title and canonical URL (see canonicalURL); when both are
// empty the content is used. Items from different sources with the same
// fingerprint are duplicates.
func Fingerprint(title, rawURL, content string) string {
	return fingerprint(title, canonicalURL(rawURL), content)
}

// ContentHash returns a stable SHA-256 hex digest of normalized title and
// non-empty body content (HTML stripped, whitespace collapsed, lowercased).
// It returns "" when content is empty so items that only share a generic title
// with distinct URL anchors are not conflated.
func ContentHash(title, content string) string {
	norm := func(s string) string {
		return strings.ToLower(strings.TrimSpace(wsRe.ReplaceAllString(HTMLToText(s), " ")))
	}
	c := norm(content)
	if c == "" {
		return ""
	}
	t := norm(title)
	sum := sha256.Sum256([]byte("contenthash\n" + t + "\n" + c))
	return hex.EncodeToString(sum[:])
}

// legacyFingerprints are the fingerprints earlier versions stored for an
// item (the URL only trimmed, and the same with the other of http/https), so
// rows written before canonicalURL still match.
func legacyFingerprints(title, rawURL, content string) []string {
	u := strings.TrimRight(strings.TrimSpace(rawURL), "/")
	fps := []string{fingerprint(title, u, content)}
	if rest, ok := strings.CutPrefix(u, "http://"); ok {
		fps = append(fps, fingerprint(title, "https://"+rest, content))
	} else if rest, ok := strings.CutPrefix(u, "https://"); ok {
		fps = append(fps, fingerprint(title, "http://"+rest, content))
	}
	return fps
}

// trackingParam reports whether a query parameter only tracks the click
// (utm_*, mc_* of Mailchimp, fbclid, gclid) and is dropped from canonical
// URLs.
func trackingParam(key string) bool {
	k := strings.ToLower(key)
	return strings.HasPrefix(k, "utm_") || strings.HasPrefix(k, "mc_") || k == "fbclid" || k == "gclid"
}

// canonicalURL normalises an item URL for duplicate detection: scheme and
// host are lowercased, http and https count as the same (https), default
// ports, user info, text fragments (#:~:text=…), tracking parameters and a
// trailing slash are dropped, and the remaining query parameters are
// sorted. Other fragments are kept: feeds such as changelogs link their
// entries to anchors of one page (/changelog#2026-12-01), often under the
// same title. Values that are not absolute http(s) URLs are only trimmed.
func canonicalURL(raw string) string {
	raw = strings.TrimSpace(raw)
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return strings.TrimRight(raw, "/")
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https":
	default:
		return strings.TrimRight(raw, "/")
	}
	host := strings.ToLower(u.Hostname())
	if p := u.Port(); p != "" && p != "80" && p != "443" {
		host = net.JoinHostPort(host, p)
	} else if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	q := u.Query()
	for k := range q {
		if trackingParam(k) {
			delete(q, k)
		}
	}
	out := "https://" + host + strings.TrimRight(u.EscapedPath(), "/")
	if enc := q.Encode(); enc != "" {
		out += "?" + enc
	}
	frag := u.EscapedFragment()
	if i := strings.Index(frag, ":~:"); i >= 0 {
		frag = frag[:i]
	}
	if frag != "" {
		out += "#" + frag
	}
	return out
}

func fingerprint(title, u, content string) string {
	norm := func(s string) string { return strings.ToLower(strings.TrimSpace(wsRe.ReplaceAllString(s, " "))) }
	t := norm(title)
	var in string
	if t == "" && u == "" {
		in = "content\n" + norm(content)
	} else {
		in = "item\n" + t + "\n" + u
	}
	sum := sha256.Sum256([]byte(in))
	return hex.EncodeToString(sum[:])
}

var (
	blockTagRe = regexp.MustCompile(`(?i)<\s*(br|/p|/div|/li|/h[1-6]|/tr|/blockquote)\s*/?>`)
	dropRe     = regexp.MustCompile(`(?is)<\s*(script|style)[^>]*>.*?<\s*/\s*(script|style)\s*>`)
	tagRe      = regexp.MustCompile(`(?s)<[^>]*>`)
	spaceRe    = regexp.MustCompile(`[ \t\r\f\v]+`)
	nlRe       = regexp.MustCompile(`\n\s*\n+`)
)

// HTMLToText converts an HTML fragment to plain text: scripts and styles
// are dropped, block tags become line breaks, entities are decoded and
// whitespace is collapsed.
func HTMLToText(s string) string {
	if !strings.ContainsAny(s, "<&") {
		return strings.TrimSpace(spaceRe.ReplaceAllString(s, " "))
	}
	s = dropRe.ReplaceAllString(s, "")
	s = blockTagRe.ReplaceAllString(s, "\n")
	s = tagRe.ReplaceAllString(s, "")
	s = html.UnescapeString(s)
	s = strings.ReplaceAll(s, " ", " ")
	s = spaceRe.ReplaceAllString(s, " ")
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		lines[i] = strings.TrimSpace(l)
	}
	s = strings.Join(lines, "\n")
	s = nlRe.ReplaceAllString(s, "\n\n")
	return strings.TrimSpace(s)
}

// Truncate shortens s to at most n runes, appending "…" when cut.
func Truncate(s string, n int) string {
	if n <= 0 || utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return strings.TrimSpace(string(r[:n-1])) + "…"
}
