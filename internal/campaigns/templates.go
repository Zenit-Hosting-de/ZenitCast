// Package campaigns defines the preconfigured Zenit-Hosting campaign templates,
// deterministic feed-item-to-template matching for automatic campaign
// suggestions, and campaign slug utilities.
package campaigns

import (
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
)

// Template IDs of the five preconfigured Zenit-Hosting campaign templates.
const (
	TemplateGameServerLaunch      = "gameserver-launch"
	TemplatePromoRabatt           = "promo-rabatt"
	TemplateFeatureRelease        = "feature-release"
	TemplateTechTipp              = "tech-tipp"
	TemplateStatusUptimeHighlight = "status-uptime-highlight"
)

var defaultTemplates = []domain.CampaignTemplate{
	{
		ID:                  TemplateGameServerLaunch,
		Name:                "GameServer-Launch",
		SlugPrefix:          "gameserver-launch",
		Category:            "launch",
		Description:         "Launch-Kampagne für neue GameServer-Pakete, Spiele-Releases, Modpacks oder dedizierte Gaming-Nodes bei Zenit-Hosting.",
		DefaultDurationDays: 14,
		RecommendedPlatforms: []string{
			domain.PlatformDiscord,
			domain.PlatformX,
			domain.PlatformBluesky,
			domain.PlatformReddit,
		},
		Hashtags:    []string{"ZenitHosting", "GameServer", "Gaming", "Launch"},
		PromptHints: "Betone niedrige Latenz, DDoS-Schutz, NVMe-Performance, sofortiges Deployment und klaren Call-to-Action für Gaming-Communities.",
		MatchTags: []string{
			"gameserver", "game-server", "gaming", "minecraft", "palworld", "valheim",
			"rust", "ark", "cs2", "fivem", "modpack", "launch",
		},
	},
	{
		ID:                  TemplatePromoRabatt,
		Name:                "Promo/Rabatt",
		SlugPrefix:          "promo",
		Category:            "promo",
		Description:         "Zeitlich begrenzte Rabatt-, Gutschein- oder Sonderaktions-Kampagne für Hosting-, VPS- und GameServer-Angebote.",
		DefaultDurationDays: 7,
		RecommendedPlatforms: []string{
			domain.PlatformDiscord,
			domain.PlatformX,
			domain.PlatformBluesky,
			domain.PlatformMeta,
		},
		Hashtags:    []string{"ZenitHosting", "Angebot", "Rabatt", "HostingDeal"},
		PromptHints: "Hebe Rabattvorteil, Aktionszeitraum und konkreten Nutzen sachlich und klar hervor – ohne übertriebenen Clickbait.",
		MatchTags: []string{
			"promo", "rabatt", "aktion", "sale", "deal", "discount",
			"gutschein", "coupon", "angebot", "black-friday", "sonderangebot", "sparen",
		},
	},
	{
		ID:                  TemplateFeatureRelease,
		Name:                "Feature-Release",
		SlugPrefix:          "release",
		Category:            "release",
		Description:         "Ankündigung neuer Plattform-Funktionen, Panel-Updates, API-Erweiterungen oder Infrastruktur-Upgrades.",
		DefaultDurationDays: 10,
		RecommendedPlatforms: []string{
			domain.PlatformDiscord,
			domain.PlatformMastodon,
			domain.PlatformBluesky,
			domain.PlatformLinkedIn,
			domain.PlatformX,
		},
		Hashtags:    []string{"ZenitHosting", "Release", "Update", "CloudHosting"},
		PromptHints: "Erkläre konkret, welches Problem das neue Feature löst, welche Vorteile Bestandskunden sofort nutzen können und verlinke auf Changelog oder Doku.",
		MatchTags: []string{
			"release", "feature", "update", "changelog", "version",
			"panel", "upgrade", "api", "roadmap", "beta", "neuheit",
		},
	},
	{
		ID:                  TemplateTechTipp,
		Name:                "Tech-Tipp",
		SlugPrefix:          "tech-tipp",
		Category:            "education",
		Description:         "Praxisnahe Anleitungen, Performance-Optimierungen, Security-Best-Practices und Deep-Dives für Admins und Entwickler.",
		DefaultDurationDays: 21,
		RecommendedPlatforms: []string{
			domain.PlatformMastodon,
			domain.PlatformLinkedIn,
			domain.PlatformBluesky,
			domain.PlatformReddit,
			domain.PlatformDiscord,
		},
		Hashtags:    []string{"ZenitHosting", "TechTipp", "Linux", "DevOps", "SelfHosting"},
		PromptHints: "Liefere direkten technischen Mehrwert mit konkretem Tipp, Konfigurationshinweis oder Checkliste und lade zum Austausch ein.",
		MatchTags: []string{
			"tipp", "tech-tipp", "tech", "guide", "tutorial", "howto", "how-to",
			"security", "sicherheit", "backup", "performance", "linux", "docker", "devops", "optimierung",
		},
	},
	{
		ID:                  TemplateStatusUptimeHighlight,
		Name:                "Status/Uptime-Highlight",
		SlugPrefix:          "uptime",
		Category:            "status",
		Description:         "Transparenz- und Vertrauens-Kampagne rund um Uptime-Meilensteine, DDoS-Abwehr, Rechenzentrums-Ausbau und erfolgreiche Wartungen.",
		DefaultDurationDays: 7,
		RecommendedPlatforms: []string{
			domain.PlatformDiscord,
			domain.PlatformMastodon,
			domain.PlatformBluesky,
			domain.PlatformLinkedIn,
		},
		Hashtags:    []string{"ZenitHosting", "Uptime", "Infrastruktur", "Zuverlässigkeit"},
		PromptHints: "Kommuniziere transparent mit konkreten Kennzahlen (Uptime, Latenz, Redundanz) und stärke Vertrauen in Betrieb und Infrastruktur.",
		MatchTags: []string{
			"status", "uptime", "sla", "wartung", "maintenance", "ddos",
			"rechenzentrum", "datacenter", "verfügbarkeit", "monitoring", "incident", "infrastruktur",
		},
	},
}

// Templates returns a copy of all 5 preconfigured Zenit-Hosting campaign
// templates in deterministic order.
func Templates() []domain.CampaignTemplate {
	out := make([]domain.CampaignTemplate, len(defaultTemplates))
	for i, tpl := range defaultTemplates {
		out[i] = cloneTemplate(tpl)
	}
	return out
}

// GetTemplate returns the template with id, or false when unknown.
func GetTemplate(id string) (domain.CampaignTemplate, bool) {
	id = strings.TrimSpace(id)
	for _, tpl := range defaultTemplates {
		if tpl.ID == id {
			return cloneTemplate(tpl), true
		}
	}
	return domain.CampaignTemplate{}, false
}

func cloneTemplate(tpl domain.CampaignTemplate) domain.CampaignTemplate {
	tpl.RecommendedPlatforms = append([]string(nil), tpl.RecommendedPlatforms...)
	tpl.Hashtags = append([]string(nil), tpl.Hashtags...)
	tpl.MatchTags = append([]string(nil), tpl.MatchTags...)
	return tpl
}

// MaxSlugLength is the maximum length of a campaign slug (matching slugRe).
const MaxSlugLength = 64

var (
	umlautReplacer = strings.NewReplacer(
		"ä", "ae", "ö", "oe", "ü", "ue", "ß", "ss",
		"Ä", "ae", "Ö", "oe", "Ü", "ue",
	)
	nonSlugRe  = regexp.MustCompile(`[^a-z0-9]+`)
	validSlugR = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)
)

// Slugify converts arbitrary text to a lowercase URL- and utm_campaign-safe
// slug fragment matching ^[a-z0-9][a-z0-9_-]{0,63}$.
func Slugify(s string, maxLen int) string {
	if maxLen <= 0 || maxLen > MaxSlugLength {
		maxLen = MaxSlugLength
	}
	s = strings.ToLower(umlautReplacer.Replace(strings.TrimSpace(s)))
	s = nonSlugRe.ReplaceAllString(s, "-")
	s = strings.Trim(s, "-_")
	if len(s) > maxLen {
		s = strings.TrimRight(s[:maxLen], "-_")
	}
	return s
}

// BuildSlug combines a template slug prefix with a title or suffix into a
// valid campaign slug (at most MaxSlugLength bytes, matching slugRe).
func BuildSlug(prefix, suffix string) string {
	p := Slugify(prefix, 32)
	if p == "" {
		p = "campaign"
	}
	rest := Slugify(suffix, MaxSlugLength)
	// Avoid duplicating the prefix when suffix already starts with it.
	if rest == p || strings.HasPrefix(rest, p+"-") {
		rest = strings.TrimPrefix(strings.TrimPrefix(rest, p), "-")
	}
	if rest == "" {
		return p
	}
	avail := MaxSlugLength - len(p) - 1
	if avail <= 0 {
		return p
	}
	if len(rest) > avail {
		rest = strings.TrimRight(rest[:avail], "-_")
	}
	if rest == "" {
		return p
	}
	return p + "-" + rest
}

// WithSlugSuffix appends "-<n>" to base while keeping the total length within
// MaxSlugLength and matching slugRe.
func WithSlugSuffix(base string, n int) string {
	suffix := fmt.Sprintf("-%d", n)
	b := Slugify(base, MaxSlugLength-len(suffix))
	if b == "" {
		b = "campaign"
	}
	return b + suffix
}

// IsValidSlug reports whether s satisfies ZenitCast's campaign slug format.
func IsValidSlug(s string) bool {
	return validSlugR.MatchString(s)
}

func truncateRunes(s string, n int) string {
	if n <= 0 || utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return strings.TrimSpace(string(r[:n-1])) + "…"
}
