package publish

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// LinkPlaceholder marks where the link is inserted into the text.
const LinkPlaceholder = "{{link}}"

// PostContent is the platform-neutral content of one post.
type PostContent struct {
	// Text is the body. It may contain LinkPlaceholder.
	Text string `json:"text"`
	// Hashtags are appended at the end, with or without leading '#'.
	Hashtags []string `json:"hashtags,omitempty"`
	// LinkURL (usually with UTM parameters) replaces LinkPlaceholder or is
	// appended after the text when there is no placeholder.
	LinkURL string `json:"linkUrl,omitempty"`
}

// Render builds the final post text:
//   - every LinkPlaceholder is replaced with LinkURL (removed when LinkURL is
//     empty); without a placeholder LinkURL is appended in its own paragraph,
//     unless the text already contains it;
//   - hashtags are normalized ("#tag"), de-duplicated case-insensitively,
//     tags already present in the text are skipped, and the rest are appended
//     as the last paragraph.
func (c PostContent) Render() string {
	link := strings.TrimSpace(c.LinkURL)
	text := strings.TrimSpace(c.Text)

	if strings.Contains(text, LinkPlaceholder) {
		text = strings.ReplaceAll(text, LinkPlaceholder, link)
		if link == "" {
			text = tidySpaces(text)
		}
	} else if link != "" && !containsLink(text, link) {
		text = joinParagraphs(text, link)
	}

	if tags := renderHashtags(text, c.Hashtags); tags != "" {
		text = joinParagraphs(text, tags)
	}
	return text
}

// NormalizeHashtag returns "#tag" for "tag", "#tag" or " ##tag ", with inner
// whitespace removed. It returns "" for an empty tag.
func NormalizeHashtag(tag string) string {
	tag = strings.TrimLeft(strings.TrimSpace(tag), "#")
	tag = strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return -1
		}
		return r
	}, tag)
	if tag == "" {
		return ""
	}
	return "#" + tag
}

func renderHashtags(text string, tags []string) string {
	present := map[string]bool{}
	for _, m := range hashtagRe.FindAllStringSubmatch(text, -1) {
		present[strings.ToLower(m[1])] = true
	}
	out := make([]string, 0, len(tags))
	for _, t := range tags {
		t = NormalizeHashtag(t)
		key := strings.ToLower(t)
		if t == "" || present[key] {
			continue
		}
		present[key] = true
		out = append(out, t)
	}
	return strings.Join(out, " ")
}

func joinParagraphs(a, b string) string {
	if a == "" {
		return b
	}
	return a + "\n\n" + b
}

var (
	hashtagRe     = regexp.MustCompile(`(?:^|[^\p{L}\p{N}_&/])(#[\p{L}\p{N}_]+)`)
	multiSpaceRe  = regexp.MustCompile(`[ \t]{2,}`)
	spaceBeforeRe = regexp.MustCompile(`[ \t]+([.,;:!?)])`)
	urlRe         = regexp.MustCompile(`https?://[^\s<>"]+`)
	mentionRe     = regexp.MustCompile(`(^|[^\p{L}\p{N}_/])(@[\p{L}\p{N}_]+)@[\p{L}\p{N}.-]*[\p{L}\p{N}]`)
)

func tidySpaces(s string) string {
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		l = multiSpaceRe.ReplaceAllString(l, " ")
		l = spaceBeforeRe.ReplaceAllString(l, "$1")
		lines[i] = strings.TrimSpace(l)
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}

func containsLink(text, link string) bool {
	if link == "" {
		return false
	}
	for _, loc := range urlRe.FindAllStringIndex(text, -1) {
		if loc[0] > 0 {
			prev, _ := utf8.DecodeLastRuneInString(text[:loc[0]])
			if unicode.IsLetter(prev) || unicode.IsDigit(prev) || prev == '_' {
				continue
			}
		}
		m := text[loc[0]:loc[1]]
		trimmed := strings.TrimSuffix(m, trailingURLPunct(m))
		if trimmed == link || m == link {
			return true
		}
	}
	return false
}

// trailingURLPunct returns the trailing punctuation of a urlRe match that
// Mastodon's URL extractor does not treat as part of the URL: ".,;:!?'" and
// unbalanced closing parentheses.
func trailingURLPunct(u string) string {
	end := len(u)
	for end > 0 {
		ch := u[end-1]
		if strings.IndexByte(`.,;:!?'`, ch) >= 0 ||
			ch == ')' && strings.Count(u[:end], "(") < strings.Count(u[:end], ")") {
			end--
			continue
		}
		break
	}
	return u[end:]
}

// CountLength counts the characters (Unicode code points) of s. When
// linkLength > 0 it counts like Mastodon: user-perceived characters
// (GraphemeLen), every http(s) URL as exactly linkLength characters and
// remote mentions ("@user@host") without the host.
func CountLength(s string, linkLength int) int {
	if linkLength <= 0 {
		return utf8.RuneCountInString(s)
	}
	urls := 0
	s = urlRe.ReplaceAllStringFunc(s, func(m string) string {
		urls++
		return trailingURLPunct(m)
	})
	s = mentionRe.ReplaceAllString(s, "$1$2")
	return GraphemeLen(s) + urls*linkLength
}
