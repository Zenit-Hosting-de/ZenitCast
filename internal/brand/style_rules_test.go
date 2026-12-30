package brand

import (
	"encoding/json"
	"io/fs"
	"reflect"
	"strings"
	"testing"

	"github.com/Zenit-Hosting-de/ZenitCast/defaults"
)

func TestHasEmoji(t *testing.T) {
	yes := []string{
		"Update ist live 🎮",
		"🚀 Release",
		"Check ✅",
		"Warning ⚠️",
		"Flag 🇩🇪",
		"Keycap 1️⃣",
	}
	for _, s := range yes {
		if !HasEmoji(s) {
			t.Errorf("HasEmoji(%q) = false, want true", s)
		}
	}
	no := []string{
		"ab 1,98\u00a0€ im Monat",
		"„du“ statt „Sie“",
		"Standort Nürnberg – 2 bis 3 Uhr",
		"Satz — Test",
		"© 2026 Zenit Hosting • § 1 • 100 % • 20 °C",
		"Minecraft, Rust, ARK",
	}
	for _, s := range no {
		if HasEmoji(s) {
			t.Errorf("HasEmoji(%q) = true, want false", s)
		}
	}
}

func TestHasEmDash(t *testing.T) {
	yes := []string{
		"Konfigurieren — fertig",
		"Server starten – ohne Wartezeit",
		"Eins\u00a0–\u00a0zwei",
	}
	for _, s := range yes {
		if !HasEmDash(s) {
			t.Errorf("HasEmDash(%q) = false, want true", s)
		}
	}
	no := []string{
		"2026–2027",
		"Mo–Fr von 09:00 bis 18:00 Uhr",
		"Plattform- und Changelog-Updates",
		"Alles in einem Satz, ruhig formuliert.",
	}
	for _, s := range no {
		if HasEmDash(s) {
			t.Errorf("HasEmDash(%q) = true, want false", s)
		}
	}
}

func TestFindAllCapsLabels(t *testing.T) {
	cases := []struct {
		text string
		want []string
	}{
		{"NEU: Modpacks im Webinterface", []string{"NEU:"}},
		{"UPDATE: Version 1.21.4 ist live", []string{"UPDATE:"}},
		{"JETZT SERVER MIETEN", []string{"JETZT", "SERVER", "MIETEN"}},
		{"CPU, RAM, NVMe, DDoS, SSL, FTP, SFTP, SSH, FAQ, API, DNS", nil},
		{"CEST, CET, RGB:, SRV:, TTS:, SFX:", nil},
		{"ÜBER: neue Tarife und ÄNDERUNG:", []string{"ÜBER:", "ÄNDERUNG:"}},
		{"GROẞE AKTION", []string{"GROẞE", "AKTION"}},
		{"https://zenit-hosting.de/AKTION {{LINK}} #UPDATE", nil},
		{"Normale Groß- und Kleinschreibung für dein Projekt.", nil},
		{"1 Gbit/s, 100 %, NVME-Speicher, DDR5 ECC, EUR", nil},
	}
	for _, tc := range cases {
		got := FindAllCapsLabels(tc.text)
		if !reflect.DeepEqual(got, tc.want) {
			t.Errorf("FindAllCapsLabels(%q) = %v, want %v", tc.text, got, tc.want)
		}
	}
}

func TestFindNonGermanNumberFormats(t *testing.T) {
	cases := []struct {
		text string
		want []string
	}{
		{"ab 1.98 € im Monat", []string{"1.98 €"}},
		{"Verfügbarkeit 99.9 %", []string{"99.9 %"}},
		{"Takt bis 4.5 GHz", []string{"4.5 GHz"}},
		{"1.5 GiB Speicher und 2.5 Gbit Anbindung", []string{"1.5 GiB", "2.5 Gbit"}},
		{"Spare 20% auf deinen Server", []string{"20%"}},
		{"Nur 1,98€ monatlich", []string{"1,98€"}},
		{"ab 1,98\u00a0€ im Monat, 100\u00a0%, 1 Gbit/s", nil},
		{"Version v1.21.4 am 18.09.2026 um 15:55 Uhr", nil},
		{"https://zenit-hosting.de/preis?x=1.98%20EUR", nil},
		{"1.000 € Budget", nil},
	}
	for _, tc := range cases {
		got := FindNonGermanNumberFormats(tc.text)
		if !reflect.DeepEqual(got, tc.want) {
			t.Errorf("FindNonGermanNumberFormats(%q) = %v, want %v", tc.text, got, tc.want)
		}
	}
}

func TestCheckStyleRules(t *testing.T) {
	all := StyleRules{
		ForbidEmojis:              true,
		ForbidEmDash:              true,
		ForbidAllCapsLabels:       true,
		RequireGermanNumberFormat: true,
	}
	if got := CheckStyleRules("Gameserver ab 1,98\u00a0€ im Monat mit 1 Gbit/s.", all); got == nil || len(got) != 0 {
		t.Fatalf("clean text produced warnings: %+v", got)
	}
	got := CheckStyleRules("NEU: Jetzt starten — ab 1.98€ 🎮", all)
	codes := make([]string, 0, len(got))
	for _, w := range got {
		codes = append(codes, w.Code)
	}
	wantCodes := []string{
		WarningStyleEmoji,
		WarningStyleEmDash,
		WarningStyleAllCapsLabel,
		WarningStyleNumberFormat,
	}
	if !reflect.DeepEqual(codes, wantCodes) {
		t.Fatalf("warning codes = %v, want %v", codes, wantCodes)
	}
	if disabled := CheckStyleRules("NEU: — 1.98€ 🎮", StyleRules{}); len(disabled) != 0 {
		t.Fatalf("disabled rules must not emit warnings, got %+v", disabled)
	}
}

func TestZenitHostingBrandExampleCompliance(t *testing.T) {
	b, err := fs.ReadFile(defaults.FS, "examples/zenit-hosting/brand.json")
	if err != nil {
		t.Fatal(err)
	}
	var c Config
	dec := json.NewDecoder(strings.NewReader(string(b)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&c); err != nil {
		t.Fatalf("decode zenit-hosting brand.json: %v", err)
	}
	if !c.StyleRules.ForbidEmojis || !c.StyleRules.ForbidEmDash || !c.StyleRules.ForbidAllCapsLabels || !c.StyleRules.RequireGermanNumberFormat {
		t.Fatalf("expected all Zenit styleRules enabled, got %+v", c.StyleRules)
	}
	if len(c.ContentPillars) != 6 {
		t.Fatalf("expected 6 contentPillars, got %d", len(c.ContentPillars))
	}
	byID := map[string]ContentPillar{}
	for _, p := range c.ContentPillars {
		byID[p.ID] = p
		if !p.IsEnabled() {
			t.Errorf("pillar %q should be enabled", p.ID)
		}
		if p.Weight() < 1 {
			t.Errorf("pillar %q has invalid weight %d", p.ID, p.CadenceWeight)
		}
	}
	if p := byID["changelog"]; p.PreferredMediaProvider != PillarMediaSocialCard || p.PreferredCardTemplate != "changelog" {
		t.Errorf("unexpected changelog pillar: %+v", p)
	}
	if p := byID["hardware"]; p.PreferredMediaProvider != PillarMediaSocialCard || p.PreferredCardTemplate != "hardware" {
		t.Errorf("unexpected hardware pillar: %+v", p)
	}
	if p := byID["events"]; p.PreferredMediaProvider != PillarMediaSocialCard || p.PreferredCardTemplate != "event" || p.RequireLiveContextTag != "event" {
		t.Errorf("unexpected events pillar: %+v", p)
	}
	if p := byID["guides"]; p.PreferredMediaProvider != PillarMediaAI || p.PreferredCardTemplate != "tip" {
		t.Errorf("unexpected guides pillar: %+v", p)
	}
	if p := byID["promo"]; p.PreferredMediaProvider != PillarMediaSocialCard || p.PreferredCardTemplate != "discount" || p.RequireLiveContextTag != "promo" {
		t.Errorf("unexpected promo pillar: %+v", p)
	}
	if p := byID["community"]; p.PreferredMediaProvider != PillarMediaSocialCard || p.PreferredCardTemplate != "spotlight" {
		t.Errorf("unexpected community pillar: %+v", p)
	}

	// Examples, guidelines, descriptions and CTAs must pass Zenit's own style rules.
	for i, ex := range c.Examples {
		if w := CheckStyleRules(ex.Text, c.StyleRules); len(w) > 0 {
			t.Errorf("example %d violates styleRules: %+v", i, w)
		}
	}
	for i, g := range c.Guidelines {
		if w := CheckStyleRules(g, c.StyleRules); len(w) > 0 {
			t.Errorf("guideline %d violates styleRules: %+v", i, w)
		}
	}
	for i, cta := range c.CTAs {
		if w := CheckStyleRules(cta, c.StyleRules); len(w) > 0 {
			t.Errorf("cta %d violates styleRules: %+v", i, w)
		}
	}
	rendered := Render(c)
	if !strings.Contains(rendered, "Formale Stilregeln:") {
		t.Fatalf("expected Render to include style rules hint:\n%s", rendered)
	}
}
