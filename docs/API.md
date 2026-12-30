# REST API contract

Base path `/api`. JSON in and out, field names camelCase as in `internal/domain`. Times are RFC 3339 UTC.
Errors: `{"error": {"code": "not_found", "message": "…"}}` with a matching HTTP status.
Auth: session cookie `__Host-zc_session` when `ZENITCAST_PUBLIC_URL` is `https://` (HttpOnly, Secure, SameSite=Lax,
`Path=/`), `zc_session` over plain `http://` (HttpOnly, SameSite=Lax); every non-GET request sends header
`X-CSRF-Token` with the value from `GET /api/auth/me`. A successful login ends the session of the cookie the
request still carries before the new cookie is set. Sessions slide with use (7 days idle) but end at the latest 30
days after login (absolute lifetime); an older session is rejected with `401` and deleted. Roles: A = admin, E = editor, R = reviewer; "any" = any logged-in user.

## Setup and auth

| Method | Path | Role | Body / Result |
|---|---|---|---|
| GET | `/api/setup/status` | public | `{"setupRequired": bool}` |
| POST | `/api/setup` | public, only while setup required | `{"setupKey","username","displayName","password"}` → `204`, logs in |
| POST | `/api/auth/login` | public | `{"username","password"}` → `{"user": User, "csrfToken"}` |
| POST | `/api/auth/logout` | any | `204` |
| GET | `/api/auth/me` | any | `{"user": User, "csrfToken"}` |
| POST | `/api/auth/password` | any | `{"currentPassword","newPassword"}` → `204`; changes the caller's own password and ends all other sessions of the user (the current one stays). A wrong current password gives `422` `invalid_password` with a detail on `currentPassword`; a new password that is too short or too long gives `422` `invalid` with a detail on `newPassword`; shares the per-user-name rate limit with the login (`429`) |
| GET/POST | `/api/users` | A | list / create `{"username","displayName","password","role"}` |
| PATCH/DELETE | `/api/users/{id}` | A | `{"displayName"?,"role"?,"active"?,"password"?}` |

## Configuration

| Method | Path | Role | Body / Result |
|---|---|---|---|
| GET | `/api/config` | A | `ConfigDocument[]` |
| GET | `/api/config/{key}` | A | `ConfigDocument` |
| PUT | `/api/config/{key}` | A | `{"data": {...}, "version": n, "comment"?}` → `ConfigDocument`; `409` on version mismatch, `422` with `{"error": {"code":"invalid","details":[{"path","message"}]}}` |
| GET | `/api/config/{key}/history` | A | `[{"version","changedBy","changedAt","comment"}]` |
| POST | `/api/config/{key}/restore/{version}` | A | `ConfigDocument` |
| GET | `/api/config/{key}/schema` | A | JSON Schema |
| GET | `/api/config/export` | A | `{"documents": {key: data}}` |
| POST | `/api/config/import` | A | same shape → `{changed: [key]}` (documents that got a new version); empty or missing `documents` → 422 `invalid` (path `documents`) before anything is validated or written; all documents are validated before any is saved |
| GET | `/api/audit?limit&before&beforeId` | A | `AuditEntry[]` |

Example `PUT /api/config/llm` routing part: a task route needs a `strategy` but may omit `adapters` and then inherits
the adapter list of `routing.default`; it also falls back to the adapters of `routing.default` when none of its own adapters is
configured and enabled.

```json
"routing": {
  "default": { "strategy": "primary-fallback", "adapters": ["claude", "antigravity"] },
  "tasks": {
    "ideas":          { "strategy": "primary-fallback", "adapters": ["antigravity", "claude"] },
    "drafts":         { "strategy": "primary-fallback" },
    "draft-variants": { "strategy": "fan-out" }
  }
}
```

## LLM

| Method | Path | Role | Body / Result |
|---|---|---|---|
| GET | `/api/llm/adapters` | any | `[{"id","displayName","preset","enabled","state": AdapterState, "vendor": {"name","termsUrl"}}]` |
| POST | `/api/llm/adapters/{id}/install` | A | `{"acceptTerms": true}` → `{"sessionId"}` (output via WebSocket) |
| POST | `/api/llm/adapters/{id}/uninstall` | A | `{"sessionId"}` |
| POST | `/api/llm/adapters/{id}/login` | A | `{"sessionId"}` (interactive via WebSocket) |
| POST | `/api/llm/adapters/{id}/credentials` | A | multipart `archive` (tar.gz/zip of the CLI config dir) → `204` |
| PUT | `/api/llm/adapters/{id}/token` | A | `{"token"}` → `204` (stored encrypted) |
| DELETE | `/api/llm/adapters/{id}/token` | A | `204` (deletes the stored token, logs to audit, triggers immediate probe so the worker drops it) |
| POST | `/api/llm/adapters/{id}/unpause` | A | `204` |
| POST | `/api/llm/adapters/{id}/probe` | A | `AdapterState` |
| GET | `/api/llm/stats?days=7` | any | `[{"adapter","calls","success","errors","limit","timeouts","avgDurationMs"}]` |
| GET | `/api/llm/calls?adapter&status&limit&before&beforeId` | A | `LLMCall[]` |
| GET | `/api/llm/jobs?status&task&limit&before&beforeId` | any | `LLMJob[]` |
| POST | `/api/llm/jobs/{id}/retry` | E | `LLMJob`; 409 `conflict` unless FAILED, 409 `no_adapters` when the task routes to no adapter (the job stays FAILED) |
| WS | `/api/ws/sessions/{sessionId}` | A | server → `{"type":"output","text"}`, `{"type":"exit","code"}`; client → `{"type":"input","text"}` |

Session socket notes: the server re-checks the login session and admin role behind a socket every 5 seconds and
closes it when they are gone (logout, expiry, deactivation, demotion, password change). 5 seconds is short enough
for a revoked admin and costs one session lookup per open socket; it is not configurable. Input the worker cannot
queue (the CLI does not read its terminal, 64 lines buffered) is not dropped silently: the stream gets an output event
starting with `Eingabe verworfen`. The stream keeps about 5000 events; longer sessions drop the oldest, and the worker
then adds an output event with a notice (`ältere Ausgabe wird nicht mehr angezeigt`) every 4999 events.

## Sources and ideas

| Method | Path | Role | Body / Result |
|---|---|---|---|
| GET/POST | `/api/sources` | any / A | `Source[]` / create Source (without id) |
| GET | `/api/sources/types` | any | `[{"type", "schema"}]`: every source type with the JSON schema of its `config` (draft 2020-12), for rendering the form |
| GET/PATCH/DELETE | `/api/sources/{id}` | any / A / A | |
| POST | `/api/sources/{id}/poll` | E | `{"newItems": n}` |
| POST | `/api/sources/poll-all` | E | `{}` → `200 {"polled": n, "failed": n, "newItems": n, "results": [{"sourceId","name","newItems","error"?}]}` (polls all enabled sources with redacted per-source errors; writes audit log) |
| GET | `/api/sources/{id}/items?limit` | any | `SourceItem[]` |
| POST | `/api/sources/{id}/items/{itemId}/ideas` | E | enqueues an ideas job for a stored item (recovery when the automatic job failed, never ran, or the source has `autoGenerateIdeas` off) → `202 {"jobId"}`; `404` when the item belongs to another source. Items are never re-enqueued automatically |
| GET | `/api/sources/{id}/context` | any | stored background knowledge of a context feed: `{"entries": [{"id","title","text","url"?,"validUntil"?,"active"}], "updatedAt": time\|null}` |
| GET | `/api/ideas?status&campaignId&sourceItemId&limit&before&beforeId` | any | `Idea[]`, newest first (ties by id); `limit` defaults to 100, larger values are capped at 500. Keyset paging: `before` (RFC 3339) and `beforeId` set to `createdAt` and `id` of the last idea of a page continue after it, so lists of any length can be read |
| POST | `/api/ideas` | E | manual idea `{"title","angle","notes","campaignId"?,"targetUrl"?,"platforms":[...]}` → `Idea` (status ACCEPTED) |
| POST | `/api/ideas/{id}/accept` | E | `{"platforms":[...], "variants": bool}` → `{"postId", "jobIds": [...], "skippedPlatforms"?: [...]}`; a requested platform that is disabled in the `platforms` document fails with `422`; disabled target platforms of the source are skipped and listed in `skippedPlatforms`. Drafts of a disabled platform carry the warning `platform-disabled` |
| POST | `/api/ideas/{id}/discard` | E | `Idea` |
| POST | `/api/ideas/bulk-discard` | E | `{"ids": string[]}` (1..50 UUIDs, unknown fields rejected; duplicate UUIDs are deduplicated, 50-item cap applied to raw array) → `200 {"discarded": string[], "failed": [{"id","code","message"}]}` (partial failures collected cleanly; writes audit log) |

Source responses (list, detail, create, update) never contain `cursor` or an access key. They add
`"accessKeySet": bool` and, for sources of type `context`, `"contextCount": n` (background knowledge entries that are
not expired) and `"contextUpdatedAt": time` (last successful poll that stored or confirmed the snapshot, also via `304 Not Modified`;
absent before the first successful poll; after a failed poll the old snapshot stays in use and `lastError` is set).
`POST`/`PATCH` accept the write-only field `"accessKey"` (type `context` only): a non-empty string sets or replaces
the key, `null` removes it, an absent field or a blank string (`""`, only spaces) keeps it, so removing is always
explicit. A key requires an `https://` URL; otherwise the request
fails with `422` and a detail on `accessKey`. A `PATCH` that moves the URL of a source with a stored key to another
origin (scheme or host) must also send `accessKey` (the key again, or `null`); otherwise it fails with `422` and
a detail on `accessKey`, so the key never goes to another server unnoticed. The read-only fields `accessKeySet`, `contextCount` and
`contextUpdatedAt` are ignored in requests. Format of context feeds: [CONTEXT_FEED.md](CONTEXT_FEED.md).

## Posts, drafts and review

| Method | Path | Role | Body / Result |
|---|---|---|---|
| GET | `/api/drafts?status&platform&limit` | any | `[PlatformDraft & {"post": Post, "idea": Idea}]`; `limit` default 100, max 500 |
| GET | `/api/drafts?view=summary&status&platform&limit` | any | `{"items": [{"id","postId","platform","variantNo","adapter","status","version","selected","excerpt","warningCount","overLimit","updatedAt","ideaId","ideaTitle"}], "hasMore": bool}`; short rows for the review list (`excerpt` = first 100 characters + "…"), newest first; `overLimit` is true when the validation reports `too-long` (as on `GET /api/drafts/{id}`); `hasMore` is true when more drafts match than `limit` |
| GET | `/api/drafts/{id}` | any | `{"draft": PlatformDraft, "post", "idea", "variants": PlatformDraft[], "events": ReviewEvent[], "validation": [{"code","message"}], "publishedUrl"?: string}`; validation (also the stored `warnings`) uses the limits of the draft's `accountId` when set (e.g. Mastodon instance character limit). `publishedUrl` (omitted when empty) is taken from the first `PUBLISHED` publication for the draft with a non-empty `ExternalURL` (up to 10 checked) |
| PATCH | `/api/drafts/{id}` | E | `{"text"?,"hashtags"?,"linkUrl"?,"accountId"?,"media"?,"options"?,"version"?,"comment"?}` → `PlatformDraft` (version+1, status back to IN_REVIEW if it was APPROVED/SCHEDULED). `options` stores optional per-platform publishing & community overrides as JSON (see Discord post options below) |
| POST | `/api/drafts/{id}/submit` | E | DRAFT → IN_REVIEW; triggers a non-blocking live Discord Review-Card notification (`NotifyDraftReady`) in the background when a Discord bot and `reviewChannelId` are configured (pipeline-generated drafts trigger the same hook via `pipeline.Options.OnDraftSubmitted`) |
| POST | `/api/drafts/{id}/approve` | R | `{"comment"?, "version"?}`; with `version`, 409 `version_conflict` unless the draft is still at that version; 409 `not_selected` unless the draft is the selected variant of its post and platform (or the only one) |
| POST | `/api/drafts/bulk-approve` | R | `{"ids": string[], "versions"?: { "<draftId>": int }}` (1..50 UUIDs, unknown fields rejected; duplicate UUIDs are deduplicated, 50-item cap applied to raw array; optional `versions` map enforces optimistic concurrency per draft) → `200 {"approved": string[], "failed": [{"id","code","message"}]}` (partial failures collected cleanly; writes audit log) |
| POST | `/api/drafts/{id}/reject` | R | `{"comment", "version"?}`; `version` as for approve |
| POST | `/api/drafts/{id}/select` | E | mark variant as selected; 409 `invalid_transition` while the selected sibling is SCHEDULED, FAILED, PUBLISHING or PUBLISHED |
| POST | `/api/drafts/{id}/regenerate` | E | `{"hint"?, "resetApproval"?, "version"?}` → `{"jobId"}`; for APPROVED/SCHEDULED/FAILED drafts `"resetApproval": true` is required (else 409 `reset_required`): the approval and plan are withdrawn (like unschedule, `version` checked) before the job is enqueued; 409 `invalid_transition` for PUBLISHING/PUBLISHED |
| POST | `/api/drafts/{id}/schedule` | R | `{"plannedAt"?, "useNextSlot"?: bool, "immediate"?: bool, "rrule"?, "until"?, "maxCount"?}` → `ScheduleEntry[]`; `immediate: true` schedules a single entry for now, records `"immediate": true` in details, and wakes the scheduler immediately instead of waiting for the next tick (cannot be combined with `rrule` → `422 invalid`, detail on `rrule`). `409 not_selected` for a variant that is not selected; `409 platform_disabled` when the platform is turned off (a due entry of a platform turned off later fails with code `platform-disabled` instead of being published) |
| POST | `/api/drafts/{id}/unschedule` | R | `{"comment"?, "version"?}`; back to DRAFT, cancels entries; `version` as for approve |

## Media and MCP

Full configuration, provider, MCP transport, security, and platform-support reference: [MEDIA_AND_MCP.md](MEDIA_AND_MCP.md).
Complete backend credentials, callback URLs, scopes, and optimal defaults reference (German): [BACKEND_DATA_GUIDE.md](BACKEND_DATA_GUIDE.md).
When the media service is not configured (`Media == nil`), media generation/upload/asset endpoints return `503` (studio endpoints return `503` when their respective service such as `BrandStyle` or `Settings` is unavailable).

| Method | Path | Role | Body / Result |
|---|---|---|---|
| GET | `/api/media/capabilities` | any | `200 {"providers": MediaProviderInfo[], "mcpServers": MCPServerStatus[], "ffmpegAvailable": bool}` (each `MediaProviderInfo` includes `authType`: `"api-key" \| "oauth" \| "cli" \| "none"`) |
| GET | `/api/media/logs?draftId&status&kind&limit` | any | `200 {"items": MediaActivityEntry[]}` (begrenzte In-Memory-Einträge der Mediengenerierung inkl. `progressPct`); optionale Filter: `draftId`, `status`, `kind`, `limit` (`1..100`) |
| GET | `/api/media/logs/stream` | any | Server-Sent Events (SSE) Live-Stream von `MediaActivityEntry`-Ereignissen (`15 s`-Keepalive, max. `64` gleichzeitige Abonnenten, automatischer Polling-Fallback in der UI) |
| GET | `/api/media/setup-guide` | any | `200 SetupGuideResponse` (`readinessPercent`, `completedSteps`, `totalSteps`, `autonomousReady`, `steps`: `SetupGuideStep[]`, `requirements`: `BackendDataRequirement[]` incl. `id`, `category`, `name`, `required`, `configured`, `source`, `keyName`, `whereToGet`, `howBackendUsesIt`, `optimalDefault`?, `callbackUrl`?, `scopes`?); live readiness with zero secrets |
| GET | `/api/media/style` | any | `200 BrandStyleState` (`profile`?: `BrandStyleProfile`, `brandVisualStyle`: string, `accounts`: `StyleImportAccount[]`, `visionReady`?: bool, `visionProvider`?: string) |
| POST | `/api/media/style/import` | E | Preview-only brand style analysis (Stil-Import 2.0, does **not** persist): `{"accountId"?: uuid, "limit"?: 1..25 (default 12), "manualCaptions"?: string[] (max 25, 4000 runes each), "styleNotes"?: string (max 2000 runes), "useVision"?: bool (default true)}` → `200 {"profile": BrandStyleProfile}`; requires `accountId`, `manualCaptions`, or `styleNotes`. Fetches Instagram carousel children and reel metadata (`aspectRatio`, `isReel`, `slideCount`) and runs Vision-AI analysis (Gemini `gemini-3-flash-preview` via API key / Google OAuth Vertex AI, or OpenAI `gpt-5-mini`) when `useVision` is true with automatic fallback to local pure-Go layout analysis. Audits `media.style.import` (`hasAccountId`, `sourcePlatform`, `limit`, `sampleCount`, `analyzedImages`, `visionAnalyzedImages`, `visionProvider`, `captionCount`, `hasStyleNotes`). Rate-limited `10/min` burst `3` (`429 rate_limited` + `Retry-After`); `422 invalid` / `style_import_failed`; `503` if `BrandStyle` is unavailable |
| PUT | `/api/media/style` | A | Persists the profile in the versioned `media` config document: `{"profile": BrandStyleProfile, "applyToDefaults"?: bool (default true), "applyToAutopilot"?: bool (default false)}` → `200 {"profile": BrandStyleProfile, "configVersion": int}`. When `applyToDefaults` is true, copies `visualStyle` to `defaults.brandVisualStyle` and valid `preferredAspectRatio` (`1:1`, `4:5`, `4:3`, `3:4`, `16:9`, `9:16`) to `defaults.aspectRatios.meta`/`.instagram`; when `applyToAutopilot` is true, enables `autopilot.useImportedStyle` and applies valid `preferredMediaKind` (`auto`, `image`, `video`). Audits `media.style.update` (`sourcePlatform`, `applyToDefaults`, `applyToAutopilot`, `configVersion`, `colorCount`, `hashtagCount`). `409` on version conflict, `422 invalid`, `503` if `Settings` is unavailable |
| POST | `/api/media/{id}/voiceover` | E | Re-dubs an existing ready video asset with a German neural TTS voiceover (e.g. local Piper, ElevenLabs, or OpenAI) mastered to `-14 LUFS` while preserving the full video duration: `{"script"?: string, "voiceId"?: string, "provider"?: string}` (empty `script` auto-generates a German narration script from the draft) → `201 MediaAsset` (new ready muxed video asset); `403` for `REVIEWER`, `404 not_found`, `422 ffmpeg_unavailable` / `invalid`, `503` if media service is unavailable |
| GET | `/api/media/tts/piper/status` | any | `200 PiperStatus` (`installed`: bool, `binaryPath`?, `arch`?, `defaultVoiceId`: string, `voices`: `PiperVoiceStatus[]` (`id`, `name`, `language`, `gender`, `quality`, `description`, `installed`, `sizeBytes`), `installing`: bool, `error`?); inspects local Piper binary & German voice models under `<dataDir>/tools/piper/` without requiring an API key |
| POST | `/api/media/tts/piper/install` | A | Installs the local Piper neural TTS runtime (matching container architecture) and the requested German voice model with SHA-256 verification and singleflight locking: `{"voiceId"?: string}` (defaults to `de_DE-thorsten-high`) → `200 PiperStatus`; `403` for non-Admin, `422 invalid`, `503` if unavailable |
| POST | `/api/media/tts/piper/preview` | E | Synthesizes a short German voice preview using Piper TTS: `{"text"?: string, "voiceId"?: string}` → `200 audio/wav` (binary PCM WAV stream with `X-Content-Type-Options: nosniff`, `Cache-Control: private, no-store`); `403` for `REVIEWER`, `422 invalid` / `not_configured`, `503` if unavailable |
| GET | `/api/media/settings` | any | `200 {"version": int, "config": MediaConfig, "optimalDefaults": MediaConfig}` (zero secrets; `optimalDefaults` from `settings.OptimalMediaConfig()`, incl. `providers.piper`, `defaults.reelAudioMode`: `"voiceover"\|"silence"\|"ambient"`, and `defaults.defaultVoiceId`) |
| PUT | `/api/media/settings` | A | Optimistic-concurrency update of the `media` document: `{"version": int (>= 0), "config"?: MediaConfig, "resetToOptimal"?: bool, "comment"?: string (max 500 runes, no control chars)}` → `200 {"version": int, "config": MediaConfig}`. When `resetToOptimal` is true, applies `settings.OptimalMediaConfig()` while preserving existing `brandStyle` and non-empty `defaults.brandVisualStyle`. Audits `media.settings.update` (`version`, `resetToOptimal`, `storageBackend`, `retentionDays`, `autopilotEnabled`). `409` on version mismatch, `422 invalid` (schema + semantic validation), `503` if `Settings` is unavailable |
| POST | `/api/drafts/{id}/media/prompt` | E | `{"kind": "image"\|"video"\|"audio", "includeVoiceover"?: bool, "style"?}` → `200 MediaPromptSuggestion` (`prompt`, `negativePrompt`?, `altText`, `aspectRatio`?, `voiceoverScript`?, `durationSeconds`?); rate-limited `20/min` burst `6` (`429 rate_limited` + `Retry-After`) |
| POST | `/api/drafts/{id}/media/generate` | E | `{"kind", "provider"?, "model"?, "mcpServerId"?, "mcpTool"?, "prompt", "negativePrompt"?, "altText"?, "aspectRatio"?, "durationSeconds"?, "sourceAssetId"?, "voiceId"?, "voiceProvider"?, "voiceoverScript"?, "reelAudioMode"?: "voiceover"\|"silence"\|"ambient", "audioMode"?: "none"\|"tts"\|"sfx"\|"music", "attachAudioAssetId"?, "muxWithVideo"?: bool, "visualPreset"?, "reelMode"?: bool, "params"?: {}}` → `202 {"asset": MediaAsset, "jobId": string}`; applies the shared Photorealism & Reel-Cinematic Preset engine (`visualPreset`, `reelMode`) and automatically upgrades legacy model IDs to modern equivalents; `sourceAssetId` is supported for `image` generation (reference image) as well as image-to-video and muxing; supports standalone mux-only mode (`kind: "video"`, `muxWithVideo: true`, `sourceAssetId`, `attachAudioAssetId`, empty `prompt`; returns `422 ffmpeg_unavailable` when `ffmpeg` is absent); rate-limited `20/min` burst `6` (`429 rate_limited` + `Retry-After`) |
| POST | `/api/drafts/{id}/media/upload` | E | `multipart/form-data`: `file` (required), `kind`? (`image`\|`video`\|`audio`; auto-detected via magic bytes when omitted), `altText`? → `201 MediaAsset`; `413 too_large`, `422 unsupported_mime` |
| GET | `/api/drafts/{id}/media` | any | `200 {"items": MediaAsset[]}` |
| GET | `/api/media/{id}` | any | `200` / `206` / `304 Not Modified` binary stream via `http.ServeContent` (supports HTTP `Range`), headers `X-Content-Type-Options: nosniff`, `Content-Security-Policy: default-src 'none'; sandbox`, `Cache-Control: private, no-cache`, and quoted `ETag` (`SHA256`); `404 not_found` when the asset record or backing file is missing (`os.ErrNotExist`) |
| PATCH | `/api/media/{id}` | E | `{"altText"?, "selected"?: bool, "sortOrder"?: int}` → `200 MediaAsset` |
| DELETE | `/api/media/{id}` | E | `204` |
| PUT | `/api/media/providers/{id}/key` | A | `{"apiKey": string}` (write-only, max 8192 chars, encrypted in Vault scope `media.provider`, audited) → `204`; `400` for `antigravity` (uses CLI login under `/llm`), `404` unknown provider |
| DELETE | `/api/media/providers/{id}/key` | A | `204` (removes stored key, audited); `400` for `antigravity` (uses CLI login under `/llm`), `404` unknown provider |
| GET | `/api/media/providers/{id}/voices` | any | `200 {"voices": MediaVoice[]}`; `404` unknown provider, `422 not_supported`/`not_configured` |
| POST | `/api/media/providers/{id}/test` | A | Live-Konnektivitäts- und Authentifizierungsprüfung (`testMediaProvider`, **`30s` Timeout** inkl. Worker-CLI-Probe) → `200 {"provider", "ok", "authMode"?, "latencyMs", "message", "models"?}`; gibt niemals Geheimnisse oder Tokens aus |
| GET | `/api/mcp/servers` | any | `200 {"servers": MCPServerStatus[]}` |
| POST | `/api/mcp/servers/{id}/probe` | A | Runs MCP `initialize` + `tools/list`, audits result → `200 MCPServerStatus` (includes optional diagnostics `protocolVersion`, `serverName`, `serverVersion`, `latencyMs`); rate-limited `10/min` burst `3` (`429 rate_limited` + `Retry-After`); `404` unknown server, `409 server_disabled` |
| PUT | `/api/mcp/servers/{id}/secret` | A | `{"token"?, "headers"?: {k: v}, "env"?: {k: v}}` (at least one required; write-only, encrypted in Vault scope `media.mcp`, audited) → `204`; `404` unknown server |
| DELETE | `/api/mcp/servers/{id}/secret` | A | `204` (removes stored secret, audited); `404` unknown server |
| GET | `/api/media/storage/status` | any | `200 StorageStatus` (`backend`: `"local"\|"s3"\|"hybrid"`, `configured`, `bucket`?, `endpoint`?, `region`?, `prefix`?, `retentionDays`, `localMirror`?, `healthy`?, `message`?); never returns secrets; `503` if media storage is unavailable |
| POST | `/api/media/storage/test` | A | Runs live connectivity probe (`write → read → verify → delete` under `.zenitcast-probe/<uuid>` on S3/hybrid), audits `media.storage.test` (`ok`, `latencyMs`) → `200 StorageProbeResult` (`ok`, `backend`, `latencyMs`, `message`); rate-limited `10/min` burst `3` (`429 rate_limited` + `Retry-After`); `503` if unavailable |
| PUT | `/api/media/storage/credentials` | A | `{"accessKeyId": string, "secretAccessKey": string, "sessionToken"?: string}` (write-only, max lengths `256` / `512` / `4096`, encrypted in Vault scope `media.storage` under name `"s3"`, audited `media.storage.credentials` with `set: true`, `hasSessionToken`) → `204`; `422 invalid`, `503` if storage or Vault is unavailable |
| DELETE | `/api/media/storage/credentials` | A | Removes stored S3 credentials from Vault scope `media.storage`, audits `media.storage.credentials` (`set: false`) → `204`; `503` if storage or Vault is unavailable |
| GET | `/api/media/google/oauth/status` | any | `200 GoogleOAuthStatus` (`connected`: bool, `email`?, `displayName`?, `authMode`: `"none"\|"oauth"\|"api-key"`, `clientConfigured`: bool, `redirectUri`: string, `gcpProjectId`?, `gcpLocation`?, `expiresAt`?, `models`: `{"image": string[], "video": string[]}`); never returns tokens or secrets; `503` if Google Flow is unavailable |
| PUT | `/api/media/google/oauth/client` | A | `{"clientId": string, "clientSecret"?: string, "gcpProjectId"?: string, "gcpLocation"?: string}` (omitted or blank `clientSecret` keeps stored secret; max lengths `512` / `512` / `128` / `64`; encrypted in Vault scope `media.google.oauth.client` under name `"default"`, audited `media.google_oauth.client` with `secretChanged`, `hasProject`, `location`) → `200 {"clientId", "configured": bool, "redirectUri"}`; `422 invalid`, `503` if Google Flow or Vault is unavailable |
| POST | `/api/media/google/oauth/start` | A | Starts Google OAuth 2.0 Authorization Code + PKCE (`S256`) flow; stores keyring-sealed PKCE verifier in Redis (single-use `state` bound to admin `sessionId`/`userId`), audits `media.google_oauth.start` → `200 {"authorizeUrl": string}`; `422 not_configured` when client ID/secret are missing, `503` if Google Flow, Vault, Redis, Keyring, or `ZENITCAST_PUBLIC_URL` is unavailable |
| GET | `/api/media/google/oauth/callback` | public (state- & session-checked) | Consumes Redis state via `GetDel`, verifies admin `sessionId`/`userId` binding, exchanges `code` + PKCE verifier, fetches OpenID userinfo, encrypts token in Vault scope `media.google.oauth.token` under name `"default"`, setzt `providers.gemini.enabled = true` automatisch (nicht-fatal, falls das Konfigurations-Update fehlschlägt), audits `media.google_oauth.connect` (`connected: true`, `email`) → `302 Found` redirect to `/media-ai?google=connected` or `/media-ai?google=error&reason=<reason>` (`unavailable`, `invalid_state`, `session_mismatch`, `access_denied`, `invalid_scope`, `redirect_uri_mismatch`, `oauth_error`, `missing_code`, `not_configured`, `exchange_failed`, `store_failed`) |
| DELETE | `/api/media/google/oauth` | A | Deletes stored Google OAuth token from Vault scope `media.google.oauth.token` (keeps client config), audits `media.google_oauth.delete` (`disconnected: true`) → `204`; `503` if Google Flow or Vault is unavailable |
| POST | `/api/drafts/{id}/media/google-flow` | E | Starts multi-provider 2-stage async **Reel & Flow** pipeline (`Keyframe → Image-to-Video`, e.g. `keyframeProvider: "antigravity"` + Veo 3.1 / Kling 4.5): `{"imagePrompt": string, "videoPrompt": string, "negativePrompt"?: string, "altText"?: string, "keyframeProvider"?: string, "videoProvider"?: string, "imageModel"?: string, "videoModel"?: string, "visualPreset"?: string, "reelMode"?: bool, "aspectRatio"?: string, "durationSeconds"?: int, "generateAudio"?: bool, "voiceoverScript"?: string, "voiceId"?: string, "voiceProvider"?: string, "reelAudioMode"?: "voiceover"\|"silence"\|"ambient", "referenceAssetId"?: uuid}` → `202 {"keyframeAsset": MediaAsset, "videoAsset": MediaAsset, "jobId": string}`; when `reelMode` is `true` and `aspectRatio` is omitted, defaults to `"9:16"`; audits `media.google_flow.start`; rate-limited `10/min` burst `3` (`429 rate_limited` + `Retry-After`); `422 invalid` / `not_configured`, `503` if Google Flow is unavailable |

Common media error codes: `400 invalid_media` / `invalid` / `invalid_args` (path traversal, bad input, or missing MCP tool parameters), `403 tool_not_allowed` (MCP tool not in `allowedTools`), `404 not_found` (including missing backing files on `GET /api/media/{id}`), `409 server_disabled`, `413 too_large`, `422 unsupported_mime` / `unsafe_media` / `ffmpeg_unavailable` / `not_configured` / `not_supported`, `429 rate_limited` (with `Retry-After`), `503` (service or Vault unavailable). `MediaAsset` responses never include `storageKey`, and provider/MCP/storage endpoints never return secret values.
Auto-selection: when a draft has no ready & selected media asset yet, the first uploaded asset or finished AI generation is automatically marked `selected: true` and synced to the draft (Google Flow starts the keyframe `selected: false` and creates the video asset `selected: true`). Publishing loads only assets with `status == "ready"` and `selected: true`; when ready assets exist with none selected, the Discord preview shows a warning.

## Insights and Autopilot

Full scoring formula, retention, and autopilot configuration reference: [MEDIA_AND_MCP.md](MEDIA_AND_MCP.md).
When the insights or autopilot service is not configured, these endpoints return `503`.

All `/api/insights/*` responses set `Cache-Control: private, no-store` and `X-Content-Type-Options: nosniff`.
Common query parameters on `GET /api/insights/*`:
- `days`: integer `1..365` (default `60`); non-integers or values `< 1` return `422 invalid`, values `> 365` are clamped to `365`.
- `limit` (`GET /api/insights/posts`): integer `1..100` (default `15`); non-integers or values `< 1` return `422 invalid`, values `> 100` are clamped to `100`.
- `platform`: optional lowercase platform slug matching `^[a-z0-9_-]{1,64}$` (invalid values or control characters return `422 invalid`).

`TopPost` entries (in insights reports, recommendations, and JSON exports) include `publicationId`, `draftId`, `platform`, `externalUrl`?, `publishedAt`, `textSnippet`, `mediaKind`, `provider`?, `model`?, `hashtags`, `impressions`, `reach`, `likes`, `shares`, `comments`, `clicks`, `saves`?, `format`?, `formatLabel`?, `pillarId`?, `pillarName`?, `fetchedAt`?, `score`, and `engagementRate`.

| Method | Path | Role | Body / Result |
|---|---|---|---|
| GET | `/api/insights/posts?days=60&platform&limit=15` | any | `200 PostInsightsReport` (`windowDays`, `platform`?, `generatedAt`, `totalPosts`, `totalImpressions`, `totalEngagements`, `avgScore`, `topPosts` (`TopPost[]`), `byPlatform`, `byMediaKind`, `byProvider`, `topHashtags`, `bestTimes`, `dailyTrend`, `recommendations`); `422 invalid` on bad `days`/`limit`/`platform`, `503` if unavailable |
| GET | `/api/insights/overview?days=60&platform` | any | `200 InsightsOverview`: period-over-period KPIs and trend series in `Europe/Berlin` (`windowDays`, `platform`?, `timezone`, `granularity`: `"day"\|"week"`, `generatedAt`, `sampleSize`, `lowSampleWarning` (true when `sampleSize < 5`), `postsWithMetrics`, `lastMetricFetchedAt`?, `current`: `InsightsKPIs` (incl. `posts`, `postsWithMetrics`, `reach`, `impressions`, `likes`, `comments`, `shares`, `saves`, `clicks`, `engagements`, `engagementRate`, `avgScore`), `previous`: `InsightsKPIs`, `deltas`: `InsightsDeltas` (`postsPct`?, `reachPct`?, `impressionsPct`?, `engagementsPct`?, `engagementRatePp`?, `likesPct`?, `commentsPct`?, `sharesPct`?, `savesPct`?, `clicksPct`?), `topFormat`?: `FormatPerformance`, `series`: `TrendSeriesPoint[]`); `422 invalid`, `503` if unavailable |
| GET | `/api/insights/breakdown?days=60&platform` | any | `200 InsightsBreakdown`: cross-dimensional performance and operational health (`windowDays`, `platform`?, `timezone`, `generatedAt`, `byPlatform`: `PlatformPerformance[]` (incl. `postsWithMetrics`, `reach`, `medianScore`, `medianEngagementRate`, `avgReach`, `medianReach`), `byHashtag`: `HashtagPerformance[]` (top 20 incl. `impressions`, `reach`, `medianScore`, `avgEngagementRate`, `medianEngagementRate`), `byFormat`: `FormatPerformance[]` (`browser_reel`, `motion_reel`, `feed_post`, `video`, `audio`, `text_only`), `byPillar`: `PillarPerformance[]`, `heatmap`: `HeatmapSlot[]` (weekday `0..6` × hour `0..23` in `Europe/Berlin`), `pipelineHealth`: `PipelineHealthStats` (publication success/error rates, actual media render duration `avgMediaDurationMs` computed from `updated_at - created_at` for ready non-upload assets ≤ 30 min, LLM success/duration/char volume, `mediaCostHints`)); `422 invalid`, `503` if unavailable |
| GET | `/api/insights/recommendations?days=60&platform` | any | `200 InsightsRecommendations`: deterministic German insights, rankings, and outliers (`windowDays`, `platform`?, `generatedAt`, `sampleSize`, `minRecommendedSample` (`5`), `lowSampleWarning`, `items`: `RecommendationItem[]`, `topPosts`: `TopPost[]`, `flopPosts`: `TopPost[]`, `anomalies`: `PostAnomaly[]`); `422 invalid`, `503` if unavailable |
| GET | `/api/insights/export?format=csv\|json&days=60&platform` | any | Downloads insights for the selected window/platform (`format` defaults to `csv`; invalid `format` → `422 invalid`). `csv` returns a UTF-8 BOM CSV with strict CSV formula-injection neutralization (prefixes leading `=`, `+`, `-`, `@`, `\t`, `\r`); `json` returns `InsightsExportBundle` (`overview`, `breakdown`, `recommendations`, `posts`). Always sends `Content-Type: text/csv; charset=utf-8` or `application/json; charset=utf-8`, `Content-Disposition: attachment; filename="insights-<days>d.<format>"`, `X-Content-Type-Options: nosniff`, and `Cache-Control: private, no-store`; `503` if unavailable |
| POST | `/api/insights/sync` | E | Editor/Admin only, CSRF-protected (`X-CSRF-Token`). Triggers an immediate cross-platform metrics sync across recent published posts (bypassing scheduled checkpoints while respecting account rate-limit and `404` backoffs) → `200 InsightsSyncResult` (`checked`, `stored`, `skipped`, `errors`, `cooldownSeconds`?, `durationMs`, `syncedAt`). Concurrent requests coalesce via singleflight (`200 OK`, no duplicate upstream sweeps). When invoked during the `30s` sync cooldown, returns `200 OK` with `cooldownSeconds > 0` and a `Retry-After` header. Audits `insights.sync` without secrets. Errors: `403` for `REVIEWER`, `429 rate_limited` (with `Retry-After`) on the per-actor rate limit (`6/min`, burst `2`), `503 unavailable` when insights sync is not configured |
| GET | `/api/autopilot/status` | any | `200 AutopilotStatus` (`enabled`, `dailyTime`, `timezone`, `lookbackDays`, `maxPostsPerDay`, `targetPlatforms`, `preferredMediaKind`, `includeAudio`, `autoApprove`, `autoSchedule`, `lastRun`?, `nextRunAt`?, `recentRuns`); `503` if unavailable |
| POST | `/api/autopilot/run` | E | `{"force"?: bool, "platforms"?: string[], "mediaKind"?: "auto"\|"none"\|"image"\|"video"\|"audio", "includeAudio"?: bool, "topicHint"?: string}` (`topicHint` max 500 runes) → `200 {"run": AutopilotRun}`; audits `autopilot.run` (`status`, `trigger`, `force`, `mediaKind`, `draftCount`); `409 already_running` when a run is in progress, `422 invalid`, rate-limited `6/min` burst `2` (`429 rate_limited` + `Retry-After`), `503` if unavailable |
| GET | `/api/autopilot/runs?limit=20` | any | `200 {"items": AutopilotRun[]}` (never `null`); `limit` `1..200` (`422 invalid`); `503` if unavailable |

## Schedule

| Method | Path | Role | Body / Result |
|---|---|---|---|
| GET | `/api/schedule?from&to&platform&status&draftId&limit` | any | `[ScheduleEntry & {"draft": PlatformDraft, "publication"?: Publication}]`, ordered by `plannedAt`, at most `limit` (default 1000, max 5000). The cap is not signalled in the response: ask for one entry more than you show (the web UI sends `limit=1001`) and tell the user when it comes back, never drop entries silently |
| PATCH | `/api/schedule/{id}` | R | `{"plannedAt"}` |
| DELETE | `/api/schedule/{id}` | R | cancel |
| POST | `/api/schedule/{id}/retry` | R | retry a FAILED entry |
| GET/POST | `/api/slots` | any / A | `TimeSlot[]` / create |
| PATCH/DELETE | `/api/slots/{id}` | A | |
| GET | `/api/slots/next?platform&accountId` | any | `{"plannedAt"}` |

Transient publish errors put the entry back to PLANNED at the later of the retry backoff and the retry time the
platform reported (Retry-After or rate-limit reset), up to the configured number of attempts; then it is FAILED.
A 429 with a known reset time does not count as an attempt (up to 20 rate-limited runs per entry) and pauses the whole
account until then: other due entries of that account go back to PLANNED at the reset time without calling the
platform. An entry that has not been sent and is overdue by more than `ZENITCAST_PUBLISH_MAX_LATENESS` (default 6h)
fails with error code `missed` instead of being published late; no publication is created, so the reason is in the
draft history (the `failed` review event's comment and `code` detail). After an `auth` error other than HTTP 403 the
account is marked `expired`, and its further entries fail with `auth` at once (again without a publication) until it
is `connected` again (a successful account test). A 429 without a reset time counts as a normal attempt.
`POST /api/schedule/{id}/retry` clears the connector's attempt state, so a retried entry is sent again. `POST /api/schedule/{id}/retry` still publishes a `missed` entry right away.
Discord fails with `uncertain` instead of resending when an earlier attempt may have reached Discord.

## Accounts, campaigns, metrics

| Method | Path | Role | Body / Result |
|---|---|---|---|
| GET | `/api/platforms?accountId` | any | `[{"id","displayName","capabilities": {...}, "auth": "webhook"|"oauth"|"app-password"}]`; with `accountId` the entry of that account's platform carries the account-specific capabilities (e.g. Mastodon instance `maxLength`/`linkLength`); unknown account → 422 |
| GET | `/api/accounts` | any | `PlatformAccount[]` (never credentials) |
| POST | `/api/accounts` | A | webhook platforms: `{"platform","displayName","settings","credentials": {"webhookUrl"}}`; app-password platforms (Bluesky): see below; Discord bot accounts use `POST /api/discord/bot/connect-channels`. → 201 `PlatformAccount` |
| GET/PUT | `/api/platforms/{platform}/oauth-client` | A | OAuth app of a platform: `{"clientId","configured": bool,"redirectUri"}` (never the secret); PUT `{"clientId","clientSecret"?}` (absent `clientSecret` keeps the stored one) → same shape; 404 for platforms not connected via OAuth |
| POST | `/api/accounts/oauth/{platform}/start` | A | `{"displayName","settings": {"instanceUrl"}}` → `{"authorizeUrl"}` |
| GET | `/api/oauth/{platform}/callback` | public (state-checked) | redirect to `/accounts` (for `meta` in 1-click discover mode: auto-connects when `autoConnectSingle` and exactly 1 unconnected IG Business account is found → `/accounts?connected=instagram&account=<id>`, otherwise seals discovery in Redis and redirects to `/accounts?igDiscovery=<token>`) |
| DELETE | `/api/accounts/{id}` | A | 409 `account_scheduled` while drafts of the account are `SCHEDULED`/`PUBLISHING`; 409 `account_has_publications` once posts were published on it: the publications keep the account for their statistics, so it stays (there is no per-account deactivation). `APPROVED` and `FAILED` drafts of the account lose their approval and go back to `IN_REVIEW` without account |
| POST | `/api/accounts/{id}/test` | A | `{"ok": bool, "message"}` |
| GET/POST | `/api/campaigns` | any / E | |
| PATCH/DELETE | `/api/campaigns/{id}` | E | |
| GET | `/api/campaigns/{id}/report` | any | `?limit=` (default 50, max 200), `?offset=`. `{"campaign", "byPlatform": [{"platform","posts","likes","shares","comments","impressions","clicks","impressionMetrics"}], "posts": [...], "totalPosts", "offset", "limit"}`; `byPlatform` sums all posts of the campaign, `posts` is one page (newest first). `impressionMetrics` names the kind of impression numbers summed (Meta: `views`/`impressions`); two entries mean a mixed sum. `PATCH /api/campaigns/{id}` answers 409 `slug_in_use` when it sets a new slug while drafts of the campaign already carry links with the old one |
| GET | `/api/dashboard` | any | `{"pendingReview": n, "scheduled": n, "scheduledNext": [...], "failed": n, "adapters": [...], "recentPublications": [...], "newIdeas": n, "failedEntries": n, "publishedLastWeek": n, "runningJobs": n, "failedJobs": n, "workerAlive": bool, "accountsConnected": n, "sources": n}` |

### App-password accounts (Bluesky)

Platforms with `"auth": "app-password"` are connected with `POST /api/accounts`:

```json
{"platform": "bluesky", "displayName": "optional",
 "settings": {"serviceUrl": "https://bsky.social"},
 "credentials": {"identifier": "name.bsky.social", "appPassword": "xxxx-xxxx-xxxx-xxxx"}}
```

- `settings.serviceUrl` (PDS or entryway) is optional, default `https://bsky.social`; `settings.service` is accepted as an alias. Other Bluesky settings (`appViewUrl`, `languages`, `linkCard`, `shortenLinks`) may be passed as well.
- The server verifies the input by logging in (`com.atproto.server.createSession`) before anything is stored. Only the connector's credentials are stored, encrypted with the keyring: the session tokens and the app password (needed to log in again when the refresh token has expired). Credentials are never returned.
- `displayName` defaults to `@handle`; the stored settings get the normalized `serviceUrl`, `did` and `handle`.
- Errors: missing input → 422 `invalid` (`credentials.identifier`, `credentials.appPassword`); login refused (wrong app password, inactive account, invalid service URL) → 422 `connect_failed`; service unreachable → 502 `upstream_unavailable`.

Dashboard fields used by the first-run panel and the worker alert of the overview: `workerAlive` is false when the
worker has not reported recently (no LLM jobs run), `runningJobs` and `failedJobs` count LLM jobs, `newIdeas` counts
ideas waiting for a decision, `accountsConnected` counts platform accounts with status `connected` (expired or
disconnected ones are not counted) and `sources` counts all configured sources.

`AdapterState` (in `/api/llm/adapters`, `/api/llm/adapters/{id}/probe` and the dashboard): `{"adapter", "health",
"installedVersion", "installConfirmedBy", "installConfirmedAt", "pausedUntil", "pauseReason", "lastProbeAt",
"lastProbeMessage", "updatedAt"}`. `health` is one of `UP`, `PAUSED`, `NOT_LOGGED_IN`, `NOT_INSTALLED`,
`UNREACHABLE`, `DISABLED`. `lastProbeMessage` is the reason the last probe did not find the adapter `UP`, with
secrets (such as the stored CLI token) redacted and cut to 300 characters; it is cleared when the adapter is `UP` and
omitted when empty, like the other optional fields.

## Discord Bot and Interactions

Full German setup, permissions matrix, security model, and troubleshooting guide: [DISCORD_BOT.md](DISCORD_BOT.md).
Secrets (`botToken`, `publicKey`) are stored encrypted (AES-256-GCM) in Vault scope `discord.bot` (name `default`) and are **never** returned by any endpoint. Omitting or leaving `botToken` / `publicKey` empty on `PUT /api/discord/bot/config` preserves the stored secret (write-only).

| Method | Path | Role | Body / Result |
|---|---|---|---|
| GET | `/api/discord/bot/status` | any | `200 discordBotStatusDTO`: `{"configured": bool, "botUser"?: {"id","username","globalName"?,"avatarUrl"?}, "applicationId"?, "interactionsConfigured": bool, "inviteUrl"?, "reviewGuildId"?, "reviewChannelId"?, "allowedDiscordRoleIds"?, "allowedDiscordUserIds"?, "defaultEmbedColor"?, "allowEveryoneMentions"?, "guildCount"?, "commandsSyncedAt"?, "lastError"?}` (`allowEveryoneMentions` omitted when `false`; `guildCount` omitted when unconfigured or probe failed). Cached for 5 min (`GET /users/@me` + `GET /users/@me/guilds` probe, 5 s timeout); never returns `botToken` or `publicKey` |
| PUT | `/api/discord/bot/config` | A | `{"applicationId": snowflake, "botToken"?: string, "publicKey"?: 64-hex, "reviewGuildId"?: snowflake, "reviewChannelId"?: snowflake, "allowedDiscordRoleIds"?: snowflake[], "allowedDiscordUserIds"?: snowflake[], "defaultEmbedColor"?: "#RRGGBB", "allowEveryoneMentions"?: bool}` → `200 discordBotStatusDTO` (invalidates status cache and probes live; still returns `200` with `lastError` set and `guildCount` omitted if the live probe fails). `botToken` is required on initial setup and rejects control chars; blank `botToken`/`publicKey` keep existing values. Validates snowflakes (digits only, max 32 chars; allowlists trimmed and deduplicated), Ed25519 hex key length (64 chars), and hex color. Audits `discord.bot.config`. `422 invalid` on bad input |
| DELETE | `/api/discord/bot/config` | A | Deletes Vault entry `discord.bot`/`default`, invalidates status cache, audits `discord.bot.delete` → `204` |
| POST | `/api/discord/bot/test` | A | Live probe against Discord REST v10 (15 s timeout) → `200 {"ok": bool, "latencyMs": int, "botUser"?: {...}, "guildCount": int, "message": string}` (`botUser` omitted when `ok: false`); `422 invalid` when no `botToken` is configured |
| GET | `/api/discord/bot/guilds` | A | Lists guilds the bot belongs to → `200 {"guilds": [{"id","name","iconUrl"?,"owner"?,"permissions"?}]}`; `422 invalid` when unconfigured |
| GET | `/api/discord/bot/guilds/{guildId}/channels` | A | Lists supported channels (`text`, `announcement`, `forum`) with computed effective bot permissions and forum tags → `200 {"channels": [{"id","name","type","parentName"?,"topic"?,"canSend","canEmbed","canAttachFiles","canCreateThreads","canCrosspost","missingPermissions"?: string[],"availableTags"?: [{"id","name","emoji"?}]}]}`; `422 invalid` on bad `guildId` or missing token |
| POST | `/api/discord/bot/connect-channels` | A | Connects one or more channels as dual-mode bot accounts (`credentials: {"mode":"bot","useGlobalBot":true}`, skips channels already connected as bot accounts; inherits `embedColor` and `allowEveryoneMentions` from central config) → `201 {"accounts": PlatformAccount[], "skipped": [{"channelId","reason"}]}`. Body: `{"guildId": snowflake, "guildName"?, "channels": [{"channelId": snowflake, "channelName"?, "channelType"?: "text"\|"announcement"\|"forum", "useEmbed"?: bool (default true), "autoCrosspost"?: bool, "autoThread"?: bool, "threadNameTemplate"?, "forumTagIds"?: string[], "ctaLabel"?}]}` (unknown `channelType` defaults to `"text"`; `threadNameTemplate` ≤ 100 runes, `ctaLabel` ≤ 80 runes, no control chars). Audits `account.create` (`method: "bot"`) per created account; `422 invalid` on bad IDs, empty list, or unconfigured bot |
| PATCH | `/api/discord/bot/accounts/{id}` | A | Partially updates a connected Discord Bot account's `displayName` and publishing settings (`{"displayName"?, "useEmbed"?: bool, "embedColor"?: "#RRGGBB", "autoCrosspost"?: bool, "autoThread"?: bool, "threadNameTemplate"?, "forumTagIds"?: snowflake[], "ctaLabel"?, "allowEveryoneMentions"?: bool}` — all fields optional, preserves existing `guildId`/`guildName`/`channelId`/`channelName`/`channelType`) → `200 PlatformAccount`. Validates non-empty `displayName` (≤ 200 runes), `ctaLabel` (≤ 80 runes), `threadNameTemplate` (≤ 100 runes), no control chars, hex color, and snowflakes; audits `account.settings.update`; `422 invalid` on bad input or non-Discord account, `404 not_found` if missing |
| POST | `/api/discord/bot/commands/sync` | A | Registers `/zenitcast` (`status`, `queue`, `next`, `idea thema:<text>`, `help`) via Discord API: `{"guildId"?: snowflake}` (empty → `scope: "global"`, set → `scope: "guild"`) → `200 {"ok": true, "scope": "global"\|"guild", "commandCount": int, "syncedAt": RFC3339, "message": string}`. Updates `commandsSyncedAt` in Vault and audits `discord.commands.sync`; `422 invalid` on bad `guildId` or missing `applicationId`/`botToken` |
| POST | `/api/discord/bot/channels/{channelId}/test-message` | A | Sends an embed test message with `allowed_mentions: {"parse": []}` → `200 {"ok": true, "messageId": string, "url"?: string, "latencyMs": int, "message": string}`; `422 invalid` on bad `channelId` or unconfigured bot |
| DELETE | `/api/discord/bot/channels/{channelId}/messages/{messageId}` | A | Deletes a previously sent Discord message (e.g. 1-click cleanup of a test message) → `204 No Content`. Validates both `channelId` and `messageId` as snowflakes (`422 invalid`), audits `discord.channel.test_message_delete` |
| POST | `/api/discord/bot/review/test` | A | Sends a sample interactive Review-Card embed (with approve/reject buttons and `allowed_mentions: {"parse": []}`) to the configured `reviewChannelId` → `200 {"ok": true, "messageId": string, "url"?: string, "latencyMs": int, "message": string}`. Audits `discord.review.test`; `422 invalid` when the bot or `reviewChannelId` is not configured |
| POST | `/api/discord/interactions` | public (Ed25519-signed, CSRF-exempt) | Stateless Discord HTTP Interactions endpoint. Validates `X-Signature-Ed25519` + `X-Signature-Timestamp` against stored `publicKey` (`±5 min` replay window), enforces `256 KiB` body cap (`413`), and applies IP rate limit (`120/min`, burst `30`, `429 rate_limited` + `Retry-After`). Handles `PING` (type `1` → `{"type": 1}`), `/zenitcast` subcommands (type `2`: `status` incl. pending review count, `queue` up to 5 `IN_REVIEW` drafts with Studio links, `next`, `idea`, `help`), and review buttons (type `3`: `zc_review:approve:<draftId>`, `zc_review:reject:<draftId>`). All responses send `allowed_mentions: {"parse": []}`. RBAC: if `reviewGuildId` is set, other guilds are rejected; in DMs (empty `guild_id`), `member.roles` are ignored and only `allowedDiscordUserIds` counts. Empty allowlist blocks all write actions and allows read actions. Outer errors use the standard envelope (`429 rate_limited`, `503 unavailable`); interaction handler errors return flat JSON `{"error": "<message>"}` (`401` invalid/stale signature, `400` bad body/JSON/unsupported type, `405` wrong method, `413` body too large, `503` unconfigured/unavailable) |

Discord upstream error mapping (`discordFail`, secret-redacted): `429 rate_limited` (with `Retry-After`), `502 platform_error`, `504 timeout`, `500 internal`. Default `allowed_mentions` for publishing is `{"parse": []}`; `allowEveryoneMentions: true` opts into `{"parse": ["everyone"]}` for publishing only (never for slash-command replies, review cards, or test messages).

### Draft `options` (Discord post options)

`PlatformDraft.options` (`json.RawMessage`, omitted when empty) carries optional per-draft publishing and community overrides. Both a flat object and a nested `{"discord": {...}}` object are accepted by `discord.ParsePostOptions`:

```json
{
  "discord": {
    "useEmbed": true,
    "ctaLabel": "Mehr erfahren",
    "threadTitle": "Diskussion",
    "autoThread": false,
    "forumTagIds": ["123456789012345678"],
    "autoReactions": ["🔥", "🚀", "❤️"],
    "voucherSlug": "winter-2026",
    "showHelpButton": true,
    "showFeedbackButton": true
  }
}
```

Constraints: at most `10` `autoReactions` (deduplicated, best-effort on publish); `voucherSlug` matches `^[a-z0-9_-]{1,64}$`; `ctaLabel` ≤ 80 runes; `threadTitle` ≤ 100 runes. Interactive Discord action-row buttons (max 5) use `zc_community:voucher:<slug>`, `zc_community:help:general`, and `zc_community:feedback:post`.

## Community & Interaction Hub

Manages community vouchers and claim history, interactive FAQs, DM templates, Discord/Instagram community settings (Instagram strictly opt-in, global Meta `DefaultScopes` untouched), live interaction logs, and Discord diagnostic tests. Audit log entries never store raw voucher codes or code pools (only `slug`, `codeMode`, `poolSize`, `maxClaims`, `perUserLimit`, `active`).

> **Note:** In `internal/web/handlers_community.go`, the 4 list endpoints currently wrap results as `{"items": [...]}`.

| Method | Path | Role | Body / Result |
|---|---|---|---|
| GET | `/api/community/overview` | any | `200 CommunityOverview`: `{"vouchersTotal","vouchersActive","totalClaims","claims24h","faqsActive","interactions24h","dmSuccessRate","recentActivity": CommunityInteractionLog[]}` |
| GET | `/api/community/vouchers?activeOnly` | any | `activeOnly`: optional `true\|false` → `200 {"items": CommunityVoucher[]}` |
| POST | `/api/community/vouchers` | E | `CommunityVoucher` (`slug`, `title`, `description`?, `codeMode`: `"shared"\|"unique_pool"`, `sharedCode`?, `codePool`?, `discountLabel`, `redeemUrl`?, `maxClaims`, `perUserLimit`, `cooldownSeconds`, `startsAt`?, `endsAt`?, `active`) → `201 CommunityVoucher` (`400 invalid`, `409 conflict`) |
| PUT | `/api/community/vouchers/{id}` | E | Same fields as create → `200 CommunityVoucher` (`400 invalid`, `404 not_found`, `409 conflict`) |
| DELETE | `/api/community/vouchers/{id}` | A | `204` (`404 not_found`); audits `community.voucher.delete` |
| GET | `/api/community/vouchers/{id}/claims?limit=50` | E | `limit` `1..200` (default `50`) → `200 {"items": CommunityVoucherClaim[]}` (`id`, `voucherId`, `voucherSlug`, `platform`, `externalUserId`, `username`, `codeIssued`, `dmSent`, `dmFallback`, `createdAt`) |
| GET | `/api/community/faqs?activeOnly` | any | `activeOnly`: optional `true\|false` → `200 {"items": CommunityFAQ[]}` |
| POST | `/api/community/faqs` | E | `CommunityFAQ` (`slug`, `topic`, `question`, `answer`, `keywords` (max 50), `actionLabel`?, `actionUrl`?, `priority`, `active`) → `201 CommunityFAQ` (`400 invalid`, `409 conflict`) |
| PUT | `/api/community/faqs/{id}` | E | Same fields as create → `200 CommunityFAQ` (`400 invalid`, `404 not_found`, `409 conflict`) |
| DELETE | `/api/community/faqs/{id}` | A | `204` (`404 not_found`); audits `community.faq.delete` |
| GET | `/api/community/activity?platform&kind&limit=50` | any | Optional `platform` (≤ 32 chars), `kind` (≤ 64 chars), `limit` `1..200` (default `50`) → `200 {"items": CommunityInteractionLog[]}` |
| GET | `/api/community/settings` | any | `200 {"data": CommunityConfig, "version": int}` |
| PUT | `/api/community/settings` | A | `{"data": CommunityConfig, "version": int, "comment"?}` → `200 {"data": CommunityConfig, "version": int}` (`400 invalid`, `409 version_conflict`); audits `community.settings.update` |
| POST | `/api/community/discord/dm-test` | E | `{"userId": snowflake, "message": string (≤ 2000 chars)}` → `200 {"ok": true}`; rate-limited `10/min` burst `4` (`429 rate_limited`) |
| POST | `/api/community/discord/react-test` | E | `{"channelId": snowflake, "messageId": snowflake, "emojis": string[] (1..10)}` → `200 {"ok": true, "applied": string[]}`; rate-limited `10/min` burst `4` (`429 rate_limited`) |

Community Discord slash commands under `/zenitcast`: `hilfe [thema]`, `gutschein [aktion]`, `tarife`, `support` (opens modal `zc_community:modal:support:*`). Community button/modal prefixes: `zc_community:voucher:<slug>`, `zc_community:help:*`, `zc_community:dm_faq:*`, `zc_community:feedback:*`, `zc_community:modal:support:*`.

## Meta / Instagram 1-Click and Public Media

Full German quickstart, automatic media hosting, security model, and troubleshooting guide: [INSTAGRAM_ONE_CLICK.md](INSTAGRAM_ONE_CLICK.md).
Meta App ID & App Secret are configured via `PUT /api/platforms/meta/oauth-client` (write-only, encrypted in Vault). Discovery sessions are stored AES-256-GCM-sealed in Redis (`meta:discovery:<sha256hex(token)>`, AAD `meta-discovery:<token>`, 15 min TTL) and bound to the starting admin's `SessionID` and `UserID`. Meta App Secret, user tokens, and page access tokens are **never** returned by any endpoint.

| Method | Path | Role | Body / Result |
|---|---|---|---|
| GET | `/api/meta/instagram/status` | any | `200`: `{"appConfigured": bool, "appId"?: string, "redirectUri"?: string, "publicMediaReady": bool, "publicUrl"?: string, "connectedInstagramCount": int, "connectedFacebookCount": int, "accounts": [{"id","displayName","target": "instagram"\|"page","pageId","pageName"?,"instagramUserId"?,"instagramUsername"?,"imageUrl"?,"status"}]}`. `publicMediaReady` is `true` only when `ZENITCAST_PUBLIC_URL` starts with `https://` and the keyring is configured; never exposes secrets or access tokens |
| POST | `/api/meta/instagram/discover/start` | A | Body (optional / empty allowed, unknown fields rejected): `{"autoConnectSingle"?: bool}` → `200 {"authorizeUrl": string}` (generated with `auth_type=rerequest`). Stores `pendingOAuth` in Redis with `Mode: "discover"` and `AutoConnectSingle`, bound to `SessionID` & `UserID`. `422` when the Meta app is not configured |
| GET | `/api/oauth/meta/callback` | public (state-checked) | Preserves existing non-discover Meta OAuth flow unchanged. When `Mode == "discover"`, calls `DiscoverPages` (exchanges code → short-lived → long-lived token → `/me/accounts` with IG metadata). If `autoConnectSingle` is `true` and **exactly 1** unconnected usable Instagram Business account is found, auto-creates the account, logs audit, and redirects (`302`) to `/accounts?connected=instagram&account=<id>`. Otherwise seals the discovery payload in Redis (`15 min` TTL, AES-256-GCM) and redirects (`302`) to `/accounts?igDiscovery=<token>` |
| GET | `/api/meta/instagram/discover/{token}` | A | Reads the sealed Redis discovery session after verifying `SessionID` & `UserID` binding (`403`/`404` on mismatch, missing, or expired) → `200`: `{"expiresAt": RFC3339, "pages": [{"pageId","pageName","hasInstagram": bool,"instagramUserId"?,"instagramUsername"?,"instagramName"?,"profilePictureUrl"?,"followersCount"?,"mediaCount"?,"alreadyConnectedInstagram": bool,"alreadyConnectedPage": bool}]}`. Returns **0 access tokens** |
| POST | `/api/meta/instagram/connect` | A | Body (unknown fields rejected, 1..50 items): `{"discoveryToken": string, "items": [{"pageId": string, "target": "instagram"\|"page", "displayName"?: string, "imageUrl"?: string}]}` (`imageUrl` must be empty or `https://`). Verifies `SessionID` & `UserID` binding on the sealed discovery session, deduplicates existing `pageId`+`target` accounts (returned in `skipped`), creates `PlatformAccount`s with the sealed page token (never returned), writes audit log, and leaves the discovery token alive until its 15 min TTL → `201 {"accounts": PlatformAccount[], "skipped": [{"pageId","target","reason"}]}` |
| PATCH | `/api/meta/accounts/{id}` | A | Body (unknown fields rejected): `{"displayName"?: string, "imageUrl"?: string}` (`imageUrl` empty or `https://`; Meta accounts only, else `404`/`422`). Writes audit log → `200 PlatformAccount` |
| GET / HEAD | `/api/media/public/{id}` | public (HMAC-signed) | Short-lived signed media URL for connectors such as Instagram that fetch media by public HTTPS URL (no session cookie, dedicated rate limiter). Query: `?exp=<unix>&sig=<hex>&fmt=<orig\|jpeg>` (all signed fields including `fmt` are verified via `Keyring.VerifyMediaToken`: domain-separated HMAC-SHA256 `zenitcast:media-public-url:v1:`, constant-time check against current and rotated old key, `15 min` TTL). Returns `403` on invalid/expired/tampered signature, `404` unless `status == "ready"` and MIME is `image/*` or `video/*`. When `fmt == "jpeg"` and asset MIME is `image/png` or `image/gif`, guards against image bombs (`image.DecodeConfig`: max `8192×8192`, `40 MP`), limits to `4` concurrent transcodes, flattens alpha onto white, and serves `image/jpeg` (quality 92). Returns `422 image_too_large` when dimensions/pixels exceed the limit, and `415 unsupported_media_type` when transcoding fails or the format cannot be served as JPEG. `HEAD` sets headers without body. Always sets `X-Content-Type-Options: nosniff` and `Cache-Control: private, max-age=300` |

## Health and metrics

`GET /healthz` (liveness), `GET /readyz` (readiness), `GET /metrics` (Prometheus), `GET /api/health/llm` (per adapter).
`/api/health/llm` is public and answers `{"status": "UP"|"DEGRADED"|"DOWN", "adapters": [{"adapter", "health"}]}`;
only with a valid session does each adapter also carry `version`, `pausedUntil` and `lastProbeAt` (each omitted when
empty).
`/readyz` of the app answers `{"status": "ok"|"unavailable", "checks": {"database", "redis", "encryption_key"}}`,
each check `ok` or `unavailable`, `encryption_key` also `mismatch` when stored values need an encryption key that is
not configured (left out while the database is unavailable); any failed check gives 503. The worker reports only
`redis`.
With `ZENITCAST_METRICS_ADDR` set, `/metrics` is only served on that separate listener and answers 404 on the main one.

In addition to HTTP and runtime metrics, `/metrics` exports:
- `zenitcast_discord_interactions_total{kind,outcome}` — counter of processed Discord HTTP interactions by interaction kind and outcome.
- `zenitcast_media_auto_select_total{source}` — counter of automatic draft media selections by source.
- `zenitcast_analytics_sync_total{platform,outcome}` — counter of publication analytics sync attempts by platform and outcome (`ok`, `empty`, `rate_limited`, `auth_error`, `not_found`, `missing_token`, `timeout`, `error`).
- `zenitcast_analytics_sync_duration_seconds{platform}` — histogram of publication analytics sync durations in seconds by platform.
- `zenitcast_analytics_snapshots_stored_total{platform}` — counter of persisted metric snapshots by platform.

Saving, restoring or importing the `llm` configuration starts an immediate health probe (with the stored token) for
every adapter that was added or enabled by the change, so its state is current without waiting for the worker's
next scheduled probe.
