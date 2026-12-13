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
- Einheitliche `VerifyConnection()`- & `RefreshToken()`-Health-Checks für alle 9 Connectoren & REST-API (`/api/accounts/{id}/test`, `/api/accounts/{id}/refresh`, `/api/accounts/verify-all`).

## Ticket 4 – Publishing Autopilot, Crosspost & Proactive Token Refresh
- Proaktiver Token-Refresh (`internal/schedule/token_refresh.go`, `internal/publish/publish.go`, `internal/web/vault.go`).
- Multi-Plattform-Crosspost (`internal/pipeline/crosspost.go`) mit Formatprofilen (`vertical-9x16`, `feed-post`), Quality-Check, Auto-Approve & Auto-Schedule.
- Autopilot-Status & Retry-Failed (`internal/schedule/autopilot.go`, `internal/web/handlers_autopilot.go`, `/api/autopilot/*`).
- Metrics-Worker & Observability (`internal/worker/metrics.go`, `internal/web/metrics.go`).

## Ticket 5 – Google Flow Prompt-Studio & Media-Inbox
- Google Flow Prompt-Studio (`internal/content/flow.go`, `/api/flow/*`).
- Automatic Media-Inbox (`internal/media/inbox/`, Watch-Folder + HTTP Upload + ElevenLabs Voiceover, `/api/media/inbox/*`, Migration `00017_flow_and_media_inbox.sql`).

## Ticket 6 – Gemini Media Provider, Router & Budget
- Google Gemini Media Provider (`internal/media/gemini_provider.go`, Imagen 4 & Veo 3.1).
- Media Router & Budget Guard (`internal/media/router.go`, `internal/media/budget.go`).
- REST-API (`/api/media/providers/*`, `/api/media/routing`, `/api/media/budget`, `internal/web/handlers_media_providers.go`).

## Ticket 7 – YouTube Shorts, Subtitles & Analytics Feedback Loop
- YouTube Shorts Connector (`internal/publish/youtube/`): OAuth2, Resumable Upload, Shorts Validation, Metrics, `VerifyConnection`, `RefreshToken`.
- Subtitles & Burn-in (`internal/media/subtitles/`, `POST /api/drafts/{id}/subtitles`).
- Analytics Feedback Loop (`internal/analytics/feedback.go`, `internal/web/handlers_analytics.go`).

## Ticket 8 – Feed Sync Health, Campaign Templates & Suggestions
- Feed Sync Health & Fallback (`internal/source/`, `internal/store/sync_health.go`, Prometheus `descFeedSyncHealthy`).
- Campaign Templates & Auto-Suggestions (`internal/campaigns/`, `internal/store/campaign_suggestions.go`, Migration `00018_feed_sync_health_and_campaign_suggestions.sql`).
