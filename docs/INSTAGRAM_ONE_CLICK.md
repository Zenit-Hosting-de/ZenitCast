# Instagram & Meta 1-Klick-Verbindung

Mit der **1-Klick-Verbindung** bindet ZenitCast deine **Instagram-Business-Konten** und **Facebook-Seiten** direkt über die offizielle **Meta Graph API** und **Facebook Login (OAuth 2.0)** an — ohne manuelle Suche nach Page-IDs oder Instagram-User-IDs und ohne dass jemals ein Access-Token im Browser landet. Beim Veröffentlichen stellt ZenitCast ausgewählte Bilder und Videos automatisch über **HMAC-signierte, kurzlebige HTTPS-Medien-URLs** bereit (inklusive automatischer PNG/GIF→JPEG-Konvertierung für Instagram).

> **Bestehende Meta-Konten & manueller Modus bleiben 100 % kompatibel:** Bereits verbundene Konten funktionieren unverändert weiter, und der manuelle Modus steht im Assistenten weiterhin als Fallback über den Umschalter **„Manuell“** bereit.

- REST-API-Referenz: [API.md](API.md#meta--instagram-1-click-and-public-media)
- Benutzerhandbuch: [USER_GUIDE.md](USER_GUIDE.md#meta-facebook-seite-und-instagram)
- Backend- & Zugangsdaten-Übersicht: [BACKEND_DATA_GUIDE.md](BACKEND_DATA_GUIDE.md)

---

## 3-Minuten-Quickstart

### 1. Einmalig Meta-App anlegen

1. Öffne [Meta for Developers](https://developers.facebook.com/apps/) und lege eine App vom Typ **Business** mit dem Produkt **Facebook Login** an.
2. Kopiere die fertige **Redirect-URL** aus ZenitCast (**Konten → Konto verbinden → Meta**) und trage sie in der Meta-App unter **Facebook Login → Einstellungen → Gültige OAuth-Redirect-URIs** ein:

   ```text
   https://<host>/api/oauth/meta/callback
   ```

3. Stelle sicher, dass die erforderlichen Berechtigungen (Scopes) in der App aktiviert sind:
   `pages_show_list`, `pages_read_engagement`, `pages_manage_posts`, `read_insights`, `instagram_basic`, `instagram_content_publish`, `instagram_manage_insights`, `business_management`.
4. Trage **App-ID** und **App-Secret** in ZenitCast ein und speichere sie (`PUT /api/platforms/meta/oauth-client`). Das App-Secret ist **write-only** und wird AES-256-GCM-verschlüsselt im Vault gespeichert. Sobald die App konfiguriert ist, klappt Schritt 1 im Assistenten automatisch ein.

### 2. Per 1 Klick verbinden

1. Klicke unter **Konten → Konto verbinden → Meta** (oder direkt über **`Ctrl+K` / `⌘K` → „Instagram 1-Klick verbinden“**) auf **„Mit Instagram / Meta verbinden (1-Klick)“** (`POST /api/meta/instagram/discover/start` mit `auth_type=rerequest`).
2. Melde dich bei Meta an und gib deine Seiten sowie Instagram-Business-Konten frei.
3. **Optionales Auto-Connect:** Ist `autoConnectSingle: true` aktiv und findet ZenitCast **genau 1** noch nicht verbundenes Instagram-Business-Konto, wird es sofort automatisch verbunden und du landest direkt auf `/accounts?connected=instagram&account=<id>`.

### 3. Bei mehreren Konten einfach per Klick auswählen

Findet ZenitCast mehrere Seiten oder Instagram-Business-Konten (oder ist `autoConnectSingle: false`), wirst du zu `/accounts?igDiscovery=<token>` weitergeleitet (der Parameter wird sofort wieder aus der URL entfernt):

1. ZenitCast zeigt alle gefundenen **Instagram-Business-Accounts** und **Facebook-Seiten** mit Name, Benutzername, Profilbild sowie Follower- und Beitragszahl — **keine manuelle ID-Suche nötig**.
2. Bereits angebundene Ziele sind mit dem Badge **„Bereits verbunden“** markiert; neue Instagram-Business-Konten sind vorausgewählt.
3. Wähle die gewünschten Konten per Klick aus und bestätige mit **„Ausgewählte Konten verbinden“** (`POST /api/meta/instagram/connect`).
4. Den Anzeigenamen (`displayName`) und eine optionale Fallback-Bild-URL (`imageUrl`, nur `https://`) kannst du später jederzeit inline über **„Einstellungen“** direkt in der Konten-Tabelle anpassen (`PATCH /api/meta/accounts/{id}`).

---

## Automatisches Bild-Hosting für Instagram

Die Instagram Content Publishing API akzeptiert keine direkten Datei-Uploads, sondern ruft Bilder und Videos selbst von einer **öffentlich erreichbaren `https://`-URL** ab. ZenitCast löst das automatisch ohne öffentlichen Bucket-Zugang über **HMAC-signierte, kurzlebige Medien-URLs**:

```text
https://<host>/api/media/public/{id}?exp=<unix>&sig=<hex>&fmt=<orig|jpeg>
```

| Eigenschaft | Verhalten |
|---|---|
| **`https://`-Pflicht** | URLs werden **nur** erzeugt, wenn `ZENITCAST_PUBLIC_URL` (`publicUrl`) mit `https://` beginnt. Über `http://` bleibt `publicMediaReady: false` und es wird keine unsichere URL ausgegeben. |
| **15 Min. TTL** | Jede signierte URL läuft exakt **15 Minuten** nach der Erstellung ab — ausreichend für den Meta-Abruf, danach gibt der Endpunkt `403` zurück. |
| **Domain-separierte Signatur** | HMAC-SHA256 mit einem dedizierten 32-Byte-Schlüssel, abgeleitet aus dem Encryption-Key via `SHA-256("zenitcast:media-public-url:v1:" || key)` — strikt getrennt von Vault-Verschlüsselung und Sessions. |
| **Key-Rotation-fähig** | Beim Prüfen akzeptiert der Server sowohl den aktuellen als auch den alten Keyring-Schlüssel (konstanter Zeitvergleich via `hmac.Equal`). |
| **Automatische PNG/GIF→JPEG-Konvertierung** | Instagram verlangt JPEG für Bilder. Dateien mit `image/png` oder `image/gif` werden automatisch mit `fmt=jpeg` signiert, Transparenz wird auf **weißem Hintergrund** abgeflacht und als JPEG (Qualität 92) ausgeliefert. JPEG-Bilder und Videos bleiben unverändert (`fmt=orig`). |
| **Image-Bomb-Schutz** | Vor der Dekodierung beim öffentlichen JPEG-Transcoding prüft `image.DecodeConfig` strikt auf **max. 8192 × 8192 Pixel** und **max. 40 MP** (die allgemeine Upload-Prüfung erlaubt `16384 × 16384` px / `100 MP`). |
| **Abwärtskompatibilität** | Nur fertige Assets (`status: "ready"`) mit MIME `image/*` oder `video/*` werden ausgeliefert. Eine manuelle `imageUrl` (Fallback) oder `m.Path` funktioniert weiterhin unverändert. |

---

## Sicherheitsmodell

- **AES-256-GCM verschlüsselte Redis-Discovery-Session:** Die während der Kontenauswahl abgerufenen Seiten- und Token-Daten liegen ausschließlich versiegelt in Redis unter `meta:discovery:<sha256hex(token)>` (AAD: `meta-discovery:<token>`, **15 Minuten TTL**).
- **Session- & Benutzer-Bindung:** Jede Discovery-Session ist fest an `SessionID` **und** `UserID` des startenden Admins gebunden. Aufrufe aus einer anderen Browser-Session oder durch andere Benutzer werden abgewiesen (`403`/`404`).
- **0 Access-Tokens im Browser:** Weder Meta App-Secret noch User- oder Page-Access-Tokens werden jemals an das Frontend ausgeliefert, geloggt oder im Audit-Eintrag gespeichert.
- **RBAC:**
  - **`ADMIN`-only:** Discover starten (`POST /api/meta/instagram/discover/start`), Discovery-Ergebnis lesen (`GET /api/meta/instagram/discover/{token}`), Konten verbinden (`POST /api/meta/instagram/connect`) und Meta-Konto bearbeiten (`PATCH /api/meta/accounts/{id}`).
  - **`anyUser` (read-only):** Statusabfrage (`GET /api/meta/instagram/status`, ohne Secrets).
  - **Öffentlich, signiert:** `GET/HEAD /api/media/public/{id}` (ohne Session-Cookie, ausschließlich mit gültiger HMAC-Signatur und unverändertem `fmt`-Parameter).
- **Audit-Log:** Konto-Verbindungen (inkl. Auto-Connect) und Änderungen an `displayName` / `imageUrl` werden vollständig im Audit-Log protokolliert.
- **Rate-Limits & Hardening-Header:** Der öffentliche Medien-Endpunkt nutzt einen eigenen Rate-Limiter; alle Antworten setzen **`X-Content-Type-Options: nosniff`** und `Cache-Control: private, max-age=300`.
- **Doppelpost-Hinweis (Meta):** Die Meta Graph API kennt keinen Idempotency-Key. Prüfe nach einem Timeout immer zuerst die Zielseite bzw. das Instagram-Profil, bevor du einen fehlgeschlagenen Post erneut anstößt.

---

## Troubleshooting

### `publicMediaReady: false` / keine automatische Medien-URL

- **`ZENITCAST_PUBLIC_URL` startet nicht mit `https://`:** Instagram lehnt `http://`-Bild-URLs ab. Setze `ZENITCAST_PUBLIC_URL` (Helm: `publicUrl`) auf deine von außen erreichbare `https://`-Adresse.
- **Kein gültiger Encryption-Key / Keyring:** Stelle sicher, dass `ZENITCAST_ENCRYPTION_KEY` korrekt konfiguriert ist.
- **Prüfung:** Unter **Konten → Konto verbinden → Meta** zeigt der Statusindikator live an, ob das automatische Medien-Hosting einsatzbereit ist.

### Kein Instagram-Business-Konto gefunden

- Nur **professionelle Instagram-Konten** (**Business** oder **Creator**), die direkt mit einer **Facebook-Seite** verknüpft sind, erscheinen über die Meta Graph API.
- Öffne in Instagram **Einstellungen → Kontoart und Tools** (auf professionelles Konto wechseln) und verknüpfe das Konto mit der zugehörigen Facebook-Seite.
- Erscheint eine Seite weiterhin nicht, starte die 1-Klick-Verbindung erneut — dank `auth_type=rerequest` fragt Meta die Seitenfreigabe nochmals explizit ab.

### Fehlende Meta-App-Rechte (`invalid_scope` / `access_denied`)

- Prüfe, ob alle oben genannten Berechtigungen in der Meta-App aktiviert sind und dein Meta-Konto eine Rolle in der App bzw. Admin-/Editor-Rechte auf der Facebook-Seite besitzt.
- Für den Einsatz außerhalb eigener Entwickler-/Testrollen verlangt Meta ein abgeschlossenes **App Review**.
- Bei **`redirect_uri_mismatch`**: Prüfe Zeichen für Zeichen, ob `https://<host>/api/oauth/meta/callback` exakt mit `ZENITCAST_PUBLIC_URL` übereinstimmt.

### Discovery-Session abgelaufen oder `403`/`404`

- Eine Discovery-Session ist **15 Minuten** gültig und an genau deine aktuelle Browser-Session gebunden. Wurde sie in einem anderen Tab/Browser geöffnet oder ist sie abgelaufen, klicke einfach erneut auf **„Mit Instagram / Meta verbinden (1-Klick)“**.

### `403` oder `404` auf `/api/media/public/{id}`

- **`403`:** Die 15-Minuten-TTL ist abgelaufen, der Query-Parameter `fmt` / `exp` / `sig` wurde verändert, oder der signierende Key ist nicht mehr im Keyring enthalten (inkl. altem Key bei Rotation).
- **`404`:** Das Medium ist noch nicht fertig (`status != "ready"`), wurde gelöscht, die Datei fehlt im Storage oder der MIME-Typ ist weder `image/*` noch `video/*`.

### Instagram-Veröffentlichungslimit

- Meta begrenzt API-Veröffentlichungen auf **maximal 50 Posts pro rollierenden 24 Stunden** je Instagram-Konto. Plane entsprechend weniger Beiträge pro Tag ein.
