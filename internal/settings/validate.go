package settings

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math/big"
	"slices"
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
	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/llm"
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
	c.AssertFormat()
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

func formatRat(r *big.Rat) string {
	if r == nil {
		return "0"
	}
	if r.IsInt() {
		return r.Num().String()
	}
	return strings.TrimRight(strings.TrimRight(r.FloatString(6), "0"), ".")
}

func germanPatternMessage(pattern string) string {
	switch pattern {
	case `^([01][0-9]|2[0-3]):[0-5][0-9]$`:
		return "Ungültige Uhrzeit (erwartet HH:MM, z. B. 09:00)."
	case `^#[0-9A-Fa-f]{6}$`, `^$|^#[0-9A-Fa-f]{6}$`:
		return "Ungültiger Hex-Farbwert (erwartet #RRGGBB)."
	case `^[1-9][0-9]{0,2}:[1-9][0-9]{0,2}$`, `^$|^[1-9][0-9]{0,2}:[1-9][0-9]{0,2}$`:
		return "Ungültiges Seitenverhältnis (z. B. 4:5 oder 16:9)."
	case `^$|^[a-z][a-z0-9-]{4,29}$`:
		return "Ungültige GCP-Projekt-ID (5–30 Zeichen, Beginn mit Kleinbuchstabe, nur a-z, 0-9 und -)."
	case `^$|^[a-z0-9-]{2,32}$`:
		return "Ungültige GCP-Region (2–32 Zeichen, nur a-z, 0-9 und -)."
	case `^https?://\S+$`:
		return "Muss eine gültige http- oder https-URL sein."
	case `^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`:
		return "Ungültige UUID."
	case `^[a-zA-Z]{2,3}(-[a-zA-Z0-9]{2,8})*$`:
		return "Ungültiger Sprachcode (z. B. de oder en-US)."
	case `^#?[\p{L}\p{N}_]+$`:
		return "Ungültiger Hashtag (keine Leer- oder Sonderzeichen)."
	case `^(mcp:[a-z0-9][a-z0-9_-]{0,63}:[A-Za-z0-9][A-Za-z0-9._:-]{0,127}|[a-z0-9][a-z0-9_-]{0,63})$`:
		return "Ungültiges Routing-Ziel (erwartet Provider-ID oder mcp:<serverId>:<tool>)."
	case `^$|^[a-z0-9][a-z0-9_-]{0,63}$`:
		return "Ungültiger Slug (nur Kleinbuchstaben, Ziffern, - und _)."
	case `^$|^[A-Z0-9][A-Z0-9-]{0,15}$`:
		return "Ungültiges Ticket-Präfix (nur Großbuchstaben, Ziffern und -)."
	default:
		return "Ungültiges Format."
	}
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
		return "Muss mindestens " + formatRat(k.Want) + " sein."
	case *kind.Maximum:
		return "Darf höchstens " + formatRat(k.Want) + " sein."
	case *kind.ExclusiveMinimum:
		return "Muss größer als " + formatRat(k.Want) + " sein."
	case *kind.ExclusiveMaximum:
		return "Muss kleiner als " + formatRat(k.Want) + " sein."
	case *kind.MultipleOf:
		return "Muss ein Vielfaches von " + formatRat(k.Want) + " sein."
	case *kind.MinLength:
		if k.Want == 1 {
			return "Darf nicht leer sein."
		}
		return "Muss mindestens " + strconv.Itoa(k.Want) + " Zeichen lang sein."
	case *kind.MaxLength:
		return "Darf höchstens " + strconv.Itoa(k.Want) + " Zeichen lang sein."
	case *kind.Pattern:
		return germanPatternMessage(k.Want)
	case *kind.Format:
		return fmt.Sprintf("Ungültiges Format (erwartet: %s).", k.Want)
	case *kind.MinItems:
		if k.Want == 1 {
			return "Braucht mindestens 1 Eintrag."
		}
		return "Braucht mindestens " + strconv.Itoa(k.Want) + " Einträge."
	case *kind.MaxItems:
		if k.Want == 1 {
			return "Darf höchstens 1 Eintrag haben."
		}
		return "Darf höchstens " + strconv.Itoa(k.Want) + " Einträge haben."
	case *kind.MinProperties:
		if k.Want == 1 {
			return "Braucht mindestens 1 Feld."
		}
		return "Braucht mindestens " + strconv.Itoa(k.Want) + " Felder."
	case *kind.MaxProperties:
		if k.Want == 1 {
			return "Darf höchstens 1 Feld haben."
		}
		return "Darf höchstens " + strconv.Itoa(k.Want) + " Felder haben."
	case *kind.UniqueItems:
		return "Enthält doppelte Einträge."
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
			return
		}
		for i, p := range b.Products {
			if p.URL != "" && !isValidHTTPURL(p.URL) {
				verr.add(fmt.Sprintf("products.%d.url", i), "Muss eine gültige http- oder https-URL sein.")
			}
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
	case KeyCommunity:
		validateCommunity(data, verr)
	}
}

func validateCommunity(data []byte, verr *ValidationError) {
	var c CommunityConfig
	if err := json.Unmarshal(data, &c); err != nil {
		verr.add("", err.Error())
		return
	}
	if c.Discord.PerUserCooldownSeconds < 0 || c.Discord.PerUserCooldownSeconds > 3600 {
		verr.add("discord.perUserCooldownSeconds", "Muss zwischen 0 und 3600 Sekunden liegen.")
	}
	if len(c.Discord.AutoReactionsDefault) > DefaultCommunityMaxAutoReactions {
		verr.add("discord.autoReactionsDefault", fmt.Sprintf("Darf höchstens %d Reaktionen haben.", DefaultCommunityMaxAutoReactions))
	}
	for i, r := range c.Discord.AutoReactionsDefault {
		if strings.TrimSpace(r) == "" {
			verr.add(fmt.Sprintf("discord.autoReactionsDefault.%d", i), "Darf nicht leer sein.")
		}
	}
	if c.Discord.DefaultVoucherSlug != "" && !communitySlugPattern.MatchString(c.Discord.DefaultVoucherSlug) {
		verr.add("discord.defaultVoucherSlug", "Ungültiger Gutschein-Slug (nur Kleinbuchstaben, Ziffern, - und _).")
	}
	if len(c.Instagram.CommentKeywords) > DefaultCommunityMaxCommentKeywords {
		verr.add("instagram.commentKeywords", fmt.Sprintf("Darf höchstens %d Einträge haben.", DefaultCommunityMaxCommentKeywords))
	}
	for i, kw := range c.Instagram.CommentKeywords {
		if strings.TrimSpace(kw) == "" {
			verr.add(fmt.Sprintf("instagram.commentKeywords.%d", i), "Darf nicht leer sein.")
		}
	}
	if c.Support.TicketPrefix != "" && !communityTicketPrefixPattern.MatchString(c.Support.TicketPrefix) {
		verr.add("support.ticketPrefix", "Ungültiges Ticket-Präfix (nur Großbuchstaben, Ziffern und -).")
	}
	if c.Support.SupportURL != "" && !isValidHTTPURL(c.Support.SupportURL) {
		verr.add("support.supportUrl", "Muss eine gültige http- oder https-URL sein.")
	}
	if c.Backend.BaseURL != "" && !isValidHTTPURL(c.Backend.BaseURL) {
		verr.add("backend.baseUrl", "Muss eine gültige http- oder https-URL sein.")
	}
	if c.Backend.SyncIntervalMinutes < 0 || c.Backend.SyncIntervalMinutes > 1440 {
		verr.add("backend.syncIntervalMinutes", "Muss zwischen 0 und 1440 Minuten liegen.")
	}
	if c.Backend.TimeoutSeconds < 0 || c.Backend.TimeoutSeconds > 60 {
		verr.add("backend.timeoutSeconds", "Muss zwischen 0 und 60 Sekunden liegen.")
	}
}

func validateMedia(data []byte, opts semanticOptions, verr *ValidationError) {
	var c MediaConfig
	if err := json.Unmarshal(data, &c); err != nil {
		verr.add("", err.Error())
		return
	}

	providerIDs := make([]string, 0, len(c.Providers))
	for id := range c.Providers {
		providerIDs = append(providerIDs, id)
	}
	sort.Strings(providerIDs)
	for _, id := range providerIDs {
		p := c.Providers[id]
		if p.BaseURL != "" && !isValidHTTPURL(p.BaseURL) {
			verr.add("providers."+id+".baseUrl", "Muss eine gültige http- oder https-URL sein.")
		}
		if p.GCPProjectID != "" && !mediaGCPProjectPattern.MatchString(p.GCPProjectID) {
			verr.add("providers."+id+".gcpProjectId", "Ungültige GCP-Projekt-ID (5–30 Zeichen, Beginn mit Kleinbuchstabe, nur a-z, 0-9 und -).")
		}
		if p.GCPLocation != "" && !mediaGCPLocationPattern.MatchString(p.GCPLocation) {
			verr.add("providers."+id+".gcpLocation", "Ungültige GCP-Region (2–32 Zeichen, nur a-z, 0-9 und -).")
		}
	}

	serversByID := make(map[string]MCPServerConfig, len(c.MCPServers))
	seenIDs := make(map[string]int, len(c.MCPServers))
	for i, srv := range c.MCPServers {
		base := fmt.Sprintf("mcpServers.%d", i)
		if prev, dup := seenIDs[srv.ID]; dup {
			verr.add(base+".id", fmt.Sprintf("Doppelte MCP-Server-ID „%s“ (bereits unter mcpServers.%d definiert).", srv.ID, prev))
		} else {
			seenIDs[srv.ID] = i
			serversByID[srv.ID] = srv
		}
		switch srv.Transport {
		case MCPTransportStreamableHTTP, MCPTransportSSE:
			if strings.TrimSpace(srv.URL) == "" {
				verr.add(base+".url", fmt.Sprintf("Für Transport „%s“ ist eine URL erforderlich.", srv.Transport))
			} else if !isValidHTTPURL(srv.URL) {
				verr.add(base+".url", "Muss eine gültige http- oder https-URL sein.")
			}
		case MCPTransportStdio:
			if !opts.allowCustom {
				verr.add(base+".transport", "MCP-Transport „stdio“ ist nur mit ZENITCAST_ALLOW_CUSTOM_COMMANDS=true erlaubt.")
			}
			if strings.TrimSpace(srv.Command) == "" {
				verr.add(base+".command", "Für Transport „stdio“ ist ein Befehl erforderlich.")
			}
		default:
			verr.add(base+".transport", fmt.Sprintf("Unbekannter Transport „%s“.", srv.Transport))
		}

		toolNames := make([]string, 0, len(srv.ToolMappings))
		for t := range srv.ToolMappings {
			toolNames = append(toolNames, t)
		}
		sort.Strings(toolNames)
		for _, tool := range toolNames {
			if !slices.Contains(srv.AllowedTools, tool) {
				verr.add(base+".toolMappings."+tool, fmt.Sprintf("Tool „%s“ muss in allowedTools freigegeben sein.", tool))
			}
			kind := srv.ToolMappings[tool].Kind
			if kind != MediaToolKindImage && kind != MediaToolKindVideo && kind != MediaToolKindAudio {
				verr.add(base+".toolMappings."+tool+".kind", fmt.Sprintf("Unbekannte Tool-Art „%s“.", kind))
			}
		}
	}

	checkRoute := func(field string, targets []string) {
		for i, raw := range targets {
			p := fmt.Sprintf("routing.%s.%d", field, i)
			t, err := ParseMediaRouteTarget(raw)
			if err != nil {
				verr.add(p, fmt.Sprintf("Ungültiges Routing-Ziel „%s“.", raw))
				continue
			}
			if t.IsMCP() {
				srv, ok := serversByID[t.ServerID]
				if !ok {
					verr.add(p, fmt.Sprintf("Unbekannter MCP-Server „%s“.", t.ServerID))
					continue
				}
				if !slices.Contains(srv.AllowedTools, t.Tool) {
					verr.add(p, fmt.Sprintf("Tool „%s“ ist für MCP-Server „%s“ nicht in allowedTools freigegeben.", t.Tool, t.ServerID))
				}
				continue
			}
			if _, ok := c.Providers[t.Provider]; !ok {
				verr.add(p, fmt.Sprintf("Unbekannter Medien-Provider „%s“.", t.Provider))
			}
		}
	}
	checkRoute("image", c.Routing.Image)
	checkRoute("video", c.Routing.Video)
	checkRoute("imageToVideo", c.Routing.ImageToVideo)
	checkRoute("audioTts", c.Routing.AudioTTS)
	checkRoute("audioSfx", c.Routing.AudioSFX)
	checkRoute("audioMusic", c.Routing.AudioMusic)

	switch c.Defaults.ReelAudioMode {
	case "", ReelAudioModeVoiceover, ReelAudioModeVoiceoverBed, ReelAudioModeSilence, ReelAudioModeAmbient:
	default:
		verr.add("defaults.reelAudioMode", fmt.Sprintf("Unbekannter Reel-Audiomodus „%s“.", c.Defaults.ReelAudioMode))
	}

	switch c.Storage.Backend {
	case "", StorageBackendLocal:
		if c.Storage.S3.Endpoint != "" && !isValidHTTPURL(c.Storage.S3.Endpoint) {
			verr.add("storage.s3.endpoint", "Muss eine gültige http- oder https-URL sein.")
		}
	case StorageBackendS3, StorageBackendHybrid:
		if strings.TrimSpace(c.Storage.S3.Endpoint) == "" {
			verr.add("storage.s3.endpoint", fmt.Sprintf("Für Speicher-Backend „%s“ ist ein Endpoint erforderlich.", c.Storage.Backend))
		} else if !isValidHTTPURL(c.Storage.S3.Endpoint) {
			verr.add("storage.s3.endpoint", "Muss eine gültige http- oder https-URL sein.")
		}
		if strings.TrimSpace(c.Storage.S3.Bucket) == "" {
			verr.add("storage.s3.bucket", fmt.Sprintf("Für Speicher-Backend „%s“ ist ein Bucket erforderlich.", c.Storage.Backend))
		}
		if strings.TrimSpace(c.Storage.S3.Region) == "" {
			verr.add("storage.s3.region", fmt.Sprintf("Für Speicher-Backend „%s“ ist eine Region erforderlich.", c.Storage.Backend))
		}
	default:
		verr.add("storage.backend", fmt.Sprintf("Unbekanntes Speicher-Backend „%s“.", c.Storage.Backend))
	}

	if c.Autopilot.DailyTime != "" && !autopilotTimePattern.MatchString(c.Autopilot.DailyTime) {
		verr.add("autopilot.dailyTime", "Ungültige Uhrzeit (erwartet HH:MM, z. B. 09:00).")
	}
	if c.Autopilot.LookbackDays != 0 && (c.Autopilot.LookbackDays < 7 || c.Autopilot.LookbackDays > 365) {
		verr.add("autopilot.lookbackDays", "Muss zwischen 7 und 365 Tagen liegen.")
	}
	if c.Autopilot.MaxPostsPerDay != 0 && (c.Autopilot.MaxPostsPerDay < 1 || c.Autopilot.MaxPostsPerDay > 10) {
		verr.add("autopilot.maxPostsPerDay", "Muss zwischen 1 und 10 Beiträgen pro Tag liegen.")
	}
	switch c.Autopilot.PreferredMediaKind {
	case "", AutopilotMediaKindAuto, AutopilotMediaKindNone, AutopilotMediaKindImage, AutopilotMediaKindVideo, AutopilotMediaKindAudio:
	default:
		verr.add("autopilot.preferredMediaKind", fmt.Sprintf("Unbekannte bevorzugte Medienart „%s“.", c.Autopilot.PreferredMediaKind))
	}
	if c.Autopilot.AutoSchedule && !c.Autopilot.AutoApprove {
		verr.add("autopilot.autoSchedule", "Automatische Einplanung erfordert aktivierte automatische Freigabe (autoApprove).")
	}
	for i, plat := range c.Autopilot.TargetPlatforms {
		if strings.TrimSpace(plat) == "" || !mediaPlatformPattern.MatchString(plat) {
			verr.add(fmt.Sprintf("autopilot.targetPlatforms.%d", i), fmt.Sprintf("Ungültige Plattform-ID „%s“.", plat))
		}
	}

	validateBrandStyleProfileSemantic("brandStyle", c.BrandStyle, verr)
	for i := range c.BrandStylePresets {
		validateBrandStyleProfileSemantic(fmt.Sprintf("brandStylePresets.%d.profile", i), &c.BrandStylePresets[i].Profile, verr)
	}
}

func validateBrandStyleProfileSemantic(prefix string, bs *domain.BrandStyleProfile, verr *ValidationError) {
	if bs == nil {
		return
	}
	if bs.SampleCount < 0 {
		verr.add(prefix+".sampleCount", "Darf nicht negativ sein.")
	}
	if bs.AnalyzedImages < 0 {
		verr.add(prefix+".analyzedImages", "Darf nicht negativ sein.")
	}
	if len(bs.ColorPalette) > 12 {
		verr.add(prefix+".colorPalette", "Darf höchstens 12 Einträge haben.")
	}
	for i, col := range bs.ColorPalette {
		if !mediaHexColorPattern.MatchString(col) {
			verr.add(fmt.Sprintf("%s.colorPalette.%d", prefix, i), fmt.Sprintf("Ungültiger Hex-Farbwert „%s“ (erwartet #RRGGBB).", col))
		}
	}
	if bs.ColorRoles != nil {
		for _, role := range []struct {
			name  string
			value string
		}{
			{"background", bs.ColorRoles.Background},
			{"surface", bs.ColorRoles.Surface},
			{"accent", bs.ColorRoles.Accent},
			{"text", bs.ColorRoles.Text},
		} {
			if role.value != "" && !mediaHexColorPattern.MatchString(role.value) {
				verr.add(prefix+".colorRoles."+role.name, fmt.Sprintf("Ungültiger Hex-Farbwert „%s“ (erwartet #RRGGBB).", role.value))
			}
		}
	}
	if len(bs.VisualElements) > 12 {
		verr.add(prefix+".visualElements", "Darf höchstens 12 Einträge haben.")
	}
	if bs.VisionAnalyzedImages < 0 {
		verr.add(prefix+".visionAnalyzedImages", "Darf nicht negativ sein.")
	}
	if bs.ImageCount < 0 {
		verr.add(prefix+".imageCount", "Darf nicht negativ sein.")
	}
	if bs.VideoCount < 0 {
		verr.add(prefix+".videoCount", "Darf nicht negativ sein.")
	}
	if bs.CarouselCount < 0 {
		verr.add(prefix+".carouselCount", "Darf nicht negativ sein.")
	}
	if bs.PreferredAspectRatio != "" && !mediaAspectRatioPattern.MatchString(bs.PreferredAspectRatio) {
		verr.add(prefix+".preferredAspectRatio", "Ungültiges Seitenverhältnis (z. B. 4:5 oder 16:9).")
	}
	switch bs.PreferredMediaKind {
	case "", AutopilotMediaKindAuto, AutopilotMediaKindNone, AutopilotMediaKindImage, AutopilotMediaKindVideo, AutopilotMediaKindAudio, "carousel":
	default:
		verr.add(prefix+".preferredMediaKind", fmt.Sprintf("Unbekannte bevorzugte Medienart „%s“.", bs.PreferredMediaKind))
	}
	if len(bs.SignatureHashtags) > 30 {
		verr.add(prefix+".signatureHashtags", "Darf höchstens 30 Einträge haben.")
	}
	if len(bs.DoRules) > 20 {
		verr.add(prefix+".doRules", "Darf höchstens 20 Einträge haben.")
	}
	if len(bs.DontRules) > 20 {
		verr.add(prefix+".dontRules", "Darf höchstens 20 Einträge haben.")
	}
	if len(bs.TopSamples) > 12 {
		verr.add(prefix+".topSamples", "Darf höchstens 12 Einträge haben.")
	}
	for i, sample := range bs.TopSamples {
		if sample.Likes < 0 {
			verr.add(fmt.Sprintf("%s.topSamples.%d.likes", prefix, i), "Darf nicht negativ sein.")
		}
		if sample.Comments < 0 {
			verr.add(fmt.Sprintf("%s.topSamples.%d.comments", prefix, i), "Darf nicht negativ sein.")
		}
		if sample.Permalink != "" && !isValidHTTPURL(sample.Permalink) {
			verr.add(fmt.Sprintf("%s.topSamples.%d.permalink", prefix, i), "Muss eine gültige http- oder https-URL sein.")
		}
		if sample.AspectRatio != "" && !mediaAspectRatioPattern.MatchString(sample.AspectRatio) {
			verr.add(fmt.Sprintf("%s.topSamples.%d.aspectRatio", prefix, i), "Ungültiges Seitenverhältnis (z. B. 4:5 oder 16:9).")
		}
		if sample.SlideCount < 0 {
			verr.add(fmt.Sprintf("%s.topSamples.%d.slideCount", prefix, i), "Darf nicht negativ sein.")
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
		if len(a.Override) > 0 && jsonContainsToken(a.Override, "--dangerously-skip-permissions") {
			verr.add(p+".override", "„--dangerously-skip-permissions“ ist nicht erlaubt.")
		}
		if len(a.Override) > 0 && jsonContainsToken(a.Override, "bypassPermissions") {
			verr.add(p+".override", "„bypassPermissions“ ist nicht erlaubt.")
		}
		if a.Preset == "" && !opts.allowCustom {
			verr.add(p+".preset", "Eigene Befehle ohne Preset sind nur mit ZENITCAST_ALLOW_CUSTOM_COMMANDS=true erlaubt.")
			continue
		}
		if opts.presets == nil && !opts.allowCustom {
			if len(a.ExtraArgs) > 0 {
				verr.add(p+".extraArgs", "Zusätzliche Argumente sind nur mit ZENITCAST_ALLOW_CUSTOM_COMMANDS=true erlaubt.")
			}
			if overrideModifiesCommand(a.Override) {
				verr.add(p+".override", "Geänderte Befehle sind nur mit ZENITCAST_ALLOW_CUSTOM_COMMANDS=true erlaubt.")
			}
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
					hasBypass := jsonContainsToken(a.Override, "bypassPermissions") ||
						slices.ContainsFunc(a.ExtraArgs, func(s string) bool { return strings.Contains(s, "bypassPermissions") })
					hasSkip := jsonContainsToken(a.Override, "--dangerously-skip-permissions") ||
						slices.ContainsFunc(a.ExtraArgs, func(s string) bool { return strings.Contains(s, "--dangerously-skip-permissions") })
					if hasBypass && !hasSkip {
						verr.add(p, "„bypassPermissions“ ist nicht erlaubt.")
					} else {
						verr.add(p, "„--dangerously-skip-permissions“ ist nicht erlaubt.")
					}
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

// overrideModifiesCommand reports whether an adapter override patch touches
// command execution fields (used when preset resolution is unavailable).
func overrideModifiesCommand(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return false
	}
	var m map[string]any
	if err := json.Unmarshal(trimmed, &m); err != nil {
		return true
	}
	for k, v := range m {
		switch strings.ToLower(k) {
		case "install", "uninstall", "login", "credentials":
			return true
		case "invoke":
			inv, ok := v.(map[string]any)
			if !ok {
				return true
			}
			for ik := range inv {
				switch strings.ToLower(ik) {
				case "command", "args", "env", "promptvia", "modelarg":
					return true
				}
			}
		}
	}
	return false
}

// jsonContainsToken reports whether raw contains token inside any decoded JSON
// string value or object key (catching JSON unicode escapes such as \u002d).
// It falls back to raw byte matching if raw is not valid JSON.
func jsonContainsToken(raw json.RawMessage, token string) bool {
	if len(raw) == 0 {
		return false
	}
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return bytes.Contains(raw, []byte(token))
	}
	return valueContainsToken(v, token)
}

func valueContainsToken(v any, token string) bool {
	switch x := v.(type) {
	case string:
		return strings.Contains(x, token)
	case []any:
		for _, elem := range x {
			if valueContainsToken(elem, token) {
				return true
			}
		}
	case map[string]any:
		for k, elem := range x {
			if strings.Contains(k, token) || valueContainsToken(elem, token) {
				return true
			}
		}
	}
	return false
}
