package settings

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/redis/go-redis/v9"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/llm"
)

func TestDiscordPlatformDefaultsAndSchema(t *testing.T) {
	presets, err := llm.LoadPresets("")
	if err != nil {
		t.Fatal(err)
	}
	s := newTestService(t, Options{
		Redis:   redis.NewClient(&redis.Options{Addr: "127.0.0.1:1"}),
		Presets: presets,
	})

	raw := mustDefault(t, s, KeyPlatforms)
	if err := s.Validate(KeyPlatforms, raw); err != nil {
		t.Fatalf("shipped platforms.json invalid: %v", err)
	}

	var decoded Platforms
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("unmarshal platforms.json: %v", err)
	}

	dc, ok := decoded.Rules("discord")
	if !ok {
		t.Fatal("discord platform missing from defaults/config/platforms.json")
	}
	if dc.BotEnabled {
		t.Error("discord botEnabled default should be false")
	}
	if !dc.DefaultUseEmbed {
		t.Error("discord defaultUseEmbed default should be true")
	}
	if dc.DefaultAutoCrosspost {
		t.Error("discord defaultAutoCrosspost default should be false")
	}
	if dc.DefaultAutoThread {
		t.Error("discord defaultAutoThread default should be false")
	}
	if dc.AllowEveryoneMentions {
		t.Error("discord allowEveryoneMentions default should be false")
	}
	if dc.ReviewNotificationsEnabled {
		t.Error("discord reviewNotificationsEnabled default should be false")
	}
	if dc.ReviewChannelID != "" {
		t.Errorf("discord reviewChannelId default = %q, want empty", dc.ReviewChannelID)
	}
	if len(dc.AllowedDiscordRoleIDs) != 0 {
		t.Errorf("discord allowedDiscordRoleIds default = %v, want empty", dc.AllowedDiscordRoleIDs)
	}
	if len(dc.AllowedDiscordUserIDs) != 0 {
		t.Errorf("discord allowedDiscordUserIds default = %v, want empty", dc.AllowedDiscordUserIDs)
	}

	// Non-Discord platform remains valid and unchanged with zero Discord defaults.
	mast, ok := decoded.Rules("mastodon")
	if !ok {
		t.Fatal("mastodon platform missing")
	}
	if mast.BotEnabled || mast.DefaultUseEmbed || mast.DefaultAutoCrosspost || mast.DefaultAutoThread ||
		mast.AllowEveryoneMentions || mast.ReviewNotificationsEnabled || mast.ReviewChannelID != "" ||
		len(mast.AllowedDiscordRoleIDs) != 0 || len(mast.AllowedDiscordUserIDs) != 0 {
		t.Errorf("unexpected discord fields on mastodon rules: %+v", mast)
	}

	// Custom valid document decodes all Discord fields cleanly.
	custom := `{
		"platforms": {
			"discord": {
				"enabled": true,
				"maxLength": 2000,
				"botEnabled": true,
				"defaultUseEmbed": false,
				"defaultAutoCrosspost": true,
				"defaultAutoThread": true,
				"allowEveryoneMentions": true,
				"reviewNotificationsEnabled": true,
				"reviewChannelId": "123456789012345678",
				"allowedDiscordRoleIds": ["111", "222"],
				"allowedDiscordUserIds": ["333"]
			},
			"bluesky": {
				"enabled": true,
				"maxLength": 300
			}
		}
	}`
	if err := s.Validate(KeyPlatforms, []byte(custom)); err != nil {
		t.Fatalf("valid custom platforms doc rejected: %v", err)
	}
	var customDecoded Platforms
	if err := json.Unmarshal([]byte(custom), &customDecoded); err != nil {
		t.Fatal(err)
	}
	got := customDecoded.Platforms["discord"]
	if !got.BotEnabled || got.DefaultUseEmbed || !got.DefaultAutoCrosspost || !got.DefaultAutoThread ||
		!got.AllowEveryoneMentions || !got.ReviewNotificationsEnabled || got.ReviewChannelID != "123456789012345678" ||
		len(got.AllowedDiscordRoleIDs) != 2 || got.AllowedDiscordRoleIDs[0] != "111" ||
		len(got.AllowedDiscordUserIDs) != 1 || got.AllowedDiscordUserIDs[0] != "333" {
		t.Errorf("unexpected decoded custom discord rules: %+v", got)
	}

	// Schema constraints: maxLength on reviewChannelId, maxItems on role/user IDs, unknown property.
	tooLongID := strings.Repeat("9", 65)
	manyIDs := make([]string, 51)
	for i := range manyIDs {
		manyIDs[i] = "12345"
	}
	manyJSON, _ := json.Marshal(manyIDs)
	cases := []struct {
		name string
		doc  string
		path string
	}{
		{"reviewChannelId too long", `{"platforms":{"discord":{"reviewChannelId":"` + tooLongID + `"}}}`, "platforms.discord.reviewChannelId"},
		{"allowedDiscordRoleIds too many", `{"platforms":{"discord":{"allowedDiscordRoleIds":` + string(manyJSON) + `}}}`, "platforms.discord.allowedDiscordRoleIds"},
		{"allowedDiscordUserIds too many", `{"platforms":{"discord":{"allowedDiscordUserIds":` + string(manyJSON) + `}}}`, "platforms.discord.allowedDiscordUserIds"},
		{"unknown field rejected", `{"platforms":{"discord":{"botToken":"nope"}}}`, "platforms.discord.botToken"},
		{"wrong type botEnabled", `{"platforms":{"discord":{"botEnabled":"yes"}}}`, "platforms.discord.botEnabled"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := s.Validate(KeyPlatforms, []byte(tc.doc))
			if err == nil {
				t.Fatalf("expected validation error for %s", tc.name)
			}
			if !hasPath(err, tc.path) {
				t.Fatalf("expected error path %q, got %v", tc.path, fieldPaths(err))
			}
		})
	}
}
