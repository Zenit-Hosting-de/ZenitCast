package linkedin

import (
	"regexp"
	"strings"
)

// reservedChars must be backslash-escaped in LinkedIn "little text" (the
// format of the commentary field); unescaped they can make LinkedIn drop
// parts of the text.
const reservedChars = `\|{}@[]()<>#*_~`

// hashtagRe matches hashtags like publish.PostContent.Render recognizes them.
var hashtagRe = regexp.MustCompile(`(^|[^\p{L}\p{N}_&/])#([\p{L}\p{N}_]+)`)

// EscapeCommentary converts plain text into LinkedIn little text: hashtags
// become {hashtag|\#|tag} templates, every other reserved character is
// escaped with a backslash.
func EscapeCommentary(s string) string {
	var b strings.Builder
	last := 0
	for _, m := range hashtagRe.FindAllStringSubmatchIndex(s, -1) {
		// m[2]:m[3] is the prefix group, m[4]:m[5] the tag without '#'.
		b.WriteString(escapeLittle(s[last:m[3]]))
		b.WriteString(`{hashtag|\#|`)
		b.WriteString(escapeLittle(s[m[4]:m[5]]))
		b.WriteString("}")
		last = m[5]
	}
	b.WriteString(escapeLittle(s[last:]))
	return b.String()
}

func escapeLittle(s string) string {
	if !strings.ContainsAny(s, reservedChars) {
		return s
	}
	var b strings.Builder
	b.Grow(len(s) + 8)
	for _, r := range s {
		if strings.ContainsRune(reservedChars, r) {
			b.WriteByte('\\')
		}
		b.WriteRune(r)
	}
	return b.String()
}
