package brand

import (
	"encoding/json"
	"io/fs"
	"strings"
	"testing"

	"github.com/Zenit-Hosting-de/ZenitCast/defaults"
)

func TestCheckWordBoundaries(t *testing.T) {
	phrases := []string{"Abo", "billig", "100%", "jetzt  zuschlagen", "Ärger", "", "ABO"}
	cases := []struct {
		text string
		want []string
	}{
		{"Unser Abo ist da", []string{"Abo"}},
		{"Für alle Abonnenten", nil},
		{"ABO!", []string{"Abo"}},
		{"Billig, billiger, am billigsten", []string{"billig"}},
		{"spottbillig", nil},
		{"Jetzt\nzuschlagen!", []string{"jetzt  zuschlagen"}},
		{"jetztzuschlagen", nil},
		{"Garantie: 100% Uptime", []string{"100%"}},
		{"kein ärger mehr", []string{"Ärger"}},
		{"Verärgert", nil},
		{"", nil},
	}
	c := NewChecker(phrases)
	for _, tc := range cases {
		got := c.Matches(tc.text)
		if strings.Join(got, "|") != strings.Join(tc.want, "|") {
			t.Errorf("%q: got %v, want %v", tc.text, got, tc.want)
		}
	}
	w := Check("Das ist billig", phrases)
	if len(w) != 1 || w[0].Code != WarningForbiddenPhrase || !strings.Contains(w[0].Message, "billig") {
		t.Fatalf("unexpected warnings %+v", w)
	}
	if w := Check("alles gut", phrases); w == nil || len(w) != 0 {
		t.Fatalf("expected empty slice, got %#v", w)
	}
	var nilChecker *Checker
	if nilChecker.Matches("x") != nil {
		t.Fatal("nil checker must match nothing")
	}
}

func TestRender(t *testing.T) {
	c := Config{
		Name:             "Example GmbH",
		Description:      "Wir hosten Dinge.",
		Language:         "de",
		Tone:             "freundlich",
		Address:          "du",
		Guidelines:       []string{"Kurz halten", " "},
		ForbiddenPhrases: []string{"billig"},
		DefaultHashtags:  []string{"Hosting", "#hosting", " #Cloud "},
		Products:         []Product{{Name: "Server", Description: "schnell", URL: "https://example.org/server"}},
		CTAs:             []string{"Jetzt testen"},
		Examples:         []Example{{Platform: "discord", Text: "Hallo!"}, {Text: ""}},
	}
	out := Render(c)
	for _, want := range []string{
		"## Markenstimme", "Example GmbH. Wir hosten Dinge.", "Tonalität: freundlich", "Du-Form",
		"- Kurz halten", "„billig“", "#Hosting #Cloud", "höchstens so viele wie dort angegeben", "- Server: schnell (Link: https://example.org/server)",
		"- Jetzt testen", "Beispiel 1 (discord):", "Hallo!",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("render misses %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "Beispiel 2") {
		t.Error("empty example rendered")
	}
	if got := Render(Config{}); got != "## Markenstimme\n" {
		t.Errorf("empty config render = %q", got)
	}
	if !strings.Contains(Render(Config{Address: "Sie"}), "Sie-Form") {
		t.Error("Sie-Form missing")
	}
}

func TestShippedBrandDocumentsDecode(t *testing.T) {
	for _, p := range []string{"config/brand.json", "examples/zenit-hosting/brand.json"} {
		b, err := fs.ReadFile(defaults.FS, p)
		if err != nil {
			t.Fatal(err)
		}
		dec := json.NewDecoder(strings.NewReader(string(b)))
		dec.DisallowUnknownFields()
		var c Config
		if err := dec.Decode(&c); err != nil {
			t.Fatalf("%s: %v", p, err)
		}
		if strings.TrimSpace(Render(c)) == "" {
			t.Fatalf("%s renders empty", p)
		}
	}
}

// Phrases match whitespace runs of any kind, including the non-breaking and
// narrow no-break spaces common in German text ("100 %", "z. B.").
func TestCheckUnicodeWhitespace(t *testing.T) {
	cases := []struct{ text, phrase string }{
		{"Garantiert 100 % sicher", "100 % sicher"},
		{"Garantiert 100 % sicher", "100 % sicher"},
		{"jetzt kaufen!", "jetzt kaufen"},
		{"jetzt  kaufen!", "jetzt kaufen"},
	}
	for _, c := range cases {
		if got := Check(c.text, []string{c.phrase}); len(got) != 1 {
			t.Errorf("Check(%q, %q) = %+v, want one warning", c.text, c.phrase, got)
		}
	}
}
