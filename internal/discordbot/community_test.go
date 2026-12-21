package discordbot

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

type fakeCommunityProvider struct {
	mu     sync.Mutex
	public bool

	helpCalled bool
	helpActor  CommunityActor
	helpTopic  string
	helpReply  CommunityReply
	helpErr    error

	voucherCalled bool
	voucherActor  CommunityActor
	voucherSlug   string
	voucherReply  CommunityReply
	voucherErr    error

	tariffsCalled bool
	tariffsActor  CommunityActor
	tariffsReply  CommunityReply
	tariffsErr    error

	faqDMCalled bool
	faqDMActor  CommunityActor
	faqDMSlug   string
	faqDMReply  CommunityReply
	faqDMErr    error

	supportCalled  bool
	supportActor   CommunityActor
	supportRef     string
	supportSubject string
	supportDetails string
	supportReply   CommunityReply
	supportErr     error
}

func (f *fakeCommunityProvider) IsCommunityPublic(context.Context) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.public
}

func (f *fakeCommunityProvider) HandleHelp(_ context.Context, actor CommunityActor, topic string) (CommunityReply, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.helpCalled = true
	f.helpActor = actor
	f.helpTopic = topic
	return f.helpReply, f.helpErr
}

func (f *fakeCommunityProvider) HandleVoucher(_ context.Context, actor CommunityActor, slug string) (CommunityReply, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.voucherCalled = true
	f.voucherActor = actor
	f.voucherSlug = slug
	return f.voucherReply, f.voucherErr
}

func (f *fakeCommunityProvider) HandleTariffs(_ context.Context, actor CommunityActor) (CommunityReply, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.tariffsCalled = true
	f.tariffsActor = actor
	return f.tariffsReply, f.tariffsErr
}

func (f *fakeCommunityProvider) HandleFAQDM(_ context.Context, actor CommunityActor, slug string) (CommunityReply, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.faqDMCalled = true
	f.faqDMActor = actor
	f.faqDMSlug = slug
	return f.faqDMReply, f.faqDMErr
}

func (f *fakeCommunityProvider) HandleSupportSubmit(_ context.Context, actor CommunityActor, ref, subject, details string) (CommunityReply, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.supportCalled = true
	f.supportActor = actor
	f.supportRef = ref
	f.supportSubject = subject
	f.supportDetails = details
	return f.supportReply, f.supportErr
}

func assertAllowedMentionsEmpty(t *testing.T, data map[string]any) {
	t.Helper()
	am, ok := data["allowed_mentions"].(map[string]any)
	if !ok {
		t.Fatalf("missing allowed_mentions in response data: %#v", data)
	}
	parse, ok := am["parse"].([]any)
	if !ok || len(parse) != 0 {
		t.Fatalf("expected allowed_mentions.parse to be empty slice, got %#v", am["parse"])
	}
}

func TestCommunityCommands_PublicAccessAndAdminGateIntact(t *testing.T) {
	_, priv, pubHex := generateTestKeypair(t)
	now := time.Unix(1700000000, 0)

	community := &fakeCommunityProvider{
		public: true,
		helpReply: CommunityReply{
			Title:       "Hilfe-Center",
			Description: "Alle Antworten rund um Zenit Hosting.",
			Color:       "#2563EB",
			Footer:      "ZenitCast Community",
			Fields:      []CommunityField{{Name: "Billing", Value: "Rechnungen findest du im Panel.", Inline: true}},
			Buttons: []CommunityButton{
				{Label: "Mehr FAQ", CustomID: customIDCommunityHelp + "billing", Style: 1},
				{Label: "Docs", URL: "https://example.com/docs", Style: 5},
			},
			Ephemeral: true,
		},
		voucherReply: CommunityReply{
			Content:   "Dein Gutschein wurde per DM gesendet.",
			Ephemeral: true,
		},
		tariffsReply: CommunityReply{
			Title:       "Aktuelle Tarife",
			Description: "Wähle deinen passenden Tarif.",
			Fields:      []CommunityField{{Name: "Starter", Value: "Ab 4,99€/Monat", Inline: false}},
			Buttons: []CommunityButton{
				{Label: "Tarife ansehen", URL: "https://example.com/tarife", Style: 5},
				{Label: "Ungültig", URL: "javascript:alert(1)", Style: 5},
			},
			Ephemeral: false,
		},
	}

	svc := NewService(ServiceOptions{
		Config: fakeConfigProvider{cfg: RuntimeConfig{
			PublicKey:      pubHex,
			ReviewGuildID:  "111",
			AllowedUserIDs: []string{"999"},
			AllowedRoleIDs: []string{"888"},
		}},
		Status:    fakeStatusProvider{summary: StatusSummary{PendingIdeas: 3}},
		Community: community,
		Now:       func() time.Time { return now },
	})

	t.Run("hilfe allowed for non-allowlisted user in another guild", func(t *testing.T) {
		payload := map[string]any{
			"type":       interactionTypeAppCommand,
			"guild_id":   "222",
			"channel_id": "333",
			"member": map[string]any{
				"nick":  "MaxM",
				"roles": []string{"777"},
				"user": map[string]any{
					"id":          "42",
					"username":    "max",
					"global_name": "Max Mustermann",
				},
			},
			"data": map[string]any{
				"name": "zenitcast",
				"options": []map[string]any{
					{
						"type": CommandOptionTypeSubCommand,
						"name": "hilfe",
						"options": []map[string]any{
							{"type": CommandOptionTypeString, "name": "thema", "value": "  billing  "},
						},
					},
				},
			},
		}
		rec := httptest.NewRecorder()
		svc.HandleInteraction(rec, newSignedRequest(t, priv, now, payload))
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
		}
		resp := decodeResponse(t, rec)
		if int(resp["type"].(float64)) != responseTypeChannelMessage {
			t.Fatalf("expected type %d, got %v", responseTypeChannelMessage, resp["type"])
		}
		data := resp["data"].(map[string]any)
		assertAllowedMentionsEmpty(t, data)
		if int(data["flags"].(float64)) != responseFlagEphemeral {
			t.Fatalf("expected ephemeral flag %d, got %v", responseFlagEphemeral, data["flags"])
		}
		if !community.helpCalled || community.helpTopic != "billing" {
			t.Fatalf("unexpected help call: called=%v topic=%q", community.helpCalled, community.helpTopic)
		}
		if community.helpActor.UserID != "42" || community.helpActor.Username != "max" || community.helpActor.DisplayName != "MaxM" || community.helpActor.IsDM || community.helpActor.GuildID != "222" || community.helpActor.ChannelID != "333" {
			t.Fatalf("unexpected help actor: %+v", community.helpActor)
		}
		embeds := data["embeds"].([]any)
		embed := embeds[0].(map[string]any)
		if embed["title"] != "Hilfe-Center" {
			t.Fatalf("unexpected embed title: %v", embed["title"])
		}
		rows := data["components"].([]any)
		if len(rows) != 1 {
			t.Fatalf("expected 1 action row, got %d", len(rows))
		}
	})

	t.Run("gutschein allowed in DM with IsDM=true", func(t *testing.T) {
		payload := map[string]any{
			"type":       interactionTypeAppCommand,
			"channel_id": "555",
			"user": map[string]any{
				"id":          "43",
				"username":    "anna",
				"global_name": "Anna",
			},
			"data": map[string]any{
				"name": "zenitcast",
				"options": []map[string]any{
					{
						"type": CommandOptionTypeSubCommand,
						"name": "gutschein",
						"options": []map[string]any{
							{"type": CommandOptionTypeString, "name": "aktion", "value": "summer2026"},
						},
					},
				},
			},
		}
		rec := httptest.NewRecorder()
		svc.HandleInteraction(rec, newSignedRequest(t, priv, now, payload))
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d", rec.Code)
		}
		resp := decodeResponse(t, rec)
		data := resp["data"].(map[string]any)
		assertAllowedMentionsEmpty(t, data)
		if int(data["flags"].(float64)) != responseFlagEphemeral {
			t.Fatalf("expected ephemeral flag, got %v", data["flags"])
		}
		if !community.voucherCalled || community.voucherSlug != "summer2026" || !community.voucherActor.IsDM {
			t.Fatalf("unexpected voucher call: called=%v slug=%q actor=%+v", community.voucherCalled, community.voucherSlug, community.voucherActor)
		}
	})

	t.Run("tarife non-ephemeral filters unsafe link URL", func(t *testing.T) {
		payload := map[string]any{
			"type":       interactionTypeAppCommand,
			"guild_id":   "222",
			"channel_id": "333",
			"user":       map[string]any{"id": "44", "username": "tom"},
			"data": map[string]any{
				"name": "zenitcast",
				"options": []map[string]any{
					{"type": CommandOptionTypeSubCommand, "name": "tarife"},
				},
			},
		}
		rec := httptest.NewRecorder()
		svc.HandleInteraction(rec, newSignedRequest(t, priv, now, payload))
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d", rec.Code)
		}
		resp := decodeResponse(t, rec)
		data := resp["data"].(map[string]any)
		assertAllowedMentionsEmpty(t, data)
		if _, hasFlags := data["flags"]; hasFlags {
			t.Fatalf("expected non-ephemeral reply without flags, got %v", data["flags"])
		}
		if !community.tariffsCalled {
			t.Fatalf("expected HandleTariffs to be called")
		}
		rows := data["components"].([]any)
		row := rows[0].(map[string]any)
		comps := row["components"].([]any)
		if len(comps) != 1 {
			t.Fatalf("expected unsafe javascript: button filtered out, got %d buttons", len(comps))
		}
	})

	t.Run("support command opens DefaultSupportModal command", func(t *testing.T) {
		payload := map[string]any{
			"type":       interactionTypeAppCommand,
			"guild_id":   "222",
			"channel_id": "333",
			"user":       map[string]any{"id": "45", "username": "lisa"},
			"data": map[string]any{
				"name": "zenitcast",
				"options": []map[string]any{
					{"type": CommandOptionTypeSubCommand, "name": "support"},
				},
			},
		}
		rec := httptest.NewRecorder()
		svc.HandleInteraction(rec, newSignedRequest(t, priv, now, payload))
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d", rec.Code)
		}
		resp := decodeResponse(t, rec)
		if int(resp["type"].(float64)) != responseTypeModal {
			t.Fatalf("expected modal type %d, got %v", responseTypeModal, resp["type"])
		}
		data := resp["data"].(map[string]any)
		if data["custom_id"] != customIDCommunitySupportModal+"command" {
			t.Fatalf("unexpected modal custom_id: %v", data["custom_id"])
		}
		if data["title"] != "Support & Feedback" {
			t.Fatalf("unexpected modal title: %v", data["title"])
		}
		rows := data["components"].([]any)
		if len(rows) != 2 {
			t.Fatalf("expected 2 modal input rows, got %d", len(rows))
		}
		first := rows[0].(map[string]any)["components"].([]any)[0].(map[string]any)
		second := rows[1].(map[string]any)["components"].([]any)[0].(map[string]any)
		if first["custom_id"] != "subject" || int(first["style"].(float64)) != 1 || int(first["max_length"].(float64)) != 100 || first["required"] != true {
			t.Fatalf("unexpected subject input: %#v", first)
		}
		if second["custom_id"] != "details" || int(second["style"].(float64)) != 2 || int(second["max_length"].(float64)) != 1000 || second["required"] != true {
			t.Fatalf("unexpected details input: %#v", second)
		}
	})

	t.Run("admin status command still blocked for unauthorized user even when community is public", func(t *testing.T) {
		payload := map[string]any{
			"type":       interactionTypeAppCommand,
			"guild_id":   "111",
			"channel_id": "333",
			"member": map[string]any{
				"roles": []string{"777"},
				"user":  map[string]any{"id": "42", "username": "max"},
			},
			"data": map[string]any{
				"name": "zenitcast",
				"options": []map[string]any{
					{"type": CommandOptionTypeSubCommand, "name": "status"},
				},
			},
		}
		rec := httptest.NewRecorder()
		svc.HandleInteraction(rec, newSignedRequest(t, priv, now, payload))
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d", rec.Code)
		}
		resp := decodeResponse(t, rec)
		data := resp["data"].(map[string]any)
		assertAllowedMentionsEmpty(t, data)
		if int(data["flags"].(float64)) != responseFlagEphemeral {
			t.Fatalf("expected ephemeral flag")
		}
		if !strings.Contains(data["content"].(string), "keine Berechtigung") {
			t.Fatalf("expected unauthorized message for admin command, got %q", data["content"])
		}
	})
}

func TestCommunity_RestrictedAccessWhenNotPublic(t *testing.T) {
	_, priv, pubHex := generateTestKeypair(t)
	now := time.Unix(1700000000, 0)

	community := &fakeCommunityProvider{
		public:       false,
		helpReply:    CommunityReply{Content: "Internes Hilfemenü", Ephemeral: true},
		voucherReply: CommunityReply{Content: "OK", Ephemeral: true},
		supportReply: CommunityReply{Content: "Gesendet", Ephemeral: true},
	}

	svc := NewService(ServiceOptions{
		Config: fakeConfigProvider{cfg: RuntimeConfig{
			PublicKey:      pubHex,
			ReviewGuildID:  "111",
			AllowedUserIDs: []string{"999"},
		}},
		Community: community,
		Now:       func() time.Time { return now },
	})

	t.Run("non-allowlisted user rejected for hilfe", func(t *testing.T) {
		payload := map[string]any{
			"type":     interactionTypeAppCommand,
			"guild_id": "111",
			"user":     map[string]any{"id": "42", "username": "stranger"},
			"data": map[string]any{
				"name":    "zenitcast",
				"options": []map[string]any{{"type": CommandOptionTypeSubCommand, "name": "hilfe"}},
			},
		}
		rec := httptest.NewRecorder()
		svc.HandleInteraction(rec, newSignedRequest(t, priv, now, payload))
		resp := decodeResponse(t, rec)
		data := resp["data"].(map[string]any)
		assertAllowedMentionsEmpty(t, data)
		if int(data["flags"].(float64)) != responseFlagEphemeral {
			t.Fatalf("expected ephemeral flag")
		}
		if community.helpCalled {
			t.Fatalf("expected HandleHelp not to be called for unauthorized user")
		}
	})

	t.Run("allowlisted user permitted for hilfe", func(t *testing.T) {
		payload := map[string]any{
			"type":     interactionTypeAppCommand,
			"guild_id": "111",
			"user":     map[string]any{"id": "999", "username": "admin"},
			"data": map[string]any{
				"name":    "zenitcast",
				"options": []map[string]any{{"type": CommandOptionTypeSubCommand, "name": "hilfe"}},
			},
		}
		rec := httptest.NewRecorder()
		svc.HandleInteraction(rec, newSignedRequest(t, priv, now, payload))
		if !community.helpCalled {
			t.Fatalf("expected HandleHelp to be called for allowlisted user")
		}
	})

	t.Run("wrong guild rejected for component button", func(t *testing.T) {
		payload := map[string]any{
			"type":     interactionTypeMessageComponent,
			"guild_id": "222",
			"user":     map[string]any{"id": "999", "username": "admin"},
			"data": map[string]any{
				"component_type": 2,
				"custom_id":      customIDCommunityVoucher + "welcome",
			},
		}
		rec := httptest.NewRecorder()
		svc.HandleInteraction(rec, newSignedRequest(t, priv, now, payload))
		if community.voucherCalled {
			t.Fatalf("expected HandleVoucher not to be called from wrong guild")
		}
	})

	t.Run("unauthorized modal submit rejected", func(t *testing.T) {
		payload := map[string]any{
			"type":     interactionTypeModalSubmit,
			"guild_id": "111",
			"user":     map[string]any{"id": "42", "username": "stranger"},
			"data": map[string]any{
				"custom_id": customIDCommunitySupportModal + "post123",
				"components": []map[string]any{
					{"type": 1, "components": []map[string]any{{"type": 4, "custom_id": "subject", "value": "Hi"}}},
					{"type": 1, "components": []map[string]any{{"type": 4, "custom_id": "details", "value": "Body"}}},
				},
			},
		}
		rec := httptest.NewRecorder()
		svc.HandleInteraction(rec, newSignedRequest(t, priv, now, payload))
		if community.supportCalled {
			t.Fatalf("expected HandleSupportSubmit not to be called for unauthorized user")
		}
	})
}

func TestCommunity_ComponentsAndModalSubmit(t *testing.T) {
	_, priv, pubHex := generateTestKeypair(t)
	now := time.Unix(1700000000, 0)

	var logBuf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logBuf, nil))

	community := &fakeCommunityProvider{
		public:       true,
		voucherReply: CommunityReply{Content: "Gutschein per DM unterwegs!", Ephemeral: true},
		helpReply:    CommunityReply{Title: "Hilfe Thema", Description: "Antwort", Ephemeral: true},
		faqDMReply:   CommunityReply{Content: "FAQ wurde dir per DM gesendet.", Ephemeral: true},
		supportReply: CommunityReply{Content: "Danke für dein Ticket!", Ephemeral: true},
	}

	svc := NewService(ServiceOptions{
		Config: fakeConfigProvider{cfg: RuntimeConfig{
			PublicKey: pubHex,
			BotToken:  "SECRET-BOT-TOKEN",
		}},
		Community: community,
		Logger:    logger,
		Now:       func() time.Time { return now },
	})

	t.Run("voucher button calls HandleVoucher", func(t *testing.T) {
		payload := map[string]any{
			"type":     interactionTypeMessageComponent,
			"guild_id": "222",
			"user":     map[string]any{"id": "10", "username": "bob"},
			"data": map[string]any{
				"component_type": 2,
				"custom_id":      customIDCommunityVoucher + "herbst",
			},
		}
		rec := httptest.NewRecorder()
		svc.HandleInteraction(rec, newSignedRequest(t, priv, now, payload))
		resp := decodeResponse(t, rec)
		data := resp["data"].(map[string]any)
		assertAllowedMentionsEmpty(t, data)
		if int(data["flags"].(float64)) != responseFlagEphemeral {
			t.Fatalf("expected ephemeral flag")
		}
		if !community.voucherCalled || community.voucherSlug != "herbst" {
			t.Fatalf("unexpected voucher button call: called=%v slug=%q", community.voucherCalled, community.voucherSlug)
		}
	})

	t.Run("help button calls HandleHelp", func(t *testing.T) {
		payload := map[string]any{
			"type":     interactionTypeMessageComponent,
			"guild_id": "222",
			"user":     map[string]any{"id": "10", "username": "bob"},
			"data": map[string]any{
				"component_type": 2,
				"custom_id":      customIDCommunityHelp + "dns",
			},
		}
		rec := httptest.NewRecorder()
		svc.HandleInteraction(rec, newSignedRequest(t, priv, now, payload))
		if !community.helpCalled || community.helpTopic != "dns" {
			t.Fatalf("unexpected help button call: called=%v topic=%q", community.helpCalled, community.helpTopic)
		}
	})

	t.Run("dm_faq button calls HandleFAQDM", func(t *testing.T) {
		payload := map[string]any{
			"type":     interactionTypeMessageComponent,
			"guild_id": "222",
			"user":     map[string]any{"id": "10", "username": "bob"},
			"data": map[string]any{
				"component_type": 2,
				"custom_id":      customIDCommunityDMFAQ + "backup-guide",
			},
		}
		rec := httptest.NewRecorder()
		svc.HandleInteraction(rec, newSignedRequest(t, priv, now, payload))
		if !community.faqDMCalled || community.faqDMSlug != "backup-guide" {
			t.Fatalf("unexpected dm_faq button call: called=%v slug=%q", community.faqDMCalled, community.faqDMSlug)
		}
	})

	t.Run("feedback button opens modal with ref", func(t *testing.T) {
		payload := map[string]any{
			"type":     interactionTypeMessageComponent,
			"guild_id": "222",
			"user":     map[string]any{"id": "10", "username": "bob"},
			"data": map[string]any{
				"component_type": 2,
				"custom_id":      customIDCommunityFeedback + "card-42",
			},
		}
		rec := httptest.NewRecorder()
		svc.HandleInteraction(rec, newSignedRequest(t, priv, now, payload))
		resp := decodeResponse(t, rec)
		if int(resp["type"].(float64)) != responseTypeModal {
			t.Fatalf("expected modal response type %d, got %v", responseTypeModal, resp["type"])
		}
		data := resp["data"].(map[string]any)
		if data["custom_id"] != customIDCommunitySupportModal+"card-42" {
			t.Fatalf("unexpected modal custom_id: %v", data["custom_id"])
		}
	})

	t.Run("unknown community button returns ephemeral error", func(t *testing.T) {
		payload := map[string]any{
			"type":     interactionTypeMessageComponent,
			"guild_id": "222",
			"user":     map[string]any{"id": "10", "username": "bob"},
			"data": map[string]any{
				"component_type": 2,
				"custom_id":      customIDCommunityPrefix + "unknown:xyz",
			},
		}
		rec := httptest.NewRecorder()
		svc.HandleInteraction(rec, newSignedRequest(t, priv, now, payload))
		resp := decodeResponse(t, rec)
		data := resp["data"].(map[string]any)
		assertAllowedMentionsEmpty(t, data)
		if int(data["flags"].(float64)) != responseFlagEphemeral {
			t.Fatalf("expected ephemeral flag")
		}
	})

	t.Run("modal submit type 5 routes subject and details", func(t *testing.T) {
		payload := map[string]any{
			"type":       interactionTypeModalSubmit,
			"guild_id":   "222",
			"channel_id": "333",
			"user":       map[string]any{"id": "11", "username": "claire", "global_name": "Claire"},
			"data": map[string]any{
				"custom_id": customIDCommunitySupportModal + "card-42",
				"components": []map[string]any{
					{
						"type": 1,
						"components": []map[string]any{
							{"type": 4, "custom_id": "subject", "value": "  Problem mit SSL  "},
						},
					},
					{
						"type": 1,
						"components": []map[string]any{
							{"type": 4, "custom_id": "details", "value": "Zertifikat wird nicht erneuert."},
						},
					},
				},
			},
		}
		rec := httptest.NewRecorder()
		svc.HandleInteraction(rec, newSignedRequest(t, priv, now, payload))
		resp := decodeResponse(t, rec)
		if int(resp["type"].(float64)) != responseTypeChannelMessage {
			t.Fatalf("expected channel message type %d, got %v", responseTypeChannelMessage, resp["type"])
		}
		data := resp["data"].(map[string]any)
		assertAllowedMentionsEmpty(t, data)
		if int(data["flags"].(float64)) != responseFlagEphemeral {
			t.Fatalf("expected ephemeral flag")
		}
		if !community.supportCalled || community.supportRef != "card-42" || community.supportSubject != "Problem mit SSL" || community.supportDetails != "Zertifikat wird nicht erneuert." {
			t.Fatalf("unexpected support submit: called=%v ref=%q subject=%q details=%q",
				community.supportCalled, community.supportRef, community.supportSubject, community.supportDetails)
		}
	})

	t.Run("modal submit rejects empty fields", func(t *testing.T) {
		community.supportCalled = false
		payload := map[string]any{
			"type":     interactionTypeModalSubmit,
			"guild_id": "222",
			"user":     map[string]any{"id": "11", "username": "claire"},
			"data": map[string]any{
				"custom_id": customIDCommunitySupportModal + "command",
				"components": []map[string]any{
					{"type": 1, "components": []map[string]any{{"type": 4, "custom_id": "subject", "value": "   "}}},
					{"type": 1, "components": []map[string]any{{"type": 4, "custom_id": "details", "value": "Text"}}},
				},
			},
		}
		rec := httptest.NewRecorder()
		svc.HandleInteraction(rec, newSignedRequest(t, priv, now, payload))
		if community.supportCalled {
			t.Fatalf("expected HandleSupportSubmit not to be called when subject empty")
		}
		resp := decodeResponse(t, rec)
		data := resp["data"].(map[string]any)
		assertAllowedMentionsEmpty(t, data)
		if int(data["flags"].(float64)) != responseFlagEphemeral {
			t.Fatalf("expected ephemeral flag")
		}
	})

	t.Run("modal submit without data returns 400", func(t *testing.T) {
		payload := map[string]any{"type": interactionTypeModalSubmit}
		rec := httptest.NewRecorder()
		svc.HandleInteraction(rec, newSignedRequest(t, priv, now, payload))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for modal submit without data, got %d: %s", rec.Code, rec.Body.String())
		}
	})

	t.Run("provider errors do not leak sensitive voucher or PII in logs or response", func(t *testing.T) {
		logBuf.Reset()
		community.voucherErr = errors.New("failed sending code RAW-VOUCHER-12345 to user@example.com")
		payload := map[string]any{
			"type":     interactionTypeMessageComponent,
			"guild_id": "222",
			"user":     map[string]any{"id": "11", "username": "claire"},
			"data": map[string]any{
				"component_type": 2,
				"custom_id":      customIDCommunityVoucher + "secret-campaign",
			},
		}
		rec := httptest.NewRecorder()
		svc.HandleInteraction(rec, newSignedRequest(t, priv, now, payload))
		if strings.Contains(logBuf.String(), "RAW-VOUCHER-12345") || strings.Contains(logBuf.String(), "user@example.com") {
			t.Fatalf("log leaked sensitive voucher/PII: %s", logBuf.String())
		}
		if strings.Contains(rec.Body.String(), "RAW-VOUCHER-12345") || strings.Contains(rec.Body.String(), "user@example.com") {
			t.Fatalf("response leaked sensitive voucher/PII: %s", rec.Body.String())
		}
	})

	t.Run("nil community provider returns ephemeral unavailable message", func(t *testing.T) {
		noCommunitySvc := NewService(ServiceOptions{
			Config: fakeConfigProvider{cfg: RuntimeConfig{PublicKey: pubHex}},
			Now:    func() time.Time { return now },
		})
		payload := map[string]any{
			"type":     interactionTypeAppCommand,
			"guild_id": "222",
			"user":     map[string]any{"id": "10", "username": "bob"},
			"data": map[string]any{
				"name":    "zenitcast",
				"options": []map[string]any{{"type": CommandOptionTypeSubCommand, "name": "hilfe"}},
			},
		}
		rec := httptest.NewRecorder()
		noCommunitySvc.HandleInteraction(rec, newSignedRequest(t, priv, now, payload))
		resp := decodeResponse(t, rec)
		data := resp["data"].(map[string]any)
		assertAllowedMentionsEmpty(t, data)
		if int(data["flags"].(float64)) != responseFlagEphemeral {
			t.Fatalf("expected ephemeral flag")
		}
	})
}

func TestCommunityReplyToResponse_ButtonRowsAndJSON(t *testing.T) {
	buttons := make([]CommunityButton, 0, 7)
	for i := 0; i < 7; i++ {
		buttons = append(buttons, CommunityButton{
			Label:    "Btn",
			CustomID: customIDCommunityHelp + string(rune('a'+i)),
			Style:    2,
		})
	}
	resp := communityReplyToResponse(CommunityReply{
		Content:   "Test",
		Buttons:   buttons,
		Ephemeral: true,
	})
	raw, err := json.Marshal(resp)
	if err != nil {
		t.Fatalf("marshal response: %v", err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	data := decoded["data"].(map[string]any)
	assertAllowedMentionsEmpty(t, data)
	if int(data["flags"].(float64)) != responseFlagEphemeral {
		t.Fatalf("expected ephemeral flag")
	}
	rows := data["components"].([]any)
	if len(rows) != 2 {
		t.Fatalf("expected 2 button rows for 7 buttons, got %d", len(rows))
	}
	if len(rows[0].(map[string]any)["components"].([]any)) != 5 {
		t.Fatalf("expected 5 buttons in first row")
	}
	if len(rows[1].(map[string]any)["components"].([]any)) != 2 {
		t.Fatalf("expected 2 buttons in second row")
	}
}

func TestCommunityButtonClickWithNumericComponentDataID(t *testing.T) {
	_, priv, pubHex := generateTestKeypair(t)
	now := time.Date(2026, 12, 21, 9, 0, 0, 0, time.UTC)
	cp := &fakeCommunityProvider{
		public: true,
		voucherReply: CommunityReply{
			Content:   "Gutschein zugestellt!",
			Ephemeral: true,
		},
	}
	svc := NewService(ServiceOptions{
		Config:    fakeConfigProvider{cfg: RuntimeConfig{PublicKey: pubHex}},
		Community: cp,
		Now:       func() time.Time { return now },
	})

	payload := map[string]any{
		"id":         "1584352085984673999",
		"type":       interactionTypeMessageComponent,
		"guild_id":   "1502262719623991507",
		"channel_id": "1502262720903512086",
		"member": map[string]any{
			"roles": []string{},
			"user":  map[string]any{"id": "42", "username": "kian"},
		},
		"data": map[string]any{
			"id":             2,
			"component_type": 2,
			"custom_id":      "zc_community:voucher:dev-welcome-10",
		},
	}
	rec := httptest.NewRecorder()
	svc.HandleInteraction(rec, newSignedRequest(t, priv, now, payload))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK for numeric component data.id, got %d: %s", rec.Code, rec.Body.String())
	}
	resp := decodeResponse(t, rec)
	data := resp["data"].(map[string]any)
	assertAllowedMentionsEmpty(t, data)
	if data["content"] != "Gutschein zugestellt!" {
		t.Fatalf("unexpected content: %#v", data["content"])
	}
	if cp.voucherSlug != "dev-welcome-10" {
		t.Fatalf("expected voucherSlug dev-welcome-10, got %q", cp.voucherSlug)
	}
}

type fakeTicketCommunityProvider struct {
	*fakeCommunityProvider
	ticketActions []struct {
		ticketID string
		action   string
		actor    CommunityActor
	}
}

func (f *fakeTicketCommunityProvider) RecordTicketAction(_ context.Context, actor CommunityActor, ticketID, action string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ticketActions = append(f.ticketActions, struct {
		ticketID string
		action   string
		actor    CommunityActor
	}{ticketID: ticketID, action: action, actor: actor})
}

func TestCommunityFAQSelectMenuAndInPlaceUpdate(t *testing.T) {
	_, priv, pubHex := generateTestKeypair(t)
	now := time.Date(2026, 12, 21, 9, 0, 0, 0, time.UTC)
	cp := &fakeCommunityProvider{
		public: true,
		helpReply: CommunityReply{
			Title:       "Hilfe & FAQ · ddos-schutz",
			Description: "Details zum DDoS-Schutz.",
			Ephemeral:   true,
			SelectMenu: &CommunitySelectMenu{
				CustomID:    "zc_community:faq_select:picker",
				Placeholder: "FAQ-Thema auswählen …",
				Options: []CommunitySelectOption{
					{Label: "DDoS-Schutz", Value: "ddos-schutz", Description: "Schutz", Default: true},
					{Label: "Server-Start", Value: "server-start", Description: "Start"},
				},
			},
			Buttons: []CommunityButton{
				{Label: "Diese FAQ per DM", CustomID: "zc_community:dm_faq:ddos-schutz", Style: 1},
				{Label: "Alle FAQs", CustomID: "zc_community:help:general", Style: 2},
			},
		},
	}
	svc := NewService(ServiceOptions{
		Config:    fakeConfigProvider{cfg: RuntimeConfig{PublicKey: pubHex}},
		Community: cp,
		Now:       func() time.Time { return now },
	})

	payload := map[string]any{
		"type":       interactionTypeMessageComponent,
		"guild_id":   "111",
		"channel_id": "222",
		"user":       map[string]any{"id": "42", "username": "max"},
		"data": map[string]any{
			"component_type": 3,
			"custom_id":      "zc_community:faq_select:picker",
			"values":         []string{"ddos-schutz"},
		},
	}
	rec := httptest.NewRecorder()
	svc.HandleInteraction(rec, newSignedRequest(t, priv, now, payload))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	resp := decodeResponse(t, rec)
	if int(resp["type"].(float64)) != responseTypeUpdateMessage {
		t.Fatalf("expected type %d (UpdateMessage), got %v", responseTypeUpdateMessage, resp["type"])
	}
	if cp.helpTopic != "ddos-schutz" {
		t.Fatalf("expected helpTopic ddos-schutz, got %q", cp.helpTopic)
	}
	data := resp["data"].(map[string]any)
	rows := data["components"].([]any)
	if len(rows) != 2 {
		t.Fatalf("expected select row + button row, got %d", len(rows))
	}
	selectComp := rows[0].(map[string]any)["components"].([]any)[0].(map[string]any)
	if int(selectComp["type"].(float64)) != componentSelectMenuType {
		t.Fatalf("expected select menu component type 3, got %v", selectComp["type"])
	}
	opts := selectComp["options"].([]any)
	if len(opts) != 2 || opts[0].(map[string]any)["default"] != true {
		t.Fatalf("unexpected select options: %#v", opts)
	}
}

func TestCommunityTicketClaimAndResolveAuthAndState(t *testing.T) {
	_, priv, pubHex := generateTestKeypair(t)
	now := time.Date(2026, 12, 21, 9, 0, 0, 0, time.UTC)
	base := &fakeCommunityProvider{public: true}
	cp := &fakeTicketCommunityProvider{fakeCommunityProvider: base}
	svc := NewService(ServiceOptions{
		Config: fakeConfigProvider{cfg: RuntimeConfig{
			PublicKey:      pubHex,
			ReviewGuildID:  "111",
			AllowedUserIDs: []string{"999"},
		}},
		Community: cp,
		Now:       func() time.Time { return now },
	})

	ticketMsg := map[string]any{
		"id": "555",
		"embeds": []map[string]any{
			{
				"title": "Support-Ticket ZC-261221-1234 · Test",
				"color": 0x5865F2,
				"fields": []map[string]any{
					{"name": "Ticket-ID", "value": "ZC-261221-1234", "inline": true},
					{"name": "Status", "value": "Offen", "inline": true},
				},
			},
		},
		"components": []map[string]any{
			{
				"type": 1,
				"components": []map[string]any{
					{"type": 2, "style": 1, "label": "Übernehmen", "custom_id": "zc_community:ticket:claim:ZC-261221-1234"},
					{"type": 2, "style": 3, "label": "Als gelöst markieren", "custom_id": "zc_community:ticket:resolve:ZC-261221-1234"},
				},
			},
		},
	}

	t.Run("public user cannot claim ticket even when community is public", func(t *testing.T) {
		payload := map[string]any{
			"type":     interactionTypeMessageComponent,
			"guild_id": "111",
			"user":     map[string]any{"id": "42", "username": "visitor"},
			"data":     map[string]any{"component_type": 2, "custom_id": "zc_community:ticket:claim:ZC-261221-1234"},
			"message":  ticketMsg,
		}
		rec := httptest.NewRecorder()
		svc.HandleInteraction(rec, newSignedRequest(t, priv, now, payload))
		resp := decodeResponse(t, rec)
		data := resp["data"].(map[string]any)
		if int(data["flags"].(float64)) != responseFlagEphemeral {
			t.Fatalf("expected ephemeral rejection")
		}
		if len(cp.ticketActions) != 0 {
			t.Fatalf("did not expect RecordTicketAction for unauthorized user")
		}
	})

	t.Run("authorized staff claims then resolves ticket", func(t *testing.T) {
		claimPayload := map[string]any{
			"type":     interactionTypeMessageComponent,
			"guild_id": "111",
			"user":     map[string]any{"id": "999", "username": "staff"},
			"data":     map[string]any{"component_type": 2, "custom_id": "zc_community:ticket:claim:ZC-261221-1234"},
			"message":  ticketMsg,
		}
		rec := httptest.NewRecorder()
		svc.HandleInteraction(rec, newSignedRequest(t, priv, now, claimPayload))
		resp := decodeResponse(t, rec)
		if int(resp["type"].(float64)) != responseTypeUpdateMessage {
			t.Fatalf("expected UpdateMessage on claim, got %v", resp["type"])
		}
		claimComps := resp["data"].(map[string]any)["components"].([]any)[0].(map[string]any)["components"].([]any)
		if claimComps[0].(map[string]any)["disabled"] != true {
			t.Fatalf("expected claim button disabled after claim")
		}
		if claimComps[1].(map[string]any)["disabled"] == true {
			t.Fatalf("expected resolve button to stay enabled after claim")
		}

		resolvePayload := map[string]any{
			"type":     interactionTypeMessageComponent,
			"guild_id": "111",
			"user":     map[string]any{"id": "999", "username": "staff"},
			"data":     map[string]any{"component_type": 2, "custom_id": "zc_community:ticket:resolve:ZC-261221-1234"},
			"message":  ticketMsg,
		}
		rec2 := httptest.NewRecorder()
		svc.HandleInteraction(rec2, newSignedRequest(t, priv, now, resolvePayload))
		resp2 := decodeResponse(t, rec2)
		if int(resp2["type"].(float64)) != responseTypeUpdateMessage {
			t.Fatalf("expected UpdateMessage on resolve, got %v", resp2["type"])
		}
		resComps := resp2["data"].(map[string]any)["components"].([]any)[0].(map[string]any)["components"].([]any)
		if resComps[0].(map[string]any)["disabled"] != true || resComps[1].(map[string]any)["disabled"] != true {
			t.Fatalf("expected both ticket buttons disabled after resolve: %#v", resComps)
		}
		if len(cp.ticketActions) != 2 || cp.ticketActions[0].action != "claim" || cp.ticketActions[1].action != "resolve" {
			t.Fatalf("unexpected recorded ticket actions: %#v", cp.ticketActions)
		}
	})
}

type fakeSupportGateProvider struct {
	*fakeCommunityProvider
	supportEnabled bool
}

func (f *fakeSupportGateProvider) IsSupportEnabled(context.Context) bool {
	return f.supportEnabled
}

func TestCommunitySupportGateAndTariffsButton(t *testing.T) {
	_, priv, pubHex := generateTestKeypair(t)
	now := time.Date(2026, 12, 21, 9, 0, 0, 0, time.UTC)
	base := &fakeCommunityProvider{
		public:       true,
		tariffsReply: CommunityReply{Title: "Tarife & Pakete", Ephemeral: true},
	}
	cp := &fakeSupportGateProvider{fakeCommunityProvider: base, supportEnabled: false}
	svc := NewService(ServiceOptions{
		Config:    fakeConfigProvider{cfg: RuntimeConfig{PublicKey: pubHex}},
		Community: cp,
		Now:       func() time.Time { return now },
	})

	t.Run("support command blocked when support disabled", func(t *testing.T) {
		payload := map[string]any{
			"type":     interactionTypeAppCommand,
			"guild_id": "111",
			"user":     map[string]any{"id": "42", "username": "max"},
			"data": map[string]any{
				"name":    "zenitcast",
				"options": []map[string]any{{"type": CommandOptionTypeSubCommand, "name": "support"}},
			},
		}
		rec := httptest.NewRecorder()
		svc.HandleInteraction(rec, newSignedRequest(t, priv, now, payload))
		resp := decodeResponse(t, rec)
		if int(resp["type"].(float64)) != responseTypeChannelMessage {
			t.Fatalf("expected ephemeral message, not modal, got type %v", resp["type"])
		}
		if !strings.Contains(resp["data"].(map[string]any)["content"].(string), "Kundenportal") {
			t.Fatalf("expected Kundenportal notice, got %#v", resp["data"])
		}
	})

	t.Run("feedback button blocked when support disabled", func(t *testing.T) {
		payload := map[string]any{
			"type":     interactionTypeMessageComponent,
			"guild_id": "111",
			"user":     map[string]any{"id": "42", "username": "max"},
			"data":     map[string]any{"component_type": 2, "custom_id": "zc_community:feedback:post"},
		}
		rec := httptest.NewRecorder()
		svc.HandleInteraction(rec, newSignedRequest(t, priv, now, payload))
		resp := decodeResponse(t, rec)
		if int(resp["type"].(float64)) != responseTypeChannelMessage {
			t.Fatalf("expected ephemeral message, not modal, got type %v", resp["type"])
		}
		if !strings.Contains(resp["data"].(map[string]any)["content"].(string), "Kundenportal") {
			t.Fatalf("expected Kundenportal notice, got %#v", resp["data"])
		}
	})

	t.Run("tariffs button invokes HandleTariffs", func(t *testing.T) {
		payload := map[string]any{
			"type":     interactionTypeMessageComponent,
			"guild_id": "111",
			"user":     map[string]any{"id": "42", "username": "max"},
			"data":     map[string]any{"component_type": 2, "custom_id": "zc_community:tariffs:view"},
		}
		rec := httptest.NewRecorder()
		svc.HandleInteraction(rec, newSignedRequest(t, priv, now, payload))
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d", rec.Code)
		}
		if !base.tariffsCalled {
			t.Fatalf("expected HandleTariffs to be called")
		}
	})
}
