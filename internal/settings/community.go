package settings

import (
	"regexp"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
)

// KeyCommunity is the document key for community automation, DM templates,
// Discord/Instagram settings and support defaults.
const KeyCommunity = domain.ConfigCommunity

// Defaults applied when community configuration values are initialized or
// left empty.
const (
	DefaultCommunityPerUserCooldownSeconds = 15
	DefaultCommunityMaxAutoReactions       = 10
	DefaultCommunityMaxCommentKeywords     = 50
	DefaultCommunityFooterText             = "ZenitCast Community · Zenit-Hosting"
	DefaultCommunityTicketPrefix           = "ZC"
	DefaultCommunityResponseSLA            = "in der Regel innerhalb von 24 Stunden"
	DefaultCommunitySupportURL             = "https://zenit-hosting.de/support"
	DefaultCommunityBackendSyncMinutes     = 15
	DefaultCommunityBackendTimeoutSeconds  = 10
)

var (
	communitySlugPattern         = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)
	communityTicketPrefixPattern = regexp.MustCompile(`^[A-Z0-9][A-Z0-9-]{0,15}$`)
)

// CommunityConfig is the "community" configuration document: cross-platform
// community automation, Discord interactions, opt-in Instagram triggers,
// reusable DM templates and support escalation defaults.
type CommunityConfig struct {
	Enabled           bool                      `json:"enabled"`
	WelcomeDMTemplate string                    `json:"welcomeDmTemplate"`
	Discord           CommunityDiscordConfig    `json:"discord"`
	Instagram         CommunityInstagramConfig  `json:"instagram"`
	DMTemplates       CommunityDMTemplateConfig `json:"dmTemplates"`
	Support           CommunitySupportConfig    `json:"support"`
	Backend           CommunityBackendConfig    `json:"backend"`
}

// CommunityBackendConfig connects ZenitCast to the external Zenit-Hosting
// backend, which is the authoritative source of truth for discount campaigns,
// campaign metadata/Eckdaten, and live voucher code issuance.
type CommunityBackendConfig struct {
	Enabled             bool   `json:"enabled"`
	BaseURL             string `json:"baseUrl"`
	SyncIntervalMinutes int    `json:"syncIntervalMinutes"`
	SyncUTMCampaigns    bool   `json:"syncUtmCampaigns"`
	AllowLocalVouchers  bool   `json:"allowLocalVouchers"`
	TimeoutSeconds      int    `json:"timeoutSeconds"`
	AllowPrivate        bool   `json:"allowPrivate"`
}

// CommunityDiscordConfig configures Discord community interactions, default
// reactions, buttons, commands and cooldowns.
type CommunityDiscordConfig struct {
	Enabled                   bool     `json:"enabled"`
	AutoReactionsDefault      []string `json:"autoReactionsDefault"`
	AutoThreadDefault         bool     `json:"autoThreadDefault"`
	ShowHelpButtonDefault     bool     `json:"showHelpButtonDefault"`
	ShowFeedbackButtonDefault bool     `json:"showFeedbackButtonDefault"`
	DefaultVoucherSlug        string   `json:"defaultVoucherSlug"`
	HelpIntro                 string   `json:"helpIntro"`
	TariffsIntro              string   `json:"tariffsIntro"`
	PublicCommandsEnabled     bool     `json:"publicCommandsEnabled"`
	PerUserCooldownSeconds    int      `json:"perUserCooldownSeconds"`
	DMFallbackEphemeral       bool     `json:"dmFallbackEphemeral"`
	FooterText                string   `json:"footerText"`
}

// CommunityInstagramConfig configures opt-in Instagram comment-keyword triggers
// and DM notices. Both Enabled and AutoReplyEnabled default to false.
type CommunityInstagramConfig struct {
	Enabled          bool     `json:"enabled"`
	AutoReplyEnabled bool     `json:"autoReplyEnabled"`
	CommentKeywords  []string `json:"commentKeywords"`
	DMIntro          string   `json:"dmIntro"`
	OptInNotice      string   `json:"optInNotice"`
}

// CommunityDMTemplateConfig stores German DM message templates supporting the
// placeholders {{user}}, {{title}}, {{discount}}, {{code}}, {{url}}, {{footer}}.
type CommunityDMTemplateConfig struct {
	Voucher        string `json:"voucher"`
	FAQ            string `json:"faq"`
	Welcome        string `json:"welcome"`
	SupportConfirm string `json:"supportConfirm"`
}

// CommunitySupportConfig configures the optional support ticket module,
// escalation destination and context enrichment for product FAQs and tariffs.
type CommunitySupportConfig struct {
	Enabled              bool   `json:"enabled"`
	EscalationChannelID  string `json:"escalationChannelId"`
	TicketPrefix         string `json:"ticketPrefix"`
	ResponseSLA          string `json:"responseSla"`
	SupportURL           string `json:"supportUrl"`
	IncludeLiveContext   bool   `json:"includeLiveContext"`
	IncludeBrandProducts bool   `json:"includeBrandProducts"`
}

// OptimalCommunityConfig returns the shipped Zenit-Hosting community defaults:
// Discord automation enabled with safe per-user cooldown and ephemeral fallback,
// Instagram strictly opt-in (disabled by default), German DM templates with
// placeholders, and support escalation defaults.
func OptimalCommunityConfig() CommunityConfig {
	return CommunityConfig{
		Enabled:           true,
		WelcomeDMTemplate: "Hey {{user}}, willkommen bei {{title}}! Schön, dass du da bist. Alle Infos und Links findest du hier: {{url}}\n\n{{footer}}",
		Discord: CommunityDiscordConfig{
			Enabled:                   true,
			AutoReactionsDefault:      []string{"🔥", "🚀", "❤️"},
			AutoThreadDefault:         false,
			ShowHelpButtonDefault:     true,
			ShowFeedbackButtonDefault: false,
			DefaultVoucherSlug:        "",
			HelpIntro:                 "Hey! Hier findest du Infos zu unseren Gameservern, VServern, Angeboten und aktuellen Aktionen von Zenit-Hosting.",
			TariffsIntro:              "Hier findest du die wichtigsten Infos zu unseren aktuellen Tarifen und Paketen bei Zenit-Hosting.",
			PublicCommandsEnabled:     true,
			PerUserCooldownSeconds:    DefaultCommunityPerUserCooldownSeconds,
			DMFallbackEphemeral:       true,
			FooterText:                DefaultCommunityFooterText,
		},
		Instagram: CommunityInstagramConfig{
			Enabled:          false,
			AutoReplyEnabled: false,
			CommentKeywords:  []string{"rabatt", "code", "gutschein", "preis", "hilfe", "support", "tarif"},
			DMIntro:          "Hey {{user}}, danke für deinen Kommentar! Hier kommen die gewünschten Infos zu {{title}}.",
			OptInNotice:      "Automatische Instagram-Antworten sind ein Opt-in und müssen vor dem Aktivieren ausdrücklich freigegeben werden.",
		},
		DMTemplates: CommunityDMTemplateConfig{
			Voucher:        "Hey {{user}}, hier ist dein Gutschein für {{title}}: {{discount}} mit dem Code `{{code}}`.\nHier einlösen: {{url}}\n\n{{footer}}",
			FAQ:            "Hey {{user}}, hier sind die wichtigsten Infos zu {{title}}.\nMehr Details findest du unter: {{url}}\n\n{{footer}}",
			Welcome:        "Hey {{user}}, willkommen bei {{title}}! Schön, dass du Teil der Community bist. Starte direkt hier: {{url}}\n\n{{footer}}",
			SupportConfirm: "Hey {{user}}, wir haben deine Anfrage zu {{title}} erhalten und melden uns so schnell wie möglich bei dir. Status & Infos: {{url}}\n\n{{footer}}",
		},
		Support: CommunitySupportConfig{
			Enabled:              false,
			EscalationChannelID:  "",
			TicketPrefix:         DefaultCommunityTicketPrefix,
			ResponseSLA:          DefaultCommunityResponseSLA,
			SupportURL:           DefaultCommunitySupportURL,
			IncludeLiveContext:   true,
			IncludeBrandProducts: true,
		},
		Backend: CommunityBackendConfig{
			Enabled:             true,
			BaseURL:             "",
			SyncIntervalMinutes: DefaultCommunityBackendSyncMinutes,
			SyncUTMCampaigns:    true,
			AllowLocalVouchers:  false,
			TimeoutSeconds:      DefaultCommunityBackendTimeoutSeconds,
			AllowPrivate:        false,
		},
	}
}

func (c *CommunityConfig) applyDefaults() {
	if c.Discord.AutoReactionsDefault == nil {
		c.Discord.AutoReactionsDefault = []string{}
	}
	if c.Discord.FooterText == "" {
		c.Discord.FooterText = DefaultCommunityFooterText
	}
	if c.Instagram.CommentKeywords == nil {
		c.Instagram.CommentKeywords = []string{}
	}
	if c.Support.TicketPrefix == "" {
		c.Support.TicketPrefix = DefaultCommunityTicketPrefix
	}
	if c.Support.ResponseSLA == "" {
		c.Support.ResponseSLA = DefaultCommunityResponseSLA
	}
	if c.Backend.SyncIntervalMinutes <= 0 {
		c.Backend.SyncIntervalMinutes = DefaultCommunityBackendSyncMinutes
	}
	if c.Backend.TimeoutSeconds <= 0 {
		c.Backend.TimeoutSeconds = DefaultCommunityBackendTimeoutSeconds
	}
}
