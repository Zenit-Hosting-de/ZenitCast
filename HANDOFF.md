# ZenitCast Backend – Handoff (Ticket 3)

## Umgesetzte Änderungen

### 1. YouTube Shorts Connector (`internal/publish/youtube/`) & Scheduler-Integration
- **Domäne & Plattform-Defaults**: `domain.PlatformYouTube = "youtube"` in `internal/domain/domain.go`, Standardregeln für `youtube` in `defaults/config/platforms.json` (`enabled: false`, `maxLength: 5000`, Shorts-Hinweise) sowie Anzeigename `YouTube Shorts` in `internal/pipeline/prompt.go`.
- **Gemeinsame Publish-Erweiterungen**:
  - Optionales Interface `publish.TokenRefresher` (`RefreshToken(ctx, acc) (OAuthResult, error)`) in `internal/publish/publish.go`.
  - Abwärtskompatible Erweiterung von `publish.PostContent` in `internal/publish/content.go` um `Media json.RawMessage` und `ScheduledAt *time.Time`.
  - `publish.HTTP.DoStatus` in `internal/publish/httpclient.go` für Resumable-Upload-Zwischenstatus (`HTTP 308 Resume Incomplete`).
- **YouTube Shorts Connector** (`internal/publish/youtube/youtube.go`, `oauth.go`, `upload.go`):
  - Google OAuth2 mit PKCE S256, `access_type=offline`, `prompt=consent`, Scopes `youtube.upload` + `youtube.readonly`.
  - Automatischer Token-Refresh bei abgelaufenen/bald ablaufenden Tokens sowie einmaliger 401-Retry inkl. `OnRefresh`-Persistierung, `Reload`-Fallback und In-Memory-Rotations-Cache.
  - `CompleteOAuth` und `TestConnection` prüfen den Kanal über `GET /youtube/v3/channels?part=snippet&mine=true` und nutzen den Kanalnamen als `DisplayName`.
  - Resumable Video Upload (`POST /upload/youtube/v3/videos?uploadType=resumable&part=snippet,status` → `Location` → chunked `PUT` mit `Content-Range` und Resume-State über `publish.Attempt.State`): Titel (<= 100 Zeichen), Beschreibung (<= 5000 Zeichen, automatisches `#Shorts`-Tag), Sichtbarkeit (`public`|`unlisted`|`private`), automatisches `privacyStatus: "private"` + `status.publishAt` (RFC3339) bei zukünftigem `ScheduledAt`, Kategorie-ID/madeForKids-Defaults.
  - `Validate` prüft Text-/Titellänge, fehlendes Video sowie Shorts-Dauer (> 60 s) und 9:16-Seitenverhältnis.
  - `FetchMetrics` liest `GET /youtube/v3/videos?part=statistics&id={externalID}` (`viewCount` → `Impressions` mit `raw.impressions_metric = "views"`, `Likes`, `Comments`).
- **Verdrahtung & Scheduler**:
  - Registrierung in `internal/publish/connectors/connectors.go` und `cmd/zenitcast/wire.go` (`v.OAuthClient`, `v.OnRefresh`, `v.ResolveAccount`).
  - `internal/schedule/scheduler.go` & `schedule.go` reichen `d.Media` und `e.PlannedAt` in `publish.PostContent` weiter und führen vor `Publish` bei ablaufenden Tokens optionalen Pre-Publish-Refresh über `publish.TokenRefresher` inkl. Vault-Persistierung (`OnRefresh`) durch.
  - `internal/pipeline/validate.go` reicht `d.Media` an `publish.PostContent` weiter.

### 2. Auto-Untertitel-Pipeline (`internal/media/subtitles/` & API)
- Deterministische SRT- (`HH:MM:SS,mmm`) und WebVTT-Generierung (`HH:MM:SS.mmm`) in `internal/media/subtitles/subtitles.go` aus expliziten `[]Segment`-Timings oder automatisch aus Skripttext + Gesamtdauer/WPM (max. 42 Zeichen/Zeile, max. 2 Zeilen/Cue).
- Optionales `ffmpeg`-Burn-in in `internal/media/subtitles/burnin.go` über `exec.CommandContext` (keine Shell-Interpolation, konfigurierbarer `FFmpegBin`, 9:16-Styling-Presets `shorts`/`reels`/`tiktok` mit weißer Schrift, dunkler Box/Kontur und `MarginV`).
- **Graceful Fallback**: Fehlt `ffmpeg` (`LookPath`), schlägt `Service.Process` nicht fehl, sondern liefert `burnedIn: false`, `fallbackReason: "ffmpeg_not_found"`, `ffmpegAvailable: false` und das erzeugte SRT/VTT-Attachment.
- Endpunkt `POST /api/drafts/{id}/subtitles` (Rolle: `editor`) in `internal/web/routes.go` & `internal/web/handlers_subtitles.go` mit Fallback auf `draft.Text` und verlustfreiem Merge der Untertitel-Metadaten in `draft.Media`.

### 3. Performance-Feedback-Loop (`internal/store/`, `internal/analytics/`, `internal/pipeline/`, `internal/web/`)
- `Store.ListPerformanceSamples` in `internal/store/metrics.go` liefert veröffentlichte `publication`-Einträge im Zeitfenster inkl. `platform_draft`, `idea.title` und neuestem `metric_snapshot` (optional nach `platform` gefiltert).
- `internal/analytics/feedback.go` (`FeedbackAnalyzer` / `AnalyzePerformance`): Engagement-Score & Engagement-Rate, Aggregationen nach Plattform (`byPlatform`), deterministischem Hook-Muster (`byHookPattern`), Posting-Zeit (`byPostingTime`), Medienformat (`byMediaFormat`), `topPosts`, priorisierten deutschen `learnings` und längenbegrenztem `promptPreview`.
- Prompt-Injection in `internal/pipeline/prompt.go` (`PromptRequest.PerformanceLearnings` → `[Performance-Learnings]`-Abschnitt) und `internal/pipeline/pipeline.go` (`PerformanceFeedback`-Interface für Ideen, Drafts, Draft-Varianten und Rewrites mit Graceful Fallback), verdrahtet in `cmd/zenitcast/wire.go`.
- Endpunkt `GET /api/analytics/performance` (Rolle: `anyUser`, Query `days`, `platform`, `limit`) in `internal/web/routes.go` & `internal/web/handlers_analytics.go`.

## Verifikation
- `gofmt` auf alle geänderten/neuen Go-Dateien angewendet
- `go vet ./...` — grün (0 Warnungen)
- `go test -count=1 -race ./...` — alle Pakete grün (inkl. Unit- & HTTP-Tests für `youtube`, `subtitles` inkl. echtem `ffmpeg`-Burn-in und Fallback, `analytics`, `pipeline`, `schedule`, `web`, `connectors`, `publish`, `settings`)
- `go build ./...` — grün
- `web/` blieb vollständig unverändert.
