package discordbot

import (
	"bytes"
	"context"
	"errors"
	"fmt"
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

type syncFakeState struct {
	mu          sync.Mutex
	ideas       []string
	approved    []uuid.UUID
	rejected    []uuid.UUID
	auditCount  int
	postedCount int
	queueCalls  int
}

func (s *syncFakeState) ListPendingReview(_ context.Context, limit int) ([]PendingReviewItem, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.queueCalls++
	if limit <= 0 {
		return nil, nil
	}
	return []PendingReviewItem{
		{DraftID: uuid.New(), Platform: "mastodon", Preview: "Stress review item", CreatedAt: time.Unix(1699999000, 0)},
	}, nil
}

func (s *syncFakeState) CreateIdeaFromDiscord(_ context.Context, title, _ string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	id := fmt.Sprintf("idea-%d", len(s.ideas)+1)
	s.ideas = append(s.ideas, title)
	return id, nil
}

func (s *syncFakeState) ApproveDraftFromDiscord(_ context.Context, draftID uuid.UUID, _ string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.approved = append(s.approved, draftID)
	return nil
}

func (s *syncFakeState) RejectDraftFromDiscord(_ context.Context, draftID uuid.UUID, _, _ string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.rejected = append(s.rejected, draftID)
	return nil
}

func (s *syncFakeState) LogDiscordAction(_ context.Context, _, _, _, _ string, _ map[string]any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.auditCount++
}

func (s *syncFakeState) PostReviewCard(_ context.Context, _ string, _ ReviewCard) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.postedCount++
	if s.postedCount%5 == 0 {
		panic("poster boom")
	}
	return nil
}

type panicConfigProvider struct {
	panicVal any
}

func (p panicConfigProvider) DiscordBotSettings(context.Context) (RuntimeConfig, error) {
	panic(p.panicVal)
}

func TestHandleInteraction_ConcurrentStress(t *testing.T) {
	_, priv, pubHex := generateTestKeypair(t)
	now := time.Unix(1700000000, 0)
	state := &syncFakeState{}

	var logMu sync.Mutex
	var logBuf bytes.Buffer
	syncWriter := &lockedWriter{mu: &logMu, buf: &logBuf}
	logger := slog.New(slog.NewTextHandler(syncWriter, nil))

	cfg := RuntimeConfig{
		PublicKey:       pubHex,
		BotToken:        "concurrent-secret-token",
		ReviewGuildID:   "g-main",
		ReviewChannelID: "c-review",
		AllowedRoleIDs:  []string{"role-editor"},
		AllowedUserIDs:  []string{"u-admin"},
	}

	svc := NewService(ServiceOptions{
		Config:      fakeConfigProvider{cfg: cfg},
		Status:      fakeStatusProvider{summary: StatusSummary{PendingIdeas: 2, InReviewDrafts: 1, ScheduledPosts: 3}},
		Upcoming:    &fakeUpcomingProvider{posts: []UpcomingPost{{ID: "p1", Platform: "discord", Title: "Launch", ScheduledAt: now.Add(time.Hour)}}},
		QueueLister: state,
		PublicURL:   "https://studio.example",
		Ideas:       state,
		Reviewer:    state,
		Audit:       state,
		Poster:      state,
		Logger:      logger,
		Now:         func() time.Time { return now },
	})

	const workers = 24
	const iters = 15
	var wg sync.WaitGroup
	errCh := make(chan string, workers*iters)

	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < iters; i++ {
				draftID := uuid.New()
				var req *http.Request
				wantStatus := http.StatusOK

				switch (id + i) % 11 {
				case 0:
					req = newSignedRequest(t, priv, now, map[string]any{"type": 1})
				case 1:
					req = newSignedRequest(t, priv, now, map[string]any{
						"type":     2,
						"guild_id": "g-main",
						"member":   map[string]any{"user": map[string]any{"id": "u-1"}, "roles": []string{"role-editor"}},
						"data":     map[string]any{"name": "zenitcast", "options": []map[string]any{{"type": 1, "name": "status"}}},
					})
				case 2:
					req = newSignedRequest(t, priv, now, map[string]any{
						"type":     2,
						"guild_id": "g-main",
						"member":   map[string]any{"user": map[string]any{"id": "u-1"}, "roles": []string{"role-editor"}},
						"data":     map[string]any{"name": "zenitcast", "options": []map[string]any{{"type": 1, "name": "next"}}},
					})
				case 3:
					req = newSignedRequest(t, priv, now, map[string]any{
						"type":     2,
						"guild_id": "g-main",
						"member":   map[string]any{"user": map[string]any{"id": "u-1"}, "roles": []string{"role-editor"}},
						"data": map[string]any{
							"name": "zenitcast",
							"options": []map[string]any{{
								"type":    1,
								"name":    "idea",
								"options": []map[string]any{{"type": 3, "name": "thema", "value": fmt.Sprintf("Idee %d-%d", id, i)}},
							}},
						},
					})
				case 4:
					req = newSignedRequest(t, priv, now, map[string]any{
						"type":     3,
						"guild_id": "g-main",
						"member":   map[string]any{"user": map[string]any{"id": "u-admin"}},
						"data":     map[string]any{"component_type": 2, "custom_id": "zc_review:approve:" + draftID.String()},
					})
				case 5:
					req = newSignedRequest(t, priv, now, map[string]any{
						"type":     3,
						"guild_id": "g-main",
						"member":   map[string]any{"user": map[string]any{"id": "u-admin"}},
						"data":     map[string]any{"component_type": 2, "custom_id": "zc_review:reject:" + draftID.String()},
					})
				case 6:
					req = httptest.NewRequest(http.MethodPost, "/interactions", bytes.NewReader([]byte(`{"type":1}`)))
					wantStatus = http.StatusUnauthorized
				case 7:
					req = newSignedRawRequest(priv, now, []byte(`{"type":2,broken`))
					wantStatus = http.StatusBadRequest
				case 8:
					svc.NotifyDraftReady(context.Background(), ReviewCard{DraftID: draftID, Title: "Parallel"})
					continue
				case 9:
					req = newSignedRequest(t, priv, now, map[string]any{
						"type":     2,
						"guild_id": "g-main",
						"member":   map[string]any{"user": map[string]any{"id": "u-1"}, "roles": []string{"role-editor"}},
						"data":     map[string]any{"name": "zenitcast", "options": []map[string]any{{"type": 1, "name": "queue"}}},
					})
				case 10:
					req = newSignedRequest(t, priv, now, map[string]any{
						"type":     2,
						"guild_id": "g-main",
						"member":   map[string]any{"user": map[string]any{"id": "u-1"}, "roles": []string{"role-editor"}},
						"data":     map[string]any{"name": "zenitcast", "options": []map[string]any{{"type": 1, "name": "help"}}},
					})
				}

				rec := httptest.NewRecorder()
				svc.HandleInteraction(rec, req)
				if rec.Code != wantStatus {
					errCh <- fmt.Sprintf("worker %d iter %d: got status %d, want %d: %s", id, i, rec.Code, wantStatus, rec.Body.String())
				}
			}
		}(w)
	}
	wg.Wait()
	close(errCh)
	for msg := range errCh {
		t.Fatal(msg)
	}

	state.mu.Lock()
	defer state.mu.Unlock()
	if len(state.ideas) == 0 || len(state.approved) == 0 || len(state.rejected) == 0 || state.auditCount == 0 || state.queueCalls == 0 {
		t.Fatalf("expected concurrent mutations to execute: ideas=%d approved=%d rejected=%d audit=%d queue=%d",
			len(state.ideas), len(state.approved), len(state.rejected), state.auditCount, state.queueCalls)
	}
	logMu.Lock()
	defer logMu.Unlock()
	if strings.Contains(logBuf.String(), cfg.BotToken) || strings.Contains(logBuf.String(), cfg.PublicKey) {
		t.Fatalf("secret leaked under concurrent stress: %s", logBuf.String())
	}
}

type lockedWriter struct {
	mu  *sync.Mutex
	buf *bytes.Buffer
}

func (w *lockedWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.Write(p)
}

func TestHandleInteraction_MalformedJSONAndNestedOptions(t *testing.T) {
	_, priv, pubHex := generateTestKeypair(t)
	now := time.Unix(1700000000, 0)
	ideas := &fakeIdeaCreator{id: "should-not-create"}
	svc := NewService(ServiceOptions{
		Config: fakeConfigProvider{cfg: RuntimeConfig{
			PublicKey:      pubHex,
			AllowedUserIDs: []string{"u1"},
		}},
		Ideas: ideas,
		Now:   func() time.Time { return now },
	})

	t.Run("malformed and unsupported payloads return 400", func(t *testing.T) {
		cases := []struct {
			name string
			raw  []byte
		}{
			{"empty body", nil},
			{"truncated JSON", []byte(`{"type":2`)},
			{"trailing garbage", []byte(`{"type":1}{"type":2}`)},
			{"JSON null", []byte(`null`)},
			{"JSON array", []byte(`[{"type":1}]`)},
			{"wrong options type", []byte(`{"type":2,"data":{"name":"zenitcast","options":{}}}`)},
			{"unsupported type 0", []byte(`{"type":0}`)},
			{"unsupported type 4 autocomplete", []byte(`{"type":4}`)},
			{"unsupported type 5 modal", []byte(`{"type":5}`)},
			{"unsupported type 99", []byte(`{"type":99}`)},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				req := newSignedRawRequest(priv, now, tc.raw)
				rec := httptest.NewRecorder()
				svc.HandleInteraction(rec, req)
				if rec.Code != http.StatusBadRequest {
					t.Fatalf("%s: expected 400, got %d: %s", tc.name, rec.Code, rec.Body.String())
				}
			})
		}
	})

	t.Run("nil request body does not panic", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/interactions", nil)
		req.Body = nil
		rec := httptest.NewRecorder()
		svc.HandleInteraction(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("expected 401 for unsigned nil body, got %d", rec.Code)
		}

		ts := strconv.FormatInt(now.Unix(), 10)
		reqSigned := httptest.NewRequest(http.MethodPost, "/interactions", nil)
		reqSigned.Body = nil
		reqSigned.Header.Set("X-Signature-Timestamp", ts)
		reqSigned.Header.Set("X-Signature-Ed25519", signBody(priv, ts, nil))
		rec = httptest.NewRecorder()
		svc.HandleInteraction(rec, reqSigned)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for signed nil body, got %d", rec.Code)
		}
	})

	t.Run("non-POST method returns 405", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/interactions", nil)
		rec := httptest.NewRecorder()
		svc.HandleInteraction(rec, req)
		if rec.Code != http.StatusMethodNotAllowed {
			t.Fatalf("expected 405, got %d", rec.Code)
		}
	})

	t.Run("exact body size cap is not rejected with 413", func(t *testing.T) {
		prefix := `{"type":1}`
		padded := append([]byte(prefix), bytes.Repeat([]byte(" "), int(MaxInteractionBodyBytes)-len(prefix))...)
		req := newSignedRawRequest(priv, now, padded)
		rec := httptest.NewRecorder()
		svc.HandleInteraction(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200 at exact body limit, got %d: %s", rec.Code, rec.Body.String())
		}
	})

	t.Run("nested subcommand group, duplicate subcommands, and bad thema options rejected safely", func(t *testing.T) {
		optionCases := []struct {
			name    string
			payload map[string]any
			want    string
		}{
			{
				name: "subcommand group wrapping subcommand",
				payload: map[string]any{
					"type": 2,
					"user": map[string]any{"id": "u1"},
					"data": map[string]any{
						"name": "zenitcast",
						"options": []map[string]any{{
							"type": 2,
							"name": "group",
							"options": []map[string]any{{
								"type":    1,
								"name":    "idea",
								"options": []map[string]any{{"type": 3, "name": "thema", "value": "nested"}},
							}},
						}},
					},
				},
				want: "Unterbefehl",
			},
			{
				name: "duplicate subcommands",
				payload: map[string]any{
					"type": 2,
					"user": map[string]any{"id": "u1"},
					"data": map[string]any{
						"name": "zenitcast",
						"options": []map[string]any{
							{"type": 1, "name": "status"},
							{"type": 1, "name": "idea", "options": []map[string]any{{"type": 3, "name": "thema", "value": "sneaky"}}},
						},
					},
				},
				want: "Ungültige Befehlsoptionen",
			},
			{
				name: "duplicate thema options",
				payload: map[string]any{
					"type": 2,
					"user": map[string]any{"id": "u1"},
					"data": map[string]any{
						"name": "zenitcast",
						"options": []map[string]any{{
							"type": 1,
							"name": "idea",
							"options": []map[string]any{
								{"type": 3, "name": "thema", "value": "First"},
								{"type": 3, "name": "thema", "value": "Second"},
							},
						}},
					},
				},
				want: "nicht-leeres Thema",
			},
			{
				name: "nested options inside thema instead of value",
				payload: map[string]any{
					"type": 2,
					"user": map[string]any{"id": "u1"},
					"data": map[string]any{
						"name": "zenitcast",
						"options": []map[string]any{{
							"type": 1,
							"name": "idea",
							"options": []map[string]any{
								{"type": 1, "name": "thema", "options": []map[string]any{{"type": 3, "name": "inner", "value": "x"}}},
							},
						}},
					},
				},
				want: "nicht-leeres Thema",
			},
			{
				name: "thema value is null",
				payload: map[string]any{
					"type": 2,
					"user": map[string]any{"id": "u1"},
					"data": map[string]any{
						"name": "zenitcast",
						"options": []map[string]any{{
							"type":    1,
							"name":    "idea",
							"options": []map[string]any{{"type": 3, "name": "thema", "value": nil}},
						}},
					},
				},
				want: "nicht-leeres Thema",
			},
			{
				name: "thema value is number",
				payload: map[string]any{
					"type": 2,
					"user": map[string]any{"id": "u1"},
					"data": map[string]any{
						"name": "zenitcast",
						"options": []map[string]any{{
							"type":    1,
							"name":    "idea",
							"options": []map[string]any{{"type": 3, "name": "thema", "value": 42}},
						}},
					},
				},
				want: "nicht-leeres Thema",
			},
			{
				name: "thema value is object",
				payload: map[string]any{
					"type": 2,
					"user": map[string]any{"id": "u1"},
					"data": map[string]any{
						"name": "zenitcast",
						"options": []map[string]any{{
							"type":    1,
							"name":    "idea",
							"options": []map[string]any{{"type": 3, "name": "thema", "value": map[string]string{"a": "b"}}},
						}},
					},
				},
				want: "nicht-leeres Thema",
			},
			{
				name: "thema value is array",
				payload: map[string]any{
					"type": 2,
					"user": map[string]any{"id": "u1"},
					"data": map[string]any{
						"name": "zenitcast",
						"options": []map[string]any{{
							"type":    1,
							"name":    "idea",
							"options": []map[string]any{{"type": 3, "name": "thema", "value": []string{"a"}}},
						}},
					},
				},
				want: "nicht-leeres Thema",
			},
			{
				name: "thema option has mismatched type",
				payload: map[string]any{
					"type": 2,
					"user": map[string]any{"id": "u1"},
					"data": map[string]any{
						"name": "zenitcast",
						"options": []map[string]any{{
							"type":    1,
							"name":    "idea",
							"options": []map[string]any{{"type": 4, "name": "thema", "value": "sneaky"}},
						}},
					},
				},
				want: "nicht-leeres Thema",
			},
		}

		for _, tc := range optionCases {
			t.Run(tc.name, func(t *testing.T) {
				ideas.called = false
				req := newSignedRequest(t, priv, now, tc.payload)
				rec := httptest.NewRecorder()
				svc.HandleInteraction(rec, req)
				if rec.Code != http.StatusOK {
					t.Fatalf("expected 200 ephemeral error, got %d: %s", rec.Code, rec.Body.String())
				}
				if ideas.called {
					t.Fatalf("idea creator must not be called for %s", tc.name)
				}
				assertNoAllowedMentions(t, decodeResponse(t, rec))
				if !strings.Contains(rec.Body.String(), `"flags":64`) || !strings.Contains(rec.Body.String(), tc.want) {
					t.Fatalf("expected ephemeral %q, got %s", tc.want, rec.Body.String())
				}
			})
		}
	})

	t.Run("component update handles null embed and malformed fields/components safely", func(t *testing.T) {
		reviewer := &fakeDraftReviewer{}
		compSvc := NewService(ServiceOptions{
			Config: fakeConfigProvider{cfg: RuntimeConfig{
				PublicKey:      pubHex,
				AllowedUserIDs: []string{"u1"},
			}},
			Reviewer: reviewer,
			Now:      func() time.Time { return now },
		})
		draftID := uuid.New()
		raw := fmt.Sprintf(`{
			"type": 3,
			"user": {"id": "u1", "username": "alice"},
			"data": {"component_type": 2, "custom_id": "zc_review:approve:%s"},
			"message": {
				"embeds": [null],
				"components": [null, {"type": 1, "components": [123, null, {"type": 2, "custom_id": "zc_review:approve:%s"}]}]
			}
		}`, draftID.String(), draftID.String())
		req := newSignedRawRequest(priv, now, []byte(raw))
		rec := httptest.NewRecorder()
		compSvc.HandleInteraction(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
		}
		if reviewer.approvedID != draftID {
			t.Fatalf("expected draft %s approved", draftID)
		}
		assertNoAllowedMentions(t, decodeResponse(t, rec))
	})
}

func TestHandleInteraction_UnknownCommandsAndCustomIDs(t *testing.T) {
	_, priv, pubHex := generateTestKeypair(t)
	now := time.Unix(1700000000, 0)
	reviewer := &fakeDraftReviewer{}
	svc := NewService(ServiceOptions{
		Config: fakeConfigProvider{cfg: RuntimeConfig{
			PublicKey:      pubHex,
			AllowedUserIDs: []string{"u1"},
		}},
		Reviewer: reviewer,
		Now:      func() time.Time { return now },
	})

	validUUID := uuid.New().String()
	cases := []struct {
		name    string
		payload map[string]any
		want    string
	}{
		{"nil command data", map[string]any{"type": 2}, "Unbekannter Befehl"},
		{"unknown root command", map[string]any{"type": 2, "data": map[string]any{"name": "other"}}, "Unbekannter Befehl"},
		{"uppercase root command", map[string]any{"type": 2, "data": map[string]any{"name": "ZENITCAST"}}, "Unbekannter Befehl"},
		{"missing subcommand", map[string]any{"type": 2, "data": map[string]any{"name": "zenitcast"}}, "Unterbefehl"},
		{"unknown subcommand", map[string]any{"type": 2, "data": map[string]any{"name": "zenitcast", "options": []map[string]any{{"type": 1, "name": "delete"}}}}, "Unbekannter Unterbefehl"},
		{"nil component data", map[string]any{"type": 3}, "Ungültige Komponenten-Interaktion"},
		{"wrong component type select menu", map[string]any{"type": 3, "data": map[string]any{"component_type": 3, "custom_id": "zc_review:approve:" + validUUID}}, "Ungültige Komponenten-Interaktion"},
		{"unknown custom_id prefix", map[string]any{"type": 3, "user": map[string]any{"id": "u1"}, "data": map[string]any{"component_type": 2, "custom_id": "other:approve:" + validUUID}}, "Unbekannte Aktion"},
		{"unknown custom_id action", map[string]any{"type": 3, "user": map[string]any{"id": "u1"}, "data": map[string]any{"component_type": 2, "custom_id": "zc_review:delete:" + validUUID}}, "Unbekannte Aktion"},
		{"nil UUID rejected", map[string]any{"type": 3, "user": map[string]any{"id": "u1"}, "data": map[string]any{"component_type": 2, "custom_id": "zc_review:approve:" + uuid.Nil.String()}}, "Ungültige Entwurfs-ID"},
		{"inner space before UUID rejected", map[string]any{"type": 3, "user": map[string]any{"id": "u1"}, "data": map[string]any{"component_type": 2, "custom_id": "zc_review:approve: " + validUUID}}, "Ungültige Entwurfs-ID"},
		{"extra suffix after UUID rejected", map[string]any{"type": 3, "user": map[string]any{"id": "u1"}, "data": map[string]any{"component_type": 2, "custom_id": "zc_review:approve:" + validUUID + ":extra"}}, "Ungültige Entwurfs-ID"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := newSignedRequest(t, priv, now, tc.payload)
			rec := httptest.NewRecorder()
			svc.HandleInteraction(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("expected 200 ephemeral, got %d: %s", rec.Code, rec.Body.String())
			}
			if reviewer.approvedID != uuid.Nil || reviewer.rejectedID != uuid.Nil {
				t.Fatalf("reviewer must not be invoked for %s", tc.name)
			}
			assertNoAllowedMentions(t, decodeResponse(t, rec))
			if !strings.Contains(rec.Body.String(), `"flags":64`) || !strings.Contains(rec.Body.String(), tc.want) {
				t.Fatalf("expected ephemeral %q, got %s", tc.want, rec.Body.String())
			}
		})
	}
}

func TestHandleInteraction_DMvsGuildRBAC(t *testing.T) {
	_, priv, pubHex := generateTestKeypair(t)
	now := time.Unix(1700000000, 0)
	draftID := uuid.New()

	t.Run("forged member roles in DM are ignored", func(t *testing.T) {
		ideas := &fakeIdeaCreator{id: "idea-1"}
		reviewer := &fakeDraftReviewer{}
		svc := NewService(ServiceOptions{
			Config: fakeConfigProvider{cfg: RuntimeConfig{
				PublicKey:      pubHex,
				AllowedRoleIDs: []string{"role-editor"},
			}},
			Ideas:    ideas,
			Reviewer: reviewer,
			Now:      func() time.Time { return now },
		})

		reqIdea := newSignedRequest(t, priv, now, map[string]any{
			"type": 2,
			// no guild_id -> DM
			"member": map[string]any{
				"user":  map[string]any{"id": "u-spoof", "username": "mallory"},
				"roles": []string{"role-editor"},
			},
			"data": map[string]any{
				"name": "zenitcast",
				"options": []map[string]any{{
					"type":    1,
					"name":    "idea",
					"options": []map[string]any{{"type": 3, "name": "thema", "value": "Spoofed DM role"}},
				}},
			},
		})
		rec := httptest.NewRecorder()
		svc.HandleInteraction(rec, reqIdea)
		if ideas.called {
			t.Fatalf("role-based write must be denied in DM even with member.roles present")
		}
		if !strings.Contains(rec.Body.String(), "keine Berechtigung") {
			t.Fatalf("expected permission denial, got %s", rec.Body.String())
		}

		reqApprove := newSignedRequest(t, priv, now, map[string]any{
			"type": 3,
			"member": map[string]any{
				"user":  map[string]any{"id": "u-spoof", "username": "mallory"},
				"roles": []string{"role-editor"},
			},
			"data": map[string]any{"component_type": 2, "custom_id": "zc_review:approve:" + draftID.String()},
		})
		rec = httptest.NewRecorder()
		svc.HandleInteraction(rec, reqApprove)
		if reviewer.approvedID != uuid.Nil {
			t.Fatalf("role-based approval must be denied in DM")
		}
		if !strings.Contains(rec.Body.String(), "keine Berechtigung") {
			t.Fatalf("expected permission denial, got %s", rec.Body.String())
		}
	})

	t.Run("foreign guild denied when ReviewGuildID is configured", func(t *testing.T) {
		ideas := &fakeIdeaCreator{id: "idea-1"}
		svc := NewService(ServiceOptions{
			Config: fakeConfigProvider{cfg: RuntimeConfig{
				PublicKey:      pubHex,
				ReviewGuildID:  "g-main",
				AllowedRoleIDs: []string{"role-editor"},
				AllowedUserIDs: []string{"u-allowed"},
			}},
			Status: fakeStatusProvider{summary: StatusSummary{PendingIdeas: 5}},
			Ideas:  ideas,
			Now:    func() time.Time { return now },
		})

		req := newSignedRequest(t, priv, now, map[string]any{
			"type":     2,
			"guild_id": "g-other",
			"member": map[string]any{
				"user":  map[string]any{"id": "u-allowed", "username": "alice"},
				"roles": []string{"role-editor"},
			},
			"data": map[string]any{
				"name": "zenitcast",
				"options": []map[string]any{{
					"type":    1,
					"name":    "idea",
					"options": []map[string]any{{"type": 3, "name": "thema", "value": "Foreign guild idea"}},
				}},
			},
		})
		rec := httptest.NewRecorder()
		svc.HandleInteraction(rec, req)
		if ideas.called {
			t.Fatalf("foreign guild must be denied when ReviewGuildID is set")
		}
		if !strings.Contains(rec.Body.String(), "nicht freigegeben") {
			t.Fatalf("expected foreign guild denial, got %s", rec.Body.String())
		}

		reqStatus := newSignedRequest(t, priv, now, map[string]any{
			"type":     2,
			"guild_id": "g-other",
			"member":   map[string]any{"user": map[string]any{"id": "u-allowed"}, "roles": []string{"role-editor"}},
			"data":     map[string]any{"name": "zenitcast", "options": []map[string]any{{"type": 1, "name": "status"}}},
		})
		rec = httptest.NewRecorder()
		svc.HandleInteraction(rec, reqStatus)
		if !strings.Contains(rec.Body.String(), "nicht freigegeben") {
			t.Fatalf("expected foreign guild status denial, got %s", rec.Body.String())
		}
	})

	t.Run("DM denied for explicit AllowedUserIDs when ReviewGuildID is configured", func(t *testing.T) {
		ideas := &fakeIdeaCreator{id: "idea-dm"}
		svc := NewService(ServiceOptions{
			Config: fakeConfigProvider{cfg: RuntimeConfig{
				PublicKey:      pubHex,
				ReviewGuildID:  "g-main",
				AllowedUserIDs: []string{"u-allowed"},
			}},
			Ideas: ideas,
			Now:   func() time.Time { return now },
		})
		req := newSignedRequest(t, priv, now, map[string]any{
			"type": 2,
			"user": map[string]any{"id": "u-allowed", "username": "alice"},
			"data": map[string]any{
				"name": "zenitcast",
				"options": []map[string]any{{
					"type":    1,
					"name":    "idea",
					"options": []map[string]any{{"type": 3, "name": "thema", "value": "Blocked DM idea"}},
				}},
			},
		})
		rec := httptest.NewRecorder()
		svc.HandleInteraction(rec, req)
		if ideas.called {
			t.Fatalf("expected DM idea to be denied when ReviewGuildID is set")
		}
		if !strings.Contains(rec.Body.String(), "nicht freigegeben") {
			t.Fatalf("expected guild restriction message, got %s", rec.Body.String())
		}
	})

	t.Run("whitespace-only allowlists deny write actions and anonymous callers are denied when configured", func(t *testing.T) {
		ideas := &fakeIdeaCreator{id: "idea-ws"}
		svc := NewService(ServiceOptions{
			Config: fakeConfigProvider{cfg: RuntimeConfig{
				PublicKey:      pubHex,
				AllowedUserIDs: []string{"", "   "},
				AllowedRoleIDs: []string{"\t"},
			}},
			Status: fakeStatusProvider{summary: StatusSummary{}},
			Ideas:  ideas,
			Now:    func() time.Time { return now },
		})
		req := newSignedRequest(t, priv, now, map[string]any{
			"type":     2,
			"guild_id": "g-main",
			"data": map[string]any{
				"name": "zenitcast",
				"options": []map[string]any{{
					"type":    1,
					"name":    "idea",
					"options": []map[string]any{{"type": 3, "name": "thema", "value": "Should fail"}},
				}},
			},
		})
		rec := httptest.NewRecorder()
		svc.HandleInteraction(rec, req)
		if ideas.called || !strings.Contains(rec.Body.String(), "deaktiviert") {
			t.Fatalf("expected write action denied with whitespace-only allowlists, got called=%v body=%s", ideas.called, rec.Body.String())
		}

		reqRead := newSignedRequest(t, priv, now, map[string]any{
			"type": 2,
			"data": map[string]any{"name": "zenitcast", "options": []map[string]any{{"type": 1, "name": "status"}}},
		})
		rec = httptest.NewRecorder()
		svc.HandleInteraction(rec, reqRead)
		if !strings.Contains(rec.Body.String(), "ZenitCast Status") {
			t.Fatalf("expected read-only status allowed with whitespace-only allowlists, got %s", rec.Body.String())
		}
	})

	t.Run("display name is whitespace-collapsed and rune-truncated", func(t *testing.T) {
		_, display, _ := extractActor(discordInteraction{
			GuildID: "g-main",
			Member: &interactionMember{
				Nick: "  " + strings.Repeat("ä", 80) + "\n\tExtra  ",
				User: &interactionUser{ID: "123"},
			},
		})
		if strings.ContainsAny(display, "\r\n\t") {
			t.Fatalf("displayName must not contain newlines/tabs: %q", display)
		}
		if utf8.RuneCountInString(display) != 64 {
			t.Fatalf("expected displayName truncated to 64 runes, got %d", utf8.RuneCountInString(display))
		}
	})
}

func TestZeroAndNilServiceAndNotifyPanicRecovery(t *testing.T) {
	t.Run("nil Service handles HandleInteraction and NotifyDraftReady safely", func(t *testing.T) {
		var nilSvc *Service
		req := httptest.NewRequest(http.MethodPost, "/interactions", bytes.NewReader([]byte(`{"type":1}`)))
		rec := httptest.NewRecorder()
		nilSvc.HandleInteraction(rec, req)
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("expected 503 on nil service, got %d", rec.Code)
		}
		nilSvc.NotifyDraftReady(context.Background(), ReviewCard{DraftID: uuid.New()})
	})

	t.Run("zero-logger Service recovers panics in config and poster without crashing", func(t *testing.T) {
		secretToken := "super-secret-panic-token-999"
		_, _, pubHex := generateTestKeypair(t)

		svcPoster := &Service{
			config: fakeConfigProvider{cfg: RuntimeConfig{BotToken: secretToken, ReviewChannelID: "123"}},
			poster: &fakeReviewPoster{panicVal: errors.New("boom with Bot " + secretToken)},
		}
		svcPoster.NotifyDraftReady(context.Background(), ReviewCard{DraftID: uuid.New(), Title: "Panic"})

		svcConfig := &Service{
			config: panicConfigProvider{panicVal: fmt.Sprintf("vault panic token=%s key=%s", secretToken, pubHex)},
			poster: &fakeReviewPoster{},
		}
		svcConfig.NotifyDraftReady(context.Background(), ReviewCard{DraftID: uuid.New(), Title: "Config Panic"})
	})

	t.Run("panic values containing secrets are never logged", func(t *testing.T) {
		secretToken := "ultra-secret-bot-token-panic"
		_, _, pubHex := generateTestKeypair(t)
		var logMu sync.Mutex
		var logBuf bytes.Buffer
		logger := slog.New(slog.NewTextHandler(&lockedWriter{mu: &logMu, buf: &logBuf}, nil))

		svcConfig := NewService(ServiceOptions{
			Config: panicConfigProvider{panicVal: fmt.Sprintf("vault panic token=%s key=%s", secretToken, pubHex)},
			Poster: &fakeReviewPoster{},
			Logger: logger,
		})
		svcConfig.NotifyDraftReady(context.Background(), ReviewCard{DraftID: uuid.New()})

		svcPoster := NewService(ServiceOptions{
			Config: fakeConfigProvider{cfg: RuntimeConfig{BotToken: secretToken, PublicKey: pubHex, ReviewChannelID: "123"}},
			Poster: &fakeReviewPoster{panicVal: fmt.Sprintf("Authorization: Bot %s key=%s", secretToken, pubHex)},
			Logger: logger,
		})
		svcPoster.NotifyDraftReady(context.Background(), ReviewCard{DraftID: uuid.New()})

		logMu.Lock()
		logs := logBuf.String()
		logMu.Unlock()
		if strings.Contains(logs, secretToken) || strings.Contains(logs, pubHex) {
			t.Fatalf("secret leaked in panic recovery logs: %s", logs)
		}
		if strings.Count(logs, "panic") < 2 {
			t.Fatalf("expected 2 panic warnings, got logs: %s", logs)
		}
	})

	t.Run("BuildReviewCardPayload truncates oversized platform and author fields", func(t *testing.T) {
		payload := BuildReviewCardPayload(ReviewCard{
			DraftID:  uuid.New(),
			Platform: strings.Repeat("p", 1200),
			Author:   strings.Repeat("a", 1200),
		}, 0)
		embed := payload["embeds"].([]map[string]any)[0]
		fields := embed["fields"].([]map[string]any)
		for _, f := range fields {
			val := f["value"].(string)
			if utf8.RuneCountInString(val) > 1024 {
				t.Fatalf("field %v exceeds 1024 runes: %d", f["name"], utf8.RuneCountInString(val))
			}
		}
	})
}

func TestZeroSecretLeaksAcrossAllErrorPaths(t *testing.T) {
	_, priv, pubHex := generateTestKeypair(t)
	now := time.Unix(1700000000, 0)
	botToken := "secret-bot-token-leak-check"
	leakyErr := fmt.Errorf("upstream failure Authorization: Bot %s pubkey=%s", botToken, pubHex)

	var logMu sync.Mutex
	var logBuf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&lockedWriter{mu: &logMu, buf: &logBuf}, nil))

	cfg := RuntimeConfig{
		PublicKey:       pubHex,
		BotToken:        "  " + botToken + "  ", // padded whitespace must still be redacted
		ReviewGuildID:   "g-main",
		ReviewChannelID: "c-review",
		AllowedUserIDs:  []string{"u1"},
	}

	assertClean := func(t *testing.T, label string, respBody string) {
		t.Helper()
		logMu.Lock()
		logs := logBuf.String()
		logMu.Unlock()
		if strings.Contains(logs, botToken) || strings.Contains(logs, pubHex) {
			t.Fatalf("%s leaked secret into logs: %s", label, logs)
		}
		if strings.Contains(respBody, botToken) || strings.Contains(respBody, pubHex) {
			t.Fatalf("%s leaked secret into HTTP response: %s", label, respBody)
		}
	}

	t.Run("config loader error", func(t *testing.T) {
		svc := NewService(ServiceOptions{
			Config: fakeConfigProvider{err: leakyErr},
			Logger: logger,
			Poster: &fakeReviewPoster{},
			Now:    func() time.Time { return now },
		})
		req := newSignedRequest(t, priv, now, map[string]any{"type": 1})
		rec := httptest.NewRecorder()
		svc.HandleInteraction(rec, req)
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("expected 503, got %d", rec.Code)
		}
		svc.NotifyDraftReady(context.Background(), ReviewCard{DraftID: uuid.New()})
		assertClean(t, "config error", rec.Body.String())
	})

	t.Run("status, queue, upcoming, idea, approve, reject, and notify errors", func(t *testing.T) {
		svc := NewService(ServiceOptions{
			Config:      fakeConfigProvider{cfg: cfg},
			Status:      fakeStatusProvider{err: leakyErr},
			QueueLister: &fakeReviewQueueLister{err: leakyErr},
			Upcoming:    &fakeUpcomingProvider{err: leakyErr},
			Ideas:       &fakeIdeaCreator{err: leakyErr},
			Reviewer:    &fakeDraftReviewer{approveErr: leakyErr, rejectErr: leakyErr},
			Poster:      &fakeReviewPoster{err: leakyErr},
			Logger:      logger,
			Now:         func() time.Time { return now },
		})
		draftID := uuid.New()
		payloads := []struct {
			label   string
			payload map[string]any
		}{
			{"status", map[string]any{"type": 2, "guild_id": "g-main", "user": map[string]any{"id": "u1"}, "data": map[string]any{"name": "zenitcast", "options": []map[string]any{{"type": 1, "name": "status"}}}}},
			{"queue", map[string]any{"type": 2, "guild_id": "g-main", "user": map[string]any{"id": "u1"}, "data": map[string]any{"name": "zenitcast", "options": []map[string]any{{"type": 1, "name": "queue"}}}}},
			{"next", map[string]any{"type": 2, "guild_id": "g-main", "user": map[string]any{"id": "u1"}, "data": map[string]any{"name": "zenitcast", "options": []map[string]any{{"type": 1, "name": "next"}}}}},
			{"idea", map[string]any{"type": 2, "guild_id": "g-main", "user": map[string]any{"id": "u1"}, "data": map[string]any{"name": "zenitcast", "options": []map[string]any{{"type": 1, "name": "idea", "options": []map[string]any{{"type": 3, "name": "thema", "value": "Test"}}}}}}},
			{"approve", map[string]any{"type": 3, "guild_id": "g-main", "user": map[string]any{"id": "u1"}, "data": map[string]any{"component_type": 2, "custom_id": "zc_review:approve:" + draftID.String()}}},
			{"reject", map[string]any{"type": 3, "guild_id": "g-main", "user": map[string]any{"id": "u1"}, "data": map[string]any{"component_type": 2, "custom_id": "zc_review:reject:" + draftID.String()}}},
		}
		for _, tc := range payloads {
			req := newSignedRequest(t, priv, now, tc.payload)
			rec := httptest.NewRecorder()
			svc.HandleInteraction(rec, req)
			assertClean(t, tc.label, rec.Body.String())
		}
		svc.NotifyDraftReady(context.Background(), ReviewCard{DraftID: draftID, Title: "Notify"})
		assertClean(t, "notify", "")
		logMu.Lock()
		logs := logBuf.String()
		logMu.Unlock()
		if !strings.Contains(logs, "[REDACTED]") {
			t.Fatalf("expected [REDACTED] markers in logs, got: %s", logs)
		}
	})
}

func TestRound3SecurityHardening(t *testing.T) {
	pub, priv, pubHex := generateTestKeypair(t)
	now := time.Unix(1700000000, 0)
	ts := strconv.FormatInt(now.Unix(), 10)
	body := []byte(`{"type":1}`)
	sig := signBody(priv, ts, body)

	t.Run("VerifySignature rejects whitespace-padded headers and non-digit timestamps", func(t *testing.T) {
		if err := VerifySignature(pub, " "+sig, ts, body, now); !errors.Is(err, ErrInvalidSignature) {
			t.Fatalf("expected ErrInvalidSignature for padded sig, got %v", err)
		}
		if err := VerifySignature(pub, sig, ts+" ", body, now); !errors.Is(err, ErrInvalidSignature) {
			t.Fatalf("expected ErrInvalidSignature for padded ts, got %v", err)
		}
		for _, badTS := range []string{"+" + ts, "-" + ts, "1700a00000"} {
			badSig := signBody(priv, badTS, body)
			if err := VerifySignature(pub, badSig, badTS, body, now); !errors.Is(err, ErrStaleTimestamp) {
				t.Fatalf("expected ErrStaleTimestamp for %q, got %v", badTS, err)
			}
		}
	})

	t.Run("HandleInteraction rejects duplicate signature or timestamp headers", func(t *testing.T) {
		svc := NewService(ServiceOptions{
			Config: fakeConfigProvider{cfg: RuntimeConfig{PublicKey: pubHex}},
			Now:    func() time.Time { return now },
		})

		reqDupSig := newSignedRawRequest(priv, now, body)
		reqDupSig.Header.Add("X-Signature-Ed25519", strings.Repeat("0", 128))
		rec := httptest.NewRecorder()
		svc.HandleInteraction(rec, reqDupSig)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("expected 401 for duplicate signature header, got %d", rec.Code)
		}

		reqDupTS := newSignedRawRequest(priv, now, body)
		reqDupTS.Header.Add("X-Signature-Timestamp", ts)
		rec = httptest.NewRecorder()
		svc.HandleInteraction(rec, reqDupTS)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("expected 401 for duplicate timestamp header, got %d", rec.Code)
		}
	})

	t.Run("embed limits enforced on autopilot status and updatedEmbeds fields", func(t *testing.T) {
		statusVal := formatAutopilotStatus(true, strings.Repeat("ä", 1500))
		if utf8.RuneCountInString(statusVal) != 1024 {
			t.Fatalf("expected autopilot status clamped to 1024 runes, got %d", utf8.RuneCountInString(statusVal))
		}

		fields := make([]any, 0, 26)
		for i := 0; i < 26; i++ {
			fields = append(fields, map[string]any{"name": fmt.Sprintf("F%d", i), "value": "v", "inline": true})
		}
		embeds := updatedEmbeds(&interactionMessage{
			Embeds: []map[string]any{{"title": "Review", "fields": fields}},
		}, "Freigegeben von @alice", 0x57F287)
		gotFields, ok := embeds[0]["fields"].([]any)
		if !ok || len(gotFields) != 25 {
			t.Fatalf("expected 25 fields max, got %d", len(gotFields))
		}
		last := gotFields[24].(map[string]any)
		if last["name"] != "Status" {
			t.Fatalf("expected last field to be Status, got %v", last)
		}
	})

	t.Run("redactConfigSecrets redacts uppercase and lowercase public key hex", func(t *testing.T) {
		cfg := RuntimeConfig{PublicKey: strings.ToUpper(pubHex)}
		out := redactConfigSecrets("err upper="+strings.ToUpper(pubHex)+" lower="+strings.ToLower(pubHex), cfg)
		if strings.Contains(strings.ToLower(out), strings.ToLower(pubHex)) {
			t.Fatalf("public key hex leaked: %s", out)
		}
	})

	t.Run("SyncCommands rejects invalid snowflakes before registrar call", func(t *testing.T) {
		reg := &fakeCommandRegistrar{}
		for _, bad := range []string{"../evil", "123/456", "abc", strings.Repeat("1", 33)} {
			if _, _, err := SyncCommands(context.Background(), reg, bad, ""); err == nil {
				t.Fatalf("expected error for invalid appID %q", bad)
			}
			if _, _, err := SyncCommands(context.Background(), reg, "12345", bad); err == nil {
				t.Fatalf("expected error for invalid guildID %q", bad)
			}
		}
		if reg.globalCalled || reg.guildCalled {
			t.Fatalf("registrar must not be called for invalid snowflakes")
		}
	})
}
