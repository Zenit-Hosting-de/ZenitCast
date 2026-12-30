package provider

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestNormalizeGermanSpeechText(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "empty string",
			in:   "",
			want: "",
		},
		{
			name: "whitespace only",
			in:   "   \t\n\r\n  ",
			want: "",
		},
		{
			name: "only emojis and stage cues and hashtags",
			in:   "🚀🔥✨ (Musik) [Pause] #zenit #hosting #gaming",
			want: "",
		},
		{
			name: "only url",
			in:   "https://zenit-hosting.de/gameserver/minecraft",
			want: "",
		},
		{
			name: "prices decimal and integer euro with and without space",
			in:   "Ab 1,98 € oder 1,98€ im Basis-Tarif, Profi ab 15 € bzw. 15€ und Preis in €",
			want: "Ab 1 Komma 98 Euro oder 1 Komma 98 Euro im Basis-Tarif, Profi ab 15 Euro beziehungsweise 15 Euro und Preis in Euro.",
		},
		{
			name: "bare zenit domain and zenit mention vs generic mentions and urls",
			in:   "Folge @zenit.hosting und schau auf zenit-hosting.de vorbei! Danke @max_gamer. Mehr unter https://zenit-hosting.de/flex und www.example.org/test.",
			want: "Folge Zenit Hosting und schau auf zenit hosting punkt de vorbei! Danke. Mehr unter und.",
		},
		{
			name: "hosting hardware acronyms and units",
			in:   "4 vCPU, 8 CPU Kerne, 16 GB RAM, 500 GB NVMe-SSD, 2 TB Backup, 512 MB Cache, 120 FPS, 12 ms Ping, 1 Gbit/s & 500 Mbit/s, inkl. DDoS-Schutz – 24/7",
			want: "4 V-C P U, 8 C P U Kerne, 16 Gigabyte Ram, 500 Gigabyte N V M E-S S D, 2 Terabyte Backup, 512 Megabyte Cache, 120 F P S, 12 Millisekunden Ping, 1 Gigabit pro Sekunde und 500 Megabit pro Sekunde, inklusive D-Dos-Schutz, rund um die Uhr.",
		},
		{
			name: "units without spaces and standalone bandwidth",
			in:   "12ms Latenz, 32GB Ram, 1TB Speicher, 256MB Puffer, 99,9% Uptime, volle Mbit/s und Gbit/s Power",
			want: "12 Millisekunden Latenz, 32 Gigabyte Ram, 1 Terabyte Speicher, 256 Megabyte Puffer, 99,9 Prozent Uptime, volle Megabit pro Sekunde und Gigabit pro Sekunde Power.",
		},
		{
			name: "german abbreviations lower and capitalized",
			in:   "Inkl. Schutz, z. B. für Minecraft oder z.B. Palworld, ca. 20 % günstiger, zzgl. Optionen bzw. Addons",
			want: "Inklusive Schutz, zum Beispiel für Minecraft oder zum Beispiel Palworld, circa 20 Prozent günstiger, zuzüglich Optionen beziehungsweise Addons.",
		},
		{
			name: "en dash em dash and ampersand",
			in:   "Schnell – stabil — fair & transparent",
			want: "Schnell, stabil, fair und transparent.",
		},
		{
			name: "markdown headings bold italic code bullets and arrows",
			in:   "## **Neu bei Zenit**\n- *Schneller* `NVMe` Speicher\n• `1 Gbit/s` Anbindung\n→ Direkt starten\n▸ __Ohne__ Bindung",
			want: "Neu bei Zenit. Schneller N V M E Speicher. 1 Gigabit pro Sekunde Anbindung. Direkt starten. Ohne Bindung.",
		},
		{
			name: "markdown link and image",
			in:   "![Banner](https://cdn.example.com/img.png) Sieh dir [unser Angebot](https://zenit-hosting.de/flex) an",
			want: "Sieh dir unser Angebot an.",
		},
		{
			name: "html tags entities and math less-than preserved",
			in:   "<p><strong>Schnell &amp; sicher</strong><br/>Ping &lt; 10 ms für 1,98&euro;!</p>",
			want: "Schnell und sicher. Ping < 10 Millisekunden für 1 Komma 98 Euro!",
		},
		{
			name: "emojis flags zwj variation selectors and keycaps",
			in:   "🚀 1️⃣ Server aus 🇩🇪 Deutschland ❤️‍🔥 Läuft 👨‍👩‍👧‍👦 stabil ⚡️✨",
			want: "Server aus Deutschland Läuft stabil.",
		},
		{
			name: "stage cues stripped while prose parentheses preserved",
			in:   "(Musik) Willkommen bei @zenit.hosting! [Pause] Server ab 1,98 € (inkl. DDoS-Schutz) (lacht) [SFX: Whoosh] [0:05] Jetzt testen?",
			want: "Willkommen bei Zenit Hosting! Server ab 1 Komma 98 Euro (inklusive D-Dos-Schutz) Jetzt testen?",
		},
		{
			name: "hashtags keep inline prose and drop standalone tails",
			in:   "Starte deinen #Minecraft Server mit #NVMe Leistung!\n\n#hosting #gaming #zenithosting #deutschland",
			want: "Starte deinen Minecraft Server mit N V M E Leistung!",
		},
		{
			name: "single trailing hashtag dropped after prose",
			in:   "Dein Gameserver startet in Sekunden #zenithosting",
			want: "Dein Gameserver startet in Sekunden.",
		},
		{
			name: "multi trailing hashtags dropped without punctuation",
			in:   "Stabiler Betrieb rund um die Uhr #zenit #hosting #gameserver",
			want: "Stabiler Betrieb rund um die Uhr.",
		},
		{
			name: "umlauts and eszett preserved cleanly",
			in:   "Größere Welten, flüssige Abläufe, überall verlässlich für Übergröße und Maßstäbe",
			want: "Größere Welten, flüssige Abläufe, überall verlässlich für Übergröße und Maßstäbe.",
		},
		{
			name: "repeated punctuation and messy whitespace collapsed",
			in:   "  Hallo   Welt !!!   Läuft   super ...   Echt ???  Ja ,, sicher !?  ",
			want: "Hallo Welt! Läuft super. Echt? Ja, sicher!",
		},
		{
			name: "trailing colon after stripped url becomes clean period",
			in:   "Mehr Infos: https://zenit-hosting.de/status",
			want: "Mehr Infos.",
		},
		{
			name: "invalid utf8 bytes safely discarded",
			in:   "Schneller \xff\xfe Server ab 1,98 €",
			want: "Schneller Server ab 1 Komma 98 Euro.",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := NormalizeGermanSpeechText(tc.in)
			if got != tc.want {
				t.Errorf("NormalizeGermanSpeechText(%q)\n got: %q\nwant: %q", tc.in, got, tc.want)
			}
			if !utf8.ValidString(got) {
				t.Errorf("result is not valid UTF-8: %q", got)
			}
			// Normalized output must be idempotent.
			again := NormalizeGermanSpeechText(got)
			if again != got {
				t.Errorf("NormalizeGermanSpeechText not idempotent:\nfirst:  %q\nsecond: %q", got, again)
			}
		})
	}
}

func TestTrimSpeechToWordBudget(t *testing.T) {
	tests := []struct {
		name     string
		text     string
		maxWords int
		want     string
	}{
		{
			name:     "zero maxWords returns input unchanged",
			text:     "Ein Satz mit vielen Wörtern.",
			maxWords: 0,
			want:     "Ein Satz mit vielen Wörtern.",
		},
		{
			name:     "negative maxWords returns input unchanged",
			text:     "Unverändert bleiben.",
			maxWords: -5,
			want:     "Unverändert bleiben.",
		},
		{
			name:     "empty input",
			text:     "",
			maxWords: 10,
			want:     "",
		},
		{
			name:     "within budget kept intact",
			text:     "Kurzer Satz. Noch einer!",
			maxWords: 10,
			want:     "Kurzer Satz. Noch einer!",
		},
		{
			name:     "cuts cleanly at last complete sentence boundary",
			text:     "Erster Satz ist kurz. Zweiter Satz passt noch! Dritter Satz sprengt das Wortlimit sehr deutlich.",
			maxWords: 10,
			want:     "Erster Satz ist kurz. Zweiter Satz passt noch!",
		},
		{
			name:     "cuts at question mark sentence boundary",
			text:     "Bereit für mehr Leistung? Unsere Server starten sofort und laufen stabil in Deutschland.",
			maxWords: 6,
			want:     "Bereit für mehr Leistung?",
		},
		{
			name:     "first sentence exceeds budget trims at word boundary and adds period",
			text:     "Dieser außergewöhnlich lange erste Satz über größere Maßstäbe überschreitet das enge Wortbudget",
			maxWords: 6,
			want:     "Dieser außergewöhnlich lange erste Satz über.",
		},
		{
			name:     "first sentence exceeds budget strips trailing comma before adding period",
			text:     "Schnell, stabil, günstig, verlässlich und jederzeit für deine Community verfügbar.",
			maxWords: 3,
			want:     "Schnell, stabil, günstig.",
		},
		{
			name:     "exact word count boundary with sentence punctuation",
			text:     "Eins zwei drei. Vier fünf sechs.",
			maxWords: 3,
			want:     "Eins zwei drei.",
		},
		{
			name:     "invalid utf8 handled safely",
			text:     "Eins \xff zwei drei vier fünf",
			maxWords: 3,
			want:     "Eins zwei drei.",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := TrimSpeechToWordBudget(tc.text, tc.maxWords)
			if got != tc.want {
				t.Errorf("TrimSpeechToWordBudget(%q, %d)\n got: %q\nwant: %q", tc.text, tc.maxWords, got, tc.want)
			}
			if !utf8.ValidString(got) {
				t.Errorf("result is not valid UTF-8: %q", got)
			}
			if tc.maxWords > 0 && len(strings.Fields(got)) > tc.maxWords {
				t.Errorf("word count %d exceeds maxWords %d: %q", len(strings.Fields(got)), tc.maxWords, got)
			}
		})
	}
}

func TestBuildFallbackVoiceoverScript(t *testing.T) {
	tests := []struct {
		name           string
		headline       string
		headlineAccent string
		summary        string
		highlights     []string
		cta            string
		wantEmpty      bool
		wantContains   []string
		wantNotContain []string
		minWords       int
		maxWords       int
	}{
		{
			name:      "all empty returns empty",
			wantEmpty: true,
		},
		{
			name:           "zenit flex pricing reel",
			headline:       "Gameserver nach Stunde.",
			headlineAccent: "Mit Monatsdeckel.",
			summary:        "3 GB RAM in Deutschland ab 1,98 €. Erster Start 60 Minuten frei.",
			highlights:     []string{"DDoS-Schutz", "3 Backups", "Deutschland"},
			cta:            "Link in der Bio",
			wantContains: []string{
				"Gameserver nach Stunde. Mit Monatsdeckel.",
				"3 Gigabyte Ram in Deutschland ab 1 Komma 98 Euro.",
				"D-Dos-Schutz",
				"Link in der Bio.",
			},
			wantNotContain: []string{"€", "DDoS", "GB"},
			minWords:       18,
			maxWords:       38,
		},
		{
			name:           "headline continuation without premature period",
			headline:       "So sieht unser",
			headlineAccent: "Kundenpanel aus",
			summary:        "Übersichtlich, schnell & inkl. 24/7 Support.",
			highlights:     []string{"NVMe-SSD", "1 Gbit/s"},
			cta:            "zenit-hosting.de",
			wantContains: []string{
				"So sieht unser Kundenpanel aus.",
				"inklusive rund um die Uhr Support.",
				"zenit hosting punkt de.",
			},
			wantNotContain: []string{"So sieht unser.", "https://", "24/7"},
			minWords:       15,
			maxWords:       38,
		},
		{
			name:           "long url in cta stripped without robotic spelling",
			headline:       "Modpacks sicher testen.",
			headlineAccent: "In drei Schritten.",
			summary:        "Schütze deine Spielwelt vor jedem Update.",
			highlights:     []string{"Backup vor jeder Änderung anlegen", "Loader und Version sauber prüfen", "Logs genau lesen"},
			cta:            "Jetzt starten unter https://zenit-hosting.de/wiki/minecraft/modpacks?utm_source=reel",
			wantContains: []string{
				"Modpacks sicher testen. In drei Schritten.",
				"Schütze deine Spielwelt vor jedem Update.",
				"Jetzt starten.",
			},
			wantNotContain: []string{"https://", "utm_source", "unter."},
			minWords:       12,
			maxWords:       38,
		},
		{
			name:           "standalone long url cta omitted",
			headline:       "🚀 **Neue Hardware**",
			headlineAccent: "Aus Deutschland.",
			summary:        "",
			highlights:     []string{"16 GB RAM", "NVMe & DDoS-Schutz", "12 ms Ping"},
			cta:            "https://example.com/very/long/landing-page/campaign/2026",
			wantContains: []string{
				"Neue Hardware Aus Deutschland.",
				"16 Gigabyte Ram",
				"N V M E und D-Dos-Schutz",
				"12 Millisekunden Ping",
			},
			wantNotContain: []string{"https://", "example.com", "🚀", "**"},
			minWords:       12,
			maxWords:       38,
		},
		{
			name:           "short root url cta normalized cleanly",
			headline:       "Custom Discord Bots.",
			headlineAccent: "Vier Laufzeiten.",
			summary:        "",
			highlights:     []string{"NVMe & ECC", "DDoS-Schutz", "Deutschland"},
			cta:            "https://zenit-hosting.de",
			wantContains: []string{
				"Custom Discord Bots. Vier Laufzeiten.",
				"zenit hosting punkt de.",
			},
			wantNotContain: []string{"https://"},
			minWords:       12,
			maxWords:       38,
		},
		{
			name:           "overlong inputs stay within 38 word budget and end cleanly",
			headline:       "Leistungsstarke Gameserver für große Communities.",
			headlineAccent: "Sofort einsatzbereit.",
			summary:        "Unsere modernen Server in Deutschland bieten extrem niedrige Latenzen von 12 ms, schnelle NVMe-SSDs, 1 Gbit/s Anbindung, automatische Backups und transparentes Abrechnen ohne versteckte Gebühren ab 1,98 €.",
			highlights:     []string{"DDoS-Schutz inklusive", "Rund um die Uhr erreichbar", "Jederzeit flexibel kündbar"},
			cta:            "Jetzt auf zenit-hosting.de vergleichen",
			wantContains: []string{
				"Leistungsstarke Gameserver für große Communities. Sofort einsatzbereit.",
				"D-Dos-Schutz inklusive",
				"Jetzt auf zenit hosting punkt de vergleichen.",
			},
			minWords: 15,
			maxWords: 38,
		},
		{
			name:           "overlong single sentence summary without highlights trims cleanly and keeps cta",
			headline:       "Mehr Tempo für deinen Server.",
			headlineAccent: "Ohne Umwege.",
			summary:        "Unsere modernen Gameserver in Deutschland bieten extrem niedrige Latenzen von 12 ms, schnelle NVMe-SSDs, 1 Gbit/s Anbindung, automatische tägliche Backups, kostenlosen DDoS-Schutz und transparentes Abrechnen ohne versteckte Gebühren ab 1,98 €.",
			cta:            "Link in der Bio",
			wantContains: []string{
				"Mehr Tempo für deinen Server. Ohne Umwege.",
				"Link in der Bio.",
			},
			minWords: 20,
			maxWords: 38,
		},
		{
			name:           "accent duplicated in headline not repeated",
			headline:       "Gameserver aus Deutschland.",
			headlineAccent: "Deutschland",
			summary:        "Stabiler Betrieb mit 99,9 % Uptime.",
			cta:            "Tarife ansehen",
			wantContains: []string{
				"Gameserver aus Deutschland.",
				"99,9 Prozent Uptime.",
				"Tarife ansehen.",
			},
			minWords: 8,
			maxWords: 38,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := BuildFallbackVoiceoverScript(tc.headline, tc.headlineAccent, tc.summary, tc.highlights, tc.cta)
			if tc.wantEmpty {
				if got != "" {
					t.Fatalf("expected empty string, got %q", got)
				}
				return
			}
			if got == "" {
				t.Fatalf("expected non-empty script")
			}
			if !utf8.ValidString(got) {
				t.Errorf("script is not valid UTF-8: %q", got)
			}
			if !endsWithSentencePunct(got) {
				t.Errorf("script must end with terminal punctuation: %q", got)
			}
			words := len(strings.Fields(got))
			if tc.minWords > 0 && words < tc.minWords {
				t.Errorf("word count %d < minWords %d: %q", words, tc.minWords, got)
			}
			if tc.maxWords > 0 && words > tc.maxWords {
				t.Errorf("word count %d > maxWords %d: %q", words, tc.maxWords, got)
			}
			for _, sub := range tc.wantContains {
				if !strings.Contains(got, sub) {
					t.Errorf("expected script to contain %q\ngot: %q", sub, got)
				}
			}
			for _, bad := range tc.wantNotContain {
				if strings.Contains(got, bad) {
					t.Errorf("expected script NOT to contain %q\ngot: %q", bad, got)
				}
			}
		})
	}
}
