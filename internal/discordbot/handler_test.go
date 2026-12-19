package discordbot

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

type fakeConfigProvider struct {
	cfg RuntimeConfig
	err error
}

func (f fakeConfigProvider) DiscordBotSettings(context.Context) (RuntimeConfig, error) {
	return f.cfg, f.err
}

type fakeStatusProvider struct {
	summary StatusSummary
	err     error
}

func (f fakeStatusProvider) QueueStatus(context.Context) (StatusSummary, error) {
	return f.summary, f.err
}

type fakeUpcomingProvider struct {
	posts []UpcomingPost
	err   error
	limit int
}

func (f *fakeUpcomingProvider) UpcomingPosts(_ context.Context, limit int) ([]UpcomingPost, error) {
	f.limit = limit
	return f.posts, f.err
}

type fakeIdeaCreator struct {
	called bool
	title  string
	actor  string
	id     string
	err    error
}

func (f *fakeIdeaCreator) CreateIdeaFromDiscord(_ context.Context, title, actor string) (string, error) {
	f.called = true
	f.title = title
	f.actor = actor
	return f.id, f.err
}

type fakeDraftReviewer struct {
	approvedID     uuid.UUID
	approvedActor  string
	rejectedID     uuid.UUID
	rejectedReason string
	rejectedActor  string
	approveErr     error
	rejectErr      error
}

func (f *fakeDraftReviewer) ApproveDraftFromDiscord(_ context.Context, draftID uuid.UUID, actor string) error {
	f.approvedID = draftID
	f.approvedActor = actor
	return f.approveErr
}

func (f *fakeDraftReviewer) RejectDraftFromDiscord(_ context.Context, draftID uuid.UUID, reason, actor string) error {
	f.rejectedID = draftID
	f.rejectedReason = reason
	f.rejectedActor = actor
	return f.rejectErr
}

type auditEntry struct {
	actor      string
	action     string
	targetType string
	targetID   string
	details    map[string]any
}

type fakeAuditRecorder struct {
	entries []auditEntry
}

func (f *fakeAuditRecorder) LogDiscordAction(_ context.Context, actor, action, targetType, targetID string, details map[string]any) {
	f.entries = append(f.entries, auditEntry{
		actor:      actor,
		action:     action,
		targetType: targetType,
		targetID:   targetID,
		details:    details,
	})
}

type fakeReviewPoster struct {
	called    bool
	channelID string
	card      ReviewCard
	err       error
	panicVal  any
}

func (f *fakeReviewPoster) PostReviewCard(_ context.Context, channelID string, card ReviewCard) error {
	f.called = true
	f.channelID = channelID
	f.card = card
	if f.panicVal != nil {
		panic(f.panicVal)
	}
	return f.err
}

func newSignedRequest(t *testing.T, priv ed25519.PrivateKey, now time.Time, payload any) *http.Request {
	t.Helper()
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}
	return newSignedRawRequest(priv, now, raw)
}

func newSignedRawRequest(priv ed25519.PrivateKey, now time.Time, raw []byte) *http.Request {
	ts := strconv.FormatInt(now.Unix(), 10)
	req := httptest.NewRequest(http.MethodPost, "/api/webhooks/discord/interactions", bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Signature-Timestamp", ts)
	req.Header.Set("X-Signature-Ed25519", signBody(priv, ts, raw))
	return req
}

func decodeResponse(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode response JSON %q: %v", rec.Body.String(), err)
	}
	return out
}

func TestHandleInteraction_PingAndSecurity(t *testing.T) {
	_, priv, pubHex := generateTestKeypair(t)
	now := time.Unix(1700000000, 0)

	svc := NewService(ServiceOptions{
		Config: fakeConfigProvider{cfg: RuntimeConfig{PublicKey: pubHex}},
		Now:    func() time.Time { return now },
	})

	t.Run("PING returns PONG", func(t *testing.T) {
		req := newSignedRequest(t, priv, now, map[string]any{"type": 1})
		rec := httptest.NewRecorder()
		svc.HandleInteraction(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
		}
		resp := decodeResponse(t, rec)
		if int(resp["type"].(float64)) != 1 {
			t.Fatalf("expected type 1 PONG, got %v", resp)
		}
	})

	t.Run("oversized body returns 413", func(t *testing.T) {
		big := bytes.Repeat([]byte("a"), int(MaxInteractionBodyBytes)+1)
		req := httptest.NewRequest(http.MethodPost, "/interactions", bytes.NewReader(big))
		rec := httptest.NewRecorder()
		svc.HandleInteraction(rec, req)
		if rec.Code != http.StatusRequestEntityTooLarge {
			t.Fatalf("expected 413, got %d", rec.Code)
		}
	})

	t.Run("missing signature returns 401", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/interactions", bytes.NewReader([]byte(`{"type":1}`)))
		rec := httptest.NewRecorder()
		svc.HandleInteraction(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("expected 401, got %d", rec.Code)
		}
	})

	t.Run("unconfigured public key returns 503", func(t *testing.T) {
		unconfigured := NewService(ServiceOptions{
			Config: fakeConfigProvider{cfg: RuntimeConfig{}},
			Now:    func() time.Time { return now },
		})
		req := newSignedRequest(t, priv, now, map[string]any{"type": 1})
		rec := httptest.NewRecorder()
		unconfigured.HandleInteraction(rec, req)
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("expected 503, got %d", rec.Code)
		}
	})
}

func TestHandleInteraction_SlashCommands(t *testing.T) {
	_, priv, pubHex := generateTestKeypair(t)
	now := time.Unix(1700000000, 0)

	t.Run("status succeeds read-only with empty allowlist", func(t *testing.T) {
		svc := NewService(ServiceOptions{
			Config: fakeConfigProvider{cfg: RuntimeConfig{PublicKey: pubHex}},
			Status: fakeStatusProvider{summary: StatusSummary{
				PendingIdeas:     3,
				InReviewDrafts:   2,
				ScheduledPosts:   5,
				AutopilotEnabled: true,
				AutopilotLabel:   "Aktiv (täglich)",
			}},
			Now: func() time.Time { return now },
		})
		req := newSignedRequest(t, priv, now, map[string]any{
			"type": 2,
			"member": map[string]any{
				"user": map[string]any{"id": "100", "username": "alice"},
			},
			"data": map[string]any{
				"name":    "zenitcast",
				"options": []map[string]any{{"type": 1, "name": "status"}},
			},
		})
		rec := httptest.NewRecorder()
		svc.HandleInteraction(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d", rec.Code)
		}
		body := rec.Body.String()
		if !strings.Contains(body, "Aktiv (täglich)") || !strings.Contains(body, `"flags":64`) {
			t.Fatalf("unexpected status response: %s", body)
		}
	})

	t.Run("next returns upcoming posts via DM interaction", func(t *testing.T) {
		upcoming := &fakeUpcomingProvider{
			posts: []UpcomingPost{
				{ID: "p1", Platform: "linkedin", Title: "Launch Post", ScheduledAt: now.Add(time.Hour)},
			},
		}
		svc := NewService(ServiceOptions{
			Config:   fakeConfigProvider{cfg: RuntimeConfig{PublicKey: pubHex}},
			Upcoming: upcoming,
			Now:      func() time.Time { return now },
		})
		req := newSignedRequest(t, priv, now, map[string]any{
			"type": 2,
			"user": map[string]any{"id": "200", "username": "bob"},
			"data": map[string]any{
				"name":    "zenitcast",
				"options": []map[string]any{{"type": 1, "name": "next"}},
			},
		})
		rec := httptest.NewRecorder()
		svc.HandleInteraction(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d", rec.Code)
		}
		if upcoming.limit != 5 {
			t.Fatalf("expected limit 5, got %d", upcoming.limit)
		}
		body := rec.Body.String()
		if !strings.Contains(body, "Launch Post") || !strings.Contains(body, "linkedin") {
			t.Fatalf("unexpected next response: %s", body)
		}
	})

	t.Run("idea denied when allowlists are both empty", func(t *testing.T) {
		ideas := &fakeIdeaCreator{id: "idea-1"}
		audit := &fakeAuditRecorder{}
		svc := NewService(ServiceOptions{
			Config: fakeConfigProvider{cfg: RuntimeConfig{PublicKey: pubHex}},
			Ideas:  ideas,
			Audit:  audit,
			Now:    func() time.Time { return now },
		})
		req := newSignedRequest(t, priv, now, map[string]any{
			"type": 2,
			"member": map[string]any{
				"user":  map[string]any{"id": "100", "username": "alice"},
				"roles": []string{"role-1"},
			},
			"data": map[string]any{
				"name": "zenitcast",
				"options": []map[string]any{{
					"type":    1,
					"name":    "idea",
					"options": []map[string]any{{"type": 3, "name": "thema", "value": "KI-Trends 2027"}},
				}},
			},
		})
		rec := httptest.NewRecorder()
		svc.HandleInteraction(rec, req)
		if ideas.called {
			t.Fatalf("CreateIdeaFromDiscord must not be called when allowlist is empty")
		}
		if len(audit.entries) != 0 {
			t.Fatalf("audit must not be recorded on denial")
		}
		body := rec.Body.String()
		if !strings.Contains(body, `"flags":64`) || !strings.Contains(body, "deaktiviert") {
			t.Fatalf("expected ephemeral denial message, got: %s", body)
		}
	})

	t.Run("idea denied for unauthorized user", func(t *testing.T) {
		ideas := &fakeIdeaCreator{id: "idea-1"}
		svc := NewService(ServiceOptions{
			Config: fakeConfigProvider{cfg: RuntimeConfig{
				PublicKey:      pubHex,
				AllowedRoleIDs: []string{"role-editor"},
			}},
			Ideas: ideas,
			Now:   func() time.Time { return now },
		})
		req := newSignedRequest(t, priv, now, map[string]any{
			"type": 2,
			"member": map[string]any{
				"user":  map[string]any{"id": "100", "username": "alice"},
				"roles": []string{"role-viewer"},
			},
			"data": map[string]any{
				"name": "zenitcast",
				"options": []map[string]any{{
					"type":    1,
					"name":    "idea",
					"options": []map[string]any{{"type": 3, "name": "thema", "value": "Unauthorized Idea"}},
				}},
			},
		})
		rec := httptest.NewRecorder()
		svc.HandleInteraction(rec, req)
		if ideas.called {
			t.Fatalf("CreateIdeaFromDiscord must not be called for unauthorized caller")
		}
		if !strings.Contains(rec.Body.String(), "keine Berechtigung") {
			t.Fatalf("expected permission denied text, got: %s", rec.Body.String())
		}
	})

	t.Run("idea authorized by role creates idea and logs audit", func(t *testing.T) {
		ideas := &fakeIdeaCreator{id: "idea-42"}
		audit := &fakeAuditRecorder{}
		svc := NewService(ServiceOptions{
			Config: fakeConfigProvider{cfg: RuntimeConfig{
				PublicKey:      pubHex,
				AllowedRoleIDs: []string{"role-editor"},
			}},
			Ideas: ideas,
			Audit: audit,
			Now:   func() time.Time { return now },
		})
		req := newSignedRequest(t, priv, now, map[string]any{
			"type":       2,
			"guild_id":   "g1",
			"channel_id": "c1",
			"member": map[string]any{
				"user":  map[string]any{"id": "777", "username": "editor"},
				"roles": []string{"role-editor"},
			},
			"data": map[string]any{
				"name": "zenitcast",
				"options": []map[string]any{{
					"type":    1,
					"name":    "idea",
					"options": []map[string]any{{"type": 3, "name": "thema", "value": "Kubernetes Tipps"}},
				}},
			},
		})
		rec := httptest.NewRecorder()
		svc.HandleInteraction(rec, req)
		if !ideas.called || ideas.title != "Kubernetes Tipps" || ideas.actor != "discord:777" {
			t.Fatalf("unexpected idea creator call: %+v", ideas)
		}
		if len(audit.entries) != 1 || audit.entries[0].action != "discord.idea.create" || audit.entries[0].targetID != "idea-42" {
			t.Fatalf("unexpected audit entries: %+v", audit.entries)
		}
		if !strings.Contains(rec.Body.String(), "idea-42") || !strings.Contains(rec.Body.String(), `"flags":64`) {
			t.Fatalf("unexpected idea response: %s", rec.Body.String())
		}
	})
}

func TestHandleInteraction_ReviewComponents(t *testing.T) {
	_, priv, pubHex := generateTestKeypair(t)
	now := time.Unix(1700000000, 0)
	draftID := uuid.New()

	baseCfg := RuntimeConfig{
		PublicKey:      pubHex,
		AllowedUserIDs: []string{"user-approver"},
	}

	origComponents := []map[string]any{
		{
			"type": 1,
			"components": []map[string]any{
				{"type": 2, "style": 3, "label": "Freigeben", "custom_id": "zc_review:approve:" + draftID.String()},
				{"type": 2, "style": 4, "label": "Ablehnen", "custom_id": "zc_review:reject:" + draftID.String()},
				{"type": 2, "style": 5, "label": "Im Studio öffnen", "url": "https://studio.example/drafts/" + draftID.String()},
			},
		},
	}

	t.Run("approve updates message, disables buttons, preserves link button, logs audit", func(t *testing.T) {
		reviewer := &fakeDraftReviewer{}
		audit := &fakeAuditRecorder{}
		svc := NewService(ServiceOptions{
			Config:   fakeConfigProvider{cfg: baseCfg},
			Reviewer: reviewer,
			Audit:    audit,
			Now:      func() time.Time { return now },
		})

		req := newSignedRequest(t, priv, now, map[string]any{
			"type": 3,
			"member": map[string]any{
				"user": map[string]any{"id": "user-approver", "username": "claire"},
			},
			"data": map[string]any{
				"component_type": 2,
				"custom_id":      "zc_review:approve:" + draftID.String(),
			},
			"message": map[string]any{
				"embeds":     []map[string]any{{"title": "Neuer Post", "color": 0x5865F2}},
				"components": origComponents,
			},
		})
		rec := httptest.NewRecorder()
		svc.HandleInteraction(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d", rec.Code)
		}
		if reviewer.approvedID != draftID || reviewer.approvedActor != "discord:user-approver" {
			t.Fatalf("unexpected approve call: %+v", reviewer)
		}
		if len(audit.entries) != 1 || audit.entries[0].action != "discord.draft.approve" {
			t.Fatalf("unexpected audit entries: %+v", audit.entries)
		}
		resp := decodeResponse(t, rec)
		if int(resp["type"].(float64)) != responseTypeUpdateMessage {
			t.Fatalf("expected UPDATE_MESSAGE type 7, got %v", resp["type"])
		}
		if !strings.Contains(rec.Body.String(), "Freigegeben von @claire") {
			t.Fatalf("expected approval badge, got %s", rec.Body.String())
		}
		data := resp["data"].(map[string]any)
		rows := data["components"].([]any)
		comps := rows[0].(map[string]any)["components"].([]any)
		if comps[0].(map[string]any)["disabled"] != true {
			t.Fatalf("expected approve button disabled")
		}
		if comps[1].(map[string]any)["disabled"] != true {
			t.Fatalf("expected reject button disabled")
		}
		if comps[2].(map[string]any)["disabled"] == true {
			t.Fatalf("link button must remain enabled")
		}
	})

	t.Run("reject updates message and logs audit", func(t *testing.T) {
		reviewer := &fakeDraftReviewer{}
		audit := &fakeAuditRecorder{}
		svc := NewService(ServiceOptions{
			Config:   fakeConfigProvider{cfg: baseCfg},
			Reviewer: reviewer,
			Audit:    audit,
			Now:      func() time.Time { return now },
		})

		req := newSignedRequest(t, priv, now, map[string]any{
			"type": 3,
			"user": map[string]any{"id": "user-approver", "global_name": "Claire"},
			"data": map[string]any{
				"component_type": 2,
				"custom_id":      "zc_review:reject:" + draftID.String(),
			},
		})
		rec := httptest.NewRecorder()
		svc.HandleInteraction(rec, req)
		if reviewer.rejectedID != draftID || reviewer.rejectedActor != "discord:user-approver" {
			t.Fatalf("unexpected reject call: %+v", reviewer)
		}
		if len(audit.entries) != 1 || audit.entries[0].action != "discord.draft.reject" {
			t.Fatalf("unexpected audit entries: %+v", audit.entries)
		}
		if !strings.Contains(rec.Body.String(), "Abgelehnt von @Claire") {
			t.Fatalf("expected rejection badge, got %s", rec.Body.String())
		}
	})

	t.Run("invalid UUID returns ephemeral error", func(t *testing.T) {
		reviewer := &fakeDraftReviewer{}
		svc := NewService(ServiceOptions{
			Config:   fakeConfigProvider{cfg: baseCfg},
			Reviewer: reviewer,
			Now:      func() time.Time { return now },
		})
		req := newSignedRequest(t, priv, now, map[string]any{
			"type": 3,
			"user": map[string]any{"id": "user-approver", "username": "claire"},
			"data": map[string]any{
				"component_type": 2,
				"custom_id":      "zc_review:approve:not-a-uuid",
			},
		})
		rec := httptest.NewRecorder()
		svc.HandleInteraction(rec, req)
		if reviewer.approvedID != uuid.Nil {
			t.Fatalf("reviewer must not be called for invalid UUID")
		}
		if !strings.Contains(rec.Body.String(), `"flags":64`) || !strings.Contains(rec.Body.String(), "Ungültige Entwurfs-ID") {
			t.Fatalf("expected ephemeral invalid UUID response, got %s", rec.Body.String())
		}
	})

	t.Run("unauthorized component click denied", func(t *testing.T) {
		reviewer := &fakeDraftReviewer{}
		svc := NewService(ServiceOptions{
			Config:   fakeConfigProvider{cfg: baseCfg},
			Reviewer: reviewer,
			Now:      func() time.Time { return now },
		})
		req := newSignedRequest(t, priv, now, map[string]any{
			"type": 3,
			"user": map[string]any{"id": "intruder", "username": "mallory"},
			"data": map[string]any{
				"component_type": 2,
				"custom_id":      "zc_review:approve:" + draftID.String(),
			},
		})
		rec := httptest.NewRecorder()
		svc.HandleInteraction(rec, req)
		if reviewer.approvedID != uuid.Nil {
			t.Fatalf("reviewer must not be called for unauthorized user")
		}
		if !strings.Contains(rec.Body.String(), `"flags":64`) || !strings.Contains(rec.Body.String(), "keine Berechtigung") {
			t.Fatalf("expected ephemeral denial, got %s", rec.Body.String())
		}
	})

	t.Run("empty allowlist denies component click", func(t *testing.T) {
		reviewer := &fakeDraftReviewer{}
		svc := NewService(ServiceOptions{
			Config:   fakeConfigProvider{cfg: RuntimeConfig{PublicKey: pubHex}},
			Reviewer: reviewer,
			Now:      func() time.Time { return now },
		})
		req := newSignedRequest(t, priv, now, map[string]any{
			"type": 3,
			"user": map[string]any{"id": "user-approver", "username": "claire"},
			"data": map[string]any{
				"component_type": 2,
				"custom_id":      "zc_review:approve:" + draftID.String(),
			},
		})
		rec := httptest.NewRecorder()
		svc.HandleInteraction(rec, req)
		if reviewer.approvedID != uuid.Nil {
			t.Fatalf("reviewer must not be called when allowlist is empty")
		}
		if !strings.Contains(rec.Body.String(), "deaktiviert") {
			t.Fatalf("expected empty allowlist denial, got %s", rec.Body.String())
		}
	})
}

func TestBuildReviewCardPayload(t *testing.T) {
	draftID := uuid.New()

	t.Run("with valid studio URL", func(t *testing.T) {
		payload := BuildReviewCardPayload(ReviewCard{
			DraftID:   draftID,
			Platform:  "linkedin",
			Title:     "Release 2.0",
			Excerpt:   "Alle Neuerungen im Überblick",
			Author:    "Redaktion",
			StudioURL: "https://zenitcast.example/drafts/123",
		}, 0x123456)

		embeds := payload["embeds"].([]map[string]any)
		if embeds[0]["color"] != 0x123456 {
			t.Fatalf("unexpected embed color: %v", embeds[0]["color"])
		}
		rows := payload["components"].([]map[string]any)
		buttons := rows[0]["components"].([]map[string]any)
		if len(buttons) != 3 {
			t.Fatalf("expected 3 buttons (approve, reject, studio link), got %d", len(buttons))
		}
		if buttons[0]["custom_id"] != "zc_review:approve:"+draftID.String() || buttons[0]["style"] != 3 {
			t.Fatalf("unexpected approve button: %+v", buttons[0])
		}
		if buttons[1]["custom_id"] != "zc_review:reject:"+draftID.String() || buttons[1]["style"] != 4 {
			t.Fatalf("unexpected reject button: %+v", buttons[1])
		}
		if buttons[2]["style"] != 5 || buttons[2]["url"] != "https://zenitcast.example/drafts/123" {
			t.Fatalf("unexpected link button: %+v", buttons[2])
		}
	})

	t.Run("invalid studio URL omitted and default color applied", func(t *testing.T) {
		payload := BuildReviewCardPayload(ReviewCard{
			DraftID:   draftID,
			Title:     "Unsafe Link",
			StudioURL: "javascript:alert(1)",
		}, 0)

		embeds := payload["embeds"].([]map[string]any)
		if embeds[0]["color"] != 0x5865F2 {
			t.Fatalf("expected default blurple color, got %v", embeds[0]["color"])
		}
		if _, hasURL := embeds[0]["url"]; hasURL {
			t.Fatalf("invalid URL must not be placed on embed")
		}
		rows := payload["components"].([]map[string]any)
		buttons := rows[0]["components"].([]map[string]any)
		if len(buttons) != 2 {
			t.Fatalf("expected only 2 buttons when studio URL invalid, got %d", len(buttons))
		}
	})
}

func TestNotifyDraftReady(t *testing.T) {
	draftID := uuid.New()
	secretToken := "super-secret-bot-token-xyz"
	card := ReviewCard{DraftID: draftID, Title: "Test"}

	t.Run("configured posts review card", func(t *testing.T) {
		poster := &fakeReviewPoster{}
		svc := NewService(ServiceOptions{
			Config: fakeConfigProvider{cfg: RuntimeConfig{
				BotToken:        secretToken,
				ReviewChannelID: "555666",
			}},
			Poster: poster,
		})
		svc.NotifyDraftReady(context.Background(), card)
		if !poster.called || poster.channelID != "555666" || poster.card.DraftID != draftID {
			t.Fatalf("expected review card to be posted, got: %+v", poster)
		}
	})

	t.Run("unconfigured is no-op", func(t *testing.T) {
		poster := &fakeReviewPoster{}
		svc := NewService(ServiceOptions{
			Config: fakeConfigProvider{cfg: RuntimeConfig{}},
			Poster: poster,
		})
		svc.NotifyDraftReady(context.Background(), card)
		if poster.called {
			t.Fatalf("poster must not be called when unconfigured")
		}
	})

	t.Run("error redacts bot token and does not panic", func(t *testing.T) {
		var logBuf bytes.Buffer
		logger := slog.New(slog.NewTextHandler(&logBuf, nil))
		poster := &fakeReviewPoster{err: errors.New("upstream failed with Bot " + secretToken)}
		svc := NewService(ServiceOptions{
			Config: fakeConfigProvider{cfg: RuntimeConfig{
				BotToken:        secretToken,
				ReviewChannelID: "555666",
			}},
			Poster: poster,
			Logger: logger,
		})
		svc.NotifyDraftReady(context.Background(), card)
		if strings.Contains(logBuf.String(), secretToken) {
			t.Fatalf("bot token leaked into logs: %s", logBuf.String())
		}
		if !strings.Contains(logBuf.String(), "[REDACTED]") {
			t.Fatalf("expected redacted marker in logs: %s", logBuf.String())
		}
	})

	t.Run("panic in poster is recovered", func(t *testing.T) {
		var logBuf bytes.Buffer
		logger := slog.New(slog.NewTextHandler(&logBuf, nil))
		poster := &fakeReviewPoster{panicVal: "kaboom"}
		svc := NewService(ServiceOptions{
			Config: fakeConfigProvider{cfg: RuntimeConfig{
				BotToken:        secretToken,
				ReviewChannelID: "555666",
			}},
			Poster: poster,
			Logger: logger,
		})
		svc.NotifyDraftReady(context.Background(), card)
		if !strings.Contains(logBuf.String(), "panic") {
			t.Fatalf("expected panic warning in log, got: %s", logBuf.String())
		}
	})
}
