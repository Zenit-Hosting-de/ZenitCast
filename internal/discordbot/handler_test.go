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
	"sync"
	"testing"
	"time"
	"unicode/utf8"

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
	mu    sync.Mutex
	posts []UpcomingPost
	err   error
	limit int
}

func (f *fakeUpcomingProvider) UpcomingPosts(_ context.Context, limit int) ([]UpcomingPost, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.limit = limit
	return f.posts, f.err
}

type fakeReviewQueueLister struct {
	mu     sync.Mutex
	items  []PendingReviewItem
	err    error
	limit  int
	called bool
}

func (f *fakeReviewQueueLister) ListPendingReview(_ context.Context, limit int) ([]PendingReviewItem, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.called = true
	f.limit = limit
	return f.items, f.err
}

type fakeIdeaCreator struct {
	mu     sync.Mutex
	called bool
	title  string
	actor  string
	id     string
	err    error
}

func (f *fakeIdeaCreator) CreateIdeaFromDiscord(_ context.Context, title, actor string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.called = true
	f.title = title
	f.actor = actor
	return f.id, f.err
}

type fakeDraftReviewer struct {
	mu             sync.Mutex
	approvedID     uuid.UUID
	approvedActor  string
	rejectedID     uuid.UUID
	rejectedReason string
	rejectedActor  string
	approveErr     error
	rejectErr      error
}

func (f *fakeDraftReviewer) ApproveDraftFromDiscord(_ context.Context, draftID uuid.UUID, actor string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.approvedID = draftID
	f.approvedActor = actor
	return f.approveErr
}

func (f *fakeDraftReviewer) RejectDraftFromDiscord(_ context.Context, draftID uuid.UUID, reason, actor string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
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
	mu      sync.Mutex
	entries []auditEntry
}

func (f *fakeAuditRecorder) LogDiscordAction(_ context.Context, actor, action, targetType, targetID string, details map[string]any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.entries = append(f.entries, auditEntry{
		actor:      actor,
		action:     action,
		targetType: targetType,
		targetID:   targetID,
		details:    details,
	})
}

type fakeReviewPoster struct {
	mu        sync.Mutex
	called    bool
	channelID string
	card      ReviewCard
	err       error
	panicVal  any
}

func (f *fakeReviewPoster) PostReviewCard(_ context.Context, channelID string, card ReviewCard) error {
	f.mu.Lock()
	f.called = true
	f.channelID = channelID
	f.card = card
	panicVal := f.panicVal
	err := f.err
	f.mu.Unlock()
	if panicVal != nil {
		panic(panicVal)
	}
	return err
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
		assertNoAllowedMentions(t, decodeResponse(t, rec))
		resp := decodeResponse(t, rec)
		embed := resp["data"].(map[string]any)["embeds"].([]any)[0].(map[string]any)
		if footer, _ := embed["footer"].(map[string]any)["text"].(string); footer != "ZenitCast" {
			t.Fatalf("expected footer ZenitCast, got %q", footer)
		}
		if embed["timestamp"] != now.UTC().Format(time.RFC3339) {
			t.Fatalf("expected deterministic timestamp, got %v", embed["timestamp"])
		}
		fields := embed["fields"].([]any)
		if len(fields) != 4 {
			t.Fatalf("expected 4 structured status fields, got %d", len(fields))
		}
		wantFields := []struct {
			name  string
			value string
		}{
			{"Ideen", "**3** offen"},
			{"Im Review", "**2** Entwürfe"},
			{"Geplant", "**5** Beiträge"},
			{"Autopilot", "Aktiv (täglich)"},
		}
		for i, want := range wantFields {
			f := fields[i].(map[string]any)
			if f["name"] != want.name || f["value"] != want.value {
				t.Fatalf("field %d: expected (%q, %q), got (%v, %v)", i, want.name, want.value, f["name"], f["value"])
			}
		}
	})

	t.Run("status handles singular, zero, negative clamp and autopilot label prefix", func(t *testing.T) {
		svc := NewService(ServiceOptions{
			Config: fakeConfigProvider{cfg: RuntimeConfig{PublicKey: pubHex}},
			Status: fakeStatusProvider{summary: StatusSummary{
				PendingIdeas:     -2,
				InReviewDrafts:   1,
				ScheduledPosts:   1,
				AutopilotEnabled: true,
				AutopilotLabel:   "Mo–Fr 09:00",
			}},
			Now: func() time.Time { return now },
		})
		req := newSignedRequest(t, priv, now, map[string]any{
			"type": 2,
			"user": map[string]any{"id": "100", "username": "alice"},
			"data": map[string]any{
				"name":    "zenitcast",
				"options": []map[string]any{{"type": 1, "name": "status"}},
			},
		})
		rec := httptest.NewRecorder()
		svc.HandleInteraction(rec, req)
		resp := decodeResponse(t, rec)
		assertNoAllowedMentions(t, resp)
		embed := resp["data"].(map[string]any)["embeds"].([]any)[0].(map[string]any)
		fields := embed["fields"].([]any)
		if fields[0].(map[string]any)["value"] != "**0** offen" {
			t.Fatalf("expected clamped zero ideas, got %v", fields[0])
		}
		if fields[1].(map[string]any)["value"] != "**1** Entwurf" {
			t.Fatalf("expected singular Entwurf, got %v", fields[1])
		}
		if fields[2].(map[string]any)["value"] != "**1** Beitrag" {
			t.Fatalf("expected singular Beitrag, got %v", fields[2])
		}
		if fields[3].(map[string]any)["value"] != "Aktiv — Mo–Fr 09:00" {
			t.Fatalf("expected prefixed autopilot label, got %v", fields[3])
		}
	})

	t.Run("status empty pipeline and disabled autopilot", func(t *testing.T) {
		embed := formatStatusEmbed(StatusSummary{}, 0x5865F2, now)
		if desc, _ := embed["description"].(string); !strings.Contains(desc, "keine offenen Elemente") {
			t.Fatalf("expected empty pipeline description, got %q", desc)
		}
		fields := embed["fields"].([]map[string]any)
		if fields[3]["value"] != "Deaktiviert" {
			t.Fatalf("expected Deaktiviert, got %v", fields[3]["value"])
		}
	})

	t.Run("status denied for unauthorized user when allowlist configured", func(t *testing.T) {
		svc := NewService(ServiceOptions{
			Config: fakeConfigProvider{cfg: RuntimeConfig{
				PublicKey:      pubHex,
				AllowedUserIDs: []string{"allowed-1"},
			}},
			Status: fakeStatusProvider{summary: StatusSummary{PendingIdeas: 1}},
			Now:    func() time.Time { return now },
		})
		req := newSignedRequest(t, priv, now, map[string]any{
			"type": 2,
			"user": map[string]any{"id": "other", "username": "eve"},
			"data": map[string]any{
				"name":    "zenitcast",
				"options": []map[string]any{{"type": 1, "name": "status"}},
			},
		})
		rec := httptest.NewRecorder()
		svc.HandleInteraction(rec, req)
		resp := decodeResponse(t, rec)
		assertNoAllowedMentions(t, resp)
		if !strings.Contains(rec.Body.String(), "keine Berechtigung") {
			t.Fatalf("expected RBAC denial, got %s", rec.Body.String())
		}
	})

	t.Run("next returns upcoming posts with relative time hints via DM interaction", func(t *testing.T) {
		upcoming := &fakeUpcomingProvider{
			posts: []UpcomingPost{
				{ID: "p0", Platform: "mastodon", Title: "Sofort fällig", ScheduledAt: now.Add(-5 * time.Minute)},
				{ID: "p1", Platform: "bluesky", Title: "Kurzfristig", ScheduledAt: now.Add(45 * time.Minute)},
				{ID: "p2", Platform: "linkedin", Title: "Launch  Post\n2.0", ScheduledAt: now.Add(3 * time.Hour)},
				{ID: "p3", Platform: "reddit", Title: "Übermorgen", ScheduledAt: now.Add(49 * time.Hour)},
				{ID: "p4", Platform: "discord", Title: "Ohne Termin"},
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
		resp := decodeResponse(t, rec)
		assertNoAllowedMentions(t, resp)
		embed := resp["data"].(map[string]any)["embeds"].([]any)[0].(map[string]any)
		desc, _ := embed["description"].(string)
		for _, want := range []string{
			"(fällig)",
			"(in 45 Min.)",
			"Launch Post 2.0",
			"(in 3 Std.)",
			"(in 2 Tagen)",
			"Zeitpunkt offen",
			"linkedin",
		} {
			if !strings.Contains(desc, want) {
				t.Fatalf("expected %q in next description, got:\n%s", want, desc)
			}
		}
		if footer, _ := embed["footer"].(map[string]any)["text"].(string); footer != "ZenitCast" {
			t.Fatalf("expected footer ZenitCast, got %q", footer)
		}
	})

	t.Run("next returns friendly empty state when nothing scheduled", func(t *testing.T) {
		upcoming := &fakeUpcomingProvider{posts: nil}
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
		resp := decodeResponse(t, rec)
		assertNoAllowedMentions(t, resp)
		embed := resp["data"].(map[string]any)["embeds"].([]any)[0].(map[string]any)
		desc, _ := embed["description"].(string)
		if !strings.Contains(desc, "keine Veröffentlichungen geplant") || !strings.Contains(desc, "/zenitcast idea") {
			t.Fatalf("expected friendly empty state, got: %q", desc)
		}
		if footer, _ := embed["footer"].(map[string]any)["text"].(string); footer != "ZenitCast" {
			t.Fatalf("expected footer ZenitCast, got %q", footer)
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
		assertNoAllowedMentions(t, decodeResponse(t, rec))
	})

	t.Run("idea trims and collapses whitespace before saving", func(t *testing.T) {
		ideas := &fakeIdeaCreator{id: "idea-99"}
		audit := &fakeAuditRecorder{}
		svc := NewService(ServiceOptions{
			Config: fakeConfigProvider{cfg: RuntimeConfig{
				PublicKey:      pubHex,
				AllowedUserIDs: []string{"777"},
			}},
			Ideas: ideas,
			Audit: audit,
			Now:   func() time.Time { return now },
		})
		req := newSignedRequest(t, priv, now, map[string]any{
			"type": 2,
			"user": map[string]any{"id": "777", "username": "editor"},
			"data": map[string]any{
				"name": "zenitcast",
				"options": []map[string]any{{
					"type":    1,
					"name":    "idea",
					"options": []map[string]any{{"type": 3, "name": "thema", "value": "  KI-Trends\t\n  2027   für   Teams \u00a0 "}},
				}},
			},
		})
		rec := httptest.NewRecorder()
		svc.HandleInteraction(rec, req)
		if !ideas.called || ideas.title != "KI-Trends 2027 für Teams" {
			t.Fatalf("expected collapsed idea title, got called=%v title=%q", ideas.called, ideas.title)
		}
		if len(audit.entries) != 1 || audit.entries[0].details["title"] != "KI-Trends 2027 für Teams" {
			t.Fatalf("expected normalized title in audit details, got %+v", audit.entries)
		}
		assertNoAllowedMentions(t, decodeResponse(t, rec))
	})

	t.Run("idea rejects blank and whitespace-only thema", func(t *testing.T) {
		ideas := &fakeIdeaCreator{id: "idea-x"}
		svc := NewService(ServiceOptions{
			Config: fakeConfigProvider{cfg: RuntimeConfig{
				PublicKey:      pubHex,
				AllowedUserIDs: []string{"777"},
			}},
			Ideas: ideas,
			Now:   func() time.Time { return now },
		})
		for _, raw := range []string{"", "   \t\n\u00a0  "} {
			req := newSignedRequest(t, priv, now, map[string]any{
				"type": 2,
				"user": map[string]any{"id": "777", "username": "editor"},
				"data": map[string]any{
					"name": "zenitcast",
					"options": []map[string]any{{
						"type":    1,
						"name":    "idea",
						"options": []map[string]any{{"type": 3, "name": "thema", "value": raw}},
					}},
				},
			})
			rec := httptest.NewRecorder()
			svc.HandleInteraction(rec, req)
			if ideas.called {
				t.Fatalf("CreateIdeaFromDiscord must not be called for blank thema %q", raw)
			}
			resp := decodeResponse(t, rec)
			assertNoAllowedMentions(t, resp)
			if !strings.Contains(rec.Body.String(), "nicht-leeres Thema") || !strings.Contains(rec.Body.String(), `"flags":64`) {
				t.Fatalf("expected German blank validation message for %q, got: %s", raw, rec.Body.String())
			}
		}
	})

	t.Run("idea validates rune length after collapsing whitespace", func(t *testing.T) {
		ideas := &fakeIdeaCreator{id: "idea-len"}
		svc := NewService(ServiceOptions{
			Config: fakeConfigProvider{cfg: RuntimeConfig{
				PublicKey:      pubHex,
				AllowedUserIDs: []string{"777"},
			}},
			Ideas: ideas,
			Now:   func() time.Time { return now },
		})

		tooLong := strings.Repeat("ä", maxIdeaTitleRunes+1)
		reqTooLong := newSignedRequest(t, priv, now, map[string]any{
			"type": 2,
			"user": map[string]any{"id": "777", "username": "editor"},
			"data": map[string]any{
				"name": "zenitcast",
				"options": []map[string]any{{
					"type":    1,
					"name":    "idea",
					"options": []map[string]any{{"type": 3, "name": "thema", "value": tooLong}},
				}},
			},
		})
		rec := httptest.NewRecorder()
		svc.HandleInteraction(rec, reqTooLong)
		if ideas.called {
			t.Fatalf("CreateIdeaFromDiscord must not be called for oversized thema")
		}
		assertNoAllowedMentions(t, decodeResponse(t, rec))
		if !strings.Contains(rec.Body.String(), "201 von maximal 200 Zeichen") {
			t.Fatalf("expected German length validation message, got: %s", rec.Body.String())
		}

		exactWithPadding := "   " + strings.Repeat("ö", 100) + "   " + strings.Repeat("ü", 99) + "   "
		reqExact := newSignedRequest(t, priv, now, map[string]any{
			"type": 2,
			"user": map[string]any{"id": "777", "username": "editor"},
			"data": map[string]any{
				"name": "zenitcast",
				"options": []map[string]any{{
					"type":    1,
					"name":    "idea",
					"options": []map[string]any{{"type": 3, "name": "thema", "value": exactWithPadding}},
				}},
			},
		})
		rec = httptest.NewRecorder()
		svc.HandleInteraction(rec, reqExact)
		if !ideas.called || len([]rune(ideas.title)) != maxIdeaTitleRunes {
			t.Fatalf("expected exact 200-rune collapsed idea to succeed, got called=%v runes=%d", ideas.called, len([]rune(ideas.title)))
		}
	})
}

func assertNoAllowedMentions(t *testing.T, resp map[string]any) {
	t.Helper()
	data, ok := resp["data"].(map[string]any)
	if !ok {
		t.Fatalf("missing response data: %#v", resp)
	}
	am, ok := data["allowed_mentions"].(map[string]any)
	if !ok {
		t.Fatalf("missing allowed_mentions in response data: %#v", data)
	}
	parse, ok := am["parse"].([]any)
	if !ok || len(parse) != 0 {
		t.Fatalf("expected allowed_mentions.parse to be empty slice, got: %#v", am["parse"])
	}
}

func TestFormatRelativeTimeDE(t *testing.T) {
	now := time.Unix(1700000000, 0)
	tests := []struct {
		name   string
		offset time.Duration
		want   string
	}{
		{"past", -10 * time.Minute, "fällig"},
		{"exact now", 0, "fällig"},
		{"under minute", 30 * time.Second, "in unter 1 Min."},
		{"1 minute", time.Minute, "in 1 Min."},
		{"45 minutes", 45 * time.Minute, "in 45 Min."},
		{"1 hour", time.Hour, "in 1 Std."},
		{"3 hours", 3*time.Hour + 20*time.Minute, "in 3 Std."},
		{"23 hours", 23*time.Hour + 59*time.Minute, "in 23 Std."},
		{"1 day", 24 * time.Hour, "in 1 Tag"},
		{"2 days", 48 * time.Hour, "in 2 Tagen"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := formatRelativeTimeDE(now, now.Add(tc.offset)); got != tc.want {
				t.Fatalf("formatRelativeTimeDE(%v) = %q, want %q", tc.offset, got, tc.want)
			}
		})
	}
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
		var logMu sync.Mutex
		var logBuf bytes.Buffer
		logger := slog.New(slog.NewTextHandler(&lockedWriter{mu: &logMu, buf: &logBuf}, nil))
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
		logMu.Lock()
		logs := logBuf.String()
		logMu.Unlock()
		if strings.Contains(logs, secretToken) {
			t.Fatalf("bot token leaked into logs: %s", logs)
		}
		if !strings.Contains(logs, "[REDACTED]") {
			t.Fatalf("expected redacted marker in logs: %s", logs)
		}
	})

	t.Run("panic in poster is recovered", func(t *testing.T) {
		var logMu sync.Mutex
		var logBuf bytes.Buffer
		logger := slog.New(slog.NewTextHandler(&lockedWriter{mu: &logMu, buf: &logBuf}, nil))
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
		logMu.Lock()
		logs := logBuf.String()
		logMu.Unlock()
		if !strings.Contains(logs, "panic") {
			t.Fatalf("expected panic warning in log, got: %s", logs)
		}
	})
}

func TestHandleInteraction_QueueAndHelpAndStatusCount(t *testing.T) {
	_, priv, pubHex := generateTestKeypair(t)
	now := time.Unix(1700000000, 0)
	botToken := "queue-secret-token-42"

	t.Run("queue lists up to 5 drafts with preview, age, and studio deep-links", func(t *testing.T) {
		id1 := uuid.New()
		id2 := uuid.New()
		id3 := uuid.New()
		id4 := uuid.New()
		id6 := uuid.New()
		longPreview := "Langer\tVorschautext\nmit " + strings.Repeat("ä", 200) + " " + botToken
		queue := &fakeReviewQueueLister{
			items: []PendingReviewItem{
				{DraftID: id1, Platform: "mastodon", Preview: "Hallo\x00Welt  \nmit   Umbrüchen " + botToken, CreatedAt: now.Add(-20 * time.Second)},
				{DraftID: id2, Platform: "bluesky", Preview: longPreview, CreatedAt: now.Add(-15 * time.Minute)},
				{DraftID: id3, Platform: "linkedin", Preview: "", CreatedAt: now.Add(-3 * time.Hour)},
				{DraftID: id4, Platform: "", Preview: "Gestern eingereicht", CreatedAt: now.Add(-26 * time.Hour)},
				{DraftID: uuid.Nil, Platform: "reddit", Preview: "Ohne ID und Datum"},
				{DraftID: id6, Platform: "x", Preview: "Darf nicht erscheinen", CreatedAt: now.Add(-72 * time.Hour)},
			},
		}
		svc := NewService(ServiceOptions{
			Config:      fakeConfigProvider{cfg: RuntimeConfig{PublicKey: pubHex, BotToken: botToken}},
			QueueLister: queue,
			PublicURL:   "https://studio.example/zenitcast/",
			Now:         func() time.Time { return now },
		})

		req := newSignedRequest(t, priv, now, map[string]any{
			"type": 2,
			"user": map[string]any{"id": "200", "username": "bob"},
			"data": map[string]any{
				"name":    "zenitcast",
				"options": []map[string]any{{"type": 1, "name": "queue"}},
			},
		})
		rec := httptest.NewRecorder()
		svc.HandleInteraction(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
		}
		queue.mu.Lock()
		gotLimit := queue.limit
		queue.mu.Unlock()
		if gotLimit != queueLimit {
			t.Fatalf("expected limit %d, got %d", queueLimit, gotLimit)
		}
		resp := decodeResponse(t, rec)
		assertNoAllowedMentions(t, resp)
		if !strings.Contains(rec.Body.String(), `"flags":64`) {
			t.Fatalf("expected ephemeral queue response")
		}
		embed := resp["data"].(map[string]any)["embeds"].([]any)[0].(map[string]any)
		if embed["title"] != "Review-Warteschlange" {
			t.Fatalf("unexpected title: %v", embed["title"])
		}
		if embed["timestamp"] != now.UTC().Format(time.RFC3339) {
			t.Fatalf("expected deterministic timestamp, got %v", embed["timestamp"])
		}
		if footer, _ := embed["footer"].(map[string]any)["text"].(string); footer != "ZenitCast" {
			t.Fatalf("expected footer ZenitCast, got %q", footer)
		}
		desc, _ := embed["description"].(string)
		for _, want := range []string{
			"**1. [mastodon]** · gerade eben · [Im Studio öffnen](https://studio.example/zenitcast/review/" + id1.String() + ")",
			"Hallo Welt mit Umbrüchen [REDACTED]",
			"**2. [bluesky]** · vor 15 Min. · [Im Studio öffnen](https://studio.example/zenitcast/review/" + id2.String() + ")",
			"**3. [linkedin]** · vor 3 Std. · [Im Studio öffnen](https://studio.example/zenitcast/review/" + id3.String() + ")",
			"Kein Vorschautext verfügbar",
			"**4. [Allgemein]** · vor 1 Tag · [Im Studio öffnen](https://studio.example/zenitcast/review/" + id4.String() + ")",
			"**5. [reddit]** · Alter unbekannt",
		} {
			if !strings.Contains(desc, want) {
				t.Fatalf("expected %q in queue description, got:\n%s", want, desc)
			}
		}
		if strings.Contains(desc, botToken) || strings.Contains(desc, "Darf nicht erscheinen") || strings.Contains(desc, id6.String()) {
			t.Fatalf("secret or 6th item leaked in queue description:\n%s", desc)
		}
		if strings.Contains(desc, "/review/"+uuid.Nil.String()) {
			t.Fatalf("nil DraftID must not produce Studio deep-link:\n%s", desc)
		}
	})

	t.Run("queue omits deep-links when PublicURL is empty or invalid", func(t *testing.T) {
		draftID := uuid.New()
		queue := &fakeReviewQueueLister{
			items: []PendingReviewItem{{DraftID: draftID, Platform: "mastodon", Preview: "Test", CreatedAt: now.Add(-5 * time.Minute)}},
		}
		for _, pub := range []string{"", "javascript:alert(1)", "ftp://example.com"} {
			svc := NewService(ServiceOptions{
				Config:      fakeConfigProvider{cfg: RuntimeConfig{PublicKey: pubHex}},
				QueueLister: queue,
				PublicURL:   pub,
				Now:         func() time.Time { return now },
			})
			req := newSignedRequest(t, priv, now, map[string]any{
				"type": 2,
				"user": map[string]any{"id": "200"},
				"data": map[string]any{"name": "zenitcast", "options": []map[string]any{{"type": 1, "name": "queue"}}},
			})
			rec := httptest.NewRecorder()
			svc.HandleInteraction(rec, req)
			if strings.Contains(rec.Body.String(), "Im Studio öffnen") || strings.Contains(rec.Body.String(), "javascript:") {
				t.Fatalf("invalid/empty PublicURL %q must not emit link: %s", pub, rec.Body.String())
			}
		}
	})

	t.Run("queue empty state and nil QueueLister fallback", func(t *testing.T) {
		svcEmpty := NewService(ServiceOptions{
			Config:      fakeConfigProvider{cfg: RuntimeConfig{PublicKey: pubHex}},
			QueueLister: &fakeReviewQueueLister{},
			Now:         func() time.Time { return now },
		})
		req := newSignedRequest(t, priv, now, map[string]any{
			"type": 2,
			"user": map[string]any{"id": "200"},
			"data": map[string]any{"name": "zenitcast", "options": []map[string]any{{"type": 1, "name": "queue"}}},
		})
		rec := httptest.NewRecorder()
		svcEmpty.HandleInteraction(rec, req)
		assertNoAllowedMentions(t, decodeResponse(t, rec))
		if !strings.Contains(rec.Body.String(), "warten keine Entwürfe auf Freigabe") {
			t.Fatalf("expected empty queue message, got: %s", rec.Body.String())
		}

		svcNil := NewService(ServiceOptions{
			Config: fakeConfigProvider{cfg: RuntimeConfig{PublicKey: pubHex}},
			Now:    func() time.Time { return now },
		})
		req = newSignedRequest(t, priv, now, map[string]any{
			"type": 2,
			"user": map[string]any{"id": "200"},
			"data": map[string]any{"name": "zenitcast", "options": []map[string]any{{"type": 1, "name": "queue"}}},
		})
		rec = httptest.NewRecorder()
		svcNil.HandleInteraction(rec, req)
		assertNoAllowedMentions(t, decodeResponse(t, rec))
		if !strings.Contains(rec.Body.String(), "nicht verfügbar") {
			t.Fatalf("expected graceful nil QueueLister message, got: %s", rec.Body.String())
		}
	})

	t.Run("queue respects DM vs guild RBAC", func(t *testing.T) {
		queue := &fakeReviewQueueLister{
			items: []PendingReviewItem{{DraftID: uuid.New(), Platform: "mastodon", Preview: "Geheim"}},
		}
		svc := NewService(ServiceOptions{
			Config: fakeConfigProvider{cfg: RuntimeConfig{
				PublicKey:      pubHex,
				ReviewGuildID:  "g-main",
				AllowedRoleIDs: []string{"role-editor"},
			}},
			QueueLister: queue,
			Now:         func() time.Time { return now },
		})

		// Foreign guild denied.
		reqForeign := newSignedRequest(t, priv, now, map[string]any{
			"type":     2,
			"guild_id": "g-other",
			"member":   map[string]any{"user": map[string]any{"id": "u1"}, "roles": []string{"role-editor"}},
			"data":     map[string]any{"name": "zenitcast", "options": []map[string]any{{"type": 1, "name": "queue"}}},
		})
		rec := httptest.NewRecorder()
		svc.HandleInteraction(rec, reqForeign)
		if !strings.Contains(rec.Body.String(), "nicht freigegeben") {
			t.Fatalf("expected foreign guild denial, got: %s", rec.Body.String())
		}

		// DM denied when ReviewGuildID is configured.
		reqDM := newSignedRequest(t, priv, now, map[string]any{
			"type":   2,
			"member": map[string]any{"user": map[string]any{"id": "u-spoof"}, "roles": []string{"role-editor"}},
			"data":   map[string]any{"name": "zenitcast", "options": []map[string]any{{"type": 1, "name": "queue"}}},
		})
		rec = httptest.NewRecorder()
		svc.HandleInteraction(rec, reqDM)
		if !strings.Contains(rec.Body.String(), "nicht freigegeben") {
			t.Fatalf("expected DM denial when ReviewGuildID is set, got: %s", rec.Body.String())
		}

		// Forged member.roles in DM denied even without ReviewGuildID.
		svcNoGuild := NewService(ServiceOptions{
			Config: fakeConfigProvider{cfg: RuntimeConfig{
				PublicKey:      pubHex,
				AllowedRoleIDs: []string{"role-editor"},
			}},
			QueueLister: queue,
			Now:         func() time.Time { return now },
		})
		rec = httptest.NewRecorder()
		svcNoGuild.HandleInteraction(rec, newSignedRequest(t, priv, now, map[string]any{
			"type":   2,
			"member": map[string]any{"user": map[string]any{"id": "u-spoof"}, "roles": []string{"role-editor"}},
			"data":   map[string]any{"name": "zenitcast", "options": []map[string]any{{"type": 1, "name": "queue"}}},
		}))
		if !strings.Contains(rec.Body.String(), "keine Berechtigung") {
			t.Fatalf("expected DM spoofed-role denial, got: %s", rec.Body.String())
		}

		queue.mu.Lock()
		called := queue.called
		queue.mu.Unlock()
		if called {
			t.Fatalf("QueueLister must not be called when unauthorized")
		}
	})

	t.Run("help returns German quick reference with all 5 subcommands and buttons", func(t *testing.T) {
		svc := NewService(ServiceOptions{
			Config: fakeConfigProvider{cfg: RuntimeConfig{PublicKey: pubHex}},
			Now:    func() time.Time { return now },
		})
		req := newSignedRequest(t, priv, now, map[string]any{
			"type": 2,
			"user": map[string]any{"id": "200"},
			"data": map[string]any{"name": "zenitcast", "options": []map[string]any{{"type": 1, "name": "help"}}},
		})
		rec := httptest.NewRecorder()
		svc.HandleInteraction(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d", rec.Code)
		}
		resp := decodeResponse(t, rec)
		assertNoAllowedMentions(t, resp)
		body := rec.Body.String()
		for _, want := range []string{
			`"flags":64`,
			"ZenitCast Hilfe",
			"/zenitcast status",
			"/zenitcast queue",
			"/zenitcast next",
			"/zenitcast idea",
			"/zenitcast help",
			"Freigeben",
			"Ablehnen",
			"Im Studio öffnen",
		} {
			if !strings.Contains(body, want) {
				t.Fatalf("expected %q in help response, got: %s", want, body)
			}
		}

		// Help also checks RBAC when configured.
		svcRestricted := NewService(ServiceOptions{
			Config: fakeConfigProvider{cfg: RuntimeConfig{
				PublicKey:      pubHex,
				ReviewGuildID:  "g-main",
				AllowedUserIDs: []string{"u-allowed"},
			}},
			Now: func() time.Time { return now },
		})
		reqDenied := newSignedRequest(t, priv, now, map[string]any{
			"type":     2,
			"guild_id": "g-other",
			"user":     map[string]any{"id": "u-allowed"},
			"data":     map[string]any{"name": "zenitcast", "options": []map[string]any{{"type": 1, "name": "help"}}},
		})
		rec = httptest.NewRecorder()
		svcRestricted.HandleInteraction(rec, reqDenied)
		if !strings.Contains(rec.Body.String(), "nicht freigegeben") {
			t.Fatalf("expected help foreign guild denial, got: %s", rec.Body.String())
		}
	})

	t.Run("status includes pending review count when QueueLister set and ignores errors safely", func(t *testing.T) {
		cases := []struct {
			name      string
			count     int
			wantValue string
		}{
			{"zero", 0, "**0** wartend"},
			{"singular", 1, "**1** Entwurf wartend"},
			{"plural", 3, "**3** Entwürfe wartend"},
			{"capped", 6, "**5+** Entwürfe wartend"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				items := make([]PendingReviewItem, tc.count)
				for i := range items {
					items[i] = PendingReviewItem{DraftID: uuid.New(), Platform: "mastodon"}
				}
				queue := &fakeReviewQueueLister{items: items}
				svc := NewService(ServiceOptions{
					Config:      fakeConfigProvider{cfg: RuntimeConfig{PublicKey: pubHex}},
					Status:      fakeStatusProvider{summary: StatusSummary{PendingIdeas: 2, InReviewDrafts: tc.count, ScheduledPosts: 1}},
					QueueLister: queue,
					Now:         func() time.Time { return now },
				})
				req := newSignedRequest(t, priv, now, map[string]any{
					"type": 2,
					"user": map[string]any{"id": "100"},
					"data": map[string]any{"name": "zenitcast", "options": []map[string]any{{"type": 1, "name": "status"}}},
				})
				rec := httptest.NewRecorder()
				svc.HandleInteraction(rec, req)
				resp := decodeResponse(t, rec)
				assertNoAllowedMentions(t, resp)
				embed := resp["data"].(map[string]any)["embeds"].([]any)[0].(map[string]any)
				fields := embed["fields"].([]any)
				if len(fields) != 5 {
					t.Fatalf("expected 5 fields with QueueLister, got %d", len(fields))
				}
				last := fields[4].(map[string]any)
				if last["name"] != "Review-Warteschlange" || last["value"] != tc.wantValue {
					t.Fatalf("unexpected pending field: %+v (want %q)", last, tc.wantValue)
				}
			})
		}

		t.Run("queue error is non-fatal in status and redacts secrets", func(t *testing.T) {
			var logMu sync.Mutex
			var logBuf bytes.Buffer
			logger := slog.New(slog.NewTextHandler(&lockedWriter{mu: &logMu, buf: &logBuf}, nil))
			svc := NewService(ServiceOptions{
				Config:      fakeConfigProvider{cfg: RuntimeConfig{PublicKey: pubHex, BotToken: botToken}},
				Status:      fakeStatusProvider{summary: StatusSummary{PendingIdeas: 4}},
				QueueLister: &fakeReviewQueueLister{err: errors.New("db error Bot " + botToken + " key=" + pubHex)},
				Logger:      logger,
				Now:         func() time.Time { return now },
			})
			req := newSignedRequest(t, priv, now, map[string]any{
				"type": 2,
				"user": map[string]any{"id": "100"},
				"data": map[string]any{"name": "zenitcast", "options": []map[string]any{{"type": 1, "name": "status"}}},
			})
			rec := httptest.NewRecorder()
			svc.HandleInteraction(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("expected 200 even when QueueLister fails, got %d", rec.Code)
			}
			resp := decodeResponse(t, rec)
			embed := resp["data"].(map[string]any)["embeds"].([]any)[0].(map[string]any)
			fields := embed["fields"].([]any)
			if len(fields) != 4 {
				t.Fatalf("expected 4 fields when QueueLister fails, got %d", len(fields))
			}
			logMu.Lock()
			logs := logBuf.String()
			logMu.Unlock()
			if strings.Contains(logs, botToken) || strings.Contains(logs, pubHex) {
				t.Fatalf("secret leaked in status queue error log: %s", logs)
			}
			if !strings.Contains(logs, "[REDACTED]") {
				t.Fatalf("expected redacted marker in logs: %s", logs)
			}
		})
	})
}

func TestFormatRelativeAgeDE(t *testing.T) {
	now := time.Unix(1700000000, 0)
	tests := []struct {
		name   string
		offset time.Duration
		want   string
	}{
		{"future skew", 30 * time.Second, "gerade eben"},
		{"just now", -30 * time.Second, "gerade eben"},
		{"1 minute", -time.Minute, "vor 1 Min."},
		{"45 minutes", -45 * time.Minute, "vor 45 Min."},
		{"1 hour", -time.Hour, "vor 1 Std."},
		{"3 hours", -3*time.Hour - 20*time.Minute, "vor 3 Std."},
		{"1 day", -24 * time.Hour, "vor 1 Tag"},
		{"2 days", -48 * time.Hour, "vor 2 Tagen"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := formatRelativeAgeDE(now, now.Add(tc.offset)); got != tc.want {
				t.Fatalf("formatRelativeAgeDE(%v) = %q, want %q", tc.offset, got, tc.want)
			}
		})
	}
}

func TestSanitizePreviewText(t *testing.T) {
	cfg := RuntimeConfig{BotToken: "secret-preview-token", PublicKey: "abcdef0123456789"}
	raw := "  Hallo\x00\t\nWelt  secret-preview-token  " + strings.Repeat("ü", 200)
	got := sanitizePreviewText(raw, queuePreviewRunes, cfg)
	if strings.Contains(got, "secret-preview-token") {
		t.Fatalf("secret leaked in preview: %q", got)
	}
	if strings.ContainsAny(got, "\x00\t\r\n") {
		t.Fatalf("control chars remain in preview: %q", got)
	}
	if utf8.RuneCountInString(got) != queuePreviewRunes {
		t.Fatalf("expected %d runes, got %d", queuePreviewRunes, utf8.RuneCountInString(got))
	}
}

func TestHandleInteraction_ReviewGuildBlocksDM(t *testing.T) {
	_, priv, pubHex := generateTestKeypair(t)
	now := time.Unix(1700000000, 0)
	draftID := uuid.New()
	ideas := &fakeIdeaCreator{id: "idea-1"}
	reviewer := &fakeDraftReviewer{}

	svc := NewService(ServiceOptions{
		Config: fakeConfigProvider{cfg: RuntimeConfig{
			PublicKey:      pubHex,
			ReviewGuildID:  "g-main",
			AllowedUserIDs: []string{"u-allowed"},
		}},
		Status:   fakeStatusProvider{summary: StatusSummary{PendingIdeas: 1}},
		Ideas:    ideas,
		Reviewer: reviewer,
		Now:      func() time.Time { return now },
	})

	cases := []struct {
		name    string
		payload map[string]any
	}{
		{
			name: "DM status blocked",
			payload: map[string]any{
				"type": 2,
				"user": map[string]any{"id": "u-allowed"},
				"data": map[string]any{"name": "zenitcast", "options": []map[string]any{{"type": 1, "name": "status"}}},
			},
		},
		{
			name: "DM idea blocked",
			payload: map[string]any{
				"type": 2,
				"user": map[string]any{"id": "u-allowed"},
				"data": map[string]any{
					"name": "zenitcast",
					"options": []map[string]any{{
						"type":    1,
						"name":    "idea",
						"options": []map[string]any{{"type": 3, "name": "thema", "value": "DM Bypass"}},
					}},
				},
			},
		},
		{
			name: "DM component blocked",
			payload: map[string]any{
				"type": 3,
				"user": map[string]any{"id": "u-allowed"},
				"data": map[string]any{"component_type": 2, "custom_id": "zc_review:approve:" + draftID.String()},
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := newSignedRequest(t, priv, now, tc.payload)
			rec := httptest.NewRecorder()
			svc.HandleInteraction(rec, req)
			if !strings.Contains(rec.Body.String(), "nicht freigegeben") {
				t.Fatalf("expected guild restriction denial, got: %s", rec.Body.String())
			}
		})
	}
	if ideas.called || reviewer.approvedID != uuid.Nil {
		t.Fatalf("DM interaction bypassed ReviewGuildID")
	}

	// Same user from the configured guild succeeds.
	reqGuild := newSignedRequest(t, priv, now, map[string]any{
		"type":     2,
		"guild_id": "g-main",
		"user":     map[string]any{"id": "u-allowed"},
		"data": map[string]any{
			"name": "zenitcast",
			"options": []map[string]any{{
				"type":    1,
				"name":    "idea",
				"options": []map[string]any{{"type": 3, "name": "thema", "value": "Guild Idea"}},
			}},
		},
	})
	rec := httptest.NewRecorder()
	svc.HandleInteraction(rec, reqGuild)
	if !ideas.called || ideas.title != "Guild Idea" {
		t.Fatalf("expected guild idea to succeed, got called=%v title=%q", ideas.called, ideas.title)
	}
}

func TestHandleInteraction_NextSanitizesPreviewText(t *testing.T) {
	_, priv, pubHex := generateTestKeypair(t)
	now := time.Unix(1700000000, 0)
	botToken := "next-secret-bot-token"
	upcoming := &fakeUpcomingProvider{
		posts: []UpcomingPost{
			{
				ID:          "p1",
				Platform:    "bluesky\x00 " + botToken,
				Title:       "Titel\x07mit\nSecret " + botToken,
				ScheduledAt: now.Add(time.Hour),
			},
			{
				ID:          "p2",
				Platform:    "mastodon",
				Title:       "  \x00  ",
				Excerpt:     "Excerpt\x00 " + botToken + " " + strings.Repeat("x", 100),
				ScheduledAt: now.Add(2 * time.Hour),
			},
		},
	}
	svc := NewService(ServiceOptions{
		Config:   fakeConfigProvider{cfg: RuntimeConfig{PublicKey: pubHex, BotToken: botToken}},
		Upcoming: upcoming,
		Now:      func() time.Time { return now },
	})
	req := newSignedRequest(t, priv, now, map[string]any{
		"type": 2,
		"user": map[string]any{"id": "200"},
		"data": map[string]any{"name": "zenitcast", "options": []map[string]any{{"type": 1, "name": "next"}}},
	})
	rec := httptest.NewRecorder()
	svc.HandleInteraction(rec, req)
	resp := decodeResponse(t, rec)
	embed := resp["data"].(map[string]any)["embeds"].([]any)[0].(map[string]any)
	desc, _ := embed["description"].(string)
	if strings.Contains(desc, botToken) || strings.ContainsAny(desc, "\x00\x07") {
		t.Fatalf("unsanitized secret or control char in next description: %q", desc)
	}
	if !strings.Contains(desc, "[REDACTED]") {
		t.Fatalf("expected redacted marker in next description: %q", desc)
	}
}

func TestNotifyDraftReady_NilDraftIDIsNoOp(t *testing.T) {
	poster := &fakeReviewPoster{}
	svc := NewService(ServiceOptions{
		Config: fakeConfigProvider{cfg: RuntimeConfig{
			BotToken:        "tok",
			ReviewChannelID: "555666",
		}},
		Poster: poster,
	})
	svc.NotifyDraftReady(context.Background(), ReviewCard{DraftID: uuid.Nil, Title: "Missing ID"})
	if poster.called {
		t.Fatalf("poster must not be called when DraftID is uuid.Nil")
	}
}

func TestBuildReviewCardPayload_EnforcesTotal6000Limit(t *testing.T) {
	payload := BuildReviewCardPayload(ReviewCard{
		DraftID:  uuid.New(),
		Title:    strings.Repeat("T", 300),
		Platform: strings.Repeat("P", 1200),
		Author:   strings.Repeat("A", 1200),
		Excerpt:  strings.Repeat("E", 5000),
	}, 0)
	embed := payload["embeds"].([]map[string]any)[0]
	total := utf8.RuneCountInString(embed["title"].(string)) +
		utf8.RuneCountInString(embed["description"].(string)) +
		utf8.RuneCountInString(embed["footer"].(map[string]string)["text"])
	for _, f := range embed["fields"].([]map[string]any) {
		total += utf8.RuneCountInString(f["name"].(string)) + utf8.RuneCountInString(f["value"].(string))
	}
	if total > 6000 {
		t.Fatalf("embed total exceeds 6000 runes: %d", total)
	}
	if total != 6000 {
		t.Fatalf("expected excerpt truncated to fill exactly 6000 runes, got %d", total)
	}
}

func TestHandleInteraction_InvalidKeyZeroServiceAndNilProviders(t *testing.T) {
	_, priv, pubHex := generateTestKeypair(t)
	now := time.Unix(1700000000, 0)
	draftID := uuid.New()

	t.Run("invalid non-empty public key returns 503", func(t *testing.T) {
		svc := NewService(ServiceOptions{
			Config: fakeConfigProvider{cfg: RuntimeConfig{PublicKey: "not-valid-hex"}},
			Now:    func() time.Time { return now },
		})
		req := newSignedRequest(t, priv, now, map[string]any{"type": 1})
		rec := httptest.NewRecorder()
		svc.HandleInteraction(rec, req)
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("expected 503, got %d", rec.Code)
		}
	})

	t.Run("zero-value Service returns 503", func(t *testing.T) {
		svc := &Service{}
		req := newSignedRequest(t, priv, now, map[string]any{"type": 1})
		rec := httptest.NewRecorder()
		svc.HandleInteraction(rec, req)
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("expected 503, got %d", rec.Code)
		}
	})

	t.Run("nil Status, Upcoming, Ideas, and Reviewer return graceful ephemeral messages", func(t *testing.T) {
		svc := NewService(ServiceOptions{
			Config: fakeConfigProvider{cfg: RuntimeConfig{
				PublicKey:      pubHex,
				AllowedUserIDs: []string{"u1"},
			}},
			Now: func() time.Time { return now },
		})
		cases := []struct {
			name    string
			payload map[string]any
		}{
			{
				name: "nil status",
				payload: map[string]any{
					"type": 2,
					"user": map[string]any{"id": "u1"},
					"data": map[string]any{"name": "zenitcast", "options": []map[string]any{{"type": 1, "name": "status"}}},
				},
			},
			{
				name: "nil upcoming",
				payload: map[string]any{
					"type": 2,
					"user": map[string]any{"id": "u1"},
					"data": map[string]any{"name": "zenitcast", "options": []map[string]any{{"type": 1, "name": "next"}}},
				},
			},
			{
				name: "nil ideas",
				payload: map[string]any{
					"type": 2,
					"user": map[string]any{"id": "u1"},
					"data": map[string]any{
						"name": "zenitcast",
						"options": []map[string]any{{
							"type":    1,
							"name":    "idea",
							"options": []map[string]any{{"type": 3, "name": "thema", "value": "Test Idee"}},
						}},
					},
				},
			},
			{
				name: "nil reviewer",
				payload: map[string]any{
					"type": 3,
					"user": map[string]any{"id": "u1"},
					"data": map[string]any{"component_type": 2, "custom_id": "zc_review:approve:" + draftID.String()},
				},
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				req := newSignedRequest(t, priv, now, tc.payload)
				rec := httptest.NewRecorder()
				svc.HandleInteraction(rec, req)
				if rec.Code != http.StatusOK {
					t.Fatalf("expected 200, got %d", rec.Code)
				}
				assertNoAllowedMentions(t, decodeResponse(t, rec))
				if !strings.Contains(rec.Body.String(), `"flags":64`) || !strings.Contains(rec.Body.String(), "nicht verfügbar") {
					t.Fatalf("expected graceful unavailable message, got: %s", rec.Body.String())
				}
			})
		}
	})
}

func TestUpdatedEmbeds_EnforcesTotal6000Limit(t *testing.T) {
	totalRunes := func(embed map[string]any) int {
		total := 0
		if title, ok := embed["title"].(string); ok {
			total += utf8.RuneCountInString(title)
		}
		if desc, ok := embed["description"].(string); ok {
			total += utf8.RuneCountInString(desc)
		}
		switch footer := embed["footer"].(type) {
		case map[string]any:
			if text, ok := footer["text"].(string); ok {
				total += utf8.RuneCountInString(text)
			}
		case map[string]string:
			total += utf8.RuneCountInString(footer["text"])
		}
		switch author := embed["author"].(type) {
		case map[string]any:
			if name, ok := author["name"].(string); ok {
				total += utf8.RuneCountInString(name)
			}
		case map[string]string:
			total += utf8.RuneCountInString(author["name"])
		}
		if fields, ok := embed["fields"].([]any); ok {
			for _, f := range fields {
				if fm, ok := f.(map[string]any); ok {
					if name, ok := fm["name"].(string); ok {
						total += utf8.RuneCountInString(name)
					}
					if value, ok := fm["value"].(string); ok {
						total += utf8.RuneCountInString(value)
					}
				}
			}
		}
		return total
	}

	t.Run("truncates description to keep total at 6000", func(t *testing.T) {
		msg := &interactionMessage{
			Embeds: []map[string]any{
				{
					"title":       strings.Repeat("T", 256),
					"description": strings.Repeat("ä", 4096),
					"footer":      map[string]any{"text": strings.Repeat("F", 1000)},
					"author":      map[string]any{"name": strings.Repeat("A", 200)},
					"fields": []any{
						map[string]any{"name": "Plattform", "value": strings.Repeat("P", 600), "inline": true},
					},
				},
			},
		}
		badge := "Freigegeben von @reviewer"
		out := updatedEmbeds(msg, badge, 0x00FF00)
		if len(out) != 1 {
			t.Fatalf("expected 1 embed, got %d", len(out))
		}
		total := totalRunes(out[0])
		if total > 6000 {
			t.Fatalf("embed total exceeds 6000 runes: %d", total)
		}
		if total != 6000 {
			t.Fatalf("expected description truncated to hit exactly 6000 runes, got %d", total)
		}
		desc, _ := out[0]["description"].(string)
		if !strings.HasSuffix(desc, "…") {
			t.Fatalf("expected truncated description to end with ellipsis")
		}
	})

	t.Run("deletes description when other fields already fill 6000", func(t *testing.T) {
		msg := &interactionMessage{
			Embeds: []map[string]any{
				{
					"title":       strings.Repeat("T", 256),
					"description": "should be removed",
					"footer":      map[string]string{"text": strings.Repeat("F", 2048)},
					"author":      map[string]string{"name": strings.Repeat("A", 256)},
					"fields": []any{
						map[string]any{"name": "F1", "value": strings.Repeat("V", 1024)},
						map[string]any{"name": "F2", "value": strings.Repeat("V", 1024)},
						map[string]any{"name": "F3", "value": strings.Repeat("V", 1024)},
						map[string]any{"name": "F4", "value": strings.Repeat("V", 500)},
					},
				},
			},
		}
		out := updatedEmbeds(msg, "Abgelehnt", 0xFF0000)
		if _, exists := out[0]["description"]; exists {
			t.Fatalf("expected description to be deleted when non-description runes >= 6000, got %q", out[0]["description"])
		}
	})
}
