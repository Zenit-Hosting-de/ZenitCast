package source

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestSitemapConfigValidation(t *testing.T) {
	reg := DefaultRegistry()
	for cfg, wantOK := range map[string]bool{
		`{"url":"https://example.org/sitemap.xml"}`:                                                       true,
		`{"url":"https://example.org/sitemap.xml","pathPrefix":"/blog/","excludePrefix":"/blog/drafts/"}`: true,
		`{"url":"https://example.org/sitemap.xml","initialItems":5,"maxItems":50,"fetchMeta":false}`:      true,
		`{"url":"https://example.org/sitemap.xml","maxItems":51}`:                                         false,
		`{"url":"ftp://example.org/sitemap.xml"}`:                                                         false,
		`{"url":"https://example.org/sitemap.xml","unknownField":true}`:                                   false,
		`{}`: false,
	} {
		err := reg.ValidateConfig(TypeSitemap, json.RawMessage(cfg))
		if wantOK && err != nil {
			t.Errorf("cfg %s: unexpected error: %v", cfg, err)
		}
		if !wantOK && err == nil {
			t.Errorf("cfg %s: expected validation error", cfg)
		}
	}
}

func TestSitemapURLSetFilterMetaAndConditional(t *testing.T) {
	var sitemapReqs atomic.Int32
	var metaReqs atomic.Int32
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/sitemap.xml":
			sitemapReqs.Add(1)
			etag := `"sm-v1"`
			if r.Header.Get("If-None-Match") == etag {
				w.WriteHeader(http.StatusNotModified)
				return
			}
			w.Header().Set("ETag", etag)
			w.Header().Set("Last-Modified", "Mon, 05 Jan 2026 10:00:00 GMT")
			w.Header().Set("Content-Type", "application/xml")
			fmt.Fprintf(w, `<?xml version="1.0" encoding="UTF-8"?>
<urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9">
  <url><loc>%s/blog/new-post</loc><lastmod>2026-01-05T10:00:00Z</lastmod></url>
  <url><loc>%s/blog/older-post</loc><lastmod>2026-01-02</lastmod></url>
  <url><loc>%s/blog/internal/secret</loc><lastmod>2026-01-06</lastmod></url>
  <url><loc>%s/pricing</loc><lastmod>2026-01-06</lastmod></url>
</urlset>`, srv.URL, srv.URL, srv.URL, srv.URL)
		case "/blog/new-post":
			metaReqs.Add(1)
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte(`<!doctype html><html><head>
				<title>Neuer Blog-Beitrag &amp; Tipps</title>
				<meta content="Kurze Beschreibung f&uuml;r ZenitCast." name="description">
			</head><body>ignored</body></html>`))
		case "/blog/older-post":
			metaReqs.Add(1)
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte(`<!doctype html><html><head>
				<meta property="og:title" content="OG Titel">
				<meta property="og:description" content="OG Beschreibung">
			</head><body>ignored</body></html>`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	plugin := NewSitemap(HTTPOptions{HTTPClient: srv.Client()})
	cfg := json.RawMessage(fmt.Sprintf(`{"url":"%s/sitemap.xml","pathPrefix":"/blog/","excludePrefix":"/blog/internal/","initialItems":10,"maxItems":10}`, srv.URL))

	items, cur, err := plugin.Fetch(context.Background(), cfg, nil)
	if err != nil {
		t.Fatalf("first fetch failed: %v", err)
	}
	if len(items) != 2 {
		t.Fatalf("expected 2 filtered items, got %d: %+v", len(items), items)
	}
	// Oldest first.
	if items[0].URL != srv.URL+"/blog/older-post" || items[0].Title != "OG Titel" || items[0].Summary != "OG Beschreibung" {
		t.Fatalf("unexpected older item: %+v", items[0])
	}
	if items[1].URL != srv.URL+"/blog/new-post" || items[1].Title != "Neuer Blog-Beitrag & Tipps" || items[1].Summary != "Kurze Beschreibung für ZenitCast." {
		t.Fatalf("unexpected newer item: %+v", items[1])
	}
	if items[1].PublishedAt == nil || items[1].PublishedAt.Format(time.RFC3339) != "2026-01-05T10:00:00Z" {
		t.Fatalf("unexpected publishedAt: %+v", items[1].PublishedAt)
	}
	if items[1].ExternalID != items[1].URL {
		t.Fatalf("expected stable ExternalID == URL, got %q (want %q)", items[1].ExternalID, items[1].URL)
	}
	var rawMeta map[string]any
	if err := json.Unmarshal(items[1].Raw, &rawMeta); err != nil {
		t.Fatalf("unmarshal item raw: %v", err)
	}
	if rawMeta["lastmod"] != "2026-01-05T10:00:00Z" {
		t.Fatalf("expected lastmod in Raw, got %+v", rawMeta)
	}

	// Second poll with same ETag returns 304 and zero new items/meta fetches.
	items2, cur2, err := plugin.Fetch(context.Background(), cfg, cur)
	if err != nil {
		t.Fatalf("second fetch failed: %v", err)
	}
	if len(items2) != 0 {
		t.Fatalf("expected 0 items on 304, got %d", len(items2))
	}
	if string(cur2) != string(cur) {
		t.Fatalf("expected cursor preserved on 304")
	}
	if got := metaReqs.Load(); got != 2 {
		t.Fatalf("expected 2 meta fetches total, got %d", got)
	}
}

func TestSitemapIndexChildLimitAndMetaCap(t *testing.T) {
	var childFetches atomic.Int32
	var metaFetches atomic.Int32
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/sitemap-index.xml":
			w.Header().Set("Content-Type", "application/xml")
			var b strings.Builder
			b.WriteString(`<?xml version="1.0"?><sitemapindex>`)
			for i := 1; i <= 25; i++ {
				fmt.Fprintf(&b, `<sitemap><loc>%s/child-%d.xml</loc><lastmod>2026-02-%02d</lastmod></sitemap>`, srv.URL, i, i)
			}
			b.WriteString(`</sitemapindex>`)
			_, _ = w.Write([]byte(b.String()))
		case strings.HasPrefix(r.URL.Path, "/child-"):
			childFetches.Add(1)
			w.Header().Set("Content-Type", "application/xml")
			var b strings.Builder
			b.WriteString(`<?xml version="1.0"?><urlset>`)
			for j := 1; j <= 4; j++ {
				fmt.Fprintf(&b, `<url><loc>%s/page%s-%d</loc><lastmod>2026-02-10</lastmod></url>`, srv.URL, r.URL.Path, j)
			}
			b.WriteString(`</urlset>`)
			_, _ = w.Write([]byte(b.String()))
		case strings.HasPrefix(r.URL.Path, "/page/"):
			metaFetches.Add(1)
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprintf(w, `<html><head><title>Page %s</title></head></html>`, r.URL.Path)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	plugin := NewSitemap(HTTPOptions{HTTPClient: srv.Client()})
	cfg := json.RawMessage(fmt.Sprintf(`{"url":"%s/sitemap-index.xml","initialItems":20,"maxItems":20}`, srv.URL))

	items, _, err := plugin.Fetch(context.Background(), cfg, nil)
	if err != nil {
		t.Fatalf("index fetch failed: %v", err)
	}
	if got := childFetches.Load(); got != MaxSitemapChildren {
		t.Fatalf("child fetches = %d, want max %d", got, MaxSitemapChildren)
	}
	if len(items) != 20 {
		t.Fatalf("items = %d, want 20 (capped from %d children * 4 URLs)", len(items), MaxSitemapChildren)
	}
	if got := metaFetches.Load(); got != MaxSitemapMetaFetches {
		t.Fatalf("meta fetches = %d, want capped at %d", got, MaxSitemapMetaFetches)
	}
}

func TestSitemapLastModChangeKeepsStableExternalID(t *testing.T) {
	var mod atomic.Value
	mod.Store("2026-01-01")
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/xml")
		fmt.Fprintf(w, `<?xml version="1.0"?><urlset><url><loc>%s/post-a</loc><lastmod>%s</lastmod></url></urlset>`, srv.URL, mod.Load().(string))
	}))
	defer srv.Close()

	plugin := NewSitemap(HTTPOptions{HTTPClient: srv.Client()})
	cfg := json.RawMessage(fmt.Sprintf(`{"url":"%s/sitemap.xml","fetchMeta":false,"initialItems":5}`, srv.URL))

	items1, cur1, err := plugin.Fetch(context.Background(), cfg, nil)
	if err != nil || len(items1) != 1 {
		t.Fatalf("poll 1: items=%d err=%v", len(items1), err)
	}
	wantID := srv.URL + "/post-a"
	if items1[0].ExternalID != wantID {
		t.Fatalf("poll 1: ExternalID = %q, want %q", items1[0].ExternalID, wantID)
	}
	var rawMeta map[string]any
	if err := json.Unmarshal(items1[0].Raw, &rawMeta); err != nil {
		t.Fatalf("poll 1: unmarshal Raw: %v", err)
	}
	if rawMeta["lastmod"] != "2026-01-01" {
		t.Fatalf("poll 1: Raw lastmod = %v, want 2026-01-01", rawMeta["lastmod"])
	}
	var parsedCur SitemapCursor
	if err := json.Unmarshal(cur1, &parsedCur); err != nil {
		t.Fatalf("poll 1: unmarshal cursor: %v", err)
	}
	if strings.Contains(string(cur1), "lastMods") {
		t.Fatalf("cursor must not carry lastMods field: %s", string(cur1))
	}
	// Unchanged lastmod -> no new item.
	items2, cur2, err := plugin.Fetch(context.Background(), cfg, cur1)
	if err != nil || len(items2) != 0 {
		t.Fatalf("poll 2: items=%d err=%v", len(items2), err)
	}
	// Updated lastmod -> stable ExternalID means 0 new items.
	mod.Store("2026-01-10")
	items3, _, err := plugin.Fetch(context.Background(), cfg, cur2)
	if err != nil || len(items3) != 0 {
		t.Fatalf("poll 3: expected 0 items after lastmod bump, got items=%d err=%v", len(items3), err)
	}
}

func TestSitemapEnrichMetaNewestFirst(t *testing.T) {
	var (
		mu      sync.Mutex
		fetched []string
	)
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/sitemap.xml":
			w.Header().Set("Content-Type", "application/xml")
			var b strings.Builder
			b.WriteString(`<?xml version="1.0"?><urlset>`)
			for i := 1; i <= 15; i++ {
				fmt.Fprintf(&b, `<url><loc>%s/post-%02d</loc><lastmod>2026-03-%02d</lastmod></url>`, srv.URL, i, i)
			}
			b.WriteString(`</urlset>`)
			_, _ = w.Write([]byte(b.String()))
		case strings.HasPrefix(r.URL.Path, "/post-"):
			mu.Lock()
			fetched = append(fetched, r.URL.Path)
			mu.Unlock()
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprintf(w, `<html><head><title>Meta %s</title></head></html>`, strings.TrimPrefix(r.URL.Path, "/"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	plugin := NewSitemap(HTTPOptions{HTTPClient: srv.Client()})
	cfg := json.RawMessage(fmt.Sprintf(`{"url":"%s/sitemap.xml","initialItems":15,"maxItems":15}`, srv.URL))

	items, _, err := plugin.Fetch(context.Background(), cfg, nil)
	if err != nil {
		t.Fatalf("fetch failed: %v", err)
	}
	if len(items) != 15 {
		t.Fatalf("items = %d, want 15", len(items))
	}
	mu.Lock()
	gotCount := len(fetched)
	mu.Unlock()
	if gotCount != MaxSitemapMetaFetches {
		t.Fatalf("meta fetches = %d, want %d", gotCount, MaxSitemapMetaFetches)
	}
	// items is oldest-first: indices 0..4 are oldest (not enriched), 5..14 are newest (enriched).
	for i := 0; i < 5; i++ {
		want := fmt.Sprintf("post %02d", i+1)
		if items[i].Title != want {
			t.Errorf("oldest item %d: title = %q, want URL-derived %q", i, items[i].Title, want)
		}
	}
	for i := 5; i < 15; i++ {
		want := fmt.Sprintf("Meta post-%02d", i+1)
		if items[i].Title != want {
			t.Errorf("newest item %d: title = %q, want enriched %q", i, items[i].Title, want)
		}
	}
}

func TestSitemapSeenRetentionOver1000(t *testing.T) {
	const total = 1200
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/xml")
		var b strings.Builder
		b.WriteString(`<?xml version="1.0"?><urlset>`)
		for i := 1; i <= total; i++ {
			fmt.Fprintf(&b, `<url><loc>%s/item-%04d</loc><lastmod>2026-01-01T00:00:00Z</lastmod></url>`, srv.URL, i)
		}
		b.WriteString(`</urlset>`)
		_, _ = w.Write([]byte(b.String()))
	}))
	defer srv.Close()

	plugin := NewSitemap(HTTPOptions{HTTPClient: srv.Client()})
	cfg := json.RawMessage(fmt.Sprintf(`{"url":"%s/sitemap.xml","fetchMeta":false,"initialItems":50,"maxItems":50}`, srv.URL))

	items1, cur1, err := plugin.Fetch(context.Background(), cfg, nil)
	if err != nil {
		t.Fatalf("poll 1 failed: %v", err)
	}
	if len(items1) != 50 {
		t.Fatalf("poll 1: items = %d, want 50", len(items1))
	}
	var parsed SitemapCursor
	if err := json.Unmarshal(cur1, &parsed); err != nil {
		t.Fatalf("unmarshal cursor: %v", err)
	}
	if len(parsed.Seen) != total {
		t.Fatalf("cursor Seen len = %d, want %d (> %d)", len(parsed.Seen), total, seenLimit)
	}

	// Second poll without 304 must see all 1200 entries as already known.
	items2, _, err := plugin.Fetch(context.Background(), cfg, cur1)
	if err != nil {
		t.Fatalf("poll 2 failed: %v", err)
	}
	if len(items2) != 0 {
		t.Fatalf("poll 2: expected 0 new items, got %d", len(items2))
	}
}

func gzipBytes(t *testing.T, data []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	if _, err := gw.Write(data); err != nil {
		t.Fatalf("gzip write: %v", err)
	}
	if err := gw.Close(); err != nil {
		t.Fatalf("gzip close: %v", err)
	}
	return buf.Bytes()
}

func TestSitemapGzipRootAndChild(t *testing.T) {
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/sitemap-index.xml.gz":
			raw := fmt.Sprintf(`<?xml version="1.0"?><sitemapindex><sitemap><loc>%s/child-1.xml.gz</loc></sitemap></sitemapindex>`, srv.URL)
			w.Header().Set("Content-Type", "application/gzip")
			_, _ = w.Write(gzipBytes(t, []byte(raw)))
		case "/child-1.xml.gz":
			raw := fmt.Sprintf(`<?xml version="1.0"?><urlset><url><loc>%s/gz-post-1</loc><lastmod>2026-04-01</lastmod></url><url><loc>%s/gz-post-2</loc><lastmod>2026-04-02</lastmod></url></urlset>`, srv.URL, srv.URL)
			w.Header().Set("Content-Type", "application/octet-stream")
			_, _ = w.Write(gzipBytes(t, []byte(raw)))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	plugin := NewSitemap(HTTPOptions{HTTPClient: srv.Client()})
	cfg := json.RawMessage(fmt.Sprintf(`{"url":"%s/sitemap-index.xml.gz","fetchMeta":false,"initialItems":10,"maxItems":10}`, srv.URL))

	items, _, err := plugin.Fetch(context.Background(), cfg, nil)
	if err != nil {
		t.Fatalf("gzip index fetch failed: %v", err)
	}
	if len(items) != 2 {
		t.Fatalf("expected 2 items from gzipped index+child, got %d", len(items))
	}
	if items[0].URL != srv.URL+"/gz-post-1" || items[1].URL != srv.URL+"/gz-post-2" {
		t.Fatalf("unexpected items: %+v", items)
	}
}

func TestSitemapGzipBombRejected(t *testing.T) {
	// Compress slightly more than MaxSitemapXMLBytes of zeros (tiny wire size, huge expanded size).
	bomb := gzipBytes(t, make([]byte, MaxSitemapXMLBytes+1))
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/bomb.xml.gz":
			w.Header().Set("Content-Type", "application/gzip")
			_, _ = w.Write(bomb)
		case "/index-with-bomb.xml":
			w.Header().Set("Content-Type", "application/xml")
			fmt.Fprintf(w, `<?xml version="1.0"?><sitemapindex><sitemap><loc>%s/bomb.xml.gz</loc></sitemap></sitemapindex>`, srv.URL)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	plugin := NewSitemap(HTTPOptions{HTTPClient: srv.Client()})

	for _, tc := range []struct {
		name string
		path string
	}{
		{name: "root", path: "/bomb.xml.gz"},
		{name: "child", path: "/index-with-bomb.xml"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := json.RawMessage(fmt.Sprintf(`{"url":"%s%s","fetchMeta":false}`, srv.URL, tc.path))
			_, _, err := plugin.Fetch(context.Background(), cfg, nil)
			if err == nil {
				t.Fatalf("expected gzip-bomb rejection error for %s", tc.name)
			}
			if !strings.Contains(err.Error(), "zu groß") {
				t.Fatalf("expected size error for %s, got: %v", tc.name, err)
			}
		})
	}
}
