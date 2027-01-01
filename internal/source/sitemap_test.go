package source

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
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
	if !strings.Contains(items[1].ExternalID, "@2026-01-05T10:00:00Z") {
		t.Fatalf("expected lastmod in ExternalID, got %q", items[1].ExternalID)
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
			for i := 1; i <= 8; i++ {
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
		t.Fatalf("items = %d, want 20 (5 children * 4 URLs)", len(items))
	}
	if got := metaFetches.Load(); got != MaxSitemapMetaFetches {
		t.Fatalf("meta fetches = %d, want capped at %d", got, MaxSitemapMetaFetches)
	}
}

func TestSitemapLastModChangeProducesNewItem(t *testing.T) {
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
	// Unchanged lastmod -> no new item.
	items2, cur2, err := plugin.Fetch(context.Background(), cfg, cur1)
	if err != nil || len(items2) != 0 {
		t.Fatalf("poll 2: items=%d err=%v", len(items2), err)
	}
	// Updated lastmod -> new item emitted with updated ExternalID.
	mod.Store("2026-01-10")
	items3, _, err := plugin.Fetch(context.Background(), cfg, cur2)
	if err != nil || len(items3) != 1 {
		t.Fatalf("poll 3: items=%d err=%v", len(items3), err)
	}
	if items3[0].ExternalID == items1[0].ExternalID {
		t.Fatalf("expected different ExternalID after lastmod update, both %q", items3[0].ExternalID)
	}
}
