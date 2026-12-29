package pipeline

import (
	"encoding/json"
	"testing"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/media/card"
)

func TestParseCardSpecResult(t *testing.T) {
	// Structured JSON payload directly inside StoredResult.JSON.
	raw := json.RawMessage(`{"json":{"template":"discount","category":"RABATTE","badge":"Aufladebonus","headline":"Guthaben aufladen.","headlineAccent":"Bonus erhalten.","subline":"Nur bei Stripe-Aufladungen.","metricValue":"+20 %","metricLabel":"ab 50,00 €","highlights":["Nur Stripe","Ohne Code"],"cta":"Link in der Bio"}}`)
	spec, err := parseCardSpecResult(raw, card.TemplatePricing, "4:5")
	if err != nil {
		t.Fatalf("parseCardSpecResult(json): %v", err)
	}
	if spec.Template != card.TemplateDiscount || spec.Category != "RABATTE" || spec.MetricValue != "+20 %" || spec.AspectRatio != "4:5" {
		t.Fatalf("unexpected spec: %+v", spec)
	}

	// Fenced markdown JSON inside StoredResult.Text.
	fenced := json.RawMessage(`{"text":"Hier ist dein Entwurf:\n` + "```json" + `\n{\"template\":\"tip\",\"category\":\"MINECRAFT\",\"badge\":\"Anleitung\",\"headline\":\"Mods sicher testen.\",\"headlineAccent\":\"In vier Schritten.\",\"highlights\":[\"Backup anlegen\",\"Quellen prüfen\",\"Logs lesen\",\"Whitelist setzen\"],\"cta\":\"Guide im Wiki\"}\n` + "```" + `"}`)
	spec2, err := parseCardSpecResult(fenced, card.TemplateSpotlight, "4:5")
	if err != nil {
		t.Fatalf("parseCardSpecResult(fenced): %v", err)
	}
	if spec2.Template != card.TemplateTip || len(spec2.Highlights) != 4 || spec2.HeadlineAccent != "In vier Schritten." {
		t.Fatalf("unexpected fenced spec: %+v", spec2)
	}
}
