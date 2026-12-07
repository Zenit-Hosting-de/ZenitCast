package publish

import "unicode"

// GraphemeLen counts user-perceived characters (extended grapheme clusters)
// of s, as Bluesky and Mastodon do for their character limits. It is a compact
// approximation of UAX #29 that handles combining marks, ZWJ emoji
// sequences, emoji modifiers and variation selectors, flag pairs, tag
// sequences, CR LF and Hangul syllables.
func GraphemeLen(s string) int {
	n := 0
	var prev rune
	riOpen := false
	for i, r := range s {
		if i > 0 && extendsCluster(prev, r, riOpen) {
			if isRegionalIndicator(r) {
				riOpen = false
			}
			prev = r
			continue
		}
		n++
		riOpen = isRegionalIndicator(r)
		prev = r
	}
	return n
}

func extendsCluster(prev, r rune, riOpen bool) bool {
	switch {
	case prev == '\r' && r == '\n':
		return true
	case prev == '\r' || prev == '\n':
		return false
	case unicode.In(r, unicode.Mn, unicode.Me, unicode.Mc):
		return true
	case r == 0x200D: // zero width joiner
		return true
	case prev == 0x200D && isPictographic(r):
		return true
	case r >= 0xFE00 && r <= 0xFE0F, r >= 0xE0100 && r <= 0xE01EF: // variation selectors
		return true
	case r >= 0x1F3FB && r <= 0x1F3FF: // emoji skin tone modifiers
		return true
	case r >= 0xE0020 && r <= 0xE007F: // tag characters (subdivision flags)
		return true
	case isRegionalIndicator(r) && riOpen:
		return true
	}
	return hangulExtends(prev, r)
}

func isRegionalIndicator(r rune) bool { return r >= 0x1F1E6 && r <= 0x1F1FF }

func isPictographic(r rune) bool {
	return (r >= 0x1F000 && r <= 0x1FAFF) || (r >= 0x2600 && r <= 0x27BF) || (r >= 0x2B00 && r <= 0x2BFF) ||
		r == 0x2764 || r == 0x2640 || r == 0x2642
}

type hangulType int

const (
	hNone hangulType = iota
	hL
	hV
	hT
	hLV
	hLVT
)

func hangul(r rune) hangulType {
	switch {
	case (r >= 0x1100 && r <= 0x115F) || (r >= 0xA960 && r <= 0xA97C):
		return hL
	case (r >= 0x1160 && r <= 0x11A7) || (r >= 0xD7B0 && r <= 0xD7C6):
		return hV
	case (r >= 0x11A8 && r <= 0x11FF) || (r >= 0xD7CB && r <= 0xD7FB):
		return hT
	case r >= 0xAC00 && r <= 0xD7A3:
		if (r-0xAC00)%28 == 0 {
			return hLV
		}
		return hLVT
	}
	return hNone
}

func hangulExtends(prev, r rune) bool {
	p, c := hangul(prev), hangul(r)
	switch p {
	case hL:
		return c == hL || c == hV || c == hLV || c == hLVT
	case hLV, hV:
		return c == hV || c == hT
	case hLVT, hT:
		return c == hT
	}
	return false
}
