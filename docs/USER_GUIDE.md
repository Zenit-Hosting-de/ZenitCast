# ZenitCast – Benutzerhandbuch

Dieses Handbuch führt dich durch die tägliche Arbeit mit ZenitCast: von der Ersteinrichtung über Quellen, Ideen und
Entwürfe bis zur Veröffentlichung und Auswertung. Installation und Betrieb (Compose, Kubernetes, Backups) stehen in
[DEPLOYMENT.md](DEPLOYMENT.md), die REST-Schnittstelle in [API.md](API.md), rechtliche Hinweise in [LEGAL.md](LEGAL.md).

Funktionen, die noch nicht fertig sind, sind mit **(geplant)** markiert.

## Inhalt

1. [Erster Start mit dem Setup-Key](#1-erster-start-mit-dem-setup-key)
2. [Benutzer und Rollen](#2-benutzer-und-rollen)
3. [LLM-CLIs installieren und anmelden](#3-llm-clis-installieren-und-anmelden)
4. [Markenstimme und Einstellungen](#4-markenstimme-und-einstellungen)
5. [Quellen](#5-quellen)
6. [Von der Idee zum Entwurf](#6-von-der-idee-zum-entwurf)
   - [Medien-Studio (Bild, Video & optionales Audio)](#medien-studio-und-medien-ki)
   - [Perfekte Reels (Timing, Untertitel, Studio-Polish & Musikbett)](#perfekte-reels-timing-untertitel-studio-polish-und-musikbett)
   - [Stil & Autonomie (`/studio`)](#stil-und-autonomie-studio)
7. [Freigabe](#7-freigabe)
8. [Planen: Zeitslots und Wiederholungen](#8-planen-zeitslots-und-wiederholungen)
9. [Veröffentlichen](#9-veröffentlichen)
10. [Plattformen verbinden](#10-plattformen-verbinden)
11. [Kampagnen und UTM-Links](#11-kampagnen-und-utm-links)
12. [Übersicht und Kennzahlen](#12-übersicht-und-kennzahlen)
    - [Event-Radar](#event-radar)
    - [Insights & Autopilot (`/insights`)](#insights--autopilot-insights)
13. [Interaktive Community & Engagement](#13-interaktive-community--engagement)
14. [Fehlerbehebung](#14-fehlerbehebung)

---

## 1. Erster Start mit dem Setup-Key

Solange es keinen Benutzer gibt, ist die Instanz im **Setup-Modus**: Nur `/setup` ist erreichbar.

1. Hol dir den Setup-Key:
   - **Installationsskript:** `setup.sh` (Compose) und `install.sh` (Kubernetes) zeigen ihn am Ende an.
   - **Helm/Kubernetes:** Er steht im Secret, Schlüssel `setup-key`:
     ```sh
     kubectl -n zenitcast get secret zenitcast -o jsonpath='{.data.setup-key}' | base64 -d; echo
     ```
   - **Compose:** Er steht in der `.env` als `ZENITCAST_SETUP_KEY` (`grep ZENITCAST_SETUP_KEY .env`).
   - Ist kein Key gesetzt, hat die App beim Start einen zufälligen Key erzeugt und **einmalig** ins Log geschrieben
     (Feld `setupKey`):
     ```sh
     docker compose logs app | grep -i "setup key"
     ```

   Kopier den Key ohne Leerzeichen; Groß- und Kleinschreibung zählt. Die Setup-Seite zeigt unter **Wo finde ich den
   Setup-Key?** dieselben Befehle.
2. Öffne die Adresse aus `ZENITCAST_PUBLIC_URL` (z. B. <http://localhost:8080>). Du landest automatisch auf `/setup`.
3. Gib den Key ein und lege das erste **Admin-Konto** an (Benutzername, Anzeigename, Passwort).
4. Danach ist der Setup-Modus dauerhaft beendet. Der Key ist ab jetzt wertlos, auch wenn die Variable gesetzt bleibt.

Ist der Key falsch oder hast du zu oft probiert, bleibt die Seite beim Schritt mit dem Key. Fehler bei Benutzername
oder Passwort stehen direkt am Feld. Hat inzwischen jemand anderes das Setup abgeschlossen, leitet dich die Seite zur
Anmeldung weiter.

Alle Admin-Zugänge verloren? Setz im App-Container ein neues Passwort:

```sh
zenitcast admin reset --user <name>
```

Mit `--password-stdin` liest der Befehl das neue Passwort von der Standardeingabe, etwa in Skripten. Alle
Sitzungen dieses Benutzers werden dabei beendet.

## 2. Benutzer und Rollen

Unter **Einstellungen** legt ein Admin weitere Benutzer an, ändert Rollen, setzt Passwörter zurück oder deaktiviert
Konten.

| Rolle | Darf |
|---|---|
| **Admin** | alles: Benutzer, Konfiguration, LLM-CLIs, Plattform-Konten, Quellen, Zeitslots, Audit-Log |
| **Editor** | Ideen anlegen und annehmen, Entwürfe bearbeiten, neu erzeugen und zur Freigabe einreichen, Kampagnen pflegen, Quellen manuell abrufen |
| **Reviewer** | Entwürfe freigeben oder ablehnen, planen, Termine verschieben, fehlgeschlagene Veröffentlichungen erneut anstoßen |

Lesen dürfen alle angemeldeten Benutzer. Die genaue Zuordnung pro Endpunkt steht in [API.md](API.md).

Tipp: Gib dir selbst als Admin nicht automatisch jede Arbeit. Trenn Schreiben (Editor) und Freigeben (Reviewer), dann
gilt wirklich das Vier-Augen-Prinzip.

Anmeldung per OIDC/SSO ist **(geplant)**.

**Eigenes Passwort ändern:** Unter **Einstellungen → Mein Konto** klickst du auf **Passwort ändern** und gibst dein
aktuelles Passwort und zweimal das neue ein (mindestens 12 Zeichen). Danach bleibst du angemeldet, alle anderen
Sitzungen deines Kontos werden abgemeldet („Passwort geändert. Andere Sitzungen wurden abgemeldet.“). Ein falsches
aktuelles Passwort meldet „Das aktuelle Passwort stimmt nicht.“; zu viele Fehlversuche sperren wie bei der Anmeldung
eine Weile. Das geht in jeder Rolle: Editoren und Reviewer sehen unter **Einstellungen** nur **Mein Konto**.

**Sitzungen:** Eine Anmeldung verlängert sich, solange du ZenitCast nutzt (nach 7 Tagen ohne Nutzung läuft sie ab),
endet aber spätestens 30 Tage nach der Anmeldung. Danach meldest du dich neu an.

## 3. LLM-CLIs installieren und anmelden

ZenitCast schreibt Texte nicht selbst, sondern ruft **Agent-CLIs** auf, die mit deinem eigenen Konto beim Anbieter
angemeldet sind. Das Image enthält keine CLI – du installierst sie über die UI direkt beim Anbieter. Mitgeliefert sind
Presets für **Claude Code** (Anthropic) und die **Antigravity-CLI** (Google).

Alles passiert unter **LLM → Adapter** und ist nur für Admins sichtbar.

### 3.1 Installieren

1. Klick beim gewünschten Adapter auf **Installieren**.
2. Die UI zeigt den Anbieter und einen Link zu dessen Nutzungsbedingungen. Lies sie und bestätige ausdrücklich, dass die
   Software beim Anbieter heruntergeladen wird und dessen Bedingungen gelten. Diese Bestätigung wird mit deinem Namen
   und der Uhrzeit im Audit-Log gespeichert.
3. Der Worker führt den offiziellen Installationsbefehl aus dem Preset aus. Die Ausgabe siehst du live. Die CLI landet
   auf dem Worker-Volume (`/data/tools`) und überlebt Neustarts und Image-Updates.
4. Danach wird die installierte Version angezeigt. Aktualisieren und Entfernen funktionieren genauso.

**Claude Code:** Das Preset installiert mit dem offiziellen Installer (`curl -fsSL https://claude.ai/install.sh | bash -s
<Version>`) eine fest eingetragene Version (`install.env.CLAUDE_CODE_VERSION`, ab Werk `2.1.337`). Automatische
Updates sind abgeschaltet (`DISABLE_AUTOUPDATER=1`). Aufgerufen wird `claude -p --output-format json --max-turns 1
--tools "" --strict-mcp-config --disallowedTools "mcp__*"`: Claude bekommt keine eingebauten Werkzeuge (kein Shell-,
Datei- oder Web-Zugriff) und keine MCP-Server, der Prompt kommt über stdin.

**Antigravity:** Das Preset enthält keine fest eingetragene Installationsadresse. Der Installationsbefehl lädt aus
dieser Adresse ein Skript und führt es auf dem Worker aus. Deshalb lässt sie sich nicht in der UI ändern, sondern nur
in einer Preset-Datei auf dem Worker-Volume: Kopier `defaults/presets/antigravity.json` nach
`/data/presets/antigravity.json`, trag bei `install.env.AGY_INSTALL_URL` die offizielle Installationsadresse von Google
ein und starte App und Worker neu. Eine Preset-Datei in `/data/presets` ersetzt das mitgelieferte Preset mit derselben
`id`. Ohne Adresse bricht die Installation mit einem Hinweis ab. Dasselbe gilt für alle Variablen eines
Installations- oder Entfernen-Befehls, deren Name auf `_URL` endet; ändern lassen sie sich in der UI nur mit
`ZENITCAST_ALLOW_CUSTOM_COMMANDS=true`. Laut Suchergebnissen zur offiziellen Doku
(`antigravity.google/docs/install`) und laut README im GitHub-Repo `google-antigravity/antigravity-cli` lautet sie
`https://antigravity.google/cli/install.sh`; der Installer legt `agy` unter `~/.local/bin` ab. Die Doku-Seiten selbst
konnten wir nicht direkt abrufen – prüf die Adresse deshalb vor dem Eintragen auf
[antigravity.google](https://antigravity.google/docs/install) (offene Frage F7).

### 3.2 Anmelden

Klick auf **Anmelden**. Der Worker startet den Login-Befehl des Presets in einem Terminal, das in deinen Browser
gestreamt wird:

- **Claude Code:** `claude setup-token`. Öffne den angezeigten Link, melde dich bei Anthropic an und füg den Code ins
  Terminal ein. Der Befehl **speichert nichts**: Er gibt am Ende einen ein Jahr gültigen Token aus. Kopier ihn und
  hinterleg ihn beim Adapter über **Token hinterlegen** (siehe unten). ZenitCast übergibt ihn als
  `CLAUDE_CODE_OAUTH_TOKEN`. Dafür brauchst du ein Pro-, Max-, Ultra-, Team- oder Enterprise-Abo.
- **Antigravity:** `agy` startet den Login-Dialog der CLI. Folge den Anweisungen im Terminal.

Die Sitzung endet automatisch nach 10 Minuten und wird protokolliert. Login-Daten, die eine CLI selbst speichert, landen
in `/data/cli-home` auf dem Worker.

Eingaben puffert der Worker, bis die CLI sie liest (höchstens 64 Zeilen). Liest die CLI gerade nicht oder ist der
Puffer voll, verwirft der Worker die Zeile und schreibt „Eingabe verworfen“ ins Terminal. Warte dann, bis die CLI nach
einer Eingabe fragt, und sende sie erneut. Von einer Sitzung bleiben die letzten rund 5000 Ausgabe-Abschnitte erhalten.
Wird die Ausgabe länger, steht ein Hinweis im Terminal, dass ältere Ausgabe nicht mehr angezeigt wird.

Wenn das nicht klappt, gibt es zwei Alternativen:

- **Zugangsdaten hochladen:** Manche CLIs melden sich nur per Browser-Weiterleitung auf `localhost` an, was im Container
  nicht funktioniert. Melde dich dann lokal auf deinem Rechner an und lade das Konfigurationsverzeichnis der CLI als
  `tar.gz` oder `zip` hoch. Bei Claude Code ist das `~/.claude` (unter Linux liegt der Login in
  `~/.claude/.credentials.json`; unter macOS steckt er im Schlüsselbund, das Hochladen hilft dort also nicht).
- **Token hinterlegen:** Wo die CLI einen langlebigen Token unterstützt (z. B. Claude Code), hinterlegst du ihn hier.
  Er wird verschlüsselt in der Datenbank gespeichert und nur für den einzelnen Aufruf an den Worker übergeben: beim
  Preset `claude` als `CLAUDE_CODE_OAUTH_TOKEN`, bei allen anderen Presets als `ZENITCAST_CLI_TOKEN`.

**Antigravity – noch nicht geprüft (F7):** Nach den Suchergebnissen zur offiziellen Doku speichert `agy` den Login im
Schlüsselbund des Betriebssystems (unter Linux über D-Bus und einen laufenden Keyring-Dienst), Einstellungen liegen in
`~/.gemini/antigravity-cli/`. Im Container ohne Keyring kann der Login deshalb scheitern, und ein hochgeladenes
Verzeichnis enthält dann keine Anmeldedaten. Für Headless-Betrieb nennt die Doku als Alternativen einen Gemini-API-Key
(Anbieter in `~/.gemini/antigravity-cli/settings.json` eintragen) oder Application Default Credentials mit
`AGY_ADC_AUTH=true`. Eine hochgeladene `settings.json` übernimmt ZenitCast nur, wenn
`ZENITCAST_ALLOW_CUSTOM_COMMANDS` gesetzt ist, weil diese Datei Befehle starten kann. Nicht geprüft sind außerdem: der
genaue Login-Ablauf im Container (Code einfügen oder Weiterleitung auf `localhost`), die Ausgabe von `agy -p` bei Limit- und Login-Fehlern und ob `agy -p` ohne echtes Terminal überhaupt
etwas ausgibt. Das Preset ruft `agy -p <Prompt>` mit Textausgabe auf und erkennt Limits und Login-Fehler über allgemeine
Muster, die du im Adapter anpassen kannst.

Ohne UI geht es auch direkt im Container:

```sh
docker compose exec worker claude                                # Compose
kubectl -n zenitcast exec -it deploy/zenitcast-worker -- claude  # Helm / install.sh, Release zenitcast
kubectl -n zenitcast exec -it deploy/worker -- claude            # deploy/k8s manifests
```

### 3.3 Status und Routing

Nach jeder Anmeldung prüft eine Health-Probe sofort, ob der Adapter antwortet. Die Übersicht zeigt pro Adapter:

| Anzeige | Status | Bedeutung |
|---|---|---|
| **Bereit** | `UP` | bereit |
| **Pausiert** | `PAUSED` | Nutzungslimit erreicht, pausiert bis zur Reset-Zeit (siehe [14](#14-fehlerbehebung)) |
| **Nicht angemeldet** | `NOT_LOGGED_IN` | installiert, aber nicht (mehr) angemeldet |
| **Nicht installiert** | `NOT_INSTALLED` | noch nicht installiert |
| **Nicht erreichbar** | `UNREACHABLE` | Worker antwortet nicht |
| **Deaktiviert** | `DISABLED` | in der Konfiguration abgeschaltet |

Als Admin siehst du unter **LLM** bei jedem Adapter, der nicht **Bereit** ist, einen Hinweis auf den nächsten Schritt,
z. B. bei **Nicht angemeldet** „Klick auf Anmelden oder hinterlege ein Token.“ Bei **Nicht angemeldet** und **Nicht erreichbar** steht
außerdem in der Zeile **Letzte Prüfung**, was die Probe gemeldet hat (Tokens und andere Geheimnisse sind darin
unkenntlich gemacht, höchstens 300 Zeichen). Dieselbe Meldung zeigt die Benachrichtigung nach **Prüfen**. Ist noch
kein Adapter **Bereit**, erklärt ein Hinweis oben die Reihenfolge: erst **Installieren**, dann **Anmelden**.

Unter **LLM** legst du im Dokument `llm` fest, welcher Adapter für welche Aufgabe zuerst gefragt wird (`ideas`,
`drafts`, `draft-variants`). Fällt der erste aus, springt der nächste ein. Ab Werk legen die Aufgaben unter
`routing.tasks` nur ihre Strategie fest und nutzen die Adapter aus `routing.default` – ein neuer Adapter muss also nur
dort eingetragen werden. Nennt eine Aufgabe eigene `adapters`, von denen keiner aktiviert ist, greift ebenfalls
`routing.default` (mit der Strategie der Aufgabe). Unter **LLM** siehst du außerdem Statistiken,
Jobs und – als Admin – die einzelnen Aufrufe mit Prompt und Antwort.

## 4. Markenstimme und Einstellungen

Unter **Einstellungen** pflegst du die fachliche Konfiguration. Jedes Dokument hat ein Formular für die üblichen Felder,
einen JSON-Editor für alles, eine Versionshistorie (mit Zurücksetzen) sowie Export und Import.

| Dokument | Was du einstellst |
|---|---|
| `brand` | Tonalität, Anrede (Du/Sie), verbotene Formulierungen, Standard-Hashtags, Produkte mit Links, Calls-to-Action, Beispieltexte |
| `platforms` | pro Plattform Länge, Ton, Hashtag-Regeln, Standard-Zeitslots |
| `prompts` | eigene Prompt-Vorlagen (überschreiben die mitgelieferten) |
| `general` | Zeitzone (Standard `Europe/Berlin`), Sprache, Aufbewahrung der LLM-Logs in Tagen (Standard 90) und des Audit-Logs in Tagen (`auditLogRetentionDays`, Standard 365, mindestens 30) |
| `llm` | Adapter, Modelle, Timeouts, Routing, Warteschlange |

Ein ausgefülltes Beispiel für eine Markenstimme liegt in `defaults/examples/`. Übernimm es nicht 1:1, sondern
beschreib deine eigene Marke: Je konkreter die Beispiele und Verbote, desto weniger musst du später nachbessern.

Verbotene Formulierungen prüft ZenitCast ohne Rücksicht auf Groß- und Kleinschreibung, Leerzeichen und unsichtbare
Zeichen; „ß“ und „ss“ gelten als gleich („größte“ findet auch „GRÖSSTE“). Schreibweisen, die sich nur darin
unterscheiden, zählen als eine Formulierung: Sie stehen einmal im Prompt und erzeugen höchstens eine Warnung.

Änderungen gelten sofort. Gibt es zwischen Laden und Speichern eine neuere Version, bekommst du einen Konflikt
gemeldet und lädst neu.

## 5. Quellen

Unter **Quellen** legst du fest, woraus ZenitCast Ideen macht. Quellen anlegen und ändern darf nur ein Admin,
manuell abrufen auch ein Editor.

| Typ | Liest |
|---|---|
| `rss` | RSS- oder Atom-Feed, z. B. dein Blog |
| `changelog` | Release Notes als JSON Feed/Atom/RSS oder GitHub-Releases über die offizielle GitHub-API |
| `status` | Statuspage-kompatible API (`/api/v2/incidents.json`), neue und behobene Störungen, filterbar nach Schweregrad |
| `offers` | einen JSON-Endpunkt mit deinen Angeboten (`id`, `title`, `description`, `url`, `validFrom`, `validUntil`, optional `price`); abgelaufene Angebote werden übersprungen |
| `context` | **Kontext-Feed (JSON)**: ein Dokument im von ZenitCast festgelegten Format, das ein anderes System (z. B. dein Hosting-Backend) bereitstellt, optional mit Zugangsschlüssel. `items` werden zu Ideen, `context` fließt als Hintergrundwissen in die Prompts. Format, Beispiel und Sicherheit: [CONTEXT_FEED.md](CONTEXT_FEED.md) |
| `manual` | Ideen, die du selbst in der UI eingibst |

Pro Quelle stellst du ein:

- **Abrufintervall** – neue Einträge werden über eine stabile ID erkannt, nichts wird doppelt übernommen.
- **Ideen automatisch erzeugen** (Standard an).
- **Auto-Freigabe** (Standard **aus**). Lass sie aus, solange du der Quelle nicht vollständig vertraust. Automatisch
  freigegebene Entwürfe tragen im Audit den Akteur `system:auto-approve`.
- **Standard-Kampagne** und **Zielplattformen**.

Mit **Jetzt abrufen** holst du neue Einträge sofort. Über die anklickbaren Status-Pills (**Alle**, **Aktiv**, **Fehler**, **Pausiert**) filterst du die Quellenliste samt Live-Zähler; mit **Alle abrufen** (Editor/Admin) rufst du alle aktiven Quellen in einem Schritt ab.

Hat ein Eintrag keine Ideen bekommen, etwa weil kein Adapter erreichbar war, der Job fehlgeschlagen ist, ZenitCast
während des Abrufs beendet wurde oder „Ideen automatisch erzeugen“ aus ist, öffnest du die Quelle und klickst beim
Eintrag auf **Ideen erzeugen** (Editor). ZenitCast holt das nie von selbst nach, damit keine ungeplanten LLM-Aufrufe
entstehen. Ein erneuter Klick erzeugt weitere Ideen; doppelte verwirfst du unter **Ideen**.

Bei einem **Kontext-Feed** kannst du zusätzlich einen **Zugangsschlüssel** hinterlegen. Er wird verschlüsselt
gespeichert, nur über HTTPS als `Authorization: Bearer …` gesendet und nie wieder angezeigt; die Quelle zeigt nur, ob
einer gesetzt ist. Ein leeres Schlüsselfeld lässt den hinterlegten Schlüssel unverändert; entfernen geht nur mit
**Schlüssel entfernen**. Außerdem siehst du, wie viele Einträge Hintergrundwissen gerade gültig sind und von wann der
Stand ist. Schlägt ein Abruf fehl, nutzt ZenitCast den letzten Stand weiter und warnt in der Quelle, dass er nicht
aktuell ist. Details: [CONTEXT_FEED.md](CONTEXT_FEED.md).

| Kontext-Feed bearbeiten | Hintergrundwissen einer Quelle |
|---|---|
| ![Quelle bearbeiten: Kontext-Feed mit hinterlegtem Zugangsschlüssel](images/context-feed-source.png) | ![Quellenliste und Detailansicht eines Kontext-Feeds](images/context-feed-background.png) |

ZenitCast liest nur Feeds und APIs, die du angibst. Webseiten werden nicht ausgelesen (kein Scraping).

## 6. Von der Idee zum Entwurf

**Ideen:** Aus jedem neuen Quelleneintrag erzeugt das LLM Ideen (Titel, Blickwinkel, Notizen). Mit **Idee anlegen**
erfasst du selbst eine Idee, mit optionaler Kampagne, Ziel-Link und Plattformen. Eine selbst angelegte Idee gilt sofort
als angenommen, und ihre Entwürfe werden direkt erzeugt.

Die Liste zeigt zuerst 100 Ideen; mit **Ältere Ideen laden** holst du jeweils 100 weitere, ohne Obergrenze. Der Knopf
erscheint, solange es noch ältere Ideen mit dem gewählten Status gibt.

Unter **Ideen** entscheidest du:

- **Annehmen:** Du wählst die Zielplattformen und ob du **zwei Varianten** nebeneinander haben willst. Für jede
  Plattform wird ein Entwurf erzeugt. Eine **deaktivierte Plattform** bekommt nie einen Entwurf: Wählst du sie aus,
  lehnt ZenitCast das ab. Steht sie bei den Zielplattformen der Quelle, wird sie übersprungen, und ein Hinweis nennt
  sie. Wird eine Plattform erst später deaktiviert, zeigen ihre Entwürfe eine Warnung; aktiviere sie wieder, bevor du
  freigibst oder einplanst.
- **Verwerfen:** Die Idee verschwindet aus der Liste. Editoren und Admins können im Status **Neu** mehrere Ideen per Checkbox markieren und über **Ausgewählte verwerfen** gesammelt verwerfen (Teilfehler bleiben markiert).

**Entwürfe** entstehen asynchron. Den Fortschritt siehst du unter **LLM → Jobs**. Ein Entwurf enthält Text, Hashtags,
den Link und gegebenenfalls Warnungen (z. B. zu lang für die Plattform).

Links schreibt nie das LLM. Es setzt nur einen Platzhalter, den ZenitCast durch den echten Link mit UTM-Parametern
ersetzt (siehe [11](#11-kampagnen-und-utm-links)).

Im Entwurf kannst du:

- Text, Hashtags, Link und Konto **bearbeiten**,
- mit einem Hinweis **neu erzeugen** lassen (z. B. „kürzer, ohne Emojis“),
- bei Varianten eine **auswählen**,
- ihn **zur Freigabe einreichen**.

**Speichern:** Mit **Speichern** oder **Strg+S** (macOS: **Cmd+S** / **⌘S**) sicherst du den Text, solange es ungespeicherte
Änderungen gibt. Bei ungespeichertem Text zeigt der Editor oben das Banner **Ungespeicherte Änderungen** sowie den
Hinweis **Ungespeichert · Strg+S / ⌘S**.

- **Freigegebener, eingeplanter oder fehlgeschlagener Entwurf:** Speichern hebt die Freigabe auf. Solange du
  ungespeicherten Text hast, warnt darüber der Hinweis „Speichern hebt die Freigabe auf“. Beim Speichern fragt
  ZenitCast nach („Freigabe aufheben?“); mit **Speichern und Freigabe aufheben** geht der Text zurück in die Prüfung,
  und geplante Termine werden abgesagt („Gespeichert – Freigabe aufgehoben, Entwurf ist wieder in Prüfung“). Mit
  **Abbrechen** bleibt alles, wie es ist.
- **Konflikt:** Hat jemand den Entwurf geändert, seit du ihn geöffnet hast, lädt ZenitCast den aktuellen Stand, behält
  aber deinen Text im Editor und fragt („Entwurf wurde geändert“). **Meinen Text speichern** speichert deinen Text auf
  den neuen Stand. **Nicht speichern** (auch Esc oder ein Klick neben den Dialog) lässt deinen Text ungespeichert im
  Editor; erst **Aktuellen Stand übernehmen** in der Meldung danach oder **Verwerfen** verwirft ihn. Wurde der Entwurf inzwischen freigegeben,
  fragt ZenitCast vor dem Speichern noch einmal, ob die Freigabe aufgehoben werden soll.

**Ungespeicherte Änderungen:** Verlässt du den Entwurf mit ungespeichertem Text (andere Seite, andere Variante, andere
Plattform), fragt ZenitCast nach. Mit **Weiter bearbeiten** bleibst du im Entwurf, mit **Verwerfen und verlassen**
gehen die Änderungen verloren. Beim Neuladen oder Schließen des Tabs warnt der Browser.

**Varianten:** Pro Idee und Plattform wird immer nur **die gewählte Variante** freigegeben, eingeplant und
veröffentlicht. Einen A/B-Test mit mehreren Varianten gibt es nicht. Die anderen Varianten kannst du ansehen und
bearbeiten, aber nicht freigeben. Ist die gewählte Variante eingeplant oder fehlgeschlagen, hebe erst ihre Planung auf,
bevor du eine andere Variante wählst.

**Neu erzeugen** bei einem freigegebenen, eingeplanten oder fehlgeschlagenen Entwurf hebt die Freigabe **sofort** auf
und streicht alle offenen Termine, damit der alte Text nicht veröffentlicht wird, während das LLM schreibt. Deshalb
fragt ZenitCast vorher ausdrücklich nach („Freigabe aufheben und neu erzeugen“). Die neue Fassung geht danach zurück in
die Prüfung. Gelingt sie nicht, bleibt der bisherige Text als Entwurf erhalten.

### Medien-Studio und Medien-KI

Im Entwurfs-Editor findest du das **Medien-Studio** für Bilder, Videos und optionales Audio. Alle Details zu Providern, MCP-Servern, Sicherheit und Plattform-Limits stehen in [MEDIA_AND_MCP.md](MEDIA_AND_MCP.md) (Englisch).

- **Bild & Video:** Wähle einen aktiven Direkt-Provider oder ein freigegebenes MCP-Tool, lass dir per **Prompt & Alt-Text aus Entwurf vorschlagen** einen passenden Prompt samt **Alt-Text** generieren und starte die Erstellung oder lade eigene Dateien per Dateiauswahl oder **Drag-and-Drop** hoch.
- **Image-to-Video:** Im Tab **Video** kannst du über **Ausgangsbild (optional)** ein fertiges Bild des Entwurfs auswählen und daraus ein Video animieren.
- **Reel & Flow (2-Stufen) — Multi-Provider & Fotorealismus-Presets:**
  - **Einmal verbinden (`/media-ai`):** Admins verbinden ein einziges Google-Konto über offizielles Google OAuth 2.0 + PKCE (Client-ID & Client-Secret speichern, Redirect-URI `${ZENITCAST_PUBLIC_URL}/api/media/google/oauth/callback` in der Google Cloud Console eintragen, optional **GCP-Projekt-ID** und **Region** für Vertex AI angeben und **Google-Konto verbinden** klicken). Alternativ lässt sich ein Google-AI-Studio-API-Key beim Provider `gemini` hinterlegen — oder **Antigravity (`agy CLI`)** ohne API-Key für Stufe 1 nutzen. Tokens werden verschlüsselt gespeichert und vor Ablauf automatisch im Hintergrund erneuert.
  - **Im Medien-Studio nutzen:** Im Tab **Reel & Flow (2-Stufen)** erzeugst du in einem Schritt erst ein Keyframe-Bild (wählbarer **Keyframe-Provider**, z. B. **`Antigravity (agy CLI)`**, **Google Nano Banana `gemini-nano-banana-3`**, OpenAI `gpt-image-2.6-sunburst` oder OpenArt `flux-3-pro`) und animierst es direkt im Anschluss zu einem Video (**Veo 3.1 `veo-3.1-generate-preview`**, `veo-3.1-fast-generate-preview`, `gemini-omni-1.2-flash` oder **Kling 4.5 `kling-4.5-preview`**). Über die gemeinsame **Fotorealismus- & Reel-Cinematic-Preset-Engine** (`visualPreset`) sowie **Reel-Modus (`9:16`)** erhältst du sofort hochformatige, konsistente Reel-Videos. Veraltete Modell-IDs werden beim Laden und Ausführen automatisch auf die aktuellen Modelle aktualisiert. Optional kannst du ein vorhandenes **Referenzbild** des Entwurfs sowie **Veo-3.1-Audio** aktivieren. Schlägt die Video-Stufe fehl, bleibt das erzeugte Keyframe-Bild im Entwurf erhalten.
- **Audio (optional), Deutsches Voiceover, ElevenLabs & Piper TTS:**
  - **ElevenLabs (Premium-Audio & Stimmen, `/media-ai`):** API-Schlüssel (`xi-api-key`) unter **Direkt-Provider → ElevenLabs** hinterlegen, im Abschnitt **ElevenLabs (Premium-Audio & Stimmen)** Modell (`eleven_v3`, `eleven_multilingual_v2`, `eleven_flash_v2_5`, `eleven_turbo_v2_5`) und optional eine Standard-Stimme mit direkter Vorschau wählen und mit **ElevenLabs aktivieren & speichern** ganz vorn im Audio-Routing (`elevenlabs → openai → piper`) aktivieren. Ohne gesetzte Standard-Stimme wählt ZenitCast automatisch eine deutsche Stimme aus dem Konto und bereinigt Preise/Abkürzungen automatisch.
  - **Lokale deutsche KI-Stimme (`/media-ai`):** ZenitCast bringt mit **Piper (Lokale KI-Stimme DE)** eine datenschutzfreundliche, kostenfreie neuronale deutsche Sprachausgabe ohne API-Schlüssel mit (`de_DE-thorsten-high`, `de_DE-thorsten-medium`, `de_DE-thorsten_emotional-medium`, `de_DE-kerstin-low`). Im Abschnitt **Lokale deutsche KI-Stimme (Piper TTS)** sehen Teams den Installationsstatus, wählen Stimmen aus, testen sie direkt per **Hörprobe** (`POST /api/media/tts/piper/preview`) und Admins installieren fehlende Stimmen mit einem Klick (**Stimme installieren**, `POST /api/media/tts/piper/install`).
  - **Reel-Audio-Standard (`/media-ai` & `/studio` → Optimal-Konfiguration):** Über **Reel-Audio-Standard** (`defaults.reelAudioMode`) legst du fest, wie Reels standardmäßig vertont werden: **Mit deutscher Stimme (Voiceover)** (`voiceover`), **Voiceover + Musikbett (Sidechain-Ducking)** (`voiceover_bed`), **Stumm (ohne Störton)** (`silence`) oder **Dezenter Hintergrundton** (`ambient`).
  - **Voiceover im Medien-Studio & Nachträgliches Vertonen:** Im Tab **Video** (unter **Audio / Voiceover (optional)**) lässt sich das deutsche **Voiceover-Skript** direkt bearbeiten oder per **Prompt & Alt-Text aus Entwurf vorschlagen** automatisch erzeugen. An jedem fertigen Video in der Galerie (auch aus **Reel & Flow**) steht bei verfügbarem `ffmpeg` zusätzlich der Bereich **Stimme hinzufügen / Neu vertonen** (`POST /api/media/{id}/voiceover`) bereit — inklusive Live-Wortzähler (Richtwert **25–38 Wörter** für 12–15&nbsp;s Reels), wählbarem Audiomodus (**Nur Studio-Voiceover** vs. **Voiceover + sanftes Musikbett**) und deutscher Stimmenauswahl, auch wenn noch kein separates Audio-Asset existiert. Fertige Voiceover-Spuren werden auf `-14 LUFS` gemastert und behalten stets die volle Videolänge bei. Der Tab **Audio (optional)** sowie **Mit Audio zusammenführen** bleiben für manuelle TTS-/SFX-/Musik-Workflows weiterhin verfügbar.

#### Perfekte Reels (Timing, Untertitel, Studio-Polish und Musikbett)

ZenitCast rendert vertonte 9:16-Reels mit einer abgestimmten Audio- und Visual-Pipeline:

- **Sprecher-synchrones Timing:** Szenendauern und Übergänge richten sich an der tatsächlichen Länge des deutschen Voiceovers aus; die volle Videolänge bleibt auch bei kürzeren oder längeren Sprechtexten erhalten.
- **Untertitel in der Instagram-Safe-Zone:** Automatisch aus dem Sprechtext erzeugte Untertitel-Cues bleiben strikt innerhalb der Instagram-Reels-Safe-Zone (oberhalb von Caption- und Footer-Overlay, mit sicherem Seitenabstand) und erfüllen mindestens WCAG-Kontrast `4,5:1` auf dunklen wie hellen Flächen.
- **Studio-Polish (`-14 LUFS`):** Sprachspuren durchlaufen per `ffmpeg` eine Studio-Master-Kette (Hochpassfilter gegen Tiefton-Rumpeln, Lautheitsnormalisierung auf `-14 LUFS` bei `-1,5 dBTP` True-Peak und abschließender Limiter), damit Reels auf Mobilgeräten klar und gleichmäßig laut klingen.
- **ElevenLabs-Presets:** Für ElevenLabs stehen fein abgestimmte Stimmungs-Presets bereit — `reel_energetic` (dynamische Produkt- & Launch-Reels), `broadcast_calm` (ruhige Status- & Erklär-Clips) und `event_festive` (Feiertags- & Aktions-Reels) — jeweils mit optimierter Stabilität, Stimmähnlichkeit und aktiviertem Speaker-Boost.
- **Musikbett mit Sidechain-Ducking (`voiceover_bed`):** Wählst du unter `/media-ai`, `/studio` oder im Panel **Stimme hinzufügen / Neu vertonen** den Modus **`voiceover_bed`** (*Voiceover + Musikbett*), mischt ZenitCast ein sanftes Hintergrund-Musikbett unter die Sprachspur. Ein automatischer Sidechain-Kompressor (`sidechaincompress`) duckt das Musikbett immer dann weich ab, sobald gesprochen wird, und hebt es in kurzen Pausen wieder an — ohne die Sprachverständlichkeit zu beeinträchtigen.
- **Galerie, Auswahl & Barrierefreiheit:** Das erste fertige Asset (Upload oder Generierung) wird automatisch ausgewählt, sofern für den Entwurf noch kein fertiges Medium gewählt ist. Die Galerie zeigt oben den Badge **X ausgewählt für Post** (oder **0 ausgewählt**), an jedem fertigen Asset den Status-Badge **Wird mitgesendet** oder **Nicht ausgewählt**, ein **Seitenverhältnis-Badge** (z. B. `16:9`, `4:5`, `1:1`) sowie **Alt-Text fehlt** an ausgewählten Bildern/Videos ohne Alternativtext. Über **Vergrößern** öffnest du eine barrierefreie **Lightbox-Vollbildvorschau** (schließbar per `Escape`, Button oder Klick auf den Hintergrund). Die Reihenfolge änderst du mit **Nach oben** / **Nach unten**, fehlgeschlagene Assets startest du direkt mit **Erneut versuchen** neu. Pflege den **Alt-Text** direkt bei der Generierung, per **Alt-Text aus Prompt übernehmen** (max. 200 Zeichen) oder nachträglich an jedem Asset (**Alt-Text speichern**); Änderungen aktualisieren die Entwurfs-Validierung live. Ist eine Bilddatei nicht mehr abrufbar (z. B. nach Ablauf der Aufbewahrungsfrist oder einem Neustart ohne persistenten Speicher), zeigen Medien-Studio und Live-Vorschau den Platzhalter **Bilddatei nicht mehr verfügbar** statt eines kaputten Bildsymbols. Liegen im Medien-Studio fertige Medien vor, von denen noch keines gewählt ist, warnen Discord- und Plattform-Vorschau mit **Medien noch nicht ausgewählt**.
- **Verwaltung (`/media-ai`):** Auf der Seite **Medien-KI & MCP** sehen Admins oben eine KPI-Status-Übersicht (aktive Direkt-Provider, konfigurierte MCP-Server, freigegebene Tools, FFmpeg-Muxing) und den Schnelllink **Medien-Konfiguration öffnen** (`/settings`). API-Schlüssel (`media.provider`) und MCP-Secrets (`token`, `headers`, `env`) werden dort nur schreibend und verschlüsselt hinterlegt. Mit **Prüfen** (einzeln) oder **Alle MCP-Server testen** (alle aktiven Server auf einmal) fragen Admins verfügbare Tools inkl. Protokoll-/Latenz-Diagnose ab. Die Tool-Liste bietet das Feld **Tools filtern** sowie einen aufklappbaren **`inputSchema`**-Inspektor; ausführbar sind nur Tools, die in der Konfiguration `media` unter `allowedTools` stehen.
- **S3 Object Storage & 60-Tage-Aufbewahrung (`/media-ai`):** Im Abschnitt **S3 Object Storage & 60-Tage-Aufbewahrung** siehst du das aktive Speicher-Backend (**Lokal**, **S3** oder **Hybrid (S3 + lokal)**), Bucket, Endpoint, Region, Präfix und die automatische Aufbewahrungsdauer (Standard **60 Tage** über S3 und lokalen Speicher). Admins können dort S3-Zugangsdaten (`accessKeyId`, `secretAccessKey`, optionales `sessionToken`) verschlüsselt hinterlegen oder entfernen und mit **S3-Verbindung testen** einen Live-Schreib-/Lese-/Lösch-Test auslösen. **Hinweis für Kubernetes:** Nutzt du ohne S3 nur lokalen Speicher, aktiviere im Helm-Chart das optionale App-Volume (`app.persistence.enabled: true`), damit lokal gespeicherte Medien Pod-Neustarts überstehen (für mehrere App-Replikate wird **S3** oder **Hybrid** empfohlen, siehe [DEPLOYMENT.md](DEPLOYMENT.md)).

### Stil und Autonomie (`/studio`)

Unter **`/studio` („Stil & Autonomie“)** bündelt ZenitCast Einrichtung, Markenstil-Import, Optimal-Standards und die Live-Übersicht aller Backend-Daten in vier Tabs (vollständige Copy-Paste-Referenz: [BACKEND_DATA_GUIDE.md](BACKEND_DATA_GUIDE.md)):

1. **Übersicht & Assistent:** Zeigt die Gesamt-Bereitschaft in Prozent, Kennzahlen (**Bereitschaft**, **Schritte bereit**, **Autonom-Modus**, **Aufbewahrung**) sowie die 4 geführten Einrichtungsschritte (**Instagram- oder Social-Konto verbinden**, **Markenstil importieren**, **Google Flow (Bild- & Video-KI) verbinden**, **S3 60-Tage-Speicher & Täglicher Autopilot**) mit Status-Badge (**Bereit**, **Einrichten**, **Optional**) und Direktlinks.
2. **Stil-Import (Instagram & Konten):** Analysiert die letzten Beiträge (Standard: 12, max. 25) eines verbundenen Instagram-Business-/Creator-Kontos (alternativ Bluesky/Mastodon) oder manuelle **Beispiel-Captions** samt **Stil-Hinweisen** — zunächst sicher als Vorschau (`POST /api/media/style/import`, Vision-KI standardmäßig über `gemini-3-flash-preview` bzw. `gpt-5-mini`). Im **Stil-Profil-Editor** lassen sich Farbpalette (Hex), Bildstil, Lichtstimmung, Komposition, Seitenverhältnis, Medientyp, Tonalität, Schreibstil, Emoji-Nutzung, CTA-Stil, Marken-Hashtags sowie Do-/Don't-Regeln feinschleifen und per Admin speichern (`PUT /api/media/style`). Editoren sehen den Vorschau-Modus, Reviewer eine schreibgeschützte Ansicht.
3. **Optimal-Konfiguration:** Ermöglicht Admins das Pflegen von **S3 Object Storage & 60-Tage-Aufbewahrung**, **Täglicher Post (Autopilot)** (inkl. **Sicherheitsmodus**: *Review-Queue (Optimal-Start)* vs. *Vollautonom (Auto-Freigabe & Einplanen)* mit Sicherheitsabfrage) sowie **Google Flow & Medien-Standards** (Nano-Banana-/Veo-Standardmodelle, **Reel-Audio-Standard** `voiceover` / `silence` / `ambient`, optionales GCP-Projekt/Region, Größenlimits). Optimale Standardwerte lassen sich direkt ins Formular laden und mit **Konfiguration speichern** versioniert übernehmen.
4. **Backend-Daten & Anleitung:** Live-Checklist aller Backend-Anforderungen nach Kategorien (**Infrastruktur**, **Instagram / Meta**, **Google Flow**, **S3-Speicher**, **Optionale Provider & MCP**, **Autopilot & Insights**) — inkl. Live-Konfigurationsstatus, Herkunft (`Env`, `Vault`, `OAuth`, `UI`), Verwendungszweck, Optimal-Standard sowie kopierbarer **Callback-URL** und **OAuth-Scopes**. Über **Suche** (Name, Schlüssel oder Beschreibung), **Status** (*Alle Status*, *Bereit*, *Fehlt*, *Optional*) und **Filter zurücksetzen** filterst du die Liste gezielt nach fehlenden oder OAuth-bezogenen Anforderungen.

## 7. Freigabe

Ohne Freigabe wird nichts veröffentlicht. Unter **Freigabe** siehst du alle Entwürfe im Status `IN_REVIEW`, mit
Vorschau, Varianten, Prüfhinweisen der Plattform und dem Verlauf.

Die Liste zeigt zuerst die 100 zuletzt geänderten Entwürfe mit dem Anfang des Textes. Gibt es mehr, steht das unter der
Liste; mit **Weitere Entwürfe anzeigen** lädst du jeweils 100 nach, bis zu 500. Für ältere Entwürfe grenze die Liste mit
Status oder Plattform ein.

In der Spalte **Variante** trägt die gewählte Variante das Abzeichen **Gewählt**; die anderen sind als „Alternative –
wird nicht veröffentlicht“ gekennzeichnet. Unter **Hinweise** steht **Zu lang**, wenn der Text das Zeichenlimit der
Plattform bzw. des Kontos überschreitet; so einen Entwurf kürzt du, bevor du ihn freigibst.

- **Freigeben** (Reviewer): optional mit Kommentar. Im Status `IN_REVIEW` können Reviewer und Admins zudem mehrere Entwürfe per Checkbox auswählen und mit **Ausgewählte freigeben** gesammelt freigeben (Teilfehler bleiben zur Nachbearbeitung markiert).
- **Ablehnen** (Reviewer): mit Kommentar, damit der Editor weiß, was zu ändern ist.
- **Live-Vorschau & Kopieren:** Neben der Discord-Vorschau bietet der Review-Editor eine **Plattform-Live-Vorschau** für Mastodon, Bluesky, X, LinkedIn, Instagram, Facebook und Reddit — inkl. Zeichenzähler, Medien-Vorschau und Warnung bei nicht ausgewählten Medien. Mit **Text kopieren** übernimmst du Entwurfstext und Hashtags per 1 Klick in die Zwischenablage.

Freigeben, Ablehnen und Planung aufheben gelten für **die Version, die du gerade siehst**. Hat jemand den Entwurf
inzwischen geändert, lehnt ZenitCast den Schritt mit „Der Datensatz wurde inzwischen geändert. Lade ihn neu.“ ab.

Eine Freigabe gilt für **genau diese Version**. Ändert danach jemand den Text, geht der Entwurf automatisch zurück auf
`IN_REVIEW` und muss neu freigegeben werden. Jeder Schritt steht mit Person, Zeit und Kommentar im Verlauf.

Statusablauf eines Entwurfs:

```
DRAFT → IN_REVIEW → APPROVED → SCHEDULED → PUBLISHING → PUBLISHED
            ↓                                   ↓
         REJECTED                             FAILED → (erneut) → SCHEDULED
```

`PUBLISHED` ist endgültig: Ein veröffentlichter Entwurf lässt sich weder erneut versuchen noch noch einmal einplanen,
bearbeiten oder neu erzeugen. So wird ein Post nie doppelt veröffentlicht.

## 8. Planen: Zeitslots und Wiederholungen

Ein freigegebener Entwurf wird geplant (Reviewer):

- **Sofort:** Mit **Jetzt veröffentlichen** reihst du einen freigegebenen Entwurf sofort zur Veröffentlichung ein (in der Regel innerhalb weniger Sekunden).
- **Nächster Zeitslot:** ZenitCast schlägt den nächsten passenden Zeitslot für Plattform und Konto vor.
- **Fester Zeitpunkt:** du wählst Datum und Uhrzeit selbst.
- **Wiederholung:** du gibst eine Regel im RRULE-Format an, optional mit Enddatum oder maximaler Anzahl. Termine werden
  rollierend 30 Tage im Voraus angelegt. Eine Regel darf höchstens 24 Termine pro Tag ergeben (also höchstens stündlich);
  `FREQ=SECONDLY`, `FREQ=MINUTELY` oder mehrere Minuten pro Stunde werden mit der Meldung „Die Regel ergibt zu viele
  Termine.“ abgelehnt. Die Grenze ist fest eingebaut und lässt sich nicht ändern: Sie schützt das Plattform-Konto vor
  Rate-Limits und Spam-Sperren und die Datenbank vor Millionen von Terminen.
- **Zeitumstellung:** Wiederholungen folgen der Uhrzeit in ihrer Zeitzone. Im Herbst gibt es die Stunde von 2 bis 3 Uhr
  zweimal. Eine stündliche Wiederholung postet darin trotzdem nur einmal, es entsteht also kein doppelter Post; dafür
  bleibt eine echte Stunde ohne Post. Im Frühjahr fehlt die Stunde von 2 bis 3 Uhr, Termine darin entfallen.

Beispiele für Wiederholungen:

| Regel | Bedeutung |
|---|---|
| `FREQ=WEEKLY;BYDAY=MO;BYHOUR=9;BYMINUTE=0` | jeden Montag um 9:00 |
| `FREQ=MONTHLY;BYMONTHDAY=1;BYHOUR=10` | am Monatsersten um 10:00 |

**Zeitslots** pflegt ein Admin unter **Termine**: pro Plattform und optional pro Konto ein Wochentag, eine Uhrzeit und
eine Zeitzone. Standard-Slots je Plattform kommen aus dem Dokument `platforms`. Sie gelten nur, solange die Plattform
keinen aktiven Zeitslot hat, und zwar in der Zeitzone der Konfiguration. Admins sehen sie unter **Termine** im Bereich
**Standard-Slots**, nur lesbar und mit dem Hinweis, ob sie gerade verwendet werden. Ändern kannst du sie unter
**Einstellungen** im Dokument `platforms`.

Unter **Termine** siehst du alle geplanten Veröffentlichungen wahlweise in der **Liste** (Tabelle) oder im **Kalender** (nach Tagen gruppiert) und kannst sie per Zeitraum-Filter (**Alle**, **Heute**, **Nächste 7 Tage**) eingrenzen. Du kannst sie verschieben oder streichen.
**Verschieben** öffnet den Dialog „Termin verschieben“: Wähle **Fester Zeitpunkt** und gib einen neuen Zeitpunkt in
deiner Zeitzone ein (er muss in der Zukunft liegen), oder nutze die Schnellwahl-Buttons (**+1 Tag**, **+2 Stunden**, **Nächster freier Slot**). Den nächsten freien Slot
berechnet ZenitCast aus den aktiven Zeitslots der Plattform und des Kontos, die die Seite geladen hat, und überspringt
Zeiten, die schon ein anderer geplanter Termin der Plattform belegt; Standard-Slots aus der Konfiguration zählen dabei
nicht. Gibt es keinen, siehst du nur den festen Zeitpunkt. Lehnt der Server den Zeitpunkt ab, bleibt der Dialog mit der
Meldung offen. Wurde der Termin inzwischen geändert, lädt die Liste neu. Die Liste zeigt
höchstens 1000 Termine (die frühesten im Zeitraum). Gibt es mehr, steht darüber der Hinweis „Nicht alle Termine
angezeigt“. Wähle dann einen kürzeren Zeitraum oder eine Plattform.

**Planung aufheben** im Review-Editor eines eingeplanten Entwurfs setzt ihn auf `DRAFT` zurück und streicht alle
offenen Termine.

## 9. Veröffentlichen

Das passiert automatisch: Der Scheduler prüft alle 15 Sekunden, welche Termine fällig sind, und übergibt sie an die
Plattform. Veröffentlicht wird nur, wenn die freigegebene Version noch aktuell ist.

- Bei Netzfehlern, Serverfehlern und Rate-Limits versucht ZenitCast es später erneut (unter Beachtung von
  `Retry-After` bzw. den Rate-Limit-Headern der Plattform).
- Bei anderen Fehlern (z. B. Text abgelehnt, Konto getrennt) landet der Termin auf `FAILED`, mit Fehlermeldung.
- **Rate-Limit:** Meldet die Plattform ein Rate-Limit (429) mit einer Wartezeit, zählt das (bis zu 20-mal pro Termin)
  nicht als Fehlversuch. ZenitCast pausiert dann das ganze Konto, bis die Plattform wieder Anfragen erlaubt; weitere
  fällige Termine dieses Kontos warten so lange, ohne die Plattform zu fragen. Im Verlauf steht „Wartet auf das
  Rate-Limit von … bis …“. Ein Rate-Limit ohne Wartezeit gilt als normaler Fehlversuch.
- **Verpasste Termine:** Ist ein Termin beim Senden mehr als 6 Stunden überfällig (z. B. nach Wartung oder einem
  Ausfall), wird er nicht mehr automatisch gesendet, damit keine veralteten Posts rausgehen. Er landet auf `FAILED`;
  am Termin steht „Nicht an die Plattform gesendet“, und der **Verlauf** des Entwurfs zeigt „Verpasst: Der Termin (…)
  war beim Senden schon mehr als 6 Stunden überfällig …“. **Erneut versuchen** sendet ihn sofort. Die Grenze stellt der Betrieb mit
  `ZENITCAST_PUBLISH_MAX_LATENESS` ein (`0` schaltet die Prüfung ab, siehe
  [DEPLOYMENT.md](DEPLOYMENT.md#environment-variables)).
- **Abgelaufenes Konto:** Lehnt die Plattform die Anmeldung ab, markiert ZenitCast das Konto als abgelaufen. Weitere
  Termine dieses Kontos schlagen dann sofort fehl, ohne die Plattform zu fragen, bis ein **Testen** des Kontos gelingt
  (siehe [14](#14-fehlerbehebung)). Der Grund („Das Konto ist abgelaufen oder wurde getrennt. …“) steht im **Verlauf**
  des Entwurfs. Ein HTTP-403, das nur diesen einen Post ablehnt, markiert das Konto nicht.
- Ist ein Post gesendet, aber die Datenbank kurz nicht erreichbar, merkt sich ZenitCast das Ergebnis und trägt es nach,
  ohne noch einmal zu posten.
- Doppelte Posts werden so weit wie möglich verhindert: Mastodon bekommt einen Idempotency-Key, und ein später
  Wiederholungsversuch (mehr als 50 Minuten nach dem ersten) sucht zuerst unter deinen letzten Posts einen mit gleichem
  Text und übernimmt ihn, statt neu zu posten; bei LinkedIn und X wird ein als Duplikat abgelehnter
  Wiederholungsversuch dem ursprünglichen Post zugeordnet. Bei Discord sendet ZenitCast nicht automatisch erneut, wenn
  unklar ist, ob die Nachricht angekommen ist (siehe [Discord](#discord)). Bei Meta gibt es keinen solchen Mechanismus –
  siehe [14](#14-fehlerbehebung).

Nach der Veröffentlichung siehst du den Link zum Post direkt am Termin. Im Review-Editor erscheint zusätzlich das Banner
**Auf Plattform veröffentlicht** mit dem Button **Auf Plattform öffnen**.

## 10. Plattformen verbinden

Konten verbindest du als Admin unter **Konten**. Zugangsdaten (Webhook-URLs, Tokens, OAuth-Secrets) werden mit
`ZENITCAST_ENCRYPTION_KEY` verschlüsselt gespeichert und nie an den Browser geschickt; du siehst nur „verbunden“ und
gegebenenfalls das Ablaufdatum. Mit **Testen** prüfst du die Verbindung.

Für OAuth-Plattformen gilt:

- Du registrierst **deine eigene App** beim Anbieter. ZenitCast bringt keine App mit.
- Als Redirect-/Callback-URL trägst du dort ein: `${ZENITCAST_PUBLIC_URL}/api/oauth/<plattform>/callback`, also z. B.
  `https://cast.example.com/api/oauth/linkedin/callback`. `ZENITCAST_PUBLIC_URL` muss von außen per HTTPS erreichbar sein.
- Client-ID und Client-Secret trägst du unter **Konten → OAuth-Apps** pro Plattform ein (verschlüsselt gespeichert).
  Dort steht auch die fertige Redirect-URL zum Kopieren. Danach wählst du unter **Konto verbinden** die Plattform und
  meldest dich beim Anbieter an.
- Passt die Redirect-URL nicht zu der Adresse, unter der du ZenitCast im Browser öffnest, oder nutzt sie `http://`
  für einen anderen Host als `localhost`, zeigt die UI unter der Redirect-URL die Warnung **Prüfe die Redirect-URL**.
  Setz dann `ZENITCAST_PUBLIC_URL` (Helm: `publicUrl`) auf die Adresse aus dem Browser; LinkedIn, X und Meta
  verlangen HTTPS. Verbinden kannst du trotzdem, die Warnung ist nur ein Hinweis.
- Die Installationsskripte zeigen die Redirect-URLs am Ende an:
  `<ZENITCAST_PUBLIC_URL>/api/oauth/{linkedin,x,reddit,meta}/callback`. Mastodon registriert sich selbst.
- Lässt sich der Stand einer OAuth-App nicht laden, steht dort **Nicht geladen** statt **Fehlt**. Deine gespeicherte
  App ist dann nicht weg. Klick auf **Erneut versuchen**.
- Tokens werden vor Ablauf automatisch erneuert.

**Fehlerbehebung beim Verbinden.** Lehnt der Anbieter die Anmeldung ab, kommst du mit einer Meldung zurück zu
**Konten**:

| Meldung | Ursache und Lösung |
|---|---|
| „Du hast den Zugriff nicht erlaubt.“ | Du hast beim Anbieter abgebrochen oder abgelehnt (`access_denied`). Verbinde erneut und erlaube den Zugriff. |
| „Deiner App fehlt eine Berechtigung bzw. ein Produkt (siehe Anleitung der Plattform).“ | Der Anbieter verweigert einen Scope (`unauthorized_scope_error`, `invalid_scope`), z. B. LinkedIn ohne freigeschaltete Community Management API. Schalte das Produkt bzw. die Berechtigungen in deiner App frei (siehe die Plattform unten). |
| „Die Redirect-URL in deiner App stimmt nicht mit … überein.“ | In der App beim Anbieter steht eine andere Redirect-URL (`redirect_uri_mismatch`). Trag genau die genannte URL ein; sie muss zu `ZENITCAST_PUBLIC_URL` passen. |
| „Die Plattform hat die Anmeldung abgelehnt.“ | Ein anderer Fehler des Anbieters. Den Code und die Beschreibung des Anbieters schreibt die App ins Log (Warnung mit Plattform und Fehler). |

**Konto trennen:** Solange für ein Konto Posts geplant sind oder gerade veröffentlicht werden, lässt es sich nicht
trennen. Geplante Posts gehen nie still über ein anderes Konto derselben Plattform raus. Nimm sie zuerst unter
**Termine** aus der Planung, dann trenne das Konto. Freigegebene und fehlgeschlagene Entwürfe des Kontos verlieren beim
Trennen ihre Freigabe und gehen ohne Konto zurück in die Prüfung. Ein Konto, über das schon veröffentlicht wurde, bleibt
wegen der Veröffentlichungshistorie bestehen.

### Stand der Plattformen

| Plattform | Anmeldung | Stand |
|---|---|---|
| Discord | Bot (empfohlen) oder Webhook-URL | verfügbar |
| Mastodon | OAuth pro Instanz | MVP |
| Bluesky | Handle + App-Passwort | verfügbar |
| LinkedIn | OAuth 2.0 (Organisationsseite) | verfügbar |
| X | OAuth 2.0 mit PKCE | verfügbar |
| Reddit | OAuth 2.0 | verfügbar |
| Meta (Facebook-Seite / Instagram) | Facebook Login (1-Klick & manuell) | verfügbar |

Welche Plattformen deine Version tatsächlich anbietet, siehst du unter **Konten**.

### Discord

Du kannst Discord auf zwei Arten verbinden (**Vollständige Anleitung, Permissions-Matrix & Troubleshooting:** [DISCORD_BOT.md](DISCORD_BOT.md)):

- **Discord Bot (empfohlen, Standardmodus):** Unter **Konten → Konto verbinden → Discord** ist **Discord Bot (Empfohlen — 1-Klick-Kanalwahl)** als Standard vorausgewählt. Der 3-Schritte-Assistent führt dich durch die Einrichtung:
  1. **Verbinden:** Einmalig im Developer Portal App & Bot anlegen und **Application ID**, **Bot Token** (write-only, verschlüsselt gespeichert) sowie optional den **Public Key** speichern.
  2. **Einladen:** Mit **Bot auf Discord-Server einladen** den Bot per 1 Klick und Least-Privilege-Rechten hinzufügen.
  3. **Kanäle wählen:** Gewünschte Kanäle (`#text`, `Announcement`, `Forum`) per Multi-Select samt Suche und Kanaltyp-Filter verbinden. Live-Berechtigungs-Badges zeigen pro Kanal **Bereit**, **Eingeschränkte Rechte** oder **Senden nicht möglich** (inkl. Auflistung fehlender Rechte unter `Fehlt: …`); mit **Test-Nachricht** prüfst du jeden Kanal direkt und kannst die Testnachricht wieder löschen.
  - **Inline-Bot-Einstellungen:** Für verbundene Bot-Konten bearbeitest du direkt unter **Konten → Einstellungen** Optionen wie **Rich Embed**, **Embed-Farbe** (Hex), **Auto-Crosspost** (nur Announcement-Kanäle), **Auto-Thread** (außer Forum-Kanälen), **Thread-Namensvorlage**, **CTA-Button-Text** sowie **Erlaube `@everyone`/`@here`** (Standard: aus).
  - **Rich Publishing:** Rich Embeds, Medien-Alt-Texte (bis 10 Dateien, je 25 MiB), CTA-Link-Buttons, Announcement-Auto-Crosspost, Forum-Threads mit Tags und Auto-Threads.
  - **Live-Vorschau im Review-Editor:** Prüfe Embed-Darstellung, Farbe, Alt-Texte und CTA-Button direkt vor der Freigabe. Sind im Medien-Studio fertige Medien vorhanden, aber noch keines ausgewählt, erscheint die Warnung **Medien noch nicht ausgewählt**; nicht verfügbare Bilddateien zeigen den Platzhalter **Bilddatei nicht mehr verfügbar**.
  - **Slash-Commands & Team-Review:** Im eingeklappten Bereich **Bot-Extras (Slash-Commands & Team-Review)** synchronisierst du `/zenitcast` und konfigurierst Review-Kanal sowie Allowlist. Mit hinterlegtem **Public Key** und **Interactions Endpoint URL** (`https://<host>/api/discord/interactions`) stehen `/zenitcast status` (inkl. Anzahl ausstehender Freigaben), `/zenitcast queue` (bis zu 5 `IN_REVIEW`-Entwürfe mit Studio-Links), `/zenitcast next`, `/zenitcast idea thema:<text>`, `/zenitcast help` sowie interaktive Review-Karten (`Freigeben` / `Ablehnen`, auch automatisch für Pipeline-Entwürfe) bereit. Schreibaktionen sind durch die konfigurierte Rollen-/User-Allowlist geschützt (leere Allowlist = Schreibaktionen gesperrt).
  - **Metriken:** Reaktionen, Thread-Antworten und `crossposted`-Flag fließen automatisch in `/insights` und den Autopilot ein (Impressionen, Klicks und Shares liefert Discord nicht).
- **Legacy Webhook (`Einfacher Webhook (Legacy)`, `mode: "webhook"`):** Bestehende Webhook-Konten bleiben vollständig kompatibel und funktionieren unverändert weiter.
  - **Was du brauchst:** einen Webhook für den Zielkanal (Servereinstellungen → Integrationen → Webhooks → Neuer Webhook, Kanal wählen, URL kopieren; Berechtigung „Webhooks verwalten“).
  - **In ZenitCast:** Unter **Konten → Konto verbinden → Discord** auf **Einfacher Webhook (Legacy)** wechseln und die Webhook-URL einfügen. Es werden nur Discord-Adressen akzeptiert.
  - **Metriken:** keine.
- **Unklare Zustellung (Bot & Webhook):** Antwortet Discord nicht, nachdem die Nachricht schon gesendet sein kann, schickt ZenitCast sie nicht automatisch noch einmal. Der Termin landet auf `FAILED` mit „Discord hat nicht geantwortet; die Nachricht wurde möglicherweise bereits gesendet. Prüfe den Kanal und sende sie bei Bedarf erneut.“ Schau im Kanal nach und klick nur dann auf **Erneut versuchen**, wenn die Nachricht fehlt.
- Doku: [DISCORD_BOT.md](DISCORD_BOT.md), [Discord Webhooks](https://discord.com/developers/docs/resources/webhook),
  [Webhooks einrichten](https://support.discord.com/hc/de/articles/228383668)

### Mastodon

- **Was du brauchst:** ein Konto auf einer Mastodon-Instanz. Eine App musst du nicht selbst anlegen: ZenitCast
  registriert sich beim Verbinden automatisch bei deiner Instanz (Scopes `read:accounts read:statuses write:statuses`).
- **In ZenitCast:** Konto verbinden, Instanz-URL angeben (z. B. `https://mastodon.social`), bei der Instanz anmelden und
  den Zugriff erlauben.
- **Wichtig:** Markiere das Konto in Mastodon unter Profil bearbeiten als **Bot** („Dies ist ein automatisiertes Konto“),
  wenn es überwiegend automatisch postet, und beachte die Regeln deiner Instanz.
- **Metriken:** Favoriten, Boosts, Antworten.
- Doku: [Mastodon: OAuth-Token holen](https://docs.joinmastodon.org/client/token/),
  [Statuses API](https://docs.joinmastodon.org/methods/statuses/)

### Bluesky

- **Was du brauchst:** ein **App-Passwort**, nicht dein Hauptpasswort. In Bluesky: Einstellungen → Datenschutz und
  Sicherheit → App-Passwörter → neues App-Passwort anlegen.
- **In ZenitCast:** Konto verbinden, Plattform Bluesky, Handle (z. B. `name.bsky.social`) und App-Passwort eintragen.
  Den Server gibst du nur bei einem eigenen PDS an. Der Anzeigename wird sonst aus dem Konto übernommen. Anmeldung per
  OAuth ist **(geplant)**.
- **Metriken:** Likes, Reposts, Antworten.
- Doku: [Bluesky API: Get Started](https://docs.bsky.app/docs/get-started),
  [Posts erstellen](https://docs.bsky.app/docs/advanced-guides/posts)

### LinkedIn

- **Was du brauchst:** eine App im [LinkedIn Developer Portal](https://www.linkedin.com/developers/apps), verknüpft mit
  deiner Unternehmensseite, mit Zugriff auf die **Community Management API**. Diesen Zugriff musst du bei LinkedIn
  beantragen. Scopes: `w_organization_social r_organization_social`. Dein LinkedIn-Konto braucht eine Admin- bzw.
  Content-Rolle auf der Seite.
- **Gepostet wird** als Organisationsseite, nicht als Person.
- **Metriken:** Share Statistics der Organisation.
- Doku: [Posts API](https://learn.microsoft.com/en-us/linkedin/marketing/community-management/shares/posts-api),
  [Community Management API](https://learn.microsoft.com/en-us/linkedin/marketing/community-management/community-management-overview)

### X

- **Was du brauchst:** ein Projekt mit App im [X Developer Portal](https://developer.x.com/), OAuth 2.0 aktiviert,
  App-Typ „Web App“ (vertraulicher Client), Berechtigung **Read and write**. Scopes:
  `tweet.read tweet.write users.read offline.access`. Welche Endpunkte (z. B. Metriken) du nutzen darfst, hängt von
  deinem API-Tarif ab.
- **Wichtig:** Kennzeichne automatisierte Konten mit dem **Automated-Label** in den Kontoeinstellungen und halte dich an
  die Automatisierungsregeln (siehe [LEGAL.md](LEGAL.md)).
- **Metriken:** `public_metrics`, je nach Tarif.
- Doku: [X API v2](https://docs.x.com/x-api/introduction),
  [OAuth 2.0 mit PKCE](https://docs.x.com/resources/fundamentals/authentication/oauth-2-0/authorization-code)

### Reddit

- **Was du brauchst:** eine App vom Typ **web app** unter <https://www.reddit.com/prefs/apps>. Scopes:
  `identity read submit`. Beachte die Data-API-Bedingungen von Reddit; für manche Nutzungen musst du API-Zugang erst
  beantragen.
- **Einstellungen pro Konto:** Subreddit, ggf. Flair (manche Subreddits verlangen eines) und optional ein eigener
  **User-Agent**. Reddit verlangt einen eindeutigen User-Agent. Lässt du das Feld leer, nimmt ZenitCast
  `web:<Host>:zenitcast:<Version>`, also den Host aus `ZENITCAST_PUBLIC_URL` (ohne Port) und die ZenitCast-Version,
  z. B. `web:cast.example.com:zenitcast:v1.2.3` (Builds aus `main` melden z. B. `edge-<Commit>`). Reddit bevorzugt
  eigene Angaben mit deinem Benutzernamen im Format `<plattform>:<app-id>:<version> (by /u/<benutzername>)`.
- **Rate-Limits:** ZenitCast liest die Rate-Limit-Header und wartet, bis das Fenster zurückgesetzt ist.
- **Metriken:** Score, Kommentare, Upvote-Anteil.
- Doku: [Reddit API](https://www.reddit.com/dev/api/), [OAuth2](https://github.com/reddit-archive/reddit/wiki/OAuth2),
  [Data API Wiki](https://support.reddithelp.com/hc/en-us/articles/16160319875092-Reddit-Data-API-Wiki)

### Meta: Facebook-Seite und Instagram

Du kannst Instagram-Business-Konten und Facebook-Seiten per **1-Klick-Verbindung** oder klassisch im manuellen Modus anbinden (**3-Minuten-Quickstart, Bild-Hosting, Sicherheit & Troubleshooting:** [INSTAGRAM_ONE_CLICK.md](INSTAGRAM_ONE_CLICK.md)):

- **1-Klick-Verbindung (empfohlen):** Unter **Konten → Konto verbinden → Meta** (oder via **`Strg+K` / `⌘K` → „Instagram 1-Klick verbinden“**):
  1. Einmalig Meta-App anlegen, die fertige Redirect-URL `https://<host>/api/oauth/meta/callback` eintragen sowie App-ID und App-Secret (write-only, verschlüsselt gespeichert) hinterlegen.
  2. Auf **„Mit Instagram / Meta verbinden (1-Klick)“** klicken (optional mit Auto-Connect bei genau 1 neuem Instagram-Business-Konto).
  3. Bei mehreren Konten gewünschte Instagram-Business-Accounts und Facebook-Seiten per Klick auswählen (**„Ausgewählte Konten verbinden“**) — keine manuelle ID-Suche nötig! Bereits verbundene Konten sind mit **„Bereits verbunden“** markiert; Anzeigename und optionale Fallback-Bild-URL lassen sich jederzeit inline über **„Einstellungen“** anpassen.
  - Der bisherige manuelle OAuth-Modus bleibt über den Umschalter **„Manuell“** als Fallback erreichbar.
- **Was du brauchst:** eine App im [Meta for Developers](https://developers.facebook.com/apps/)-Portal (Typ Business)
  mit Facebook Login, eine Facebook-Seite und für Instagram ein **professionelles Instagram-Konto** (Business oder
  Creator), das mit dieser Seite verknüpft ist. Berechtigungen: `pages_show_list`, `pages_read_engagement`,
  `pages_manage_posts`, `read_insights`, `instagram_basic`, `instagram_content_publish`, `instagram_manage_insights`,
  `business_management`. Für den Einsatz außerhalb deiner eigenen Testrollen braucht die App das **App Review** von Meta.
- **Ziel pro Konto:** `page` (Standard) oder `instagram`.
- **Automatisches Bild-Hosting für Instagram:** Instagram erlaubt keine reinen Textposts und benötigt eine öffentliche `https://`-Medien-URL. ZenitCast liefert ausgewählte fertige Bilder und Videos automatisch über **HMAC-signierte, 15 Minuten gültige `https://`-URLs** aus (`GET /api/media/public/{id}` — erfordert `ZENITCAST_PUBLIC_URL` mit `https://`; PNG/GIF werden automatisch mit weißem Hintergrund nach JPEG konvertiert). Eine statische Fallback-`imageUrl` (HTTPS/JPEG) kann zusätzlich in den Kontoeinstellungen hinterlegt werden.
- **Instagram: höchstens 50 Posts in 24 Stunden.** Meta erlaubt pro Instagram-Konto höchstens 50 über die API
  veröffentlichte Posts in einem rollierenden 24-Stunden-Fenster. ZenitCast prüft diese Grenze beim Planen noch nicht.
  Plane für ein Instagram-Konto deutlich weniger Posts pro Tag. Einen Post über der Grenze veröffentlicht Meta nicht;
  der Termin schlägt mit der Meldung von Meta fehl.
- **Metriken:** Reaktionen, Kommentare, Shares und Insights (wenn erlaubt).
- Doku: [INSTAGRAM_ONE_CLICK.md](INSTAGRAM_ONE_CLICK.md),
  [Pages API: Posts](https://developers.facebook.com/docs/pages-api/posts),
  [Instagram Content Publishing](https://developers.facebook.com/docs/instagram-platform/content-publishing),
  [App Review](https://developers.facebook.com/docs/resp-plat-initiatives/individual-processes/app-review)

## 11. Kampagnen und UTM-Links

Unter **Kampagnen** (Editor) legst du Kampagnen mit Namen, Kürzel (Slug), Beschreibung und Zeitraum an. Ideen, Posts
und Quellen können einer Kampagne zugeordnet werden.

Jeder Link in einem Post bekommt automatisch UTM-Parameter:

| Parameter | Wert |
|---|---|
| `utm_source` | Plattform, z. B. `mastodon` |
| `utm_medium` | `social` |
| `utm_campaign` | Kürzel der Kampagne (nur wenn eine zugeordnet ist) |

Vorhandene UTM-Parameter in der Ziel-URL werden ersetzt, alle anderen Parameter bleiben erhalten. So siehst du in
deinem Analytics-System, welche Plattform und Kampagne wie viele Besuche gebracht hat.

**Slug ändern:** Der Slug landet beim Erzeugen der Entwürfe in deren Links. Sobald ein Entwurf der Kampagne einen
Link hat, lässt sich der Slug nicht mehr ändern. Sonst zählen Klicks auf bereits veröffentlichte oder geplante Links
nicht mehr zur Kampagne. Name, Beschreibung, Zeitraum und Status kannst du weiter ändern. Brauchst du einen neuen
Slug, lege eine neue Kampagne an.

Der **Kampagnenbericht** zeigt pro Plattform Anzahl der Posts, Likes, Shares, Kommentare, Impressionen und Klicks (inkl. barrierefreier **Fortschritts-/Anteilsbalken**).
Darunter stehen die veröffentlichten Posts, neueste zuerst, je 50 pro Seite. Mit **Ältere Posts** und
**Neuere Posts** blätterst du. Die Summen pro Plattform gelten immer für alle Posts der Kampagne. Die Kampagnenliste lässt sich zusätzlich nach **Phase** (**Alle**, **Aktiv**, **Geplant**, **Abgeschlossen**) filtern; über **Bericht als CSV** exportierst du den aktiven Bericht formel-sicher (neutralisiert führende `=`, `+`, `-`, `@`, `\t`, `\r`).

**Meta: Aufrufe statt Impressionen.** Meta liefert statt Impressionen inzwischen Aufrufe (Facebook
`post_media_view`, Instagram `views`). Aufrufe zählen auch wiederholtes Ansehen und sind nicht mit älteren
Impressionen vergleichbar. ZenitCast speichert bei jedem Abruf, welche der beiden Zahlen es ist. Enthält die Summe
einer Plattform beide, weist der Bericht darauf hin. Vergleiche solche Werte nicht direkt miteinander.

**Klicks aus dem Analytics-System:** Ist ein Analytics-Provider angebunden, ruft ZenitCast einmal täglich die Klicks
des Vortags für jede aktive Kampagne ab. War ZenitCast eine Zeit lang nicht in Betrieb, holt es die verpassten Tage
nach dem Start nach (höchstens 31 Tage zurück). Nach dem Ende einer Kampagne sammelt ZenitCast ihre Klicks noch
30 Tage weiter, so lange wie auch die Kennzahlen der Posts abgerufen werden. Danach nicht mehr. Deaktivierte
Kampagnen werden nicht abgefragt.

## 12. Übersicht und Kennzahlen

**Schnellnavigation (Command Palette):** Mit **Strg+K** (macOS: **⌘K**) öffnest du überall die rollenbewusste Befehlspalette mit Sofortsuche nach Seiten und Stichwörtern (z. B. `discord`, `plan`, `audit`) sowie Tastaturnavigation (`↑`/`↓`/`Enter`/`Esc`).

Die **Übersicht** zeigt auf einen Blick:

- den System-Status (Discord-Bot, Medienspeicher, Hinweis auf **Strg+K** / **⌘K**),

- wie viele Entwürfe auf Freigabe warten,
- die nächsten geplanten Posts,
- fehlgeschlagene Veröffentlichungen,
- wie viele neue Ideen auf deine Entscheidung warten (**Neue Ideen**),
- den Status der LLM-Adapter (nicht bereite und nicht installierte getrennt gezählt, mit Link zu **LLM**, wenn keiner
  **Bereit** ist),
- die zuletzt veröffentlichten Posts.

**Erste Schritte** (nur für Admins): Solange die Einrichtung nicht fertig ist, zeigt die Übersicht oben eine Liste mit
Links und dem Stand jedes Schritts (**Erledigt**, **Offen** oder **Optional**):

1. LLM-CLI installieren und anmelden (erledigt, sobald ein Adapter **Bereit** (`UP`) ist),
2. Plattform-Konto verbinden (erledigt, sobald ein Konto verbunden ist),
3. Quelle anlegen (optional),
4. Idee annehmen, Entwurf freigeben und planen (erledigt, sobald ein Post geplant oder veröffentlicht ist).

Sind die Pflichtschritte erledigt, verschwindet die Liste.

**Der Worker läuft nicht.** Meldet sich der Worker nicht mehr, zeigt die Übersicht oben eine rote Warnung: Quellen
werden dann nicht abgerufen und geplante Posts nicht veröffentlicht. Prüf den Worker-Container und seine Logs
(`docker compose logs worker` bzw. `kubectl -n zenitcast logs deploy/zenitcast-worker`).

**Plattform-Metriken** werden nach 1 Stunde, 24 Stunden, 7 Tagen und danach wöchentlich bis 30 Tage abgefragt und als
Momentaufnahmen gespeichert. Was es gibt, hängt von der Plattform ab (siehe [10](#10-plattformen-verbinden)).

### Event-Radar

Auf der **Übersicht** (`/`) bündelt das **Event-Radar** (`GET /api/events/upcoming?days=90`) kommende Anlässe der nächsten 90 Tage in der Zeitzone `Europe/Berlin`, damit saisonale Beiträge und Kampagnen rechtzeitig geplant werden:

- **Saisonaler & Gaming-Kalender (DACH):** Erkennt feste und bewegliche Termine automatisch — darunter **Ostern**, **Weihnachten** (inkl. Advent), **Silvester**, **Neujahr**, **Halloween**, **Black Friday / Cyber Monday** sowie die **Gamescom**-Woche.
- **Automatischer Abgleich mit Zenit-Hosting:** Führt den Kalender live mit aktuellen Zenit-Hosting-Signalen aus Kontext-Feeds, Quellen und Kampagnen zusammen: **Aktionen & Rabatte** (verknüpfte Feiertags-Aktionen erscheinen als kombinierte Karte mit verifiziertem Rabattcode und Konditionen), **Kampagnen**, **Game-Releases** und **Status-Hinweise**. Liegt für einen Feiertag keine aktive Zenit-Hosting-Aktion vor, greift eine feste Schutzregel: ZenitCast erfindet weder Rabatte noch Gutscheincodes.
- **Filter & 1-Klick-Produktion:** Über die Filter-Chips **Alle**, **Zenit-Hosting**, **Saison & Feiertage** und **Mit Aktion** grenzt du die Ansicht gezielt ein. Countdown-Badges (**Heute**, **Läuft gerade**, **Morgen**, **In X Tagen**) und Quellen-Badges zeigen sofort die Dringlichkeit. Editoren und Admins starten direkt an jeder Karte per 1 Klick ein vertontes **Event-Reel mit Stimme** (`POST /api/autopilot/run` mit `eventId`, `mediaKind: "video"`, `includeAudio: true`) oder einen **Event-Beitrag** (`mediaKind: "image"`). Der erzeugte Entwurf landet zur Prüfung unter **Freigabe** (`/review`).

### Insights & Autopilot (`/insights`)

Auf der Seite **Insights & Autopilot** wertet ZenitCast deine veröffentlichten Beiträge plattformübergreifend aus (filterbar nach Zeitraum wie `7T`, `30T`, `90T`, `1J` und Plattform):

- **Period-over-Period-KPIs, Deltas & Datenaktualität:** Vergleicht die aktuelle Periode direkt mit der unmittelbar vorhergehenden Periode – inklusive **Reichweite** (+ Delta `%`), **Engagement-Rate** (+ Prozentpunkt-Delta `Pp`, Interaktionen & Saves), **Veröffentlichte Beiträge** (+ Delta `%`), **Top-Format** sowie eines responsiven Trend-Diagramms. Die Aktualitätsanzeige zeigt die Abdeckung (`postsWithMetrics` von allen veröffentlichten Beiträgen) sowie den Zeitpunkt des letzten Metrik-Abrufs (`lastMetricFetchedAt`) und weist darauf hin, wenn Beiträge noch keine abgerufenen Kennzahlen besitzen.
- **Mindeststichprobe & Low-Sample-Warnung:** Die Insights-Engine arbeitet mit einer empfohlenen Mindeststichprobe von **5 Beiträgen** (`minRecommendedSample = 5`). Bei weniger als 5 Beiträgen im gewählten Fenster erscheint eine **Low-Sample-Warnung**, damit Einzelwerte nicht überinterpretiert werden.
- **Format-, Pillar-, Plattform- & Hashtag-Analysen:** Sortierbare Tabellen und Balkenvergleiche schlüsseln Reichweite, Engagement-Rate und Median-/Durchschnitts-Score nach **Content-Format** (`Live-Chrome-Reel`, `Motion-Reel`, `4:5 Feed-Post`, `Video / Mux`, `Audio`, `Text-Post`), **Content-Pillars**, **Plattformen** (`Plattform-Vergleich`) und **Top-Hashtags** auf.
- **Wochentag × Uhrzeit-Heatmap (`Europe/Berlin`):** Zeigt die Performance nach Wochentag (Mo–So) und Zeitblöcken in der Zeitzone `Europe/Berlin`, hebt den besten Slot hervor und lässt sich vollständig per Tastatur navigieren.
- **Pipeline- & Produktions-Gesundheit:** Eine eigene Betriebs-Sektion (getrennt von Social-Performance) zeigt Veröffentlichungs-Erfolgs- und Fehlerquote, die echte durchschnittliche **Medien-Renderzeit**, LLM-Erfolgsquote, durchschnittliche LLM-Dauer, Zeichenvolumen sowie Medien-Kostenhinweise.
- **Empfehlungen, Anomalien sowie Top- & Flop-Beiträge:** Neben datenbasierten deutschen Handlungsempfehlungen hebt ZenitCast statistische **Ausreißer (Anomalien)** relativ zum Median hervor und bietet einen Umschalter zwischen **Top-Beiträgen** und **Flop-Beiträgen** (inkl. Direktlink zum Entwurf und Originalbeitrag).
- **CSV- & JSON-Export:** Über **CSV exportieren** lädst du die Auswertung als UTF-8-CSV (mit BOM und Formelschutz gegen Tabellenkalkulations-Injection) herunter; über **JSON exportieren** erhältst du das vollständige Bundle (Overview, Breakdown, Empfehlungen und Beiträge).
- **Kennzahlen synchronisieren (Editor/Admin):** Über **Kennzahlen synchronisieren** stoßen Editoren und Admins bei Bedarf sofort einen frischen Metrik-Abruf über alle verbundenen Plattformen an (für Reviewer ausgeblendet). Cooldown, Rate-Limit (`429`) und Single-Flight-Schutz (`409`) verhindern parallele Sync-Stürme und schützen die Plattform-Quotas.
- **Hinweis zu Discord-Kennzahlen:** Sobald Discord-Daten vorliegen, blendet ZenitCast einen Hinweis ein: Reaktionen zählen als Likes und Thread-Nachrichten als Kommentare; Impressionen, Klicks und Shares liefert Discord grundsätzlich nicht (daher `0`). Kennzahlen werden nur für Bot-Konten abgerufen, nicht für Legacy-Webhooks. Ist nach Discord gefiltert und es gibt noch keine Daten, weist der Leerzustand ebenfalls darauf hin.
- **Täglicher Post (Autopilot) & Feedback-Guardrails:** Zeigt Status (**Aktiv** / **Pausiert**), geplante Uhrzeit samt Zeitzone, Rückblick-Fenster, Tageslimit, Zielplattformen, bevorzugten Medientyp (`auto` nutzt die Insights-Signale), **Auto-Freigabe: Aus (Sicher)** als Standard sowie die Historie der Läufe. Editoren können über **Manuell auslösen** sofort einen Lauf mit optionalem Themen-Hinweis, Medientyp und optionalem Audio starten (Reviewer sehen den Bereich schreibgeschützt). Die deterministischen **Autopilot-Feedback-Guardrails** greifen erst ab mindestens **8** Beiträgen und mindestens **3** Beiträgen je Gruppe (kleinere Gruppen bleiben neutral `1.0`), begrenzen Pillar-Multiplikatoren strikt auf **`[0.75, 1.35]`**, schützen selten gewählte aktive Säulen per **Starvation-Schutz** vor Verdrängung und begrenzen per **70-%-Format-Mix-Cap** (über die letzten 10 abgeschlossenen Läufe) den Anteil eines einzelnen Formats.

Für den Betrieb gibt es `GET /metrics` im Prometheus-Format sowie `/healthz` und `/readyz`.

## 13. Interaktive Community & Engagement

Unter **Community & Interaktion** (`/community`) steuerst du alle interaktiven Workflows für Discord und optional Instagram – von Gutschein-Aktionen über Hilfe & FAQ bis zu DM-Vorlagen und dem Live-Aktivitätslog.

### Discord-Slash-Commands

Nach dem Sync über **Konten → Discord-Bot → Slash-Commands synchronisieren** stehen unter `/zenitcast` zusätzlich diese öffentlichen Community-Befehle bereit:

| Befehl | Funktion |
|---|---|
| `/zenitcast hilfe [thema]` | Durchsucht aktive FAQ-Einträge nach Thema oder Stichwort und zeigt passende Antworten inkl. optionalem Aktions-Link. |
| `/zenitcast gutschein [aktion]` | Gibt einen verfügbaren Gutschein-Code für die angegebene Aktion (oder den Standard-Gutschein) aus – bevorzugt per DM, sonst als Ephemeral-Antwort. |
| `/zenitcast tarife` | Zeigt die konfigurierten Zenit-Hosting-Tarife und Produkte mit dem eingestellten Einleitungstext. |
| `/zenitcast support` | Öffnet ein interaktives **Support-Modal**, in dem Mitglieder ihr Anliegen erfassen. Die Anfrage wird mit Ticket-Präfix (Standard `ZC`) formatiert und an den Eskalations-Kanal weitergeleitet. |

### Interaktive Buttons & Support-Modal

Für Discord-Beiträge lassen sich direkt im Entwurf (`options.discord`) oder über die globalen Standardwerte aktivieren:

- **Gutschein holen** (`zc_community:voucher:<slug>`): löst den verknüpften Gutschein direkt per Button-Klick aus.
- **Hilfe** (`zc_community:help:general`): öffnet die interaktive Hilfe-/FAQ-Übersicht.
- **Feedback** (`zc_community:feedback:post`): öffnet das Feedback-/Support-Modal zur schnellen Rückmeldung.
- **Optionaler CTA-Link-Button:** verweist auf die Kampagnen- oder Produkt-URL (insgesamt max. 5 Buttons pro Aktionszeile).

### Auto-Reaktionen

Unter **Übersicht & Einstellungen** definierst du Standard-Emojis (z. B. `🔥, 🚀, ❤️`). Sie werden nach dem Veröffentlichen im Best-Effort-Modus als Reaktionen gesetzt (bis zu 10 deduplizierte Emojis pro Beitrag). Pro Entwurf kannst du die Reaktionen über `options.discord.autoReactions` überschreiben. Schlägt eine Reaktion fehl (z. B. wegen fehlender Rechte), bleibt der veröffentlichte Beitrag trotzdem erhalten.

### DMs & Ephemeral-Fallback

- Gutschein-Codes und ausführliche Antworten verschickt ZenitCast bevorzugt als **Direktnachricht (DM)**, damit Codes nicht öffentlich im Kanal landen.
- Hat ein Mitglied DMs deaktiviert, greift bei aktiviertem **Ephemeral-Fallback** automatisch eine nur für dieses Mitglied sichtbare Antwort im Kanal.
- Ein konfigurierbarer **Cooldown pro Benutzer** (Sekunden) schützt vor Spam bei wiederholten Klicks.
- Mit den **Discord-Diagnosetools** auf dem ersten Tab prüfst du **Test-DM senden** und **Test-Reaktionen hinzufügen** direkt mit echten Snowflake-IDs.

### Gutschein-Pools

Im Tab **Gutscheine** verwaltest du Kampagnen in zwei Modi:

- **Shared (`shared`):** Ein gemeinsamer Code für alle Berechtigten (optional mit `maxClaims`, `0` = unbegrenzt).
- **Unique Pool (`unique_pool`):** Eine Liste einmaliger Codes (ein Code pro Zeile); jeder Claim verbraucht genau einen Code.

Beide Modi unterstützen Laufzeiten (`Gültig ab` / `Gültig bis`), `Limit pro Benutzer` und einen `Cooldown`. Über **Claims ansehen** prüfst du ausgegebene Codes (standardmäßig maskiert, einzeln einblendbar) sowie den Zustellstatus (**DM gesendet** / **Ephemeral-Fallback**). Rohe Gutschein-Codes werden niemals ins Server-Log oder Audit-Log geschrieben.

### Instagram-DM-Vorlagen

Im Tab **Instagram & DM-Vorlagen** pflegst du:

- **Striktes Opt-in:** Das Instagram-Community-Modul und automatische Kommentar-Antworten sind standardmäßig deaktiviert (`false`) und nehmen **keine globalen Änderungen an bestehenden Meta-OAuth-Scopes** (`DefaultScopes`) vor.
- **Kommentar-Keywords:** z. B. `rabatt`, `code`, `gutschein`, `preis`, `hilfe`, `support`, `tarif`.
- **DM-Vorlagen:** vier deutsche Vorlagen (`Gutschein-DM`, `FAQ-DM`, `Willkommens-DM`, `Support-Bestätigung`) mit klickbaren Platzhaltern: `{{user}}`, `{{title}}`, `{{discount}}`, `{{code}}`, `{{url}}`, `{{footer}}`.

### Live-Aktivitätslog

Der Tab **Live-Aktivitätslog** zeigt alle ausgeführten Community-Aktionen (Befehle, Gutschein-Claims, FAQs, Diagnose-Tests) filterbar nach **Plattform**, **Typ** und **Anzahl** inklusive Ergebnis-Status und Latenz.

## 14. Fehlerbehebung

### Adapter steht auf `PAUSED`

Der Anbieter hat ein Nutzungslimit gemeldet. ZenitCast pausiert den Adapter bis zur gemeldeten Reset-Zeit (sonst 60
Minuten) und leitet Aufträge an den nächsten Adapter im Routing weiter.

- Warte die Reset-Zeit ab – der Adapter läuft danach von selbst wieder.
- Ist das Limit schon früher wieder frei (z. B. nach einem Tarifwechsel), klick auf **Pause aufheben**.
- Liegt die Pause um ganze Stunden daneben: Uhrzeiten ohne Zone (z. B. „resets 2am“) liest der Worker in seiner
  Zeitzone, ohne Einstellung UTC. Setz am Worker `TZ` auf die Zeitzone deines CLI-Kontos (siehe
  [DEPLOYMENT.md](DEPLOYMENT.md#environment-variables)).
- Pausiert es oft: Verteil die Aufgaben im Routing auf mehrere Adapter oder senk die Parallelität im Dokument `llm`.

### Adapter steht auf `NOT_LOGGED_IN`

Die Anmeldung der CLI ist abgelaufen oder ungültig. Melde dich unter **LLM → Adapter** neu an (siehe
[3.2](#32-anmelden)) und klick danach auf **Prüfen**. Fehlgeschlagene Jobs kannst du unter **LLM → Jobs** erneut starten.

### Plattform-Token abgelaufen oder Konto getrennt

Tokens werden normalerweise automatisch erneuert. Hat jemand den Zugriff der App widerrufen, das Passwort geändert oder
die Seitenrolle verloren, schlagen Veröffentlichungen mit einem Berechtigungsfehler fehl.

Nach so einem Fehler markiert ZenitCast das Konto als abgelaufen, und weitere Termine dieses Kontos schlagen sofort
fehl, bis es wieder verbunden ist.

1. Unter **Konten** auf **Testen** klicken. Gelingt der Test, ist das Konto wieder verbunden.
2. Schlägt der Test fehl: Konto neu verbinden. Das legt derzeit ein neues Konto an; Entwürfe, die am alten Konto
   hängen, stellst du im Entwurf auf das neue Konto um und planst sie neu.
3. Danach die fehlgeschlagenen Termine erneut anstoßen.

### Veröffentlichung fehlgeschlagen

Unter **Termine** bzw. in der Übersicht siehst du Termine mit Status `FAILED` und die Fehlermeldung.

- **Inhalt abgelehnt** (zu lang, Bild fehlt, Subreddit verlangt Flair): Entwurf anpassen. Danach muss er neu
  freigegeben und geplant werden.
- **Berechtigung/Token:** siehe oben.
- **Vorübergehender Fehler:** ZenitCast hat bereits automatisch wiederholt. Ist die Ursache behoben, klick auf
  **Erneut versuchen** (Reviewer).
- **Plattform deaktiviert / nicht gesendet:** Steht am Termin „Nicht an die Plattform gesendet“, ist der Post nie
  rausgegangen, z. B. weil die Plattform unter **Einstellungen → Konfiguration** (`platforms`) deaktiviert wurde. Den
  genauen Grund zeigt der **Verlauf** des Entwurfs. Aktiviere die Plattform und plane den Post erneut ein.
- **Verpasst:** Der Termin war beim Senden zu lange überfällig (siehe [9](#9-veröffentlichen)); der Grund steht im
  **Verlauf** des Entwurfs. Plane ihn neu oder sende ihn mit **Erneut versuchen** sofort.
- **Discord hat nicht geantwortet:** Prüfe den Kanal, bevor du erneut sendest (siehe [Discord](#discord)).
- **„Die Adresse des Servers ist nicht erlaubt (lokale oder interne Adresse).“** ZenitCast verbindet sich nie mit
  lokalen Adressen (z. B. `127.0.0.1`), Link-Local- oder Cloud-Metadaten-Adressen. Prüfe die Instanz-URL des Kontos.
  Server in deinem privaten Netz (z. B. `192.168.x.x`, `10.x.x.x`) sind erlaubt.

Vorsicht bei **Meta**: Die Graph API kennt keinen Idempotency-Key. Ist ein Versuch nach einem Timeout auf der Plattform
doch angekommen, entsteht beim erneuten Versuch ein Duplikat. Prüf die Seite, bevor du einen Meta-Post wiederholst.

### Keine neuen Ideen

- Ist die Quelle aktiv und läuft der Abruf ohne Fehler? Die letzte Fehlermeldung steht an der Quelle. Steht dort „Der
  Abruf ist wegen eines internen Fehlers fehlgeschlagen. Details stehen im Server-Log.“, findet der Betrieb die
  Ursache im Log der App (`source poll failed` mit der ID der Quelle).
- Neue Einträge werden über ihre Adresse erkannt. Stellt ein Feed von `http` auf `https` um oder hängt
  Tracking-Parameter (`utm_*` usw.) an, entstehen keine doppelten Einträge – aber auch keine neuen Ideen für schon
  bekannte Artikel.
- Ist „Ideen automatisch erzeugen“ an? Für einzelne Einträge ohne Ideen nutzt du **Ideen erzeugen** in der Quelle.
- Ist mindestens ein Adapter **Bereit** (`UP`)?

### KI-Kommentar pro Beitrag (Entwurfs-Editor)

Direkt in jedem Entwurf unter **Prüfung → Entwurf öffnen** (`/review/:id`) findest du das Panel **KI-Kommentar für diesen
Beitrag**. Dort kannst du der KI konkret sagen, was geändert werden soll (z. B. *„Anderes Bild: dunkle Minecraft-Welt bei
Nacht statt Textkarte“*):

- **Neues Bild erstellen** — generiert sofort eine neue Bild-Alternative mit deinem Kommentar (optional mit gewähltem
  Anbieter: Automatisch, Social-Card, Gemini, OpenAI oder OpenArt).
- **Neues Reel mit Stimme** — erzeugt ein neues vertikales 9:16-Reel inkl. sprecher-synchroner Dauer, Untertiteln und
  wählbarem Audio-Modus (`voiceover_bed` mit Sidechain-Ducking oder `voiceover`).
- **Text überarbeiten** / **Text & Bild neu** — startet eine KI-Überarbeitung des Beitrags auf Basis deines Kommentars.
- Alle KI-Kommentare werden dauerhaft im **Verlauf** protokolliert und können per **Wiederverwenden** erneut angepasst
  werden.

### Weitere Hilfe

Logs der App und des Workers (`docker compose logs app worker`, mit Helm `kubectl -n zenitcast logs
deploy/zenitcast-app` und `deploy/zenitcast-worker`) und das Audit-Log (Admin; filterbar über Kategorie-Chips **Alle**, **Discord**, **Entwürfe**, **Medien**, **Konten**, **Konfiguration**, **Benutzer** sowie formel-sicher als **CSV** oder **JSON** exportierbar) helfen bei der
Ursachensuche. Fehler im Projekt meldest du auf GitHub; Sicherheitslücken meldest du vertraulich, siehe
[SECURITY.md](../SECURITY.md).
