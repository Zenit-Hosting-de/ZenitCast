package publish

import (
	"bytes"
	"encoding/json"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// LinkPlaceholder marks where the link is inserted into the text.
const LinkPlaceholder = "{{link}}"

// MediaKind identifies the type of a media attachment.
type MediaKind = string

// Media kind and status values shared between DraftMedia, PostContent and the
// web API.
const (
	MediaKindImage MediaKind = "image"
	MediaKindVideo MediaKind = "video"
	MediaKindAudio MediaKind = "audio"

	MediaImage MediaKind = MediaKindImage
	MediaVideo MediaKind = MediaKindVideo
	MediaAudio MediaKind = MediaKindAudio

	MediaStatusReady  = "ready"
	MediaStatusFailed = "failed"
)

// MediaPrompts holds LLM-generated or user-edited prompts for generating
// platform-tailored images, videos and voiceovers.
type MediaPrompts struct {
	ImagePrompt     string `json:"imagePrompt,omitempty"`
	VideoPrompt     string `json:"videoPrompt,omitempty"`
	VoiceoverScript string `json:"voiceoverScript,omitempty"`
	AspectRatio     string `json:"aspectRatio,omitempty"`
}

// IsZero reports whether all prompt fields are empty.
func (p MediaPrompts) IsZero() bool {
	return strings.TrimSpace(p.ImagePrompt) == "" &&
		strings.TrimSpace(p.VideoPrompt) == "" &&
		strings.TrimSpace(p.VoiceoverScript) == "" &&
		strings.TrimSpace(p.AspectRatio) == ""
}

// MediaAttachment describes one generated or uploaded media asset attached to
// a draft or post.
type MediaAttachment struct {
	ID          string    `json:"id,omitempty"`
	Kind        MediaKind `json:"kind"`
	MimeType    string    `json:"mimeType,omitempty"`
	SizeBytes   int64     `json:"sizeBytes,omitempty"`
	URL         string    `json:"url,omitempty"`
	LocalPath   string    `json:"localPath,omitempty"`
	Data        []byte    `json:"-"`
	AltText     string    `json:"altText,omitempty"`
	CoverURL    string    `json:"coverUrl,omitempty"`
	AspectRatio string    `json:"aspectRatio,omitempty"`
	Prompt      string    `json:"prompt,omitempty"`
	ProviderID  string    `json:"providerId,omitempty"`
	ToolName    string    `json:"toolName,omitempty"`
	Status      string    `json:"status,omitempty"`
	Error       string    `json:"error,omitempty"`
	CreatedAt   string    `json:"createdAt,omitempty"`
}

// MediaItem is an alias for MediaAttachment used by publishing connectors.
type MediaItem = MediaAttachment

// IsReady reports whether the attachment is ready to be published (status
// "ready" or unset, with a non-empty ID, URL, LocalPath, or Data).
func (a MediaAttachment) IsReady() bool {
	if a.Status != "" && a.Status != MediaStatusReady {
		return false
	}
	return strings.TrimSpace(a.ID) != "" ||
		strings.TrimSpace(a.URL) != "" ||
		strings.TrimSpace(a.LocalPath) != "" ||
		len(a.Data) > 0
}

// MediaError records a non-fatal media generation failure for display in the
// review UI.
type MediaError struct {
	Kind       string `json:"kind"`
	ProviderID string `json:"providerId,omitempty"`
	Message    string `json:"message"`
	At         string `json:"at,omitempty"`
}

// DraftMedia is the structured JSON payload persisted in PlatformDraft.Media.
type DraftMedia struct {
	MediaFormat string            `json:"mediaFormat,omitempty"`
	AspectRatio string            `json:"aspectRatio,omitempty"`
	Prompts     MediaPrompts      `json:"prompts,omitzero"`
	Assets      []MediaAttachment `json:"assets,omitempty"`
	Errors      []MediaError      `json:"errors,omitempty"`
}

// ReadyAssets returns all attachments in m.Assets that are ready for
// publishing. Returns nil when none are ready.
func (m DraftMedia) ReadyAssets() []MediaAttachment {
	var out []MediaAttachment
	for _, a := range m.Assets {
		if a.IsReady() {
			out = append(out, a)
		}
	}
	return out
}

// ParseDraftMedia parses PlatformDraft.Media JSON into a DraftMedia struct.
// Empty/null JSON yields a zero DraftMedia without error. Legacy JSON arrays
// of MediaAttachment are accepted and wrapped into DraftMedia.Assets.
func ParseDraftMedia(raw json.RawMessage) (DraftMedia, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return DraftMedia{}, nil
	}
	if trimmed[0] == '[' {
		var assets []MediaAttachment
		if err := json.Unmarshal(trimmed, &assets); err != nil {
			return DraftMedia{}, err
		}
		if len(assets) == 0 {
			return DraftMedia{}, nil
		}
		return DraftMedia{Assets: assets}, nil
	}
	var dm DraftMedia
	if err := json.Unmarshal(trimmed, &dm); err != nil {
		return DraftMedia{}, err
	}
	return dm, nil
}

// EncodeDraftMedia serializes a DraftMedia struct to JSON for PlatformDraft.Media.
func EncodeDraftMedia(m DraftMedia) (json.RawMessage, error) {
	b, err := json.Marshal(m)
	if err != nil {
		return nil, err
	}
	return json.RawMessage(b), nil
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
	// Media holds ready media attachments (images, videos, audio) for the post.
	Media []MediaAttachment `json:"media,omitempty"`
	// MediaMeta holds raw platform media metadata (e.g. YouTube Shorts video
	// path/URL, subtitles, visibility) from draft.Media.
	MediaMeta json.RawMessage `json:"mediaMeta,omitempty"`
	// ScheduledAt optionally specifies a future target publication time for
	// platforms supporting native scheduled publish (e.g. YouTube publishAt).
	ScheduledAt *time.Time `json:"scheduledAt,omitempty"`
}

// HasMedia reports whether c carries at least one media attachment.
func (c PostContent) HasMedia() bool {
	return len(c.Media) > 0
}

// MediaByKind returns all media attachments matching kind (case-insensitive).
func (c PostContent) MediaByKind(kind string) []MediaAttachment {
	k := strings.ToLower(strings.TrimSpace(kind))
	if k == "" || len(c.Media) == 0 {
		return nil
	}
	var out []MediaAttachment
	for _, a := range c.Media {
		if strings.ToLower(strings.TrimSpace(a.Kind)) == k {
			out = append(out, a)
		}
	}
	return out
}

// ParseMedia decodes a draft's Media JSON blob into []MediaItem. It accepts
// either a JSON array of MediaItem or an object containing "items" or "assets".
// Empty, null or unrecognized values return nil.
func ParseMedia(raw json.RawMessage) []MediaItem {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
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
