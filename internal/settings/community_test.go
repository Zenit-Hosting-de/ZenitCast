package settings

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/redis/go-redis/v9"
)

func TestCommunityShippedDefaults(t *testing.T) {
	s := newTestService(t, Options{Redis: redis.NewClient(&redis.Options{Addr: "127.0.0.1:1"})})

	if !IsKey(KeyCommunity) {
		t.Fatalf("IsKey(%q) = false, want true", KeyCommunity)
	}

	raw, err := s.Default(KeyCommunity)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Validate(KeyCommunity, raw); err != nil {
		t.Fatalf("shipped community default invalid: %v", err)
	}

	got := s.Community()
	want := OptimalCommunityConfig()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("shipped community default differs from OptimalCommunityConfig():\n got %+v\nwant %+v", got, want)
	}

	if !got.Enabled {
		t.Error("community.enabled should be true by default")
	}
	if !got.Discord.Enabled || !got.Discord.PublicCommandsEnabled {
		t.Errorf("discord should be enabled with publicCommandsEnabled=true: %+v", got.Discord)
	}
	if !reflect.DeepEqual(got.Discord.AutoReactionsDefault, []string{"🔥", "🚀", "❤️"}) {
		t.Errorf("unexpected autoReactionsDefault: %v", got.Discord.AutoReactionsDefault)
	}
	if !got.Discord.ShowHelpButtonDefault || got.Discord.ShowFeedbackButtonDefault {
		t.Errorf("help button should default to true and feedback button to false: %+v", got.Discord)
	}
	if got.Discord.PerUserCooldownSeconds != 15 || !got.Discord.DMFallbackEphemeral {
		t.Errorf("unexpected discord cooldown/fallback defaults: %+v", got.Discord)
	}
	if got.Discord.FooterText != "ZenitCast Community · Zenit-Hosting" {
		t.Errorf("unexpected footerText: %q", got.Discord.FooterText)
	}
	if got.Instagram.Enabled || got.Instagram.AutoReplyEnabled {
		t.Errorf("instagram must be opt-in (disabled by default): %+v", got.Instagram)
	}
	if got.Support.Enabled || got.Support.TicketPrefix != "ZC" || got.Support.ResponseSLA != "in der Regel innerhalb von 24 Stunden" || !got.Support.IncludeLiveContext || !got.Support.IncludeBrandProducts {
		t.Errorf("unexpected support defaults: %+v", got.Support)
	}
	if !got.Backend.Enabled || got.Backend.AllowLocalVouchers || !got.Backend.SyncUTMCampaigns || got.Backend.SyncIntervalMinutes != 15 || got.Backend.TimeoutSeconds != 10 || got.Backend.AllowPrivate {
		t.Errorf("unexpected backend defaults: %+v", got.Backend)
	}

	for _, ph := range []string{"{{user}}", "{{title}}", "{{discount}}", "{{code}}", "{{url}}", "{{footer}}"} {
		if !strings.Contains(got.DMTemplates.Voucher, ph) {
			t.Errorf("dmTemplates.voucher missing placeholder %q: %q", ph, got.DMTemplates.Voucher)
		}
	}

	sch, err := s.Schema(KeyCommunity)
	if err != nil || !json.Valid(sch) {
		t.Fatalf("community schema not valid JSON: %v", err)
	}
}

func TestCommunityRoundtripAndApplyDefaults(t *testing.T) {
	s := newTestService(t, Options{Redis: redis.NewClient(&redis.Options{Addr: "127.0.0.1:1"})})

	opt := OptimalCommunityConfig()
	raw, err := json.Marshal(opt)
	if err != nil {
		t.Fatalf("marshal OptimalCommunityConfig: %v", err)
	}
	if err := s.Validate(KeyCommunity, raw); err != nil {
		t.Fatalf("OptimalCommunityConfig invalid: %v", err)
	}
	var decoded CommunityConfig
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("unmarshal OptimalCommunityConfig: %v", err)
	}
	decoded.applyDefaults()
	if !reflect.DeepEqual(decoded, opt) {
		t.Errorf("roundtrip mismatch:\n got %+v\nwant %+v", decoded, opt)
	}

	var empty CommunityConfig
	empty.applyDefaults()
	if empty.Discord.AutoReactionsDefault == nil || empty.Instagram.CommentKeywords == nil {
		t.Fatalf("applyDefaults must initialize nil slices: %+v", empty)
	}
	if empty.Discord.PerUserCooldownSeconds != 0 {
		t.Errorf("applyDefaults must preserve explicit 0 cooldown, got %d", empty.Discord.PerUserCooldownSeconds)
	}
	if empty.Discord.FooterText != DefaultCommunityFooterText || empty.Support.TicketPrefix != DefaultCommunityTicketPrefix || empty.Support.ResponseSLA != DefaultCommunityResponseSLA {
		t.Errorf("unexpected empty applyDefaults values: %+v", empty)
	}

	validMinimal := `{"enabled":false,"discord":{"perUserCooldownSeconds":0,"autoReactionsDefault":[]},"instagram":{"enabled":true,"autoReplyEnabled":true},"support":{"supportUrl":""}}`
	if err := s.Validate(KeyCommunity, []byte(validMinimal)); err != nil {
		t.Fatalf("valid minimal community config rejected: %v", err)
	}
}

func TestCommunityValidation(t *testing.T) {
	s := newTestService(t, Options{Redis: redis.NewClient(&redis.Options{Addr: "127.0.0.1:1"})})

	cases := []struct {
		name  string
		doc   string
		paths []string
	}{
		{
			name:  "cooldown below minimum",
			doc:   `{"discord":{"perUserCooldownSeconds":-1}}`,
			paths: []string{"discord.perUserCooldownSeconds"},
		},
		{
			name:  "cooldown above maximum",
			doc:   `{"discord":{"perUserCooldownSeconds":3601}}`,
			paths: []string{"discord.perUserCooldownSeconds"},
		},
		{
			name:  "too many auto reactions",
			doc:   `{"discord":{"autoReactionsDefault":["1","2","3","4","5","6","7","8","9","10","11"]}}`,
			paths: []string{"discord.autoReactionsDefault"},
		},
		{
			name:  "duplicate auto reactions",
			doc:   `{"discord":{"autoReactionsDefault":["🔥","🔥"]}}`,
			paths: []string{"discord.autoReactionsDefault"},
		},
		{
			name:  "empty auto reaction",
			doc:   `{"discord":{"autoReactionsDefault":["   "]}}`,
			paths: []string{"discord.autoReactionsDefault.0"},
		},
		{
			name:  "invalid defaultVoucherSlug",
			doc:   `{"discord":{"defaultVoucherSlug":"Bad Slug!"}}`,
			paths: []string{"discord.defaultVoucherSlug"},
		},
		{
			name:  "invalid supportUrl scheme",
			doc:   `{"support":{"supportUrl":"ftp://zenit-hosting.de/support"}}`,
			paths: []string{"support.supportUrl"},
		},
		{
			name:  "invalid supportUrl userinfo",
			doc:   `{"support":{"supportUrl":"https://user:pass@zenit-hosting.de/support"}}`,
			paths: []string{"support.supportUrl"},
		},
		{
			name:  "invalid ticketPrefix",
			doc:   `{"support":{"ticketPrefix":"zc_lower"}}`,
			paths: []string{"support.ticketPrefix"},
		},
		{
			name:  "empty comment keyword",
			doc:   `{"instagram":{"commentKeywords":["rabatt","   "]}}`,
			paths: []string{"instagram.commentKeywords.1"},
		},
		{
			name:  "duplicate comment keywords",
			doc:   `{"instagram":{"commentKeywords":["rabatt","rabatt"]}}`,
			paths: []string{"instagram.commentKeywords"},
		},
		{
			name:  "unknown top-level field",
			doc:   `{"bogus":true}`,
			paths: []string{"bogus"},
		},
		{
			name:  "unknown nested fields",
			doc:   `{"discord":{"extra":1},"instagram":{"extra":2},"dmTemplates":{"extra":3},"support":{"extra":4},"backend":{"extra":5}}`,
			paths: []string{"discord.extra", "instagram.extra", "dmTemplates.extra", "support.extra", "backend.extra"},
		},
		{
			name:  "invalid backend baseUrl scheme",
			doc:   `{"backend":{"baseUrl":"ftp://backend.zenit-hosting.de/api"}}`,
			paths: []string{"backend.baseUrl"},
		},
		{
			name:  "invalid backend baseUrl userinfo",
			doc:   `{"backend":{"baseUrl":"https://user:pass@backend.zenit-hosting.de/api"}}`,
			paths: []string{"backend.baseUrl"},
		},
		{
			name:  "backend syncIntervalMinutes out of range",
			doc:   `{"backend":{"syncIntervalMinutes":-1}}`,
			paths: []string{"backend.syncIntervalMinutes"},
		},
		{
			name:  "backend timeoutSeconds out of range",
			doc:   `{"backend":{"timeoutSeconds":120}}`,
			paths: []string{"backend.timeoutSeconds"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := s.Validate(KeyCommunity, []byte(tc.doc))
			if err == nil {
				t.Fatalf("expected validation error for %s", tc.doc)
			}
			for _, p := range tc.paths {
				if !hasPath(err, p) {
					t.Errorf("missing path %q in %v (err: %v)", p, fieldPaths(err), err)
				}
			}
		})
	}
}

func TestValidateCommunitySemanticDirect(t *testing.T) {
	manyKeywords := make([]string, 51)
	for i := range manyKeywords {
		manyKeywords[i] = "kw" + string(rune('a'+(i%26)))
	}
	b, _ := json.Marshal(map[string]any{
		"discord": map[string]any{
			"perUserCooldownSeconds": 4000,
			"autoReactionsDefault":   []string{"a", "b", "c", "d", "e", "f", "g", "h", "i", "j", "k"},
			"defaultVoucherSlug":     "INVALID!",
		},
		"instagram": map[string]any{
			"commentKeywords": manyKeywords,
		},
		"support": map[string]any{
			"ticketPrefix": "bad",
			"supportUrl":   "javascript:alert(1)",
		},
	})
	verr := &ValidationError{Key: KeyCommunity}
	validateCommunity(b, verr)
	err := verr.orNil()
	if err == nil {
		t.Fatal("expected semantic validation error")
	}
	for _, p := range []string{
		"discord.perUserCooldownSeconds",
		"discord.autoReactionsDefault",
		"discord.defaultVoucherSlug",
		"instagram.commentKeywords",
		"support.ticketPrefix",
		"support.supportUrl",
	} {
		if !hasPath(err, p) {
			t.Errorf("missing path %q in %v", p, fieldPaths(err))
		}
	}
}
