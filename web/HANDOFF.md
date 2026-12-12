# Frontend Handoff – Autonomer Publishing-Autopilot (Ticket 4)

## Umgesetzte Änderungen
- **`src/app/core/models.ts`**: TypeScript-Interfaces exakt nach `/api/autopilot/*`-Vertrag ergänzt (`PlatformHealthStatus`, `PlatformHealthItem`, `RetryQueueItem`, `FailedPublicationItem`, `RateLimitGateItem`, `TokenRefreshSummary`, `AutopilotSummary`, `AutopilotStatus`, `TokenRefreshItemResult`, `TokenRefreshRunResult`, `CrosspostRequest`, `CrosspostPlatformResult`, `CrosspostResult`, `RetryFailedResult`).
- **`src/app/core/api.ts`**: API-Client-Methoden ergänzt (`autopilotStatus`, `triggerTokenRefresh`, `startCrosspost`, `retryFailedPublications`).
- **`src/app/core/format.ts`**: `ACCOUNT_HEALTH`-Mapping (`connected`, `expiring`, `expired`, `error`) über `accountStatus` sowie Plattformname und Default-Zeichenlimit für `tiktok` („TikTok“) ergänzt.
- **`src/app/pages/autopilot.ts`**: Neue Standalone-Seite `AutopilotPage` unter `/autopilot` (eingebunden in `src/app/app.routes.ts` und Sidebar in `src/app/layout/shell.ts` unter „Betrieb“):
  - Status-Kopfzeile, Worker-/Scheduler-/Autopilot-Alerts, KPI-Metriken (`Worker & Scheduler`, `Konten gesund`, `Geplante Posts`, `Smart-Retries`, `Fehlgeschlagen`) und Aktualisieren-Button.
  - Plattform-Health & Token-Refresh Panel mit Token-Ablaufzeiten (relativ + absolut via `app-time`), Rate-Limit- und Fehler-Hinweisen sowie 1-Klick-Refresh pro Konto (`Token erneuern`) und global (`Fällige Tokens erneuern`) für Admins.
  - Fehlgeschlagene Veröffentlichungen mit 1-Klick-Retry pro Eintrag (`Erneut versuchen`) und Batch-Retry (`Alle erneut versuchen`) für Reviewer/Admins inkl. Loading-States, Links auf `/review/:draftId` und Toast-Feedback.
  - Smart-Retry- & Rate-Limit-Queue Panel mit Rate-Limit-Gates und Backoff-Versuchen (`attempt / maxAttempts`).
  - Multi-Plattform-Crossposting Schnellstart-Formular (für Redaktion/Admin) mit Plattform-Auswahl, sichtbaren Format-Hinweisen (`9:16 Video/Reel` für TikTok/Meta vs. `Feed-Post` für LinkedIn/X/Bluesky/…), Auto-Freigabe-/Auto-Scheduling-Optionen sowie Erfolgs-Feedback mit Links zu Freigabe, Ideen und Terminen.
- **`src/app/pages/overview.ts`**: Kompakte, fehlertolerant geladene Sektion „Plattform-Health & Autopilot“ mit Konten-Health-Badges, Hinweis auf ablaufende Tokens/aktive Retries, Link zu `/autopilot` und direktem 1-Klick-Retry fehlgeschlagener Veröffentlichungen integriert.
- **`e2e/mock-api.ts` & `e2e/pages.spec.ts`**: Mock-Handler für `GET /api/autopilot/status`, `POST /api/autopilot/token-refresh`, `POST /api/autopilot/crosspost` und `POST /api/autopilot/retry-failed` mit dynamischen Zeitstempeln relativ zu `Date.now()` ergänzt sowie `/autopilot` in die Page-Prüfung aufgenommen.
- **Tests**: `src/app/pages/autopilot.spec.ts` neu angelegt; `src/app/core/api.spec.ts`, `src/app/core/format.spec.ts` und `src/app/pages/overview.spec.ts` erweitert.

## Verifikation
Ausgeführt in `web/`:
- `npm run lint` (`eslint "src/**/*.ts" && stylelint "src/**/*.css"`): bestanden
- `npm test` (`ng test --watch=false`): 37 Testdateien, 351 Tests bestanden
- `npm run build` (`ng build && node scripts/keep-dist.mjs`): bestanden
- Hinweis zu E2E: `npm run e2e:build` erfolgreich, Playwright-Browser-Binary (`chromium_headless_shell`) ist in dieser Umgebung jedoch nicht installiert.
