# ZenitCast – Rechtliche Hinweise für Betreiber

> **Keine Rechtsberatung.** Diese Seite ist eine technische Orientierung dafür, worauf du als Betreiber einer
> ZenitCast-Instanz achten solltest. Sie ersetzt keine Prüfung durch eine Anwältin, einen Anwalt oder deine
> Datenschutzbeauftragten. Rechtslage und Bedingungen der Anbieter ändern sich; maßgeblich ist immer die aktuelle
> Fassung beim jeweiligen Anbieter.

ZenitCast ist Software, die du selbst betreibst. **Du** bist verantwortlich dafür, was über deine Instanz veröffentlicht
wird, mit welchen Konten, auf welchen Plattformen und mit welchen Daten.

## Inhalt

1. [Plattformen: Entwicklerbedingungen und Automatisierung](#1-plattformen-entwicklerbedingungen-und-automatisierung)
2. [Kein Scraping, keine Browser-Automatisierung](#2-kein-scraping-keine-browser-automatisierung)
3. [LLM-Anbieter und ihre Bedingungen](#3-llm-anbieter-und-ihre-bedingungen)
4. [Datenschutz (DSGVO)](#4-datenschutz-dsgvo)
5. [Impressum und Werbekennzeichnung](#5-impressum-und-werbekennzeichnung)
6. [Urheberrecht an Quellinhalten](#6-urheberrecht-an-quellinhalten)
7. [Lizenzen](#7-lizenzen)
8. [Marke](#8-marke)

---

## 1. Plattformen: Entwicklerbedingungen und Automatisierung

ZenitCast veröffentlicht nur über die **offiziellen APIs** der Plattformen, mit **deiner eigenen App-Registrierung**
bzw. deinem eigenen Webhook. Damit akzeptierst du die Entwickler- und Automatisierungsregeln der jeweiligen Plattform.
Prüf sie vor dem ersten Post und regelmäßig danach.

| Plattform | Bedingungen | Worauf du achten solltest |
|---|---|---|
| Discord | [Developer Terms of Service](https://support-dev.discord.com/hc/en-us/articles/8562894815383-Discord-Developer-Terms-of-Service), [Developer Policy](https://support-dev.discord.com/hc/en-us/articles/8563934450327-Discord-Developer-Policy) | Webhooks nur in Kanälen, für die du berechtigt bist; Regeln des Servers |
| Mastodon | Regeln deiner Instanz (Seite „Über“ der Instanz) | Konto als **Bot** markieren („Dies ist ein automatisiertes Konto“), wenn es überwiegend automatisch postet; manche Instanzen verbieten Bots oder Werbung |
| Bluesky | [Community Guidelines](https://bsky.social/about/support/community-guidelines), [Developer Guidelines](https://docs.bsky.app/docs/support/developer-guidelines) | App-Passwort statt Hauptpasswort; Automatisierung transparent machen (z. B. im Profiltext) |
| LinkedIn | [API Terms of Use](https://legal.linkedin.com/api-terms-of-use) | Zugang zur Community Management API nur nach Freigabe durch LinkedIn; nur für eigene Seiten |
| X | [Developer Agreement and Policy](https://developer.x.com/en/developer-terms/agreement-and-policy), [Automation Rules](https://help.x.com/en/rules-and-policies/x-automation) | Automatisierte Konten mit dem [Automated-Label](https://help.x.com/en/using-x/automated-account-labels) kennzeichnen; keine doppelten oder nahezu identischen Posts über mehrere Konten; Tarifgrenzen |
| Reddit | [Data API Terms](https://redditinc.com/policies/data-api-terms), [Developer Terms](https://redditinc.com/policies/developer-terms), [API-Regeln](https://support.reddithelp.com/hc/en-us/articles/16160319875092-Reddit-Data-API-Wiki) | eindeutiger User-Agent, Rate-Limits einhalten, Regeln des Subreddits (Eigenwerbung ist oft eingeschränkt); API-Zugang je nach Nutzung beantragen |
| Meta (Facebook/Instagram) | [Platform Terms](https://developers.facebook.com/terms/), [Developer Policies](https://developers.facebook.com/devpolicy/) | App Review für die benötigten Berechtigungen; nur eigene Seiten und Konten; Branded-Content-Regeln |

Was ZenitCast dabei technisch beiträgt:

- Rate-Limit-Header und `Retry-After` werden ausgewertet; bei erschöpftem Limit wird gewartet statt erneut gesendet
  (u. a. Reddit `X-Ratelimit-*`, X `x-rate-limit-*`).
- Doppelte Posts werden vermieden, soweit die Plattform das unterstützt (siehe [USER_GUIDE.md](USER_GUIDE.md#9-veröffentlichen)).
- Nichts wird ohne menschliche Freigabe veröffentlicht, solange du die Auto-Freigabe nicht ausdrücklich einschaltest.

Was ZenitCast **nicht** für dich erledigt: das Setzen von Bot-/Automated-Labels in den Kontoeinstellungen, die
Anmeldung von Apps, die App Reviews und die Einhaltung von Community- und Subreddit-Regeln.

## 2. Kein Scraping, keine Browser-Automatisierung

ZenitCast liest Inhalte nur aus Quellen, die du ausdrücklich angibst und die dafür gedacht sind (RSS/Atom, JSON-Feeds,
offizielle APIs wie GitHub-Releases oder Statuspage), und veröffentlicht nur über offizielle APIs, OAuth und Webhooks.
Es gibt keine Funktion, die Webseiten ausliest oder Weboberflächen fernsteuert.

Bitte erweitere ZenitCast nicht in diese Richtung: Scraping und Browser-Automatisierung verstoßen bei praktisch allen
genannten Plattformen gegen die Bedingungen und führen zur Sperrung von Konten und Apps.

## 3. LLM-Anbieter und ihre Bedingungen

- **Die CLIs sind nicht Teil von ZenitCast.** Claude Code (Anthropic) ist proprietäre Software; die Weitergabebedingungen
  der Antigravity-CLI (Google) sind nicht geklärt. Keine der beiden liegt im Image oder im Repository.
- **Du installierst sie selbst** über die UI direkt beim Anbieter. Dabei zeigt die UI den Anbieter und einen Link zu
  seinen Nutzungsbedingungen; du bestätigst ausdrücklich, dass diese gelten. Die Bestätigung wird mit Person und Zeit
  im Audit-Log gespeichert.
- **Du meldest dich mit deinem eigenen Konto an.** ZenitCast enthält keine LLM-API-Keys und ruft keine LLM-API direkt
  auf. Für die Einhaltung der Bedingungen deines Kontos bist du verantwortlich.
- **Prüf, ob dein Einsatz erlaubt ist.** Ob die automatisierte, serverseitige Nutzung einer CLI mit einem Abo-Login
  (statt einer kommerziellen API-Vereinbarung) zulässig ist, regeln die Bedingungen von
  [Anthropic](https://www.anthropic.com/legal) bzw. [Google](https://policies.google.com/terms). Im Zweifel nutze einen
  Tarif bzw. eine Vereinbarung, die genau diesen Einsatz abdeckt.
- **Datenfluss:** Prompts – also Ausschnitte deiner Quellinhalte, deine Markenstimme und Plattformregeln – gehen an den
  jeweiligen LLM-Anbieter. Gib keine vertraulichen oder personenbezogenen Daten in Quellen, die du dort nicht verarbeiten
  lassen darfst. Prüf, ob du mit dem Anbieter eine Vereinbarung zur Auftragsverarbeitung brauchst (siehe 4).
- **Texte bleiben deine Verantwortung.** LLM-Ausgaben können falsch sein oder Rechte Dritter verletzen. Deshalb gibt es
  die Freigabe durch einen Menschen. Manche Plattformen verlangen außerdem eine Kennzeichnung KI-generierter Inhalte;
  prüf das für deine Plattformen.

## 4. Datenschutz (DSGVO)

ZenitCast verarbeitet überwiegend deine eigenen Inhalte. Personenbezogene Daten fallen trotzdem an. Du bist dafür
Verantwortlicher im Sinne der DSGVO.

### 4.1 Welche Daten gespeichert werden

| Daten | Wo | Bemerkung |
|---|---|---|
| Benutzerkonten: Benutzername, Anzeigename, Rolle, Passwort-Hash (Argon2id), letzte Anmeldung | PostgreSQL | kein Klartext-Passwort |
| Sitzungen: Token-Hash, Ablaufzeit, IP-Adresse, User-Agent | PostgreSQL | für Sicherheit und Missbrauchserkennung |
| Audit-Log: wer wann was geändert, freigegeben, installiert hat | PostgreSQL | enthält Benutzernamen und Kommentare |
| Review-Verlauf und Bearbeiter von Entwürfen | PostgreSQL | |
| Plattform-Zugangsdaten: Tokens, Webhook-URLs, OAuth-Client-Secrets, CLI-Tokens | PostgreSQL, **verschlüsselt** (AES-256-GCM mit `ZENITCAST_ENCRYPTION_KEY`) | werden nie geloggt und nie an den Browser geschickt |
| Plattform-Konten: Anzeigename, Benutzername/ID auf der Plattform | PostgreSQL | |
| Quelleneinträge: Titel, Zusammenfassung, Inhalt, Link | PostgreSQL | können Namen Dritter enthalten, z. B. in Blogposts |
| LLM-Logs: Prompts und Antworten | PostgreSQL | enthalten Quellinhalte |
| Metriken der Posts (Likes, Shares, Impressionen …) | PostgreSQL | nur Summen, keine Daten einzelner Nutzer |
| CLI-Login-Daten | Worker-Volume `/data/cli-home` | von der CLI selbst geschrieben |
| Anwendungslogs | stdout bzw. dein Log-System | |

Daten von Personen, die mit deinen Posts interagieren (z. B. Kommentare), ruft ZenitCast nicht ab; gespeichert werden
nur Zahlen.

### 4.2 Aufbewahrung und Löschung

- **LLM-Logs:** einstellbar im Dokument `general` (`llmLogRetentionDays`, Standard 90 Tage); ältere Einträge werden
  gelöscht.
- **Audit-Log:** einstellbar im Dokument `general` (`auditLogRetentionDays`, Standard 365 Tage, mindestens 30);
  ältere Einträge löscht die stündliche Wartung. Wähle die Frist so, dass sie deinen Nachweispflichten genügt.
- **Sitzungen:** abgelaufene Sitzungen löscht die stündliche Wartung.
- **Benutzer:** Ein Admin kann Konten deaktivieren oder löschen. Einträge im Audit-Log bleiben bis zum Ablauf der Löschfrist als Nachweis erhalten.
- **Backups:** Löschfristen gelten auch für Datenbank-Backups. Plane deren Aufbewahrung mit ein.

### 4.3 Was du als Betreiber regeln solltest

- **Verzeichnis von Verarbeitungstätigkeiten** um ZenitCast ergänzen (Zweck: Social-Media-Redaktion; Betroffene:
  Mitarbeitende mit Zugang; Kategorien wie in 4.1).
- **Auftragsverarbeitung (Art. 28 DSGVO):** Schließ mit deinem Hosting-Anbieter (Server, Datenbank, Backups) einen
  AV-Vertrag. Prüf dasselbe für die LLM-Anbieter, wenn Prompts personenbezogene Daten enthalten können, und beachte
  bei Anbietern außerhalb der EU die Regeln für Drittlandübermittlungen.
- **Information der Mitarbeitenden** über Audit-Log und gespeicherte Sitzungsdaten (IP-Adresse, User-Agent).
  Je nach Betrieb ist der Betriebsrat zu beteiligen.
- **Schlüssel schützen:** `ZENITCAST_ENCRYPTION_KEY` getrennt von Datenbank-Backups aufbewahren. Rotation siehe
  [DEPLOYMENT.md](DEPLOYMENT.md).
- **Zugang absichern:** HTTPS, starke Passwörter, nur nötige Rollen vergeben.

## 5. Impressum und Werbekennzeichnung

- **Impressum:** Geschäftsmäßige Social-Media-Profile brauchen in Deutschland in der Regel eine Anbieterkennzeichnung
  (§ 5 DDG). Verlinke dein Impressum im Profil bzw. auf der Seite – das macht ZenitCast nicht für dich.
- **Werbung kennzeichnen:** Posts, die Angebote, Rabatte oder Produkte bewerben (z. B. aus der Quelle `offers`), sind
  kommerzielle Kommunikation. Ist der werbliche Charakter nicht schon eindeutig aus dem Kontext erkennbar – etwa weil
  du für einen Dritten wirbst oder über einen Creator-Account postest –, kennzeichne sie klar, z. B. mit „Werbung“ oder
  „Anzeige“ am Anfang. Am einfachsten legst du das in der Markenstimme (`brand`) oder in den Prompt-Vorlagen fest und
  prüfst es bei der Freigabe. Nutze auf Plattformen mit eigener Kennzeichnung (z. B. Branded Content bei Meta) diese.
- **Preisangaben und Gewinnspiele:** Angaben in Angebots-Posts müssen vollständig und korrekt sein (z. B. Gesamtpreis,
  Gültigkeitszeitraum); Gewinnspiele haben eigene Plattformregeln. Prüf solche Posts bei der Freigabe besonders.

## 6. Urheberrecht an Quellinhalten

- Nutze als Quellen vor allem **eigene Inhalte** oder solche, die du verwenden darfst.
- Bei fremden Inhalten: **nur verlinken und kurz in eigenen Worten zusammenfassen**, keine vollständigen Texte, Bilder
  oder längeren Zitate weiterposten. Die mitgelieferten Prompts erzeugen Social-Media-Texte mit Link, keine Volltexte.
- Achte bei der Freigabe darauf, dass das LLM keine längeren Passagen wörtlich übernommen hat.
- Für Bilder (z. B. die Instagram-Bild-URL) brauchst du die Nutzungsrechte.

## 7. Lizenzen

- **ZenitCast** steht unter der [MIT-Lizenz](../LICENSE). Du darfst es nutzen, ändern und weitergeben, auch kommerziell;
  der Copyright- und Lizenzhinweis muss erhalten bleiben. Es gibt keine Gewährleistung.
- **Abhängigkeiten:** Es sind nur MIT-kompatible Lizenzen erlaubt. Die CI prüft das bei jedem Build automatisch:
  - Go-Module mit [`go-licenses`](https://github.com/google/go-licenses) (erlaubt: MIT, BSD-2-Clause, BSD-3-Clause,
    ISC, Apache-2.0, 0BSD, Unlicense),
  - npm-Pakete des Frontends mit `license-checker-rseidelsohn` (zusätzlich u. a. MIT-0, CC0-1.0, BlueOak-1.0.0,
    CC-BY-4.0, OFL-1.1 für Schriften).
- **Drittanbieter-Hinweise:** `THIRD_PARTY_NOTICES.csv` wird bei jedem Release mit `go-licenses report` (Go-Abhängigkeiten) erzeugt und als Asset an das GitHub-Release angehängt. Schriften (OFL)
  und Material Icons (Apache-2.0) bringen ihre Lizenztexte mit.
- **LLM-CLIs** sind nicht Bestandteil von ZenitCast und unterliegen ausschließlich den Bedingungen ihrer Anbieter
  (siehe 3).

## 8. Marke

Name und Logo „Zenit-Hosting“ sind nicht von der MIT-Lizenz gedeckt. Das Logo liegt nicht im Repository; die
Zenit-Hosting-Markenstimme liegt nur als Beispielkonfiguration bei. Forks und abgeleitete Produkte dürfen nicht den
Eindruck erwecken, von Zenit-Hosting zu stammen oder von Zenit-Hosting unterstützt zu werden.
