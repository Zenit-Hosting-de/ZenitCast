# Fehlende Bausteine in zenit-ui

Stand: zenit-ui 0.2.4. ZenitCast baut diese Bausteine **nicht** selbst nach; sie werden an zenit-ui weitergegeben.
Bis sie verfügbar sind, nutzt ZenitCast die genannte Ersatzdarstellung aus vorhandenen Bausteinen.

Reihenfolge = Priorität für ZenitCast.

| # | Baustein | Wofür in ZenitCast | Anforderungen | Ersatz bis dahin |
|---|---|---|---|---|
| 1 | **Datum- und Zeitauswahl** | Posts planen, Kampagnenzeitraum, Wiederholung „bis“ | Datum, Uhrzeit, beides kombiniert; Format `18.09.2026, 15:55`; Zeitzone anzeigbar; min/max; Tastaturbedienung; Signal Forms | native `input[type=datetime-local]` mit `zInput` |
| 2 | **Kalender** (Monat/Woche) | geplante Posts, Zeitslots, Verschieben | Monats- und Wochenansicht, Einträge mit Status (als Wort + Statusfarbe), freie Slots hervorgehoben, Verschieben per Drag & Drop (CDK) **und** per Tastatur/Dialog, Klick auf Eintrag öffnet Details, mobil als Liste | `table` mit Terminen + `dialog` |
| 3 | **Diagramm** (Linie und Balken über Zeit) | Reichweite, Klicks und Interaktionen pro Kampagne/Plattform, Nutzung und Fehlerquote pro LLM-Adapter | mehrere Reihen mit `chart-1`…`chart-4`, Legende, Werte im Tooltip, Achsen mit Einheiten, leerer/ladender Zustand, Tabelle als barrierefreie Alternative | `metric` + `table` |
| 4 | **Textfeld mit Zeichenzähler** | Post-Editor (500 Zeichen Mastodon, 2000 Discord, 280 X …) | Zähler „123 / 500“ in `mono`, Warnung vor dem Limit, Fehler bei Überschreitung, eigene Zählfunktion einsteckbar (z. B. Links zählen pauschal 23 Zeichen) | `textarea[zInput]` + Hinweistext im `field` |
| 5 | **Tag-Eingabe** | Hashtags, Zielplattformen, verbotene Formulierungen | mehrere Werte als entfernbare Tags, Eingabe per Enter/Komma, Vorschläge (wie `combobox`), Validierung pro Wert | `input[zInput]` mit kommagetrennten Werten |
| 6 | **JSON-/Code-Editor** | Konfigurationsdokumente, Prompt-Vorlagen | `mono`, Zeilennummern, Fehlermarkierung mit Zeile und Meldung (Ergebnis der Schema-Prüfung von außen übergeben), Formatieren, read-only-Modus | `textarea[zInput]` in `mono`, Prüfung beim Speichern |
| 7 | **Terminal mit Eingabe** (optional) | Login-Sitzung einer CLI im Browser | wie `console`, zusätzlich: Eingaben, die nicht im Log erscheinen (Code/Token einfügen), Status „Sitzung läuft / beendet“; ANSI-Farben werden nicht benötigt | `console` (reicht für zeilenbasierte Logins) |
| 8 | **Vergleichsansicht** (optional) | zwei Textvarianten verschiedener Adapter nebeneinander, Änderungen zwischen Konfigurationsversionen | zwei Spalten, mobil untereinander, optional Hervorhebung von Unterschieden | zwei `panel` nebeneinander |
| 9 | **Tabellen mit umbrechenden Spalten und Zeilenaktionen im Menü** | Quellen, Kampagnen, Benutzer, Konten, LLM-Jobs auf schmalen Bildschirmen | `table` mit Option pro Spalte für Umbruch (lange Namen, Beschreibungen) statt `white-space: nowrap` für alle Zellen; Zeilenaktionen optional als Menü („Weitere Aktionen“, Tastatur, `aria-haspopup`) statt mehrerer Buttons | `table-container` scrollt seitlich; Zeilenaktionen bleiben einzeilig (`.z-table td .app-actions` in `styles.css`) |
| 10 | **Header ohne Burger-Menü** (Option) | App-Header: Navigation steckt in der Sidebar, der Header hat keine Links | Option an `app-header`, den Burger-Button unter 900px ganz wegzulassen; Header-Ende (Benutzer, Abmelden) bleibt auf schmalen Bildschirmen in einer Zeile | Burger per CSS ausgeblendet, wenn `.z-header__nav` leer ist (`styles.css`) |
| 11 | **Formularzeile mit Ausrichtung oben** | Felder mit und ohne Hinweistext nebeneinander (Quellen, Konten, Termine) | Option an der Formularzeile, Felder oben statt unten auszurichten, damit Labels und Eingaben auf einer Linie bleiben | eigene Klasse `.app-row--top` (`align-items: start`) |
| 12 | **Kennzahl als Link** | Übersicht: „Neue Ideen“ und „Offene Freigaben“ führen zur passenden Seite | Option an `metric`, die ganze Kennzahl als Link (`a`/`routerLink`) mit Fokusring und Hover darzustellen, ohne das Raster von `metrics` zu brechen | Kennzahl ohne Link, daneben ein Button „Zu den Ideen“ im Seitenkopf |
