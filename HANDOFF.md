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

## Verifikation & Hardening-Nachbesserung (Fix-Loop 1)
- **YouTube Shorts Connector & HTTP-Download (`internal/publish/httpclient.go`, `internal/publish/youtube/`)**:
  - Streaming-Download (`publish.HTTP.Download`) in temporäre Datei statt 1-MiB-Trunkierung bei `videoUrl`, konfigurierbares `MaxVideoBytes` (Default 256 MiB) mit hartem Fehler bei Überschreitung.
  - Host-/Schema-Validierung für Resumable-Upload-`Location`-Header und gespeicherte `Attempt.State`-URLs (kein Bearer-Token-Leak an fremde Hosts oder HTTP-Downgrade).
  - Pfad-Eingrenzung (`AllowedMediaDir` via `ZENITCAST_DATA_DIR/media` in `cmd/zenitcast/wire.go`) inkl. Symlink-Auflösung, `..`-Blockierung und `IsRegular()`-Prüfung gegen beliebige lokale Dateizugriffe.
  - Korrektur bei `ScheduledAt`-Priorität (abgelaufenes `e.PlannedAt` überschattet künftiges `media.scheduledAt` nicht mehr), 401-Refresh umgeht Rotations-Cache bei identischem abgelehntem Access-Token, strikte `Content-Range`/`Range`- und `meta.Description`-Prüfung.
- **Auto-Untertitel-Pipeline (`internal/media/subtitles/`, `internal/web/handlers_subtitles.go`, `internal/web/server.go`)**:
  - Pfad-Eingrenzung (`AllowedDir` via `web.Options.MediaDir` = `ZENITCAST_DATA_DIR/media`) inkl. lexikalischer Vorabprüfung, Symlink-Auflösung für Ein- und Ausgabepfad, Verbot von In-Place-Überschreibung, `IsRegular()`-Prüfung und `ffmpeg -nostdin` + 2-Minuten-Timeout im HTTP-Handler.
  - Validierung negativer/NaN/Inf/übergroßer `durationSeconds`, chronologische Sortierung von `segments`, Bereinigung von `-->` im Cue-Text, Erhalt von Array-`draft.Media` unter `attachments` und Video-Pfad-Fallback aus `attachments`.
- **Performance-Feedback-Loop & Scheduler (`internal/store/metrics.go`, `internal/analytics/feedback.go`, `internal/pipeline/`, `internal/schedule/scheduler.go`)**:
  - Nil-Receiver-Schutz in `FeedbackAnalyzer.Analyze`, Korrektur der `How to ...`-Hook-Klassifizierung, Berücksichtigung von `platform_draft.link_url` für `text_link`, Case-insensitive Plattform-Filterung.
  - Prompt-Injection-Härtung für `[Performance-Learnings]` (einzeilige Sanierung von Beispiel-Hooks/Titeln, hash-getaggte Begrenzer `<<<LEARNINGS-...>>>` als reine Statistikdaten, 5-s-Timeout + Nil-Logger-Schutz).
  - Pre-Publish-Token-Refresh im Scheduler unterstützt sowohl `publish.TokenRefresher` als auch `RefreshCredentials` bestehender OAuth-Konnektoren.
- **Verifikation**:
  - `make fmt-check` & `make validate-json` — grün
  - `make lint` (`go vet ./...` + `staticcheck ./...`) — grün (0 Warnungen)
  - `go test -count=1 -race ./...` — alle Pakete grün (inkl. neuer Sicherheits- & Edge-Case-Tests)
  - `go build ./...` — grün
  - `web/` blieb vollständig unverändert.

## Weitere Härtung & Fehlerbehebung (Fix-Loop 2)
- **YouTube Shorts & HTTP-Download (`internal/publish/youtube/`, `internal/publish/httpclient.go`, `cmd/zenitcast/wire.go`)**:
  - Strikte Trennung lokaler Pfade vs. Remote-URLs (`videoSourceKind`): `videoUrl` liest niemals lokale Dateien und `videoPath` löst niemals ausgehende HTTP-Anfragen aus; `Validate` prüft ungültige `videoUrl` (`invalid-media`) und `Publish` erzwingt `MaxDescriptionLength` auch für `meta.Description`.
  - Lexikalische Pfad-Eingrenzung vor `EvalSymlinks` in `resolveLocalVideoPath` (kein Existenz-Orakel außerhalb `AllowedMediaDir`, unterstützt symlinked `AllowedMediaDir`), Fail-Closed-Default `resolveMediaDir` (`env.DefaultDataDir/media`) in `cmd/zenitcast/wire.go`.
  - Strikte `Range: bytes=0-<end>`-Prüfung bei 308-Antworten, Userinfo-Sperre in `validateUploadURL`, Tag-Sanierung (`<`/`>`) inkl. 500-Zeichen-Limit in `collectTags`, Array-`draft.Media`-Unterstützung sowie transiente Fehlerklassifikation bei Netzwerk-/EOF-Abbruch während `publish.HTTP.Download`.
- **Auto-Untertitel-Pipeline (`internal/media/subtitles/`, `internal/web/handlers_subtitles.go`)**:
  - Fix für symlinked `AllowedDir` in `resolveInputVideo`/`resolveOutputVideo` (Standard-Burn-in-Ausgabepfad funktionierte sonst nicht), lexikalische Vorabprüfung auch für Ausgabepfade, Schutz gegen bestehende Nicht-Datei-Ziele (`os.Lstat`), atomare Burn-in-Ausgabe via Temp-Datei + `os.Rename`.
  - Strikte `FontName`-Allowlist (`[A-Za-z0-9 _.-]`, max. 64 Zeichen) gegen FFmpeg/ASS-Filter-Injection; Grenzen für `WordsPerMinute` (`10..1000`) und `Segment.EndMs` (`<= MaxDurationMs`) gegen `int64`-Überlauf.
  - Array-`draft.Media`-Unterstützung in `extractDraftVideoPath` und saubere Durchreichung von `context.Canceled` in `mapSubtitlesError`.
- **Performance-Feedback-Loop (`internal/analytics/feedback.go`, `internal/store/metrics.go`, `internal/pipeline/prompt.go`)**:
  - Normalisierung von `Platform` in `Store.ListPerformanceSamples` und `AnalyzePerformance` (kein Case-Split in `byPlatform`), Schutz vor Überschreiben von `exampleHook` durch leere Posts, URL-Stripping vor `?`-Hook-Erkennung, Wortgrenzen-Regex für `#Shorts` (kein False-Positive bei `#shortstory`), Array-`draft.Media`-Erkennung und Control-Char-Bereinigung in `singleLine`.
- **Verifikation (Fix-Loop 2)**:
  - `make fmt-check` & `make validate-json` — grün
  - `make lint` (`go vet ./...` + `staticcheck ./...`) — grün (0 Warnungen)
  - `go test -count=1 -race ./...` — alle Pakete grün (inkl. realem `ffmpeg`-Burn-in und neuer Regressions-/Sicherheitstests)
  - `go build ./...` — grün
  - `web/` blieb vollständig unverändert.
