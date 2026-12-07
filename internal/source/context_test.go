package source

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/defaults"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
)

const contextDoc = `{
  "version": 1,
  "generator": "zenit-hosting",
  "items": [
    {"id": "a", "title": "Alt", "text": "Erster Eintrag", "publishedAt": "2026-11-01T10:00:00Z", "extra": true},
    {"id": "b", "title": "Neu", "text": "Zweiter Eintrag", "url": "https://example.com/b",
     "publishedAt": "2026-11-02T10:00:00Z", "tags": ["vps", "aktion"]},
    {"id": "b", "title": "Doppelt"}
  ],
  "context": [
    {"id": "k1", "title": "Tarife", "text": "VPS ab 4 Euro."},
    {"id": "k2", "title": "Wartung", "text": "Am Sonntag.", "validUntil": "2026-12-24T00:00:00+01:00"}
  ]
}`

func contextCfg(u string, extra string) json.RawMessage {
	return json.RawMessage(`{"url":"` + u + `","initialItems":10` + extra + `}`)
}

func TestContextFeedFetch(t *testing.T) {
	js := newJSONServer(t, contextDoc)
	p := NewContextFeed(HTTPOptions{})
	res, err := p.FetchRequest(context.Background(), FetchRequest{Config: contextCfg(js.srv.URL, "")})
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(ids(res.Items), ","); got != "a,b" {
		t.Fatalf("items = %s, want a,b (oldest first, deduplicated)", got)
	}
	b := res.Items[1]
	if b.Title != "Neu" || b.URL != "https://example.com/b" || b.Content != "Zweiter Eintrag" || b.PublishedAt == nil ||
		!strings.Contains(string(b.Raw), `"vps"`) {
		t.Fatalf("item b = %+v", b)
	}
	if len(res.Context) != 2 || res.Context[0].ID != "k1" || res.Context[1].ValidUntil == nil ||
		!res.Context[1].ValidUntil.Equal(time.Date(2026, 12, 23, 23, 0, 0, 0, time.UTC)) {
		t.Fatalf("context = %+v", res.Context)
	}
	if h := js.req().Header.Get("Authorization"); h != "" {
		t.Fatalf("Authorization sent without key: %q", h)
	}

	// Second poll: everything known, context returned again.
	res2, err := p.FetchRequest(context.Background(), FetchRequest{Config: contextCfg(js.srv.URL, ""), Cursor: res.Cursor})
	if err != nil || len(res2.Items) != 0 || len(res2.Context) != 2 {
		t.Fatalf("second fetch = %d items, %d context, %v", len(res2.Items), len(res2.Context), err)
	}
	// An empty document clears the context (non-nil, empty).
	js.body.Store(`{"version":1}`)
	res3, err := p.FetchRequest(context.Background(), FetchRequest{Config: contextCfg(js.srv.URL, ""), Cursor: res.Cursor})
	if err != nil || res3.Context == nil || len(res3.Context) != 0 {
		t.Fatalf("empty document: %+v, %v", res3.Context, err)
	}
}

func TestContextFeedInvalidDocuments(t *testing.T) {
	cases := map[string]string{
		"not json":      `<html>`,
		"wrong version": `{"version":2,"items":[]}`,
		"no version":    `{"items":[]}`,
		"missing title": `{"version":1,"items":[{"id":"x"}]}`,
		"bad date":      `{"version":1,"items":[{"id":"x","title":"t","publishedAt":"gestern"}]}`,
		"bad url":       `{"version":1,"items":[{"id":"x","title":"t","url":"javascript:alert(1)"}]}`,
		"context text":  `{"version":1,"context":[{"id":"x","title":"t","text":"` + strings.Repeat("x", 4001) + `"}]}`,
		"too many tags": `{"version":1,"items":[{"id":"x","title":"t","tags":[` + strings.TrimSuffix(strings.Repeat(`"a",`, 21), ",") + `]}]}`,
	}
	p := NewContextFeed(HTTPOptions{})
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			js := newJSONServer(t, body)
			_, err := p.FetchRequest(context.Background(), FetchRequest{Config: contextCfg(js.srv.URL, "")})
			fe, ok := IsFetchError(err)
			if !ok || !strings.Contains(fe.Message, "Kontext-Feed") {
				t.Fatalf("err = %v", err)
			}
			if name != "not json" && !strings.Contains(fe.Message, "Format v1") {
				t.Fatalf("message = %q", fe.Message)
			}
		})
	}
}

func TestContextFeedAccessKey(t *testing.T) {
	var auth atomic.Value
	auth.Store("")
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth.Store(r.Header.Get("Authorization"))
		if r.Header.Get("Authorization") != "Bearer geheim-123" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte(contextDoc))
	}))
	t.Cleanup(srv.Close)
	p := NewContextFeed(HTTPOptions{HTTPClient: srv.Client()})

	res, err := p.FetchRequest(context.Background(), FetchRequest{Config: contextCfg(srv.URL, ""), AccessKey: "geheim-123"})
	if err != nil || len(res.Items) != 2 {
		t.Fatalf("fetch with key = %d, %v", len(res.Items), err)
	}
	if auth.Load() != "Bearer geheim-123" {
		t.Fatalf("Authorization = %q", auth.Load())
	}
	_, err = p.FetchRequest(context.Background(), FetchRequest{Config: contextCfg(srv.URL, "")})
	if fe, ok := IsFetchError(err); !ok || fe.Status != http.StatusUnauthorized || auth.Load() != "" {
		t.Fatalf("without key: %v, Authorization %q", err, auth.Load())
	}

	// http + key is refused before any request.
	js := newJSONServer(t, contextDoc)
	_, err = p.FetchRequest(context.Background(), FetchRequest{Config: contextCfg(js.srv.URL, ""), AccessKey: "geheim-123"})
	if fe, ok := IsFetchError(err); !ok || !strings.Contains(fe.Message, "HTTPS") || strings.Contains(fe.Message, "geheim") {
		t.Fatalf("http with key: %v", err)
	}
	if js.req() != nil {
		t.Fatal("request sent over http with a key")
	}
	if err := p.ValidateAccessKey(contextCfg(js.srv.URL, "")); !errors.Is(err, ErrInvalidConfig) ||
		!strings.HasSuffix(err.Error(), ": "+errKeyNeedsHTTPS) || strings.Contains(errKeyNeedsHTTPS, ": ") {
		t.Fatalf("ValidateAccessKey(http) = %v", err)
	}
	if err := p.ValidateAccessKey(contextCfg(srv.URL, "")); err != nil {
		t.Fatalf("ValidateAccessKey(https) = %v", err)
	}
	reg := DefaultRegistry()
	if !reg.SupportsAccessKey(TypeContext) || reg.SupportsAccessKey(TypeRSS) {
		t.Fatal("SupportsAccessKey")
	}
	if err := reg.ValidateAccessKey(TypeContext, contextCfg(js.srv.URL, "")); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("registry ValidateAccessKey = %v", err)
	}
}

func TestContextFeedKeyNotSentOnRedirect(t *testing.T) {
	var leaked atomic.Bool
	other := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			leaked.Store(true)
		}
		_, _ = w.Write([]byte(contextDoc))
	}))
	t.Cleanup(other.Close)
	plain := newJSONServer(t, contextDoc)
	var target atomic.Value
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.Load().(string), http.StatusFound)
	}))
	t.Cleanup(srv.Close)
	p := NewContextFeed(HTTPOptions{HTTPClient: srv.Client()})
	for _, to := range []string{plain.srv.URL, other.URL} {
		target.Store(to)
		_, err := p.FetchRequest(context.Background(), FetchRequest{Config: contextCfg(srv.URL, ""), AccessKey: "geheim-123"})
		if err == nil || strings.Contains(err.Error(), "geheim") {
			t.Fatalf("redirect to %s: %v", to, err)
		}
	}
	if leaked.Load() || plain.req() != nil {
		t.Fatal("key followed a redirect")
	}
}

func TestContextFeedSizeLimit(t *testing.T) {
	js := newJSONServer(t, `{"version":1,"items":[{"id":"x","title":"`+strings.Repeat("x", 2000)+`"}]}`)
	p := NewContextFeed(HTTPOptions{MaxBytes: 1000})
	_, err := p.FetchRequest(context.Background(), FetchRequest{Config: contextCfg(js.srv.URL, "")})
	if fe, ok := IsFetchError(err); !ok || !strings.Contains(fe.Message, "zu groß") {
		t.Fatalf("err = %v", err)
	}
}

func TestContextFeedConfig(t *testing.T) {
	reg := DefaultRegistry()
	for _, bad := range []string{`{}`, `{"url":"ftp://x"}`, `{"url":"https://x","timeoutSeconds":0}`,
		`{"url":"https://x","timeoutSeconds":31}`, `{"url":"https://x","accessKey":"nope"}`} {
		if err := reg.ValidateConfig(TypeContext, json.RawMessage(bad)); !errors.Is(err, ErrInvalidConfig) {
			t.Errorf("config %s accepted", bad)
		}
	}
	if err := reg.ValidateConfig(TypeContext, json.RawMessage(`{"url":"https://x.example/feed","maxItems":5,"timeoutSeconds":10}`)); err != nil {
		t.Fatal(err)
	}
	// The published schema parses and is the embedded one.
	if b, err := defaults.FS.ReadFile(ContextFeedSchemaPath); err != nil || !json.Valid(b) {
		t.Fatalf("schema: %v", err)
	}
}

func TestRedactKey(t *testing.T) {
	err := redactKey(&FetchError{Message: "x geheim y", Err: errors.New("geheim")}, "geheim")
	fe, _ := IsFetchError(err)
	if strings.Contains(fe.Message, "geheim") || strings.Contains(fe.Err.Error(), "geheim") {
		t.Fatalf("not redacted: %v / %v", fe.Message, fe.Err)
	}
	if redactKey(errors.New("a geheim"), "geheim").Error() != "a ***" {
		t.Fatal("plain error not redacted")
	}
}

type fakeKeys map[uuid.UUID]string

func (f fakeKeys) SourceAccessKey(_ context.Context, id uuid.UUID) (string, error) { return f[id], nil }

func TestPollerContextSnapshot(t *testing.T) {
	p, st, ideas := newPoller(t)
	ctx := context.Background()
	js := newJSONServer(t, contextDoc)
	src := &domain.Source{Type: TypeContext, Name: "Hosting", Config: contextCfg(js.srv.URL, ""),
		Enabled: true, PollInterval: time.Hour, AutoGenerateIdeas: true}
	if err := st.CreateSource(ctx, src); err != nil {
		t.Fatal(err)
	}
	if _, err := st.GetSourceContext(ctx, src.ID); err == nil {
		t.Fatal("context before first poll")
	}
	n, err := p.PollNow(ctx, src.ID)
	if err != nil || n != 2 || len(ideas.items) != 2 {
		t.Fatalf("PollNow = %d, %v, ideas %d", n, err, len(ideas.items))
	}
	c, err := st.GetSourceContext(ctx, src.ID)
	if err != nil || len(c.Entries) != 2 || c.SourceName != "Hosting" {
		t.Fatalf("context = %+v, %v", c, err)
	}

	// The next poll replaces the snapshot; an expired entry is stored but
	// not active.
	js.body.Store(`{"version":1,"context":[{"id":"k3","title":"Neu","text":"Nur das.","validUntil":"2000-01-01T00:00:00Z"}]}`)
	if _, err := p.PollNow(ctx, src.ID); err != nil {
		t.Fatal(err)
	}
	c, _ = st.GetSourceContext(ctx, src.ID)
	if len(c.Entries) != 1 || c.Entries[0].ID != "k3" || c.Entries[0].Active(time.Now()) {
		t.Fatalf("replaced context = %+v", c.Entries)
	}

	// A failed poll keeps the snapshot and reports a German error.
	js.body.Store(`{"version":1,"items":[{"id":1}]}`)
	if _, err := p.PollNow(ctx, src.ID); err == nil {
		t.Fatal("invalid document accepted")
	}
	got, _ := st.GetSource(ctx, src.ID)
	if !strings.Contains(got.LastError, "Format v1") {
		t.Fatalf("last error = %q", got.LastError)
	}
	c, _ = st.GetSourceContext(ctx, src.ID)
	if len(c.Entries) != 1 {
		t.Fatalf("snapshot lost after failed poll: %+v", c.Entries)
	}

	// Disabled sources do not contribute background knowledge.
	if list, err := st.ListSourceContexts(ctx, true); err != nil || len(list) != 1 {
		t.Fatalf("enabled contexts = %d, %v", len(list), err)
	}
	src.Enabled = false
	if err := st.UpdateSource(ctx, src); err != nil {
		t.Fatal(err)
	}
	if list, err := st.ListSourceContexts(ctx, true); err != nil || len(list) != 0 {
		t.Fatalf("contexts of disabled sources = %d, %v", len(list), err)
	}
}

func TestPollerPassesAccessKey(t *testing.T) {
	p, st, _ := newPoller(t)
	ctx := context.Background()
	var auth atomic.Value
	auth.Store("")
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth.Store(r.Header.Get("Authorization"))
		_, _ = w.Write([]byte(contextDoc))
	}))
	t.Cleanup(srv.Close)
	src := &domain.Source{Type: TypeContext, Name: "Hosting", Config: contextCfg(srv.URL, ""), Enabled: true,
		PollInterval: time.Hour}
	if err := st.CreateSource(ctx, src); err != nil {
		t.Fatal(err)
	}
	p.opts.Registry = NewRegistry(NewContextFeed(HTTPOptions{HTTPClient: srv.Client()}))
	p.opts.AccessKeys = fakeKeys{src.ID: "geheim-123"}
	if _, err := p.PollNow(ctx, src.ID); err != nil {
		t.Fatal(err)
	}
	if auth.Load() != "Bearer geheim-123" {
		t.Fatalf("Authorization = %q", auth.Load())
	}
}

// validUntil in a form the schema accepts but time.Parse(RFC3339) refuses
// (lower-case t/z, leap second) must still expire the entry.
func TestContextValidUntilLenientFormsExpire(t *testing.T) {
	c := NewContextFeed(HTTPOptions{})
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	for _, v := range []string{"2020-01-01t00:00:00z", "2016-12-31T23:59:60Z"} {
		doc, err := c.ParseDocument([]byte(`{"version":1,"context":[{"id":"a","title":"t","text":"x","validUntil":"` + v + `"}]}`))
		if err != nil {
			t.Fatalf("%s: %v", v, err)
		}
		if len(doc.Context) != 1 || doc.Context[0].ValidUntil == nil || doc.Context[0].Active(now) {
			t.Fatalf("%s: entry not expired: %+v", v, doc.Context)
		}
	}
	doc, err := c.ParseDocument([]byte(`{"version":1,"context":[{"id":"a","title":"t","text":"x","validUntil":"2099-01-01t00:00:00z"}]}`))
	if err != nil || doc.Context[0].ValidUntil == nil || !doc.Context[0].Active(now) {
		t.Fatalf("future lower-case validUntil: %+v %v", doc, err)
	}
}

func TestContextFeedConditionalGet(t *testing.T) {
	js := newJSONServer(t, contextDoc)
	js.etag.Store(`"v1"`)
	p := NewContextFeed(HTTPOptions{})
	cfg := contextCfg(js.srv.URL, "")
	res, err := p.FetchRequest(context.Background(), FetchRequest{Config: cfg})
	if err != nil || len(res.Items) != 2 || res.ContextUnchanged {
		t.Fatalf("first fetch = %+v, %v", res, err)
	}
	if h := js.req().Header.Get("If-None-Match"); h != "" {
		t.Fatalf("validator on first fetch: %q", h)
	}
	// Unchanged document: 304, no items, context kept, cursor kept.
	res2, err := p.FetchRequest(context.Background(), FetchRequest{Config: cfg, Cursor: res.Cursor})
	if err != nil || !res2.ContextUnchanged || len(res2.Items) != 0 || res2.Context != nil || res2.Cursor != nil {
		t.Fatalf("not modified fetch = %+v, %v", res2, err)
	}
	if h := js.req().Header.Get("If-None-Match"); h != `"v1"` {
		t.Fatalf("If-None-Match = %q", h)
	}
	// Another URL never gets the validators of the old one.
	other := contextCfg(js.srv.URL+"/anders", "")
	res3, err := p.FetchRequest(context.Background(), FetchRequest{Config: other, Cursor: res.Cursor})
	if err != nil || res3.ContextUnchanged || len(res3.Context) != 2 {
		t.Fatalf("fetch after URL change = %+v, %v", res3, err)
	}
	if h := js.req().Header.Get("If-None-Match"); h != "" {
		t.Fatalf("validator sent to another URL: %q", h)
	}
}

func TestContextFeedIfModifiedSince(t *testing.T) {
	const lm = "Mon, 07 Dec 2026 08:00:00 GMT"
	var got atomic.Value
	got.Store("")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got.Store(r.Header.Get("If-Modified-Since"))
		if r.Header.Get("If-Modified-Since") == lm {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("Last-Modified", lm)
		_, _ = w.Write([]byte(contextDoc))
	}))
	t.Cleanup(srv.Close)
	p := NewContextFeed(HTTPOptions{})
	cfg := contextCfg(srv.URL, "")
	res, err := p.FetchRequest(context.Background(), FetchRequest{Config: cfg})
	if err != nil || len(res.Context) != 2 {
		t.Fatalf("first fetch = %+v, %v", res, err)
	}
	res2, err := p.FetchRequest(context.Background(), FetchRequest{Config: cfg, Cursor: res.Cursor})
	if err != nil || !res2.ContextUnchanged || got.Load() != lm {
		t.Fatalf("conditional fetch = %+v, %v, If-Modified-Since %q", res2, err, got.Load())
	}
}

// A 304 keeps the stored background knowledge and marks it as confirmed.
func TestPollerContextNotModifiedConfirmsSnapshot(t *testing.T) {
	p, st, _ := newPoller(t)
	ctx := context.Background()
	js := newJSONServer(t, contextDoc)
	js.etag.Store(`"v1"`)
	src := &domain.Source{Type: TypeContext, Name: "Hosting", Config: contextCfg(js.srv.URL, ""),
		Enabled: true, PollInterval: time.Hour}
	if err := st.CreateSource(ctx, src); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
	p.opts.Now = func() time.Time { return now }
	if _, err := p.PollNow(ctx, src.ID); err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Hour)
	if n, err := p.PollNow(ctx, src.ID); err != nil || n != 0 {
		t.Fatalf("second poll = %d, %v", n, err)
	}
	if h := js.req().Header.Get("If-None-Match"); h != `"v1"` {
		t.Fatalf("If-None-Match = %q", h)
	}
	c, err := st.GetSourceContext(ctx, src.ID)
	if err != nil || len(c.Entries) != 2 || !c.UpdatedAt.Equal(now) {
		t.Fatalf("context after 304 = %+v, %v", c, err)
	}
	got, _ := st.GetSource(ctx, src.ID)
	if got.LastError != "" {
		t.Fatalf("last error = %q", got.LastError)
	}
}
