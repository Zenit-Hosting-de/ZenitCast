# Schnellstart mit Docker Compose

In fünf Schritten zu einer laufenden ZenitCast-Instanz mit App, Worker, PostgreSQL und Redis auf einem Host.
Voraussetzung: Docker mit Compose v2.20 oder neuer. Für den Produktivbetrieb (Reverse Proxy, Backups, Kubernetes)
siehe [DEPLOYMENT.md](DEPLOYMENT.md).

![Übersicht](images/overview.png)

## 1. Repository holen

```sh
git clone https://github.com/Zenit-Hosting-de/ZenitCast.git
cd ZenitCast/deploy/compose
```

Hier liegen `compose.json` und die Vorlage `example.env`.

## 2. `.env` anlegen

```sh
cp example.env .env
sed -i.bak \
  -e "s|^ZENITCAST_ENCRYPTION_KEY=.*|ZENITCAST_ENCRYPTION_KEY=$(openssl rand -base64 32)|" \
  -e "s|^POSTGRES_PASSWORD=.*|POSTGRES_PASSWORD=$(openssl rand -hex 24)|" \
  .env
rm .env.bak
grep -E '^(ZENITCAST_ENCRYPTION_KEY|POSTGRES_PASSWORD)=.' .env
```

Das trägt einen zufälligen Schlüssel als `ZENITCAST_ENCRYPTION_KEY` und ein zufälliges `POSTGRES_PASSWORD` in `.env`
ein; `grep` muss beide Zeilen mit Wert zeigen. Das Passwort besteht nur aus Hex-Zeichen, weil es unverändert in der
Datenbank-Adresse landet: Zeichen wie `/ + = @ : ? #` (etwa aus `openssl rand -base64`) verhindern den Start. Setzt
du ein eigenes Passwort, nimm nur Buchstaben und Ziffern oder kodier Sonderzeichen in `ZENITCAST_DATABASE_URL` mit
Prozent-Kodierung (`@` → `%40`, `/` → `%2F`). Das Passwort gilt nur beim ersten Start der Datenbank; ändern
lässt es sich danach nur in PostgreSQL selbst.

Ohne Schlüssel startet Compose nicht (`set ZENITCAST_ENCRYPTION_KEY`). Bewahr den Schlüssel gut auf: Ohne ihn lassen
sich gespeicherte Zugangsdaten nicht mehr entschlüsseln. Läuft ZenitCast nicht unter `http://localhost:8080`, setz
außerdem `ZENITCAST_PUBLIC_URL` (wird für OAuth-Callbacks und Links gebraucht). `ZENITCAST_VERSION` nennt die
Version des Images; erhöhe sie für ein Update bewusst (siehe unten).

### Image-Version wählen

`ZENITCAST_VERSION=v0.1.0` zeigt auf ein Release. Solange es noch keins gibt, nimm ein Image, das GitHub
automatisch baut: Nach jedem Commit mit grüner Pipeline legt sie es in der GitHub Container Registry ab.

| Version in `.env` | Inhalt |
|---|---|
| `ZENITCAST_VERSION=edge` | neuester Stand von `main` |
| `ZENITCAST_VERSION=develop` | neuester Stand von `develop` (Entwicklung, kann instabil sein) |
| `ZENITCAST_VERSION=sha-1234567` | genau ein Commit, ändert sich nie |

Image und Chart sind öffentlich, eine Anmeldung bei ghcr.io ist nicht nötig.

Kubernetes und Helm: siehe [Kubernetes in einem Schritt](#kubernetes-in-einem-schritt).

## 3. Starten

```sh
docker compose -f compose.json --profile deps up -d
docker compose -f compose.json ps
```

Das Profil `deps` startet PostgreSQL und Redis mit. Hast du beides schon, lass `--profile deps` weg und trag
`ZENITCAST_DATABASE_URL` und `ZENITCAST_REDIS_URL` in `.env` ein.

## 4. Ersten Admin anlegen

Ohne Benutzer ist die Instanz im Setup-Modus. Hast du `ZENITCAST_SETUP_KEY` nicht gesetzt, hat die App einen
einmaligen Setup-Schlüssel erzeugt und **einmal** ins Log geschrieben:

```sh
docker compose -f compose.json logs app | grep -i "setup key"
```

Öffne <http://localhost:8080/setup>, gib den Schlüssel ein und leg das Admin-Konto an. Danach ist der Schlüssel
wertlos.

## 5. LLM-CLI und Plattform verbinden

1. **LLM → Adapter:** eine CLI (z. B. Claude Code) installieren und anmelden. Das Image enthält keine CLI; sie wird
   direkt beim Anbieter geladen und landet auf dem Worker-Volume.
2. **Konten:** einen Discord-Webhook oder ein Mastodon-/Bluesky-Konto verbinden.
3. **Quellen** (RSS/Atom) anlegen oder unter **Ideen** eine eigene Idee erfassen. Die Entwürfe landen in der
   **Freigabe**; erst nach deiner Freigabe werden sie unter **Termine** eingeplant und veröffentlicht.

| Freigabe mit Zeichenzähler und Varianten | LLM-Adapter |
|---|---|
| ![Freigabe](images/review.png) | ![LLM](images/llm.png) |

## Prüfen und aktualisieren

```sh
curl -fsS http://localhost:8080/readyz          # {"status":"ok",...}
docker compose -f compose.json logs -f app worker
docker compose -f compose.json pull && docker compose -f compose.json --profile deps up -d
```

Mit `edge` oder einem Branch-Tag holt `pull` jeweils den neuesten gebauten Stand. Mach vor jedem Update ein Backup:
Ein Zurück auf eine ältere Version geht nur über das Backup.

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
3. Mit Ingress: **Domain** und **TLS**, also einen cert-manager-Issuer aus dem Cluster, ein vorhandenes TLS-Secret
   oder kein TLS (nur http).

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

Ohne Rückfragen, etwa in einer Pipeline, gibst du alles als Option mit und hängst `--yes` an:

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

Nach jeder Installation prüft das Skript mit `helm test`, ob die App bereit ist und Datenbank und Valkey erreicht.
Schlägt das fehl, zeigt es die Befehle für die Logs und endet mit einem Fehler. Mit `--skip-test` lässt du die
Prüfung weg.

### Aktualisieren

Starte das Skript einfach noch einmal (mit `curl … | bash` oder aus dem Checkout). Es erkennt die bestehende
Installation, deine Einstellungen bleiben erhalten und die Zugriffsfragen entfallen. Den Zugriff änderst du mit
`--reconfigure` oder direkt mit Optionen wie `--domain` oder `--service-type`. Gibst du beim Update nur `--domain`
an, übernimmt das Skript das TLS des bestehenden Ingress, also `http://` für einen Ingress ohne TLS. Mach vor dem
Update ein Backup der Datenbank, siehe [DEPLOYMENT.md](DEPLOYMENT.md#helm).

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

Ausführlich: [USER_GUIDE.md](USER_GUIDE.md) (Bedienung), [DEPLOYMENT.md](DEPLOYMENT.md) (Betrieb).
