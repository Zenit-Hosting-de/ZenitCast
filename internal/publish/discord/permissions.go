package discord

import "strconv"

// Discord permission bit flags (https://discord.com/developers/docs/topics/permissions#permissions-bitwise-permission-flags).
const (
	PermAdministrator         uint64 = 1 << 3
	PermAddReactions          uint64 = 1 << 6
	PermViewChannel           uint64 = 1 << 10
	PermSendMessages          uint64 = 1 << 11
	PermManageMessages        uint64 = 1 << 13
	PermEmbedLinks            uint64 = 1 << 14
	PermAttachFiles           uint64 = 1 << 15
	PermReadMessageHistory    uint64 = 1 << 16
	PermCreatePublicThreads   uint64 = 1 << 35
	PermSendMessagesInThreads uint64 = 1 << 38
)

// Discord channel type integers used by ZenitCast.
const (
	discordChannelTypeText         = 0
	discordChannelTypeCategory     = 4
	discordChannelTypeAnnouncement = 5
	discordChannelTypeForum        = 15
)

// ChannelPermissions summarizes the effective bot capabilities for a single channel.
type ChannelPermissions struct {
	CanView          bool
	CanSend          bool
	CanEmbed         bool
	CanAttachFiles   bool
	CanCreateThreads bool
	CanSendInThreads bool
	CanCrosspost     bool

	canCreatePublicThreads bool
}

// MissingPermissions returns the names of Discord permissions required for the
// given channel type ("text", "announcement", or "forum") that are missing.
func (p ChannelPermissions) MissingPermissions(channelType string) []string {
	var missing []string
	if !p.CanView {
		missing = append(missing, "VIEW_CHANNEL")
	}
	if !p.CanSend {
		missing = append(missing, "SEND_MESSAGES")
	}
	if !p.CanEmbed {
		missing = append(missing, "EMBED_LINKS")
	}
	if !p.CanAttachFiles {
		missing = append(missing, "ATTACH_FILES")
	}
	if channelType == "forum" {
		if !p.CanCreateThreads && p.CanSend {
			missing = append(missing, "SEND_MESSAGES")
		}
	} else if !p.CanCreateThreads {
		if !p.canCreatePublicThreads {
			missing = append(missing, "CREATE_PUBLIC_THREADS")
		}
		if !p.CanSendInThreads {
			missing = append(missing, "SEND_MESSAGES_IN_THREADS")
		}
	}
	if channelType == "announcement" && !p.CanCrosspost {
		missing = append(missing, "MANAGE_MESSAGES")
	}
	return missing
}

// ComputeChannelPermissions calculates effective channel permissions following
// Discord's exact resolution order:
//
//  1. Base permissions: @everyone role (id == guildID) OR all member roles.
//     ADMINISTRATOR (1<<3) bypasses all overwrites and grants all permissions.
//  2. Channel @everyone overwrite (id == guildID, type == 0): apply deny, then allow.
//  3. Combined member role overwrites (type == 0): OR all denies, OR all allows,
//     apply deny, then allow.
//  4. Member-specific overwrite (id == botUserID, type == 1): apply deny, then allow.
//
// Lacking VIEW_CHANNEL (1<<10) yields no effective capabilities.
// For forum channels (type 15), Discord uses SEND_MESSAGES to control creating
// new forum posts (threads). For announcement channels (type 5), crossposting
// requires MANAGE_MESSAGES (1<<13).
func ComputeChannelPermissions(guildID, botUserID string, memberRoles []string, roles []GuildRole, ch RawChannel) ChannelPermissions {
	memberRoleSet := make(map[string]bool, len(memberRoles))
	for _, id := range memberRoles {
		if id != "" {
			memberRoleSet[id] = true
		}
	}

	// Step 1: Base guild permissions.
	var perms uint64
	for _, role := range roles {
		if (guildID != "" && role.ID == guildID) || memberRoleSet[role.ID] {
			perms |= parsePermissionBits(role.Permissions)
		}
	}

	if hasPermissionBit(perms, PermAdministrator) {
		return ChannelPermissions{
			CanView:                true,
			CanSend:                true,
			CanEmbed:               true,
			CanAttachFiles:         true,
			CanCreateThreads:       true,
			CanSendInThreads:       true,
			CanCrosspost:           ch.Type == discordChannelTypeAnnouncement,
			canCreatePublicThreads: true,
		}
	}

	// Step 2: Channel @everyone overwrite.
	for _, ow := range ch.PermissionOverwrites {
		if ow.Type == 0 && guildID != "" && ow.ID == guildID {
			perms &^= parsePermissionBits(ow.Deny)
			perms |= parsePermissionBits(ow.Allow)
			break
		}
	}

	// Step 3: Combined role overwrites (deny first, then allow).
	var roleDeny, roleAllow uint64
	for _, ow := range ch.PermissionOverwrites {
		if ow.Type == 0 && ow.ID != guildID && memberRoleSet[ow.ID] {
			roleDeny |= parsePermissionBits(ow.Deny)
			roleAllow |= parsePermissionBits(ow.Allow)
		}
	}
	perms &^= roleDeny
	perms |= roleAllow

	// Step 4: Member-specific overwrite.
	if botUserID != "" {
		for _, ow := range ch.PermissionOverwrites {
			if ow.Type == 1 && ow.ID == botUserID {
				perms &^= parsePermissionBits(ow.Deny)
				perms |= parsePermissionBits(ow.Allow)
				break
			}
		}
	}

	if !hasPermissionBit(perms, PermViewChannel) {
		return ChannelPermissions{}
	}

	out := ChannelPermissions{
		CanView:          true,
		CanSend:          hasPermissionBit(perms, PermSendMessages),
		CanEmbed:         hasPermissionBit(perms, PermEmbedLinks),
		CanAttachFiles:   hasPermissionBit(perms, PermAttachFiles),
		CanSendInThreads: hasPermissionBit(perms, PermSendMessagesInThreads),
	}
	if ch.Type == discordChannelTypeForum {
		// Discord uses SEND_MESSAGES to allow creating posts (threads) in forum channels.
		out.CanCreateThreads = hasPermissionBit(perms, PermSendMessages)
		out.CanCrosspost = false
	} else {
		out.canCreatePublicThreads = hasPermissionBit(perms, PermCreatePublicThreads)
		out.CanCreateThreads = out.canCreatePublicThreads && out.CanSendInThreads
		out.CanCrosspost = ch.Type == discordChannelTypeAnnouncement && hasPermissionBit(perms, PermManageMessages)
	}
	return out
}

func parsePermissionBits(s string) uint64 {
	if s == "" {
		return 0
	}
	v, err := strconv.ParseUint(s, 10, 64)
	if err != nil {
		return 0
	}
	return v
}

func hasPermissionBit(perms, bit uint64) bool {
	return perms&bit == bit
}

func channelTypeName(t int) (string, bool) {
	switch t {
	case discordChannelTypeText:
		return "text", true
	case discordChannelTypeAnnouncement:
		return "announcement", true
	case discordChannelTypeForum:
		return "forum", true
	default:
		return "", false
	}
}
