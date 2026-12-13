package source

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

	"github.com/Zenit-Hosting-de/ZenitCast/internal/campaigns"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
)

const zenitFallbackRSS = `<?xml version="1.0" encoding="UTF-8"?>
<rss version="2.0">
  <channel>
    <title>Zenit-Hosting News</title>
    <link>https://zenit-hosting.de/news</link>
    <description>Neuigkeiten von Zenit-Hosting</description>
    <item>
      <guid>rss-item-1</guid>
      <title>Neuer Minecraft GameServer Launch</title>
      <link>https://zenit-hosting.de/news/minecraft-launch?utm_source=rss</link>
      <description>&lt;p&gt;Ab sofort auf Ryzen 9950X mit DDoS-Schutz.&lt;/p&gt;</description>
      <category>GameServer</category>
      <category>Launch</category>
      <pubDate>Tue, 01 Dec 2026 10:00:00 GMT</pubDate>
    </item>
    <item>
      <guid>rss-item-2</guid>
      <title>99,99% Uptime im Rechenzentrum Frankfurt</title>
      <link>https://zenit-hosting.de/news/uptime-november</link>
      <description>Alle Systeme stabil ohne Ausfall im gesamten Monat.</description>
      <category>Uptime</category>
      <pubDate>Wed, 02 Dec 2026 12:00:00 GMT</pubDate>
    </item>
    <item>
      <guid>rss-item-2</guid>
      <title>99,99% Uptime im Rechenzentrum Frankfurt (Duplikat)</title>
      <link>https://zenit-hosting.de/news/uptime-november</link>
      <description>Doppelte GUID im RSS.</description>
      <pubDate>Wed, 02 Dec 2026 12:00:00 GMT</pubDate>
    </item>
  </channel>
</rss>`

func TestContextFeedFallbackConfigSchema(t *testing.T) {
	reg := DefaultRegistry()
	valid := []string{
		`{"url":"https://zenit-hosting.de/feed.json"}`,
		`{"url":"https://zenit-hosting.de/feed.json","fallbackRssUrl":"https://zenit-hosting.de/feed.xml","autoSuggestCampaigns":true}`,
		`{"url":"https://zenit-hosting.de/feed.json","fallbackRssUrl":"http://feeds.zenit-hosting.de/rss.xml","autoSuggestCampaigns":false}`,
	}
	for _, cfg := range valid {
		if err := reg.ValidateConfig(TypeContext, json.RawMessage(cfg)); err != nil {
			t.Errorf("valid config %s rejected: %v", cfg, err)
		}
	}
	invalid := []string{
		`{"url":"https://zenit-hosting.de/feed.json","fallbackRssUrl":"ftp://zenit-hosting.de/feed.xml"}`,
		`{"url":"https://zenit-hosting.de/feed.json","fallbackRssUrl":"not-a-url"}`,
		`{"url":"https://zenit-hosting.de/feed.json","fallbackRssUrl":"https://example.com/` + strings.Repeat("a", 2050) + `"}`,
		`{"url":"https://zenit-hosting.de/feed.json","autoSuggestCampaigns":"yes"}`,
	}
	for _, cfg := range invalid {
		if err := reg.ValidateConfig(TypeContext, json.RawMessage(cfg)); !errors.Is(err, ErrInvalidConfig) {
			t.Errorf("invalid config %s accepted: %v", cfg, err)
		}
	}
}

func TestContextFeedFallbackOnPrimaryFailures(t *testing.T) {
	rssSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/rss+xml")
		_, _ = w.Write([]byte(zenitFallbackRSS))
	}))
	t.Cleanup(rssSrv.Close)

	cases := []struct {
		name    string
		handler http.HandlerFunc
		timeout int
	}{
		{
			name: "http 500",
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusInternalServerError)
			},
		},
		{
			name: "http 404",
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusNotFound)
			},
		},
		{
			name: "invalid json",
			handler: func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write([]byte(`<html>502 Bad Gateway</html>`))
			},
		},
		{
			name: "invalid schema v1",
			handler: func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write([]byte(`{"version":2,"items":[]}`))
			},
		},
		{
			name: "timeout",
			handler: func(w http.ResponseWriter, r *http.Request) {
				select {
				case <-time.After(2 * time.Second):
				case <-r.Context().Done():
				}
			},
			timeout: 1,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			primary := httptest.NewServer(tc.handler)
			t.Cleanup(primary.Close)

			p := NewContextFeed(HTTPOptions{})
			extra := `,"fallbackRssUrl":"` + rssSrv.URL + `"`
			if tc.timeout > 0 {
				extra += `,"timeoutSeconds":1`
			}
			res, err := p.FetchRequest(context.Background(), FetchRequest{
				Config: contextCfg(primary.URL, extra),
			})
			if err != nil {
				t.Fatalf("expected RSS fallback to succeed, got err: %v", err)
			}
			if !res.UsedFallback {
				t.Fatal("UsedFallback = false, want true")
			}
			if res.PrimaryError == "" {
				t.Fatal("PrimaryError is empty")
			}
			if res.Context != nil {
				t.Fatalf("Context must stay nil on fallback to preserve stored snapshot, got %+v", res.Context)
			}
			if res.Deduplicated != 1 {
				t.Fatalf("Deduplicated = %d, want 1 (duplicate GUID in RSS)", res.Deduplicated)
			}
			if got := strings.Join(ids(res.Items), ","); got != "rss-item-1,rss-item-2" {
				t.Fatalf("items = %s, want rss-item-1,rss-item-2", got)
			}
		})
	}
}

func TestContextFeedFallbackNeverLeaksBearerToken(t *testing.T) {
	const secretKey = "super-secret-zenit-bearer-987654"
	var fallbackAuth atomic.Value
	fallbackAuth.Store("")

	// Plain HTTP fallback server on another origin.
	httpFallback := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if h := r.Header.Get("Authorization"); h != "" {
			fallbackAuth.Store(h)
		}
		_, _ = w.Write([]byte(zenitFallbackRSS))
	}))
	t.Cleanup(httpFallback.Close)

	// HTTPS fallback server on another origin.
	httpsFallback := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if h := r.Header.Get("Authorization"); h != "" {
			fallbackAuth.Store(h)
		}
		_, _ = w.Write([]byte(zenitFallbackRSS))
	}))
	t.Cleanup(httpsFallback.Close)

	var primarySawAuth atomic.Value
	primarySawAuth.Store("")
	primary := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		primarySawAuth.Store(r.Header.Get("Authorization"))
		w.WriteHeader(http.StatusBadGateway)
	}))
	t.Cleanup(primary.Close)

	// Trust both TLS test servers on one client by using httpsFallback's client
	// for httpsFallback test and primary's client for httpFallback test.
	t.Run("https primary to plain http fallback", func(t *testing.T) {
		fallbackAuth.Store("")
		p := NewContextFeed(HTTPOptions{HTTPClient: primary.Client()})
		cfg := contextCfg(primary.URL, `,"fallbackRssUrl":"`+httpFallback.URL+`"`)
		res, err := p.FetchRequest(context.Background(), FetchRequest{Config: cfg, AccessKey: secretKey})
		if err != nil {
			t.Fatalf("fallback failed: %v", err)
		}
		if primarySawAuth.Load() != "Bearer "+secretKey {
			t.Fatalf("primary did not receive Bearer token: %q", primarySawAuth.Load())
		}
		if fallbackAuth.Load() != "" {
			t.Fatalf("SECURITY VIOLATION: Bearer token leaked to HTTP fallback: %q", fallbackAuth.Load())
		}
		if strings.Contains(res.PrimaryError, secretKey) {
			t.Fatalf("PrimaryError leaked key: %q", res.PrimaryError)
		}
	})

	t.Run("https primary to different https fallback origin", func(t *testing.T) {
		fallbackAuth.Store("")
		// Combined client that trusts primary & httpsFallback certs via custom
		// RoundTripper routing.
		rt := roundTripFunc(func(req *http.Request) (*http.Response, error) {
			if req.URL.Host == strings.TrimPrefix(primary.URL, "https://") {
				return primary.Client().Transport.RoundTrip(req)
			}
			return httpsFallback.Client().Transport.RoundTrip(req)
		})
		p := NewContextFeed(HTTPOptions{HTTPClient: &http.Client{Transport: rt}})
		cfg := contextCfg(primary.URL, `,"fallbackRssUrl":"`+httpsFallback.URL+`"`)
		res, err := p.FetchRequest(context.Background(), FetchRequest{Config: cfg, AccessKey: secretKey})
		if err != nil {
			t.Fatalf("fallback failed: %v", err)
		}
		if !res.UsedFallback {
			t.Fatal("expected UsedFallback=true")
		}
		if fallbackAuth.Load() != "" {
			t.Fatalf("SECURITY VIOLATION: Bearer token leaked to other HTTPS origin fallback: %q", fallbackAuth.Load())
		}
	})

	t.Run("both primary and fallback fail redacts key", func(t *testing.T) {
		brokenFallback := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusServiceUnavailable)
		}))
		t.Cleanup(brokenFallback.Close)
		p := NewContextFeed(HTTPOptions{HTTPClient: primary.Client()})
		cfg := contextCfg(primary.URL, `,"fallbackRssUrl":"`+brokenFallback.URL+`"`)
		_, err := p.FetchRequest(context.Background(), FetchRequest{Config: cfg, AccessKey: secretKey})
		if err == nil {
			t.Fatal("expected error when both primary and fallback fail")
		}
		fe, ok := IsFetchError(err)
		if !ok || !strings.Contains(fe.Message, "Fallback-RSS") {
			t.Fatalf("unexpected error: %v", err)
		}
		if strings.Contains(err.Error(), secretKey) {
			t.Fatalf("key leaked in error: %v", err)
		}
	})
}

func TestContextFeedFallbackConditionalGetAndRecovery(t *testing.T) {
	var primaryHealthy atomic.Bool
	var primaryLastINM atomic.Value
	primaryLastINM.Store("")
	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		primaryLastINM.Store(r.Header.Get("If-None-Match"))
		if !primaryHealthy.Load() {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.Header().Set("ETag", `"primary-v1"`)
		_, _ = w.Write([]byte(contextDoc))
	}))
	t.Cleanup(primary.Close)

	var fallbackLastINM atomic.Value
	fallbackLastINM.Store("")
	fallback := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fallbackLastINM.Store(r.Header.Get("If-None-Match"))
		if r.Header.Get("If-None-Match") == `"rss-v1"` {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("ETag", `"rss-v1"`)
		_, _ = w.Write([]byte(zenitFallbackRSS))
	}))
	t.Cleanup(fallback.Close)

	p := NewContextFeed(HTTPOptions{})
	cfg := contextCfg(primary.URL, `,"fallbackRssUrl":"`+fallback.URL+`"`)

	// 1. Primary down -> fallback 200 with ETag.
	res1, err := p.FetchRequest(context.Background(), FetchRequest{Config: cfg})
	if err != nil || !res1.UsedFallback || len(res1.Items) != 2 {
		t.Fatalf("poll 1 = %+v, %v", res1, err)
	}
	// 2. Primary still down -> fallback sends If-None-Match and gets 304.
	res2, err := p.FetchRequest(context.Background(), FetchRequest{Config: cfg, Cursor: res1.Cursor})
	if err != nil || !res2.UsedFallback || !res2.ContextUnchanged || fallbackLastINM.Load() != `"rss-v1"` {
		t.Fatalf("poll 2 = %+v, %v, INM=%q", res2, err, fallbackLastINM.Load())
	}
	// 3. Primary recovers -> must NOT receive fallback ETag; returns full JSON-v1.
	primaryHealthy.Store(true)
	res3, err := p.FetchRequest(context.Background(), FetchRequest{Config: cfg, Cursor: res1.Cursor})
	if err != nil || res3.UsedFallback || len(res3.Context) != 2 || primaryLastINM.Load() != "" {
		t.Fatalf("poll 3 recovery = %+v, %v, primary INM=%q", res3, err, primaryLastINM.Load())
	}
}

func TestContentHashAndFingerprintDedupAcrossFormats(t *testing.T) {
	// JSON-v1 item vs RSS-2.0 fallback item with tracking params & HTML markup.
	jsonTitle := "Neuer Minecraft GameServer Launch"
	jsonURL := "https://zenit-hosting.de/news/minecraft-launch"
	jsonText := "Ab sofort auf Ryzen 9950X mit DDoS-Schutz."

	rssTitle := "  Neuer Minecraft   GameServer Launch "
	rssURL := "http://ZENIT-HOSTING.DE/news/minecraft-launch/?utm_source=rss&utm_medium=feed"
	rssContent := HTMLToText("<p>Ab sofort auf Ryzen 9950X\n  mit DDoS-Schutz.</p>")

	if Fingerprint(jsonTitle, jsonURL, jsonText) != Fingerprint(rssTitle, rssURL, rssContent) {
		t.Fatal("Fingerprint differs between JSON-v1 and RSS-2.0 fallback for same item")
	}
	if ContentHash(jsonTitle, jsonText) == "" {
		t.Fatal("ContentHash returned empty for non-empty content")
	}
	if ContentHash(jsonTitle, jsonText) != ContentHash(rssTitle, rssContent) {
		t.Fatal("ContentHash differs between JSON-v1 and RSS-2.0 fallback for same item")
	}
	// Empty content yields empty ContentHash so anchor-only items stay distinct.
	if ch := ContentHash("Update", "   "); ch != "" {
		t.Fatalf("ContentHash for empty content = %q, want empty", ch)
	}
	// TypeContext must be treated as a feed source for within-source fingerprint dedup.
	if !feedSource(domain.Source{Type: TypeContext}) {
		t.Fatal("feedSource(TypeContext) = false, want true")
	}
}

func TestPollerContextFallbackDedupHealthAndSuggestions(t *testing.T) {
	p, st, _ := newPoller(t)
	ctx := context.Background()

	var events []SyncEvent
	p.AddSyncObserver(func(ev SyncEvent) { events = append(events, ev) })

	primaryDoc := `{
	  "version": 1,
	  "items": [
	    {
	      "id": "ctx-mc-1",
	      "title": "Neuer Minecraft GameServer Launch",
	      "text": "Ab sofort auf Ryzen 9950X mit DDoS-Schutz.",
	      "url": "https://zenit-hosting.de/news/minecraft-launch",
	      "publishedAt": "2026-12-01T10:00:00Z",
	      "tags": ["gameserver", "launch"]
	    }
	  ],
	  "context": [
	    {"id": "ctx-k1", "title": "Nodes", "text": "Ryzen 9950X in Frankfurt."}
	  ]
	}`

	var primaryMode atomic.Int32 // 0 = ok, 1 = 500
	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if primaryMode.Load() != 0 {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		_, _ = w.Write([]byte(primaryDoc))
	}))
	t.Cleanup(primary.Close)

	var fallbackMode atomic.Int32 // 0 = ok, 1 = 503
	fallback := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if fallbackMode.Load() != 0 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		_, _ = w.Write([]byte(zenitFallbackRSS))
	}))
	t.Cleanup(fallback.Close)

	src := &domain.Source{
		Type:         TypeContext,
		Name:         "Zenit-Hosting Feed",
		Config:       contextCfg(primary.URL, `,"fallbackRssUrl":"`+fallback.URL+`","autoSuggestCampaigns":true`),
		Enabled:      true,
		PollInterval: time.Hour,
	}
	if err := st.CreateSource(ctx, src); err != nil {
		t.Fatal(err)
	}

	// Poll 1: Primary JSON-v1 succeeds.
	n, err := p.PollNow(ctx, src.ID)
	if err != nil || n != 1 {
		t.Fatalf("poll 1 = %d, %v", n, err)
	}
	h, err := st.GetSourceSyncHealth(ctx, src.ID)
	if err != nil || h.Status != domain.SyncHealthHealthy || h.UsingFallback || h.TotalSyncs != 1 || h.ConsecutiveFailures != 0 {
		t.Fatalf("health after poll 1 = %+v, %v", h, err)
	}
	sugs, err := st.ListCampaignSuggestions(ctx, domain.SuggestionPending, 50)
	if err != nil || len(sugs) != 1 || sugs[0].TemplateID != campaigns.TemplateGameServerLaunch {
		t.Fatalf("suggestions after poll 1 = %+v, %v", sugs, err)
	}

	// Poll 2: Primary fails with 500 -> automatic RSS-2.0 fallback.
	// rss-item-1 matches ctx-mc-1 via Fingerprint + ContentHash (must be deduplicated!).
	// rss-item-2 is genuinely new (uptime highlight) and repeated once in RSS.
	primaryMode.Store(1)
	n, err = p.PollNow(ctx, src.ID)
	if err != nil || n != 1 {
		t.Fatalf("poll 2 (fallback) = %d, %v (want 1 new item, 1 cross-format dedup)", n, err)
	}
	h, err = st.GetSourceSyncHealth(ctx, src.ID)
	if err != nil || h.Status != domain.SyncHealthDegraded || !h.UsingFallback || h.TotalFallbackSyncs != 1 || h.TotalDeduplicated < 2 || h.LastFallbackAt == nil {
		t.Fatalf("health after fallback = %+v, %v", h, err)
	}
	// Context snapshot from poll 1 must still be intact.
	sc, err := st.GetSourceContext(ctx, src.ID)
	if err != nil || len(sc.Entries) != 1 || sc.Entries[0].ID != "ctx-k1" {
		t.Fatalf("context lost during fallback: %+v, %v", sc, err)
	}
	// Second suggestion created for the new fallback item.
	sugs, err = st.ListCampaignSuggestions(ctx, domain.SuggestionPending, 50)
	if err != nil || len(sugs) != 2 {
		t.Fatalf("suggestions after poll 2 = %d, %v", len(sugs), err)
	}

	// Poll 3: Both primary and fallback fail -> health transitions to error.
	fallbackMode.Store(1)
	if _, err := p.PollNow(ctx, src.ID); err == nil {
		t.Fatal("expected error when primary and fallback fail")
	}
	h, err = st.GetSourceSyncHealth(ctx, src.ID)
	if err != nil || h.Status != domain.SyncHealthError || h.ConsecutiveFailures != 1 || h.TotalErrors != 1 {
		t.Fatalf("health after error = %+v, %v", h, err)
	}

	// Poll 4: Primary recovers -> health returns to healthy, streak resets.
	primaryMode.Store(0)
	if _, err := p.PollNow(ctx, src.ID); err != nil {
		t.Fatalf("poll 4 recovery: %v", err)
	}
	h, err = st.GetSourceSyncHealth(ctx, src.ID)
	if err != nil || h.Status != domain.SyncHealthHealthy || h.UsingFallback || h.ConsecutiveFailures != 0 || h.TotalSyncs != 4 {
		t.Fatalf("health after recovery = %+v, %v", h, err)
	}
	if len(events) != 4 || events[1].Mode != "fallback" || events[2].Result != "error" || events[3].Status != domain.SyncHealthHealthy {
		t.Fatalf("unexpected sync events: %+v", events)
	}
}
