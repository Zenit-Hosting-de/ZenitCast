# Backend-Daten-Leitfaden (Vollständige Referenz)

Dieser Leitfaden ist die **praxisnahe Copy-Paste-Referenz für alle Daten, Zugangsdaten, Callback-URLs, Scopes und Konfigurationswerte**, die das ZenitCast-Backend benötigt — gebündelt an einem Ort. Den **Live-Status** jeder einzelnen Anforderung (inkl. Bereitschaft in %, kopierbarer Callback-URLs und OAuth-Scopes) findest du jederzeit in der Web-UI unter **`/studio` („Stil & Autonomie“) → Tab „Backend-Daten & Anleitung“** (`GET /api/media/setup-guide`).

> **Sicherheitsgrundsatz:** Alle Geheimnisse (API-Keys, OAuth-Secrets, Tokens, S3-Zugangsdaten) werden **niemals** in JSON-Konfigurationsdokumenten (`media`, `llm`, …) gespeichert. Sie liegen ausschließlich verschlüsselt (AES-256-GCM) im PostgreSQL-Tresor (**Vault**) oder als Umgebungsvariablen (`.env` / `*_FILE`-Secrets).

---

## Inhaltsverzeichnis

1. [Pflicht-Infrastruktur (Env / Secrets)](#1-pflicht-infrastruktur-env--secrets)
2. [Instagram / Meta Graph API (Posting, Insights & Stil-Import)](#2-instagram--meta-graph-api-posting-insights--stil-import)
3. [Google Flow (Nano Banana & Veo 3.1 / Gemini Omni) — Ein Google-Konto](#3-google-flow-nano-banana--veo-31--gemini-omni--ein-google-konto)
4. [S3 Object Storage & 60-Tage-Aufbewahrung](#4-s3-object-storage--60-tage-aufbewahrung)
5. [Optionale Provider & MCP-Server](#5-optionale-provider--mcp-server)
6. [Täglicher Autopilot & Optimal-Standardwerte](#6-täglicher-autopilot--optimal-standardwerte)
7. [Sicher von „Review-First“ auf „Vollautonom“ wechseln](#7-sicher-von-review-first-auf-vollautonom-wechseln)
8. [Vollständiges JSON-Startpaket (Copy-Paste)](#8-vollständiges-json-startpaket-copy-paste)
9. [Visuelle Konfiguration & Live-Diagnose](#9-visuelle-konfiguration--live-diagnose)
10. [Discord Bot (Dual-Mode & Vault-Scope `discord.bot`)](#10-discord-bot-dual-mode--vault-scope-discordbot)

---

## 1. Pflicht-Infrastruktur (Env / Secrets)

Diese Werte werden **einmalig beim Betrieb** über Umgebungsvariablen (`.env`, Docker Compose, Kubernetes Secret) gesetzt. **Jede Variable** kann alternativ als `<NAME>_FILE` angegeben werden, um den Inhalt direkt aus einer Secret-Datei zu lesen (z. B. `ZENITCAST_ENCRYPTION_KEY_FILE=/run/secrets/zc_enc_key`; beide gleichzeitig zu setzen ist ein Fehler).

Quelle im Code: `internal/env/env.go` · Live-Prüfung: `GET /api/media/setup-guide` & `GET /readyz`.

| Variable | Pflicht (Rolle) | Woher bekomme ich es? | Wo trage ich es ein? | Wie nutzt das Backend es? | Optimal-Standard |
|---|---|---|---|---|---|
| `ZENITCAST_DATABASE_URL` | Ja (`app`, `all`) | PostgreSQL-Instanz (Managed DB oder Compose/Helm) | Env / Secret (`_FILE`) | Primäre Datenbank für Entwürfe, Konten, Audit-Log, versionierte Konfiguration (`media`) und verschlüsselten Vault. Nur `postgres://` oder `postgresql://`. | `postgres://zenitcast:<PASS>@postgres:5432/zenitcast?sslmode=require` |
| `ZENITCAST_REDIS_URL` | Ja (`app`, `worker`, `all`) | Redis / Valkey (Compose/Helm oder Managed) | Env / Secret (`_FILE`) | Job-Queue zwischen App und Worker sowie einmalige PKCE-OAuth-States (`GetDel`, z. B. Google Flow). Nur `redis://`, `rediss://` oder `unix://`. | `redis://redis:6379/0` (oder `rediss://` mit TLS) |
| `ZENITCAST_ENCRYPTION_KEY` | Ja (`app`, `all`) | Einmalig erzeugter zufälliger **32-Byte-Base64-Schlüssel** (Standard- oder URL-Base64, mit/ohne Padding — **kein Hex**) | Env / Secret (`_FILE`) | Verschlüsselt alle OAuth-Tokens, API-Keys, S3-Zugangsdaten und MCP-Secrets mit AES-256-GCM (inkl. AAD) im PostgreSQL-Vault. **Getrennt vom DB-Backup sichern!** | `openssl rand -base64 32` |
| `ZENITCAST_PUBLIC_URL` | Ja (`app`, `all`) | Öffentlich per HTTPS erreichbare Domain deiner Instanz (ohne Slash am Ende) | Env / Secret | Erzeugt exakte OAuth-Redirect-URIs für Meta & Google, setzt `__Host-zc_session`-Secure-Cookies und steuert CORS/HSTS. | `https://cast.deine-domain.de` |
| `ZENITCAST_DATA_DIR` | Empfohlen (Default `/data`) | Beschreibbares Verzeichnis bzw. persistentes Docker-/Kubernetes-Volume | Env | Speichert lokale Medienkopien (und Spiegelungen im `hybrid`-Modus) unter `<ZENITCAST_DATA_DIR>/media`. In `deploy/k8s/` ist das PVC nur am Worker gemountet; im Helm-Chart ist `app.persistence.enabled` standardmäßig `false` (`s3` für Multi-Replica empfohlen). | `/data` (Container) bzw. `/var/lib/zenitcast` (Host) |

### Schlüssel erzeugen (Copy-Paste)

```sh
# 32-Byte-Base64-Schlüssel für ZENITCAST_ENCRYPTION_KEY (Linux/macOS)
openssl rand -base64 32
```

```powershell
# Alternative unter Windows PowerShell 5.1
$b = New-Object byte[] 32; [Security.Cryptography.RandomNumberGenerator]::Create().GetBytes($b); [Convert]::ToBase64String($b)
```

### Minimale `.env`-Vorlage

```dotenv
ZENITCAST_ROLE=all
ZENITCAST_DATABASE_URL=postgres://zenitcast:STARKES_PASSWORT@postgres:5432/zenitcast?sslmode=disable
ZENITCAST_REDIS_URL=redis://redis:6379/0
ZENITCAST_ENCRYPTION_KEY=<HIER_32_BYTE_BASE64_EINSETZEN>
ZENITCAST_PUBLIC_URL=https://cast.deine-domain.de
ZENITCAST_DATA_DIR=/data
```

> **Hinweis zur Schlüsselrotation:** Beim Wechsel des Schlüssels übergibst du den bisherigen Wert vorübergehend in `ZENITCAST_ENCRYPTION_KEY_OLD`. Der Vault deckt automatisch alle Scopes (`oauth.client`, `discord.bot`, `llm.token`, `mastodon.app`, `source.key`, `media.provider`, `media.mcp`, `media.storage`, `media.google.oauth.client`, `media.google.oauth.token`) ab.

---

## 2. Instagram / Meta Graph API (Posting, Insights & Stil-Import)

Ein verbundenes **Instagram-Business- oder Creator-Konto** (verknüpft mit einer Facebook-Seite) liefert drei Funktionen auf einmal: **Veröffentlichung**, **60-Tage-Insights** und den **automatischen Markenstil-Import** unter `/studio` (Farbpalette, Bildstimmung, Format, Tonalität, Hashtags).

Quelle im Code: `internal/publish/meta/meta.go` (`DefaultScopes`), `internal/web/handlers_studio.go`.

### Exakte Redirect-URI (Callback-URL)

```text
${ZENITCAST_PUBLIC_URL}/api/oauth/meta/callback
```

Beispiel: `https://cast.deine-domain.de/api/oauth/meta/callback`

### Exakte OAuth-Scopes (`meta.DefaultScopes`)

```text
pages_show_list,pages_read_engagement,pages_manage_posts,read_insights,instagram_basic,instagram_content_publish,instagram_manage_insights,business_management
```

### Benötigte Daten im Detail

| Datenpunkt | Pflicht | Woher bekomme ich es? | Wo trage ich es ein (UI / Env / Vault)? | Wie nutzt das Backend es? | Optimal-Standard |
|---|---|---|---|---|---|
| **Meta App ID** (`clientId`) | Ja | [Meta for Developers](https://developers.facebook.com/apps/) → App (Typ *Business*) → **Facebook Login** → Einstellungen | **UI:** `/accounts` → **OAuth-Apps → Meta** · **API:** `PUT /api/platforms/meta/oauth-client` · **Vault:** `oauth.client` / `meta` | Startet den Facebook-Login-OAuth-Flow für Facebook-Seiten und verknüpfte Instagram-Konten. | Produktiv-App im Live-Modus (oder Testrollen für Start) |
| **Meta App Secret** (`clientSecret`) | Ja | Selbe App unter *Einstellungen → Allgemein → App-Geheimnis* | **UI:** `/accounts` → **OAuth-Apps → Meta** · **Vault:** `oauth.client` / `meta` (write-only) | Tauscht den OAuth-Code gegen ein langlebiges User-Token und liest den Page-Access-Token von `/me/accounts`. | Nie im Client/JSON speichern; nur im Vault |
| **Redirect-URI** | Ja | Automatisch aus `ZENITCAST_PUBLIC_URL` abgeleitet | **Meta Portal:** *Facebook Login → Einstellungen → Gültige OAuth-Redirect-URIs* | Muss zeichengenau übereinstimmen, sonst schlägt der Login mit `redirect_uri_mismatch` fehl. | `${ZENITCAST_PUBLIC_URL}/api/oauth/meta/callback` (HTTPS) |
| **Scopes** | Ja | Vorgegeben durch ZenitCast (`meta.DefaultScopes`) | **Meta Portal:** App-Berechtigungen / App Review | Deckt Seiten-Listen, Posting, Insights sowie Instagram-Veröffentlichung und -Stil-Import ab. | Alle 8 oben genannten Scopes freischalten |
| **Business-/Creator-Konto** | Ja | Instagram-Einstellungen → *Kontoart wechseln* → Business/Creator und mit Facebook-Seite verknüpfen | **UI:** `/accounts` → **Konto verbinden → Meta** (Ziel: `instagram`) | Dient als Quelle für den Markenstil-Import (`POST /api/media/style/import`, Standard: letzte 12 Beiträge) und als Ziel für den Autopilot. | `target: "instagram"` (Seitenverhältnis `4:5`) |

> **Wichtig für Instagram-Publishing & App Review:**
> - Instagram erlaubt **keine reinen Textposts** und benötigt zum Veröffentlichen eine **öffentlich erreichbare `https://`-Medien-URL** (max. **50 API-Posts pro 24 h**).
> - Für Konten außerhalb deiner eigenen App-Rollen (Admin/Tester/Entwickler) ist ein **Meta App Review** für die genannten Scopes erforderlich.
> - **Alternativen für den Stil-Import:** Falls noch kein Instagram-Konto verbunden ist, unterstützt `/studio` auch **Bluesky**, **Mastodon** sowie den **manuellen Stil-Import** über bis zu 25 Beispiel-Captions (`manualCaptions`) und Stil-Notizen (`styleNotes`).
> - **Stil-Import 2.0 (Vision-KI & Format-Metadaten):** `GET /api/media/style` meldet über `visionReady` und `visionProvider`, ob eine Vision-KI aktiv ist. Bei `POST /api/media/style/import` (`useVision`, Standard `true`) liest ZenitCast zusätzlich Instagram-Karussell-Slides (`slideCount`) und Reel-Metadaten (`isReel`, `aspectRatio`) aus und analysiert Bilder automatisch über **Gemini `gemini-3-flash-preview` (API-Key oder Google OAuth Vertex AI)** oder **OpenAI `gpt-5-mini`** (mit automatischem Fallback auf die lokale Pure-Go-Layout-Analyse). Das Profil umfasst u. a. `colorRoles`, `layoutPattern`, `graphicStyle`, `typographyStyle`, `textOverlayStyle`, `backgroundStyle`, `videoStyle`, `visualElements`, `imagePromptGuide`, `videoPromptGuide` sowie `imageCount`/`videoCount`/`carouselCount` und die Audit-Felder `visionAnalyzedImages` und `visionProvider`. Diese Felder fließen direkt in `defaults/prompts/media_prompt.txt` und den `autopilotPlanner` ein.

---

## 3. Google Flow (Nano Banana & Veo 3.1 / Gemini Omni) — Ein Google-Konto

Über den offiziellen **Google OAuth 2.0 (Authorization Code + PKCE S256) / Gemini API / Vertex AI**-Stack versorgt **ein einziges Google-Konto** sowohl die Bildgenerierung (**Nano Banana**) als auch die Videogenerierung / Image-to-Video (**Veo 3.1 / Gemini Omni**). In der 2-Stufen-Pipeline **Reel & Flow** (`POST /api/drafts/{id}/media/google-flow`) lässt sich zusätzlich **`keyframeProvider: "antigravity"`** mit Veo 3.1 oder Kling 4.5 kombinieren (inkl. gemeinsamer Fotorealismus-/Reel-Cinematic-Preset-Engine `visualPreset` und `reelMode: true` für `9:16`).

Quelle im Code: `internal/media/provider/google_oauth.go` (`DefaultGoogleOAuthScopes`), `internal/web/handlers_google_flow.go`.

### Exakte Redirect-URI (Callback-URL)

```text
${ZENITCAST_PUBLIC_URL}/api/media/google/oauth/callback
```

Beispiel: `https://cast.deine-domain.de/api/media/google/oauth/callback`

### Exakte OAuth-Scopes (`provider.DefaultGoogleOAuthScopes`)

- `openid`
- `email`
- `profile`
- `https://www.googleapis.com/auth/cloud-platform`
- `https://www.googleapis.com/auth/generative-language`

### Benötigte Daten im Detail

| Datenpunkt | Pflicht | Woher bekomme ich es? | Wo trage ich es ein (UI / Env / Vault)? | Wie nutzt das Backend es? | Optimal-Standard |
|---|---|---|---|---|---|
| **OAuth Client ID** (`clientId`) | Für OAuth | Google Cloud Console → *APIs & Dienste → Anmeldedaten → OAuth-2.0-Client-ID (Webanwendung)* | **UI:** `/media-ai` → **Google Flow** · **API:** `PUT /api/media/google/oauth/client` · **Vault:** `media.google.oauth.client` / `default` | Identifiziert deine ZenitCast-Instanz beim PKCE-gesicherten Google-Login. | Eigene Web-App-Client-ID pro Umgebung |
| **OAuth Client Secret** (`clientSecret`) | Für OAuth | Selber OAuth-Client in der Google Cloud Console | **UI:** `/media-ai` → **Google Flow** · **Vault:** `media.google.oauth.client` / `default` (write-only) | Tauscht den Authorization-Code gegen Access- & Refresh-Token; aktualisiert Tokens automatisch 2 Min. vor Ablauf. | Write-only im Vault; leeres Feld behält den gespeicherten Wert |
| **Redirect-URI** | Für OAuth | Automatisch aus `ZENITCAST_PUBLIC_URL` abgeleitet | **Google Cloud Console:** *Autorisierte Weiterleitungs-URIs* | Callback-Ziel nach Zustimmung; Redis prüft Einmal-State + Session-/User-Bindung (`GetDel`). | `${ZENITCAST_PUBLIC_URL}/api/media/google/oauth/callback` |
| **Verbundenes Google-Token** | Ja (oder API-Key) | Klick auf **Google-Konto verbinden** (`POST /api/media/google/oauth/start`) | **Vault:** `media.google.oauth.token` / `default` | Authentifiziert sowohl Nano Banana (Bild) als auch Veo (Video). Hat Vorrang vor einem gesetzten API-Key. | Ein Google-Konto mit Zugriff auf Gemini API / Vertex AI |
| **AI Studio API-Key (Fallback)** | Alternative zu OAuth | [Google AI Studio](https://aistudio.google.com/) → *API keys* | **UI:** `/media-ai` → Provider `gemini` · **API:** `PUT /api/media/providers/gemini/key` · **Vault:** `media.provider` / `gemini` | Einfacher Fallback über Header `x-goog-api-key`, falls kein OAuth-Client angelegt wird. | Nur nutzen, wenn kein OAuth gewünscht ist |
| **`gcpProjectId` (Vertex AI)** | Optional | Google Cloud Console → *Projekt-ID* (Format: `^[a-z][a-z0-9-]{4,29}$`) | **UI:** `/studio` (Optimal-Konfiguration) oder `/media-ai` · **Konfig:** `media.providers.gemini.gcpProjectId` | Wenn gesetzt (zusammen mit OAuth-Token), routet ZenitCast Aufrufe automatisch über **Vertex AI** statt über die Gemini API. | Leer lassen für Gemini API; sonst deine Projekt-ID |
| **`gcpLocation` (Vertex AI)** | Optional | Google Cloud Console → unterstützte Vertex-AI-Region | **UI:** `/studio` oder `/media-ai` · **Konfig:** `media.providers.gemini.gcpLocation` | Bestimmt den regionalen Vertex-AI-Host (`https://<gcpLocation>-aiplatform.googleapis.com`). | Leer (Fallback `us-central1`) oder `europe-west4` |
| **`defaultImageModel`** | Nein | Preset-Auswahl: `gemini-nano-banana-3`, `gemini-3-pro-image`, `gemini-3.1-flash-image` | **UI:** `/studio` → **Optimal-Konfiguration** · **Konfig:** `media.providers.gemini.defaultImageModel` | Standard-Modell für Text-to-Image und Stufe 1 (Keyframe) der Reel-&-Flow-Pipeline. Veraltete Legacy-IDs werden automatisch auf moderne Modelle hochgestuft. | `gemini-nano-banana-3` |
| **`defaultVideoModel`** | Nein | Preset-Auswahl: `veo-3.1-generate-preview`, `veo-3.1-fast-generate-preview`, `gemini-omni-1.2-flash` | **UI:** `/studio` → **Optimal-Konfiguration** · **Konfig:** `media.providers.gemini.defaultVideoModel` | Standard-Modell für Text-to-Video und Stufe 2 (Image-to-Video) der Reel-&-Flow-Pipeline. | `veo-3.1-generate-preview` |

> **Erforderliche APIs in Google Cloud:** Aktiviere im Projekt die **Generative Language API** und — falls du `gcpProjectId` für Vertex-AI-Routing setzt — zusätzlich die **Vertex AI API**. Nach erfolgreichem Google-Flow-OAuth-Login wird `providers.gemini.enabled` automatisch auf `true` gesetzt (nicht-fatal, falls das Konfigurations-Update fehlschlägt).

---

## 4. S3 Object Storage & 60-Tage-Aufbewahrung

ZenitCast unterstützt ohne externes SDK (reines Go, AWS SigV4) jedes S3-kompatible Objekt-Storage-System (**AWS S3**, **Cloudflare R2**, **Hetzner Object Storage**, **MinIO**).

Quelle im Code: `internal/settings/media.go` (`MediaStorageConfig`, `MediaS3Config`), `internal/web/handlers_media.go`.

### Konfigurationsfelder (`media.storage`)

| Feld | Pflicht | Woher bekomme ich es? | Wo trage ich es ein? | Wie nutzt das Backend es? | Optimal-Standard |
|---|---|---|---|---|---|
| `backend` | Ja | Betriebsentscheidung (`local`, `s3`, `hybrid`) | **UI:** `/studio` → **Optimal-Konfiguration** · **Konfig:** `media.storage.backend` | `local`: nur Disk. `s3`: nur S3. `hybrid`: S3 als dauerhafter Primärspeicher + lokaler Spiegel (schnelle Reads & `ffmpeg`-Pfad). | `local` (Basis) → **`hybrid`** (Produktion) |
| `retentionDays` | Nein | Richtlinie (1–3650 Tage) | **UI:** `/studio` · **Konfig:** `media.storage.retentionDays` (Fallback: `media.defaults.retentionDays`) | Löscht abgelaufene Assets und verwaiste Dateien beim stündlichen Housekeeping automatisch aus **S3 und lokalem Speicher**. | **`60`** |
| `s3.endpoint` | Bei S3/Hybrid | Anbieter-Endpoint (z. B. `https://fsn1.your-objectstorage.com`, `https://<acct>.r2.cloudflarestorage.com`, `http://10.0.10.30:9000`) | **UI:** `/studio` · **Konfig:** `media.storage.s3.endpoint` | Ziel-URL für SigV4-signierte S3-Anfragen (geschützt durch `netguard`-SSRF-Filter). | HTTPS-Endpoint des Anbieters |
| `s3.region` | Bei S3/Hybrid | Region deines Buckets (z. B. `eu-central-1`, `fsn1`, `auto` für R2) | **UI:** `/studio` · **Konfig:** `media.storage.s3.region` | Teil der AWS-SigV4-Signatur (`AWS4-HMAC-SHA256`). | **`eu-central-1`** |
| `s3.bucket` | Bei S3/Hybrid | Name des vorab angelegten Buckets | **UI:** `/studio` · **Konfig:** `media.storage.s3.bucket` | Ziel-Bucket für generierte Bilder, Videos und Audio-Dateien. | Eigener Bucket nur für ZenitCast (z. B. `zenitcast-media`) |
| `s3.prefix` | Nein | Frei wählbarer Ordner-Präfix | **UI:** `/studio` · **Konfig:** `media.storage.s3.prefix` | Trennt ZenitCast-Objekte sauber im Bucket (inkl. Probe-Pfad `<prefix>/.zenitcast-probe/<uuid>`). | **`zenitcast/media`** |
| `s3.pathStyle` | Nein | Kompatibilitätsflag des Anbieters | **UI:** `/studio` · **Konfig:** `media.storage.s3.pathStyle` | `true`: `endpoint/bucket/key` (MinIO, R2). `false`: `bucket.endpoint/key` (AWS S3, Hetzner). | `true` (Code-Default) bzw. `false` bei AWS/Hetzner |
| `s3.allowPrivate` | Nein | Nur für internes LAN (RFC 1918/4193/6598) | **UI:** `/studio` · **Konfig:** `media.storage.s3.allowPrivate` | Erlaubt private LAN-Ziele (z. B. internes MinIO). Loopback (`127.0.0.1`, `::1`), Link-Local und Cloud-Metadaten bleiben **immer** gesperrt. | **`false`** |
| `s3.localMirror` | Nein | Betriebsentscheidung | **UI:** `/studio` · **Konfig:** `media.storage.s3.localMirror` | Hält im `hybrid`-Modus eine lokale Kopie für schnelle Vorschau und `ffmpeg`-Muxing vor. | **`true`** |
| `s3.timeoutSeconds` | Nein | Netzwerk-Latenz (Default `60`) | **Konfig:** `media.storage.s3.timeoutSeconds` | Timeout pro S3-Request. | **`60`** |

### Write-Only S3-Zugangsdaten (Tresor / Vault)

| Feld | Pflicht | Woher bekomme ich es? | Wo trage ich es ein? | Wie nutzt das Backend es? | Optimal-Standard |
|---|---|---|---|---|---|
| `accessKeyId` | Bei S3/Hybrid | IAM-Benutzer / Access Key (max. 256 Zeichen) | **UI:** `/media-ai` → **S3 Object Storage** · **API:** `PUT /api/media/storage/credentials` · **Vault:** `media.storage` / `s3` | Signiert Uploads, Downloads, Bereinigung und Verbindungstest (`POST /api/media/storage/test`). | Minimalrechte: nur eigener Bucket & Präfix `zenitcast/media/*` |
| `secretAccessKey` | Bei S3/Hybrid | Geheimer Schlüssel zum Access Key (max. 512 Zeichen) | **UI:** `/media-ai` · **Vault:** `media.storage` / `s3` (write-only) | HMAC-Signatur; wird **nie** in Exports, Logs oder API-Antworten ausgegeben. | Regelmäßig rotieren |
| `sessionToken` | Optional | Nur bei temporären STS-Credentials (max. 4096 Zeichen) | **API/UI:** `PUT /api/media/storage/credentials` · **Vault:** `media.storage` / `s3` | Wird als `X-Amz-Security-Token` mitgeschickt, sofern gesetzt. | Leer bei statischen IAM-Keys |

### Anbieter-Spickzettel (Endpoint / Region / PathStyle)

| Anbieter | `endpoint` | `region` | `pathStyle` | `allowPrivate` |
|---|---|---|---|---|
| **AWS S3** | `https://s3.eu-central-1.amazonaws.com` | `eu-central-1` | `false` | `false` |
| **Hetzner Object Storage** | `https://fsn1.your-objectstorage.com` | `fsn1` | `false` | `false` |
| **Cloudflare R2** | `https://<account-id>.r2.cloudflarestorage.com` | `auto` | `true` | `false` |
| **MinIO (Self-Hosted LAN)** | `http://10.0.10.30:9000` | `us-east-1` | `true` | `true` |

> **Verbindung prüfen:** Nach dem Speichern unter `/media-ai` auf **S3-Verbindung testen** klicken (`POST /api/media/storage/test`). Das Backend führt einen sicheren `write → read → verify → delete`-Test unter `<prefix>/.zenitcast-probe/<uuid>` aus.
>
> **SigV4-Retries, Redaction & Kubernetes-Persistenz:**
> - **Begrenzte Retries (`internal/media/s3_storage.go`):** Transiente Antworten `429`, `502`, `503` und `504` werden höchstens **2-mal** wiederholt (`250 ms` Basis-Backoff, exponentiell verdoppelt; numerisches `Retry-After` gedeckelt auf `5 s`), ausschließlich bei leeren oder über `GetBody` wiederholbaren Request-Bodies; jeder Versuch wird frisch per AWS SigV4 signiert.
> - **Redaction (`internal/media/s3_sigv4.go`):** `S3Credentials.String()`/`GoString()` geben immer `[REDACTED]` zurück. `redactS3` entfernt rohe sowie URL-/Pfad-codierte Keys/Tokens, `Authorization`-/`x-amz-security-token`-Header, SigV4-Query-Parameter (`x-amz-signature`, `x-amz-credential`, `x-amz-security-token`) und XML-Felder (`AccessKeyId`, `SignatureProvided`). Transportfehler werden in `redactedError` gekapselt (`errors.Is` bleibt erhalten).
> - **Fehlende lokale/S3-Datei:** Liefert der Storage `os.ErrNotExist`, antwortet `GET /api/media/{id}` sauber mit HTTP **`404`** (`not_found`).
> - **Kubernetes / Helm (`deploy/helm/zenitcast/values.yaml` & `deploy/k8s/`):** Im Standard-Manifest `deploy/k8s/` ist das `zenitcast-data`-PVC (`5Gi`, RWO) nur am Worker gemountet; im Helm-Chart ist `app.persistence.enabled` standardmäßig `false` (für `replicaCount > 1` aus lassen, außer `existingClaim` nutzt `ReadWriteMany`; `enabled: true` schaltet die Deployment-Strategie auf `Recreate`). Für Multi-Replica-App-Pods empfiehlt sich **`backend: "s3"`**.

---

## 5. Optionale Provider & MCP-Server

Google Flow deckt Bild und Video bereits vollständig ab. Weitere Anbieter dienen als Fallback-Kette, für Audio (TTS/SFX/Musik) oder für Self-Hosted-Pipelines.

Quelle im Code: `internal/settings/media.go`, `internal/web/vault.go`.

### Eingebaute KI-Provider (`media.providers`)

| Provider-ID | Zweck | Standard-`baseUrl` | Timeout | API-Key Vault-Scope (`PUT /api/media/providers/{id}/key`) | Optimal-Standard |
|---|---|---|---|---|---|
| `openart` | Bild (`flux-3-pro`), Video (`kling-4.5-preview`), Image-to-Video | `https://api.openart.ai/v1` | `300 s` | `media.provider` / `openart` | `enabled: false` (nur bei Bedarf) |
| `openai` | Bild (`gpt-image-2.6-sunburst`, `gpt-image-2.6-flare`), Audio TTS (`gpt-realtime-2.1-mini`), Vision (`gpt-5-mini`) & **kompatible Gateways** (LiteLLM, OpenRouter, fal.ai-Proxy) | `https://api.openai.com/v1` | `180 s` | `media.provider` / `openai` | `enabled: false` (Basis-URL frei überschreibbar) |
| `elevenlabs` | Audio TTS (`eleven_v3`, `eleven_v4`, `eleven_flash_v2_5`), SFX (`/v1/sound-generation`), Live-Stimmenliste (`/v1/voices`) | `https://api.elevenlabs.io/v1` | `120 s` | `media.provider` / `elevenlabs` | `enabled: false` (nur wenn Audio gewünscht) |
| `antigravity` | Bildgenerierung über installierte `agy`-CLI (`auto`, `gemini-4-neon-high`, `gemini-4-carbon-high`, `gemini-helium-high`, `gemini-4-hydrogen-high`) — auch als `keyframeProvider: "antigravity"` in Reel & Flow | *(CLI auf Worker/Host)* | `240 s` | **Kein Vault-Secret** (CLI-Login unter `/llm`, geteiltes `/data/cli-home`) | `enabled: false`, `defaultImageModel: "auto"` |
| `custom` | Self-Hosted / ComfyUI / HTTP-Webhook (`/generate/image`, `/generate/video`, `/generate/audio`) | *(eigene URL)* | `120 s` | `media.provider` / `custom` | `enabled: false`; `allowPrivate: true` nur für LAN-Hosts |

#### Antigravity CLI (`agy`) Bildgenerierung

- **Kein API-Key / kein Vault-Secret nötig:** Nutzt die installierte `agy`-CLI (`image-generator` Subagent / Nano Banana) und die bestehende CLI-Anmeldung.
- **Installation & Login:** Direkt über **`/llm`** in der Web-UI installieren und anmelden. `PUT`/`DELETE /api/media/providers/antigravity/key` werden mit HTTP `400` abgelehnt.
- **Geteiltes Auth-Verzeichnis:** Im Split-/Kubernetes-Betrieb liegt die CLI-Authentifizierung unter **`/data/cli-home`** auf dem Worker-PVC; `app` leitet Bildaufträge (`CmdMediaImage`) und Prüfungen (`CmdProbe`) über Redis an den `worker` weiter.
- **Sicherer Standard:** `defaultImageModel: "auto"` lässt `--model` weg; `--dangerously-skip-permissions` wird niemals gesetzt. Jede Ausführung läuft isoliert in einem `0700`-Sandbox-Verzeichnis mit `16 MiB`-Limit, Magic-Byte-Prüfung und automatischer Bereinigung.

> **Hinweis zu fal.ai:** In `OptimalMediaConfig()` ist `fal` kein eigener Adapter; nutze ein OpenAI-kompatibles Gateway (`openai` mit angepasster `baseUrl`), einen `custom`-Webhook oder einen MCP-Server. Der Vault-Endpunkt `/api/media/providers/{id}/key` nimmt API-Keys immer write-only entgegen.
> **Live-Test & Schnellschalter:** Alle Provider lassen sich über `POST /api/media/providers/{id}/test` (`ADMIN`-only) live auf Erreichbarkeit und Authentifizierung prüfen (`{ provider, ok, authMode?, latencyMs, message, models? }`, ohne Geheimnisse/Tokens auszugeben). Auf `/media-ai` und `/studio` stehen zudem direkte Aktivieren/Deaktivieren-Schalter pro Provider bereit (`ADMIN`-only).

### Externe MCP-Server (`media.mcpServers`)

| Feld | Pflicht | Beschreibung / Werte | Woher / Wo eintragen? | Optimal-Standard |
|---|---|---|---|---|
| `id` | Ja | Eindeutige ID (`^[a-z0-9][a-z0-9_-]{0,63}$`) | **Konfig:** `media.mcpServers[].id` | z. B. `openart-mcp`, `comfy-mcp` |
| `transport` | Ja | **`streamable-http`**, **`sse`** oder **`stdio`** | **Konfig:** `media.mcpServers[].transport` | `streamable-http` für Remote-Server |
| `url` / `command` + `args` | Ja | HTTP(S)-URL bei `streamable-http`/`sse`, Befehl + Argumente bei `stdio` | **Konfig:** `media.mcpServers[]` | Nur vertrauenswürdige Endpunkte |
| **`allowedTools`** | **Ja** (Default-Deny!) | Exakte Liste erlaubter Tool-Namen (keine Wildcards!). **Leere Liste = alle Tool-Aufrufe blockiert (`403 tool_not_allowed`).** | **Konfig:** `media.mcpServers[].allowedTools` (Tool-Namen zuerst über `/media-ai` → **Prüfen** ermitteln) | Nur explizit geprüfte Generierungs-Tools freigeben |
| `toolMappings` | Empfohlen | Mapping je Tool (`kind`: `image`/`video`/`audio`, `promptArg`, `imageArg`, `modelArg`, `aspectRatioArg`, `durationArg`, `voiceArg`, `extraArgs`) | **Konfig:** `media.mcpServers[].toolMappings` | Exakt nach `inputSchema` (in `/media-ai` aufklappbar) |
| `allowPrivate` | Nein | Opt-in für private LAN-Adressen (RFC 1918/4193/6598) | **Konfig:** `media.mcpServers[].allowPrivate` | `false` |
| **MCP-Secrets** (`token`, `headers`, `env`) | Optional | Bearer-Token, HTTP-Header oder erlaubte Env-Vars für `stdio` (`PATH`, `HOME`, `USERPROFILE` werden nie überschrieben) | **UI:** `/media-ai` → **MCP-Server** · **API:** `PUT /api/mcp/servers/{id}/secret` · **Vault:** `media.mcp` / `<serverId>` | Write-only im Vault; nie in `media.json` |

---

## 6. Täglicher Autopilot & Optimal-Standardwerte

Alle Werte stammen 1:1 aus `settings.OptimalMediaConfig()` (`internal/settings/media.go`) und lassen sich unter **`/studio` → Tab „Optimal-Konfiguration“** einsehen, anpassen oder über `PUT /api/media/settings` mit `"resetToOptimal": true` (unter Erhalt des importierten `brandStyle` und `brandVisualStyle`) zurücksetzen.

| Bereich | Feld | Optimal-Standard | Warum ist dieser Wert optimal? |
|---|---|---|---|
| **Google Flow** | `providers.gemini.defaultImageModel` | `gemini-nano-banana-3` | Schnelles, modernes Nano-Banana-Standardmodell für fotorealistische Feed-Bilder & Keyframes (Legacy-IDs werden automatisch aktualisiert). |
| **Google Flow** | `providers.gemini.defaultVideoModel` | `veo-3.1-generate-preview` | Aktuellstes Veo-Modell mit optionalem nativem Audio für Image-to-Video. |
| **Google Flow** | `providers.gemini.timeoutSeconds` | `300` | Ausreichend Puffer für asynchrone Veo-Video-Jobs. |
| **Routing** | `routing.image` | `["gemini", "antigravity", "openai", "openart"]` | Nutzt zuerst Google Flow; fällt bei Bedarf automatisch auf Antigravity CLI (`agy`), OpenAI oder OpenArt zurück. |
| **Routing** | `routing.video` | `["gemini", "openart", "openai"]` | Veo primär, OpenArt/OpenAI als Fallback. |
| **Routing** | `routing.imageToVideo` | `["openart", "gemini"]` | Bewährte Reihenfolge für Animation bestehender Bilder. |
| **Routing** | `routing.audioTts` / `Sfx` / `Music` | `["elevenlabs", "openai"]` / `["elevenlabs"]` / `["elevenlabs"]` | Beste Sprach- und SFX-Qualität, nur aktiv wenn Audio angefordert wird. |
| **Formate** | `defaults.aspectRatios` | `meta: "4:5"`, `instagram: "4:5"`, alle anderen (`facebook`, `x`, `linkedin`, `mastodon`, `bluesky`, `discord`, `reddit`): `"16:9"` | Plattformnative Seitenverhältnisse: mehr Fläche im Instagram-Feed (`4:5`), sauberer Beschnitt auf Desktop/Timeline (`16:9`). |
| **Audio** | `defaults.audioEnabledByDefault` | `false` | Audio ist 100 % optional — spart Kosten, Zeit und verhindert unerwünschte Tonspuren bei Bild-/Video-Posts. |
| **Audio** | `defaults.autoMuxAudioWithVideo` | `false` | Kein automatisches Re-Muxing; Zusammenführen bleibt eine bewusste Aktion (graceful ohne `ffmpeg`). |
| **Limits** | `defaults.maxImageMB` / `VideoMB` / `AudioMB` | `16` / `200` / `32` | Deckt hochwertige Assets ab, schützt aber vor übergroßen Dateien und Plattform-Ablehnungen. |
| **Limits** | `defaults.maxAssetsPerDraft` | `12` | Genug Raum für Varianten, Keyframes und Video-Assets pro Entwurf. |
| **Speicher** | `storage.backend` | `local` *(Produktion: `hybrid`)* | Startet ohne Pflicht-S3-Account; nach Eintragung der S3-Daten auf `hybrid` umstellen. |
| **Speicher** | `storage.retentionDays` & `defaults.retentionDays` | `60` | Deckt den kompletten 60-Tage-Insights-Horizont ab und hält Bucket sowie Disk sauber. |
| **Speicher** | `storage.s3.region` / `prefix` / `pathStyle` / `allowPrivate` / `localMirror` / `timeoutSeconds` | `eu-central-1` / `zenitcast/media` / `true` / `false` / `true` / `60` | DSGVO-nahe EU-Region, klarer Bucket-Präfix, SSRF-sicher (`allowPrivate: false`), lokaler Spiegel für `ffmpeg`. |
| **Autopilot** | `autopilot.enabled` | `false` | Erst aktivieren, wenn Konto, Google Flow und (optional) Stil-Import + S3 bereit sind. |
| **Autopilot** | `autopilot.dailyTime` | `"09:00"` | Einmal täglich um 09:00 Uhr in der konfigurierten Zeitzone (Standard `Europe/Berlin`, idempotent pro Kalendertag). |
| **Autopilot** | `autopilot.lookbackDays` | `60` | Identisch zur Medien-Aufbewahrung — wählt Trends auf stabiler 60-Tage-Datenbasis. |
| **Autopilot** | `autopilot.maxPostsPerDay` | `1` | Ein hochwertiger Beitrag pro Tag statt Spam oder überhöhte KI-Kosten. |
| **Autopilot** | `autopilot.preferredMediaKind` | `"auto"` | Wählt automatisch den laut 60-Tage-Insights erfolgreichsten Medientyp (Fallback `"image"` bei `< 2` Posts). |
| **Autopilot** | `autopilot.useImportedStyle` | `true` | Übernimmt Tonalität, Schreibstil, Signatur-Hashtags und Do-Regeln aus dem importierten Instagram-/Markenstil. |
| **Autopilot** | `autopilot.includeAudio` | `false` | Hält tägliche Autopilot-Läufe schlank, günstig und fehlerarm. |
| **Autopilot** | `autopilot.autoApprove` | `false` | **Review-First:** Schützt deine Marke — generierte Entwürfe landen erst in der Freigabe-Warteschlange statt blind live zu gehen. |
| **Autopilot** | `autopilot.autoSchedule` | `false` | **Review-First:** Ein Mensch entscheidet über Zeitpunkt und Veröffentlichung, bis Qualität und Stil stabil sitzen. |

---

## 7. Sicher von „Review-First“ auf „Vollautonom“ wechseln

Empfohlenes Vorgehen in 4 Phasen:

1. **Einrichten (0–10 Min.):** Im Tab **Übersicht & Assistent** unter `/studio` alle 4 Schritte auf **Bereit** bringen:
   - Instagram-/Social-Konto verbinden (`/accounts`)
   - Markenstil importieren (`/studio` → **Stil-Import (Instagram & Konten)**)
   - Google Flow verbinden (`/media-ai`)
   - Hybrid-S3 (60 Tage) & Autopilot konfigurieren (`/studio` → **Optimal-Konfiguration**)
2. **Qualität prüfen (1–2 Wochen):** Autopilot mit `enabled: true`, **`autoApprove: false`**, **`autoSchedule: false`** (**Review-Queue (Optimal-Start)**) laufen lassen und tägliche Entwürfe in **Freigabe** kontrollieren.
3. **Stil & Prompts feinschleifen:** Bei Bedarf Farbpalette, `visualStyle`, `tone`, `signatureHashtags`, `doRules` und `dontRules` im **Stil-Profil-Editor** nachjustieren.
4. **Vollautonom aktivieren (optional):** Unter **`/studio` → Optimal-Konfiguration → Sicherheitsmodus** auf **Vollautonom (Auto-Freigabe & Einplanen)** wechseln (setzt `autoApprove: true` und `autoSchedule: true` nach Bestätigungsdialog). Danach gehen tägliche Entwürfe automatisch in die Planung auf den nächsten freien Zeitslot.

> **Rückweg jederzeit in 1 Klick:** Stelle den Sicherheitsmodus zurück auf **Review-Queue (Optimal-Start)** oder sende `PUT /api/media/settings` mit `"resetToOptimal": true` — dein importierter Markenstil bleibt dabei vollständig erhalten.

---

## 8. Vollständiges JSON-Startpaket (Copy-Paste)

Dieses Beispiel spiegelt exakt `OptimalMediaConfig()` wider (ohne Geheimnisse, direkt gültig für `PUT /api/config/media` oder als Basis für `PUT /api/media/settings` unter `"config"`):

```json
{
  "providers": {
    "openart": {
      "enabled": false,
      "baseUrl": "https://api.openart.ai/v1",
      "timeoutSeconds": 300
    },
    "gemini": {
      "enabled": false,
      "baseUrl": "https://generativelanguage.googleapis.com/v1beta",
      "defaultImageModel": "gemini-nano-banana-3",
      "defaultVideoModel": "veo-3.1-generate-preview",
      "timeoutSeconds": 300
    },
    "openai": {
      "enabled": false,
      "baseUrl": "https://api.openai.com/v1",
      "timeoutSeconds": 180
    },
    "elevenlabs": {
      "enabled": false,
      "baseUrl": "https://api.elevenlabs.io/v1",
      "timeoutSeconds": 120
    },
    "antigravity": {
      "enabled": false,
      "defaultImageModel": "auto",
      "timeoutSeconds": 240,
      "allowPrivate": false
    },
    "custom": {
      "enabled": false,
      "timeoutSeconds": 120
    }
  },
  "mcpServers": [],
  "routing": {
    "image": ["gemini", "antigravity", "openai", "openart"],
    "video": ["gemini", "openart", "openai"],
    "imageToVideo": ["openart", "gemini"],
    "audioTts": ["elevenlabs", "openai"],
    "audioSfx": ["elevenlabs"],
    "audioMusic": ["elevenlabs"]
  },
  "defaults": {
    "aspectRatios": {
      "meta": "4:5",
      "instagram": "4:5",
      "facebook": "16:9",
      "x": "16:9",
      "linkedin": "16:9",
      "mastodon": "16:9",
      "bluesky": "16:9",
      "discord": "16:9",
      "reddit": "16:9"
    },
    "audioEnabledByDefault": false,
    "autoMuxAudioWithVideo": false,
    "maxImageMB": 16,
    "maxVideoMB": 200,
    "maxAudioMB": 32,
    "maxAssetsPerDraft": 12,
    "retentionDays": 60
  },
  "storage": {
    "backend": "local",
    "retentionDays": 60,
    "s3": {
      "region": "eu-central-1",
      "prefix": "zenitcast/media",
      "pathStyle": true,
      "allowPrivate": false,
      "timeoutSeconds": 60,
      "localMirror": true
    }
  },
  "autopilot": {
    "enabled": false,
    "dailyTime": "09:00",
    "lookbackDays": 60,
    "maxPostsPerDay": 1,
    "targetPlatforms": [],
    "preferredMediaKind": "auto",
    "useImportedStyle": true,
    "includeAudio": false,
    "autoApprove": false,
    "autoSchedule": false
  }
}
```

---

## 9. Visuelle Konfiguration & Live-Diagnose

- **Visuelle Konfiguration (`/settings`):** Vollständige visuelle Oberfläche für alle Konfigurationsdokumente (`general`, `brand`, `llm`, `media`, `platforms`, `prompts`) inkl. Live-Feldsuche, Modell-Voreinstellungen (Presets), Provider-/Plattform-Status-Badges, Ansichtsmodus-Umschalter und Hinweis-Badge für ungespeicherte Änderungen — live synchronisiert mit dem Raw-JSON-Editor.
- **Direkte Provider-Schalter (`/media-ai` & `/studio`):** Administratoren (`ADMIN`-only) können Medien-Provider direkt aktivieren oder deaktivieren, ohne JSON manuell zu bearbeiten.
- **Live-Provider-Test (`POST /api/media/providers/{id}/test`, nur `ADMIN`):** Prüft Konnektivität und Authentifizierung und liefert `{ provider, ok, authMode?, latencyMs, message, models? }` zurück — ohne jemals Geheimnisse oder Tokens auszugeben.
- **Aktivitäts-Protokoll (`GET /api/media/logs`):** Liefert aktuelle, begrenzte In-Memory-Einträge (`MediaActivityEntry`) inkl. `progressPct` (`{"items": MediaActivityEntry[]}`). Optionale Query-Filter: `draftId`, `status`, `kind`, `limit` (`1..100`).
- **Live-Stream (`GET /api/media/logs/stream`):** Server-Sent Events (SSE) Live-Stream für `MediaActivityEntry`-Ereignisse mit `15 s`-Keepalive, begrenzt auf `64` gleichzeitige Abonnenten. Bei fehlender/unterbrochener SSE-Verbindung wechselt die UI automatisch auf Polling.
- **Media Studio Timeline & Schnelltest:** Zeigt den Live-Fortschritt in Prozent (`progressPct`), einen Versuchszähler sowie ein aufklappbares Protokoll und bietet den 1-Klick-Workflow **„Schnelltest-Bild“**.

---

## 10. Discord Bot (Dual-Mode & Vault-Scope `discord.bot`)

Die Discord-Bot-Integration benötigt **keine Datenbank-Migration** und erweitert bestehende Strukturen abwärtskompatibel (vollständige Anleitung: [DISCORD_BOT.md](DISCORD_BOT.md)):

- **Vault-Scope `discord.bot` (Name: `default`):** Speichert `DiscordBotConfig` (`applicationId`, write-only `botToken`, write-only `publicKey`, `reviewGuildId`, `reviewChannelId`, `allowedDiscordRoleIds`, `allowedDiscordUserIds`, `defaultEmbedColor`, `allowEveryoneMentions`, `commandsSyncedAt`) AES-256-GCM-verschlüsselt mit `secretAAD` (`internal/web/vault_discord.go`).
- **Dual-Mode `platform_account`:** Bestehende Tabellen speichern sowohl Legacy-Webhooks als auch Bot-Konten über `credentials.mode`:
  - `"webhook"` (Standard für Altkonten): `{"mode": "webhook", "webhookUrl": "…"}`
  - `"bot"`: `{"mode": "bot", "useGlobalBot": true}` (optional direktes `botToken`) plus nicht-geheime Kanal-Optionen in `settings` (`guildId`, `guildName`, `channelId`, `channelName`, `channelType`: `"text" | "announcement" | "forum"`, `useEmbed`, `embedColor`, `autoCrosspost`, `autoThread`, `threadNameTemplate`, `forumTagIds`, `ctaLabel`, `allowEveryoneMentions`).
- **Erweiterte `platforms.json`-Defaults (`defaults/config/platforms.json` → `platforms.discord`):**
  - `botEnabled: false`
  - `defaultUseEmbed: true`
  - `defaultAutoCrosspost: false`
  - `defaultAutoThread: false`
  - `allowEveryoneMentions: false`
  - `reviewNotificationsEnabled: false`
  - `reviewChannelId: ""`
  - `allowedDiscordRoleIds: []`
  - `allowedDiscordUserIds: []`
- **Backend-Packages:**
  - `internal/publish/discord`: Dual-Mode-Connector (`discord.go`), REST-v10-Client inkl. `BuildInviteURL` & Rate-Limit-Handling (`bot_client.go`), effektive Rechteauflösung (`permissions.go`), Rich Embeds & Components (`embed.go`) und Engagement-Metriken (`metrics.go`).
  - `internal/discordbot`: Zustandsloser **HTTP Interactions Handler** (`handler.go`, **kein Gateway-WebSocket**, direkt multi-replica-fähig), Ed25519-Signatur- & Replay-Prüfung (`verify.go`, `X-Signature-Ed25519` / `X-Signature-Timestamp`, `MaxTimestampSkew = 5 min`, Body-Limit `256 KiB`), `/zenitcast`-Command-Spec & Sync (`commands.go`) sowie Review-Card-Helper (`notify.go`). Schreibaktionen (`/zenitcast idea`, Review-Buttons) sind **Fail-Closed** ohne gesetzte `allowedDiscordRoleIds`/`allowedDiscordUserIds`.
  - `internal/web/handlers_discord.go`: Alle **13 REST-Endpunkte** (`/api/discord/bot/*` + `POST /api/discord/interactions`, CSRF-befreit und IP-rate-limitiert mit `120/min`, Burst `30`) sowie Adapter für `Store`, `Vault`, `Settings`, `Review` und `Audit`.
- **RBAC-Matrix (`internal/web/routes.go`):**
  - `public` (Ed25519-verifiziert, `503 unavailable` ohne Bot-Konfiguration): `POST /api/discord/interactions`
  - `anyUser`: `GET /api/discord/bot/status`
  - `admin`: `PUT /api/discord/bot/config`, `DELETE /api/discord/bot/config`, `POST /api/discord/bot/test`, `GET /api/discord/bot/guilds`, `GET /api/discord/bot/guilds/{guildId}/channels`, `POST /api/discord/bot/connect-channels`, `POST /api/discord/bot/commands/sync`, `POST /api/discord/bot/channels/{channelId}/test-message`, `DELETE /api/discord/bot/channels/{channelId}/messages/{messageId}`, `POST /api/discord/bot/review/test`, `PATCH /api/discord/bot/accounts/{id}`
