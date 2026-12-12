package publish

import (
	"encoding/json"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// LinkPlaceholder marks where the link is inserted into the text.
const LinkPlaceholder = "{{link}}"

// MediaKind identifies the type of a media attachment.
type MediaKind string

const (
	MediaImage MediaKind = "image"
	MediaVideo MediaKind = "video"
	MediaAudio MediaKind = "audio"
)

// MediaItem is one media attachment of a post (image, video, or audio).
type MediaItem struct {
	Kind      MediaKind `json:"kind"`
	URL       string    `json:"url,omitempty"`
	LocalPath string    `json:"localPath,omitempty"`
	Data      []byte    `json:"-"`
	MimeType  string    `json:"mimeType,omitempty"`
	AltText   string    `json:"altText,omitempty"`
	CoverURL  string    `json:"coverUrl,omitempty"`
}

// PostContent is the platform-neutral content of one post.
type PostContent struct {
	// Text is the body. It may contain LinkPlaceholder.
	Text string `json:"text"`
	// Hashtags are appended at the end, with or without leading '#'.
	Hashtags []string `json:"hashtags,omitempty"`
	// LinkURL (usually with UTM parameters) replaces LinkPlaceholder or is
	// appended after the text when there is no placeholder.
	LinkURL string `json:"linkUrl,omitempty"`
	// Media holds optional image, video, or audio attachments.
	Media []MediaItem `json:"media,omitempty"`
}

// ParseMedia decodes a draft's Media JSON blob into []MediaItem. It accepts
// either a JSON array of MediaItem or an object containing "items" or "assets".
// Empty, null or unrecognized values return nil.
func ParseMedia(raw json.RawMessage) []MediaItem {
	raw = []byte(strings.TrimSpace(string(raw)))
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	if raw[0] == '[' {
		var items []MediaItem
		if json.Unmarshal(raw, &items) == nil && len(items) > 0 {
			return items
		}
		return nil
	}
	if raw[0] == '{' {
		var env struct {
			Items  []MediaItem `json:"items"`
			Assets []MediaItem `json:"assets"`
		}
		if json.Unmarshal(raw, &env) == nil {
			if len(env.Items) > 0 {
				return env.Items
			}
			if len(env.Assets) > 0 {
				return env.Assets
			}
		}
	}
	return nil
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
	} else if link != "" && !strings.Contains(text, link) {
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
