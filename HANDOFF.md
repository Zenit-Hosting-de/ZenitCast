# Handoff – Go Backend (Ticket 4: Zenit-Hosting Feed Auto-Sync, Kampagnen-Templates & Full-Stack E2E-Hardening)

## Umgesetzte Änderungen

### 1. Zenit-Hosting Feed Auto-Sync, RSS-2.0-Fallback, Deduplizierung & Sync-Health
- **Kontext-Feed-Schema & RSS-2.0-Fallback** (`internal/source/context.go`, `internal/source/rss.go`, `internal/source/source.go`):
  - `contextSchema` und `ContextFeedConfig` abwärtskompatibel erweitert um `fallbackRssUrl` (`^https?://\S+$`, maxLength 2048) und `autoSuggestCampaigns` (`boolean`, Default `true`).
  - Bei Fehlern am primären JSON-v1-Endpunkt (Netzwerkfehler, Timeout, HTTP 4xx/5xx, ungültiges JSON oder Schema-v1-Verstoß) fällt `ContextFeed.FetchRequest` automatisch auf `fallbackRssUrl` (RSS 2.0 / Atom / JSON Feed via `gofeed` + SSRF-geschütztem HTTP-Client) zurück.
  - **Sicherheit**: Der Bearer-Zugangsschlüssel wird **niemals** an `fallbackRssUrl` (weder HTTP noch andere HTTPS-Origin) gesendet und aus `PrimaryError` sowie kombinierten Fehlermeldungen zuverlässig redaktiert. Bestehendes Hintergrundwissen (`source_context`) bleibt im Fallback-Betrieb unverändert erhalten.
  - `FetchResult` um `UsedFallback`, `PrimaryError` und `Deduplicated` ergänzt.
- **Gehärtete Deduplizierung** (`internal/source/source.go`, `internal/source/poller.go`, `internal/store/content.go`):
  - `TypeContext` wird in `feedSource()` behandelt und dedupliziert stabil über `ExternalID`, kanonischen `Fingerprint` (inkl. Legacy-Fingerprints) **und** normalisierten `ContentHash` (`source_item.content_hash` in Migration `00017`), sodass identische Einträge beim Wechsel zwischen JSON-v1 und RSS-2.0-Fallback nicht doppelt angelegt werden.
- **Feed-Sync-Health & Prometheus-Metriken** (`internal/store/migrations/00017_feed_sync_health_and_campaign_suggestions.sql`, `internal/store/sync_health.go`, `internal/source/poller.go`, `internal/web/handlers_sources.go`, `internal/web/metrics.go`, `internal/web/server.go`):
  - Persistente Tabelle `source_sync_health` pro Quelle (atomares Upsert via `RecordSourceSyncHealth`) sowie thread-sicherer In-Memory-Tracker und `AddSyncObserver` im `Poller`.
  - `GET /api/sources` und `GET /api/sources/{id}` liefern `syncHealth` (`status`, `usingFallback`, `consecutiveFailures`, `totalSyncs`, `totalErrors`, `totalFallbackSyncs`, `totalDeduplicated`, `lastSuccessAt`, `lastFallbackAt`, `lastDurationMs`).
  - Prometheus `/metrics` exponiert `zenitcast_feed_sync_total{source_type,mode,result}`, `zenitcast_feed_sync_items_total{source_type,outcome}`, `zenitcast_feed_sync_duration_seconds{source_type,mode}` und `zenitcast_feed_sync_healthy{source_id,source_name,source_type}`.

### 2. Vorkonfigurierte Zenit-Hosting Kampagnen-Templates & Automatische Kampagnen-Vorschläge
- **5 Zenit-Hosting Kampagnen-Templates** (`internal/domain/domain.go`, `internal/campaigns/templates.go`, `internal/campaigns/matcher.go`):
  - `gameserver-launch` (`GameServer-Launch`), `promo-rabatt` (`Promo/Rabatt`), `feature-release` (`Feature-Release`), `tech-tipp` (`Tech-Tipp`), `status-uptime-highlight` (`Status/Uptime-Highlight`) mit allen Vertragsfeldern (`id`, `name`, `slugPrefix`, `category`, `description`, `defaultDurationDays`, `recommendedPlatforms`, `hashtags`, `promptHints`, `matchTags`).
  - Deterministischer Matcher (`campaigns.MatchItem` / `campaigns.SuggestFromItem`) ordnet neue Kontext-Feed-Items anhand von JSON-Tags, RSS-Kategorien, Titel und Inhalt dem passendsten Template zu (kein automatisches Veröffentlichen – Human-in-the-Loop bleibt gewahrt).
- **Persistenz & REST-API** (`internal/store/campaign_suggestions.go`, `internal/web/handlers_campaigns.go`, `internal/web/routes.go`, `internal/audit/audit.go`):
  - Tabelle `campaign_suggestion` mit `UNIQUE (source_item_id)` und vollständigen FK-Indizes (abgedeckt in `internal/store/fk_index_test.go`).
  - Registrierte Endpunkte inkl. RBAC, Validierung & Audit-Log:
    - `GET /api/campaigns/templates` (`anyUser`)
    - `POST /api/campaigns/from-template` (`editor`, inkl. eindeutiger Auto-Slug-Generierung via Savepoints, `409 Conflict` bei explizitem Slug-Konflikt, optionaler `suggestionId`-Verknüpfung)
    - `GET /api/campaigns/suggestions` (`anyUser`, `?status=PENDING|ACCEPTED|DISMISSED`, Default `PENDING`)
    - `POST /api/campaigns/suggestions/{id}/accept` (`editor`, transaktional, `201 Created` mit `{ campaign, suggestion }`, `409` bei Doppel-Accept)
    - `POST /api/campaigns/suggestions/{id}/dismiss` (`editor`, `200 OK`, `409` bei Doppel-Dismiss)

### 3. Tests & E2E-Hardening
- `internal/campaigns/campaigns_test.go`: Katalog-, Matcher-, Determinismus- und Slug-Tests.
- `internal/source/fallback_test.go`: Schema-, RSS-2.0-Fallback- (500, 404, Timeout, ungültiges JSON/Schema), Bearer-Leak-Schutz-, Conditional-GET/Recovery-, `ContentHash`/`Fingerprint`-Deduplizierungs- und Poller-Sync-Health-/Vorschlags-Tests.
- `internal/store/sync_health_suggestions_test.go` & `internal/store/fk_index_test.go`: Store-Tests für Migration `00017`, `source_sync_health`, `campaign_suggestion` und Bulk-Delete-FK-Indizes.
- `internal/web/handlers_campaigns_templates_test.go`: DB-freie Handler-/Prometheus-Tests sowie vollständige REST-/RBAC-/409-/Audit-/Metrics-Integrationstests.
- `internal/web/pipeline_integration_test.go`: **Ohne externe DB/Redis lauffähiger** End-to-End-Pipeline-Integrationstest (JSON-v1 mit Bearer-Auth -> RSS-2.0-Fallback ohne Token-Leak -> Cross-Format-Deduplizierung -> Kampagnen-Vorschlag & Template-Kampagne -> Draft mit `PlatformDraft.Media` -> Review-Approval -> Publishing-Queue inkl. transientem Retry & permanentem Fehler -> `/metrics`).
- `cmd/zenitcast/e2e_test.go`: Vollständiger Full-Stack-E2E-Test `TestZenitHostingFeedToPublishE2E` (läuft gegen echte Postgres+Redis-Testumgebung via `ZENITCAST_TEST_DATABASE_URL` / `ZENITCAST_TEST_REDIS_URL`).

## Verifikation
- `gofmt -l` ohne Abweichungen
- `go vet ./...` grün
- `go build ./...` grün
- `go test -race -count=1 ./...` grün (alle Unit- & DB-freien Pipeline-Integrationstests aktiv bestanden; PostgreSQL-/Redis-gebundene Integrationstests werden bei gesetzten `ZENITCAST_TEST_DATABASE_URL`/`ZENITCAST_TEST_REDIS_URL` zusätzlich ausgeführt)
