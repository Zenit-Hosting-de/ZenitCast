package discord

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
)

const (
	defaultEmbedColor        = 0x5865F2 // Discord Blurple
	maxEmbedTitle            = 256
	maxEmbedDescription      = 4096
	maxAttachmentDescription = 1024
	maxButtonLabel           = 80
	maxThreadName            = 100
	defaultThreadName        = "ZenitCast-Beitrag"
)

// parseEmbedColor parses a "#RRGGBB" or "RRGGBB" hex color into a Discord
// integer color. Empty, invalid, or zero (#000000) values fall back to Discord
// Blurple because Embed.Color uses omitempty.
func parseEmbedColor(hex string) int {
	h := strings.TrimPrefix(strings.TrimSpace(hex), "#")
	if len(h) != 6 {
		return defaultEmbedColor
	}
	v, err := strconv.ParseUint(h, 16, 32)
	if err != nil || v == 0 {
		return defaultEmbedColor
	}
	return int(v)
}

// buildAllowedMentions returns the allowed_mentions guard. By default all
// mentions are suppressed (parse: []); only explicit opt-in enables @everyone.
func buildAllowedMentions(allowEveryone bool) *AllowedMentions {
	if allowEveryone {
		return &AllowedMentions{Parse: []string{"everyone"}}
	}
	return &AllowedMentions{Parse: []string{}}
}

// attachmentFilename returns a sanitized filename for attachment index so
// attachments[], embed.image.url, and multipart files[i] always agree.
func attachmentFilename(m publish.MediaAttachment, index int) string {
	return sanitizeFilename(m.Filename(index), index)
}

// buildAttachments maps media attachments to Discord attachment metadata with
// accessibility alt-text truncated to Discord's 1024-character limit.
func buildAttachments(media []publish.MediaAttachment) []MessageAttachment {
	if len(media) == 0 {
		return nil
	}
	out := make([]MessageAttachment, 0, len(media))
	for i, m := range media {
		out = append(out, MessageAttachment{
			ID:          i,
			Filename:    attachmentFilename(m, i),
			Description: truncateRunes(strings.TrimSpace(m.AltText), maxAttachmentDescription),
		})
	}
	return out
}

// buildRichEmbed constructs a Discord rich embed from post content and account
// settings, respecting Discord's title (256) and description (4096) limits.
func buildRichEmbed(pc publish.PostContent, st Settings) Embed {
	return buildRichEmbedWithCTA(pc, st, false)
}

func buildRichEmbedWithCTA(pc publish.PostContent, st Settings, allowCTA bool) Embed {
	link := strings.TrimSpace(pc.LinkURL)
	validLink := isHTTPURL(link)
	omitTrailingLink := allowCTA && validLink && strings.TrimSpace(st.CTALabel) != ""
	rendered := renderEmbedText(pc, omitTrailingLink)

	title, desc := splitEmbedTitleAndDesc(rendered, validLink)
	embed := Embed{
		Title:       title,
		Description: desc,
		Timestamp:   time.Now().UTC().Format(time.RFC3339),
		Color:       parseEmbedColor(st.EmbedColor),
		Footer:      &EmbedFooter{Text: "ZenitCast"},
	}
	if validLink {
		embed.URL = link
	}
	for i, m := range pc.Media {
		if strings.EqualFold(strings.TrimSpace(m.Kind), "image") {
			embed.Image = &EmbedImage{URL: "attachment://" + attachmentFilename(m, i)}
			break
		}
	}
	return embed
}

func renderEmbedText(pc publish.PostContent, omitTrailingLink bool) string {
	if !omitTrailingLink || strings.Contains(pc.Text, publish.LinkPlaceholder) {
		return strings.TrimSpace(pc.Render())
	}
	// Preserve inline URLs and hashtags; only suppress the auto-appended raw URL paragraph.
	withoutLink := pc
	withoutLink.LinkURL = ""
	if rendered := strings.TrimSpace(withoutLink.Render()); rendered != "" {
		return rendered
	}
	return strings.TrimSpace(pc.Render())
}

func splitEmbedTitleAndDesc(rendered string, hasValidLink bool) (title, desc string) {
	if rendered == "" {
		return "", ""
	}
	if idx := strings.IndexByte(rendered, '\n'); idx >= 0 {
		first := strings.TrimSpace(rendered[:idx])
		rest := strings.TrimSpace(rendered[idx+1:])
		if first != "" && rest != "" {
			return truncateRunes(stripMarkdownHeading(first), maxEmbedTitle), truncateRunes(rest, maxEmbedDescription)
		}
	}
	if hasValidLink && utf8.RuneCountInString(rendered) <= maxEmbedTitle {
		return stripMarkdownHeading(rendered), ""
	}
	return "", truncateRunes(rendered, maxEmbedDescription)
}

// stripMarkdownHeading removes a leading Markdown ATX heading marker (1–6 '#'
// characters followed by whitespace) from line. If stripping would leave an
// empty string, the original line is returned unchanged.
func stripMarkdownHeading(line string) string {
	trimmed := strings.TrimSpace(line)
	hashes := 0
	for hashes < len(trimmed) && trimmed[hashes] == '#' {
		hashes++
	}
	if hashes < 1 || hashes > 6 || hashes >= len(trimmed) {
		return line
	}
	r, size := utf8.DecodeRuneInString(trimmed[hashes:])
	if !unicode.IsSpace(r) {
		return line
	}
	cleaned := strings.TrimSpace(trimmed[hashes+size:])
	if cleaned == "" {
		return line
	}
	return cleaned
}

// buildCTAComponents returns a single ActionRow containing a link button when
// both CTALabel and a valid http(s) LinkURL are set.
func buildCTAComponents(pc publish.PostContent, st Settings) []ActionRowComponent {
	label := strings.TrimSpace(st.CTALabel)
	link := strings.TrimSpace(pc.LinkURL)
	if label == "" || !isHTTPURL(link) {
		return nil
	}
	return []ActionRowComponent{
		{
			Type: 1,
			Components: []ButtonComponent{
				{
					Type:  2,
					Style: 5,
					Label: truncateRunes(label, maxButtonLabel),
					URL:   link,
				},
			},
		},
	}
}

// buildThreadName derives a Discord thread/forum title (1–100 runes) from
// ThreadNameTemplate (supporting {{title}} and {{date}}) or the first line of
// the post content.
func buildThreadName(pc publish.PostContent, st Settings) string {
	title := firstNonEmptyLine(strings.ReplaceAll(pc.Text, publish.LinkPlaceholder, ""))
	if title == "" {
		title = firstNonEmptyLine(pc.Render())
	}
	if title == "" {
		title = defaultThreadName
	}

	if tmpl := strings.TrimSpace(st.ThreadNameTemplate); tmpl != "" {
		name := strings.ReplaceAll(tmpl, "{{title}}", title)
		name = strings.ReplaceAll(name, "{{date}}", time.Now().UTC().Format("2006-01-02"))
		name = strings.TrimSpace(name)
		if name != "" {
			return truncateRunes(name, maxThreadName)
		}
	}
	return truncateRunes(title, maxThreadName)
}

// buildMessagePayload builds the Discord message payload. When allowEmbed and
// st.UseEmbed are both true, the post is sent as a rich embed with empty
// content; otherwise it is sent as plain content. Always attaches
// allowed_mentions and attachment metadata (for alt-text).
// allowCTA should be true only when the caller will attach CTA button
// components (bot mode); non-application-owned webhooks cannot send components.
func buildMessagePayload(pc publish.PostContent, st Settings, allowEmbed, allowCTA bool) MessagePayload {
	payload := MessagePayload{
		AllowedMentions: buildAllowedMentions(st.AllowEveryoneMentions),
		Attachments:     buildAttachments(pc.Media),
	}
	if allowEmbed && st.UseEmbed {
		payload.Embeds = []Embed{buildRichEmbedWithCTA(pc, st, allowCTA)}
		payload.Content = ""
	} else {
		payload.Content = pc.Render()
	}
	return payload
}

func buildUploadFiles(media []publish.MediaAttachment) ([]UploadFile, error) {
	if len(media) == 0 {
		return nil, nil
	}
	files := make([]UploadFile, 0, len(media))
	for i, m := range media {
		data, err := m.Bytes()
		if err != nil {
			return nil, err
		}
		if int64(len(data)) > MaxFileBytes {
			return nil, publish.Permanent(publish.CodeInvalidContent,
				fmt.Sprintf("Medienanhang %d überschreitet die maximale Dateigröße für Discord (25 MiB).", i+1), nil)
		}
		ct := strings.TrimSpace(m.ContentType())
		if ct == "" {
			ct = "application/octet-stream"
		}
		files = append(files, UploadFile{
			Filename:    attachmentFilename(m, i),
			ContentType: ct,
			Data:        data,
		})
	}
	return files, nil
}

func isHTTPURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return false
	}
	return u.Scheme == "http" || u.Scheme == "https"
}

func firstNonEmptyLine(s string) string {
	for _, line := range strings.Split(s, "\n") {
		if t := strings.TrimSpace(line); t != "" {
			return t
		}
	}
	return ""
}

func truncateRunes(s string, max int) string {
	if max <= 0 {
		return ""
	}
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	if max == 1 {
		return string(r[:1])
	}
	return string(r[:max-1]) + "…"
}

func cleanTagIDs(ids []string) []string {
	if len(ids) == 0 {
		return nil
	}
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		if t := strings.TrimSpace(id); t != "" {
			out = append(out, t)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}
