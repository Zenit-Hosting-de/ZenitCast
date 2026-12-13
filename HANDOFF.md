# ZenitCast Backend Handoff — Google Flow Prompt-Studio & Automatische Media-Inbox

## Zusammenfassung
Im Go-Backend (`feat/agent-pipe-1424ef21-backend`) wurden das **Google Flow / Veo-3 Prompt-Studio** und die **Automatische Media-Inbox** (Watch-Folder + HTTP-Multipart-Upload) inkl. Persistenz, Metadaten-Erkennung, Draft-/Kampagnen-Zuordnung und optionalen Auto-Triggern (ElevenLabs-Voiceover, Captions/Hashtags & Review-Queue-Übergabe) umgesetzt.

## Neue & geänderte Komponenten
- **Domain & Migration**:
  - `internal/domain/domain.go`: `FlowPrompt`, `MediaInboxItem`, `MediaKind` (`video`|`image`), `MediaInboxSource` (`upload`|`watch_folder`), `MediaInboxStatus` (`PENDING`|`PROCESSING`|`READY`|`ASSIGNED`|`QUEUED`|`FAILED`), `MediaInboxOptions`, `MediaInboxTriggers`, `MediaTriggerState`.
  - `internal/store/migrations/00017_flow_and_media_inbox.sql`: Tabellen `flow_prompt` und `media_inbox_item` (inkl. `UNIQUE(sha256_hash)` und aller FK-/Sortier-Indizes sowie `-- +goose Down`).
  - `internal/store/flow_media.go` (+ `flow_media_test.go`): CRUD & Filter für Flow-Prompts, Media-Inbox-Items, SHA-256-Lookup, Status-Zähler und `ListRecentSourceItems`.
- **Umgebungsvariablen (`internal/env/env.go`)**:
  - `ZENITCAST_MEDIA_INBOX_DIR`: Optionaler Watch-Folder-Pfad (inkl. automatischem `processed/`- & `rejected/`-Handling).
  - `ZENITCAST_MEDIA_INBOX_MAX_BYTES`: Maximale Dateigröße in Bytes (Default `104857600` = 100 MiB, Bereich 1 MiB – 1 GiB).
  - `ZENITCAST_MEDIA_INBOX_POLL_INTERVAL`: Scan-Intervall (Default `5s`, min `500ms`).
  - `ZENITCAST_ELEVENLABS_API_KEY` (redacted) & `ZENITCAST_ELEVENLABS_VOICE_ID`: Optionale ElevenLabs-Voiceover-Konfiguration.
- **Flow-Prompt-Studio (`internal/content/flow.go` + `flow_test.go`)**:
  - Aggregiert aktive Zenit-Hosting `source_item`- und `source_context`-Einträge (`ListContextItems`, blendet deaktivierte Quellen im ungefilterten Listing aus).
  - Generiert strukturierte Google-Flow / Veo-3 Prompts (`scene`, `cameraMovement`, `lighting`, `style`, `audioCue`, `negativePrompt`, `fullPrompt`, `voiceoverScript`, `suggestedHashtags`) mit Plattform-Defaults (`9:16` für `tiktok`/`instagram`/`youtube_shorts`/`meta`, `16:9` für `linkedin`/`youtube`/`discord`/`mastodon`/`bluesky`/`x`, optional `1:1`), Dauer (`3..15s`, Default `8s`), strikter Preset-/Quellen-(`sourceId`)/Längen-Validierung und Unicode-sicherer Brand-Filterung (`forbiddenPhrases` auf Szene & Voiceover).
- **Automatische Media-Inbox (`internal/media/inbox/`)**:
  - `validate.go`: Magic-Bytes-Prüfung (MP4 `ftyp` inkl. 64-Bit-Box-Handling und Ausschluss von AVIF/HEIC/M4A, WebM EBML+`webm`, PNG, JPEG), Streaming-Größenlimit, SHA-256 Duplikat-Prüfung, Pure-Go Metadaten-Extraktion (Auflösung inkl. MP4-90°/270°-Rotationsmatrix & 64-Bit-Flächenvergleich, Dauer mit `NaN`/`Inf`- & Overflow-Schutz, Seitenverhältnis).
  - `watcher.go`: Watch-Folder-Poller (`Run`/`ScanOnce`, per `scanMu` gegen parallele Scans serialisiert), prüft `WatchDir != StorageDir`, ignoriert Dotfiles, Symlinks & `.part`/`.tmp`/`.crdownload`, verifiziert `os.SameFile` gegen `Lstat`→`Open`-TOCTOU, wartet `SettleDelay` ab, verschiebt nach `processed/` bzw. `rejected/`.
  - `voiceover.go`: `ElevenLabsClient` mit Secret-Redaction, strikter Voice-ID-Regex (`^[A-Za-z0-9_-]{1,128}$`), deaktivierten HTTP-Redirects (`CheckRedirect` verhindert `xi-api-key`-Leak), Audio-`Content-Type`-Prüfung und atomarem MP3-Write (gibt `SKIPPED` zurück, wenn kein Key gesetzt ist).
  - `inbox.go`: Auto-Matching (Draft-/FlowPrompt-UUID & längste Kampagnen-Slugs zuerst im Dateinamen oder offene Drafts ohne Media), Per-Item-Locking (`lockItem`) gegen parallele `Assign`/`Process`/`Delete`-Races, Symlink-aufgelöste Path-Containment-Prüfung (`EvalSymlinks` + `Lstat`) beim Streaming/Löschen, Schutz gegen Bearbeitung von `PUBLISHING`/`PUBLISHED`-Drafts (auch bei bereits verknüpften Entwürfen), schlüssel-erhaltender JSONB-Merge in `platform_draft.media` (`{attachments, voiceover}` plus bestehende Sibling-Keys), plattformkonforme `#`-Hashtag-Normalisierung sowie saubere Pipeline-Reihenfolge (Attach vor asynchronem LLM-Caption-Trigger, idempotente Auto-Trigger `autoVoiceover`, `autoCaptions`, `autoQueue`).
- **HTTP-API & Sicherheit (`internal/web/`, `cmd/zenitcast/wire.go`)**:
  - `internal/web/handlers_flow_media.go` (+ `handlers_flow_media_test.go`) & `routes.go` & `respond.go`.
  - `internal/web/middleware.go`: `spaCSP` um `media-src 'self' blob:` erweitert; `limitBody` erlaubt für `POST /api/media/inbox/upload` das höhere Media-Limit (`MaxMediaUploadBytes`, Default 101 MiB).
  - `cmd/zenitcast/wire.go`: Verdrahtung von `FlowStudio`, `MediaInbox` inkl. optionalem Background-Watch-Folder-Loop (`media-inbox`).

## REST-API-Vertrag (für Frontend-Ebene `web/`)

### Google Flow Prompt-Studio
- `GET /api/flow/presets` (`anyUser`) → `{ platforms: PlatformPreset[], aspectRatios: PresetOption[], styles: PresetOption[], cameras: PresetOption[], lightings: PresetOption[], durationsSec: number[] }`
- `GET /api/flow/context-items?sourceId=<uuid>&limit=<1..200>` (`anyUser`) → `ContextFeedChoice[]` (`kind: "source_item"|"context_entry"`, `sourceId`, `sourceName`, `sourceType`, `sourceItemId?`, `contextEntryId?`, `title`, `summary`, `url?`, `publishedAt?`, `tags?`, `defaultCampaignId?`, `recommendedPlatform`, `recommendedAspectRatio`)
- `GET /api/flow/prompts?campaignId=<uuid>&targetPlatform=<str>&aspectRatio=<9:16|16:9|1:1>&limit=<1..200>` (`anyUser`) → `FlowPrompt[]`
- `POST /api/flow/prompts` (`editor`) → Body:
  ```json
  {
    "sourceId": "optional-uuid",
    "sourceItemId": "optional-uuid",
    "contextEntryId": "optional-string",
    "campaignId": "optional-uuid",
    "topic": "optional-string",
    "brief": "optional-string",
    "targetPlatform": "tiktok|instagram|youtube_shorts|linkedin|youtube|meta|discord|...",
    "aspectRatio": "9:16|16:9|1:1",
    "durationSec": 8,
    "stylePreset": "auto|cyber_gaming|datacenter_clean|product_showcase|community_vibe|cinematic_minimal",
    "cameraPreset": "auto|dolly_in|orbit|tracking_shot|aerial_reveal|macro_pan",
    "lightingPreset": "auto|neon_cyber|studio_clean|moody_datacenter|warm_creator",
    "sceneOverride": "optional",
    "cameraOverride": "optional",
    "lightingOverride": "optional",
    "styleOverride": "optional",
    "audioCueOverride": "optional",
    "includeAudio": true,
    "save": true
  }
  ```
  → `201 Created` (bzw. `200 OK` bei `save: false`) mit `FlowPrompt` (inkl. kopierfertigem `fullPrompt`, `voiceoverScript`, `suggestedHashtags`).
- `GET /api/flow/prompts/{id}` (`anyUser`) → `FlowPrompt`
- `DELETE /api/flow/prompts/{id}` (`editor`) → `204 No Content`

### Automatische Media-Inbox
- `GET /api/media/inbox/status` (`anyUser`) → `{ watchFolderEnabled, watchFolderDir?, maxFileBytes, supportedMimeTypes, elevenLabsConfigured, counts, total }`
- `GET /api/media/inbox?status=<...>&mediaKind=<video|image>&draftId=<uuid>&campaignId=<uuid>&limit=<1..500>` (`anyUser`) → `MediaInboxItem[]`
- `POST /api/media/inbox/upload` (`editor`, `multipart/form-data`):
  - Datei-Feld: `file` (oder `media`) — unterstützt MP4, WebM, PNG, JPG (Magic-Bytes geprüft).
  - Optionale Form-Felder: `draftId`, `campaignId`, `flowPromptId`, `targetPlatform`, `title`, `voiceId`, `autoMatch` (default `true`), `autoVoiceover` (`false`), `autoCaptions` (`false`), `autoQueue` (`false`).
  - Antworten: `201 Created` (`MediaInboxItem`), `409 duplicate_media` (Details enthalten `existingId`), `413 too_large`, `415 unsupported_media_type`, `422 invalid`.
- `POST /api/media/inbox/scan` (`editor`) → manueller Watch-Folder-Scan (`200 OK` mit `{ watchDir, ingested, duplicates, rejected, skipped }` oder `409 watch_folder_disabled`).
- `GET /api/media/inbox/{id}` (`anyUser`) → `MediaInboxItem` (mit `fileUrl`, optional `voiceoverUrl`, `triggers.{voiceover,captions,reviewQueue}`).
- `GET /api/media/inbox/{id}/file` (`anyUser`) → Streaming-Auslieferung inkl. `Accept-Ranges` (`http.ServeContent`).
- `GET /api/media/inbox/{id}/voiceover` (`anyUser`) → MP3-Audio-Stream (falls Voiceover generiert).
- `POST /api/media/inbox/{id}/assign` (`editor`) → Body `{ draftId?, campaignId?, flowPromptId?, targetPlatform?, title?, voiceId?, autoVoiceover?, autoCaptions?, autoQueue? }` → `200 OK` (`MediaInboxItem`).
- `POST /api/media/inbox/{id}/process` (`editor`) → Body `{ draftId?, campaignId?, flowPromptId?, targetPlatform?, title?, voiceId?, autoVoiceover?, autoCaptions?, autoQueue? }` → Direkt-Übergabe in den Publishing-Workflow (default `autoQueue: true`, erstellt bei Bedarf Idea/Post/Draft und überführt in `IN_REVIEW`) → `200 OK` (`MediaInboxItem`).
- `DELETE /api/media/inbox/{id}` (`editor`) → `204 No Content` (entfernt DB-Eintrag + gespeicherte Dateien).

## Verifikation
- `gofmt -l cmd/ internal/` → sauber (0 unformatierte Dateien)
- `go vet ./...` → bestanden
- `staticcheck ./...` (`2026.2.2`) → bestanden (0 Befunde)
- `go mod verify && go mod tidy -diff` → sauber
- `go test -race -count=1 ./...` → bestanden (alle Pakete grün, inkl. Parser-, Symlink-Escape-, Redirect-Schutz-, Per-Item-Concurrency-, Pipeline-Order-, RBAC-, Range-Streaming- & MaxBytes-Tests)
- `CGO_ENABLED=0 go build -trimpath ./cmd/zenitcast` → bestanden
- Secret-Literal-Scan über Gesamtdiff ab `origin/main` → keine hartcodierten Secrets oder secret-artigen Test-Literale
