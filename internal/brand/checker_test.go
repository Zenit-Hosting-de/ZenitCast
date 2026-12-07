package brand

import (
	"reflect"
	"testing"
)

func TestConfigCheckerPhrases(t *testing.T) {
	tests := []struct {
		name    string
		phrases []string
		text    string
		want    []string
	}{
		{"no phrases", nil, "alles erlaubt", nil},
		{"blank phrases ignored", []string{"", "  ", "\t"}, "alles erlaubt", nil},
		// Regression: a phrase of invisible format characters only is empty
		// after normalisation and must not match every text.
		{"invisible-only phrases ignored", []string{"\u200b", "\u00ad", "\u2060 \ufeff"}, "alles erlaubt", nil},
		{"invisible-only phrase does not hide others", []string{"\u200b", "Gratis"}, "gratis", []string{"Gratis"}},
		{"case-insensitive duplicates reported once", []string{"Gratis", "gratis", " GRATIS "}, "Jetzt GRATIS testen", []string{"Gratis"}},
		{"configuration order", []string{"zweitens", "erstens"}, "erstens und zweitens", []string{"zweitens", "erstens"}},
		{"phrase with trimmed spaces", []string{"  bester Preis  "}, "Der beste Preis", nil},
		{"multi-word across line break", []string{"bester Preis"}, "unser bester\n  Preis", []string{"bester Preis"}},
		{"umlaut word boundary", []string{"Ö"}, "Öl", nil},
		{"sharp s is not case-folded to SS", []string{"größte"}, "Die GRÖSSTE", nil},
		{"punctuation phrase without boundary", []string{"100%"}, "Wir sind 100%ig sicher", []string{"100%"}},
		{"punctuation phrase keeps word boundary on word side", []string{"100%"}, "zu100% sicher", nil},
		{"regex metacharacters are literal", []string{"a.b"}, "axb a+b", nil},
		{"regex metacharacters match literally", []string{"(beta)"}, "Version (Beta) ist da", []string{"(beta)"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := Config{ForbiddenPhrases: tt.phrases}.Checker()
			got := c.Matches(tt.text)
			if !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("Matches(%q) = %q, want %q", tt.text, got, tt.want)
			}
			if w := c.Check(tt.text); w == nil || len(w) != len(tt.want) {
				t.Fatalf("Check = %v, want %d warnings (non-nil)", w, len(tt.want))
			}
		})
	}
	var nilChecker *Checker
	if nilChecker.Matches("x") != nil || len(nilChecker.Check("x")) != 0 {
		t.Fatal("nil checker matched")
	}
}
