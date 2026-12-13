# Handoff – Frontend (Ticket 3: YouTube Shorts, Auto-Untertitel & Performance-Feedback-Loop)

## Umgesetzte Änderungen (`web/`)
- **Core-Modelle, Formatierung & API (`src/app/core/`)**:
  - `format.ts`: `youtube: 'YouTube Shorts'` in `PLATFORM_NAMES` sowie `youtube: 5000` in `DEFAULT_LIMITS` ergänzt.
  - `models.ts`: Typen für Auto-Untertitel (`SubtitleSegment`, `SubtitleStyleOptions`, `GenerateSubtitlesRequest`, `SubtitleAttachment`, `SubtitleResult`) und Performance-Analytics (`PerformanceSummary`, `PlatformPerformance`, `HookPatternPerformance`, `PostingTimePerformance`, `MediaFormatPerformance`, `TopPerformancePost`, `PerformanceReport`) hinzugefügt.
  - `api.ts`: `generateDraftSubtitles(id, body)` (`POST /api/drafts/{id}/subtitles`) und `performanceReport(filter?, signal?)` (`GET /api/analytics/performance`) implementiert.
- **YouTube Shorts 1-Klick-Account-Wizard (`src/app/pages/`)**:
  - `account-setup.ts`: `youtube` (`needsClient: true`, Google-Cloud-/YouTube-Data-API-v3-Anleitung, Settings `visibility`, `autoShortsTag`, `categoryId`) ergänzt.
  - `accounts.ts` & `oauth-client-form.ts`: OAuth-Connect-Flow zu einem klaren 2-Schritt-Wizard ausgebaut (Schritt 1: Status `OAuth-App konfiguriert` vs. `OAuth-App fehlt` inkl. Direkt-Fokus auf das OAuth-Client-Formular und kopierbarer Redirect-URL; Schritt 2: 1-Klick-Button `Mit <Plattform> verbinden`). `e2e/accounts.spec.ts` an die neue Button-Beschriftung angepasst.
- **Auto-Untertitel-Panel im Review-Editor (`src/app/shared/draft-subtitles-panel.ts`, `src/app/pages/review-editor.ts`)**:
  - Kompaktes Panel „Auto-Untertitel (SRT / VTT)“ mit Format- (`srt`/`vtt`), Preset- (`shorts`/`reels`/`tiktok`), optionaler Ziel-Dauer- und `ffmpeg`-Burn-in-Toggle-Auswahl.
  - Ergebnisdarstellung mit Cue-Anzahl- und Status-Badge (`Eingebrannt` vs. Fallback-Hinweis bei `fallbackReason === 'ffmpeg_not_found'`), scrollbarer SRT/VTT-Vorschau sowie Kopieren- und Download-Buttons.
- **Performance-KPI-Ansicht (`src/app/pages/analytics.ts`, `src/app/app.routes.ts`, `src/app/layout/shell.ts`, `src/app/pages/overview.ts`)**:
  - Neue Standalone-Seite `/analytics` (`Performance · ZenitCast`) inkl. Sidebar-Eintrag „Performance“ unter „Inhalte“ und Teaser/Link auf der Übersichtsseite.
  - Zeitraum- (`7`, `30`, `90`, `365` Tage) und Plattform-Filter, KPI-Leiste, „Top-Learnings für künftige Prompts“ mit aufklappbarer `promptPreview` (`z-disclosure`), Plattform-Vergleich, Hook-Muster-Performance, beste Posting-Zeiten (`WEEKDAYS` + Uhrzeit), Medienformat-Performance und Top-Posts inkl. Empty-, Lade- und Fehlerzustand.

## Verifikation
- `cd web && npm run lint && npm test && npm run build`:
  - `eslint "src/**/*.ts" && stylelint "src/**/*.css"`: ohne Fehler/Warnungen grün.
  - `ng test --watch=false`: **37 Testdateien / 354 Tests bestanden** (ohne Konsole-/jsdom-Warnungen; u. a. `format.spec.ts`, `api.spec.ts`, `account-setup.spec.ts`, `oauth-client-form.spec.ts`, `accounts.spec.ts`, `review-editor.spec.ts`, `overview.spec.ts`, `analytics.spec.ts`).
  - `ng build && node scripts/keep-dist.mjs`: Production-Build ohne Fehler abgeschlossen.
- Zusätzliche Härtung in dieser Runde:
  - Null-Sicherheit in `analytics.ts` für optionale/leere Backend-Listen (`?? []`) inkl. Unit-Test.
  - Reaktives SRT/VTT-Format-Umschalten in `draft-subtitles-panel.ts` (Vorschau & Download passen sich dem gewählten Format an) sowie Clipboard-Feature-Guard in `draft-subtitles-panel.ts`, `accounts.ts` und `oauth-client-form.ts`.
  - Sauberer Anchor-Click-Stub im Download-Test (`review-editor.spec.ts`), sodass `ng test` ohne jsdom-Navigationswarnung durchläuft.
