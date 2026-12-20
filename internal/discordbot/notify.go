package discordbot

import (
	"context"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
)

const defaultEmbedColor = 0x5865F2

// ReviewCard holds the data rendered on a Discord draft review card.
type ReviewCard struct {
	DraftID   uuid.UUID
	Platform  string
	Title     string
	Excerpt   string
	Author    string
	StudioURL string
}

// ReviewCardPoster posts review cards to a Discord channel.
// Keeping this interface narrow avoids coupling internal/discordbot to internal/publish/discord.
type ReviewCardPoster interface {
	PostReviewCard(ctx context.Context, channelID string, card ReviewCard) error
}

// NotifyDraftReady sends an optional review notification card for a draft that is ready
// for review. It is strictly best-effort: it logs warnings on failure, never panics, and
// never logs the bot token.
func (s *Service) NotifyDraftReady(ctx context.Context, card ReviewCard) {
	if s == nil || s.poster == nil || s.config == nil || card.DraftID == uuid.Nil {
		return
	}
	defer func() {
		if r := recover(); r != nil {
			s.log().Warn("discord bot: panic while posting review card")
		}
	}()

	cfg, err := s.config.DiscordBotSettings(ctx)
	if err != nil {
		s.log().Warn("discord bot: failed to load config for review notification")
		return
	}
	botToken := strings.TrimSpace(cfg.BotToken)
	channelID := strings.TrimSpace(cfg.ReviewChannelID)
	if botToken == "" || channelID == "" {
		return
	}
	if err := s.poster.PostReviewCard(ctx, channelID, card); err != nil {
		s.log().Warn("discord bot: failed to post review card",
			"draft_id", card.DraftID.String(),
			"channel_id", channelID,
			"error", redactConfigSecrets(err.Error(), cfg),
		)
	}
}

// BuildReviewCardPayload builds the Discord REST message JSON payload containing a review
// embed and Approve/Reject action buttons (plus an optional Studio link button when StudioURL
// is a valid http:// or https:// URL).
func BuildReviewCardPayload(card ReviewCard, embedColor int) map[string]any {
	if embedColor <= 0 || embedColor > 0xFFFFFF {
		embedColor = defaultEmbedColor
	}

	title := truncateRunes(strings.TrimSpace(card.Title), 256)
	if title == "" {
		title = "Entwurf zur Freigabe"
	}

	const (
		maxReviewEmbedTotal = 6000
		reviewFooterText    = "ZenitCast Review"
	)
	embed := map[string]any{
		"title":     title,
		"color":     embedColor,
		"timestamp": time.Now().UTC().Format(time.RFC3339),
		"footer":    map[string]string{"text": reviewFooterText},
	}

	used := utf8.RuneCountInString(title) + utf8.RuneCountInString(reviewFooterText)
	fields := make([]map[string]any, 0, 2)
	if platform := truncateRunes(strings.TrimSpace(card.Platform), 1024); platform != "" {
		used += utf8.RuneCountInString("Plattform") + utf8.RuneCountInString(platform)
		fields = append(fields, map[string]any{"name": "Plattform", "value": platform, "inline": true})
	}
	if author := truncateRunes(strings.TrimSpace(card.Author), 1024); author != "" {
		used += utf8.RuneCountInString("Autor") + utf8.RuneCountInString(author)
		fields = append(fields, map[string]any{"name": "Autor", "value": author, "inline": true})
	}
	if len(fields) > 0 {
		embed["fields"] = fields
	}

	if maxExcerpt := min(4096, maxReviewEmbedTotal-used); maxExcerpt > 0 {
		if excerpt := truncateRunes(strings.TrimSpace(card.Excerpt), maxExcerpt); excerpt != "" {
			embed["description"] = excerpt
		}
	}

	validStudioURL := isValidHTTPURL(card.StudioURL)
	if validStudioURL {
		embed["url"] = strings.TrimSpace(card.StudioURL)
	}

	components := []map[string]any{
		{
			"type":      2,
			"style":     3,
			"label":     "Freigeben",
			"custom_id": customIDApprovePrefix + card.DraftID.String(),
		},
		{
			"type":      2,
			"style":     4,
			"label":     "Ablehnen",
			"custom_id": customIDRejectPrefix + card.DraftID.String(),
		},
	}
	if validStudioURL {
		components = append(components, map[string]any{
			"type":  2,
			"style": 5,
			"label": "Im Studio öffnen",
			"url":   strings.TrimSpace(card.StudioURL),
		})
	}

	return map[string]any{
		"embeds": []map[string]any{embed},
		"components": []map[string]any{
			{
				"type":       1,
				"components": components,
			},
		},
		"allowed_mentions": map[string]any{"parse": []string{}},
	}
}

func isValidHTTPURL(raw string) bool {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return false
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return false
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return false
	}
	return u.Host != ""
}

func parseEmbedColor(hexStr string) int {
	trimmed := strings.TrimPrefix(strings.TrimSpace(hexStr), "#")
	if len(trimmed) != 6 {
		return defaultEmbedColor
	}
	val, err := strconv.ParseUint(trimmed, 16, 32)
	if err != nil || val == 0 {
		return defaultEmbedColor
	}
	return int(val)
}
