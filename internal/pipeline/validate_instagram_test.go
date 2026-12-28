package pipeline

import (
	"context"
	"testing"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/brand"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish/meta"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/settings"
)

type mediaConfigTestWrapper struct {
	Config
	media settings.MediaConfig
}

func (m mediaConfigTestWrapper) Media() settings.MediaConfig { return m.media }

type igTestConnector struct {
	*meta.Connector
	acc publish.Account
}

func (c igTestConnector) Validate(pc publish.PostContent) []publish.Issue {
	return c.Connector.ValidateFor(context.Background(), c.acc, pc)
}

func TestValidateInstagramPublicURLReadyFixesFalsePositive(t *testing.T) {
	ctx := context.Background()
	conn := meta.New(meta.Options{})
	igAcc := publish.Account{
		ID:       uuid.New(),
		Platform: domain.PlatformMeta,
		Settings: []byte(`{"target":"instagram","pageId":"123","instagramUserId":"456"}`),
	}
	svc := &Service{opts: Options{
		Config:   testConfig(),
		Registry: publish.NewRegistry(igTestConnector{Connector: conn, acc: igAcc}),
	}}

	draft := &domain.PlatformDraft{
		Platform: domain.PlatformMeta,
		Text:     "Neuer Changelog-Release online.",
		Media: mustMarshalMedia(t, []domain.MediaAttachment{
			{
				AssetID:  uuid.New(),
				Kind:     domain.MediaKindImage,
				MIMEType: "image/png",
				AltText:  "Changelog-Übersicht",
			},
		}),
	}

	// Verify underlying meta.ValidateFor requires PublicURL when missing.
	directIssues := conn.ValidateFor(ctx, igAcc, publish.PostContent{
		Text: draft.Text,
		Media: []publish.MediaAttachment{
			{Kind: "image", MIMEType: "image/png", AltText: "Changelog-Übersicht"},
		},
	})
	foundDirect := false
	for _, iss := range directIssues {
		if iss.Code == meta.IssueMediaInvalid {
			foundDirect = true
		}
	}
	if !foundDirect {
		t.Fatalf("expected direct meta.ValidateFor without PublicURL to report %s, got %+v", meta.IssueMediaInvalid, directIssues)
	}

	// With MediaPublicURLReady: true, ValidateWithOptions populates PublicURL and avoids false positive.
	var sawURL string
	_ = svc.ValidateWithOptions(ctx, draft, ValidateOptions{
		LocalOnly:           true,
		SkipStore:           true,
		MediaPublicURLReady: true,
		MediaURLFunc: func(a domain.MediaAttachment) string {
			sawURL = "https://cast.zenit-hosting.de/api/media/public/" + a.AssetID.String() + "?fmt=jpeg"
			return sawURL
		},
	})
	if sawURL == "" {
		t.Fatal("expected MediaURLFunc to be invoked for ready media attachment")
	}

	// Without MediaPublicURLReady, ValidateWithOptions emits IssueMediaInvalid for Instagram.
	wsOff := svc.ValidateWithOptions(ctx, draft, ValidateOptions{
		LocalOnly:           true,
		SkipStore:           true,
		MediaPublicURLReady: false,
	})
	foundOff := false
	for _, w := range wsOff {
		if w.Code == meta.IssueMediaInvalid {
			foundOff = true
		}
	}
	if !foundOff {
		t.Fatalf("expected %s with MediaPublicURLReady=false, got %+v", meta.IssueMediaInvalid, wsOff)
	}

	// Also verify default placeholder HTTPS URL works without MediaURLFunc.
	ws := svc.ValidateWithOptions(ctx, draft, ValidateOptions{
		LocalOnly:           true,
		SkipStore:           true,
		MediaPublicURLReady: true,
	})
	for _, w := range ws {
		if w.Code == meta.IssueMediaInvalid {
			t.Fatalf("expected no %s with MediaPublicURLReady=true, got %+v", meta.IssueMediaInvalid, ws)
		}
	}
	// Also verify Facebook Page validation does not emit false-positive invalid-media when MediaPublicURLReady=true.
	fbSvc := &Service{opts: Options{
		Config:   testConfig(),
		Registry: publish.NewRegistry(conn),
	}}
	fbWarnings := fbSvc.ValidateWithOptions(ctx, draft, ValidateOptions{
		LocalOnly:           true,
		SkipStore:           true,
		MediaPublicURLReady: true,
	})
	for _, w := range fbWarnings {
		if w.Code == meta.IssueMediaInvalid {
			t.Fatalf("expected no %s for Facebook Page with MediaPublicURLReady=true, got %+v", meta.IssueMediaInvalid, fbWarnings)
		}
	}
}

func TestEnrichBrandVisualStyleRespectsUseImportedStyle(t *testing.T) {
	bs := &domain.BrandStyleProfile{
		VisualStyle: "Flacher Dark-Tech-Stil mit #E11D48 Akzent",
	}

	offCfg := mediaConfigTestWrapper{
		Config: testConfig(),
		media: settings.MediaConfig{
			Defaults:   settings.MediaDefaultsConfig{BrandVisualStyle: "Basis-Stil"},
			Autopilot:  settings.MediaAutopilotConfig{UseImportedStyle: false},
			BrandStyle: bs,
		},
	}
	svcOff := &Service{opts: Options{Config: offCfg}}
	if got := svcOff.enrichBrandVisualStyle("", domain.MediaKindImage); got != "Basis-Stil" {
		t.Fatalf("expected imported style skipped when UseImportedStyle=false, got %q", got)
	}

	onCfg := mediaConfigTestWrapper{
		Config: testConfig(),
		media: settings.MediaConfig{
			Defaults:   settings.MediaDefaultsConfig{BrandVisualStyle: "Basis-Stil"},
			Autopilot:  settings.MediaAutopilotConfig{UseImportedStyle: true},
			BrandStyle: bs,
		},
	}
	svcOn := &Service{opts: Options{Config: onCfg}}
	if got := svcOn.enrichBrandVisualStyle("", domain.MediaKindImage); got == "Basis-Stil" {
		t.Fatalf("expected imported style merged when UseImportedStyle=true, got %q", got)
	}
}

type brandConfigTestWrapper struct {
	Config
	br brand.Config
}

func (b brandConfigTestWrapper) Brand() brand.Config { return b.br }

func TestValidateAppliesBrandStyleRules(t *testing.T) {
	base := testConfig()
	bc := base.Brand()
	bc.StyleRules = brand.StyleRules{
		ForbidEmojis: true,
		ForbidEmDash: true,
	}
	svc := &Service{opts: Options{Config: brandConfigTestWrapper{Config: base, br: bc}}}
	ws := svc.ValidateLocal(context.Background(), &domain.PlatformDraft{
		Platform: "mastodon",
		Text:     "Update live — jetzt ansehen 🚀",
	})
	var hasEmoji, hasDash bool
	for _, w := range ws {
		if w.Code == brand.WarningStyleEmoji {
			hasEmoji = true
		}
		if w.Code == brand.WarningStyleEmDash {
			hasDash = true
		}
	}
	if !hasEmoji || !hasDash {
		t.Fatalf("expected style-emoji and style-em-dash warnings, got %+v", ws)
	}
}
