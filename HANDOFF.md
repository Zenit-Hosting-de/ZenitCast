# Frontend Handoff – Ticket 4 (Zenit-Hosting Feed Auto-Sync, Kampagnen-Templates & E2E-Hardening)

## Umgesetzte Änderungen

1. **API-Modelle & Client (`web/src/app/core/models.ts`, `web/src/app/core/api.ts`, `web/src/app/core/format.ts`, `web/src/app/core/schema-form.ts`)**
   - `SourceSyncHealthStatus`, `SourceSyncHealth` und `Source.syncHealth?: SourceSyncHealth` ergänzt (`syncHealth` in `SourceInput` ausgelassen).
   - Neue Typen: `CampaignTemplate`, `CreateCampaignFromTemplateRequest`, `CampaignSuggestionStatus`, `CampaignSuggestion`, `AcceptCampaignSuggestionRequest`, `AcceptCampaignSuggestionResult`.
   - Neue `Api`-Methoden: `campaignTemplates`, `createCampaignFromTemplate`, `campaignSuggestions`, `acceptCampaignSuggestion`, `dismissCampaignSuggestion`.
   - `SOURCE_SYNC_HEALTH`-Statuszuordnung in `format.ts` (`healthy`, `degraded`, `error`, `idle`).
   - `schema-form.ts` um `format?: string` (`uri`/`url`) und robuste Validierung/Serialisierung optionaler `fallbackRssUrl`- und `autoSuggestCampaigns`-Felder erweitert.

2. **Kampagnen-Templates & Feed-Vorschläge (`web/src/app/pages/campaigns.ts`, `web/src/styles.css`)**
   - Panel **Zenit-Hosting Kampagnen-Templates** für alle 5 Templates (`GameServer-Launch`, `Promo/Rabatt`, `Feature-Release`, `Tech-Tipp`, `Status/Uptime-Highlight`) mit Fallback-Definitionen bei Lade-/Serverfehler, Null-Safety gegen Go-JSON-`null`-Slices (`hashtags`, `recommendedPlatforms`, `tags`, `campaigns`) sowie Duplikat-sicheren `@for`-Trackings (`$index`) und Umbruchschutz (`.app-card`).
   - `CampaignDialog` unterstützt Vorbefüllung aus einem Template (Name, normalisierter Slug aus `slugPrefix`, Beschreibung inkl. Prompt-Hinweis & Hashtags, Zeitraum aus `defaultDurationDays`) sowie `createCampaignFromTemplate` inkl. strukturierter und Plain-409-Slug-Konflikt- sowie Fehlerbehandlung.
   - Panel **Kampagnen-Vorschläge aus dem Hosting-Feed** (`PENDING`) mit `suggestedName`, `templateName`-Badge, `reason`, `tags` und RBAC-geschützten Aktionen **Übernehmen** (`acceptCampaignSuggestion`) und **Verwerfen** (`dismissCampaignSuggestion`) inkl. aktionsspezifischem Ladezustand.

3. **Quellen Sync-Health & Zenit-Hosting-Preset (`web/src/app/pages/sources.ts`)**
   - `syncHealth`-Badges (`Gesund`, `RSS-Fallback aktiv`, `Fehler (N×)`, `Wartet`, zusätzliches `RSS-Fallback`-Badge bei `usingFallback` außerhalb von `degraded`) und kompakte Sync-/Fallback-/Deduplizierungs-Kennzahlen (inkl. Singular `1 Sync` und Ausblenden von `0 ms` im Leerlauf) in der Quellen-Tabelle sowie Detail-Block **Sync-Health** bei ausgewählter Quelle; `platforms()` null-sicher gehärtet.
   - Im `SourceDialog` beim Neuanlegen Schnellvorlage **Vorlage: Zenit-Hosting Kontext-Feed** (Typ `context`, 15 Min. Abrufintervall, `autoGenerateIdeas: true`, `autoSuggestCampaigns: true`, Platzhalter für `url` und `fallbackRssUrl`), reaktives `types`-Signal sowie Fallback-Schema für `context`.

4. **Mock-API & Tests (`web/e2e/mock-api.ts`, Unit-Tests & Playwright-E2E)**
   - `mock-api.ts` um Kampagnen-CRUD, `/campaigns/templates`, `/campaigns/from-template` (inkl. `suggestionId`-Verknüpfung), `/campaigns/suggestions` (`accept` und `dismiss` inkl. URL-Decoding & Status-Guard), `fallbackRssUrl`/`autoSuggestCampaigns` im `context`-Schema sowie `syncHealth` (inkl. Erhalt bei `PATCH /sources/:id`) ergänzt.
   - Unit-Tests in `api.spec.ts`, `schema-form.spec.ts`, `campaigns.spec.ts`, `sources.spec.ts` sowie Playwright-E2E-Tests in `e2e/campaigns.spec.ts` und `e2e/sources.spec.ts` ergänzt.

## Verifikation

- `cd web && npm run lint`: grün (ESLint & Stylelint ohne Fehler)
- `cd web && npm test`: 36 Test-Dateien, 356 Tests bestanden
- `cd web && npm run build`: Produktions-Build erfolgreich
- `cd web && E2E_CHROMIUM=... npm run e2e -- --workers=4`: 74 Playwright-E2E-Tests (inkl. axe WCAG-2.2 & Mobile-Viewport-Checks) bestanden, 2 Screenshot-Tests planmäßig übersprungen
