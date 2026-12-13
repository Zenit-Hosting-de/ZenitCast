package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/campaigns"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish/publishtest"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/review"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/source"
)

// TestFullPipelineFeedToPublishIntegration verifies the end-to-end Zenit-Hosting
// pipeline completely without an external PostgreSQL or Redis server so it runs
// on every `go test -race ./...`:
//
//  1. HTTPS JSON-v1 Context Feed with Bearer authentication
//  2. Automatic RSS-2.0 fallback on primary HTTP 500 without Bearer token leak
//  3. Cross-format deduplication via ExternalID, Fingerprint and ContentHash
//  4. Deterministic automatic campaign suggestion + template campaign creation
//  5. Draft with structured PlatformDraft.Media metadata & review state machine
//  6. Publishing queue with mock connector: transient retry -> idempotent publish
//     + permanent failure handling
//  7. Prometheus /metrics exposition for feed sync counters, items & duration
func TestFullPipelineFeedToPublishIntegration(t *testing.T) {
	ctx := context.Background()
	const bearerSecret = "zenit-e2e-secret-token-42"

	// 1. Primary HTTPS JSON-v1 context feed + HTTP RSS-2.0 fallback feed.
	var primaryDown atomic.Bool
	primaryJSON := `{
	  "version": 1,
	  "items": [
	    {
	      "id": "zh-launch-1",
	      "title": "Minecraft & Palworld GameServer Launch auf Ryzen 9950X",
	      "text": "Sofortiges Deployment mit NVMe-Storage und DDoS-Schutz in Frankfurt.",
	      "url": "https://zenit-hosting.de/news/ryzen-gameserver-launch",
	      "publishedAt": "2026-12-10T10:00:00Z",
	      "tags": ["gameserver", "launch", "minecraft"]
	    }
	  ],
	  "context": [
	    {"id": "ctx-nodes", "title": "Standort Frankfurt", "text": "Ryzen 9950X mit 10 Gbit/s Anbindung."}
	  ]
	}`
	primarySrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+bearerSecret {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if primaryDown.Load() {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(primaryJSON))
	}))
	defer primarySrv.Close()

	var fallbackReceivedAuth atomic.Bool
	fallbackRSS := `<?xml version="1.0" encoding="UTF-8"?>
	<rss version="2.0"><channel><title>Zenit-Hosting RSS</title>
	  <item>
	    <guid>rss-guid-launch-1</guid>
	    <title>Minecraft &amp; Palworld GameServer Launch auf Ryzen 9950X</title>
	    <link>http://zenit-hosting.de/news/ryzen-gameserver-launch/?utm_source=rss</link>
	    <description>&lt;p&gt;Sofortiges Deployment mit NVMe-Storage und DDoS-Schutz in Frankfurt.&lt;/p&gt;</description>
	    <category>GameServer</category>
	    <pubDate>Thu, 10 Dec 2026 10:00:00 GMT</pubDate>
	  </item>
	  <item>
	    <guid>rss-guid-promo-2</guid>
	    <title>Winter-Promo: 20% Rabatt auf alle VPS-Pakete</title>
	    <link>https://zenit-hosting.de/news/winter-promo</link>
	    <description>Jetzt mit Gutschein ZENIT20 sparen – nur bis Monatsende.</description>
	    <category>Promo</category>
	    <category>Rabatt</category>
	    <pubDate>Fri, 11 Dec 2026 12:00:00 GMT</pubDate>
	  </item>
	</channel></rss>`
	fallbackSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			fallbackReceivedAuth.Store(true)
		}
		w.Header().Set("Content-Type", "application/rss+xml")
		_, _ = w.Write([]byte(fallbackRSS))
	}))
	defer fallbackSrv.Close()

	// Prometheus metrics setup (DB-free).
	reg := NewMetricsRegistry()
	metrics, err := newHTTPMetrics(reg, nil)
	if err != nil {
		t.Fatalf("newHTTPMetrics: %v", err)
	}

	// In-memory deduplication & pipeline store for this DB-free integration run.
	srcID := uuid.New()
	seenExtIDs := map[string]bool{}
	seenFingerprints := map[string]bool{}
	seenContentHashes := map[string]bool{}
	var storedItems []domain.SourceItem

	storeItem := func(d source.ItemDraft) (domain.SourceItem, bool) {
		fp := source.Fingerprint(d.Title, d.URL, d.Content)
		ch := source.ContentHash(d.Title, d.Content)
		if seenExtIDs[d.ExternalID] || seenFingerprints[fp] || (ch != "" && seenContentHashes[ch]) {
			return domain.SourceItem{}, false
		}
		seenExtIDs[d.ExternalID] = true
		seenFingerprints[fp] = true
		if ch != "" {
			seenContentHashes[ch] = true
		}
		item := domain.SourceItem{
			ID: uuid.New(), SourceID: srcID, ExternalID: d.ExternalID,
			Title: d.Title, URL: d.URL, Summary: d.Summary, Content: d.Content,
			PublishedAt: d.PublishedAt, Fingerprint: fp, ContentHash: ch, Raw: d.Raw,
			CreatedAt: time.Now().UTC(),
		}
		storedItems = append(storedItems, item)
		return item, true
	}

	feed := source.NewContextFeed(source.HTTPOptions{HTTPClient: primarySrv.Client()})
	cfgJSON, _ := json.Marshal(map[string]any{
		"url":                  primarySrv.URL,
		"fallbackRssUrl":       fallbackSrv.URL,
		"autoSuggestCampaigns": true,
		"initialItems":         10,
	})

	// Step A: Primary JSON-v1 poll with Bearer auth.
	start := time.Now()
	res1, err := feed.FetchRequest(ctx, source.FetchRequest{Config: cfgJSON, AccessKey: bearerSecret})
	if err != nil {
		t.Fatalf("primary fetch failed: %v", err)
	}
	if res1.UsedFallback || len(res1.Items) != 1 || len(res1.Context) != 1 {
		t.Fatalf("unexpected primary result: %+v", res1)
	}
	inserted1, dedup1 := 0, res1.Deduplicated
	for _, it := range res1.Items {
		if _, ok := storeItem(it); ok {
			inserted1++
		} else {
			dedup1++
		}
	}
	metrics.observeFeedSync(source.SyncEvent{
		SourceID: srcID, SourceName: "Zenit-Hosting", SourceType: source.TypeContext,
		Mode: "primary", Result: "ok", Status: domain.SyncHealthHealthy,
		Inserted: inserted1, Deduplicated: dedup1, Duration: time.Since(start),
	})

	// Step B: Primary fails (500) -> automatic RSS-2.0 fallback + cross-format dedup.
	primaryDown.Store(true)
	start = time.Now()
	res2, err := feed.FetchRequest(ctx, source.FetchRequest{Config: cfgJSON, Cursor: res1.Cursor, AccessKey: bearerSecret})
	if err != nil {
		t.Fatalf("fallback fetch failed: %v", err)
	}
	if !res2.UsedFallback || res2.PrimaryError == "" || strings.Contains(res2.PrimaryError, bearerSecret) {
		t.Fatalf("unexpected fallback metadata: used=%v primaryErr=%q", res2.UsedFallback, res2.PrimaryError)
	}
	if fallbackReceivedAuth.Load() {
		t.Fatal("Bearer token leaked to RSS fallback server")
	}
	inserted2, dedup2 := 0, res2.Deduplicated
	for _, it := range res2.Items {
		if _, ok := storeItem(it); ok {
			inserted2++
		} else {
			dedup2++
		}
	}
	if inserted2 != 1 || dedup2 != 1 || len(storedItems) != 2 {
		t.Fatalf("cross-format dedup failed: inserted=%d dedup=%d totalStored=%d", inserted2, dedup2, len(storedItems))
	}
	metrics.observeFeedSync(source.SyncEvent{
		SourceID: srcID, SourceName: "Zenit-Hosting", SourceType: source.TypeContext,
		Mode: "fallback", Result: "ok", Status: domain.SyncHealthDegraded, UsedFallback: true,
		Inserted: inserted2, Deduplicated: dedup2, Duration: time.Since(start),
	})

	// Step C: Automatic campaign suggestions (deterministic) -> accept into campaign.
	var suggestions []*domain.CampaignSuggestion
	for _, item := range storedItems {
		sug, ok := campaigns.SuggestFromItem(item)
		if !ok {
			t.Fatalf("expected suggestion for item %q", item.Title)
		}
		suggestions = append(suggestions, sug)
	}
	if suggestions[0].TemplateID != campaigns.TemplateGameServerLaunch {
		t.Fatalf("item 0 template = %q, want %q", suggestions[0].TemplateID, campaigns.TemplateGameServerLaunch)
	}
	if suggestions[1].TemplateID != campaigns.TemplatePromoRabatt {
		t.Fatalf("item 1 template = %q, want %q", suggestions[1].TemplateID, campaigns.TemplatePromoRabatt)
	}

	// Accept suggestion 0 -> Campaign (human-in-the-loop).
	now := time.Now().UTC()
	tpl, _ := campaigns.GetTemplate(suggestions[0].TemplateID)
	end := now.AddDate(0, 0, tpl.DefaultDurationDays)
	camp := domain.Campaign{
		ID:          uuid.New(),
		Slug:        suggestions[0].SuggestedSlug,
		Name:        suggestions[0].SuggestedName,
		Description: suggestions[0].Description,
		StartsAt:    &now,
		EndsAt:      &end,
		Active:      true,
	}
	suggestions[0].Status = domain.SuggestionAccepted
	suggestions[0].CampaignID = &camp.ID
	suggestions[0].ResolvedAt = &now

	// Step D: Draft with Media metadata -> Review approval -> Schedule -> Publish queue.
	mediaJSON := json.RawMessage(`[{"type":"image","assetId":"inbox-hero-ryzen-01","mimeType":"image/png","alt":"Zenit-Hosting Ryzen 9950X GameServer Banner"}]`)
	draft := &domain.PlatformDraft{
		ID:        uuid.New(),
		PostID:    uuid.New(),
		Platform:  domain.PlatformDiscord,
		VariantNo: 1,
		Text:      "Neue Minecraft & Palworld GameServer auf Ryzen 9950X – sofort online mit DDoS-Schutz!",
		Hashtags:  tpl.Hashtags,
		LinkURL:   "https://zenit-hosting.de/news/ryzen-gameserver-launch?utm_campaign=" + camp.Slug,
		Media:     mediaJSON,
		Status:    domain.DraftDraft,
		Version:   1,
		Selected:  true,
	}
	// Validate review state machine transitions through full lifecycle.
	transition := func(to domain.DraftStatus) {
		t.Helper()
		if !review.CanTransition(draft.Status, to) {
			t.Fatalf("transition %s -> %s not allowed", draft.Status, to)
		}
		draft.Status = to
	}
	transition(domain.DraftInReview)
	transition(domain.DraftApproved)
	v := draft.Version
	draft.ApprovedVersion = &v
	if !review.IsApproved(draft) {
		t.Fatal("draft must be approved before scheduling")
	}
	transition(domain.DraftScheduled)
	transition(domain.DraftPublishing)

	// Step E: Publish via mock connector with transient failure -> retry -> success.
	conn := publishtest.New(domain.PlatformDiscord)
	conn.Errors = []error{
		publish.Transient(publish.CodeServer, "Discord vorübergehend nicht erreichbar", errors.New("503")),
		nil,
	}
	acc := publish.Account{ID: uuid.New(), Platform: domain.PlatformDiscord, DisplayName: "Zenit Discord"}
	// Verify media metadata on the draft is valid JSON and preserved.
	var mediaItems []map[string]string
	if err := json.Unmarshal(draft.Media, &mediaItems); err != nil || len(mediaItems) != 1 || mediaItems[0]["assetId"] != "inbox-hero-ryzen-01" {
		t.Fatalf("draft media metadata invalid: %s (%v)", draft.Media, err)
	}
	content := publish.PostContent{
		Text:     draft.Text,
		Hashtags: draft.Hashtags,
		LinkURL:  draft.LinkURL,
	}
	if issues := conn.Validate(content); len(issues) > 0 {
		t.Fatalf("unexpected validation issues: %+v", issues)
	}
	idempKey := "pub:" + draft.ID.String()

	// Attempt 1: transient error -> requeue to SCHEDULED.
	_, err = conn.Publish(ctx, acc, content, idempKey)
	if !publish.IsTransient(err) {
		t.Fatalf("attempt 1 expected transient publish.Error, got %v", err)
	}
	transition(domain.DraftScheduled) // retry queued
	transition(domain.DraftPublishing)

	// Attempt 2: succeeds -> PUBLISHED.
	pubRes, err := conn.Publish(ctx, acc, content, idempKey)
	if err != nil || pubRes.ExternalID == "" || pubRes.URL == "" {
		t.Fatalf("attempt 2 publish failed: res=%+v err=%v", pubRes, err)
	}
	transition(domain.DraftPublished)
	if conn.Published() != 1 || len(conn.Calls()) != 2 {
		t.Fatalf("connector calls=%d published=%d, want 2 calls / 1 published", len(conn.Calls()), conn.Published())
	}
	// Verify rendered post carries the campaign UTM slug and template hashtags.
	rendered := conn.Calls()[1].Content.Render()
	if !strings.Contains(rendered, "utm_campaign="+camp.Slug) || !strings.Contains(rendered, "#GameServer") {
		t.Fatalf("rendered post missing campaign UTM or hashtag: %q", rendered)
	}

	// Permanent error path on a second draft -> FAILED -> manual retry -> SCHEDULED.
	connPerm := publishtest.New(domain.PlatformDiscord)
	connPerm.Errors = []error{publish.Permanent(publish.CodeAuth, "Webhook ungültig", nil)}
	draft2 := &domain.PlatformDraft{ID: uuid.New(), Status: domain.DraftPublishing, Version: 1, ApprovedVersion: &v}
	_, err = connPerm.Publish(ctx, acc, content, "pub:"+draft2.ID.String())
	if err == nil || publish.IsTransient(err) || publish.ErrorCode(err) != publish.CodeAuth {
		t.Fatalf("expected permanent auth error, got %v", err)
	}
	if !review.CanTransition(draft2.Status, domain.DraftFailed) || !review.CanTransition(domain.DraftFailed, domain.DraftScheduled) {
		t.Fatal("expected PUBLISHING -> FAILED -> SCHEDULED transitions to be allowed")
	}

	// Step F: Verify /metrics reports both primary and fallback sync runs.
	rec := httptest.NewRecorder()
	MetricsHandler(reg).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	metricsBody := rec.Body.String()
	for _, needle := range []string{
		`zenitcast_feed_sync_total{mode="primary",result="ok",source_type="context"} 1`,
		`zenitcast_feed_sync_total{mode="fallback",result="ok",source_type="context"} 1`,
		`zenitcast_feed_sync_items_total{outcome="inserted",source_type="context"} 2`,
		`zenitcast_feed_sync_items_total{outcome="deduplicated",source_type="context"} 1`,
	} {
		if !strings.Contains(metricsBody, needle) {
			t.Errorf("/metrics missing %q", needle)
		}
	}
}
