package settings

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata" // time zones must load in minimal images

	"github.com/santhosh-tekuri/jsonschema/v6"
	"github.com/santhosh-tekuri/jsonschema/v6/kind"
	"golang.org/x/text/language"
	"golang.org/x/text/message"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/brand"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/llm"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/mcpclient"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/media"
)

// FieldError is one validation problem. Path is the dotted location in the
// document ("queue.maxParallel", "products.0.url"; "" = whole document).
// JSON matches the "details" entries of a 422 response.
type FieldError struct {
	Path    string `json:"path"`
	Message string `json:"message"`
}

// ValidationError is returned when a document does not pass validation.
// Messages are German (UI copy).
type ValidationError struct {
	Key    string
	Fields []FieldError
}

func (e *ValidationError) Error() string {
	parts := make([]string, 0, len(e.Fields))
	for _, f := range e.Fields {
		if f.Path == "" {
			parts = append(parts, f.Message)
		} else {
			parts = append(parts, f.Path+": "+f.Message)
		}
	}
	return fmt.Sprintf("settings: document %q is invalid: %s", e.Key, strings.Join(parts, "; "))
}

func (e *ValidationError) add(path, msg string) { e.Fields = append(e.Fields, FieldError{path, msg}) }

func (e *ValidationError) orNil() error {
	if len(e.Fields) == 0 {
		return nil
	}
	sort.SliceStable(e.Fields, func(i, j int) bool { return e.Fields[i].Path < e.Fields[j].Path })
	out := e.Fields[:0]
	for i, f := range e.Fields {
		if i > 0 && f == e.Fields[i-1] {
			continue
		}
		out = append(out, f)
	}
	e.Fields = out
	return e
}

func joinPath(parent, child string) string {
	if parent == "" {
		return child
	}
	return parent + "." + child
}

// schemaSet holds the compiled schemas of all keys.
type schemaSet struct {
	raw      map[string]json.RawMessage
	compiled map[string]*jsonschema.Schema
}

func loadSchemas(fsys fs.FS) (*schemaSet, error) {
	ss := &schemaSet{raw: map[string]json.RawMessage{}, compiled: map[string]*jsonschema.Schema{}}
	c := jsonschema.NewCompiler()
	c.DefaultDraft(jsonschema.Draft2020)
	for _, key := range Keys() {
		b, err := fs.ReadFile(fsys, "schemas/config/"+key+".schema.json")
		if err != nil {
			return nil, fmt.Errorf("settings: schema %s: %w", key, err)
		}
		doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(b))
		if err != nil {
			return nil, fmt.Errorf("settings: schema %s: %w", key, err)
		}
		loc := "mem:///schemas/config/" + key + ".schema.json"
		if err := c.AddResource(loc, doc); err != nil {
			return nil, fmt.Errorf("settings: schema %s: %w", key, err)
		}
		sch, err := c.Compile(loc)
		if err != nil {
			return nil, fmt.Errorf("settings: schema %s: %w", key, err)
		}
		ss.raw[key] = json.RawMessage(b)
		ss.compiled[key] = sch
	}
	return ss, nil
}

// validateSchema checks data against the schema of key and appends German
// field errors to verr. It reports whether the document is syntactically
// valid JSON.
func (ss *schemaSet) validate(key string, data []byte, verr *ValidationError) bool {
	inst, err := jsonschema.UnmarshalJSON(bytes.NewReader(data))
	if err != nil {
		verr.add("", "Kein gültiges JSON: "+err.Error())
		return false
	}
	if _, ok := inst.(map[string]any); !ok {
		verr.add("", "Das Dokument muss ein JSON-Objekt sein.")
		return false
	}
	err = ss.compiled[key].Validate(inst)
	var ve *jsonschema.ValidationError
	if errors.As(err, &ve) {
		collectSchemaErrors(ve, verr)
	} else if err != nil {
		verr.add("", err.Error())
	}
	return true
}

var englishPrinter = message.NewPrinter(language.English)

func collectSchemaErrors(ve *jsonschema.ValidationError, verr *ValidationError) {
	path := strings.Join(ve.InstanceLocation, ".")
	switch k := ve.ErrorKind.(type) {
	case *kind.PropertyNames:
		verr.add(joinPath(path, k.Property), fmt.Sprintf("„%s“ ist kein gültiger Name.", k.Property))
		return
	case *kind.Required:
		for _, m := range k.Missing {
			verr.add(joinPath(path, m), "Pflichtfeld fehlt.")
		}
		return
	case *kind.AdditionalProperties:
		for _, p := range k.Properties {
			verr.add(joinPath(path, p), "Unbekanntes Feld.")
		}
		return
	}
	if len(ve.Causes) > 0 {
		for _, c := range ve.Causes {
			collectSchemaErrors(c, verr)
		}
		return
	}
	verr.add(path, germanMessage(ve.ErrorKind))
}

var typeNames = map[string]string{
	"string": "Text", "integer": "ganze Zahl", "number": "Zahl", "boolean": "true oder false",
	"object": "Objekt", "array": "Liste", "null": "null",
}

func germanType(t string) string {
	if n, ok := typeNames[t]; ok {
		return n
	}
	return t
}

func germanMessage(k jsonschema.ErrorKind) string {
	switch k := k.(type) {
	case *kind.Type:
		want := make([]string, len(k.Want))
		for i, w := range k.Want {
			want[i] = germanType(w)
		}
		return fmt.Sprintf("Erwartet: %s (gefunden: %s).", strings.Join(want, " oder "), germanType(k.Got))
	case *kind.Enum:
		vals := make([]string, len(k.Want))
		for i, w := range k.Want {
			b, _ := json.Marshal(w)
			vals[i] = string(b)
		}
		return "Erlaubte Werte: " + strings.Join(vals, ", ") + "."
	case *kind.Const:
		b, _ := json.Marshal(k.Want)
		return "Erlaubter Wert: " + string(b) + "."
	case *kind.Minimum:
		return "Muss mindestens " + k.Want.RatString() + " sein."
	case *kind.Maximum:
		return "Darf höchstens " + k.Want.RatString() + " sein."
	case *kind.ExclusiveMinimum:
		return "Muss größer als " + k.Want.RatString() + " sein."
	case *kind.ExclusiveMaximum:
		return "Muss kleiner als " + k.Want.RatString() + " sein."
	case *kind.MinLength:
		if k.Want == 1 {
			return "Darf nicht leer sein."
		}
		return "Muss mindestens " + strconv.Itoa(k.Want) + " Zeichen lang sein."
	case *kind.MaxLength:
		return "Darf höchstens " + strconv.Itoa(k.Want) + " Zeichen lang sein."
	case *kind.Pattern:
		return "Ungültiges Format."
	case *kind.MinItems:
		return "Braucht mindestens " + strconv.Itoa(k.Want) + " Einträge."
	case *kind.MaxItems:
		return "Darf höchstens " + strconv.Itoa(k.Want) + " Einträge haben."
	case *kind.UniqueItems:
		return "Enthält doppelte Einträge."
	case *kind.MaxProperties:
		return "Darf höchstens " + strconv.Itoa(k.Want) + " Einträge haben."
	case *kind.FalseSchema:
		return "Dieses Feld ist nicht erlaubt."
	}
	return "Ungültiger Wert: " + k.LocalizedString(englishPrinter)
}

// semantic validation beyond the schema -------------------------------------

type semanticOptions struct {
	allowCustom bool
	presets     *llm.PresetRegistry
}

func validateSemantic(key string, data []byte, opts semanticOptions, verr *ValidationError) {
	switch key {
	case KeyLLM:
		validateLLM(data, opts, verr)
	case KeyGeneral:
		var g General
		if err := json.Unmarshal(data, &g); err != nil {
			verr.add("", err.Error())
			return
		}
		if g.Timezone != "" {
			if _, err := time.LoadLocation(g.Timezone); err != nil {
				verr.add("timezone", fmt.Sprintf("Unbekannte Zeitzone „%s“.", g.Timezone))
			}
		}
	case KeyBrand:
		var b brand.Config
		if err := json.Unmarshal(data, &b); err != nil {
			verr.add("", err.Error())
		}
	case KeyPlatforms:
		var p Platforms
		if err := json.Unmarshal(data, &p); err != nil {
			verr.add("", err.Error())
		}
	case KeyPrompts:
		var p Prompts
		if err := json.Unmarshal(data, &p); err != nil {
			verr.add("", err.Error())
		}
	case KeyMedia:
		validateMedia(data, opts, verr)
	}
}

func validateMedia(data []byte, opts semanticOptions, verr *ValidationError) {
	var m MediaConfig
	if err := json.Unmarshal(data, &m); err != nil {
		verr.add("", err.Error())
		return
	}
	validateGeminiMediaConfig(m.Gemini, verr)
	validateMediaBudgets(m.Budgets, verr)

	presets := media.DefaultPresetRegistry()
	seenIDs := map[string]struct{}{}
	for i, srv := range m.Servers {
		prefix := fmt.Sprintf("servers.%d", i)
		if srv.ID == media.ProviderIDGemini {
			verr.add(prefix+".id", "Die ID „gemini“ ist für den offiziellen Google-Gemini-Provider reserviert.")
		}
		if _, dup := seenIDs[srv.ID]; dup {
			verr.add(prefix+".id", fmt.Sprintf("Doppelte Server-ID „%s“.", srv.ID))
		}
		seenIDs[srv.ID] = struct{}{}

		if srv.Preset != "" {
			if _, ok := presets.Get(srv.Preset); !ok {
				verr.add(prefix+".preset", fmt.Sprintf("Unbekanntes Preset „%s“.", srv.Preset))
			}
		}

		switch srv.Transport {
		case mcpclient.TransportHTTP, mcpclient.TransportSSE:
			ep := strings.TrimSpace(srv.Endpoint)
			u, err := url.Parse(ep)
			if err != nil || ep == "" || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
				verr.add(prefix+".endpoint", "Gib eine gültige http(s)-Endpoint-URL an.")
			}
		case mcpclient.TransportStdio:
			if !opts.allowCustom {
				verr.add(prefix+".transport", "Stdio-MCP-Server sind nur mit ZENITCAST_ALLOW_CUSTOM_COMMANDS=true erlaubt.")
			}
			cmd := strings.TrimSpace(srv.Command)
			if cmd == "" || strings.ContainsAny(cmd, "\x00\r\n") {
				verr.add(prefix+".command", "Gib einen gültigen Befehl für den Stdio-MCP-Server an.")
			}
		}

		for k, v := range srv.Headers {
			if strings.TrimSpace(k) == "" || strings.ContainsAny(k, "\r\n:\x00") || strings.ContainsAny(v, "\r\n\x00") {
				verr.add(prefix+".headers."+k, "Ungültiger HTTP-Header.")
			}
		}
		for k, v := range srv.Env {
			if strings.TrimSpace(k) == "" || strings.ContainsAny(k, "=\r\n\x00") || strings.ContainsRune(v, 0) {
				verr.add(prefix+".env."+k, "Ungültige Umgebungsvariable.")
			}
		}
	}
}

var mediaProviderIDRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)

func validateGeminiMediaConfig(g GeminiMediaConfig, verr *ValidationError) {
	if ep := strings.TrimSpace(g.BaseURL); ep != "" {
		u, err := url.Parse(ep)
		if err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") {
			verr.add("gemini.baseUrl", "Gib eine gültige http(s)-Basis-URL für die Gemini API an.")
		} else if u.User != nil || u.RawQuery != "" || u.Fragment != "" {
			verr.add("gemini.baseUrl", "Die Gemini-Basis-URL darf keine Zugangsdaten, Query-Parameter oder Fragmente enthalten.")
		}
	}
	if m := strings.TrimSpace(g.ImageModel); m != "" && !media.ValidateGeminiModel(m) {
		verr.add("gemini.imageModel", "Ungültiger Gemini Imagen-Modellname.")
	}
	if m := strings.TrimSpace(g.VideoModel); m != "" && !media.ValidateGeminiModel(m) {
		verr.add("gemini.videoModel", "Ungültiger Gemini Veo-Modellname.")
	}
	if m := strings.TrimSpace(g.FastVideoModel); m != "" && !media.ValidateGeminiModel(m) {
		verr.add("gemini.fastVideoModel", "Ungültiger Gemini Veo-Fast-Modellname.")
	}
	if g.VideoDurationSeconds != 0 && (g.VideoDurationSeconds < 4 || g.VideoDurationSeconds > 8) {
		verr.add("gemini.videoDurationSeconds", "Die Veo-Videodauer muss zwischen 4 und 8 Sekunden liegen.")
	}
	if r := strings.TrimSpace(g.VideoResolution); r != "" && r != "720p" && r != "1080p" {
		verr.add("gemini.videoResolution", "Erlaubte Auflösungen sind 720p oder 1080p.")
	}
}

func validateMediaBudgets(budgets map[string]ProviderBudgetConfig, verr *ValidationError) {
	if len(budgets) == 0 {
		return
	}
	keys := make([]string, 0, len(budgets))
	for k := range budgets {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, id := range keys {
		p := "budgets." + id
		if !mediaProviderIDRe.MatchString(id) {
			verr.add(p, "Ungültige Provider-ID für Budget-Konfiguration.")
			continue
		}
		b := budgets[id]
		if b.MonthlyCostLimitUSD < 0 {
			verr.add(p+".monthlyCostLimitUsd", "Das monatliche Kostenlimit darf nicht negativ sein.")
		}
		if b.MonthlyAssetLimit < 0 {
			verr.add(p+".monthlyAssetLimit", "Das monatliche Asset-Limit darf nicht negativ sein.")
		}
		if b.WarnThresholdPct != 0 && (b.WarnThresholdPct < 1 || b.WarnThresholdPct > 99) {
			verr.add(p+".warnThresholdPct", "Die Warnschwelle muss zwischen 1 und 99 Prozent liegen.")
		}
	}
}

func validateLLM(data []byte, opts semanticOptions, verr *ValidationError) {
	var c llm.Config
	if err := json.Unmarshal(data, &c); err != nil {
		verr.add("", err.Error())
		return
	}
	c.ApplyDefaults()
	before := len(verr.Fields)

	ids := make([]string, 0, len(c.Adapters))
	for id := range c.Adapters {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		a := c.Adapters[id]
		p := "adapters." + id
		if err := llm.CheckCommand(a.ExtraArgs); err != nil {
			verr.add(p+".extraArgs", "Unzulässiges Argument: "+err.Error())
		}
		if len(a.Override) > 0 && bytes.Contains(a.Override, []byte("--dangerously-skip-permissions")) {
			verr.add(p+".override", "„--dangerously-skip-permissions“ ist nicht erlaubt.")
		}
		if len(a.Override) > 0 && bytes.Contains(a.Override, []byte("bypassPermissions")) {
			verr.add(p+".override", "„bypassPermissions“ ist nicht erlaubt.")
		}
		if a.Preset == "" && !opts.allowCustom {
			verr.add(p+".preset", "Eigene Befehle ohne Preset sind nur mit ZENITCAST_ALLOW_CUSTOM_COMMANDS=true erlaubt.")
			continue
		}
		if opts.presets != nil {
			if a.Preset != "" {
				if _, ok := opts.presets.Get(a.Preset); !ok {
					verr.add(p+".preset", fmt.Sprintf("Unbekanntes Preset „%s“.", a.Preset))
					continue
				}
			}
			if _, err := opts.presets.Resolve(id, a, llm.ResolveOptions{AllowCustomCommands: opts.allowCustom}); err != nil {
				switch {
				case errors.Is(err, llm.ErrDangerousFlag):
					verr.add(p, "„--dangerously-skip-permissions“ ist nicht erlaubt.")
				case errors.Is(err, llm.ErrCustomCommand):
					verr.add(p+".override", "Geänderte Befehle sind nur mit ZENITCAST_ALLOW_CUSTOM_COMMANDS=true erlaubt.")
				default:
					verr.add(p, "Adapter ist ungültig: "+err.Error())
				}
			}
		}
	}
	checkRoute := func(path string, rc llm.RouteConfig) {
		for i, id := range rc.Adapters {
			if _, ok := c.Adapters[id]; !ok {
				verr.add(fmt.Sprintf("%s.adapters.%d", path, i), fmt.Sprintf("Unbekannter Adapter „%s“.", id))
			}
		}
	}
	if len(c.Adapters) > 0 {
		checkRoute("routing.default", c.Routing.Default)
	}
	tasks := make([]string, 0, len(c.Routing.Tasks))
	for t := range c.Routing.Tasks {
		tasks = append(tasks, t)
	}
	sort.Strings(tasks)
	for _, t := range tasks {
		checkRoute("routing.tasks."+t, c.Routing.Tasks[t])
	}
	// Safety net: whatever llm.Validate rejects must not be stored.
	if len(verr.Fields) == before {
		if err := c.Validate(); err != nil {
			verr.add("", err.Error())
		}
	}
}
