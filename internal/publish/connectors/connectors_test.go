package connectors

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish/bluesky"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish/linkedin"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish/meta"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish/reddit"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish/x"
)

// recorder is a transport that answers every request itself (no network)
// and remembers what was sent.
type recorder struct {
	mu   sync.Mutex
	reqs []recorded
	// answer returns status and body for a request; nil answers 400 {}.
	answer func(r *http.Request) (int, string)
}

type recorded struct {
	host, path string
	form       url.Values
}

func (rt *recorder) RoundTrip(r *http.Request) (*http.Response, error) {
	var body []byte
	if r.Body != nil {
		body, _ = io.ReadAll(r.Body)
		r.Body.Close()
	}
	form, _ := url.ParseQuery(string(body))
	rt.mu.Lock()
	rt.reqs = append(rt.reqs, recorded{host: r.URL.Host, path: r.URL.Path, form: form})
	rt.mu.Unlock()
	status, out := http.StatusBadRequest, `{}`
	if rt.answer != nil {
		status, out = rt.answer(r)
	}
	return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": {"application/json"}},
		Body: io.NopCloser(strings.NewReader(out)), Request: r}, nil
}

func (rt *recorder) hosts() []string {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	var out []string
	for _, r := range rt.reqs {
		out = append(out, r.host)
	}
	return out
}

func (rt *recorder) find(host, path string) (recorded, bool) {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	for _, r := range rt.reqs {
		if r.host == host && r.path == path {
			return r, true
		}
	}
	return recorded{}, false
}

func TestNewRegistryRegistersEveryBuiltinConnector(t *testing.T) {
	reg := NewRegistry(Options{})
	got := reg.Platforms()
	slices.Sort(got)
	want := []string{"bluesky", "discord", "linkedin", "mastodon", "meta", "reddit", "x"}
	if !slices.Equal(got, want) {
		t.Fatalf("platforms = %v, want %v", got, want)
	}
	for _, p := range []string{"linkedin", "mastodon", "meta", "reddit", "x"} {
		if _, ok := reg.OAuth(p); !ok {
			t.Errorf("%s is not an OAuth connector", p)
		}
	}
	if _, ok := reg.AppPassword("bluesky"); !ok {
		t.Error("bluesky is not an app password connector")
	}
	if _, ok := reg.OAuth("discord"); ok {
		t.Error("discord must not be an OAuth connector")
	}
	auth := map[string]publish.AuthKind{}
	for _, info := range reg.Info() {
		auth[info.ID] = info.Auth
		if info.DisplayName == "" {
			t.Errorf("%s has no display name", info.ID)
		}
	}
	if auth["discord"] != publish.AuthWebhook || auth["bluesky"] != publish.AuthAppPassword || auth["x"] != publish.AuthOAuth {
		t.Errorf("auth kinds = %v", auth)
	}
}

// The shared HTTP client must reach every connector that takes a
// *publish.HTTP and leaves it unset: discord, mastodon, bluesky, linkedin
// and x.
func TestNewRegistrySharesHTTPClient(t *testing.T) {
	rt := &recorder{answer: func(r *http.Request) (int, string) {
		switch r.URL.Path {
		case "/api/v1/apps":
			return 200, `{"client_id":"cid","client_secret":"csec"}`
		}
		return 400, `{}`
	}}
	clientCfg := func(context.Context) (linkedin.ClientConfig, error) {
		return linkedin.ClientConfig{ClientID: "li", ClientSecret: "li-sec"}, nil
	}
	reg := NewRegistry(Options{
		HTTP:     publish.NewHTTP(publish.HTTPOptions{Transport: rt}),
		Website:  "https://zenitcast.example",
		LinkedIn: linkedin.Options{Client: clientCfg},
		X:        x.Options{ClientID: "xid", ClientSecret: "xsec"},
	})
	ctx := context.Background()

	discord, _ := reg.Get("discord")
	_, _ = discord.Publish(ctx, publish.Account{Platform: "discord",
		Credentials: json.RawMessage(`{"webhookUrl":"https://discord.com/api/webhooks/1/tok"}`)},
		publish.PostContent{Text: "hello"}, "k")

	mastodon, _ := reg.OAuth("mastodon")
	if _, err := mastodon.BeginOAuth(ctx, json.RawMessage(`{"instanceUrl":"https://social.example"}`),
		"https://zenitcast.example/cb", "state"); err != nil {
		t.Fatalf("mastodon BeginOAuth: %v", err)
	}

	bsky, _ := reg.AppPassword("bluesky")
	_, _ = bsky.Connect(ctx, nil, "user.bsky.social", "app-pass")

	li, _ := reg.OAuth("linkedin")
	_, _ = li.CompleteOAuth(ctx, nil, nil, "https://zenitcast.example/cb", "code")

	xc, _ := reg.OAuth("x")
	_, _ = xc.CompleteOAuth(ctx, nil, json.RawMessage(`{"codeVerifier":"v"}`), "https://zenitcast.example/cb", "code")

	hosts := rt.hosts()
	for _, h := range []string{"discord.com", "social.example", "bsky.social", "www.linkedin.com", "api.x.com"} {
		found := false
		for _, got := range hosts {
			found = found || got == h || strings.HasSuffix(got, "."+h)
		}
		if !found {
			t.Errorf("no request to %s through the shared client (saw %v)", h, hosts)
		}
	}

	// Mastodon registers the app with the default client name and the
	// configured website.
	app, ok := rt.find("social.example", "/api/v1/apps")
	if !ok {
		t.Fatal("mastodon app registration not seen")
	}
	if app.form.Get("client_name") != "ZenitCast" || app.form.Get("website") != "https://zenitcast.example" {
		t.Errorf("mastodon app form = %v", app.form)
	}
}

func TestNewRegistryClientNameAndOwnHTTP(t *testing.T) {
	shared := &recorder{answer: func(*http.Request) (int, string) {
		return 200, `{"client_id":"cid","client_secret":"csec"}`
	}}
	own := &recorder{}
	reg := NewRegistry(Options{
		HTTP:       publish.NewHTTP(publish.HTTPOptions{Transport: shared}),
		ClientName: "Custom Name",
		Bluesky:    bluesky.Options{HTTP: publish.NewHTTP(publish.HTTPOptions{Transport: own})},
	})
	ctx := context.Background()

	mastodon, _ := reg.OAuth("mastodon")
	if _, err := mastodon.BeginOAuth(ctx, json.RawMessage(`{"instanceUrl":"https://social.example"}`),
		"https://zenitcast.example/cb", "state"); err != nil {
		t.Fatalf("mastodon BeginOAuth: %v", err)
	}
	app, ok := shared.find("social.example", "/api/v1/apps")
	if !ok || app.form.Get("client_name") != "Custom Name" || app.form.Has("website") {
		t.Errorf("mastodon app registration = %+v (seen %v)", app, ok)
	}

	// A connector's own HTTP client is kept, not replaced by the shared one.
	bsky, _ := reg.AppPassword("bluesky")
	_, _ = bsky.Connect(ctx, nil, "user.bsky.social", "app-pass")
	if len(own.hosts()) == 0 {
		t.Error("bluesky did not use its own HTTP client")
	}
	for _, h := range shared.hosts() {
		if strings.Contains(h, "bsky") {
			t.Errorf("bluesky request went through the shared client: %v", shared.hosts())
		}
	}
}

func TestNewRegistryPropagatesHTTPOptionsToRedditAndMeta(t *testing.T) {
	shared := &recorder{}
	reg := NewRegistry(Options{
		HTTP:   publish.NewHTTP(publish.HTTPOptions{Transport: shared}),
		Reddit: reddit.Options{ClientID: "rid", ClientSecret: "rsec"},
		Meta:   meta.Options{ClientID: "mid", ClientSecret: "msec"},
	})
	ctx := context.Background()

	rc, _ := reg.OAuth("reddit")
	_, _ = rc.CompleteOAuth(ctx, json.RawMessage(`{"userAgent":"ua"}`), nil, "https://zenitcast.example/cb", "code")

	mc, _ := reg.OAuth("meta")
	_, _ = mc.CompleteOAuth(ctx, nil, nil, "https://zenitcast.example/cb", "code")

	hosts := shared.hosts()
	for _, want := range []string{"www.reddit.com", "graph.facebook.com"} {
		found := false
		for _, got := range hosts {
			if got == want || strings.HasSuffix(got, "."+want) {
				found = true
			}
		}
		if !found {
			t.Errorf("no request to %s through shared HTTPOptions (saw %v)", want, hosts)
		}
	}
}

func TestNewRegistryPreservesCustomRedditAndMetaHTTPOptions(t *testing.T) {
	shared := &recorder{}
	redditOwn := &recorder{}
	metaOwn := &recorder{}
	reg := NewRegistry(Options{
		HTTP:   publish.NewHTTP(publish.HTTPOptions{Transport: shared}),
		Reddit: reddit.Options{HTTP: publish.HTTPOptions{Transport: redditOwn}, ClientID: "rid", ClientSecret: "rsec"},
		Meta:   meta.Options{HTTPOptions: publish.HTTPOptions{Transport: metaOwn}, ClientID: "mid", ClientSecret: "msec"},
	})
	ctx := context.Background()

	rc, _ := reg.OAuth("reddit")
	_, _ = rc.CompleteOAuth(ctx, json.RawMessage(`{"userAgent":"ua"}`), nil, "https://zenitcast.example/cb", "code")

	mc, _ := reg.OAuth("meta")
	_, _ = mc.CompleteOAuth(ctx, nil, nil, "https://zenitcast.example/cb", "code")

	if len(redditOwn.hosts()) == 0 {
		t.Error("reddit did not use its own HTTPOptions")
	}
	if len(metaOwn.hosts()) == 0 {
		t.Error("meta did not use its own HTTPOptions")
	}
	if len(shared.hosts()) != 0 {
		t.Errorf("expected no requests on shared transport, saw %v", shared.hosts())
	}
}
