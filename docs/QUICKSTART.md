# Schnellstart

Von null zu einer laufenden ZenitCast-Instanz und deinem ersten veröffentlichten Post. Für den Produktivbetrieb
(Reverse Proxy, Backups, Schlüsselwechsel) siehe [DEPLOYMENT.md](DEPLOYMENT.md).

![Übersicht](images/overview.png)

## Wähle deinen Weg

1. **[Ein Host mit Docker Compose](#ein-host-mit-docker-compose):** ein Server oder eine VM mit Docker. Ein Befehl
   richtet alles ein.
2. **[Kubernetes in einem Schritt](#kubernetes-in-einem-schritt):** ein bestehender Cluster, du hast `kubectl` und
   `helm` (ab 3.14).

Danach geht es für beide Wege gleich weiter: [Erster Post (Discord, ca. 5 Minuten)](#erster-post-discord-ca-5-minuten).

> **Vor dem ersten Release:** Noch gibt es keinen Release-Tag `v*`. Bis dahin nimmt `setup.sh` das Image `edge` (der
> neueste Stand von `main`) und sagt dir das, und `install.sh` nimmt den neuesten Vorab-Stand des Charts (wie
> `--devel`). Willst du einen festen Stand, gib einen `sha-…`-Tag an (siehe unten).

## Ein Host mit Docker Compose

Du brauchst Docker mit Compose v2.20 oder neuer, `curl` und `openssl`.

### 1. Installieren

```sh
mkdir zenitcast && cd zenitcast && curl -fsSL https://raw.githubusercontent.com/Zenit-Hosting-de/ZenitCast/main/deploy/compose/setup.sh | bash -s -- --dir .
```

Das Skript (`setup.sh`) fragt nach einer Domain, dem Port und ob du eigene PostgreSQL- und Redis-Server nutzt; Enter
übernimmt den Vorschlag in `[Klammern]`. Dann:

- lädt es `compose.json`, `example.env` und `Caddyfile` in das Verzeichnis,
- legt es `.env` an (nur Dateirechte für dich) und erzeugt darin den Verschlüsselungsschlüssel, das
  PostgreSQL-Passwort und den Setup-Key,
- trägt es das neueste Release als `ZENITCAST_VERSION` ein (ohne Release `edge`),
- startet es App, Worker, PostgreSQL und Redis und wartet, bis die App bereit ist,
- zeigt es die Adresse von `/setup` und den **Setup-Key**.

Ohne Rückfragen geht es mit `--yes`, alle Optionen zeigt `--help`. Eine bestimmte Version wählst du mit
`--version`, z. B. `--version v1.2.3`, `--version edge` (neuester Stand von `main`) oder `--version sha-1234567`
(genau ein Commit, ändert sich nie). Image und Chart sind öffentlich, eine Anmeldung bei ghcr.io ist nicht nötig.

**Sichere `.env` sofort** an einem Ort außerhalb des Servers: Ohne den Schlüssel darin lassen sich gespeicherte
Zugangsdaten nicht mehr entschlüsseln.

Alle weiteren Befehle laufen in diesem Verzeichnis. `.env` nennt `compose.json` und die Profile, deshalb reichen
kurze Befehle:

```sh
docker compose ps
docker compose logs app            # mit -f: laufend mitlesen
docker compose up -d               # nach Änderungen an .env
```

Das Skript selbst bleibt nicht im Verzeichnis liegen. Für weitere Aufrufe nimmst du denselben `curl`-Befehl mit
anderen Optionen; aus einem Verzeichnis mit `compose.json` heraus arbeitet es dort:

```sh
SETUP=https://raw.githubusercontent.com/Zenit-Hosting-de/ZenitCast/main/deploy/compose/setup.sh
curl -fsSL $SETUP | bash -s -- --status       # Container und /readyz
```

**Alternative mit Checkout:** `git clone https://github.com/Zenit-Hosting-de/ZenitCast.git`, dann
`cd ZenitCast/deploy/compose` und `./setup.sh`. Das Skript nutzt dann die Dateien des Checkouts und lädt nichts;
statt `curl -fsSL $SETUP | bash -s --` schreibst du dort `./setup.sh`.
Ganz von Hand geht es so:

```sh
cp example.env .env && chmod 600 .env
sed -i.bak \
  -e "s|^ZENITCAST_ENCRYPTION_KEY=.*|ZENITCAST_ENCRYPTION_KEY=$(openssl rand -base64 32)|" \
  -e "s|^POSTGRES_PASSWORD=.*|POSTGRES_PASSWORD=$(openssl rand -hex 24)|" \
  -e "s|^ZENITCAST_SETUP_KEY=.*|ZENITCAST_SETUP_KEY=$(openssl rand -hex 24)|" \
  .env && rm .env.bak
docker compose up -d
```

Das Passwort besteht nur aus Hex-Zeichen, weil es unverändert in der Datenbank-Adresse landet. Es gilt nur beim ersten
Start der Datenbank; ändern lässt es sich danach nur in PostgreSQL selbst.

### 2. Erreichbar machen

Ohne Domain lauscht die Weboberfläche nur auf diesem Host: `http://127.0.0.1:8080` (`ZENITCAST_HTTP_BIND=127.0.0.1`
in `.env`). Von deinem Rechner aus kommst du per SSH-Tunnel hin: `ssh -L 8080:127.0.0.1:8080 dein-server`, dann
<http://localhost:8080>.

Mit einer **Domain** bekommst du HTTPS über den mitgelieferten Caddy-Proxy (Profil `proxy`, Zertifikat von Let's
Encrypt). Der DNS-Eintrag muss auf den Server zeigen und die Ports 80 und 443 müssen offen sein:

```sh
curl -fsSL $SETUP | bash -s -- --domain cast.example.org
```

Beim ersten Aufruf geht das auch gleich mit: `… | bash -s -- --dir . --domain cast.example.org`.

Das setzt in `.env` `ZENITCAST_DOMAIN`, `ZENITCAST_PUBLIC_URL=https://cast.example.org`,
`ZENITCAST_TRUSTED_PROXIES` (das Compose-Netz `ZENITCAST_SUBNET`) und hängt `proxy` an `COMPOSE_PROFILES` an. Hast du
schon einen eigenen Reverse Proxy, lass Caddy weg und folge [DEPLOYMENT.md](DEPLOYMENT.md#docker-compose).

### 3. Ersten Admin anlegen

Öffne `/setup` unter der Adresse aus Schritt 2, gib den Setup-Key ein und leg das Admin-Konto an. Danach ist der Key
wertlos. Der Key steht in der Ausgabe von `setup.sh` und in `.env`:

```sh
grep ZENITCAST_SETUP_KEY .env
```

Nur wenn `ZENITCAST_SETUP_KEY` leer ist (etwa bei einer alten `.env`), hat die App selbst einen Key erzeugt und ihn
**einmal** ins Log geschrieben:

```sh
docker compose logs app | grep -i "setup key"
```

Die Zeile sieht etwa so aus, der Key steht in `setupKey`:

```json
{"time":"2026-12-09T10:00:00Z","level":"WARN","msg":"setup required: no ZENITCAST_SETUP_KEY configured, generated a one-time setup key. Open /setup and enter it. This key is logged only once.","setupKey":"<Key>"}
```

Weiter geht es mit dem [ersten Post](#erster-post-discord-ca-5-minuten).

### Backup und Update

Mach vor jedem Update ein Backup. Ein Zurück auf eine ältere Version geht nur über das Backup.

```sh
docker compose exec -T postgres sh -c 'pg_dump -U "$POSTGRES_USER" -d "$POSTGRES_DB" -Fc' > zenitcast-$(date +%F).dump
```

Oder `curl -fsSL $SETUP | bash -s -- --backup`: Es legt den Dump und eine Kopie von `.env` unter `backups/` ab (beide nur für dich
lesbar). Bewahr `.env` immer zusammen mit dem Dump auf, denn der Dump ist ohne den Schlüssel darin nur zum Teil
brauchbar.

Zurückspielen (die App steht dabei):

```sh
docker compose stop app
docker compose exec -T postgres sh -c 'pg_restore -U "$POSTGRES_USER" -d "$POSTGRES_DB" --clean --if-exists' < zenitcast-2026-12-09.dump
docker compose start app
```

**Update:** Starte `setup.sh` noch einmal (`curl -fsSL $SETUP | bash`). Es macht
zuerst ein Backup (schlägt es fehl, bricht es ab), behält alle Schlüssel in `.env`, stellt `ZENITCAST_VERSION` auf das
neueste Release (nie auf eine ältere Version) und startet neu. Von Hand: `ZENITCAST_VERSION` in `.env` ändern, dann
`docker compose pull && docker compose up -d`. Mit `edge` oder einem Branch-Tag holt `pull` jeweils den neuesten
gebauten Stand.

**Hinweis für bestehende Installationen:** Der Port der Weboberfläche ist jetzt nur noch auf `127.0.0.1`
veröffentlicht. Hast du ihn bisher direkt von außen erreicht, setz `ZENITCAST_HTTP_BIND=0.0.0.0` in `.env` (dann
ohne HTTPS) oder nutz `--domain`.

## Kubernetes in einem Schritt

Statt Compose geht es auch mit einem Befehl in einen Kubernetes-Cluster. Du brauchst `kubectl` mit Zugriff auf den
Cluster und `helm` (ab 3.14). Ein Checkout ist nicht nötig:

```sh
curl -fsSL https://raw.githubusercontent.com/Zenit-Hosting-de/ZenitCast/main/deploy/install.sh | bash
```

Das Skript fragt nacheinander:

1. **Namespace** (Standard `zenitcast`, mit Pod Security Standard `restricted`).
2. **Zugriff:** eine Ingress-Klasse aus deinem Cluster, NodePort, LoadBalancer oder keiner (nur
   `kubectl port-forward`).
3. Mit Ingress: **Domain** und **TLS**, also einen cert-manager-Issuer aus dem Cluster, ein vorhandenes TLS-Secret,
   TLS vor dem Cluster (etwa an einem Load Balancer) oder kein TLS (nur http). Issuer, die nicht bereit sind, stehen
   mit „(not ready)“ in der Liste.

Enter übernimmt den Vorschlag in `[Klammern]`. Danach zeigt das Skript eine Zusammenfassung und denselben Aufruf
ohne Rückfragen, den du später wiederverwenden kannst. Nach deinem `Y` installiert es das Chart mit einer kleinen
PostgreSQL und Valkey (Redis-kompatibel) und erzeugt alle Schlüssel. Am Ende zeigt es die Adresse, den Setup-Key und
den Backup-Befehl.

Willst du das Skript vorher lesen, lad es herunter, lies es und start es dann:

```sh
curl -fsSLO https://raw.githubusercontent.com/Zenit-Hosting-de/ZenitCast/main/deploy/install.sh
less install.sh
bash install.sh
```

Ohne Rückfragen, etwa in einer Pipeline, gibst du alles als Option mit und hängst `--yes` an. Bei einer neuen
Installation mit `--domain` musst du dann das TLS wählen: `--cert-manager-issuer NAME`, `--tls-secret NAME`,
`--tls-upstream` (TLS endet vor dem Cluster, die Adresse bleibt `https://`) oder `--no-tls`. Nur wenn genau ein
ClusterIssuer bereit ist, nimmt das Skript diesen und nennt ihn in der Zusammenfassung.

```sh
curl -fsSL https://raw.githubusercontent.com/Zenit-Hosting-de/ZenitCast/main/deploy/install.sh | \
  bash -s -- --domain cast.example.org --ingress-class nginx --cert-manager-issuer letsencrypt --yes
bash install.sh --service-type NodePort --node-port 30080 --yes    # ohne Ingress, http://<Knoten-IP>:30080
bash install.sh --help                                             # alle Optionen
```

Das Skript nimmt das neueste Release des Charts von ghcr.io. Solange es noch keins gibt, nimmt es den neuesten
Vorab-Stand von `main` (`--devel`). Mit `--version` wählst du eine bestimmte Version.

Es geht auch direkt mit Helm, dann setzt du die Werte selbst (siehe
[Chart-README](../deploy/helm/zenitcast/README.md#access)):

```sh
helm install zenitcast oci://ghcr.io/zenit-hosting-de/charts/zenitcast --devel -n zenitcast --create-namespace \
  --set ingress.enabled=true --set ingress.host=cast.example.org --set ingress.tls.clusterIssuer=letsencrypt
```

Der Setup-Key gilt nur, bis das erste Admin-Konto angelegt ist. Sichere das Secret gleich nach der Installation
außerhalb des Clusters (der Befehl steht in der Ausgabe): Ohne den Verschlüsselungsschlüssel darin lassen sich
gespeicherte Zugangsdaten nicht mehr entschlüsseln. Die mitgelieferte Datenbank ist für kleine Installationen
gedacht; für verwaltete PostgreSQL (`--external-db`) und Backups siehe [DEPLOYMENT.md](DEPLOYMENT.md#helm).

Die öffentliche URL (für Links, OAuth-Callbacks und Login-Cookies) passt das Skript an den Zugriff an: Mit Ingress
ist es `https://<Domain>` (ohne TLS `http://<Domain>`), ohne Zugriff von außen der Standard des Charts. Bei NodePort
und LoadBalancer kennt es die Adresse erst nach der Installation. Dann fragt es `Set public URL to http://…? [Y/n]`
und trägt sie mit einem zweiten `helm upgrade` ein; mit `--yes` macht es das ohne Frage. Willst du eine eigene
Adresse, etwa einen DNS-Namen für den Knoten, gib sie mit `--public-url` an.

Mit cert-manager wartet das Skript nach der Installation bis zu 180 Sekunden auf das Zertifikat
(`ZENITCAST_INSTALL_CERT_WAIT`). Kommt es nicht, warnt es nur und zeigt die Befehle zur Ursachensuche (meist fehlt
der DNS-Eintrag).

Nach jeder Installation prüft das Skript mit `helm test`, ob die App bereit ist und Datenbank und Valkey erreicht.
Schlägt das fehl, zeigt es die Befehle für die Logs und endet mit einem Fehler. Mit `--skip-test` lässt du die
Prüfung weg. Scheitert schon die Installation, zeigt das Skript die Pods, die nicht bereit sind, die letzten
Warnungen und eine Liste typischer Ursachen mit Lösung (Volume ohne StorageClass, Image nicht ladbar, App startet
nicht).

Am Ende stehen die Adresse, der Setup-Key (oder „Setup already done“, wenn es schon ein Admin-Konto gibt), die
Redirect-URLs für LinkedIn, X, Reddit und Meta und der Befehl, mit dem du das Secret sicherst. Den Setup-Key holst
du später so:

```sh
kubectl -n zenitcast get secret zenitcast -o jsonpath='{.data.setup-key}' | base64 -d; echo
```

Weiter geht es mit dem [ersten Post](#erster-post-discord-ca-5-minuten).

### Aktualisieren

Starte das Skript einfach noch einmal (mit `curl … | bash` oder aus dem Checkout). Es erkennt die bestehende
Installation, deine Einstellungen bleiben erhalten und die Zugriffsfragen entfallen. Den Zugriff änderst du mit
`--reconfigure` oder direkt mit Optionen wie `--domain` oder `--service-type`. Gibst du beim Update nur `--domain`
an, übernimmt das Skript das TLS des bestehenden Ingress, also `http://` für einen Ingress ohne TLS. Die
Zusammenfassung zeigt die alte und die neue Chart- und App-Version und warnt vor einem Downgrade.

Vor dem Update sichert das Skript die mitgelieferte PostgreSQL automatisch in
`./zenitcast-<Namespace>-<Datum-Uhrzeit>.dump` (mit Terminal fragt es vorher, `--yes` sichert immer). Mit
`--backup DATEI` wählst du den Dateinamen, mit `--no-backup` lässt du das Backup weg. Schlägt der Dump fehl, bricht
das Update ab. Mit einer externen Datenbank (`--external-db`) erinnert es dich nur daran, selbst ein Backup zu machen.
Zurückspielen: [DEPLOYMENT.md](DEPLOYMENT.md#backup-and-restore).

### Umsteigen von einer älteren Installation

Hast du ZenitCast früher mit einem einfachen `helm install` eingerichtet (zum Beispiel Chart 0.2.x), nimm für den
Umstieg `migrate.sh`. Es sichert vorher alles in einen Ordner (Rechte 0700) und prüft das Backup:

- das Secret mit dem Verschlüsselungsschlüssel (`secret.yaml`, `secret.env`),
- die Helm-Werte (`values.yaml`, `values-all.yaml`),
- die mitgelieferte PostgreSQL (`postgresql.dump`, wird mit `pg_restore --list` zurückgelesen),
- eine Anleitung zum Zurückspielen (`RESTORE.txt`).

Danach startet es den aktuellen Installer (Einstellungen bleiben erhalten) und prüft am Ende, ob der Schlüssel zu den
gespeicherten Daten passt (`zenitcast admin check-key`).

```sh
curl -fsSL https://raw.githubusercontent.com/Zenit-Hosting-de/ZenitCast/main/deploy/migrate.sh | bash
```

Mit `| bash -s -- --reconfigure` wählst du dabei Ingress, Domain und TLS neu, mit `--dry-run` machst du nur das Backup.
Andere Namespaces: `-n NAME`. Der Backup-Ordner enthält Geheimnisse: bewahr ihn sicher auf und lösch ihn, wenn du ihn
nicht mehr brauchst.

Steht ein Release nach einem Abbruch noch auf `pending-install`, `pending-upgrade` oder `pending-rollback`, startet
das Skript nicht und zeigt den passenden Befehl (`helm uninstall` bzw. `helm rollback`).

### Status

```sh
bash install.sh --status                  # oder: curl … | bash -s -- --status
```

Zeigt Release, Chart- und App-Version, die Pods und die Adresse der Weboberfläche. Für einen anderen Namespace
hängst du `--namespace NAME` an.

### Deinstallieren

```sh
bash install.sh --uninstall               # fragt nach; --yes ohne Rückfrage
```

Das entfernt App, Worker, PostgreSQL und Valkey. Absichtlich bleiben stehen: das Secret mit dem
Verschlüsselungsschlüssel und die Volumes von PostgreSQL und Valkey. So findet eine neue Installation im selben
Namespace ihre Daten wieder. Das Skript zeigt dir die genauen `kubectl`-Befehle, falls du auch diese Reste löschen
willst. Lösch Secret und Volumes immer zusammen: Eine alte Datenbank lässt sich mit einem neuen Schlüssel nicht lesen.

Alles auf einmal löschen, also auch Secret, Volumes und den Namespace, geht mit `--purge`:

```sh
bash install.sh --uninstall --purge
```

Dabei sind **alle Daten weg**. Zur Bestätigung tippst du den Namen des Namespace ein. In Skripten ohne Terminal
brauchst du `--uninstall --purge --yes`; `--yes` allein löscht nie Daten. Liegt im Namespace noch etwas anderes
(ein anderes Helm-Release, fremde Pods oder Volumes, dein `--external-db`-Secret), bleibt der Namespace stehen.

## Erster Post (Discord, ca. 5 Minuten)

Gilt für beide Wege. Discord braucht nur einen Webhook, keine eigene App und keine öffentliche Adresse. Du bist als
Admin angemeldet; die Übersicht zeigt dir unter **Erste Schritte**, was noch offen ist.

1. **LLM-CLI installieren und anmelden:** Unter **LLM** beim Adapter (z. B. Claude Code) auf **Installieren** klicken,
   die Bedingungen des Anbieters bestätigen und warten, bis die Installation durch ist. Dann **Anmelden** und den
   Anweisungen im Terminal folgen; bei Claude Code den ausgegebenen Token über **Token hinterlegen** eintragen.
   Warte, bis der Adapter **Bereit** zeigt. Steht er auf **Nicht angemeldet** oder **Nicht erreichbar**, nennt die Zeile **Letzte
   Prüfung** den Grund (Details: [USER_GUIDE.md, 3.2](USER_GUIDE.md#32-anmelden)).
2. **Discord verbinden:** In Discord unter Servereinstellungen → Integrationen → Webhooks einen Webhook anlegen und
   die URL kopieren. In ZenitCast unter **Konten** → **Konto verbinden** die Plattform Discord wählen, einen
   Anzeigenamen (z. B. den Kanal) und die URL eintragen und auf **Konto verbinden** klicken. Mit **Testen** in der
   Kontenliste prüfst du die Verbindung.
3. **Idee anlegen:** Unter **Ideen** → **Idee anlegen** einen Titel, einen Blickwinkel und ein paar Notizen
   eintragen und Discord als Plattform wählen. Eine selbst angelegte Idee gilt als angenommen, der Entwurf entsteht sofort. Den Fortschritt
   siehst du unter **LLM** bei den Jobs.
4. **Freigeben:** Unter **Freigabe** den neuen Entwurf öffnen, den Text bei Bedarf anpassen und speichern, dann auf
   **Freigeben** klicken.
5. **Planen:** Im selben Entwurf **Einplanen** → **Fester Zeitpunkt**, eine Uhrzeit in zwei Minuten wählen und
   **Einplanen** klicken.
6. **Prüfen:** Unter **Termine** steht der Post nach der Veröffentlichung mit dem Link zur Nachricht. Schlägt sie
   fehl, steht dort die Fehlermeldung.

**OAuth-Plattformen** (LinkedIn, X, Reddit, Meta, Mastodon) brauchen eine von außen per HTTPS erreichbare
`ZENITCAST_PUBLIC_URL`, denn der Anbieter leitet nach der Anmeldung dorthin zurück. Mit Compose bekommst du sie über
`--domain`, mit Kubernetes über ein Ingress mit TLS. Wie du die eigene App beim Anbieter anlegst und welche
Redirect-URL du einträgst: [USER_GUIDE.md, Abschnitt 10](USER_GUIDE.md#10-plattformen-verbinden).

| Freigabe mit Zeichenzähler und Varianten | LLM-Adapter |
|---|---|
| ![Freigabe](images/review.png) | ![LLM](images/llm.png) |

Ausführlich: [USER_GUIDE.md](USER_GUIDE.md) (Bedienung), [DEPLOYMENT.md](DEPLOYMENT.md) (Betrieb).
