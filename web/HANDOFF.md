# Frontend Handoff – Multi-Modal Content-Pipeline & Review-UI (inkl. Ticket 1 Basis)

## Umgesetzte Änderungen (Ticket 2)
- **`src/app/core/models.ts`**: Typen für Multi-Modal-Drafts ergänzt (`AspectRatio`, `MediaPrompts`, `MediaAttachment`, `MediaError`, `DraftMedia`, `RegenerateMediaRequest`) sowie `PlatformDraft.media?: DraftMedia` und `DraftPatch.media?: DraftMedia` typisiert.
- **`src/app/core/api.ts`**: API-Client-Methoden für Entwurfs-Medien ergänzt (`regenerateDraftMedia`, `uploadDraftMedia` per `FormData`, `deleteDraftMedia`, `mediaAssetUrl`).
- **`src/app/core/format.ts`**: Plattform-Namen und Default-Limits für `tiktok` („TikTok“), `instagram` („Instagram“) und `youtube` („YouTube“), Seitenverhältnis-Konstanten (`ASPECT_RATIOS`, `ASPECT_RATIO_LABEL`) sowie `formatBytes`, `safeMediaUrl` und `withdrawsDraftApproval` ergänzt.
- **`src/app/pages/draft-media-panel.ts`**: Eigenständige Standalone-Komponente `DraftMediaPanel` auf Basis von Angular 22 Signals und `zenit-ui` implementiert:
  - Anzeige generierter Bilder (`<img>`), Videos (`<video controls playsinline>`) im passenden Seitenverhältnis-Rahmen (`9:16`, `4:5`, `1:1`, `16:9`) und Voiceover (`<audio controls>`) inkl. Provider-Badge, Dateigröße und Alt-Text.
  - Darstellung nicht-fataler `media.errors` als `<z-alert status="warning">`.
  - Bearbeitung von `aspectRatio`, `imagePrompt`, `videoPrompt` und `voiceoverScript` (Speichern über `PATCH /api/drafts/{id}` oder direkt beim Neu-Generieren).
  - Neu-Generierung für Bild, Video und Voiceover (inkl. optionaler Auswahl aktivierter MCP-Server aus `api.mcpServers()` nach Capability und gezieltem Asset-Ersatz über `replaceAssetId`).
  - Datei-Upload (`accept="image/*,video/*,audio/*"`) für neue Assets und gezielten Austausch bestehender Assets sowie Entfernen-Aktion (`deleteDraftMedia`), jeweils mit Bestätigungsdialog bei Freigabe-Entzug (`APPROVED`/`SCHEDULED`/`FAILED`).
  - Read-Only-Modus bei fehlender `EDITOR`-Rolle sowie Deaktivierung von Mutationen bei ungespeicherten Textänderungen (`dirty`).
- **`src/app/pages/review-editor.ts`**: `DraftMediaPanel` eingebunden und kompakte Medien-Vorschau im Vorschau-Panel ergänzt.
- **`src/styles.css`**: Token-basierte Layout- und Aspect-Ratio-Klassen für das Medien-Grid, die Vorschau-Streifen und die Asset-Rahmen ergänzt.
- **Tests**: `src/app/pages/draft-media-panel.spec.ts` neu angelegt; `src/app/core/api.spec.ts`, `src/app/core/format.spec.ts` und `src/app/pages/review-editor.spec.ts` erweitert.

## Verifikation
Ausgeführt in `web/`:
- `npm run lint` (`eslint "src/**/*.ts" && stylelint "src/**/*.css"`): bestanden
- `npm test` (`ng test --watch=false`): 38 Testdateien, 372 Tests bestanden
- `npm run build` (`ng build && node scripts/keep-dist.mjs`): bestanden
