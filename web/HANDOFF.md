# Frontend Handoff – MCP-Client & Media-Provider-Anbindung

## Umgesetzte Änderungen
- **`src/app/core/models.ts`**: TypeScript-Typen für `/api/mcp/*` ergänzt (`MCPTransport`, `MediaCapability`, `MCPToolMapping`, `MCPProviderPreset`, `MCPServerView`, `MCPServerInput`, `MCPServerPatch`, `MCPTool`, `MCPServerInfo`, `MCPTestResult`).
- **`src/app/core/api.ts`**: API-Client-Methoden ergänzt (`mcpPresets`, `mcpServers`, `mcpServer`, `createMcpServer`, `updateMcpServer`, `deleteMcpServer`, `testMcpServer`, `mcpServerTools`).
- **`src/app/core/format.ts`**: Deutsche Labels und Konstanten für Transports (`HTTP`, `SSE`, `Stdio`) und Media-Capabilities (`Bild`, `Video`, `Audio`) ergänzt.
- **`src/app/pages/mcp-server-dialog.ts`**: `McpServerDialog` zum Anlegen und Bearbeiten von MCP-Servern (aus Presets oder benutzerdefiniert) mit Angular Signal Forms, Validierung (Name, `http(s)://`-URL für `http`/`sse`, Befehl für `stdio`, Timeout > 0), Capabilities, Tool-Mapping (inkl. optionalem Abruf erkannter Tools), erweiterten Header-/Env-Einstellungen sowie sicherem API-Key-Handling (`type="password"`, kein Klartext-Pre-Fill, Ersetzen/Entfernen/Behalten).
- **`src/app/pages/settings-mcp.ts`**: `SettingsMcp` mit Preset-Schnellstartbereich (OpenArt, ElevenLabs, Custom MCP-Server), Übersicht konfigurierter Server, Aktivieren/Deaktivieren, Löschen mit Bestätigung sowie 1-Klick-Verbindungstest & Tool-Scan inkl. Live-Diagnose und 1-Klick-Tool-Zuweisung (`image` / `video` / `audio`).
- **`src/app/pages/settings.ts`**: Admin-Tab `<z-tab-panel value="mcp" label="MCP & Medien">` mit `<app-settings-mcp />` integriert.
- **`src/styles.css`**: Token-basierte Hilfsklassen `.app-split` und `.z-table td.app-wrap` ergänzt.
- **Tests**: `src/app/pages/settings-mcp.spec.ts` neu angelegt; `src/app/core/api.spec.ts` und `src/app/pages/settings.spec.ts` erweitert.

## Verifikation
Ausgeführt in `web/`:
- `npm run lint` (`eslint "src/**/*.ts" && stylelint "src/**/*.css"`): bestanden
- `npm test` (`ng test --watch=false`): 37 Testdateien, 356 Tests bestanden
- `npm run build` (`ng build && node scripts/keep-dist.mjs`): bestanden
