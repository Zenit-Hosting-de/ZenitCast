# Handoff – Go Backend (Ticket 3: TikTok-Connector, Meta-Ausbau & Plattform-Health-Checks)

## Zusammenfassung der Änderungen

1. **Domain, Konfiguration & Media-Erweiterung**
   - `internal/domain/domain.go`: `PlatformTikTok = "tiktok"` ergänzt.
   - `internal/pipeline/prompt.go` & `defaults/config/platforms.json`: Plattform-Label (`"TikTok"`) und Default-Plattformregeln für `tiktok` ergänzt.
   - `internal/publish/content.go`: `PostContent` abwärtskompatibel um `Media []MediaItem` (`Kind` `image`/`video`/`audio`, `URL`, `LocalPath`, `Data`, `MimeType`, `AltText`, `CoverURL`) sowie `ParseMedia(json.RawMessage)` erweitert; in `internal/schedule/scheduler.go` und `internal/pipeline/validate.go` verdrahtet.

2. **Neuer TikTok-Connector (`internal/publish/tiktok/`)**
   - OAuth2 v2 mit PKCE (`S256`) & State (`/v2/auth/authorize/`, `/v2/oauth/token/`), automatischer & expliziter Token-Refresh inkl. `OnRefresh`-Callback.
   - Content Posting API:
     - Creator-Info-Abfrage (`/v2/post/publish/creator_info/query/`) inkl. Prüfung der erlaubten Privatsphäre-Level (`PUBLIC_TO_EVERYONE`, `MUTUAL_FOLLOW_FRIENDS`, `FOLLOWER_OF_CREATOR`, `SELF_ONLY`).
     - Video-Upload (`/v2/post/publish/video/init/`) via `PULL_FROM_URL` sowie `FILE_UPLOAD` (Chunked `PUT` mit `Content-Range` für `Data`/`LocalPath`).
     - Foto-Beiträge (`/v2/post/publish/content/init/`, `media_type: "PHOTO"`, `post_mode: "DIRECT_POST"`, 1–35 Bilder).
     - Status-Polling (`/v2/post/publish/status/fetch/`) mit `publish.Attempt`-State-Persistenz (`publishId`) zur sicheren Retry-Wiederaufnahme (`PUBLISH_COMPLETE`, `SEND_TO_USER_INBOX`, `PROCESSING_UPLOAD`, `PROCESSING_DOWNLOAD`, `FAILED`).
     - `tiktokTransport` + `mapAPIError`/`mapFailReason` für klare deutsche Fehlermeldungen zu allen TikTok-Fehlercodes.
   - `Capabilities()` (`DisplayName: "TikTok"`, `MaxLength: 2200`, `Media: true`, `MaxMedia: 35`, `Metrics: true`, `OAuth: true`, `Auth: publish.AuthOAuth`), `Validate`/`ValidateFor`, `FetchMetrics` (`/v2/video/query/`), `VerifyConnection` (`/v2/user/info/`), `TestConnection` & `RefreshToken`.
   - Registriert in `internal/publish/connectors/connectors.go` und `cmd/zenitcast/wire.go`.

3. **Ausbau von `internal/publish/meta/` (Instagram Reels, Video-Polling, Carousel & Long-Lived-Token-Refresh)**
   - Instagram-Capabilities auf `Media: true, MaxMedia: 10` erweitert; `Settings.ImageURL` bleibt vollständig abwärtskompatibel als Fallback.
   - **Instagram Reels**: `media_type=REELS`, `video_url`, `share_to_feed=true`, optional `cover_url`; erweitertes Video-Container-Polling (`VideoContainerPollInterval`, `VideoContainerPollAttempts`) und `resumeInstagram`-Wiederaufnahme über `igAttemptState`.
   - **Instagram Carousel** (2–10 gemischte Bilder/Videos): Child-Container (`is_carousel_item=true`, `image_url` bzw. `media_type=VIDEO` + `video_url`), Polling aller Video-Child-Container bis `FINISHED`, Parent-Container (`media_type=CAROUSEL`, `children=...`), Persistenz in `igAttemptState` und Publish via `media_publish`.
   - **Long-Lived-Token-Refresh**: `CompleteOAuth` speichert zusätzlich `UserAccessToken` und `UserTokenExpiresAt` in `meta.Credentials` (bestehende Konten mit nur `PageAccessToken` bleiben voll funktionsfähig). Automatischer Refresh vor Ablauf (7 Tage Puffer) sowie reaktiv bei `CodeAuth` (`fb_exchange_token` -> `/me/accounts` -> `OnRefresh`), verdrahtet mit `v.OnRefresh` in `cmd/zenitcast/wire.go`, plus explizites `RefreshToken(ctx, acc)`.

4. **Einheitliche `VerifyConnection()`- & `RefreshToken()`-Health-Checks (alle 8 Connectoren) & REST-API**
   - `internal/publish/publish.go` & `registry.go`: `VerifyResult`, `ConnectionVerifier`, `TokenRefresher`, `CodeRefreshUnsupported`, Paket- & Registry-Helper.
   - Alle 8 Connectoren (`meta`, `tiktok`, `linkedin`, `x`, `bluesky`, `mastodon`, `reddit`, `discord`) implementieren `ConnectionVerifier` und `TokenRefresher` konsistent (`TestConnection` delegiert jeweils an `VerifyConnection`).
   - REST-Endpunkte in `internal/web/routes.go` & `internal/web/handlers_accounts.go` (alle `admin` + Audit-Log):
     - `POST /api/accounts/{id}/test` (erweitert): `{ "ok", "message", "status", "accountName", "tokenExpiresAt", "canRefresh", "needsRefresh", "checkedAt" }`
     - `POST /api/accounts/{id}/refresh` (neu): `{ "ok", "refreshed", "message", "status", "tokenExpiresAt" }` (`404` bei unbekannter ID)
     - `POST /api/accounts/verify-all` (neu): `{ "results": [{ "accountId", "platform", "displayName", "ok", "status", "message", "accountName", "tokenExpiresAt", "canRefresh", "needsRefresh", "checkedAt" }] }` (nebenläufigkeitsbegrenzt auf 6 parallele Prüfungen).

## Verifikation

- `go vet ./...`: **grün**
- `go test -count=1 -race ./...`: **grün** (alle Pakete inkl. neuer Tests in `internal/publish/tiktok`, `internal/publish/meta`, `internal/publish/connectors`, `internal/publish` und `internal/web`)
- `go build ./...`: **grün**

*(Hinweis: PostgreSQL-Integrationstests in `internal/web` und `cmd/zenitcast` erfordern `ZENITCAST_TEST_DATABASE_URL`; alle Unit-Tests inkl. `TestRunAccountVerifyAndRefreshUnit` und `TestAllEightConnectorsVerifyAndRefresh` liefen vollständig ohne Skip.)*
