package card

import (
	"image"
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
)

// AllTemplates lists the 8 canonical template IDs in display order.
var AllTemplates = []string{
	TemplateChangelog,
	TemplateHardware,
	TemplatePricing,
	TemplateDiscount,
	TemplateTip,
	TemplateStatus,
	TemplateSpotlight,
	TemplateQuote,
}

// ChangelogEntry represents a categorized release note row.
type ChangelogEntry struct {
	Category string `json:"category"` // Neu, Verbessert, Behoben, Sicherheit
	Text     string `json:"text"`
}

// SpecItem represents one hardware specification tile (e.g. CPU -> Ryzen 9 9950X).
type SpecItem struct {
	Label string `json:"label"`
	Value string `json:"value"`
}

// Spec describes a deterministic social card to render.
type Spec struct {
	Template    string   `json:"template"`
	AspectRatio string   `json:"aspectRatio,omitempty"`
	Badge       string   `json:"badge,omitempty"`
	Headline    string   `json:"headline"`
	Subline     string   `json:"subline,omitempty"`
	Highlights  []string `json:"highlights,omitempty"`
	CTA         string   `json:"cta,omitempty"`
	FooterURL   string   `json:"footerUrl,omitempty"`
	OutputMIME  string   `json:"outputMime,omitempty"` // "image/png" or "image/jpeg"

	// Changelog fields
	Version       string           `json:"version,omitempty"`
	ChangelogSlug string           `json:"changelogSlug,omitempty"`
	Entries       []ChangelogEntry `json:"entries,omitempty"`

	// Hardware fields
	Specs    []SpecItem `json:"specs,omitempty"`
	Location string     `json:"location,omitempty"`

	// Pricing fields
	Price     string `json:"price,omitempty"`
	PriceUnit string `json:"priceUnit,omitempty"`
	PriceNote string `json:"priceNote,omitempty"`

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

	s.Badge = cleanSingleLine(s.Badge, 40)
	s.Headline = cleanMultiline(s.Headline, 180)
	s.Subline = cleanMultiline(s.Subline, 320)
	s.CTA = cleanSingleLine(s.CTA, 48)
	s.FooterURL = cleanSingleLine(s.FooterURL, 80)
	s.Version = cleanSingleLine(s.Version, 32)
	s.ChangelogSlug = strings.Trim(cleanSingleLine(s.ChangelogSlug, 80), "/")
	s.Location = cleanSingleLine(s.Location, 80)
	s.Price = cleanSingleLine(s.Price, 36)
	s.PriceUnit = cleanSingleLine(s.PriceUnit, 32)
	s.PriceNote = cleanSingleLine(s.PriceNote, 80)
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
	if s.FooterURL == "" && s.Template == TemplateChangelog && s.ChangelogSlug != "" {
		s.FooterURL = "/changelog/" + s.ChangelogSlug
	}

	if len(s.Highlights) > 0 {
		cleaned := make([]string, 0, min(len(s.Highlights), 4))
		for _, h := range s.Highlights {
			h = cleanMultiline(h, 140)
			if h == "" {
				continue
			}
			cleaned = append(cleaned, h)
			if len(cleaned) == 4 {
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
			lbl := cleanSingleLine(it.Label, 32)
			val := cleanSingleLine(it.Value, 48)
			if lbl == "" && val == "" {
				continue
			}
			cleaned = append(cleaned, SpecItem{Label: lbl, Value: val})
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
	case "neu", "new", "added", "feature":
		return "Neu"
	case "verbessert", "improved", "changed", "update", "perf":
		return "Verbessert"
	case "behoben", "fixed", "fix", "bugfix":
		return "Behoben"
	case "sicherheit", "security", "sec":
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
	default:
		return "Neuigkeiten"
	}
}

func defaultBadge(tpl, statusKind string) string {
	switch tpl {
	case TemplateChangelog:
		return "Changelog"
	case TemplateHardware:
		return "Hardware"
	case TemplatePricing:
		return "Tarif"
	case TemplateDiscount:
		return "Aktion"
	case TemplateTip:
		return "Praxis-Tipp"
	case TemplateStatus:
		return statusLabel(statusKind)
	case TemplateQuote:
		return "Zitat"
	default:
		return "Update"
	}
}

// SpecFromPrompt builds a clean Spec from a plain-text prompt when no explicit
// structured cardSpec is supplied. Multi-line prompts split into headline,
// subline, and bullet highlights while preserving German characters.
func SpecFromPrompt(prompt, aspectRatio, templateHint string) Spec {
	tpl := NormalizeTemplate(templateHint)
	if tpl == "" {
		tpl = detectTemplateFromPrompt(prompt)
	}
	cleaned := strings.ReplaceAll(prompt, "\r\n", "\n")
	lines := strings.Split(cleaned, "\n")

	var contentLines []string
	var bullets []string
	for _, raw := range lines {
		line := strings.TrimSpace(StripEmojis(raw))
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "- ") || strings.HasPrefix(line, "* ") || strings.HasPrefix(line, "• ") {
			item := strings.TrimSpace(line[len("- "):])
			if strings.HasPrefix(line, "• ") {
				item = strings.TrimSpace(strings.TrimPrefix(line, "• "))
			}
			if item != "" {
				bullets = append(bullets, item)
			}
			continue
		}
		contentLines = append(contentLines, line)
	}

	spec := Spec{
		Template:    tpl,
		AspectRatio: aspectRatio,
	}
	if len(contentLines) > 0 {
		spec.Headline = contentLines[0]
		if len(contentLines) > 1 {
			spec.Subline = strings.Join(contentLines[1:], "\n")
		}
	}
	if len(bullets) > 0 {
		spec.Highlights = bullets
	}
	if tpl == TemplateChangelog && len(bullets) > 0 {
		entries := make([]ChangelogEntry, 0, len(bullets))
		for _, b := range bullets {
			cat, txt := splitCategoryPrefix(b)
			entries = append(entries, ChangelogEntry{Category: cat, Text: txt})
		}
		spec.Entries = entries
		spec.Highlights = nil
	}
	if tpl == TemplateQuote {
		spec.QuoteText = spec.Headline
		if spec.Subline != "" {
			spec.QuoteAuthor = cleanSingleLine(spec.Subline, 64)
			spec.Subline = ""
		}
	}
	spec.Normalize(TemplateSpotlight)
	return spec
}

func splitCategoryPrefix(line string) (category, text string) {
	if idx := strings.IndexByte(line, ':'); idx > 0 && idx <= 18 {
		prefix := strings.TrimSpace(line[:idx])
		rest := strings.TrimSpace(line[idx+1:])
		switch strings.ToLower(prefix) {
		case "neu", "new", "verbessert", "improved", "behoben", "fixed", "sicherheit", "security":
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
	case strings.Contains(lower, "zitat"):
		return TemplateQuote
	default:
		return TemplateSpotlight
	}
}
