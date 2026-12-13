package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/audit"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/campaigns"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/source"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store"
)

// --- DB-free unit tests -------------------------------------------------------

func TestCampaignTemplatesHandlerDirect(t *testing.T) {
	s := &Server{}
	rec := httptest.NewRecorder()
	s.listCampaignTemplates(rec, httptest.NewRequest(http.MethodGet, "/api/campaigns/templates", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	var got []domain.CampaignTemplate
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(got) != 5 {
		t.Fatalf("templates = %d, want 5", len(got))
	}
	ids := map[string]bool{}
	for _, tpl := range got {
		ids[tpl.ID] = true
	}
	for _, wantID := range []string{
		campaigns.TemplateGameServerLaunch,
		campaigns.TemplatePromoRabatt,
		campaigns.TemplateFeatureRelease,
		campaigns.TemplateTechTipp,
		campaigns.TemplateStatusUptimeHighlight,
	} {
		if !ids[wantID] {
			t.Errorf("missing template %q in response", wantID)
		}
	}
}

func TestFeedSyncPrometheusMetricsUnit(t *testing.T) {
	reg := NewMetricsRegistry()
	m, err := newHTTPMetrics(reg, nil)
	if err != nil {
		t.Fatalf("newHTTPMetrics: %v", err)
	}

	// Record events concurrently to verify race-safety.
	var wg sync.WaitGroup
	events := []source.SyncEvent{
		{SourceID: uuid.New(), SourceName: "Zenit Feed", SourceType: source.TypeContext, Mode: "primary", Result: "ok", Status: domain.SyncHealthHealthy, Inserted: 3, Deduplicated: 1, Duration: 120 * time.Millisecond},
		{SourceID: uuid.New(), SourceName: "Zenit Feed", SourceType: source.TypeContext, Mode: "fallback", Result: "ok", Status: domain.SyncHealthDegraded, UsedFallback: true, Inserted: 1, Deduplicated: 2, Duration: 250 * time.Millisecond},
		{SourceID: uuid.New(), SourceName: "Zenit Feed", SourceType: source.TypeContext, Mode: "primary", Result: "error", Status: domain.SyncHealthError, Duration: 500 * time.Millisecond},
	}
	for _, ev := range events {
		wg.Add(1)
		go func(e source.SyncEvent) {
			defer wg.Done()
			m.observeFeedSync(e)
		}(ev)
	}
	wg.Wait()

	rec := httptest.NewRecorder()
	MetricsHandler(reg).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("/metrics status = %d", rec.Code)
	}
	body := rec.Body.String()
	for _, needle := range []string{
		`zenitcast_feed_sync_total{mode="primary",result="ok",source_type="context"} 1`,
		`zenitcast_feed_sync_total{mode="fallback",result="ok",source_type="context"} 1`,
		`zenitcast_feed_sync_total{mode="primary",result="error",source_type="context"} 1`,
		`zenitcast_feed_sync_items_total{outcome="inserted",source_type="context"} 4`,
		`zenitcast_feed_sync_items_total{outcome="deduplicated",source_type="context"} 3`,
		`zenitcast_feed_sync_duration_seconds_count{mode="primary",source_type="context"} 2`,
		`zenitcast_feed_sync_duration_seconds_count{mode="fallback",source_type="context"} 1`,
	} {
		if !strings.Contains(body, needle) {
			t.Errorf("/metrics missing %q\nbody:\n%s", needle, body)
		}
	}
}

// --- Store-backed HTTP handler tests ------------------------------------------

func TestCampaignTemplatesAndFromTemplate(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	revTok, revCSRF, _ := e.loginAs("rita", domain.RoleReviewer)
	edTok, edCSRF, _ := e.loginAs("eddi", domain.RoleEditor)

	// Any logged-in user (including reviewer) can list templates.
	c, raw, _ := e.reqAs(revTok, revCSRF, "GET", "/api/campaigns/templates", nil, false)
	if c != http.StatusOK {
		t.Fatalf("GET /api/campaigns/templates: %d %s", c, raw)
	}
	var tpls []domain.CampaignTemplate
	if err := json.Unmarshal(raw, &tpls); err != nil || len(tpls) != 5 {
		t.Fatalf("templates = %d, %v", len(tpls), err)
	}

	// Reviewer cannot create campaigns from template (403).
	c, raw, _ = e.reqAs(revTok, revCSRF, "POST", "/api/campaigns/from-template",
		map[string]any{"templateId": campaigns.TemplateGameServerLaunch}, true)
	if c != http.StatusForbidden {
		t.Fatalf("reviewer from-template: %d %s", c, raw)
	}

	// Unknown template -> 422.
	c, raw, _ = e.reqAs(edTok, edCSRF, "POST", "/api/campaigns/from-template",
		map[string]any{"templateId": "unknown-template"}, true)
	if c != http.StatusUnprocessableEntity {
		t.Fatalf("unknown template: %d %s", c, raw)
	}

	// Editor creates campaign with auto-generated slug.
	c, raw, _ = e.reqAs(edTok, edCSRF, "POST", "/api/campaigns/from-template",
		map[string]any{"templateId": campaigns.TemplateGameServerLaunch, "name": "Palworld Launch"}, true)
	if c != http.StatusCreated {
		t.Fatalf("from-template auto slug: %d %s", c, raw)
	}
	var camp1 domain.Campaign
	if err := json.Unmarshal(raw, &camp1); err != nil {
		t.Fatal(err)
	}
	if camp1.Slug != "gameserver-launch-palworld-launch" || !camp1.Active || camp1.StartsAt == nil || camp1.EndsAt == nil {
		t.Fatalf("camp1 = %+v", camp1)
	}

	// Second auto-generated slug with same name disambiguates cleanly (-2).
	c, raw, _ = e.reqAs(edTok, edCSRF, "POST", "/api/campaigns/from-template",
		map[string]any{"templateId": campaigns.TemplateGameServerLaunch, "name": "Palworld Launch"}, true)
	if c != http.StatusCreated {
		t.Fatalf("from-template second auto slug: %d %s", c, raw)
	}
	var camp2 domain.Campaign
	if err := json.Unmarshal(raw, &camp2); err != nil {
		t.Fatal(err)
	}
	if camp2.Slug == camp1.Slug || !strings.HasPrefix(camp2.Slug, camp1.Slug+"-") {
		t.Fatalf("expected unique disambiguated slug, got %q vs %q", camp2.Slug, camp1.Slug)
	}

	// Explicit duplicate slug yields 409 Conflict.
	c, raw, _ = e.reqAs(edTok, edCSRF, "POST", "/api/campaigns/from-template",
		map[string]any{"templateId": campaigns.TemplatePromoRabatt, "slug": camp1.Slug}, true)
	if c != http.StatusConflict {
		t.Fatalf("duplicate explicit slug: %d %s", c, raw)
	}

	// Audit entry exists.
	audits, err := e.st.ListAudit(ctx, 50, nil)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, a := range audits {
		if a.Action == audit.ActionCampaignCreate && a.TargetID == camp1.ID.String() {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("missing audit log for campaign %s", camp1.ID)
	}
}

func TestCampaignSuggestionsEndpoints(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	revTok, revCSRF, _ := e.loginAs("rita", domain.RoleReviewer)
	edTok, edCSRF, _ := e.loginAs("eddi", domain.RoleEditor)

	src := &domain.Source{Type: source.TypeContext, Name: "Zenit Feed",
		Config: json.RawMessage(`{"url":"https://zenit-hosting.de/feed.json"}`), Enabled: true, PollInterval: time.Hour}
	if err := e.st.CreateSource(ctx, src); err != nil {
		t.Fatal(err)
	}
	item1 := &domain.SourceItem{SourceID: src.ID, ExternalID: "i1", Title: "Sommer Rabatt 20%", Fingerprint: uuid.NewString()}
	item2 := &domain.SourceItem{SourceID: src.ID, ExternalID: "i2", Title: "99.99% Uptime", Fingerprint: uuid.NewString()}
	for _, it := range []*domain.SourceItem{item1, item2} {
		if _, err := e.st.InsertSourceItem(ctx, it); err != nil {
			t.Fatal(err)
		}
	}
	sug1 := &domain.CampaignSuggestion{
		SourceID: src.ID, SourceItemID: item1.ID, TemplateID: campaigns.TemplatePromoRabatt,
		TemplateName: "Promo/Rabatt", SuggestedName: "Promo/Rabatt: Sommer Rabatt 20%",
		SuggestedSlug: "promo-sommer-rabatt", Description: "20% Rabatt auf VPS",
		Reason: "Tag-Treffer: rabatt", Tags: []string{"rabatt", "vps"}, Status: domain.SuggestionPending,
	}
	sug2 := &domain.CampaignSuggestion{
		SourceID: src.ID, SourceItemID: item2.ID, TemplateID: campaigns.TemplateStatusUptimeHighlight,
		TemplateName: "Status/Uptime-Highlight", SuggestedName: "Status/Uptime-Highlight: 99.99% Uptime",
		SuggestedSlug: "uptime-99-99", Description: "Stabile Infrastruktur",
		Reason: "Tag-Treffer: uptime", Tags: []string{"uptime"}, Status: domain.SuggestionPending,
	}
	for _, sug := range []*domain.CampaignSuggestion{sug1, sug2} {
		if inserted, err := e.st.InsertCampaignSuggestion(ctx, sug); err != nil || !inserted {
			t.Fatalf("insert suggestion: inserted=%v err=%v", inserted, err)
		}
	}
	// Idempotent insert for same sourceItemId does not duplicate.
	dup := *sug1
	dup.ID = uuid.Nil
	if inserted, err := e.st.InsertCampaignSuggestion(ctx, &dup); err != nil || inserted {
		t.Fatalf("duplicate suggestion insert: inserted=%v err=%v", inserted, err)
	}

	// GET /api/campaigns/suggestions (default PENDING) allowed for reviewer.
	c, raw, _ := e.reqAs(revTok, revCSRF, "GET", "/api/campaigns/suggestions", nil, false)
	if c != http.StatusOK {
		t.Fatalf("GET suggestions: %d %s", c, raw)
	}
	var pending []domain.CampaignSuggestion
	if err := json.Unmarshal(raw, &pending); err != nil || len(pending) != 2 {
		t.Fatalf("pending suggestions = %d, %v", len(pending), err)
	}
	// Invalid status filter -> 422.
	if c, raw, _ := e.reqAs(revTok, revCSRF, "GET", "/api/campaigns/suggestions?status=BOGUS", nil, false); c != http.StatusUnprocessableEntity {
		t.Fatalf("invalid status: %d %s", c, raw)
	}

	// Reviewer cannot accept or dismiss (403).
	if c, _, _ := e.reqAs(revTok, revCSRF, "POST", "/api/campaigns/suggestions/"+sug1.ID.String()+"/accept", nil, true); c != http.StatusForbidden {
		t.Fatalf("reviewer accept: %d", c)
	}
	if c, _, _ := e.reqAs(revTok, revCSRF, "POST", "/api/campaigns/suggestions/"+sug2.ID.String()+"/dismiss", nil, true); c != http.StatusForbidden {
		t.Fatalf("reviewer dismiss: %d", c)
	}

	// Editor accepts sug1 with override name.
	c, raw, _ = e.reqAs(edTok, edCSRF, "POST", "/api/campaigns/suggestions/"+sug1.ID.String()+"/accept",
		map[string]any{"name": "Sommer-Promo 2026"}, true)
	if c != http.StatusCreated {
		t.Fatalf("accept suggestion: %d %s", c, raw)
	}
	var accepted struct {
		Campaign   domain.Campaign           `json:"campaign"`
		Suggestion domain.CampaignSuggestion `json:"suggestion"`
	}
	if err := json.Unmarshal(raw, &accepted); err != nil {
		t.Fatal(err)
	}
	if accepted.Campaign.Name != "Sommer-Promo 2026" || accepted.Campaign.Slug != "promo-sommer-rabatt" ||
		accepted.Suggestion.Status != domain.SuggestionAccepted || accepted.Suggestion.CampaignID == nil ||
		*accepted.Suggestion.CampaignID != accepted.Campaign.ID || accepted.Suggestion.ResolvedAt == nil {
		t.Fatalf("accepted response = %+v", accepted)
	}
	// Double accept -> 409 Conflict.
	if c, raw, _ := e.reqAs(edTok, edCSRF, "POST", "/api/campaigns/suggestions/"+sug1.ID.String()+"/accept", nil, true); c != http.StatusConflict {
		t.Fatalf("double accept: %d %s", c, raw)
	}

	// Editor dismisses sug2.
	c, raw, _ = e.reqAs(edTok, edCSRF, "POST", "/api/campaigns/suggestions/"+sug2.ID.String()+"/dismiss", nil, true)
	if c != http.StatusOK {
		t.Fatalf("dismiss suggestion: %d %s", c, raw)
	}
	var dismissed domain.CampaignSuggestion
	if err := json.Unmarshal(raw, &dismissed); err != nil || dismissed.Status != domain.SuggestionDismissed || dismissed.ResolvedAt == nil {
		t.Fatalf("dismissed = %+v, %v", dismissed, err)
	}
	// Double dismiss -> 409 Conflict.
	if c, raw, _ := e.reqAs(edTok, edCSRF, "POST", "/api/campaigns/suggestions/"+sug2.ID.String()+"/dismiss", nil, true); c != http.StatusConflict {
		t.Fatalf("double dismiss: %d %s", c, raw)
	}

	// Filtered queries return ACCEPTED and DISMISSED accurately.
	for status, wantCount := range map[string]int{"PENDING": 0, "ACCEPTED": 1, "DISMISSED": 1} {
		c, raw, _ := e.reqAs(edTok, edCSRF, "GET", "/api/campaigns/suggestions?status="+status, nil, false)
		var list []domain.CampaignSuggestion
		if c != http.StatusOK || json.Unmarshal(raw, &list) != nil || len(list) != wantCount {
			t.Fatalf("status=%s: code=%d len=%d raw=%s", status, c, len(list), raw)
		}
	}
}

func TestSourcesSyncHealthAndMetrics(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()

	src := &domain.Source{Type: source.TypeContext, Name: "Zenit Feed",
		Config:  json.RawMessage(`{"url":"https://zenit-hosting.de/feed.json","fallbackRssUrl":"https://zenit-hosting.de/feed.xml"}`),
		Enabled: true, PollInterval: time.Hour}
	if err := e.st.CreateSource(ctx, src); err != nil {
		t.Fatal(err)
	}
	// Before any sync: status is idle.
	c, raw, _ := e.req("GET", "/api/sources/"+src.ID.String(), nil, false)
	if c != http.StatusOK || !strings.Contains(string(raw), `"status":"idle"`) {
		t.Fatalf("idle syncHealth: %d %s", c, raw)
	}

	// Record degraded fallback sync in store & observer.
	if _, err := e.st.RecordSourceSyncHealth(ctx, store.SourceSyncHealthUpdate{
		SourceID: src.ID, Success: true, UsedFallback: true, Deduplicated: 3, DurationMs: 145, PrimaryError: "HTTP 500", At: time.Now().UTC(),
	}); err != nil {
		t.Fatal(err)
	}
	e.srv.metrics.observeFeedSync(source.SyncEvent{
		SourceID: src.ID, SourceName: src.Name, SourceType: src.Type,
		Mode: "fallback", Result: "ok", Status: domain.SyncHealthDegraded,
		UsedFallback: true, Inserted: 2, Deduplicated: 3, Duration: 145 * time.Millisecond,
	})

	c, raw, _ = e.req("GET", "/api/sources", nil, false)
	if c != http.StatusOK || !strings.Contains(string(raw), `"status":"degraded"`) || !strings.Contains(string(raw), `"usingFallback":true`) ||
		!strings.Contains(string(raw), `"totalDeduplicated":3`) {
		t.Fatalf("degraded syncHealth: %d %s", c, raw)
	}

	// /metrics exposes all feed sync metrics including healthy gauge (= 0 for degraded).
	c, raw, _ = e.reqAs("", "", "GET", "/metrics", nil, false)
	body := string(raw)
	for _, needle := range []string{
		`zenitcast_feed_sync_total{mode="fallback",result="ok",source_type="context"} 1`,
		`zenitcast_feed_sync_items_total{outcome="inserted",source_type="context"} 2`,
		`zenitcast_feed_sync_items_total{outcome="deduplicated",source_type="context"} 3`,
		`zenitcast_feed_sync_duration_seconds_count{mode="fallback",source_type="context"} 1`,
		`zenitcast_feed_sync_healthy{source_id="` + src.ID.String() + `",source_name="Zenit Feed",source_type="context"} 0`,
	} {
		if c != http.StatusOK || !strings.Contains(body, needle) {
			t.Errorf("/metrics missing %q (status %d)", needle, c)
		}
	}
}
