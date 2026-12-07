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
automatisch baut: Nach jedem Commit mit grüner CI legt der Workflow „Image“ es in der GitHub Container Registry ab.

| Version in `.env` | Inhalt |
|---|---|
| `ZENITCAST_VERSION=edge` | neuester Stand von `main` |
| `ZENITCAST_VERSION=claude-friendly-edison-ot8uu8` | neuester Stand des Arbeits-Branches (`/` wird zu `-`) |
| `ZENITCAST_VERSION=sha-1234567` | genau ein Commit, ändert sich nie |

Ist das Paket auf ghcr.io noch privat, meld dich vorher an. Dazu brauchst du ein GitHub-Token mit `read:packages`:

```sh
echo "$GHCR_TOKEN" | docker login ghcr.io -u <dein-github-name> --password-stdin
```

Kubernetes und Helm: siehe [DEPLOYMENT.md, „Images built by GitHub“](DEPLOYMENT.md#images-built-by-github).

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
Cluster und `helm` (ab 3.14). Das Skript legt den Namespace `zenitcast` an (Pod Security Standard `restricted`),
installiert das Chart mit einer kleinen PostgreSQL und Valkey (Redis-kompatibel), erzeugt alle Schlüssel und zeigt
am Ende die Adresse, den Setup-Key und den Backup-Befehl:

```sh
./deploy/install.sh                                         # Zugriff per kubectl port-forward
./deploy/install.sh --domain cast.example.org --ingress-class nginx --cert-manager-issuer letsencrypt
./deploy/install.sh --help                                  # alle Optionen
```

Ohne Checkout: Skript eines Releases herunterladen, lesen, dann ausführen (nicht direkt per `curl | bash`):

```sh
curl -fsSLO https://raw.githubusercontent.com/Zenit-Hosting-de/ZenitCast/vX.Y.Z/deploy/install.sh
less install.sh
bash install.sh --version X.Y.Z
```

Der Setup-Key gilt nur, bis das erste Admin-Konto angelegt ist. Sichere das Secret gleich nach der Installation
außerhalb des Clusters (der Befehl steht in der Ausgabe): Ohne den Verschlüsselungsschlüssel darin lassen sich
gespeicherte Zugangsdaten nicht mehr entschlüsseln. Zum Aktualisieren startest du das Skript einfach noch einmal;
deine Einstellungen bleiben erhalten. `helm uninstall` lässt Secret und Datenbank-Volumes absichtlich stehen. Die
mitgelieferte Datenbank ist für kleine Installationen gedacht; für verwaltete PostgreSQL (`--external-db`), Backups
und Updates siehe [DEPLOYMENT.md](DEPLOYMENT.md#helm) und die [Chart-README](../deploy/helm/zenitcast/README.md).

Ausführlich: [USER_GUIDE.md](USER_GUIDE.md) (Bedienung), [DEPLOYMENT.md](DEPLOYMENT.md) (Betrieb).
