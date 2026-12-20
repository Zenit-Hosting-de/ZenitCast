package source

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

// TypeChangelog is the source type of release notes: a JSON Feed, Atom or
// RSS feed of a changelog, or the releases of a public GitHub repository.
const TypeChangelog = "changelog"

const changelogSchema = `{
  "$schema": "https://json-schema.org/draft/2020-12/schema",
  "title": "Changelog / Releases",
  "type": "object",
  "additionalProperties": false,
  "properties": {
    "mode": {
      "type": "string",
      "title": "Art",
      "enum": ["feed", "github"],
      "default": "feed",
      "description": "feed: JSON Feed, Atom oder RSS mit Release Notes. github: Releases eines GitHub-Repositorys über die offizielle REST-API."
    },
    "url": {
      "type": "string",
      "title": "Feed-Adresse",
      "pattern": "^https?://\\S+$",
      "maxLength": 2048
    },
    "repository": {
      "type": "string",
      "title": "GitHub-Repository",
      "description": "Im Format owner/repo, z. B. golang/go.",
      "pattern": "^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$",
      "maxLength": 200
    },
    "includePrereleases": {
      "type": "boolean",
      "title": "Vorabversionen übernehmen",
      "description": "Nur für GitHub: auch als Pre-Release markierte Releases übernehmen.",
      "default": false
    },
    "initialItems": {
      "type": "integer",
      "title": "Einträge beim ersten Abruf",
      "description": "Wie viele der neuesten Releases beim ersten Abruf übernommen werden. Ältere gelten als bekannt.",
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
  },
  "if": {"required": ["mode"], "properties": {"mode": {"const": "github"}}},
  "then": {"required": ["repository"]},
  "else": {"required": ["url"]}
}`

// Changelog modes.
const (
	ChangelogModeFeed   = "feed"
	ChangelogModeGitHub = "github"
)

// DefaultGitHubAPIBase is the public GitHub REST API.
const DefaultGitHubAPIBase = "https://api.github.com"

const maxGitHubReleasePages = 5

type changelogCursor struct {
	seenCursor
	IncludePrereleases *bool `json:"includePrereleases,omitempty"`
}

func parseChangelogCursor(raw Cursor) changelogCursor {
	var c changelogCursor
	if len(raw) > 0 && string(raw) != "null" {
		if err := json.Unmarshal(raw, &c); err != nil {
			return changelogCursor{}
		}
	}
	return c
}

func withChangelogCursorMeta(raw Cursor, u string, includePrereleases bool) (Cursor, error) {
	c := parseChangelogCursor(raw)
	if c.ETag == "" && c.LastModified == "" {
		return raw, nil
	}
	c.URL = u
	c.IncludePrereleases = &includePrereleases
	return json.Marshal(c)
}

func parseNextLink(header string) string {
	for _, part := range strings.Split(header, ",") {
		part = strings.TrimSpace(part)
		if !strings.HasPrefix(part, "<") {
			continue
		}
		end := strings.Index(part, ">")
		if end <= 1 {
			continue
		}
		linkURL := strings.TrimSpace(part[1:end])
		params := part[end+1:]
		for _, param := range strings.Split(params, ";") {
			k, v, ok := strings.Cut(strings.TrimSpace(param), "=")
			if !ok {
				continue
			}
			if strings.EqualFold(strings.TrimSpace(k), "rel") {
				rel := strings.Trim(strings.TrimSpace(v), `"`)
				for _, tok := range strings.Fields(rel) {
					if strings.EqualFold(tok, "next") {
						return linkURL
					}
				}
			}
		}
	}
	return ""
}

func (c *Changelog) getGitHubPage(ctx context.Context, r httpRequest) (*httpResponse, string, error) {
	parsedURL, err := url.Parse(r.URL)
	if err != nil || (parsedURL.Scheme != "http" && parsedURL.Scheme != "https") || parsedURL.Host == "" {
		return nil, "", &FetchError{Message: r.Label + ": Die Adresse ist ungültig.", Err: err}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, parsedURL.String(), nil)
	if err != nil {
		return nil, "", &FetchError{Message: r.Label + ": Die Adresse ist ungültig.", Err: err}
	}
	req.Header.Set("User-Agent", c.opts.UserAgent)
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
	client := c.opts.HTTPClient
	if hasAuth && client != nil {
		cl := *client
		cl.CheckRedirect = stripAuthOnCrossOriginRedirect(client.CheckRedirect)
		client = &cl
	}
	resp, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, "", ctx.Err()
		}
		return nil, "", &FetchError{Message: r.Label + " ist nicht erreichbar: " + hostOf(r.URL) + ".", Err: err}
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotModified {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
		return &httpResponse{NotModified: true}, "", nil
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
		return nil, "", &FetchError{Status: resp.StatusCode,
			Message: fmt.Sprintf("%s: Abruf fehlgeschlagen (HTTP %d).", r.Label, resp.StatusCode)}
	}
	if resp.ContentLength > c.opts.MaxBytes {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
		return nil, "", &FetchError{Message: r.Label + " ist zu groß."}
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, c.opts.MaxBytes+1))
	if err != nil {
		if ctx.Err() != nil {
			return nil, "", ctx.Err()
		}
		return nil, "", &FetchError{Message: r.Label + " konnte nicht vollständig gelesen werden.", Err: err}
	}
	if int64(len(body)) > c.opts.MaxBytes {
		return nil, "", &FetchError{Message: r.Label + " ist zu groß."}
	}
	return &httpResponse{
		Body:         body,
		ETag:         resp.Header.Get("ETag"),
		LastModified: resp.Header.Get("Last-Modified"),
	}, parseNextLink(resp.Header.Get("Link")), nil
}

// ChangelogConfig is the config of a changelog source.
type ChangelogConfig struct {
	Mode               string `json:"mode,omitempty"`
	URL                string `json:"url,omitempty"`
	Repository         string `json:"repository,omitempty"`
	IncludePrereleases bool   `json:"includePrereleases,omitempty"`
	limits
}

// ChangelogOptions configure the changelog plugin.
type ChangelogOptions struct {
	HTTPOptions
	// GitHubToken (optional) is sent as bearer token to the GitHub API to
	// raise the rate limit. It is operator configuration (environment or
	// secret store), never part of a source config.
	GitHubToken string
	// GitHubAPIBase (default DefaultGitHubAPIBase).
	GitHubAPIBase string
}

// Changelog fetches release notes. Feed mode uses the rss plugin; GitHub
// mode reads GET /repos/{owner}/{repo}/releases.
type Changelog struct {
	opts   ChangelogOptions
	feed   *RSS
	schema *jsonschema.Schema
}

// NewChangelog returns the changelog plugin.
func NewChangelog(opts ChangelogOptions) *Changelog {
	opts.HTTPOptions = opts.HTTPOptions.withDefaults()
	if opts.GitHubAPIBase == "" {
		opts.GitHubAPIBase = DefaultGitHubAPIBase
	}
	opts.GitHubAPIBase = strings.TrimRight(opts.GitHubAPIBase, "/")
	return &Changelog{
		opts:   opts,
		feed:   NewRSS(RSSOptions(opts.HTTPOptions)),
		schema: compileSchema(TypeChangelog, []byte(changelogSchema)),
	}
}

// Type implements SourcePlugin.
func (*Changelog) Type() string { return TypeChangelog }

// ConfigSchema implements SourcePlugin.
func (c *Changelog) ConfigSchema() *jsonschema.Schema { return c.schema }

// ConfigSchemaJSON implements SchemaDocument.
func (*Changelog) ConfigSchemaJSON() json.RawMessage { return json.RawMessage(changelogSchema) }

// Fetch implements SourcePlugin. It returns the new releases oldest first.
func (c *Changelog) Fetch(ctx context.Context, cfgRaw json.RawMessage, cursor Cursor) ([]ItemDraft, Cursor, error) {
	var cfg ChangelogConfig
	if err := decodeConfig(c, cfgRaw, &cfg); err != nil {
		return nil, nil, err
	}
	if cfg.Mode != ChangelogModeGitHub {
		feedCfg, err := json.Marshal(RSSConfig{URL: cfg.URL, InitialItems: cfg.InitialItems, MaxItems: cfg.MaxItems})
		if err != nil {
			return nil, nil, err
		}
		return c.feed.Fetch(ctx, feedCfg, cursor)
	}
	return c.fetchGitHub(ctx, cfg, cursor)
}

type githubRelease struct {
	ID          int64        `json:"id"`
	TagName     string       `json:"tag_name"`
	Name        string       `json:"name"`
	Body        string       `json:"body"`
	HTMLURL     string       `json:"html_url"`
	Draft       bool         `json:"draft"`
	Prerelease  bool         `json:"prerelease"`
	CreatedAt   optionalTime `json:"created_at"`
	PublishedAt optionalTime `json:"published_at"`
	Author      *struct {
		Login string `json:"login"`
	} `json:"author"`
}

func (c *Changelog) fetchGitHub(ctx context.Context, cfg ChangelogConfig, cursorRaw Cursor) ([]ItemDraft, Cursor, error) {
	cur := parseChangelogCursor(cursorRaw)
	owner, repo, _ := strings.Cut(cfg.Repository, "/")
	if owner == "." || owner == ".." || repo == "." || repo == ".." {
		return nil, nil, fmt.Errorf("%w: ungültiges GitHub-Repository %q", ErrInvalidConfig, cfg.Repository)
	}
	u := fmt.Sprintf("%s/repos/%s/%s/releases?per_page=100", c.opts.GitHubAPIBase,
		url.PathEscape(owner), url.PathEscape(repo))
	baseURL, err := url.Parse(c.opts.GitHubAPIBase)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: ungültige GitHub-API-Basisadresse", ErrInvalidConfig)
	}
	hdr := map[string]string{"X-GitHub-Api-Version": "2022-11-28"}
	if c.opts.GitHubToken != "" {
		hdr["Authorization"] = "Bearer " + c.opts.GitHubToken
	}
	hreq := httpRequest{URL: u, Accept: "application/vnd.github+json", Header: hdr, Label: "Die GitHub-API"}
	if cur.Initialized && cur.URL == u && cur.IncludePrereleases != nil && *cur.IncludePrereleases == cfg.IncludePrereleases {
		hreq.ETag, hreq.LastModified = cur.ETag, cur.LastModified
	}
	var releases []githubRelease
	var firstResp *httpResponse
	nextURL := u
	for page := 0; page < maxGitHubReleasePages && nextURL != ""; page++ {
		if page > 0 {
			parsedNext, err := url.Parse(nextURL)
			if err != nil || !sameOrigin(baseURL, parsedNext) {
				break
			}
			hreq.URL = parsedNext.String()
			hreq.ETag, hreq.LastModified = "", ""
		}
		resp, linkNext, err := c.getGitHubPage(ctx, hreq)
		if err != nil {
			if fe, ok := IsFetchError(err); ok {
				switch fe.Status {
				case http.StatusUnauthorized:
					fe.Message = "Die GitHub-Anfrage wurde abgelehnt; bitte den Zugangsschlüssel prüfen."
				case http.StatusNotFound:
					fe.Message = "Das GitHub-Repository " + cfg.Repository + " wurde nicht gefunden oder ist nicht öffentlich."
				case http.StatusForbidden, http.StatusTooManyRequests:
					fe.Message = "Das GitHub-API-Limit ist erreicht; der Abruf wird später wiederholt."
				}
			}
			return nil, nil, err
		}
		if page == 0 {
			if resp.NotModified {
				return nil, cursorRaw, nil
			}
			firstResp = resp
		}
		var pageReleases []githubRelease
		if err := json.Unmarshal(resp.Body, &pageReleases); err != nil {
			return nil, nil, &FetchError{Message: "Die GitHub-API hat keine gültige Release-Liste geliefert.", Err: err}
		}
		releases = append(releases, pageReleases...)
		if len(pageReleases) == 0 {
			break
		}
		nextURL = linkNext
	}
	resp := firstResp
	all := make([]ItemDraft, 0, len(releases))
	dup := map[string]bool{}
	for _, r := range releases {
		if r.ID <= 0 || r.Draft || (r.Prerelease && !cfg.IncludePrereleases) {
			continue
		}
		extID := fmt.Sprintf("github-release:%d", r.ID)
		if dup[extID] {
			continue
		}
		dup[extID] = true
		tag := strings.TrimSpace(r.TagName)
		name := strings.TrimSpace(r.Name)
		if name == "" {
			name = tag
		}
		if name == "" {
			name = fmt.Sprintf("Release %d", r.ID)
		}
		title := Truncate(strings.TrimSpace(repo+" "+name), maxTitleRunes)
		body := strings.TrimSpace(r.Body)
		var published *time.Time
		switch {
		case r.PublishedAt.TimePtr() != nil:
			t := r.PublishedAt.TimePtr().UTC()
			published = &t
		case r.CreatedAt.TimePtr() != nil:
			t := r.CreatedAt.TimePtr().UTC()
			published = &t
		}
		raw := map[string]any{"repository": cfg.Repository, "tag": tag}
		if r.Prerelease {
			raw["prerelease"] = true
		}
		if r.Author != nil {
			if login := strings.TrimSpace(r.Author.Login); login != "" {
				raw["author"] = login
			}
		}
		all = append(all, ItemDraft{
			ExternalID:  extID,
			Title:       title,
			URL:         resolveLink("https://github.com/", strings.TrimSpace(r.HTMLURL)),
			Summary:     Truncate(body, maxSummaryRunes),
			Content:     Truncate(body, maxContentRunes),
			PublishedAt: published,
			Raw:         rawJSON(raw),
		})
	}
	sortNewestFirst(all)
	items, cursor, err := selectNew(all, cur.seenCursor, cfg.limits, resp, nil)
	if err != nil {
		return nil, nil, err
	}
	cursor, err = withChangelogCursorMeta(cursor, u, cfg.IncludePrereleases)
	return items, cursor, err
}
