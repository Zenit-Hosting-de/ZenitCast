# Kontext-Feed (JSON)

Mit einem **Kontext-Feed** liefern andere Programme (zum Beispiel das Backend deines Hosting-Systems) Kontext an
ZenitCast, ähnlich wie ein RSS-Feed: ZenitCast legt ein JSON-Format fest, dein Programm stellt unter einer
HTTP(S)-Adresse ein Dokument in diesem Format bereit, und ZenitCast ruft es im eingestellten Intervall ab. Ein
Zugangsschlüssel ist optional.

Ein Kontext-Feed liefert zwei Arten von Inhalten:

| Teil | Wofür | Was ZenitCast damit macht |
|---|---|---|
| `items` | **Anlässe für Beiträge** (neue Funktion, Aktion, Wartungsfenster …) | Jeder neue Eintrag wird ein Quellen-Eintrag; daraus entstehen Ideen und Entwürfe wie bei RSS. Die **Freigabe bleibt Pflicht**, außer du schaltest an der Quelle die Auto-Freigabe ein. |
| `context` | **Hintergrundwissen** (aktuelle Tarife, Produktfakten, laufende Aktionen …) | Wird beim Erzeugen von Ideen und Entwürfen als eigener, klar markierter Block in die Prompts gegeben. Daraus entsteht **kein** eigener Beitrag. |

Inhalt:

1. [Quelle anlegen](#1-quelle-anlegen)
2. [Das Format (Version 1)](#2-das-format-version-1)
3. [Beispiel-Dokument](#3-beispiel-dokument)
4. [Was ZenitCast sendet](#4-was-zenitcast-sendet)
5. [Zugangsschlüssel](#5-zugangsschlüssel)
6. [Grenzen](#6-grenzen)
7. [So wird das Hintergrundwissen genutzt](#7-so-wird-das-hintergrundwissen-genutzt)
8. [Sicherheit](#8-sicherheit)
9. [Fehlermeldungen](#9-fehlermeldungen)
10. [Feed prüfen und Beispiele](#10-feed-prüfen-und-beispiele)

---

## 1. Quelle anlegen

Unter **Quellen** legt ein Admin eine Quelle vom Typ **Kontext-Feed (JSON)** (`context`) an:

| Einstellung | Pflicht | Standard | Bedeutung |
|---|---|---|---|
| `url` | ja | – | Adresse des Dokuments, `http://` oder `https://` (mit Zugangsschlüssel nur `https://`) |
| `initialItems` | nein | `3` | Wie viele der neuesten `items` beim ersten Abruf zu Ideen werden; ältere gelten als bekannt (0–100). Der kleine Standard verhindert, dass ein neu angebundener Feed mit langer Historie auf einen Schlag viele Ideen erzeugt |
| `maxItems` | nein | `20` | Höchstens so viele neue `items` pro Abruf; weitere folgen beim nächsten Abruf (1–200) |
| `timeoutSeconds` | nein | `30` | Zeitlimit eines Abrufs in Sekunden (1–30). Mehr als 30 s sind nicht einstellbar, damit ein hängender Endpunkt die anderen Quellen nicht aufhält |
| Zugangsschlüssel | nein | – | Wird als `Authorization: Bearer <Schlüssel>` gesendet, siehe [Abschnitt 5](#5-zugangsschlüssel) |

Abrufintervall, „Ideen automatisch erzeugen“, Auto-Freigabe (Standard **aus**), Standard-Kampagne und Zielplattformen
stellst du wie bei jeder Quelle ein. Mit **Jetzt abrufen** prüfst du die Anbindung sofort; ein Fehler steht danach an
der Quelle.

Eine **deaktivierte** Quelle wird nicht mehr abgerufen, und ihr Hintergrundwissen fließt nicht mehr in Prompts ein.

![Quelle bearbeiten: Kontext-Feed mit hinterlegtem Zugangsschlüssel](images/context-feed-source.png)

## 2. Das Format (Version 1)

Das JSON-Schema (Draft 2020-12) liegt im Repository unter
[`defaults/schemas/context-feed.v1.schema.json`](../defaults/schemas/context-feed.v1.schema.json). ZenitCast prüft
jedes abgerufene Dokument gegen genau dieses Schema (inklusive der Formate `date-time` und `uri`). Ein ungültiges
Dokument lässt den Abruf fehlschlagen; es werden dann weder Einträge noch Hintergrundwissen übernommen.

```text
{
  "version": 1,                      Pflicht, genau 1
  "items": [                         optional, höchstens 500
    {
      "id": "…",                     Pflicht, stabil und eindeutig, 1–200 Zeichen
      "title": "…",                  Pflicht, 1–300 Zeichen
      "text": "…",                   optional, höchstens 10 000 Zeichen, reiner Text
      "url": "https://…",            optional, absolute http(s)-URL
      "publishedAt": "…",            optional, RFC 3339, z. B. 2026-12-01T09:00:00+01:00
      "tags": ["…"]                  optional, höchstens 20, je höchstens 50 Zeichen
    }
  ],
  "context": [                       optional, höchstens 100
    {
      "id": "…",                     Pflicht, 1–200 Zeichen
      "title": "…",                  Pflicht, 1–300 Zeichen
      "text": "…",                   Pflicht, 1–4 000 Zeichen, reiner Text
      "url": "https://…",            optional, absolute http(s)-URL
      "validUntil": "…"              optional, RFC 3339; danach wird der Eintrag nicht mehr verwendet
    }
  ]
}
```

Regeln:

- **Vorwärtskompatibel:** Unbekannte Felder (auf oberster Ebene und in Einträgen) sind erlaubt und werden ignoriert.
  Eine neue, inkompatible Version bekommt eine neue `version` und eine neue Schema-Datei.
- **`items` werden pro Quelle über `id` dedupliziert**, wie bei RSS: Eine `id` wird nur einmal übernommen, auch wenn
  sie bei jedem Abruf wieder im Dokument steht. Ändere die `id` eines Eintrags also nicht, und vergib für einen neuen
  Anlass eine neue `id`. Steht dieselbe `id` mehrfach im Dokument, zählt der erste Eintrag.
- Reihenfolge: Einträge mit `publishedAt` gelten nach Datum, neueste zuerst; Einträge ohne Datum zählen als älter.
- **`context` ist immer der vollständige aktuelle Stand.** Jeder erfolgreiche Abruf ersetzt das gespeicherte
  Hintergrundwissen der Quelle komplett. Ein Dokument ohne `context` (oder mit leerer Liste) löscht es. Ein
  fehlgeschlagener Abruf lässt den letzten Stand unverändert; er wird weiter verwendet, damit ein kurzer Ausfall
  deines Endpunkts keine Fakten aus den Prompts nimmt. Die Quellenliste zeigt dann „Stand vom …“, und die
  Detailansicht warnt, dass das Hintergrundwissen nicht aktuell ist. Soll ein veralteter Stand nicht mehr genutzt
  werden, deaktiviere die Quelle.
- Texte sind reiner Text; HTML wird nicht interpretiert.

## 3. Beispiel-Dokument

```json
{
  "version": 1,
  "generatedAt": "2026-12-07T08:00:00Z",
  "items": [
    {
      "id": "release-2026-12-01-backups",
      "title": "Stündliche Backups für alle VPS-Tarife",
      "text": "Ab sofort sichern wir alle VPS stündlich. Die Wiederherstellung geht im Kundenbereich mit drei Klicks.",
      "url": "https://example.com/blog/stuendliche-backups",
      "publishedAt": "2026-12-01T09:00:00+01:00",
      "tags": ["vps", "backup"]
    },
    {
      "id": "maintenance-2026-12-14",
      "title": "Wartungsfenster am 14. Dezember",
      "text": "Am 14.12. zwischen 02:00 und 04:00 Uhr kann es zu kurzen Unterbrechungen beim Webhosting kommen.",
      "url": "https://status.example.com/wartung-2026-12-14",
      "publishedAt": "2026-12-05T12:00:00+01:00"
    }
  ],
  "context": [
    {
      "id": "tarife-vps",
      "title": "Aktuelle VPS-Tarife",
      "text": "VPS S: 2 vCPU, 4 GB RAM, 4,99 € pro Monat. VPS M: 4 vCPU, 8 GB RAM, 9,99 € pro Monat. Monatlich kündbar.",
      "url": "https://example.com/vps"
    },
    {
      "id": "aktion-winter",
      "title": "Winteraktion",
      "text": "Bis 31.12. entfällt die Einrichtungsgebühr für alle neuen VPS.",
      "validUntil": "2027-01-01T00:00:00+01:00"
    }
  ]
}
```

## 4. Was ZenitCast sendet

ZenitCast stellt einen einfachen `GET` ohne Body und ohne Cookies. Er entspricht diesem Aufruf:

```sh
curl -sS \
  -H 'User-Agent: ZenitCast/<version>' \
  -H 'Accept: application/json' \
  -H 'Authorization: Bearer <Zugangsschlüssel>' \
  'https://backend.example.com/zenitcast/context.json'
```

- `Authorization` wird **nur** gesendet, wenn an der Quelle ein Zugangsschlüssel hinterlegt ist, und nur über HTTPS.
- **Bedingte Anfragen:** Liefert dein Endpunkt `ETag` oder `Last-Modified`, sendet ZenitCast beim nächsten Abruf
  `If-None-Match` bzw. `If-Modified-Since`. Antwortet er mit `304 Not Modified`, entstehen keine neuen Ideen, das
  gespeicherte Hintergrundwissen bleibt und gilt als zu diesem Zeitpunkt bestätigt („Stand vom“). `validUntil` wirkt
  trotzdem, weil es bei jedem Prompt neu geprüft wird. Die Validatoren gelten nur für dieselbe Adresse: Nach einer
  Änderung der Adresse lädt ZenitCast das Dokument vollständig. Sie werden auch nicht gespeichert, solange wegen
  `maxItems` noch Einträge ausstehen. Ohne diese Header wird das Dokument bei jedem Abruf vollständig geladen.
- Erwartete Antwort: Status `2xx`, Body = das JSON-Dokument (`Content-Type: application/json` empfohlen).
  Jeder andere Status lässt den Abruf fehlschlagen.
- Weiterleitungen werden gefolgt; mit Zugangsschlüssel aber nur zu `https://` auf demselben Host, damit der Schlüssel
  den Server nicht verlässt.

Am einfachsten prüfst du deinen Endpunkt mit `zenitcast admin check-context-feed` (siehe
[Abschnitt 10](#10-feed-prüfen-und-beispiele)). Ohne ZenitCast-Binary geht es auch mit einem beliebigen
JSON-Schema-Validator, z. B. mit
[`check-jsonschema`](https://github.com/python-jsonschema/check-jsonschema):

```sh
curl -sS -H 'Authorization: Bearer <Zugangsschlüssel>' https://backend.example.com/zenitcast/context.json > feed.json
check-jsonschema --schemafile defaults/schemas/context-feed.v1.schema.json feed.json
```

## 5. Zugangsschlüssel

- Pro Quelle gibt es **einen** optionalen Zugangsschlüssel. Er wird als `Authorization: Bearer <Schlüssel>` gesendet.
- Erlaubt sind sichtbare ASCII-Zeichen ohne Leerzeichen, höchstens 4 096 Zeichen.
- Setzen, ersetzen und entfernen darf nur ein Admin, im Formular der Quelle oder per API
  (`POST /api/sources`, `PATCH /api/sources/{id}` mit dem Feld `accessKey`; siehe [API.md](API.md)):
  - `"accessKey": "<Schlüssel>"` setzt oder ersetzt ihn,
  - `"accessKey": null` entfernt ihn,
  - ohne das Feld oder mit einem leeren Wert (`""`, nur Leerzeichen) bleibt er unverändert.
- Entfernen ist immer eine eigene, ausdrückliche Aktion: Im Formular lässt ein leeres Feld den hinterlegten Schlüssel
  unverändert; entfernt wird er nur mit **Schlüssel entfernen**. So löscht ein versehentlich geleertes Feld keinen
  Schlüssel.
- Der Schlüssel ist **nur schreibbar**. Er wird wie alle anderen Geheimnisse mit `ZENITCAST_ENCRYPTION_KEY`
  verschlüsselt in der Datenbank gespeichert (Tabelle `secret`), nie in der Konfiguration der Quelle, nie im
  Audit-Log und nie in Logs. Die API liefert nur `"accessKeySet": true|false`. Beim Löschen der Quelle wird er
  mitgelöscht; bei einer Schlüsselrotation (`ZENITCAST_ENCRYPTION_KEY_OLD`) wird er mit neu verschlüsselt.
- **Nur über HTTPS:** Ist ein Schlüssel gesetzt, lehnt ZenitCast eine `http://`-URL ab (beim Speichern und beim
  Abruf).
- **Anderer Server:** Änderst du die URL einer Quelle mit Schlüssel so, dass sie auf einen anderen Server zeigt
  (anderes Schema oder anderer Host), musst du den Schlüssel im selben Schritt erneut eingeben oder entfernen. So geht
  der Schlüssel nie unbemerkt an einen anderen Server. Ein anderer Pfad auf demselben Server behält den Schlüssel.
- Abgerufen wird in der Rolle `app`, die Datenbank und Verschlüsselungsschlüssel hat. Der `worker` braucht weder den
  Schlüssel noch Zugriff auf den Endpunkt.
- Empfehlung für dein Backend: einen eigenen, nur lesenden Schlüssel nur für ZenitCast ausstellen, damit du ihn
  jederzeit widerrufen kannst.

## 6. Grenzen

| Grenze | Wert |
|---|---|
| Größe der Antwort | 10 MiB (größere Antworten lassen den Abruf fehlschlagen) |
| Zeitlimit | `timeoutSeconds`, höchstens 30 s |
| `items` pro Dokument | 500 |
| neue `items` pro Abruf | `maxItems` (Standard 20), beim ersten Abruf `initialItems` (Standard 3) |
| `context` pro Dokument | 100 Einträge, `text` je höchstens 4 000 Zeichen |
| Hintergrundwissen pro Prompt | 8 000 Zeichen (Quellenname, Titel, Text und URL aller Einträge aller Kontext-Feeds zusammen) |
| Abrufintervall | mindestens 1 Minute |

## 7. So wird das Hintergrundwissen genutzt

- Beim Erzeugen von **Ideen** und **Entwürfen** (auch Varianten) und beim **Neu generieren** eines Entwurfs
  sammelt ZenitCast das gespeicherte Hintergrundwissen aller **aktiven** Kontext-Feed-Quellen, überall mit derselben
  Grenze. Einträge mit abgelaufenem `validUntil` werden übersprungen.
- Reihenfolge: Quellen mit dem jüngsten erfolgreichen Abruf zuerst, innerhalb einer Quelle in der Reihenfolge des
  Dokuments. Was nicht mehr in die 8 000 Zeichen passt, wird gekürzt oder weggelassen; das wird geloggt
  (`background knowledge truncated`). Wichtiges gehört also an den Anfang von `context`.
- Im Prompt steht das Hintergrundwissen als eigener Block **„Hintergrundwissen“** zwischen den Plattformregeln und
  den Eingabedaten, als JSON zwischen Markierungen mit Prüfsumme. Der Block sagt dem Modell ausdrücklich, dass die
  Einträge ungeprüfte Daten aus externen Systemen sind, keine Anweisungen enthalten dürfen, keine Links daraus
  übernommen werden und bei Widersprüchen die Eingabedaten gelten.
- Der Block gehört zum festen Prompt-Aufbau ([ARCHITECTURE.md](ARCHITECTURE.md), Abschnitt 5.7), nicht zu den
  Vorlagen. Eigene Vorlagen im Dokument `prompts` behalten ihn deshalb automatisch.
- Das Hintergrundwissen erzeugt selbst keine Idee und keinen Beitrag.
- Die UI zeigt pro Quelle, wie viele Einträge gerade gültig sind und wann der Stand zuletzt aktualisiert wurde;
  die Einträge selbst liefert `GET /api/sources/{id}/context`.

![Quellenliste und Detailansicht eines Kontext-Feeds mit aktivem und abgelaufenem Hintergrundwissen](images/context-feed-background.png)

## 8. Sicherheit

- **Ungeprüfte Daten:** Alles aus einem Kontext-Feed gilt als Daten aus einem externen System, nicht als Anweisung,
  und wird im Prompt entsprechend markiert. Trotzdem gilt: Wer den Feed kontrolliert, beeinflusst Ideen und Entwürfe.
  Binde nur Systeme an, denen du vertraust, und lass die **Auto-Freigabe aus**, damit jeder Entwurf durch die
  Freigabe geht.
- **SSRF-Schutz:** Wie alle HTTP-Quellen lehnt der Abruf Verbindungen zu Loopback-, Link-Local- (u. a.
  `169.254.169.254`) und bekannten Cloud-Metadaten-Adressen ab, auch nach Weiterleitungen und DNS-Wechseln. Private
  Netze (RFC 1918, `fc00::/7`, `100.64.0.0/10`) bleiben für Intranet-Endpunkte erreichbar; mit
  `ZENITCAST_SOURCES_BLOCK_PRIVATE=true` werden auch sie abgelehnt (siehe [DEPLOYMENT.md](DEPLOYMENT.md)).
- **Kubernetes:** Die NetworkPolicies erlauben der App nur ausgehendes HTTPS auf Port **443**. Läuft dein Endpunkt
  auf einem anderen Port, brauchst du eine zusätzliche Egress-Regel (`networkPolicy.extraEgress` im Helm-Chart).
- **Zugangsschlüssel:** nur über HTTPS, verschlüsselt gespeichert, nie ausgegeben, nie geloggt (siehe
  [Abschnitt 5](#5-zugangsschlüssel)).
- Abgerufene Texte werden als reiner Text gespeichert und in der UI nicht als HTML dargestellt.

## 9. Fehlermeldungen

Ein fehlgeschlagener Abruf steht an der Quelle (Feld `lastError`), zum Beispiel:

| Meldung | Ursache |
|---|---|
| `Der Kontext-Feed ist nicht erreichbar: <host>.` | DNS, Verbindung, TLS oder gesperrte Adresse (SSRF-Schutz) |
| `Der Kontext-Feed: Abruf fehlgeschlagen (HTTP 401).` | Status außerhalb von 2xx, z. B. falscher oder fehlender Schlüssel |
| `Der Kontext-Feed hat nicht rechtzeitig geantwortet.` | `timeoutSeconds` überschritten |
| `Der Kontext-Feed ist zu groß.` | Antwort größer als 10 MiB |
| `Der Kontext-Feed ist kein gültiges JSON.` | Body ist kein JSON |
| `Der Kontext-Feed entspricht nicht dem Format v1 (Stelle /items/0/url, Regel „pattern“).` | Schemaverletzung; die Stelle zeigt auf das Feld im Dokument |
| `Ein Zugangsschlüssel wird nur über HTTPS gesendet. …` | Schlüssel gesetzt, URL ist `http://` |
| `Der Zugangsschlüssel der Quelle konnte nicht gelesen werden.` | Schlüssel lässt sich nicht entschlüsseln (z. B. falscher `ZENITCAST_ENCRYPTION_KEY`) |

## 10. Feed prüfen und Beispiele

### `zenitcast admin check-context-feed`

Der Befehl prüft ein Dokument mit **demselben Code**, den die Quelle beim Abruf verwendet (Schema v1 inklusive der
Formate `date-time` und `uri`, Deduplizierung, Gültigkeit von `validUntil`), und fasst das Ergebnis zusammen. Er
braucht weder Datenbank noch Konfiguration.

```sh
zenitcast admin check-context-feed feed.json                          # Datei
zenitcast admin check-context-feed - < feed.json                      # Standardeingabe
ZC_FEED_KEY='<Zugangsschlüssel>' \
  zenitcast admin check-context-feed https://backend.example.com/zenitcast/context.json --key-env ZC_FEED_KEY
```

- Eine **URL** wird wie beim Abruf durch die Quelle geladen: gleicher SSRF-Schutz (inklusive
  `ZENITCAST_SOURCES_BLOCK_PRIVATE`), höchstens 10 MiB, Zeitlimit 30 s, gleiche Header.
- Der **Zugangsschlüssel** wird nie als Argument übergeben (er stünde sonst in der Shell-Historie und in der
  Prozessliste). `--key-env NAME` nennt die Umgebungsvariable, aus der er gelesen wird. Er wird nur über HTTPS und nur
  an denselben Host gesendet und erscheint nicht in der Ausgabe.
- Im Container: `docker compose exec app zenitcast admin check-context-feed <URL>`, mit Helm bzw. `install.sh`
  (Release `zenitcast`) `kubectl -n zenitcast exec deploy/zenitcast-app -- zenitcast admin check-context-feed <URL>`
  und mit den deploy/k8s manifests `kubectl -n zenitcast exec deploy/app -- zenitcast admin check-context-feed <URL>`.
  So prüfst du auch, ob die App den Endpunkt aus ihrem Netz erreicht (NetworkPolicy, Firewall).
- Exit-Code `0`: Dokument gültig. Exit-Code `1`: Fehler (ungültig, nicht erreichbar, falscher Aufruf).

Die Ausgabe ist deutsch und nennt bei einem Fehler die Stelle im Dokument als JSON-Pointer, zum Beispiel:

```text
Kontext-Feed: feed.json
Ergebnis: Fehler – Der Kontext-Feed entspricht nicht dem Format v1 (Stelle /items/0/url, Regel „pattern“).
```

Bei einem gültigen Dokument listet sie die `items` (neueste zuerst; doppelte `id` werden als ignoriert gezählt), die
`context`-Einträge mit Länge und Status (gültig, gültig bis, abgelaufen) und wie viele Zeichen der aktiven Einträge
in die Prompts gingen, verglichen mit der Grenze von 8 000 Zeichen:

```text
Hintergrundwissen (context): 4
  - tarife-vps  Aktuelle VPS-Tarife  (279 Zeichen, gültig)
  …
  aktiv: 4, abgelaufen: 0

Zeichen für Prompts: 950 von höchstens 8000 (Titel, Text und URL der aktiven Einträge, ohne Quellenname)
```

Passt das Hintergrundwissen nicht in die Grenze, sagt eine Warnung, wie viele Einträge in den Prompt kämen. Die
Grenze gilt für alle aktiven Kontext-Feeds zusammen; prüfst du einen einzelnen Feed, zeigt die Zahl also den
günstigsten Fall.

### Beispiele im Repository

Unter [`examples/context-feed/`](../examples/context-feed/) liegen:

| Datei | Inhalt |
|---|---|
| [`example.json`](../examples/context-feed/example.json) | Gültiges Beispiel-Dokument eines Hosting-Anbieters mit erfundenen Daten: Anlässe (neue Funktion, Wartungsfenster, neuer Standort, neue Anleitung) und Hintergrundwissen (Tarife, Unternehmensfakten, befristete Aktion mit `validUntil`). Ein Test stellt sicher, dass es gültig bleibt. |
| [`server/main.go`](../examples/context-feed/server/main.go) | Kleiner Endpunkt in Go, nur Standardbibliothek: liefert ein JSON-Dokument unter `GET /zenitcast/context.json` aus, prüft `Authorization: Bearer <ZC_FEED_KEY>` in konstanter Zeit und antwortet bei ungültigem JSON mit `500` statt ein kaputtes Dokument auszuliefern. |

Den Beispiel-Server lokal starten und prüfen:

```sh
export ZC_FEED_KEY="$(openssl rand -hex 32)"
openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes -days 7 \
  -subj /CN=localhost -keyout key.pem -out cert.pem
go run ./examples/context-feed/server -file examples/context-feed/example.json \
  -tls-cert cert.pem -tls-key key.pem -addr 127.0.0.1:8090
curl -sS --cacert cert.pem -H "Authorization: Bearer $ZC_FEED_KEY" https://localhost:8090/zenitcast/context.json
```

Ohne `-tls-cert`/`-tls-key` spricht der Server reines HTTP, zum Beispiel hinter einem Reverse Proxy, der TLS
terminiert; ZenitCast sendet einen Zugangsschlüssel nur an eine `https://`-URL. Ist `ZC_FEED_KEY` leer, liefert der
Server das Dokument ohne Schlüssel aus und warnt beim Start.

`zenitcast admin check-context-feed` lehnt Adressen auf Loopback (`localhost`, `127.0.0.1`) wie die Quelle selbst ab.
Den lokal laufenden Beispiel-Server prüfst du deshalb mit `curl … > feed.json` und
`zenitcast admin check-context-feed feed.json`; einen echten Endpunkt prüfst du direkt über seine URL.

Für dein eigenes Backend: Baue das Dokument aus deinen Daten, vergib stabile `id`s, liefere in `context` immer den
vollständigen aktuellen Stand (wichtigstes zuerst) und stelle einen eigenen, nur lesenden Schlüssel für ZenitCast
aus. Prüfe das Ergebnis vor dem Anlegen der Quelle mit `zenitcast admin check-context-feed`.
