package settings

import (
	"strings"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/media"
)

// Platforms is the "platforms" configuration document: per-platform rules
// for generation and default time slots.
type Platforms struct {
	Platforms map[string]PlatformRules `json:"platforms"`
}

// PlatformRules are the rules of one platform.
type PlatformRules struct {
	Enabled bool `json:"enabled"`
	// MaxLength in characters (0 = connector default).
	MaxLength int    `json:"maxLength,omitempty"`
	Tone      string `json:"tone,omitempty"`
	// Hashtags: Max = 0 and/or Position "none" means no hashtags.
	Hashtags     HashtagRules  `json:"hashtags"`
	IncludeLink  bool          `json:"includeLink"`
	Notes        string        `json:"notes,omitempty"`
	DefaultSlots []DefaultSlot `json:"defaultSlots,omitempty"`
}

// Hashtag positions.
const (
	HashtagsEnd    = "end"
	HashtagsInline = "inline"
	HashtagsNone   = "none"
)

// HashtagRules limit the hashtags of a platform.
type HashtagRules struct {
	Max      int    `json:"max"`
	Position string `json:"position,omitempty"`
}

// Allowed reports whether hashtags may be used at all.
func (h HashtagRules) Allowed() bool { return h.Max > 0 && h.Position != HashtagsNone }

// DefaultSlot is a suggested weekly time slot.
type DefaultSlot struct {
	Weekday time.Weekday `json:"weekday"` // 0 = Sunday
	Time    string       `json:"time"`    // "18:30"
}

// Rules returns the rules of a platform.
func (p Platforms) Rules(platform string) (PlatformRules, bool) {
	r, ok := p.Platforms[platform]
	return r, ok
}

// Enabled returns the ids of all enabled platforms (unsorted).
func (p Platforms) Enabled() []string {
	out := []string{}
	for id, r := range p.Platforms {
		if r.Enabled {
			out = append(out, id)
		}
	}
	return out
}

// Prompts is the "prompts" configuration document. Templates override the
// shipped prompt templates per task (domain.Task*); a missing task means
// the shipped template is used.
type Prompts struct {
	Templates map[string]string `json:"templates"`
}

// Template returns the override for a task, if any (blank templates do not
// count).
func (p Prompts) Template(task string) (string, bool) {
	t, ok := p.Templates[task]
	if !ok || strings.TrimSpace(t) == "" {
		return "", false
	}
	return t, true
}

// General is the "general" configuration document.
type General struct {
	Timezone            string `json:"timezone"`
	Language            string `json:"language"`
	LLMLogRetentionDays int    `json:"llmLogRetentionDays"`
	// AuditLogRetentionDays is how long audit entries are kept (data
	// minimisation); 0 or missing means the default.
	AuditLogRetentionDays int `json:"auditLogRetentionDays"`
}

// Defaults applied by the typed accessor when a field is missing.
const (
	DefaultTimezone         = "Europe/Berlin"
	DefaultLanguage         = "de"
	DefaultLLMRetentionDays = 90
	// DefaultAuditRetentionDays keeps audit entries for one year.
	DefaultAuditRetentionDays = 365
)

func (g *General) applyDefaults() {
	if g.Timezone == "" {
		g.Timezone = DefaultTimezone
	}
	if g.Language == "" {
		g.Language = DefaultLanguage
	}
	if g.LLMLogRetentionDays <= 0 {
		g.LLMLogRetentionDays = DefaultLLMRetentionDays
	}
	if g.AuditLogRetentionDays <= 0 {
		g.AuditLogRetentionDays = DefaultAuditRetentionDays
	}
}

// Location returns the configured time zone (UTC if it cannot be loaded).
func (g General) Location() *time.Location {
	loc, err := time.LoadLocation(g.Timezone)
	if err != nil {
		return time.UTC
	}
	return loc
}

// LLMLogRetention returns the retention period of LLM call logs.
func (g General) LLMLogRetention() time.Duration {
	days := g.LLMLogRetentionDays
	if days <= 0 {
		days = DefaultLLMRetentionDays
	}
	return time.Duration(days) * 24 * time.Hour
}

// AuditLogRetention returns the retention period of audit entries.
func (g General) AuditLogRetention() time.Duration {
	days := g.AuditLogRetentionDays
	if days <= 0 {
		days = DefaultAuditRetentionDays
	}
	return time.Duration(days) * 24 * time.Hour
}

// MCPServerConfig is one configured MCP server entry in the "media" document.
// Plaintext API keys are never stored here; they live encrypted in the Vault.
type MCPServerConfig = media.ServerConfig

// GeminiMediaConfig configures the official Google Gemini media provider
// (Imagen 4 + Veo 3.1 / Veo 3.1 Fast). API keys are stored only in Vault/Env.
type GeminiMediaConfig = media.GeminiConfig

// MediaRoutingConfig configures the Smart-Fallback-Chain provider priority.
type MediaRoutingConfig = media.RoutingConfig

// ProviderBudgetConfig configures monthly cost/asset limits for a provider.
type ProviderBudgetConfig = media.ProviderBudgetConfig

// AssetStorageConfig configures local storage for generated media assets.
type AssetStorageConfig struct {
	Dir           string `json:"dir,omitempty"`
	MaxAssetBytes int64  `json:"maxAssetBytes,omitempty"`
}

// MediaConfig is the "media" configuration document.
type MediaConfig struct {
	AssetStorage AssetStorageConfig              `json:"assetStorage"`
	Gemini       GeminiMediaConfig               `json:"gemini"`
	Routing      MediaRoutingConfig              `json:"routing"`
	Budgets      map[string]ProviderBudgetConfig `json:"budgets"`
	Servers      []MCPServerConfig               `json:"servers"`
}

func (m *MediaConfig) applyDefaults() {
	if m.AssetStorage.MaxAssetBytes <= 0 {
		m.AssetStorage.MaxAssetBytes = media.DefaultMaxAssetBytes
	}
	m.Gemini = m.Gemini.WithDefaults()
	m.Routing = m.Routing.WithDefaults()
	if m.Budgets == nil {
		m.Budgets = map[string]ProviderBudgetConfig{}
	}
	if m.Servers == nil {
		m.Servers = []MCPServerConfig{}
	}
	for i := range m.Servers {
		if m.Servers[i].Capabilities == nil {
			m.Servers[i].Capabilities = []media.Capability{}
		}
	}
}

// Server returns the configured MCP server with id, if present.
func (m MediaConfig) Server(id string) (MCPServerConfig, bool) {
	for _, s := range m.Servers {
		if s.ID == id {
			return s, true
		}
	}
	return MCPServerConfig{}, false
}
