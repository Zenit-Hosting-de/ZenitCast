package pipeline

import (
	"errors"
	"testing"
)

func TestUTMBuilder(t *testing.T) {
	cases := []struct{ in, platform, slug, want string }{
		{"https://example.org/blog/post", "mastodon", "launch-2026", "https://example.org/blog/post?utm_source=mastodon&utm_medium=social&utm_campaign=launch-2026"},
		{"https://example.org/p?b=2&a=1#top", "x", "", "https://example.org/p?b=2&a=1&utm_source=x&utm_medium=social#top"},
		{"https://example.org/p?utm_source=old&q=a%20b&UTM_MEDIUM=mail", "discord", "c", "https://example.org/p?q=a%20b&utm_source=discord&utm_medium=social&utm_campaign=c"},
		{"https://example.org/p?flag&x=1", "bluesky", "sommer aktion", "https://example.org/p?flag&x=1&utm_source=bluesky&utm_medium=social&utm_campaign=sommer+aktion"},
		{"https://shop.de/suche?q=v server&t=\"a\"<b>", "mastodon", "", "https://shop.de/suche?q=v%20server&t=%22a%22%3Cb%3E&utm_source=mastodon&utm_medium=social"},
		{"https://müller.de/über?q=ä", "mastodon", "", "https://müller.de/%C3%BCber?q=ä&utm_source=mastodon&utm_medium=social"},
		{"https://user@bücher.de:8443", "x", "", "https://user@bücher.de:8443?utm_source=x&utm_medium=social"},
		{"https://e.org/p?utm_campaign=newsletter&utm_content=hero&a=1&Utm_Term=t&utm_id=7", "mastodon", "", "https://e.org/p?a=1&utm_source=mastodon&utm_medium=social"},
		{"", "x", "c", ""},
	}
	for _, c := range cases {
		got, err := BuildUTM(c.in, c.platform, c.slug)
		if err != nil {
			t.Fatalf("%s: %v", c.in, err)
		}
		if got != c.want {
			t.Errorf("BuildUTM(%q) =\n %s\nwant\n %s", c.in, got, c.want)
		}
	}
	got, _ := UTMBuilder{Medium: "paid"}.Build("http://e.org", "x", "")
	if got != "http://e.org?utm_source=x&utm_medium=paid" {
		t.Errorf("custom medium: %s", got)
	}
	for _, bad := range []string{"ftp://e.org/x", "/relative", "mailto:a@b", "https://:8080/path", "http:///missing-host"} {
		if _, err := BuildUTM(bad, "x", ""); !errors.Is(err, ErrInvalidURL) {
			t.Errorf("%s: err = %v", bad, err)
		}
	}
}
