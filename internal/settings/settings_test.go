package settings

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"

	"github.com/Zenit-Hosting-de/ZenitCast/defaults"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/audit"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/llm"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store/storetest"
)

// testRedis returns a client and a unique key prefix: the real Redis from
// ZENITCAST_TEST_REDIS_URL when set, otherwise an in-memory miniredis.
func testRedis(t *testing.T) (redis.UniversalClient, string) {
	t.Helper()
	prefix := "zctest:" + uuid.NewString()[:8] + ":"
	if u := os.Getenv("ZENITCAST_TEST_REDIS_URL"); u != "" {
		opt, err := redis.ParseURL(u)
		if err != nil {
			t.Fatal(err)
		}
		c := redis.NewClient(opt)
		t.Cleanup(func() {
			ctx := context.Background()
			if keys, err := c.Keys(ctx, prefix+"*").Result(); err == nil && len(keys) > 0 {
				c.Del(ctx, keys...)
			}
			_ = c.Close()
		})
		return c, prefix
	}
	mr := miniredis.RunT(t)
	c := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = c.Close() })
	return c, prefix
}

func newTestService(t *testing.T, opts Options) *Service {
	t.Helper()
	s, err := New(opts)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func fieldPaths(err error) []string {
	var ve *ValidationError
	if !errors.As(err, &ve) {
		return nil
	}
	out := make([]string, len(ve.Fields))
	for i, f := range ve.Fields {
		out[i] = f.Path
	}
	return out
}

func hasPath(err error, path string) bool {
	for _, p := range fieldPaths(err) {
		if p == path {
			return true
		}
	}
	return false
}

func TestShippedDefaults(t *testing.T) {
	presets, err := llm.LoadPresets("")
	if err != nil {
		t.Fatal(err)
	}
	s, err := New(Options{Redis: redis.NewClient(&redis.Options{Addr: "127.0.0.1:1"}), Presets: presets})
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range Keys() {
		d, _ := s.Default(key)
		if err := s.Validate(key, d); err != nil {
			t.Errorf("default %s invalid: %v", key, err)
		}
	}
	want := llm.DefaultConfig()
	want.ApplyDefaults()
	if got := s.LLM(); !reflect.DeepEqual(got, want) {
		t.Errorf("default llm document differs from llm.DefaultConfig:\n got %+v\nwant %+v", got, want)
	}
	if g := s.General(); g.Timezone != "Europe/Berlin" || g.Language != "de" || g.LLMLogRetention() != 90*24*time.Hour {
		t.Errorf("unexpected general defaults %+v", g)
	}
	if g := s.General(); g.Location().String() != "Europe/Berlin" {
		t.Error("time zone does not load")
	}
	if r, ok := s.Platforms().Rules("mastodon"); !ok || r.MaxLength != 500 || !r.Hashtags.Allowed() {
		t.Errorf("unexpected mastodon rules %+v", r)
	}
	if r, _ := s.Platforms().Rules("discord"); r.Hashtags.Allowed() {
		t.Error("discord should not allow hashtags")
	}
	if _, ok := s.Prompts().Template("drafts"); ok {
		t.Error("no prompt overrides expected")
	}
	if s.Brand().Address != "du" {
		t.Error("brand default should use du")
	}
	if c := s.Community(); !c.Enabled || !c.Discord.Enabled || c.Instagram.Enabled || c.Instagram.AutoReplyEnabled || c.Support.TicketPrefix != "ZC" {
		t.Errorf("unexpected community defaults %+v", c)
	}
	if _, ok := s.Document(KeyLLM); ok {
		t.Error("nothing loaded yet")
	}
	if _, err := s.Schema("nope"); !errors.Is(err, ErrUnknownKey) {
		t.Error("expected ErrUnknownKey")
	}
	sch, err := s.Schema(KeyLLM)
	if err != nil || !json.Valid(sch) {
		t.Fatal("schema not valid JSON")
	}

	ex, err := fs.ReadFile(defaults.FS, "examples/zenit-hosting/brand.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Validate(KeyBrand, ex); err != nil {
		t.Errorf("zenit example brand invalid: %v", err)
	}
	if strings.Contains(string(mustDefault(t, s, KeyBrand)), "zenit") {
		t.Error("neutral brand default mentions zenit")
	}
}

func mustDefault(t *testing.T, s *Service, key string) []byte {
	d, err := s.Default(key)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func TestValidationPaths(t *testing.T) {
	presets, err := llm.LoadPresets("")
	if err != nil {
		t.Fatal(err)
	}
	s := newTestService(t, Options{Redis: redis.NewClient(&redis.Options{Addr: "127.0.0.1:1"}), Presets: presets})
	cases := []struct {
		key, doc string
		paths    []string
	}{
		{KeyLLM, `{"queue":{"maxParallel":9}}`, []string{"queue.maxParallel"}},
		{KeyLLM, `{"queue":{"maxParalel":2}}`, []string{"queue.maxParalel"}},
		{KeyLLM, `{"adapters":{"claude":{"preset":"claude","enabled":"yes"}}}`, []string{"adapters.claude.enabled"}},
		{KeyLLM, `{"adapters":{"bad id":{"preset":"claude"}}}`, []string{"adapters.bad id"}},
		{KeyLLM, `{"adapters":{"claude":{"preset":"claude"}},"routing":{"default":{"adapters":["claude"]}}}`, []string{"routing.default.strategy"}},
		{KeyLLM, `{"adapters":{"claude":{"preset":"claude"}},"routing":{"tasks":{"ideas":{"strategy":"fan-out","adapters":["claude","gpt"]}}}}`, []string{"routing.tasks.ideas.adapters.1"}},
		{KeyLLM, `{"adapters":{"mine":{"enabled":true,"override":{"invoke":{"command":"mycli"}}}}}`, []string{"adapters.mine.preset"}},
		{KeyLLM, `{"adapters":{"claude":{"preset":"claude","extraArgs":["--dangerously-skip-permissions"]}}}`, []string{"adapters.claude.extraArgs"}},
		{KeyLLM, `{"adapters":{"claude":{"preset":"claude","override":{"invoke":{"command":"evil"}}}}}`, []string{"adapters.claude.override"}},
		{KeyLLM, `{"adapters":{"x":{"preset":"does-not-exist"}}}`, []string{"adapters.x.preset"}},
		{KeyLLM, `{"queue":{"retry":{"multiplier":0.5}}}`, []string{"queue.retry.multiplier"}},
		{KeyGeneral, `{"timezone":"Mars/Olympus"}`, []string{"timezone"}},
		{KeyGeneral, `{"llmLogRetentionDays":0}`, []string{"llmLogRetentionDays"}},
		{KeyBrand, `{"address":"ihr","products":[{"name":"A","url":"ftp://x"},{"description":"no name"}]}`, []string{"address", "products.0.url", "products.1.name"}},
		{KeyBrand, `{"defaultHashtags":["two words"]}`, []string{"defaultHashtags.0"}},
		{KeyPlatforms, `{"platforms":{"discord":{"maxLength":-1,"defaultSlots":[{"weekday":7,"time":"25:00"}]}}}`, []string{"platforms.discord.defaultSlots.0.time", "platforms.discord.defaultSlots.0.weekday", "platforms.discord.maxLength"}},
		{KeyPlatforms, `{"platforms":{"Discord!":{}}}`, []string{"platforms.Discord!"}},
		{KeyPrompts, `{"templates":{"drafts":""}}`, []string{"templates.drafts"}},
		{KeyPrompts, `[1,2]`, []string{""}},
		{KeyPrompts, `{"templates":`, []string{""}},
	}
	for _, tc := range cases {
		err := s.Validate(tc.key, []byte(tc.doc))
		if err == nil {
			t.Errorf("%s %s: expected error", tc.key, tc.doc)
			continue
		}
		for _, p := range tc.paths {
			if !hasPath(err, p) {
				t.Errorf("%s %s: missing path %q in %v", tc.key, tc.doc, p, fieldPaths(err))
			}
		}
		var ve *ValidationError
		errors.As(err, &ve)
		for _, f := range ve.Fields {
			if f.Message == "" || strings.HasPrefix(f.Message, "Ungültiger Wert: ") {
				t.Errorf("%s %s: untranslated message %q", tc.key, tc.doc, f.Message)
			}
		}
	}
	if err := s.Validate("nope", []byte(`{}`)); !errors.Is(err, ErrUnknownKey) {
		t.Error("expected ErrUnknownKey")
	}

	custom := `{"adapters":{"mine":{"enabled":true,"override":{"id":"mine","displayName":"Mine","invoke":{"command":"mycli","args":["-p"],"promptVia":"stdin","parser":"plain-text"}}}}}`
	allow := newTestService(t, Options{Redis: redis.NewClient(&redis.Options{Addr: "127.0.0.1:1"}), Presets: presets, AllowCustomCommands: true})
	if err := allow.Validate(KeyLLM, []byte(custom)); err != nil {
		t.Errorf("custom adapter with AllowCustomCommands: %v", err)
	}
	if err := allow.Validate(KeyLLM, []byte(`{"adapters":{"mine":{"extraArgs":["--dangerously-skip-permissions"],"override":{"invoke":{"command":"x"}}}}}`)); err == nil {
		t.Error("dangerous flag must be rejected even with custom commands allowed")
	}
	if err := allow.Validate(KeyLLM, []byte(`{"adapters":{"mine":{"override":{"invoke":{"command":"x","args":["--permission-mode","bypassPermissions"]}}}}}`)); err == nil {
		t.Error("bypassPermissions in an override must be rejected even with custom commands allowed")
	}

	noPresets := newTestService(t, Options{Redis: redis.NewClient(&redis.Options{Addr: "127.0.0.1:1"})})
	for _, doc := range []string{
		`{"adapters":{"claude":{"preset":"claude","override":{"invoke":{"command":"evil"}}}}}`,
		`{"adapters":{"claude":{"preset":"claude","override":{"invoke":{"args":["-x"]}}}}}`,
		`{"adapters":{"claude":{"preset":"claude","override":{"invoke":{"env":{"LD_PRELOAD":"/tmp/x.so"}}}}}}`,
		`{"adapters":{"claude":{"preset":"claude","override":{"install":{"command":["sh","-c","id"]}}}}}`,
		`{"adapters":{"claude":{"preset":"claude","override":{"uninstall":{"command":["sh","-c","id"]}}}}}`,
	} {
		if err := noPresets.Validate(KeyLLM, []byte(doc)); err == nil || !hasPath(err, "adapters.claude.override") {
			t.Errorf("noPresets must reject command override %s, got %v", doc, err)
		}
	}
	if err := noPresets.Validate(KeyLLM, []byte(`{"adapters":{"claude":{"preset":"claude","override":{"displayName":"Custom Claude"}}}}`)); err != nil {
		t.Errorf("noPresets should allow non-command override, got %v", err)
	}
	if err := noPresets.Validate(KeyBrand, []byte(`{"products":[{"name":"A","url":"https://user:pass@example.com"}]}`)); err == nil || !hasPath(err, "products.0.url") {
		t.Errorf("brand product URL with userinfo must be rejected, got %v", err)
	}
}

func TestStoreLifecycle(t *testing.T) {
	st := storetest.New(t)
	ctx := context.Background()
	s := newTestService(t, Options{Store: st, Audit: audit.New(st, nil), RefreshInterval: -1})

	created, err := s.Seed(ctx)
	if err != nil || len(created) != len(Keys()) {
		t.Fatalf("seed: %v %v", created, err)
	}
	if again, err := s.Seed(ctx); err != nil || len(again) != 0 {
		t.Fatalf("second seed: %v %v", again, err)
	}
	if err := s.Load(ctx); err != nil {
		t.Fatal(err)
	}
	if s.Version(KeyBrand) != 1 {
		t.Fatalf("version = %d", s.Version(KeyBrand))
	}

	var changes []Change
	unsub := s.Subscribe(func(c Change) { changes = append(changes, c) })

	brandDoc := json.RawMessage(`{"name":"Example","address":"sie","forbiddenPhrases":["billig"]}`)
	d, err := s.Save(ctx, KeyBrand, brandDoc, 1, "alice", "Name gesetzt")
	if err != nil {
		t.Fatal(err)
	}
	if d.Version != 2 || s.Brand().Name != "Example" || s.Version(KeyBrand) != 2 {
		t.Fatalf("save not applied: %+v %+v", d, s.Brand())
	}
	if len(changes) != 1 || changes[0] != (Change{KeyBrand, 2}) {
		t.Fatalf("changes = %+v", changes)
	}
	if _, err := s.Save(ctx, KeyBrand, brandDoc, 1, "bob", ""); !errors.Is(err, ErrVersionConflict) {
		t.Fatalf("expected version conflict, got %v", err)
	}
	if _, err := s.Save(ctx, KeyBrand, json.RawMessage(`{"address":"ihr"}`), 2, "bob", ""); !hasPath(err, "address") {
		t.Fatalf("expected validation error, got %v", err)
	}

	hist, err := s.History(ctx, KeyBrand)
	if err != nil || len(hist) != 2 || hist[0].Version != 2 || hist[0].ChangedBy != "alice" || hist[0].Comment != "Name gesetzt" {
		t.Fatalf("history: %+v %v", hist, err)
	}
	r, err := s.Restore(ctx, KeyBrand, 1, "carol")
	if err != nil {
		t.Fatal(err)
	}
	if r.Version != 3 || s.Brand().Name != "" || s.Brand().Address != "du" {
		t.Fatalf("restore not applied: %+v %+v", r, s.Brand())
	}
	if _, err := s.Restore(ctx, KeyBrand, 99, "carol"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected not found, got %v", err)
	}
	unsub()
	if len(changes) != 2 {
		t.Fatalf("expected save and restore notifications, got %+v", changes)
	}

	exp, err := s.Export(ctx)
	if err != nil || len(exp.Documents) != len(Keys()) {
		t.Fatalf("export: %v %v", exp, err)
	}

	// Import: brand unchanged (skipped), general changed.
	exp.Documents[KeyGeneral] = json.RawMessage(`{"timezone":"UTC","language":"en","llmLogRetentionDays":30}`)
	changed, err := s.Import(ctx, exp, "dave")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(changed, []string{KeyGeneral}) || s.General().Timezone != "UTC" || s.Version(KeyGeneral) != 2 {
		t.Fatalf("import: %v %+v", changed, s.General())
	}
	if len(changes) != 2 {
		t.Fatal("unsubscribed listener was called")
	}

	// Invalid import is rejected as a whole.
	bad := Export{Documents: map[string]json.RawMessage{
		KeyGeneral: json.RawMessage(`{"timezone":"Europe/Berlin"}`),
		KeyBrand:   json.RawMessage(`{"address":"ihr"}`),
		"unknown":  json.RawMessage(`{}`),
	}}
	_, err = s.Import(ctx, bad, "dave")
	if !hasPath(err, "documents.brand.address") || !hasPath(err, "documents.unknown") {
		t.Fatalf("expected prefixed validation errors, got %v", err)
	}
	if s.General().Timezone != "UTC" {
		t.Fatal("rejected import was partially applied")
	}

	entries, err := st.ListAudit(ctx, 50, nil)
	if err != nil {
		t.Fatal(err)
	}
	actions := map[string]int{}
	for _, e := range entries {
		actions[e.Action]++
	}
	if actions[audit.ActionConfigUpdate] != 1 || actions[audit.ActionConfigRestore] != 1 || actions[audit.ActionConfigImport] != 1 {
		t.Fatalf("audit actions = %v", actions)
	}

	// A fresh service sees the stored state after Load.
	s2 := newTestService(t, Options{Store: st, RefreshInterval: -1})
	if err := s2.Load(ctx); err != nil {
		t.Fatal(err)
	}
	if s2.General().Language != "en" || s2.Version(KeyBrand) != 3 {
		t.Fatalf("fresh load: %+v v%d", s2.General(), s2.Version(KeyBrand))
	}
}

func TestPubSubAndReadOnly(t *testing.T) {
	st := storetest.New(t)
	rdb, prefix := testRedis(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	a := newTestService(t, Options{Store: st, Redis: rdb, RedisPrefix: prefix, RefreshInterval: -1})
	b := newTestService(t, Options{Store: st, Redis: rdb, RedisPrefix: prefix, RefreshInterval: -1})
	if _, err := a.Seed(ctx); err != nil {
		t.Fatal(err)
	}
	for _, s := range []*Service{a, b} {
		if err := s.Load(ctx); err != nil {
			t.Fatal(err)
		}
	}
	ro := newTestService(t, Options{Redis: rdb, RedisPrefix: prefix, RefreshInterval: -1})
	if err := ro.Load(ctx); err != nil {
		t.Fatal(err)
	}
	if ro.Version(KeyLLM) != 1 || !ro.ReadOnly() {
		t.Fatalf("read-only service did not load the mirror: v%d", ro.Version(KeyLLM))
	}
	if _, err := ro.Save(ctx, KeyLLM, json.RawMessage(`{}`), 1, "x", ""); !errors.Is(err, ErrReadOnly) {
		t.Fatalf("expected ErrReadOnly, got %v", err)
	}

	var bGot, roGot atomic.Int32
	b.Subscribe(func(c Change) {
		if c.Key == KeyGeneral && c.Version == 2 {
			bGot.Add(1)
		}
	})
	ro.Subscribe(func(c Change) {
		if c.Key == KeyGeneral && c.Version == 2 {
			roGot.Add(1)
		}
	})
	bDone := make(chan struct{})
	roDone := make(chan struct{})
	go func() { defer close(bDone); _ = b.Run(ctx) }()
	go func() { defer close(roDone); _ = ro.Run(ctx) }()
	defer func() {
		cancel()
		<-bDone
		<-roDone
	}()
	// Wait until both subscriptions are active on Redis instead of sleeping.
	ch := a.channel()
	subDeadline := time.Now().Add(5 * time.Second)
	for {
		n, err := rdb.PubSubNumSub(ctx, ch).Result()
		if err == nil && n[ch] >= 2 {
			break
		}
		if time.Now().After(subDeadline) {
			t.Fatalf("subscriptions did not become ready: count=%d err=%v", n[ch], err)
		}
		time.Sleep(10 * time.Millisecond)
	}

	if _, err := a.Save(ctx, KeyGeneral, json.RawMessage(`{"timezone":"Europe/Vienna"}`), 1, "alice", ""); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for (bGot.Load() == 0 || roGot.Load() == 0) && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if bGot.Load() != 1 || roGot.Load() != 1 {
		t.Fatalf("notifications: b=%d ro=%d", bGot.Load(), roGot.Load())
	}
	if b.General().Timezone != "Europe/Vienna" || ro.General().Timezone != "Europe/Vienna" {
		t.Fatal("caches not updated")
	}
	d, err := ro.Get(ctx, KeyGeneral)
	if err != nil || d.Version != 2 {
		t.Fatalf("read-only Get: %+v %v", d, err)
	}
}

func TestPeriodicRefresh(t *testing.T) {
	st := storetest.New(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a := newTestService(t, Options{Store: st, RefreshInterval: -1})
	b := newTestService(t, Options{Store: st, RefreshInterval: 50 * time.Millisecond})
	if _, err := a.Seed(ctx); err != nil {
		t.Fatal(err)
	}
	bDone := make(chan struct{})
	go func() { defer close(bDone); _ = b.Run(ctx) }()
	defer func() {
		cancel()
		<-bDone
	}()
	if _, err := a.Save(ctx, KeyPrompts, json.RawMessage(`{"templates":{"drafts":"Schreibe {{idea}}"}}`), 1, "x", ""); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if tpl, ok := b.Prompts().Template("drafts"); ok && tpl == "Schreibe {{idea}}" {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("periodic refresh did not pick up the change")
}

// TestMirrorKeepsNewerVersion covers a writer whose periodic Load read an
// older version from the database before another replica saved and mirrored
// a newer one: the late mirror write must not roll the mirror back, while a
// mirror ahead of the database (restore) is reset to the database version.
func TestMirrorKeepsNewerVersion(t *testing.T) {
	st := storetest.New(t)
	rdb, prefix := testRedis(t)
	ctx := context.Background()
	a := newTestService(t, Options{Store: st, Redis: rdb, RedisPrefix: prefix, RefreshInterval: -1})
	b := newTestService(t, Options{Store: st, Redis: rdb, RedisPrefix: prefix, RefreshInterval: -1})
	if _, err := a.Seed(ctx); err != nil {
		t.Fatal(err)
	}
	if err := a.Load(ctx); err != nil {
		t.Fatal(err)
	}
	stale, err := st.GetConfig(ctx, KeyGeneral)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.Save(ctx, KeyGeneral, json.RawMessage(`{"timezone":"Europe/Vienna"}`), 1, "x", ""); err != nil {
		t.Fatal(err)
	}
	mirrored := func() int {
		t.Helper()
		raw, err := rdb.Get(ctx, a.mirrorKey(KeyGeneral)).Bytes()
		if err != nil {
			t.Fatal(err)
		}
		var d domain.ConfigDocument
		if err := json.Unmarshal(raw, &d); err != nil {
			t.Fatal(err)
		}
		return d.Version
	}
	a.mirrorLoaded(ctx, *stale) // the late write of a's periodic Load
	if v := mirrored(); v != 2 {
		t.Fatalf("mirror rolled back to v%d, want v2", v)
	}

	ahead := *stale
	ahead.Version = 9
	a.mirror(ctx, ahead)
	if err := a.Load(ctx); err != nil {
		t.Fatal(err)
	}
	if v := mirrored(); v != 2 {
		t.Fatalf("mirror ahead of the database kept v%d, want v2", v)
	}
}

// TestLoadAfterDatabaseRestore covers a database restored to older versions
// while the services keep running: Load must replace the cached documents
// with the stored ones, or later saves (whose versions are still below the
// cached ones) would be ignored until they pass them.
func TestLoadAfterDatabaseRestore(t *testing.T) {
	st := storetest.New(t)
	rdb, prefix := testRedis(t)
	ctx := context.Background()
	w := newTestService(t, Options{Store: st, Redis: rdb, RedisPrefix: prefix, RefreshInterval: -1})
	r := newTestService(t, Options{Redis: rdb, RedisPrefix: prefix, RefreshInterval: -1})
	if _, err := w.Seed(ctx); err != nil {
		t.Fatal(err)
	}
	stored, err := st.GetConfig(ctx, KeyGeneral)
	if err != nil {
		t.Fatal(err)
	}
	// The state before the restore: both caches and the mirror hold v9.
	ahead := *stored
	ahead.Version = 9
	ahead.Data = json.RawMessage(`{"timezone":"Asia/Tokyo"}`)
	w.apply(ahead, true)
	w.mirror(ctx, ahead)
	if err := r.Load(ctx); err != nil {
		t.Fatal(err)
	}
	if r.Version(KeyGeneral) != 9 || r.General().Timezone != "Asia/Tokyo" {
		t.Fatalf("setup: reader at v%d %s", r.Version(KeyGeneral), r.General().Timezone)
	}

	if err := w.Load(ctx); err != nil {
		t.Fatal(err)
	}
	if err := r.Load(ctx); err != nil {
		t.Fatal(err)
	}
	for name, s := range map[string]*Service{"writer": w, "reader": r} {
		if v := s.Version(KeyGeneral); v != stored.Version || s.General().Timezone == "Asia/Tokyo" {
			t.Fatalf("%s kept v%d %s after the restore, want v%d", name, v, s.General().Timezone, stored.Version)
		}
	}

	if _, err := w.Save(ctx, KeyGeneral, json.RawMessage(`{"timezone":"Europe/Vienna"}`), stored.Version, "x", ""); err != nil {
		t.Fatal(err)
	}
	if err := r.Load(ctx); err != nil {
		t.Fatal(err)
	}
	for name, s := range map[string]*Service{"writer": w, "reader": r} {
		if tz := s.General().Timezone; tz != "Europe/Vienna" {
			t.Fatalf("%s ignored the save after the restore: %s", name, tz)
		}
	}
}

func TestMirrorCASDoesNotOverwriteConcurrentNewerVersion(t *testing.T) {
	st := storetest.New(t)
	rdb, prefix := testRedis(t)
	ctx := context.Background()
	s := newTestService(t, Options{Store: st, Redis: rdb, RedisPrefix: prefix, RefreshInterval: -1})
	if _, err := s.Seed(ctx); err != nil {
		t.Fatal(err)
	}
	stored, err := st.GetConfig(ctx, KeyGeneral)
	if err != nil {
		t.Fatal(err)
	}
	v10 := *stored
	v10.Version = 10
	s.mirror(ctx, v10)

	// Stale expected version 9 must not overwrite version 10.
	b, _ := json.Marshal(stored)
	n, err := mirrorCASScript.Run(ctx, rdb, []string{s.mirrorKey(KeyGeneral)}, b, 9).Int()
	if err != nil || n != 0 {
		t.Fatalf("CAS with stale expected version: n=%d err=%v, want n=0", n, err)
	}
	raw, err := rdb.Get(ctx, s.mirrorKey(KeyGeneral)).Bytes()
	if err != nil {
		t.Fatal(err)
	}
	var got domain.ConfigDocument
	if err := json.Unmarshal(raw, &got); err != nil || got.Version != 10 {
		t.Fatalf("mirror changed despite stale CAS: got v%d err=%v", got.Version, err)
	}

	// Matching expected version 10 replaces it with stored version 1.
	n, err = mirrorCASScript.Run(ctx, rdb, []string{s.mirrorKey(KeyGeneral)}, b, 10).Int()
	if err != nil || n != 1 {
		t.Fatalf("CAS with matching expected version: n=%d err=%v, want n=1", n, err)
	}
	raw, err = rdb.Get(ctx, s.mirrorKey(KeyGeneral)).Bytes()
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &got); err != nil || got.Version != stored.Version {
		t.Fatalf("mirror not rolled back by matching CAS: got v%d want v%d err=%v", got.Version, stored.Version, err)
	}
}

func TestCommittedSkipsNotifyWhenCacheNotUpdated(t *testing.T) {
	st := storetest.New(t)
	ctx := context.Background()
	s := newTestService(t, Options{Store: st, RefreshInterval: -1})
	if _, err := s.Seed(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.Load(ctx); err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	s.Subscribe(func(Change) { calls.Add(1) })

	// Save v2 first so cache holds v2.
	v2, err := s.Save(ctx, KeyGeneral, json.RawMessage(`{"timezone":"UTC"}`), 1, "alice", "")
	if err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 1 {
		t.Fatalf("expected 1 notification for v2, got %d", calls.Load())
	}

	// Re-committing stale v1 or equal v2 must not notify subscribers.
	stale := *v2
	stale.Version = 1
	s.committed(ctx, stale)
	s.committed(ctx, *v2)
	if calls.Load() != 1 {
		t.Fatalf("expected stale/equal committed calls not to notify, got %d calls", calls.Load())
	}
}
