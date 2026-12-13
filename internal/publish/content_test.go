package publish

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestRender(t *testing.T) {
	tests := []struct {
		name string
		in   PostContent
		want string
	}{
		{"plain", PostContent{Text: "  Hallo Welt  "}, "Hallo Welt"},
		{"append link", PostContent{Text: "Neu im Blog", LinkURL: "https://ex.com/a"}, "Neu im Blog\n\nhttps://ex.com/a"},
		{"placeholder", PostContent{Text: "Lies {{link}} jetzt", LinkURL: "https://ex.com/a"}, "Lies https://ex.com/a jetzt"},
		{"placeholder without link", PostContent{Text: "Lies {{link}} jetzt."}, "Lies jetzt."},
		{"placeholder at end without link", PostContent{Text: "Lies mehr: {{link}}"}, "Lies mehr:"},
		{"link already in text", PostContent{Text: "Siehe https://ex.com/a", LinkURL: "https://ex.com/a"}, "Siehe https://ex.com/a"},
		{"hashtags", PostContent{Text: "Text", Hashtags: []string{"go", "#Hosting", " ##go ", "", "web dev"}}, "Text\n\n#go #Hosting #webdev"},
		{"hashtag already in text", PostContent{Text: "Wir lieben #Go", Hashtags: []string{"go", "linux"}}, "Wir lieben #Go\n\n#linux"},
		{"link and hashtags", PostContent{Text: "Text", LinkURL: "https://ex.com", Hashtags: []string{"a"}}, "Text\n\nhttps://ex.com\n\n#a"},
		{"url fragment is no hashtag", PostContent{Text: "https://ex.com/#top", Hashtags: []string{"top"}}, "https://ex.com/#top\n\n#top"},
		{"empty", PostContent{}, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.in.Render(); got != tt.want {
				t.Fatalf("Render() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestCountLength(t *testing.T) {
	if n := CountLength("äöü😀", 0); n != 4 {
		t.Fatalf("runes: got %d", n)
	}
	long := "https://example.com/" + strings.Repeat("x", 100)
	if n := CountLength("Lies "+long, 23); n != 5+23 {
		t.Fatalf("link length: got %d", n)
	}
	if n := CountLength("Lies "+long, 0); n != 5+len(long) {
		t.Fatalf("literal link: got %d", n)
	}
	if n := CountLength("Hi @alice@example.social!", 23); n != len("Hi @alice!") {
		t.Fatalf("mention: got %d", n)
	}
	// Trailing punctuation and an unbalanced ")" are not part of the URL.
	if n := CountLength("Siehe https://example.com/x.", 23); n != len("Siehe .")+23 {
		t.Fatalf("trailing dot: got %d", n)
	}
	if n := CountLength("(https://example.com/x)", 23); n != 2+23 {
		t.Fatalf("closing paren: got %d", n)
	}
	if n := CountLength("https://en.wikipedia.org/wiki/Go_(Spiel)", 23); n != 23 {
		t.Fatalf("balanced paren: got %d", n)
	}
	if n := CountLength("mail me: bob@example.com", 23); n != len("mail me: bob@example.com") {
		t.Fatalf("email must count fully: got %d", n)
	}
	// With a link length (Mastodon) user-perceived characters count, like
	// Mastodon's StatusLengthValidator: a ZWJ family emoji and a decomposed
	// umlaut are one character each.
	if n := CountLength("\U0001F468\u200D\U0001F469\u200D\U0001F467\u200D\U0001F466 Gru\u0308\u0308\u00dfe", 23); n != 7 {
		t.Fatalf("graphemes: got %d", n)
	}
}

func TestValidateLength(t *testing.T) {
	caps := Capabilities{DisplayName: "X", MaxLength: 10}
	if is := ValidateLength("0123456789", caps); len(is) != 0 {
		t.Fatalf("unexpected issues %v", is)
	}
	is := ValidateLength("01234567890", caps)
	if len(is) != 1 || is[0].Code != IssueTooLong || !strings.Contains(is[0].Message, "um 1 Zeichen") {
		t.Fatalf("got %v", is)
	}
	if is := ValidateLength("", caps); len(is) != 1 || is[0].Code != IssueEmpty {
		t.Fatalf("got %v", is)
	}
}

func TestDraftMediaParseEncodeAndPostContentHelpers(t *testing.T) {
	// Empty, null and empty object parse to zero DraftMedia.
	for _, raw := range []json.RawMessage{nil, json.RawMessage(``), json.RawMessage(`null`), json.RawMessage(`{}`), json.RawMessage(`[]`)} {
		dm, err := ParseDraftMedia(raw)
		if err != nil {
			t.Fatalf("ParseDraftMedia(%s): %v", raw, err)
		}
		if dm.AspectRatio != "" || !dm.Prompts.IsZero() || len(dm.Assets) != 0 || len(dm.Errors) != 0 {
			t.Fatalf("expected zero DraftMedia for %s, got %+v", raw, dm)
		}
	}

	// Legacy JSON array is accepted and wrapped into DraftMedia.Assets.
	legacy := json.RawMessage(`[{"id":"a1","kind":"image","mimeType":"image/png","url":"/api/media/assets/a1"}]`)
	dm, err := ParseDraftMedia(legacy)
	if err != nil {
		t.Fatalf("legacy ParseDraftMedia: %v", err)
	}
	if len(dm.Assets) != 1 || dm.Assets[0].ID != "a1" || dm.Assets[0].Kind != MediaKindImage {
		t.Fatalf("legacy assets = %+v", dm.Assets)
	}

	// Invalid JSON returns an error.
	if _, err := ParseDraftMedia(json.RawMessage(`{broken`)); err == nil {
		t.Fatal("expected error for invalid JSON")
	}

	// Full DraftMedia round-trip + ReadyAssets filtering.
	orig := DraftMedia{
		AspectRatio: "9:16",
		Prompts: MediaPrompts{
			ImagePrompt:     "Neon server room",
			VideoPrompt:     "Slow pan across racks",
			VoiceoverScript: "Willkommen bei ZenitCast.",
			AspectRatio:     "9:16",
		},
		Assets: []MediaAttachment{
			{ID: "img-1", Kind: MediaKindImage, MimeType: "image/png", SizeBytes: 1024, URL: "/api/media/assets/img-1", AspectRatio: "9:16", ProviderID: "openart", Status: MediaStatusReady, CreatedAt: "2026-12-12T12:00:00Z"},
			{ID: "vid-1", Kind: MediaKindVideo, MimeType: "video/mp4", URL: "/api/media/assets/vid-1", Status: MediaStatusFailed, Error: "timeout"},
			{ID: "aud-1", Kind: MediaKindAudio, MimeType: "audio/mpeg", URL: "/api/media/assets/aud-1", ProviderID: "elevenlabs"},
		},
		Errors: []MediaError{
			{Kind: MediaKindVideo, ProviderID: "openart", Message: "timeout", At: "2026-12-12T12:00:01Z"},
		},
	}
	encoded, err := EncodeDraftMedia(orig)
	if err != nil {
		t.Fatalf("EncodeDraftMedia: %v", err)
	}
	parsed, err := ParseDraftMedia(encoded)
	if err != nil {
		t.Fatalf("ParseDraftMedia(encoded): %v", err)
	}
	if parsed.AspectRatio != "9:16" || parsed.Prompts.VoiceoverScript != "Willkommen bei ZenitCast." || len(parsed.Assets) != 3 || len(parsed.Errors) != 1 {
		t.Fatalf("round-trip mismatch: %+v", parsed)
	}

	ready := parsed.ReadyAssets()
	if len(ready) != 2 || ready[0].ID != "img-1" || ready[1].ID != "aud-1" {
		t.Fatalf("ReadyAssets = %+v, want img-1 and aud-1", ready)
	}

	// PostContent media helpers.
	pc := PostContent{Text: "Hallo", Media: ready}
	if !pc.HasMedia() {
		t.Fatal("expected HasMedia() == true")
	}
	if imgs := pc.MediaByKind("IMAGE"); len(imgs) != 1 || imgs[0].ID != "img-1" {
		t.Fatalf("MediaByKind(IMAGE) = %+v", imgs)
	}
	if auds := pc.MediaByKind(MediaKindAudio); len(auds) != 1 || auds[0].ID != "aud-1" {
		t.Fatalf("MediaByKind(audio) = %+v", auds)
	}
	if vids := pc.MediaByKind(MediaKindVideo); len(vids) != 0 {
		t.Fatalf("MediaByKind(video) = %+v, want empty", vids)
	}
	if (PostContent{Text: "ohne"}).HasMedia() {
		t.Fatal("expected HasMedia() == false")
	}

	// Empty prompts are omitted from JSON via omitzero.
	encEmpty, err := EncodeDraftMedia(DraftMedia{AspectRatio: "16:9"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encEmpty), `"prompts"`) {
		t.Fatalf("expected empty prompts omitted, got %s", encEmpty)
	}
}
