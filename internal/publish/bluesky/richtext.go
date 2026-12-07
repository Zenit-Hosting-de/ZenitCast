package bluesky

import (
	"net/url"
	"regexp"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Facet feature types of the app.bsky.richtext.facet lexicon.
const (
	FeatureLink = "app.bsky.richtext.facet#link"
	FeatureTag  = "app.bsky.richtext.facet#tag"
)

// FacetIndex is a half-open byte range [ByteStart, ByteEnd) into the UTF-8
// encoded post text.
type FacetIndex struct {
	ByteStart int `json:"byteStart"`
	ByteEnd   int `json:"byteEnd"`
}

// FacetFeature is one feature of a facet: a link (URI) or a hashtag (Tag,
// without the leading '#').
type FacetFeature struct {
	Type string `json:"$type"`
	URI  string `json:"uri,omitempty"`
	Tag  string `json:"tag,omitempty"`
}

// Facet annotates a byte range of the post text.
type Facet struct {
	Index    FacetIndex     `json:"index"`
	Features []FacetFeature `json:"features"`
}

// maxTagLength is the maximum hashtag length in graphemes (without '#').
const maxTagLength = 64

// shortLinkLength is the display length above which links are shortened,
// as the official Bluesky app does.
const shortLinkLength = 30

var (
	linkRe = regexp.MustCompile(`https?://[^\s<>"]+`)
	// A hashtag starts at the beginning of the text or after whitespace.
	tagRe = regexp.MustCompile(`(?:^|\s)([#＃])([^\s\x{00AD}\x{2060}\x{200A}\x{200B}\x{200C}\x{200D}\x{20E2}]+)`)
)

// RichText is post text with its facets.
type RichText struct {
	Text   string
	Facets []Facet
	// Links are the full URLs of the link facets in text order.
	Links []string
}

// BuildRichText detects http(s) links and hashtags in text and returns the
// text to post with link and tag facets (UTF-8 byte offsets). When shorten
// is set, links longer than 30 characters are displayed without scheme and
// truncated with "..." while the facet keeps the full URL.
func BuildRichText(text string, shorten bool) RichText {
	var b strings.Builder
	var rt RichText
	last := 0
	for _, m := range linkRe.FindAllStringIndex(text, -1) {
		raw := trimLinkTail(text[m[0]:m[1]])
		end := m[0] + len(raw)
		if u, err := url.Parse(raw); err != nil || u.Host == "" {
			continue
		}
		b.WriteString(text[last:m[0]])
		start := b.Len()
		if shorten {
			b.WriteString(ShortenLink(raw))
		} else {
			b.WriteString(raw)
		}
		rt.Facets = append(rt.Facets, Facet{
			Index:    FacetIndex{ByteStart: start, ByteEnd: b.Len()},
			Features: []FacetFeature{{Type: FeatureLink, URI: raw}},
		})
		rt.Links = append(rt.Links, raw)
		last = end
	}
	b.WriteString(text[last:])
	rt.Text = b.String()

	links := rt.Facets
	for _, m := range tagRe.FindAllStringSubmatchIndex(rt.Text, -1) {
		hashStart, tagStart, tagEnd := m[2], m[4], m[5]
		tag := strings.TrimRightFunc(rt.Text[tagStart:tagEnd], unicode.IsPunct)
		if tag == "" || strings.HasPrefix(tag, "️") || isDigits(tag) || GraphemeLen(tag) > maxTagLength {
			continue
		}
		end := tagStart + len(tag)
		if overlaps(links, hashStart, end) {
			continue
		}
		rt.Facets = append(rt.Facets, Facet{
			Index:    FacetIndex{ByteStart: hashStart, ByteEnd: end},
			Features: []FacetFeature{{Type: FeatureTag, Tag: tag}},
		})
	}
	sort.SliceStable(rt.Facets, func(i, j int) bool { return rt.Facets[i].Index.ByteStart < rt.Facets[j].Index.ByteStart })
	return rt
}

// ShortenLink returns the display form of a link: without scheme, truncated
// to 27 characters plus "..." when longer than 30 characters.
func ShortenLink(raw string) string {
	s := raw
	if i := strings.Index(s, "://"); i >= 0 {
		s = s[i+3:]
	}
	if utf8.RuneCountInString(s) <= shortLinkLength {
		return s
	}
	r := []rune(s)
	return string(r[:shortLinkLength-3]) + "..."
}

// trimLinkTail removes trailing punctuation that usually ends a sentence
// rather than the URL. A closing parenthesis is kept when the URL contains
// an opening one.
func trimLinkTail(s string) string {
	for s != "" {
		last := s[len(s)-1]
		switch {
		case strings.IndexByte(".,;:!?'\"", last) >= 0:
			s = s[:len(s)-1]
		case last == ')' && strings.Count(s, "(") < strings.Count(s, ")"):
			s = s[:len(s)-1]
		default:
			return s
		}
	}
	return s
}

func isDigits(s string) bool {
	for _, r := range s {
		if !unicode.IsDigit(r) {
			return false
		}
	}
	return true
}

func overlaps(fs []Facet, start, end int) bool {
	for _, f := range fs {
		if start < f.Index.ByteEnd && f.Index.ByteStart < end {
			return true
		}
	}
	return false
}

// GraphemeLen counts user-perceived characters (extended grapheme clusters)
// of s, as Bluesky does for its 300 character limit. It is a compact
// approximation of UAX #29 that handles combining marks, ZWJ emoji
// sequences, emoji modifiers and variation selectors, flag pairs, tag
// sequences, CR LF and Hangul syllables.
func GraphemeLen(s string) int {
	n := 0
	var prev rune
	riOpen := false
	for i, r := range s {
		if i > 0 && extendsCluster(prev, r, riOpen) {
			if isRegionalIndicator(r) {
				riOpen = false
			}
			prev = r
			continue
		}
		n++
		riOpen = isRegionalIndicator(r)
		prev = r
	}
	return n
}

func extendsCluster(prev, r rune, riOpen bool) bool {
	switch {
	case prev == '\r' && r == '\n':
		return true
	case prev == '\r' || prev == '\n':
		return false
	case unicode.In(r, unicode.Mn, unicode.Me, unicode.Mc):
		return true
	case r == 0x200D: // zero width joiner
		return true
	case prev == 0x200D && isPictographic(r):
		return true
	case r >= 0xFE00 && r <= 0xFE0F, r >= 0xE0100 && r <= 0xE01EF: // variation selectors
		return true
	case r >= 0x1F3FB && r <= 0x1F3FF: // emoji skin tone modifiers
		return true
	case r >= 0xE0020 && r <= 0xE007F: // tag characters (subdivision flags)
		return true
	case isRegionalIndicator(r) && riOpen:
		return true
	}
	return hangulExtends(prev, r)
}

func isRegionalIndicator(r rune) bool { return r >= 0x1F1E6 && r <= 0x1F1FF }

func isPictographic(r rune) bool {
	return (r >= 0x1F000 && r <= 0x1FAFF) || (r >= 0x2600 && r <= 0x27BF) || (r >= 0x2B00 && r <= 0x2BFF) ||
		r == 0x2764 || r == 0x2640 || r == 0x2642
}

type hangulType int

const (
	hNone hangulType = iota
	hL
	hV
	hT
	hLV
	hLVT
)

func hangul(r rune) hangulType {
	switch {
	case (r >= 0x1100 && r <= 0x115F) || (r >= 0xA960 && r <= 0xA97C):
		return hL
	case (r >= 0x1160 && r <= 0x11A7) || (r >= 0xD7B0 && r <= 0xD7C6):
		return hV
	case (r >= 0x11A8 && r <= 0x11FF) || (r >= 0xD7CB && r <= 0xD7FB):
		return hT
	case r >= 0xAC00 && r <= 0xD7A3:
		if (r-0xAC00)%28 == 0 {
			return hLV
		}
		return hLVT
	}
	return hNone
}

func hangulExtends(prev, r rune) bool {
	p, c := hangul(prev), hangul(r)
	switch p {
	case hL:
		return c == hL || c == hV || c == hLV || c == hLVT
	case hLV, hV:
		return c == hV || c == hT
	case hLVT, hT:
		return c == hT
	}
	return false
}
