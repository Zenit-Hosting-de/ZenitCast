package publish

import "unicode"

type pictoState int

const (
	pictoNone pictoState = iota
	pictoSeen            // saw Extended_Pictographic optionally followed by Extend*
	pictoZWJ             // saw Extended_Pictographic Extend* ZWJ
)

// GraphemeLen counts user-perceived characters (extended grapheme clusters)
// of s, as Bluesky and Mastodon do for their character limits. It is a compact
// approximation of UAX #29 that handles combining marks, ZWJ emoji
// sequences, emoji modifiers and variation selectors, flag pairs, tag
// sequences, CR LF and Hangul syllables.
func GraphemeLen(s string) int {
	n := 0
	var prev rune
	riOpen := false
	picto := pictoNone
	for i, r := range s {
		if i > 0 && extendsCluster(prev, r, riOpen, picto) {
			riOpen = false
			switch {
			case r == 0x200D:
				if picto == pictoSeen {
					picto = pictoZWJ
				} else {
					picto = pictoNone
				}
			case isExtend(r):
				if picto != pictoSeen {
					picto = pictoNone
				}
			case picto == pictoZWJ && isPictographic(r):
				picto = pictoSeen
			default:
				picto = pictoNone
			}
			prev = r
			continue
		}
		n++
		riOpen = isRegionalIndicator(r)
		if isPictographic(r) {
			picto = pictoSeen
		} else {
			picto = pictoNone
		}
		prev = r
	}
	return n
}

func extendsCluster(prev, r rune, riOpen bool, picto pictoState) bool {
	switch {
	case prev == '\r' && r == '\n':
		return true
	case prev == '\r' || prev == '\n':
		return false
	case r == 0x200D: // zero width joiner
		return true
	case picto == pictoZWJ && isPictographic(r):
		return true
	case isExtend(r):
		return true
	case isRegionalIndicator(r) && riOpen:
		return true
	}
	return hangulExtends(prev, r)
}

func isExtend(r rune) bool {
	return unicode.In(r, unicode.Mn, unicode.Me, unicode.Mc) ||
		(r >= 0xFE00 && r <= 0xFE0F) ||
		(r >= 0xE0100 && r <= 0xE01EF) || // variation selectors
		(r >= 0x1F3FB && r <= 0x1F3FF) || // emoji skin tone modifiers
		(r >= 0xE0020 && r <= 0xE007F) // tag characters (subdivision flags)
}

func isRegionalIndicator(r rune) bool { return r >= 0x1F1E6 && r <= 0x1F1FF }

func isPictographic(r rune) bool {
	return (r >= 0x1F000 && r <= 0x1FAFF) ||
		(r >= 0x2600 && r <= 0x27BF) ||
		(r >= 0x2B00 && r <= 0x2BFF) ||
		r == 0x00A9 || r == 0x00AE ||
		r == 0x203C || r == 0x2049 ||
		r == 0x2122 || r == 0x2139 ||
		(r >= 0x2194 && r <= 0x2199) ||
		(r >= 0x21A9 && r <= 0x21AA) ||
		(r >= 0x231A && r <= 0x231B) ||
		r == 0x2328 || r == 0x23CF ||
		(r >= 0x23E9 && r <= 0x23F3) ||
		(r >= 0x23F8 && r <= 0x23FA) ||
		r == 0x24C2 ||
		(r >= 0x25AA && r <= 0x25AB) ||
		r == 0x25B6 || r == 0x25C0 ||
		(r >= 0x25FB && r <= 0x25FE) ||
		(r >= 0x2934 && r <= 0x2935) ||
		r == 0x3030 || r == 0x303D ||
		r == 0x3297 || r == 0x3299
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
