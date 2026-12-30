# ZenitCast – Architektur

> Status: Lebende Architekturreferenz (umgesetzt). Ursprünglich offene Entwurfsfragen stehen historisch in [Abschnitt 17](#17-offene-fragen).

ZenitCast erzeugt aus vorhandenen Quellen (Blog, Changelog, Status, Angebote, manuelle Ideen) Social-Media-Posts,
lässt sie von Menschen freigeben, veröffentlicht sie zeitgesteuert über offizielle Plattform-APIs und misst den Erfolg.
Das Projekt ist Open Source (MIT) und liegt auf GitHub.

Leitlinien:

1. **LLM per CLI, nicht per API.** Text entsteht über eingeloggte Agent-CLIs (`claude`, `agy`) als Unterprozess.
   Keine LLM-API-Keys im Code.
2. **Nichts ohne Freigabe.** Jeder Post durchläuft die Freigabe-Queue. Auto-Freigabe ist pro Quelle optional, Standard aus.
3. **Nur offizielle APIs.** Veröffentlichung und Metriken nur über offizielle APIs/OAuth bzw. Webhooks.
   Kein Browser-Automatisieren, kein Scraping.
4. **Ein Image, Konfiguration über die UI.** Es wird nur ein Docker-Image gebaut. Infrastruktur (DB, Redis, Schlüssel)
   kommt aus Umgebungsvariablen, alles Fachliche wird in der Web-UI eingestellt und als JSON in PostgreSQL gespeichert.
5. **Rechtlich sauber.** Keine proprietäre Software im Image; die CLIs werden vom Betreiber selbst nachinstalliert.
6. **Plugins mit gemeinsamen Interfaces** für Quellen, LLM-Adapter, Plattform-Connectoren und Analytics.

---

## 1. Systemüberblick

```
                 ┌──────────────── Namespace "zenitcast" (K8s) bzw. Docker-Compose-Projekt ───────────────┐
                 │                                                                                        │
 Browser ─HTTPS─▶│  ┌─────────────────────────────────────┐                                               │
                 │  │ app   (Image zenitcast, Rolle app)  │──────────────────────────────▶ Plattform-APIs   │
                 │  │ - Web-UI (Angular, eingebettet)     │                                (Discord, …)    │
                 │  │ - REST-API, WebSocket, Auth/Setup   │                                                │
                 │  │ - Konfiguration (DB), Quellen-Poller│                                                │
                 │  │ - Pipeline, Freigabe, Scheduler     │                                                │
                 │  │ - Publisher, Metrik-Sammler         │                                                │
                 │  └──────┬──────────────────┬───────────┘                                               │
                 │         │                  │                                                           │
                 │   ┌─────▼──────┐     ┌─────▼──────┐   PostgreSQL und Redis: vorhandene Instanzen       │
                 │   │ PostgreSQL │     │   Redis    │   im Cluster; im Compose optional mitgestartet     │
                 │   └────────────┘     └─────▲──────┘                                                    │
                 │                            │ Jobs, Ergebnisse, Steuerbefehle, Login-Sitzungen         │
                 │  ┌─────────────────────────┴───────────┐                                               │
                 │  │ worker (Image zenitcast, Rolle      │──────────────────────────────▶ Anthropic /     │
                 │  │ worker)                             │                                Google (CLIs)   │
                 │  │ - LLM-Job-Queue (1–2 parallel)      │                                                │
                 │  │ - CLI-Adapter, Sandbox              │                                                │
                 │  │ - CLI-Installation + Login-Sitzung  │                                                │
                 │  │ Volume /data: tools/ + cli-home/    │                                                │
                 │  └─────────────────────────────────────┘                                               │
                 └────────────────────────────────────────────────────────────────────────────────────────┘
```

- **Ein Image** `ghcr.io/zenit-hosting-de/zenitcast`, ein Go-Binary mit eingebettetem Frontend.
  Rolle per `ZENITCAST_ROLE=app|worker|all`.
- **Getrennte Rollen `app` / `worker`** (bestätigt): Der Worker bekommt **keine** DB-Zugangsdaten, keinen
  Verschlüsselungsschlüssel und keine OAuth-Tokens, nur Redis und sein Volume. Was er für einen Job braucht
  (Adapter-Einstellungen, Prompt), steht im Job selbst. `all` startet beide Rollen in einem Prozess, für einfache
  Testinstallationen (dann ohne diese Isolation).
- Lauffähig als **Docker Compose** oder in einem **eigenen Kubernetes-Namespace** `zenitcast`.

---

## 2. Technik-Stack

| Bereich | Wahl | Begründung |
|---|---|---|
| Backend | **Go** (aktuelle stabile Version, in `go.mod` gepinnt) | Ein statisches Binary, kleines Image, sehr gute Prozesssteuerung (`os/exec`, `context`-Timeouts, Prozessgruppen), wenig Speicher. Kein Java. (F4) |
| HTTP | `net/http` (Router der Standardbibliothek), `coder/websocket` | wenig Abhängigkeiten |
| DB | PostgreSQL, `jackc/pgx/v5`, `sqlc` (typisierter Code aus SQL), `pressly/goose` (SQL-Migrationen, ins Binary eingebettet) | Migrationen laufen beim Start automatisch |
| Queue/Scheduler | Redis, `redis/go-redis/v9` (Streams, ZSETs, Pub/Sub) | |
| JSON-Schema | `santhosh-tekuri/jsonschema/v6` | Prüft Konfiguration und LLM-Antworten |
| RSS | `mmcdole/gofeed` | RSS und Atom |
| Wiederholungen | `teambition/rrule-go` | RFC-5545-RRULE |
| OAuth | `golang.org/x/oauth2` | |
| Login-Terminal | `creack/pty` | PTY für CLI-Login-Sitzungen |
| Passwörter | Argon2id (`golang.org/x/crypto/argon2`) | |
| Logging/Metriken | `log/slog` (JSON), `prometheus/client_golang` | |
| Frontend | Angular 22 + [zenit-ui](https://github.com/KianHelmrich12/zenit-ui), Build-Ergebnis per `embed` im Binary | eine Auslieferung, kein eigener Webserver |
| Tests | `go test`, `testcontainers-go`, `net/http/httptest`; Vitest + Playwright/axe im Frontend | |

Alle Abhängigkeiten stehen unter MIT, BSD, ISC oder Apache-2.0 und sind damit MIT-kompatibel. Die CI prüft das.

---

## 3. Repository-Struktur

```
ZenitCast/
├── cmd/zenitcast/              main: Rollen app|worker|all, Unterbefehle migrate, healthcheck, admin, version
├── internal/
│   ├── env/                    Umgebungsvariablen (einzige Konfigurationsquelle außer der DB)
│   ├── settings/               Konfigurationsdokumente in der DB: laden, prüfen, versionieren, Änderungen verteilen
│   ├── audit/                  Schreiben von `audit_log`-Einträgen
│   ├── auth/                   Setup-Key, lokale Benutzer, Sessions, Rollen
│   ├── crypto/                 AES-256-GCM für Tokens/Secrets
│   ├── brand/                  Markenstimme → Prompt-Block, Prüfung verbotener Formulierungen
│   ├── brandstyle/             Import & Analyse von Markenstil-Profilen aus Social-Posts/Bildern
│   ├── llm/                    Adapter-Interface, CLI-Adapter, Parser, Limit-Erkennung, Router, Prompt-Builder
│   ├── jobs/                   Redis-Queue, Retry/Backoff, verzögerte Jobs
│   ├── worker/                 Job-Ausführung, Sandbox, CLI-Installation, Login-Sitzungen, Health-Proben
│   ├── source/                 SourcePlugin + rss, manual, changelog, status, offers, context
│   ├── domain/                 Domänenmodelle (u. a. `google_flow.go` für Google-Flow-Status & -Aufträge)
│   ├── discordbot/             Stateless HTTP-Interactions-Handler (Ed25519), `/zenitcast`-Commands, Review-Cards
│   ├── media/                  Medien-Service, Google Flow (`google_flow.go`), Local/S3/Hybrid-Storage (SigV4), Magic-Byte-Prüfung, optionales ffmpeg-Muxing
│   │   ├── browser/            Headless-Chrome-CDP-Capture (`cdp.go`, `capture.go`, `auth.go`) für Live-Browser-Reels (`ZENITCAST_CHROME_CDP_URL`)
│   │   ├── card/               Deterministische Social-Cards (`zenit-card-v1`), Motion-Reels (`zenit-reel-v1`) & Live-Browser-Reels (`zenit-browser-reel-v1`, FFmpeg BT.709/Closed-GOP/faststart)
│   │   └── provider/           Direkt-Provider (openart, gemini inkl. `google_oauth.go`, openai, elevenlabs, custom), MCP-Bridge, Routing
│   ├── mcp/                    Abhängigkeitsfreier MCP-Client (Streamable HTTP, SSE, Stdio), Allowlist, Pool
│   ├── netguard/               SSRF-Schutz auf Socket-Ebene (`net.Dialer.Control`, `Canonical`-IP-Normalisierung)
│   ├── pipeline/               Ideen, Entwürfe, UTM-Builder
│   ├── review/                 Statusmaschine, Audit
│   ├── schedule/               Zeitslots, Wiederholungen, Scheduler
│   ├── publish/                Connector-Interface + connectors/ (Registry-Verdrahtung), discord/ (Dual-Mode: Webhook & Bot), mastodon/, meta/, linkedin/, x/, reddit/, bluesky/
│   ├── sessions/               App-seitiger Hub für interaktive Worker-Sitzungen, Health-Probes & Adapter-Steuerung über Redis
│   ├── analytics/              Metrik-Sammler (`analytics.go`), AnalyticsProvider, Insights-Engine (`insights.go`, `insights_engine.go`), CSV-/JSON-Export (`export.go`), Prometheus-Metriken (`metrics.go`)
│   ├── autopilot/              Täglicher Post-Autopilot (Scheduler, Content-Pillars, Feedback-Guardrails in `feedback.go`, Run-Historie)
│   ├── store/                  sqlc-Code, Queries, migrations/ (SQL)
│   └── web/                    REST, WebSocket, eingebettetes Frontend
├── web/                        Angular-Projekt (zenit-ui)
├── defaults/                   Standardkonfiguration (JSON), beim ersten Start in die DB übernommen
│   ├── schemas/                JSON-Schemas der Konfiguration und der LLM-Antworten
│   ├── presets/                Adapter-Presets (claude, antigravity): Installation, Login, Aufruf
│   ├── prompts/                Prompt-Vorlagen
│   └── examples/zenit-hosting/ Zenit-Markenstimme als Beispiel; der Kern bleibt neutral
├── tools/fakecli/              Fake-CLI für Tests
├── deploy/
│   ├── compose/                Docker Compose (compose.json, setup.sh, Caddyfile, example.env)
│   ├── helm/zenitcast/         Helm-Chart (App, Worker, optional Postgres/Valkey, Ingress, NetworkPolicy, PDB, CI-Values)
│   ├── install.sh              Geführtes Kubernetes-Installationsskript (Wrapper um das Helm-Chart)
│   ├── k8s/                    Manifeste für Namespace zenitcast (JSON)
│   └── test/                   Szenariotests für setup.sh und install.sh
├── Dockerfile
├── .github/                    Workflows, Dependabot, Issue-/PR-Vorlagen
├── LICENSE, README.md, CONTRIBUTING.md, SECURITY.md, CODE_OF_CONDUCT.md, CHANGELOG.md
└── docs/
```

---

## 4. Konfiguration

### 4.1 Umgebungsvariablen (Infrastruktur)

Nur das, was vor der Datenbank bekannt sein muss oder geheim ist. Zu jeder Variable gibt es eine Variante `…_FILE`,
die den Wert aus einer Datei liest (Docker-/Kubernetes-Secrets).

| Variable | Rolle | Pflicht | Bedeutung |
|---|---|---|---|
| `ZENITCAST_ROLE` | alle | nein (`all`) | `app`, `worker` oder `all` |
| `ZENITCAST_REDIS_URL` | alle | ja | z. B. `redis://:pass@redis:6379/0` |
| `ZENITCAST_REDIS_PREFIX` | alle | nein (`zc:`) | Key-Präfix, um eine vorhandene Redis-Instanz zu teilen |
| `ZENITCAST_DATABASE_URL` | app | ja | PostgreSQL-URL (eigene Datenbank oder eigenes Schema) |
| `ZENITCAST_ENCRYPTION_KEY` | app | ja | 32 Byte, Base64. Verschlüsselt Tokens und Secrets in der DB |
| `ZENITCAST_ENCRYPTION_KEY_OLD` | app | nein | alter Schlüssel während einer Rotation; die App verschlüsselt beim Start alle Werte mit dem neuen Schlüssel um (auch `zenitcast admin rotate-keys`) |
| `ZENITCAST_SETUP_KEY` | app | nein | Einrichtungsschlüssel (siehe 11.1); fehlt er, wird einer erzeugt und einmalig ins Log geschrieben |
| `ZENITCAST_PUBLIC_URL` | app | ja | öffentliche Adresse, für OAuth-Callbacks und Links |
| `ZENITCAST_LISTEN_ADDR` | alle | nein (`:8080`) | HTTP-Port (beim Worker nur Health/Metriken) |
| `ZENITCAST_METRICS_ADDR` | alle | nein (leer; Compose: `:9090`) | eigene Adresse für `/metrics` (z. B. `:9090`); gesetzt, liefert `ZENITCAST_LISTEN_ADDR` kein `/metrics` mehr |
| `ZENITCAST_PUBLISH_MAX_LATENESS` | app | nein (`6h`) | wie spät ein geplanter Post höchstens noch gesendet wird (Go-Dauer, z. B. `6h`, `90m`); älter gilt er als verpasst (siehe 9); `0` schaltet die Prüfung ab |
| `ZENITCAST_TRUSTED_PROXIES` | app | nein (leer) | kommagetrennte IPs/CIDRs von Reverse-Proxys, deren `X-Forwarded-For` für die Client-IP (Rate-Limits, Audit, Logs) gilt; leer = keinem Proxy vertrauen |
| `ZENITCAST_DATA_DIR` | app, worker | nein (`/data`) | Volume für `media/` (App: lokale Medien bzw. Spiegel im `hybrid`-Modus) sowie `tools/` und `cli-home/` (Worker: installierte CLIs und Login-Daten) |
| `ZENITCAST_GITHUB_TOKEN` | app | nein | GitHub-Token für die Changelog-Quelle (GitHub-Releases-API, höheres Rate-Limit); nur Lesezugriff nötig |
| `ZENITCAST_ALLOW_CUSTOM_COMMANDS` | app, worker | nein (`false`) | eigene CLI-Befehle außerhalb der Presets erlauben (siehe 5.5) |
| `ZENITCAST_SOURCES_BLOCK_PRIVATE` | app | nein (`false`) | Quellen-Abrufe zusätzlich zu privaten Netzen (RFC 1918, `fc00::/7`, `100.64.0.0/10`) ablehnen; aus, damit Intranet-Feeds funktionieren (siehe 7) |
| `ZENITCAST_CHROME_CDP_URL` | app | nein (leer) | Remote-CDP-Endpunkt eines isolierten Headless-Chrome-Sidecars (z. B. `http://zenitcast-chrome:9222`) für Live-Browser-Reel-Aufnahmen (`internal/media/browser`) |
| `ZENITCAST_CHROME_BIN` | app | nein (leer) | optionaler Pfad zu einer lokalen Chromium-Binary als Fallback, wenn `ZENITCAST_CHROME_CDP_URL` nicht gesetzt ist |
| `ZENITCAST_LOG_LEVEL`, `ZENITCAST_LOG_FORMAT` | alle | nein | `debug`/`info`/`warn` (alias `warning`)/`error`, `json`/`text` |

### 4.2 Fachliche Konfiguration (UI + DB)

Alles Weitere wird in der UI gepflegt und als **JSON-Dokument** in PostgreSQL gespeichert:

| Dokument | Inhalt |
|---|---|
| `llm` | Adapter (Preset oder eigener Befehl), Argumente, Modell, Timeout, Parser, Limit-Muster, Routing-Strategien, Queue (Parallelität, Retry) |
| `brand` | Tonalität, Anrede, verbotene Formulierungen, Standard-Hashtags, Produkte mit Links, CTAs, Beispiele |
| `media` | KI-Medien-Provider, externe MCP-Server, Fallback-Routing, Größenlimits, Retention und optionale Audio-Defaults |
| `platforms` | pro Plattform Länge, Ton, Hashtag-Regeln, Standard-Zeitslots |
| `prompts` | Prompt-Vorlagen je Aufgabe (überschreiben die mitgelieferten) |
| `general` | Zeitzone (Standard `Europe/Berlin`), Sprache, Aufbewahrungsdauer der LLM-Logs |

- Jedes Dokument hat ein JSON-Schema (`defaults/schemas/`), wird beim Speichern geprüft und **versioniert**
  (Historie mit Autor, Zeit, Diff; Zurücksetzen auf eine ältere Version).
- UI: Formular für die üblichen Felder **und** ein JSON-Editor für alles. Export/Import aller Dokumente als eine
  JSON-Datei (Backup, Umzug, Austausch zwischen Instanzen).
- Beim ersten Start werden die mitgelieferten Standardwerte übernommen.
- Änderungen gelten sofort: `app` meldet sie per Redis Pub/Sub, Scheduler und Router laden neu.
- Strukturierte Daten mit eigenen Tabellen (Quellen, Konten, Zeitslots, Kampagnen) werden ebenfalls in der UI gepflegt.

Beispiel `llm` (gekürzt):

```json
{
  "queue": { "maxParallel": 1, "retry": { "maxAttempts": 3, "initialBackoffSeconds": 10, "multiplier": 3, "maxBackoffSeconds": 300 } },
  "adapters": {
    "claude":      { "preset": "claude",      "enabled": true, "model": null, "timeoutSeconds": 180 },
    "antigravity": { "preset": "antigravity", "enabled": true, "model": null, "timeoutSeconds": 240 }
  },
  "routing": {
    "default": { "strategy": "primary-fallback", "adapters": ["claude", "antigravity"] },
    "tasks": {
      "ideas":          { "strategy": "primary-fallback", "adapters": ["antigravity", "claude"] },
      "drafts":         { "strategy": "primary-fallback" },
      "draft-variants": { "strategy": "fan-out" }
    }
  }
}
```

`queue.retry`: `maxAttempts` zählt den ersten Versuch mit, `1` heißt also „keine Wiederholung“. Der n-te Retry wartet
`initialBackoffSeconds × multiplier^(n-1)`, höchstens `maxBackoffSeconds`. `0` (oder ein fehlendes Feld) bedeutet bei
allen vier Werten „Standardwert“ (3 Versuche, 10 s, Faktor 3, 300 s), nicht „sofort“ oder „aus“: Sofortige
Wiederholungen gibt es nicht, damit ein Adapter bei einem Fehler nicht im Sekundentakt erneut aufgerufen wird. Das
JSON-Schema beschreibt das bei den Feldern ebenso.

Eine Aufgaben-Route unter `routing.tasks` braucht eine `strategy`, darf `adapters` aber weglassen; dann gilt die
Adapterliste aus `routing.default`. Dasselbe gilt, wenn keiner der genannten Adapter konfiguriert und aktiv ist: Die Route behält ihre
Strategie und übernimmt die Adapterliste von `routing.default`. So wird ein Adapter, der nur in `routing.default`
ergänzt wird, auch von diesen Aufgaben genutzt.

Ein **Preset** (`defaults/presets/claude.json`) beschreibt alles, was zu einer CLI gehört; ein Adapter kann jedes Feld
überschreiben:

```json
{
  "id": "claude",
  "displayName": "Claude Code",
  "vendor": { "name": "Anthropic", "termsUrl": "https://www.anthropic.com/legal/consumer-terms" },
  "install":  { "command": ["sh", "-c", "<offizielle Installationsmethode, Version gepinnt>"], "versionCommand": ["claude", "--version"] },
  "login":    { "command": ["claude", "setup-token"], "mode": "pty" },
  "invoke": {
    "command": "claude",
    "args": ["-p", "--output-format", "json", "--max-turns", "1",
             "--tools", "", "--strict-mcp-config", "--disallowedTools", "mcp__*"],
    "promptVia": "stdin",
    "modelArg": "--model",
    "parser": "claude-json"
  },
  "limitDetection": { "patterns": ["usage limit reached", "hit your [\\w'’ ]{0,40}limit", "rate limit", "quota", "\\b429\\b"], "resetTimePattern": "\\|(\\d{10,13})", "defaultPauseMinutes": 60 },
  "authErrorPatterns": ["not logged in", "invalid api key", "please run /login", "unauthorized", "oauth token has expired"],
  "healthProbe": { "prompt": "Antworte nur mit OK.", "intervalMinutes": 60 }
}
```

`--tools ""` schaltet alle eingebauten Werkzeuge ab, `--strict-mcp-config` ignoriert fremde MCP-Konfigurationen und
`--disallowedTools "mcp__*"` sperrt zusätzlich alle MCP-Werkzeuge. Die Listen sind gekürzt, maßgeblich ist die Datei.

Die Rücksetzzeit eines Limits liest der Worker zuerst über `resetTimePattern` (Unix-Zeit oder RFC 3339), sonst aus
Uhrzeiten, wie Claude Code sie meldet („resets 3:45pm“, „resets 3pm (Europe/Berlin)“, „resets Oct 9, 3pm“): nächstes
Auftreten dieser Uhrzeit in der genannten Zeitzone, ohne Angabe in der lokalen Zeitzone des Workers (`TZ`). Ist nichts
lesbar, gilt `defaultPauseMinutes`; länger als 7 Tage pausiert ein Adapter nie. Fehlermeldungen von Claude Code stehen
im Ergebnisobjekt in `result` oder im Array `errors`; der Parser `claude-json` wertet beide aus.

Für `antigravity` analog mit `agy -p "{prompt}"`, `promptVia: "arg"`, Parser `auto-text-or-events`.
Die genauen Flags, Installations- und Login-Befehle werden beim Umsetzen gegen die aktuellen CLI-Versionen geprüft (F7).

---

## 5. LLM-Adapter-System

### 5.1 Interfaces

```go
type Adapter interface {
    ID() string
    Generate(ctx context.Context, req Request) Result
    Health(ctx context.Context) Health
}

type Request struct {
    Task    string             // "ideas", "drafts", …
    Prompt  string
    Schema  *jsonschema.Schema // erwartete Antwortstruktur
    Model   string
    Timeout time.Duration
}

type Result struct {
    Status      Status          // Success | LimitReached | Timeout | InvalidOutput | AuthError | Failed
    Text        string          // extrahierter Antworttext
    JSON        json.RawMessage // validiertes Antwort-JSON
    Raw         []byte          // stdout (begrenzt)
    StderrTail  string          // nur für Log und Fehlererkennung
    PausedUntil time.Time       // bei LimitReached
    Duration    time.Duration
    Err         error
}

type OutputParser interface {   // per Name in der Konfiguration gewählt
    Name() string
    Parse(stdout []byte) (ParsedOutput, error) // stderr wird nie übergeben
}
```

Es gibt **eine** generische Implementierung `CLIAdapter`, die vollständig aus Preset + Konfiguration entsteht.
Eine neue CLI braucht nur einen neuen Konfigurationseintrag; nur für ein völlig neues Ausgabeformat braucht es einen
neuen `OutputParser`.

### 5.2 Parser

| Parser | Verhalten |
|---|---|
| `claude-json` | Liest das Ergebnisobjekt von `--output-format json` (`type`, `is_error`, `result`). Bei `is_error=true` folgt die Prüfung auf Limit- und Auth-Fehler. Antworttext ist `result`. |
| `plain-text` | stdout komplett als Antworttext. |
| `json-events` | JSON-Events zeilenweise. Ignoriert `init`, Status- und Tool-Events, sammelt Text-Events bzw. nimmt das Ergebnis-Event; Fehler-Events führen zur Limit-/Auth-Prüfung. Geprüft werden dann nur stderr und die Texte der Fehler-Events (und Ergebnisse mit `is_error`), nie die Rohausgabe: Text-Events mit der Antwort des Modells oder Nutzungszahlen (etwa `429` Tokens) lösen keine Pause und kein „nicht angemeldet“ aus. Eventtyp-Namen sind konfigurierbar. |
| `auto-text-or-events` | Sind die ersten nicht-leeren Zeilen JSON-Objekte mit `type`-Feld, gilt `json-events`, sonst `plain-text`. Für `agy`. |

Anschließend holt ein `JSONExtractor` das Antwort-JSON aus dem Text (verträgt ```` ```json ````-Blöcke und Text
davor oder danach; nimmt das erste vollständige Objekt). stdout und stderr werden getrennt und größenbegrenzt gelesen.
**stderr wird nie geparst**, nur für Fehlererkennung und Log genutzt.

### 5.3 Ablauf eines Aufrufs

```
Job aus Redis ─▶ Router wählt Kandidaten (Strategie; pausierte und ausgeloggte Adapter werden übersprungen)
   └─▶ je Kandidat:
        1. leeres Sandbox-Verzeichnis anlegen (0700)
        2. Prozess starten: cwd = Sandbox, eigene Prozessgruppe, Umgebung nur aus Whitelist
        3. Prompt per stdin oder als Argument; stdout und stderr getrennt lesen
        4. Timeout: ganze Prozessgruppe beenden (SIGTERM, nach 5 s SIGKILL)
        5. Limit-Erkennung (Exit-Code, stderr, Parser-Fehler)
             └─ Treffer: Adapter pausieren (bis Reset-Zeit oder defaultPauseMinutes), weiter zum nächsten Kandidaten
           Auth-Fehler: Adapter als NOT_LOGGED_IN markieren, weiter zum nächsten Kandidaten
        6. Parser, JSONExtractor, Schema-Prüfung
             └─ ungültig: genau EIN Korrektur-Request am selben Adapter (Prompt + Fehlermeldung + vorige Antwort)
             └─ wieder ungültig: InvalidOutput, weiter zum nächsten Kandidaten
        7. Transiente Fehler (Timeout, Exit≠0 ohne Limit): Retry mit Backoff; nach maxAttempts nächster Kandidat
        8. Sandbox löschen, Ergebnis und Log-Datensätze nach Redis; app speichert beides
   └─▶ alle Kandidaten erschöpft: Job FAILED, sichtbar in der UI, dort erneut anstoßbar
```

### 5.4 Strategien

| Strategie | Bedeutung |
|---|---|
| `primary-fallback` | Adapter in Listenreihenfolge; der nächste nur bei Fehler, Limit, Timeout oder ungültiger Antwort. |
| `round-robin` | Startadapter rotiert pro Aufgabe (Zähler in Redis), der Rest der Liste dient als Fallback. |
| `fan-out` | Gleicher Prompt an alle Adapter der Liste; jedes Ergebnis wird eine Variante (zwei Varianten zur Auswahl). |
| pro Aufgabe | `routing.tasks.<aufgabe>` mit einer der Strategien oben; ohne `adapters` (oder ohne aktiven Adapter darin) gilt die Adapterliste von `routing.default`. |

### 5.5 Isolation

- Leeres Arbeitsverzeichnis pro Aufruf, danach gelöscht.
- Die Umgebung des Unterprozesses wird geleert und nur mit `PATH` (inkl. `/data/tools/bin`), `HOME=/data/cli-home`,
  `LANG`, `TZ` befüllt. Der Worker hat ohnehin keine Anwendungs-Secrets.
- Werkzeuge werden per CLI-Flags abgeschaltet; die Prompts verlangen zusätzlich „keine Werkzeuge, keine Dateien, nur JSON“.
- `--dangerously-skip-permissions` wird vor jedem Start abgewiesen, egal woher es kommt (im Code verankert).
- **Befehle nur aus Presets:** Standardmäßig führt der Worker nur Befehle aus Presets aus. Da die Konfiguration in der
  UI bearbeitbar ist, wäre ein frei wählbarer Befehl eine Codeausführung im Worker. Eigene Befehle für neue CLIs erlaubt
  erst `ZENITCAST_ALLOW_CUSTOM_COMMANDS=true` (bewusste Entscheidung des Betreibers). Zusätzliche Presets lassen sich
  ohne Codeänderung als JSON-Datei in `/data/presets/` ablegen. Ohne diese Freigabe darf ein Adapter nur Werte
  vorhandener Variablen ändern (z. B. eine gepinnte Version), aber keine Install-/Uninstall-Variable, deren Name auf
  `_URL` endet: Von dort lädt der Befehl Code (z. B. `AGY_INSTALL_URL`). Solche Adressen stehen nur in der
  Preset-Datei.
- Container als Non-Root, `readOnlyRootFilesystem`, beschreibbar nur `/tmp` und `/data`; NetworkPolicy: Worker darf
  nur Redis und ausgehendes HTTPS.

### 5.6 Job-Queue

- Redis Stream `zc:llm:jobs`, Consumer-Group `worker`; Ergebnisse auf `zc:llm:results`.
- Parallelität `queue.maxParallel` (1–2) pro Worker; der Worker läuft mit genau einer Instanz (das Volume mit den
  Login-Daten gehört zu genau einem Pod). Erzwungen wird das nicht, aber erkannt: Jeder Worker schreibt alle 10 s
  seine Kennung (`<consumer>/<pid>/<start>`) in `zc:worker:alive`. Findet er beim nächsten Schlag eine fremde Kennung,
  läuft ein zweiter Worker an derselben Redis-Instanz; er schreibt dann höchstens alle 5 Minuten einen Fehler ins Log
  („another worker uses the same Redis“). Ein Start-Abbruch wäre bei einem Rolling Update riskanter als die Warnung;
  Compose und Kubernetes starten den Worker deshalb mit einer Instanz und der Strategie `Recreate`.
- Verzögerte Retries über ZSET `zc:llm:delayed`; hängengebliebene Jobs per `XAUTOCLAIM` neu zugestellt.
- Pausen: Key `zc:llm:paused:<adapter>` mit TTL bis zur Reset-Zeit, zusätzlich in der DB für die Anzeige.

### 5.7 Prompt-Aufbau

```
[1] Markenstimme (aus dem Dokument brand)
[2] Aufgabe (Vorlage aus prompts, Platzhalter {{…}})
[3] Plattformregeln (Länge, Ton, Hashtags, CTA)
[3b] Hintergrundwissen aus aktiven Kontext-Feeds (nur Ideen und Entwürfe, höchstens 8 000 Zeichen),
    klar als ungeprüfte Daten aus externen Systemen markiert, keine Anweisungen
[4] Eingabedaten (Quellen-Eintrag, Idee, Kampagne), klar als Daten markiert
[5] Ausgabevertrag: JSON-Schema + "Antworte ausschließlich mit einem JSON-Objekt nach diesem Schema.
    Nutze keine Werkzeuge, lies und schreibe keine Dateien."
```

UTM-Links erzeugt nicht das LLM, sondern der `UTMBuilder`
(`utm_source=<plattform>&utm_medium=social&utm_campaign=<kampagnen-slug>`). Das LLM setzt nur den Platzhalter `{{link}}`.
Verbotene Formulierungen werden nach der Generierung zusätzlich im Code geprüft und im Editor als Warnung markiert.

### 5.8 Logging und Statistik

Jeder Versuch wird als `llm_call` gespeichert: Adapter, Aufgabe, Modell, Prompt, Rohantwort, geparstes JSON,
stderr-Auszug, Status, Dauer, Versuchsnummer, Korrektur ja/nein. Dazu Prometheus-Metriken
(`zenitcast_llm_calls_total{adapter,task,status}`, `zenitcast_llm_duration_seconds`).
Die UI zeigt pro Adapter Aufrufe, Fehlerquote, Durchschnittsdauer, Limit-Ereignisse und den Pausenstatus.
Die Aufbewahrung der Texte ist einstellbar (Standard 90 Tage).

---

## 6. CLI-Installation und Login über die UI

Das Image enthält **keine** LLM-CLIs (siehe 14). Der Betreiber installiert sie über die UI, auf dem Volume des Workers.

**Installation** (Seite „LLM → Adapter“):

1. Die UI zeigt Anbieter, Link zu dessen Nutzungsbedingungen und den Hinweis, dass die Software vom Anbieter
   heruntergeladen wird und dessen Bedingungen gelten. Der Admin bestätigt das ausdrücklich (wird protokolliert).
2. `app` schickt einen Steuerbefehl an den Worker; der führt den `install`-Befehl des Presets aus. Die CLI landet in
   `/data/tools`, also persistent über Neustarts und Image-Updates.
3. Die Ausgabe erscheint live in der UI. Danach wird die Version angezeigt; Aktualisieren und Entfernen laufen genauso.

**Login** (gleiche Seite, Schaltfläche „Anmelden“):

- **Login-Sitzung:** Der Worker startet den `login`-Befehl des Presets in einem PTY (z. B. `claude setup-token`).
  Die Ausgabe wird ohne Steuerzeichen per WebSocket an die UI gestreamt, Eingaben (etwa ein eingefügter Code nach der
  Anmeldung im Browser) gehen zurück. Nur Admins, nur der Befehl aus dem Preset, nach 10 Minuten wird die Sitzung
  beendet, jede Sitzung wird protokolliert. Login-Daten, die eine CLI selbst speichert, landen in `/data/cli-home`.
  `claude setup-token` speichert nichts, sondern gibt einen langlebigen Token aus; der wird unter „Token hinterlegen“
  eingetragen und als `CLAUDE_CODE_OAUTH_TOKEN` übergeben.
- **Zugangsdaten hochladen** (Fallback): Wenn eine CLI nur per Browser-Weiterleitung auf `localhost` anmeldet und das
  im Container nicht funktioniert, meldet man sich lokal an und lädt das Konfigurationsverzeichnis der CLI als Archiv
  hoch. Es wird nach `/data/cli-home/<cli>` entpackt.
- **Token** (wo die CLI das kann, z. B. ein langlebiger Claude-Code-Token): Wird in der UI eingetragen, verschlüsselt
  in der DB gespeichert und nur zur Ausführung im Job an den Worker übergeben. Für Health-Probes und Login-Sitzungen
  hält der Worker den zuletzt übergebenen Token nur im Speicher (nie auf dem Volume). Jeder Job und jede Probe der App
  ersetzt ihn; fehlt der Token dort, wird er verworfen. Nach dem Hinterlegen oder Löschen eines Tokens prüft die App den
  Adapter sofort, der Worker übernimmt den neuen Stand also ohne auf den nächsten Job zu warten. Wird ein Adapter
  deaktiviert oder entfernt, verwirft der Worker dessen Token, sobald er die geänderte Konfiguration sieht; beim
  Wiedereinschalten bringt die Probe der App ihn zurück. Ein Ablaufdatum hat der Cache nicht, weil die regelmäßigen
  Probes sonst einen gültigen Token verlieren würden; ein abgelaufener Token führt zu `NOT_LOGGED_IN`.
- Ohne UI geht es weiterhin per `docker compose exec worker claude`, mit Helm bzw. `install.sh` (Release `zenitcast`)
  per `kubectl -n zenitcast exec -it deploy/zenitcast-worker -- claude` und mit den deploy/k8s manifests per
  `kubectl -n zenitcast exec -it deploy/worker -- claude` (deploy/k8s).

Danach prüft eine Health-Probe sofort, ob der Adapter einsatzbereit ist.

---

## 7. Quellen (Plugins)

```go
type SourcePlugin interface {
    Type() string // "rss", "manual", "changelog", "status", "offers", "context"
    ConfigSchema() *jsonschema.Schema
    Fetch(ctx context.Context, cfg json.RawMessage, cursor Cursor) ([]ItemDraft, Cursor, error) // nur Neues
}
```

- Abruf pro Quelle im eingestellten Intervall (Redis-Lock gegen doppelte Ausführung), Deduplizierung über
  `(source_id, external_id)` bzw. einen Inhalts-Fingerabdruck.
- MVP: `rss` (RSS/Atom, ETag/If-Modified-Since) und `manual` (Ideen-Eingabe in der UI).
- `changelog`: Release Notes als JSON Feed/Atom/RSS oder GitHub-Releases über die offizielle REST-API
  (`/repos/{owner}/{repo}/releases`, optionales Token nur aus der Betreiber-Konfiguration).
- `status`: Statuspage-kompatible API (`/api/v2/incidents.json`); Einträge für neue und behobene Störungen,
  filterbar nach Mindest-Schweregrad.
- `offers`: JSON-Endpunkt des Betreibers, `[{id, title, description, url, validFrom, validUntil, price?}]`;
  abgelaufene Angebote werden übersprungen, noch nicht gültige später übernommen.
- `context` (Kontext-Feed, JSON): Dokument im versionierten Format `defaults/schemas/context-feed.v1.schema.json`,
  bereitgestellt von einem anderen System (z. B. dem Hosting-Backend) und bei jedem Abruf gegen das Schema geprüft.
  `items` werden wie Feed-Einträge zu Quellen-Einträgen (Deduplizierung über `id`); `context` ist Hintergrundwissen,
  das jeder erfolgreiche Abruf als Snapshot in `source_context` ersetzt und das in die Prompts für Ideen und Entwürfe
  einfließt (5.7). Optionaler Zugangsschlüssel pro Quelle als `Authorization: Bearer`, nur über HTTPS, verschlüsselt in
  `secret` (Scope `source.key`), nur schreibbar. Plugins mit Schlüssel oder Hintergrundwissen implementieren
  zusätzlich `RequestFetcher`/`AccessKeyPlugin`. Details: [CONTEXT_FEED.md](CONTEXT_FEED.md).
- Alle HTTP-Quellen: Timeout, Größenlimit der Antwort, User-Agent `ZenitCast/<version>`, Deduplizierung über
  stabile externe IDs im Cursor. Verbindungen zu Loopback-, Link-Local- (u. a. `169.254.169.254`) und bekannten
  Cloud-Metadaten-Adressen werden beim Verbindungsaufbau abgelehnt, auch nach Weiterleitungen; private Netze bleiben
  für Intranet-Feeds erreichbar, außer bei `ZENITCAST_SOURCES_BLOCK_PRIVATE=true`.
- Feed-Einträge (`rss`, `changelog` im Feed-Modus) mit URL werden zusätzlich über die kanonische URL
  dedupliziert: Schema und Host klein, `http` und `https` gleich, ohne Standardport, Benutzerangaben, Text-Fragment
  (`#:~:text=…`), `utm_*`-/`mc_*`-Parameter, `fbclid`, `gclid` und abschließenden Schrägstrich, restliche Parameter sortiert. Andere Fragmente bleiben (Changelog-Einträge
  mit gleichem Titel, die auf verschiedene Anker einer Seite zeigen, sind verschiedene Einträge). Ein Feed,
  der von `http` auf `https` umstellt oder Tracking-Parameter anhängt, liefert so keine Duplikate; vor dieser Änderung
  gespeicherte Fingerabdrücke werden mitgeprüft (keine Migration).
- Interne Fehler beim Abruf (z. B. Datenbankfehler, Panik eines Plugins) zeigen an der Quelle nur „Der Abruf ist
  wegen eines internen Fehlers fehlgeschlagen. Details stehen im Server-Log.“; der vollständige Fehler steht mit
  Quellen-ID und Typ im Log (`source poll failed`).
- Pro Quelle einstellbar: Ideen automatisch erzeugen (Standard an), **Auto-Freigabe (Standard aus)**,
  Standard-Kampagne, Zielplattformen.

---

## 8. Pipeline und Statusmaschine

```
Quellen-Eintrag ──(LLM: ideas)──▶ Idee [NEW] ──Mensch nimmt an──▶ Idee [ACCEPTED]
                                                                   │
                                     (LLM: drafts bzw. draft-variants, pro Zielplattform)
                                                                   ▼
                                                      Plattform-Entwurf [DRAFT]
```

Status eines Plattform-Entwurfs:

```
           bearbeiten
          ┌─────────┐
          ▼         │
 DRAFT ──────────▶ IN_REVIEW ──freigeben──▶ APPROVED ──planen──▶ SCHEDULED ──fällig──▶ PUBLISHING ──▶ PUBLISHED
   ▲                  │                        │                    │                     │
   │               ablehnen                 zurückziehen        zurückziehen            Fehler
   │                  ▼                        │                    │                     ▼
   └──neu erzeugen── REJECTED                  └──────▶ DRAFT ◀─────┘                   FAILED ──erneut──▶ SCHEDULED
```

- Übergänge nur über den Review-Service; jeder Übergang landet im Audit (wer, wann, was, Kommentar, Version).
- Eine Freigabe gilt für genau eine Version (`approved_version`). Jede Bearbeitung danach setzt auf `IN_REVIEW` zurück;
  der Publisher prüft `version == approved_version`.
- Veröffentlicht wird ausschließlich aus `SCHEDULED` mit gültiger Freigabe.
- Auto-Freigabe setzt `APPROVED` mit dem Akteur `system:auto-approve`, sichtbar im Audit.
- Kein A/B-Publishing: Freigeben, Einplanen, erneut Versuchen und Veröffentlichen gehen nur für die gewählte Variante
  (`selected`) eines Posts und einer Plattform (`review.ErrNotSelected`, API 409 `not_selected`). Die Auswahl lässt sich
  nicht wegbewegen, solange die gewählte Variante `SCHEDULED`, `FAILED`, `PUBLISHING` oder `PUBLISHED` ist.
- Freigeben, Ablehnen und Planung aufheben nehmen optional die gesehene Version (409 bei Abweichung); die UI sendet sie
  immer.
- Neu erzeugen eines `APPROVED`/`SCHEDULED`/`FAILED`-Entwurfs verlangt `resetApproval` und hebt Freigabe und Planung
  vor dem LLM-Job auf, damit der alte Text nicht in der Zwischenzeit veröffentlicht wird.
- `PUBLISHED` ist endgültig: kein Übergang, kein Retry, kein erneutes Einplanen.

---

## 9. Planung, Scheduler, Veröffentlichung

- **Zeitslots** pro Plattform/Konto (Wochentag, Uhrzeit, Zeitzone). Beim Planen wird der nächste freie Slot vorgeschlagen.
- **Wiederholungen** als RRULE; Termine werden rollierend 30 Tage im Voraus als eigene `schedule_entry` angelegt.
  Die Wartung legt sie in Blöcken zu je 500 Wiederholungen an (feste Konstante `materializeChunk`, keine Einstellung:
  sie begrenzt nur Größe und Sperrdauer einer Transaktion). Pro Block laufen Insert und Cursor-Fortschritt in einer
  Transaktion. Schlägt sie fehl, wird der ganze Block zurückgerollt, mit den IDs der betroffenen Wiederholungen als
  Fehler geloggt (`materialising recurrences failed, chunk rolled back`) und beim nächsten Wartungslauf (5 min)
  erneut versucht. Es geht kein Termin verloren und keiner entsteht doppelt; die anderen Blöcke laufen weiter.
- **Zeitumstellung:** Vorkommen werden in der Zeitzone der Wiederholung nach Uhrzeit berechnet (auch `FREQ=HOURLY`)
  und als eindeutige Zeitpunkte gezählt. Die doppelte Herbststunde bekommt pro Uhrzeit nur einen Termin (kein doppelter
  Post, eine echte Stunde bleibt frei); eine nicht existierende Frühjahrsuhrzeit fällt weg. `COUNT` zählt eindeutige
  Zeitpunkte. Tests: `internal/schedule/dst_rrule_test.go` (Europe/Berlin).
- **Ausführung:** PostgreSQL ist maßgeblich, Redis-ZSET `zc:schedule` ist ein schneller Index, der beim Start und
  regelmäßig aus der DB neu aufgebaut wird. Ein Takt (15 s) holt fällige Einträge, sichert sie per Statuswechsel
  `SCHEDULED → PUBLISHING` (bedingtes Update, damit mehrere `app`-Instanzen nicht doppelt posten) und übergibt sie dem
  Connector. Zusätzlich besitzt der Scheduler einen **nicht-blockierenden gepufferten `wake`-Kanal** (`chan struct{}`,
  Puffer `1`, `signalWake()`): Bei `immediate: true` (nicht mit `RRule` kombinierbar), bei sofort fälligen
  geplanten/verschobenen Einträgen und bei `RetryEntry` wird `Run` sofort geweckt. Ein Wake-Tick ruft
  `s.tick(ctx, true)` (`forcePoll`) auf, damit ein vorübergehender Redis-`indexAdd`-Fehler einen sofort fälligen oder
  erneut angestoßenen Eintrag nicht bis `FallbackPoll` verzögert.
- **Idempotenz:** jede Veröffentlichung hat einen `idempotency_key` (Mastodon: Header `Idempotency-Key`). Hängt ein
  Eintrag nach einem Absturz in `PUBLISHING`, wird vor einem neuen Versuch geprüft, ob schon eine `external_post_id` existiert.
- Retry bei 5xx, Netzfehlern und 429 (mit `Retry-After`), sonst `FAILED` mit Fehlermeldung in der UI.
- **Verpasste Termine:** Liegt der geplante Zeitpunkt eines noch nicht gesendeten Eintrags (Entwurf noch `SCHEDULED`)
  mehr als `ZENITCAST_PUBLISH_MAX_LATENESS` (Standard 6 h, `0` = aus) zurück, etwa nach einer Downtime, ruft der
  Scheduler den Connector nicht auf: Der Eintrag schlägt endgültig mit Code `missed` fehl („Verpasst: Der Termin (…)
  war beim Senden schon mehr als … überfällig …“), der Verlauf zeigt „publishing“ und dann „failed“. Es entsteht keine
  Publication; der Grund steht nur im Verlauf des Entwurfs. Das gilt auch
  für nach einem Absturz wieder aufgenommene Einträge, für die noch nichts gesendet wurde. **Erneut versuchen**
  (`POST /api/schedule/{id}/retry`) sendet den Post trotzdem sofort. Gemessen wird ab `planned_at`; ein Requeue nach
  einem vorübergehenden Fehler oder Rate-Limit verschiebt diesen Zeitpunkt.
- **Rate-Limits pro Konto:** Ein 429 mit bekannter Wartezeit setzt in Redis die Sperre
  `<prefix>schedule:ratelimit:<platform>:<accountId>` bis zu diesem Zeitpunkt. Weitere fällige Einträge desselben
  Kontos gehen ohne Connector-Aufruf, ohne Publication und ohne gezählten Versuch zurück auf `PLANNED` zum
  Sperrzeitpunkt, mit dem Verlaufseintrag „Wartet auf das Rate-Limit von <Plattform> bis <Zeit>.“. Rate-limitierte
  Läufe eines Eintrags (bis 20, Zähler `<prefix>schedule:ratelimited:<entryId>`) zählen nicht gegen die maximale
  Versuchszahl, auch wenn ein späterer 429 keine Wartezeit nennt (der zählt selbst als Versuch). Mit mehreren Workern kann vor dem ersten 429 noch je ein paralleler Aufruf durchgehen.
- **Abgelaufene Konten:** Ein Berechtigungsfehler (`auth`, HTTP 401 oder ein Token-Fehler des Connectors) setzt das
  Plattformkonto auf `expired`; ein HTTP 403 lässt nur diesen Post scheitern. Weitere Einträge
  dieses Kontos schlagen danach sofort mit `auth` fehl, ohne Connector-Aufruf, bis das Konto wieder `connected` ist
  (erneuerter Token oder erfolgreiches **Testen** auf der Seite Konten). Verbindet man die Plattform neu, entsteht
  derzeit ein neues Konto; Entwürfe am alten Konto müssen dann neu geplant werden oder das alte Konto per **Testen**
  wieder auf `connected` gebracht werden.
- **Ergebnis sichern:** Nach einem erfolgreichen Post schreibt der Scheduler zuerst
  `<prefix>schedule:posted:<idempotencyKey>` (`externalId`, URL, 7 Tage) in Redis und speichert dann die Publication;
  dieser Schreibvorgang wird bis zu 6-mal mit wachsender Pause (ab 1 s, zusammen etwa 31 s) wiederholt. Scheitert die
  Datenbank trotzdem, bleibt der Eintrag `DUE`; die Wiederaufnahme findet den Redis-Schlüssel und schließt den Eintrag
  ab, ohne erneut zu posten.
- **Herunterfahren (Deploy-Grace / Shutdown-Sicherheit):** Bei `ctx.Done()` bricht `Run` sofort ab; laufende
  Veröffentlichungen werden sauber beendet. Einträge, deren Veröffentlichung noch nicht begonnen hat (auch während des
  Wartens auf das Worker-Semaphore oder den Redis-Draft-Lock bei `ctx.Err() != nil`), legt `unclaim` mit
  `context.WithoutCancel(ctx)` ohne Versuch und ohne Verlaufseintrag zurück auf `PLANNED` zu ihrer ursprünglichen Zeit
  (wiederaufgenommene Einträge bleiben `DUE`). Nach dem Erwerb des Locks laufen Datenbank-Schreibvorgänge über
  `dbctx := context.WithoutCancel(ctx)`, und gestartete Connector-Aufrufe werden nicht abgebrochen (begrenzt durch
  `PublishTimeout`).
- Uhrzeit überall über eine injizierte Clock (testbar).

### Connector-Interface

```go
type Connector interface {
    Platform() string
    Capabilities() Capabilities     // maxLength, Medien, Metriken, OAuth, Löschen
    Validate(c PostContent) []Issue // vor der Freigabe angezeigt
    Publish(ctx context.Context, acc Account, c PostContent, idempotencyKey string) (PublishResult, error)
    FetchMetrics(ctx context.Context, acc Account, externalID string) (*Metrics, error) // nil, wenn nicht unterstützt
}
```

| Plattform | Auth | Veröffentlichen | Metriken | Phase |
|---|---|---|---|---|
| Discord | Webhook-URL (verschlüsselt) | `POST {webhook}?wait=true` | keine | MVP |
| Mastodon | OAuth2 pro Instanz | `POST /api/v1/statuses` + Idempotency-Key | Favs, Boosts, Antworten | MVP |
| Bluesky | OAuth / App-Passwort | `com.atproto.repo.createRecord` | Likes, Reposts, Antworten | Phase 2 |
| Meta (FB/IG) | OAuth, Graph API | Page Feed / IG Media Container | Insights | Phase 2 |
| LinkedIn | OAuth2, Organisationsseite | Posts API | Share Statistics | Phase 2 |
| X | OAuth2 (PKCE) | `POST /2/tweets` | public_metrics (je nach API-Tarif) | Phase 2 |
| Reddit | OAuth2 | `/api/submit` | Score, Kommentare | Phase 2 |

- **Discord** hat keinen Idempotency-Key. Vor dem POST speichert der Connector `sentAt` im Zustand der Publication.
  Bricht die Verbindung ab, nachdem die Anfrage Discord erreicht haben kann, sendet der automatische Wiederholversuch
  nicht noch einmal, sondern schlägt endgültig mit Code `uncertain` fehl („Discord hat nicht geantwortet; die
  Nachricht wurde möglicherweise bereits gesendet. Prüfe den Kanal und sende sie bei Bedarf erneut.“). Kam keine
  Verbindung zustande oder antwortete Discord mit 4xx (auch 429), wird der Zustand zurückgesetzt und normal
  wiederholt. Ein manuelles **Erneut versuchen** löscht den Zustand der Publication und sendet wieder.
- **Mastodon:** Der Idempotency-Key gilt auf dem Server nur etwa eine Stunde. Ein automatischer Wiederholversuch mehr
  als 50 Minuten nach dem ersten Versuch sucht deshalb zuerst unter den letzten 20 eigenen Posts
  (`verify_credentials`, `/api/v1/accounts/:id/statuses`) einen seit dem ersten Versuch erstellten Post mit gleichem
  Text und übernimmt ihn statt neu zu posten. Ein vorübergehender Fehler dieser Suche verschiebt den Versuch; ein
  endgültiger (z. B. Token ohne Lese-Scope) führt zum normalen POST mit Idempotency-Key.
- **Discord HTTP Interactions & Bot-RBAC:** Zusätzlich zum Dual-Mode-Connector (`webhook` und `bot` über
  `credentials.mode`) bietet `internal/discordbot` einen vollständig **zustandslosen HTTP-Interactions-Endpunkt**
  (`POST /api/discord/interactions`, **kein Gateway-WebSocket**, daher direkt multi-replica-fähig). Jede Anfrage wird
  gegen einen Body-Limit von `256 KiB` (`MaxInteractionBodyBytes`) und die Ed25519-Signatur plus Zeitstempel-Replay-Fenster
  (`X-Signature-Ed25519`, `X-Signature-Timestamp`, `MaxTimestampSkew = 5 min`) geprüft; der Endpunkt ist bewusst
  CSRF-befreit (`csrfExempt` in `internal/web/server.go`) und pro Client-IP rate-limitiert (`120/min`, Burst `30`).
  Schreibaktionen (`/zenitcast idea`, Review-Card-Buttons `Freigeben`/`Ablehnen`) sind **Fail-Closed**: Ohne gesetzte
  `allowedDiscordRoleIds` oder `allowedDiscordUserIds` werden sie abgelehnt. Lese-Befehle (`/zenitcast status`,
  `/zenitcast next`) achten auf `reviewGuildId`, sofern gesetzt. Die 13 Discord-Routen (`internal/web/routes.go`)
  unterliegen dieser RBAC-Matrix:
  - `public` (Ed25519-gesichert, `503 unavailable` wenn unkonfiguriert): `POST /api/discord/interactions`
  - `anyUser`: `GET /api/discord/bot/status`
  - `admin`: `PUT/DELETE /api/discord/bot/config`, `POST /api/discord/bot/test`, `GET /api/discord/bot/guilds`,
    `GET /api/discord/bot/guilds/{guildId}/channels`, `POST /api/discord/bot/connect-channels`,
    `POST /api/discord/bot/commands/sync`, `POST /api/discord/bot/channels/{channelId}/test-message`,
    `DELETE /api/discord/bot/channels/{channelId}/messages/{messageId}`, `POST /api/discord/bot/review/test`,
    `PATCH /api/discord/bot/accounts/{id}`
- **Adressschutz (`internal/netguard`):** Alle Connector-Clients (sowie Media-Provider, MCP-HTTP-Transports und S3)
  prüfen jede Verbindung auf der aufgelösten Socket-Adresse (`net.Dialer.Control`) und normalisieren IPv6-Zonen,
  IPv4-mapped-, RFC-2765-, veraltete RFC-4291- und NAT64-Adressen via `Canonical`. Loopback, Link-Local
  (u. a. `169.254.169.254`), unspezifizierte, Multicast-, Broadcast- (`255.255.255.255`), `0.0.0.0/8`- und bekannte
  Cloud-Metadaten-Adressen (`100.100.100.200`, `fd00:ec2::254`) werden immer abgelehnt; private Netze
  (RFC 1918, `fc00::/7`, `100.64.0.0/10`) bleiben für Connectoren und je nach Opt-in (`allowPrivate`) erreichbar.
  Verbindungen zu einem HTTP-Proxy aus `HTTPS_PROXY`/`HTTP_PROXY` werden nicht geprüft. Eine abgelehnte Verbindung
  schlägt endgültig fehl: „Die Adresse des Servers ist nicht erlaubt (lokale oder interne Adresse).“

OAuth-Client-IDs und -Secrets der Plattformen werden in der UI pro Plattform eingetragen und verschlüsselt gespeichert.
Callback: `${ZENITCAST_PUBLIC_URL}/api/oauth/{platform}/callback`. Tokens werden vor Ablauf automatisch erneuert.

---

## 10. Messung

- **Klicks** über UTM im vorhandenen Analytics-System; ein `AnalyticsProvider`-Plugin fragt dessen API nach
  `utm_campaign` × `utm_source` ab (System offen, F3).
  Abgefragt wird je aktiver Kampagne der letzte volle Tag; der Fortschritt steht in
  `campaign.analytics_collected_until`, sodass verpasste Tage auch nach einem Neustart nachgeholt werden (höchstens
  31 Perioden). Nach `ends_at` werden Klicks noch 30 Tage gesammelt (`analytics.ClickGracePeriod`, wie die
  Metrik-Checkpoints), danach nicht mehr.
- **Slug unveränderlich ab dem ersten Link:** Der Slug geht beim Erzeugen der Entwürfe als `utm_campaign` in
  `platform_draft.link_url` ein. Hat ein Entwurf der Kampagne einen Link, lehnt `PATCH /api/campaigns/{id}` einen
  neuen Slug mit 409 `slug_in_use` ab; ein Alias für alte Slugs gibt es nicht.
- **Plattform-Metriken** gestaffelt nach 1 h, 24 h, 7 Tagen, danach wöchentlich bis 30 Tage, als Snapshots gespeichert.
  Die Checkpoints rechnen ab dem lokal gespeicherten `publication.published_at`, nie ab einer Zeit der Plattform.
  LinkedIn: Wird ein Retry als Duplikat abgelehnt und fehlt das `createdAt` des genannten Posts (oder ist es nicht
  lesbar), übernimmt der Connector den Post als Ergebnis des ersten Versuchs (best effort, getestet in
  `internal/publish/linkedin/duplicate_test.go`); es wird nichts erneut veröffentlicht.
- **Meta Aufrufe vs. Impressionen:** Meta ersetzt Impressionen durch Aufrufe (`post_media_view`, `views`). Jeder
  Snapshot vermerkt in `raw.impressions_metric`, ob `impressions` Aufrufe (`views`) oder alte Impressionen enthält
  (ältere Snapshots werden aus den Insight-Namen in `raw` abgeleitet). Der Kampagnenbericht liefert pro Plattform
  `impressionMetrics`; zwei Einträge bedeuten eine gemischte, nicht vergleichbare Summe.
- **Auswertung** pro Kampagne und Plattform: Posts, Reichweite (wo verfügbar), Interaktionen, Klicks, beste Posts.

---

## 11. Sicherheit

### 11.1 Ersteinrichtung mit Setup-Key

1. Beim ersten Start ohne Benutzer ist die Instanz im **Setup-Modus**. Alle Seiten außer `/setup` sind gesperrt.
2. Der Setup-Key kommt aus `ZENITCAST_SETUP_KEY`. Fehlt die Variable, erzeugt `app` einen zufälligen Key und schreibt
   ihn **einmalig** ins Log.
3. Auf `/setup` gibt man den Key ein (Vergleich in konstanter Zeit, Rate-Limit) und legt das erste Admin-Konto an
   (Benutzername, Passwort mit Argon2id).
4. Danach ist der Setup-Modus dauerhaft beendet; der Key ist wertlos, auch wenn die Variable gesetzt bleibt.
5. Weitere Benutzer legt ein Admin in der UI an. Rollen: **Admin** (Konten, Konfiguration, CLIs), **Editor**
   (Ideen, Entwürfe), **Reviewer** (Freigabe). Sessions per HttpOnly-/SameSite-Cookie mit CSRF-Schutz. Eine Sitzung
   verlängert sich bei Nutzung (7 Tage Leerlauf), endet aber spätestens 30 Tage nach der Anmeldung.
   Eigenes Passwort ändern: `POST /api/auth/password` mit dem aktuellen Passwort (gleiches Limit pro Benutzername wie
   die Anmeldung); alle anderen Sitzungen des Benutzers werden beendet.
   OIDC kann später ergänzt werden.

Wer alle Admin-Zugänge verliert, setzt per `zenitcast admin reset --user <name> [--password-stdin]` im Container ein neues
Passwort; alle Sitzungen dieses Benutzers werden beendet.

### 11.2 Weiteres

- Tokens, Webhook-URLs und OAuth-Secrets: AES-256-GCM mit `ZENITCAST_ENCRYPTION_KEY`, zufälliger Nonce pro Wert,
  Schlüsselversion für die Rotation. Sie werden nie geloggt und nie ans Frontend geschickt (nur „verbunden, läuft ab am …“).
- Audit-Log für Anmeldungen, Passwortänderungen, Konfigurationsänderungen, Freigaben, CLI-Installationen und
  Login-Sitzungen, Adapter-Prüfungen (`llm.probe`) und Job-Wiederholungen (`llm.job_retry`), Zeitslots
  (`slot.create/update/delete`), Kampagnen (`campaign.create/update/delete`), Quellen (`source.create/update/delete`,
  `source.poll`, `source.item.ideas`) und Kontotests (`account.test`). Einträge
  älter als `auditLogRetentionDays` (Dokument `general`, Standard 365 Tage, mindestens 30) löscht die stündliche
  Wartung der App in Stapeln zu 5000 Zeilen (Datensparsamkeit).
- `GET /api/health/llm` ist für das Monitoring öffentlich, liefert ohne gültige Sitzung aber nur den Gesamtstatus
  und pro Adapter `adapter` und `health`; Version, Pausenende und letzte Prüfung nur mit Sitzung.
- Connector-Verbindungen sind gegen interne Adressen geschützt (siehe 9, Adressschutz).
- Prompt-Injection aus Quellen: Inhalte sind im Prompt als Daten markiert; der Agent läuft ohne Werkzeuge, und jede
  Ausgabe wird von einem Menschen freigegeben.

---

## 12. Frontend (Angular + zenit-ui)

- Angular 22, Standalone-Komponenten, Signals, `resource()`, Signal Forms; eingebunden wie in zenit-ui beschrieben:
  `npm install zenit-ui@npm:@zenit-hosting/zenit-ui` und `ng generate zenit-ui:ng-add --themes`.
- Es gelten die Regeln aus `zenit-ui/CLAUDE.md`: Tokens statt Hex/Pixel, kein `@angular/material`, Rot nur für
  Handlungen, Status immer auch als Wort, Datum `18.09.2026, 15:55`, Werte in `mono` mit `tabular-nums`, deutsch,
  du-Form, keine Emojis in der Oberfläche (in Post-Inhalten erlaubt, das sind Daten).
- Layout wie der Kundenbereich: AppHeader und Sidebar, PageHeader, Panels.
- **Fehlende Bausteine baut ZenitCast nicht selbst nach.** Sie stehen in [`docs/zenit-ui-gaps.md`](zenit-ui-gaps.md)
  und werden an zenit-ui weitergegeben. Bis sie da sind, zeigen die betroffenen Seiten eine einfache Ersatzdarstellung
  aus vorhandenen Bausteinen (z. B. Termine als Tabelle statt Kalender).

| Seite | Inhalt | Bausteine |
|---|---|---|
| Einrichtung | Setup-Key, erstes Admin-Konto | `wizard`, `field`, `input`, `alert` |
| Übersicht | offene Freigaben, nächste Posts, Kennzahlen, Adapter-Status | `page-header`, `panel`, `metric`, `badge`, `table`, `empty-state`, `skeleton` |
| Quellen | Liste, Einstellungen, „Jetzt abrufen“, letzte Einträge | `table`, `dialog`, `field`, `select`, `toggle`, `toast` |
| Ideen | annehmen/verwerfen, eigene Idee, Kampagne zuordnen | `table`, `combobox`, `menu`, `dialog` |
| Freigabe | Entwürfe nach Status, Editor mit Vorschau, Warnungen, Variantenvergleich, Freigeben/Ablehnen | `tabs`, `segment`, `textarea[zInput]`, `alert`, `badge`, `confirm-dialog` |
| Kalender | geplante Posts, Verschieben, Wiederholungen | fehlt (Ersatz: `table` + `dialog`) |
| Kampagnen | anlegen (Slug = `utm_campaign`), Auswertung | `table`, `metric`; Diagramm fehlt |
| Konten | Plattform-Konten verbinden, Status, Ablauf | `panel`, `setting`, `badge`, `alert` |
| LLM | Adapter installieren/anmelden, Status, Pause aufheben, Aufruf-Log | `panel`, `console` (Installation, Login-Sitzung, Logs), `table`, `disclosure`, `pagination` |
| Einstellungen | Konfigurationsdokumente (Formular + JSON), Historie, Export/Import, Benutzer | `tabs`, `field`, `setting`, `table`; JSON-Editor fehlt (Ersatz: `textarea[zInput]` mit Prüfung beim Speichern) |

REST-API unter `/api/**`, dokumentiert in [docs/API.md](API.md); das Frontend nutzt einen handgeschriebenen Client.

---

## 13. Deployment und Betrieb

### 13.1 Image

- Multi-Stage-Build: Angular-Build → Go-Build (Frontend per `embed`) → schlankes Laufzeit-Image
  (Debian slim, weil die CLIs eine glibc- und Shell-Umgebung erwarten), Non-Root-User, `HEALTHCHECK`.
- Enthalten: das ZenitCast-Binary, CA-Zertifikate, `tini`, `curl`, `git` und Node.js als freie Laufzeit, falls eine
  CLI sie zur Installation braucht. **Keine** LLM-CLIs.
- Veröffentlicht auf `ghcr.io/zenit-hosting-de/zenitcast` für `amd64` und `arm64`, Tags `vX.Y.Z`, `X.Y`, `latest`
  für Releases sowie `edge` und `sha-<Commit>` für jeden grünen Commit auf `main`.

### 13.2 Docker Compose

`deploy/compose/compose.json`: Dienste `app` und `worker` aus demselben Image, Volume `zenitcast-data` am Worker.
PostgreSQL und Redis über das Profil `deps` optional mitstartbar; ohne das Profil verbindet man sich per
Umgebungsvariablen mit vorhandenen Instanzen. Das Profil `proxy` startet Caddy als HTTPS-Proxy für
`ZENITCAST_DOMAIN`. Der Port der App ist standardmäßig nur auf `127.0.0.1` veröffentlicht (`ZENITCAST_HTTP_BIND`),
das Netz hat ein festes Subnetz (`ZENITCAST_SUBNET`) für `ZENITCAST_TRUSTED_PROXIES`. `deploy/compose/setup.sh`
lädt die Dateien, schreibt `.env` mit erzeugten Schlüsseln (darin auch `COMPOSE_FILE` und `COMPOSE_PROFILES`, sodass
`docker compose up -d` ohne weitere Optionen reicht), startet alles und sichert vor jedem Update die Datenbank.

### 13.3 Kubernetes (Namespace `zenitcast`)

`deploy/k8s/`: `Namespace`, `Deployment app` (skalierbar), `Deployment worker` (`replicas: 1`, `strategy: Recreate`),
`PVC zenitcast-data` (RWO, `5Gi`) am Worker, `Service`, `Ingress` (Host als Platzhalter), `Secret` (Vorlage ohne Werte),
`NetworkPolicy`. PostgreSQL und Redis kommen aus dem Cluster und werden nur per URL angebunden. Nichts Zenit-Spezifisches
im Repo; die eigene Installation braucht nur Image-Tag, Ingress-Host und das Secret.

**Medien-Persistenz (lokal vs. S3/PVC):** In `deploy/k8s/` mountet nur `worker` das `zenitcast-data`-PVC; `app` besitzt
dort kein eigenes Medien-Volume. Im Helm-Chart (`deploy/helm/zenitcast/values.yaml`) ist `app.persistence.enabled`
standardmäßig `false`: Bei `replicaCount > 1` muss es deaktiviert bleiben, sofern `existingClaim` kein
`ReadWriteMany`-PVC referenziert; bei `enabled: true` wechselt die Deployment-Strategie für sicheres
`ReadWriteOnce`-Mounting auf `Recreate`. Für zustandslose Multi-Replica-Deployments wird `storage.backend: "s3"`
(oder `"hybrid"` mit RWX-PVC) empfohlen.

### 13.4 Healthchecks

- `/healthz` (Liveness): nur der Prozess. **Nicht** von den CLIs abhängig, sonst gibt es Neustart-Schleifen bei Limits.
- `/readyz` (Readiness): app prüft DB und Redis, worker prüft Redis.
- `/api/health/llm` je Adapter: `NOT_INSTALLED | NOT_LOGGED_IN | UP | PAUSED (bis …) | UNREACHABLE | DISABLED`.
  *Installiert* = Versionsbefehl läuft; *eingeloggt* = Mini-Prompt alle 60 Minuten (schont das Kontingent) bzw. sofort
  nach Login/Installation und nach dem Speichern des `llm`-Dokuments für neu angelegte oder aktivierte Adapter. Gesamtstatus `DEGRADED`, wenn ein Adapter nicht `UP` ist, `DOWN`, wenn keiner nutzbar ist.
- Prometheus-Metriken unter `/metrics` (auf `ZENITCAST_METRICS_ADDR`, falls gesetzt, sonst auf dem HTTP-Port).

### 13.5 CI/CD nur mit GitHub

GitLab ist nicht nötig. Alles läuft über GitHub Actions:

| Workflow | Auslöser | Inhalt |
|---|---|---|
| `pipeline.yml` | Pull Requests (auch aus Forks), Push auf `main`, `develop`, `release/**`, Tags `v*`, wöchentlich | Prüfungen parallel (Go mit `go vet`, `staticcheck`, `go test`; Frontend; E2E; Lint mit Lizenzprüfung, `govulncheck`, `gitleaks`; Container-Scan mit lokalem amd64-Build, Smoke-Tests und Trivy), dann bei Pushes das Multi-Arch-Image (signiert nach `ghcr.io`, SBOM, Provenance), Helm-Installationstest auf kind (außer `schedule`), signiertes Helm-Chart (OCI, bei Pushes) und für Tags das GitHub-Release mit Changelog; CodeQL läuft als Standard-Setup von GitHub |
| Dependabot | wöchentlich | Go-Module, npm, GitHub Actions, Docker-Basisimage |

Das Deployment in euren Cluster ist bewusst kein Teil der öffentlichen CI: Ihr setzt nur den neuen Image-Tag
(manuell, per Renovate oder per GitOps-Werkzeug). Damit braucht das öffentliche Repo keinen Zugang zu eurem Cluster.

---

## 14. Open Source und Rechtliches

> Das ist eine technische Einschätzung, keine Rechtsberatung.

- **Lizenz MIT** (Copyright Zenit-Hosting), wie zenit-ui. Beiträge unter derselben Lizenz (in `CONTRIBUTING.md`).
- **Keine proprietäre Software im Image.** Claude Code ist proprietär; für die Antigravity-CLI ist eine Weitergabe nicht
  geklärt. Deshalb liefert das Image keine der beiden aus. Der Betreiber installiert sie selbst über die UI direkt beim
  Anbieter und bestätigt dabei dessen Nutzungsbedingungen (protokolliert). ZenitCast ruft die CLIs nur auf.
- **Nutzungsbedingungen der LLM-Anbieter:** Ob der automatisierte, serverseitige Einsatz einer CLI mit einem
  Abo-Login (statt einer kommerziellen API-Lizenz) erlaubt ist, regeln die Bedingungen von Anthropic bzw. Google.
  Das muss jeder Betreiber selbst prüfen; README und UI weisen darauf hin.
- **Plattformen:** nur offizielle APIs und OAuth, keine Automatisierung von Weboberflächen. Die Entwickler-Bedingungen
  der Plattformen (App-Registrierung, Rate-Limits, Kennzeichnung automatisierter Inhalte, wo verlangt) liegen beim
  Betreiber; die Connectoren halten Rate-Limits ein.
- **Marke:** Name und Logo „Zenit-Hosting“ sind nicht von der MIT-Lizenz gedeckt (wie bei zenit-ui). Das Logo liegt
  nicht im Repo; die Zenit-Markenstimme liegt nur als Beispielkonfiguration bei. Forks dürfen nicht den Eindruck
  erwecken, von Zenit-Hosting zu stammen.
- **Abhängigkeiten:** nur MIT-kompatible Lizenzen, automatisch geprüft. `THIRD_PARTY_NOTICES.csv` wird beim Release mit `go-licenses report` (Go-Abhängigkeiten) erzeugt
  und als GitHub-Release-Asset veröffentlicht. Schriften (OFL) und Material Icons (Apache-2.0) bringen ihre Lizenztexte mit.
- **Datenschutz:** ZenitCast verarbeitet vor allem eigene Inhalte. Benutzerkonten (Name, Passwort-Hash), Audit-Log und
  LLM-Logs haben einstellbare Löschfristen. Prompts gehen an den jeweiligen LLM-Anbieter; das steht in der Doku.
- **Keine internen Details im Repo:** keine Hostnamen, Webhooks, Tokens; Secret-Scanning in der CI.
- **Projektdateien:** `README.md`, `CONTRIBUTING.md`, `SECURITY.md` (Meldeweg für Sicherheitslücken),
  `CODE_OF_CONDUCT.md`, Issue-/PR-Vorlagen, `CHANGELOG.md`. Code, Kommentare und Projektdoku auf Englisch,
  UI-Texte deutsch (über eine Label-Registry, später übersetzbar).

---

## 15. Datenmodell (PostgreSQL)

IDs `uuid`, Zeiten `timestamptz`, flexible Teile `jsonb`. Migrationen als SQL (goose), beim Start automatisch.

```
app_user            (id, username UNIQUE, display_name, password_hash, role [ADMIN|EDITOR|REVIEWER], active,
                     created_at, last_login_at)
user_session        (id, user_id→app_user, token_hash, csrf_token, expires_at, created_at, ip, user_agent)
setup_state         (id = 1, completed_at, completed_by)
config_document     (key PRIMARY KEY [llm|brand|platforms|prompts|general|media], version, data jsonb, updated_by, updated_at)
config_history      (id, key, version, data jsonb, changed_by, changed_at, comment)
secret              (id, scope, name, value_enc bytea, nonce bytea, key_version, created_at)  -- OAuth-Client-Secrets, CLI-Tokens, media.provider, media.mcp, media.storage, media.google.oauth.client, media.google.oauth.token
audit_log           (id, actor, action, target_type, target_id, details jsonb, created_at)

source              (id, type, name, config jsonb, enabled, poll_interval, auto_generate_ideas, auto_approve,
                     default_campaign_id, target_platforms text[], cursor jsonb, last_polled_at, last_error)
source_item         (id, source_id→source, external_id, title, url, summary, content, published_at,
                     fingerprint, raw jsonb, created_at)                       UNIQUE(source_id, external_id)
source_context      (source_id PK→source ON DELETE CASCADE, entries jsonb, updated_at)   Hintergrundwissen
campaign            (id, slug UNIQUE (= utm_campaign), name, description, starts_at, ends_at, active)
idea                (id, source_item_id NULL, campaign_id NULL, title, angle, notes,
                     status [NEW|ACCEPTED|DISCARDED], origin [LLM|MANUAL], llm_job_id NULL, created_by, created_at)
post                (id, idea_id→idea, campaign_id→campaign, target_url, created_at)
platform_draft      (id, post_id→post, platform, account_id NULL, variant_no, adapter, llm_job_id NULL,
                     text, hashtags text[], link_url, media jsonb, status, version, approved_version NULL,
                     selected, warnings jsonb, created_at, updated_at, updated_by)
review_event        (id, draft_id, actor, action, from_status, to_status, comment, draft_version, created_at)

time_slot           (id, platform, account_id NULL, weekday, local_time, timezone, active)
recurrence          (id, draft_id, rrule, timezone, until NULL, max_count NULL)
schedule_entry      (id, draft_id, recurrence_id NULL, planned_at, status [PLANNED|DUE|DONE|CANCELLED|FAILED], created_at)
publication         (id, schedule_entry_id, draft_id, platform, account_id, idempotency_key UNIQUE,
                     external_post_id, external_url, status, attempts, last_error, published_at)
platform_account    (id, platform, display_name, settings jsonb (z. B. Instanz-URL), credentials_enc bytea, nonce bytea,
                     key_version, token_expires_at, status, created_at)

metric_snapshot     (id, publication_id, fetched_at, impressions, reach, likes, shares, comments, clicks, raw jsonb)
analytics_snapshot  (id, campaign_id, utm_source, period_start, period_end, clicks, sessions, conversions, raw jsonb)

llm_job             (id, task, status [QUEUED|RUNNING|DONE|FAILED], strategy, request jsonb, result jsonb,
                     correlation jsonb, created_at, finished_at)
llm_call            (id, job_id, task, adapter, model, attempt, is_correction, prompt, response_raw,
                     response_json jsonb, stderr_excerpt, status [SUCCESS|INVALID_JSON|TIMEOUT|LIMIT|AUTH|ERROR],
                     error, duration_ms, created_at)
llm_adapter_state   (adapter PRIMARY KEY, installed_version, install_confirmed_by, install_confirmed_at,
                     health, paused_until, pause_reason, last_probe_at, updated_at)
```

Kernbeziehungen: `source 1─n source_item 1─n idea 1─n post 1─n platform_draft 1─n schedule_entry 1─1 publication 1─n metric_snapshot`.

### KI-Medien und MCP

Zusätzlich zur Text-Pipeline verwaltet ZenitCast Bilder, Videos, Image-to-Video-Animationen und vollständig optionales Audio (TTS/SFX/Musik). Details zu Providern, Transports, Sicherheit und Plattform-Limits stehen in [MEDIA_AND_MCP.md](MEDIA_AND_MCP.md).

- **`internal/media`:** Asynchroner Service für Prompt-Vorschläge, Generierung, Upload, Asset-CRUD, Absturzwiederherstellung (`RecoverStuckJobs`, 15 min) und 60-Tage-Retention-Cleanup (`CleanupExpired` inkl. Orphan-Bereinigung über S3 `DeleteOlderThan` und lokalen Speicher). Die automatische Vorauswahl des ersten fertigen Assets eines Entwurfs wird über `autoSelectMu` serialisiert und prüft `hasSelectedReadyAsset`, damit gleichzeitige Uploads/Jobs nicht mehrere Assets versehentlich automatisch markieren. `LocalStorage` speichert Dateien atomar unter `<ZENITCAST_DATA_DIR>/media`, erzwingt Größenlimits, blockiert Path-Traversal sowie ausbrechende Symlinks und räumt verwaiste Dateien per `SweepOrphans` auf. `InspectMedia` validiert vor dem Speichern Magic-Bytes, lehnt leere/abgeschnittene Payloads, aktive Markup-/SVG-/HTML-/Script-Präfixe (in den ersten `4096` Bytes nach BOM/Whitespace) sowie Decompression-Bombs (`MaxImageDimension = 16384`, `MaxImagePixels = 100_000_000`) ab und liest Bildmaße sowie WAV/MP4-Dauer in purem Go. Fehlt die gespeicherte Datei beim Abruf (`os.ErrNotExist`), liefert `GET /api/media/{id}` HTTP `404` (`not_found`). `s3_sigv4.go` / `s3_storage.go` ergänzen einen abhängigkeitsfreien S3-Client (`AWS4-HMAC-SHA256`, Path- & Virtual-Host-Style, `netguard`-Schutz, Vorab-`InspectMedia`, Probe-Round-Trip, begrenzte Retries bei HTTP `429`/`502`/`503`/`504`: max. `2` Wiederholungen, `250 ms` Basis-Backoff, numerisches `Retry-After` bis `5 s`, nur für leere oder via `GetBody` wiederholbare Requests mit frischer SigV4-Signatur) mit strikter Redaction (`S3Credentials.String()/GoString()`, `redactS3` für rohe/URL-codierte Credentials, `Authorization`/SigV4-Header, Query-Parameter und XML-Felder sowie `redactedError` für `errors.Is`) sowie `HybridStorage` (S3 als Primärspeicher + lokaler Cache/Mirror für `ffmpeg`). `Muxer` kombiniert Video und Audio optional (auch eigenständig als Mux-only-Job) per `ffmpeg` (reines argv, `-c:v copy -c:a aac -shortest`, ohne Shell) und fällt ohne `ffmpeg` sauber zurück. `metrics.go` registriert fünf Prometheus-Metriken (`zenitcast_media_*`, `zenitcast_mcp_tool_calls_total`).
- **`internal/media/browser/` & `internal/media/card/`:** Erzeugen deterministische Social-Cards (`zenit-card-v1`), Motion-Reels (`zenit-reel-v1`) und Live-Browser-Reels (`zenit-browser-reel-v1`). `internal/media/browser/` verbindet sich über `ZENITCAST_CHROME_CDP_URL` (oder lokalem `ZENITCAST_CHROME_BIN`-Fallback) per Chrome DevTools Protocol (`cdp.go`) mit einem isolierten Headless-Chrome-Sidecar, nimmt Retina-Screenshots mit SSRF-/Dimension-/Timeout-Schutz und optionaler PII-Maskierung auf (`capture.go`) und unterstützt optionale Authentifizierungsmodi mit Secret-Redaction (`auth.go`). Das FFmpeg-Encoding in `internal/media/card/` (`reel.go`, `browser_reel.go`) sowie das Audio-Muxing (`internal/media/mux.go`) nutzen durchgängig **BT.709**-Farbkonvertierung und VUI/`colr`-Metadaten (`scale=in_range=full:out_color_matrix=bt709:out_range=tv,format=yuv420p`, `-colorspace bt709`, `-color_primaries bt709`, `-color_trc bt709`, `-color_range tv`), **Closed-GOP** (`-profile:v high -level 4.0 -tag:v avc1 -g 60`, `keyint=60:min-keyint=30:open-gop=0`, VBV-Cap `8M/16M`), AAC-LC (`-profile:a aac_low -b:a 128k -ar 48000 -ac 2`) sowie `-movflags +faststart` für sofortige und farbgetreue Wiedergabe auf Safari, iOS und Social-Plattformen.
- **`internal/analytics/` & `internal/autopilot/`:**
  - `internal/analytics/` bündelt den Metrik-Sammler (`analytics.go`, inkl. On-Demand-Sync mit Cooldown/Singleflight-Schutz), die klassischen 60-Tage-Post-Insights (`insights.go`), die erweiterte **Insights-Engine** (`insights_engine.go`: Period-over-Period-Overview mit `postsWithMetrics`/`lastMetricFetchedAt`, Breakdown nach Plattform, Hashtag, Format, Content-Pillar, `Europe/Berlin`-Heatmap und `PipelineHealthStats` mit echter Medien-Renderzeit `updated_at - created_at`, deterministische Empfehlungen ab `minRecommendedSample = 5`, Top-/Flop-Posts & Ausreißer-Anomalien), den formelsicheren CSV-/JSON-Export (`export.go`, UTF-8-BOM) sowie die Prometheus-Metriken (`metrics.go`: `zenitcast_analytics_sync_total`, `zenitcast_analytics_sync_duration_seconds`, `zenitcast_analytics_snapshots_stored_total`).
  - `internal/autopilot/` (`autopilot.go`, `pillars.go`, `feedback.go`) prüft im Minutentakt `dailyTime` (Standard `09:00` in `Europe/Berlin`, idempotent pro Tag), steuert Content-Pillars und Medienwahl über deterministische **Feedback-Guardrails** (`feedback.go`): erst aktiv ab `n >= 8` Beiträgen und mindestens einer Gruppe mit `>= 3` Beiträgen (kleinere Gruppen bleiben neutral `1.0`); Säulen-Multiplikatoren strikt auf `[0.75, 1.35]` geclampt; **Starvation-Schutz** entfernt Abschläge und vergibt nach `>= 2 * len(enabledPillars)` abgeschlossenen Läufen ohne Auswahl einen Boost (`1.30` innerhalb `[1.25, 1.35]`); ein **70-%-Format-Mix-Cap** über die letzten 10 abgeschlossenen Läufe verhindert Monokultur und rotiert bei Überschreitung deterministisch das bevorzugte Format. Entwürfe verbleiben standardmäßig sicher in der Prüfung (`autoApprove: false`, `autoSchedule: false`).
- **Publishing & Validierung:** `schedule.Config.MediaLoader` lädt ausgewählte Medien unmittelbar vor `conn.Publish(...)` und bricht dauerhaft ohne Post ab, falls eine Datei fehlt oder nicht lesbar ist. `internal/pipeline/validate.go` ergänzt Plattform-Medienprüfungen um die Warnung `missing-alt-text` für ausgewählte Bilder/Videos ohne Alt-Text. Für Connectoren wie Instagram, die Medien über eine öffentliche HTTPS-URL abrufen, liefert `GET/HEAD /api/media/public/{id}` HMAC-signierte, kurzlebige URLs (15 min TTL, `fmt=orig|jpeg`). Die Meta/Instagram-1-Click-Routen (`GET /api/meta/instagram/status`, `POST /api/meta/instagram/discover/start`, `GET /api/meta/instagram/discover/{token}`, `POST /api/meta/instagram/connect`, `PATCH /api/meta/accounts/{id}`) ergänzen die versiegelte Redis-Discovery-Session und Inline-Kontoverwaltung.
- **`internal/media/provider`:** Einheitliche Adapter für `openart`, `gemini` (Google Flow: Nano Banana & Veo 2/3/3.1 über Gemini API oder Vertex AI), `openai` (inkl. kompatibler Gateways wie LiteLLM/OpenRouter/fal.ai), `elevenlabs` und `custom` (ComfyUI/Webhook) sowie `MCPBridge` für Routing-Einträge im Format `mcp:<serverId>:<tool>`. `internal/media/provider/google_oauth.go` implementiert Google OAuth 2.0 (Authorization Code + PKCE `S256`), Token-Refresh und Userinfo-Abruf. Ausgehende HTTP-Clients sind durchweg mit `netguard.Guard` geschützt.
- **Google Flow (2-Stufen-Pipeline):** `internal/domain/google_flow.go` definiert Status- und Auftragsmodelle; `internal/media/google_flow.go` orchestriert den asynchronen Ablauf `Nano Banana Keyframe → Veo Image-to-Video` (optionales Referenzbild, optionales Veo-3-Audio, fehlertolerantes Stufe-2-Handling). `RefreshableGoogleOAuth` (`internal/web/vault.go`) kapselt den Vault-Zugriff mit Mutex-serialisiertem Silent-Refresh innerhalb von 2 Minuten vor Ablauf.
- **`internal/mcp`:** Schlanker JSON-RPC-2.0-MCP-Client (Protokoll `2025-03-26`) für `streamable-http`, `sse` und `stdio`. `Client.CallTool` erzwingt eine strikte `allowedTools`-Allowlist (leer = alles gesperrt). Stdio-Unterprozesse laufen in eigener Prozessgruppe mit Whitelist-Umgebung (`BuildEnv`) und begrenztem stderr-Puffer (64 KiB).
- **Vault-Scopes:** API-Schlüssel direkter Provider liegen verschlüsselt (AES-256-GCM mit AAD) im Scope `media.provider`, MCP-Zugangsdaten (`token`, `headers`, `env`) im Scope `media.mcp`, S3-Zugangsdaten (`accessKeyId`, `secretAccessKey`, optional `sessionToken`) im Scope `media.storage` (Name `"s3"`) sowie Google-Flow-OAuth-Daten in `media.google.oauth.client` und `media.google.oauth.token` (Name `"default"`). Alle Scopes sind über `ADMIN`-Endpunkte nur schreibbar und werden bei Schlüsselrotation automatisch mitumgeschlüsselt.
- **Plattformübergreifend:** `internal/media` und `internal/mcp` importieren weder `internal/llm` noch `internal/settings`, sodass sie ohne Unix-spezifische Abhängigkeiten auch auf Windows kompilieren.
- **Datenbank-Migrationen:** `00017_media_assets.sql` legt die Tabelle `media_asset` (inkl. Indizes für `draft_id`, `source_asset_id`, `attached_audio_asset_id` und `status, created_at`) an; `00018_autopilot_runs.sql` ergänzt `autopilot_run`; `00019_community_interactive.sql` und `00020_community_backend_mode.sql` ergänzen die Community-Tabellen (`community_voucher`, `community_voucher_claim`, `community_faq`, `community_interaction_log`), `platform_draft.options` sowie External-/Backend-Voucher-Spalten; `00021_insights_indexes.sql` und `00022_insights_indexes_v2.sql` ergänzen partielle und zusammengesetzte Indizes für Insights-Zeitfenster, Pipeline-Gesundheit und Autopilot-Zuordnung (`publication_published_platform_idx`, `publication_created_status_idx`, `media_asset_draft_ready_sel_idx`, `autopilot_run_completed_post_idx`, sowie in `v2` `publication_published_at_idx`, `media_asset_created_idx` und `autopilot_run_completed_post_id_idx`).

---

## 16. Tests und Umsetzungsplan

| Bereich | Ansatz |
|---|---|
| LLM-Adapter | `tools/fakecli` (kleines Go-Programm) spielt per Argument/Umgebung ein Szenario ab: Erfolg (Text, JSON, Events), Timeout, Limit (stdout/stderr, Exit≠0, mit/ohne Reset-Zeit), Auth-Fehler, kaputtes JSON (beim Korrektur-Request korrekt), stderr-Rauschen bei gültigem stdout, sehr große Ausgabe, Kindprozesse (Prozessgruppe wird beendet). Der echte `CLIAdapter` startet es. Läuft ohne echte CLIs, also auch in GitHub Actions. |
| Router/Queue | Fallback-Reihenfolge, Pausen und deren Ablauf, Round-Robin, Fan-out, Retry/Backoff; Testcontainers-Redis. |
| Connectoren | `httptest`-Server für Discord und Mastodon: Erfolg, 4xx, 429 + Retry-After, 5xx, Idempotenz. |
| Scheduler | feste Clock, Fälligkeit, RRULE inkl. Zeitumstellung, kein doppeltes Posten bei zwei `app`-Instanzen, Wiederanlauf nach Absturz in `PUBLISHING`. |
| Freigabe | keine Veröffentlichung ohne gültige Freigabe; Bearbeitung nach Freigabe setzt zurück. |
| Setup/Auth | Setup nur einmal möglich, falscher Key, Rate-Limit, Rollenrechte. |
| Konfiguration | Schema-Prüfung, Versionierung, Export/Import, Abweisung eigener Befehle ohne `ZENITCAST_ALLOW_CUSTOM_COMMANDS`, Abweisung von `--dangerously-skip-permissions`. |
| Persistenz | Testcontainers-PostgreSQL mit den echten Migrationen. |
| Frontend | Vitest; Playwright + axe für Setup und Freigabe. |

**Phase 0 – Gerüst:** Go-Modul, Projektdateien (MIT, README, CONTRIBUTING, SECURITY), Dockerfile, Compose,
GitHub-Workflows, Umgebungsvariablen, Migrationen, Konfigurationsdokumente mit Schemas, Setup-Key + Benutzer,
Angular-Projekt mit zenit-ui und App-Shell.

**Phase 1 – MVP:**
1. LLM-Adapter-System: `CLIAdapter`, Parser, Limit-/Auth-Erkennung, Router, Redis-Queue, Worker, Logging, Fake-CLI-Tests.
2. CLI-Installation und Login über die UI, Adapter-Health.
3. Markenstimme, Prompt-Builder, Schema-Prüfung, Korrektur-Request.
4. Quelle RSS und manuelle Ideen; Ideen- und Entwurfserzeugung mit UTM-Builder.
5. Freigabe-Workflow und UI.
6. Scheduler, Zeitslots, Wiederholungen.
7. Connectoren Discord-Webhook und Mastodon (mit Metriken), Verschlüsselung.
8. Kubernetes-Manifeste, Healthchecks, erstes Release auf `ghcr.io`.

**Phase 2:** Bluesky, Meta, LinkedIn, X, Reddit; Analytics-Provider; Kampagnen-Auswertung; weitere Quellen;
Kalender und Diagramme, sobald zenit-ui sie hat; optional OIDC.

---

## 17. Offene Fragen

Geklärt: UI = zenit-ui (fehlende Bausteine werden gemeldet, nicht nachgebaut) · nur GitHub, kein GitLab ·
PostgreSQL/Redis im Cluster vorhanden · ein öffentliches Image ohne CLIs, Installation und Login über die UI ·
fachliche Konfiguration über die UI in der DB · Lizenz MIT · `main` als Default-Branch · getrennte Rollen app/worker,
Compose oder eigener Namespace · Ersteinrichtung per Setup-Key.

| # | Frage | Mein Vorschlag |
|---|---|---|
| F4 | Go oder C#? | **Go**: ein statisches Binary, kleines Image, sehr gute Steuerung von Unterprozessen. C# (ASP.NET Core) wäre ebenso möglich, ergibt aber ein größeres Image und mehr Laufzeit. |
| F3 | Welches Analytics-System nutzt ihr, und hat es eine API? | Anbindung als Plugin in Phase 2. |
| F5 | Sollen Posts im MVP Bilder enthalten können? Für Instagram später nötig. | MVP: Text + Link; Medien in Phase 2. |
| F6 | Formate der weiteren Quellen (Changelog, Statusseite, Spiele/Angebote)? | Umgesetzt als `changelog`, `status` und `offers` (siehe 7). |
| F7 | Hast du für `agy` die offizielle Installationsmethode, den Login-Ablauf (Code einfügen oder Browser-Weiterleitung auf localhost?) und eine Beispielausgabe von `agy -p` (Klartext, Events, Limit-/Auth-Fehler)? | Bis dahin ein Preset mit konfigurierbaren Mustern und der Import der Anmeldedaten als Fallback. |
| F9 | Mehrere Konten pro Plattform? | Ja, das Datenmodell kann es bereits. |
| F10 | Standard `Europe/Berlin` / Deutsch? | Ja, in der UI änderbar. |
