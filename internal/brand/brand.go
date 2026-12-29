// Package brand turns the "brand" configuration document into the brand
// voice block that is placed before every prompt, and checks generated texts
// for forbidden phrases.
package brand

import (
	"fmt"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
)

// Forms of address.
const (
	AddressDu  = "du"
	AddressSie = "sie"
)

// WarningForbiddenPhrase is the warning code for a forbidden phrase.
const WarningForbiddenPhrase = "forbidden-phrase"

// Config is the "brand" configuration document.
type Config struct {
	// Name of the brand or company, e.g. "Example GmbH".
	Name string `json:"name"`
	// Description: one or two sentences about the company and its audience.
	Description string `json:"description"`
	// Language of generated posts (BCP 47, e.g. "de").
	Language string `json:"language"`
	// Tone, e.g. "locker, kompetent".
	Tone string `json:"tone"`
	// Address: "du" or "sie".
	Address string `json:"address"`
	// Guidelines are additional rules, one per entry.
	Guidelines []string `json:"guidelines"`
	// ForbiddenPhrases must never appear in a post; they are also checked
	// after generation.
	ForbiddenPhrases []string `json:"forbiddenPhrases"`
	// DefaultHashtags without or with leading '#'.
	DefaultHashtags []string        `json:"defaultHashtags"`
	Products        []Product       `json:"products"`
	CTAs            []string        `json:"ctas"`
	Examples        []Example       `json:"examples"`
	ContentPillars  []ContentPillar `json:"contentPillars,omitempty"`
	StyleRules      StyleRules      `json:"styleRules,omitempty"`
}

// Preferred media provider values for a content pillar.
const (
	PillarMediaSocialCard = "social-card"
	PillarMediaAI         = "ai"
	PillarMediaAuto       = "auto"
)

// ContentPillar defines a recurring content theme with cadence weighting and
// media defaults for autopilot rotation.
type ContentPillar struct {
	ID                     string   `json:"id"`
	Name                   string   `json:"name"`
	Description            string   `json:"description,omitempty"`
	CadenceWeight          int      `json:"cadenceWeight,omitempty"`
	PreferredMediaProvider string   `json:"preferredMediaProvider,omitempty"`
	PreferredMediaKind     string   `json:"preferredMediaKind,omitempty"`
	PreferredVideoModel    string   `json:"preferredVideoModel,omitempty"`
	BrowserAuthMode        string   `json:"browserAuthMode,omitempty"`
	BrowserRoutes          []string `json:"browserRoutes,omitempty"`
	PreferredCardTemplate  string   `json:"preferredCardTemplate,omitempty"`
	RequireLiveContextTag  string   `json:"requireLiveContextTag,omitempty"`
	TargetPlatforms        []string `json:"targetPlatforms,omitempty"`
	Enabled                *bool    `json:"enabled,omitempty"`
}

// IsEnabled reports whether the pillar participates in rotation (defaults to true).
func (p ContentPillar) IsEnabled() bool {
	return p.Enabled == nil || *p.Enabled
}

// Weight returns the effective positive cadence weight (defaults to 1).
func (p ContentPillar) Weight() int {
	if p.CadenceWeight <= 0 {
		return 1
	}
	return p.CadenceWeight
}

// StyleRules configures deterministic language and formatting checks.
type StyleRules struct {
	ForbidEmojis              bool `json:"forbidEmojis,omitempty"`
	ForbidEmDash              bool `json:"forbidEmDash,omitempty"`
	ForbidAllCapsLabels       bool `json:"forbidAllCapsLabels,omitempty"`
	RequireGermanNumberFormat bool `json:"requireGermanNumberFormat,omitempty"`
}

// Product is something the brand offers, with its landing page.
type Product struct {
	Name        string   `json:"name"`
	Description string   `json:"description"`
	URL         string   `json:"url,omitempty"`
	Keywords    []string `json:"keywords,omitempty"`
}

// Example is a sample post in the desired style.
type Example struct {
	Platform string `json:"platform,omitempty"`
	Text     string `json:"text"`
}

// Hashtags returns the default hashtags normalised to "#tag" form, without
// empty entries and duplicates (case-insensitive).
func (c Config) Hashtags() []string {
	out := make([]string, 0, len(c.DefaultHashtags))
	seen := map[string]bool{}
	for _, h := range c.DefaultHashtags {
		h = strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(h), "#"))
		if h == "" || seen[strings.ToLower(h)] {
			continue
		}
		seen[strings.ToLower(h)] = true
		out = append(out, "#"+h)
	}
	return out
}

// Render returns the brand voice block (German, Markdown-like) that the
// prompt builder places first in every prompt. Empty fields are omitted.
func Render(c Config) string {
	var b strings.Builder
	b.WriteString("## Markenstimme\n")
	if name := strings.TrimSpace(c.Name); name != "" {
		fmt.Fprintf(&b, "Du schreibst Social-Media-Beiträge für %s.", name)
		if d := strings.TrimSpace(c.Description); d != "" {
			b.WriteString(" " + d)
		}
		b.WriteString("\n")
	} else if d := strings.TrimSpace(c.Description); d != "" {
		b.WriteString(d + "\n")
	}
	if tone := strings.TrimSpace(c.Tone); tone != "" {
		fmt.Fprintf(&b, "Tonalität: %s\n", tone)
	}
	switch strings.ToLower(strings.TrimSpace(c.Address)) {
	case AddressDu:
		b.WriteString("Anrede: Sprich die Leserinnen und Leser mit „du“ an (Du-Form), nie mit „Sie“.\n")
	case AddressSie:
		b.WriteString("Anrede: Sprich die Leserinnen und Leser mit „Sie“ an (Sie-Form), nie mit „du“.\n")
	}
	if lang := strings.TrimSpace(c.Language); lang != "" {
		fmt.Fprintf(&b, "Sprache: %s\n", lang)
	}
	writeList(&b, "Richtlinien", c.Guidelines)
	var styleHints []string
	if c.StyleRules.ForbidEmojis {
		styleHints = append(styleHints, "keine Emojis")
	}
	if c.StyleRules.ForbidEmDash {
		styleHints = append(styleHints, "keine Gedankenstriche als Satzbau")
	}
	if c.StyleRules.ForbidAllCapsLabels {
		styleHints = append(styleHints, "keine Versal-Labels, normale Groß- und Kleinschreibung")
	}
	if c.StyleRules.RequireGermanNumberFormat {
		styleHints = append(styleHints, "deutsches Zahlenformat mit Komma und Leerzeichen vor Einheit/Währung (z. B. 1,98 € oder 100 %)")
	}
	if len(styleHints) > 0 {
		fmt.Fprintf(&b, "Formale Stilregeln: %s.\n", strings.Join(styleHints, "; "))
	}
	// Same list the checker uses: without duplicate variants and without
	// phrases that are invisible after normalisation.
	if phrases := c.Checker().display; len(phrases) > 0 {
		quoted := make([]string, len(phrases))
		for i, p := range phrases {
			quoted[i] = "„" + p + "“"
		}
		fmt.Fprintf(&b, "Verwende niemals diese Formulierungen: %s\n", strings.Join(quoted, ", "))
	}
	if tags := c.Hashtags(); len(tags) > 0 {
		fmt.Fprintf(&b, "Standard-Hashtags (nur soweit die Plattformregeln Hashtags erlauben, höchstens so viele wie dort angegeben): %s\n", strings.Join(tags, " "))
	}
	if len(c.Products) > 0 {
		b.WriteString("Produkte:\n")
		for _, p := range c.Products {
			if strings.TrimSpace(p.Name) == "" {
				continue
			}
			line := "- " + strings.TrimSpace(p.Name)
			if d := strings.TrimSpace(p.Description); d != "" {
				line += ": " + d
			}
			if u := strings.TrimSpace(p.URL); u != "" {
				line += " (Link: " + u + ")"
			}
			b.WriteString(line + "\n")
		}
	}
	writeList(&b, "Mögliche Handlungsaufforderungen", c.CTAs)
	examples := 0
	for _, e := range c.Examples {
		text := strings.TrimSpace(e.Text)
		if text == "" {
			continue
		}
		if examples == 0 {
			b.WriteString("Beispiele für den gewünschten Stil (nicht wörtlich übernehmen):\n")
		}
		examples++
		if plat := strings.TrimSpace(e.Platform); plat != "" {
			fmt.Fprintf(&b, "Beispiel %d (%s):\n", examples, plat)
		} else {
			fmt.Fprintf(&b, "Beispiel %d:\n", examples)
		}
		fence := quoteFence(text)
		b.WriteString(fence + "\n" + text + "\n" + fence + "\n")
	}
	return b.String()
}

// quoteFence returns a run of '"' characters (at least 3) strictly longer than
// any consecutive '"' run inside text so examples cannot close their fence.
func quoteFence(text string) string {
	longest, cur := 0, 0
	for _, r := range text {
		if r == '"' {
			cur++
			if cur > longest {
				longest = cur
			}
		} else {
			cur = 0
		}
	}
	if longest < 3 {
		return `"""`
	}
	return strings.Repeat(`"`, longest+1)
}

func writeList(b *strings.Builder, title string, items []string) {
	items = nonEmpty(items)
	if len(items) == 0 {
		return
	}
	b.WriteString(title + ":\n")
	for _, it := range items {
		b.WriteString("- " + it + "\n")
	}
}

func nonEmpty(in []string) []string {
	out := make([]string, 0, len(in))
	for _, s := range in {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	return out
}

// Checker finds forbidden phrases in a text. Matching is case-insensitive,
// treats any run of whitespace in a phrase as matching any whitespace run in
// the text, and respects word boundaries: "Abo" does not match "Abonnent",
// but a phrase that itself starts or ends with a non-word character (e.g.
// "100%") is matched without a boundary on that side. Phrases and text are
// compared in NFKC form with invisible format characters (soft hyphen,
// zero-width space, word joiner, …) removed and full Unicode case folding
// applied, so decomposed umlauts, fullwidth letters or a "&shy;" copied from
// a source do not hide a phrase, and "ß" matches "SS" ("größte" is found in
// "GRÖSSTE") in either direction.
type Checker struct {
	phrases []string // original spelling, for warnings
	display []string // visible, whitespace-collapsed spelling, for the prompt
	res     []*regexp.Regexp
}

// NewChecker compiles the phrases. Empty phrases, phrases that are empty
// after normalisation and variants of an earlier phrase (differing only in
// case, whitespace, invisible characters, Unicode form or ß/ss) are
// ignored; the first spelling wins.
func NewChecker(phrases []string) *Checker {
	c := &Checker{}
	seen := map[string]bool{}
	for _, p := range nonEmpty(phrases) {
		n := normalize(p)
		// A phrase of invisible characters only would compile to an
		// empty pattern that matches every text.
		k := strings.Join(strings.Fields(n), " ")
		if k == "" || seen[k] {
			continue
		}
		seen[k] = true
		c.phrases = append(c.phrases, p)
		c.display = append(c.display, strings.Join(strings.Fields(stripFormat(p)), " "))
		c.res = append(c.res, compilePhrase(k))
	}
	return c
}

// Checker returns a checker for the configured forbidden phrases.
func (c Config) Checker() *Checker { return NewChecker(c.ForbiddenPhrases) }

const wordClass = `\p{L}\p{N}_`

func isWordRune(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' }

func compilePhrase(p string) *regexp.Regexp {
	words := strings.Fields(p)
	if len(words) == 0 {
		return regexp.MustCompile(`[^\s\S]`)
	}
	firstWord, lastWord := words[0], words[len(words)-1]
	for i, w := range words {
		words[i] = regexp.QuoteMeta(w)
	}
	// RE2's \s is ASCII-only; match every rune unicode.IsSpace accepts, as
	// strings.Fields does (e.g. U+00A0, U+202F).
	expr := strings.Join(words, `[\s\v\x{85}\p{Z}]+`)
	first, _ := utf8.DecodeRuneInString(firstWord)
	last, _ := utf8.DecodeLastRuneInString(lastWord)
	if isWordRune(first) {
		expr = `(?:^|[^` + wordClass + `])` + expr
	}
	if isWordRune(last) {
		expr += `(?:$|[^` + wordClass + `])`
	}
	return regexp.MustCompile(`(?is)` + expr)
}

// normalize removes invisible format characters (Unicode category Cf) and
// returns the case-folded NFKC form of s.
func normalize(s string) string {
	return cases.Fold().String(norm.NFKC.String(stripFormat(s)))
}

// stripFormat removes invisible format characters (Unicode category Cf).
func stripFormat(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.Is(unicode.Cf, r) {
			return -1
		}
		return r
	}, s)
}

// Matches returns the configured phrases (original spelling) found in text,
// in configuration order.
func (c *Checker) Matches(text string) []string {
	if c == nil || len(c.res) == 0 {
		return nil
	}
	text = normalize(text)
	var out []string
	for i, re := range c.res {
		if re.MatchString(text) {
			out = append(out, c.phrases[i])
		}
	}
	return out
}

// Check returns one warning with code WarningForbiddenPhrase per phrase found.
// The result is empty (not nil) when nothing matches.
func (c *Checker) Check(text string) []domain.Warning {
	out := []domain.Warning{}
	for _, p := range c.Matches(text) {
		out = append(out, domain.Warning{
			Code:    WarningForbiddenPhrase,
			Message: fmt.Sprintf("Verbotene Formulierung gefunden: „%s“", p),
		})
	}
	return out
}

// Check is a shortcut for NewChecker(phrases).Check(text).
func Check(text string, phrases []string) []domain.Warning {
	return NewChecker(phrases).Check(text)
}
