# Handoff – Backend Integration

## Ticket 1 – MCP-Media
- `internal/mcpclient/` (JSON-RPC 2.0 Stdio & HTTP/SSE Client, `netguard`, Secret-Redaction)
- `internal/media/` (Provider-Abstraktion, Registry, OpenArt-/ElevenLabs-/Custom-Presets, `MCPProvider`, `LocalAssetStore`)
- `media`-Settings, Vault-Scope `mcp.apikey`, Audit-Aktionen & `/api/mcp/*`-Endpunkte

## Ticket 2 – Multi-Modal Content-Pipeline
- Gemeinsames Datenmodell (`internal/publish/content.go`, `internal/schedule/scheduler.go`, `internal/pipeline/validate.go`): `DraftMedia`, `MediaPrompts`, `MediaAttachment`/`MediaItem`, `MediaError`, `ParseDraftMedia`, `EncodeDraftMedia`, `ParseMedia`.
- Prompt-, Plattformprofil- & Schema-Erweiterung (`internal/pipeline/prompt.go`, `internal/domain/domain.go`, `defaults/`).
- Automatische Asset-Generierung mit Priorität, Fallback & Logging (`internal/pipeline/media.go`, `internal/pipeline/pipeline.go`, `cmd/zenitcast/wire.go`).
- REST-API & CSP (`internal/web/handlers_media.go`, `/api/media/assets/{id}`, `/api/drafts/{id}/media/*`).

## Ticket 3 – TikTok-Connector, Meta-Ausbau & Plattform-Health-Checks
- Neuer TikTok-Connector (`internal/publish/tiktok/`): OAuth2 v2 PKCE, Content Posting API (Video URL/File Upload, Foto-Beiträge, Status-Polling), `FetchMetrics`, `VerifyConnection`, `RefreshToken`.
- Meta-Ausbau (`internal/publish/meta/`): Instagram Reels, Carousel (2–10 Medien), Long-Lived-Token-Refresh.
- Einheitliche `VerifyConnection()`- & `RefreshToken()`-Health-Checks für alle 8 Connectoren & REST-API (`/api/accounts/{id}/test`, `/api/accounts/{id}/refresh`, `/api/accounts/verify-all`).
