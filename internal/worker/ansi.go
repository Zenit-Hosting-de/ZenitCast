package worker

import "unicode/utf8"

// ansiStripper removes terminal control sequences (CSI, OSC, DCS/APC/PM,
// charset selections, other ESC sequences) and control characters from a
// byte stream. It keeps state across Write calls, so sequences and UTF-8
// runes split between chunks are handled. "\r\n" and lone "\r" become
// "\n"; tabs and newlines are kept.
type ansiStripper struct {
	state     int
	pendingCR bool
	carry     []byte // incomplete UTF-8 rune at the end of the last chunk
}

const (
	stNormal = iota
	stEsc
	stCSI
	stString // OSC, DCS, APC, PM, SOS: until BEL or ST
	stStringEsc
	stCharset
)

// Strip processes a chunk and returns the visible text.
func (s *ansiStripper) Strip(p []byte) string {
	out := make([]byte, 0, len(p)+len(s.carry))
	out = append(out, s.carry...)
	s.carry = nil
	for _, b := range p {
		switch s.state {
		case stNormal:
			if s.pendingCR {
				s.pendingCR = false
				out = append(out, '\n')
				if b == '\n' {
					continue
				}
			}
			switch {
			case b == 0x1b:
				s.state = stEsc
			case b == '\r':
				s.pendingCR = true
			case b == '\n' || b == '\t':
				out = append(out, b)
			case b < 0x20 || b == 0x7f:
				// drop other control characters (BEL, BS, …)
			default:
				out = append(out, b)
			}
		case stEsc:
			switch b {
			case '[':
				s.state = stCSI
			case ']', 'P', 'X', '^', '_':
				s.state = stString
			case '(', ')', '*', '+', '-', '.', '/', '#', '%':
				s.state = stCharset
			default:
				s.state = stNormal
			}
		case stCSI:
			if b >= 0x40 && b <= 0x7e {
				s.state = stNormal
			}
		case stString:
			switch b {
			case 0x07:
				s.state = stNormal
			case 0x1b:
				s.state = stStringEsc
			}
		case stStringEsc:
			if b == '\\' {
				s.state = stNormal
			} else {
				s.state = stString
			}
		case stCharset:
			s.state = stNormal
		}
	}
	// Hold back an incomplete UTF-8 sequence at the end.
	for i := 1; i <= 3 && i <= len(out); i++ {
		c := out[len(out)-i]
		if c < 0x80 {
			break
		}
		if utf8.RuneStart(c) {
			if !utf8.FullRune(out[len(out)-i:]) {
				s.carry = append([]byte(nil), out[len(out)-i:]...)
				out = out[:len(out)-i]
			}
			break
		}
	}
	return string(out)
}

// Flush returns what is still buffered (a pending "\r", a partial rune) and
// resets the parser state.
func (s *ansiStripper) Flush() string {
	out := string(s.carry)
	s.carry = nil
	s.state = stNormal
	if s.pendingCR {
		s.pendingCR = false
		out += "\n"
	}
	return out
}
