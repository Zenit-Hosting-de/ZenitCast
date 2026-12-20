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

func TestBuildRichTextUnicodeWhitespaceAndPunctuation(t *testing.T) {
	in := "Grüße\u00A0aus\u00A0München:\u00A0„https://müller.de/straße/über“\u00A0und\u00A0#Größe!\u3000#ÄÖÜß…"
	rt := BuildRichText(in, false)
	want := []struct{ typ, text, val string }{
		{FeatureLink, "https://müller.de/straße/über", "https://müller.de/straße/über"},
		{FeatureTag, "#Größe", "Größe"},
		{FeatureTag, "#ÄÖÜß", "ÄÖÜß"},
	}
	if len(rt.Facets) != len(want) {
		t.Fatalf("facets = %+v", rt.Facets)
	}
	for i, w := range want {
		f := rt.Facets[i]
		got := facetText(rt.Text, f)
		val := f.Features[0].URI
		if f.Features[0].Type == FeatureTag {
			val = f.Features[0].Tag
		}
		if f.Features[0].Type != w.typ || got != w.text || val != w.val {
			t.Errorf("facet %d = %+v (%q), want %+v", i, f, got, w)
		}
	}
	// Trailing ellipsis and German/English closing quotes are stripped from links.
	for _, tc := range []struct{ in, want string }{
		{"https://example.com/a…", "https://example.com/a"},
		{"“https://example.com/b”", "https://example.com/b"},
		{"«https://example.com/c»", "https://example.com/c"},
		{"'https://example.com/d’", "https://example.com/d"},
	} {
		rt := BuildRichText(tc.in, false)
		if len(rt.Facets) != 1 || rt.Facets[0].Features[0].URI != tc.want {
			t.Errorf("link %q: facets = %+v, want %q", tc.in, rt.Facets, tc.want)
		}
	}
}

func TestBuildRichTextByteOffsetsWithEmojisAndUmlauts(t *testing.T) {
	prefix := "👨‍👩‍👧‍👦🇩🇪👍🏽 Grüße für Größe! "
	long := "https://example.com/pfad/für/e\u0301-über-einen-sehr-langen-artikel"
	mid := " 👩‍💻 #Überprüfung "
	tail := "#🚀rakete"
	in := prefix + long + mid + tail

	for _, shorten := range []bool{false, true} {
		rt := BuildRichText(in, shorten)
		if len(rt.Facets) != 3 {
			t.Fatalf("shorten=%v facets=%+v", shorten, rt.Facets)
		}
		wantLinkText := long
		if shorten {
			wantLinkText = ShortenLink(long)
		}
		if got := facetText(rt.Text, rt.Facets[0]); got != wantLinkText {
			t.Errorf("shorten=%v link text = %q, want %q", shorten, got, wantLinkText)
		}
		if rt.Facets[0].Index.ByteStart != len(prefix) {
			t.Errorf("shorten=%v link byteStart = %d, want %d", shorten, rt.Facets[0].Index.ByteStart, len(prefix))
		}
		if rt.Facets[0].Features[0].URI != long {
			t.Errorf("shorten=%v link uri = %q, want %q", shorten, rt.Facets[0].Features[0].URI, long)
		}
		if got := facetText(rt.Text, rt.Facets[1]); got != "#Überprüfung" || rt.Facets[1].Features[0].Tag != "Überprüfung" {
			t.Errorf("shorten=%v tag1 = %q (%+v)", shorten, got, rt.Facets[1])
		}
		if got := facetText(rt.Text, rt.Facets[2]); got != "#🚀rakete" || rt.Facets[2].Features[0].Tag != "🚀rakete" {
			t.Errorf("shorten=%v tag2 = %q (%+v)", shorten, got, rt.Facets[2])
		}
	}
}

func TestShortenLinkGraphemeClusters(t *testing.T) {
	// 30 graphemes (29 ASCII + 1 decomposed é = 31 runes): must NOT be shortened.
	exact := "https://ex.com/" + strings.Repeat("a", 14) + "e\u0301" + strings.Repeat("b", 7)
	if got := ShortenLink(exact); strings.HasSuffix(got, "...") {
		t.Fatalf("30-grapheme link was shortened: %q (graphemes=%d)", got, GraphemeLen(got))
	}
	// 31+ graphemes with combining mark right at cut boundary 27: must not split e\u0301.
	withCombining := "https://ex.com/" + strings.Repeat("a", 19) + "e\u0301" + strings.Repeat("z", 10)
	got := ShortenLink(withCombining)
	want := "ex.com/" + strings.Repeat("a", 19) + "e\u0301..."
	if got != want {
		t.Fatalf("ShortenLink combining = %q, want %q", got, want)
	}
	// ZWJ family emoji at position 27 stays intact.
	withZWJ := "https://ex.com/" + strings.Repeat("a", 19) + "👨‍👩‍👧‍👦" + "tail12345"
	got = ShortenLink(withZWJ)
	want = "ex.com/" + strings.Repeat("a", 19) + "👨‍👩‍👧‍👦..."
	if got != want {
		t.Fatalf("ShortenLink ZWJ = %q, want %q", got, want)
	}
}

func TestBuildRichTextTagByteLimitAndKeycap(t *testing.T) {
	// 30 subdivision flag emojis: 30 graphemes (<= 64) but 840 UTF-8 bytes (> 640),
	// and unlike ZWJ sequences they contain no U+200D separator so tagRe captures the whole tag.
	flag := "🏴\U000E0067\U000E0062\U000E0065\U000E006E\U000E0067\U000E007F"
	tooManyBytes := "#" + strings.Repeat(flag, 30)
	if len(tooManyBytes)-1 <= maxTagBytes || GraphemeLen(tooManyBytes[1:]) > maxTagLength {
		t.Fatalf("bad test setup: bytes=%d graphemes=%d", len(tooManyBytes)-1, GraphemeLen(tooManyBytes[1:]))
	}
	if rt := BuildRichText(tooManyBytes, false); len(rt.Facets) != 0 {
		t.Fatalf("over-640-byte tag was faceted: %+v", rt.Facets)
	}
	// Keycap combining mark (U+20E3) terminates tag rather than being included.
	if rt := BuildRichText("#a\u20E3 ok", false); len(rt.Facets) != 1 || rt.Facets[0].Features[0].Tag != "a" {
		t.Fatalf("keycap terminator: %+v", rt.Facets)
	}
}

func TestTruncateGraphemesSinglePass(t *testing.T) {
	cases := []struct {
		name string
		in   string
		max  int
		want string
	}{
		{"empty", "", 5, ""},
		{"zero max", "abc", 0, ""},
		{"exact fit", "abc", 3, "abc"},
		{"ascii truncate", "abcdef", 3, "abc"},
		{"combining cluster preserved", "ae\u0301b", 2, "ae\u0301"},
		{"zwj family preserved", "x👨‍👩‍👧‍👦y", 2, "x👨‍👩‍👧‍👦"},
		{"flag pairs", "🇩🇪🇫🇷🇺🇸", 2, "🇩🇪🇫🇷"},
		{"crlf single cluster", "a\r\nb", 2, "a\r\n"},
		{"skin tone modifier", "👍🏽👎🏽", 1, "👍🏽"},
		{"hangul jamo", "한글", 1, "한"},
		{"single rune too long", "a", 0, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := truncateGraphemes(tc.in, tc.max); got != tc.want {
				t.Fatalf("truncateGraphemes(%q, %d) = %q, want %q", tc.in, tc.max, got, tc.want)
			}
		})
	}
	// Long input should complete cleanly with exact cluster count.
	long := strings.Repeat("e\u0301", 5000)
	got := truncateGraphemes(long, 27)
	if GraphemeLen(got) != 27 || len(got) != 27*len("e\u0301") {
		t.Fatalf("long truncate: graphemes=%d bytes=%d", GraphemeLen(got), len(got))
	}
}
