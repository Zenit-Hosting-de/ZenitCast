# Handoff – Backend (Google Gemini Veo 3.1 & Imagen 4 Media-Provider, Smart-Fallback & Budget-Guard)

## Zusammenfassung
Auf Basis der MCP- & Multi-Modal-Media-Schicht (`feat/agent-pipe-5f901d0c-backend` / `413fe4c`) wurden im Go-Backend der offizielle **Google Gemini API Media-Provider** (**Imagen 4** für Bilder & **Veo 3.1 / Veo 3.1 Fast** für asynchrone Videos), eine konfigurierbare **Smart-Fallback-Chain** (`media.Router`) sowie ein persistenter, konkurrenzsicherer **Budget-Guard** (`media.BudgetGuard`) inkl. verschlüsselter Vault-/Env-Schlüsselverwaltung und REST-API umgesetzt.

## Neue & geänderte Komponenten
1. **Google Gemini Provider (`internal/media/gemini_provider.go`, `internal/media/media.go`)**:
   - `GeminiProvider` (ID `"gemini"`, Capabilities `image`, `video`, implementiert `media.Provider` & `media.CostEstimator`):
     - **Authentifizierung**: Sendet API-Key ausschließlich im Header `x-goog-api-key` (niemals als URL-Query-Parameter), aufgelöst in der Reihenfolge **AES-GCM Vault (`ScopeMediaAPIKey = "media.apikey"`) -> `GEMINI_API_KEY` / `GEMINI_API_KEY_FILE` -> `ZENITCAST_GEMINI_API_KEY`**. Klartext-Keys erscheinen niemals in Settings, Logs, Fehlern, Audit-Logs oder HTTP-Antworten.
     - **Imagen 4 (`CapabilityImage`)**: Synchroner Aufruf von `POST {baseUrl}/models/{imageModel}:predict` (Standard `imagen-4.0-generate-001`; wählbar `imagen-4.0-fast-generate-001`, `imagen-4.0-ultra-generate-001`), Aspect-Ratio-Normalisierung (inkl. `4:5 -> 3:4`), Base64-Dekodierung & atomare Speicherung im `AssetStore`.
     - **Veo 3.1 / Veo 3.1 Fast (`CapabilityVideo`)**: Asynchroner Aufruf von `POST {baseUrl}/models/{videoModel}:predictLongRunning` (`veo-3.1-generate-preview` bzw. `veo-3.1-fast-generate-preview`), sofortige LRO-Fehlerklassifizierung bereits in der Start-Antwort vor dem Operation-Name-Check, LRO-Operation-Polling (`GET {baseUrl}/{operationName}`) mit strikter Operation-Name-Validierung, konfigurierbarem Polling-Intervall & Timeout, Retry bei transienten 5xx-Polls, Unterstützung für Inline-Base64 & Files-API-URI-Download.
     - **Download- & SSRF-Schutz**: `netguard`-geschützte HTTP-Clients (inkl. `BlockPrivateMedia` aus `ZENITCAST_SOURCES_BLOCK_PRIVATE`), API-Requests ohne Redirects, Video-Download- & MCP-HTTP-Client prüfen **jeden** Hop der gesamten Redirect-Kette (`via`) auf Origin-Gleichheit (verhindert auch 3-Hop-Bounce-Back-Credential-Re-Attachment sowie Schema-Downgrades und Non-HTTP(S)-Schemas), entfernen `x-goog-api-key`, `Authorization`, `Proxy-Authorization` & `Cookie` zwingend bei Origin-Wechsel, validieren `Content-Type` (`video/*` / `image/*`), lehnen leere Assets sowie HTML/XML-Fehlerseiten unter `application/octet-stream` ab und begrenzen Download- sowie JSON-Antwortgrößen strikt (`MaxAssetBytes` / `maxGeminiJSONBytes` / `maxGeminiProbeBytes`).
     - **Verbindungstest (`TestConnection`)**: Prüft `GET {baseUrl}/models?pageSize=100` inkl. strikter JSON-Objekt-/Feld-Validierung (lehnt HTML, `null`, Arrays und fremde JSON-Objekte ohne `models`/`nextPageToken` ab) und liefert `mcpclient.ProbeResult` mit Latenz, Modell-Tools und vollständig redigierten Fehlern.
     - **Strukturierte Fehlerklassifikation**: `ErrRateLimited` (HTTP 429 / `RESOURCE_EXHAUSTED`), `ErrProviderAuth` (401/403), `ErrTimeout`, `ErrProviderUnavailable` (5xx), `ErrBudgetExceeded`, `content_filtered` (Imagen 4 `raiFilteredReason` & Veo 3.1 `raiMediaFilteredReasons`), `ProviderError`.
     - **Provider-Timeouts**: Implementiert `media.TimeoutEstimator`, damit konfigurierte Gemini-`timeoutSeconds` (bis 1800 s) vom `media.Router` respektiert werden.

2. **Budget-Guard (`internal/media/budget.go`)**:
   - `ProviderBudgetConfig` pro Provider: `monthlyCostLimitUsd`, `monthlyAssetLimit`, `warnThresholdPct` (1..99, Default 80 %), `hardStop` (Default `true`), optionale `costPerAssetUsd`-Overrides pro Capability (`image`, `video`, `audio`).
   - Race-sichere `Reserve` -> `Commit` / `Release`-Buchung (verhindert parallele Budget-Überschreitungen; fehlgeschlagene Aufrufe geben ihre Reservierung sofort frei; `OnWarning`-Callbacks laufen deadlock-frei außerhalb des Locks; Budget-Commits laufen `WithoutCancel`-geschützt).
   - `FileBudgetStore` (atomare JSON-Persistenz `<mediaDir>/budget-usage.json`, `0640`, TOCTOU-freies Lesen via `os.OpenRoot` + `Lstat`/`SameFile`/Regular-File-Check & 16-MiB-Read-Limit) + `MemoryBudgetStore` für Tests + `NaN`/`Inf`-Schutz.
   - Liefert detaillierten `ProviderBudgetStatus` (`status`: `unlimited` | `ok` | `warning` | `exceeded`, `usedCostUsd`, `usedAssets`, `assetsByKind`, `costUtilizationPct`, `assetUtilizationPct`, `utilizationPct`, `warning`, `blocked`), Warn-Logging & Monats-Reset (`ResetMonth`).

3. **Smart-Fallback-Chain (`internal/media/router.go`, `internal/pipeline/media.go`)**:
   - `RoutingConfig` pro Modalität (`image`, `video`, `audio`) mit expliziter Provider-Prioritätsliste (z. B. `["gemini", "openart", "custom-mcp"]`) und `fallbackOnError` (Default `true`); `MarshalJSON` serialisiert `image`, `video` und `audio` immer explizit als JSON-Arrays (`[]`) und `fallbackOnError` als Boolean (nie `null` oder ausgelassen).
   - Automatischer Fallback bei Rate-Limits (`429`), Timeouts, Upstream-Fehlern und Budget-Hard-Stops (`ErrBudgetExceeded` überspringt den erschöpften Provider ohne API-Call und nutzt den nächsten Provider in der Kette).
   - `pipeline.MediaOrchestrator` delegiert Priorität, Timeouts (`DefaultAssetTimeout = 90s`, `DefaultVideoTimeout = 10m`), Budget-Guard & Fallback vollständig an `*media.Router`.

4. **Umgebungsvariablen, Secret-Redaction, Settings, Vault, Audit & Wiring**:
   - `internal/env/env.go`: `GEMINI_API_KEY` (inkl. `GEMINI_API_KEY_FILE`) und `ZENITCAST_GEMINI_API_KEY` (Fallback), Whitespace-Validierung & Redaction in `Config.String()`.
   - `internal/mcpclient/redact.go`: Redaction zusätzlich um `x-goog-api-key`-Header, `?key=`/`&api_key=`-Query-Parameter sowie das Google-API-Key-Muster (`AIza...`) erweitert.
   - `defaults/config/media.json`, `defaults/schemas/config/media.schema.json`, `internal/settings/`: Erweitert um `gemini`, `routing` und `budgets` (abwärtskompatibel; Klartext-`apiKey` im JSON-Schema verboten; MCP-Server-ID `"gemini"` reserviert).
   - `internal/web/vault.go`: Scope `ScopeMediaAPIKey = "media.apikey"` (`PutMediaAPIKey`, `MediaAPIKey`, `DeleteMediaAPIKey`, `MediaProvidersWithAPIKey`).
   - `internal/audit/audit.go`: `media.provider.update`, `media.provider.test`, `media.routing.update`, `media.budget.update`, `media.budget.reset` (`TargetMediaProvider = "media_provider"`).
   - `cmd/zenitcast/wire.go` & `internal/web/server.go`: Gemeinsame Instanzen von `*media.Registry`, `*media.BudgetGuard` (`FileBudgetStore`), `*media.Router`, `BlockPrivateMedia`-Wiring und `GEMINI_API_KEY`-Fallback live synchronisiert über `/api/media/*`, `/api/mcp/*`, `/api/config/media` sowie `settings.Service.Subscribe` (Multi-Instance-Pub/Sub).
   - Zusätzliche API-Härtung: Abwärtskompatible Normalisierung (`normalizeMediaConfig`) für Bestands-`media`-Dokumente ohne `budgets`/`capabilities` (verhindert `null`-Schemafehler nach Upgrade), Schutz vor Secret-Exfiltration bei `POST /api/media/providers/gemini/test` (geänderter `baseUrl`-Origin ohne expliziten `apiKey`-Override wird mit HTTP 422 abgelehnt), Ablehnung von Userinfo/Query/Fragment und leeren Hostnamen (z. B. `https://:443/...`) in `gemini.baseUrl`, Ablehnung widersprüchlicher `apiKey`+`clearApiKey`-Kombinationen & reiner Whitespace-Keys (HTTP 422), 404-Prüfung für unbekannte Provider-IDs bei `PUT /api/media/budgets/{providerId}`, Bereinigung gelöschter MCP-Server-IDs aus `routing` **und** `budgets`, Orphan-Asset-Cleanup bei `EditDraft`-Fehler sowie HTTP-Mapping für `429 budget_exceeded`, `429 rate_limited` und `504 timeout` (inkl. Parent-Context-Deadline) bei `/api/drafts/{id}/media/regenerate`.

## REST-API-Vertrag (für Frontend-Ebene `web/`)

Alle Endpunkte liegen unter `/api/media/*` (zusätzlich zu den bestehenden `/api/mcp/*`-Endpunkten):

- **`GET /api/media/settings`** (`anyUser`) → `200 OK`:
  Liefert die konsolidierte, geheimnisfreie Ansicht für die Media-Settings:
  ```json
  {
    "gemini": {
      "id": "gemini",
      "name": "Google Gemini (Veo 3.1 & Imagen 4)",
      "enabled": true,
      "baseUrl": "https://generativelanguage.googleapis.com/v1beta",
      "imageModel": "imagen-4.0-generate-001",
      "videoModel": "veo-3.1-generate-preview",
      "fastVideoModel": "veo-3.1-fast-generate-preview",
      "useFastVideo": false,
      "videoDurationSeconds": 8,
      "videoResolution": "720p",
      "pollIntervalSeconds": 5,
      "timeoutSeconds": 600,
      "hasApiKey": true,
      "apiKeySource": "vault",
      "capabilities": ["image", "video"],
      "availableImageModels": ["imagen-4.0-generate-001", "imagen-4.0-fast-generate-001", "imagen-4.0-ultra-generate-001"],
      "availableVideoModels": ["veo-3.1-generate-preview", "veo-3.1-fast-generate-preview"]
    },
    "routing": {
      "image": ["gemini", "openart"],
      "video": ["gemini", "openart"],
      "audio": ["elevenlabs"],
      "fallbackOnError": true
    },
    "providers": [
      { "id": "gemini", "name": "Google Gemini (Veo 3.1 & Imagen 4)", "kind": "gemini", "preset": "gemini", "enabled": true, "capabilities": ["image", "video"], "hasApiKey": true, "apiKeySource": "vault" }
    ],
    "budgets": [
      {
        "providerId": "gemini",
        "month": "2026-12",
        "monthlyCostLimitUsd": 50,
        "monthlyAssetLimit": 100,
        "warnThresholdPct": 80,
        "hardStop": true,
        "usedCostUsd": 0,
        "usedAssets": 0,
        "assetsByKind": {},
        "costUtilizationPct": 0,
        "assetUtilizationPct": 0,
        "utilizationPct": 0,
        "status": "ok",
        "blocked": false
      }
    ]
  }
  ```
- **`PATCH /api/media/providers/gemini`** (`admin`) → `200 OK` (`GeminiProviderView`):
  Body (alle Felder optional): `{ enabled, baseUrl, imageModel, videoModel, fastVideoModel, useFastVideo, videoDurationSeconds, videoResolution, pollIntervalSeconds, timeoutSeconds, apiKey, clearApiKey }`.
- **`POST /api/media/providers/gemini/test`** (`admin`) → `200 OK` (`mcpclient.ProbeResult`):
  Optionaler Body `{ apiKey?, baseUrl?, imageModel?, videoModel?, fastVideoModel?, useFastVideo? }` zum Testen vor dem Speichern (leerer Body testet den gespeicherten Vault-/Env-Key; ein geänderter `baseUrl`-Origin erfordert einen expliziten `apiKey` im Request oder vorheriges Speichern via `PATCH`, damit der gespeicherte Schlüssel niemals an ungespeicherte Dritt-Origins gesendet wird).
- **`PUT /api/media/routing`** (`admin`) → `200 OK` (`RoutingConfig`):
  Body: `{ image: string[], video: string[], audio: string[], fallbackOnError: boolean }`.
- **`GET /api/media/budgets?month=YYYY-MM`** (`anyUser`) → `200 OK` (`ProviderBudgetStatus[]`).
- **`PUT /api/media/budgets/{providerId}`** (`admin`) → `200 OK` (`ProviderBudgetStatus`):
  Body: `{ monthlyCostLimitUsd, monthlyAssetLimit, warnThresholdPct, hardStop, costPerAssetUsd?: { image?, video?, audio? } }`.
- **`POST /api/media/budgets/{providerId}/reset`** (`admin`) → `200 OK` (`ProviderBudgetStatus`):
  Optionaler Body `{ month?: "YYYY-MM" }` (Standard aktueller UTC-Monat).
- **`POST /api/drafts/{id}/media/regenerate`** (`editor`):
  Antwortet mit HTTP `429` (`code: "budget_exceeded"` bzw. `code: "rate_limited"`) oder `504` (`code: "timeout"`), falls Budget-Guard, Rate-Limits oder Timeouts alle Kandidaten blockieren.

## Verifikation
- `make fmt-check` (`gofmt -l` auf allen Go-Dateien im Repository): **PASS** (0 Abweichungen)
- `make vet` (`go vet ./...`): **PASS**
- `make validate-json`: **PASS**
- `staticcheck ./...` (`honnef.co/go/tools/cmd/staticcheck@2026.2.2`): **PASS** (0 Befunde)
- `go test -race -count=1 ./...`: **PASS** (alle Pakete grün, race-frei; inkl. Mock-HTTP-Server-Tests für Imagen 4 & RAI-Filter, asynchrones Veo-3.1-LRO-Polling & sofortige Step-1-LRO-Fehlerklassifizierung, 2-Hop- & 3-Hop-Bounce-Back-Cross-Origin- & Schema-Downgrade-Redirect-Header-Strip, Content-Type-, Octet-Stream-HTML-Sniff- & Leere-Datei-Prüfung, strikte Probe-JSON-Validierung, Parent- & Provider-Timeout, 429/401-Klassifikation, SSRF-Block, Smart-Fallback-Chain inkl. `TimeoutEstimator`, `RoutingConfig.MarshalJSON` & `FallbackError`-Unwrap, Budget-Guard mit Warnung/Soft-Mode/Hard-Stop/Re-Entrant-Callback/FileBudgetStore-Persistenz & TOCTOU-Symlink-/Directory-Schutz/20-Goroutine-Concurrency, Legacy-Config-Normalisierung, Cross-Origin-Test-Exfiltrationsschutz, Empty-Hostname-URL-Abweisung, Settings-Schema & RBAC/AES-GCM-Vault-Handler-Tests)
- `go mod verify` & `go mod tidy -diff`: **PASS**
- `CGO_ENABLED=0 go build -trimpath -o /dev/null ./cmd/zenitcast`: **PASS**
