package community

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/brand"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/discordbot"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish/discord"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/settings"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store"
)

const (
	maxCooldownEntries   = 4096
	maxFAQResults        = 5
	maxContextResults    = 3
	maxAutoReactionsTest = 10
	defaultEmbedColor    = "#5865F2"
	maxEmbedFieldValue   = 1024
	maxEmbedFieldName    = 256
	maxEmbedDescLen      = 4096
	maxSupportSubjectLen = 120
	maxSupportDetailsLen = 1200
	defaultVoucherTmpl   = "Hey {{user}}, hier ist dein Gutschein für {{title}}: {{discount}} mit dem Code `{{code}}`.\nHier einlösen: {{url}}\n\n{{footer}}"
	defaultFAQTmpl       = "Hey {{user}}, hier sind die wichtigsten Infos zu {{title}}.\nMehr Details findest du unter: {{url}}\n\n{{footer}}"
	defaultSupportTmpl   = "Hey {{user}}, wir haben deine Anfrage zu {{title}} erhalten und melden uns so schnell wie möglich bei dir. Status & Infos: {{url}}\n\n{{footer}}"
)

// Store defines the persistence operations required by the community service.
type Store interface {
	CreateVoucher(ctx context.Context, v domain.CommunityVoucher) (domain.CommunityVoucher, error)
	GetVoucher(ctx context.Context, id uuid.UUID) (domain.CommunityVoucher, error)
	GetVoucherBySlug(ctx context.Context, slug string) (domain.CommunityVoucher, error)
	ListVouchers(ctx context.Context, activeOnly bool) ([]domain.CommunityVoucher, error)
	UpdateVoucher(ctx context.Context, v domain.CommunityVoucher) (domain.CommunityVoucher, error)
	DeleteVoucher(ctx context.Context, id uuid.UUID) error
	UpsertExternalVoucher(ctx context.Context, v domain.CommunityVoucher) (domain.CommunityVoucher, error)
	DeactivateMissingExternalVouchers(ctx context.Context, keepSlugs []string) error
	RecordExternalVoucherClaim(ctx context.Context, voucherID uuid.UUID, slug, platform, externalUserID, username string, dmSent, dmFallback bool) (domain.CommunityVoucherClaim, error)
	ClaimVoucher(ctx context.Context, in store.ClaimVoucherInput) (domain.CommunityVoucher, domain.CommunityVoucherClaim, error)
	UpdateVoucherClaimDM(ctx context.Context, claimID uuid.UUID, dmSent, dmFallback bool) error
	ListVoucherClaims(ctx context.Context, voucherID uuid.UUID, limit int) ([]domain.CommunityVoucherClaim, error)
	CreateFAQ(ctx context.Context, f domain.CommunityFAQ) (domain.CommunityFAQ, error)
	GetFAQ(ctx context.Context, id uuid.UUID) (domain.CommunityFAQ, error)
	GetFAQBySlug(ctx context.Context, slug string) (domain.CommunityFAQ, error)
	ListFAQs(ctx context.Context, activeOnly bool) ([]domain.CommunityFAQ, error)
	UpdateFAQ(ctx context.Context, f domain.CommunityFAQ) (domain.CommunityFAQ, error)
	DeleteFAQ(ctx context.Context, id uuid.UUID) error
	IncrementFAQHit(ctx context.Context, id uuid.UUID) error
	CreateInteractionLog(ctx context.Context, entry domain.CommunityInteractionLog) (domain.CommunityInteractionLog, error)
	ListInteractionLogs(ctx context.Context, platform, kind string, limit int) ([]domain.CommunityInteractionLog, error)
	CommunityStats(ctx context.Context, now time.Time) (domain.CommunityOverview, error)
	ListSourceContexts(ctx context.Context, enabledOnly bool) ([]domain.SourceContext, error)
}

// SettingsProvider supplies cached community and brand configuration.
type SettingsProvider interface {
	Community() settings.CommunityConfig
	Brand() brand.Config
}

// DiscordBotConfigProvider resolves the active global Discord bot token,
// default review channel ID, and embed color.
type DiscordBotConfigProvider func(ctx context.Context) (token, reviewChannelID, embedColor string, err error)

// Options configures a community Service instance.
type Options struct {
	Store             Store
	Settings          SettingsProvider
	BotConfig         DiscordBotConfigProvider
	BackendAPIKey     func(ctx context.Context) (string, error)
	UpsertUTMCampaign func(ctx context.Context, c *domain.Campaign) error
	BackendHTTPClient func(timeout time.Duration, allowPrivate bool) *http.Client
	HTTPClient        *http.Client // optional
	Logger            *slog.Logger
	Now               func() time.Time
}

// Service implements interactive community workflows (FAQ help, voucher claims
// with DM delivery and ephemeral fallback, tariffs, support escalation) and
// exposes admin operations for the HTTP API.
type Service struct {
	store             Store
	settings          SettingsProvider
	botConfig         DiscordBotConfigProvider
	backendAPIKey     func(ctx context.Context) (string, error)
	upsertUTMCampaign func(ctx context.Context, c *domain.Campaign) error
	backendHTTPClient func(timeout time.Duration, allowPrivate bool) *http.Client
	pubHTTP           *publish.HTTP
	log               *slog.Logger
	now               func() time.Time

	cooldownMu sync.Mutex
	cooldowns  map[string]time.Time

	syncMu              sync.Mutex
	lastSyncAt          *time.Time
	lastSyncErr         string
	lastCampaignsSynced int
	lastUTMSynced       int
}

var _ discordbot.CommunityProvider = (*Service)(nil)

// NewService constructs a Service with safe defaults.
func NewService(opts Options) *Service {
	logger := opts.Logger
	if logger == nil {
		logger = slog.Default()
	}
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	var pubHTTP *publish.HTTP
	if opts.HTTPClient != nil {
		ho := publish.HTTPOptions{
			Timeout: opts.HTTPClient.Timeout,
			Now:     nowFn,
		}
		if opts.HTTPClient.Transport != nil {
			ho.Transport = opts.HTTPClient.Transport
		}
		pubHTTP = publish.NewHTTP(ho)
	}
	return &Service{
		store:             opts.Store,
		settings:          opts.Settings,
		botConfig:         opts.BotConfig,
		backendAPIKey:     opts.BackendAPIKey,
		upsertUTMCampaign: opts.UpsertUTMCampaign,
		backendHTTPClient: opts.BackendHTTPClient,
		pubHTTP:           pubHTTP,
		log:               logger.With("component", "community"),
		now:               nowFn,
		cooldowns:         make(map[string]time.Time),
	}
}

func (s *Service) currentTime() time.Time {
	if s == nil || s.now == nil {
		return time.Now().UTC()
	}
	return s.now().UTC()
}

func (s *Service) communityConfig() settings.CommunityConfig {
	if s == nil || s.settings == nil {
		return settings.OptimalCommunityConfig()
	}
	return s.settings.Community()
}

func (s *Service) brandConfig() brand.Config {
	if s == nil || s.settings == nil {
		return brand.Config{}
	}
	return s.settings.Brand()
}

func (s *Service) resolveBotConfig(ctx context.Context) (token, reviewChannelID, embedColor string, err error) {
	if s == nil || s.botConfig == nil {
		return "", "", defaultEmbedColor, nil
	}
	token, reviewChannelID, embedColor, err = s.botConfig(ctx)
	token = strings.TrimSpace(token)
	reviewChannelID = strings.TrimSpace(reviewChannelID)
	embedColor = strings.TrimSpace(embedColor)
	if embedColor == "" {
		embedColor = defaultEmbedColor
	}
	return token, reviewChannelID, embedColor, err
}

func (s *Service) newBotClient(token string) *discord.BotClient {
	return discord.NewBotClient(discord.BotClientOptions{
		Token: token,
		HTTP:  s.pubHTTP,
	})
}

func (s *Service) checkCooldown(scope, userID string, seconds int, now time.Time) (retryAfter time.Duration, limited bool) {
	if seconds <= 0 || strings.TrimSpace(userID) == "" {
		return 0, false
	}
	key := scope + ":" + strings.TrimSpace(userID)
	duration := time.Duration(seconds) * time.Second

	s.cooldownMu.Lock()
	defer s.cooldownMu.Unlock()

	if until, ok := s.cooldowns[key]; ok {
		if now.Before(until) {
			return until.Sub(now), true
		}
		delete(s.cooldowns, key)
	}

	if len(s.cooldowns) >= maxCooldownEntries {
		for k, until := range s.cooldowns {
			if !now.Before(until) {
				delete(s.cooldowns, k)
			}
		}
	}
	if len(s.cooldowns) >= maxCooldownEntries {
		var oldestKey string
		var oldestUntil time.Time
		first := true
		for k, until := range s.cooldowns {
			if first || until.Before(oldestUntil) {
				oldestKey = k
				oldestUntil = until
				first = false
			}
		}
		if oldestKey != "" {
			delete(s.cooldowns, oldestKey)
		}
	}

	s.cooldowns[key] = now.Add(duration)
	return 0, false
}

func (s *Service) recordInteraction(ctx context.Context, start time.Time, actor discordbot.CommunityActor, kind, action, refID, outcome, detail string) {
	if s == nil || s.store == nil {
		return
	}
	elapsed := s.currentTime().Sub(start)
	latencyMs := int(elapsed.Milliseconds())
	if latencyMs < 0 {
		latencyMs = 0
	}
	entry := domain.CommunityInteractionLog{
		Platform:       domain.PlatformDiscord,
		Kind:           kind,
		Action:         action,
		ExternalUserID: strings.TrimSpace(actor.UserID),
		Username:       truncateRunes(strings.TrimSpace(actor.Username), 100),
		ChannelID:      strings.TrimSpace(actor.ChannelID),
		RefID:          truncateRunes(strings.TrimSpace(refID), 120),
		Outcome:        outcome,
		Detail:         truncateRunes(detail, 200),
		LatencyMs:      latencyMs,
		CreatedAt:      s.currentTime(),
	}
	if _, err := s.store.CreateInteractionLog(ctx, entry); err != nil {
		s.log.Warn("community: failed to record interaction log",
			"kind", kind,
			"action", action,
			"outcome", outcome,
			"err", err.Error(),
		)
	}
}

// IsCommunityPublic reports whether public Discord community commands are active.
func (s *Service) IsCommunityPublic(_ context.Context) bool {
	if s == nil || s.settings == nil {
		return false
	}
	cfg := s.settings.Community()
	return cfg.Enabled && cfg.Discord.Enabled && cfg.Discord.PublicCommandsEnabled
}

// IsSupportEnabled reports whether the optional support/feedback ticket module is enabled.
func (s *Service) IsSupportEnabled(_ context.Context) bool {
	if s == nil || s.settings == nil {
		return false
	}
	cfg := s.settings.Community()
	return cfg.Enabled && cfg.Discord.Enabled && cfg.Support.Enabled
}

// HandleHelp answers community help/FAQ queries quickly without invoking an LLM.
func (s *Service) HandleHelp(ctx context.Context, actor discordbot.CommunityActor, topic string) (discordbot.CommunityReply, error) {
	start := s.currentTime()
	cfg := s.communityConfig()
	_, _, embedColor, _ := s.resolveBotConfig(ctx)
	if !cfg.Enabled || !cfg.Discord.Enabled {
		s.recordInteraction(ctx, start, actor, "help", "query", "", "disabled", "community_disabled")
		return ephemeralText("Die Community-Hilfe ist derzeit deaktiviert."), nil
	}
	rawTopic := strings.TrimSpace(topic)
	cooldownSec := cfg.Discord.PerUserCooldownSeconds
	if cooldownSec > 2 && (isGeneralHelpTopic(rawTopic) || (!strings.Contains(rawTopic, " ") && strings.Contains(rawTopic, "-"))) {
		cooldownSec = 2
	}
	if wait, limited := s.checkCooldown("help", actor.UserID, cooldownSec, start); limited {
		s.recordInteraction(ctx, start, actor, "help", "query", "", "cooldown", "per_user_cooldown")
		secs := max(1, int(wait.Round(time.Second)/time.Second))
		return ephemeralText(fmt.Sprintf("Bitte warte noch %d Sekunden, bevor du erneut Hilfe anforderst.", secs)), nil
	}
	if s.store == nil {
		return ephemeralText("Die Hilfe-Datenbank ist derzeit nicht verfügbar."), nil
	}

	faqs, err := s.store.ListFAQs(ctx, true)
	if err != nil {
		s.log.Warn("community: failed to list FAQs", "err", err.Error())
		s.recordInteraction(ctx, start, actor, "help", "query", "", "error", "faq_list_failed")
		return ephemeralText("Die FAQ-Einträge konnten gerade nicht geladen werden."), nil
	}

	cleanTopic := strings.TrimSpace(topic)
	if isGeneralHelpTopic(cleanTopic) {
		cleanTopic = ""
	}
	selected, matched := selectFAQs(faqs, cleanTopic, maxFAQResults)
	if matched {
		for _, faq := range selected {
			if err := s.store.IncrementFAQHit(ctx, faq.ID); err != nil {
				s.log.Warn("community: failed to increment FAQ hit", "faq_id", faq.ID.String(), "err", err.Error())
			}
		}
	}

	fields := make([]discordbot.CommunityField, 0, len(selected)+1)
	for _, faq := range selected {
		val := strings.TrimSpace(faq.Answer)
		if u := strings.TrimSpace(faq.ActionURL); isValidHTTPURL(u) {
			label := strings.TrimSpace(faq.ActionLabel)
			if label == "" {
				label = "Mehr erfahren"
			}
			val = appendLineWithLimit(val, fmt.Sprintf("[%s](%s)", label, u), maxEmbedFieldValue)
		}
		fields = append(fields, discordbot.CommunityField{
			Name:   truncateRunes(faq.Question, maxEmbedFieldName),
			Value:  truncateRunes(val, maxEmbedFieldValue),
			Inline: false,
		})
	}

	activeCtxCount := 0
	if cfg.Support.IncludeLiveContext {
		contexts, cerr := s.store.ListSourceContexts(ctx, true)
		if cerr != nil {
			s.log.Warn("community: failed to list source contexts", "err", cerr.Error())
		} else {
			lines := collectActiveContextLines(contexts, start, maxContextResults)
			activeCtxCount = len(lines)
			if len(lines) > 0 {
				fields = append(fields, discordbot.CommunityField{
					Name:   "Aktuelle Hinweise",
					Value:  truncateRunes(strings.Join(lines, "\n"), maxEmbedFieldValue),
					Inline: false,
				})
			}
		}
	}

	intro := strings.TrimSpace(cfg.Discord.HelpIntro)
	if intro == "" {
		intro = "Hier findest du schnelle Antworten auf die häufigsten Fragen."
	}
	title := "Hilfe & FAQ"
	if cleanTopic != "" {
		title = "Hilfe & FAQ · " + truncateRunes(cleanTopic, 60)
		if !matched && len(selected) > 0 {
			intro += "\n\nFür dein Thema gab es keinen exakten Treffer – hier sind unsere wichtigsten FAQs:"
		}
	}
	if len(selected) == 0 {
		intro += "\n\nAktuell sind noch keine FAQ-Einträge hinterlegt."
	}

	var selectMenu *discordbot.CommunitySelectMenu
	if len(faqs) > 0 {
		sortedFAQs := make([]domain.CommunityFAQ, len(faqs))
		copy(sortedFAQs, faqs)
		sort.SliceStable(sortedFAQs, func(i, j int) bool {
			return sortedFAQs[i].Priority > sortedFAQs[j].Priority
		})
		opts := make([]discordbot.CommunitySelectOption, 0, min(len(sortedFAQs), 25))
		for _, f := range sortedFAQs {
			slug := strings.TrimSpace(f.Slug)
			question := strings.TrimSpace(f.Question)
			if slug == "" || question == "" {
				continue
			}
			opts = append(opts, discordbot.CommunitySelectOption{
				Label:       truncateRunes(question, 100),
				Value:       slug,
				Description: truncateRunes(strings.TrimSpace(f.Topic), 100),
				Default:     matched && len(selected) == 1 && strings.EqualFold(strings.TrimSpace(selected[0].Slug), slug),
			})
			if len(opts) >= 25 {
				break
			}
		}
		if len(opts) > 0 {
			selectMenu = &discordbot.CommunitySelectMenu{
				CustomID:    "zc_community:faq_select:picker",
				Placeholder: "FAQ-Thema auswählen …",
				Options:     opts,
			}
		}
	}

	buttons := make([]discordbot.CommunityButton, 0, 4)
	if len(selected) > 0 && strings.TrimSpace(selected[0].Slug) != "" {
		dmLabel := "FAQ per DM"
		if matched && len(selected) == 1 {
			dmLabel = "Diese FAQ per DM"
		}
		buttons = append(buttons, discordbot.CommunityButton{
			Label:    dmLabel,
			CustomID: "zc_community:dm_faq:" + strings.TrimSpace(selected[0].Slug),
			Style:    1,
		})
	}
	if cleanTopic != "" {
		buttons = append(buttons, discordbot.CommunityButton{
			Label:    "Alle FAQs",
			CustomID: "zc_community:help:general",
			Style:    2,
		})
	}
	if cfg.Support.Enabled {
		buttons = append(buttons, discordbot.CommunityButton{
			Label:    "Support / Feedback",
			CustomID: "zc_community:feedback:help",
			Style:    2,
		})
		if u := strings.TrimSpace(cfg.Support.SupportURL); isValidHTTPURL(u) {
			buttons = append(buttons, discordbot.CommunityButton{
				Label: "Support öffnen",
				URL:   u,
				Style: 5,
			})
		}
	} else {
		if activeSlug := s.resolveActiveVoucherSlug(ctx, cfg.Discord.DefaultVoucherSlug, start); activeSlug != "" {
			buttons = append(buttons, discordbot.CommunityButton{
				Label:    "Gutschein holen",
				CustomID: "zc_community:voucher:" + activeSlug,
				Style:    3,
			})
		}
		if cfg.Support.IncludeBrandProducts {
			buttons = append(buttons, discordbot.CommunityButton{
				Label:    "Tarife ansehen",
				CustomID: "zc_community:tariffs:view",
				Style:    2,
			})
		}
	}

	outcome := "ok"
	refID := ""
	if matched && len(selected) > 0 {
		refID = selected[0].Slug
	} else if cleanTopic != "" {
		outcome = "no_match"
	}
	detail := fmt.Sprintf("matched=%t count=%d live_ctx=%d", matched, len(selected), activeCtxCount)
	s.recordInteraction(ctx, start, actor, "help", "query", refID, outcome, detail)

	return discordbot.CommunityReply{
		Title:       title,
		Description: truncateRunes(intro, maxEmbedDescLen),
		Color:       embedColor,
		Footer:      footerOrDefault(cfg.Discord.FooterText),
		Fields:      fields,
		Buttons:     buttons,
		SelectMenu:  selectMenu,
		Ephemeral:   true,
	}, nil
}

// HandleVoucher atomically claims a voucher and delivers the code via Discord DM
// with optional ephemeral-only fallback when DMs are blocked.
func (s *Service) HandleVoucher(ctx context.Context, actor discordbot.CommunityActor, slug string) (discordbot.CommunityReply, error) {
	start := s.currentTime()
	cfg := s.communityConfig()
	botToken, _, embedColor, botCfgErr := s.resolveBotConfig(ctx)
	if !cfg.Enabled || !cfg.Discord.Enabled {
		s.recordInteraction(ctx, start, actor, "voucher", "claim", "", "disabled", "community_disabled")
		return ephemeralText("Gutscheine sind derzeit deaktiviert."), nil
	}
	if s.store == nil {
		return ephemeralText("Gutscheine sind derzeit nicht verfügbar."), nil
	}

	targetSlug := strings.ToLower(strings.TrimSpace(slug))
	if targetSlug == "" {
		targetSlug = strings.ToLower(strings.TrimSpace(cfg.Discord.DefaultVoucherSlug))
	}
	if targetSlug == "" {
		vouchers, err := s.store.ListVouchers(ctx, true)
		if err != nil {
			s.log.Warn("community: failed to list active vouchers", "err", err.Error())
			s.recordInteraction(ctx, start, actor, "voucher", "claim", "", "error", "voucher_list_failed")
			return ephemeralText("Aktuelle Gutscheine konnten gerade nicht geladen werden."), nil
		}
		for _, v := range vouchers {
			if v.IsAvailableAt(start) {
				targetSlug = strings.TrimSpace(v.Slug)
				break
			}
		}
	}
	if targetSlug == "" {
		s.recordInteraction(ctx, start, actor, "voucher", "claim", "", "unavailable", "no_active_voucher")
		return ephemeralText("Aktuell ist leider kein aktiver Gutschein verfügbar."), nil
	}

	var (
		voucher domain.CommunityVoucher
		claim   domain.CommunityVoucherClaim
		apiKey  string
		err     error
	)
	existing, lookupErr := s.store.GetVoucherBySlug(ctx, targetSlug)
	useExternal := cfg.Backend.Enabled && (!cfg.Backend.AllowLocalVouchers || (lookupErr == nil && existing.CodeMode == domain.VoucherModeExternal))

	if useExternal {
		baseURL := strings.TrimSpace(cfg.Backend.BaseURL)
		if baseURL == "" {
			s.recordInteraction(ctx, start, actor, "voucher", "claim", targetSlug, "disabled", "backend_not_configured")
			return ephemeralText("Gutscheine werden direkt über das Zenit-Hosting-Backend bereitgestellt. Bitte konfiguriere zuerst die Backend-Anbindung im Community-Hub."), nil
		}
		if s.backendAPIKey != nil {
			apiKey, _ = s.backendAPIKey(ctx)
		}
		client := s.newBackendClient(cfg.Backend)
		issued, ierr := IssueBackendVoucher(ctx, client, baseURL, apiKey, ExternalIssueRequest{
			CampaignSlug:   targetSlug,
			Platform:       domain.PlatformDiscord,
			ExternalUserID: strings.TrimSpace(actor.UserID),
			Username:       strings.TrimSpace(actor.Username),
		})
		if ierr != nil {
			err = ierr
		} else {
			voucher = existing
			if voucher.Slug == "" {
				voucher.Slug = targetSlug
			}
			if strings.TrimSpace(issued.Title) != "" {
				voucher.Title = strings.TrimSpace(issued.Title)
			}
			if voucher.Title == "" {
				voucher.Title = targetSlug
			}
			if strings.TrimSpace(issued.DiscountLabel) != "" {
				voucher.DiscountLabel = strings.TrimSpace(issued.DiscountLabel)
			}
			if strings.TrimSpace(issued.RedeemURL) != "" {
				voucher.RedeemURL = strings.TrimSpace(issued.RedeemURL)
			}
			claim.CodeIssued = issued.Code
		}
	} else {
		voucher, claim, err = s.store.ClaimVoucher(ctx, store.ClaimVoucherInput{
			Slug:           targetSlug,
			Platform:       domain.PlatformDiscord,
			ExternalUserID: strings.TrimSpace(actor.UserID),
			Username:       strings.TrimSpace(actor.Username),
			Now:            start,
		})
	}
	if err != nil {
		msg, outcome := mapVoucherClaimError(err)
		if outcome == "error" {
			s.log.Warn("community: failed to claim voucher", "slug", targetSlug, "err", redactSecrets(err.Error(), apiKey, botToken))
		}
		s.recordInteraction(ctx, start, actor, "voucher", "claim", targetSlug, outcome, outcome)
		if errors.Is(err, store.ErrVoucherUserLimit) {
			buttons := make([]discordbot.CommunityButton, 0, 2)
			if cfg.Support.Enabled {
				if u := strings.TrimSpace(cfg.Support.SupportURL); isValidHTTPURL(u) {
					buttons = append(buttons, discordbot.CommunityButton{
						Label: "Support-Portal",
						URL:   u,
						Style: 5,
					})
				}
			}
			buttons = append(buttons, discordbot.CommunityButton{
				Label:    "Hilfe",
				CustomID: "zc_community:help:general",
				Style:    2,
			})
			return discordbot.CommunityReply{
				Title:       "Gutschein bereits erhalten",
				Description: msg,
				Color:       embedColor,
				Footer:      footerOrDefault(cfg.Discord.FooterText),
				Buttons:     buttons,
				Ephemeral:   true,
			}, nil
		}
		return ephemeralText(msg), nil
	}

	recordDM := func(dmSent, dmFallback bool) {
		if useExternal {
			if voucher.ID != uuid.Nil {
				if _, rerr := s.store.RecordExternalVoucherClaim(ctx, voucher.ID, voucher.Slug, domain.PlatformDiscord, strings.TrimSpace(actor.UserID), strings.TrimSpace(actor.Username), dmSent, dmFallback); rerr != nil {
					s.log.Warn("community: failed to record external voucher claim", "slug", voucher.Slug, "err", redactSecrets(rerr.Error(), apiKey, claim.CodeIssued))
				}
			}
			return
		}
		if uerr := s.store.UpdateVoucherClaimDM(ctx, claim.ID, dmSent, dmFallback); uerr != nil {
			s.log.Warn("community: failed to update voucher claim DM status", "claim_id", claim.ID.String(), "err", uerr.Error())
		}
	}

	userLabel := displayActorName(actor)
	footer := footerOrDefault(cfg.Discord.FooterText)
	tmpl := strings.TrimSpace(cfg.DMTemplates.Voucher)
	if tmpl == "" {
		tmpl = defaultVoucherTmpl
	}
	rendered := renderTemplate(tmpl, map[string]string{
		"code":     claim.CodeIssued,
		"discount": voucher.DiscountLabel,
		"url":      voucher.RedeemURL,
		"title":    voucher.Title,
		"user":     userLabel,
		"footer":   footer,
	})

	dmButtons := []discordbot.CommunityButton{}
	redeemURL := strings.TrimSpace(voucher.RedeemURL)
	if isValidHTTPURL(redeemURL) {
		dmButtons = append(dmButtons, discordbot.CommunityButton{
			Label: "Jetzt einlösen",
			URL:   redeemURL,
			Style: 5,
		})
	}
	if cfg.Support.Enabled {
		if supportURL := strings.TrimSpace(cfg.Support.SupportURL); isValidHTTPURL(supportURL) && supportURL != redeemURL {
			dmButtons = append(dmButtons, discordbot.CommunityButton{
				Label: "Support-Portal",
				URL:   supportURL,
				Style: 5,
			})
		}
	}

	if botCfgErr != nil {
		s.log.Warn("community: bot config unavailable for voucher DM", "slug", voucher.Slug)
	}
	if botCfgErr == nil && botToken != "" {
		client := s.newBotClient(botToken)
		payload := buildDMPayload(voucher.Title, rendered, embedColor, footer, dmButtons)
		_, dmErr := client.SendDirectMessage(ctx, actor.UserID, payload)
		if dmErr == nil {
			recordDM(true, false)
			s.recordInteraction(ctx, start, actor, "voucher", "claim", voucher.Slug, "dm_sent", "dm_sent")
			confirmButtons := make([]discordbot.CommunityButton, 0, 2)
			if isValidHTTPURL(redeemURL) {
				confirmButtons = append(confirmButtons, discordbot.CommunityButton{
					Label: "Jetzt einlösen",
					URL:   redeemURL,
					Style: 5,
				})
			}
			confirmButtons = append(confirmButtons, discordbot.CommunityButton{
				Label:    "Hilfe",
				CustomID: "zc_community:help:general",
				Style:    2,
			})
			return discordbot.CommunityReply{
				Title:       "Gutschein unterwegs",
				Description: "Dein Gutschein wurde dir per Privatnachricht geschickt!",
				Color:       embedColor,
				Footer:      footer,
				Buttons:     confirmButtons,
				Ephemeral:   true,
			}, nil
		}

		reason := "dm_failed"
		if discord.IsDMBlockedError(dmErr) {
			reason = "dm_blocked"
		}
		// Never log raw voucher code, API key, or bot token.
		s.log.Warn("community: voucher DM delivery failed",
			"slug", voucher.Slug,
			"claim_id", claim.ID.String(),
			"reason", reason,
			"err", redactSecrets(dmErr.Error(), botToken, apiKey, claim.CodeIssued),
		)
		if cfg.Discord.DMFallbackEphemeral {
			recordDM(false, true)
			s.recordInteraction(ctx, start, actor, "voucher", "claim", voucher.Slug, "dm_fallback", reason)
			note := "Deine Privatnachrichten sind geschlossen – deshalb siehst du deinen Gutschein hier nur privat für dich:"
			if reason != "dm_blocked" {
				note = "Die Privatnachricht konnte gerade nicht zugestellt werden – deshalb siehst du deinen Gutschein hier nur privat für dich:"
			}
			return discordbot.CommunityReply{
				Title:       voucher.Title,
				Description: truncateRunes(note+"\n\n"+rendered, maxEmbedDescLen),
				Color:       embedColor,
				Footer:      footer,
				Buttons:     dmButtons,
				Ephemeral:   true,
			}, nil
		}
		recordDM(false, false)
		s.recordInteraction(ctx, start, actor, "voucher", "claim", voucher.Slug, "dm_failed", reason)
		return ephemeralText("Dein Gutschein wurde reserviert, aber ich konnte dir keine Privatnachricht senden. Bitte aktiviere Direktnachrichten von Servermitgliedern und versuche es erneut."), nil
	}

	if cfg.Discord.DMFallbackEphemeral {
		recordDM(false, true)
		s.recordInteraction(ctx, start, actor, "voucher", "claim", voucher.Slug, "dm_fallback", "no_bot_token")
		return discordbot.CommunityReply{
			Title:       voucher.Title,
			Description: truncateRunes("Hier ist dein Gutschein (nur privat für dich sichtbar):\n\n"+rendered, maxEmbedDescLen),
			Color:       embedColor,
			Footer:      footer,
			Buttons:     dmButtons,
			Ephemeral:   true,
		}, nil
	}
	recordDM(false, false)
	s.recordInteraction(ctx, start, actor, "voucher", "claim", voucher.Slug, "dm_failed", "no_bot_token")
	return ephemeralText("Privatnachrichten sind derzeit nicht verfügbar. Bitte wende dich an den Support."), nil
}

// HandleTariffs builds a compact German overview of brand products and tariffs.
func (s *Service) HandleTariffs(ctx context.Context, actor discordbot.CommunityActor) (discordbot.CommunityReply, error) {
	start := s.currentTime()
	cfg := s.communityConfig()
	b := s.brandConfig()
	_, _, embedColor, _ := s.resolveBotConfig(ctx)
	if !cfg.Enabled || !cfg.Discord.Enabled {
		s.recordInteraction(ctx, start, actor, "tariffs", "view", "", "disabled", "community_disabled")
		return ephemeralText("Die Tarifübersicht ist derzeit deaktiviert."), nil
	}
	if wait, limited := s.checkCooldown("tariffs", actor.UserID, cfg.Discord.PerUserCooldownSeconds, start); limited {
		s.recordInteraction(ctx, start, actor, "tariffs", "view", "", "cooldown", "per_user_cooldown")
		secs := max(1, int(wait.Round(time.Second)/time.Second))
		return ephemeralText(fmt.Sprintf("Bitte warte noch %d Sekunden, bevor du die Tarife erneut abrufst.", secs)), nil
	}

	intro := strings.TrimSpace(cfg.Discord.TariffsIntro)
	if intro == "" {
		intro = "Hier findest du eine Übersicht unserer aktuellen Tarife und Produkte."
	}

	fields := make([]discordbot.CommunityField, 0, len(b.Products))
	if cfg.Support.IncludeBrandProducts {
		for _, p := range b.Products {
			name := strings.TrimSpace(p.Name)
			if name == "" {
				continue
			}
			val := strings.TrimSpace(p.Description)
			if u := strings.TrimSpace(p.URL); isValidHTTPURL(u) {
				val = appendLineWithLimit(val, fmt.Sprintf("[Mehr Infos](%s)", u), maxEmbedFieldValue)
			}
			if val == "" {
				val = "Weitere Informationen auf unserer Website."
			}
			fields = append(fields, discordbot.CommunityField{
				Name:   truncateRunes(name, maxEmbedFieldName),
				Value:  truncateRunes(val, maxEmbedFieldValue),
				Inline: false,
			})
		}
	}

	buttons := make([]discordbot.CommunityButton, 0, 3)
	if cfg.Support.Enabled {
		if u := strings.TrimSpace(cfg.Support.SupportURL); isValidHTTPURL(u) {
			buttons = append(buttons, discordbot.CommunityButton{
				Label: "Support & Tarife",
				URL:   u,
				Style: 5,
			})
		}
	}
	if activeSlug := s.resolveActiveVoucherSlug(ctx, cfg.Discord.DefaultVoucherSlug, start); activeSlug != "" {
		buttons = append(buttons, discordbot.CommunityButton{
			Label:    "Gutschein holen",
			CustomID: "zc_community:voucher:" + activeSlug,
			Style:    3,
		})
	}
	buttons = append(buttons, discordbot.CommunityButton{
		Label:    "Hilfe",
		CustomID: "zc_community:help:general",
		Style:    2,
	})

	s.recordInteraction(ctx, start, actor, "tariffs", "view", "", "ok", fmt.Sprintf("products=%d", len(fields)))

	return discordbot.CommunityReply{
		Title:       "Tarife & Pakete",
		Description: truncateRunes(intro, maxEmbedDescLen),
		Color:       embedColor,
		Footer:      footerOrDefault(cfg.Discord.FooterText),
		Fields:      fields,
		Buttons:     buttons,
		Ephemeral:   true,
	}, nil
}

// HandleFAQDM sends a specific FAQ entry via Discord DM with ephemeral fallback on 50007.
func (s *Service) HandleFAQDM(ctx context.Context, actor discordbot.CommunityActor, slug string) (discordbot.CommunityReply, error) {
	start := s.currentTime()
	cfg := s.communityConfig()
	botToken, _, embedColor, botCfgErr := s.resolveBotConfig(ctx)
	if !cfg.Enabled || !cfg.Discord.Enabled {
		s.recordInteraction(ctx, start, actor, "faq_dm", "send", "", "disabled", "community_disabled")
		return ephemeralText("Die Community-Funktion ist derzeit deaktiviert."), nil
	}
	if wait, limited := s.checkCooldown("dm_faq", actor.UserID, cfg.Discord.PerUserCooldownSeconds, start); limited {
		s.recordInteraction(ctx, start, actor, "faq_dm", "send", "", "cooldown", "per_user_cooldown")
		secs := max(1, int(wait.Round(time.Second)/time.Second))
		return ephemeralText(fmt.Sprintf("Bitte warte noch %d Sekunden, bevor du erneut eine FAQ-DM anforderst.", secs)), nil
	}
	if s.store == nil {
		return ephemeralText("Die FAQ-Datenbank ist derzeit nicht verfügbar."), nil
	}

	cleanSlug := strings.TrimSpace(slug)
	if cleanSlug == "" {
		return ephemeralText("Es wurde keine FAQ ausgewählt."), nil
	}
	faq, err := s.store.GetFAQBySlug(ctx, cleanSlug)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			s.recordInteraction(ctx, start, actor, "faq_dm", "send", cleanSlug, "not_found", "not_found")
			return ephemeralText("Diese FAQ wurde leider nicht gefunden."), nil
		}
		s.log.Warn("community: failed to load FAQ for DM", "slug", cleanSlug, "err", err.Error())
		s.recordInteraction(ctx, start, actor, "faq_dm", "send", cleanSlug, "error", "faq_load_failed")
		return ephemeralText("Die FAQ konnte gerade nicht geladen werden."), nil
	}
	if !faq.Active {
		s.recordInteraction(ctx, start, actor, "faq_dm", "send", faq.Slug, "inactive", "inactive")
		return ephemeralText("Diese FAQ ist aktuell nicht aktiv."), nil
	}

	if herr := s.store.IncrementFAQHit(ctx, faq.ID); herr != nil {
		s.log.Warn("community: failed to increment FAQ hit", "faq_id", faq.ID.String(), "err", herr.Error())
	}

	footer := footerOrDefault(cfg.Discord.FooterText)
	targetURL := strings.TrimSpace(faq.ActionURL)
	if !isValidHTTPURL(targetURL) {
		targetURL = strings.TrimSpace(cfg.Support.SupportURL)
	}
	tmpl := strings.TrimSpace(cfg.DMTemplates.FAQ)
	if tmpl == "" {
		tmpl = defaultFAQTmpl
	}
	rendered := renderTemplate(tmpl, map[string]string{
		"user":     displayActorName(actor),
		"title":    faq.Question,
		"url":      targetURL,
		"footer":   footer,
		"discount": "",
		"code":     "",
	})
	body := rendered
	if ans := strings.TrimSpace(faq.Answer); ans != "" {
		body = rendered + "\n\n" + ans
	}

	buttons := []discordbot.CommunityButton{}
	if isValidHTTPURL(targetURL) {
		label := strings.TrimSpace(faq.ActionLabel)
		if label == "" {
			label = "Mehr erfahren"
		}
		buttons = append(buttons, discordbot.CommunityButton{
			Label: label,
			URL:   targetURL,
			Style: 5,
		})
	}

	if botCfgErr == nil && botToken != "" {
		client := s.newBotClient(botToken)
		payload := buildDMPayload(faq.Question, body, embedColor, footer, buttons)
		_, dmErr := client.SendDirectMessage(ctx, actor.UserID, payload)
		if dmErr == nil {
			s.recordInteraction(ctx, start, actor, "faq_dm", "send", faq.Slug, "dm_sent", "dm_sent")
			return ephemeralText("Ich habe dir die FAQ-Infos per Privatnachricht geschickt!"), nil
		}
		reason := "dm_failed"
		if discord.IsDMBlockedError(dmErr) {
			reason = "dm_blocked"
		}
		s.log.Warn("community: FAQ DM delivery failed",
			"slug", faq.Slug,
			"reason", reason,
			"err", redactSecrets(dmErr.Error(), botToken),
		)
		if cfg.Discord.DMFallbackEphemeral {
			s.recordInteraction(ctx, start, actor, "faq_dm", "send", faq.Slug, "dm_fallback", reason)
			return discordbot.CommunityReply{
				Title:       truncateRunes(faq.Question, 256),
				Description: truncateRunes("Deine DMs sind geschlossen – hier die Infos direkt privat für dich:\n\n"+body, maxEmbedDescLen),
				Color:       embedColor,
				Footer:      footer,
				Buttons:     buttons,
				Ephemeral:   true,
			}, nil
		}
		s.recordInteraction(ctx, start, actor, "faq_dm", "send", faq.Slug, "dm_failed", reason)
		return ephemeralText("Ich konnte dir keine Privatnachricht senden. Bitte aktiviere Direktnachrichten von Servermitgliedern."), nil
	}

	if cfg.Discord.DMFallbackEphemeral {
		s.recordInteraction(ctx, start, actor, "faq_dm", "send", faq.Slug, "dm_fallback", "no_bot_token")
		return discordbot.CommunityReply{
			Title:       truncateRunes(faq.Question, 256),
			Description: truncateRunes(body, maxEmbedDescLen),
			Color:       embedColor,
			Footer:      footer,
			Buttons:     buttons,
			Ephemeral:   true,
		}, nil
	}
	s.recordInteraction(ctx, start, actor, "faq_dm", "send", faq.Slug, "dm_failed", "no_bot_token")
	return ephemeralText("Privatnachrichten sind derzeit nicht verfügbar."), nil
}

// HandleSupportSubmit creates a ticket reference, escalates an embed to the
// configured support/review channel, sends a best-effort confirmation DM, and
// returns an ephemeral reply with ticket number and SLA.
func (s *Service) HandleSupportSubmit(ctx context.Context, actor discordbot.CommunityActor, ref, subject, details string) (discordbot.CommunityReply, error) {
	start := s.currentTime()
	cfg := s.communityConfig()
	botToken, reviewChannelID, embedColor, botCfgErr := s.resolveBotConfig(ctx)
	if !cfg.Enabled || !cfg.Discord.Enabled || !cfg.Support.Enabled {
		reason := "community_disabled"
		msg := "Das Support-Formular ist derzeit deaktiviert."
		if cfg.Enabled && cfg.Discord.Enabled && !cfg.Support.Enabled {
			reason = "support_disabled"
			msg = "Support-Tickets werden direkt über unser Kundenportal bearbeitet."
		}
		s.recordInteraction(ctx, start, actor, "support", "submit", "", "disabled", reason)
		return ephemeralText(msg), nil
	}
	if wait, limited := s.checkCooldown("support", actor.UserID, cfg.Discord.PerUserCooldownSeconds, start); limited {
		s.recordInteraction(ctx, start, actor, "support", "submit", "", "cooldown", "per_user_cooldown")
		secs := max(1, int(wait.Round(time.Second)/time.Second))
		return ephemeralText(fmt.Sprintf("Bitte warte noch %d Sekunden, bevor du eine weitere Anfrage sendest.", secs)), nil
	}

	cleanSubject := truncateRunes(strings.TrimSpace(subject), maxSupportSubjectLen)
	cleanDetails := truncateRunes(strings.TrimSpace(details), maxSupportDetailsLen)
	cleanRef := truncateRunes(strings.TrimSpace(ref), 64)
	if cleanSubject == "" || cleanDetails == "" {
		return ephemeralText("Bitte gib sowohl einen Betreff als auch eine kurze Beschreibung an."), nil
	}

	ticketID := generateTicketID(cfg.Support.TicketPrefix, start)
	footer := footerOrDefault(cfg.Discord.FooterText)
	sla := strings.TrimSpace(cfg.Support.ResponseSLA)
	if sla == "" {
		sla = settings.DefaultCommunityResponseSLA
	}

	targetChannel := strings.TrimSpace(cfg.Support.EscalationChannelID)
	if targetChannel == "" {
		targetChannel = reviewChannelID
	}

	escalated := false
	if botCfgErr == nil && botToken != "" {
		client := s.newBotClient(botToken)
		if targetChannel != "" {
			ticketEmbed := discord.Embed{
				Title:       truncateRunes(fmt.Sprintf("Support-Ticket %s · %s", ticketID, cleanSubject), 256),
				Description: cleanDetails,
				Color:       parseHexColor(embedColor),
				Timestamp:   start.Format(time.RFC3339),
				Footer:      &discord.EmbedFooter{Text: footer},
				Fields: []discord.EmbedField{
					{Name: "Ticket-ID", Value: ticketID, Inline: true},
					{Name: "Benutzer", Value: displayActorName(actor), Inline: true},
					{Name: "Status", Value: "Offen", Inline: true},
				},
			}
			if cleanRef != "" {
				ticketEmbed.Fields = append(ticketEmbed.Fields, discord.EmbedField{
					Name:   "Kontext",
					Value:  cleanRef,
					Inline: true,
				})
			}
			ticketButtons := []discord.ButtonComponent{
				{
					Type:     2,
					Style:    1,
					Label:    "Übernehmen",
					CustomID: "zc_community:ticket:claim:" + ticketID,
				},
				{
					Type:     2,
					Style:    3,
					Label:    "Als gelöst markieren",
					CustomID: "zc_community:ticket:resolve:" + ticketID,
				},
			}
			if u := strings.TrimSpace(cfg.Support.SupportURL); isValidHTTPURL(u) {
				ticketButtons = append(ticketButtons, discord.ButtonComponent{
					Type:  2,
					Style: 5,
					Label: "Support-Portal",
					URL:   u,
				})
			}
			payload := discord.MessagePayload{
				Embeds: []discord.Embed{ticketEmbed},
				Components: []discord.ActionRowComponent{
					{Type: 1, Components: ticketButtons},
				},
				AllowedMentions: &discord.AllowedMentions{Parse: []string{}},
			}
			if _, cerr := client.CreateChannelMessage(ctx, targetChannel, payload, nil); cerr != nil {
				s.log.Warn("community: failed to post support ticket embed",
					"ticket_id", ticketID,
					"channel_id", targetChannel,
					"err", redactSecrets(cerr.Error(), botToken),
				)
			} else {
				escalated = true
			}
		}

		// Best-effort confirmation DM.
		tmpl := strings.TrimSpace(cfg.DMTemplates.SupportConfirm)
		if tmpl == "" {
			tmpl = defaultSupportTmpl
		}
		dmBody := renderTemplate(tmpl, map[string]string{
			"user":     displayActorName(actor),
			"title":    fmt.Sprintf("%s – %s", ticketID, cleanSubject),
			"url":      cfg.Support.SupportURL,
			"footer":   footer,
			"discount": "",
			"code":     "",
		})
		dmPayload := buildDMPayload("Anfrage erhalten · "+ticketID, dmBody, embedColor, footer, nil)
		if _, dmErr := client.SendDirectMessage(ctx, actor.UserID, dmPayload); dmErr != nil {
			s.log.Warn("community: support confirmation DM failed",
				"ticket_id", ticketID,
				"reason", dmFailureReason(dmErr),
				"err", redactSecrets(dmErr.Error(), botToken),
			)
		}
	}

	outcome := "ok"
	detail := "no_channel"
	if escalated {
		outcome = "escalated"
		detail = "escalated"
	}
	if cleanRef != "" {
		detail += " ref=" + cleanRef
	}
	// Do not store raw message details/PII in interaction logs.
	s.recordInteraction(ctx, start, actor, "support", "submit", ticketID, outcome, detail)

	replyDesc := fmt.Sprintf("Deine Anfrage wurde unter der Ticket-Nummer **%s** aufgenommen.\nAntwortzeit: %s.", ticketID, sla)
	buttons := []discordbot.CommunityButton{}
	if u := strings.TrimSpace(cfg.Support.SupportURL); isValidHTTPURL(u) {
		buttons = append(buttons, discordbot.CommunityButton{
			Label: "Support-Portal",
			URL:   u,
			Style: 5,
		})
	}
	return discordbot.CommunityReply{
		Title:       "Vielen Dank für deine Nachricht",
		Description: replyDesc,
		Color:       embedColor,
		Footer:      footer,
		Buttons:     buttons,
		Ephemeral:   true,
	}, nil
}

// RecordTicketAction records a staff claim/resolve ticket action in interaction logs.
func (s *Service) RecordTicketAction(ctx context.Context, actor discordbot.CommunityActor, ticketID, action string) {
	if s == nil {
		return
	}
	cleanAction := strings.TrimSpace(action)
	if cleanAction != "claim" && cleanAction != "resolve" {
		return
	}
	s.recordInteraction(ctx, s.currentTime(), actor, "support", cleanAction, ticketID, "ok", "staff_"+cleanAction)
}

// --- Admin / API methods ---------------------------------------------------

// Overview returns aggregated community metrics and recent activity.
func (s *Service) Overview(ctx context.Context) (domain.CommunityOverview, error) {
	return s.store.CommunityStats(ctx, s.currentTime())
}

// ListVouchers lists vouchers, optionally filtered to active ones.
func (s *Service) ListVouchers(ctx context.Context, activeOnly bool) ([]domain.CommunityVoucher, error) {
	return s.store.ListVouchers(ctx, activeOnly)
}

// CreateVoucher creates a new voucher record.
func (s *Service) CreateVoucher(ctx context.Context, v domain.CommunityVoucher) (domain.CommunityVoucher, error) {
	v.Slug = strings.ToLower(strings.TrimSpace(v.Slug))
	return s.store.CreateVoucher(ctx, v)
}

// UpdateVoucher updates an existing voucher record.
func (s *Service) UpdateVoucher(ctx context.Context, v domain.CommunityVoucher) (domain.CommunityVoucher, error) {
	v.Slug = strings.ToLower(strings.TrimSpace(v.Slug))
	return s.store.UpdateVoucher(ctx, v)
}

// DeleteVoucher removes a voucher by ID.
func (s *Service) DeleteVoucher(ctx context.Context, id uuid.UUID) error {
	return s.store.DeleteVoucher(ctx, id)
}

// ListVoucherClaims lists claims for a voucher (or all vouchers when voucherID is uuid.Nil).
func (s *Service) ListVoucherClaims(ctx context.Context, voucherID uuid.UUID, limit int) ([]domain.CommunityVoucherClaim, error) {
	return s.store.ListVoucherClaims(ctx, voucherID, limit)
}

// ListFAQs lists FAQ entries, optionally filtered to active ones.
func (s *Service) ListFAQs(ctx context.Context, activeOnly bool) ([]domain.CommunityFAQ, error) {
	return s.store.ListFAQs(ctx, activeOnly)
}

// CreateFAQ creates a new FAQ entry.
func (s *Service) CreateFAQ(ctx context.Context, f domain.CommunityFAQ) (domain.CommunityFAQ, error) {
	f.Slug = strings.ToLower(strings.TrimSpace(f.Slug))
	return s.store.CreateFAQ(ctx, f)
}

// UpdateFAQ updates an existing FAQ entry.
func (s *Service) UpdateFAQ(ctx context.Context, f domain.CommunityFAQ) (domain.CommunityFAQ, error) {
	f.Slug = strings.ToLower(strings.TrimSpace(f.Slug))
	return s.store.UpdateFAQ(ctx, f)
}

// DeleteFAQ removes an FAQ entry by ID.
func (s *Service) DeleteFAQ(ctx context.Context, id uuid.UUID) error {
	return s.store.DeleteFAQ(ctx, id)
}

// ListActivity returns recent community interaction logs filtered by platform and kind.
func (s *Service) ListActivity(ctx context.Context, platform, kind string, limit int) ([]domain.CommunityInteractionLog, error) {
	return s.store.ListInteractionLogs(ctx, strings.TrimSpace(platform), strings.TrimSpace(kind), limit)
}

// SendTestDM sends a diagnostic direct message to userID via the configured global Discord bot.
func (s *Service) SendTestDM(ctx context.Context, userID, message string) error {
	token, _, embedColor, err := s.resolveBotConfig(ctx)
	if err != nil {
		return err
	}
	if token == "" {
		return errors.New("kein globaler Discord-Bot-Token konfiguriert")
	}
	text := strings.TrimSpace(message)
	if text == "" {
		text = "Testnachricht von ZenitCast Community."
	}
	footer := footerOrDefault(s.communityConfig().Discord.FooterText)
	payload := buildDMPayload("ZenitCast Test-DM", text, embedColor, footer, nil)
	_, err = s.newBotClient(token).SendDirectMessage(ctx, strings.TrimSpace(userID), payload)
	return err
}

// SendTestReactions adds up to 10 diagnostic reactions to an existing Discord message.
func (s *Service) SendTestReactions(ctx context.Context, channelID, messageID string, emojis []string) ([]string, error) {
	token, _, _, err := s.resolveBotConfig(ctx)
	if err != nil {
		return nil, err
	}
	if token == "" {
		return nil, errors.New("kein globaler Discord-Bot-Token konfiguriert")
	}
	cleaned := make([]string, 0, len(emojis))
	seen := make(map[string]bool, len(emojis))
	for _, raw := range emojis {
		e := strings.TrimSpace(raw)
		if e == "" || seen[e] {
			continue
		}
		seen[e] = true
		cleaned = append(cleaned, e)
		if len(cleaned) >= maxAutoReactionsTest {
			break
		}
	}
	if len(cleaned) == 0 {
		return nil, errors.New("keine Emojis angegeben")
	}
	client := s.newBotClient(token)
	applied := make([]string, 0, len(cleaned))
	for _, emoji := range cleaned {
		if rerr := client.AddReaction(ctx, strings.TrimSpace(channelID), strings.TrimSpace(messageID), emoji); rerr != nil {
			return applied, rerr
		}
		applied = append(applied, emoji)
	}
	return applied, nil
}

// DefaultDiscordPostOptions returns default per-post Discord community options
// derived from the current community settings document.
func (s *Service) DefaultDiscordPostOptions(_ context.Context) discord.PostOptions {
	cfg := s.communityConfig()
	if !cfg.Enabled || !cfg.Discord.Enabled {
		return discord.PostOptions{}
	}
	reactions := make([]string, len(cfg.Discord.AutoReactionsDefault))
	copy(reactions, cfg.Discord.AutoReactionsDefault)
	return discord.PostOptions{
		AutoThread:         cfg.Discord.AutoThreadDefault,
		AutoReactions:      reactions,
		VoucherSlug:        strings.TrimSpace(cfg.Discord.DefaultVoucherSlug),
		ShowHelpButton:     cfg.Discord.ShowHelpButtonDefault,
		ShowFeedbackButton: cfg.Discord.ShowFeedbackButtonDefault && cfg.Support.Enabled,
	}
}

func (s *Service) newBackendClient(bc settings.CommunityBackendConfig) *http.Client {
	timeout := time.Duration(bc.TimeoutSeconds) * time.Second
	if timeout <= 0 {
		timeout = defaultBackendTimeout
	}
	if s.backendHTTPClient != nil {
		return s.backendHTTPClient(timeout, bc.AllowPrivate)
	}
	return defaultBackendHTTPClient(timeout, bc.AllowPrivate)
}

// BackendStatus returns the current configuration and last sync status of the
// external Zenit-Hosting backend integration without revealing the API key.
func (s *Service) BackendStatus(ctx context.Context) (domain.CommunityBackendStatus, error) {
	cfg := s.communityConfig()
	bc := cfg.Backend
	hasKey := false
	if s.backendAPIKey != nil {
		if k, err := s.backendAPIKey(ctx); err == nil && strings.TrimSpace(k) != "" {
			hasKey = true
		}
	}
	s.syncMu.Lock()
	var lastAt *time.Time
	if s.lastSyncAt != nil {
		t := *s.lastSyncAt
		lastAt = &t
	}
	lastErr := s.lastSyncErr
	camps := s.lastCampaignsSynced
	utms := s.lastUTMSynced
	s.syncMu.Unlock()

	baseURL := strings.TrimSpace(bc.BaseURL)
	return domain.CommunityBackendStatus{
		Enabled:             bc.Enabled,
		Configured:          bc.Enabled && baseURL != "",
		BaseURL:             baseURL,
		HasAPIKey:           hasKey,
		AllowLocalVouchers:  bc.AllowLocalVouchers,
		SyncIntervalMinutes: bc.SyncIntervalMinutes,
		SyncUTMCampaigns:    bc.SyncUTMCampaigns,
		AllowPrivate:        bc.AllowPrivate,
		LastSyncAt:          lastAt,
		LastError:           lastErr,
		CampaignsSynced:     camps,
		UTMCampaignsSynced:  utms,
	}, nil
}

// TestBackendConnection verifies connectivity to GET <baseUrl>/campaigns.
func (s *Service) TestBackendConnection(ctx context.Context) (domain.CommunityBackendTestResult, error) {
	cfg := s.communityConfig()
	bc := cfg.Backend
	baseURL := strings.TrimSpace(bc.BaseURL)
	if baseURL == "" {
		return domain.CommunityBackendTestResult{
			OK:      false,
			Message: "Bitte trage zuerst eine Backend-Basis-URL ein.",
		}, nil
	}
	var apiKey string
	if s.backendAPIKey != nil {
		var err error
		apiKey, err = s.backendAPIKey(ctx)
		if err != nil {
			return domain.CommunityBackendTestResult{OK: false, Message: "Backend API-Key konnte nicht geladen werden."}, nil
		}
	}
	started := s.currentTime()
	list, err := FetchBackendCampaigns(ctx, s.newBackendClient(bc), baseURL, apiKey)
	latency := int(s.currentTime().Sub(started).Milliseconds())
	if latency < 0 {
		latency = 0
	}
	if err != nil {
		return domain.CommunityBackendTestResult{
			OK:        false,
			LatencyMs: latency,
			Message:   redactSecrets(err.Error(), apiKey),
		}, nil
	}
	return domain.CommunityBackendTestResult{
		OK:             true,
		CampaignsFound: len(list),
		LatencyMs:      latency,
		Message:        fmt.Sprintf("Verbindung erfolgreich (%d Kampagne(n) gefunden).", len(list)),
	}, nil
}

// SyncBackendCampaigns pulls campaign metadata/Eckdaten from the external
// Zenit-Hosting backend, stores them as read-only external vouchers, deactivates
// removed backend campaigns, and optionally mirrors UTM campaigns.
func (s *Service) SyncBackendCampaigns(ctx context.Context) (domain.CommunityBackendSyncResult, error) {
	now := s.currentTime()
	cfg := s.communityConfig()
	bc := cfg.Backend
	baseURL := strings.TrimSpace(bc.BaseURL)
	if !bc.Enabled || baseURL == "" {
		return domain.CommunityBackendSyncResult{
			OK:       false,
			SyncedAt: now,
			Message:  "Backend-Anbindung ist nicht aktiviert oder keine Basis-URL gesetzt.",
		}, errors.New("backend sync not configured")
	}
	if s.store == nil {
		return domain.CommunityBackendSyncResult{OK: false, SyncedAt: now}, errors.New("store not configured")
	}
	var apiKey string
	if s.backendAPIKey != nil {
		var err error
		apiKey, err = s.backendAPIKey(ctx)
		if err != nil {
			s.setSyncState(now, "API-Key konnte nicht entschlüsselt werden.", 0, 0)
			return domain.CommunityBackendSyncResult{OK: false, SyncedAt: now, Message: "API-Key konnte nicht entschlüsselt werden."}, err
		}
	}

	campaigns, err := FetchBackendCampaigns(ctx, s.newBackendClient(bc), baseURL, apiKey)
	if err != nil {
		msg := redactSecrets(err.Error(), apiKey)
		s.setSyncState(now, msg, 0, 0)
		return domain.CommunityBackendSyncResult{OK: false, SyncedAt: now, Message: msg}, errors.New(msg)
	}

	keepSlugs := make([]string, 0, len(campaigns))
	syncedCount := 0
	utmCount := 0
	upsertErrors := 0
	for _, ec := range campaigns {
		slug := strings.ToLower(strings.TrimSpace(ec.Slug))
		title := strings.TrimSpace(ec.Title)
		if slug == "" || title == "" {
			continue
		}
		if redeem := strings.TrimSpace(ec.RedeemURL); redeem != "" && !isValidHTTPURL(redeem) {
			ec.RedeemURL = ""
		}
		keyPoints := make([]string, 0, len(ec.KeyPoints))
		for _, kp := range ec.KeyPoints {
			if t := strings.TrimSpace(kp); t != "" {
				keyPoints = append(keyPoints, truncateRunes(t, 240))
			}
		}
		v := domain.CommunityVoucher{
			Slug:           slug,
			Title:          truncateRunes(title, 200),
			Description:    truncateRunes(strings.TrimSpace(ec.Description), 2000),
			CodeMode:       domain.VoucherModeExternal,
			DiscountLabel:  truncateRunes(strings.TrimSpace(ec.DiscountLabel), 120),
			RedeemURL:      strings.TrimSpace(ec.RedeemURL),
			StartsAt:       ec.StartsAt,
			EndsAt:         ec.EndsAt,
			Active:         ec.Active,
			ExternalSource: "backend",
			ProductFocus:   truncateRunes(strings.TrimSpace(ec.ProductFocus), 160),
			KeyPoints:      keyPoints,
			UTMCampaign:    strings.ToLower(strings.TrimSpace(ec.UTMCampaign)),
		}
		if _, uerr := s.store.UpsertExternalVoucher(ctx, v); uerr != nil {
			s.log.Warn("community: failed to upsert external campaign", "slug", slug, "err", uerr.Error())
			upsertErrors++
			continue
		}
		keepSlugs = append(keepSlugs, slug)
		syncedCount++

		if bc.SyncUTMCampaigns && s.upsertUTMCampaign != nil {
			utmSlug := v.UTMCampaign
			if utmSlug == "" {
				utmSlug = slug
			}
			utmCamp := &domain.Campaign{
				Slug:        utmSlug,
				Name:        v.Title,
				Description: v.Description,
				StartsAt:    v.StartsAt,
				EndsAt:      v.EndsAt,
				Active:      v.Active,
			}
			if cerr := s.upsertUTMCampaign(ctx, utmCamp); cerr != nil {
				s.log.Warn("community: failed to mirror UTM campaign", "slug", utmSlug, "err", cerr.Error())
			} else {
				utmCount++
			}
		}
	}

	// Skip deactivation when any upsert failed so a transient DB error
	// never disables live backend campaigns that are still active.
	if upsertErrors == 0 {
		if derr := s.store.DeactivateMissingExternalVouchers(ctx, keepSlugs); derr != nil {
			s.log.Warn("community: failed to deactivate missing external campaigns", "err", derr.Error())
		}
	} else {
		s.log.Warn("community: skipped deactivating missing external campaigns due to partial upsert failures", "errors", upsertErrors)
	}

	s.setSyncState(now, "", syncedCount, utmCount)
	return domain.CommunityBackendSyncResult{
		OK:                 true,
		SyncedAt:           now,
		CampaignsSynced:    syncedCount,
		UTMCampaignsSynced: utmCount,
		Message:            fmt.Sprintf("%d Kampagne(n) vom Backend synchronisiert.", syncedCount),
	}, nil
}

func (s *Service) setSyncState(at time.Time, errMsg string, campaigns, utms int) {
	s.syncMu.Lock()
	defer s.syncMu.Unlock()
	t := at
	s.lastSyncAt = &t
	s.lastSyncErr = errMsg
	if errMsg == "" {
		s.lastCampaignsSynced = campaigns
		s.lastUTMSynced = utms
	}
}

// RunBackendSync periodically syncs campaign metadata from the external backend
// until ctx is canceled.
func (s *Service) RunBackendSync(ctx context.Context) error {
	tick := func() {
		cfg := s.communityConfig()
		if !cfg.Backend.Enabled || strings.TrimSpace(cfg.Backend.BaseURL) == "" {
			return
		}
		if _, err := s.SyncBackendCampaigns(ctx); err != nil && ctx.Err() == nil {
			s.log.Warn("community: scheduled backend campaign sync failed", "err", err.Error())
		}
	}
	tick()
	for {
		interval := time.Duration(s.communityConfig().Backend.SyncIntervalMinutes) * time.Minute
		if interval <= 0 {
			interval = 15 * time.Minute
		}
		timer := time.NewTimer(interval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
			tick()
		}
	}
}

// --- helpers ---------------------------------------------------------------

func (s *Service) resolveActiveVoucherSlug(ctx context.Context, defaultSlug string, now time.Time) string {
	if s.store == nil {
		return ""
	}
	if slug := strings.ToLower(strings.TrimSpace(defaultSlug)); slug != "" {
		if v, err := s.store.GetVoucherBySlug(ctx, slug); err == nil && v.IsAvailableAt(now) {
			return v.Slug
		}
	}
	vouchers, err := s.store.ListVouchers(ctx, true)
	if err != nil {
		return ""
	}
	for _, v := range vouchers {
		if v.IsAvailableAt(now) {
			return v.Slug
		}
	}
	return ""
}

func isGeneralHelpTopic(topic string) bool {
	switch strings.ToLower(strings.TrimSpace(topic)) {
	case "", "general", "allgemein", "all", "alle", "hilfe", "help", "faq", "übersicht", "overview":
		return true
	default:
		return false
	}
}

func selectFAQs(faqs []domain.CommunityFAQ, topic string, limit int) (selected []domain.CommunityFAQ, matched bool) {
	if limit <= 0 || len(faqs) == 0 {
		return nil, false
	}
	q := strings.ToLower(strings.TrimSpace(topic))
	if q == "" {
		cp := make([]domain.CommunityFAQ, len(faqs))
		copy(cp, faqs)
		sort.SliceStable(cp, func(i, j int) bool {
			return cp[i].Priority > cp[j].Priority
		})
		if len(cp) > limit {
			cp = cp[:limit]
		}
		return cp, false
	}
	for _, faq := range faqs {
		if slug := strings.TrimSpace(faq.Slug); slug != "" && strings.EqualFold(slug, q) {
			return []domain.CommunityFAQ{faq}, true
		}
	}

	type scoredFAQ struct {
		faq   domain.CommunityFAQ
		score int
	}
	tokens := strings.Fields(q)
	var matches []scoredFAQ
	for _, faq := range faqs {
		score := scoreFAQ(faq, q, tokens)
		if score > 0 {
			matches = append(matches, scoredFAQ{faq: faq, score: score})
		}
	}
	if len(matches) == 0 {
		cp := make([]domain.CommunityFAQ, len(faqs))
		copy(cp, faqs)
		sort.SliceStable(cp, func(i, j int) bool {
			return cp[i].Priority > cp[j].Priority
		})
		if len(cp) > limit {
			cp = cp[:limit]
		}
		return cp, false
	}
	sort.SliceStable(matches, func(i, j int) bool {
		if matches[i].score != matches[j].score {
			return matches[i].score > matches[j].score
		}
		return matches[i].faq.Priority > matches[j].faq.Priority
	})
	if len(matches) > limit {
		matches = matches[:limit]
	}
	out := make([]domain.CommunityFAQ, len(matches))
	for i, m := range matches {
		out[i] = m.faq
	}
	return out, true
}

func scoreFAQ(faq domain.CommunityFAQ, fullQuery string, tokens []string) int {
	score := 0
	slug := strings.ToLower(faq.Slug)
	topic := strings.ToLower(faq.Topic)
	question := strings.ToLower(faq.Question)
	answer := strings.ToLower(faq.Answer)

	if slug == fullQuery || topic == fullQuery {
		score += 10
	} else {
		if strings.Contains(topic, fullQuery) {
			score += 6
		}
		if strings.Contains(slug, fullQuery) {
			score += 5
		}
	}
	if strings.Contains(question, fullQuery) {
		score += 5
	}
	if strings.Contains(answer, fullQuery) {
		score += 2
	}
	for _, kw := range faq.Keywords {
		lkw := strings.ToLower(strings.TrimSpace(kw))
		if lkw == "" {
			continue
		}
		if lkw == fullQuery {
			score += 10
			continue
		}
		if strings.Contains(fullQuery, lkw) || strings.Contains(lkw, fullQuery) {
			score += 6
		}
		for _, tok := range tokens {
			if len(tok) >= 2 && (lkw == tok || strings.Contains(lkw, tok)) {
				score += 3
			}
		}
	}
	for _, tok := range tokens {
		if len(tok) < 2 {
			continue
		}
		if strings.Contains(topic, tok) {
			score += 2
		}
		if strings.Contains(question, tok) {
			score += 2
		}
	}
	return score
}

func collectActiveContextLines(contexts []domain.SourceContext, now time.Time, limit int) []string {
	if limit <= 0 {
		return nil
	}
	var lines []string
	for _, sc := range contexts {
		for _, e := range sc.Entries {
			if !e.Active(now) {
				continue
			}
			title := strings.TrimSpace(e.Title)
			text := strings.TrimSpace(e.Text)
			var line string
			switch {
			case title != "" && text != "":
				line = fmt.Sprintf("• **%s**: %s", truncateRunes(title, 80), truncateRunes(text, 200))
			case title != "":
				line = "• **" + truncateRunes(title, 120) + "**"
			case text != "":
				line = "• " + truncateRunes(text, 220)
			default:
				continue
			}
			if u := strings.TrimSpace(e.URL); isValidHTTPURL(u) {
				line += fmt.Sprintf(" ([Link](%s))", u)
			}
			lines = append(lines, line)
			if len(lines) >= limit {
				return lines
			}
		}
	}
	return lines
}

func mapVoucherClaimError(err error) (msg, outcome string) {
	switch {
	case errors.Is(err, store.ErrVoucherInactive):
		return "Dieser Gutschein ist aktuell nicht aktiv oder außerhalb des Aktionszeitraums.", "inactive"
	case errors.Is(err, store.ErrVoucherExhausted):
		return "Dieser Gutschein ist leider bereits vollständig vergriffen.", "exhausted"
	case errors.Is(err, store.ErrVoucherUserLimit):
		return "Du hast das Einlöse-Limit für diesen Gutschein bereits erreicht.", "user_limit"
	case errors.Is(err, store.ErrVoucherCooldown):
		return "Bitte warte noch kurz, bevor du diesen Gutschein erneut anforderst.", "cooldown"
	case errors.Is(err, store.ErrNotFound):
		return "Dieser Gutschein wurde nicht gefunden.", "not_found"
	default:
		return "Der Gutschein konnte gerade nicht ausgegeben werden. Bitte versuche es später erneut.", "error"
	}
}

func renderTemplate(tmpl string, vars map[string]string) string {
	replacer := strings.NewReplacer(
		"{{user}}", vars["user"],
		"{{title}}", vars["title"],
		"{{discount}}", vars["discount"],
		"{{code}}", vars["code"],
		"{{url}}", vars["url"],
		"{{footer}}", vars["footer"],
	)
	return strings.TrimSpace(replacer.Replace(tmpl))
}

func buildDMPayload(title, description, colorHex, footer string, buttons []discordbot.CommunityButton) discord.MessagePayload {
	embed := discord.Embed{
		Title:       truncateRunes(strings.TrimSpace(title), 256),
		Description: truncateRunes(strings.TrimSpace(description), maxEmbedDescLen),
		Color:       parseHexColor(colorHex),
		Footer:      &discord.EmbedFooter{Text: truncateRunes(strings.TrimSpace(footer), 2048)},
	}
	payload := discord.MessagePayload{
		Embeds:          []discord.Embed{embed},
		AllowedMentions: &discord.AllowedMentions{Parse: []string{}},
	}
	if len(buttons) > 0 {
		comps := make([]discord.ButtonComponent, 0, min(len(buttons), 5))
		for _, btn := range buttons {
			if len(comps) >= 5 {
				break
			}
			label := truncateRunes(strings.TrimSpace(btn.Label), 80)
			if label == "" {
				continue
			}
			if u := strings.TrimSpace(btn.URL); isValidHTTPURL(u) {
				comps = append(comps, discord.ButtonComponent{
					Type:  2,
					Style: 5,
					Label: label,
					URL:   u,
				})
				continue
			}
			if cid := strings.TrimSpace(btn.CustomID); cid != "" {
				style := btn.Style
				if style < 1 || style > 4 {
					style = 1
				}
				comps = append(comps, discord.ButtonComponent{
					Type:     2,
					Style:    style,
					Label:    label,
					CustomID: cid,
				})
			}
		}
		if len(comps) > 0 {
			payload.Components = []discord.ActionRowComponent{
				{Type: 1, Components: comps},
			}
		}
	}
	return payload
}

func generateTicketID(prefix string, now time.Time) string {
	p := strings.ToUpper(strings.TrimSpace(prefix))
	if p == "" {
		p = settings.DefaultCommunityTicketPrefix
	}
	var buf [2]byte
	_, _ = rand.Read(buf[:])
	return fmt.Sprintf("%s-%s-%s", p, now.UTC().Format("060102"), strings.ToUpper(hex.EncodeToString(buf[:])))
}

func ephemeralText(text string) discordbot.CommunityReply {
	return discordbot.CommunityReply{
		Content:   text,
		Ephemeral: true,
	}
}

func displayActorName(actor discordbot.CommunityActor) string {
	if s := strings.TrimSpace(actor.DisplayName); s != "" {
		return s
	}
	if s := strings.TrimSpace(actor.Username); s != "" {
		return s
	}
	return "Community-Mitglied"
}

func footerOrDefault(footer string) string {
	if s := strings.TrimSpace(footer); s != "" {
		return s
	}
	return settings.DefaultCommunityFooterText
}

func dmFailureReason(err error) string {
	if discord.IsDMBlockedError(err) {
		return "dm_blocked"
	}
	return "dm_failed"
}

func redactSecrets(msg, token string, extra ...string) string {
	if token != "" {
		msg = strings.ReplaceAll(msg, "Bot "+token, "[REDACTED]")
		msg = strings.ReplaceAll(msg, token, "[REDACTED]")
	}
	for _, s := range extra {
		if s != "" {
			msg = strings.ReplaceAll(msg, s, "[REDACTED]")
		}
	}
	return msg
}

func parseHexColor(hexStr string) int {
	h := strings.TrimPrefix(strings.TrimSpace(hexStr), "#")
	if len(h) != 6 {
		return 0x5865F2
	}
	var val int
	if _, err := fmt.Sscanf(h, "%x", &val); err != nil || val <= 0 || val > 0xFFFFFF {
		return 0x5865F2
	}
	return val
}

func isValidHTTPURL(raw string) bool {
	s := strings.TrimSpace(raw)
	if s == "" {
		return false
	}
	u, err := url.Parse(s)
	if err != nil || u.Host == "" {
		return false
	}
	return u.Scheme == "http" || u.Scheme == "https"
}

func truncateRunes(s string, maxLen int) string {
	if maxLen <= 0 || utf8.RuneCountInString(s) <= maxLen {
		if maxLen <= 0 {
			return ""
		}
		return s
	}
	r := []rune(s)
	if maxLen == 1 {
		return string(r[:1])
	}
	return strings.TrimRight(string(r[:maxLen-1]), " \t\n\r") + "…"
}

func appendLineWithLimit(base, line string, maxLen int) string {
	if base == "" {
		return truncateRunes(line, maxLen)
	}
	if utf8.RuneCountInString(base)+1+utf8.RuneCountInString(line) <= maxLen {
		return base + "\n" + line
	}
	budget := maxLen - utf8.RuneCountInString(line) - 1
	if budget <= 0 {
		return truncateRunes(line, maxLen)
	}
	return truncateRunes(base, budget) + "\n" + line
}
