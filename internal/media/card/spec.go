package card

import (
	"image"
	"regexp"
	"strings"
)

// Template identifiers for deterministic Zenit social cards.
const (
	TemplateChangelog = "changelog"
	TemplateHardware  = "hardware"
	TemplatePricing   = "pricing"
	TemplateDiscount  = "discount"
	TemplatePromo     = "promo" // alias for TemplateDiscount
	TemplateTip       = "tip"
	TemplateStatus    = "status"
	TemplateSpotlight = "spotlight"
	TemplateQuote     = "quote"
	TemplateEvent     = "event"
)

// AllTemplates lists the 9 canonical template IDs in display order.
var AllTemplates = []string{
	TemplateChangelog,
	TemplateHardware,
	TemplatePricing,
	TemplateDiscount,
	TemplateTip,
	TemplateStatus,
	TemplateSpotlight,
	TemplateQuote,
	TemplateEvent,
}

// ChangelogEntry represents a categorized release note row.
type ChangelogEntry struct {
	Category string `json:"category"` // Neu, Verbessert, Behoben, Sicherheit
	Text     string `json:"text"`
}

// SpecItem represents one hardware specification tile or pricing hairline row.
type SpecItem struct {
	Label    string `json:"label"`
	Value    string `json:"value"`
	Subtext  string `json:"subtext,omitempty"`
	Featured bool   `json:"featured,omitempty"`
}

// Spec describes a deterministic social card to render.
type Spec struct {
	Template       string   `json:"template"`
	AspectRatio    string   `json:"aspectRatio,omitempty"`
	Category       string   `json:"category,omitempty"`
	Badge          string   `json:"badge,omitempty"`
	Headline       string   `json:"headline"`
	HeadlineAccent string   `json:"headlineAccent,omitempty"`
	Subline        string   `json:"subline,omitempty"`
	Highlights     []string `json:"highlights,omitempty"`
	CTA            string   `json:"cta,omitempty"`
	FooterURL      string   `json:"footerUrl,omitempty"`
	OutputMIME     string   `json:"outputMime,omitempty"` // "image/png" or "image/jpeg"

	// Changelog fields
	Version       string           `json:"version,omitempty"`
	ChangelogSlug string           `json:"changelogSlug,omitempty"`
	Entries       []ChangelogEntry `json:"entries,omitempty"`

	// Hardware / structured spec row fields
	Specs    []SpecItem `json:"specs,omitempty"`
	Location string     `json:"location,omitempty"`

	// Pricing fields
	Price       string `json:"price,omitempty"`
	PricePrefix string `json:"pricePrefix,omitempty"`
	PriceUnit   string `json:"priceUnit,omitempty"`
	PriceNote   string `json:"priceNote,omitempty"`

	// Discount / promo fields
	MetricValue string `json:"metricValue,omitempty"`
	MetricLabel string `json:"metricLabel,omitempty"`
	PromoCode   string `json:"promoCode,omitempty"`
	ValidUntil  string `json:"validUntil,omitempty"`

	// Status fields
	StatusKind   string `json:"statusKind,omitempty"` // "incident"|"störung", "maintenance"|"wartung", "resolved"|"behoben", "info"
	StatusWindow string `json:"statusWindow,omitempty"`

	// Quote fields
	QuoteText   string `json:"quoteText,omitempty"`
	QuoteAuthor string `json:"quoteAuthor,omitempty"`
	QuoteRole   string `json:"quoteRole,omitempty"`

	// Seasonal / Zenit-Hosting Event fields
	EventDateLabel string `json:"eventDateLabel,omitempty"`
	SeasonalTheme  string `json:"seasonalTheme,omitempty"` // easter, christmas, newyear, halloween, blackfriday, summer, gaming
	EventAccent    string `json:"eventAccent,omitempty"`   // optional #RRGGBB override (contrast-guarded)

	// Hybrid background image (not JSON-serialized).
	BackgroundImage image.Image `json:"-"`
}

// NormalizeTemplate maps aliases (such as "promo" -> "discount") and validates
// known template identifiers. Unknown values return "".
func NormalizeTemplate(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case TemplateChangelog:
		return TemplateChangelog
	case TemplateHardware:
		return TemplateHardware
	case TemplatePricing:
		return TemplatePricing
	case TemplateDiscount, TemplatePromo:
		return TemplateDiscount
	case TemplateTip:
		return TemplateTip
	case TemplateStatus:
		return TemplateStatus
	case TemplateSpotlight:
		return TemplateSpotlight
	case TemplateQuote:
		return TemplateQuote
	case TemplateEvent, "seasonal", "holiday", "feiertag":
		return TemplateEvent
	default:
		return ""
	}
}

// ValidTemplate reports whether t is one of the supported templates or aliases.
func ValidTemplate(t string) bool {
	return NormalizeTemplate(t) != ""
}

// DimensionsForAspectRatio returns pixel width and height for a supported ratio.
func DimensionsForAspectRatio(aspectRatio string) (width, height int) {
	switch strings.TrimSpace(aspectRatio) {
	case "4:5":
		return 1080, 1350
	case "1:1":
		return 1080, 1080
	case "9:16":
		return 1080, 1920
	case "16:9":
		return 1280, 720
	case "4:3":
		return 1200, 900
	case "5:4":
		return 1200, 960
	case "3:4":
		return 900, 1200
	default:
		return 1080, 1350
	}
}

// Normalize clamps and fills sensible defaults on s while preserving explicit
// newlines and stripping emojis so zero tofu boxes can render.
func (s *Spec) Normalize(defaultTemplate string) {
	tpl := NormalizeTemplate(s.Template)
	if tpl == "" {
		tpl = NormalizeTemplate(defaultTemplate)
	}
	if tpl == "" {
		tpl = TemplateSpotlight
	}
	s.Template = tpl

	switch strings.TrimSpace(s.AspectRatio) {
	case "4:5", "1:1", "9:16", "16:9", "4:3", "5:4", "3:4":
		s.AspectRatio = strings.TrimSpace(s.AspectRatio)
	default:
		s.AspectRatio = "4:5"
	}

	s.Category = cleanSingleLine(s.Category, 32)
	s.Badge = cleanSingleLine(s.Badge, 40)
	s.Headline = cleanMultiline(s.Headline, 180)
	s.HeadlineAccent = cleanMultiline(s.HeadlineAccent, 120)
	s.Subline = cleanMultiline(s.Subline, 320)
	s.CTA = cleanSingleLine(s.CTA, 48)
	s.FooterURL = cleanSingleLine(s.FooterURL, 80)
	s.Version = cleanSingleLine(s.Version, 32)
	s.ChangelogSlug = strings.Trim(cleanSingleLine(s.ChangelogSlug, 80), "/")
	s.Location = cleanSingleLine(s.Location, 80)
	s.Price = cleanSingleLine(s.Price, 36)
	s.PricePrefix = cleanSingleLine(s.PricePrefix, 16)
	s.PriceUnit = cleanSingleLine(s.PriceUnit, 32)
	s.PriceNote = cleanSingleLine(s.PriceNote, 96)
	s.MetricValue = cleanSingleLine(s.MetricValue, 24)
	s.MetricLabel = cleanSingleLine(s.MetricLabel, 60)
	s.PromoCode = cleanSingleLine(s.PromoCode, 32)
	s.ValidUntil = cleanSingleLine(s.ValidUntil, 64)
	s.StatusWindow = cleanSingleLine(s.StatusWindow, 80)
	s.QuoteText = cleanMultiline(s.QuoteText, 360)
	s.QuoteAuthor = cleanSingleLine(s.QuoteAuthor, 64)
	s.QuoteRole = cleanSingleLine(s.QuoteRole, 80)

	s.StatusKind = normalizeStatusKind(s.StatusKind)

	if s.Headline == "" {
		if s.Template == TemplateQuote && s.QuoteText != "" {
			s.Headline = s.QuoteText
		} else {
			s.Headline = defaultHeadline(s.Template)
		}
	}
	if s.Template == TemplateQuote && s.QuoteText == "" {
		s.QuoteText = s.Headline
	}
	if s.Badge == "" {
		s.Badge = defaultBadge(s.Template, s.StatusKind)
	}
	if s.Category == "" {
		s.Category = defaultCategory(s.Template, s.StatusKind)
	}
	if s.CTA == "" {
		s.CTA = defaultCTA(s.Template)
	}
	if s.FooterURL == "" && s.Template == TemplateChangelog && s.ChangelogSlug != "" {
		s.FooterURL = "/changelog/" + s.ChangelogSlug
	}

	if len(s.Highlights) > 0 {
		cleaned := make([]string, 0, min(len(s.Highlights), 5))
		for _, h := range s.Highlights {
			h = cleanMultiline(h, 140)
			if h == "" {
				continue
			}
			cleaned = append(cleaned, h)
			if len(cleaned) == 5 {
				break
			}
		}
		s.Highlights = cleaned
	}

	if len(s.Entries) > 0 {
		cleaned := make([]ChangelogEntry, 0, min(len(s.Entries), 6))
		for _, e := range s.Entries {
			txt := cleanMultiline(e.Text, 140)
			if txt == "" {
				continue
			}
			cat := normalizeChangelogCategory(e.Category)
			cleaned = append(cleaned, ChangelogEntry{Category: cat, Text: txt})
			if len(cleaned) == 6 {
				break
			}
		}
		s.Entries = cleaned
	}

	if len(s.Specs) > 0 {
		cleaned := make([]SpecItem, 0, min(len(s.Specs), 6))
		for _, it := range s.Specs {
			lbl := cleanSingleLine(it.Label, 36)
			val := cleanSingleLine(it.Value, 48)
			sub := cleanSingleLine(it.Subtext, 72)
			if lbl == "" && val == "" {
				continue
			}
			cleaned = append(cleaned, SpecItem{
				Label:    lbl,
				Value:    val,
				Subtext:  sub,
				Featured: it.Featured,
			})
			if len(cleaned) == 6 {
				break
			}
		}
		s.Specs = cleaned
	}

	if s.OutputMIME != "image/jpeg" && s.OutputMIME != "image/png" {
		s.OutputMIME = "image/png"
	}
}

func normalizeStatusKind(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "incident", "störung", "stoerung", "outage", "danger", "error":
		return "incident"
	case "maintenance", "wartung", "warning":
		return "maintenance"
	case "resolved", "behoben", "ok", "success":
		return "resolved"
	default:
		return "info"
	}
}

func statusLabel(kind string) string {
	switch normalizeStatusKind(kind) {
	case "incident":
		return "Störung"
	case "maintenance":
		return "Wartung"
	case "resolved":
		return "Behoben"
	default:
		return "Info"
	}
}

func normalizeChangelogCategory(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "neu", "new", "added", "add", "feature", "feat":
		return "Neu"
	case "verbessert", "improved", "improve", "changed", "change", "update", "perf", "performance", "optimiert", "optimized":
		return "Verbessert"
	case "behoben", "fixed", "fix", "bugfix", "resolved", "korrigiert":
		return "Behoben"
	case "sicherheit", "security", "sec", "patch", "cve":
		return "Sicherheit"
	default:
		if trimmed := cleanSingleLine(raw, 20); trimmed != "" {
			return trimmed
		}
		return "Neu"
	}
}

func defaultHeadline(tpl string) string {
	switch tpl {
	case TemplateChangelog:
		return "Neues Update"
	case TemplateHardware:
		return "Server-Hardware im Detail"
	case TemplatePricing:
		return "Aktueller Tarif"
	case TemplateDiscount:
		return "Aktuelle Aktion"
	case TemplateTip:
		return "Tipp für deinen Server"
	case TemplateStatus:
		return "Systemstatus"
	case TemplateQuote:
		return "Stimme aus der Community"
	case TemplateEvent:
		return "Besonderer Anlass"
	default:
		return "Neuigkeiten"
	}
}

func defaultBadge(tpl, statusKind string) string {
	switch tpl {
	case TemplateChangelog:
		return "Changelog"
	case TemplateHardware:
		return "Unter der Haube"
	case TemplatePricing:
		return "Gameserver"
	case TemplateDiscount:
		return "Aktion"
	case TemplateTip:
		return "Praxis-Tipp"
	case TemplateStatus:
		return statusLabel(statusKind)
	case TemplateQuote:
		return "Community"
	case TemplateEvent:
		return "Event"
	default:
		return "Neuigkeiten"
	}
}

func defaultCategory(tpl, statusKind string) string {
	switch tpl {
	case TemplateChangelog:
		return "CHANGELOG"
	case TemplateHardware:
		return "TECHNIK"
	case TemplatePricing:
		return "GAMESERVER"
	case TemplateDiscount:
		return "AKTION"
	case TemplateTip:
		return "WIKI"
	case TemplateStatus:
		return strings.ToUpper(statusLabel(statusKind))
	case TemplateQuote:
		return "COMMUNITY"
	case TemplateEvent:
		return "EVENT"
	default:
		return "UPDATE"
	}
}

var (
	rePromptVersion    = regexp.MustCompile(`(?i)\b(v\d+\.\d+(?:\.\d+)?(?:-[A-Za-z0-9.]+)?)\b`)
	rePromptPrice      = regexp.MustCompile(`(?i)\b(ab\s+)?(\d{1,5}(?:[.,]\d{1,3})?\s*€)(?:\s*(?:/|pro)\s*(monat|jahr|std\.?|stunde|woche|tag|gb))?`)
	rePromptMetric     = regexp.MustCompile(`(?i)(-?\d{1,4}(?:[.,]\d{1,2})?\s*(?:%|€))`)
	rePromptPromoCode  = regexp.MustCompile(`(?i)\b(?:code|gutschein(?:code)?|rabattcode)\s*:?\s*([A-Z0-9][A-Z0-9_-]{2,24})\b`)
	rePromptValidUntil = regexp.MustCompile(`(?i)\b(g(?:ü|ue)ltig\s+bis\s+[^\n,;]+|bis\s+\d{1,2}\.\d{1,2}\.\d{2,4})`)
	rePromptURL        = regexp.MustCompile(`(?i)https?://\S+`)
	rePromptHashtag    = regexp.MustCompile(`(?:^|\s)#[A-Za-zÄÖÜäöüß0-9_]+`)
	reMultiSpaces      = regexp.MustCompile(`[ \t]{2,}`)
	reMDLink           = regexp.MustCompile(`\[([^\]]+)\]\((https?://[^)\s]+)\)`)
	reMDHeading        = regexp.MustCompile(`^\s{0,3}#{1,6}\s+`)
	reMDQuote          = regexp.MustCompile(`^\s*>\s?`)
	reMDBold           = regexp.MustCompile(`\*\*([^*]+)\*\*|__([^_]+)__`)
	reMDItalic         = regexp.MustCompile(`\*([^*\n]+)\*`)
	reMDStrike         = regexp.MustCompile(`~~([^~]+)~~`)
	reMDCode           = regexp.MustCompile("`([^`\n]+)`")
	reOrderedBullet    = regexp.MustCompile(`^\d{1,2}[.)]\s+`)
	reTimestamp        = regexp.MustCompile(`\b\d{1,2}:\d{2}\b`)
)

func stripMarkdown(s string) string {
	s = reMDLink.ReplaceAllString(s, "$1")
	s = reMDHeading.ReplaceAllString(s, "")
	s = reMDQuote.ReplaceAllString(s, "")
	s = reMDBold.ReplaceAllString(s, "$1$2")
	s = reMDItalic.ReplaceAllString(s, "$1")
	s = reMDStrike.ReplaceAllString(s, "$1")
	s = reMDCode.ReplaceAllString(s, "$1")
	return s
}

func isUnicodeBulletPrefix(s string) (rest string, ok bool) {
	for _, pfx := range []string{"✅", "✔", "✓", "→", "▸", "▪", "►", "– ", "— ", "- ", "* ", "• "} {
		if strings.HasPrefix(s, pfx) {
			return strings.TrimSpace(strings.TrimPrefix(s, pfx)), true
		}
	}
	if m := reOrderedBullet.FindString(s); m != "" {
		return strings.TrimSpace(strings.TrimPrefix(s, m)), true
	}
	return s, false
}

func splitFirstSentence(s string) (first, rest string) {
	for _, sep := range []string{". ", "? ", "! "} {
		if idx := strings.Index(s, sep); idx > 0 {
			f := strings.TrimSpace(s[:idx+1])
			r := strings.TrimSpace(s[idx+len(sep):])
			if r != "" {
				return f, r
			}
		}
	}
	return s, ""
}

func stripURLsAndHashtags(s string) string {
	s = reMDLink.ReplaceAllString(s, "$1")
	s = rePromptURL.ReplaceAllString(s, " ")
	s = rePromptHashtag.ReplaceAllString(s, " ")
	s = reMultiSpaces.ReplaceAllString(s, " ")
	return strings.TrimSpace(s)
}

func extractKeyValueSpecs(items []string, maxSpecs int) (specs []SpecItem, remaining []string, location string) {
	for _, item := range items {
		if k, v, ok := strings.Cut(item, ":"); ok {
			label := strings.TrimSpace(k)
			val := strings.TrimSpace(v)
			// Avoid turning prose colons or timestamps (e.g. "02:00 bis 04:00") into key/value rows.
			isTimestamp := reTimestamp.MatchString(item) && strings.Count(item, ":") >= 1 && len(label) <= 20 && strings.HasPrefix(val, "0") || (len(val) > 0 && val[0] >= '0' && val[0] <= '9' && strings.HasPrefix(label, "Wartung"))
			if label != "" && val != "" && len([]rune(label)) <= 36 && len([]rune(val)) <= 42 && !isTimestamp && !strings.HasSuffix(label, "Uhr") && !strings.HasPrefix(val, "00") && !strings.HasPrefix(val, "30") {
				if strings.EqualFold(label, "standort") || strings.EqualFold(label, "location") {
					location = val
					continue
				}
				if len(specs) < maxSpecs {
					specs = append(specs, SpecItem{Label: label, Value: val})
					continue
				}
			}
		}
		remaining = append(remaining, item)
	}
	return specs, remaining, location
}

func defaultCTA(tpl string) string {
	switch tpl {
	case TemplateTip:
		return "Guide im Wiki"
	case TemplateChangelog:
		return "Weiterwischen"
	default:
		return "Link in der Bio"
	}
}

func autoCategoryFromPrompt(prompt string) string {
	lower := strings.ToLower(prompt)
	switch {
	case strings.Contains(lower, "aufladebonus") || strings.Contains(lower, "laufzeitrabatt") ||
		strings.Contains(lower, "rabatt") || strings.Contains(lower, "aktion") ||
		strings.Contains(lower, "gutschein"):
		return "RABATTE"
	case strings.Contains(lower, "zenit flex"):
		return "ZENIT FLEX"
	case strings.Contains(lower, "minecraft"):
		return "MINECRAFT"
	case strings.Contains(lower, "discord"):
		return "DISCORD BOTS"
	case strings.Contains(lower, "2fa") || strings.Contains(lower, "zwei-faktor") ||
		strings.Contains(lower, "ddos") || strings.Contains(lower, "sicherheit"):
		return "SICHERHEIT"
	default:
		return ""
	}
}

func distillHeadline(line string) (main, accent string) {
	first, _ := splitFirstSentence(line)
	if idx := strings.Index(first, ": "); idx > 0 && idx <= 52 {
		first = strings.TrimSpace(first[:idx])
	}
	first = strings.TrimRight(first, ":,;–—")
	if len([]rune(first)) > 58 {
		for _, sep := range []string{" – ", " — ", ", "} {
			if idx := strings.Index(first, sep); idx >= 18 && idx <= 58 {
				first = strings.TrimSpace(first[:idx])
				break
			}
		}
	}
	if len([]rune(first)) > 58 {
		r := []rune(first)
		cut := string(r[:56])
		if sp := strings.LastIndexByte(cut, ' '); sp > 18 {
			first = strings.TrimRight(cut[:sp], " ,;:-–—")
		} else {
			first = strings.TrimSpace(cut)
		}
	}
	m, a := splitHeadlineAccent(first, "")
	if a == "" {
		words := strings.Fields(m)
		if len(words) >= 4 {
			split := len(words) - 2
			m = strings.Join(words[:split], " ")
			a = strings.Join(words[split:], " ")
		}
	}
	return m, a
}

func distillSubline(line string) string {
	first, _ := splitFirstSentence(line)
	first = strings.TrimSpace(first)
	if len([]rune(first)) <= 105 {
		return first
	}
	if idx := strings.Index(first, ", "); idx >= 24 && idx <= 100 {
		return strings.TrimSpace(first[:idx]) + "."
	}
	return ""
}

func distillStep(step string, maxRunes int) string {
	first, _ := splitFirstSentence(step)
	first = strings.TrimSpace(first)
	if len([]rune(first)) <= maxRunes {
		return first
	}
	if idx := strings.Index(first, ": "); idx > 0 && idx <= maxRunes-12 {
		head := strings.TrimSpace(first[:idx])
		tail := strings.TrimSpace(first[idx+2:])
		if cidx := strings.Index(tail, ", "); cidx > 0 && len([]rune(head))+2+len([]rune(tail[:cidx])) <= maxRunes {
			return head + ": " + strings.TrimSpace(tail[:cidx])
		}
		if len([]rune(head)) >= 12 {
			return head
		}
	}
	r := []rune(first)
	if len(r) > maxRunes {
		cut := string(r[:maxRunes])
		if sp := strings.LastIndexByte(cut, ' '); sp > maxRunes/2 {
			return strings.TrimRight(cut[:sp], " ,;:-–—")
		}
	}
	return first
}

// SpecFromPrompt builds a clean Spec from a plain-text prompt when no explicit
// structured cardSpec is supplied.
func SpecFromPrompt(prompt, aspectRatio, templateHint string) Spec {
	if r := []rune(prompt); len(r) > 4000 {
		prompt = string(r[:4000])
	}
	tpl := NormalizeTemplate(templateHint)
	if tpl == "" {
		tpl = detectTemplateFromPrompt(prompt)
	}
	cleaned := strings.ReplaceAll(prompt, "\r\n", "\n")
	lines := strings.Split(cleaned, "\n")

	var preBulletLines []string
	var postBulletLines []string
	var bullets []string
	sawBullet := false
	for _, raw := range lines {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		if rest, isBullet := isUnicodeBulletPrefix(line); isBullet {
			sawBullet = true
			item := stripURLsAndHashtags(stripMarkdown(StripEmojis(rest)))
			if item != "" {
				bullets = append(bullets, item)
			}
			continue
		}
		line = stripURLsAndHashtags(stripMarkdown(StripEmojis(line)))
		if line == "" {
			continue
		}
		if sawBullet {
			postBulletLines = append(postBulletLines, line)
		} else {
			preBulletLines = append(preBulletLines, line)
		}
	}
	_ = postBulletLines

	spec := Spec{
		Template:    tpl,
		AspectRatio: aspectRatio,
		Category:    autoCategoryFromPrompt(prompt),
	}
	if len(preBulletLines) > 0 {
		hm, ha := distillHeadline(preBulletLines[0])
		spec.Headline = hm
		spec.HeadlineAccent = ha
		if len(preBulletLines) > 1 {
			spec.Subline = distillSubline(preBulletLines[1])
		} else if _, rest := splitFirstSentence(preBulletLines[0]); rest != "" {
			spec.Subline = distillSubline(rest)
		}
	}
	contentLines := preBulletLines

	switch tpl {
	case TemplateChangelog:
		if m := rePromptVersion.FindStringSubmatch(prompt); len(m) > 1 {
			spec.Version = m[1]
		}
		if len(bullets) > 0 {
			entries := make([]ChangelogEntry, 0, len(bullets))
			for _, b := range bullets {
				cat, txt := splitCategoryPrefix(b)
				entries = append(entries, ChangelogEntry{Category: cat, Text: txt})
			}
			spec.Entries = entries
		}

	case TemplateHardware:
		specs, remaining, loc := extractKeyValueSpecs(append(contentLines[min(len(contentLines), 1):], bullets...), 6)
		if loc != "" {
			spec.Location = loc
		}
		if len(specs) > 0 {
			spec.Specs = specs
			spec.Subline = ""
			if len(remaining) > 0 {
				spec.Subline = remaining[0]
			}
		} else if len(bullets) > 0 {
			spec.Highlights = bullets
		}

	case TemplatePricing:
		var remainingBullets []string
		for _, b := range bullets {
			if _, _, hasKV := strings.Cut(b, ":"); !hasKV && spec.Price == "" {
				if pm := rePromptPrice.FindStringSubmatch(b); len(pm) >= 3 {
					spec.Price = strings.TrimSpace(pm[1] + pm[2])
					if len(pm) >= 4 && pm[3] != "" {
						spec.PriceUnit = "/ " + normalizePriceUnit(pm[3])
					}
					continue
				}
			}
			if _, _, hasKV := strings.Cut(b, ":"); !hasKV && spec.PriceNote == "" {
				lb := strings.ToLower(b)
				if strings.Contains(lb, "mwst") || strings.Contains(lb, "kündbar") || strings.Contains(lb, "laufzeit") ||
					strings.Contains(lb, "grundbetrag") || strings.Contains(lb, "deckel") || strings.Contains(lb, "nebenzeit") ||
					strings.Contains(lb, "teststart") || strings.Contains(lb, "frei") {
					spec.PriceNote = b
					continue
				}
			}
			remainingBullets = append(remainingBullets, b)
		}
		specs, leftover, loc := extractKeyValueSpecs(remainingBullets, 5)
		if loc != "" {
			spec.Location = loc
		}
		if len(specs) > 0 {
			spec.Specs = specs
		}
		if spec.Price == "" {
			if pm := rePromptPrice.FindStringSubmatch(prompt); len(pm) >= 3 {
				spec.Price = strings.TrimSpace(pm[1] + pm[2])
				if len(pm) >= 4 && pm[3] != "" {
					spec.PriceUnit = "/ " + normalizePriceUnit(pm[3])
				}
			}
		}
		// Smart fallback: promo/percentage posts without a € price render better as discount cards.
		if spec.Price == "" {
			lowPrompt := strings.ToLower(prompt)
			if mm := rePromptMetric.FindStringSubmatch(prompt); len(mm) > 1 ||
				strings.Contains(lowPrompt, "rabatt") || strings.Contains(lowPrompt, "bonus") || strings.Contains(lowPrompt, "aktion") {
				spec.Template = TemplateDiscount
				if len(mm) > 1 {
					spec.MetricValue = strings.TrimSpace(mm[1])
				}
			}
		}
		var shortHL []string
		for _, h := range leftover {
			if len([]rune(h)) <= 42 {
				shortHL = append(shortHL, h)
			}
		}
		spec.Highlights = shortHL

	case TemplateDiscount:
		var remainingBullets []string
		for _, b := range bullets {
			if spec.PromoCode == "" {
				if cm := rePromptPromoCode.FindStringSubmatch(b); len(cm) > 1 {
					spec.PromoCode = strings.ToUpper(cm[1])
					continue
				}
			}
			if spec.ValidUntil == "" {
				if vm := rePromptValidUntil.FindStringSubmatch(b); len(vm) > 1 {
					spec.ValidUntil = strings.TrimSpace(vm[1])
					continue
				}
			}
			remainingBullets = append(remainingBullets, b)
		}
		if spec.PromoCode == "" {
			if cm := rePromptPromoCode.FindStringSubmatch(prompt); len(cm) > 1 {
				spec.PromoCode = strings.ToUpper(cm[1])
			}
		}
		if spec.ValidUntil == "" {
			if vm := rePromptValidUntil.FindStringSubmatch(prompt); len(vm) > 1 {
				spec.ValidUntil = strings.TrimSpace(vm[1])
			}
		}
		specs, leftover, loc := extractKeyValueSpecs(remainingBullets, 5)
		if loc != "" {
			spec.Location = loc
		}
		if len(specs) > 0 {
			spec.Specs = specs
		}
		if mm := rePromptMetric.FindStringSubmatch(prompt); len(mm) > 1 {
			spec.MetricValue = strings.TrimSpace(mm[1])
			for _, ln := range contentLines[min(len(contentLines), 1):] {
				if strings.Contains(ln, spec.MetricValue) {
					lbl := strings.TrimSpace(strings.Replace(ln, spec.MetricValue, "", 1))
					if lbl != "" {
						spec.MetricLabel = lbl
					}
					break
				}
			}
		}
		var shortHL []string
		for _, h := range leftover {
			if len([]rune(h)) <= 42 {
				shortHL = append(shortHL, h)
			}
		}
		spec.Highlights = shortHL

	case TemplateTip:
		if len(bullets) > 0 {
			steps := make([]string, 0, len(bullets))
			for _, b := range bullets {
				steps = append(steps, distillStep(b, 88))
			}
			spec.Highlights = steps
		}

	case TemplateSpotlight:
		specs, leftover, loc := extractKeyValueSpecs(bullets, 5)
		if loc != "" {
			spec.Location = loc
		}
		if len(specs) > 0 {
			spec.Specs = specs
		}
		spec.Highlights = leftover

	case TemplateQuote:
		spec.QuoteText = spec.Headline
		if spec.Subline != "" && len([]rune(spec.Subline)) <= 64 && !strings.Contains(spec.Subline, "\n") {
			spec.QuoteAuthor = cleanSingleLine(spec.Subline, 64)
			spec.Subline = ""
		} else if spec.Subline != "" {
			spec.QuoteText = strings.TrimSpace(spec.QuoteText + " " + spec.Subline)
			spec.Subline = ""
		}

	default:
		if len(bullets) > 0 {
			spec.Highlights = bullets
		}
	}

	spec.Normalize(TemplateSpotlight)
	return spec
}

func normalizePriceUnit(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "monat":
		return "Monat"
	case "jahr":
		return "Jahr"
	case "std", "std.", "stunde":
		return "Std."
	case "woche":
		return "Woche"
	case "tag":
		return "Tag"
	case "gb":
		return "GB"
	default:
		return raw
	}
}

func splitCategoryPrefix(line string) (category, text string) {
	if idx := strings.IndexByte(line, ':'); idx > 0 && idx <= 20 {
		prefix := strings.TrimSpace(line[:idx])
		rest := strings.TrimSpace(line[idx+1:])
		switch strings.ToLower(prefix) {
		case "neu", "new", "added", "add", "feature", "feat",
			"verbessert", "improved", "improve", "changed", "change", "update", "perf", "performance", "optimiert", "optimized",
			"behoben", "fixed", "fix", "bugfix", "resolved", "korrigiert",
			"sicherheit", "security", "sec", "patch", "cve":
			return normalizeChangelogCategory(prefix), rest
		}
	}
	return "Neu", line
}

func detectTemplateFromPrompt(prompt string) string {
	lower := strings.ToLower(prompt)
	switch {
	case strings.Contains(lower, "changelog") || strings.Contains(lower, "release"):
		return TemplateChangelog
	case strings.Contains(lower, "hardware") || strings.Contains(lower, "ryzen") || strings.Contains(lower, "nvme"):
		return TemplateHardware
	case strings.Contains(lower, "tarif") || strings.Contains(lower, "preis") || strings.Contains(lower, "€/monat") || strings.Contains(lower, "€ / monat"):
		return TemplatePricing
	case strings.Contains(lower, "rabatt") || strings.Contains(lower, "aktion") || strings.Contains(lower, "gutschein") || strings.Contains(lower, "promo"):
		return TemplateDiscount
	case strings.Contains(lower, "wartung") || strings.Contains(lower, "störung") || strings.Contains(lower, "status"):
		return TemplateStatus
	case strings.Contains(lower, "tipp") || strings.Contains(lower, "anleitung") || strings.Contains(lower, "guide"):
		return TemplateTip
	case strings.Contains(lower, "ostern") || strings.Contains(lower, "weihnacht") || strings.Contains(lower, "silvester") ||
		strings.Contains(lower, "sylvester") || strings.Contains(lower, "neujahr") || strings.Contains(lower, "halloween") ||
		strings.Contains(lower, "black friday") || strings.Contains(lower, "black-friday") || strings.Contains(lower, "gamescom") ||
		strings.Contains(lower, "pfingsten") || strings.Contains(lower, "advent") || strings.Contains(lower, "special"):
		return TemplateEvent
	case strings.Contains(lower, "zitat"):
		return TemplateQuote
	default:
		return TemplateSpotlight
	}
}
