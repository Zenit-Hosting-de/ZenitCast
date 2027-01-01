package source

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// jsonServer serves the current body; it honours If-None-Match with the
// given etag and records the request headers.
type jsonServer struct {
	srv     *httptest.Server
	body    atomic.Value
	etag    atomic.Value
	lastReq atomic.Value
	status  atomic.Int32
}

func newJSONServer(t *testing.T, body string) *jsonServer {
	t.Helper()
	js := &jsonServer{}
	js.body.Store(body)
	js.etag.Store("")
	js.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		js.lastReq.Store(r.Clone(context.Background()))
		if st := js.status.Load(); st != 0 {
			w.WriteHeader(int(st))
			return
		}
		etag := js.etag.Load().(string)
		if etag != "" && r.Header.Get("If-None-Match") == etag {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		if etag != "" {
			w.Header().Set("ETag", etag)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(js.body.Load().(string)))
	}))
	t.Cleanup(js.srv.Close)
	return js
}

func (js *jsonServer) req() *http.Request { r, _ := js.lastReq.Load().(*http.Request); return r }

func ids(items []ItemDraft) []string {
	out := make([]string, len(items))
	for i, it := range items {
		out[i] = it.ExternalID
	}
	return out
}

func eqIDs(t *testing.T, label string, items []ItemDraft, want ...string) {
	t.Helper()
	got := ids(items)
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("%s: got %v, want %v", label, got, want)
	}
}

func TestDefaultRegistryTypes(t *testing.T) {
	r := DefaultRegistry()
	want := "changelog,context,manual,offers,rss,sitemap,status"
	if got := strings.Join(r.Types(), ","); got != want {
		t.Fatalf("types %q, want %q", got, want)
	}
	for _, typ := range r.Types() {
		doc, ok := r.ConfigSchemaJSON(typ)
		if !ok || !json.Valid(doc) {
			t.Errorf("%s: no valid schema document", typ)
		}
	}
	if DefaultUserAgent() != "ZenitCast/"+Version {
		t.Errorf("user agent %q", DefaultUserAgent())
	}
}

func TestChangelogConfigValidation(t *testing.T) {
	r := DefaultRegistry()
	for cfg, ok := range map[string]bool{
		`{"url":"https://example.org/changelog.json"}`:         true,
		`{"mode":"feed","url":"https://example.org/feed.xml"}`: true,
		`{"mode":"github","repository":"golang/go"}`:           true,
		`{"mode":"github"}`:                           false,
		`{"mode":"github","repository":"not a repo"}`: false,
		`{}`: false,
		`{"url":"https://example.org/","token":"x"}`:                  false,
		`{"mode":"svn","url":"https://example.org/"}`:                 false,
		`{"mode":"github","repository":"a/b","includePrereleases":1}`: false,
	} {
		err := r.ValidateConfig(TypeChangelog, json.RawMessage(cfg))
		if ok && err != nil {
			t.Errorf("%s: unexpected error %v", cfg, err)
		}
		if !ok && !errors.Is(err, ErrInvalidConfig) {
			t.Errorf("%s: want ErrInvalidConfig, got %v", cfg, err)
		}
	}
}

const releasesJSON = `[
  {"id": 3, "tag_name": "v1.3.0-rc1", "name": "", "body": "RC", "html_url": "https://github.com/acme/tool/releases/tag/v1.3.0-rc1",
   "draft": false, "prerelease": true, "published_at": "2026-03-01T10:00:00Z"},
  {"id": 4, "tag_name": "v1.4.0", "name": "Draft", "draft": true, "prerelease": false},
  {"id": 2, "tag_name": "v1.2.0", "name": "Version 1.2", "body": "## Neu\n- Dinge", "html_url": "https://github.com/acme/tool/releases/tag/v1.2.0",
   "draft": false, "prerelease": false, "published_at": "2026-02-01T10:00:00Z", "author": {"login": "octo"}},
  {"id": 1, "tag_name": "v1.1.0", "name": "v1.1.0", "body": "Fixes", "html_url": "https://github.com/acme/tool/releases/tag/v1.1.0",
   "draft": false, "prerelease": false, "published_at": "2026-01-01T10:00:00Z"}
]`

func TestChangelogGitHub(t *testing.T) {
	js := newJSONServer(t, releasesJSON)
	js.etag.Store(`"r1"`)
	c := NewChangelog(ChangelogOptions{GitHubAPIBase: js.srv.URL + "/", GitHubToken: "test-token"})
	ctx := context.Background()
	cfg := json.RawMessage(`{"mode":"github","repository":"acme/tool","initialItems":5}`)

	items, cur, err := c.Fetch(ctx, cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	eqIDs(t, "first", items, "github-release:1", "github-release:2")
	req := js.req()
	if req.URL.Path != "/repos/acme/tool/releases" || req.URL.Query().Get("per_page") != "100" {
		t.Errorf("request %s", req.URL)
	}
	if got := req.Header.Get("Authorization"); got != "Bearer test-token" {
		t.Errorf("authorization %q", got)
	}
	if got := req.Header.Get("User-Agent"); got != DefaultUserAgent() {
		t.Errorf("user agent %q", got)
	}
	if got := req.Header.Get("Accept"); got != "application/vnd.github+json" {
		t.Errorf("accept %q", got)
	}
	it := items[1]
	if it.Title != "tool Version 1.2" || it.URL != "https://github.com/acme/tool/releases/tag/v1.2.0" ||
		it.Content != "## Neu\n- Dinge" || it.PublishedAt == nil || !it.PublishedAt.Equal(time.Date(2026, 2, 1, 10, 0, 0, 0, time.UTC)) {
		t.Errorf("item %+v", it)
	}
	if !strings.Contains(string(it.Raw), `"author":"octo"`) || !strings.Contains(string(it.Raw), `"tag":"v1.2.0"`) {
		t.Errorf("raw %s", it.Raw)
	}

	// Not modified keeps the cursor.
	items, cur2, err := c.Fetch(ctx, cfg, cur)
	if err != nil || len(items) != 0 || string(cur2) != string(cur) {
		t.Fatalf("not modified: %v %d %s", err, len(items), cur2)
	}
	if js.req().Header.Get("If-None-Match") != `"r1"` {
		t.Errorf("no conditional request")
	}

	// A new release appears.
	js.etag.Store(`"r2"`)
	js.body.Store(strings.Replace(releasesJSON, "[", `[{"id": 5, "tag_name": "v1.5.0", "draft": false, "prerelease": false,
	  "html_url": "https://github.com/acme/tool/releases/tag/v1.5.0", "published_at": "2026-04-01T10:00:00Z"},`, 1))
	items, _, err = c.Fetch(ctx, cfg, cur)
	if err != nil {
		t.Fatal(err)
	}
	eqIDs(t, "second", items, "github-release:5")
	if items[0].Title != "tool v1.5.0" {
		t.Errorf("title from tag: %q", items[0].Title)
	}

	// Prereleases on request.
	items, _, err = c.Fetch(ctx, json.RawMessage(`{"mode":"github","repository":"acme/tool","includePrereleases":true,"initialItems":10}`), nil)
	if err != nil {
		t.Fatal(err)
	}
	eqIDs(t, "prereleases", items, "github-release:1", "github-release:2", "github-release:3", "github-release:5")
}

func TestChangelogGitHubErrors(t *testing.T) {
	js := newJSONServer(t, `{"message":"x"}`)
	c := NewChangelog(ChangelogOptions{GitHubAPIBase: js.srv.URL})
	cfg := json.RawMessage(`{"mode":"github","repository":"acme/tool"}`)
	ctx := context.Background()

	if _, _, err := c.Fetch(ctx, cfg, nil); err == nil {
		t.Fatal("object instead of array must fail")
	} else if _, ok := IsFetchError(err); !ok {
		t.Fatalf("want FetchError, got %v", err)
	}
	if js.req().Header.Get("Authorization") != "" {
		t.Error("authorization sent without token")
	}
	js.status.Store(http.StatusNotFound)
	_, _, err := c.Fetch(ctx, cfg, nil)
	if fe, ok := IsFetchError(err); !ok || fe.Status != 404 || !strings.Contains(fe.Message, "acme/tool") {
		t.Fatalf("404: %v", err)
	}
	js.status.Store(http.StatusForbidden)
	_, _, err = c.Fetch(ctx, cfg, nil)
	if fe, ok := IsFetchError(err); !ok || !strings.Contains(fe.Message, "Limit") {
		t.Fatalf("403: %v", err)
	}
}

func TestChangelogFeedMode(t *testing.T) {
	feed := `{"version":"https://jsonfeed.org/version/1.1","title":"Changelog","items":[
	  {"id":"2.0","title":"Version 2.0","content_text":"Groß","url":"https://example.org/changelog#2.0","date_published":"2026-02-01T00:00:00Z"},
	  {"id":"1.0","title":"Version 1.0","content_text":"Erste","url":"https://example.org/changelog#1.0","date_published":"2026-01-01T00:00:00Z"}]}`
	js := newJSONServer(t, feed)
	c := NewChangelog(ChangelogOptions{})
	items, _, err := c.Fetch(context.Background(), json.RawMessage(`{"url":"`+js.srv.URL+`/feed.json"}`), nil)
	if err != nil {
		t.Fatal(err)
	}
	eqIDs(t, "feed", items, "1.0", "2.0")
	if got := js.req().Header.Get("User-Agent"); got != DefaultUserAgent() {
		t.Errorf("user agent %q", got)
	}
}

const incidentsJSON = `{
  "page": {"id": "p", "name": "Acme Status", "url": "https://status.acme.test"},
  "incidents": [
    {"id": "inc3", "name": "Wartung DNS", "status": "investigating", "impact": "minor",
     "shortlink": "https://stspg.io/inc3", "created_at": "2026-03-03T10:00:00Z",
     "incident_updates": [{"body": "Wir prüfen.", "status": "investigating", "created_at": "2026-03-03T10:00:00Z"}]},
    {"id": "inc2", "name": "API <b>down</b>", "status": "identified", "impact": "critical",
     "created_at": "2026-03-02T10:00:00Z",
     "incident_updates": [
       {"body": "Ursache gefunden.", "status": "identified", "created_at": "2026-03-02T11:00:00Z"},
       {"body": "Wir prüfen.", "status": "investigating", "created_at": "2026-03-02T10:00:00Z"}]},
    {"id": "inc1", "name": "Alte Störung", "status": "resolved", "impact": "major",
     "created_at": "2026-03-01T10:00:00Z", "resolved_at": "2026-03-01T12:00:00Z",
     "incident_updates": [{"body": "Behoben.", "status": "resolved", "created_at": "2026-03-01T12:00:00Z"}]}
  ]
}`

func TestStatusIncidents(t *testing.T) {
	js := newJSONServer(t, incidentsJSON)
	s := NewStatus(HTTPOptions{})
	ctx := context.Background()
	cfg := json.RawMessage(`{"url":"` + js.srv.URL + `/","initialItems":10}`)

	items, cur, err := s.Fetch(ctx, cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	if js.req().URL.Path != "/api/v2/incidents.json" {
		t.Errorf("path %s", js.req().URL.Path)
	}
	// inc1 is already resolved: only the resolved item.
	eqIDs(t, "first", items, "incident:inc1:resolved", "incident:inc2:new", "incident:inc3:new")
	inc2 := items[1]
	if inc2.Title != "Störung: API down" || inc2.Summary != "Ursache gefunden." ||
		inc2.URL != "https://status.acme.test/incidents/inc2" ||
		!strings.Contains(inc2.Content, "investigating: Wir prüfen.") {
		t.Errorf("inc2 %+v", inc2)
	}
	if items[0].Title != "Behoben: Alte Störung" || items[2].URL != "https://stspg.io/inc3" {
		t.Errorf("items %+v", items)
	}
	if !strings.Contains(string(inc2.Raw), `"impact":"critical"`) || !strings.Contains(string(inc2.Raw), `"page":"Acme Status"`) {
		t.Errorf("raw %s", inc2.Raw)
	}

	// Nothing new on an unchanged page.
	items, cur, err = s.Fetch(ctx, cfg, cur)
	if err != nil || len(items) != 0 {
		t.Fatalf("unchanged: %v %v", err, ids(items))
	}

	// inc2 resolves; inc2 disappears later without being reported again.
	js.body.Store(strings.Replace(incidentsJSON, `"status": "identified", "impact": "critical"`,
		`"status": "resolved", "impact": "critical", "resolved_at": "2026-03-02T15:00:00Z"`, 1))
	items, cur, err = s.Fetch(ctx, cfg, cur)
	if err != nil {
		t.Fatal(err)
	}
	eqIDs(t, "resolved", items, "incident:inc2:resolved")
	if items[0].Title != "Behoben: API down" || !items[0].PublishedAt.Equal(time.Date(2026, 3, 2, 15, 0, 0, 0, time.UTC)) {
		t.Errorf("resolved item %+v", items[0])
	}
	js.body.Store(`{"incidents":[]}`)
	if items, _, err = s.Fetch(ctx, cfg, cur); err != nil || len(items) != 0 {
		t.Fatalf("empty: %v %v", err, ids(items))
	}
}

func TestStatusFilters(t *testing.T) {
	js := newJSONServer(t, incidentsJSON)
	s := NewStatus(HTTPOptions{})
	ctx := context.Background()

	items, cur, err := s.Fetch(ctx, json.RawMessage(`{"url":"`+js.srv.URL+`/api/v2/incidents.json","minImpact":"major","includeResolved":false,"initialItems":10}`), nil)
	if err != nil {
		t.Fatal(err)
	}
	eqIDs(t, "major only", items, "incident:inc2:new")
	// inc1 (resolved, not reported) must not show up as new later either.
	var c seenCursor
	_ = json.Unmarshal(cur, &c)
	if !strings.Contains(strings.Join(c.Seen, ","), "incident:inc1:new") {
		t.Errorf("seen %v", c.Seen)
	}

	if err := DefaultRegistry().ValidateConfig(TypeStatus, json.RawMessage(`{"url":"https://x.test","minImpact":"huge"}`)); !errors.Is(err, ErrInvalidConfig) {
		t.Errorf("invalid minImpact accepted: %v", err)
	}

	js.body.Store(`<html>`)
	if _, _, err := s.Fetch(ctx, json.RawMessage(`{"url":"`+js.srv.URL+`"}`), nil); err == nil {
		t.Error("html accepted")
	}
}

func TestOffers(t *testing.T) {
	now := time.Date(2027, 4, 10, 12, 0, 0, 0, time.UTC)
	clock := now
	body := `[
	  {"id": "spring", "title": "Frühling", "description": "<p>20 % Rabatt</p>", "url": "/angebote/spring",
	   "validFrom": "2027-04-01", "validUntil": "2027-04-30", "price": "4,99 €"},
	  {"id": 42, "title": "Dauerangebot", "price": 9.5},
	  {"id": "old", "title": "Winter", "validUntil": "2027-03-31"},
	  {"id": "today", "title": "Nur heute", "validUntil": "2027-04-10"},
	  {"id": "future", "title": "Sommer", "validFrom": "2027-06-01T00:00:00+02:00"},
	  {"id": "bad", "title": "Kaputt", "validUntil": "morgen"},
	  {"id": "", "title": "Ohne ID"},
	  {"id": "notitle", "title": ""},
	  {"id": "spring", "title": "Doppelt"}
	]`
	js := newJSONServer(t, body)
	js.etag.Store(`"o1"`)
	o := NewOffers(HTTPOptions{Now: func() time.Time { return clock }})
	ctx := context.Background()
	cfg := json.RawMessage(`{"url":"` + js.srv.URL + `/offers.json","initialItems":10}`)

	items, cur, err := o.Fetch(ctx, cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	if js.req().Header.Get("If-None-Match") != "" {
		t.Error("offers must not send conditional requests")
	}
	// Undated offers sort behind dated ones; result is oldest first.
	eqIDs(t, "first", items, "offer:today", "offer:42", "offer:spring")
	sp := items[2]
	if sp.Title != "Frühling" || sp.Summary != "20 % Rabatt" || sp.URL != js.srv.URL+"/angebote/spring" ||
		!strings.Contains(string(sp.Raw), `"price":"4,99 €"`) ||
		!strings.Contains(string(sp.Raw), `"validUntil":"2027-05-01T00:00:00Z"`) {
		t.Errorf("spring %+v raw %s", sp, sp.Raw)
	}
	if !strings.Contains(string(items[1].Raw), `"price":"9.5"`) {
		t.Errorf("numeric price: %s", items[1].Raw)
	}

	// Later the future offer becomes valid; known ones are not repeated.
	clock = time.Date(2027, 6, 2, 0, 0, 0, 0, time.UTC)
	items, _, err = o.Fetch(ctx, cfg, cur)
	if err != nil {
		t.Fatal(err)
	}
	eqIDs(t, "later", items, "offer:future")

	// Wrapped form and errors.
	js.body.Store(`{"offers":[{"id":"w","title":"Wrapped"}]}`)
	items, _, err = o.Fetch(ctx, cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	eqIDs(t, "wrapped", items, "offer:w")
	js.body.Store(`"nope"`)
	if _, _, err := o.Fetch(ctx, cfg, nil); err == nil {
		t.Error("invalid document accepted")
	}
}

func TestHTTPBodyLimitAndTimeout(t *testing.T) {
	js := newJSONServer(t, `[`+strings.Repeat(`{"id":"x","title":"y"},`, 100)+`{"id":"z","title":"z"}]`)
	o := NewOffers(HTTPOptions{MaxBytes: 256})
	_, _, err := o.Fetch(context.Background(), json.RawMessage(`{"url":"`+js.srv.URL+`"}`), nil)
	if fe, ok := IsFetchError(err); !ok || !strings.Contains(fe.Message, "zu groß") {
		t.Fatalf("size limit: %v", err)
	}

	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(2 * time.Second):
		}
	}))
	defer slow.Close()
	s := NewStatus(HTTPOptions{HTTPClient: &http.Client{Timeout: 50 * time.Millisecond}})
	_, _, err = s.Fetch(context.Background(), json.RawMessage(`{"url":"`+slow.URL+`"}`), nil)
	if _, ok := IsFetchError(err); !ok {
		t.Fatalf("timeout: %v", err)
	}
}

func TestSelectNewMaxItemsDefersRest(t *testing.T) {
	draft := func(ids ...string) []ItemDraft {
		out := make([]ItemDraft, len(ids))
		for i, id := range ids {
			out[i] = ItemDraft{ExternalID: id}
		}
		return out
	}
	l := limits{MaxItems: 2}
	cur := seenCursor{Initialized: true, Seen: []string{"a"}}
	resp := &httpResponse{ETag: `"e1"`, LastModified: "Mon, 05 Jan 2026 10:00:00 GMT"}
	items, raw, err := selectNew(draft("e", "d", "c", "b", "a"), cur, l, resp, nil)
	if err != nil {
		t.Fatal(err)
	}
	eqIDs(t, "first", items, "d", "e")
	next := parseSeenCursor(raw)
	if next.ETag != "" || next.LastModified != "" {
		t.Errorf("validators kept although items were deferred: %+v", next)
	}
	items, _, err = selectNew(draft("e", "d", "c", "b", "a"), next, l, resp, nil)
	if err != nil {
		t.Fatal(err)
	}
	eqIDs(t, "second", items, "b", "c")
}

func TestChangelogRejectsDotSegments(t *testing.T) {
	c := NewChangelog(ChangelogOptions{})
	for _, repo := range []string{"./tool", "../tool", "acme/.", "acme/.."} {
		cfg := json.RawMessage(`{"mode":"github","repository":"` + repo + `"}`)
		if _, _, err := c.Fetch(context.Background(), cfg, nil); !errors.Is(err, ErrInvalidConfig) {
			t.Errorf("repo %q: err = %v, want ErrInvalidConfig", repo, err)
		}
	}
}

func TestStatusAndChangelogDropValidatorsOnURLChange(t *testing.T) {
	ctx := context.Background()

	// Status plugin.
	js := newJSONServer(t, `{"page":{"name":"S"},"incidents":[]}`)
	js.etag.Store(`"s1"`)
	s := NewStatus(HTTPOptions{})
	_, cur, err := s.Fetch(ctx, json.RawMessage(`{"url":"`+js.srv.URL+`/one"}`), nil)
	if err != nil {
		t.Fatal(err)
	}
	if parsed := parseSeenCursor(cur); parsed.URL != js.srv.URL+"/one/api/v2/incidents.json" {
		t.Fatalf("status cursor URL = %q", parsed.URL)
	}
	if _, _, err := s.Fetch(ctx, json.RawMessage(`{"url":"`+js.srv.URL+`/two"}`), cur); err != nil {
		t.Fatal(err)
	}
	if got := js.req().Header.Get("If-None-Match"); got != "" {
		t.Fatalf("status sent old If-None-Match %q after URL change", got)
	}

	// Changelog GitHub mode.
	gh := newJSONServer(t, `[]`)
	gh.etag.Store(`"g1"`)
	c := NewChangelog(ChangelogOptions{GitHubAPIBase: gh.srv.URL})
	_, cur, err = c.Fetch(ctx, json.RawMessage(`{"mode":"github","repository":"acme/one"}`), nil)
	if err != nil {
		t.Fatal(err)
	}
	if parsed := parseSeenCursor(cur); !strings.Contains(parsed.URL, "/repos/acme/one/releases") {
		t.Fatalf("changelog cursor URL = %q", parsed.URL)
	}
	if _, _, err := c.Fetch(ctx, json.RawMessage(`{"mode":"github","repository":"acme/two"}`), cur); err != nil {
		t.Fatal(err)
	}
	if got := gh.req().Header.Get("If-None-Match"); got != "" {
		t.Fatalf("changelog sent old If-None-Match %q after repo change", got)
	}
}

func TestChangelogGitHubEdgeCases(t *testing.T) {
	body := `[
	  {"id": 0, "tag_name": "zero", "name": "Ignored"},
	  {"id": -5, "tag_name": "neg", "name": "Ignored"},
	  {"id": 10, "tag_name": "v2.0.0", "name": "V2", "published_at": "kaputt", "created_at": "2026-05-01T12:00:00Z", "author": {"login": "  alice  "}},
	  {"id": 10, "tag_name": "v2.0.0", "name": "Duplicate"},
	  {"id": 11, "tag_name": "", "name": "", "published_at": "", "created_at": "auch-kaputt"},
	  {"id": 12, "tag_name": "v2.1.0", "published_at": "0001-01-01T00:00:00Z", "created_at": "2026-05-02T12:00:00Z"}
	]`
	js := newJSONServer(t, body)
	c := NewChangelog(ChangelogOptions{GitHubAPIBase: js.srv.URL})
	cfg := json.RawMessage(`{"mode":"github","repository":"acme/tool","initialItems":10}`)

	items, _, err := c.Fetch(context.Background(), cfg, nil)
	if err != nil {
		t.Fatalf("Fetch failed on malformed dates/duplicates: %v", err)
	}
	eqIDs(t, "deduped", items, "github-release:11", "github-release:10", "github-release:12")
	if items[0].Title != "tool Release 11" || items[0].PublishedAt != nil {
		t.Errorf("empty name/tag release = %+v", items[0])
	}
	if items[1].PublishedAt == nil || items[1].PublishedAt.Day() != 1 || !strings.Contains(string(items[1].Raw), `"author":"alice"`) {
		t.Errorf("malformed published_at should fall back to created_at: %+v raw=%s", items[1], items[1].Raw)
	}
	if items[2].PublishedAt == nil || items[2].PublishedAt.Day() != 2 {
		t.Errorf("zero published_at should fall back to created_at: %+v", items[2])
	}

	// HTTP 401 returns a clear German auth error message.
	js.status.Store(http.StatusUnauthorized)
	_, _, err = c.Fetch(context.Background(), cfg, nil)
	fe, ok := IsFetchError(err)
	if !ok || fe.Status != http.StatusUnauthorized || !strings.Contains(fe.Message, "Zugangsschlüssel") {
		t.Fatalf("401: got %v", err)
	}
}

func TestChangelogGitHubNetguardBlocksLoopback(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		_, _ = w.Write([]byte(`[]`))
	}))
	defer srv.Close()

	saved := dialGuard
	defer func() { dialGuard = saved }()
	dialGuard = checkDialAddr

	c := NewChangelog(ChangelogOptions{GitHubAPIBase: srv.URL})
	_, _, err := c.Fetch(context.Background(), json.RawMessage(`{"mode":"github","repository":"acme/tool"}`), nil)
	if !errors.Is(err, errBlockedAddress) {
		t.Fatalf("expected netguard block, got %v", err)
	}
	if hits.Load() != 0 {
		t.Fatalf("loopback server received %d requests", hits.Load())
	}
}

func TestStatusMalformedDatesAndEmptyName(t *testing.T) {
	body := `{
	  "incidents": [
	    {"id": "inc-a", "name": "   ", "status": "investigating", "impact": "major", "created_at": "kaputt",
	     "incident_updates": [{"body": "Details folgen.", "status": "investigating", "created_at": "auch-kaputt"}]},
	    {"id": "inc-a", "name": "Doppelt", "status": "investigating", "impact": "major"}
	  ]
	}`
	js := newJSONServer(t, body)
	s := NewStatus(HTTPOptions{})
	items, _, err := s.Fetch(context.Background(), json.RawMessage(`{"url":"`+js.srv.URL+`","initialItems":10}`), nil)
	if err != nil {
		t.Fatalf("Fetch failed on malformed status dates: %v", err)
	}
	if len(items) != 1 {
		t.Fatalf("got %d items, want 1: %+v", len(items), items)
	}
	if items[0].Title != "Störung: inc-a" || items[0].PublishedAt != nil {
		t.Errorf("unexpected item: %+v", items[0])
	}
}

func TestStatusOversizedIncidentIDHashed(t *testing.T) {
	longID := strings.Repeat("x", 250)
	body := `{"incidents":[{"id":"` + longID + `","name":"   ","status":"investigating","impact":"major"}]}`
	js := newJSONServer(t, body)
	s := NewStatus(HTTPOptions{})
	cfg := json.RawMessage(`{"url":"` + js.srv.URL + `","initialItems":10}`)
	items, cur, err := s.Fetch(context.Background(), cfg, nil)
	if err != nil {
		t.Fatalf("Fetch failed: %v", err)
	}
	if len(items) != 1 {
		t.Fatalf("got %d items, want 1", len(items))
	}
	it := items[0]
	if !strings.HasPrefix(it.ExternalID, "incident:sha256:") || !strings.HasSuffix(it.ExternalID, ":new") {
		t.Fatalf("ExternalID = %q, want incident:sha256:<hex>:new", it.ExternalID)
	}
	if strings.Contains(it.ExternalID, longID) || strings.Contains(it.Title, longID) || strings.Contains(it.URL, longID) {
		t.Fatalf("raw oversized ID leaked into item: %+v", it)
	}
	if it.URL != "" {
		t.Fatalf("fallback URL must be empty for oversized ID without shortlink, got %q", it.URL)
	}
	var raw map[string]any
	if err := json.Unmarshal(it.Raw, &raw); err != nil {
		t.Fatal(err)
	}
	incID, _ := raw["incidentId"].(string)
	if !strings.HasPrefix(incID, "sha256:") || strings.Contains(incID, longID) {
		t.Fatalf("raw.incidentId = %q, want sha256:<hex>", incID)
	}
	// Deduplicates cleanly on subsequent fetch using cursor.
	items2, _, err := s.Fetch(context.Background(), cfg, cur)
	if err != nil {
		t.Fatalf("second Fetch failed: %v", err)
	}
	if len(items2) != 0 {
		t.Fatalf("expected 0 duplicate items, got %d", len(items2))
	}
}

func TestChangelogGitHubPagination(t *testing.T) {
	var hits atomic.Int32
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := hits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		page := r.URL.Query().Get("page")
		switch page {
		case "":
			w.Header().Set("ETag", `"p1"`)
			w.Header().Set("Link", fmt.Sprintf(`<%s/repos/acme/tool/releases?per_page=100&page=2>; rel="next"`, srv.URL))
			_, _ = w.Write([]byte(`[{"id":10,"tag_name":"v10","published_at":"2026-06-10T00:00:00Z"}]`))
		case "2":
			if r.Header.Get("If-None-Match") != "" {
				t.Errorf("page 2 must not send If-None-Match")
			}
			w.Header().Set("Link", fmt.Sprintf(`<%s/repos/acme/tool/releases?per_page=100&page=3>; rel="next"`, srv.URL))
			_, _ = w.Write([]byte(`[{"id":9,"tag_name":"v9","published_at":"2026-06-09T00:00:00Z"}]`))
		case "3":
			w.Header().Set("Link", fmt.Sprintf(`<%s/repos/acme/tool/releases?per_page=100&page=4>; rel="next"`, srv.URL))
			_, _ = w.Write([]byte(`[{"id":8,"tag_name":"v8","published_at":"2026-06-08T00:00:00Z"}]`))
		case "4":
			w.Header().Set("Link", fmt.Sprintf(`<%s/repos/acme/tool/releases?per_page=100&page=5>; rel="next"`, srv.URL))
			_, _ = w.Write([]byte(`[{"id":7,"tag_name":"v7","published_at":"2026-06-07T00:00:00Z"}]`))
		case "5":
			w.Header().Set("Link", fmt.Sprintf(`<%s/repos/acme/tool/releases?per_page=100&page=6>; rel="next"`, srv.URL))
			_, _ = w.Write([]byte(`[{"id":6,"tag_name":"v6","published_at":"2026-06-06T00:00:00Z"}]`))
		default:
			t.Errorf("unexpected page %q (hit %d)", page, n)
			_, _ = w.Write([]byte(`[]`))
		}
	}))
	defer srv.Close()

	c := NewChangelog(ChangelogOptions{GitHubAPIBase: srv.URL})
	cfg := json.RawMessage(`{"mode":"github","repository":"acme/tool","initialItems":10}`)
	items, _, err := c.Fetch(context.Background(), cfg, nil)
	if err != nil {
		t.Fatalf("Fetch failed: %v", err)
	}
	if hits.Load() != maxGitHubReleasePages {
		t.Fatalf("hits = %d, want capped at %d", hits.Load(), maxGitHubReleasePages)
	}
	eqIDs(t, "paginated", items, "github-release:6", "github-release:7", "github-release:8", "github-release:9", "github-release:10")
}

func TestChangelogGitHubPaginationDropsCrossOriginNext(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Link", `<https://evil.example/repos/acme/tool/releases?page=2>; rel="next"`)
		_, _ = w.Write([]byte(`[{"id":1,"tag_name":"v1","published_at":"2026-06-01T00:00:00Z"}]`))
	}))
	defer srv.Close()

	c := NewChangelog(ChangelogOptions{GitHubAPIBase: srv.URL, GitHubToken: "secret"})
	items, _, err := c.Fetch(context.Background(), json.RawMessage(`{"mode":"github","repository":"acme/tool","initialItems":10}`), nil)
	if err != nil {
		t.Fatalf("Fetch failed: %v", err)
	}
	if hits.Load() != 1 || len(items) != 1 {
		t.Fatalf("hits=%d items=%d, want 1/1", hits.Load(), len(items))
	}
}

func TestChangelogGitHubDropsValidatorsOnPrereleaseToggle(t *testing.T) {
	ctx := context.Background()
	js := newJSONServer(t, releasesJSON)
	js.etag.Store(`"r-pre-1"`)
	c := NewChangelog(ChangelogOptions{GitHubAPIBase: js.srv.URL})

	cfgStable := json.RawMessage(`{"mode":"github","repository":"acme/tool","includePrereleases":false,"initialItems":10}`)
	_, cur, err := c.Fetch(ctx, cfgStable, nil)
	if err != nil {
		t.Fatal(err)
	}
	// Same includePrereleases sends If-None-Match.
	if _, _, err := c.Fetch(ctx, cfgStable, cur); err != nil {
		t.Fatal(err)
	}
	if got := js.req().Header.Get("If-None-Match"); got != `"r-pre-1"` {
		t.Fatalf("same prerelease flag: If-None-Match = %q, want %q", got, `"r-pre-1"`)
	}
	// Toggling includePrereleases drops validators.
	cfgPre := json.RawMessage(`{"mode":"github","repository":"acme/tool","includePrereleases":true,"initialItems":10}`)
	items, _, err := c.Fetch(ctx, cfgPre, cur)
	if err != nil {
		t.Fatal(err)
	}
	if got := js.req().Header.Get("If-None-Match"); got != "" {
		t.Fatalf("toggled prerelease flag sent stale If-None-Match %q", got)
	}
	eqIDs(t, "prerelease newly visible", items, "github-release:3")
}
