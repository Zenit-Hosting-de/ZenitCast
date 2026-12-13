# Handoff – Backend (Google Gemini Veo 3.1 & Imagen 4 Media-Provider, Smart-Fallback & Budget-Guard)

## Zusammenfassung
Auf Basis der MCP- & Multi-Modal-Media-Schicht (`feat/agent-pipe-5f901d0c-backend` / `413fe4c`) wurden im Go-Backend der offizielle **Google Gemini API Media-Provider** (**Imagen 4** für Bilder & **Veo 3.1 / Veo 3.1 Fast** für asynchrone Videos), eine konfigurierbare **Smart-Fallback-Chain** (`media.Router`) sowie ein persistenter, konkurrenzsicherer **Budget-Guard** (`media.BudgetGuard`) inkl. verschlüsselter Vault-/Env-Schlüsselverwaltung und REST-API umgesetzt.

## Neue & geänderte Komponenten
1. **Google Gemini Provider (`internal/media/gemini_provider.go`, `internal/media/media.go`)**:
   - `GeminiProvider` (ID `"gemini"`, Capabilities `image`, `video`, implementiert `media.Provider` & `media.CostEstimator`):
     - **Authentifizierung**: Sendet API-Key ausschließlich im Header `x-goog-api-key` (niemals als URL-Query-Parameter), aufgelöst in der Reihenfolge **AES-GCM Vault (`ScopeMediaAPIKey = "media.apikey"`) -> `GEMINI_API_KEY` / `GEMINI_API_KEY_FILE` -> `ZENITCAST_GEMINI_API_KEY`**. Klartext-Keys erscheinen niemals in Settings, Logs, Fehlern, Audit-Logs oder HTTP-Antworten.
     - **Imagen 4 (`CapabilityImage`)**: Synchroner Aufruf von `POST {baseUrl}/models/{imageModel}:predict` (Standard `imagen-4.0-generate-001`; wählbar `imagen-4.0-fast-generate-001`, `imagen-4.0-ultra-generate-001`), Aspect-Ratio-Normalisierung (inkl. `4:5 -> 3:4`), Base64-Dekodierung & atomare Speicherung im `AssetStore`.
     - **Veo 3.1 / Veo 3.1 Fast (`CapabilityVideo`)**: Asynchroner Aufruf von `POST {baseUrl}/models/{videoModel}:predictLongRunning` (`veo-3.1-generate-preview` bzw. `veo-3.1-fast-generate-preview`), LRO-Operation-Polling (`GET {baseUrl}/{operationName}`) mit strikter Operation-Name-Validierung, konfigurierbarem Polling-Intervall & Timeout, Retry bei transienten 5xx-Polls, Unterstützung für Inline-Base64 & Files-API-URI-Download.
     - **Download- & SSRF-Schutz**: `netguard`-geschützte HTTP-Clients, API-Requests ohne Redirects, Video-Download-Client entfernt `x-goog-api-key` & `Authorization` zwingend bei Cross-Host-Redirects (z. B. signierte Google-Storage-URLs) und begrenzt Downloadgröße (`MaxAssetBytes`).
     - **Verbindungstest (`TestConnection`)**: Prüft `GET {baseUrl}/models?pageSize=100` und liefert `mcpclient.ProbeResult` mit Latenz, Modell-Tools und vollständig redigierten Fehlern.
     - **Strukturierte Fehlerklassifikation**: `ErrRateLimited` (HTTP 429 / `RESOURCE_EXHAUSTED`), `ErrProviderAuth` (401/403), `ErrTimeout`, `ErrProviderUnavailable` (5xx), `ErrBudgetExceeded`, `ProviderError`.

2. **Budget-Guard (`internal/media/budget.go`)**:
   - `ProviderBudgetConfig` pro Provider: `monthlyCostLimitUsd`, `monthlyAssetLimit`, `warnThresholdPct` (1..99, Default 80 %), `hardStop` (Default `true`), optionale `costPerAssetUsd`-Overrides pro Capability (`image`, `video`, `audio`).
   - Race-sichere `Reserve` -> `Commit` / `Release`-Buchung (verhindert parallele Budget-Überschreitungen; fehlgeschlagene Aufrufe geben ihre Reservierung sofort frei).
   - `FileBudgetStore` (atomare JSON-Persistenz `<mediaDir>/budget-usage.json`, `0640`) + `MemoryBudgetStore` für Tests.
   - Liefert detaillierten `ProviderBudgetStatus` (`status`: `unlimited` | `ok` | `warning` | `exceeded`, `usedCostUsd`, `usedAssets`, `assetsByKind`, `costUtilizationPct`, `assetUtilizationPct`, `utilizationPct`, `warning`, `blocked`), Warn-Logging & Monats-Reset (`ResetMonth`).

3. **Smart-Fallback-Chain (`internal/media/router.go`, `internal/pipeline/media.go`)**:
   - `RoutingConfig` pro Modalität (`image`, `video`, `audio`) mit expliziter Provider-Prioritätsliste (z. B. `["gemini", "openart", "custom-mcp"]`) und `fallbackOnError` (Default `true`).
   - Automatischer Fallback bei Rate-Limits (`429`), Timeouts, Upstream-Fehlern und Budget-Hard-Stops (`ErrBudgetExceeded` überspringt den erschöpften Provider ohne API-Call und nutzt den nächsten Provider in der Kette).
   - `pipeline.MediaOrchestrator` delegiert Priorität, Timeouts (`DefaultAssetTimeout = 90s`, `DefaultVideoTimeout = 10m`), Budget-Guard & Fallback vollständig an `*media.Router`.

4. **Umgebungsvariablen, Secret-Redaction, Settings, Vault, Audit & Wiring**:
   - `internal/env/env.go`: `GEMINI_API_KEY` (inkl. `GEMINI_API_KEY_FILE`) und `ZENITCAST_GEMINI_API_KEY` (Fallback), Whitespace-Validierung & Redaction in `Config.String()`.
   - `internal/mcpclient/redact.go`: Redaction zusätzlich um `x-goog-api-key`-Header sowie `?key=`/`&api_key=`-Query-Parameter erweitert.
   - `defaults/config/media.json`, `defaults/schemas/config/media.schema.json`, `internal/settings/`: Erweitert um `gemini`, `routing` und `budgets` (abwärtskompatibel; Klartext-`apiKey` im JSON-Schema verboten; MCP-Server-ID `"gemini"` reserviert).
   - `internal/web/vault.go`: Scope `ScopeMediaAPIKey = "media.apikey"` (`PutMediaAPIKey`, `MediaAPIKey`, `DeleteMediaAPIKey`, `MediaProvidersWithAPIKey`).
   - `internal/audit/audit.go`: `media.provider.update`, `media.provider.test`, `media.routing.update`, `media.budget.update`, `media.budget.reset` (`TargetMediaProvider = "media_provider"`).
   - `cmd/zenitcast/wire.go` & `internal/web/server.go`: Gemeinsame Instanzen von `*media.Registry`, `*media.BudgetGuard` (`FileBudgetStore`), `*media.Router` und `GEMINI_API_KEY`-Fallback live synchronisiert über `/api/media/*`, `/api/mcp/*` und `/api/config/media`.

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
  Optionaler Body `{ apiKey?, baseUrl?, imageModel?, videoModel?, fastVideoModel?, useFastVideo? }` zum Testen vor dem Speichern (leerer Body testet den gespeicherten Vault-/Env-Key).
- **`PUT /api/media/routing`** (`admin`) → `200 OK` (`RoutingConfig`):
  Body: `{ image: string[], video: string[], audio: string[], fallbackOnError: boolean }`.
- **`GET /api/media/budgets?month=YYYY-MM`** (`anyUser`) → `200 OK` (`ProviderBudgetStatus[]`).
- **`PUT /api/media/budgets/{providerId}`** (`admin`) → `200 OK` (`ProviderBudgetStatus`):
  Body: `{ monthlyCostLimitUsd, monthlyAssetLimit, warnThresholdPct, hardStop, costPerAssetUsd?: { image?, video?, audio? } }`.
- **`POST /api/media/budgets/{providerId}/reset`** (`admin`) → `200 OK` (`ProviderBudgetStatus`):
  Optionaler Body `{ month?: "YYYY-MM" }` (Standard aktueller UTC-Monat).
- **`POST /api/drafts/{id}/media/regenerate`** (`editor`):
  Antwortet zusätzlich mit HTTP `429` (`code: "budget_exceeded"`), falls der Budget-Guard alle Kandidaten blockiert.

## Verifikation
- `gofmt -l` auf allen geänderten/neuen Go-Dateien: **PASS** (0 Abweichungen)
- `go vet ./...`: **PASS**
- `go test -race -count=1 ./...`: **PASS** (alle 31 Pakete grün, race-frei; inkl. Mock-HTTP-Server-Tests für Imagen 4, asynchrones Veo-3.1-LRO-Polling, Cross-Host-Redirect-Header-Strip, Timeout, 429/401-Klassifikation, SSRF-Block, Smart-Fallback-Chain, Budget-Guard mit Warnung/Hard-Stop/FileBudgetStore-Persistenz/20-Goroutine-Concurrency, Settings-Schema & RBAC/AES-GCM-Vault-Handler-Tests)
- `go test -count=20 ./internal/settings/...`: **PASS**
- `go mod verify`: **PASS**
- `CGO_ENABLED=0 go build -trimpath -o /dev/null ./cmd/zenitcast`: **PASS**
