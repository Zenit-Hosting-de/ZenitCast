# Discord Bot & Rich Publishing

Mit der Discord-Bot-Integration verbindet ZenitCast deinen Discord-Server direkt über die offizielle **Discord REST API v10** — ohne WebSocket-Gateway, mandanten- und Kubernetes-tauglich (Multi-Replica-ready). Neben klassischen **Rich Embeds**, **Medien-Alt-Texten**, **CTA-Link-Buttons**, **Announcement-Auto-Crosspost**, **Forum-Threads mit Tags** und **Auto-Threads** liefert der Bot auch **Engagement-Metriken** für `/insights` und den Autopilot sowie optionale **`/zenitcast`-Slash-Commands** und **interaktive Team-Review-Karten** direkt in Discord.

> **Bestehende Webhook-Konten bleiben 100 % kompatibel:** Konten im Legacy-Modus (`mode: "webhook"`) funktionieren unverändert weiter. Du kannst Webhook- und Bot-Konten parallel betreiben.

- REST-API-Referenz: [API.md](API.md#discord-bot-and-interactions)
- Backend- & Vault-Details: [BACKEND_DATA_GUIDE.md](BACKEND_DATA_GUIDE.md#10-discord-bot-dual-mode--vault-scope-discordbot)
- Benutzerhandbuch: [USER_GUIDE.md](USER_GUIDE.md#discord)

---

## 3-Minuten-Quickstart

### 1. App im Discord Developer Portal anlegen

1. Öffne das [Discord Developer Portal](https://discord.com/developers/applications) und klicke auf **New Application**.
2. Kopiere unter **General Information** die **Application ID** (nur Ziffern) und — falls du Slash-Commands / Review-Buttons nutzen möchtest — den **Public Key** (64 Hex-Zeichen).
3. Öffne **Bot**, klicke ggf. auf **Reset Token** und kopiere den **Bot Token**. *(Es werden keine privilegierten Gateway-Intents benötigt, da ZenitCast kein WebSocket-Gateway öffnet.)*

### 2. Einmalig in ZenitCast eintragen & prüfen

1. Öffne als **Admin** in ZenitCast **Konten → Discord** — der Modus **Discord Bot (Empfohlen)** ist standardmäßig aktiv (der Legacy-Webhook ist weiterhin per Umschalter erreichbar).
2. Trage **Application ID** und **Bot Token** ein (optional bereits **Standard-Embed-Farbe** `#RRGGBB`, **Review-Server/Kanal** und **Allowlists**). Beispiel-Payload für `PUT /api/discord/bot/config`:

   ```json
   {
     "applicationId": "<APPLICATION_ID>",
     "botToken": "<YOUR_BOT_TOKEN>",
     "publicKey": "<64_HEX_PUBLIC_KEY>"
   }
   ```
3. Klicke auf **„Speichern & prüfen“**. ZenitCast verschlüsselt die Zugangsdaten sofort im Vault (`discord.bot`), führt eine automatische Live-Verifikation durch (`GET /users/@me` & `GET /users/@me/guilds`) und zeigt Bot-Name, Avatar und Server-Anzahl an.

### 3. Bot auf den Discord-Server einladen (1 Klick)

Klicke auf **„Bot auf Discord-Server einladen“**. ZenitCast generiert eine **Least-Privilege-OAuth2-Invite-URL** mit den Scopes `bot` und `applications.commands` sowie genau den benötigten Rechten (`permissions=309237771328`, ohne Administrator-Recht — Details siehe [Permissions-Matrix](#permissions-matrix)).

### 4. Kanäle auswählen & per 1 Klick verbinden

1. Wähle im Assistenten den gewünschten **Server**.
2. ZenitCast lädt alle unterstützten Kanäle (`#text`, `Announcement`, `Forum`) samt **Live-Berechtigungs-Badges** (`canSend`, `canEmbed`, `canAttachFiles`, `canCreateThreads`, `canCrosspost`) und verfügbaren Forum-Tags.
3. Markiere die Zielkanäle, lege optional pro Kanal Optionen fest (`useEmbed`, `autoCrosspost`, `autoThread`, `threadNameTemplate`, `forumTagIds`, `ctaLabel`) und klicke auf **Kanäle verbinden**.
4. Nutze die **Test-Nachricht** pro Kanal, um den Versand sofort live zu verifizieren. Direkt neben der gesendeten Test-Nachricht kannst du sie per 1 Klick auf **„Löschen“** wieder entfernen (`DELETE /api/discord/bot/channels/{channelId}/messages/{messageId}`).
5. Einstellungen bereits verbundener Bot-Konten lassen sich später jederzeit inline über **„Einstellungen“** direkt in der Konten-Tabelle anpassen (`PATCH /api/discord/bot/accounts/{id}`), ohne den Kanal neu zu verbinden.

### 5. Optional: Slash-Commands & Team-Review in Discord aktivieren

1. Trage unter **Konten → Discord → Discord Bot** den **Public Key** (64 Hex-Zeichen) ein und speichere.
2. Klicke auf **Slash-Commands synchronisieren** (global oder gezielt für einen Server — Guild-Sync ist sofort sichtbar, Global-Sync kann bei Discord bis zu ca. 1 Stunde dauern).
3. Kopiere deine öffentliche URL im [Discord Developer Portal](https://discord.com/developers/applications) unter **General Information → Interactions Endpoint URL**:

   ```text
   https://<dein-host>/api/discord/interactions
   ```

   Discord sendet sofort ein Ed25519-signiertes `PING`; ZenitCast prüft die Signatur und antwortet mit `PONG`.
4. Hinterlege **erlaubte Discord-Rollen-IDs** (`allowedDiscordRoleIds`) und/oder **User-IDs** (`allowedDiscordUserIds`) — **ohne Eintrag in mindestens einer Allowlist sind alle Schreibaktionen aus Discord sicherheitshalber blockiert.**

---

## Slash-Commands & Team-Review-Karten

ZenitCast registriert genau einen Top-Level-Befehl: **`/zenitcast`**. Alle Antworten auf Slash-Commands erfolgen **ephemeral** (nur für die aufrufende Person sichtbar) und mit `allowed_mentions: {"parse": []}`.

| Befehl | Funktion | Berechtigung |
|---|---|---|
| `/zenitcast status` | Zeigt offene Ideen, ausstehende Freigaben (`IN_REVIEW`-Anzahl), geplante Beiträge und Autopilot-Status | Lesezugriff (bei leerer Allowlist für Server-Mitglieder frei, sonst Allowlist) |
| `/zenitcast queue` | Zeigt bis zu **5** Entwürfe im Status `IN_REVIEW` samt direkten Studio-Links | Lesezugriff (wie `status`) |
| `/zenitcast next` | Zeigt die nächsten **5** geplanten Veröffentlichungen mit Discord-Zeitstempel (`<t:…:f>`) | Lesezugriff (wie `status`) |
| `/zenitcast idea thema:<text>` | Legt eine neue manuelle Content-Idee (`status: NEW`, max. 200 Zeichen) in ZenitCast an | **Allowlist zwingend erforderlich** (Audit: `discord.idea.create`) |
| `/zenitcast help` | Zeigt eine Kurzübersicht aller `/zenitcast`-Befehle | Lesezugriff (wie `status`) |

### Interaktive Review-Karten

Wenn ein **Review-Kanal** konfiguriert ist, sendet ZenitCast sowohl beim manuellen Einreichen eines Entwurfs (`POST /api/drafts/{id}/submit`) als auch **automatisch für Pipeline-generierte Entwürfe** (`pipeline.Options.OnDraftSubmitted` → `NotifyDraftReady`) **nicht-blockierend** eine Live-Review-Karte als Embed mit Buttons an diesen Kanal (Hintergrund-Goroutine, **10 s** Timeout, *Best-Effort*: Fehler werden geloggt, blockieren den Submit/Pipeline-Lauf nie und enthalten keinen Bot-Token). In den **Bot-Extras** kannst du die Zustellung vorab per **„Test-Review-Karte senden“** (`POST /api/discord/bot/review/test`) prüfen.

- **Freigeben** (`custom_id`: `zc_review:approve:<draftId>`) — genehmigt den Entwurf (Audit: `discord.draft.approve`), färbt die Karte grün (`#57F287`), ergänzt den Status-Badge und deaktiviert die Buttons.
- **Ablehnen** (`custom_id`: `zc_review:reject:<draftId>`) — lehnt den Entwurf ab (Audit: `discord.draft.reject`, Grund: `Abgelehnt über Discord von @<name>`), färbt die Karte rot (`#ED4245`) und deaktiviert die Buttons.
- **Im Studio öffnen** (Link-Button, sofern eine gültige `http`/`https`-Studio-URL vorhanden ist).

Beide Schreib-Buttons prüfen zwingend die konfigurierte Rollen-/User-Allowlist und protokollieren den Akteur als `discord:<userId>`.

---

## Rich Publishing Features

| Feature | Beschreibung |
|---|---|
| **Rich Embeds** | Strukturierte Karten mit Titel, Beschreibung, Zeitstempel, Footer und konfigurierbarer Farbe (`#RRGGBB`, Standard `#5865F2`). Deaktivierbar für reinen Nachrichtentext (`useEmbed: false`). |
| **Attachment-Alt-Texte** | Bis zu **10** Dateianhänge (Bilder, Video, Audio, je max. **25 MiB**) inkl. `description` (Alt-Text) direkt aus dem Medien-Studio. |
| **CTA-Link-Buttons** | Konfigurierbares Button-Label (`ctaLabel`) für einen Call-to-Action-Link-Button unter dem Beitrag. |
| **Announcement Auto-Crosspost** | Veröffentlicht Beiträge in Announcement-Kanälen automatisch für Follower-Server (`autoCrosspost: true`, benötigt `MANAGE_MESSAGES`). Best-Effort: Ein Crosspost-Fehler lässt einen bereits veröffentlichten Post nicht fehlschlagen. |
| **Forum-Threads mit Tags** | Erstellt in Forum-Kanälen (Typ `15`) automatisch einen neuen Forum-Post inkl. konfigurierten `forumTagIds` und Thread-Titel (`threadNameTemplate`). Ist keine Vorlage gesetzt, extrahiert ZenitCast automatisch einen bereinigten Titel (max. **100** Zeichen, ohne Markdown-Präfixe wie `#` oder Aufzählungszeichen) aus der ersten nicht-leeren Zeile des Beitragstexts. |
| **Auto-Thread** | Startet in Text- und Announcement-Kanälen optional direkt einen Diskussions-Thread an der veröffentlichten Nachricht (`autoThread: true`, konfigurierbares `threadNameTemplate`). |
| **Link-sicheres Kürzen** | Überschreitet reiner Text **2000** oder eine Embed-Beschreibung **4096** Zeichen (Runen), kürzt ZenitCast UTF-8-sicher und bewahrt einen nachgestellten `http(s)://`-Link, ohne URLs abzuschneiden. |
| **Engagement-Metriken** | Bot-Konten lesen für `/insights` und den Autopilot live **Reaktionen** (`likes`), **Thread-Antworten** (`comments`) sowie das **`crossposted`-Flag** (`MESSAGE_FLAG_CROSSPOSTED`, Bit `1 << 0`) aus. |
| **Automatische Medienauswahl** | Hat ein Entwurf noch kein fertiges ausgewähltes Medium, markiert ZenitCast den ersten Upload bzw. das erste abgeschlossene KI-Medium automatisch als `selected: true` (bei Google Flow startet der Keyframe mit `selected: false`, das Video mit `selected: true`). Veröffentlicht werden nur Medien mit `status: "ready"` und `selected: true`; sind fertige Medien vorhanden, ohne dass eines ausgewählt ist, zeigt die Discord-Vorschau eine Warnung (*„Medien noch nicht ausgewählt“*). |
| **Sofortveröffentlichung & Beitragslink** | `POST /api/drafts/{id}/schedule` akzeptiert `{"immediate": true}` (nicht mit `rrule` kombinierbar → `422 invalid`), legt einen einzelnen Termin für sofort an und weckt den Scheduler direkt. Nach der Veröffentlichung liefert `GET /api/drafts/{id}` den direkten Link im optionalen Feld `publishedUrl`. |

---

## Abwärtskompatibilität (Webhook vs. Bot)

| Eigenschaft | Legacy Webhook (`mode: "webhook"`) | Discord Bot (`mode: "bot"`) |
|---|---|---|
| Einrichtung | Webhook-URL pro Kanal | Einmalig zentraler Bot, 1-Klick-Kanalauswahl |
| Rich Embeds / CTA-Buttons | Basis | Vollständig (inkl. `ctaLabel`, `embedColor`) |
| Forum-Threads / Auto-Thread / Crosspost | Nein | Ja |
| Alt-Texte an Medien | Nein | Ja (bis 10 Anhänge, je 25 MiB) |
| Metriken (`/insights` & Autopilot) | Keine (keine HTTP-Abfrage) | Reaktionen, Thread-Antworten, `crossposted` |
| Slash-Commands & Review-Karten | Nein | Ja (via HTTP Interactions Endpoint) |
| Migration bestehender Konten nötig? | Nein — laufen unverändert weiter | Optional |

---

## Sicherheitsmodell

- **AES-256-GCM Vault (write-only):** `botToken` und `publicKey` liegen ausschließlich verschlüsselt im Vault unter Scope **`discord.bot`**, Name **`default`** (inkl. `secretAAD` und nahtloser Key-Rotation über `ZENITCAST_ENCRYPTION_KEY_OLD`). Sie werden **nie** in API-Antworten, Logs oder Audit-Einträgen ausgegeben; leere Felder beim `PUT /api/discord/bot/config` behalten den gespeicherten Wert.
- **Stateless HTTP Interactions (kein Gateway):** Kein offenes WebSocket, kein Session-State — direkt K8s- und Multi-Replica-ready.
  - **Ed25519-Signaturprüfung** über `X-Signature-Ed25519` und `X-Signature-Timestamp`.
  - **±5-Minuten-Replay-Window** (`MaxTimestampSkew = 5m`).
  - **256 KiB Body-Cap** (`MaxInteractionBodyBytes = 256 << 10`, sonst `413`).
  - **CSRF-Ausnahme** ausschließlich für die signierte Route `POST /api/discord/interactions` (sowie Login/Setup).
  - **IP-Rate-Limit:** `120` Anfragen/Min., Burst `30` (`429 rate_limited` + `Retry-After`).
- **Ausgehende Requests & Duplikatschutz:**
  - `netguard`-geschützter HTTP-Client (`publish.HTTP`) mit Timeouts, Antwortgrößen-Limit und Secret-Redaktion (`Bot [REDACTED]`).
  - **Discord-Host-Allowlist** (Standard-Basis-URL `https://discord.com/api/v10`).
  - **Snowflake-Validierung** (nur ASCII-Ziffern, max. 32 Zeichen) für alle IDs.
  - **Rate-Limit-Backoff:** Beachtet `Retry-After` (max. `2` Inline-Retries bis `10 s`). **Kein blindes Retry auf nicht-idempotente `POST`-Aufrufe**: `publish.AttemptGuard` speichert `sentAt` vor dem Versand und bricht unsichere Wiederholungen mit `CodeUncertain` ab.
- **`allowed_mentions` Safety Guard:** Standardmäßig wird immer `{"parse": []}` gesendet, damit Beiträge oder Nutzereingaben niemals versehentlich `@everyone`, `@here` oder Rollen pingen (`allowEveryoneMentions: false`). Nur ein explizites `allowEveryoneMentions: true` erlaubt `{"parse": ["everyone"]}` — und ausschließlich beim Publishing (Slash-Command-Antworten, Review-Karten und Test-Nachrichten senden **immer** `{"parse": []}`).
- **RBAC & Allowlist (Server vs. DM):**
  - **Admin-only:** Konfiguration speichern/löschen, Verbindungstest, Server-/Kanallisten, Kanäle verbinden, Inline-Einstellungen von Bot-Konten (`PATCH /api/discord/bot/accounts/{id}`), Command-Sync, Test-Nachricht senden/löschen (`DELETE /api/discord/bot/channels/{channelId}/messages/{messageId}`), Test-Review-Karte (`POST /api/discord/bot/review/test`).
  - **`anyUser` (read-only):** `GET /api/discord/bot/status` (liefert niemals Secrets).
  - **Server vs. DM:** Ist `reviewGuildId` gesetzt, werden Server-Interaktionen aus anderen Servern abgelehnt. In **Direktnachrichten (DM, leere `guild_id`)** werden `member.roles` ignoriert, sodass manipulierte Rollen-Arrays keine Rechte eskalieren können; es zählt ausschließlich `allowedDiscordUserIds`.
  - **Discord-Schreibaktionen (`/zenitcast idea`, Review-Buttons):** Explizite Allowlist (`allowedDiscordRoleIds` / `allowedDiscordUserIds`). **Eine leere Allowlist blockiert alle Schreibaktionen** (Leseaktionen sind bei leerer Allowlist frei und sonst auf dieselbe Allowlist beschränkt).
- **Audit-Log:** Konfigurationsänderungen (`discord.bot.config`, `discord.bot.delete`), Command-Sync (`discord.commands.sync`), Kanal-Verknüpfung (`account.create` mit `method: "bot"`), Inline-Einstellungen (`account.settings.update`), Test-Nachricht löschen (`discord.channel.test_message_delete`), Test-Review-Karte (`discord.review.test`) sowie Discord-Aktionen (`discord.idea.create`, `discord.draft.approve`, `discord.draft.reject`) werden vollständig protokolliert.

---

## Permissions-Matrix

Die von `BuildInviteURL` erzeugte Least-Privilege-Invite-URL (`scope=bot%20applications.commands`) nutzt folgende Bitflags:

| Berechtigung | Bit | Wert | Zweck |
|---|---|---|---|
| `ADD_REACTIONS` | `1 << 6` | `64` | Reaktionen / Interaktionen |
| `VIEW_CHANNEL` | `1 << 10` | `1024` | Kanal sehen (Pflichtbasis für alle anderen Rechte) |
| `SEND_MESSAGES` | `1 << 11` | `2048` | Nachrichten senden (in **Forum-Kanälen**: neue Posts/Threads erstellen) |
| `MANAGE_MESSAGES` | `1 << 13` | `8192` | Announcement Auto-Crosspost *(nur mit `includeCrosspost: true`)* |
| `EMBED_LINKS` | `1 << 14` | `16384` | Rich Embeds anzeigen |
| `ATTACH_FILES` | `1 << 15` | `32768` | Medienanhänge hochladen (bis 25 MiB) |
| `READ_MESSAGE_HISTORY` | `1 << 16` | `65536` | Metriken / Nachrichten lesen |
| `CREATE_PUBLIC_THREADS` | `1 << 35` | `34359738368` | Auto-Threads in Text-/Announcement-Kanälen |
| `SEND_MESSAGES_IN_THREADS` | `1 << 38` | `274877906944` | In Threads schreiben |

- **Gesamt-Bitmask mit Crosspost:** `309237771328` *(Standard in `GET /api/discord/bot/status`)*
- **Gesamt-Bitmask ohne Crosspost:** `309237763136`

ZenitCast berechnet die effektiven Kanalrechte exakt in Discords Auflösungsreihenfolge (Basisrollen → `@everyone`-Overwrite → kombinierte Rollen-Overwrites → Bot-User-Overwrite; `ADMINISTRATOR` überschreibt alles) und zeigt fehlende Rechte direkt als Badges an.

---

## Troubleshooting

### Fehlende Kanal-Rechte

- **`canSend: false` / alle Badges aus:** Dem Bot fehlt `VIEW_CHANNEL` in diesem Kanal oder einer übergeordneten Kategorie (prüfe Kanal-Overwrites).
- **Forum-Kanal meldet fehlendes `SEND_MESSAGES`:** Discord steuert das Erstellen neuer Forum-Beiträge über `SEND_MESSAGES` statt `CREATE_PUBLIC_THREADS`.
- **Auto-Thread funktioniert nicht (`canCreateThreads: false`):** In Text-/Announcement-Kanälen müssen **beide** Rechte `CREATE_PUBLIC_THREADS` **und** `SEND_MESSAGES_IN_THREADS` gesetzt sein.
- **Auto-Crosspost wird übersprungen (`canCrosspost: false`):** Nur bei `announcement`-Kanälen (Typ `5`) und nur mit dem Recht `MANAGE_MESSAGES` (`1 << 13`).
- **Tipp:** Prüfe nach Änderungen an Rollen oder Overwrites in ZenitCast die Kanalliste erneut oder sende eine Test-Nachricht über den Kanal-Assistenten.

### `401` bei `POST /api/discord/interactions`

- **Falscher `Public Key`:** Prüfe, ob der 64-stellige Hex-Wert exakt dem **Public Key** (nicht Bot-Token oder Client-Secret) aus dem Developer Portal entspricht.
- **Uhrzeit-Drift (`> ±5 Minuten`):** Synchronisiere die Systemzeit des Hosts/Nodes per NTP.
- **Reverse Proxy verändert den Body:** `X-Signature-Ed25519` wird über `<timestamp><rawBody>` geprüft. Stelle sicher, dass dein Proxy/WAF den JSON-Request-Body unverändert weiterleitet und die Header `X-Signature-Ed25519` sowie `X-Signature-Timestamp` durchreicht.
- **`503` statt `401`:** Es ist noch kein `publicKey` im Vault gespeichert oder der Interactions-Service ist auf dieser Instanz nicht aktiv.

### Crosspost-Limit

- Discord begrenzt Crossposting auf **maximal 10 veröffentlichte Announcement-Nachrichten pro Stunde und Kanal**.
- Ist das Limit erreicht, führt ZenitCast den Post trotzdem als `PUBLISHED` — das Crossposting ist bewusst als *Best-Effort*-Follow-up umgesetzt, damit keine bereits gesendete Nachricht als fehlgeschlagen markiert oder doppelt gepostet wird. Bei Bedarf kannst du die Nachricht direkt in Discord nachveröffentlichen.

### Schreibaktionen aus Discord werden abgelehnt

- Meldung *„Schreibaktionen über Discord sind deaktiviert, solange keine erlaubten Rollen oder Benutzer konfiguriert sind.“* → Trage unter **Konten → Discord → Discord Bot** mindestens eine gültige **Discord-Rollen-ID** oder **User-ID** (Snowflake, nur Ziffern) ein.

### Fehlende Mediendatei (`404`)

- Fehlt die zugehörige Datei im Storage (`os.ErrNotExist`), antwortet `GET /api/media/{id}` mit **`404 not_found`** (*„Die Mediendatei ist nicht mehr verfügbar.“*). Lade das Medium bei Bedarf neu hoch oder generiere es erneut, bevor du den Entwurf einplanst.

### Unklare Zustellung (`uncertain`)

- Antwortet Discord nach einem `POST` nicht mehr rechtzeitig, sendet ZenitCast **nicht** automatisch erneut, um Duplikate zu vermeiden. Der Termin landet auf `FAILED` mit `uncertain`. Prüfe den Zielkanal und klicke nur auf **Erneut versuchen**, wenn der Beitrag tatsächlich fehlt.
