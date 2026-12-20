package publish

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// LinkPlaceholder marks where the link is inserted into the text.
const LinkPlaceholder = "{{link}}"

// MediaAttachment carries a single image, video, or audio asset attached to a
// post. Either Data holds the bytes directly or Path points to a local file.
type MediaAttachment struct {
	Kind       string `json:"kind"` // "image", "video", or "audio"
	MIMEType   string `json:"mimeType,omitempty"`
	AltText    string `json:"altText,omitempty"`
	Transcript string `json:"transcript,omitempty"`
	Data       []byte `json:"-"`
	Path       string `json:"-"`
	// PublicURL is an optional short-lived signed public HTTPS URL used by
	// connectors (such as Instagram) that fetch media by URL.
	PublicURL  string `json:"-"`
	Width      int    `json:"width,omitempty"`
	Height     int    `json:"height,omitempty"`
	DurationMS int64  `json:"durationMs,omitempty"`
}

// Bytes returns the attachment bytes from Data, or reads them from Path when
// Data is empty.
func (m MediaAttachment) Bytes() ([]byte, error) {
	if len(m.Data) > 0 {
		return m.Data, nil
	}
	if strings.TrimSpace(m.Path) == "" {
		return nil, Permanent(CodeInvalidContent, "Der Medienanhang enthält keine Daten.", nil)
	}
	data, err := os.ReadFile(m.Path)
	if err != nil {
		// Never include the underlying os.PathError, which exposes local paths.
		return nil, Permanent(CodeInvalidContent, "Die Mediendatei konnte nicht gelesen werden.", nil)
	}
	return data, nil
}

// ContentType returns the attachment MIME type, falling back to a sensible
// default based on Kind.
func (m MediaAttachment) ContentType() string {
	if mt := strings.TrimSpace(m.MIMEType); mt != "" {
		return mt
	}
	switch strings.ToLower(strings.TrimSpace(m.Kind)) {
	case "image":
		return "image/png"
	case "video":
		return "video/mp4"
	case "audio":
		return "audio/mpeg"
	default:
		return "application/octet-stream"
	}
}

// Filename returns a safe upload filename derived from index, MIMEType, Path,
// or Kind.
func (m MediaAttachment) Filename(index int) string {
	if m.Path != "" && !strings.HasPrefix(m.Path, "http://") && !strings.HasPrefix(m.Path, "https://") {
		if ext := strings.ToLower(filepath.Ext(m.Path)); safeMediaExt(ext) {
			return fmt.Sprintf("media-%d%s", index, ext)
		}
	}
	ext := mediaExt(m.ContentType())
	return fmt.Sprintf("media-%d%s", index, ext)
}

func safeMediaExt(ext string) bool {
	if len(ext) < 2 || len(ext) > 8 || ext[0] != '.' {
		return false
	}
	for i := 1; i < len(ext); i++ {
		c := ext[i]
		if !((c >= 'a' && c <= 'z') || (c >= '0' && c <= '9')) {
			return false
		}
	}
	return true
}

func mediaExt(mime string) string {
	mime = strings.ToLower(strings.TrimSpace(strings.Split(mime, ";")[0]))
	switch mime {
	case "image/png":
		return ".png"
	case "image/jpeg", "image/jpg":
		return ".jpg"
	case "image/webp":
		return ".webp"
	case "image/gif":
		return ".gif"
	case "video/mp4":
		return ".mp4"
	case "video/webm":
		return ".webm"
	case "audio/mpeg", "audio/mp3":
		return ".mp3"
	case "audio/wav", "audio/x-wav":
		return ".wav"
	case "audio/ogg":
		return ".ogg"
	case "audio/mp4", "audio/m4a":
		return ".m4a"
	case "audio/aac":
		return ".aac"
	default:
		return ".bin"
	}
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
	Media []MediaAttachment `json:"media,omitempty"`
	// PlatformOptions holds optional platform-specific publishing options.
	PlatformOptions json.RawMessage `json:"platformOptions,omitempty"`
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
