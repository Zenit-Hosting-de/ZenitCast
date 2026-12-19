package source

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
)

func mustURL(t *testing.T, raw string) *url.URL {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func TestKeepKeyOnRedirect(t *testing.T) {
	const origin = "https://feed.example.com/v1/feed.json"
	errNext := errors.New("next refused")
	tests := []struct {
		name    string
		to      string
		hops    int // number of earlier requests in via (first is origin)
		next    func(*http.Request, []*http.Request) error
		wantErr string
	}{
		{name: "same origin path change", to: "https://feed.example.com/v2/feed.json", hops: 1},
		{name: "host case-insensitive", to: "HTTPS://FEED.example.com/x", hops: 1},
		{name: "downgrade to http", to: "http://feed.example.com/v1/feed.json", hops: 1, wantErr: "another origin"},
		{name: "other host", to: "https://evil.example.net/feed.json", hops: 1, wantErr: "another origin"},
		{name: "subdomain", to: "https://a.feed.example.com/feed.json", hops: 1, wantErr: "another origin"},
		{name: "other port", to: "https://feed.example.com:8443/feed.json", hops: 1, wantErr: "another origin"},
		{name: "userinfo trick", to: "https://feed.example.com@evil.example.net/", hops: 1, wantErr: "another origin"},
		{name: "too many redirects", to: "https://feed.example.com/x", hops: 10, wantErr: "10 redirects"},
		{name: "nine redirects ok", to: "https://feed.example.com/x", hops: 9},
		{name: "next is consulted", to: "https://feed.example.com/x", hops: 1,
			next: func(*http.Request, []*http.Request) error { return errNext }, wantErr: errNext.Error()},
		{name: "next not consulted for foreign origin", to: "https://evil.example.net/", hops: 1,
			next: func(*http.Request, []*http.Request) error { panic("next called") }, wantErr: "another origin"},
		{name: "no via (initial request)", to: "https://feed.example.com/", hops: 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			via := make([]*http.Request, tt.hops)
			for i := range via {
				via[i] = &http.Request{URL: mustURL(t, origin)}
			}
			err := keepKeyOnRedirect(tt.next)(&http.Request{URL: mustURL(t, tt.to)}, via)
			if tt.wantErr == "" {
				if err != nil {
					t.Fatalf("err = %v, want nil", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("err = %v, want containing %q", err, tt.wantErr)
			}
		})
	}
}

func TestIsHTTPS(t *testing.T) {
	tests := []struct {
		in   string
		want bool
	}{
		{"https://example.com/feed", true},
		{"HTTPS://example.com", true},
		{"http://example.com", false},
		{"https://", false},
		{"https:///path", false},
		{"//example.com/feed", false},
		{"example.com/feed", false},
		{"ftp://example.com", false},
		{"https://exa mple.com", false},
		{"", false},
	}
	for _, tt := range tests {
		if got := isHTTPS(tt.in); got != tt.want {
			t.Errorf("isHTTPS(%q) = %v, want %v", tt.in, got, tt.want)
		}
	}
}

func TestFetchDocumentRefusesKeyWithoutHTTPS(t *testing.T) {
	p := NewContextFeed(HTTPOptions{HTTPClient: &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		t.Fatal("request sent")
		return nil, nil
	})}})
	for _, u := range []string{"http://feed.example.com/", "HTTP://feed.example.com/", "//feed.example.com/", "https://"} {
		_, err := p.FetchDocument(context.Background(), u, "  geheim  ", 0)
		fe, ok := IsFetchError(err)
		if !ok || fe.Message != errKeyNeedsHTTPS {
			t.Errorf("FetchDocument(%q) = %v", u, err)
		}
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// fakePlugin is a minimal SourcePlugin, optionally with an access key check
// and a FetchRequest implementation.
type fakePlugin struct {
	typ   string
	fetch func() ([]ItemDraft, Cursor, error)
}

func (f fakePlugin) Type() string                   { return f.typ }
func (fakePlugin) ConfigSchema() *jsonschema.Schema { return nil }
func (f fakePlugin) Fetch(context.Context, json.RawMessage, Cursor) ([]ItemDraft, Cursor, error) {
	return f.fetch()
}

type fakeKeyPlugin struct {
	fakePlugin
	keyErr error
	req    *FetchRequest
}

func (f fakeKeyPlugin) ValidateAccessKey(json.RawMessage) error { return f.keyErr }
func (f fakeKeyPlugin) FetchRequest(_ context.Context, req FetchRequest) (FetchResult, error) {
	*f.req = req
	return FetchResult{}, nil
}

func TestRegistryValidateAccessKey(t *testing.T) {
	plainErr := errors.New("nur mit HTTPS")
	wrapped := fmt.Errorf("%w: schon markiert", ErrInvalidConfig)
	reg := NewRegistry(
		fakePlugin{typ: "plain"},
		fakeKeyPlugin{fakePlugin: fakePlugin{typ: "ok"}},
		fakeKeyPlugin{fakePlugin: fakePlugin{typ: "plainerr"}, keyErr: plainErr},
		fakeKeyPlugin{fakePlugin: fakePlugin{typ: "wrapped"}, keyErr: wrapped},
	)
	tests := []struct {
		typ     string
		wantIs  error
		wantMsg string
	}{
		{typ: "missing", wantIs: ErrUnknownType},
		{typ: "plain", wantIs: ErrInvalidConfig, wantMsg: "unterstützt keinen Zugangsschlüssel"},
		{typ: "ok"},
		{typ: "plainerr", wantIs: ErrInvalidConfig, wantMsg: "nur mit HTTPS"},
		{typ: "wrapped", wantIs: ErrInvalidConfig, wantMsg: "schon markiert"},
	}
	for _, tt := range tests {
		t.Run(tt.typ, func(t *testing.T) {
			err := reg.ValidateAccessKey(tt.typ, json.RawMessage(`{}`))
			if tt.wantIs == nil {
				if err != nil {
					t.Fatalf("err = %v", err)
				}
				return
			}
			if !errors.Is(err, tt.wantIs) || !strings.Contains(err.Error(), tt.wantMsg) {
				t.Fatalf("err = %v, want %v containing %q", err, tt.wantIs, tt.wantMsg)
			}
		})
	}
	// An already wrapped error is returned unchanged (no double prefix).
	if err := reg.ValidateAccessKey("wrapped", nil); err != wrapped {
		t.Fatalf("wrapped error rewrapped: %v", err)
	}
	if reg.SupportsAccessKey("missing") || reg.SupportsAccessKey("plain") || !reg.SupportsAccessKey("ok") {
		t.Fatal("SupportsAccessKey")
	}
}

func TestRegistryRegisterAndSchema(t *testing.T) {
	reg := NewRegistry()
	if err := reg.Register(fakePlugin{}); err == nil {
		t.Fatal("plugin without type registered")
	}
	if err := reg.Register(fakePlugin{typ: "x"}); err != nil {
		t.Fatal(err)
	}
	if err := reg.Register(fakePlugin{typ: "x"}); err == nil || !strings.Contains(err.Error(), "already registered") {
		t.Fatalf("duplicate register = %v", err)
	}
	if _, ok := reg.ConfigSchemaJSON("missing"); ok {
		t.Fatal("schema for unknown type")
	}
	if _, ok := reg.ConfigSchemaJSON("x"); ok {
		t.Fatal("schema for plugin without SchemaDocument")
	}
	if err := reg.ValidateConfig("missing", nil); !errors.Is(err, ErrUnknownType) {
		t.Fatalf("ValidateConfig(missing) = %v", err)
	}
	// A plugin without schema accepts any config.
	if err := reg.ValidateConfig("x", json.RawMessage(`{"any":1}`)); err != nil {
		t.Fatal(err)
	}
}

func TestDecodeConfig(t *testing.T) {
	p := NewContextFeed(HTTPOptions{})
	tests := []struct {
		name string
		cfg  string
		ok   bool
	}{
		{name: "valid", cfg: `{"url":"https://x.example/feed"}`, ok: true},
		{name: "empty uses {} and misses url", cfg: ``},
		{name: "null uses {} and misses url", cfg: `null`},
		{name: "malformed json", cfg: `{"url":`},
		{name: "wrong type", cfg: `{"url":5}`},
		{name: "array", cfg: `[]`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var cfg ContextFeedConfig
			err := decodeConfig(p, json.RawMessage(tt.cfg), &cfg)
			if tt.ok {
				if err != nil || cfg.URL != "https://x.example/feed" {
					t.Fatalf("decode = %+v, %v", cfg, err)
				}
				return
			}
			if !errors.Is(err, ErrInvalidConfig) {
				t.Fatalf("err = %v, want ErrInvalidConfig", err)
			}
		})
	}
}

func TestResolveLink(t *testing.T) {
	const base = "https://blog.example.com/feed/rss.xml"
	tests := []struct {
		base, link, want string
	}{
		{base, "", ""},
		{base, "https://other.example.org/a?b=1", "https://other.example.org/a?b=1"},
		{base, "http://plain.example.org/a", "http://plain.example.org/a"},
		{base, "/posts/1", "https://blog.example.com/posts/1"},
		{base, "post-2", "https://blog.example.com/feed/post-2"},
		{base, "//cdn.example.net/x", "https://cdn.example.net/x"},
		{base, "javascript:alert(1)", ""},
		{base, "JavaScript:alert(1)", ""},
		{base, "data:text/html,<script>", ""},
		{base, "mailto:a@example.com", ""},
		{base, "ftp://example.com/x", ""},
		{base, "%zz", ""},
		{"", "/relative", ""},
		{"::bad", "/relative", ""},
		{"ftp://files.example.com/", "x", ""},
		{base, "http://:80/x", ""},
		{base, "http:///x", ""},
	}
	for _, tt := range tests {
		if got := resolveLink(tt.base, tt.link); got != tt.want {
			t.Errorf("resolveLink(%q, %q) = %q, want %q", tt.base, tt.link, got, tt.want)
		}
	}
}

func TestHostOf(t *testing.T) {
	for in, want := range map[string]string{
		"https://example.com:8080/x": "example.com:8080",
		"/relative":                  "unbekannter Host",
		"%zz":                        "unbekannter Host",
		"":                           "unbekannter Host",
	} {
		if got := hostOf(in); got != want {
			t.Errorf("hostOf(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestErrorText(t *testing.T) {
	long := strings.Repeat("ä", 2*maxErrorRunes)
	tests := []struct {
		name string
		err  error
		want string // prefix
	}{
		{"fetch error message only", fmt.Errorf("wrap: %w", &FetchError{Message: "Server antwortet nicht.", Err: errors.New("dial tcp 10.0.0.1: secret detail")}), "Server antwortet nicht."},
		{"invalid config", fmt.Errorf("%w: url fehlt", ErrInvalidConfig), "Die Konfiguration der Quelle ist ungültig: "},
		{"unknown type", fmt.Errorf("%w %q", ErrUnknownType, "x"), "Unbekannter Quellentyp."},
		{"deadline", fmt.Errorf("get: %w", context.DeadlineExceeded), "Der Abruf hat zu lange gedauert."},
		{"other", errors.New("boom"), internalErrorText},
		{"long internal error", errors.New(long), internalErrorText},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := errorText(tt.err)
			if !strings.HasPrefix(got, tt.want) {
				t.Fatalf("errorText = %q, want prefix %q", got, tt.want)
			}
			if strings.Contains(got, "secret detail") {
				t.Fatalf("internal detail leaked: %q", got)
			}
			if n := utf8.RuneCountInString(got); n > maxErrorRunes+1 { // + ellipsis
				t.Fatalf("errorText has %d runes", n)
			}
			if !utf8.ValidString(got) {
				t.Fatal("invalid UTF-8 after truncation")
			}
		})
	}
}

type errKeys struct{ err error }

func (e errKeys) SourceAccessKey(context.Context, uuid.UUID) (string, error) { return "", e.err }

func TestPollerFetchBranches(t *testing.T) {
	var gotReq FetchRequest
	reg := NewRegistry(
		fakePlugin{typ: "panics", fetch: func() ([]ItemDraft, Cursor, error) { panic("kaputt") }},
		fakePlugin{typ: "plain", fetch: func() ([]ItemDraft, Cursor, error) {
			return []ItemDraft{{ExternalID: "1"}}, Cursor(`{"c":1}`), nil
		}},
		fakeKeyPlugin{fakePlugin: fakePlugin{typ: "keyed"}, req: &gotReq},
	)
	newP := func(keys AccessKeys) *Poller {
		return &Poller{opts: PollerOptions{Registry: reg, AccessKeys: keys}, log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	}
	id := uuid.New()
	ctx := context.Background()

	if _, err := newP(nil).fetch(ctx, domain.Source{Type: "missing"}); !errors.Is(err, ErrUnknownType) {
		t.Fatalf("unknown type: %v", err)
	}
	if _, err := newP(nil).fetch(ctx, domain.Source{Type: "panics"}); err == nil || !strings.Contains(err.Error(), "panicked: kaputt") {
		t.Fatalf("panic not recovered: %v", err)
	}
	res, err := newP(nil).fetch(ctx, domain.Source{Type: "plain"})
	if err != nil || len(res.Items) != 1 || string(res.Cursor) != `{"c":1}` || res.Context != nil {
		t.Fatalf("plain fetch = %+v, %v", res, err)
	}
	// A key store error is reported UI-safe, without the cause.
	_, err = newP(errKeys{errors.New("decrypt: bad key material")}).fetch(ctx, domain.Source{ID: id, Type: "keyed"})
	if err != errAccessKey || strings.Contains(errorText(err), "material") {
		t.Fatalf("key error = %v", err)
	}
	if _, err := newP(fakeKeys{id: "k-1"}).fetch(ctx, domain.Source{ID: id, Type: "keyed", Config: json.RawMessage(`{}`)}); err != nil {
		t.Fatal(err)
	}
	if gotReq.AccessKey != "k-1" || string(gotReq.Config) != `{}` {
		t.Fatalf("request = %+v", gotReq)
	}
	// Without a key store the request carries no key.
	if _, err := newP(nil).fetch(ctx, domain.Source{ID: id, Type: "keyed"}); err != nil || gotReq.AccessKey != "" {
		t.Fatalf("without key store: %+v, %v", gotReq, err)
	}
}

func TestStripAuthOnCrossOriginRedirect(t *testing.T) {
	const origin = "https://api.example.com/repos/a/b/releases"
	tests := []struct {
		name     string
		to       string
		wantKept bool
	}{
		{name: "same origin path redirect keeps auth", to: "https://api.example.com/repositories/1/releases", wantKept: true},
		{name: "subdomain redirect strips auth", to: "https://sub.api.example.com/releases", wantKept: false},
		{name: "scheme downgrade strips auth", to: "http://api.example.com/releases", wantKept: false},
		{name: "port change strips auth", to: "https://api.example.com:8443/releases", wantKept: false},
		{name: "other host strips auth", to: "https://evil.example.net/releases", wantKept: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			via := []*http.Request{{URL: mustURL(t, origin)}}
			req := &http.Request{URL: mustURL(t, tt.to), Header: http.Header{"Authorization": {"Bearer tok-example"}}}
			if err := stripAuthOnCrossOriginRedirect(nil)(req, via); err != nil {
				t.Fatalf("unexpected err: %v", err)
			}
			got := req.Header.Get("Authorization")
			if tt.wantKept && got == "" {
				t.Fatalf("Authorization was unexpectedly stripped for %s", tt.to)
			}
			if !tt.wantKept && got != "" {
				t.Fatalf("Authorization leaked to %s: %q", tt.to, got)
			}
		})
	}
}
