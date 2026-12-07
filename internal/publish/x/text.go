package x

import (
	"regexp"
	"strings"
)

// Text weighting follows the twitter-text v3 configuration: code points in a
// few Latin/punctuation ranges weigh 1, everything else (CJK, most other
// scripts, emoji) weighs 2, and every URL counts as LinkLength regardless of
// its real length. The implementation is an approximation: it does not apply
// NFC normalization, emoji sequences are clustered heuristically and bare
// domains are only recognized for a list of common top-level domains.

// lightRanges are the code point ranges with weight 1 (twitter-text v3).
var lightRanges = [][2]rune{
	{0x0000, 0x10FF},
	{0x2000, 0x200D},
	{0x2010, 0x201F},
	{0x2032, 0x2037},
}

var (
	schemeURLRe = regexp.MustCompile(`(?i)https?://[^\s<>"]+`)
	bareURLRe   = regexp.MustCompile(`(?i)(^|[^\p{L}\p{N}@./_\-])((?:[a-z0-9](?:[a-z0-9\-]*[a-z0-9])?\.)+` +
		`(?:com|net|org|de|at|ch|eu|io|co|ai|app|dev|info|me|tv|uk|us|fr|it|es|nl|be|pl|ly|gg|xyz|online|shop|blog)\b` +
		`(?::[0-9]{1,5})?(?:/[^\s<>"]*)?)`)
)

// trailingPunct is stripped from the end of a detected URL, as twitter-text
// does; the stripped characters count normally.
const trailingPunct = `.,;:!?'"`

func splitURL(u string) (url, rest string) {
	end := len(u)
	for end > 0 {
		ch := u[end-1]
		if strings.IndexByte(trailingPunct, ch) >= 0 {
			end--
			continue
		}
		// Drop an unbalanced closing parenthesis ("(see https://a.b/c)").
		if ch == ')' && strings.Count(u[:end], "(") < strings.Count(u[:end], ")") {
			end--
			continue
		}
		break
	}
	return u[:end], u[end:]
}

// WeightedLength returns the length of s as X counts it against the
// 280-character limit (approximation of twitter-text v3).
func WeightedLength(s string) int {
	urls := 0
	s = schemeURLRe.ReplaceAllStringFunc(s, func(m string) string {
		_, rest := splitURL(m)
		urls++
		return " " + rest // a separator keeps bareURLRe from joining neighbors
	})
	s = bareURLRe.ReplaceAllStringFunc(s, func(m string) string {
		sub := bareURLRe.FindStringSubmatch(m)
		_, rest := splitURL(sub[2])
		urls++
		return sub[1] + " " + rest
	})
	// Each replacement inserted one separator space that must not count.
	return weightedRunes(s) - urls + urls*LinkLength
}

func weightedRunes(s string) int {
	n := 0
	rs := []rune(s)
	for i := 0; i < len(rs); i++ {
		r := rs[i]
		switch {
		case isZeroWidthEmojiPart(r):
			continue
		case isEmojiBase(r):
			n += 2
			i = skipEmojiSequence(rs, i)
		default:
			n += runeWeight(r)
		}
	}
	return n
}

func runeWeight(r rune) int {
	for _, rg := range lightRanges {
		if r >= rg[0] && r <= rg[1] {
			return 1
		}
	}
	return 2
}

// isZeroWidthEmojiPart reports runes that never count on their own:
// variation selectors and the combining keycap.
func isZeroWidthEmojiPart(r rune) bool {
	return r == 0xFE0E || r == 0xFE0F || r == 0x20E3
}

func isEmojiBase(r rune) bool {
	return (r >= 0x1F000 && r <= 0x1FAFF) || (r >= 0x2600 && r <= 0x27BF) || (r >= 0x2B00 && r <= 0x2BFF)
}

func isEmojiModifier(r rune) bool {
	return (r >= 0x1F3FB && r <= 0x1F3FF) || (r >= 0xE0020 && r <= 0xE007F)
}

func isRegionalIndicator(r rune) bool { return r >= 0x1F1E6 && r <= 0x1F1FF }

// skipEmojiSequence returns the index of the last rune of the emoji sequence
// starting at i: modifiers, variation selectors, tags, ZWJ-joined emoji and
// the second regional indicator of a flag belong to it.
func skipEmojiSequence(rs []rune, i int) int {
	if isRegionalIndicator(rs[i]) && i+1 < len(rs) && isRegionalIndicator(rs[i+1]) {
		return i + 1
	}
	for i+1 < len(rs) {
		next := rs[i+1]
		switch {
		case isZeroWidthEmojiPart(next) || isEmojiModifier(next):
			i++
		case next == 0x200D && i+2 < len(rs) && isEmojiBase(rs[i+2]):
			i += 2
		default:
			return i
		}
	}
	return i
}
