package web

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/audit"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/auth"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/discordbot"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish/discord"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/review"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/settings"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store"
)

const (
	auditActionDiscordBotConfig      = "discord.bot.config"
	auditActionDiscordBotDelete      = "discord.bot.delete"
	auditActionDiscordCmdSync        = "discord.commands.sync"
	auditActionDiscordReviewTest     = "discord.review.test"
	auditActionDiscordTestMsgDelete  = "discord.channel.test_message_delete"
	auditActionAccountSettingsUpdate = "account.settings.update"
	auditTargetDiscordBot            = "discord_bot"

	discordStatusCacheTTL         = 5 * time.Minute
	discordStatusProbeTimeout     = 5 * time.Second
	discordAPITimeout             = 15 * time.Second
	discordDefaultEmbedColorInt   = 0x5865F2
	discordMaxSnowflakeLen        = 32
	discordMaxConnectChannels     = 200
	discordInteractionsRatePerMin = 120
	discordInteractionsBurst      = 30
)

type discordStatusCache struct {
	fetchedAt  time.Time
	valid      bool
	botUser    *discordBotUserDTO
	guildCount int
	lastError  string
}

type discordBotUserDTO struct {
	ID         string `json:"id"`
	Username   string `json:"username"`
	GlobalName string `json:"globalName,omitempty"`
	AvatarURL  string `json:"avatarUrl,omitempty"`
}

type discordBotStatusDTO struct {
	Configured             bool               `json:"configured"`
	BotUser                *discordBotUserDTO `json:"botUser,omitempty"`
	ApplicationID          string             `json:"applicationId,omitempty"`
	InteractionsConfigured bool               `json:"interactionsConfigured"`
	InviteURL              string             `json:"inviteUrl,omitempty"`
	ReviewGuildID          string             `json:"reviewGuildId,omitempty"`
	ReviewChannelID        string             `json:"reviewChannelId,omitempty"`
	AllowedDiscordRoleIDs  []string           `json:"allowedDiscordRoleIds,omitempty"`
	AllowedDiscordUserIDs  []string           `json:"allowedDiscordUserIds,omitempty"`
	DefaultEmbedColor      string             `json:"defaultEmbedColor,omitempty"`
	AllowEveryoneMentions  bool               `json:"allowEveryoneMentions,omitempty"`
	GuildCount             *int               `json:"guildCount,omitempty"`
	CommandsSyncedAt       string             `json:"commandsSyncedAt,omitempty"`
	LastError              string             `json:"lastError,omitempty"`
}

type discordGuildDTO struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	IconURL     string `json:"iconUrl,omitempty"`
	Owner       bool   `json:"owner,omitempty"`
	Permissions string `json:"permissions,omitempty"`
}

type discordForumTagDTO struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Emoji string `json:"emoji,omitempty"`
}

type discordChannelDTO struct {
	ID                 string               `json:"id"`
	Name               string               `json:"name"`
	Type               string               `json:"type"`
	ParentName         string               `json:"parentName,omitempty"`
	Topic              string               `json:"topic,omitempty"`
	CanSend            bool                 `json:"canSend"`
	CanEmbed           bool                 `json:"canEmbed"`
	CanAttachFiles     bool                 `json:"canAttachFiles"`
	CanCreateThreads   bool                 `json:"canCreateThreads"`
	CanCrosspost       bool                 `json:"canCrosspost"`
	MissingPermissions []string             `json:"missingPermissions"`
	AvailableTags      []discordForumTagDTO `json:"availableTags,omitempty"`
}

type discordSkippedChannelDTO struct {
	ChannelID string `json:"channelId"`
	Reason    string `json:"reason"`
}

type discordChannelTestResultDTO struct {
	OK        bool   `json:"ok"`
	MessageID string `json:"messageId"`
	URL       string `json:"url,omitempty"`
	LatencyMs int64  `json:"latencyMs"`
	Message   string `json:"message"`
}

func (s *Server) discordBotClient(token string) *discord.BotClient {
	return discord.NewBotClient(discord.BotClientOptions{
		Token:        token,
		BaseURL:      s.opts.DiscordAPIBaseURL,
		AllowAnyHost: s.opts.AllowAnyDiscordHost,
	})
}

func (s *Server) invalidateDiscordStatusCache() {
	s.discordCacheMu.Lock()
	s.discordCacheGen++
	s.discordCache = discordStatusCache{}
	s.discordCacheMu.Unlock()
}

func (s *Server) discordStatusCacheGen() uint64 {
	s.discordCacheMu.Lock()
	defer s.discordCacheMu.Unlock()
	return s.discordCacheGen
}

func (s *Server) getDiscordStatusCached() (discordStatusCache, bool) {
	s.discordCacheMu.Lock()
	defer s.discordCacheMu.Unlock()
	if !s.discordCache.valid || s.discordCache.fetchedAt.IsZero() {
		return discordStatusCache{}, false
	}
	if s.now().Sub(s.discordCache.fetchedAt) >= discordStatusCacheTTL {
		return discordStatusCache{}, false
	}
	return s.discordCache, true
}

func (s *Server) setDiscordStatusCache(gen uint64, botUser *discordBotUserDTO, guildCount int, lastError string) {
	s.discordCacheMu.Lock()
	if gen == s.discordCacheGen {
		s.discordCache = discordStatusCache{
			fetchedAt:  s.now(),
			valid:      true,
			botUser:    botUser,
			guildCount: guildCount,
			lastError:  lastError,
		}
	}
	s.discordCacheMu.Unlock()
}

func (s *Server) probeDiscordBot(ctx context.Context, token string, timeout time.Duration) (*discordBotUserDTO, int, int64, error) {
	start := time.Now()
	pctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	client := s.discordBotClient(token)
	user, err := client.GetCurrentUser(pctx)
	if err != nil {
		return nil, 0, time.Since(start).Milliseconds(), err
	}
	guilds, err := client.ListGuilds(pctx)
	if err != nil {
		return mapDiscordBotUser(user), 0, time.Since(start).Milliseconds(), err
	}
	return mapDiscordBotUser(user), len(guilds), time.Since(start).Milliseconds(), nil
}

func mapDiscordBotUser(u discord.BotUser) *discordBotUserDTO {
	return &discordBotUserDTO{
		ID:         u.ID,
		Username:   u.Username,
		GlobalName: u.GlobalName,
		AvatarURL:  u.AvatarURL,
	}
}

func isDiscordSnowflake(id string) bool {
	if len(id) == 0 || len(id) > discordMaxSnowflakeLen {
		return false
	}
	for i := 0; i < len(id); i++ {
		if id[i] < '0' || id[i] > '9' {
			return false
		}
	}
	return true
}

func normalizeDiscordEmbedColor(raw string) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", true
	}
	hexStr := strings.TrimPrefix(trimmed, "#")
	if len(hexStr) != 6 {
		return "", false
	}
	if _, err := strconv.ParseUint(hexStr, 16, 32); err != nil {
		return "", false
	}
	return "#" + strings.ToUpper(hexStr), true
}

func parseDiscordEmbedColorInt(raw string) int {
	hexStr := strings.TrimPrefix(strings.TrimSpace(raw), "#")
	if len(hexStr) != 6 {
		return discordDefaultEmbedColorInt
	}
	v, err := strconv.ParseUint(hexStr, 16, 32)
	if err != nil || v == 0 {
		return discordDefaultEmbedColorInt
	}
	return int(v)
}

func validateDiscordSnowflakeList(path string, ids []string) ([]string, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	out := make([]string, 0, len(ids))
	for _, raw := range ids {
		id := strings.TrimSpace(raw)
		if id == "" {
			continue
		}
		if !isDiscordSnowflake(id) {
			return nil, invalid(path, "Jede Discord-ID darf nur aus Ziffern bestehen.")
		}
		out = append(out, id)
	}
	if len(out) == 0 {
		return nil, nil
	}
	return out, nil
}

func redactDiscordSecret(msg, secret string) string {
	if msg == "" {
		return msg
	}
	if secret != "" {
		msg = strings.ReplaceAll(msg, "Bot "+secret, "Bot "+publish.Redacted)
		msg = strings.ReplaceAll(msg, secret, publish.Redacted)
	}
	return publish.Redact(msg, secret)
}

func discordErrorMessage(err error, secret string) string {
	var pe *publish.Error
	if errors.As(err, &pe) && strings.TrimSpace(pe.Message) != "" {
		return redactDiscordSecret(pe.Message, secret)
	}
	return "Die Discord-API konnte nicht erreicht werden."
}

// discordFail maps Discord API errors without leaking the bot token in either
// HTTP responses or server logs. Rate-limit errors answer 429 rate_limited.
func (s *Server) discordFail(w http.ResponseWriter, r *http.Request, err error, secret string) {
	var pe *publish.Error
	if errors.As(err, &pe) {
		msg := redactDiscordSecret(strings.TrimSpace(pe.Message), secret)
		if msg == "" {
			msg = "Die Discord-API konnte nicht erreicht werden."
		}
		if pe.Code == publish.CodeRateLimit {
			if pe.RetryAfter > 0 {
				sec := int(pe.RetryAfter.Round(time.Second) / time.Second)
				if sec < 1 {
					sec = 1
				}
				w.Header().Set("Retry-After", strconv.Itoa(sec))
			}
			writeErr(w, http.StatusTooManyRequests, "rate_limited", msg, nil)
			return
		}
		writeErr(w, http.StatusBadGateway, "platform_error", msg, nil)
		return
	}
	if errors.Is(err, context.Canceled) && r.Context().Err() != nil {
		return
	}
	if errors.Is(err, context.DeadlineExceeded) {
		writeErr(w, http.StatusGatewayTimeout, "timeout", "Keine Antwort in der vorgesehenen Zeit.", nil)
		return
	}
	s.log.Error("discord request failed", "method", r.Method, "path", r.URL.Path, "err", redactDiscordSecret(err.Error(), secret))
	writeErr(w, http.StatusInternalServerError, "internal", "Interner Fehler.", nil)
}

func (s *Server) buildDiscordBotStatusDTO(cfg DiscordBotConfig, botUser *discordBotUserDTO, guildCount *int, lastError string) discordBotStatusDTO {
	configured := strings.TrimSpace(cfg.BotToken) != "" && strings.TrimSpace(cfg.ApplicationID) != ""
	dto := discordBotStatusDTO{
		Configured:             configured,
		BotUser:                botUser,
		ApplicationID:          strings.TrimSpace(cfg.ApplicationID),
		InteractionsConfigured: strings.TrimSpace(cfg.PublicKey) != "",
		ReviewGuildID:          strings.TrimSpace(cfg.ReviewGuildID),
		ReviewChannelID:        strings.TrimSpace(cfg.ReviewChannelID),
		AllowedDiscordRoleIDs:  cfg.AllowedRoleIDs,
		AllowedDiscordUserIDs:  cfg.AllowedUserIDs,
		DefaultEmbedColor:      strings.TrimSpace(cfg.DefaultEmbedColor),
		AllowEveryoneMentions:  cfg.AllowEveryoneMentions,
		GuildCount:             guildCount,
		CommandsSyncedAt:       strings.TrimSpace(cfg.CommandsSyncedAt),
		LastError:              redactDiscordSecret(strings.TrimSpace(lastError), cfg.BotToken),
	}
	if configured {
		dto.InviteURL = discord.BuildInviteURL(cfg.ApplicationID, true)
	}
	return dto
}

func (s *Server) allowDiscordInteraction(w http.ResponseWriter, r *http.Request) bool {
	s.discordBotLimitOnce.Do(func() {
		s.discordBotLimiter = newMediaLimiter(discordInteractionsRatePerMin, discordInteractionsBurst, mediaLimiterTTL, mediaLimiterMaxItems)
	})
	key := "ip:" + s.opts.Auth.ClientIP(r)
	allowed, waitSec := s.discordBotLimiter.allow(key, s.now())
	if !allowed {
		w.Header().Set("Retry-After", strconv.Itoa(waitSec))
		writeErr(w, http.StatusTooManyRequests, "rate_limited", "Zu viele Discord-Anfragen.", nil)
		return false
	}
	return true
}

// discordBotStatus handles GET /api/discord/bot/status (anyUser).
// Never returns botToken or publicKey.
func (s *Server) discordBotStatus(w http.ResponseWriter, r *http.Request) {
	cfg, err := s.vault.LoadDiscordBot(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if strings.TrimSpace(cfg.BotToken) == "" || strings.TrimSpace(cfg.ApplicationID) == "" {
		writeJSON(w, http.StatusOK, s.buildDiscordBotStatusDTO(cfg, nil, nil, ""))
		return
	}

	if cached, ok := s.getDiscordStatusCached(); ok {
		var gc *int
		if cached.lastError == "" {
			v := cached.guildCount
			gc = &v
		}
		writeJSON(w, http.StatusOK, s.buildDiscordBotStatusDTO(cfg, cached.botUser, gc, cached.lastError))
		return
	}

	gen := s.discordStatusCacheGen()
	botUser, guildCount, _, probeErr := s.probeDiscordBot(r.Context(), cfg.BotToken, discordStatusProbeTimeout)
	if probeErr != nil {
		errMsg := discordErrorMessage(probeErr, cfg.BotToken)
		s.setDiscordStatusCache(gen, botUser, 0, errMsg)
		writeJSON(w, http.StatusOK, s.buildDiscordBotStatusDTO(cfg, botUser, nil, errMsg))
		return
	}
	s.setDiscordStatusCache(gen, botUser, guildCount, "")
	gc := guildCount
	writeJSON(w, http.StatusOK, s.buildDiscordBotStatusDTO(cfg, botUser, &gc, ""))
}

// putDiscordBotConfig handles PUT /api/discord/bot/config (admin).
func (s *Server) putDiscordBotConfig(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ApplicationID         string   `json:"applicationId"`
		BotToken              string   `json:"botToken"`
		PublicKey             string   `json:"publicKey"`
		ReviewGuildID         string   `json:"reviewGuildId"`
		ReviewChannelID       string   `json:"reviewChannelId"`
		AllowedDiscordRoleIDs []string `json:"allowedDiscordRoleIds"`
		AllowedDiscordUserIDs []string `json:"allowedDiscordUserIds"`
		DefaultEmbedColor     string   `json:"defaultEmbedColor"`
		AllowEveryoneMentions bool     `json:"allowEveryoneMentions"`
	}
	if err := s.decode(w, r, &in); err != nil {
		s.fail(w, r, err)
		return
	}

	appID := strings.TrimSpace(in.ApplicationID)
	if !isDiscordSnowflake(appID) {
		s.fail(w, r, invalid("applicationId", "Gib eine gültige Discord-Application-ID (nur Ziffern) an."))
		return
	}
	pubKey := strings.TrimSpace(in.PublicKey)
	if pubKey != "" {
		if _, err := discordbot.ParsePublicKey(pubKey); err != nil {
			s.fail(w, r, invalid("publicKey", "Der Public Key muss aus genau 64 Hex-Zeichen bestehen."))
			return
		}
	}
	embedColor, ok := normalizeDiscordEmbedColor(in.DefaultEmbedColor)
	if !ok {
		s.fail(w, r, invalid("defaultEmbedColor", "Die Embed-Farbe muss im Format #RRGGBB sein."))
		return
	}
	reviewGuildID := strings.TrimSpace(in.ReviewGuildID)
	if reviewGuildID != "" && !isDiscordSnowflake(reviewGuildID) {
		s.fail(w, r, invalid("reviewGuildId", "Gib eine gültige Discord-Server-ID (nur Ziffern) an."))
		return
	}
	reviewChannelID := strings.TrimSpace(in.ReviewChannelID)
	if reviewChannelID != "" && !isDiscordSnowflake(reviewChannelID) {
		s.fail(w, r, invalid("reviewChannelId", "Gib eine gültige Discord-Kanal-ID (nur Ziffern) an."))
		return
	}
	allowedRoles, err := validateDiscordSnowflakeList("allowedDiscordRoleIds", in.AllowedDiscordRoleIDs)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	allowedUsers, err := validateDiscordSnowflakeList("allowedDiscordUserIds", in.AllowedDiscordUserIDs)
	if err != nil {
		s.fail(w, r, err)
		return
	}

	existing, err := s.vault.LoadDiscordBot(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	botToken := strings.TrimSpace(in.BotToken)
	if botToken != "" && (len(botToken) > maxMediaSecretLen || hasControlChar(botToken)) {
		s.fail(w, r, invalid("botToken", "Gib einen gültigen Discord-Bot-Token an."))
		return
	}
	if botToken == "" && strings.TrimSpace(existing.BotToken) == "" {
		s.fail(w, r, invalid("botToken", "Gib den Discord-Bot-Token an."))
		return
	}

	saved, err := s.vault.SaveDiscordBot(r.Context(), DiscordBotConfig{
		ApplicationID:         appID,
		BotToken:              botToken,
		PublicKey:             pubKey,
		ReviewGuildID:         reviewGuildID,
		ReviewChannelID:       reviewChannelID,
		AllowedRoleIDs:        allowedRoles,
		AllowedUserIDs:        allowedUsers,
		DefaultEmbedColor:     embedColor,
		AllowEveryoneMentions: in.AllowEveryoneMentions,
	})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.invalidateDiscordStatusCache()

	_ = s.opts.Audit.Log(r.Context(), auth.Actor(r.Context()), auditActionDiscordBotConfig, auditTargetDiscordBot, discordBotSecretName, map[string]any{
		"applicationId":          saved.ApplicationID,
		"tokenUpdated":           botToken != "",
		"publicKeyUpdated":       pubKey != "",
		"interactionsConfigured": strings.TrimSpace(saved.PublicKey) != "",
		"reviewGuildId":          saved.ReviewGuildID,
		"reviewChannelId":        saved.ReviewChannelID,
		"allowEveryoneMentions":  saved.AllowEveryoneMentions,
	})

	gen := s.discordStatusCacheGen()
	botUser, guildCount, _, probeErr := s.probeDiscordBot(r.Context(), saved.BotToken, discordStatusProbeTimeout)
	if probeErr != nil {
		errMsg := discordErrorMessage(probeErr, saved.BotToken)
		s.setDiscordStatusCache(gen, botUser, 0, errMsg)
		writeJSON(w, http.StatusOK, s.buildDiscordBotStatusDTO(saved, botUser, nil, errMsg))
		return
	}
	s.setDiscordStatusCache(gen, botUser, guildCount, "")
	gc := guildCount
	writeJSON(w, http.StatusOK, s.buildDiscordBotStatusDTO(saved, botUser, &gc, ""))
}

// deleteDiscordBotConfig handles DELETE /api/discord/bot/config (admin).
func (s *Server) deleteDiscordBotConfig(w http.ResponseWriter, r *http.Request) {
	if err := s.vault.DeleteDiscordBot(r.Context()); err != nil {
		s.fail(w, r, err)
		return
	}
	s.invalidateDiscordStatusCache()
	_ = s.opts.Audit.Log(r.Context(), auth.Actor(r.Context()), auditActionDiscordBotDelete, auditTargetDiscordBot, discordBotSecretName, nil)
	noContent(w)
}

// testDiscordBot handles POST /api/discord/bot/test (admin).
func (s *Server) testDiscordBot(w http.ResponseWriter, r *http.Request) {
	cfg, err := s.vault.LoadDiscordBot(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if strings.TrimSpace(cfg.BotToken) == "" {
		s.fail(w, r, invalid("botToken", "Es ist kein Discord-Bot-Token konfiguriert."))
		return
	}
	gen := s.discordStatusCacheGen()
	botUser, guildCount, latencyMs, probeErr := s.probeDiscordBot(r.Context(), cfg.BotToken, discordAPITimeout)
	if probeErr != nil {
		errMsg := discordErrorMessage(probeErr, cfg.BotToken)
		s.setDiscordStatusCache(gen, botUser, 0, errMsg)
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":         false,
			"latencyMs":  latencyMs,
			"guildCount": 0,
			"message":    errMsg,
		})
		return
	}
	s.setDiscordStatusCache(gen, botUser, guildCount, "")
	name := botUser.Username
	if name == "" {
		name = botUser.GlobalName
	}
	msg := fmt.Sprintf("Bot „%s“ ist auf %d Server(n) verbunden.", name, guildCount)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":         true,
		"latencyMs":  latencyMs,
		"botUser":    botUser,
		"guildCount": guildCount,
		"message":    msg,
	})
}

// listDiscordBotGuilds handles GET /api/discord/bot/guilds (admin).
func (s *Server) listDiscordBotGuilds(w http.ResponseWriter, r *http.Request) {
	cfg, err := s.vault.LoadDiscordBot(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if strings.TrimSpace(cfg.BotToken) == "" {
		s.fail(w, r, invalid("botToken", "Es ist kein Discord-Bot-Token konfiguriert."))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), discordAPITimeout)
	defer cancel()
	guilds, err := s.discordBotClient(cfg.BotToken).ListGuilds(ctx)
	if err != nil {
		s.discordFail(w, r, err, cfg.BotToken)
		return
	}
	out := make([]discordGuildDTO, 0, len(guilds))
	for _, g := range guilds {
		out = append(out, discordGuildDTO{
			ID:          g.ID,
			Name:        g.Name,
			IconURL:     g.IconURL,
			Owner:       g.Owner,
			Permissions: g.Permissions,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"guilds": out})
}

// listDiscordGuildChannels handles GET /api/discord/bot/guilds/{guildId}/channels (admin).
func (s *Server) listDiscordGuildChannels(w http.ResponseWriter, r *http.Request) {
	guildID := strings.TrimSpace(r.PathValue("guildId"))
	if !isDiscordSnowflake(guildID) {
		s.fail(w, r, invalid("guildId", "Ungültige Discord-Server-ID."))
		return
	}
	cfg, err := s.vault.LoadDiscordBot(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if strings.TrimSpace(cfg.BotToken) == "" {
		s.fail(w, r, invalid("botToken", "Es ist kein Discord-Bot-Token konfiguriert."))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), discordAPITimeout)
	defer cancel()
	client := s.discordBotClient(cfg.BotToken)
	botUser, err := client.GetCurrentUser(ctx)
	if err != nil {
		s.discordFail(w, r, err, cfg.BotToken)
		return
	}
	channels, err := client.ListGuildChannelsWithPermissions(ctx, guildID, botUser.ID)
	if err != nil {
		s.discordFail(w, r, err, cfg.BotToken)
		return
	}
	out := make([]discordChannelDTO, 0, len(channels))
	for _, ch := range channels {
		var tags []discordForumTagDTO
		if len(ch.AvailableTags) > 0 {
			tags = make([]discordForumTagDTO, 0, len(ch.AvailableTags))
			for _, tag := range ch.AvailableTags {
				emoji := strings.TrimSpace(tag.EmojiName)
				if emoji == "" {
					emoji = strings.TrimSpace(tag.EmojiID)
				}
				tags = append(tags, discordForumTagDTO{
					ID:    tag.ID,
					Name:  tag.Name,
					Emoji: emoji,
				})
			}
		}
		missingPerms := ch.MissingPermissions
		if missingPerms == nil {
			missingPerms = []string{}
		}
		out = append(out, discordChannelDTO{
			ID:                 ch.ID,
			Name:               ch.Name,
			Type:               ch.Type,
			ParentName:         ch.ParentName,
			Topic:              ch.Topic,
			CanSend:            ch.CanSend,
			CanEmbed:           ch.CanEmbed,
			CanAttachFiles:     ch.CanAttachFiles,
			CanCreateThreads:   ch.CanCreateThreads,
			CanCrosspost:       ch.CanCrosspost,
			MissingPermissions: missingPerms,
			AvailableTags:      tags,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"channels": out})
}

type connectDiscordChannelInput struct {
	ChannelID          string   `json:"channelId"`
	ChannelName        string   `json:"channelName"`
	ChannelType        string   `json:"channelType"`
	UseEmbed           *bool    `json:"useEmbed"`
	AutoCrosspost      bool     `json:"autoCrosspost"`
	AutoThread         bool     `json:"autoThread"`
	ThreadNameTemplate string   `json:"threadNameTemplate"`
	ForumTagIDs        []string `json:"forumTagIds"`
	CTALabel           string   `json:"ctaLabel"`
}

// connectDiscordChannels handles POST /api/discord/bot/connect-channels (admin).
func (s *Server) connectDiscordChannels(w http.ResponseWriter, r *http.Request) {
	var in struct {
		GuildID   string                       `json:"guildId"`
		GuildName string                       `json:"guildName"`
		Channels  []connectDiscordChannelInput `json:"channels"`
	}
	if err := s.decode(w, r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	guildID := strings.TrimSpace(in.GuildID)
	if !isDiscordSnowflake(guildID) {
		s.fail(w, r, invalid("guildId", "Gib eine gültige Discord-Server-ID (nur Ziffern) an."))
		return
	}
	if len(in.Channels) == 0 {
		s.fail(w, r, invalid("channels", "Wähle mindestens einen Kanal aus."))
		return
	}
	if len(in.Channels) > discordMaxConnectChannels {
		s.fail(w, r, invalid("channels", fmt.Sprintf("Es können höchstens %d Kanäle auf einmal verbunden werden.", discordMaxConnectChannels)))
		return
	}
	cfg, err := s.vault.LoadDiscordBot(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if strings.TrimSpace(cfg.BotToken) == "" {
		s.fail(w, r, invalid("botToken", "Konfiguriere zuerst den zentralen Discord-Bot."))
		return
	}

	existingAccounts, err := s.st.ListPlatformAccounts(r.Context(), domain.PlatformDiscord)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	existingChannels := make(map[string]bool)
	for _, acc := range existingAccounts {
		var creds discord.Credentials
		rawCreds, err := s.vault.Credentials(&acc)
		if err != nil || json.Unmarshal(rawCreds, &creds) != nil {
			continue
		}
		if !strings.EqualFold(strings.TrimSpace(creds.Mode), discord.ModeBot) {
			continue
		}
		var st discord.Settings
		if json.Unmarshal(acc.Settings, &st) == nil {
			if cid := strings.TrimSpace(st.ChannelID); cid != "" {
				existingChannels[cid] = true
			}
		}
	}

	created := make([]domain.PlatformAccount, 0, len(in.Channels))
	skipped := make([]discordSkippedChannelDTO, 0)
	guildName := strings.TrimSpace(in.GuildName)
	if hasControlChar(guildName) {
		s.fail(w, r, invalid("guildName", "Ungültiger Servername."))
		return
	}
	credsJSON, _ := json.Marshal(discord.Credentials{
		Mode:         discord.ModeBot,
		UseGlobalBot: true,
	})

	type preparedDiscordChannel struct {
		channelID    string
		displayName  string
		settingsJSON json.RawMessage
	}
	prepared := make([]preparedDiscordChannel, 0, len(in.Channels))
	for i, ch := range in.Channels {
		channelID := strings.TrimSpace(ch.ChannelID)
		if !isDiscordSnowflake(channelID) {
			s.fail(w, r, invalid(fmt.Sprintf("channels[%d].channelId", i), "Ungültige Discord-Kanal-ID."))
			return
		}
		if existingChannels[channelID] {
			skipped = append(skipped, discordSkippedChannelDTO{
				ChannelID: channelID,
				Reason:    "Dieser Kanal ist bereits als Bot-Konto verbunden.",
			})
			continue
		}
		existingChannels[channelID] = true

		channelType := strings.ToLower(strings.TrimSpace(ch.ChannelType))
		switch channelType {
		case discord.ChannelTypeText, discord.ChannelTypeAnnouncement, discord.ChannelTypeForum:
		default:
			channelType = discord.ChannelTypeText
		}
		useEmbed := true
		if ch.UseEmbed != nil {
			useEmbed = *ch.UseEmbed
		}
		channelName := strings.TrimSpace(ch.ChannelName)
		if hasControlChar(channelName) {
			s.fail(w, r, invalid(fmt.Sprintf("channels[%d].channelName", i), "Ungültiger Kanalname."))
			return
		}
		threadTpl := strings.TrimSpace(ch.ThreadNameTemplate)
		if utf8.RuneCountInString(threadTpl) > 100 || hasControlChar(threadTpl) {
			s.fail(w, r, invalid(fmt.Sprintf("channels[%d].threadNameTemplate", i), "Die Thread-Namensvorlage darf höchstens 100 Zeichen lang sein."))
			return
		}
		cta := strings.TrimSpace(ch.CTALabel)
		if utf8.RuneCountInString(cta) > 80 || hasControlChar(cta) {
			s.fail(w, r, invalid(fmt.Sprintf("channels[%d].ctaLabel", i), "Der CTA-Button-Text darf höchstens 80 Zeichen lang sein."))
			return
		}
		forumTags, err := validateDiscordSnowflakeList(fmt.Sprintf("channels[%d].forumTagIds", i), ch.ForumTagIDs)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		displayName := buildDiscordAccountDisplayName(channelID, channelName, guildName)
		settingsJSON, err := json.Marshal(discord.Settings{
			GuildID:               guildID,
			GuildName:             guildName,
			ChannelID:             channelID,
			ChannelName:           channelName,
			ChannelType:           channelType,
			UseEmbed:              useEmbed,
			EmbedColor:            strings.TrimSpace(cfg.DefaultEmbedColor),
			AutoCrosspost:         ch.AutoCrosspost,
			AutoThread:            ch.AutoThread,
			ThreadNameTemplate:    threadTpl,
			ForumTagIDs:           normalizeDiscordIDs(forumTags),
			CTALabel:              cta,
			AllowEveryoneMentions: cfg.AllowEveryoneMentions,
		})
		if err != nil {
			s.fail(w, r, err)
			return
		}
		prepared = append(prepared, preparedDiscordChannel{
			channelID:    channelID,
			displayName:  displayName,
			settingsJSON: settingsJSON,
		})
	}

	for _, item := range prepared {
		acc := &domain.PlatformAccount{
			Platform:    domain.PlatformDiscord,
			DisplayName: item.displayName,
			Settings:    item.settingsJSON,
		}
		if err := s.vault.CreateAccount(r.Context(), acc, credsJSON); err != nil {
			s.fail(w, r, err)
			return
		}
		_ = s.opts.Audit.Log(r.Context(), auth.Actor(r.Context()), audit.ActionAccountCreate, audit.TargetAccount, acc.ID.String(), map[string]any{
			"platform":    acc.Platform,
			"displayName": acc.DisplayName,
			"method":      discord.ModeBot,
			"guildId":     guildID,
			"channelId":   item.channelID,
		})
		created = append(created, *acc)
	}

	writeJSON(w, http.StatusCreated, map[string]any{
		"accounts": created,
		"skipped":  skipped,
	})
}

func buildDiscordAccountDisplayName(channelID, channelName, guildName string) string {
	var name string
	switch {
	case channelName != "" && guildName != "":
		name = "#" + channelName + " (" + guildName + ")"
	case channelName != "":
		name = "#" + channelName
	default:
		name = channelID
	}
	if utf8.RuneCountInString(name) > 200 {
		return truncateRunes(name, 200)
	}
	return name
}

// syncDiscordCommands handles POST /api/discord/bot/commands/sync (admin).
func (s *Server) syncDiscordCommands(w http.ResponseWriter, r *http.Request) {
	var in struct {
		GuildID string `json:"guildId"`
	}
	if err := s.decode(w, r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	guildID := strings.TrimSpace(in.GuildID)
	if guildID != "" && !isDiscordSnowflake(guildID) {
		s.fail(w, r, invalid("guildId", "Gib eine gültige Discord-Server-ID (nur Ziffern) an."))
		return
	}
	cfg, err := s.vault.LoadDiscordBot(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if strings.TrimSpace(cfg.ApplicationID) == "" || strings.TrimSpace(cfg.BotToken) == "" {
		s.fail(w, r, invalid("botToken", "Konfiguriere zuerst den zentralen Discord-Bot."))
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), discordAPITimeout)
	defer cancel()
	client := s.discordBotClient(cfg.BotToken)
	scope, count, err := discordbot.SyncCommands(ctx, client, cfg.ApplicationID, guildID)
	if err != nil {
		s.discordFail(w, r, err, cfg.BotToken)
		return
	}
	syncedAt := s.now().Format(time.RFC3339)
	_ = s.vault.UpdateDiscordCommandsSyncedAt(r.Context(), syncedAt)

	_ = s.opts.Audit.Log(r.Context(), auth.Actor(r.Context()), auditActionDiscordCmdSync, auditTargetDiscordBot, discordBotSecretName, map[string]any{
		"scope":        scope,
		"guildId":      guildID,
		"commandCount": count,
	})
	msg := fmt.Sprintf("%d Slash-Command(s) wurden erfolgreich (%s) synchronisiert.", count, scope)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":           true,
		"scope":        scope,
		"commandCount": count,
		"syncedAt":     syncedAt,
		"message":      msg,
	})
}

// testDiscordChannelMessage handles POST /api/discord/bot/channels/{channelId}/test-message (admin).
func (s *Server) testDiscordChannelMessage(w http.ResponseWriter, r *http.Request) {
	channelID := strings.TrimSpace(r.PathValue("channelId"))
	if !isDiscordSnowflake(channelID) {
		s.fail(w, r, invalid("channelId", "Ungültige Discord-Kanal-ID."))
		return
	}
	cfg, err := s.vault.LoadDiscordBot(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if strings.TrimSpace(cfg.BotToken) == "" {
		s.fail(w, r, invalid("botToken", "Es ist kein Discord-Bot-Token konfiguriert."))
		return
	}

	payload := discord.MessagePayload{
		Embeds: []discord.Embed{
			{
				Title:       "ZenitCast Verbindungstest",
				Description: "Diese Testnachricht bestätigt, dass der Discord-Bot in diesem Kanal senden darf.",
				Color:       parseDiscordEmbedColorInt(cfg.DefaultEmbedColor),
				Timestamp:   s.now().Format(time.RFC3339),
				Footer:      &discord.EmbedFooter{Text: "ZenitCast"},
			},
		},
		AllowedMentions: &discord.AllowedMentions{Parse: []string{}},
	}

	start := time.Now()
	ctx, cancel := context.WithTimeout(r.Context(), discordAPITimeout)
	defer cancel()
	client := s.discordBotClient(cfg.BotToken)
	msg, err := client.CreateChannelMessage(ctx, channelID, payload, nil)
	latencyMs := time.Since(start).Milliseconds()
	if err != nil {
		s.discordFail(w, r, err, cfg.BotToken)
		return
	}
	guildID := strings.TrimSpace(msg.GuildID)
	if guildID == "" {
		if ch, cerr := client.GetChannel(ctx, channelID); cerr == nil {
			guildID = strings.TrimSpace(ch.GuildID)
		}
	}
	var messageURL string
	if isDiscordSnowflake(guildID) && isDiscordSnowflake(msg.ID) {
		messageURL = fmt.Sprintf("https://discord.com/channels/%s/%s/%s", guildID, channelID, msg.ID)
	}
	writeJSON(w, http.StatusOK, discordChannelTestResultDTO{
		OK:        true,
		MessageID: msg.ID,
		URL:       messageURL,
		LatencyMs: latencyMs,
		Message:   "Testnachricht wurde gesendet.",
	})
}

func mapToDiscordMessagePayload(m map[string]any) (discord.MessagePayload, error) {
	b, err := json.Marshal(m)
	if err != nil {
		return discord.MessagePayload{}, err
	}
	var payload discord.MessagePayload
	if err := json.Unmarshal(b, &payload); err != nil {
		return discord.MessagePayload{}, err
	}
	payload.AllowedMentions = &discord.AllowedMentions{Parse: []string{}}
	return payload, nil
}

// testDiscordReviewCard handles POST /api/discord/bot/review/test (admin).
func (s *Server) testDiscordReviewCard(w http.ResponseWriter, r *http.Request) {
	cfg, err := s.vault.LoadDiscordBot(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if strings.TrimSpace(cfg.BotToken) == "" {
		s.fail(w, r, invalid("botToken", "Es ist kein Discord-Bot-Token konfiguriert."))
		return
	}
	channelID := strings.TrimSpace(cfg.ReviewChannelID)
	if channelID == "" {
		s.fail(w, r, invalid("reviewChannelId", "Hinterlege zuerst eine Review-Kanal-ID."))
		return
	}
	if !isDiscordSnowflake(channelID) {
		s.fail(w, r, invalid("reviewChannelId", "Die konfigurierte Review-Kanal-ID ist ungültig."))
		return
	}

	draftID := uuid.New()
	var studioURL string
	if pub := strings.TrimRight(strings.TrimSpace(s.opts.PublicURL), "/"); pub != "" {
		studioURL = pub + "/review/" + draftID.String()
	}
	card := discordbot.ReviewCard{
		DraftID:   draftID,
		Platform:  "discord",
		Title:     "Test-Review-Karte",
		Excerpt:   "Diese interaktive Test-Karte bestätigt, dass Review-Benachrichtigungen und Aktions-Buttons im konfigurierten Kanal ankommen.",
		Author:    auth.Actor(r.Context()),
		StudioURL: studioURL,
	}
	rawPayload := discordbot.BuildReviewCardPayload(card, parseDiscordEmbedColorInt(cfg.DefaultEmbedColor))
	payload, err := mapToDiscordMessagePayload(rawPayload)
	if err != nil {
		s.fail(w, r, err)
		return
	}

	start := time.Now()
	ctx, cancel := context.WithTimeout(r.Context(), discordAPITimeout)
	defer cancel()
	client := s.discordBotClient(cfg.BotToken)
	msg, err := client.CreateChannelMessage(ctx, channelID, payload, nil)
	latencyMs := time.Since(start).Milliseconds()
	if err != nil {
		s.discordFail(w, r, err, cfg.BotToken)
		return
	}
	guildID := strings.TrimSpace(msg.GuildID)
	if guildID == "" {
		guildID = strings.TrimSpace(cfg.ReviewGuildID)
	}
	if guildID == "" {
		if ch, cerr := client.GetChannel(ctx, channelID); cerr == nil {
			guildID = strings.TrimSpace(ch.GuildID)
		}
	}
	var messageURL string
	if isDiscordSnowflake(guildID) && isDiscordSnowflake(msg.ID) {
		messageURL = fmt.Sprintf("https://discord.com/channels/%s/%s/%s", guildID, channelID, msg.ID)
	}

	_ = s.opts.Audit.Log(r.Context(), auth.Actor(r.Context()), auditActionDiscordReviewTest, auditTargetDiscordBot, discordBotSecretName, map[string]any{
		"channelId": channelID,
		"messageId": msg.ID,
		"latencyMs": latencyMs,
	})

	writeJSON(w, http.StatusOK, discordChannelTestResultDTO{
		OK:        true,
		MessageID: msg.ID,
		URL:       messageURL,
		LatencyMs: latencyMs,
		Message:   "Test-Review-Karte wurde gesendet.",
	})
}

// deleteDiscordChannelMessage handles DELETE /api/discord/bot/channels/{channelId}/messages/{messageId} (admin).
func (s *Server) deleteDiscordChannelMessage(w http.ResponseWriter, r *http.Request) {
	channelID := strings.TrimSpace(r.PathValue("channelId"))
	if !isDiscordSnowflake(channelID) {
		s.fail(w, r, invalid("channelId", "Ungültige Discord-Kanal-ID."))
		return
	}
	messageID := strings.TrimSpace(r.PathValue("messageId"))
	if !isDiscordSnowflake(messageID) {
		s.fail(w, r, invalid("messageId", "Ungültige Discord-Nachrichten-ID."))
		return
	}
	cfg, err := s.vault.LoadDiscordBot(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if strings.TrimSpace(cfg.BotToken) == "" {
		s.fail(w, r, invalid("botToken", "Es ist kein Discord-Bot-Token konfiguriert."))
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), discordAPITimeout)
	defer cancel()
	if err := s.discordBotClient(cfg.BotToken).DeleteMessage(ctx, channelID, messageID); err != nil {
		s.discordFail(w, r, err, cfg.BotToken)
		return
	}

	_ = s.opts.Audit.Log(r.Context(), auth.Actor(r.Context()), auditActionDiscordTestMsgDelete, auditTargetDiscordBot, channelID, map[string]any{
		"channelId": channelID,
		"messageId": messageID,
	})
	noContent(w)
}

// patchDiscordAccount handles PATCH /api/discord/bot/accounts/{id} (admin).
func (s *Server) patchDiscordAccount(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var in struct {
		DisplayName           *string   `json:"displayName"`
		UseEmbed              *bool     `json:"useEmbed"`
		EmbedColor            *string   `json:"embedColor"`
		AutoCrosspost         *bool     `json:"autoCrosspost"`
		AutoThread            *bool     `json:"autoThread"`
		ThreadNameTemplate    *string   `json:"threadNameTemplate"`
		ForumTagIDs           *[]string `json:"forumTagIds"`
		CTALabel              *string   `json:"ctaLabel"`
		AllowEveryoneMentions *bool     `json:"allowEveryoneMentions"`
	}
	if err := s.decode(w, r, &in); err != nil {
		s.fail(w, r, err)
		return
	}

	acc, err := s.st.GetPlatformAccount(r.Context(), id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if acc.Platform != domain.PlatformDiscord {
		s.fail(w, r, invalid("platform", "Dieses Konto ist kein Discord-Konto."))
		return
	}

	var st discord.Settings
	if len(acc.Settings) > 0 {
		if err := json.Unmarshal(acc.Settings, &st); err != nil {
			s.fail(w, r, err)
			return
		}
	}

	if in.DisplayName != nil {
		name := strings.TrimSpace(*in.DisplayName)
		if name == "" {
			s.fail(w, r, invalid("displayName", "Der Anzeigename darf nicht leer sein."))
			return
		}
		if utf8.RuneCountInString(name) > 200 || hasControlChar(name) {
			s.fail(w, r, invalid("displayName", "Der Anzeigename darf höchstens 200 Zeichen lang sein."))
			return
		}
		acc.DisplayName = name
	}
	if in.UseEmbed != nil {
		st.UseEmbed = *in.UseEmbed
	}
	if in.EmbedColor != nil {
		color, ok := normalizeDiscordEmbedColor(*in.EmbedColor)
		if !ok {
			s.fail(w, r, invalid("embedColor", "Die Embed-Farbe muss im Format #RRGGBB sein."))
			return
		}
		st.EmbedColor = color
	}
	if in.AutoCrosspost != nil {
		st.AutoCrosspost = *in.AutoCrosspost
	}
	if in.AutoThread != nil {
		st.AutoThread = *in.AutoThread
	}
	if in.ThreadNameTemplate != nil {
		tpl := strings.TrimSpace(*in.ThreadNameTemplate)
		if utf8.RuneCountInString(tpl) > 100 || hasControlChar(tpl) {
			s.fail(w, r, invalid("threadNameTemplate", "Die Thread-Namensvorlage darf höchstens 100 Zeichen lang sein."))
			return
		}
		st.ThreadNameTemplate = tpl
	}
	if in.ForumTagIDs != nil {
		tags, err := validateDiscordSnowflakeList("forumTagIds", *in.ForumTagIDs)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		st.ForumTagIDs = tags
	}
	if in.CTALabel != nil {
		cta := strings.TrimSpace(*in.CTALabel)
		if utf8.RuneCountInString(cta) > 80 || hasControlChar(cta) {
			s.fail(w, r, invalid("ctaLabel", "Der CTA-Button-Text darf höchstens 80 Zeichen lang sein."))
			return
		}
		st.CTALabel = cta
	}
	if in.AllowEveryoneMentions != nil {
		st.AllowEveryoneMentions = *in.AllowEveryoneMentions
	}

	settingsJSON, err := json.Marshal(st)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	acc.Settings = settingsJSON

	if err := s.st.UpdatePlatformAccount(r.Context(), acc); err != nil {
		s.fail(w, r, err)
		return
	}
	_ = s.opts.Audit.Log(r.Context(), auth.Actor(r.Context()), auditActionAccountSettingsUpdate, audit.TargetAccount, acc.ID.String(), map[string]any{
		"platform":              acc.Platform,
		"displayName":           acc.DisplayName,
		"useEmbed":              st.UseEmbed,
		"embedColor":            st.EmbedColor,
		"autoCrosspost":         st.AutoCrosspost,
		"autoThread":            st.AutoThread,
		"allowEveryoneMentions": st.AllowEveryoneMentions,
	})
	writeJSON(w, http.StatusOK, acc)
}

// discordInteractions handles POST /api/discord/interactions (public, CSRF-exempt).
func (s *Server) discordInteractions(w http.ResponseWriter, r *http.Request) {
	if !s.allowDiscordInteraction(w, r) {
		s.metrics.RecordDiscordInteraction("other", "rate_limited")
		return
	}
	if s.opts.DiscordBot == nil {
		s.metrics.RecordDiscordInteraction("other", "unavailable")
		writeErr(w, http.StatusServiceUnavailable, "unavailable", "Discord-Bot-Interaktionen sind auf dieser Instanz nicht verfügbar.", nil)
		return
	}
	kind := "other"
	if r.Body != nil && r.Method == http.MethodPost {
		origBody := r.Body
		raw, err := io.ReadAll(io.LimitReader(origBody, discordbot.MaxInteractionBodyBytes+1))
		if err != nil {
			r.Body = &replayReadCloser{buf: bytes.NewReader(raw), err: err, closer: origBody}
		} else {
			r.Body = &replayReadCloser{buf: bytes.NewReader(raw), closer: origBody}
			if int64(len(raw)) <= discordbot.MaxInteractionBodyBytes {
				var header struct {
					Type int `json:"type"`
				}
				if json.Unmarshal(raw, &header) == nil {
					kind = discordInteractionKindFromType(header.Type)
				}
			}
		}
	}
	rec := recorderOf(w)
	s.opts.DiscordBot.HandleInteraction(rec, r)
	s.metrics.RecordDiscordInteraction(kind, discordInteractionOutcomeFromStatus(rec.code()))
}

type replayReadCloser struct {
	buf    *bytes.Reader
	err    error
	closer io.Closer
}

func (r *replayReadCloser) Read(p []byte) (int, error) {
	if r.buf.Len() > 0 {
		return r.buf.Read(p)
	}
	if r.err != nil {
		return 0, r.err
	}
	return 0, io.EOF
}

func (r *replayReadCloser) Close() error {
	if r.closer != nil {
		return r.closer.Close()
	}
	return nil
}

func discordInteractionKindFromType(t int) string {
	switch t {
	case 1:
		return "ping"
	case 2:
		return "command"
	case 3:
		return "component"
	case 4:
		return "autocomplete"
	case 5:
		return "modal"
	default:
		return "other"
	}
}

func discordInteractionOutcomeFromStatus(code int) string {
	switch code {
	case http.StatusOK, http.StatusAccepted, http.StatusNoContent:
		return "ok"
	case http.StatusBadRequest, http.StatusRequestEntityTooLarge:
		return "invalid"
	case http.StatusUnauthorized:
		return "unauthorized"
	case http.StatusForbidden:
		return "forbidden"
	case http.StatusNotFound:
		return "not_found"
	case http.StatusConflict:
		return "conflict"
	case http.StatusTooManyRequests:
		return "rate_limited"
	case http.StatusServiceUnavailable:
		return "unavailable"
	default:
		return "error"
	}
}

// --- discordbot.Service adapter ---------------------------------------------

// DiscordBotServiceDeps bundles dependencies for NewDiscordBotService.
type DiscordBotServiceDeps struct {
	Store       *store.Store
	Vault       *Vault
	Settings    *settings.Service
	Review      *review.Service
	Audit       *audit.Logger
	QueueLister discordbot.ReviewQueueLister
	Community   discordbot.CommunityProvider
	Logger      *slog.Logger
	PublicURL   string
	BaseURL     string
	Now         func() time.Time
	AllowAny    bool
}

// NewDiscordBotService constructs a discordbot.Service backed by ZenitCast's
// Vault, Store, Settings, Review, Audit, and Discord BotClient.
func NewDiscordBotService(deps DiscordBotServiceDeps) *discordbot.Service {
	nowFn := deps.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	adapter := &discordBotAdapter{
		st:        deps.Store,
		vault:     deps.Vault,
		settings:  deps.Settings,
		review:    deps.Review,
		audit:     deps.Audit,
		publicURL: strings.TrimRight(strings.TrimSpace(deps.PublicURL), "/"),
		baseURL:   strings.TrimSpace(deps.BaseURL),
		allowAny:  deps.AllowAny,
		now:       nowFn,
	}
	return discordbot.NewService(discordbot.ServiceOptions{
		Config:      adapter,
		Status:      adapter,
		Upcoming:    adapter,
		Ideas:       adapter,
		Reviewer:    adapter,
		Audit:       adapter,
		Poster:      adapter,
		QueueLister: deps.QueueLister,
		Community:   deps.Community,
		Logger:      deps.Logger,
		PublicURL:   adapter.publicURL,
		Now:         nowFn,
	})
}

type discordBotAdapter struct {
	st        *store.Store
	vault     *Vault
	settings  *settings.Service
	review    *review.Service
	audit     *audit.Logger
	publicURL string
	baseURL   string
	allowAny  bool
	now       func() time.Time
}

func (a *discordBotAdapter) DiscordBotSettings(ctx context.Context) (discordbot.RuntimeConfig, error) {
	if a.vault == nil {
		return discordbot.RuntimeConfig{}, errors.New("discord vault is nil")
	}
	cfg, err := a.vault.LoadDiscordBot(ctx)
	if err != nil {
		return discordbot.RuntimeConfig{}, err
	}
	return discordbot.RuntimeConfig{
		ApplicationID:         cfg.ApplicationID,
		PublicKey:             cfg.PublicKey,
		BotToken:              cfg.BotToken,
		ReviewGuildID:         cfg.ReviewGuildID,
		ReviewChannelID:       cfg.ReviewChannelID,
		AllowedRoleIDs:        cfg.AllowedRoleIDs,
		AllowedUserIDs:        cfg.AllowedUserIDs,
		DefaultEmbedColor:     cfg.DefaultEmbedColor,
		AllowEveryoneMentions: cfg.AllowEveryoneMentions,
	}, nil
}

func (a *discordBotAdapter) QueueStatus(ctx context.Context) (discordbot.StatusSummary, error) {
	if a.st == nil {
		return discordbot.StatusSummary{}, errors.New("store is nil")
	}
	counts, err := a.st.DashboardCounts(ctx, a.now().UTC())
	if err != nil {
		return discordbot.StatusSummary{}, err
	}
	autopilotEnabled := false
	if a.settings != nil {
		autopilotEnabled = a.settings.Media().Autopilot.Enabled
	}
	return discordbot.StatusSummary{
		PendingIdeas:     counts.NewIdeas,
		InReviewDrafts:   counts.PendingReview,
		ScheduledPosts:   counts.Scheduled,
		AutopilotEnabled: autopilotEnabled,
	}, nil
}

func (a *discordBotAdapter) UpcomingPosts(ctx context.Context, limit int) ([]discordbot.UpcomingPost, error) {
	if a.st == nil {
		return nil, errors.New("store is nil")
	}
	if limit <= 0 {
		limit = 5
	}
	entries, err := a.st.ListScheduleEntries(ctx, store.ScheduleFilter{
		From:     a.now().UTC().Add(-time.Hour),
		Statuses: []domain.ScheduleStatus{domain.SchedulePlanned, domain.ScheduleDue},
		Limit:    limit,
	})
	if err != nil {
		return nil, err
	}
	out := make([]discordbot.UpcomingPost, 0, len(entries))
	for _, e := range entries {
		excerpt := strings.TrimSpace(e.Draft.Text)
		if utf8.RuneCountInString(excerpt) > 120 {
			excerpt = truncateRunes(excerpt, 120)
		}
		out = append(out, discordbot.UpcomingPost{
			ID:          e.ID.String(),
			Platform:    e.Draft.Platform,
			Excerpt:     excerpt,
			ScheduledAt: e.PlannedAt,
		})
	}
	return out, nil
}

func (a *discordBotAdapter) CreateIdeaFromDiscord(ctx context.Context, title, actor string) (string, error) {
	if a.st == nil {
		return "", errors.New("store is nil")
	}
	idea := &domain.Idea{
		Title:     strings.TrimSpace(title),
		Notes:     "Erstellt über Discord.",
		Status:    domain.IdeaNew,
		Origin:    domain.OriginManual,
		CreatedBy: actor,
	}
	if err := a.st.CreateIdea(ctx, idea); err != nil {
		return "", err
	}
	return idea.ID.String(), nil
}

func (a *discordBotAdapter) ApproveDraftFromDiscord(ctx context.Context, draftID uuid.UUID, actor string) error {
	if a.review == nil {
		return errors.New("review service is nil")
	}
	_, err := a.review.Approve(ctx, draftID, actor, "Über Discord freigegeben.")
	return err
}

func (a *discordBotAdapter) RejectDraftFromDiscord(ctx context.Context, draftID uuid.UUID, reason, actor string) error {
	if a.review == nil {
		return errors.New("review service is nil")
	}
	_, err := a.review.Reject(ctx, draftID, actor, reason)
	return err
}

func (a *discordBotAdapter) LogDiscordAction(ctx context.Context, actor, action, targetType, targetID string, details map[string]any) {
	if a.audit == nil {
		return
	}
	_ = a.audit.Log(ctx, actor, action, targetType, targetID, details)
}

func (a *discordBotAdapter) PostReviewCard(ctx context.Context, channelID string, card discordbot.ReviewCard) error {
	if a.vault == nil {
		return errors.New("discord vault is nil")
	}
	cfg, err := a.vault.LoadDiscordBot(ctx)
	if err != nil {
		return err
	}
	token := strings.TrimSpace(cfg.BotToken)
	if token == "" {
		return errors.New("discord bot token not configured")
	}
	title := strings.TrimSpace(card.Title)
	if title == "" {
		title = "Entwurf zur Freigabe"
	}
	embed := discord.Embed{
		Title:       truncateRunes(title, 256),
		Description: truncateRunes(strings.TrimSpace(card.Excerpt), 4096),
		Color:       parseDiscordEmbedColorInt(cfg.DefaultEmbedColor),
		Footer:      &discord.EmbedFooter{Text: "ZenitCast Review"},
	}
	buttons := []discord.ButtonComponent{
		{
			Type:     2,
			Style:    3,
			Label:    "Freigeben",
			CustomID: "zc_review:approve:" + card.DraftID.String(),
		},
		{
			Type:     2,
			Style:    4,
			Label:    "Ablehnen",
			CustomID: "zc_review:reject:" + card.DraftID.String(),
		},
	}
	studioURL := strings.TrimSpace(card.StudioURL)
	if u, err := url.Parse(studioURL); err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != "" {
		embed.URL = studioURL
		buttons = append(buttons, discord.ButtonComponent{
			Type:  2,
			Style: 5,
			Label: "Im Studio öffnen",
			URL:   studioURL,
		})
	}
	payload := discord.MessagePayload{
		Embeds:          []discord.Embed{embed},
		Components:      []discord.ActionRowComponent{{Type: 1, Components: buttons}},
		AllowedMentions: &discord.AllowedMentions{Parse: []string{}},
	}
	client := discord.NewBotClient(discord.BotClientOptions{
		Token:        token,
		BaseURL:      a.baseURL,
		AllowAnyHost: a.allowAny,
	})
	pctx, cancel := context.WithTimeout(ctx, discordAPITimeout)
	defer cancel()
	_, err = client.CreateChannelMessage(pctx, channelID, payload, nil)
	return err
}
