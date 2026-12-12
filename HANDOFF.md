# Handoff – Go Backend & Worker (Ticket 4: Autonomer Publishing-Autopilot)

## Zusammenfassung der Umsetzung

Ticket 4 (*Autonomer Publishing-Autopilot: Auto-Crossposting, Token-Health, Smart-Retry & Scheduling*) wurde im Go-Backend abwärtskompatibel auf Basis des aktuellen Repository-Stands umgesetzt:

### 1. Einheitliches Token-Refresh-Interface & Konnektoren (`internal/publish/`)
- `publish.CodeRefreshUnsupported`, `publish.TokenRefresher`, `publish.CredentialsRefresher`, `publish.SupportsTokenRefresh`, `publish.RefreshToken` sowie `publish.Registry.SupportsRefresh` ergänzt.
- Token-Refresh für OAuth-/Session-Konnektoren angebunden:
  - `x` & `linkedin`: über bestehendes `RefreshCredentials` (`publish.CredentialsRefresher`, ohne die bestehenden `RefreshToken(ctx, Credentials)`-Signaturen zu brechen).
  - `reddit`: `RefreshToken(ctx, Account)` ergänzt (`publish.TokenRefresher`).
  - `meta`: `RefreshToken(ctx, Account)` über `ExchangeLongLived` (`fb_exchange_token`) implementiert (`publish.TokenRefresher`).
  - `bluesky`: `RefreshToken(ctx, Account)` über `refreshSession` / Fallback `createSession` inkl. JWT-Expiry-Auswertung implementiert (`publish.TokenRefresher`).
  - `discord` & `mastodon`: statische Konnektoren liefern `publish.CodeRefreshUnsupported` (`SupportsRefresh == false`).
- `domain.PlatformTikTok = "tiktok"` als Plattform-Konstante für das Crossposting-Formatprofil ergänzt.

### 2. Proaktiver Token-Refresh-Worker, Pre-Publish-Refresh & Smart-Retry-Queue (`internal/schedule/`, `internal/web/vault.go`)
- **Proaktiver Token-Refresh (`internal/schedule/token_refresh.go`)**:
  - Injizierbares `schedule.TokenRefresher`-Interface, implementiert über `web.Vault.TokenRefresher(registry)` (Entschlüsselung + Connector-Refresh + verschlüsselte Persistierung via `Vault.UpdateCredentials`).
  - Läuft im Scheduler-Lebenszyklus (`Run` mit konfigurierbarem `TokenRefreshInterval`, Default `5m`, sowie in `Maintain`).
  - Prüft Konten mit baldigem Ablauf (`TokenRefreshLeadTime`, Default `30m`) sowie Konten für bevorstehende `PLANNED`-Entries (`PrePublishRefreshWindow`, Default `15m`).
  - Permanente `CodeAuth`-Fehler markieren das Konto als `expired`; transiente Fehler werden geloggt, ohne den Lauf abzubrechen.
  - **Pre-Publish-Refresh** direkt vor `conn.Publish()` in `internal/schedule/scheduler.go` bei knappem/abgelaufenem Token.
- **Smart-Retry-Queue mit Jitter & Rate-Limit-Transparenz (`internal/schedule/schedule.go`, `internal/schedule/autopilot.go`)**:
  - `RetryPolicy.JitterFraction` (z. B. `DefaultJitterFraction = 0.15`) + `BackoffWithRand` (und `Config.RetryRand` für deterministische Tests) bei voll erhaltener Abwärtskompatibilität von `RetryPolicy`.
  - Strukturierte Retry-Queue-Einträge in Redis (`<prefix>schedule:retry:<entryId>` mit TTL) bei Rate-Limit- oder transientem Requeue; automatische Bereinigung bei Erfolg, permanentem Fehler, Stornierung und manuellem Retry.
  - `Service.AutopilotStatus(ctx)` (Scheduler-/Token-Refresh-Status, Plattform-Health, aktive Rate-Limit-Gates, Retry-Queue, fehlgeschlagene Publikationen) und `Service.RetryFailedBatch(ctx, entryIDs, retryAll, actor)` für 1-Klick-Batch-Retry.

### 3. Worker-Telemetrie ohne DB-Abhängigkeit (`internal/worker/`)
- Neue Prometheus-Metriken in `internal/worker/metrics.go`: `zenitcast_worker_running_jobs`, `zenitcast_worker_deferred_jobs_total`, `zenitcast_worker_reclaimed_jobs_total`, `zenitcast_worker_heartbeats_total`.
- In-Memory-Status-Snapshot `Worker.Status()` (`WorkerStatus`) ohne Datenbankabhängigkeit.

### 4. Multi-Plattform-Crossposting, Qualitäts-Check & Auto-Approve/-Schedule (`internal/pipeline/crosspost.go`, `internal/pipeline/pipeline.go`)
- `Service.CrosspostTopic(ctx, CrosspostRequest, actor)` für manuelle Themen und bestehende `sourceItemId`.
- Plattformspezifische Medien-/Formatprofile (`vertical-9x16` + `aspectRatio: "9:16"` für `tiktok` & `meta`/Instagram Reels; `feed-post` für `linkedin`, `x`, `bluesky`, `mastodon`, `reddit`, `discord`) im Prompt-Kontext und abwärtskompatibel in `PlatformDraft.Media`.
- Deterministischer Qualitäts-Check `Service.QualityCheck(ctx, draft, minScore)` (Score `0..100`, `Passed`, `Reasons`) auf Basis von Connector-Validierung, Brand-Checker (verbotene Phrasen / Tonalität), Längen- & Medienprofil-Prüfung.
- Erweiterte `DraftsCorrelation` & `HandleDrafts` mit optionaler Auto-Freigabe (`review.Service.AutoApprove`, strikt über `internal/review`) und optionalem Auto-Scheduling über `pipeline.AutoScheduler` (`*schedule.Service`: `NextSlot` + `Schedule`, Fallback `now+5m`).

### 5. REST-API, Prometheus-Metriken & Wiring (`internal/web/`, `internal/audit/`, `cmd/zenitcast/wire.go`)
- Neue Endpunkte gemäß API-Vertrag:
  - `GET /api/autopilot/status` (`anyUser`)
  - `POST /api/autopilot/token-refresh` (`admin`, Audit-Log `autopilot.token_refresh`)
  - `POST /api/autopilot/crosspost` (`editor`, Audit-Log `autopilot.crosspost`)
  - `POST /api/autopilot/retry-failed` (`reviewer`, Audit-Log `autopilot.retry_failed`)
- Prometheus-Metriken im `stateCollector` (`zenitcast_autopilot_token_refreshes_total`, `zenitcast_autopilot_retry_queue_size`, `zenitcast_autopilot_active_rate_limits`).
- Verdrahtung in `cmd/zenitcast/wire.go`: `vault.TokenRefresher(registry)`, `DefaultJitterFraction` (`0.15`) und `pipe.SetAutoScheduler(sched)`.

## Verifikation
- `go vet ./...`: erfolgreich (keine Befunde)
- `go test -count=1 -race ./...`: erfolgreich (alle Pakete grün; DB-/Redis-Integrationstests sind vorhanden und laufen mit `ZENITCAST_TEST_DATABASE_URL` / `ZENITCAST_TEST_REDIS_URL`, alle neuen Unit-Tests laufen zusätzlich autark mit `miniredis/v2` und `httptest`)
- `go build ./...`: erfolgreich

## Hinweise für Merge & Folgeschritte
- Beim Merge mit vorherigen Tickets (z. B. TikTok-Connector / MCP-Media) ist `publish.TokenRefresher` / `publish.RefreshToken` / `publish.CodeRefreshUnsupported` bereits schnittstellenkompatibel angelegt; `domain.PlatformTikTok` und das `9:16`-Crosspost-Profil greifen automatisch auf einen registrierten TikTok-Connector zu.
- Frontend (`web/`) wurde strikt unverändert gelassen (parallele Ebene).
