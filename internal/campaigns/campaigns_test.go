package campaigns

import (
	"encoding/json"
	"testing"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
)

func TestTemplatesCatalog(t *testing.T) {
	list := Templates()
	if len(list) != 5 {
		t.Fatalf("len(Templates) = %d, want 5", len(list))
	}
	want := []struct {
		id         string
		name       string
		slugPrefix string
		category   string
	}{
		{TemplateGameServerLaunch, "GameServer-Launch", "gameserver-launch", "launch"},
		{TemplatePromoRabatt, "Promo/Rabatt", "promo", "promo"},
		{TemplateFeatureRelease, "Feature-Release", "release", "release"},
		{TemplateTechTipp, "Tech-Tipp", "tech-tipp", "education"},
		{TemplateStatusUptimeHighlight, "Status/Uptime-Highlight", "uptime", "status"},
	}
	for i, w := range want {
		got := list[i]
		if got.ID != w.id || got.Name != w.name || got.SlugPrefix != w.slugPrefix || got.Category != w.category {
			t.Errorf("template[%d] = %+v, want %+v", i, got, w)
		}
		if got.Description == "" || got.DefaultDurationDays <= 0 || got.PromptHints == "" {
			t.Errorf("template %s has empty metadata: %+v", got.ID, got)
		}
		if len(got.RecommendedPlatforms) == 0 || len(got.Hashtags) == 0 || len(got.MatchTags) == 0 {
			t.Errorf("template %s has empty slices: %+v", got.ID, got)
		}
		if !IsValidSlug(got.SlugPrefix) {
			t.Errorf("template %s slugPrefix %q is not a valid slug", got.ID, got.SlugPrefix)
		}
	}

	// Returned slices are defensive copies.
	list[0].Hashtags[0] = "MUTATED"
	tpl, ok := GetTemplate(TemplateGameServerLaunch)
	if !ok || tpl.Hashtags[0] == "MUTATED" {
		t.Fatalf("GetTemplate returned mutated slice: %+v", tpl)
	}
	if _, ok := GetTemplate("non-existent"); ok {
		t.Fatal("unknown template should not exist")
	}
}

func TestMatchItemDeterministicAllTemplates(t *testing.T) {
	cases := []struct {
		name      string
		item      domain.SourceItem
		wantTplID string
		wantMatch bool
	}{
		{
			name: "gameserver launch via tags and title",
			item: domain.SourceItem{
				ID:       uuid.New(),
				SourceID: uuid.New(),
				Title:    "Neue Minecraft & Palworld GameServer auf Ryzen 9950X",
				Summary:  "Sofort startklar mit DDoS-Schutz.",
				Raw:      json.RawMessage(`{"tags":["gameserver","launch"]}`),
			},
			wantTplID: TemplateGameServerLaunch,
			wantMatch: true,
		},
		{
			name: "promo via RSS categories",
			item: domain.SourceItem{
				ID:       uuid.New(),
				SourceID: uuid.New(),
				Title:    "Herbst-Aktion: 25% Rabatt auf alle VPS-Pakete",
				Summary:  "Nur diese Woche mit Gutschein ZENIT25 sparen.",
				Raw:      json.RawMessage(`{"categories":["Promo","Rabatt"]}`),
			},
			wantTplID: TemplatePromoRabatt,
			wantMatch: true,
		},
		{
			name: "feature release via title and body",
			item: domain.SourceItem{
				ID:       uuid.New(),
				SourceID: uuid.New(),
				Title:    "Cloud-Panel Release v3.2 mit neuer Backup-API",
				Content:  "Das neue Update bringt sofortige Snapshots im Changelog.",
			},
			wantTplID: TemplateFeatureRelease,
			wantMatch: true,
		},
		{
			name: "tech tipp via tutorial keywords",
			item: domain.SourceItem{
				ID:       uuid.New(),
				SourceID: uuid.New(),
				Title:    "Linux Security Guide: Docker Container richtig absichern",
				Summary:  "Praxis-Tipp für mehr Sicherheit und Performance.",
			},
			wantTplID: TemplateTechTipp,
			wantMatch: true,
		},
		{
			name: "status uptime highlight",
			item: domain.SourceItem{
				ID:       uuid.New(),
				SourceID: uuid.New(),
				Title:    "99,99% Uptime im Rechenzentrum Frankfurt",
				Summary:  "Unser SLA und die DDoS-Abwehr im Monatsrückblick.",
				Raw:      json.RawMessage(`{"tags":["uptime","status"]}`),
			},
			wantTplID: TemplateStatusUptimeHighlight,
			wantMatch: true,
		},
		{
			name: "unrelated generic item yields no suggestion",
			item: domain.SourceItem{
				ID:       uuid.New(),
				SourceID: uuid.New(),
				Title:    "Willkommen beim Team-Kaffee",
				Summary:  "Heute gibt es frische Brötchen in der Küche.",
			},
			wantMatch: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sug, ok := SuggestFromItem(tc.item)
			if ok != tc.wantMatch {
				t.Fatalf("SuggestFromItem ok = %v, want %v (sug=%+v)", ok, tc.wantMatch, sug)
			}
			if !tc.wantMatch {
				return
			}
			if sug.TemplateID != tc.wantTplID {
				t.Fatalf("templateId = %q, want %q (reason: %s)", sug.TemplateID, tc.wantTplID, sug.Reason)
			}
			if sug.Status != domain.SuggestionPending {
				t.Fatalf("status = %q, want PENDING", sug.Status)
			}
			if !IsValidSlug(sug.SuggestedSlug) {
				t.Fatalf("invalid suggestedSlug %q", sug.SuggestedSlug)
			}
			if sug.SuggestedName == "" || sug.Reason == "" || sug.Description == "" {
				t.Fatalf("missing fields on suggestion: %+v", sug)
			}
			// Verify determinism across repeated runs.
			sug2, ok2 := SuggestFromItem(tc.item)
			if !ok2 || sug2.TemplateID != sug.TemplateID || sug2.SuggestedSlug != sug.SuggestedSlug || sug2.Reason != sug.Reason {
				t.Fatalf("non-deterministic match: %+v vs %+v", sug, sug2)
			}
		})
	}
}

func TestSlugHelpers(t *testing.T) {
	if got := BuildSlug("promo", "Frühjahrs-Aktion: 30% für größte Server!"); !IsValidSlug(got) || got != "promo-fruehjahrs-aktion-30-fuer-groesste-server" {
		t.Fatalf("BuildSlug = %q", got)
	}
	if got := BuildSlug("gameserver-launch", "GameServer-Launch Minecraft 1.21"); got != "gameserver-launch-minecraft-1-21" {
		t.Fatalf("BuildSlug deduplicated prefix = %q", got)
	}
	longTitle := "Sehr langer Kampagnentitel mit vielen Wörtern für maximale Längenbegrenzung über vierundsechzig Zeichen hinaus"
	slug := BuildSlug("release", longTitle)
	if len(slug) > MaxSlugLength || !IsValidSlug(slug) {
		t.Fatalf("long BuildSlug invalid: len=%d slug=%q", len(slug), slug)
	}
	suffixed := WithSlugSuffix(slug, 12)
	if len(suffixed) > MaxSlugLength || !IsValidSlug(suffixed) {
		t.Fatalf("WithSlugSuffix invalid: len=%d slug=%q", len(suffixed), suffixed)
	}
}
