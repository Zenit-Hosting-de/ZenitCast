package discord

import (
	"slices"
	"strconv"
	"testing"
)

func permStr(v uint64) string {
	return strconv.FormatUint(v, 10)
}

func TestComputeChannelPermissions_EveryoneAndRoles(t *testing.T) {
	guildID := "100000000000000001"
	botID := "200000000000000002"
	roleA := "300000000000000003"
	roleB := "400000000000000004"

	roles := []GuildRole{
		{ID: guildID, Name: "@everyone", Permissions: permStr(PermViewChannel | PermSendMessages)},
		{ID: roleA, Name: "Publisher", Permissions: permStr(PermEmbedLinks | PermAttachFiles)},
		{ID: roleB, Name: "Unused", Permissions: permStr(PermManageMessages | PermCreatePublicThreads | PermSendMessagesInThreads)},
	}

	ch := RawChannel{ID: "500000000000000005", Type: discordChannelTypeAnnouncement}
	got := ComputeChannelPermissions(guildID, botID, []string{roleA}, roles, ch)
	if !got.CanSend || !got.CanEmbed || !got.CanAttachFiles {
		t.Fatalf("expected send/embed/attach true, got %+v", got)
	}
	if got.CanCreateThreads || got.CanCrosspost {
		t.Fatalf("expected thread/crosspost false (roleB not assigned), got %+v", got)
	}

	missing := got.MissingPermissions("announcement")
	for _, want := range []string{"CREATE_PUBLIC_THREADS", "MANAGE_MESSAGES"} {
		if !slices.Contains(missing, want) {
			t.Fatalf("expected missing %q in %v", want, missing)
		}
	}
}

func TestComputeChannelPermissions_AdministratorBypassesOverwrites(t *testing.T) {
	guildID := "100000000000000001"
	botID := "200000000000000002"
	adminRole := "300000000000000003"

	roles := []GuildRole{
		{ID: guildID, Permissions: "0"},
		{ID: adminRole, Permissions: permStr(PermAdministrator)},
	}
	denyAll := permStr(PermViewChannel | PermSendMessages | PermEmbedLinks | PermAttachFiles | PermManageMessages)
	ch := RawChannel{
		ID:   "500000000000000005",
		Type: discordChannelTypeAnnouncement,
		PermissionOverwrites: []PermissionOverwrite{
			{ID: guildID, Type: 0, Deny: denyAll},
			{ID: botID, Type: 1, Deny: denyAll},
		},
	}

	got := ComputeChannelPermissions(guildID, botID, []string{adminRole}, roles, ch)
	if !got.CanSend || !got.CanEmbed || !got.CanAttachFiles || !got.CanCreateThreads || !got.CanCrosspost {
		t.Fatalf("expected ADMINISTRATOR to grant all perms on announcement channel, got %+v", got)
	}
	if missing := got.MissingPermissions("announcement"); len(missing) != 0 {
		t.Fatalf("expected no missing perms, got %v", missing)
	}

	// On a regular text channel, CanCrosspost stays false.
	ch.Type = discordChannelTypeText
	gotText := ComputeChannelPermissions(guildID, botID, []string{adminRole}, roles, ch)
	if gotText.CanCrosspost {
		t.Fatalf("expected CanCrosspost false on text channel even for ADMINISTRATOR")
	}
}

func TestComputeChannelPermissions_OverwriteResolutionOrder(t *testing.T) {
	guildID := "100000000000000001"
	botID := "200000000000000002"
	roleDeny := "300000000000000003"
	roleAllow := "400000000000000004"

	roles := []GuildRole{
		{ID: guildID, Permissions: permStr(PermViewChannel | PermSendMessages | PermEmbedLinks | PermAttachFiles)},
		{ID: roleDeny, Permissions: "0"},
		{ID: roleAllow, Permissions: "0"},
	}

	// @everyone denies SEND_MESSAGES + EMBED_LINKS.
	// Combined role overwrites: roleDeny denies ATTACH_FILES, roleAllow allows SEND_MESSAGES.
	// Because role allows override role denies, SEND_MESSAGES is restored; ATTACH_FILES is denied.
	// Member overwrite: restores EMBED_LINKS and denies SEND_MESSAGES.
	// Wait: also check that roleAllow wins over roleDeny on the SAME bit (ATTACH_FILES).
	ch := RawChannel{
		ID:   "500000000000000005",
		Type: discordChannelTypeText,
		PermissionOverwrites: []PermissionOverwrite{
			{ID: guildID, Type: 0, Deny: permStr(PermSendMessages | PermEmbedLinks)},
			{ID: roleDeny, Type: 0, Deny: permStr(PermAttachFiles | PermSendMessages)},
			{ID: roleAllow, Type: 0, Allow: permStr(PermAttachFiles | PermSendMessages)},
			{ID: botID, Type: 1, Allow: permStr(PermEmbedLinks), Deny: permStr(PermSendMessages)},
		},
	}

	got := ComputeChannelPermissions(guildID, botID, []string{roleDeny, roleAllow}, roles, ch)
	if got.CanSend {
		t.Fatalf("expected member deny to override role allow for CanSend, got %+v", got)
	}
	if !got.CanEmbed {
		t.Fatalf("expected member allow to restore CanEmbed, got %+v", got)
	}
	if !got.CanAttachFiles {
		t.Fatalf("expected combined role allow to win over combined role deny for CanAttachFiles, got %+v", got)
	}
}

func TestComputeChannelPermissions_ViewChannelRequired(t *testing.T) {
	guildID := "100000000000000001"
	botID := "200000000000000002"
	roles := []GuildRole{
		{ID: guildID, Permissions: permStr(PermSendMessages | PermEmbedLinks | PermAttachFiles | PermCreatePublicThreads | PermSendMessagesInThreads | PermManageMessages)},
	}
	ch := RawChannel{ID: "500000000000000005", Type: discordChannelTypeAnnouncement}

	got := ComputeChannelPermissions(guildID, botID, nil, roles, ch)
	if got.CanView || got.CanSend || got.CanEmbed || got.CanAttachFiles || got.CanCreateThreads || got.CanSendInThreads || got.CanCrosspost {
		t.Fatalf("expected all capabilities false without VIEW_CHANNEL, got %+v", got)
	}
	missing := got.MissingPermissions("announcement")
	if !slices.Contains(missing, "VIEW_CHANNEL") || !slices.Contains(missing, "SEND_MESSAGES") || !slices.Contains(missing, "MANAGE_MESSAGES") {
		t.Fatalf("unexpected missing permissions: %v", missing)
	}
}

func TestComputeChannelPermissions_ForumAndThreadSemantics(t *testing.T) {
	guildID := "100000000000000001"
	botID := "200000000000000002"

	// In forum channels, SEND_MESSAGES allows creating posts (threads),
	// even without CREATE_PUBLIC_THREADS / SEND_MESSAGES_IN_THREADS.
	roles := []GuildRole{
		{ID: guildID, Permissions: permStr(PermViewChannel | PermSendMessages | PermEmbedLinks | PermAttachFiles)},
	}
	forum := RawChannel{ID: "500000000000000005", Type: discordChannelTypeForum}
	gotForum := ComputeChannelPermissions(guildID, botID, nil, roles, forum)
	if !gotForum.CanSend || !gotForum.CanCreateThreads || gotForum.CanCrosspost {
		t.Fatalf("unexpected forum permissions: %+v", gotForum)
	}
	if missing := gotForum.MissingPermissions("forum"); len(missing) != 0 {
		t.Fatalf("expected no missing perms for forum, got %v", missing)
	}

	// Text channel without CREATE_PUBLIC_THREADS or SEND_MESSAGES_IN_THREADS cannot create threads.
	text := RawChannel{ID: "500000000000000006", Type: discordChannelTypeText}
	gotText := ComputeChannelPermissions(guildID, botID, nil, roles, text)
	if gotText.CanCreateThreads {
		t.Fatalf("expected CanCreateThreads false on text channel without thread perms, got %+v", gotText)
	}

	// Text channel with CREATE_PUBLIC_THREADS only (missing SEND_MESSAGES_IN_THREADS) cannot create threads.
	rolesOnlyCreate := []GuildRole{
		{ID: guildID, Permissions: permStr(PermViewChannel | PermSendMessages | PermCreatePublicThreads)},
	}
	gotOnlyCreate := ComputeChannelPermissions(guildID, botID, nil, rolesOnlyCreate, text)
	if gotOnlyCreate.CanCreateThreads || gotOnlyCreate.CanSendInThreads {
		t.Fatalf("expected CanCreateThreads/CanSendInThreads false without SEND_MESSAGES_IN_THREADS, got %+v", gotOnlyCreate)
	}
	missingOnlyCreate := gotOnlyCreate.MissingPermissions("text")
	if !slices.Contains(missingOnlyCreate, "SEND_MESSAGES_IN_THREADS") || slices.Contains(missingOnlyCreate, "CREATE_PUBLIC_THREADS") {
		t.Fatalf("expected SEND_MESSAGES_IN_THREADS without CREATE_PUBLIC_THREADS, got %v", missingOnlyCreate)
	}

	// Text channel with SEND_MESSAGES_IN_THREADS only (missing CREATE_PUBLIC_THREADS) reports CREATE_PUBLIC_THREADS only.
	rolesOnlySendThread := []GuildRole{
		{ID: guildID, Permissions: permStr(PermViewChannel | PermSendMessages | PermSendMessagesInThreads)},
	}
	gotOnlySendThread := ComputeChannelPermissions(guildID, botID, nil, rolesOnlySendThread, text)
	if gotOnlySendThread.CanCreateThreads || !gotOnlySendThread.CanSendInThreads {
		t.Fatalf("expected CanCreateThreads false and CanSendInThreads true, got %+v", gotOnlySendThread)
	}
	missingOnlySendThread := gotOnlySendThread.MissingPermissions("text")
	if !slices.Contains(missingOnlySendThread, "CREATE_PUBLIC_THREADS") || slices.Contains(missingOnlySendThread, "SEND_MESSAGES_IN_THREADS") {
		t.Fatalf("expected CREATE_PUBLIC_THREADS without SEND_MESSAGES_IN_THREADS, got %v", missingOnlySendThread)
	}

	// Missing SEND_MESSAGES on forum should report SEND_MESSAGES once (no duplicates).
	rolesNoSend := []GuildRole{
		{ID: guildID, Permissions: permStr(PermViewChannel | PermEmbedLinks | PermAttachFiles)},
	}
	gotForumNoSend := ComputeChannelPermissions(guildID, botID, nil, rolesNoSend, forum)
	missingForum := gotForumNoSend.MissingPermissions("forum")
	if len(missingForum) != 1 || missingForum[0] != "SEND_MESSAGES" {
		t.Fatalf("expected [SEND_MESSAGES], got %v", missingForum)
	}
}

func TestComputeChannelPermissions_IgnoresInvalidPermissionStrings(t *testing.T) {
	guildID := "100000000000000001"
	botID := "200000000000000002"
	roles := []GuildRole{
		{ID: guildID, Permissions: "not-a-number"},
	}
	ch := RawChannel{
		ID:   "500000000000000005",
		Type: discordChannelTypeText,
		PermissionOverwrites: []PermissionOverwrite{
			{ID: botID, Type: 1, Allow: "bad", Deny: ""},
		},
	}
	got := ComputeChannelPermissions(guildID, botID, nil, roles, ch)
	if got.CanSend || got.CanEmbed || got.CanAttachFiles || got.CanCreateThreads || got.CanCrosspost {
		t.Fatalf("expected zero permissions on invalid strings, got %+v", got)
	}
}
