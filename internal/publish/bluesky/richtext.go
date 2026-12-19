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
	prev := 0
	for i := range s {
		if i == 0 {
			continue
		}
		if GraphemeLen(s[:i]) > max {
			return s[:prev]
		}
		prev = i
	}
	if GraphemeLen(s) > max {
		return s[:prev]
	}
	return s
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
