package discord

import (
	"fmt"
	"net/url"
	"regexp"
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
	maxButtonURL             = 512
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
	omitTrailingLink := allowCTA && canAttachCTAButton(pc, st)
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
			return truncateRunes(stripMarkdownHeading(first), maxEmbedTitle), truncateRunesPreservingLink(rest, maxEmbedDescription)
		}
	}
	if hasValidLink && utf8.RuneCountInString(rendered) <= maxEmbedTitle {
		return stripMarkdownHeading(rendered), ""
	}
	return "", truncateRunesPreservingLink(rendered, maxEmbedDescription)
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

func canAttachCTAButton(pc publish.PostContent, st Settings) bool {
	link := strings.TrimSpace(pc.LinkURL)
	return strings.TrimSpace(st.CTALabel) != "" && isHTTPURL(link) && len(link) <= maxButtonURL
}

// buildCTAComponents returns a single ActionRow containing a link button when
// both CTALabel and a valid http(s) LinkURL within Discord's 512-char limit are set.
func buildCTAComponents(pc publish.PostContent, st Settings) []ActionRowComponent {
	return buildMessageComponents(pc, st, PostOptions{})
}

// buildMessageComponents combines the optional CTA link button (when both
// st.CTALabel and a valid LinkURL are set) with interactive community buttons
// from opt in a single Discord action row (max 5 buttons).
func buildMessageComponents(pc publish.PostContent, st Settings, opt PostOptions) []ActionRowComponent {
	var ctaLabel, ctaURL string
	if canAttachCTAButton(pc, st) {
		ctaLabel = st.CTALabel
		ctaURL = pc.LinkURL
	}
	return BuildInteractiveComponents(ctaLabel, ctaURL, opt)
}

// buildThreadName derives a Discord thread/forum title (1–100 runes) from
// ThreadNameTemplate (supporting {{title}} and {{date}}). For forum channels
// without a template, it extracts a clean headline/sentence (stripping markdown
// prefixes and collapsing whitespace).
func buildThreadName(pc publish.PostContent, st Settings) string {
	chType := strings.ToLower(strings.TrimSpace(st.ChannelType))
	tmpl := strings.TrimSpace(st.ThreadNameTemplate)
	if chType == ChannelTypeForum && tmpl == "" {
		return extractForumTitle(pc)
	}

	title := firstNonEmptyLine(strings.ReplaceAll(pc.Text, publish.LinkPlaceholder, ""))
	if title == "" {
		title = firstNonEmptyLine(pc.Render())
	}
	if title == "" {
		title = defaultThreadName
	}

	if tmpl != "" {
		name := strings.NewReplacer(
			"{{title}}", title,
			"{{date}}", time.Now().UTC().Format("2006-01-02"),
		).Replace(tmpl)
		name = strings.TrimSpace(name)
		if name != "" {
			return truncateRunes(name, maxThreadName)
		}
	}
	return truncateRunes(title, maxThreadName)
}

func extractForumTitle(pc publish.PostContent) string {
	title := firstForumHeadline(strings.ReplaceAll(pc.Text, publish.LinkPlaceholder, ""))
	if title == "" {
		title = firstForumHeadline(pc.Render())
	}
	if title == "" {
		title = defaultThreadName
	}
	return truncateRunes(title, maxThreadName)
}

func firstForumHeadline(s string) string {
	for _, raw := range strings.Split(s, "\n") {
		cleaned := stripMarkdownPrefixes(raw)
		if isMarkdownOnlyLine(cleaned) {
			continue
		}
		collapsed := collapseWhitespace(cleaned)
		if collapsed == "" {
			continue
		}
		return firstSentence(collapsed)
	}
	return ""
}

func stripMarkdownPrefixes(line string) string {
	s := strings.TrimSpace(line)
	for s != "" {
		if stripped := stripMarkdownHeading(s); stripped != s {
			s = strings.TrimSpace(stripped)
			continue
		}
		if strings.HasPrefix(s, ">") {
			rest := strings.TrimLeft(s[1:], " \t")
			if rest != s[1:] || strings.HasPrefix(rest, ">") {
				s = rest
				continue
			}
		}
		r, size := utf8.DecodeRuneInString(s)
		if r == '-' || r == '*' || r == '+' || r == '•' || r == '–' || r == '—' {
			if after := s[size:]; after != "" {
				if nr, _ := utf8.DecodeRuneInString(after); unicode.IsSpace(nr) {
					s = strings.TrimSpace(after)
					continue
				}
			}
		}
		i := 0
		for i < len(s) && s[i] >= '0' && s[i] <= '9' {
			i++
		}
		if i > 0 && i < len(s) && (s[i] == '.' || s[i] == ')') {
			if after := s[i+1:]; after != "" {
				if nr, _ := utf8.DecodeRuneInString(after); unicode.IsSpace(nr) {
					s = strings.TrimSpace(after)
					continue
				}
			}
		}
		break
	}
	return s
}

func isMarkdownOnlyLine(s string) bool {
	if s == "" {
		return true
	}
	for _, r := range s {
		switch r {
		case '#', '-', '*', '_', '=', '>', '•', '–', '—', '+':
		default:
			if !unicode.IsSpace(r) {
				return false
			}
		}
	}
	return true
}

func collapseWhitespace(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

func firstSentence(s string) string {
	runes := []rune(s)
	for i := 0; i < len(runes); i++ {
		r := runes[i]
		if r != '.' && r != '!' && r != '?' {
			continue
		}
		if i+1 < len(runes) && unicode.IsSpace(runes[i+1]) {
			if r == '.' && isSentenceAbbrev(runes[:i]) {
				continue
			}
			return strings.TrimSpace(string(runes[:i+1]))
		}
	}
	return s
}

func isSentenceAbbrev(before []rune) bool {
	end := len(before)
	start := end
	for start > 0 && !unicode.IsSpace(before[start-1]) {
		start--
	}
	word := strings.ToLower(string(before[start:end]))
	if word == "" {
		return true
	}
	wr := []rune(word)
	if len(wr) == 1 {
		return true
	}
	allDigits := true
	for _, r := range wr {
		if !unicode.IsDigit(r) {
			allDigits = false
			break
		}
	}
	if allDigits {
		return true
	}
	switch word {
	case "dr", "prof", "mr", "mrs", "ms", "st", "vs", "nr", "ca", "bzw", "usw", "etc", "inkl", "ggf":
		return true
	}
	return false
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
		payload.Content = truncateRunesPreservingLink(pc.Render(), MaxLength)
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
		ct := sanitizeContentType(m.ContentType())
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

var discordURLRe = regexp.MustCompile(`https?://[^\s<>"]+`)

func hasURLBoundary(s string, start int) bool {
	if start <= 0 {
		return true
	}
	prev, _ := utf8.DecodeLastRuneInString(s[:start])
	return !unicode.IsLetter(prev) && !unicode.IsDigit(prev) && prev != '_'
}

func truncateRunesPreservingLink(s string, max int) string {
	if max <= 0 {
		return ""
	}
	if utf8.RuneCountInString(s) <= max {
		return s
	}
	trimmed := strings.TrimRightFunc(s, unicode.IsSpace)
	if trimmed == "" {
		return truncateRunesSafe(s, max)
	}
	if utf8.RuneCountInString(trimmed) <= max {
		return trimmed
	}
	if locs := discordURLRe.FindAllStringIndex(trimmed, -1); len(locs) > 0 {
		last := locs[len(locs)-1]
		if last[1] == len(trimmed) && hasURLBoundary(trimmed, last[0]) {
			link := trimmed[last[0]:last[1]]
			if isHTTPURL(link) {
				body := strings.TrimRightFunc(trimmed[:last[0]], unicode.IsSpace)
				if body == "" {
					return truncateRunes(link, max)
				}
				linkRunes := utf8.RuneCountInString(link)
				if linkRunes > max {
					return truncateRunesSafe(body, max)
				}
				origSep := trimmed[len(body):last[0]]
				sep := " "
				switch {
				case strings.Count(origSep, "\n") >= 2:
					sep = "\n\n"
				case strings.Contains(origSep, "\n"):
					sep = "\n"
				}
				budget := max - utf8.RuneCountInString(sep) - linkRunes
				if budget >= 1 {
					if budget == 1 {
						return "…" + sep + link
					}
					return truncateRunesSafe(body, budget) + sep + link
				}
				return link
			}
		}
	}
	return truncateRunesSafe(trimmed, max)
}

func truncateRunesSafe(s string, max int) string {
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
	cut := max - 1
	for _, loc := range discordURLRe.FindAllStringIndex(s, -1) {
		start := utf8.RuneCountInString(s[:loc[0]])
		end := utf8.RuneCountInString(s[:loc[1]])
		if start > 0 && start < cut && cut < end {
			cut = start
			break
		}
	}
	prefix := strings.TrimRightFunc(string(r[:cut]), unicode.IsSpace)
	if prefix == "" {
		return string(r[:max-1]) + "…"
	}
	return prefix + "…"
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
	return strings.TrimRightFunc(string(r[:max-1]), unicode.IsSpace) + "…"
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

func normalizeForumTagIDs(ids []string) []string {
	if len(ids) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(ids))
	out := make([]string, 0, min(len(ids), maxForumTags))
	for _, id := range ids {
		t := strings.TrimSpace(id)
		if t == "" || seen[t] || validateSnowflake(t) != nil {
			continue
		}
		seen[t] = true
		out = append(out, t)
		if len(out) >= maxForumTags {
			break
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}
