package bluesky

import (
	"strings"
	"testing"
)

func TestGraphemeLen(t *testing.T) {
	tests := map[string]int{
		"":        0,
		"abc":     3,
		"äöü":     3,
		"é":      1, // e + combining acute
		"👍🏽":      1, // skin tone modifier
		"👨‍👩‍👧‍👦": 1, // ZWJ family
		"🇩🇪🇫🇷":    2, // two flags
		"🇩🇪🇫":     2, // flag + lone indicator
		"❤️":      1, // variation selector
		"1️⃣":     1, // keycap
		"🏴\U000E0067\U000E0062\U000E0065\U000E006E\U000E0067\U000E007F": 1, // England flag
		"\r\n": 1,
		"a\nb": 3,
		"한국어":  3,
		"한":  1, // conjoining jamo
	}
	for in, want := range tests {
		if got := GraphemeLen(in); got != want {
			t.Errorf("GraphemeLen(%q) = %d, want %d", in, got, want)
		}
	}
}

func facetText(text string, f Facet) string { return text[f.Index.ByteStart:f.Index.ByteEnd] }

func TestBuildRichTextLinksAndTags(t *testing.T) {
	in := "Grüße 👋 schau: https://example.com/a?b=1. #Zenit #2024 und #über_uns!\n\n#news"
	rt := BuildRichText(in, false)
	if rt.Text != in {
		t.Fatalf("text changed: %q", rt.Text)
	}
	want := []struct{ typ, text, val string }{
		{FeatureLink, "https://example.com/a?b=1", "https://example.com/a?b=1"},
		{FeatureTag, "#Zenit", "Zenit"},
		{FeatureTag, "#über_uns", "über_uns"},
		{FeatureTag, "#news", "news"},
	}
	if len(rt.Facets) != len(want) {
		t.Fatalf("facets %+v", rt.Facets)
	}
	for i, w := range want {
		f := rt.Facets[i]
		got := f.Features[0]
		val := got.URI
		if got.Type == FeatureTag {
			val = got.Tag
		}
		if got.Type != w.typ || facetText(rt.Text, f) != w.text || val != w.val {
			t.Errorf("facet %d = %+v (%q)", i, f, facetText(rt.Text, f))
		}
	}
	// Byte offsets, not rune offsets: "Grüße 👋 schau: " is 21 bytes.
	if rt.Facets[0].Index.ByteStart != len("Grüße 👋 schau: ") {
		t.Fatalf("byteStart %d", rt.Facets[0].Index.ByteStart)
	}
}

func TestBuildRichTextShortensLinks(t *testing.T) {
	long := "https://www.example.com/blog/2026/12/a-very-long-article-slug?utm_source=zenitcast"
	rt := BuildRichText("Neu: "+long+" #go", true)
	if !strings.HasPrefix(rt.Text, "Neu: www.example.com/blog/2026/1...") {
		t.Fatalf("text %q", rt.Text)
	}
	if len(rt.Facets) != 2 || rt.Facets[0].Features[0].URI != long || facetText(rt.Text, rt.Facets[0]) != "www.example.com/blog/2026/1..." {
		t.Fatalf("facets %+v", rt.Facets)
	}
	if facetText(rt.Text, rt.Facets[1]) != "#go" {
		t.Fatalf("tag facet %q", facetText(rt.Text, rt.Facets[1]))
	}
	if rt.Links[0] != long {
		t.Fatalf("links %v", rt.Links)
	}
	short := BuildRichText("https://ex.com/x", true)
	if short.Text != "ex.com/x" || short.Facets[0].Features[0].URI != "https://ex.com/x" {
		t.Fatalf("short %+v", short)
	}
}

func TestBuildRichTextEdgeCases(t *testing.T) {
	// Fragment inside a URL is not a hashtag; parenthesized links keep balance.
	rt := BuildRichText("(siehe https://en.wikipedia.org/wiki/Go_(language)#History) a#b #"+strings.Repeat("x", 65), false)
	if len(rt.Facets) != 1 || rt.Facets[0].Features[0].URI != "https://en.wikipedia.org/wiki/Go_(language)#History" {
		t.Fatalf("facets %+v", rt.Facets)
	}
	rt = BuildRichText("(https://ex.com/a)", false)
	if rt.Facets[0].Features[0].URI != "https://ex.com/a" {
		t.Fatalf("got %+v", rt.Facets)
	}
	if rt := BuildRichText("#️⃣ ok", false); len(rt.Facets) != 0 {
		t.Fatalf("keycap tagged: %+v", rt.Facets)
	}
	if rt := BuildRichText("full-width ＃タグ", false); len(rt.Facets) != 1 || rt.Facets[0].Features[0].Tag != "タグ" {
		t.Fatalf("full-width: %+v", rt.Facets)
	}
}
