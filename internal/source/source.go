// Package source fetches new items from content sources (RSS/Atom feeds,
// manual input, changelogs and GitHub releases, status pages and offers
// lists) and stores them as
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
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/santhosh-tekuri/jsonschema/v6"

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
// manual, changelog, status, offers) and default options.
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
// its normalised title and URL; when both are empty the content is used.
// Items from different sources with the same fingerprint are duplicates.
func Fingerprint(title, url, content string) string {
	norm := func(s string) string { return strings.ToLower(strings.TrimSpace(wsRe.ReplaceAllString(s, " "))) }
	t, u := norm(title), strings.TrimRight(strings.TrimSpace(url), "/")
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
