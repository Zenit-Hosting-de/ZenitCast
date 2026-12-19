package pipeline

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish/publishtest"
)

type mediaValidatingConnector struct {
	*publishtest.Fake
	sawMedia []publish.MediaAttachment
	caps     publish.MediaCapabilities
}

func (c *mediaValidatingConnector) Validate(pc publish.PostContent) []publish.Issue {
	c.sawMedia = append([]publish.MediaAttachment(nil), pc.Media...)
	issues := c.Fake.Validate(pc)
	return append(issues, publish.ValidateMedia(pc.Media, c.caps)...)
}

func mustMarshalMedia(t *testing.T, atts []domain.MediaAttachment) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(atts)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestValidateMediaAltTextAndConnectorForwarding(t *testing.T) {
	ctx := context.Background()
	conn := &mediaValidatingConnector{
		Fake: publishtest.New("mastodon"),
		caps: publish.MediaCapabilities{
			MaxItems: 1,
			Kinds:    []string{"image", "video"},
		},
	}
	svc := &Service{opts: Options{Config: testConfig(), Registry: publish.NewRegistry(conn)}}

	// 1. Missing alt text on image and video emits one warning each.
	d := &domain.PlatformDraft{
		Platform: "mastodon",
		Text:     "Post with media",
		Media: mustMarshalMedia(t, []domain.MediaAttachment{
			{AssetID: uuid.New(), Kind: domain.MediaKindImage, MIMEType: "image/png", AltText: "   "},
			{AssetID: uuid.New(), Kind: domain.MediaKindVideo, MIMEType: "video/mp4", AltText: ""},
		}),
	}
	ws := svc.ValidateLocal(ctx, d)
	altWarnings := 0
	tooManyMedia := false
	for _, w := range ws {
		switch w.Code {
		case WarningMissingAltText:
			altWarnings++
		case publish.IssueTooManyMedia:
			tooManyMedia = true
		}
	}
	if altWarnings != 2 {
		t.Fatalf("missing-alt-text count = %d, want 2 (warnings=%+v)", altWarnings, ws)
	}
	if !tooManyMedia {
		t.Fatalf("expected connector media limit warning %s, got %+v", publish.IssueTooManyMedia, ws)
	}
	if len(conn.sawMedia) != 2 || conn.sawMedia[0].Kind != "image" || conn.sawMedia[1].Kind != "video" {
		t.Fatalf("connector saw unexpected media: %+v", conn.sawMedia)
	}

	// 2. Audio without alt text emits NO missing-alt-text warning (and forwards unsupported kind).
	conn.sawMedia = nil
	audioDraft := &domain.PlatformDraft{
		Platform: "mastodon",
		Text:     "Post with audio",
		Media: mustMarshalMedia(t, []domain.MediaAttachment{
			{AssetID: uuid.New(), Kind: domain.MediaKindAudio, MIMEType: "audio/wav", AltText: ""},
		}),
	}
	ws = svc.ValidateLocal(ctx, audioDraft)
	unsupported := false
	for _, w := range ws {
		if w.Code == WarningMissingAltText {
			t.Fatalf("audio without alt text must not emit %s: %+v", WarningMissingAltText, ws)
		}
		if w.Code == publish.IssueMediaUnsupported {
			unsupported = true
		}
	}
	if !unsupported {
		t.Fatalf("expected %s for audio on image/video connector, got %+v", publish.IssueMediaUnsupported, ws)
	}

	// 3. Valid image attachment with alt text emits zero warnings.
	validDraft := &domain.PlatformDraft{
		Platform: "mastodon",
		Text:     "Post with valid image",
		Media: mustMarshalMedia(t, []domain.MediaAttachment{
			{AssetID: uuid.New(), Kind: domain.MediaKindImage, MIMEType: "image/png", AltText: "A blue lighthouse"},
		}),
	}
	if ws := svc.ValidateLocal(ctx, validDraft); len(ws) != 0 {
		t.Fatalf("expected no warnings for valid media draft, got %+v", ws)
	}
}

func TestValidateMissingAltTextEdgeCases(t *testing.T) {
	ctx := context.Background()
	svcNoRegistry := &Service{opts: Options{Config: testConfig()}}

	t.Run("emits distinct German warnings per attachment without connector", func(t *testing.T) {
		d := &domain.PlatformDraft{
			Platform: "mastodon",
			Text:     "Post mit zwei Bildern und Video",
			Media: mustMarshalMedia(t, []domain.MediaAttachment{
				{AssetID: uuid.New(), Kind: domain.MediaKindImage, MIMEType: "image/png", AltText: ""},
				{AssetID: uuid.New(), Kind: domain.MediaKindImage, MIMEType: "image/jpeg", AltText: "   "},
				{AssetID: uuid.New(), Kind: domain.MediaKindVideo, MIMEType: "video/mp4", AltText: "\t\n"},
				{AssetID: uuid.New(), Kind: domain.MediaKindImage, MIMEType: "image/png", AltText: "Serverraum bei Nacht"},
			}),
		}
		ws := svcNoRegistry.ValidateLocal(ctx, d)
		var alt []domain.Warning
		for _, w := range ws {
			if w.Code == WarningMissingAltText {
				alt = append(alt, w)
			}
		}
		if len(alt) != 3 {
			t.Fatalf("missing-alt-text warnings = %d, want 3 (%+v)", len(alt), ws)
		}
		if !strings.Contains(alt[0].Message, "Bild") || !strings.Contains(alt[0].Message, "#1") || !strings.Contains(alt[0].Message, "Alt-Text") {
			t.Errorf("unexpected first warning message: %q", alt[0].Message)
		}
		if !strings.Contains(alt[1].Message, "Bild") || !strings.Contains(alt[1].Message, "#2") {
			t.Errorf("unexpected second warning message: %q", alt[1].Message)
		}
		if !strings.Contains(alt[2].Message, "Video") || !strings.Contains(alt[2].Message, "#3") {
			t.Errorf("unexpected third warning message: %q", alt[2].Message)
		}
	})

	t.Run("malformed media JSON does not panic or emit alt-text warning", func(t *testing.T) {
		d := &domain.PlatformDraft{
			Platform: "mastodon",
			Text:     "Post mit kaputtem JSON",
			Media:    json.RawMessage(`{invalid`),
		}
		ws := svcNoRegistry.ValidateLocal(ctx, d)
		for _, w := range ws {
			if w.Code == WarningMissingAltText {
				t.Fatalf("malformed media must not emit %s: %+v", WarningMissingAltText, ws)
			}
		}
	})
}
