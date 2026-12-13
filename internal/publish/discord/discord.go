// Package discord implements the Discord connector. Accounts are channel
// webhooks: the webhook URL is the only (secret) credential.
package discord

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
)

// MaxLength is the Discord message content limit.
const MaxLength = 2000

// CodeUncertain is the error code of a retry that is not sent because an
// earlier attempt's request reached Discord without a usable answer: the
// message may exist already.
const CodeUncertain = "uncertain"

// uncertainMessage is the UI text of CodeUncertain.
const uncertainMessage = "Discord hat nicht geantwortet; die Nachricht wurde möglicherweise bereits gesendet. " +
	"Prüfe den Kanal und sende sie bei Bedarf erneut."

// attemptState is what Publish stores with publish.Attempt.SaveState.
type attemptState struct {
	// SentAt is set (RFC 3339) once a request may have reached Discord.
	SentAt string `json:"sentAt,omitempty"`
}

// Credentials is the decrypted credential blob of a Discord account.
type Credentials struct {
	WebhookURL string `json:"webhookUrl"`
}

// Settings are the non-secret settings of a Discord account.
type Settings struct {
	// Username overrides the webhook's default name (optional).
	Username string `json:"username,omitempty"`
	// AvatarURL overrides the webhook's default avatar (optional).
	AvatarURL string `json:"avatarUrl,omitempty"`
}

// Options configure the connector.
type Options struct {
	// HTTP is the shared client; nil selects publish.DefaultHTTP().
	HTTP *publish.HTTP
	// AllowAnyHost disables the check that webhook URLs point to Discord
	// and, when HTTP is nil, the address guard of the default client (so
	// loopback endpoints are reachable). Only for tests.
	AllowAnyHost bool
	// WebURL is the base for message links, default "https://discord.com".
	WebURL string
}

// Connector posts to Discord webhooks.
type Connector struct {
	http         *publish.HTTP
	allowAnyHost bool
	webURL       string
}

var (
	_ publish.Connector          = (*Connector)(nil)
	_ publish.ConnectionTester   = (*Connector)(nil)
	_ publish.ConnectionVerifier = (*Connector)(nil)
	_ publish.TokenRefresher     = (*Connector)(nil)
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
	if o.WebURL == "" {
		o.WebURL = "https://discord.com"
	}
	return &Connector{http: o.HTTP, allowAnyHost: o.AllowAnyHost, webURL: strings.TrimRight(o.WebURL, "/")}
}

func (c *Connector) Platform() string { return domain.PlatformDiscord }

func (c *Connector) Capabilities() publish.Capabilities {
	return publish.Capabilities{
		DisplayName: "Discord",
		MaxLength:   MaxLength,
		Auth:        publish.AuthWebhook,
	}
}

func (c *Connector) Validate(pc publish.PostContent) []publish.Issue {
	return publish.ValidateLength(pc.Render(), c.Capabilities())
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
	if err != nil || u.Host == "" {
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
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	// api/webhooks/{id}/{token} or api/v10/webhooks/{id}/{token}
	if len(parts) < 4 || parts[0] != "api" || parts[len(parts)-3] != "webhooks" || parts[len(parts)-1] == "" {
		return publish.Permanent(publish.CodeInvalidAccount, "Die Webhook-Adresse muss mit https://discord.com/api/webhooks/ beginnen.", nil)
	}
	return nil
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

type message struct {
	ID        string `json:"id"`
	ChannelID string `json:"channel_id"`
	GuildID   string `json:"guild_id"`
}

type allowedMentions struct {
	Parse []string `json:"parse"`
}

type executeBody struct {
	Content         string          `json:"content"`
	Username        string          `json:"username,omitempty"`
	AvatarURL       string          `json:"avatar_url,omitempty"`
	AllowedMentions allowedMentions `json:"allowed_mentions"`
}

// Publish executes the webhook with wait=true and returns the message id.
// Mentions (@everyone, roles, users) are never resolved.
//
// Discord webhooks have no idempotency support and no way to look up an
// earlier message, so the key is ignored and duplicates are prevented with
// the attempt state instead: before the request, sentAt is stored with
// Attempt.SaveState. A retry (Attempt.Number > 1) whose state carries
// sentAt is not sent and fails permanently with CodeUncertain; the user
// checks the channel and resends manually (a manual retry starts again at
// attempt 1). When the request provably never left the client (DNS or dial
// failure), sentAt is cleared again so the automatic retry is safe.
func (c *Connector) Publish(ctx context.Context, acc publish.Account, pc publish.PostContent, _ string) (publish.PublishResult, error) {
	u, raw, st, err := c.webhook(acc)
	if err != nil {
		return publish.PublishResult{}, err
	}
	hookURL := *u
	text := pc.Render()
	if issues := publish.ValidateLength(text, c.Capabilities()); len(issues) > 0 {
		return publish.PublishResult{}, publish.Permanent(publish.CodeInvalidContent, issues[0].Message, nil)
	}

	q := u.Query()
	q.Set("wait", "true")
	u.RawQuery = q.Encode()

	body, _ := json.Marshal(executeBody{
		Content:         text,
		Username:        st.Username,
		AvatarURL:       st.AvatarURL,
		AllowedMentions: allowedMentions{Parse: []string{}},
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), bytes.NewReader(body))
	if err != nil {
		return publish.PublishResult{}, publish.Permanent(publish.CodeInvalidAccount, "Die Webhook-Adresse ist ungültig.", nil)
	}
	req.Header.Set("Content-Type", "application/json")

	att, _ := publish.AttemptFrom(ctx)
	if att.Number > 1 && earlierSent(att.State) {
		return publish.PublishResult{}, publish.Permanent(CodeUncertain, uncertainMessage, nil)
	}
	if att.SaveState != nil {
		st, _ := json.Marshal(attemptState{SentAt: time.Now().UTC().Format(time.RFC3339)})
		if err := att.SaveState(ctx, st); err != nil {
			// Without the marker a failed request could not be told apart
			// from one that never left; do not send.
			return publish.PublishResult{}, publish.Transient(publish.CodeServer,
				"Der Sendeversuch konnte nicht vorgemerkt werden.", err)
		}
	}
	// gotConn is set once a connection to the server exists: from then on
	// the request may have been (partly) written.
	var gotConn atomic.Bool
	req = req.WithContext(httptrace.WithClientTrace(req.Context(), &httptrace.ClientTrace{
		GotConn: func(httptrace.GotConnInfo) { gotConn.Store(true) },
	}))

	var msg message
	if _, err := c.http.Do(req, &msg, raw); err != nil {
		if att.SaveState != nil && (!gotConn.Load() || notCreated(err)) {
			// The request never left the client, or Discord answered that
			// it did not create the message: a retry is safe.
			_ = att.SaveState(context.WithoutCancel(ctx), json.RawMessage(`{}`))
		}
		return publish.PublishResult{}, err
	}
	if msg.ID == "" {
		return publish.PublishResult{}, publish.Permanent(publish.CodeInvalidResponse, "Discord hat keine Nachrichten-ID zurückgegeben.", nil)
	}
	res := publish.PublishResult{ExternalID: msg.ID}
	if msg.GuildID == "" && msg.ChannelID != "" {
		// REST message objects normally omit guild_id; the webhook object
		// carries it. Best effort: without it the result just has no URL.
		msg.GuildID = c.webhookGuildID(ctx, &hookURL, raw)
	}
	if msg.GuildID != "" && msg.ChannelID != "" {
		res.URL = fmt.Sprintf("%s/channels/%s/%s/%s", c.webURL, msg.GuildID, msg.ChannelID, msg.ID)
	}
	return res, nil
}

// notCreated reports whether err is a 4xx answer (including 429): Discord
// refused the request, so no message exists.
func notCreated(err error) bool {
	var e *publish.Error
	return errors.As(err, &e) && e.Status >= 400 && e.Status < 500
}

// earlierSent reports whether an earlier attempt's state says its request
// may have reached Discord.
func earlierSent(state json.RawMessage) bool {
	var st attemptState
	return len(state) > 0 && json.Unmarshal(state, &st) == nil && st.SentAt != ""
}

// webhookGuildID reads guild_id from the webhook object (GET on the webhook
// URL). It returns "" on any error.
func (c *Connector) webhookGuildID(ctx context.Context, u *url.URL, raw string) string {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return ""
	}
	var wh struct {
		GuildID string `json:"guild_id"`
	}
	if _, err := c.http.Do(req, &wh, raw); err != nil {
		return ""
	}
	return wh.GuildID
}

// FetchMetrics returns (nil, nil): webhooks cannot read reactions.
func (c *Connector) FetchMetrics(context.Context, publish.Account, string) (*publish.Metrics, error) {
	return nil, nil
}

// VerifyConnection fetches the Discord webhook object and returns structured
// health details.
func (c *Connector) VerifyConnection(ctx context.Context, acc publish.Account) (publish.VerifyResult, error) {
	now := time.Now().UTC()
	u, raw, _, err := c.webhook(acc)
	if err != nil {
		return publish.VerifyResult{
			OK:          false,
			Status:      publish.VerifyStatusForError(err),
			Message:     publish.VerifyErrorMessage(err),
			AccountName: acc.DisplayName,
			CanRefresh:  false,
			CheckedAt:   now,
		}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		perr := publish.Permanent(publish.CodeInvalidAccount, "Die Webhook-Adresse ist ungültig.", nil)
		return publish.VerifyResult{
			OK:          false,
			Status:      publish.StatusError,
			Message:     perr.Message,
			AccountName: acc.DisplayName,
			CanRefresh:  false,
			CheckedAt:   now,
		}, perr
	}
	var wh struct {
		Name      string `json:"name"`
		ChannelID string `json:"channel_id"`
	}
	if _, err := c.http.Do(req, &wh, raw); err != nil {
		return publish.VerifyResult{
			OK:          false,
			Status:      publish.VerifyStatusForError(err),
			Message:     publish.VerifyErrorMessage(err),
			AccountName: acc.DisplayName,
			CanRefresh:  false,
			CheckedAt:   now,
		}, err
	}
	msg := "Webhook erreichbar"
	name := acc.DisplayName
	if wh.Name != "" {
		msg = fmt.Sprintf("Webhook „%s“ erreichbar", wh.Name)
		name = wh.Name
	}
	return publish.VerifyResult{
		OK:          true,
		Status:      publish.StatusConnected,
		Message:     msg,
		AccountName: name,
		CanRefresh:  false,
		CheckedAt:   now,
	}, nil
}

// TestConnection fetches the webhook object (GET on the webhook URL needs no
// further authentication) and reports its name.
func (c *Connector) TestConnection(ctx context.Context, acc publish.Account) (string, error) {
	res, err := c.VerifyConnection(ctx, acc)
	if err != nil {
		return "", err
	}
	return res.Message, nil
}

// SupportsRefresh reports false because Discord webhooks use static URLs.
func (*Connector) SupportsRefresh() bool { return false }

// RefreshToken implements publish.TokenRefresher: validates the webhook and
// reports CodeRefreshUnsupported because webhooks do not require token refresh.
func (c *Connector) RefreshToken(ctx context.Context, acc publish.Account) (publish.OAuthResult, error) {
	if _, err := c.VerifyConnection(ctx, acc); err != nil {
		return publish.OAuthResult{}, err
	}
	return publish.OAuthResult{}, publish.Permanent(publish.CodeRefreshUnsupported,
		"Discord-Webhooks laufen nicht ab und benötigen keine Token-Erneuerung.", nil)
}
