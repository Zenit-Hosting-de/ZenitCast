package discord

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
)

// messageFlagCrossposted is Discord's MESSAGE_FLAG_CROSSPOSTED bit (1 << 0).
const messageFlagCrossposted = 1 << 0

// FetchMetrics reads engagement metrics for a published Discord message using
// the Bot REST API. Webhook-mode accounts cannot read messages and return
// (nil, nil) without making any HTTP requests.
func (c *Connector) FetchMetrics(ctx context.Context, acc publish.Account, externalID string) (*publish.Metrics, error) {
	token, st, isBot, err := c.resolveBot(ctx, acc)
	if err != nil {
		return nil, err
	}
	if !isBot {
		return nil, nil
	}
	channelID := strings.TrimSpace(st.ChannelID)
	messageID := strings.TrimSpace(externalID)
	if messageID == "" {
		return nil, nil
	}
	if strings.EqualFold(strings.TrimSpace(st.ChannelType), ChannelTypeForum) {
		if tid, mid, ok := strings.Cut(messageID, ":"); ok {
			tid = strings.TrimSpace(tid)
			mid = strings.TrimSpace(mid)
			if tid == "" || mid == "" {
				return nil, nil
			}
			channelID = tid
			messageID = mid
		} else {
			channelID = messageID
		}
		if validateSnowflake(channelID) != nil || validateSnowflake(messageID) != nil {
			return nil, publish.Permanent(publish.CodeNotFound, "Ungültige Discord-Nachrichten-ID.", nil)
		}
	} else {
		if validateSnowflake(messageID) != nil {
			return nil, publish.Permanent(publish.CodeNotFound, "Ungültige Discord-Nachrichten-ID.", nil)
		}
		if channelID == "" {
			return nil, nil
		}
	}
	msg, err := c.botClient(token).GetMessage(ctx, channelID, messageID)
	if err != nil {
		return nil, err
	}

	var likes int64
	for _, r := range msg.Reactions {
		if r.Count > 0 {
			likes += int64(r.Count)
		}
	}
	var comments *int64
	if msg.Thread != nil {
		v := int64(msg.Thread.MessageCount)
		if v < 0 {
			v = 0
		}
		comments = &v
	}
	crossposted := (msg.Flags & messageFlagCrossposted) != 0

	raw := map[string]any{
		"reactions":   likes,
		"crossposted": crossposted,
	}
	if comments != nil {
		raw["thread_messages"] = *comments
	}
	rawBytes, err := json.Marshal(raw)
	if err != nil {
		return nil, err
	}
	return &publish.Metrics{
		Likes:    &likes,
		Comments: comments,
		Raw:      rawBytes,
	}, nil
}
