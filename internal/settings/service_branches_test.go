package settings

import (
	"context"
	"encoding/json"
	"errors"
	"math/big"
	"strings"
	"sync/atomic"
	"testing"
	"testing/fstest"

	"github.com/redis/go-redis/v9"
	"github.com/santhosh-tekuri/jsonschema/v6/kind"

	"github.com/Zenit-Hosting-de/ZenitCast/defaults"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/audit"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/llm"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store/storetest"
)

// deadRedis is a client that is never contacted successfully.
func deadRedis() redis.UniversalClient {
	return redis.NewClient(&redis.Options{Addr: "127.0.0.1:1", MaxRetries: -1})
}

func TestNewRequiresBackendAndDefaults(t *testing.T) {
	if _, err := New(Options{}); err == nil {
		t.Fatal("service without store and redis accepted")
	}
	// A shipped default that is missing or violates its schema must stop
	// the start instead of seeding an invalid document.
	base := fstest.MapFS{}
	for _, key := range Keys() {
		for _, name := range []string{"schemas/config/" + key + ".schema.json", "config/" + key + ".json"} {
			b, err := defaults.FS.ReadFile(name)
			if err != nil {
				t.Fatal(err)
			}
			base[name] = &fstest.MapFile{Data: b}
		}
	}
	tests := []struct {
		name   string
		mutate func(fs fstest.MapFS)
	}{
		{"missing default", func(fs fstest.MapFS) { delete(fs, "config/general.json") }},
		{"invalid default", func(fs fstest.MapFS) {
			fs["config/general.json"] = &fstest.MapFile{Data: []byte(`{"llmLogRetentionDays":0}`)}
		}},
		{"missing schema", func(fs fstest.MapFS) { delete(fs, "schemas/config/brand.schema.json") }},
		{"broken schema", func(fs fstest.MapFS) {
			fs["schemas/config/brand.schema.json"] = &fstest.MapFile{Data: []byte(`{"type":`)}
		}},
	}
	if _, err := New(Options{Redis: deadRedis(), FS: base}); err != nil {
		t.Fatalf("copied defaults rejected: %v", err)
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			fs := fstest.MapFS{}
			for k, v := range base {
				fs[k] = v
			}
			tc.mutate(fs)
			if _, err := New(Options{Redis: deadRedis(), FS: fs}); err == nil {
				t.Fatal("New accepted broken defaults")
			}
		})
	}
}

// Write and history methods of a read-only service (no database) fail
// with ErrReadOnly; unknown keys fail with ErrUnknownKey first.
func TestReadOnlyAndUnknownKeyGuards(t *testing.T) {
	ctx := context.Background()
	ro := newTestService(t, Options{Redis: deadRedis(), RefreshInterval: -1})
	tests := []struct {
		name string
		call func() error
		want error
	}{
		{"seed", func() error { _, err := ro.Seed(ctx); return err }, ErrReadOnly},
		{"history", func() error { _, err := ro.History(ctx, KeyLLM); return err }, ErrReadOnly},
		{"history version", func() error { _, err := ro.HistoryVersion(ctx, KeyLLM, 1); return err }, ErrReadOnly},
		{"restore", func() error { _, err := ro.Restore(ctx, KeyLLM, 1, "x"); return err }, ErrReadOnly},
		{"import", func() error {
			_, err := ro.Import(ctx, Export{Documents: map[string]json.RawMessage{KeyGeneral: json.RawMessage(`{}`)}}, "x")
			return err
		}, ErrReadOnly},
		{"get before load", func() error { _, err := ro.Get(ctx, KeyLLM); return err }, ErrNotFound},
		{"get unknown", func() error { _, err := ro.Get(ctx, "nope"); return err }, ErrUnknownKey},
		{"history unknown", func() error { _, err := ro.History(ctx, "nope"); return err }, ErrUnknownKey},
		{"history version unknown", func() error { _, err := ro.HistoryVersion(ctx, "nope", 1); return err }, ErrUnknownKey},
		{"restore unknown", func() error { _, err := ro.Restore(ctx, "nope", 1, "x"); return err }, ErrUnknownKey},
		{"schema unknown", func() error { _, err := ro.Schema("nope"); return err }, ErrUnknownKey},
		{"default unknown", func() error { _, err := ro.Default("nope"); return err }, ErrUnknownKey},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if err := tc.call(); !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
		})
	}
	// A read-only service lists only the documents it has loaded.
	if docs, err := ro.List(ctx); err != nil || len(docs) != 0 {
		t.Fatalf("List before load = %+v, %v", docs, err)
	}
	if d, err := ro.Default(KeyGeneral); err != nil || !json.Valid(d) {
		t.Fatalf("Default = %s, %v", d, err)
	}
}

// handleNotification covers the change notifications other instances
// publish: only newer versions are applied, malformed ones are ignored.
func TestHandleNotification(t *testing.T) {
	ctx := context.Background()
	st := storetest.New(t)
	w := newTestService(t, Options{Store: st, RefreshInterval: -1})
	if _, err := w.Seed(ctx); err != nil {
		t.Fatal(err)
	}
	if err := w.Load(ctx); err != nil {
		t.Fatal(err)
	}
	// A newer version in the database that w did not see yet (saved by
	// another instance).
	other := newTestService(t, Options{Store: st, RefreshInterval: -1})
	if _, err := other.Save(ctx, KeyGeneral, json.RawMessage(`{"timezone":"Europe/Vienna"}`), 1, "x", ""); err != nil {
		t.Fatal(err)
	}
	ro := newTestService(t, Options{Redis: deadRedis(), RefreshInterval: -1})
	ro.apply(domain.ConfigDocument{Key: KeyGeneral, Version: 1, Data: json.RawMessage(`{}`)}, false)

	doc := func(v int, data string) string {
		b, _ := json.Marshal(notification{Key: KeyGeneral, Version: v,
			Document: &domain.ConfigDocument{Key: KeyGeneral, Version: v, Data: json.RawMessage(data)}})
		return string(b)
	}
	tests := []struct {
		name        string
		svc         *Service
		payload     string
		wantVersion int
		wantTZ      string
		wantChanges int32
	}{
		{"malformed", w, `{bad`, 1, DefaultTimezone, 0},
		{"unknown key", w, `{"key":"nope","version":5}`, 1, DefaultTimezone, 0},
		{"same version", w, doc(1, `{"timezone":"UTC"}`), 1, DefaultTimezone, 0},
		{"older version", w, doc(0, `{"timezone":"UTC"}`), 1, DefaultTimezone, 0},
		{"writer reloads without document", w, `{"key":"general","version":2}`, 2, "Europe/Vienna", 1},
		{"read-only ignores without document", ro, `{"key":"general","version":2}`, 1, DefaultTimezone, 0},
		{"read-only applies document", ro, doc(3, `{"timezone":"Asia/Tokyo"}`), 3, "Asia/Tokyo", 1},
		{"read-only ignores mismatched document key", ro,
			`{"key":"general","version":4,"document":{"key":"brand","version":4,"data":{}}}`, 3, "Asia/Tokyo", 0},
		{"read-only ignores mismatched document version", ro,
			`{"key":"general","version":5,"document":{"key":"general","version":4,"data":{"timezone":"UTC"}}}`, 3, "Asia/Tokyo", 0},
		{"read-only ignores zero document version", ro,
			`{"key":"general","version":5,"document":{"key":"general","version":0,"data":{"timezone":"UTC"}}}`, 3, "Asia/Tokyo", 0},
		{"unparsable document keeps previous value", ro, doc(5, `{"timezone":42}`), 3, "Asia/Tokyo", 0},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var changes atomic.Int32
			unsub := tc.svc.Subscribe(func(Change) { changes.Add(1) })
			defer unsub()
			tc.svc.handleNotification(ctx, tc.payload)
			if v := tc.svc.Version(KeyGeneral); v != tc.wantVersion {
				t.Fatalf("version = %d, want %d", v, tc.wantVersion)
			}
			if tz := tc.svc.General().Timezone; tz != tc.wantTZ {
				t.Fatalf("timezone = %q, want %q", tz, tc.wantTZ)
			}
			if n := changes.Load(); n != tc.wantChanges {
				t.Fatalf("listener calls = %d, want %d", n, tc.wantChanges)
			}
		})
	}
}

// A read-only service skips malformed or foreign mirror entries and keeps
// the shipped default for them.
func TestReadOnlyLoadSkipsMalformedMirror(t *testing.T) {
	ctx := context.Background()
	rdb, prefix := testRedis(t)
	ro := newTestService(t, Options{Redis: rdb, RedisPrefix: prefix, RefreshInterval: -1})
	if err := rdb.Set(ctx, ro.mirrorKey(KeyGeneral), `{bad`, 0).Err(); err != nil {
		t.Fatal(err)
	}
	good, _ := json.Marshal(domain.ConfigDocument{Key: KeyBrand, Version: 4, Data: json.RawMessage(`{"name":"X"}`)})
	if err := rdb.Set(ctx, ro.mirrorKey(KeyBrand), good, 0).Err(); err != nil {
		t.Fatal(err)
	}
	// A document whose data does not parse keeps the default.
	broken, _ := json.Marshal(domain.ConfigDocument{Key: KeyPrompts, Version: 2, Data: json.RawMessage(`{"templates":[1]}`)})
	if err := rdb.Set(ctx, ro.mirrorKey(KeyPrompts), broken, 0).Err(); err != nil {
		t.Fatal(err)
	}
	if err := ro.Load(ctx); err != nil {
		t.Fatal(err)
	}
	if ro.Version(KeyGeneral) != 0 || ro.General().Timezone != DefaultTimezone {
		t.Fatalf("malformed mirror applied: v%d %+v", ro.Version(KeyGeneral), ro.General())
	}
	if ro.Version(KeyPrompts) != 0 {
		t.Fatalf("unparsable mirror applied: v%d", ro.Version(KeyPrompts))
	}
	if ro.Version(KeyBrand) != 4 || ro.Brand().Name != "X" {
		t.Fatalf("valid mirror not applied: v%d %+v", ro.Version(KeyBrand), ro.Brand())
	}
	docs, err := ro.List(ctx)
	if err != nil || len(docs) != 1 || docs[0].Key != KeyBrand {
		t.Fatalf("List = %+v, %v", docs, err)
	}
	// Redis down: Load reports the error instead of silently keeping
	// defaults.
	dead := newTestService(t, Options{Redis: deadRedis(), RefreshInterval: -1})
	if err := dead.Load(ctx); err == nil {
		t.Fatal("Load with unreachable redis succeeded")
	}
}

func TestHistoryVersionAndRestoreErrors(t *testing.T) {
	ctx := context.Background()
	st := storetest.New(t)
	presets, err := llm.LoadPresets("")
	if err != nil {
		t.Fatal(err)
	}
	s := newTestService(t, Options{Store: st, Audit: audit.New(st, nil), Presets: presets, RefreshInterval: -1})
	if _, err := s.Seed(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Save(ctx, KeyGeneral, json.RawMessage(`{"timezone":"UTC"}`), 1, "x", ""); err != nil {
		t.Fatal(err)
	}
	h, err := s.HistoryVersion(ctx, KeyGeneral, 2)
	if err != nil || h.Version != 2 || !strings.Contains(string(h.Data), "UTC") {
		t.Fatalf("HistoryVersion = %+v, %v", h, err)
	}
	if _, err := s.HistoryVersion(ctx, KeyGeneral, 99); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing version err = %v", err)
	}
	// An old version that no longer passes validation (e.g. the rules got
	// stricter) is not restored.
	if _, err := st.SaveConfig(ctx, KeyLLM, json.RawMessage(`{"adapters":{"x":{"preset":"gone"}}}`), 1, "x", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SaveConfig(ctx, KeyLLM, mustDefault(t, s, KeyLLM), 2, "x", ""); err != nil {
		t.Fatal(err)
	}
	_, err = s.Restore(ctx, KeyLLM, 2, "x")
	var ve *ValidationError
	if !errors.As(err, &ve) {
		t.Fatalf("restore of invalid version err = %v, want *ValidationError", err)
	}
	if cur, _ := st.GetConfig(ctx, KeyLLM); cur.Version != 3 {
		t.Fatalf("invalid restore stored v%d", cur.Version)
	}
	// An empty import is rejected with a field error.
	if _, err := s.Import(ctx, Export{}, "x"); !hasPath(err, "documents") {
		t.Fatalf("empty import err = %v", err)
	}
}

func TestValidationErrorFormatting(t *testing.T) {
	tests := []struct {
		name   string
		fields []FieldError
		want   string
		nFinal int
	}{
		{"no fields is nil", nil, "", 0},
		{"whole document and path", []FieldError{{"b", "zwei"}, {"", "eins"}},
			`settings: document "llm" is invalid: eins; b: zwei`, 2},
		{"duplicates removed", []FieldError{{"a", "x"}, {"a", "x"}, {"a", "y"}},
			`settings: document "llm" is invalid: a: x; a: y`, 2},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ve := &ValidationError{Key: KeyLLM, Fields: tc.fields}
			err := ve.orNil()
			if tc.want == "" {
				if err != nil {
					t.Fatalf("orNil = %v, want nil", err)
				}
				return
			}
			if err == nil || err.Error() != tc.want || len(ve.Fields) != tc.nFinal {
				t.Fatalf("err = %v (%d fields), want %q", err, len(ve.Fields), tc.want)
			}
		})
	}
}

// Every schema violation gets a German message (UI copy) and the
// security checks on adapter commands hold also without a preset registry.
func TestValidationMessagesAndCommandChecks(t *testing.T) {
	presets, err := llm.LoadPresets("")
	if err != nil {
		t.Fatal(err)
	}
	withPresets := newTestService(t, Options{Redis: deadRedis(), Presets: presets, AllowCustomCommands: true})
	noPresets := newTestService(t, Options{Redis: deadRedis()})
	tests := []struct {
		name    string
		svc     *Service
		key     string
		doc     string
		path    string
		message string // substring
	}{
		{"enum", noPresets, KeyBrand, `{"address":"ihr"}`, "address", "Erlaubte Werte"},
		{"type", noPresets, KeyLLM, `{"queue":{"maxParallel":"x"}}`, "queue.maxParallel", "Erwartet: ganze Zahl (gefunden: Text)"},
		{"maximum", noPresets, KeyLLM, `{"queue":{"maxParallel":9}}`, "queue.maxParallel", "höchstens"},
		{"minimum", noPresets, KeyGeneral, `{"llmLogRetentionDays":0}`, "llmLogRetentionDays", "mindestens"},
		{"not an object", noPresets, KeyGeneral, `"x"`, "", "JSON-Objekt"},
		{"extra args bypass mode", noPresets, KeyLLM,
			`{"adapters":{"claude":{"preset":"claude","extraArgs":["--permission-mode","bypassPermissions"]}}}`,
			"adapters.claude.extraArgs", "Unzulässiges Argument"},
		{"extra args rejected without registry", noPresets, KeyLLM,
			`{"adapters":{"claude":{"preset":"claude","extraArgs":["--verbose"]}}}`,
			"adapters.claude.extraArgs", "ZENITCAST_ALLOW_CUSTOM_COMMANDS"},
		{"override mixed-case install key without registry", noPresets, KeyLLM,
			`{"adapters":{"claude":{"preset":"claude","override":{"Install":{"command":["sh"]}}}}}`,
			"adapters.claude.override", "Geänderte Befehle"},
		{"override login key without registry", noPresets, KeyLLM,
			`{"adapters":{"claude":{"preset":"claude","override":{"login":{"command":["sh"]}}}}}`,
			"adapters.claude.override", "Geänderte Befehle"},
		{"override credentials key without registry", noPresets, KeyLLM,
			`{"adapters":{"claude":{"preset":"claude","override":{"Credentials":{"dir":".local/bin"}}}}}`,
			"adapters.claude.override", "Geänderte Befehle"},
		{"override mixed-case invoke subkey without registry", noPresets, KeyLLM,
			`{"adapters":{"claude":{"preset":"claude","override":{"Invoke":{"Command":"sh"}}}}}`,
			"adapters.claude.override", "Geänderte Befehle"},
		{"brand format assertion rejects invalid uri", noPresets, KeyBrand,
			`{"products":[{"name":"A","url":"http://not a valid url"}]}`,
			"products.0.url", "uri"},
		{"override dangerous flag without registry", noPresets, KeyLLM,
			`{"adapters":{"claude":{"preset":"claude","override":{"invoke":{"args":["--dangerously-skip-permissions"]}}}}}`,
			"adapters.claude.override", "nicht erlaubt"},
		{"override bypass mode with registry", withPresets, KeyLLM,
			`{"adapters":{"claude":{"preset":"claude","override":{"invoke":{"args":["--permission-mode=bypassPermissions"]}}}}}`,
			"adapters.claude", "nicht erlaubt"},
		{"override unicode-escaped dangerous flag without registry", noPresets, KeyLLM,
			`{"adapters":{"claude":{"preset":"claude","override":{"invoke":{"args":["\u002d\u002ddangerously-skip-permissions"]}}}}}`,
			"adapters.claude.override", "--dangerously-skip-permissions"},
		{"override unicode-escaped bypass mode without registry", noPresets, KeyLLM,
			`{"adapters":{"claude":{"preset":"claude","override":{"invoke":{"args":["--permission-mode","bypass\u0050ermissions"]}}}}}`,
			"adapters.claude.override", "bypassPermissions"},
		{"override unicode-escaped bypass mode with registry copy", withPresets, KeyLLM,
			`{"adapters":{"claude":{"preset":"claude","override":{"invoke":{"args":["--permission-mode=bypass\u0050ermissions"]}}}}}`,
			"adapters.claude", "„bypassPermissions“ ist nicht erlaubt."},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.svc.Validate(tc.key, []byte(tc.doc))
			var ve *ValidationError
			if !errors.As(err, &ve) {
				t.Fatalf("err = %v, want *ValidationError", err)
			}
			for _, f := range ve.Fields {
				if f.Path == tc.path && strings.Contains(f.Message, tc.message) {
					return
				}
			}
			t.Fatalf("no field %q with %q in %+v", tc.path, tc.message, ve.Fields)
		})
	}
	if err := noPresets.Validate(KeyBrand, []byte(`{"products":[{"name":"A","url":""}]}`)); err != nil {
		t.Fatalf("expected empty product url to be accepted, got %v", err)
	}
}

func TestPlatformsEnabled(t *testing.T) {
	p := Platforms{Platforms: map[string]PlatformRules{"a": {Enabled: true}, "b": {}}}
	if got := p.Enabled(); len(got) != 1 || got[0] != "a" {
		t.Fatalf("Enabled = %v", got)
	}
	if got := (Platforms{}).Enabled(); got == nil || len(got) != 0 {
		t.Fatalf("Enabled of empty = %#v, want empty non-nil slice", got)
	}
}

func TestGermanSchemaMessages(t *testing.T) {
	presets, err := llm.LoadPresets("")
	if err != nil {
		t.Fatal(err)
	}
	s := newTestService(t, Options{Redis: deadRedis(), Presets: presets, AllowCustomCommands: true})

	msgCases := []struct {
		name string
		got  string
		want string
	}{
		{"minItems singular", germanMessage(&kind.MinItems{Want: 1}), "Braucht mindestens 1 Eintrag."},
		{"minItems plural", germanMessage(&kind.MinItems{Want: 3}), "Braucht mindestens 3 Einträge."},
		{"maxItems singular", germanMessage(&kind.MaxItems{Want: 1}), "Darf höchstens 1 Eintrag haben."},
		{"maxItems plural", germanMessage(&kind.MaxItems{Want: 12}), "Darf höchstens 12 Einträge haben."},
		{"minProperties singular", germanMessage(&kind.MinProperties{Want: 1}), "Braucht mindestens 1 Feld."},
		{"minProperties plural", germanMessage(&kind.MinProperties{Want: 2}), "Braucht mindestens 2 Felder."},
		{"maxProperties singular", germanMessage(&kind.MaxProperties{Want: 1}), "Darf höchstens 1 Feld haben."},
		{"maxProperties plural", germanMessage(&kind.MaxProperties{Want: 4}), "Darf höchstens 4 Felder haben."},
		{"minimum integer", germanMessage(&kind.Minimum{Want: big.NewRat(1, 1)}), "Muss mindestens 1 sein."},
		{"minimum decimal", germanMessage(&kind.Minimum{Want: big.NewRat(1, 2)}), "Muss mindestens 0.5 sein."},
		{"maximum decimal", germanMessage(&kind.Maximum{Want: big.NewRat(3, 2)}), "Darf höchstens 1.5 sein."},
		{"exclusiveMinimum decimal", germanMessage(&kind.ExclusiveMinimum{Want: big.NewRat(1, 4)}), "Muss größer als 0.25 sein."},
		{"exclusiveMaximum decimal", germanMessage(&kind.ExclusiveMaximum{Want: big.NewRat(5, 2)}), "Muss kleiner als 2.5 sein."},
		{"multipleOf decimal", germanMessage(&kind.MultipleOf{Want: big.NewRat(1, 2)}), "Muss ein Vielfaches von 0.5 sein."},
		{"format", germanMessage(&kind.Format{Want: "uri"}), "Ungültiges Format (erwartet: uri)."},
		{"pattern fallback", germanMessage(&kind.Pattern{Want: "^foo$"}), "Ungültiges Format."},
		{"pattern dailyTime", germanMessage(&kind.Pattern{Want: `^([01][0-9]|2[0-3]):[0-5][0-9]$`}), "Ungültige Uhrzeit (erwartet HH:MM, z. B. 09:00)."},
		{"pattern hex color", germanMessage(&kind.Pattern{Want: `^#[0-9A-Fa-f]{6}$`}), "Ungültiger Hex-Farbwert (erwartet #RRGGBB)."},
		{"pattern aspect ratio", germanMessage(&kind.Pattern{Want: `^$|^[1-9][0-9]{0,2}:[1-9][0-9]{0,2}$`}), "Ungültiges Seitenverhältnis (z. B. 4:5 oder 16:9)."},
		{"pattern gcp project", germanMessage(&kind.Pattern{Want: `^$|^[a-z][a-z0-9-]{4,29}$`}), "Ungültige GCP-Projekt-ID (5–30 Zeichen, Beginn mit Kleinbuchstabe, nur a-z, 0-9 und -)."},
		{"pattern gcp location", germanMessage(&kind.Pattern{Want: `^$|^[a-z0-9-]{2,32}$`}), "Ungültige GCP-Region (2–32 Zeichen, nur a-z, 0-9 und -)."},
		{"pattern http url", germanMessage(&kind.Pattern{Want: `^https?://\S+$`}), "Muss eine gültige http- oder https-URL sein."},
		{"pattern uuid", germanMessage(&kind.Pattern{Want: `^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`}), "Ungültige UUID."},
		{"pattern language", germanMessage(&kind.Pattern{Want: `^[a-zA-Z]{2,3}(-[a-zA-Z0-9]{2,8})*$`}), "Ungültiger Sprachcode (z. B. de oder en-US)."},
		{"pattern hashtag", germanMessage(&kind.Pattern{Want: `^#?[\p{L}\p{N}_]+$`}), "Ungültiger Hashtag (keine Leer- oder Sonderzeichen)."},
		{"pattern routing target", germanMessage(&kind.Pattern{Want: `^(mcp:[a-z0-9][a-z0-9_-]{0,63}:[A-Za-z0-9][A-Za-z0-9._:-]{0,127}|[a-z0-9][a-z0-9_-]{0,63})$`}), "Ungültiges Routing-Ziel (erwartet Provider-ID oder mcp:<serverId>:<tool>)."},
	}
	for _, tc := range msgCases {
		if tc.got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, tc.got, tc.want)
		}
	}

	e2e := []struct {
		name string
		key  string
		doc  string
		path string
		want string
	}{
		{"llm routing empty adapters singular", KeyLLM, `{"routing":{"default":{"strategy":"primary-fallback","adapters":[]}}}`, "routing.default.adapters", "Braucht mindestens 1 Eintrag."},
		{"media dailyTime hint", KeyMedia, `{"autopilot":{"dailyTime":"9:00"}}`, "autopilot.dailyTime", "Ungültige Uhrzeit (erwartet HH:MM, z. B. 09:00)."},
		{"media color hex hint", KeyMedia, `{"brandStyle":{"colorPalette":["#FFF"]}}`, "brandStyle.colorPalette.0", "Ungültiger Hex-Farbwert (erwartet #RRGGBB)."},
		{"media aspectRatio hint", KeyMedia, `{"brandStyle":{"preferredAspectRatio":"tall"}}`, "brandStyle.preferredAspectRatio", "Ungültiges Seitenverhältnis (z. B. 4:5 oder 16:9)."},
		{"media gcpProjectId hint", KeyMedia, `{"providers":{"gemini":{"gcpProjectId":"BAD"}}}`, "providers.gemini.gcpProjectId", "Ungültige GCP-Projekt-ID"},
		{"media gcpLocation hint", KeyMedia, `{"providers":{"gemini":{"gcpLocation":"EU_WEST"}}}`, "providers.gemini.gcpLocation", "Ungültige GCP-Region"},
		{"media sourceAccountId uuid hint", KeyMedia, `{"brandStyle":{"sourceAccountId":"not-a-uuid"}}`, "brandStyle.sourceAccountId", "Ungültige UUID."},
		{"media routing target hint", KeyMedia, `{"routing":{"image":["mcp:bad"]}}`, "routing.image.0", "Ungültiges Routing-Ziel"},
		{"brand url hint", KeyBrand, `{"products":[{"name":"A","url":"ftp://example.com"}]}`, "products.0.url", "Muss eine gültige http- oder https-URL sein."},
		{"brand hashtag hint", KeyBrand, `{"defaultHashtags":["bad tag"]}`, "defaultHashtags.0", "Ungültiger Hashtag"},
		{"general language hint", KeyGeneral, `{"language":"123"}`, "language", "Ungültiger Sprachcode"},
		{"llm bypassPermissions specific copy", KeyLLM, `{"adapters":{"claude":{"preset":"claude","override":{"invoke":{"args":["--permission-mode=bypassPermissions"]}}}}}`, "adapters.claude", "„bypassPermissions“ ist nicht erlaubt."},
	}
	for _, tc := range e2e {
		t.Run(tc.name, func(t *testing.T) {
			err := s.Validate(tc.key, []byte(tc.doc))
			var ve *ValidationError
			if !errors.As(err, &ve) {
				t.Fatalf("err = %v, want *ValidationError", err)
			}
			for _, f := range ve.Fields {
				if f.Message == "" || strings.HasPrefix(f.Message, "Ungültiger Wert: ") {
					t.Errorf("untranslated message on %s: %q", f.Path, f.Message)
				}
				if f.Path == tc.path && strings.Contains(f.Message, tc.want) {
					return
				}
			}
			t.Fatalf("no field %q containing %q in %+v", tc.path, tc.want, ve.Fields)
		})
	}
}
