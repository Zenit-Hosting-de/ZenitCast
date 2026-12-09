package source

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
)

func TestCanonicalURL(t *testing.T) {
	for in, want := range map[string]string{
		"https://example.com/a":                               "https://example.com/a",
		" HTTP://Example.COM:80/a/ ":                          "https://example.com/a",
		"https://example.com:443/a#teil":                      "https://example.com/a#teil",
		"https://example.com/a#:~:text=Update":                "https://example.com/a",
		"https://example.com/a#teil:~:text=Update":            "https://example.com/a#teil",
		"https://example.com:8443/a":                          "https://example.com:8443/a",
		"https://example.com/a?utm_source=x&b=2&a=1&fbclid=z": "https://example.com/a?a=1&b=2",
		"https://example.com/a?UTM_Medium=x&gclid=1&mc_cid=2": "https://example.com/a",
		"https://example.com/":                                "https://example.com",
		"https://user:pw@example.com/a":                       "https://example.com/a",
		"https://[2001:DB8::1]:443/a":                         "https://[2001:db8::1]/a",
		"https://example.com/Pfad/Gro%C3%9F":                  "https://example.com/Pfad/Gro%C3%9F",
		"ftp://example.com/a/":                                "ftp://example.com/a",
		"keine-url/":                                          "keine-url",
		"":                                                    "",
	} {
		if got := canonicalURL(in); got != want {
			t.Errorf("canonicalURL(%q) = %q, want %q", in, got, want)
		}
	}
	if Fingerprint("T", "http://example.com/a?utm_source=feed", "") != Fingerprint("t", "https://EXAMPLE.com/a/", "") {
		t.Fatal("fingerprints differ")
	}
	// A clean https URL keeps the fingerprint earlier versions stored.
	if legacyFingerprints("T", "https://example.com/a", "")[0] != Fingerprint("T", "https://example.com/a", "") {
		t.Fatal("legacy fingerprint of a canonical URL changed")
	}
}

func rssXML(base string, n int) string {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0"?><rss version="2.0"><channel><title>Blog</title>`)
	for i := 1; i <= n; i++ {
		fmt.Fprintf(&b, `<item><title>Beitrag %d</title><link>%s/p/%d</link><guid>%s/p/%d</guid>`+
			`<pubDate>Mon, 0%d Jan 2026 10:00:00 GMT</pubDate></item>`, i, base, i, base, i, i)
	}
	b.WriteString(`</channel></rss>`)
	return b.String()
}

// A feed that moves its GUIDs and links from http to https does not repeat
// its items.
func TestPollerFeedSchemeMigration(t *testing.T) {
	p, st, _ := newPoller(t)
	ctx := context.Background()
	fs := newFeedServer(t, 0)
	fs.body.Store(rssXML("http://blog.example", 3))
	src := &domain.Source{Type: TypeRSS, Name: "Blog", Config: cfgJSON(fs.srv.URL, `,"initialItems":10`),
		Enabled: true, PollInterval: time.Hour}
	if err := st.CreateSource(ctx, src); err != nil {
		t.Fatal(err)
	}
	if n, err := p.PollNow(ctx, src.ID); err != nil || n != 3 {
		t.Fatalf("first PollNow = %d, %v", n, err)
	}
	fs.body.Store(rssXML("https://blog.example", 4))
	if n, err := p.PollNow(ctx, src.ID); err != nil || n != 1 {
		t.Fatalf("PollNow after migration = %d, %v (want only the new item)", n, err)
	}
	items, err := st.ListSourceItems(ctx, src.ID, 10)
	if err != nil || len(items) != 4 {
		t.Fatalf("items = %d, %v", len(items), err)
	}
}

// Rows stored by earlier versions (fingerprint of the trimmed URL) still
// match after the migration to https.
func TestPollerFeedSchemeMigrationLegacyRows(t *testing.T) {
	p, st, _ := newPoller(t)
	ctx := context.Background()
	fs := newFeedServer(t, 0)
	src := &domain.Source{Type: TypeRSS, Name: "Blog", Config: cfgJSON(fs.srv.URL, `,"initialItems":10`),
		Enabled: true, PollInterval: time.Hour}
	if err := st.CreateSource(ctx, src); err != nil {
		t.Fatal(err)
	}
	old := &domain.SourceItem{SourceID: src.ID, ExternalID: "http://blog.example/p/1", Title: "Beitrag 1",
		URL: "http://blog.example/p/1", Fingerprint: legacyFingerprints("Beitrag 1", "http://blog.example/p/1", "")[0]}
	if _, err := st.InsertSourceItem(ctx, old); err != nil {
		t.Fatal(err)
	}
	fs.body.Store(rssXML("https://blog.example", 1))
	if n, err := p.PollNow(ctx, src.ID); err != nil || n != 0 {
		t.Fatalf("PollNow = %d, %v", n, err)
	}
}

// A link shared by two feeds with different tracking parameters is one
// item.
func TestPollerTrackingParamsAcrossSources(t *testing.T) {
	p, st, _ := newPoller(t)
	ctx := context.Background()
	item := func(link string) string {
		return `<?xml version="1.0"?><rss version="2.0"><channel><title>X</title><item><title>Großes Update</title>` +
			`<link>` + link + `</link><guid>` + link + `</guid></item></channel></rss>`
	}
	a, b := newFeedServer(t, 0), newFeedServer(t, 0)
	a.body.Store(item("https://news.example/update?utm_source=feed&amp;utm_medium=rss"))
	b.body.Store(item("https://news.example/update?utm_source=newsletter&amp;mc_cid=42#:~:text=Gro%C3%9Fes"))
	for i, fs := range []*feedServer{a, b} {
		src := &domain.Source{Type: TypeRSS, Name: "Feed", Config: cfgJSON(fs.srv.URL, `,"initialItems":10`),
			Enabled: true, PollInterval: time.Hour}
		if err := st.CreateSource(ctx, src); err != nil {
			t.Fatal(err)
		}
		want := 0
		if i == 0 {
			want = 1
		}
		if n, err := p.PollNow(ctx, src.ID); err != nil || n != want {
			t.Fatalf("source %d: PollNow = %d, %v, want %d", i, n, err, want)
		}
	}
}

// Changelog entries that share a title and link to anchors of one page are
// separate items.
func TestPollerSameTitleDifferentAnchors(t *testing.T) {
	p, st, _ := newPoller(t)
	ctx := context.Background()
	fs := newFeedServer(t, 0)
	var b strings.Builder
	b.WriteString(`<?xml version="1.0"?><rss version="2.0"><channel><title>Changelog</title>`)
	for _, d := range []string{"2026-12-01", "2026-12-08"} {
		fmt.Fprintf(&b, `<item><title>Update</title><link>https://x.example/changelog#%s</link><guid>%s</guid></item>`, d, d)
	}
	b.WriteString(`</channel></rss>`)
	fs.body.Store(b.String())
	src := &domain.Source{Type: TypeRSS, Name: "Changelog", Config: cfgJSON(fs.srv.URL, `,"initialItems":10`),
		Enabled: true, PollInterval: time.Hour}
	if err := st.CreateSource(ctx, src); err != nil {
		t.Fatal(err)
	}
	if n, err := p.PollNow(ctx, src.ID); err != nil || n != 2 {
		t.Fatalf("PollNow = %d, %v, want 2", n, err)
	}
}

// Only rss sources and changelog feeds deduplicate by fingerprint within
// the source; other types (e.g. a re-run offer) go by external id.
func TestFeedSource(t *testing.T) {
	for _, tc := range []struct {
		src  domain.Source
		want bool
	}{
		{domain.Source{Type: TypeRSS}, true},
		{domain.Source{Type: TypeChangelog, Config: []byte(`{"url":"https://x/feed"}`)}, true},
		{domain.Source{Type: TypeChangelog, Config: []byte(`{"mode":"feed","url":"https://x/feed"}`)}, true},
		{domain.Source{Type: TypeChangelog, Config: []byte(`{"mode":"github","repository":"a/b"}`)}, false},
		{domain.Source{Type: TypeOffers}, false},
		{domain.Source{Type: TypeStatus}, false},
	} {
		if got := feedSource(tc.src); got != tc.want {
			t.Errorf("feedSource(%s %s) = %v", tc.src.Type, tc.src.Config, got)
		}
	}
}
