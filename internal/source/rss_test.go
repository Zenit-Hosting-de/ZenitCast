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
	if got := strings.Join(reg.Types(), ","); got != "changelog,context,manual,offers,rss,status" {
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
