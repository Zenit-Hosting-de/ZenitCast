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

func feedXML(n int) string {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0"?><rss version="2.0"><channel><title>Blog</title><link>https://example.org/</link>`)
	for i := n; i >= 1; i-- {
		d := time.Date(2026, 1, i, 10, 0, 0, 0, time.UTC).Format(time.RFC1123Z)
		fmt.Fprintf(&b, `<item><title>Beitrag %d</title><link>/posts/%d</link><guid>post-%d</guid>`+
			`<pubDate>%s</pubDate><description>&lt;p&gt;Zusammenfassung %d &amp;amp; mehr&lt;/p&gt;</description></item>`, i, i, i, d, i)
	}
	b.WriteString(`</channel></rss>`)
	return b.String()
}

type feedServer struct {
	srv      *httptest.Server
	body     atomic.Value
	requests atomic.Int32
	notMod   atomic.Int32
}

func newFeedServer(t *testing.T, n int) *feedServer {
	fs := &feedServer{}
	fs.body.Store(feedXML(n))
	fs.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fs.requests.Add(1)
		body := fs.body.Load().(string)
		etag := fmt.Sprintf(`"%d"`, len(body))
		if r.Header.Get("If-None-Match") == etag && r.Header.Get("If-Modified-Since") == "Mon, 05 Jan 2026 10:00:00 GMT" {
			fs.notMod.Add(1)
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("ETag", etag)
		w.Header().Set("Last-Modified", "Mon, 05 Jan 2026 10:00:00 GMT")
		w.Header().Set("Content-Type", "application/rss+xml")
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(fs.srv.Close)
	return fs
}

func cfgJSON(url string, extra string) json.RawMessage {
	return json.RawMessage(fmt.Sprintf(`{"url":%q%s}`, url, extra))
}

func TestRSSFetchConditionalAndNew(t *testing.T) {
	fs := newFeedServer(t, 5)
	r := NewRSS(RSSOptions{})
	ctx := context.Background()
	cfg := cfgJSON(fs.srv.URL+"/feed.xml", `,"initialItems":2`)

	items, cur, err := r.Fetch(ctx, cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 2 {
		t.Fatalf("first fetch: got %d items, want 2 (initialItems)", len(items))
	}
	// oldest first among the newest two
	if items[0].ExternalID != "post-4" || items[1].ExternalID != "post-5" {
		t.Fatalf("unexpected order: %s, %s", items[0].ExternalID, items[1].ExternalID)
	}
	it := items[1]
	if it.URL != fs.srv.URL+"/posts/5" {
		t.Errorf("relative link not resolved: %q", it.URL)
	}
	if it.Summary != "Zusammenfassung 5 & mehr" {
		t.Errorf("summary = %q", it.Summary)
	}
	if it.PublishedAt == nil || it.PublishedAt.Day() != 5 {
		t.Errorf("published = %v", it.PublishedAt)
	}
	var c RSSCursor
	if err := json.Unmarshal(cur, &c); err != nil {
		t.Fatal(err)
	}
	if c.ETag == "" || c.LastModified == "" || !c.Initialized || len(c.Seen) != 5 {
		t.Fatalf("cursor = %+v", c)
	}

	// Unchanged feed: 304 and the same cursor.
	items, cur2, err := r.Fetch(ctx, cfg, cur)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 0 || string(cur2) != string(cur) || fs.notMod.Load() != 1 {
		t.Fatalf("304: items=%d notModified=%d cursorEqual=%v", len(items), fs.notMod.Load(), string(cur2) == string(cur))
	}

	// New entry: only it is returned.
	fs.body.Store(feedXML(6))
	items, _, err = r.Fetch(ctx, cfg, cur)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].ExternalID != "post-6" {
		t.Fatalf("got %+v", items)
	}
}

func TestRSSErrors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/broken" {
			_, _ = w.Write([]byte("kein feed"))
			return
		}
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()
	r := NewRSS(RSSOptions{})
	_, _, err := r.Fetch(context.Background(), cfgJSON(srv.URL, ""), nil)
	fe, ok := IsFetchError(err)
	if !ok || fe.Status != 500 || !strings.Contains(fe.Message, "HTTP 500") {
		t.Fatalf("err = %v", err)
	}
	_, _, err = r.Fetch(context.Background(), cfgJSON(srv.URL+"/broken", ""), nil)
	if _, ok := IsFetchError(err); !ok {
		t.Fatalf("err = %v", err)
	}
	_, _, err = r.Fetch(context.Background(), json.RawMessage(`{"url":"ftp://x"}`), nil)
	if err == nil || !strings.Contains(err.Error(), "invalid source config") {
		t.Fatalf("err = %v", err)
	}
}

func TestAtomWithoutGUID(t *testing.T) {
	atom := `<?xml version="1.0" encoding="utf-8"?>
<feed xmlns="http://www.w3.org/2005/Atom"><title>T</title>
<entry><title>Eins</title><link href="https://example.org/a"/><id></id><updated>2026-02-01T10:00:00Z</updated><content type="html">&lt;b&gt;Hallo&lt;/b&gt; Welt</content></entry>
</feed>`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(atom)) }))
	defer srv.Close()
	items, _, err := NewRSS(RSSOptions{}).Fetch(context.Background(), cfgJSON(srv.URL, ""), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].ExternalID != "https://example.org/a" || items[0].Content != "Hallo Welt" {
		t.Fatalf("items = %+v", items)
	}
}

func TestHelpers(t *testing.T) {
	if got := HTMLToText("<p>A&nbsp;b</p><script>x()</script><p>c<br>d</p>"); got != "A b\nc\nd" {
		t.Errorf("HTMLToText = %q", got)
	}
	if Fingerprint("Titel ", "https://x/a/", "") != Fingerprint("titel", "https://x/a", "zzz") {
		t.Error("fingerprint should normalise title and trailing slash")
	}
	if Fingerprint("", "", "a") == Fingerprint("", "", "b") {
		t.Error("content fingerprint should differ")
	}
	if got := Truncate("abcdef", 4); got != "abc…" {
		t.Errorf("Truncate = %q", got)
	}
	reg := DefaultRegistry()
	if got := strings.Join(reg.Types(), ","); got != "changelog,context,manual,offers,rss,sitemap,status" {
		t.Errorf("types = %v", got)
	}
	if err := reg.ValidateConfig("rss", json.RawMessage(`{}`)); err == nil {
		t.Error("rss without url must be invalid")
	}
	if err := reg.ValidateConfig("manual", nil); err != nil {
		t.Error(err)
	}
	if err := reg.ValidateConfig("nope", nil); err == nil {
		t.Error("unknown type must fail")
	}
	if _, ok := reg.ConfigSchemaJSON("rss"); !ok {
		t.Error("rss schema missing")
	}
}

// maxItems bounds the new items per poll; the rest is deferred to the next
// poll instead of being marked as seen.
func TestRSSMaxItemsDefersRest(t *testing.T) {
	fs := newFeedServer(t, 2)
	r := NewRSS(RSSOptions{})
	ctx := context.Background()
	cfg := cfgJSON(fs.srv.URL, `,"initialItems":2,"maxItems":2`)
	_, cur, err := r.Fetch(ctx, cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	// Five new posts after an outage; two per poll.
	fs.body.Store(feedXML(7))
	var got []string
	for range 4 {
		items, next, err := r.Fetch(ctx, cfg, cur)
		if err != nil {
			t.Fatal(err)
		}
		for _, it := range items {
			got = append(got, it.ExternalID)
		}
		cur = next
	}
	if strings.Join(got, ",") != "post-6,post-7,post-4,post-5,post-3" {
		t.Fatalf("items over four polls = %v", got)
	}
}

func TestRSSCursorURLDropsValidatorsOnURLChange(t *testing.T) {
	fs := newFeedServer(t, 2)
	r := NewRSS(RSSOptions{})
	ctx := context.Background()
	url1 := fs.srv.URL + "/a.xml"
	url2 := fs.srv.URL + "/b.xml"
	_, cur, err := r.Fetch(ctx, cfgJSON(url1, ""), nil)
	if err != nil {
		t.Fatal(err)
	}
	var c RSSCursor
	if err := json.Unmarshal(cur, &c); err != nil {
		t.Fatal(err)
	}
	if c.URL != url1 {
		t.Fatalf("cursor URL = %q, want %q", c.URL, url1)
	}
	// Same URL uses conditional request -> 304.
	if _, _, err := r.Fetch(ctx, cfgJSON(url1, ""), cur); err != nil {
		t.Fatal(err)
	}
	if fs.notMod.Load() != 1 {
		t.Fatalf("same URL notModified = %d, want 1", fs.notMod.Load())
	}
	// Changed URL must NOT send old validators -> full 200 fetch.
	_, cur2, err := r.Fetch(ctx, cfgJSON(url2, ""), cur)
	if err != nil {
		t.Fatal(err)
	}
	if fs.notMod.Load() != 1 {
		t.Fatalf("changed URL sent old validators (notModified = %d)", fs.notMod.Load())
	}
	var c2 RSSCursor
	if err := json.Unmarshal(cur2, &c2); err != nil {
		t.Fatal(err)
	}
	if c2.URL != url2 {
		t.Fatalf("new cursor URL = %q, want %q", c2.URL, url2)
	}
}

func TestRSSEdgeCases(t *testing.T) {
	t.Run("malformed dates and empty items", func(t *testing.T) {
		xmlBody := `<?xml version="1.0" encoding="utf-8"?>
<rss version="2.0"><channel><title>  Test Blog  </title>
  <item><title>   </title><description><script>x()</script></description><guid>empty-1</guid></item>
  <item><title>Kaputtes Datum</title><pubDate>nicht-lesbar</pubDate><link>https://example.org/bad-date</link><guid>bad-date</guid></item>
  <item><title></title><description>Nur Inhalt ohne Titel</description><pubDate>Mon, 02 Feb 2026 10:00:00 GMT</pubDate><guid>no-title</guid></item>
  <item><title>Älter</title><pubDate>Sun, 01 Feb 2026 10:00:00 GMT</pubDate><guid>older</guid><category>  </category><category>News</category></item>
</channel></rss>`
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/rss+xml")
			_, _ = w.Write([]byte(xmlBody))
		}))
		defer srv.Close()

		items, _, err := NewRSS(RSSOptions{}).Fetch(context.Background(), cfgJSON(srv.URL, `,"initialItems":10`), nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		// Result is oldest-first; undated items sort after dated ones (so first when reversed).
		if len(items) != 3 {
			t.Fatalf("got %d items, want 3 (empty item skipped): %+v", len(items), items)
		}
		if items[0].ExternalID != "bad-date" || items[0].PublishedAt != nil {
			t.Errorf("expected bad-date undated first, got %+v", items[0])
		}
		if items[1].ExternalID != "older" || !strings.Contains(string(items[1].Raw), `"categories":["News"]`) {
			t.Errorf("expected older item with trimmed categories, got %+v raw=%s", items[1], items[1].Raw)
		}
		if items[2].ExternalID != "no-title" || items[2].Title != "" || items[2].Summary != "Nur Inhalt ohne Titel" {
			t.Errorf("expected untitled item with content preserved, got %+v", items[2])
		}
	})

	t.Run("atom malformed date and empty entry", func(t *testing.T) {
		atom := `<?xml version="1.0" encoding="utf-8"?>
<feed xmlns="http://www.w3.org/2005/Atom"><title>Atom</title>
  <entry><title>   </title><id>empty</id><summary></summary></entry>
  <entry><title>Ohne gültiges Datum</title><id>a1</id><published>2026-99-99T00:00:00Z</published><updated>2026-03-01T12:00:00Z</updated><content>Hallo</content></entry>
  <entry><title>Nur Schrottdatum</title><id>a2</id><updated>gestern</updated><content>Welt</content></entry>
</feed>`
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/atom+xml")
			_, _ = w.Write([]byte(atom))
		}))
		defer srv.Close()

		items, _, err := NewRSS(RSSOptions{}).Fetch(context.Background(), cfgJSON(srv.URL, `,"initialItems":10`), nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(items) != 2 {
			t.Fatalf("got %d items, want 2: %+v", len(items), items)
		}
		if items[0].ExternalID != "a2" || items[0].PublishedAt != nil {
			t.Errorf("a2 = %+v", items[0])
		}
		if items[1].ExternalID != "a1" || items[1].PublishedAt == nil || items[1].PublishedAt.Month() != time.March {
			t.Errorf("a1 = %+v", items[1])
		}
	})

	t.Run("oversized response rejected", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/rss+xml")
			_, _ = w.Write([]byte(feedXML(10)))
		}))
		defer srv.Close()

		_, _, err := NewRSS(RSSOptions{MaxBytes: 128}).Fetch(context.Background(), cfgJSON(srv.URL, ""), nil)
		fe, ok := IsFetchError(err)
		if !ok || !strings.Contains(fe.Message, "zu groß") {
			t.Fatalf("expected oversized FetchError, got %v", err)
		}
	})

	t.Run("content-length fast-fail", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Length", "999999")
			w.WriteHeader(http.StatusOK)
		}))
		defer srv.Close()

		_, _, err := NewRSS(RSSOptions{MaxBytes: 1024}).Fetch(context.Background(), cfgJSON(srv.URL, ""), nil)
		fe, ok := IsFetchError(err)
		if !ok || !strings.Contains(fe.Message, "zu groß") {
			t.Fatalf("expected oversized FetchError, got %v", err)
		}
	})
}

func TestHTTPGetRejectsInvalidScheme(t *testing.T) {
	opts := HTTPOptions{}.withDefaults()
	for _, raw := range []string{"file:///etc/passwd", "ftp://example.com/feed", "http://", ""} {
		_, err := opts.get(context.Background(), httpRequest{URL: raw, Label: "Der Feed"})
		fe, ok := IsFetchError(err)
		if !ok || !strings.Contains(fe.Message, "ungültig") {
			t.Errorf("get(%q) = %v, want invalid URL FetchError", raw, err)
		}
	}
}

func TestRSSItemsWithoutGUIDOrLinkHashTitleAndContent(t *testing.T) {
	const xmlBody = `<?xml version="1.0" encoding="UTF-8"?>
<rss version="2.0"><channel><title>NoIDs</title>
  <item><title>Wartung</title><description>Erster Hinweis zu Cluster A.</description></item>
  <item><title>Wartung</title><description>Zweiter Hinweis zu Cluster B.</description></item>
</channel></rss>`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/rss+xml")
		_, _ = w.Write([]byte(xmlBody))
	}))
	defer srv.Close()

	items, _, err := NewRSS(RSSOptions{}).Fetch(context.Background(), cfgJSON(srv.URL, `,"initialItems":10`), nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(items) != 2 {
		t.Fatalf("got %d items, want 2 (distinct contents with identical title must not collide): %+v", len(items), items)
	}
	if items[0].ExternalID == items[1].ExternalID {
		t.Fatalf("expected distinct fp ExternalIDs, both were %q", items[0].ExternalID)
	}
	if !strings.HasPrefix(items[0].ExternalID, "fp:") || !strings.HasPrefix(items[1].ExternalID, "fp:") {
		t.Fatalf("expected fp: prefix, got %q and %q", items[0].ExternalID, items[1].ExternalID)
	}
}
