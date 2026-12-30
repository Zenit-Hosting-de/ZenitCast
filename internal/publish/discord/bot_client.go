package discord

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"net/url"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
)

// DefaultAPIBaseURL is the default Discord REST v10 API base URL.
const DefaultAPIBaseURL = "https://discord.com/api/v10"

const (
	maxRateLimitRetries   = 2
	maxInlineRetryWait    = 10 * time.Second
	maxSnowflakeLen       = 32
	maxAttachmentFilename = 120
)

// BotClientOptions configures NewBotClient.
type BotClientOptions struct {
	Token        string
	HTTP         *publish.HTTP
	BaseURL      string
	AllowAnyHost bool
}

// BotClient is a Discord REST v10 client backed by publish.HTTP (address guard,
// timeouts, response size limits, status classification, and secret redaction).
type BotClient struct {
	token        string
	http         *publish.HTTP
	baseURL      string
	allowAnyHost bool
}

type globalRateLimitKey struct{}

type globalRateLimitState struct {
	global atomic.Bool
}

type botRateLimitTransport struct {
	base         http.RoundTripper
	maxBodyBytes int64
}

func (t botRateLimitTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := t.base.RoundTrip(req)
	if err != nil || resp == nil || resp.StatusCode != http.StatusTooManyRequests {
		return resp, err
	}
	state, ok := req.Context().Value(globalRateLimitKey{}).(*globalRateLimitState)
	if !ok || state == nil {
		return resp, nil
	}
	if strings.EqualFold(strings.TrimSpace(resp.Header.Get("X-RateLimit-Global")), "true") {
		state.global.Store(true)
		return resp, nil
	}
	if resp.Body == nil {
		return resp, nil
	}
	limit := t.maxBodyBytes
	if limit <= 0 {
		limit = 1 << 20
	}
	body, rerr := io.ReadAll(io.LimitReader(resp.Body, limit))
	_ = resp.Body.Close()
	if rerr != nil {
		resp.Body = http.NoBody
		return resp, nil
	}
	resp.Body = io.NopCloser(bytes.NewReader(body))
	var rl struct {
		Global bool `json:"global"`
	}
	if json.Unmarshal(body, &rl) == nil && rl.Global {
		state.global.Store(true)
	}
	return resp, nil
}

func wrapBotHTTP(h *publish.HTTP) *publish.HTTP {
	opts := h.Options()
	if _, already := opts.Transport.(botRateLimitTransport); already {
		return h
	}
	base := opts.Transport
	if base == nil {
		base = publish.NewTransport(opts)
	}
	opts.Transport = botRateLimitTransport{base: base, maxBodyBytes: opts.MaxBodyBytes}
	return publish.NewHTTP(opts)
}

// NewBotClient returns a BotClient configured with o.
func NewBotClient(o BotClientOptions) *BotClient {
	if o.HTTP == nil {
		if o.AllowAnyHost {
			o.HTTP = publish.NewHTTP(publish.HTTPOptions{AllowInternalAddresses: true})
		} else {
			o.HTTP = publish.DefaultHTTP()
		}
	}
	baseURL := strings.TrimSpace(o.BaseURL)
	if baseURL == "" {
		baseURL = DefaultAPIBaseURL
	}
	return &BotClient{
		token:        strings.TrimSpace(o.Token),
		http:         wrapBotHTTP(o.HTTP),
		baseURL:      strings.TrimRight(baseURL, "/"),
		allowAnyHost: o.AllowAnyHost,
	}
}

// BotUser represents a Discord user returned by GET /users/@me.
type BotUser struct {
	ID         string `json:"id"`
	Username   string `json:"username"`
	GlobalName string `json:"global_name,omitempty"`
	Avatar     string `json:"avatar,omitempty"`
	AvatarURL  string `json:"avatarUrl,omitempty"`
}

// Guild represents a Discord guild returned by GET /users/@me/guilds.
type Guild struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Icon        string `json:"icon,omitempty"`
	IconURL     string `json:"iconUrl,omitempty"`
	Owner       bool   `json:"owner,omitempty"`
	Permissions string `json:"permissions,omitempty"`
}

// ForumTag represents an available tag on a Discord forum channel.
type ForumTag struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	EmojiName string `json:"emoji_name,omitempty"`
	EmojiID   string `json:"emoji_id,omitempty"`
}

// PermissionOverwrite represents a channel role (Type 0) or member (Type 1) permission overwrite.
type PermissionOverwrite struct {
	ID    string `json:"id"`
	Type  int    `json:"type"`
	Allow string `json:"allow"`
	Deny  string `json:"deny"`
}

// RawChannel is a Discord channel object returned by the REST API.
type RawChannel struct {
	ID                   string                `json:"id"`
	GuildID              string                `json:"guild_id,omitempty"`
	Name                 string                `json:"name"`
	ParentID             string                `json:"parent_id,omitempty"`
	Topic                string                `json:"topic,omitempty"`
	Type                 int                   `json:"type"`
	PermissionOverwrites []PermissionOverwrite `json:"permission_overwrites,omitempty"`
	AvailableTags        []ForumTag            `json:"available_tags,omitempty"`
}

// ChannelInfo is a filtered, permission-annotated channel summary for the UI/API.
type ChannelInfo struct {
	ID                 string     `json:"id"`
	Name               string     `json:"name"`
	Type               string     `json:"type"`
	ParentName         string     `json:"parentName,omitempty"`
	Topic              string     `json:"topic,omitempty"`
	CanSend            bool       `json:"canSend"`
	CanEmbed           bool       `json:"canEmbed"`
	CanAttachFiles     bool       `json:"canAttachFiles"`
	CanCreateThreads   bool       `json:"canCreateThreads"`
	CanCrosspost       bool       `json:"canCrosspost"`
	MissingPermissions []string   `json:"missingPermissions,omitempty"`
	AvailableTags      []ForumTag `json:"availableTags,omitempty"`
}

// GuildRole represents a role returned by GET /guilds/{guildID}/roles.
type GuildRole struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Permissions string `json:"permissions"`
}

// GuildMember represents a member returned by GET /guilds/{guildID}/members/{userID}.
type GuildMember struct {
	Roles []string `json:"roles"`
}

// MessageAttachment describes an uploaded attachment inside payload_json (id matches files[id]).
type MessageAttachment struct {
	ID          int    `json:"id"`
	Filename    string `json:"filename"`
	Description string `json:"description,omitempty"`
}

// EmbedFooter represents the footer of a Discord embed.
type EmbedFooter struct {
	Text string `json:"text"`
}

// EmbedImage represents the image object of a Discord embed.
type EmbedImage struct {
	URL string `json:"url"`
}

// EmbedField represents a name/value field inside a Discord embed.
type EmbedField struct {
	Name   string `json:"name"`
	Value  string `json:"value"`
	Inline bool   `json:"inline,omitempty"`
}

// Embed represents a Discord rich embed object.
type Embed struct {
	Title       string       `json:"title,omitempty"`
	Description string       `json:"description,omitempty"`
	URL         string       `json:"url,omitempty"`
	Timestamp   string       `json:"timestamp,omitempty"`
	Color       int          `json:"color,omitempty"`
	Footer      *EmbedFooter `json:"footer,omitempty"`
	Image       *EmbedImage  `json:"image,omitempty"`
	Fields      []EmbedField `json:"fields,omitempty"`
}

// ButtonComponent represents a Discord button message component.
type ButtonComponent struct {
	Type     int    `json:"type"`
	Style    int    `json:"style"`
	Label    string `json:"label,omitempty"`
	URL      string `json:"url,omitempty"`
	CustomID string `json:"custom_id,omitempty"`
	Disabled bool   `json:"disabled,omitempty"`
}

// ActionRowComponent represents a Discord action row component container.
type ActionRowComponent struct {
	Type       int               `json:"type"`
	Components []ButtonComponent `json:"components"`
}

// AllowedMentions controls which mentions Discord resolves.
// Parse intentionally omits omitempty so []string{} serializes as [].
type AllowedMentions struct {
	Parse []string `json:"parse"`
}

// MessagePayload is the JSON payload for creating or editing a Discord message.
type MessagePayload struct {
	Content         string               `json:"content,omitempty"`
	Embeds          []Embed              `json:"embeds,omitempty"`
	Components      []ActionRowComponent `json:"components,omitempty"`
	Attachments     []MessageAttachment  `json:"attachments,omitempty"`
	AllowedMentions *AllowedMentions     `json:"allowed_mentions,omitempty"`
	Flags           int                  `json:"flags,omitempty"`
}

// UploadFile is a binary file attachment uploaded via multipart/form-data.
type UploadFile struct {
	Filename    string
	ContentType string
	Data        []byte
}

// Reaction represents a reaction summary on a Discord message.
type Reaction struct {
	Count int `json:"count"`
}

// ThreadInfo summarizes a Discord thread attached to or created from a message.
type ThreadInfo struct {
	ID           string `json:"id"`
	MessageCount int    `json:"message_count,omitempty"`
}

// Message represents a Discord message returned by the REST API.
type Message struct {
	ID        string      `json:"id"`
	ChannelID string      `json:"channel_id,omitempty"`
	GuildID   string      `json:"guild_id,omitempty"`
	Content   string      `json:"content,omitempty"`
	Flags     int         `json:"flags,omitempty"`
	Reactions []Reaction  `json:"reactions,omitempty"`
	Thread    *ThreadInfo `json:"thread,omitempty"`
}

// DMChannel represents a Discord direct message channel returned by POST /users/@me/channels.
type DMChannel struct {
	ID string `json:"id"`
}

// BuildInviteURL returns the least-privilege Discord OAuth2 bot invite URL for applicationID.
// When includeCrosspost is true, MANAGE_MESSAGES is added so the bot can crosspost announcement messages.
func BuildInviteURL(applicationID string, includeCrosspost bool) string {
	perms := PermViewChannel |
		PermSendMessages |
		PermSendMessagesInThreads |
		PermCreatePublicThreads |
		PermEmbedLinks |
		PermAttachFiles |
		PermReadMessageHistory |
		PermAddReactions
	if includeCrosspost {
		perms |= PermManageMessages
	}
	return fmt.Sprintf(
		"https://discord.com/oauth2/authorize?client_id=%s&scope=bot%%20applications.commands&permissions=%s",
		url.QueryEscape(strings.TrimSpace(applicationID)),
		strconv.FormatUint(perms, 10),
	)
}

// GetCurrentUser fetches the authenticated bot user (GET /users/@me).
func (c *BotClient) GetCurrentUser(ctx context.Context) (BotUser, error) {
	var user BotUser
	if err := c.doJSON(ctx, http.MethodGet, "/users/@me", nil, &user); err != nil {
		return BotUser{}, err
	}
	if user.Avatar != "" && validateSnowflake(user.ID) == nil && isSafeCDNHash(user.Avatar) {
		user.AvatarURL = fmt.Sprintf("https://cdn.discordapp.com/avatars/%s/%s.png", user.ID, user.Avatar)
	}
	return user, nil
}

// ListGuilds lists the guilds the bot belongs to (GET /users/@me/guilds).
func (c *BotClient) ListGuilds(ctx context.Context) ([]Guild, error) {
	var guilds []Guild
	if err := c.doJSON(ctx, http.MethodGet, "/users/@me/guilds", nil, &guilds); err != nil {
		return nil, err
	}
	for i := range guilds {
		if guilds[i].Icon != "" && validateSnowflake(guilds[i].ID) == nil && isSafeCDNHash(guilds[i].Icon) {
			guilds[i].IconURL = fmt.Sprintf("https://cdn.discordapp.com/icons/%s/%s.png", guilds[i].ID, guilds[i].Icon)
		}
	}
	return guilds, nil
}

// ListGuildChannels lists all channels in a guild (GET /guilds/{guildID}/channels).
func (c *BotClient) ListGuildChannels(ctx context.Context, guildID string) ([]RawChannel, error) {
	if err := validateSnowflake(guildID); err != nil {
		return nil, err
	}
	var channels []RawChannel
	if err := c.doJSON(ctx, http.MethodGet, "/guilds/"+guildID+"/channels", nil, &channels); err != nil {
		return nil, err
	}
	return channels, nil
}

// ListGuildRoles lists all roles in a guild (GET /guilds/{guildID}/roles).
func (c *BotClient) ListGuildRoles(ctx context.Context, guildID string) ([]GuildRole, error) {
	if err := validateSnowflake(guildID); err != nil {
		return nil, err
	}
	var roles []GuildRole
	if err := c.doJSON(ctx, http.MethodGet, "/guilds/"+guildID+"/roles", nil, &roles); err != nil {
		return nil, err
	}
	return roles, nil
}

// GetGuildMember fetches a guild member (GET /guilds/{guildID}/members/{userID}).
func (c *BotClient) GetGuildMember(ctx context.Context, guildID, userID string) (GuildMember, error) {
	if err := validateSnowflake(guildID); err != nil {
		return GuildMember{}, err
	}
	if err := validateSnowflake(userID); err != nil {
		return GuildMember{}, err
	}
	var member GuildMember
	if err := c.doJSON(ctx, http.MethodGet, "/guilds/"+guildID+"/members/"+userID, nil, &member); err != nil {
		return GuildMember{}, err
	}
	return member, nil
}

// ListGuildChannelsWithPermissions fetches guild channels, roles, and the bot member,
// resolves category ParentName from type 4 channels, filters to text (0), announcement (5),
// and forum (15) channels, and computes effective permissions for each channel.
func (c *BotClient) ListGuildChannelsWithPermissions(ctx context.Context, guildID, botUserID string) ([]ChannelInfo, error) {
	if err := validateSnowflake(guildID); err != nil {
		return nil, err
	}
	if err := validateSnowflake(botUserID); err != nil {
		return nil, err
	}
	channels, err := c.ListGuildChannels(ctx, guildID)
	if err != nil {
		return nil, err
	}
	roles, err := c.ListGuildRoles(ctx, guildID)
	if err != nil {
		return nil, err
	}
	member, err := c.GetGuildMember(ctx, guildID, botUserID)
	if err != nil {
		return nil, err
	}

	parentNames := make(map[string]string)
	for _, ch := range channels {
		if ch.Type == discordChannelTypeCategory && ch.ID != "" {
			parentNames[ch.ID] = ch.Name
		}
	}

	out := make([]ChannelInfo, 0, len(channels))
	for _, ch := range channels {
		typeName, ok := channelTypeName(ch.Type)
		if !ok {
			continue
		}
		perms := ComputeChannelPermissions(guildID, botUserID, member.Roles, roles, ch)
		out = append(out, ChannelInfo{
			ID:                 ch.ID,
			Name:               ch.Name,
			Type:               typeName,
			ParentName:         parentNames[ch.ParentID],
			Topic:              ch.Topic,
			CanSend:            perms.CanSend,
			CanEmbed:           perms.CanEmbed,
			CanAttachFiles:     perms.CanAttachFiles,
			CanCreateThreads:   perms.CanCreateThreads,
			CanCrosspost:       perms.CanCrosspost,
			MissingPermissions: perms.MissingPermissions(typeName),
			AvailableTags:      ch.AvailableTags,
		})
	}
	return out, nil
}

// GetChannel fetches a single channel (GET /channels/{channelID}).
func (c *BotClient) GetChannel(ctx context.Context, channelID string) (RawChannel, error) {
	if err := validateSnowflake(channelID); err != nil {
		return RawChannel{}, err
	}
	var ch RawChannel
	if err := c.doJSON(ctx, http.MethodGet, "/channels/"+channelID, nil, &ch); err != nil {
		return RawChannel{}, err
	}
	return ch, nil
}

// CreateChannelMessage posts a message to a channel (POST /channels/{channelID}/messages).
// Non-idempotent POST requests are never retried on 429; the caller receives the *publish.Error.
func (c *BotClient) CreateChannelMessage(ctx context.Context, channelID string, payload MessagePayload, files []UploadFile) (Message, error) {
	if err := validateSnowflake(channelID); err != nil {
		return Message{}, err
	}
	var msg Message
	if err := c.doMessageRequest(ctx, http.MethodPost, "/channels/"+channelID+"/messages", payload, files, &msg); err != nil {
		return Message{}, err
	}
	return msg, nil
}

// CreateForumThread creates a new post (thread) in a forum channel (POST /channels/{forumChannelID}/threads).
// Non-idempotent POST requests are never retried on 429; the caller receives the *publish.Error.
func (c *BotClient) CreateForumThread(ctx context.Context, forumChannelID, threadName string, tagIDs []string, payload MessagePayload, files []UploadFile) (Message, error) {
	if err := validateSnowflake(forumChannelID); err != nil {
		return Message{}, err
	}
	name := truncateRunes(strings.TrimSpace(threadName), maxThreadName)
	if name == "" {
		return Message{}, publish.Permanent(publish.CodeInvalidContent, "Der Thread-Name darf nicht leer sein.", nil)
	}
	bodyObj := struct {
		Name        string         `json:"name"`
		AppliedTags []string       `json:"applied_tags,omitempty"`
		Message     MessagePayload `json:"message"`
	}{
		Name:        name,
		AppliedTags: cleanTagIDs(tagIDs),
		Message:     normalizeMessagePayload(payload),
	}
	rawJSON, err := json.Marshal(bodyObj)
	if err != nil {
		return Message{}, publish.Permanent(publish.CodeInvalidContent, "Nachricht konnte nicht serialisiert werden.", err)
	}

	var resp struct {
		ID        string   `json:"id"`
		ChannelID string   `json:"channel_id"`
		GuildID   string   `json:"guild_id"`
		Content   string   `json:"content"`
		Flags     int      `json:"flags"`
		Message   *Message `json:"message"`
	}
	if err := c.doPayload(ctx, http.MethodPost, "/channels/"+forumChannelID+"/threads", rawJSON, files, &resp); err != nil {
		return Message{}, err
	}
	if resp.Message != nil && resp.Message.ID != "" {
		msg := *resp.Message
		if msg.ChannelID == "" {
			msg.ChannelID = resp.ID
		}
		if msg.GuildID == "" {
			msg.GuildID = resp.GuildID
		}
		if msg.Thread == nil && resp.ID != "" {
			msg.Thread = &ThreadInfo{ID: resp.ID}
		}
		return msg, nil
	}
	chID := resp.ChannelID
	if chID == "" {
		chID = resp.ID
	}
	var thread *ThreadInfo
	if resp.ID != "" {
		thread = &ThreadInfo{ID: resp.ID}
	}
	return Message{
		ID:        resp.ID,
		ChannelID: chID,
		GuildID:   resp.GuildID,
		Content:   resp.Content,
		Flags:     resp.Flags,
		Thread:    thread,
	}, nil
}

// CrosspostMessage publishes an announcement channel message to following channels
// (POST /channels/{channelID}/messages/{messageID}/crosspost).
func (c *BotClient) CrosspostMessage(ctx context.Context, channelID, messageID string) error {
	if err := validateSnowflake(channelID); err != nil {
		return err
	}
	if err := validateSnowflake(messageID); err != nil {
		return err
	}
	return c.doJSON(ctx, http.MethodPost, "/channels/"+channelID+"/messages/"+messageID+"/crosspost", nil, nil)
}

// StartThreadFromMessage starts a public thread from an existing message
// (POST /channels/{channelID}/messages/{messageID}/threads).
func (c *BotClient) StartThreadFromMessage(ctx context.Context, channelID, messageID, name string) (ThreadInfo, error) {
	if err := validateSnowflake(channelID); err != nil {
		return ThreadInfo{}, err
	}
	if err := validateSnowflake(messageID); err != nil {
		return ThreadInfo{}, err
	}
	clamped := truncateRunes(strings.TrimSpace(name), maxThreadName)
	if clamped == "" {
		return ThreadInfo{}, publish.Permanent(publish.CodeInvalidContent, "Der Thread-Name darf nicht leer sein.", nil)
	}
	body := struct {
		Name string `json:"name"`
	}{Name: clamped}
	var thread ThreadInfo
	if err := c.doJSON(ctx, http.MethodPost, "/channels/"+channelID+"/messages/"+messageID+"/threads", body, &thread); err != nil {
		return ThreadInfo{}, err
	}
	return thread, nil
}

// EditMessage edits an existing message (PATCH /channels/{channelID}/messages/{messageID}).
func (c *BotClient) EditMessage(ctx context.Context, channelID, messageID string, payload MessagePayload) (Message, error) {
	if err := validateSnowflake(channelID); err != nil {
		return Message{}, err
	}
	if err := validateSnowflake(messageID); err != nil {
		return Message{}, err
	}
	var msg Message
	if err := c.doJSON(ctx, http.MethodPatch, "/channels/"+channelID+"/messages/"+messageID, normalizeMessagePayload(payload), &msg); err != nil {
		return Message{}, err
	}
	return msg, nil
}

// DeleteMessage deletes a message (DELETE /channels/{channelID}/messages/{messageID}).
func (c *BotClient) DeleteMessage(ctx context.Context, channelID, messageID string) error {
	if err := validateSnowflake(channelID); err != nil {
		return err
	}
	if err := validateSnowflake(messageID); err != nil {
		return err
	}
	return c.doJSON(ctx, http.MethodDelete, "/channels/"+channelID+"/messages/"+messageID, nil, nil)
}

// GetMessage fetches a single message (GET /channels/{channelID}/messages/{messageID}).
func (c *BotClient) GetMessage(ctx context.Context, channelID, messageID string) (Message, error) {
	if err := validateSnowflake(channelID); err != nil {
		return Message{}, err
	}
	if err := validateSnowflake(messageID); err != nil {
		return Message{}, err
	}
	var msg Message
	if err := c.doJSON(ctx, http.MethodGet, "/channels/"+channelID+"/messages/"+messageID, nil, &msg); err != nil {
		return Message{}, err
	}
	return msg, nil
}

// PutGlobalCommands overwrites all global application commands (PUT /applications/{appID}/commands).
func (c *BotClient) PutGlobalCommands(ctx context.Context, appID string, commands any) ([]json.RawMessage, error) {
	if err := validateSnowflake(appID); err != nil {
		return nil, err
	}
	var out []json.RawMessage
	if err := c.doJSON(ctx, http.MethodPut, "/applications/"+appID+"/commands", commands, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// PutGuildCommands overwrites all guild application commands (PUT /applications/{appID}/guilds/{guildID}/commands).
func (c *BotClient) PutGuildCommands(ctx context.Context, appID, guildID string, commands any) ([]json.RawMessage, error) {
	if err := validateSnowflake(appID); err != nil {
		return nil, err
	}
	if err := validateSnowflake(guildID); err != nil {
		return nil, err
	}
	var out []json.RawMessage
	if err := c.doJSON(ctx, http.MethodPut, "/applications/"+appID+"/guilds/"+guildID+"/commands", commands, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// CreateDMChannel opens or retrieves a direct message channel with userID (POST /users/@me/channels).
func (c *BotClient) CreateDMChannel(ctx context.Context, userID string) (DMChannel, error) {
	trimmed := strings.TrimSpace(userID)
	if err := validateSnowflake(trimmed); err != nil {
		return DMChannel{}, err
	}
	body := struct {
		RecipientID string `json:"recipient_id"`
	}{RecipientID: trimmed}
	var ch DMChannel
	if err := c.doJSON(ctx, http.MethodPost, "/users/@me/channels", body, &ch); err != nil {
		return DMChannel{}, err
	}
	return ch, nil
}

// SendDirectMessage opens a DM channel with userID and sends payload to it.
func (c *BotClient) SendDirectMessage(ctx context.Context, userID string, payload MessagePayload) (Message, error) {
	ch, err := c.CreateDMChannel(ctx, userID)
	if err != nil {
		return Message{}, err
	}
	return c.CreateChannelMessage(ctx, ch.ID, payload, nil)
}

// AddReaction adds the bot's reaction to a message
// (PUT /channels/{channelID}/messages/{messageID}/reactions/{encodedEmoji}/@me).
// PUT is idempotent, so HTTP 429 responses are retried automatically.
func (c *BotClient) AddReaction(ctx context.Context, channelID, messageID, emoji string) error {
	if err := validateSnowflake(channelID); err != nil {
		return err
	}
	if err := validateSnowflake(messageID); err != nil {
		return err
	}
	encoded := encodeReactionEmoji(emoji)
	if encoded == "" || encoded == "." || encoded == ".." {
		return publish.Permanent(publish.CodeInvalidContent, "Das Emoji darf nicht leer sein.", nil)
	}
	return c.doJSON(ctx, http.MethodPut, "/channels/"+channelID+"/messages/"+messageID+"/reactions/"+encoded+"/@me", nil, nil)
}

// IsDMBlockedError reports whether err indicates that direct messages to the
// recipient are blocked (Discord API error code 50007 / "Cannot send messages to this user",
// or HTTP 403 on *publish.Error).
func IsDMBlockedError(err error) bool {
	if err == nil {
		return false
	}
	var pe *publish.Error
	if !errors.As(err, &pe) {
		return false
	}
	if pe.Status == http.StatusForbidden {
		return true
	}
	msg := strings.ToLower(pe.Error())
	return strings.Contains(msg, "50007") || strings.Contains(msg, "cannot send messages to this user")
}

var customEmojiRe = regexp.MustCompile(`^<a?:([A-Za-z0-9_~-]+):([0-9]+)>$`)

func encodeReactionEmoji(emoji string) string {
	s := strings.TrimSpace(emoji)
	if s == "" {
		return ""
	}
	if m := customEmojiRe.FindStringSubmatch(s); m != nil {
		return m[1] + ":" + m[2]
	}
	return url.PathEscape(s)
}

func (c *BotClient) doMessageRequest(ctx context.Context, method, path string, payload MessagePayload, files []UploadFile, out any) error {
	rawJSON, err := json.Marshal(normalizeMessagePayload(payload))
	if err != nil {
		return publish.Permanent(publish.CodeInvalidContent, "Nachricht konnte nicht serialisiert werden.", err)
	}
	return c.doPayload(ctx, method, path, rawJSON, files, out)
}

// normalizeMessagePayload enforces default allowed_mentions (parse: []) when
// omitted or nil, and clamps attachment Descriptions to Discord's
// maxAttachmentDescription rune limit without mutating the caller's slices or pointers.
func normalizeMessagePayload(payload MessagePayload) MessagePayload {
	if payload.AllowedMentions == nil || payload.AllowedMentions.Parse == nil {
		payload.AllowedMentions = &AllowedMentions{Parse: []string{}}
	}
	return clampPayloadAttachments(payload)
}

// clampPayloadAttachments returns payload with any attachment Description
// trimmed and clamped to Discord's maxAttachmentDescription rune limit.
// The caller's slice is never mutated.
func clampPayloadAttachments(payload MessagePayload) MessagePayload {
	if len(payload.Attachments) == 0 {
		return payload
	}
	var copied []MessageAttachment
	for i, att := range payload.Attachments {
		clamped := truncateRunes(strings.TrimSpace(att.Description), maxAttachmentDescription)
		if clamped == att.Description {
			continue
		}
		if copied == nil {
			copied = make([]MessageAttachment, len(payload.Attachments))
			copy(copied, payload.Attachments)
		}
		copied[i].Description = clamped
	}
	if copied != nil {
		payload.Attachments = copied
	}
	return payload
}

func (c *BotClient) doJSON(ctx context.Context, method, path string, body any, out any) error {
	var rawJSON []byte
	if body != nil {
		var err error
		rawJSON, err = json.Marshal(body)
		if err != nil {
			return publish.Permanent(publish.CodeInvalidContent, "Anfrage konnte nicht serialisiert werden.", err)
		}
	}
	return c.doPayload(ctx, method, path, rawJSON, nil, out)
}

func (c *BotClient) doPayload(ctx context.Context, method, path string, rawJSON []byte, files []UploadFile, out any) error {
	if c.token == "" {
		return publish.Permanent(publish.CodeInvalidAccount, "Kein Discord-Bot-Token konfiguriert.", nil)
	}
	base, err := validateBotBaseURL(c.baseURL, c.allowAnyHost)
	if err != nil {
		return err
	}
	endpoint := base + path

	var reqBody []byte
	var contentType string
	if len(files) > 0 {
		reqBody, contentType, err = buildMultipartPayload(rawJSON, files)
		if err != nil {
			return err
		}
	} else if len(rawJSON) > 0 {
		reqBody = rawJSON
		contentType = "application/json"
	}

	secrets := c.secrets()
	canRetry := isIdempotentMethod(method)
	maxAttempts := 1
	if canRetry {
		maxAttempts += maxRateLimitRetries
	}

	var lastErr error
	for attempt := 0; attempt < maxAttempts; attempt++ {
		rlState := &globalRateLimitState{}
		reqCtx := context.WithValue(ctx, globalRateLimitKey{}, rlState)
		var bodyReader *bytes.Reader
		var req *http.Request
		if len(reqBody) > 0 {
			bodyReader = bytes.NewReader(reqBody)
			req, err = http.NewRequestWithContext(reqCtx, method, endpoint, bodyReader)
		} else {
			req, err = http.NewRequestWithContext(reqCtx, method, endpoint, nil)
		}
		if err != nil {
			return publish.Permanent(publish.CodeInvalidAccount, "Die Discord-API-Adresse ist ungültig.", nil)
		}
		req.Header.Set("Authorization", "Bot "+c.token)
		if contentType != "" {
			req.Header.Set("Content-Type", contentType)
		}

		_, err = c.http.Do(req, out, secrets...)
		if err == nil {
			return nil
		}
		lastErr = err

		if !canRetry || attempt+1 >= maxAttempts {
			return err
		}
		var pe *publish.Error
		if !errors.As(err, &pe) || pe.Status != http.StatusTooManyRequests {
			return err
		}
		if rlState.global.Load() {
			return err
		}
		wait := pe.RetryAfter
		if wait <= 0 || wait > maxInlineRetryWait {
			return err
		}
		if errors.Is(ctx.Err(), context.Canceled) {
			return publish.Transient(publish.CodeNetwork, "Anfrage an Discord abgebrochen.", ctx.Err())
		}
		if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) <= wait {
			return err
		}
		if ctxErr := ctx.Err(); ctxErr != nil {
			return publish.Transient(publish.CodeNetwork, "Anfrage an Discord abgebrochen.", ctxErr)
		}
		if sleepErr := sleepWithContext(ctx, wait); sleepErr != nil {
			return publish.Transient(publish.CodeNetwork, "Anfrage an Discord abgebrochen.", sleepErr)
		}
	}
	return lastErr
}

func (c *BotClient) secrets() []string {
	if c.token == "" {
		return nil
	}
	return []string{c.token, "Bot " + c.token}
}

func isIdempotentMethod(method string) bool {
	switch method {
	case http.MethodGet, http.MethodPut, http.MethodDelete:
		return true
	default:
		return false
	}
}

func sleepWithContext(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func validateBotBaseURL(raw string, allowAnyHost bool) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" || u.User != nil || u.Fragment != "" || u.RawQuery != "" {
		return "", publish.Permanent(publish.CodeInvalidAccount, "Die Discord-API-Adresse ist ungültig.", nil)
	}
	if allowAnyHost {
		if u.Scheme != "https" && u.Scheme != "http" {
			return "", publish.Permanent(publish.CodeInvalidAccount, "Die Discord-API-Adresse ist ungültig.", nil)
		}
		return strings.TrimRight(u.String(), "/"), nil
	}
	if u.Scheme != "https" || !discordHosts[strings.ToLower(u.Hostname())] || u.Port() != "" {
		return "", publish.Permanent(publish.CodeInvalidAccount, "Die Discord-API-Adresse muss eine gültige HTTPS-Discord-Domain sein.", nil)
	}
	return strings.TrimRight(u.String(), "/"), nil
}

func validateSnowflake(id string) error {
	if len(id) == 0 || len(id) > maxSnowflakeLen {
		return publish.Permanent(publish.CodeInvalidAccount, "Ungültige Discord-ID.", nil)
	}
	for i := 0; i < len(id); i++ {
		if id[i] < '0' || id[i] > '9' {
			return publish.Permanent(publish.CodeInvalidAccount, "Ungültige Discord-ID.", nil)
		}
	}
	return nil
}

func isSafeCDNHash(s string) bool {
	if s == "" || len(s) > 128 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' || c == '-') {
			return false
		}
	}
	return true
}

var filenameSanitizer = strings.NewReplacer("\"", "_", ";", "_", "\r", "_", "\n", "_", "\\", "_", "/", "_")

func stripControlChars(s string) string {
	return strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, s)
}

func sanitizeFilename(name string, idx int) string {
	name = strings.TrimSpace(filepath.Base(name))
	name = filenameSanitizer.Replace(stripControlChars(name))
	if name == "" || name == "." || name == ".." {
		return fmt.Sprintf("file-%d", idx)
	}
	if len([]rune(name)) > maxAttachmentFilename {
		ext := filepath.Ext(name)
		extRunes := []rune(ext)
		if len(extRunes) > 0 && len(extRunes) < maxAttachmentFilename/2 {
			base := []rune(strings.TrimSuffix(name, ext))
			keep := maxAttachmentFilename - len(extRunes)
			if keep > len(base) {
				keep = len(base)
			}
			name = string(base[:keep]) + ext
		} else {
			name = string([]rune(name)[:maxAttachmentFilename])
		}
	}
	return name
}

func sanitizeContentType(raw string) string {
	ct := strings.TrimSpace(stripControlChars(raw))
	if ct == "" {
		return "application/octet-stream"
	}
	return ct
}

func buildMultipartPayload(rawJSON []byte, files []UploadFile) ([]byte, string, error) {
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)

	ph := make(textproto.MIMEHeader)
	ph.Set("Content-Disposition", `form-data; name="payload_json"`)
	ph.Set("Content-Type", "application/json")
	pp, err := mw.CreatePart(ph)
	if err != nil {
		return nil, "", publish.Permanent(publish.CodeInvalidContent, "Nachricht konnte nicht vorbereitet werden.", err)
	}
	if _, err := pp.Write(rawJSON); err != nil {
		return nil, "", publish.Permanent(publish.CodeInvalidContent, "Nachricht konnte nicht vorbereitet werden.", err)
	}

	for i, f := range files {
		if int64(len(f.Data)) > MaxFileBytes {
			return nil, "", publish.Permanent(publish.CodeInvalidContent,
				fmt.Sprintf("Medienanhang %d überschreitet die maximale Dateigröße für Discord (25 MiB).", i+1), nil)
		}
		ct := sanitizeContentType(f.ContentType)
		fh := make(textproto.MIMEHeader)
		fh.Set("Content-Disposition", fmt.Sprintf(`form-data; name="files[%d]"; filename="%s"`, i, sanitizeFilename(f.Filename, i)))
		fh.Set("Content-Type", ct)
		fp, err := mw.CreatePart(fh)
		if err != nil {
			return nil, "", publish.Permanent(publish.CodeInvalidContent, "Medienanhang konnte nicht vorbereitet werden.", err)
		}
		if _, err := fp.Write(f.Data); err != nil {
			return nil, "", publish.Permanent(publish.CodeInvalidContent, "Medienanhang konnte nicht vorbereitet werden.", err)
		}
	}

	if err := mw.Close(); err != nil {
		return nil, "", publish.Permanent(publish.CodeInvalidContent, "Multipart-Anfrage konnte nicht abgeschlossen werden.", err)
	}
	return buf.Bytes(), mw.FormDataContentType(), nil
}
