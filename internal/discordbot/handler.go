package discordbot

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
)

const (
	interactionTypePing             = 1
	interactionTypeAppCommand       = 2
	interactionTypeMessageComponent = 3

	responseTypePong               = 1
	responseTypeChannelMessage     = 4
	responseTypeUpdateMessage      = 7
	responseFlagEphemeral      int = 64

	customIDApprovePrefix = "zc_review:approve:"
	customIDRejectPrefix  = "zc_review:reject:"

	maxIdeaTitleRunes = 200
	upcomingLimit     = 5
	queueLimit        = 5
	queuePreviewRunes = 160
)

// RuntimeConfig holds the decrypted Discord bot configuration needed to handle
// interactions and send optional review notifications.
type RuntimeConfig struct {
	ApplicationID         string
	PublicKey             string
	BotToken              string
	ReviewGuildID         string
	ReviewChannelID       string
	AllowedRoleIDs        []string
	AllowedUserIDs        []string
	DefaultEmbedColor     string
	AllowEveryoneMentions bool
}

// StatusSummary contains queue and autopilot metrics shown by /zenitcast status.
type StatusSummary struct {
	PendingIdeas     int
	InReviewDrafts   int
	ScheduledPosts   int
	AutopilotEnabled bool
	AutopilotLabel   string
}

// UpcomingPost represents a scheduled post returned by /zenitcast next.
type UpcomingPost struct {
	ID          string
	Platform    string
	Title       string
	Excerpt     string
	ScheduledAt time.Time
}

// PendingReviewItem represents an IN_REVIEW draft returned by /zenitcast queue.
type PendingReviewItem struct {
	DraftID   uuid.UUID
	Platform  string
	Preview   string
	CreatedAt time.Time
}

// ConfigProvider loads the current Discord bot runtime configuration.
type ConfigProvider interface {
	DiscordBotSettings(ctx context.Context) (RuntimeConfig, error)
}

// StatusProvider returns queue, review, scheduling, and autopilot status.
type StatusProvider interface {
	QueueStatus(ctx context.Context) (StatusSummary, error)
}

// UpcomingProvider returns the next scheduled publications.
type UpcomingProvider interface {
	UpcomingPosts(ctx context.Context, limit int) ([]UpcomingPost, error)
}

// ReviewQueueLister returns drafts waiting for review.
type ReviewQueueLister interface {
	ListPendingReview(ctx context.Context, limit int) ([]PendingReviewItem, error)
}

// IdeaCreator creates a new content idea triggered from Discord.
type IdeaCreator interface {
	CreateIdeaFromDiscord(ctx context.Context, title, actor string) (id string, err error)
}

// DraftReviewer approves or rejects drafts from Discord review card buttons.
type DraftReviewer interface {
	ApproveDraftFromDiscord(ctx context.Context, draftID uuid.UUID, actor string) error
	RejectDraftFromDiscord(ctx context.Context, draftID uuid.UUID, reason, actor string) error
}

// AuditRecorder persists audit events for Discord-originated mutations.
type AuditRecorder interface {
	LogDiscordAction(ctx context.Context, actor, action, targetType, targetID string, details map[string]any)
}

// ServiceOptions configures a Service instance.
type ServiceOptions struct {
	Config      ConfigProvider
	Status      StatusProvider
	Upcoming    UpcomingProvider
	QueueLister ReviewQueueLister
	Ideas       IdeaCreator
	Reviewer    DraftReviewer
	Audit       AuditRecorder
	Poster      ReviewCardPoster
	Community   CommunityProvider
	PublicURL   string
	Logger      *slog.Logger
	Now         func() time.Time
}

// Service handles Discord HTTP Interactions and optional review card notifications.
type Service struct {
	config      ConfigProvider
	status      StatusProvider
	upcoming    UpcomingProvider
	queueLister ReviewQueueLister
	ideas       IdeaCreator
	reviewer    DraftReviewer
	audit       AuditRecorder
	poster      ReviewCardPoster
	community   CommunityProvider
	publicURL   string
	logger      *slog.Logger
	now         func() time.Time
}

// NewService constructs a Service with sensible defaults for Logger and Now.
func NewService(opts ServiceOptions) *Service {
	logger := opts.Logger
	if logger == nil {
		logger = slog.Default()
	}
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	publicURL := strings.TrimRight(strings.TrimSpace(opts.PublicURL), "/")
	if !isValidHTTPURL(publicURL) {
		publicURL = ""
	}
	return &Service{
		config:      opts.Config,
		status:      opts.Status,
		upcoming:    opts.Upcoming,
		queueLister: opts.QueueLister,
		ideas:       opts.Ideas,
		reviewer:    opts.Reviewer,
		audit:       opts.Audit,
		poster:      opts.Poster,
		community:   opts.Community,
		publicURL:   publicURL,
		logger:      logger,
		now:         now,
	}
}

type interactionUser struct {
	ID         string `json:"id"`
	Username   string `json:"username"`
	GlobalName string `json:"global_name"`
}

type interactionMember struct {
	User  *interactionUser `json:"user"`
	Roles []string         `json:"roles"`
	Nick  string           `json:"nick"`
}

type interactionOption struct {
	Name    string              `json:"name"`
	Type    int                 `json:"type"`
	Value   json.RawMessage     `json:"value"`
	Options []interactionOption `json:"options"`
}

type interactionModalComponent struct {
	Type     int    `json:"type"`
	CustomID string `json:"custom_id"`
	Value    string `json:"value"`
}

type interactionModalComponentRow struct {
	Type       int                         `json:"type"`
	Components []interactionModalComponent `json:"components"`
}

type interactionData struct {
	ID            json.RawMessage                `json:"id"`
	Name          string                         `json:"name"`
	CustomID      string                         `json:"custom_id"`
	ComponentType int                            `json:"component_type"`
	Values        []string                       `json:"values"`
	Options       []interactionOption            `json:"options"`
	Components    []interactionModalComponentRow `json:"components"`
}

type interactionMessage struct {
	ID         string           `json:"id"`
	Embeds     []map[string]any `json:"embeds"`
	Components []map[string]any `json:"components"`
}

type discordInteraction struct {
	ID        string              `json:"id"`
	Type      int                 `json:"type"`
	GuildID   string              `json:"guild_id"`
	ChannelID string              `json:"channel_id"`
	Member    *interactionMember  `json:"member"`
	User      *interactionUser    `json:"user"`
	Data      *interactionData    `json:"data"`
	Message   *interactionMessage `json:"message"`
}

func (s *Service) log() *slog.Logger {
	if s == nil || s.logger == nil {
		return slog.Default()
	}
	return s.logger
}

func (s *Service) currentTime() time.Time {
	if s == nil || s.now == nil {
		return time.Now()
	}
	return s.now()
}

// HandleInteraction implements the Discord HTTP Interactions endpoint.
func (s *Service) HandleInteraction(w http.ResponseWriter, r *http.Request) {
	if s == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "discord bot not configured"})
		return
	}
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		return
	}

	var body []byte
	if r.Body != nil {
		var err error
		body, err = io.ReadAll(io.LimitReader(r.Body, MaxInteractionBodyBytes+1))
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "failed to read request body"})
			return
		}
		if int64(len(body)) > MaxInteractionBodyBytes {
			writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "request body too large"})
			return
		}
	}

	if s.config == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "discord bot not configured"})
		return
	}
	cfg, err := s.config.DiscordBotSettings(r.Context())
	if err != nil {
		s.log().Warn("discord bot: failed to load runtime config")
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "discord bot unavailable"})
		return
	}
	if strings.TrimSpace(cfg.PublicKey) == "" {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "discord bot not configured"})
		return
	}
	pubKey, err := ParsePublicKey(cfg.PublicKey)
	if err != nil {
		s.log().Warn("discord bot: invalid public key in runtime config")
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "discord bot not configured"})
		return
	}

	sigValues := r.Header.Values("X-Signature-Ed25519")
	tsValues := r.Header.Values("X-Signature-Timestamp")
	if len(sigValues) != 1 || len(tsValues) != 1 {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid request signature"})
		return
	}
	if err := VerifySignature(pubKey, sigValues[0], tsValues[0], body, s.currentTime()); err != nil {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid request signature"})
		return
	}

	var ix discordInteraction
	if err := json.Unmarshal(body, &ix); err != nil {
		var ute *json.UnmarshalTypeError
		if errors.As(err, &ute) {
			s.log().Warn("discord bot: invalid interaction payload", "field", ute.Field, "got", ute.Value, "want", ute.Type.String())
		} else {
			s.log().Warn("discord bot: invalid interaction payload")
		}
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid interaction payload"})
		return
	}

	switch ix.Type {
	case interactionTypePing:
		writeJSON(w, http.StatusOK, map[string]int{"type": responseTypePong})
	case interactionTypeAppCommand:
		s.handleApplicationCommand(w, r.Context(), cfg, ix)
	case interactionTypeMessageComponent:
		s.handleMessageComponent(w, r.Context(), cfg, ix)
	case interactionTypeModalSubmit:
		s.handleModalSubmit(w, r.Context(), cfg, ix)
	default:
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "unsupported interaction type"})
	}
}

func (s *Service) handleApplicationCommand(w http.ResponseWriter, ctx context.Context, cfg RuntimeConfig, ix discordInteraction) {
	if ix.Data == nil || ix.Data.Name != RootCommandName {
		writeEphemeralMessage(w, "Unbekannter Befehl.")
		return
	}

	var sub *interactionOption
	for i := range ix.Data.Options {
		if ix.Data.Options[i].Type == CommandOptionTypeSubCommand {
			if sub != nil {
				writeEphemeralMessage(w, "Ungültige Befehlsoptionen.")
				return
			}
			sub = &ix.Data.Options[i]
		}
	}
	if sub == nil {
		writeEphemeralMessage(w, "Bitte gib einen Unterbefehl an: `status`, `queue`, `next`, `idea`, `help`, `hilfe`, `gutschein`, `tarife` oder `support`.")
		return
	}

	embedColor := parseEmbedColor(cfg.DefaultEmbedColor)

	switch sub.Name {
	case "status":
		if _, _, ok, msg := authorizeInteraction(cfg, ix, false); !ok {
			writeEphemeralMessage(w, msg)
			return
		}
		if s.status == nil {
			writeEphemeralMessage(w, "Statusabfrage ist derzeit nicht verfügbar.")
			return
		}
		summary, err := s.status.QueueStatus(ctx)
		if err != nil {
			s.log().Warn("discord bot: failed to fetch queue status", "error", redactConfigSecrets(err.Error(), cfg))
			writeEphemeralMessage(w, "Status konnte nicht geladen werden.")
			return
		}
		embed := formatStatusEmbed(summary, embedColor, s.currentTime())
		if s.queueLister != nil {
			items, qErr := s.queueLister.ListPendingReview(ctx, queueLimit+1)
			if qErr != nil {
				s.log().Warn("discord bot: failed to fetch pending review count", "error", redactConfigSecrets(qErr.Error(), cfg))
			} else {
				appendPendingReviewField(embed, len(items), len(items) > queueLimit)
			}
		}
		writeEphemeralEmbed(w, embed)

	case "queue":
		if _, _, ok, msg := authorizeInteraction(cfg, ix, false); !ok {
			writeEphemeralMessage(w, msg)
			return
		}
		if s.queueLister == nil {
			writeEphemeralMessage(w, "Die Review-Warteschlange ist derzeit nicht verfügbar.")
			return
		}
		items, err := s.queueLister.ListPendingReview(ctx, queueLimit)
		if err != nil {
			s.log().Warn("discord bot: failed to list pending review queue", "error", redactConfigSecrets(err.Error(), cfg))
			writeEphemeralMessage(w, "Die Review-Warteschlange konnte nicht geladen werden.")
			return
		}
		writeEphemeralEmbed(w, formatQueueEmbed(items, s.publicURL, cfg, embedColor, s.currentTime()))

	case "help":
		if _, _, ok, msg := authorizeInteraction(cfg, ix, false); !ok {
			writeEphemeralMessage(w, msg)
			return
		}
		writeEphemeralEmbed(w, formatHelpEmbed(embedColor, s.currentTime()))

	case "next":
		if _, _, ok, msg := authorizeInteraction(cfg, ix, false); !ok {
			writeEphemeralMessage(w, msg)
			return
		}
		if s.upcoming == nil {
			writeEphemeralMessage(w, "Planungsübersicht ist derzeit nicht verfügbar.")
			return
		}
		posts, err := s.upcoming.UpcomingPosts(ctx, upcomingLimit)
		if err != nil {
			s.log().Warn("discord bot: failed to fetch upcoming posts", "error", redactConfigSecrets(err.Error(), cfg))
			writeEphemeralMessage(w, "Geplante Veröffentlichungen konnten nicht geladen werden.")
			return
		}
		now := s.currentTime()
		if len(posts) == 0 {
			writeEphemeralEmbed(w, map[string]any{
				"title":       "Nächste Veröffentlichungen",
				"description": "Aktuell sind keine Veröffentlichungen geplant.\nNutze `/zenitcast idea`, um eine neue Idee anzulegen, oder plane einen freigegebenen Entwurf im Studio.",
				"color":       embedColor,
				"timestamp":   now.UTC().Format(time.RFC3339),
				"footer":      map[string]string{"text": "ZenitCast"},
			})
			return
		}
		if len(posts) > upcomingLimit {
			posts = posts[:upcomingLimit]
		}
		var b strings.Builder
		for i, p := range posts {
			if i > 0 {
				b.WriteString("\n\n")
			}
			title := sanitizePreviewText(p.Title, 120, cfg)
			if title == "" {
				title = sanitizePreviewText(p.Excerpt, 80, cfg)
			}
			if title == "" {
				title = "Unbenannter Beitrag"
			}
			platform := sanitizePreviewText(p.Platform, 64, cfg)
			if platform == "" {
				platform = "Allgemein"
			}
			when := "Zeitpunkt offen"
			if !p.ScheduledAt.IsZero() {
				when = fmt.Sprintf("<t:%d:f> (%s)", p.ScheduledAt.Unix(), formatRelativeTimeDE(now, p.ScheduledAt))
			}
			fmt.Fprintf(&b, "**%d. [%s] %s**\n%s", i+1, platform, title, when)
		}
		writeEphemeralEmbed(w, map[string]any{
			"title":       "Nächste Veröffentlichungen",
			"description": truncateRunes(b.String(), 4096),
			"color":       embedColor,
			"timestamp":   now.UTC().Format(time.RFC3339),
			"footer":      map[string]string{"text": "ZenitCast"},
		})

	case "idea":
		userID, displayName, ok, msg := authorizeInteraction(cfg, ix, true)
		if !ok {
			writeEphemeralMessage(w, msg)
			return
		}
		rawThema, err := extractStringOption(sub.Options, "thema")
		thema := collapseWhitespace(rawThema)
		if err != nil || thema == "" {
			writeEphemeralMessage(w, fmt.Sprintf("Bitte gib ein nicht-leeres Thema für die Idee an (max. %d Zeichen).", maxIdeaTitleRunes))
			return
		}
		if runeLen := utf8.RuneCountInString(thema); runeLen > maxIdeaTitleRunes {
			writeEphemeralMessage(w, fmt.Sprintf("Das Thema ist zu lang (%d von maximal %d Zeichen). Bitte kürze es entsprechend.", runeLen, maxIdeaTitleRunes))
			return
		}
		if s.ideas == nil {
			writeEphemeralMessage(w, "Ideenerstellung ist derzeit nicht verfügbar.")
			return
		}
		actor := formatActorID(userID)
		id, err := s.ideas.CreateIdeaFromDiscord(ctx, thema, actor)
		if err != nil {
			s.log().Warn("discord bot: failed to create idea", "error", redactConfigSecrets(err.Error(), cfg))
			writeEphemeralMessage(w, "Die Idee konnte nicht erstellt werden.")
			return
		}
		s.recordAudit(ctx, actor, "discord.idea.create", "idea", id, map[string]any{
			"title":      thema,
			"user":       displayName,
			"guild_id":   ix.GuildID,
			"channel_id": ix.ChannelID,
		})
		fields := []map[string]any{
			{"name": "Thema", "value": thema, "inline": false},
		}
		if trimmedID := truncateRunes(strings.TrimSpace(id), 1024); trimmedID != "" {
			fields = append(fields, map[string]any{"name": "ID", "value": trimmedID, "inline": true})
		}
		writeEphemeralEmbed(w, map[string]any{
			"title":  "Idee erstellt",
			"color":  0x57F287,
			"fields": fields,
			"footer": map[string]string{"text": "Erstellt von @" + displayName},
		})

	case "hilfe":
		if s.community == nil {
			writeEphemeralMessage(w, "Community-Hilfe ist derzeit nicht verfügbar.")
			return
		}
		actor, ok, msg := s.authorizeCommunityInteraction(ctx, cfg, ix)
		if !ok {
			writeEphemeralMessage(w, msg)
			return
		}
		topic := extractOptionalStringOption(sub.Options, "thema")
		reply, err := s.community.HandleHelp(ctx, actor, topic)
		if err != nil {
			s.log().Warn("discord bot: community help handler failed")
			writeEphemeralMessage(w, "Die Hilfe konnte derzeit nicht geladen werden.")
			return
		}
		writeJSON(w, http.StatusOK, communityReplyToResponse(reply))

	case "gutschein":
		if s.community == nil {
			writeEphemeralMessage(w, "Gutschein-Anfragen sind derzeit nicht verfügbar.")
			return
		}
		actor, ok, msg := s.authorizeCommunityInteraction(ctx, cfg, ix)
		if !ok {
			writeEphemeralMessage(w, msg)
			return
		}
		slug := extractOptionalStringOption(sub.Options, "aktion")
		reply, err := s.community.HandleVoucher(ctx, actor, slug)
		if err != nil {
			s.log().Warn("discord bot: community voucher handler failed")
			writeEphemeralMessage(w, "Die Gutschein-Anfrage konnte derzeit nicht verarbeitet werden.")
			return
		}
		writeJSON(w, http.StatusOK, communityReplyToResponse(reply))

	case "tarife":
		if s.community == nil {
			writeEphemeralMessage(w, "Tarif-Übersicht ist derzeit nicht verfügbar.")
			return
		}
		actor, ok, msg := s.authorizeCommunityInteraction(ctx, cfg, ix)
		if !ok {
			writeEphemeralMessage(w, msg)
			return
		}
		reply, err := s.community.HandleTariffs(ctx, actor)
		if err != nil {
			s.log().Warn("discord bot: community tariffs handler failed")
			writeEphemeralMessage(w, "Die Tarife konnten derzeit nicht geladen werden.")
			return
		}
		writeJSON(w, http.StatusOK, communityReplyToResponse(reply))

	case "support":
		if s.community == nil {
			writeEphemeralMessage(w, "Support-Formular ist derzeit nicht verfügbar.")
			return
		}
		if !s.isSupportEnabled(ctx) {
			writeEphemeralMessage(w, "Support & Tickets laufen direkt über unser Kundenportal. ZenitCast kümmert sich ausschließlich um News, Aktionen und Gutscheine.")
			return
		}
		if _, ok, msg := s.authorizeCommunityInteraction(ctx, cfg, ix); !ok {
			writeEphemeralMessage(w, msg)
			return
		}
		writeJSON(w, http.StatusOK, communityReplyToResponse(CommunityReply{
			OpenModal: DefaultSupportModal("command"),
		}))

	default:
		writeEphemeralMessage(w, "Unbekannter Unterbefehl.")
	}
}

func (s *Service) handleMessageComponent(w http.ResponseWriter, ctx context.Context, cfg RuntimeConfig, ix discordInteraction) {
	if ix.Data == nil {
		writeEphemeralMessage(w, "Ungültige Komponenten-Interaktion.")
		return
	}

	customID := strings.TrimSpace(ix.Data.CustomID)
	if strings.HasPrefix(customID, customIDCommunityPrefix) {
		if ix.Data.ComponentType != 0 && ix.Data.ComponentType != 2 && ix.Data.ComponentType != 3 {
			writeEphemeralMessage(w, "Ungültige Komponenten-Interaktion.")
			return
		}
		s.handleCommunityComponent(w, ctx, cfg, ix, customID)
		return
	}
	if ix.Data.ComponentType != 0 && ix.Data.ComponentType != 2 {
		writeEphemeralMessage(w, "Ungültige Komponenten-Interaktion.")
		return
	}
	var (
		action string
		rawID  string
	)
	switch {
	case strings.HasPrefix(customID, customIDApprovePrefix):
		action = "approve"
		rawID = strings.TrimPrefix(customID, customIDApprovePrefix)
	case strings.HasPrefix(customID, customIDRejectPrefix):
		action = "reject"
		rawID = strings.TrimPrefix(customID, customIDRejectPrefix)
	default:
		writeEphemeralMessage(w, "Unbekannte Aktion.")
		return
	}

	draftID, err := uuid.Parse(rawID)
	if err != nil || draftID == uuid.Nil {
		writeEphemeralMessage(w, "Ungültige Entwurfs-ID.")
		return
	}

	userID, displayName, ok, msg := authorizeInteraction(cfg, ix, true)
	if !ok {
		writeEphemeralMessage(w, msg)
		return
	}
	if s.reviewer == nil {
		writeEphemeralMessage(w, "Freigabe-Funktion ist derzeit nicht verfügbar.")
		return
	}

	actor := formatActorID(userID)
	var (
		auditAction string
		badge       string
		badgeColor  int
	)
	if action == "approve" {
		if err := s.reviewer.ApproveDraftFromDiscord(ctx, draftID, actor); err != nil {
			s.log().Warn("discord bot: failed to approve draft", "draft_id", draftID.String(), "error", redactConfigSecrets(err.Error(), cfg))
			writeEphemeralMessage(w, "Der Entwurf konnte nicht freigegeben werden.")
			return
		}
		auditAction = "discord.draft.approve"
		badge = "Freigegeben von @" + displayName
		badgeColor = 0x57F287
	} else {
		reason := "Abgelehnt über Discord von @" + displayName
		if err := s.reviewer.RejectDraftFromDiscord(ctx, draftID, reason, actor); err != nil {
			s.log().Warn("discord bot: failed to reject draft", "draft_id", draftID.String(), "error", redactConfigSecrets(err.Error(), cfg))
			writeEphemeralMessage(w, "Der Entwurf konnte nicht abgelehnt werden.")
			return
		}
		auditAction = "discord.draft.reject"
		badge = "Abgelehnt von @" + displayName
		badgeColor = 0xED4245
	}

	s.recordAudit(ctx, actor, auditAction, "draft", draftID.String(), map[string]any{
		"user":       displayName,
		"guild_id":   ix.GuildID,
		"channel_id": ix.ChannelID,
	})

	embeds := updatedEmbeds(ix.Message, badge, badgeColor)
	components := disabledReviewComponents(ix.Message, draftID)

	writeJSON(w, http.StatusOK, map[string]any{
		"type": responseTypeUpdateMessage,
		"data": map[string]any{
			"embeds":           embeds,
			"components":       components,
			"allowed_mentions": map[string]any{"parse": []string{}},
		},
	})
}

func (s *Service) handleCommunityComponent(w http.ResponseWriter, ctx context.Context, cfg RuntimeConfig, ix discordInteraction, customID string) {
	if strings.HasPrefix(customID, customIDCommunityTicketClaim) || strings.HasPrefix(customID, customIDCommunityTicketResolve) {
		s.handleCommunityTicketAction(w, ctx, cfg, ix, customID)
		return
	}
	if s.community == nil {
		writeEphemeralMessage(w, "Community-Funktionen sind derzeit nicht verfügbar.")
		return
	}
	actor, ok, msg := s.authorizeCommunityInteraction(ctx, cfg, ix)
	if !ok {
		writeEphemeralMessage(w, msg)
		return
	}

	var (
		reply CommunityReply
		err   error
	)
	switch {
	case strings.HasPrefix(customID, customIDCommunityVoucher):
		slug := strings.TrimSpace(strings.TrimPrefix(customID, customIDCommunityVoucher))
		reply, err = s.community.HandleVoucher(ctx, actor, slug)
		if err != nil {
			s.log().Warn("discord bot: community voucher component failed")
			writeEphemeralMessage(w, "Die Gutschein-Anfrage konnte derzeit nicht verarbeitet werden.")
			return
		}
	case strings.HasPrefix(customID, customIDCommunityHelp):
		topic := strings.TrimSpace(strings.TrimPrefix(customID, customIDCommunityHelp))
		reply, err = s.community.HandleHelp(ctx, actor, topic)
		if err != nil {
			s.log().Warn("discord bot: community help component failed")
			writeEphemeralMessage(w, "Die Hilfe konnte derzeit nicht geladen werden.")
			return
		}
	case strings.HasPrefix(customID, customIDCommunityTariffs):
		reply, err = s.community.HandleTariffs(ctx, actor)
		if err != nil {
			s.log().Warn("discord bot: community tariffs component failed")
			writeEphemeralMessage(w, "Die Tarife konnten derzeit nicht geladen werden.")
			return
		}
	case strings.HasPrefix(customID, customIDCommunityFAQSelect):
		selected := ""
		if ix.Data != nil && len(ix.Data.Values) > 0 {
			selected = strings.TrimSpace(ix.Data.Values[0])
		}
		if selected == "" {
			writeEphemeralMessage(w, "Bitte wähle ein FAQ-Thema aus.")
			return
		}
		reply, err = s.community.HandleHelp(ctx, actor, selected)
		if err != nil {
			s.log().Warn("discord bot: community faq select component failed")
			writeEphemeralMessage(w, "Die ausgewählte FAQ konnte derzeit nicht geladen werden.")
			return
		}
		reply.UpdateMessage = true
	case strings.HasPrefix(customID, customIDCommunityDMFAQ):
		slug := strings.TrimSpace(strings.TrimPrefix(customID, customIDCommunityDMFAQ))
		reply, err = s.community.HandleFAQDM(ctx, actor, slug)
		if err != nil {
			s.log().Warn("discord bot: community faq dm component failed")
			writeEphemeralMessage(w, "Die FAQ konnte derzeit nicht per DM gesendet werden.")
			return
		}
	case strings.HasPrefix(customID, customIDCommunityFeedback):
		if !s.isSupportEnabled(ctx) {
			writeEphemeralMessage(w, "Support & Tickets laufen direkt über unser Kundenportal. ZenitCast kümmert sich ausschließlich um News, Aktionen und Gutscheine.")
			return
		}
		ref := strings.TrimSpace(strings.TrimPrefix(customID, customIDCommunityFeedback))
		reply = CommunityReply{
			OpenModal: DefaultSupportModal(ref),
		}
	default:
		writeEphemeralMessage(w, "Unbekannte Community-Aktion.")
		return
	}

	writeJSON(w, http.StatusOK, communityReplyToResponse(reply))
}

func (s *Service) handleCommunityTicketAction(w http.ResponseWriter, ctx context.Context, cfg RuntimeConfig, ix discordInteraction, customID string) {
	var (
		action   string
		ticketID string
	)
	switch {
	case strings.HasPrefix(customID, customIDCommunityTicketClaim):
		action = "claim"
		ticketID = strings.TrimSpace(strings.TrimPrefix(customID, customIDCommunityTicketClaim))
	case strings.HasPrefix(customID, customIDCommunityTicketResolve):
		action = "resolve"
		ticketID = strings.TrimSpace(strings.TrimPrefix(customID, customIDCommunityTicketResolve))
	default:
		writeEphemeralMessage(w, "Unbekannte Ticket-Aktion.")
		return
	}
	if ticketID == "" {
		writeEphemeralMessage(w, "Ungültige Ticket-ID.")
		return
	}

	userID, displayName, ok, msg := authorizeInteraction(cfg, ix, true)
	if !ok {
		writeEphemeralMessage(w, msg)
		return
	}

	var (
		badge       string
		badgeColor  int
		auditAction string
	)
	if action == "claim" {
		badge = "In Bearbeitung · @" + displayName
		badgeColor = 0x5865F2
		auditAction = "discord.ticket.claim"
	} else {
		badge = "Gelöst von @" + displayName
		badgeColor = 0x57F287
		auditAction = "discord.ticket.resolve"
	}

	s.recordAudit(ctx, formatActorID(userID), auditAction, "ticket", ticketID, map[string]any{
		"user":       displayName,
		"guild_id":   ix.GuildID,
		"channel_id": ix.ChannelID,
	})
	if rec, ok := s.community.(CommunityTicketRecorder); ok {
		rec.RecordTicketAction(ctx, extractCommunityActor(ix, false), ticketID, action)
	}

	embeds := updatedEmbeds(ix.Message, badge, badgeColor)
	components := updatedTicketComponents(ix.Message, action)
	writeJSON(w, http.StatusOK, map[string]any{
		"type": responseTypeUpdateMessage,
		"data": map[string]any{
			"embeds":           embeds,
			"components":       components,
			"allowed_mentions": map[string]any{"parse": []string{}},
		},
	})
}

func (s *Service) handleModalSubmit(w http.ResponseWriter, ctx context.Context, cfg RuntimeConfig, ix discordInteraction) {
	if ix.Data == nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid modal payload"})
		return
	}
	customID := strings.TrimSpace(ix.Data.CustomID)
	if !strings.HasPrefix(customID, customIDCommunitySupportModal) {
		writeEphemeralMessage(w, "Unbekanntes Formular.")
		return
	}
	if s.community == nil {
		writeEphemeralMessage(w, "Support-Formular ist derzeit nicht verfügbar.")
		return
	}
	actor, ok, msg := s.authorizeCommunityInteraction(ctx, cfg, ix)
	if !ok {
		writeEphemeralMessage(w, msg)
		return
	}

	ref := strings.TrimSpace(strings.TrimPrefix(customID, customIDCommunitySupportModal))
	values := extractModalInputValues(ix.Data.Components)
	subject := strings.TrimSpace(values["subject"])
	details := strings.TrimSpace(values["details"])
	if subject == "" || details == "" {
		writeEphemeralMessage(w, "Bitte fülle Betreff und Beschreibung aus.")
		return
	}

	reply, err := s.community.HandleSupportSubmit(ctx, actor, ref, subject, details)
	if err != nil {
		s.log().Warn("discord bot: community support modal submit failed")
		writeEphemeralMessage(w, "Dein Support-Anliegen konnte derzeit nicht verarbeitet werden.")
		return
	}
	writeJSON(w, http.StatusOK, communityReplyToResponse(reply))
}

func (s *Service) isSupportEnabled(ctx context.Context) bool {
	if gate, ok := s.community.(CommunitySupportGate); ok {
		return gate.IsSupportEnabled(ctx)
	}
	return true
}

func (s *Service) authorizeCommunityInteraction(ctx context.Context, cfg RuntimeConfig, ix discordInteraction) (CommunityActor, bool, string) {
	isDM := strings.TrimSpace(ix.GuildID) == ""
	actor := extractCommunityActor(ix, isDM)
	if s.community != nil && s.community.IsCommunityPublic(ctx) {
		return actor, true, ""
	}
	_, _, ok, msg := authorizeInteraction(cfg, ix, false)
	return actor, ok, msg
}

func extractCommunityActor(ix discordInteraction, isDM bool) CommunityActor {
	userID, displayName, _ := extractActor(ix)
	var username string
	if ix.Member != nil && ix.Member.User != nil {
		username = ix.Member.User.Username
	} else if ix.User != nil {
		username = ix.User.Username
	}
	return CommunityActor{
		UserID:      userID,
		Username:    strings.TrimSpace(username),
		DisplayName: displayName,
		GuildID:     strings.TrimSpace(ix.GuildID),
		ChannelID:   strings.TrimSpace(ix.ChannelID),
		IsDM:        isDM,
	}
}

func extractOptionalStringOption(opts []interactionOption, name string) string {
	val, err := extractStringOption(opts, name)
	if err != nil {
		return ""
	}
	return collapseWhitespace(val)
}

func extractModalInputValues(rows []interactionModalComponentRow) map[string]string {
	values := make(map[string]string, len(rows))
	for _, row := range rows {
		for _, comp := range row.Components {
			cid := strings.TrimSpace(comp.CustomID)
			if cid == "" {
				continue
			}
			values[cid] = comp.Value
		}
	}
	return values
}

func (s *Service) recordAudit(ctx context.Context, actor, action, targetType, targetID string, details map[string]any) {
	if s.audit == nil {
		return
	}
	s.audit.LogDiscordAction(ctx, actor, action, targetType, targetID, details)
}

func extractActor(ix discordInteraction) (userID, displayName string, roles []string) {
	var u *interactionUser
	inGuild := strings.TrimSpace(ix.GuildID) != ""
	if ix.Member != nil {
		if inGuild {
			roles = ix.Member.Roles
		}
		u = ix.Member.User
		displayName = ix.Member.Nick
	}
	if u == nil {
		u = ix.User
	}
	if u != nil {
		userID = strings.TrimSpace(u.ID)
		if collapseWhitespace(displayName) == "" {
			displayName = u.GlobalName
		}
		if collapseWhitespace(displayName) == "" {
			displayName = u.Username
		}
	}
	displayName = truncateRunes(collapseWhitespace(displayName), 64)
	if displayName == "" {
		if userID != "" {
			displayName = truncateRunes(userID, 64)
		} else {
			displayName = "unbekannt"
		}
	}
	return userID, displayName, roles
}

func authorizeInteraction(cfg RuntimeConfig, ix discordInteraction, requireAllowlist bool) (userID, displayName string, ok bool, msg string) {
	userID, displayName, roles := extractActor(ix)
	reviewGuild := strings.TrimSpace(cfg.ReviewGuildID)
	guildID := strings.TrimSpace(ix.GuildID)
	if reviewGuild != "" && guildID != reviewGuild {
		return userID, displayName, false, "Dieser Discord-Server ist für diese ZenitCast-Instanz nicht freigegeben."
	}
	ok, msg = checkAuthorization(cfg, userID, roles, requireAllowlist)
	return userID, displayName, ok, msg
}

func formatActorID(userID string) string {
	if userID == "" {
		return "discord:unknown"
	}
	return "discord:" + userID
}

func checkAuthorization(cfg RuntimeConfig, userID string, roles []string, requireAllowlist bool) (bool, string) {
	allowedUsers := normalizeIDList(cfg.AllowedUserIDs)
	allowedRoles := normalizeIDList(cfg.AllowedRoleIDs)

	if len(allowedUsers) == 0 && len(allowedRoles) == 0 {
		if requireAllowlist {
			return false, "Schreibaktionen über Discord sind deaktiviert, solange keine erlaubten Rollen oder Benutzer konfiguriert sind."
		}
		return true, ""
	}

	if userID != "" {
		for _, id := range allowedUsers {
			if id == userID {
				return true, ""
			}
		}
	}
	for _, r := range roles {
		r = strings.TrimSpace(r)
		if r == "" {
			continue
		}
		for _, allowed := range allowedRoles {
			if allowed == r {
				return true, ""
			}
		}
	}
	return false, "Du hast keine Berechtigung für diese ZenitCast-Aktion."
}

func normalizeIDList(ids []string) []string {
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id != "" {
			out = append(out, id)
		}
	}
	return out
}

func extractStringOption(opts []interactionOption, name string) (string, error) {
	var (
		found bool
		val   string
	)
	for _, opt := range opts {
		if opt.Name != name {
			continue
		}
		if found {
			return "", errors.New("duplicate option")
		}
		if opt.Type != 0 && opt.Type != CommandOptionTypeString {
			return "", errors.New("unexpected option type")
		}
		trimmed := bytes.TrimSpace(opt.Value)
		if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
			return "", errors.New("empty option value")
		}
		if err := json.Unmarshal(trimmed, &val); err != nil {
			return "", err
		}
		found = true
	}
	if !found {
		return "", errors.New("option not found")
	}
	return val, nil
}

func updatedEmbeds(msg *interactionMessage, badge string, color int) []map[string]any {
	if msg != nil && len(msg.Embeds) > 0 {
		out := make([]map[string]any, len(msg.Embeds))
		for i, e := range msg.Embeds {
			copied := make(map[string]any, len(e)+2)
			for k, v := range e {
				copied[k] = v
			}
			out[i] = copied
		}
		first := out[0]
		first["color"] = color
		var fields []any
		if rawFields, ok := first["fields"].([]any); ok {
			fields = make([]any, 0, len(rawFields)+1)
			for _, f := range rawFields {
				if fm, ok := f.(map[string]any); ok {
					if name, _ := fm["name"].(string); name == "Status" {
						continue
					}
				}
				fields = append(fields, f)
			}
		}
		if len(fields) >= 25 {
			fields = fields[:24]
		}
		fields = append(fields, map[string]any{
			"name":   "Status",
			"value":  badge,
			"inline": false,
		})
		first["fields"] = fields

		const maxEmbedTotalRunes = 6000
		total := 0
		if title, ok := first["title"].(string); ok {
			total += utf8.RuneCountInString(title)
		}
		desc, hasDesc := first["description"].(string)
		if hasDesc {
			total += utf8.RuneCountInString(desc)
		}
		switch footer := first["footer"].(type) {
		case map[string]any:
			if text, ok := footer["text"].(string); ok {
				total += utf8.RuneCountInString(text)
			}
		case map[string]string:
			total += utf8.RuneCountInString(footer["text"])
		}
		switch author := first["author"].(type) {
		case map[string]any:
			if name, ok := author["name"].(string); ok {
				total += utf8.RuneCountInString(name)
			}
		case map[string]string:
			total += utf8.RuneCountInString(author["name"])
		}
		for _, f := range fields {
			if fm, ok := f.(map[string]any); ok {
				if name, ok := fm["name"].(string); ok {
					total += utf8.RuneCountInString(name)
				}
				if value, ok := fm["value"].(string); ok {
					total += utf8.RuneCountInString(value)
				}
			}
		}
		if total > maxEmbedTotalRunes && hasDesc {
			descRunes := utf8.RuneCountInString(desc)
			maxDesc := maxEmbedTotalRunes - (total - descRunes)
			if maxDesc <= 0 {
				delete(first, "description")
			} else {
				first["description"] = truncateRunes(desc, maxDesc)
			}
		}
		return out
	}
	return []map[string]any{
		{
			"title":  "Entwurfsprüfung",
			"color":  color,
			"fields": []map[string]any{{"name": "Status", "value": badge, "inline": false}},
			"footer": map[string]string{"text": "ZenitCast Review"},
		},
	}
}

func updatedTicketComponents(msg *interactionMessage, action string) []map[string]any {
	if msg == nil || len(msg.Components) == 0 {
		return nil
	}
	rows := make([]map[string]any, 0, len(msg.Components))
	for _, row := range msg.Components {
		newRow := make(map[string]any, len(row))
		for k, v := range row {
			newRow[k] = v
		}
		if comps, ok := row["components"].([]any); ok {
			newComps := make([]any, 0, len(comps))
			for _, c := range comps {
				cm, ok := c.(map[string]any)
				if !ok {
					newComps = append(newComps, c)
					continue
				}
				copied := make(map[string]any, len(cm)+1)
				for k, v := range cm {
					copied[k] = v
				}
				cid, _ := copied["custom_id"].(string)
				if strings.HasPrefix(cid, customIDCommunityTicketClaim) {
					copied["disabled"] = true
				}
				if action == "resolve" && strings.HasPrefix(cid, customIDCommunityTicketResolve) {
					copied["disabled"] = true
				}
				newComps = append(newComps, copied)
			}
			newRow["components"] = newComps
		}
		rows = append(rows, newRow)
	}
	return rows
}

func disabledReviewComponents(msg *interactionMessage, draftID uuid.UUID) []map[string]any {
	if msg != nil && len(msg.Components) > 0 {
		rows := make([]map[string]any, 0, len(msg.Components))
		for _, row := range msg.Components {
			newRow := make(map[string]any, len(row))
			for k, v := range row {
				newRow[k] = v
			}
			if comps, ok := row["components"].([]any); ok {
				newComps := make([]any, 0, len(comps))
				for _, c := range comps {
					cm, ok := c.(map[string]any)
					if !ok {
						newComps = append(newComps, c)
						continue
					}
					copied := make(map[string]any, len(cm)+1)
					for k, v := range cm {
						copied[k] = v
					}
					if cid, _ := copied["custom_id"].(string); strings.HasPrefix(cid, customIDApprovePrefix) || strings.HasPrefix(cid, customIDRejectPrefix) {
						copied["disabled"] = true
					}
					newComps = append(newComps, copied)
				}
				newRow["components"] = newComps
			}
			rows = append(rows, newRow)
		}
		return rows
	}

	return []map[string]any{
		{
			"type": 1,
			"components": []map[string]any{
				{
					"type":      2,
					"style":     3,
					"label":     "Freigeben",
					"custom_id": customIDApprovePrefix + draftID.String(),
					"disabled":  true,
				},
				{
					"type":      2,
					"style":     4,
					"label":     "Ablehnen",
					"custom_id": customIDRejectPrefix + draftID.String(),
					"disabled":  true,
				},
			},
		},
	}
}

func writeEphemeralMessage(w http.ResponseWriter, content string) {
	writeJSON(w, http.StatusOK, map[string]any{
		"type": responseTypeChannelMessage,
		"data": map[string]any{
			"content":          content,
			"flags":            responseFlagEphemeral,
			"allowed_mentions": map[string]any{"parse": []string{}},
		},
	})
}

func writeEphemeralEmbed(w http.ResponseWriter, embed map[string]any) {
	writeJSON(w, http.StatusOK, map[string]any{
		"type": responseTypeChannelMessage,
		"data": map[string]any{
			"embeds":           []map[string]any{embed},
			"flags":            responseFlagEphemeral,
			"allowed_mentions": map[string]any{"parse": []string{}},
		},
	})
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func formatStatusEmbed(summary StatusSummary, embedColor int, now time.Time) map[string]any {
	ideas := max(0, summary.PendingIdeas)
	inReview := max(0, summary.InReviewDrafts)
	scheduled := max(0, summary.ScheduledPosts)

	description := "Aktuelle Übersicht der Redaktions-Pipeline."
	if ideas == 0 && inReview == 0 && scheduled == 0 {
		description = "Derzeit sind keine offenen Elemente in der Redaktions-Pipeline."
	}

	return map[string]any{
		"title":       "ZenitCast Status",
		"description": description,
		"color":       embedColor,
		"fields": []map[string]any{
			{"name": "Ideen", "value": fmt.Sprintf("**%d** offen", ideas), "inline": true},
			{"name": "Im Review", "value": fmt.Sprintf("**%d** %s", inReview, germanPlural(inReview, "Entwurf", "Entwürfe")), "inline": true},
			{"name": "Geplant", "value": fmt.Sprintf("**%d** %s", scheduled, germanPlural(scheduled, "Beitrag", "Beiträge")), "inline": true},
			{"name": "Autopilot", "value": formatAutopilotStatus(summary.AutopilotEnabled, summary.AutopilotLabel), "inline": false},
		},
		"timestamp": now.UTC().Format(time.RFC3339),
		"footer":    map[string]string{"text": "ZenitCast"},
	}
}

func appendPendingReviewField(embed map[string]any, count int, capped bool) {
	if count < 0 {
		count = 0
	}
	var value string
	switch {
	case capped:
		value = fmt.Sprintf("**%d+** Entwürfe wartend", queueLimit)
	case count == 0:
		value = "**0** wartend"
	default:
		value = fmt.Sprintf("**%d** %s wartend", count, germanPlural(count, "Entwurf", "Entwürfe"))
	}
	fields, _ := embed["fields"].([]map[string]any)
	embed["fields"] = append(fields, map[string]any{
		"name":   "Review-Warteschlange",
		"value":  value,
		"inline": true,
	})
}

func formatQueueEmbed(items []PendingReviewItem, publicURL string, cfg RuntimeConfig, embedColor int, now time.Time) map[string]any {
	if len(items) == 0 {
		return map[string]any{
			"title":       "Review-Warteschlange",
			"description": "Aktuell warten keine Entwürfe auf Freigabe.\nNutze `/zenitcast idea`, um eine neue Idee anzulegen, oder prüfe geplante Beiträge mit `/zenitcast next`.",
			"color":       embedColor,
			"timestamp":   now.UTC().Format(time.RFC3339),
			"footer":      map[string]string{"text": "ZenitCast"},
		}
	}
	if len(items) > queueLimit {
		items = items[:queueLimit]
	}

	var b strings.Builder
	for i, item := range items {
		if i > 0 {
			b.WriteString("\n\n")
		}
		platform := sanitizePreviewText(item.Platform, 64, cfg)
		if platform == "" {
			platform = "Allgemein"
		}
		preview := sanitizePreviewText(item.Preview, queuePreviewRunes, cfg)
		if preview == "" {
			preview = "Kein Vorschautext verfügbar"
		}
		age := "Alter unbekannt"
		if !item.CreatedAt.IsZero() {
			age = formatRelativeAgeDE(now, item.CreatedAt)
		}
		header := fmt.Sprintf("**%d. [%s]** · %s", i+1, platform, age)
		if publicURL != "" && item.DraftID != uuid.Nil {
			if link := publicURL + "/review/" + item.DraftID.String(); isValidHTTPURL(link) {
				header += fmt.Sprintf(" · [Im Studio öffnen](%s)", link)
			}
		}
		fmt.Fprintf(&b, "%s\n%s", header, preview)
	}

	return map[string]any{
		"title":       "Review-Warteschlange",
		"description": truncateRunes(b.String(), 4096),
		"color":       embedColor,
		"timestamp":   now.UTC().Format(time.RFC3339),
		"footer":      map[string]string{"text": "ZenitCast"},
	}
}

func formatHelpEmbed(embedColor int, now time.Time) map[string]any {
	commands := strings.Join([]string{
		"`/zenitcast status` — Zeigt offene Ideen, Review, geplante Beiträge und Autopilot-Status",
		"`/zenitcast queue` — Zeigt bis zu 5 Entwürfe, die auf Freigabe warten",
		"`/zenitcast next` — Zeigt die nächsten 5 geplanten Veröffentlichungen",
		"`/zenitcast idea thema:<Text>` — Erstellt eine neue Content-Idee (max. 200 Zeichen)",
		"`/zenitcast help` — Zeigt diese Kurzübersicht an",
	}, "\n")

	buttons := strings.Join([]string{
		"**Freigeben** — Gibt den Entwurf frei und deaktiviert die Buttons der Karte",
		"**Ablehnen** — Lehnt den Entwurf ab und protokolliert die Entscheidung im Audit-Log",
		"**Im Studio öffnen** — Öffnet den Entwurf direkt im ZenitCast Studio",
	}, "\n")

	return map[string]any{
		"title":       "ZenitCast Hilfe",
		"description": "Kurzübersicht aller verfügbaren Befehle und Review-Aktionen.\nSchreibaktionen (`idea`, Freigeben, Ablehnen) erfordern eine konfigurierte Allowlist.",
		"color":       embedColor,
		"fields": []map[string]any{
			{"name": "Befehle", "value": commands, "inline": false},
			{"name": "Review-Buttons", "value": buttons, "inline": false},
		},
		"timestamp": now.UTC().Format(time.RFC3339),
		"footer":    map[string]string{"text": "ZenitCast"},
	}
}

func formatRelativeAgeDE(now, created time.Time) string {
	d := now.Sub(created)
	if d < time.Minute {
		return "gerade eben"
	}
	if d < time.Hour {
		return fmt.Sprintf("vor %d Min.", int(d/time.Minute))
	}
	if d < 24*time.Hour {
		return fmt.Sprintf("vor %d Std.", int(d/time.Hour))
	}
	days := int(d / (24 * time.Hour))
	if days == 1 {
		return "vor 1 Tag"
	}
	return fmt.Sprintf("vor %d Tagen", days)
}

func sanitizePreviewText(raw string, maxRunes int, cfg RuntimeConfig) string {
	cleaned := redactConfigSecrets(raw, cfg)
	cleaned = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, cleaned)
	cleaned = collapseWhitespace(cleaned)
	return truncateRunes(cleaned, maxRunes)
}

func formatAutopilotStatus(enabled bool, rawLabel string) string {
	base := "Deaktiviert"
	if enabled {
		base = "Aktiv"
	}
	label := collapseWhitespace(rawLabel)
	if label == "" {
		return base
	}
	lower := strings.ToLower(label)
	if strings.HasPrefix(lower, "aktiv") || strings.HasPrefix(lower, "deaktiviert") {
		return truncateRunes(label, 1024)
	}
	return truncateRunes(base+" — "+label, 1024)
}

func germanPlural(count int, singular, plural string) string {
	if count == 1 {
		return singular
	}
	return plural
}

func formatRelativeTimeDE(now, target time.Time) string {
	d := target.Sub(now)
	if d <= 0 {
		return "fällig"
	}
	if d < time.Minute {
		return "in unter 1 Min."
	}
	if d < time.Hour {
		return fmt.Sprintf("in %d Min.", int(d/time.Minute))
	}
	if d < 24*time.Hour {
		return fmt.Sprintf("in %d Std.", int(d/time.Hour))
	}
	days := int(d / (24 * time.Hour))
	if days == 1 {
		return "in 1 Tag"
	}
	return fmt.Sprintf("in %d Tagen", days)
}

func collapseWhitespace(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

func truncateRunes(s string, max int) string {
	if max <= 0 || utf8.RuneCountInString(s) <= max {
		return s
	}
	if max == 1 {
		return "…"
	}
	r := []rune(s)
	return string(r[:max-1]) + "…"
}

func redactConfigSecrets(msg string, cfg RuntimeConfig) string {
	msg = redactSecret(msg, cfg.BotToken)
	pk := strings.TrimSpace(cfg.PublicKey)
	msg = redactSecret(msg, pk)
	if lower := strings.ToLower(pk); lower != pk {
		msg = redactSecret(msg, lower)
	}
	if upper := strings.ToUpper(pk); upper != pk {
		msg = redactSecret(msg, upper)
	}
	return msg
}

func redactSecret(msg, secret string) string {
	secret = strings.TrimSpace(secret)
	if msg == "" || secret == "" {
		return msg
	}
	msg = strings.ReplaceAll(msg, "Bot "+secret, "Bot [REDACTED]")
	return strings.ReplaceAll(msg, secret, "[REDACTED]")
}
