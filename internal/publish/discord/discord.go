// Package discord implements the Discord connector in dual mode: channel
// webhooks (legacy default, backward-compatible) and Discord Bot REST API v10
// (rich embeds, CTA buttons, announcement auto-crosspost, forum threads,
// auto-threads, alt-text, and metrics).
package discord

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
)

// MaxLength is the Discord message content limit.
const MaxLength = 2000

// MaxMedia is the maximum number of file attachments per Discord message.
const MaxMedia = 10

// MaxFileBytes is Discord's per-attachment upload size limit (25 MiB).
const MaxFileBytes int64 = 25 << 20

// Connector modes.
const (
	ModeWebhook = "webhook"
	ModeBot     = "bot"
)

// Discord channel types used in account settings.
const (
	ChannelTypeText         = "text"
	ChannelTypeAnnouncement = "announcement"
	ChannelTypeForum        = "forum"
)

// Non-blocking warning codes returned by ValidateFor.
const (
	IssueForumTooManyTags    = "forum-too-many-tags"
	IssueCrosspostChannel    = "crosspost-not-announcement"
	IssueEmbedTitleTruncated = "embed-title-truncated"
)

const maxForumTags = 5

// CodeUncertain is the error code of a retry that is not sent because an
// earlier attempt's request reached Discord without a usable answer: the
// message may exist already.
const CodeUncertain = publish.CodeUncertain

// uncertainMessage is the UI text of CodeUncertain.
const uncertainMessage = "Discord hat nicht geantwortet; die Nachricht wurde möglicherweise bereits gesendet. " +
	"Prüfe den Kanal und sende sie bei Bedarf erneut."

// GlobalBotTokenResolver returns the configured global Discord bot token.
type GlobalBotTokenResolver func(ctx context.Context) (string, error)

// Credentials is the decrypted credential blob of a Discord account.
type Credentials struct {
	Mode         string `json:"mode,omitempty"`
	WebhookURL   string `json:"webhookUrl,omitempty"`
	BotToken     string `json:"botToken,omitempty"`
	UseGlobalBot bool   `json:"useGlobalBot,omitempty"`
}

// Settings are the non-secret settings of a Discord account.
type Settings struct {
	// Username overrides the webhook's default name (optional).
	Username string `json:"username,omitempty"`
	// AvatarURL overrides the webhook's default avatar (optional).
	AvatarURL string `json:"avatarUrl,omitempty"`
	// Bot-mode target and publishing options.
	GuildID               string   `json:"guildId,omitempty"`
	GuildName             string   `json:"guildName,omitempty"`
	ChannelID             string   `json:"channelId,omitempty"`
	ChannelName           string   `json:"channelName,omitempty"`
	ChannelType           string   `json:"channelType,omitempty"`
	UseEmbed              bool     `json:"useEmbed,omitempty"`
	EmbedColor            string   `json:"embedColor,omitempty"`
	AutoCrosspost         bool     `json:"autoCrosspost,omitempty"`
	AutoThread            bool     `json:"autoThread,omitempty"`
	ThreadNameTemplate    string   `json:"threadNameTemplate,omitempty"`
	ForumTagIDs           []string `json:"forumTagIds,omitempty"`
	CTALabel              string   `json:"ctaLabel,omitempty"`
	AllowEveryoneMentions bool     `json:"allowEveryoneMentions,omitempty"`
}

// Options configure the connector.
type Options struct {
	// HTTP is the shared client; nil selects publish.DefaultHTTP().
	HTTP *publish.HTTP
	// AllowAnyHost disables the check that webhook/API URLs point to Discord
	// and, when HTTP is nil, the address guard of the default client (so
	// loopback endpoints are reachable). Only for tests.
	AllowAnyHost bool
	// WebURL is the base for message links, default "https://discord.com".
	WebURL string
	// APIBaseURL is the Discord REST API base URL, default DefaultAPIBaseURL.
	APIBaseURL string
	// GlobalBotToken resolves the optional central bot token stored in the vault.
	GlobalBotToken GlobalBotTokenResolver
	// DefaultCommunityOptions returns optional default post options for community features.
	DefaultCommunityOptions func(ctx context.Context) PostOptions
}

// Connector posts to Discord webhooks or channels via the Bot REST API.
type Connector struct {
	http                    *publish.HTTP
	allowAnyHost            bool
	webURL                  string
	apiBaseURL              string
	globalBotToken          GlobalBotTokenResolver
	defaultCommunityOptions func(ctx context.Context) PostOptions
}

var (
	_ publish.Connector        = (*Connector)(nil)
	_ publish.ConnectionTester = (*Connector)(nil)
	_ publish.AccountValidator = (*Connector)(nil)
)

// New returns a Discord connector.
func New(o Options) *Connector {
	if o.HTTP == nil {
		if o.AllowAnyHost {
			o.HTTP = publish.NewHTTP(publish.HTTPOptions{AllowInternalAddresses: true})
		} else {
			o.HTTP = publish.DefaultHTTP()
		}
	}
	webURL := strings.TrimRight(strings.TrimSpace(o.WebURL), "/")
	if webURL == "" {
		webURL = "https://discord.com"
	}
	apiBase := strings.TrimRight(strings.TrimSpace(o.APIBaseURL), "/")
	if apiBase == "" {
		apiBase = DefaultAPIBaseURL
	}
	return &Connector{
		http:                    o.HTTP,
		allowAnyHost:            o.AllowAnyHost,
		webURL:                  webURL,
		apiBaseURL:              apiBase,
		globalBotToken:          o.GlobalBotToken,
		defaultCommunityOptions: o.DefaultCommunityOptions,
	}
}

func (c *Connector) resolvePostOptions(ctx context.Context, raw json.RawMessage) (PostOptions, error) {
	var base PostOptions
	if c.defaultCommunityOptions != nil {
		base = c.defaultCommunityOptions(ctx)
	}
	override, err := ParsePostOptions(raw)
	if err != nil {
		return PostOptions{}, err
	}
	return mergePostOptions(base, override), nil
}

type reactionAdder interface {
	AddReaction(ctx context.Context, channelID, messageID, emoji string) error
}

var _ reactionAdder = (*BotClient)(nil)

// addAutoReactions applies deduplicated emoji reactions in best-effort mode.
// Failures are logged as warnings and never fail an already published message.
func (c *Connector) addAutoReactions(ctx context.Context, client reactionAdder, channelID, messageID string, reactions []string) {
	emojis := dedupeReactions(reactions)
	if client == nil || len(emojis) == 0 || channelID == "" || messageID == "" {
		return
	}
	for _, emoji := range emojis {
		if err := client.AddReaction(ctx, channelID, messageID, emoji); err != nil {
			slog.Warn("discord auto-reaction failed",
				"channel_id", channelID,
				"message_id", messageID,
				"err", err,
			)
		}
	}
}

func (c *Connector) Platform() string { return domain.PlatformDiscord }

func (c *Connector) Capabilities() publish.Capabilities {
	return publish.Capabilities{
		DisplayName: "Discord",
		MaxLength:   MaxLength,
		Media:       true,
		MaxMedia:    MaxMedia,
		Metrics:     true,
		Auth:        publish.AuthWebhook,
	}
}

func (c *Connector) Validate(pc publish.PostContent) []publish.Issue {
	issues := publish.ValidateLength(pc.Render(), c.Capabilities())
	issues = append(issues, publish.ValidateMedia(pc.Media, publish.MediaCapabilities{
		MaxItems:      MaxMedia,
		Kinds:         []string{"image", "video", "audio"},
		MaxImageBytes: MaxFileBytes,
		MaxVideoBytes: MaxFileBytes,
		MaxAudioBytes: MaxFileBytes,
	})...)
	if len(bytes.TrimSpace(pc.PlatformOptions)) > 0 {
		opt, err := ParsePostOptions(pc.PlatformOptions)
		if err != nil {
			issues = append(issues, publish.Issue{
				Code:    publish.CodeInvalidContent,
				Message: "Die Discord-Beitragsoptionen sind ungültig.",
			})
		} else {
			for _, msg := range ValidatePostOptions(opt) {
				issues = append(issues, publish.Issue{
					Code:    publish.CodeInvalidContent,
					Message: msg,
				})
			}
		}
	}
	return issues
}

// CapabilitiesFor implements publish.AccountValidator. Discord capabilities do
// not vary by account, so the static Capabilities() value is returned unchanged.
func (c *Connector) CapabilitiesFor(context.Context, publish.Account) publish.Capabilities {
	return c.Capabilities()
}

// ValidateFor implements publish.AccountValidator: runs static Validate and
// appends non-blocking, account-specific warnings without requiring or
// decrypting credentials.
func (c *Connector) ValidateFor(_ context.Context, acc publish.Account, pc publish.PostContent) []publish.Issue {
	issues := c.Validate(pc)
	var st Settings
	if err := acc.DecodeSettings(&st); err != nil {
		return issues
	}
	chType := strings.ToLower(strings.TrimSpace(st.ChannelType))
	if chType == ChannelTypeForum {
		if tagCount := len(cleanTagIDs(st.ForumTagIDs)); tagCount > maxForumTags {
			issues = append(issues, publish.Issue{
				Code:    IssueForumTooManyTags,
				Message: fmt.Sprintf("Für Discord-Forenbeiträge sind maximal %d Tags erlaubt; es sind %d ausgewählt.", maxForumTags, tagCount),
			})
		}
	}
	if st.AutoCrosspost && chType != "" && chType != ChannelTypeAnnouncement {
		issues = append(issues, publish.Issue{
			Code:    IssueCrosspostChannel,
			Message: "Auto-Crosspost wirkt nur in Discord-Ankündigungskanälen.",
		})
	}
	if st.UseEmbed {
		omitTrailingLink := strings.TrimSpace(st.ChannelID) != "" && canAttachCTAButton(pc, st)
		rendered := renderEmbedText(pc, omitTrailingLink)
		if idx := strings.IndexByte(rendered, '\n'); idx >= 0 {
			first := strings.TrimSpace(rendered[:idx])
			rest := strings.TrimSpace(rendered[idx+1:])
			if first != "" && rest != "" && utf8.RuneCountInString(stripMarkdownHeading(first)) > maxEmbedTitle {
				issues = append(issues, publish.Issue{
					Code:    IssueEmbedTitleTruncated,
					Message: fmt.Sprintf("Die erste Zeile überschreitet das Discord-Embed-Titellimit (%d Zeichen) und wird gekürzt.", maxEmbedTitle),
				})
			}
		}
	}
	if l := strings.TrimSpace(pc.LinkURL); l != "" && !isHTTPURL(l) {
		issues = append(issues, publish.Issue{
			Code:    publish.IssueLink,
			Message: "Der Link ist keine gültige http(s)-Adresse.",
		})
	}
	return issues
}

var discordHosts = map[string]bool{
	"discord.com":           true,
	"discordapp.com":        true,
	"ptb.discord.com":       true,
	"canary.discord.com":    true,
	"ptb.discordapp.com":    true,
	"canary.discordapp.com": true,
	"www.discord.com":       true,
	"www.discordapp.com":    true,
}

// ValidateWebhookURL checks that raw is an https Discord webhook URL
// (https://discord.com/api/webhooks/{id}/{token}). Use it when an account is
// created. The error message is German UI copy and never echoes the URL.
func ValidateWebhookURL(raw string) error {
	return validateWebhookURL(raw, false)
}

func validateWebhookURL(raw string, anyHost bool) error {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" || u.User != nil || u.Fragment != "" {
		return publish.Permanent(publish.CodeInvalidAccount, "Die Webhook-Adresse ist ungültig.", nil)
	}
	if anyHost {
		if u.Scheme != "https" && u.Scheme != "http" {
			return publish.Permanent(publish.CodeInvalidAccount, "Die Webhook-Adresse ist ungültig.", nil)
		}
		return nil
	}
	if u.Scheme != "https" || !discordHosts[strings.ToLower(u.Hostname())] || u.Port() != "" {
		return publish.Permanent(publish.CodeInvalidAccount, "Die Webhook-Adresse muss mit https://discord.com/api/webhooks/ beginnen.", nil)
	}
	if _, _, ok := parseWebhookPath(u); !ok {
		return publish.Permanent(publish.CodeInvalidAccount, "Die Webhook-Adresse muss mit https://discord.com/api/webhooks/ beginnen.", nil)
	}
	return nil
}

func parseWebhookPath(u *url.URL) (webhookID, webhookToken string, ok bool) {
	if u == nil || u.RawPath != "" {
		return "", "", false
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	// api/webhooks/{id}/{token} or api/v{digits}/webhooks/{id}/{token}
	switch len(parts) {
	case 4:
		if parts[0] != "api" || parts[1] != "webhooks" {
			return "", "", false
		}
		webhookID, webhookToken = parts[2], parts[3]
	case 5:
		if parts[0] != "api" || !isAPIVersionSegment(parts[1]) || parts[2] != "webhooks" {
			return "", "", false
		}
		webhookID, webhookToken = parts[3], parts[4]
	default:
		return "", "", false
	}
	if validateSnowflake(webhookID) != nil || webhookToken == "" || webhookToken == "." || webhookToken == ".." {
		return "", "", false
	}
	return webhookID, webhookToken, true
}

func isAPIVersionSegment(s string) bool {
	if len(s) < 2 || s[0] != 'v' {
		return false
	}
	for i := 1; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func webhookSecrets(u *url.URL, raw string) []string {
	secrets := []string{raw}
	if _, tok, ok := parseWebhookPath(u); ok {
		secrets = append(secrets, tok)
	}
	return secrets
}

func classifyGlobalBotTokenError(ctx context.Context, err error) error {
	var pe *publish.Error
	if errors.As(err, &pe) {
		return err
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return publish.Transient(publish.CodeNetwork, "Der globale Discord-Bot-Token konnte nicht geladen werden.", ctxErr)
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return publish.Transient(publish.CodeNetwork, "Der globale Discord-Bot-Token konnte nicht geladen werden.", err)
	}
	return publish.Transient(publish.CodeServer, "Der globale Discord-Bot-Token konnte nicht geladen werden.", nil)
}

func (c *Connector) resolveBot(ctx context.Context, acc publish.Account) (token string, st Settings, isBot bool, err error) {
	var creds Credentials
	if err := acc.DecodeCredentials(&creds); err != nil {
		return "", st, false, err
	}
	if err := acc.DecodeSettings(&st); err != nil {
		return "", st, false, err
	}
	if !strings.EqualFold(strings.TrimSpace(creds.Mode), ModeBot) {
		return "", st, false, nil
	}
	if creds.UseGlobalBot {
		if c.globalBotToken == nil {
			return "", st, true, publish.Permanent(publish.CodeInvalidAccount, "Kein Discord-Bot-Token konfiguriert.", nil)
		}
		resolved, rerr := c.globalBotToken(ctx)
		if rerr != nil {
			return "", st, true, classifyGlobalBotTokenError(ctx, rerr)
		}
		token = strings.TrimSpace(resolved)
	} else {
		token = strings.TrimSpace(creds.BotToken)
		if token == "" && c.globalBotToken != nil {
			resolved, rerr := c.globalBotToken(ctx)
			if rerr != nil {
				return "", st, true, classifyGlobalBotTokenError(ctx, rerr)
			}
			token = strings.TrimSpace(resolved)
		}
	}
	if token == "" {
		return "", st, true, publish.Permanent(publish.CodeInvalidAccount, "Kein Discord-Bot-Token konfiguriert.", nil)
	}
	return token, st, true, nil
}

func (c *Connector) botClient(token string) *BotClient {
	return NewBotClient(BotClientOptions{
		Token:        token,
		HTTP:         c.http,
		BaseURL:      c.apiBaseURL,
		AllowAnyHost: c.allowAnyHost,
	})
}

func (c *Connector) webhook(acc publish.Account) (*url.URL, string, Settings, error) {
	var creds Credentials
	var st Settings
	if err := acc.DecodeCredentials(&creds); err != nil {
		return nil, "", st, err
	}
	if err := acc.DecodeSettings(&st); err != nil {
		return nil, "", st, err
	}
	raw := strings.TrimSpace(creds.WebhookURL)
	if err := validateWebhookURL(raw, c.allowAnyHost); err != nil {
		return nil, "", st, err
	}
	u, _ := url.Parse(raw)
	return u, raw, st, nil
}

type webhookExecuteBody struct {
	MessagePayload
	Username  string `json:"username,omitempty"`
	AvatarURL string `json:"avatar_url,omitempty"`
}

// Publish sends a post via either the Discord Bot REST API (when Mode=="bot")
// or the account's webhook URL (default, backward-compatible).
//
// Discord webhooks and message-create endpoints have no idempotency support,
// so the key is ignored and duplicates are prevented with publish.AttemptGuard:
// before the request, sentAt is stored with Attempt.SaveState. A retry
// (Attempt.Number > 1) whose state carries sentAt is not sent and fails
// permanently with CodeUncertain. When the request provably never left the
// client or returned HTTP 4xx, sentAt is cleared again so the automatic retry
// is safe.
func (c *Connector) Publish(ctx context.Context, acc publish.Account, pc publish.PostContent, _ string) (publish.PublishResult, error) {
	token, st, isBot, err := c.resolveBot(ctx, acc)
	if err != nil {
		return publish.PublishResult{}, err
	}
	if isBot {
		return c.publishBot(ctx, token, st, pc)
	}
	return c.publishWebhook(ctx, acc, pc)
}

func (c *Connector) publishBot(ctx context.Context, token string, st Settings, pc publish.PostContent) (publish.PublishResult, error) {
	channelID := strings.TrimSpace(st.ChannelID)
	if channelID == "" {
		return publish.PublishResult{}, publish.Permanent(publish.CodeInvalidAccount, "Kein Discord-Kanal ausgewählt.", nil)
	}
	if err := validateSnowflake(channelID); err != nil {
		return publish.PublishResult{}, err
	}
	if issues := c.Validate(pc); len(issues) > 0 {
		return publish.PublishResult{}, publish.Permanent(publish.CodeInvalidContent, issues[0].Message, nil)
	}
	files, err := buildUploadFiles(pc.Media)
	if err != nil {
		return publish.PublishResult{}, err
	}

	opt, err := c.resolvePostOptions(ctx, pc.PlatformOptions)
	if err != nil {
		return publish.PublishResult{}, publish.Permanent(publish.CodeInvalidContent, "Die Discord-Beitragsoptionen sind ungültig.", err)
	}
	st = applyPostOptions(st, opt)

	payload := buildMessagePayload(pc, st, true, true)
	payload.Components = buildMessageComponents(pc, st, opt)

	guard, err := publish.BeginAttemptGuard(ctx, time.Now, uncertainMessage)
	if err != nil {
		return publish.PublishResult{}, err
	}
	tracedCtx := guard.TraceContext(ctx)

	client := c.botClient(token)
	channelType := strings.ToLower(strings.TrimSpace(st.ChannelType))

	var msg Message
	if channelType == ChannelTypeForum {
		msg, err = client.CreateForumThread(tracedCtx, channelID, buildThreadName(pc, st), normalizeForumTagIDs(st.ForumTagIDs), payload, files)
	} else {
		msg, err = client.CreateChannelMessage(tracedCtx, channelID, payload, files)
	}
	guard.Finish(ctx, err)
	if err != nil {
		return publish.PublishResult{}, err
	}
	msgID := strings.TrimSpace(msg.ID)
	if msgID == "" {
		return publish.PublishResult{}, publish.Permanent(publish.CodeInvalidResponse, "Discord hat keine Nachrichten-ID zurückgegeben.", nil)
	}

	rawMsgChannelID := strings.TrimSpace(msg.ChannelID)
	msgChannelID := rawMsgChannelID
	if msgChannelID == "" {
		msgChannelID = channelID
	}
	guildID := strings.TrimSpace(msg.GuildID)
	if guildID == "" {
		guildID = strings.TrimSpace(st.GuildID)
	}

	// Best-effort follow-up actions: never fail a completed publish.
	if channelType == ChannelTypeAnnouncement && st.AutoCrosspost {
		_ = client.CrosspostMessage(ctx, msgChannelID, msgID)
	} else if channelType != ChannelTypeForum && st.AutoThread {
		_, _ = client.StartThreadFromMessage(ctx, msgChannelID, msgID, buildThreadName(pc, st))
	}
	c.addAutoReactions(ctx, client, msgChannelID, msgID, opt.AutoReactions)

	externalID := msgID
	if channelType == ChannelTypeForum && rawMsgChannelID != "" && rawMsgChannelID != msgID {
		externalID = rawMsgChannelID + ":" + msgID
	}
	res := publish.PublishResult{ExternalID: externalID}
	if validateSnowflake(guildID) == nil && validateSnowflake(msgChannelID) == nil && validateSnowflake(msgID) == nil {
		res.URL = fmt.Sprintf("%s/channels/%s/%s/%s", c.webURL, guildID, msgChannelID, msgID)
	}
	return res, nil
}

func (c *Connector) publishWebhook(ctx context.Context, acc publish.Account, pc publish.PostContent) (publish.PublishResult, error) {
	u, raw, st, err := c.webhook(acc)
	if err != nil {
		return publish.PublishResult{}, err
	}
	hookURL := *u
	if issues := c.Validate(pc); len(issues) > 0 {
		return publish.PublishResult{}, publish.Permanent(publish.CodeInvalidContent, issues[0].Message, nil)
	}

	q := u.Query()
	q.Set("wait", "true")
	u.RawQuery = q.Encode()

	opt, err := c.resolvePostOptions(ctx, pc.PlatformOptions)
	if err != nil {
		return publish.PublishResult{}, publish.Permanent(publish.CodeInvalidContent, "Die Discord-Beitragsoptionen sind ungültig.", err)
	}
	st = applyPostOptions(st, opt)

	// Webhooks cannot send message components unless application-owned, so
	// components are intentionally omitted here.
	payload := buildMessagePayload(pc, st, st.UseEmbed, false)
	avatarURL := strings.TrimSpace(st.AvatarURL)
	if !isHTTPURL(avatarURL) {
		avatarURL = ""
	}
	body, err := json.Marshal(webhookExecuteBody{
		MessagePayload: payload,
		Username:       strings.TrimSpace(st.Username),
		AvatarURL:      avatarURL,
	})
	if err != nil {
		return publish.PublishResult{}, publish.Permanent(publish.CodeInvalidContent, "Nachricht konnte nicht serialisiert werden.", err)
	}
	var req *http.Request
	if len(pc.Media) == 0 {
		req, err = http.NewRequestWithContext(ctx, http.MethodPost, u.String(), bytes.NewReader(body))
		if err != nil {
			return publish.PublishResult{}, publish.Permanent(publish.CodeInvalidAccount, "Die Webhook-Adresse ist ungültig.", nil)
		}
		req.Header.Set("Content-Type", "application/json")
	} else {
		var buf bytes.Buffer
		mw := multipart.NewWriter(&buf)
		ph := make(textproto.MIMEHeader)
		ph.Set("Content-Disposition", `form-data; name="payload_json"`)
		ph.Set("Content-Type", "application/json")
		pp, perr := mw.CreatePart(ph)
		if perr != nil {
			return publish.PublishResult{}, publish.Permanent(publish.CodeInvalidContent, "Nachricht konnte nicht vorbereitet werden.", perr)
		}
		if _, perr := pp.Write(body); perr != nil {
			return publish.PublishResult{}, publish.Permanent(publish.CodeInvalidContent, "Nachricht konnte nicht vorbereitet werden.", perr)
		}
		for i, m := range pc.Media {
			data, berr := m.Bytes()
			if berr != nil {
				return publish.PublishResult{}, berr
			}
			if int64(len(data)) > MaxFileBytes {
				return publish.PublishResult{}, publish.Permanent(publish.CodeInvalidContent,
					fmt.Sprintf("Medienanhang %d überschreitet die maximale Dateigröße für Discord (25 MiB).", i+1), nil)
			}
			ct := sanitizeContentType(m.ContentType())
			fh := make(textproto.MIMEHeader)
			fh.Set("Content-Disposition", fmt.Sprintf(`form-data; name="files[%d]"; filename="%s"`, i, attachmentFilename(m, i)))
			fh.Set("Content-Type", ct)
			fp, ferr := mw.CreatePart(fh)
			if ferr != nil {
				return publish.PublishResult{}, publish.Permanent(publish.CodeInvalidContent, "Medienanhang konnte nicht vorbereitet werden.", ferr)
			}
			if _, ferr := fp.Write(data); ferr != nil {
				return publish.PublishResult{}, publish.Permanent(publish.CodeInvalidContent, "Medienanhang konnte nicht vorbereitet werden.", ferr)
			}
		}
		if cerr := mw.Close(); cerr != nil {
			return publish.PublishResult{}, publish.Permanent(publish.CodeInvalidContent, "Multipart-Anfrage konnte nicht abgeschlossen werden.", cerr)
		}
		req, err = http.NewRequestWithContext(ctx, http.MethodPost, u.String(), &buf)
		if err != nil {
			return publish.PublishResult{}, publish.Permanent(publish.CodeInvalidAccount, "Die Webhook-Adresse ist ungültig.", nil)
		}
		req.Header.Set("Content-Type", mw.FormDataContentType())
	}

	guard, err := publish.BeginAttemptGuard(ctx, time.Now, uncertainMessage)
	if err != nil {
		return publish.PublishResult{}, err
	}
	req = guard.TraceRequest(req)
	secrets := webhookSecrets(&hookURL, raw)

	var msg Message
	_, err = c.http.Do(req, &msg, secrets...)
	guard.Finish(ctx, err)
	if err != nil {
		return publish.PublishResult{}, err
	}
	msgID := strings.TrimSpace(msg.ID)
	if msgID == "" {
		return publish.PublishResult{}, publish.Permanent(publish.CodeInvalidResponse, "Discord hat keine Nachrichten-ID zurückgegeben.", nil)
	}
	msgChannelID := strings.TrimSpace(msg.ChannelID)
	msgGuildID := strings.TrimSpace(msg.GuildID)
	res := publish.PublishResult{ExternalID: msgID}
	if msgGuildID == "" && msgChannelID != "" {
		// REST message objects normally omit guild_id; the webhook object
		// carries it. Best effort: without it the result just has no URL.
		msgGuildID = c.webhookGuildID(ctx, &hookURL, secrets)
	}
	if validateSnowflake(msgGuildID) == nil && validateSnowflake(msgChannelID) == nil && validateSnowflake(msgID) == nil {
		res.URL = fmt.Sprintf("%s/channels/%s/%s/%s", c.webURL, msgGuildID, msgChannelID, msgID)
	}
	return res, nil
}

// webhookGuildID reads guild_id from the webhook object (GET on the webhook
// URL). It returns "" on any error.
func (c *Connector) webhookGuildID(ctx context.Context, u *url.URL, secrets []string) string {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return ""
	}
	var wh struct {
		GuildID string `json:"guild_id"`
	}
	if _, err := c.http.Do(req, &wh, secrets...); err != nil {
		return ""
	}
	return strings.TrimSpace(wh.GuildID)
}

// TestConnection verifies either the Bot token and target channel permissions
// (in bot mode) or the webhook object (in webhook mode).
func (c *Connector) TestConnection(ctx context.Context, acc publish.Account) (string, error) {
	token, st, isBot, err := c.resolveBot(ctx, acc)
	if err != nil {
		return "", err
	}
	if isBot {
		return c.testBotConnection(ctx, token, st)
	}
	u, raw, _, err := c.webhook(acc)
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return "", publish.Permanent(publish.CodeInvalidAccount, "Die Webhook-Adresse ist ungültig.", nil)
	}
	var wh struct {
		Name      string `json:"name"`
		ChannelID string `json:"channel_id"`
	}
	if _, err := c.http.Do(req, &wh, webhookSecrets(u, raw)...); err != nil {
		return "", err
	}
	whName := strings.TrimSpace(wh.Name)
	if whName == "" {
		return "Webhook erreichbar", nil
	}
	return fmt.Sprintf("Webhook „%s“ erreichbar", whName), nil
}

func (c *Connector) testBotConnection(ctx context.Context, token string, st Settings) (string, error) {
	channelID := strings.TrimSpace(st.ChannelID)
	if channelID == "" {
		return "", publish.Permanent(publish.CodeInvalidAccount, "Kein Discord-Kanal ausgewählt.", nil)
	}
	if err := validateSnowflake(channelID); err != nil {
		return "", err
	}
	client := c.botClient(token)
	user, err := client.GetCurrentUser(ctx)
	if err != nil {
		return "", err
	}
	ch, err := client.GetChannel(ctx, channelID)
	if err != nil {
		return "", err
	}
	guildID := strings.TrimSpace(ch.GuildID)
	if guildID == "" {
		guildID = strings.TrimSpace(st.GuildID)
	}
	if guildID != "" {
		roles, err := client.ListGuildRoles(ctx, guildID)
		if err != nil {
			return "", err
		}
		member, err := client.GetGuildMember(ctx, guildID, strings.TrimSpace(user.ID))
		if err != nil {
			return "", err
		}
		chType := strings.ToLower(strings.TrimSpace(st.ChannelType))
		if chType == "" {
			switch ch.Type {
			case 5:
				chType = ChannelTypeAnnouncement
			case 15:
				chType = ChannelTypeForum
			default:
				chType = ChannelTypeText
			}
		}
		perms := ComputeChannelPermissions(guildID, strings.TrimSpace(user.ID), member.Roles, roles, ch)
		if !perms.CanSend {
			missing := perms.MissingPermissions(chType)
			chLabel := strings.TrimSpace(ch.Name)
			if chLabel == "" {
				chLabel = channelID
			}
			return "", publish.Permanent(publish.CodeAuth,
				fmt.Sprintf("Dem Bot fehlen Berechtigungen in #%s: %s", chLabel, strings.Join(missing, ", ")), nil)
		}
	}
	botName := strings.TrimSpace(user.Username)
	if botName == "" {
		botName = strings.TrimSpace(user.GlobalName)
	}
	if botName == "" {
		botName = "Bot"
	}
	if chName := strings.TrimSpace(ch.Name); chName != "" {
		return fmt.Sprintf("Bot „%s“ verbunden mit #%s", botName, chName), nil
	}
	return fmt.Sprintf("Bot „%s“ verbunden", botName), nil
}
