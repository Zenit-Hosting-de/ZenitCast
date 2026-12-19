package web

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/store"
)

// ScopeDiscordBot stores the encrypted central Discord bot configuration in
// the secret table under discordBotSecretName.
const (
	ScopeDiscordBot      = "discord.bot"
	discordBotSecretName = "default"
)

// DiscordBotConfig is the central Discord bot configuration stored encrypted in
// the Vault (AES-256-GCM with secretAAD).
type DiscordBotConfig struct {
	ApplicationID         string   `json:"applicationId"`
	BotToken              string   `json:"botToken,omitempty"`
	PublicKey             string   `json:"publicKey,omitempty"`
	ReviewGuildID         string   `json:"reviewGuildId,omitempty"`
	ReviewChannelID       string   `json:"reviewChannelId,omitempty"`
	AllowedRoleIDs        []string `json:"allowedDiscordRoleIds,omitempty"`
	AllowedUserIDs        []string `json:"allowedDiscordUserIds,omitempty"`
	DefaultEmbedColor     string   `json:"defaultEmbedColor,omitempty"`
	AllowEveryoneMentions bool     `json:"allowEveryoneMentions,omitempty"`
	CommandsSyncedAt      string   `json:"commandsSyncedAt,omitempty"`
}

// HasDiscordBot reports whether a central Discord bot configuration is stored
// without decrypting it.
func (v *Vault) HasDiscordBot(ctx context.Context) (bool, error) {
	_, err := v.st.GetSecret(ctx, ScopeDiscordBot, discordBotSecretName)
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	return err == nil, err
}

// LoadDiscordBot returns the decrypted Discord bot configuration. When no
// configuration is stored it returns a zero DiscordBotConfig and nil error.
func (v *Vault) LoadDiscordBot(ctx context.Context) (DiscordBotConfig, error) {
	raw, err := v.GetSecret(ctx, ScopeDiscordBot, discordBotSecretName)
	if errors.Is(err, store.ErrNotFound) {
		return DiscordBotConfig{}, nil
	}
	if err != nil {
		return DiscordBotConfig{}, err
	}
	var cfg DiscordBotConfig
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return DiscordBotConfig{}, err
	}
	return cfg, nil
}

// SaveDiscordBot encrypts and stores cfg as the central Discord bot
// configuration. Secret fields (BotToken, PublicKey) and CommandsSyncedAt are
// preserved from the existing stored config when left blank, enforcing
// write-only secret handling.
func (v *Vault) SaveDiscordBot(ctx context.Context, cfg DiscordBotConfig) (DiscordBotConfig, error) {
	existing, err := v.LoadDiscordBot(ctx)
	if err != nil {
		return DiscordBotConfig{}, err
	}

	clean := DiscordBotConfig{
		ApplicationID:         strings.TrimSpace(cfg.ApplicationID),
		BotToken:              strings.TrimSpace(cfg.BotToken),
		PublicKey:             strings.TrimSpace(cfg.PublicKey),
		ReviewGuildID:         strings.TrimSpace(cfg.ReviewGuildID),
		ReviewChannelID:       strings.TrimSpace(cfg.ReviewChannelID),
		AllowedRoleIDs:        normalizeDiscordIDs(cfg.AllowedRoleIDs),
		AllowedUserIDs:        normalizeDiscordIDs(cfg.AllowedUserIDs),
		DefaultEmbedColor:     strings.TrimSpace(cfg.DefaultEmbedColor),
		AllowEveryoneMentions: cfg.AllowEveryoneMentions,
		CommandsSyncedAt:      strings.TrimSpace(cfg.CommandsSyncedAt),
	}

	if clean.BotToken == "" {
		clean.BotToken = strings.TrimSpace(existing.BotToken)
	}
	if clean.PublicKey == "" {
		clean.PublicKey = strings.TrimSpace(existing.PublicKey)
	}
	if clean.CommandsSyncedAt == "" {
		clean.CommandsSyncedAt = strings.TrimSpace(existing.CommandsSyncedAt)
	}

	raw, err := json.Marshal(clean)
	if err != nil {
		return DiscordBotConfig{}, err
	}
	if err := v.PutSecret(ctx, ScopeDiscordBot, discordBotSecretName, raw); err != nil {
		return DiscordBotConfig{}, err
	}
	return clean, nil
}

// UpdateDiscordCommandsSyncedAt updates only the commandsSyncedAt timestamp of
// the stored Discord bot configuration while preserving all secrets and fields.
// Returns store.ErrNotFound if no Discord bot configuration exists.
func (v *Vault) UpdateDiscordCommandsSyncedAt(ctx context.Context, syncedAt string) error {
	raw, err := v.GetSecret(ctx, ScopeDiscordBot, discordBotSecretName)
	if err != nil {
		return err
	}
	var cfg DiscordBotConfig
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return err
	}
	cfg.CommandsSyncedAt = strings.TrimSpace(syncedAt)
	updated, err := json.Marshal(cfg)
	if err != nil {
		return err
	}
	return v.PutSecret(ctx, ScopeDiscordBot, discordBotSecretName, updated)
}

// DeleteDiscordBot removes the stored central Discord bot configuration. A
// missing entry is not an error.
func (v *Vault) DeleteDiscordBot(ctx context.Context) error {
	return v.DeleteSecret(ctx, ScopeDiscordBot, discordBotSecretName)
}

// GlobalBotToken returns the decrypted global Discord bot token, or "" when no
// bot configuration or token is stored. Matches discord.GlobalBotTokenResolver.
func (v *Vault) GlobalBotToken(ctx context.Context) (string, error) {
	cfg, err := v.LoadDiscordBot(ctx)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(cfg.BotToken), nil
}

func normalizeDiscordIDs(ids []string) []string {
	if len(ids) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(ids))
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}
