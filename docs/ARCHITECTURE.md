# ZenitCast – Architektur

> Status: **Entwurf zur Abstimmung**. Offene Punkte sind in [Abschnitt 17](#17-offene-fragen) gesammelt.
> Bis zur Bestätigung wird kein Anwendungscode geschrieben.

ZenitCast erzeugt aus vorhandenen Quellen (Blog, Changelog, Status, Angebote, manuelle Ideen) Social-Media-Posts,
lässt sie von Menschen freigeben, veröffentlicht sie zeitgesteuert über offizielle Plattform-APIs und misst den Erfolg.

Leitlinien:

1. **LLM per CLI, nicht per API.** Text entsteht über lokal installierte, eingeloggte Agent-CLIs (`claude`, `agy`) als
   Unterprozess. Keine LLM-API-Keys im Code oder in der Konfiguration.
2. **Nichts ohne Freigabe.** Jeder Post durchläuft die Freigabe-Queue. Auto-Freigabe ist pro Quelle optional, Standard aus.
3. **Nur offizielle APIs.** Veröffentlichung und Metriken ausschließlich über offizielle APIs/OAuth bzw. Webhooks.
   Kein Browser-Automatisieren, kein Scraping.
4. **Konfiguration statt Code.** Adapter, Routing, Marke, Plattformen, Prompts liegen in JSON-Dateien; neue CLIs und
   Strategien ohne Codeänderung.
5. **Plugins mit gemeinsamen Interfaces** für Quellen, LLM-Adapter, Plattform-Connectoren und Analytics.

---

## 1. Systemüberblick

```
                    ┌──────────────────────────── Kubernetes ─────────────────────────────┐
                    │                                                                      │
 Browser ──HTTPS──▶ │  ┌──────────────┐   REST    ┌──────────────────────────────────┐     │
 (Angular-UI)       │  │  frontend    │ ────────▶ │  app  (Spring Boot)              │     │
                    │  │  (nginx)     │           │  - REST-API / Auth               │     │
                    │  └──────────────┘           │  - Quellen-Poller                │     │
                    │                             │  - Pipeline (Ideen/Entwürfe)     │     │
                    │                             │  - Freigabe, Planung             │     │
                    │                             │  - Scheduler + Publisher         │──────────▶ Plattform-APIs
                    │                             │  - Metrik-Sammler                │     │     (Discord, Mastodon, …)
                    │                             └───────┬──────────────┬───────────┘     │
                    │                                     │              │                 │
                    │                              ┌──────▼─────┐  ┌─────▼──────┐          │
                    │                              │ PostgreSQL │  │   Redis    │          │
                    │                              └────────────┘  └─────▲──────┘          │
                    │                                                    │ LLM-Jobs /      │
                    │                                                    │ Ergebnisse      │
                    │                             ┌──────────────────────┴───────────┐     │
                    │                             │  llm-worker (gleiches Image)     │     │
                    │                             │  - Job-Queue-Consumer (1–2 par.) │     │
                    │                             │  - CLI-Adapter claude / agy      │──────────▶ Anthropic / Google
                    │                             │  - Sandbox-Arbeitsverzeichnisse  │     │     (über die CLIs)
                    │                             │  PVC: cli-home (Login-Daten)     │     │
                    │                             └──────────────────────────────────┘     │
                    └──────────────────────────────────────────────────────────────────────┘
```

**Vorschlag: Trennung `app` ↔ `llm-worker`.** Beide laufen aus demselben Docker-Image, aber in getrennten Pods
(Startprofil `app` bzw. `llm-worker`). Begründung:

- Die CLIs sind Agenten, die grundsätzlich Dateien lesen und Befehle ausführen *könnten*. Der Worker-Pod hat
  **keine** DB-Zugangsdaten, **keinen** Token-Verschlüsselungsschlüssel und **keine** OAuth-Tokens – nur Redis-Zugang
  und das `cli-home`-Volume. Selbst wenn ein Agent ausbricht, ist dort nichts zu holen.
- Die Login-Volumes der CLIs (`ReadWriteOnce`) hängen nur an einem Pod; `app` kann trotzdem skalieren.
- CLI-Abstürze, Speicherspitzen und Timeouts treffen nicht die API.

Kommunikation ausschließlich über Redis (Job rein, Ergebnis raus). Persistiert und geloggt wird von `app`.
(Siehe offene Frage F1 – falls ein einzelner Pod gewünscht ist, läuft der Worker als Modul im selben Prozess.)

---

## 2. Repository-Struktur

```
ZenitCast/
├── backend/                         Spring Boot, Java 21
│   └── src/main/java/de/zenithosting/zenitcast/
│       ├── common/                  Basistypen, Fehler, Clock, JSON-Utils
│       ├── config/                  JSON-Config-Loader, Schema-Validierung, Hot-Reload
│       ├── brand/                   brand.json → BrandContext
│       ├── llm/                     LlmAdapter, CLI-Adapter, Parser, Router, Limit-Erkennung
│       │   ├── queue/               Redis-Job-Queue, Worker, Retry/Backoff
│       │   └── prompt/              Prompt-Builder, Templates, Schema-Validierung
│       ├── source/                  SourcePlugin-SPI + rss/, changelog/, status/, offers/, manual/
│       ├── pipeline/                Ideen- und Entwurfs-Generierung, UTM-Builder
│       ├── review/                  Freigabe-Workflow, Statusmaschine, Audit
│       ├── schedule/                Zeitslots, Wiederholungen, Scheduler
│       ├── publish/                 PlatformConnector-SPI + discord/, mastodon/, (meta/, linkedin/, x/, reddit/, bluesky/)
│       ├── analytics/               Metrik-Sammler, AnalyticsProvider-SPI, Dashboard-Abfragen
│       ├── security/                Auth, Token-Verschlüsselung (AES-GCM), OAuth-Flows
│       └── web/                     REST-Controller, DTOs, OpenAPI
│   └── src/main/resources/db/migration/   Flyway-SQL-Migrationen
├── frontend/                        Angular 22 + zenit-ui
├── config/                          Standard-Konfiguration (JSON) + JSON-Schemas
│   ├── llm-adapters.json
│   ├── brand.json
│   ├── platforms.json
│   ├── sources.json                 Seed für Quellen (danach in DB, per UI pflegbar)
│   ├── prompts/                     Prompt-Templates je Aufgabe
│   ├── examples/zenit-hosting/      Zenit-Konfiguration als Referenz (Open Source: Kern bleibt neutral)
│   └── schemas/                     JSON-Schemas für alle Config-Dateien und LLM-Antworten
├── deploy/
│   ├── docker/                      Dockerfiles (Backend, Frontend)
│   ├── compose/docker-compose.json  lokale Entwicklung: Postgres + Redis
│   ├── k8s/base/                    generische Manifeste (kustomize), ohne interne Hostnamen/Secrets
│   └── helm/zenitcast/              optional
├── tools/fake-cli/                  Fake-CLI für Tests
├── docs/
├── .github/workflows/               öffentliche CI (PRs, auch aus Forks)
└── .gitlab-ci.yml                   interne CI: Image-Build mit CLIs, Deployment
```

Ein Gradle-/Maven-Projekt mit Paketen statt Multi-Modul-Build für den MVP; die Paketgrenzen sind so gewählt, dass
späteres Aufteilen in Module möglich ist (Abhängigkeiten nur über die SPI-Interfaces).

---

## 3. Konfiguration

- Alle fachlichen Konfigurationsdateien sind **JSON**, liegen in `ZENITCAST_CONFIG_DIR` (in K8s: ConfigMap-Mount)
  und werden beim Start gegen ein JSON-Schema aus `config/schemas/` validiert. Ungültige Konfiguration ⇒ Start
  bricht mit klarer Fehlermeldung ab; beim Hot-Reload wird die alte Konfiguration behalten.
- Spring-Infrastruktur-Einstellungen (DB-URL, Redis, Ports) ebenfalls als JSON: eigener `PropertySourceLoader`
  für `application.json` (Spring unterstützt nativ nur `.properties`/`.yaml`), alternativ `SPRING_APPLICATION_JSON`.
- Secrets (DB-Passwort, `ZENITCAST_ENCRYPTION_KEY`, OAuth-Client-Secrets) **nur** per Env-Variable / K8s-Secret,
  nie in JSON-Dateien im Repo.
- Platzhalter `${ENV_NAME}` in JSON-Dateien werden beim Laden aus der Umgebung aufgelöst (z. B. OAuth-Client-IDs).

### 3.1 `llm-adapters.json` (Beispiel)

```json
{
  "$schema": "./schemas/llm-adapters.schema.json",
  "queue": {
    "maxParallel": 1,
    "defaultTimeoutSeconds": 180,
    "retry": { "maxAttempts": 3, "initialBackoffSeconds": 10, "multiplier": 3.0, "maxBackoffSeconds": 300 }
  },
  "sandbox": {
    "baseDir": "/tmp/zenitcast-llm",
    "env": { "passThrough": ["PATH", "LANG", "TZ"], "set": { "HOME": "/data/cli-home" } },
    "maxOutputBytes": 1048576
  },
  "adapters": {
    "claude": {
      "enabled": true,
      "command": "claude",
      "args": ["-p", "--output-format", "json", "--max-turns", "1",
               "--disallowedTools", "Bash,Edit,Write,Read,Glob,Grep,WebFetch,WebSearch,NotebookEdit,Task"],
      "promptVia": "stdin",
      "model": null,
      "modelArg": "--model",
      "timeoutSeconds": 180,
      "parser": "claude-json",
      "limitDetection": {
        "patterns": ["usage limit reached", "rate limit", "quota", "429", "overloaded"],
        "resetTimePattern": "\\|(\\d{10})",
        "defaultPauseMinutes": 60
      },
      "healthCheck": { "command": ["claude", "--version"], "probePrompt": "Antworte nur mit OK.", "probeIntervalMinutes": 60 }
    },
    "antigravity": {
      "enabled": true,
      "command": "agy",
      "args": ["-p", "{prompt}"],
      "promptVia": "arg",
      "model": null,
      "modelArg": "--model",
      "timeoutSeconds": 240,
      "parser": "auto-text-or-events",
      "forbiddenArgs": ["--dangerously-skip-permissions"],
      "limitDetection": {
        "patterns": ["RESOURCE_EXHAUSTED", "quota", "rate limit", "429", "limit reached"],
        "defaultPauseMinutes": 60
      },
      "healthCheck": { "command": ["agy", "--version"], "probePrompt": "Antworte nur mit OK.", "probeIntervalMinutes": 60 }
    }
  },
  "routing": {
    "default":  { "strategy": "primary-fallback", "adapters": ["claude", "antigravity"] },
    "tasks": {
      "ideas":          { "strategy": "primary-fallback", "adapters": ["antigravity", "claude"] },
      "drafts":         { "strategy": "primary-fallback", "adapters": ["claude", "antigravity"] },
      "draft-variants": { "strategy": "fan-out",          "adapters": ["claude", "antigravity"] },
      "rewrite":        { "strategy": "round-robin",      "adapters": ["claude", "antigravity"] }
    }
  }
}
```

Die konkreten CLI-Flags (z. B. `--disallowedTools`, `--max-turns`) werden beim Implementieren gegen die installierten
CLI-Versionen geprüft; weil sie in der Config stehen, sind Anpassungen ohne Release möglich.
`--dangerously-skip-permissions` ist für **alle** Adapter hart verboten (siehe 4.4) – das ist die einzige bewusst
im Code verankerte Regel.

### 3.2 `brand.json` (Beispiel)

```json
{
  "language": "de",
  "address": "du",
  "tone": ["locker", "kompetent", "Gamer-nah", "ehrlich, keine Übertreibungen"],
  "forbiddenPhrases": ["revolutionär", "Game-Changer", "Sie", "100 % Uptime garantiert"],
  "defaultHashtags": ["#ZenitHosting", "#Gameserver"],
  "products": [
    { "id": "gameserver", "name": "Gameserver", "url": "https://zenit-hosting.de/gameserver", "keywords": ["Minecraft", "Rust", "ARK"] },
    { "id": "vserver",    "name": "VServer",    "url": "https://zenit-hosting.de/vserver" },
    { "id": "webhosting", "name": "Webhosting", "url": "https://zenit-hosting.de/webhosting" }
  ],
  "callToActions": ["Jetzt Server mieten", "Schau's dir an"],
  "examples": [ { "platform": "mastodon", "text": "…" } ]
}
```

`brand.json` wird jedem Prompt vorangestellt (adapterunabhängig). Verbotene Formulierungen werden zusätzlich
**nach** der Generierung programmatisch geprüft; Treffer werden im Editor markiert und blockieren die Freigabe nicht,
erzeugen aber eine Warnung.

### 3.3 `platforms.json` (Beispiel)

```json
{
  "mastodon": {
    "enabled": true, "maxLength": 500, "linkCountsAs": 23, "hashtags": { "max": 4, "position": "end" },
    "tone": "etwas ausführlicher, community-orientiert", "defaultSlots": ["Mon-Fri 12:00", "Mon-Fri 18:30"]
  },
  "discord": {
    "enabled": true, "maxLength": 2000, "hashtags": { "max": 0 },
    "tone": "Ankündigung, Emojis erlaubt", "defaultSlots": ["Mon-Sun 17:00"]
  }
}
```

Konten (Instanz-URL, Webhook-URL, OAuth-Tokens) liegen nicht hier, sondern verschlüsselt in der DB (`platform_account`).

---

## 4. LLM-Adapter-System

### 4.1 Interfaces

```java
public interface LlmAdapter {
    String id();                                       // "claude", "antigravity", …
    LlmResult generate(LlmRequest request);            // synchron, wird nur vom Worker aufgerufen
    AdapterHealth health();
}

public record LlmRequest(String task, String prompt, JsonSchema responseSchema, Duration timeout, String model) {}

public sealed interface LlmResult {
    record Success(String rawOutput, String text, JsonNode json, Duration duration) implements LlmResult {}
    record LimitReached(String message, Instant pausedUntil) implements LlmResult {}
    record Timeout(Duration after) implements LlmResult {}
    record InvalidOutput(String rawOutput, String reason) implements LlmResult {}
    record Failure(int exitCode, String stderrExcerpt, String message) implements LlmResult {}
}

public interface OutputParser {                        // per Name in der Config referenziert
    String name();                                     // "claude-json", "plain-text", "json-events", "auto-text-or-events"
    ParsedOutput parse(byte[] stdout);                 // stderr wird NIE übergeben
}
```

Es gibt **eine** generische Implementierung `CliLlmAdapter`, die vollständig aus der Config instanziiert wird.
Neue CLIs = neuer Eintrag in `llm-adapters.json` (+ ggf. ein bestehender Parser). Nur für ein völlig neues
Ausgabeformat braucht es einen neuen `OutputParser` (SPI via Spring-Bean).

### 4.2 Parser

| Parser | Verhalten |
|---|---|
| `claude-json` | Liest das Ergebnisobjekt von `--output-format json` (`type`, `is_error`, `result`, …). `is_error=true` ⇒ Fehler/Limit-Prüfung auf `result`. Antworttext = `result`. |
| `plain-text` | stdout komplett als Antworttext. |
| `json-events` | Zeilenweise JSON-Events (JSONL). Ignoriert `init`/Status/Tool-Events, sammelt Text-/Delta-Events bzw. nimmt das finale Ergebnis-Event; Fehler-Events ⇒ Fehler/Limit-Prüfung. Eventtyp-Namen konfigurierbar (`textEventTypes`, `resultEventTypes`, `errorEventTypes`). |
| `auto-text-or-events` | Prüft, ob die ersten nicht-leeren Zeilen gültige JSON-Objekte mit `type`-Feld sind ⇒ `json-events`, sonst `plain-text`. Für `agy`. |

Danach extrahiert ein gemeinsamer `JsonExtractor` das Antwort-JSON aus dem Antworttext (tolerant gegenüber
```` ```json ````-Fences und Vor-/Nachtext; nimmt das erste vollständige Top-Level-Objekt).

stdout und stderr werden über getrennte Pipes in getrennte, größenbegrenzte Puffer gelesen (eigene Threads,
damit kein Deadlock bei vollen Pipes). **stderr wird nie geparst**, nur für Limit-Erkennung und Logging herangezogen.

### 4.3 Ablauf eines Aufrufs

```
Job aus Redis ─▶ Router wählt Adapter-Kandidaten (Strategie, pausierte Adapter übersprungen)
   └─▶ für Kandidat:
        1. Sandbox-Verzeichnis anlegen (leer, eindeutig, 0700)
        2. Prozess starten: command + args (+ --model), cwd = Sandbox, env = Whitelist
        3. Prompt per stdin oder als Argument; stdout/stderr getrennt einlesen
        4. Timeout ⇒ Prozessbaum beenden (destroy → nach 5 s destroyForcibly)
        5. Limit-Erkennung auf exitCode + stderr + Parser-Fehlertext
             └─ Treffer ⇒ Adapter pausieren (bis Reset-Zeit oder defaultPauseMinutes) ⇒ nächster Kandidat
        6. Parser ⇒ Text ⇒ JsonExtractor ⇒ Schema-Validierung
             └─ ungültig ⇒ EIN Korrektur-Request am selben Adapter (Prompt + Fehler + vorige Antwort)
             └─ wieder ungültig ⇒ InvalidOutput ⇒ nächster Kandidat
        7. Transiente Fehler (Timeout, Exit≠0 ohne Limit) ⇒ Retry mit Backoff (Job geht verzögert zurück in die Queue);
           nach maxAttempts ⇒ nächster Kandidat
        8. Sandbox löschen, Ergebnis + Log-Datensatz nach Redis
   └─▶ alle Kandidaten erschöpft ⇒ Job FAILED, sichtbar im Dashboard, manuell erneut anstoßbar
```

### 4.4 Strategien

| Strategie | Bedeutung |
|---|---|
| `primary-fallback` | Adapter in Listenreihenfolge; nächster nur bei Fehler/Limit/Timeout/ungültiger Antwort. |
| `round-robin` | Startadapter rotiert pro Aufgabe (Zähler in Redis), Rest der Liste als Fallback. |
| `fan-out` | Gleicher Prompt an alle gelisteten Adapter, jedes Ergebnis wird eine eigene Variante (für „zwei Varianten zur Auswahl“). Fehlt ein Ergebnis, bleibt es bei einer Variante. |
| „pro Aufgabe“ | Keine eigene Strategie, sondern `routing.tasks.<task>` mit beliebiger der obigen Strategien. |

### 4.5 Isolation

- Leeres, temporäres Arbeitsverzeichnis pro Aufruf, danach gelöscht.
- Umgebung wird **geleert** und nur aus `sandbox.env` befüllt (kein `DATABASE_URL`, kein Schlüssel, keine Tokens);
  `HOME` zeigt auf das `cli-home`-Volume mit den Login-Daten.
- Werkzeuge werden per CLI-Flags deaktiviert (Claude: `--disallowedTools …`, `--max-turns 1`; Prompts verlangen
  zudem ausdrücklich „keine Werkzeuge, keine Dateien, nur JSON“).
- `--dangerously-skip-permissions` wird vom `CliLlmAdapter` vor dem Start abgewiesen, egal woher es kommt.
- Der Worker-Pod enthält keine Anwendungs-Secrets (siehe Abschnitt 1); Container läuft als Non-Root,
  `readOnlyRootFilesystem`, beschreibbar nur `/tmp` und `cli-home`; NetworkPolicy erlaubt nur Redis + ausgehend HTTPS.

### 4.6 Job-Queue

- Redis Stream `zc:llm:jobs` mit Consumer-Group `llm-worker`; Ergebnisse auf `zc:llm:results`.
- Parallelität: Semaphore mit `queue.maxParallel` (1–2) pro Worker; Worker-Deployment hat `replicas: 1`.
- Verzögerte Retries: Redis ZSET `zc:llm:delayed` (Score = Fälligkeit), ein Mover schiebt fällige Jobs zurück.
- Hängengebliebene Jobs (Pending ohne ACK > Timeout × 2) werden per `XAUTOCLAIM` neu zugestellt.
- Pausen: `zc:llm:paused:<adapter>` mit TTL bis Reset-Zeit, zusätzlich in DB (`llm_adapter_state`) für das Dashboard.

### 4.7 Prompt-Aufbau

```
[1] Markenstimme (aus brand.json gerendert)
[2] Aufgabe (Template aus config/prompts/<task>.txt, Platzhalter {{…}})
[3] Plattformregeln (Länge, Ton, Hashtags, CTA – aus platforms.json)
[4] Eingabedaten (Quellen-Item, Idee, Kampagne)
[5] Ausgabevertrag: JSON-Schema + "Antworte ausschließlich mit einem JSON-Objekt nach diesem Schema.
    Nutze keine Werkzeuge, lies und schreibe keine Dateien."
```

Antwort-Schemas liegen in `config/schemas/llm/` (z. B. `ideas.schema.json`, `draft.schema.json`).
Links mit UTM werden **nicht** vom LLM erzeugt, sondern vom `UtmLinkBuilder` nachträglich gesetzt
(`utm_source=<plattform>&utm_medium=social&utm_campaign=<kampagnen-slug>`), damit sie garantiert korrekt sind.
Das LLM setzt nur einen Platzhalter `{{link}}`.

### 4.8 Logging & Statistik

Jeder Versuch erzeugt einen Datensatz `llm_call` (Adapter, Aufgabe, Modell, Prompt, Roh-Antwort, geparstes JSON,
stderr-Auszug, Status, Dauer, Versuch-Nr., Korrektur-Request ja/nein). Zusätzlich Micrometer-Metriken
(`zenitcast_llm_calls_total{adapter,task,status}`, `zenitcast_llm_duration_seconds`).
Dashboard: Aufrufe, Erfolgs-/Fehlerquote, Ø-Dauer, Limit-Ereignisse und aktueller Pausenstatus pro Adapter.
Aufbewahrung der Prompt-/Antworttexte konfigurierbar (Standard 90 Tage).

---

## 5. Quellen (Plugins)

```java
public interface SourcePlugin {
    String type();                                       // "rss", "changelog", "status", "offers", "manual"
    JsonSchema configSchema();
    List<SourceItemDraft> fetch(SourceConfig cfg, FetchCursor cursor);   // idempotent, liefert nur Neues
}
```

- Poller pro Quelle nach `pollInterval` (Redis-Lock gegen Doppelausführung).
- Deduplizierung über `(source_id, external_id)` bzw. Inhalts-Fingerprint.
- MVP: `rss` (RSS/Atom des Blogs von zenit-hosting.de, ETag/If-Modified-Since) und `manual` (Ideen-Eingabe in der UI).
- Später: `changelog`, `status` (Statusseiten-API/Feed), `offers` (neue Spiele/Angebote) – Format je Quelle offen (F6).
- Pro Quelle: `autoGenerateIdeas` (Standard an), `autoApprove` (Standard **aus**), Standard-Kampagne, Zielplattformen.

---

## 6. Pipeline & Statusmaschine

### 6.1 Ablauf

```
SourceItem ──(LLM: ideas)──▶ Idea [NEW] ──Mensch akzeptiert──▶ Idea [ACCEPTED]
                                                                  │
                                         (LLM: drafts bzw. draft-variants, pro Zielplattform)
                                                                  ▼
                                                     PlatformDraft [DRAFT]
```

Manuelle Ideen steigen direkt bei `Idea [ACCEPTED]` ein. Optional (Config) können Ideen aus bestimmten Quellen
automatisch akzeptiert werden – das betrifft nur die Ideenstufe, nicht die Freigabe von Posts.

### 6.2 Status eines Plattform-Entwurfs

```
           bearbeiten
          ┌─────────┐
          ▼         │
 DRAFT ──────────▶ IN_REVIEW ──freigeben──▶ APPROVED ──planen──▶ SCHEDULED ──fällig──▶ PUBLISHING ──▶ PUBLISHED
   ▲                  │                        │                    │                     │
   │               ablehnen                 zurückziehen        zurückziehen            Fehler
   │                  ▼                        │                    │                     ▼
   └──neu generieren─ REJECTED                 └──────▶ DRAFT ◀─────┘                   FAILED ──retry──▶ SCHEDULED
```

- Übergänge nur über den `ReviewService`; jeder Übergang ⇒ `review_event` (wer, wann, was, Kommentar).
- Jede Bearbeitung nach Freigabe setzt den Status auf `IN_REVIEW` zurück (Freigabe gilt für eine konkrete Version,
  `approved_version` wird gespeichert; der Publisher prüft `version == approved_version`).
- Der Publisher veröffentlicht **ausschließlich** Entwürfe im Status `SCHEDULED` mit gültiger Freigabe.
- Auto-Freigabe (pro Quelle) setzt `APPROVED` mit Akteur `system:auto-approve` und wird im Audit sichtbar.

---

## 7. Planung & Scheduler

- **Zeitslots** pro Plattform/Konto (Wochentag + Uhrzeit, Zeitzone Standard `Europe/Berlin`). „Nächster freier Slot“
  wird beim Planen vorgeschlagen.
- **Wiederholungen** über RFC-5545-RRULEs (z. B. „jeden Montag 18:00, 6×“); jede Ausführung wird als eigener
  `schedule_entry` materialisiert (rollierend, z. B. 30 Tage im Voraus), damit Kalender und Audit eindeutig sind.
  Wiederholte Posts nutzen denselben freigegebenen Text.
- **Ausführung:** Postgres ist die Wahrheit (`schedule_entry.planned_at`), Redis ZSET `zc:schedule` (Score = Zeitpunkt)
  dient als schneller Trigger-Index und wird beim Start und periodisch aus der DB rekonstruiert.
  Ein Tick (alle 15 s) holt fällige Einträge, sichert sie per DB-Statuswechsel (`SCHEDULED → PUBLISHING`,
  optimistisches Locking) und übergibt sie dem Connector.
- **Idempotenz:** Jede Publikation hat einen `idempotency_key`; Connectoren nutzen ihn, wo die API es unterstützt
  (Mastodon: `Idempotency-Key`-Header). Bei Absturz in `PUBLISHING` wird vor einem Retry geprüft, ob bereits eine
  `external_post_id` existiert.
- Retry bei transienten Fehlern (5xx, Netz, 429 mit `Retry-After`), sonst `FAILED` mit Fehlermeldung in der UI.
- Testbarkeit: überall `java.time.Clock` injiziert.

---

## 8. Plattform-Connectoren

```java
public interface PlatformConnector {
    String platform();                                           // "discord", "mastodon", …
    ConnectorCapabilities capabilities();                        // maxLength, Medien, Metriken, OAuth, Löschen
    ValidationResult validate(PostContent content);              // Länge, Hashtags, Medien – vor Freigabe angezeigt
    PublishResult publish(PlatformAccountCredentials account, PostContent content, String idempotencyKey);
    Optional<PostMetrics> fetchMetrics(PlatformAccountCredentials account, String externalPostId);
    default Optional<OAuthFlow> oauth() { return Optional.empty(); }
}
```

| Plattform | Auth | Veröffentlichen | Metriken | Phase |
|---|---|---|---|---|
| Discord | Webhook-URL (verschlüsselt gespeichert) | `POST {webhook}?wait=true` | keine (API liefert keine) | MVP |
| Mastodon | OAuth2 pro Instanz (App-Registrierung) | `POST /api/v1/statuses` + Idempotency-Key | Favs/Boosts/Replies via `GET /api/v1/statuses/:id` | MVP |
| Bluesky | App-Password / OAuth (AT Protocol) | `com.atproto.repo.createRecord` | Likes/Reposts/Replies | Phase 2 |
| Meta (FB/IG) | OAuth, Graph API, Page-/IG-Business-Konto | Page Feed / IG Media Container | Insights | Phase 2 |
| LinkedIn | OAuth2, Organisationsseite | Posts API | Organization Share Statistics | Phase 2 |
| X | OAuth2 (PKCE) | `POST /2/tweets` | public_metrics (je nach API-Tarif) | Phase 2 |
| Reddit | OAuth2 (Script/Web-App) | `/api/submit` | Score/Kommentare | Phase 2 |

Alle Connectoren laufen im `app`-Pod (dort liegen die entschlüsselten Tokens nur im Speicher), über einen gemeinsamen
HTTP-Client mit Timeouts, Rate-Limit-Handling (`Retry-After`) und Logging (ohne Tokens).
OAuth-Callbacks: `/api/oauth/{platform}/callback`; Token-Refresh automatisch vor Ablauf.

---

## 9. Messung

- **Klicks:** Über UTM-Parameter im bestehenden Analytics-System. Ein `AnalyticsProvider`-Plugin fragt dessen API
  nach Klicks/Sessions je `utm_campaign` × `utm_source` ab (System noch zu klären, F3). Ohne Provider zeigt das
  Dashboard nur die Plattform-Metriken.
- **Plattform-Metriken:** Metrik-Sammler ruft `fetchMetrics` gestaffelt ab (z. B. nach 1 h, 24 h, 7 Tagen, dann
  wöchentlich bis 30 Tage) und speichert Snapshots.
- **Dashboard:** pro Kampagne und Plattform: Posts, Reichweite/Impressions (wo verfügbar), Interaktionen, Klicks,
  Top-Posts; zusätzlich LLM-Statistik (Abschnitt 4.8).

---

## 10. Datenmodell (PostgreSQL)

Migrationen mit Flyway (reines SQL). IDs als `uuid`, Zeitstempel als `timestamptz`, flexible Teile als `jsonb`.

```
source              (id, type, name, config jsonb, enabled, poll_interval, auto_generate_ideas, auto_approve,
                     default_campaign_id, target_platforms text[], cursor jsonb, last_polled_at, last_error)
source_item         (id, source_id→source, external_id, title, url, summary, content, published_at,
                     fingerprint, raw jsonb, created_at)                        UNIQUE(source_id, external_id)
campaign            (id, slug UNIQUE  -- = utm_campaign, name, description, starts_at, ends_at, active)
idea                (id, source_item_id→source_item NULL, campaign_id→campaign NULL, title, angle, notes,
                     status [NEW|ACCEPTED|DISCARDED], origin [LLM|MANUAL], llm_call_id→llm_call NULL,
                     created_by, created_at)
post                (id, idea_id→idea, campaign_id→campaign, target_url, created_at)     -- inhaltliche Klammer
platform_draft      (id, post_id→post, platform, account_id→platform_account NULL, variant_no,
                     adapter, llm_call_id→llm_call NULL, text, hashtags text[], link_url, media jsonb,
                     status, version, approved_version NULL, selected bool, warnings jsonb,
                     created_at, updated_at, updated_by)
review_event        (id, draft_id→platform_draft, actor, action, from_status, to_status, comment,
                     draft_version, created_at)
time_slot           (id, platform, account_id NULL, weekday, local_time, timezone, active)
recurrence          (id, draft_id→platform_draft, rrule, timezone, until NULL, max_count NULL)
schedule_entry      (id, draft_id→platform_draft, recurrence_id→recurrence NULL, planned_at,
                     status [PLANNED|DUE|DONE|CANCELLED|FAILED], created_at)
publication         (id, schedule_entry_id→schedule_entry, draft_id, platform, account_id,
                     idempotency_key UNIQUE, external_post_id, external_url, status, attempts,
                     last_error, published_at)
platform_account    (id, platform, display_name, settings jsonb  -- z. B. Instanz-URL,
                     credentials_enc bytea, credentials_iv bytea, key_version, token_expires_at,
                     status, created_at)
metric_snapshot     (id, publication_id→publication, fetched_at, impressions, reach, likes, shares,
                     comments, clicks, raw jsonb)
analytics_snapshot  (id, campaign_id, utm_source, period_start, period_end, clicks, sessions, conversions, raw jsonb)
llm_call            (id, job_id, task, adapter, model, attempt, is_correction, prompt, response_raw,
                     response_json jsonb, stderr_excerpt, status [SUCCESS|INVALID_JSON|TIMEOUT|LIMIT|ERROR],
                     error, duration_ms, created_at)
llm_job             (id, task, status [QUEUED|RUNNING|DONE|FAILED], strategy, request jsonb,
                     result jsonb, correlation jsonb  -- z. B. idea_id, attempts, created_at, finished_at)
llm_adapter_state   (adapter, paused_until, pause_reason, updated_at)
app_user            (id, username, display_name, role [ADMIN|EDITOR|REVIEWER], …)   -- abhängig von F2
```

Kernbeziehungen: `source 1─n source_item 1─n idea 1─n post 1─n platform_draft 1─n schedule_entry 1─1 publication 1─n metric_snapshot`.

---

## 11. Sicherheit

- **Token-Verschlüsselung:** AES-256-GCM, Schlüssel aus `ZENITCAST_ENCRYPTION_KEY` (Base64, 32 Byte), zufälliger IV pro
  Datensatz, `key_version` für Rotation (`ZENITCAST_ENCRYPTION_KEY_<n>` für alte Schlüssel, Re-Encrypt-Job).
- Tokens werden nie geloggt und nie an das Frontend ausgeliefert (nur „verbunden / läuft ab am …“).
- UI-Authentifizierung: siehe F2. Rollen: Admin (Konten, Konfiguration), Editor (Ideen, Entwürfe), Reviewer (Freigabe).
- LLM-Isolation: Abschnitt 1 und 4.5.
- Prompt-Injection aus Quellen (z. B. präparierter Blogtext): Quelleninhalte werden im Prompt klar als Daten
  markiert; da der Agent ohne Werkzeuge läuft und jede Ausgabe menschlich freigegeben wird, ist der Schaden begrenzt.

---

## 12. Frontend (Angular + zenit-ui)

### 12.1 Grundlage

- Angular 22 (passend zu den Peer-Dependencies von zenit-ui), Standalone-Komponenten, Signals, `resource()`,
  Signal Forms – nach den Konventionen aus `zenit-ui/docs/signals.md` und `docs/forms.md`.
- Design-System: [`zenit-ui`](https://github.com/KianHelmrich12/zenit-ui), eingebunden wie dort beschrieben:

  ```bash
  npm install zenit-ui@npm:@zenit-hosting/zenit-ui
  ng generate zenit-ui:ng-add --themes
  ```

- Verbindlich gelten die Regeln aus `zenit-ui/CLAUDE.md` (Hierarchie vor Effekt, Rot nur für Handlungen, Tokens statt
  Hex/Pixel, kein `@angular/material`, keine Verläufe/Schatten außer `shadow-overlay`, Status immer auch als Wort,
  Datum `18.09.2026, 15:55`, Werte in `mono` mit `tabular-nums`). Overlays, Fokusfallen, Drag & Drop aus `@angular/cdk`.
- UI-Texte deutsch, du-Form, aktiv („Entwurf freigeben“, nicht „Weiter“). Emojis sind in der **Oberfläche** tabu,
  in **Post-Inhalten** (z. B. Discord) dagegen erlaubt – das sind Daten, keine UI.
- Arbeitsbereich-Layout wie der Kundenbereich: `body-sm`, AppHeader + Sidebar, PageHeader, Panels mit `space-5` Lücke.

### 12.2 Seiten und zenit-ui-Bausteine

| Seite | Inhalt | Bausteine |
|---|---|---|
| Übersicht | offene Freigaben, nächste geplante Posts, Kampagnen-Kennzahlen, Adapter-Status | `page-header`, `panel`, `metric`, `badge`, `table`/`rows`, `empty-state`, `skeleton` |
| Quellen | Liste, Konfiguration, „Jetzt abrufen“, letzte Einträge | `table`, `dialog`, `field`/`input`/`select`, `toggle` (Auto-Freigabe, Standard aus), `toast` |
| Ideen | Vorschläge annehmen/verwerfen, eigene Idee anlegen, Kampagne zuordnen | `table`, `combobox`, `menu`, `dialog` |
| Freigabe | Entwürfe nach Status; Editor mit Plattform-Vorschau, Zeichenzähler, Warnungen, Variantenvergleich, „Neu erzeugen“, Freigeben/Ablehnen mit Kommentar | `tabs` (Plattformen), `segment` (Variante A/B), native `textarea` im `field`, `alert` (Warnungen), `badge` (Status), `dialog` (Ablehnen) |
| Kalender | Monats-/Wochenansicht, Verschieben per Drag & Drop auf Zeitslots, Wiederholungen | **neu** (siehe 12.3), `cdk/drag-drop`, `dialog`, `select` |
| Kampagnen | anlegen (Slug = `utm_campaign`), Auswertung pro Plattform | `table`, `metric`, Diagramm (siehe 12.3) |
| Konten | Plattform-Konten verbinden (OAuth / Webhook-URL), Status, Ablauf | `panel`, `setting`, `badge`, `alert` |
| LLM | Adapter-Status, Pause aufheben, Aufruf-Log mit Prompt/Antwort, Fehlerquoten | `table`, `console` (Prompt/Antwort/stderr in `mono`), `disclosure`, `pagination` |
| Einstellungen | aktive JSON-Konfiguration inkl. Validierungsstatus, Zeitslots | `console`, `spec-list`, `alert` |

### 12.3 Lücken in zenit-ui

zenit-ui enthält (Stand 0.2.4) **keinen Kalender** und **kein allgemeines Diagramm** (nur `cost-chart`).
Vorschlag: Beide zunächst in ZenitCast unter `frontend/src/app/shared/` bauen, strikt mit den zenit-ui-Tokens
(`chart-1`…`chart-4`, Legende, Werte im Tooltip) und den Komponentenregeln. Wenn sie sich bewähren, als Beitrag
nach zenit-ui verschieben (F11).

### 12.4 API

REST-API unter `/api/**`, dokumentiert per OpenAPI; das Frontend generiert seinen typisierten Client daraus.
Frontend-Tests mit Vitest (wie zenit-ui), E2E mit Playwright + axe für den Freigabe-Flow.

---

## 13. Deployment & Betrieb

### 13.1 Infrastruktur im Cluster

- **PostgreSQL und Redis sind vorhanden** und werden nicht von ZenitCast mitgebracht. Verbindung ausschließlich per
  Konfiguration/Secret (`ZENITCAST_DB_URL`, `ZENITCAST_DB_USER`, `ZENITCAST_DB_PASSWORD`, `ZENITCAST_REDIS_URL`).
  ZenitCast nutzt eine eigene Datenbank/ein eigenes Schema und ein Redis-Key-Präfix (`zc:`, konfigurierbar), damit es
  sich die vorhandenen Instanzen mit anderen Diensten teilen kann.
- Für lokale Entwicklung und für Fremdnutzer des Open-Source-Projekts: `deploy/compose/docker-compose.json`
  (Compose akzeptiert JSON) mit Postgres und Redis.

### 13.2 Docker-Images

- Multi-Stage-Build: Backend (JRE 21) und Frontend (statische Dateien hinter nginx) als zwei Images:
  `zenitcast` (Rollen `app` und `llm-worker` per `ZENITCAST_ROLE`) und `zenitcast-frontend`.
- Non-Root-User `zenitcast`; `HOME=/data/cli-home` (Volume) für die CLI-Login-Daten.
- **CLIs und Lizenz:** `claude` (Claude Code) ist proprietäre Software von Anthropic, für `agy` ist die Weitergabe
  ebenfalls nicht geklärt. Ein **öffentlich** verteiltes Image mit eingebauten CLIs wäre eine Weitergabe dieser
  Software. Deshalb:
  - Das Dockerfile installiert die CLIs nur, wenn das Build-Argument `INSTALL_LLM_CLIS=true` gesetzt ist
    (Versionen gepinnt per `CLAUDE_CLI_VERSION`, `AGY_CLI_VERSION`).
  - Die interne GitLab-Pipeline baut mit CLIs und pusht in die **private** GitLab-Container-Registry; daraus
    deployt der Cluster.
  - Öffentlich (z. B. `ghcr.io`) wird – falls überhaupt – nur ein Image **ohne** CLIs veröffentlicht; Fremdnutzer bauen
    das Worker-Image selbst mit `INSTALL_LLM_CLIS=true`. (F12)

### 13.3 Kubernetes

- `Deployment app` (skalierbar), `Deployment llm-worker` (`replicas: 1`, `strategy: Recreate`),
  `Deployment frontend` (nginx), Ingress.
- `PVC cli-home` (RWO) nur am `llm-worker`; Unterordner für `claude` und `agy`.
- ConfigMap `zenitcast-config` (JSON-Dateien), Secret `zenitcast-secrets` (DB, Redis, Encryption Key, OAuth-Clients).
- NetworkPolicies: Worker darf nur Redis + ausgehendes HTTPS; app darf DB, Redis, ausgehendes HTTPS.
- Im öffentlichen Repo liegen **generische** Manifeste (kustomize-Basis unter `deploy/k8s/base`, ohne Hostnamen,
  Registry-Pfade oder Secrets). Die Zenit-spezifische Overlay (Ingress-Host, Registry, Namespace, Ressourcen) liegt
  nicht im öffentlichen Repo, sondern in GitLab (F13).
- Helm-Chart optional unter `deploy/helm/zenitcast`, Werte als `values.json` möglich (Helm akzeptiert JSON).

**Einmaliger CLI-Login:**

```bash
kubectl exec -it deploy/zenitcast-llm-worker -- claude      # interaktiv einloggen, dann beenden
kubectl exec -it deploy/zenitcast-llm-worker -- agy         # interaktiv einloggen, dann beenden
```

### 13.4 CI/CD: GitHub (öffentlich) + GitLab CI (intern)

Gleiches Muster wie bei zenit-ui:

| Wo | Was | Warum |
|---|---|---|
| **GitHub Actions** (`.github/workflows/ci.yml`) | Build, Unit- und Integrationstests (Testcontainers), Lint, Frontend-Tests, Dockerfile-Build **ohne** CLIs; läuft für Pull Requests auch aus Forks | Externe Beitragende sehen Prüfergebnisse direkt am PR; keine Secrets nötig. |
| **GitLab CI** (`.gitlab-ci.yml`, Repo per Pull-Mirror bzw. „CI/CD for external repository“ aus GitHub) | dieselben Prüfungen, dann Image-Build **mit** CLIs, Push in die private Registry, Deployment in den Cluster (kustomize/Helm mit interner Overlay) | Zugriff auf Cluster, Registry und Secrets bleibt intern; GitLab-Runner im Cluster werden weiter genutzt. |

Deploy-Variablen (Kubeconfig/Agent, Registry, Secrets) liegen ausschließlich als geschützte GitLab-CI-Variablen vor.
Deployment nur von `main` (bzw. Tags), nicht von Branches aus Forks.

### 13.5 Healthchecks

- `liveness`: nur Prozess/JVM – **nicht** von den CLIs abhängig (sonst Restart-Schleifen bei Limit).
- `readiness` app: DB + Redis.
- Adapter-Health (`/actuator/health/llm`, im Worker berechnet, über Redis an app gemeldet):
  1. *Erreichbar:* `healthCheck.command` (z. B. `--version`) läuft mit Exit 0.
  2. *Eingeloggt:* periodischer Mini-Prompt (`probePrompt`, Standard alle 60 min, um Kontingent zu schonen);
     Ergebnis zwischengespeichert. Auth-Fehlermuster ⇒ `NOT_LOGGED_IN`, Limit ⇒ `PAUSED`.
  - Status je Adapter: `UP | PAUSED (bis …) | NOT_LOGGED_IN | UNREACHABLE | DISABLED`. Gesamtstatus `DEGRADED`, wenn
    mindestens ein Adapter nicht `UP` ist, `DOWN` nur wenn keiner nutzbar ist.

---

## 14. Open Source

- **Generischer Kern, Zenit als Konfiguration.** Im Code steht nichts Zenit-Spezifisches. Markenstimme, Produkte,
  Links und Plattformkonten kommen aus der Konfiguration; das Repo enthält `config/examples/zenit-hosting/` als
  Referenz und neutrale Standardwerte in `config/`.
- **Keine internen Details im Repo:** keine Hostnamen, Cluster-/Registry-Pfade, Webhook-URLs, Tokens. Secret-Scanning
  (GitHub Secret Scanning + `gitleaks` in beiden CI-Systemen).
- **Projektdateien:** `LICENSE` (F14), `README.md`, `CONTRIBUTING.md`, `SECURITY.md` (Meldeweg für Sicherheitslücken),
  `CODE_OF_CONDUCT.md`, Issue-/PR-Vorlagen, `CHANGELOG.md`.
- **Abhängigkeiten:** nur Bibliotheken mit kompatiblen Lizenzen; zenit-ui (MIT) passt. Name und Logo „Zenit-Hosting“
  sind laut zenit-ui-Lizenz nicht frei – im Frontend wird das Logo nicht mitgeliefert, sondern per Konfiguration
  eingebunden.
- **Sprache:** Code, Kommentare, README/CONTRIBUTING und API-Doku auf Englisch (damit externe Beitragende
  mitarbeiten können), UI-Texte deutsch über eine Label-Registry (später übersetzbar). Dieses Architekturdokument
  bleibt vorerst deutsch (F15).
- **Commits:** Conventional Commits, kurz, englisch.

---

## 15. Tests

| Bereich | Ansatz |
|---|---|
| LLM-Adapter | `tools/fake-cli` – kleines Skript, das über Env/Argumente ein Szenario abspielt: Erfolg (Text und JSON-Events), Timeout (schläft), Limit erreicht (Meldung auf stderr/stdout, Exit≠0, mit/ohne Reset-Zeit), kaputtes JSON (danach korrekt beim Korrektur-Request), stderr-Rauschen bei gültigem stdout, riesige Ausgabe, Exit≠0. Der echte `CliLlmAdapter` startet diesen Prozess. Läuft ohne echte CLIs, also auch in GitHub Actions. |
| Router/Queue | Fallback-Reihenfolge, Pausen + Ablauf, Round-Robin-Verteilung, Fan-out, Retry/Backoff – mit Testcontainers-Redis und Fake-Adaptern. |
| Connectoren | WireMock für Discord-Webhook und Mastodon-API (Erfolg, 4xx, 429 + Retry-After, 5xx, Idempotenz). |
| Scheduler | Fester `Clock`, Fälligkeit, Wiederholungen/RRULE inkl. Sommerzeitwechsel, Doppel-Ausführungsschutz, Recovery nach Absturz in `PUBLISHING`. |
| Freigabe | Statusmaschine: keine Veröffentlichung ohne gültige Freigabe; Bearbeitung nach Freigabe setzt zurück. |
| Persistenz | Testcontainers-PostgreSQL mit echten Flyway-Migrationen. |
| Frontend | Vitest für Komponenten/Services; Playwright + axe für den Freigabe-Flow. |

---

## 16. Umsetzungsplan

**Phase 0 – Gerüst:** Repo-Struktur, Lizenz und Projektdateien, Build, Docker-Compose für lokale Entwicklung
(Postgres, Redis), Config-Loader + Schemas, Flyway-Basis, GitHub-Actions-CI, `.gitlab-ci.yml` (Prüfungen + Image-Build),
Angular-Projekt mit zenit-ui (`ng-add`), App-Shell mit Sidebar.

**Phase 1 – MVP:**
1. LLM-Adapter-System: `CliLlmAdapter`, Parser, Limit-Erkennung, Router (primary-fallback, round-robin, fan-out),
   Redis-Queue, Worker, Logging, Fake-CLI-Tests.
2. Brand + Prompt-Builder + Schema-Validierung + Korrektur-Request.
3. Quelle RSS + manuelle Ideen; Ideen- und Entwurfs-Generierung inkl. UTM-Builder.
4. Freigabe-Workflow + UI (Freigabe, Editor, Ideen, Quellen, LLM-Status).
5. Scheduler, Zeitslots, Wiederholungen, Kalender-UI.
6. Connectoren Discord-Webhook und Mastodon (inkl. Metriken), Token-Verschlüsselung.
7. Dockerfiles, generische K8s-Manifeste, Healthchecks, GitLab-Deploy-Job.

**Phase 2:** Connectoren Bluesky, Meta, LinkedIn, X, Reddit; Analytics-Provider; Kampagnen-Dashboard;
weitere Quellen (Changelog, Status, Angebote); Helm-Chart.

---

## 17. Offene Fragen

Geklärt: UI = zenit-ui; PostgreSQL und Redis sind im Cluster vorhanden; Kubernetes; CI in GitLab, Code öffentlich auf
GitHub.

| # | Frage | Mein Vorschlag |
|---|---|---|
| F1 | Einverstanden mit der Trennung `app` / `llm-worker` (gleiches Image, zwei Pods, Kommunikation über Redis)? | Ja – deutlich bessere Isolation der Agent-CLIs von Secrets. |
| F2 | Wie sollen sich Nutzer an der UI anmelden? Gibt es einen bestehenden Identity-Provider (Keycloak, Authentik, GitLab, Google Workspace …)? | OIDC gegen vorhandenen IdP (GitLab kann OIDC-Provider sein); für Fremdnutzer zusätzlich lokale Benutzer (BCrypt). |
| F3 | Welches Analytics-System nutzt ihr (Matomo, Plausible, Umami, Eigenbau)? Gibt es eine API dafür? | Anbindung als `AnalyticsProvider`-Plugin in Phase 2. |
| F4 | Gradle oder Maven? | Gradle (Kotlin DSL) – oder Maven, falls bei euch Standard. |
| F5 | Sollen Posts im MVP Bilder/Medien enthalten können? Für Instagram später zwingend. | MVP: nur Text + Link; Medien in Phase 2 mit S3-kompatiblem Objektspeicher. |
| F6 | Formate der weiteren Quellen: Changelog, Statusseite, Spiele/Angebote. | Erst nach MVP klären. |
| F7 | Beispielausgabe von `agy -p "…"` (Klartext- und Event-Modus, inkl. Limit-/Auth-Fehler)? | Bis dahin `auto-text-or-events` mit konfigurierbaren Eventtypen. |
| F9 | Mehrere Konten pro Plattform? | Ja, Datenmodell unterstützt es bereits. |
| F10 | Zeitzone und Sprache fest `Europe/Berlin` / Deutsch? | Ja, beides als Config-Default. |
| F11 | Kalender und Diagramm erst in ZenitCast bauen und später nach zenit-ui verschieben – oder direkt in zenit-ui ergänzen? | Erst in ZenitCast, später upstream. |
| F12 | Öffentliches Image: gar keins, oder eines **ohne** CLIs auf `ghcr.io`? Das Image **mit** CLIs bleibt in jedem Fall in der privaten GitLab-Registry. | Öffentliches Image ohne CLIs auf `ghcr.io`. |
| F13 | Wo liegt die Zenit-spezifische Deploy-Konfiguration (Overlay/Values)? Im GitLab-Projekt, das GitHub spiegelt, oder in einem separaten privaten Deploy-Repo? | Separates privates GitLab-Repo `zenitcast-deploy`; die Pipeline im Spiegel-Projekt baut, das Deploy-Repo deployt. |
| F14 | Welche Lizenz? | MIT (wie zenit-ui). Alternative: Apache-2.0 (mit Patentklausel) oder AGPL-3.0, falls Fremdnutzer gehostete Änderungen offenlegen sollen. |
| F15 | Doku-Sprache fürs öffentliche Repo? | README/CONTRIBUTING/Code englisch, UI deutsch; dieses Dokument bei Gelegenheit übersetzen. |
| F16 | Der GitHub-Repo-Name ist `Zenit-Hosting-de/ZenitCast`: Es gibt noch keinen `main`-Branch, mein Arbeitsbranch ist derzeit Default. Darf ich `main` anlegen und als Default setzen? | Ja, damit PRs möglich sind. |
