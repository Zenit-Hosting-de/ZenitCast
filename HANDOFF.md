# Handoff – Backend (MCP-Client & Media-Provider)

## Umgesetzte Änderungen
1. **`internal/mcpclient/`**:
   - JSON-RPC 2.0 MCP-Client (`client.go`, `types.go`) mit Methoden `Initialize` (`initialize` + `notifications/initialized`), `ListTools` (inkl. `nextCursor`-Pagination), `CallTool` (`content`, `isError`, `structuredContent`), `Probe` und `TestConnection`.
   - `StdioTransport` (`transport_stdio.go`): Subprozess via `exec.CommandContext` ohne Shell-Interpolation, zeilenbasiertes JSON-RPC, begrenzter stderr-Tail-Puffer, sauberes Shutdown.
   - `HTTPTransport` (`transport_http.go`): Streamable HTTP POST JSON-RPC 2.0 mit Unterstützung für `application/json` und `text/event-stream` (SSE), Custom-Headers, `Mcp-Session-Id`-Weitergabe und SSRF-Schutz über `internal/netguard` (`AllowLocalhost` / injizierbarer `*http.Client` für Tests).
   - Secret-Redaction (`redact.go`): `Redactor` und `RedactSecrets` maskieren API-Keys, Bearer-Tokens, Auth-Header und Secret-Env-Werte zuverlässig in Fehlern, stderr-Snippets und Probe-Ausgaben.
   - Konfigurierbare Timeouts (`DefaultHandshakeTimeout = 15s`, `DefaultCallTimeout = 60s`).

2. **`internal/media/`**:
   - Provider-Abstraktion (`Provider`-Interface, `Registry`, Capabilities `image`/`video`/`audio`, `GenerateRequest`, `GenerateResult`, `Asset`).
   - Built-in Presets (`presets.go`): `openart`, `elevenlabs`, `custom` inkl. `DefaultPresets()` und `PresetRegistry`.
   - `MCPProvider` (`mcp_provider.go`): Secret-Injektion (HTTP-Header bzw. Stdio-Env), Tool-Aufruf über `toolMapping`, Verarbeitung von Inline-Base64, Resource-Blobs und `netguard`-geschützten Download-URLs.
   - `AssetStore` & `LocalAssetStore` (`storage.go`): Path-Traversal-Schutz, `MaxAssetBytes`-Limit (Default 50 MiB), MIME-/Extension-Allowlist, atomare Speicherung mit Metadaten-Sidecar (`Save`, `Get`, `Open`, `Delete`, `List`).

3. **Settings, Vault, Audit & Wiring**:
   - Neues Konfigurationsdokument `domain.ConfigMedia = "media"` / `settings.KeyMedia = "media"` in `settings.Keys()`, `defaults/config/media.json`, `defaults/schemas/config/media.schema.json`, Accessor `Settings.Media() MediaConfig` sowie semantische Validierung (u. a. `ZENITCAST_ALLOW_CUSTOM_COMMANDS`-Pflicht für `stdio`).
   - Vault (`internal/web/vault.go`): Neuer Scope `ScopeMCPAPIKey = "mcp.apikey"` mit `PutMCPAPIKey`, `MCPAPIKey`, `DeleteMCPAPIKey`, `MCPServersWithAPIKey`. Klartext-API-Keys werden niemals in Settings, HTTP-Antworten oder Audit-Logs gespeichert/ausgegeben.
   - Audit-Aktionen (`internal/audit/audit.go`): `mcp.server.create`, `mcp.server.update`, `mcp.server.delete`, `mcp.server.test` (`TargetMCPServer`).
   - Verdrahtung in `internal/web/server.go`, `internal/web/routes.go`, `internal/web/handlers_mcp.go` und `cmd/zenitcast/wire.go`.

4. **REST-API-Contract (`/api/mcp/*`)**:
   - `GET /api/mcp/presets` (`anyUser`)
   - `GET /api/mcp/servers` (`anyUser`)
   - `GET /api/mcp/servers/{id}` (`anyUser`)
   - `POST /api/mcp/servers` (`admin`) -> 201 `MCPServerView`
   - `PATCH /api/mcp/servers/{id}` (`admin`) -> 200 `MCPServerView`
   - `DELETE /api/mcp/servers/{id}` (`admin`) -> 204
   - `POST /api/mcp/servers/{id}/test` (`admin`) -> 200 `ProbeResult` (secret-redigiert)
   - `GET /api/mcp/servers/{id}/tools` (`admin`) -> 200 `Tool[]`

## Verifikation
- `go vet ./... && go test -count=1 -race ./...`: **PASS** (alle Pakete grün, race-frei; PostgreSQL-Integrationstests automatisch übersprungen da `ZENITCAST_TEST_DATABASE_URL` nicht gesetzt, alle neuen MCP-/Media-/Settings-/Handler-Unit-Tests inkl. AES-GCM-Verschlüsselung & RBAC liefen vollständig durch).
- `go build -o /dev/null ./cmd/zenitcast`: **PASS**.
