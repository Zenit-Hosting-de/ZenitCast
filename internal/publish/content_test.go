package publish

import (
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

func TestRenderLinkBoundary(t *testing.T) {
	tests := []struct {
		name string
		in   PostContent
		want string
	}{
		{"prefix path does not match", PostContent{Text: "Siehe https://example.com/a/b", LinkURL: "https://example.com/a"}, "Siehe https://example.com/a/b\n\nhttps://example.com/a"},
		{"prefix word does not match", PostContent{Text: "Siehe https://example.com/ab", LinkURL: "https://example.com/a"}, "Siehe https://example.com/ab\n\nhttps://example.com/a"},
		{"prefix query does not match", PostContent{Text: "Siehe https://example.com/a?x=1", LinkURL: "https://example.com/a"}, "Siehe https://example.com/a?x=1\n\nhttps://example.com/a"},
		{"exact with trailing dot matches", PostContent{Text: "Siehe https://example.com/a.", LinkURL: "https://example.com/a"}, "Siehe https://example.com/a."},
		{"exact inside parens matches", PostContent{Text: "(https://example.com/a)", LinkURL: "https://example.com/a"}, "(https://example.com/a)"},
		{"glued before url does not match", PostContent{Text: "foohttps://example.com/a", LinkURL: "https://example.com/a"}, "foohttps://example.com/a\n\nhttps://example.com/a"},
		{"exact among multiple urls matches", PostContent{Text: "Siehe https://example.com/a/b und https://example.com/a", LinkURL: "https://example.com/a"}, "Siehe https://example.com/a/b und https://example.com/a"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.in.Render(); got != tt.want {
				t.Fatalf("Render() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestGraphemeLenEdgeCases(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want int
	}{
		{"flag pair", "🇩🇪", 1},
		{"two flag pairs", "🇩🇪🇫🇷", 2},
		{"RI reset on extending rune", "\U0001F1F7\u0301\U0001F1FA", 2},
		{"latin ZWJ emoji counts 2", "a\u200d😀", 2},
		{"latin extend ZWJ emoji counts 2", "a\u0301\u200d😀", 2},
		{"emoji ZWJ emoji counts 1", "👨\u200d💻", 1},
		{"emoji skin tone ZWJ emoji counts 1", "👩🏽\u200d💻", 1},
		{"ZWJ interrupted by extend counts 2", "👨\u200d\u0301💻", 2},
		{"double ZWJ counts 2", "👨\u200d\u200d💻", 2},
		{"BMP copyright ZWJ fire counts 1", "©\u200d🔥", 1},
		{"BMP watch ZWJ fire counts 1", "⌚\u200d🔥", 1},
		{"BMP double exclamation VS16 ZWJ fire counts 1", "‼️\u200d🔥", 1},
		{"BMP registered", "®️", 1},
		{"BMP trademark", "™️", 1},
		{"BMP info", "ℹ️", 1},
		{"BMP arrow", "↔️", 1},
		{"BMP media button", "▶️", 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := GraphemeLen(tt.in); got != tt.want {
				t.Fatalf("GraphemeLen(%q) = %d, want %d", tt.in, got, tt.want)
			}
		})
	}
}

func TestHelpers(t *testing.T) {
	if !ValidLink("https://example.com/a", true) || ValidLink("http://example.com/a", true) || !ValidLink("http://example.com/a", false) {
		t.Fatal("ValidLink scheme handling")
	}
	if ValidLink("https://:8080/a", false) || ValidLink("://bad", false) {
		t.Fatal("ValidLink hostname check")
	}
	if got := string(MustJSON(map[string]int{"a": 1})); got != `{"a":1}` {
		t.Fatalf("MustJSON = %q", got)
	}
	if got := NormalizeText("  hello \n\t  world  "); got != "hello world" {
		t.Fatalf("NormalizeText = %q", got)
	}
}
