package bluesky

import (
	"net/url"
	"regexp"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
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
// maxTagBytes is the maximum hashtag length in UTF-8 bytes per
// app.bsky.richtext.facet#tag.
const (
	maxTagLength = 64
	maxTagBytes  = 640
)

// shortLinkLength is the display length above which links are shortened,
// as the official Bluesky app does.
const shortLinkLength = 30

var (
	linkRe = regexp.MustCompile(`https?://[^\s\p{Z}<>"]+`)
	// A hashtag starts at the beginning of the text or after whitespace
	// (including Unicode separators such as NBSP).
	tagRe = regexp.MustCompile(`(?:^|[\s\p{Z}])([#＃])([^\s\p{Z}\x{00AD}\x{2060}\x{200A}\x{200B}\x{200C}\x{200D}\x{20E2}\x{20E3}]+)`)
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
		if tag == "" || strings.HasPrefix(tag, "\uFE0F") || isDigits(tag) || len(tag) > maxTagBytes || GraphemeLen(tag) > maxTagLength {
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
// to 27 grapheme clusters plus "..." when longer than 30 grapheme clusters.
func ShortenLink(raw string) string {
	s := raw
	if i := strings.Index(s, "://"); i >= 0 {
		s = s[i+3:]
	}
	if GraphemeLen(s) <= shortLinkLength {
		return s
	}
	return truncateGraphemes(s, shortLinkLength-3) + "..."
}

func truncateGraphemes(s string, max int) string {
	if max <= 0 || s == "" {
		return ""
	}
	type pictoState int
	const (
		pictoNone pictoState = iota
		pictoSeen
		pictoZWJ
	)
	n := 0
	var prev rune
	riOpen := false
	picto := pictoNone
	for i, r := range s {
		if i > 0 && graphemeExtends(prev, r, riOpen, picto == pictoZWJ) {
			riOpen = false
			switch {
			case r == 0x200D:
				if picto == pictoSeen {
					picto = pictoZWJ
				} else {
					picto = pictoNone
				}
			case graphemeIsExtend(r):
				if picto != pictoSeen {
					picto = pictoNone
				}
			case picto == pictoZWJ && graphemeIsPictographic(r):
				picto = pictoSeen
			default:
				picto = pictoNone
			}
			prev = r
			continue
		}
		n++
		if n > max {
			return s[:i]
		}
		riOpen = graphemeIsRegionalIndicator(r)
		if graphemeIsPictographic(r) {
			picto = pictoSeen
		} else {
			picto = pictoNone
		}
		prev = r
	}
	return s
}

func graphemeExtends(prev, r rune, riOpen, afterZWJ bool) bool {
	switch {
	case prev == '\r' && r == '\n':
		return true
	case prev == '\r' || prev == '\n':
		return false
	case r == 0x200D:
		return true
	case afterZWJ && graphemeIsPictographic(r):
		return true
	case graphemeIsExtend(r):
		return true
	case graphemeIsRegionalIndicator(r) && riOpen:
		return true
	}
	return graphemeHangulExtends(prev, r)
}

func graphemeIsExtend(r rune) bool {
	return unicode.In(r, unicode.Mn, unicode.Me, unicode.Mc) ||
		(r >= 0xFE00 && r <= 0xFE0F) ||
		(r >= 0xE0100 && r <= 0xE01EF) ||
		(r >= 0x1F3FB && r <= 0x1F3FF) ||
		(r >= 0xE0020 && r <= 0xE007F)
}

func graphemeIsRegionalIndicator(r rune) bool { return r >= 0x1F1E6 && r <= 0x1F1FF }

func graphemeIsPictographic(r rune) bool {
	return (r >= 0x1F000 && r <= 0x1FAFF) ||
		(r >= 0x2600 && r <= 0x27BF) ||
		(r >= 0x2B00 && r <= 0x2BFF) ||
		r == 0x00A9 || r == 0x00AE ||
		r == 0x203C || r == 0x2049 ||
		r == 0x2122 || r == 0x2139 ||
		(r >= 0x2194 && r <= 0x2199) ||
		(r >= 0x21A9 && r <= 0x21AA) ||
		(r >= 0x231A && r <= 0x231B) ||
		r == 0x2328 || r == 0x23CF ||
		(r >= 0x23E9 && r <= 0x23F3) ||
		(r >= 0x23F8 && r <= 0x23FA) ||
		r == 0x24C2 ||
		(r >= 0x25AA && r <= 0x25AB) ||
		r == 0x25B6 || r == 0x25C0 ||
		(r >= 0x25FB && r <= 0x25FE) ||
		(r >= 0x2934 && r <= 0x2935) ||
		r == 0x3030 || r == 0x303D ||
		r == 0x3297 || r == 0x3299
}

func graphemeHangulExtends(prev, r rune) bool {
	hangul := func(x rune) int {
		switch {
		case (x >= 0x1100 && x <= 0x115F) || (x >= 0xA960 && x <= 0xA97C):
			return 1 // L
		case (x >= 0x1160 && x <= 0x11A7) || (x >= 0xD7B0 && x <= 0xD7C6):
			return 2 // V
		case (x >= 0x11A8 && x <= 0x11FF) || (x >= 0xD7CB && x <= 0xD7FB):
			return 3 // T
		case x >= 0xAC00 && x <= 0xD7A3:
			if (x-0xAC00)%28 == 0 {
				return 4 // LV
			}
			return 5 // LVT
		}
		return 0
	}
	p, c := hangul(prev), hangul(r)
	switch p {
	case 1:
		return c == 1 || c == 2 || c == 4 || c == 5
	case 2, 4:
		return c == 2 || c == 3
	case 3, 5:
		return c == 3
	}
	return false
}

// trimLinkTail removes trailing punctuation that usually ends a sentence
// rather than the URL. A closing parenthesis is kept when the URL contains
// a matching opening one.
func trimLinkTail(s string) string {
	for s != "" {
		r, size := utf8.DecodeLastRuneInString(s)
		switch {
		case strings.ContainsRune(".,;:!?'\"…“”’»", r):
			s = s[:len(s)-size]
		case r == ')' && strings.Count(s, "(") < strings.Count(s, ")"):
			s = s[:len(s)-size]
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
// of s, as Bluesky does for its 300 character limit; see
// publish.GraphemeLen.
func GraphemeLen(s string) int { return publish.GraphemeLen(s) }
