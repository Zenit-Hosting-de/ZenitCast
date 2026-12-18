// Package discord implements the Discord connector. Accounts are channel
// webhooks: the webhook URL is the only (secret) credential.
package discord

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"net/url"
	"strings"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
)

// MaxLength is the Discord message content limit.
const MaxLength = 2000

// MaxMedia is the maximum number of file attachments per Discord message.
const MaxMedia = 10

// MaxFileBytes is Discord's per-attachment upload size limit (25 MiB).
const MaxFileBytes int64 = 25 << 20

// CodeUncertain is the error code of a retry that is not sent because an
// earlier attempt's request reached Discord without a usable answer: the
// message may exist already.
const CodeUncertain = publish.CodeUncertain

// uncertainMessage is the UI text of CodeUncertain.
const uncertainMessage = "Discord hat nicht geantwortet; die Nachricht wurde möglicherweise bereits gesendet. " +
	"Prüfe den Kanal und sende sie bei Bedarf erneut."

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
	_ publish.Connector        = (*Connector)(nil)
	_ publish.ConnectionTester = (*Connector)(nil)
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
		Media:       true,
		MaxMedia:    MaxMedia,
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
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	// api/webhooks/{id}/{token} or api/v10/webhooks/{id}/{token}
	if len(parts) < 4 || parts[0] != "api" || parts[len(parts)-3] != "webhooks" || parts[len(parts)-2] == "" || parts[len(parts)-1] == "" {
		return publish.Permanent(publish.CodeInvalidAccount, "Die Webhook-Adresse muss mit https://discord.com/api/webhooks/ beginnen.", nil)
	}
	return nil
}

func webhookSecrets(u *url.URL, raw string) []string {
	secrets := []string{raw}
	if u != nil {
		parts := strings.Split(strings.Trim(u.Path, "/"), "/")
		if len(parts) >= 4 && parts[0] == "api" && parts[len(parts)-3] == "webhooks" && parts[len(parts)-1] != "" {
			secrets = append(secrets, parts[len(parts)-1])
		}
	}
	return secrets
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
	if issues := c.Validate(pc); len(issues) > 0 {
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
			fh := make(textproto.MIMEHeader)
			fh.Set("Content-Disposition", fmt.Sprintf(`form-data; name="files[%d]"; filename="%s"`, i, m.Filename(i)))
			fh.Set("Content-Type", m.ContentType())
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

	var msg message
	_, err = c.http.Do(req, &msg, secrets...)
	guard.Finish(ctx, err)
	if err != nil {
		return publish.PublishResult{}, err
	}
	if msg.ID == "" {
		return publish.PublishResult{}, publish.Permanent(publish.CodeInvalidResponse, "Discord hat keine Nachrichten-ID zurückgegeben.", nil)
	}
	res := publish.PublishResult{ExternalID: msg.ID}
	if msg.GuildID == "" && msg.ChannelID != "" {
		// REST message objects normally omit guild_id; the webhook object
		// carries it. Best effort: without it the result just has no URL.
		msg.GuildID = c.webhookGuildID(ctx, &hookURL, secrets)
	}
	if msg.GuildID != "" && msg.ChannelID != "" {
		res.URL = fmt.Sprintf("%s/channels/%s/%s/%s", c.webURL, msg.GuildID, msg.ChannelID, msg.ID)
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
	return wh.GuildID
}

// FetchMetrics returns (nil, nil): webhooks cannot read reactions.
func (c *Connector) FetchMetrics(context.Context, publish.Account, string) (*publish.Metrics, error) {
	return nil, nil
}

// TestConnection fetches the webhook object (GET on the webhook URL needs no
// further authentication) and reports its name.
func (c *Connector) TestConnection(ctx context.Context, acc publish.Account) (string, error) {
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
	if wh.Name == "" {
		return "Webhook erreichbar", nil
	}
	return fmt.Sprintf("Webhook „%s“ erreichbar", wh.Name), nil
}
