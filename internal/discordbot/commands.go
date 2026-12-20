package discordbot

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
)

const (
	// CommandOptionTypeSubCommand represents a Discord SUB_COMMAND option.
	CommandOptionTypeSubCommand = 1
	// CommandOptionTypeString represents a Discord STRING option.
	CommandOptionTypeString = 3

	// RootCommandName is the top-level slash command registered by ZenitCast.
	RootCommandName = "zenitcast"
)

// CommandOption describes a Discord application command option or subcommand.
type CommandOption struct {
	Type        int             `json:"type"`
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Required    bool            `json:"required,omitempty"`
	MaxLength   int             `json:"max_length,omitempty"`
	Options     []CommandOption `json:"options,omitempty"`
}

// ApplicationCommand describes a top-level Discord slash command definition.
type ApplicationCommand struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Options     []CommandOption `json:"options,omitempty"`
}

// DefaultCommands returns the canonical /zenitcast slash command specification.
func DefaultCommands() []ApplicationCommand {
	return []ApplicationCommand{
		{
			Name:        RootCommandName,
			Description: "ZenitCast Redaktions- und Planungsbefehle",
			Options: []CommandOption{
				{
					Type:        CommandOptionTypeSubCommand,
					Name:        "status",
					Description: "Zeigt Ideen, Review, geplante Beiträge und Autopilot-Status",
				},
				{
					Type:        CommandOptionTypeSubCommand,
					Name:        "queue",
					Description: "Zeigt bis zu 5 Entwürfe, die auf Freigabe warten",
				},
				{
					Type:        CommandOptionTypeSubCommand,
					Name:        "next",
					Description: "Zeigt die nächsten 5 geplanten Veröffentlichungen",
				},
				{
					Type:        CommandOptionTypeSubCommand,
					Name:        "idea",
					Description: "Erstellt eine neue Content-Idee",
					Options: []CommandOption{
						{
							Type:        CommandOptionTypeString,
							Name:        "thema",
							Description: "Thema oder Titel der Idee (max. 200 Zeichen)",
							Required:    true,
							MaxLength:   maxIdeaTitleRunes,
						},
					},
				},
				{
					Type:        CommandOptionTypeSubCommand,
					Name:        "help",
					Description: "Zeigt eine Kurzübersicht aller ZenitCast-Befehle",
				},
				{
					Type:        CommandOptionTypeSubCommand,
					Name:        "hilfe",
					Description: "FAQ, Hilfe & Tipps anzeigen",
					Options: []CommandOption{
						{
							Type:        CommandOptionTypeString,
							Name:        "thema",
							Description: "Optionales Hilfethema oder FAQ-Stichwort",
							Required:    false,
							MaxLength:   100,
						},
					},
				},
				{
					Type:        CommandOptionTypeSubCommand,
					Name:        "gutschein",
					Description: "Aktuellen Gutschein-Code per DM anfordern",
					Options: []CommandOption{
						{
							Type:        CommandOptionTypeString,
							Name:        "aktion",
							Description: "Optionale Aktion oder Kampagne",
							Required:    false,
							MaxLength:   100,
						},
					},
				},
				{
					Type:        CommandOptionTypeSubCommand,
					Name:        "tarife",
					Description: "Aktuelle Zenit-Hosting Tarife & Produkte anzeigen",
				},
				{
					Type:        CommandOptionTypeSubCommand,
					Name:        "support",
					Description: "Support- oder Feedback-Ticket absenden",
				},
			},
		},
	}
}

// CommandRegistrar registers Discord application commands globally or for a guild.
// *discord.BotClient satisfies this interface directly.
type CommandRegistrar interface {
	PutGlobalCommands(ctx context.Context, appID string, commands any) ([]json.RawMessage, error)
	PutGuildCommands(ctx context.Context, appID, guildID string, commands any) ([]json.RawMessage, error)
}

// SyncCommands overwrites Discord slash commands for the specified guild when guildID
// is non-empty (scope "guild"), or globally otherwise (scope "global").
func SyncCommands(ctx context.Context, client CommandRegistrar, appID, guildID string) (scope string, count int, err error) {
	if client == nil {
		return "", 0, errors.New("discord command registrar is nil")
	}
	appID = strings.TrimSpace(appID)
	if !isValidSnowflake(appID) {
		return "", 0, errors.New("valid discord application id is required")
	}
	guildID = strings.TrimSpace(guildID)
	if guildID != "" && !isValidSnowflake(guildID) {
		return "", 0, errors.New("valid discord guild id is required")
	}
	commands := DefaultCommands()

	var registered []json.RawMessage
	if guildID != "" {
		scope = "guild"
		registered, err = client.PutGuildCommands(ctx, appID, guildID, commands)
	} else {
		scope = "global"
		registered, err = client.PutGlobalCommands(ctx, appID, commands)
	}
	if err != nil {
		return scope, 0, err
	}
	return scope, len(registered), nil
}

func isValidSnowflake(id string) bool {
	if len(id) == 0 || len(id) > 32 {
		return false
	}
	return isAllASCIIDigits(id)
}
