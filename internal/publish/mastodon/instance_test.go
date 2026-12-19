package mastodon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
)

type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (f *fakeClock) Now() time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.t
}

func (f *fakeClock) Add(d time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.t = f.t.Add(d)
}

func instanceServer(t *testing.T, h http.HandlerFunc) string {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return srv.URL
}

func accountFor(base string) publish.Account {
	settings, _ := json.Marshal(Settings{InstanceURL: base})
	creds, _ := json.Marshal(Credentials{AccessToken: accessToken})
	return publish.Account{Platform: "mastodon", Settings: settings, Credentials: creds}
}

func TestInstanceLimitsV2(t *testing.T) {
	var v2 atomic.Int32
	base := instanceServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v2/instance" {
			t.Errorf("unexpected %s", r.URL.Path)
			w.WriteHeader(404)
			return
		}
		if r.Header.Get("Authorization") != "" {
			t.Errorf("instance request must be anonymous")
		}
		v2.Add(1)
		_, _ = w.Write([]byte(`{"domain":"x","configuration":{"statuses":{"max_characters":1000,"characters_reserved_per_url":30}}}`))
	})
	c := New(Options{AllowInsecureHTTP: true})
	l, err := c.InstanceLimits(context.Background(), base+"/")
	if err != nil || l != (Limits{MaxCharacters: 1000, CharactersReservedPerURL: 30, Known: true}) {
		t.Fatalf("limits %+v err %v", l, err)
	}
	// Cached: same instance (other spelling) does not hit the server again.
	if _, err := c.InstanceLimits(context.Background(), strings.ToUpper(base)); err != nil {
		t.Fatal(err)
	}
	if v2.Load() != 1 {
		t.Fatalf("v2 calls = %d", v2.Load())
	}
}

func TestInstanceLimitsFallbackV1(t *testing.T) {
	tests := map[string]struct {
		v1   string
		want Limits
	}{
		"configuration":  {`{"configuration":{"statuses":{"max_characters":5000,"characters_reserved_per_url":23}}}`, Limits{5000, 23, true}},
		"max_toot_chars": {`{"max_toot_chars":800}`, Limits{800, LinkLength, true}},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			var mu sync.Mutex
			var paths []string
			base := instanceServer(t, func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				paths = append(paths, r.URL.Path)
				mu.Unlock()
				switch r.URL.Path {
				case "/api/v2/instance":
					w.WriteHeader(404)
					_, _ = w.Write([]byte(`{"error":"Not found"}`))
				case "/api/v1/instance":
					_, _ = w.Write([]byte(tt.v1))
				default:
					w.WriteHeader(404)
				}
			})
			c := New(Options{AllowInsecureHTTP: true})
			l, err := c.InstanceLimits(context.Background(), base)
			if err != nil || l != tt.want {
				t.Fatalf("limits %+v err %v", l, err)
			}
			mu.Lock()
			gotPaths := strings.Join(paths, ",")
			mu.Unlock()
			if gotPaths != "/api/v2/instance,/api/v1/instance" {
				t.Fatalf("paths %s", gotPaths)
			}
		})
	}
}

func TestInstanceLimitsDefaultsAndTTL(t *testing.T) {
	clock := &fakeClock{t: time.Unix(1_700_000_000, 0)}
	var calls atomic.Int32
	var up atomic.Bool
	base := instanceServer(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if !up.Load() {
			w.WriteHeader(404)
			return
		}
		if r.URL.Path == "/api/v2/instance" {
			// v2 without the configuration block falls through to v1.
			_, _ = w.Write([]byte(`{"domain":"x"}`))
			return
		}
		_, _ = w.Write([]byte(`{"configuration":{"statuses":{"max_characters":700}}}`))
	})
	c := New(Options{AllowInsecureHTTP: true, Now: clock.Now, InstanceTTL: time.Hour, InstanceFailureTTL: time.Minute})
	ctx := context.Background()

	l, err := c.InstanceLimits(ctx, base)
	if err != nil || l != DefaultLimits() || l.MaxCharacters != 500 || l.CharactersReservedPerURL != 23 || l.Known {
		t.Fatalf("limits %+v err %v", l, err)
	}
	if calls.Load() != 2 {
		t.Fatalf("calls = %d", calls.Load())
	}
	// The failure is cached for InstanceFailureTTL.
	up.Store(true)
	if l, _ := c.InstanceLimits(ctx, base); l.Known || calls.Load() != 2 {
		t.Fatalf("failure not cached: %+v calls %d", l, calls.Load())
	}
	clock.Add(time.Minute)
	l, _ = c.InstanceLimits(ctx, base)
	if l != (Limits{700, LinkLength, true}) || calls.Load() != 4 {
		t.Fatalf("limits %+v calls %d", l, calls.Load())
	}
	// Success is cached for InstanceTTL.
	clock.Add(59 * time.Minute)
	if _, _ = c.InstanceLimits(ctx, base); calls.Load() != 4 {
		t.Fatalf("calls = %d", calls.Load())
	}
	clock.Add(time.Minute)
	if _, _ = c.InstanceLimits(ctx, base); calls.Load() != 6 {
		t.Fatalf("calls = %d", calls.Load())
	}
}

func TestInstanceLimitsInvalidURL(t *testing.T) {
	c := New(Options{})
	if l, err := c.InstanceLimits(context.Background(), "http://insecure.example"); err == nil || l != DefaultLimits() {
		t.Fatalf("limits %+v err %v", l, err)
	}
}

func TestInstanceLimitsCanceledContextNotCached(t *testing.T) {
	var calls atomic.Int32
	base := instanceServer(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		_, _ = w.Write([]byte(`{"configuration":{"statuses":{"max_characters":900,"characters_reserved_per_url":23}}}`))
	})
	c := New(Options{AllowInsecureHTTP: true})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if l, _ := c.InstanceLimits(ctx, base); l.Known {
		t.Fatalf("limits %+v", l)
	}
	if l, _ := c.InstanceLimits(context.Background(), base); l.MaxCharacters != 900 {
		t.Fatalf("limits %+v", l)
	}
}

func TestValidateForUsesInstanceLimit(t *testing.T) {
	base := instanceServer(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"configuration":{"statuses":{"max_characters":1000,"characters_reserved_per_url":23}}}`))
	})
	c := New(Options{AllowInsecureHTTP: true})
	acc := accountFor(base)
	ctx := context.Background()
	pc := publish.PostContent{Text: strings.Repeat("a", 900)}

	if is := c.Validate(pc); len(is) != 1 || is[0].Code != publish.IssueTooLong {
		t.Fatalf("static Validate: %v", is)
	}
	if is := c.ValidateFor(ctx, acc, pc); len(is) != 0 {
		t.Fatalf("ValidateFor: %v", is)
	}
	if is := publish.ValidateFor(ctx, c, &acc, pc); len(is) != 0 {
		t.Fatalf("publish.ValidateFor: %v", is)
	}
	if is := publish.ValidateFor(ctx, c, nil, pc); len(is) != 1 {
		t.Fatalf("publish.ValidateFor without account: %v", is)
	}
	is := c.ValidateFor(ctx, acc, publish.PostContent{Text: strings.Repeat("a", 1001)})
	if len(is) != 1 || is[0].Code != publish.IssueTooLong || !strings.Contains(is[0].Message, "höchstens 1000") {
		t.Fatalf("ValidateFor too long: %v", is)
	}
	is = c.ValidateFor(ctx, acc, publish.PostContent{Text: "a", LinkURL: "javascript:alert(1)"})
	if len(is) != 1 || is[0].Code != publish.IssueLink {
		t.Fatalf("ValidateFor link: %v", is)
	}

	caps := publish.CapabilitiesFor(ctx, c, &acc)
	if caps.MaxLength != 1000 || caps.LinkLength != 23 || caps.DisplayName != "Mastodon" {
		t.Fatalf("caps %+v", caps)
	}
	// An account without instance URL gets the stock limits without I/O.
	if caps := c.CapabilitiesFor(ctx, publish.Account{}); caps.MaxLength != MaxLength {
		t.Fatalf("caps %+v", caps)
	}
}

func TestCapabilitiesExposeMaxLength(t *testing.T) {
	b, err := json.Marshal(New(Options{}).Capabilities())
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	if m["maxLength"] != float64(MaxLength) || m["linkLength"] != float64(LinkLength) {
		t.Fatalf("capabilities JSON %s", b)
	}
}

func TestPublishUsesInstanceLimit(t *testing.T) {
	var posted atomic.Int32
	base := instanceServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v2/instance":
			_, _ = w.Write([]byte(`{"configuration":{"statuses":{"max_characters":1000,"characters_reserved_per_url":23}}}`))
		case "/api/v1/statuses":
			posted.Add(1)
			_, _ = w.Write([]byte(`{"id":"1"}`))
		default:
			w.WriteHeader(404)
		}
	})
	c := New(Options{AllowInsecureHTTP: true})
	acc := accountFor(base)
	if _, err := c.Publish(context.Background(), acc, publish.PostContent{Text: strings.Repeat("a", 800)}, "k"); err != nil {
		t.Fatal(err)
	}
	_, err := c.Publish(context.Background(), acc, publish.PostContent{Text: strings.Repeat("a", 1001)}, "k2")
	if publish.ErrorCode(err) != publish.CodeInvalidContent || posted.Load() != 1 {
		t.Fatalf("err=%v posted=%d", err, posted.Load())
	}
}

// oauthInstance emulates the app and token endpoints of an instance.
type oauthInstance struct {
	apps        atomic.Int32
	rejectToken atomic.Bool
}

func (o *oauthInstance) handler(t *testing.T) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/apps":
			n := o.apps.Add(1)
			_, _ = w.Write([]byte(`{"client_id":"cid` + string(rune('0'+n)) + `","client_secret":"csecret"}`))
		case "/oauth/token":
			if o.rejectToken.Load() {
				w.WriteHeader(401)
				_, _ = w.Write([]byte(`{"error":"invalid_client"}`))
				return
			}
			_, _ = w.Write([]byte(`{"access_token":"tok"}`))
		case "/api/v1/accounts/verify_credentials":
			_, _ = w.Write([]byte(`{"id":"1","username":"u"}`))
		default:
			w.WriteHeader(404)
		}
	}
}

func clientID(t *testing.T, begin publish.OAuthBegin) string {
	t.Helper()
	u, err := url.Parse(begin.AuthorizeURL)
	if err != nil {
		t.Fatal(err)
	}
	return u.Query().Get("client_id")
}

func TestBeginOAuthReusesApp(t *testing.T) {
	inst := &oauthInstance{}
	base := instanceServer(t, inst.handler(t))
	store := NewMemoryAppStore()
	c := New(Options{AllowInsecureHTTP: true, Apps: store})
	ctx := context.Background()
	settings, _ := json.Marshal(Settings{InstanceURL: base})
	const r1, r2 = "https://zc.example/cb", "https://other.example/cb"

	b1, err := c.BeginOAuth(ctx, settings, r1, "s1")
	if err != nil {
		t.Fatal(err)
	}
	b2, err := c.BeginOAuth(ctx, settings, r1, "s2")
	if err != nil {
		t.Fatal(err)
	}
	if inst.apps.Load() != 1 || clientID(t, b1) != "cid1" || clientID(t, b2) != "cid1" {
		t.Fatalf("apps=%d ids %s %s", inst.apps.Load(), clientID(t, b1), clientID(t, b2))
	}
	var pending App
	_ = json.Unmarshal(b2.Pending, &pending)
	if pending.ClientID != "cid1" || pending.ClientSecret != "csecret" || pending.Scopes != DefaultScopes {
		t.Fatalf("pending %+v", pending)
	}
	if app, ok, _ := store.GetApp(ctx, base, r1); !ok || app.ClientID != "cid1" {
		t.Fatalf("store %+v %v", app, ok)
	}

	// Another redirect URI needs its own app.
	b3, err := c.BeginOAuth(ctx, settings, r2, "s3")
	if err != nil || clientID(t, b3) != "cid2" || inst.apps.Load() != 2 {
		t.Fatalf("err=%v id=%s apps=%d", err, clientID(t, b3), inst.apps.Load())
	}

	// A connector with other scopes does not reuse the app.
	c2 := New(Options{AllowInsecureHTTP: true, Apps: store, Scopes: "read write"})
	b4, err := c2.BeginOAuth(ctx, settings, r1, "s4")
	if err != nil || clientID(t, b4) != "cid3" {
		t.Fatalf("err=%v id=%s", err, clientID(t, b4))
	}
}

func TestBeginOAuthConcurrentRegistersOnce(t *testing.T) {
	inst := &oauthInstance{}
	base := instanceServer(t, inst.handler(t))
	c := New(Options{AllowInsecureHTTP: true})
	settings, _ := json.Marshal(Settings{InstanceURL: base})
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := c.BeginOAuth(context.Background(), settings, "https://zc.example/cb", "s"); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if inst.apps.Load() != 1 {
		t.Fatalf("apps = %d", inst.apps.Load())
	}
}

func TestCompleteOAuthForgetsRejectedApp(t *testing.T) {
	inst := &oauthInstance{}
	base := instanceServer(t, inst.handler(t))
	store := NewMemoryAppStore()
	c := New(Options{AllowInsecureHTTP: true, Apps: store})
	ctx := context.Background()
	settings, _ := json.Marshal(Settings{InstanceURL: base})
	const redirect = "https://zc.example/cb"

	begin, err := c.BeginOAuth(ctx, settings, redirect, "s")
	if err != nil {
		t.Fatal(err)
	}
	inst.rejectToken.Store(true)
	if _, err := c.CompleteOAuth(ctx, begin.Settings, begin.Pending, redirect, "code"); publish.ErrorCode(err) != publish.CodeAuth {
		t.Fatalf("got %v", err)
	}
	if _, ok, _ := store.GetApp(ctx, base, redirect); ok {
		t.Fatal("rejected app still cached")
	}
	inst.rejectToken.Store(false)
	begin, err = c.BeginOAuth(ctx, settings, redirect, "s")
	if err != nil || clientID(t, begin) != "cid2" {
		t.Fatalf("err=%v id=%s", err, clientID(t, begin))
	}
	if _, err := c.CompleteOAuth(ctx, begin.Settings, begin.Pending, redirect, "code"); err != nil {
		t.Fatal(err)
	}
	if app, ok, _ := store.GetApp(ctx, base, redirect); !ok || app.ClientID != "cid2" {
		t.Fatalf("store %+v %v", app, ok)
	}
}

type brokenStore struct{}

func (brokenStore) GetApp(context.Context, string, string) (App, bool, error) {
	return App{}, false, errors.New("db down")
}
func (brokenStore) PutApp(context.Context, string, string, App) error { return errors.New("db down") }
func (brokenStore) DeleteApp(context.Context, string, string) error   { return errors.New("db down") }

func TestBeginOAuthBrokenStoreStillConnects(t *testing.T) {
	inst := &oauthInstance{}
	base := instanceServer(t, inst.handler(t))
	c := New(Options{AllowInsecureHTTP: true, Apps: brokenStore{}})
	settings, _ := json.Marshal(Settings{InstanceURL: base})
	if _, err := c.BeginOAuth(context.Background(), settings, "https://zc.example/cb", "s"); err != nil {
		t.Fatal(err)
	}
}

func TestAppLocksRefCountCleanupAndForgetAppConcurrency(t *testing.T) {
	store := NewMemoryAppStore()
	c := New(Options{Apps: store})
	ctx := context.Background()
	const base, redir = "https://social.example", "https://zc.example/cb"
	app := App{ClientID: "c1", ClientSecret: "s1", Scopes: DefaultScopes}
	_ = store.PutApp(ctx, base, redir, app)

	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			if i%2 == 0 {
				c.forgetApp(ctx, base, redir, app)
			} else {
				_ = store.PutApp(ctx, base, redir, App{ClientID: fmt.Sprintf("c%d", i), ClientSecret: "s", Scopes: DefaultScopes})
			}
		}(i)
	}
	wg.Wait()
	c.appLocksMu.Lock()
	n := len(c.appLocks)
	c.appLocksMu.Unlock()
	if n != 0 {
		t.Fatalf("appLocks leaked %d entries", n)
	}
}

func TestLimitsCachePruneAndLRUBound(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	var lc limitsCache
	lc.put("expired", Limits{MaxCharacters: 1}, now.Add(-time.Second), now)
	for i := 0; i < maxLimitsEntries-1; i++ {
		lc.put(fmt.Sprintf("inst-%d", i), Limits{MaxCharacters: i}, now.Add(time.Hour), now)
	}
	// Touch inst-0 so inst-1 is LRU.
	if _, ok := lc.get("inst-0", now); !ok {
		t.Fatal("expected inst-0 hit")
	}
	// Adding inst-next prunes "expired" first, keeping inst-0 and inst-1.
	lc.put("inst-next", Limits{MaxCharacters: 999}, now.Add(time.Hour), now)
	if len(lc.entries) != maxLimitsEntries {
		t.Fatalf("len = %d, want %d", len(lc.entries), maxLimitsEntries)
	}
	if _, ok := lc.entries["expired"]; ok {
		t.Fatal("expired entry not pruned")
	}
	// Adding one more forces LRU eviction of inst-1.
	lc.put("inst-overflow", Limits{MaxCharacters: 1000}, now.Add(time.Hour), now)
	if len(lc.entries) != maxLimitsEntries {
		t.Fatalf("len after overflow = %d, want %d", len(lc.entries), maxLimitsEntries)
	}
	if _, ok := lc.entries["inst-1"]; ok {
		t.Fatal("LRU entry inst-1 was not evicted")
	}
	if _, ok := lc.entries["inst-0"]; !ok {
		t.Fatal("recently used entry inst-0 was evicted")
	}
}

func TestMemoryAppStoreLRUBound(t *testing.T) {
	store := NewMemoryAppStore()
	ctx := context.Background()
	for i := 0; i < maxMemoryApps; i++ {
		_ = store.PutApp(ctx, fmt.Sprintf("https://m-%d.example", i), "https://cb", App{ClientID: fmt.Sprintf("c-%d", i)})
	}
	// Touch m-0 so m-1 becomes LRU.
	if _, ok, _ := store.GetApp(ctx, "https://m-0.example", "https://cb"); !ok {
		t.Fatal("expected m-0 hit")
	}
	_ = store.PutApp(ctx, "https://m-new.example", "https://cb", App{ClientID: "c-new"})
	if len(store.apps) != maxMemoryApps {
		t.Fatalf("len = %d, want %d", len(store.apps), maxMemoryApps)
	}
	if _, ok, _ := store.GetApp(ctx, "https://m-1.example", "https://cb"); ok {
		t.Fatal("LRU app m-1 was not evicted")
	}
	if _, ok, _ := store.GetApp(ctx, "https://m-0.example", "https://cb"); !ok {
		t.Fatal("recently used app m-0 was evicted")
	}
}
