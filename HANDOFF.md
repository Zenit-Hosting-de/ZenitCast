# Handoff – Backend (Ticket 1 & Ticket 2: MCP-Media & Multi-Modal Content-Pipeline)

## Umgesetzte Änderungen (Ticket 2 – Multi-Modal Content-Pipeline)
1. **Gemeinsames Datenmodell (`internal/publish/content.go`, `internal/schedule/scheduler.go`, `internal/pipeline/validate.go`)**:
   - Strukturierte JSON-Typen für `PlatformDraft.Media` und `publish.PostContent`: `MediaPrompts` (`imagePrompt`, `videoPrompt`, `voiceoverScript`, `aspectRatio`), `MediaAttachment` (`id`, `kind`, `mimeType`, `sizeBytes`, `url`, `altText`, `aspectRatio`, `prompt`, `providerId`, `toolName`, `status`, `error`, `createdAt`), `MediaError` (`kind`, `providerId`, `message`, `at`) und `DraftMedia` (`aspectRatio`, `prompts`, `assets`, `errors`).
   - `PostContent.Media []MediaAttachment` sowie Hilfsfunktionen `ParseDraftMedia` (inkl. leer/null & Legacy-Array), `EncodeDraftMedia`, `DraftMedia.ReadyAssets()`, `PostContent.HasMedia()` und `PostContent.MediaByKind(kind)`.
   - Bereite Medien-Anhänge (`DraftMedia.ReadyAssets()`) werden im Scheduler (`internal/schedule/scheduler.go`) und im Pipeline-Validator (`internal/pipeline/validate.go`) an `publish.PostContent` weitergereicht.

2. **Prompt-, Plattformprofil- & Schema-Erweiterung (`internal/pipeline/prompt.go`, `internal/domain/domain.go`, `defaults/`)**:
   - Plattform-Medienprofile (`PlatformMediaSpec`): `tiktok` -> `9:16`, `reels`/`instagram_reels` -> `9:16` (unterstützt `9:16`, `4:5`, `1:1`), `instagram`/`meta` -> `4:5` (unterstützt `9:16`, `4:5`, `1:1`), `youtube_shorts` -> `9:16`, `linkedin` -> `16:9`, `youtube` -> `16:9`, sonstige Plattformen -> `16:9`.
   - Plattformnamen ergänzt um `tiktok` („TikTok“), `instagram` („Instagram“) und `youtube` („YouTube“).
   - `PromptBuilder.Build` setzt Template-Variablen `aspectRatio` und `mediaGuidance` und ergänzt `platformBlock` um den Medienformat-Hinweis.
   - `defaults/schemas/llm/draft.schema.json` abwärtskompatibel (`required: ["text"]`) um optionales `media`-Objekt erweitert; `defaults/prompts/drafts.txt` und `defaults/prompts/rewrite.txt` entsprechend ergänzt.

3. **Automatische Asset-Generierung mit Priorität, Fallback & Logging (`internal/pipeline/media.go`, `internal/pipeline/pipeline.go`, `internal/media/mcp_provider.go`, `cmd/zenitcast/wire.go`)**:
   - `MediaGenerator` / `MediaOrchestrator` auf Basis von `*media.Registry` und `media.AssetStore`:
     - Prioritätsreihenfolge (`OrderedProviders`): `image`/`video` zuerst OpenArt (Preset/ID/Name `openart`), `audio` zuerst ElevenLabs (Preset/ID/Name `elevenlabs`), danach automatisch alle weiteren aktivierten Provider mit passender Capability als Fallback.
     - Übergibt `aspect_ratio`, `aspectRatio` und `platform` in `media.GenerateRequest.Params`.
     - Per-Asset-Timeout (`DefaultAssetTimeout = 90s`), strukturiertes `slog.Warn`-Logging mit Secret-Redaction (`mcpclient.RedactSecrets`), nicht-fatale Fehler in `DraftMedia.Errors` ohne Abbruch der Text-Draft-Erstellung.
   - `HandleDrafts` (inkl. Idempotenz-Precheck vor externen Provider-Aufrufen) und `HandleRewrite` (bei geänderten Medien-Prompts) erzeugen und speichern `DraftMedia` automatisch.
   - Gemeinsame `*media.Registry` + `*media.LocalAssetStore` in `cmd/zenitcast/wire.go` für `pipeline.Service` und `web.Server` verdrahtet; Konfigurationsänderungen über `/api/mcp/servers` oder `/api/config/media` synchronisieren sofort.

4. **REST-API & CSP (`internal/web/handlers_media.go`, `internal/web/routes.go`, `internal/web/server.go`, `internal/web/middleware.go`, `internal/web/handlers_config.go`)**:
   - `GET /api/media/assets/{id}` (`anyUser`): Auslieferung aus `LocalAssetStore` mit `Content-Type`, `X-Content-Type-Options: nosniff` und Range-Support (`http.ServeContent`), 404 bei unbekannter/ungültiger ID.
   - `POST /api/drafts/{id}/media/regenerate` (`editor`): Einzel-Asset-Generierung (expliziter `providerId` oder automatischer Fallback), Aktualisierung von `draft.Media` über `review.Edit` (inkl. Versionsprüfung & Approval-Withdrawal), Statuscodes 200 / 409 / 422 / 502 / 503.
   - `POST /api/drafts/{id}/media/upload` (`editor`): Multipart-Upload (`file`, optional `kind`, `altText`, `aspectRatio`, `replaceAssetId`, `version`) mit MIME-/Größenvalidierung via `LocalAssetStore` (`providerId: "upload"`), Cleanup bei Fehlern und Persistierung über `review.Edit`.
   - `DELETE /api/drafts/{id}/media/{assetId}` (`editor`, optional `?version=N`): Entfernt Asset aus `draft.Media` über `review.Edit`.
   - `spaCSP` (`internal/web/middleware.go`) um `media-src 'self' data: blob:` erweitert.
   - Deterministische `toolMapping`-Schema-Validierung in `defaults/schemas/config/media.schema.json` gehärtet (behebt sporadisches `jsonschema/v6` `propertyNames`-Slice-Aliasing).

## Basis aus Ticket 1 (gemerged von `feat/agent-pipe-b736e3c9-backend`)
- `internal/mcpclient/` (JSON-RPC 2.0 Stdio & HTTP/SSE Client, `netguard`, Secret-Redaction)
- `internal/media/` (Provider-Abstraktion, Registry, OpenArt-/ElevenLabs-/Custom-Presets, `MCPProvider`, `LocalAssetStore`)
- `media`-Settings, Vault-Scope `mcp.apikey`, Audit-Aktionen & `/api/mcp/*`-Endpunkte

## Verifikation
- `go vet ./...`: **PASS**
- `go test -count=1 -race ./...`: **PASS** (alle Pakete grün, race-frei; neue Unit-Tests für `publish.DraftMedia`/`PostContent`, `PromptBuilder`/`PlatformMediaSpec`/`draft.schema.json`, `pipeline.MediaOrchestrator` mit Priorität/Fallback/Timeout/Secret-Redaction/Validate-Propagation/Rewrite sowie `web` Media-Handler mit RBAC/Range/Upload/Delete/Versionskonflikt/Approval-Withdrawal/CSP vollständig ausgeführt)
- `go test -count=20 ./internal/settings/...`: **PASS**
- `go build -o /dev/null ./cmd/zenitcast`: **PASS**
