package discordbot

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"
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
	Config   ConfigProvider
	Status   StatusProvider
	Upcoming UpcomingProvider
	Ideas    IdeaCreator
	Reviewer DraftReviewer
	Audit    AuditRecorder
	Poster   ReviewCardPoster
	Logger   *slog.Logger
	Now      func() time.Time
}

// Service handles Discord HTTP Interactions and optional review card notifications.
type Service struct {
	config   ConfigProvider
	status   StatusProvider
	upcoming UpcomingProvider
	ideas    IdeaCreator
	reviewer DraftReviewer
	audit    AuditRecorder
	poster   ReviewCardPoster
	logger   *slog.Logger
	now      func() time.Time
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
	return &Service{
		config:   opts.Config,
		status:   opts.Status,
		upcoming: opts.Upcoming,
		ideas:    opts.Ideas,
		reviewer: opts.Reviewer,
		audit:    opts.Audit,
		poster:   opts.Poster,
		logger:   logger,
		now:      now,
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

type interactionData struct {
	ID            string              `json:"id"`
	Name          string              `json:"name"`
	CustomID      string              `json:"custom_id"`
	ComponentType int                 `json:"component_type"`
	Options       []interactionOption `json:"options"`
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

// HandleInteraction implements the Discord HTTP Interactions endpoint.
func (s *Service) HandleInteraction(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		return
	}

	body, err := io.ReadAll(io.LimitReader(r.Body, MaxInteractionBodyBytes+1))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "failed to read request body"})
		return
	}
	if int64(len(body)) > MaxInteractionBodyBytes {
		writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "request body too large"})
		return
	}

	if s.config == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "discord bot not configured"})
		return
	}
	cfg, err := s.config.DiscordBotSettings(r.Context())
	if err != nil {
		s.logger.Warn("discord bot: failed to load runtime config", "error", err)
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "discord bot unavailable"})
		return
	}
	if strings.TrimSpace(cfg.PublicKey) == "" {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "discord bot not configured"})
		return
	}
	pubKey, err := ParsePublicKey(cfg.PublicKey)
	if err != nil {
		s.logger.Warn("discord bot: invalid public key in runtime config")
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "discord bot not configured"})
		return
	}

	sig := r.Header.Get("X-Signature-Ed25519")
	ts := r.Header.Get("X-Signature-Timestamp")
	if err := VerifySignature(pubKey, sig, ts, body, s.now()); err != nil {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid request signature"})
		return
	}

	var ix discordInteraction
	if err := json.Unmarshal(body, &ix); err != nil {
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
			sub = &ix.Data.Options[i]
			break
		}
	}
	if sub == nil {
		writeEphemeralMessage(w, "Bitte gib einen Unterbefehl an: `status`, `idea` oder `next`.")
		return
	}

	userID, displayName, roles := extractActor(ix)
	embedColor := parseEmbedColor(cfg.DefaultEmbedColor)

	switch sub.Name {
	case "status":
		if ok, msg := checkAuthorization(cfg, userID, roles, false); !ok {
			writeEphemeralMessage(w, msg)
			return
		}
		if s.status == nil {
			writeEphemeralMessage(w, "Statusabfrage ist derzeit nicht verfügbar.")
			return
		}
		summary, err := s.status.QueueStatus(ctx)
		if err != nil {
			s.logger.Warn("discord bot: failed to fetch queue status", "error", redactSecret(err.Error(), cfg.BotToken))
			writeEphemeralMessage(w, "Status konnte nicht geladen werden.")
			return
		}
		writeEphemeralEmbed(w, formatStatusEmbed(summary, embedColor, s.now()))

	case "next":
		if ok, msg := checkAuthorization(cfg, userID, roles, false); !ok {
			writeEphemeralMessage(w, msg)
			return
		}
		if s.upcoming == nil {
			writeEphemeralMessage(w, "Planungsübersicht ist derzeit nicht verfügbar.")
			return
		}
		posts, err := s.upcoming.UpcomingPosts(ctx, upcomingLimit)
		if err != nil {
			s.logger.Warn("discord bot: failed to fetch upcoming posts", "error", redactSecret(err.Error(), cfg.BotToken))
			writeEphemeralMessage(w, "Geplante Veröffentlichungen konnten nicht geladen werden.")
			return
		}
		now := s.now()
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
			title := collapseWhitespace(p.Title)
			if title == "" {
				title = truncateRunes(collapseWhitespace(p.Excerpt), 80)
			}
			if title == "" {
				title = "Unbenannter Beitrag"
			}
			title = truncateRunes(title, 120)
			platform := collapseWhitespace(p.Platform)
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
		if ok, msg := checkAuthorization(cfg, userID, roles, true); !ok {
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
			s.logger.Warn("discord bot: failed to create idea", "error", redactSecret(err.Error(), cfg.BotToken))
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
		if strings.TrimSpace(id) != "" {
			fields = append(fields, map[string]any{"name": "ID", "value": id, "inline": true})
		}
		writeEphemeralEmbed(w, map[string]any{
			"title":  "Idee erstellt",
			"color":  0x57F287,
			"fields": fields,
			"footer": map[string]string{"text": "Erstellt von @" + displayName},
		})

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

	draftID, err := uuid.Parse(strings.TrimSpace(rawID))
	if err != nil {
		writeEphemeralMessage(w, "Ungültige Entwurfs-ID.")
		return
	}

	userID, displayName, roles := extractActor(ix)
	if ok, msg := checkAuthorization(cfg, userID, roles, true); !ok {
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
			s.logger.Warn("discord bot: failed to approve draft", "draft_id", draftID.String(), "error", redactSecret(err.Error(), cfg.BotToken))
			writeEphemeralMessage(w, "Der Entwurf konnte nicht freigegeben werden.")
			return
		}
		auditAction = "discord.draft.approve"
		badge = "Freigegeben von @" + displayName
		badgeColor = 0x57F287
	} else {
		reason := "Abgelehnt über Discord von @" + displayName
		if err := s.reviewer.RejectDraftFromDiscord(ctx, draftID, reason, actor); err != nil {
			s.logger.Warn("discord bot: failed to reject draft", "draft_id", draftID.String(), "error", redactSecret(err.Error(), cfg.BotToken))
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

func (s *Service) recordAudit(ctx context.Context, actor, action, targetType, targetID string, details map[string]any) {
	if s.audit == nil {
		return
	}
	s.audit.LogDiscordAction(ctx, actor, action, targetType, targetID, details)
}

func extractActor(ix discordInteraction) (userID, displayName string, roles []string) {
	var u *interactionUser
	if ix.Member != nil {
		roles = ix.Member.Roles
		u = ix.Member.User
		displayName = strings.TrimSpace(ix.Member.Nick)
	}
	if u == nil {
		u = ix.User
	}
	if u != nil {
		userID = strings.TrimSpace(u.ID)
		if displayName == "" {
			displayName = strings.TrimSpace(u.GlobalName)
		}
		if displayName == "" {
			displayName = strings.TrimSpace(u.Username)
		}
	}
	if displayName == "" {
		if userID != "" {
			displayName = userID
		} else {
			displayName = "unbekannt"
		}
	}
	return userID, displayName, roles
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
	for _, opt := range opts {
		if opt.Name != name {
			continue
		}
		if len(opt.Value) == 0 {
			return "", errors.New("empty option value")
		}
		var val string
		if err := json.Unmarshal(opt.Value, &val); err != nil {
			return "", err
		}
		return val, nil
	}
	return "", errors.New("option not found")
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
		fields = append(fields, map[string]any{
			"name":   "Status",
			"value":  badge,
			"inline": false,
		})
		first["fields"] = fields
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
		return label
	}
	return base + " — " + label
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

func redactSecret(msg, secret string) string {
	if msg == "" || secret == "" {
		return msg
	}
	msg = strings.ReplaceAll(msg, "Bot "+secret, "Bot [REDACTED]")
	return strings.ReplaceAll(msg, secret, "[REDACTED]")
}
