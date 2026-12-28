package brand

import (
	"fmt"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
)

// Warning codes emitted by CheckStyleRules.
const (
	WarningStyleEmoji        = "style-emoji"
	WarningStyleEmDash       = "style-em-dash"
	WarningStyleAllCapsLabel = "style-all-caps"
	WarningStyleNumberFormat = "style-number-format"
)

var (
	reURLOrPlaceholder = regexp.MustCompile(`https?://\S+|\{\{[^}]*\}\}`)
	reHashtag          = regexp.MustCompile(`#[\p{L}\p{N}_]+`)
	reDecimalDotUnit   = regexp.MustCompile(`\b\d+\.(\d{1,2})[\s\x{00a0}\x{202f}]*(?:€|%|(?:EUR|GHz|MHz|Gbit/s|Mbit/s|Gbit|Mbit|KiB|MiB|GiB|GB|MB|TB|ms|Sek(?:unden)?|Min(?:uten)?)\b)`)
	reNoSpaceUnit      = regexp.MustCompile(`\d+(?:,\d+)?(?:%|€)`)
	reAllCapsWord      = regexp.MustCompile(`(?:^|[^\p{L}\p{N}_])([\p{Lu}]{3,}(:)?)(?:$|[^\p{L}\p{N}_])`)
)

// allowedAcronyms are standard technical, legal, and domain abbreviations that
// are legitimately written in uppercase and must not trigger WarningStyleAllCapsLabel.
var allowedAcronyms = map[string]bool{
	"CPU": true, "RAM": true, "NVME": true, "SSD": true, "HDD": true,
	"DDOS": true, "API": true, "URL": true, "SSL": true, "TLS": true,
	"DNS": true, "FTP": true, "SFTP": true, "SSH": true, "FAQ": true,
	"VPS": true, "VDS": true, "GBIT": true, "MBIT": true, "GHZ": true,
	"MHZ": true, "UTC": true, "MESZ": true, "MEZ": true, "CET": true, "CEST": true, "EUR": true,
	"USD": true, "CTA": true, "SEO": true, "UTM": true, "HTTP": true,
	"HTTPS": true, "JSON": true, "XML": true, "RSS": true, "HTML": true,
	"CSS": true, "PDF": true, "PNG": true, "JPG": true, "JPEG": true,
	"WEBP": true, "SQL": true, "CLI": true, "SLA": true, "KVM": true,
	"ECC": true, "DDR": true, "PCI": true, "PCIE": true, "AMD": true,
	"EPYC": true, "RAID": true, "TCP": true, "UDP": true, "NAT": true,
	"VPN": true, "ISO": true, "DSGVO": true, "GDPR": true, "AGB": true,
	"MWST": true, "BGB": true, "GMBH": true, "ARK": true, "FPS": true,
	"TPS": true, "PHP": true, "JVM": true, "JDK": true, "SMP": true,
	"CSV": true, "YAML": true, "TOML": true, "SVG": true, "GIF": true,
	"MP4": true, "CPU0": true, "IMAP": true, "SMTP": true, "SPF": true,
	"DKIM": true, "DMARC": true, "HMAC": true, "SHA": true, "RSA": true,
	"CDN": true, "ICMP": true, "BGP": true, "VLAN": true, "LXC": true,
	"GPU": true, "APU": true, "BIOS": true, "UEFI": true, "NTP": true,
	"UUID": true, "MIME": true, "CORS": true, "CSRF": true, "OAUTH": true,
	"SAML": true, "OIDC": true, "RBAC": true, "MFA": true, "TTL": true,
	"IOPS": true, "LAN": true, "WAN": true, "IDE": true, "SDK": true,
	"RGB": true, "SRV": true, "TTS": true, "SFX": true,
}

// CheckStyleRules checks text against the configured deterministic style rules
// and returns one domain.Warning per violated category. The result is always
// non-nil (empty slice when clean).
func CheckStyleRules(text string, rules StyleRules) []domain.Warning {
	out := []domain.Warning{}
	if rules.ForbidEmojis && HasEmoji(text) {
		out = append(out, domain.Warning{
			Code:    WarningStyleEmoji,
			Message: "Emojis sind laut Stilregeln nicht erlaubt.",
		})
	}
	if rules.ForbidEmDash && HasEmDash(text) {
		out = append(out, domain.Warning{
			Code:    WarningStyleEmDash,
			Message: "Gedankenstriche als Satzbau sind laut Stilregeln nicht erlaubt.",
		})
	}
	if rules.ForbidAllCapsLabels {
		if hits := FindAllCapsLabels(text); len(hits) > 0 {
			out = append(out, domain.Warning{
				Code:    WarningStyleAllCapsLabel,
				Message: fmt.Sprintf("Versal-Labels gefunden (%s). Nutze normale Groß- und Kleinschreibung.", strings.Join(hits, ", ")),
			})
		}
	}
	if rules.RequireGermanNumberFormat {
		if hits := FindNonGermanNumberFormats(text); len(hits) > 0 {
			out = append(out, domain.Warning{
				Code:    WarningStyleNumberFormat,
				Message: fmt.Sprintf("Zahlenformat prüfen (%s). Nutze Komma und Leerzeichen vor Einheit oder Währung (z. B. 1,98 €, 100 %%).", strings.Join(hits, ", ")),
			})
		}
	}
	return out
}

// HasEmoji reports whether text contains emoji or pictographic symbols.
// Standard typography punctuation (€, „, “, –, —, •, §, °, ©, ®, ™) is allowed.
func HasEmoji(text string) bool {
	for _, r := range text {
		if isEmojiRune(r) {
			return true
		}
	}
	return false
}

func isEmojiRune(r rune) bool {
	switch {
	case r >= 0x1F300 && r <= 0x1FAFF: // Misc symbols/pictographs, emoticons, transport, supplemental
		return true
	case r >= 0x1F1E6 && r <= 0x1F1FF: // Regional indicator symbols (flags)
		return true
	case r >= 0x1F000 && r <= 0x1F02F: // Mahjong tiles
		return true
	case r >= 0x1F0A0 && r <= 0x1F0FF: // Playing cards
		return true
	case r >= 0x2600 && r <= 0x26FF: // Misc symbols (sun, warning, check boxes, etc.)
		return true
	case r >= 0x2700 && r <= 0x27BF: // Dingbats
		return true
	case r == 0x231A || r == 0x231B || r == 0x23E9 || r == 0x23EA || r == 0x23EB || r == 0x23EC ||
		r == 0x23F0 || r == 0x23F3 || r == 0x25FD || r == 0x25FE || r == 0x2B50 || r == 0x2B55 ||
		r == 0x3030 || r == 0x303D || r == 0x3297 || r == 0x3299:
		return true
	case r == 0xFE0F || r == 0x20E3: // Emoji variation selector / combining enclosing keycap
		return true
	}
	return false
}

// HasEmDash reports whether text contains an em dash (U+2014) or a spaced en
// dash (" – ") used as sentence-break punctuation.
func HasEmDash(text string) bool {
	if strings.ContainsRune(text, '\u2014') {
		return true
	}
	for i := 0; i < len(text); {
		r, size := utf8.DecodeRuneInString(text[i:])
		if r == '\u2013' {
			var prev, next rune
			if i > 0 {
				prev, _ = utf8.DecodeLastRuneInString(text[:i])
			}
			if i+size < len(text) {
				next, _ = utf8.DecodeRuneInString(text[i+size:])
			}
			if unicode.IsSpace(prev) && unicode.IsSpace(next) {
				return true
			}
		}
		i += size
	}
	return false
}

// FindAllCapsLabels returns unique uppercase label words (4+ letters, or 3+
// letters followed by ":") that are not recognized technical acronyms. URLs,
// placeholders and hashtags are ignored.
func FindAllCapsLabels(text string) []string {
	cleaned := stripURLsAndHashtags(text)
	seen := map[string]bool{}
	var out []string
	// Advance step-by-step so adjacent uppercase words separated by a single
	// space (like "JETZT SERVER MIETEN") are all inspected.
	search := cleaned
	for len(search) > 0 {
		idx := reAllCapsWord.FindStringSubmatchIndex(search)
		if idx == nil {
			break
		}
		full := search[idx[2]:idx[3]]
		hasColon := idx[4] >= 0 && idx[5] >= 0
		word := strings.TrimSuffix(full, ":")
		if !allowedAcronyms[word] {
			runeLen := utf8.RuneCountInString(word)
			if (hasColon || runeLen >= 4) && !seen[full] {
				seen[full] = true
				out = append(out, full)
			}
		}
		// Advance past the matched word itself, keeping the trailing delimiter
		// available as the leading boundary for the next word.
		next := idx[3]
		if next <= 0 {
			break
		}
		search = search[next:]
	}
	return out
}

// FindNonGermanNumberFormats returns unique tokens that use decimal-dot
// notation with units/currency or omit the space before "%" or "€". URLs,
// placeholders and hashtags are ignored.
func FindNonGermanNumberFormats(text string) []string {
	cleaned := stripURLsAndHashtags(text)
	seen := map[string]bool{}
	var out []string
	add := func(s string) {
		s = strings.TrimSpace(s)
		if s == "" || seen[s] {
			return
		}
		seen[s] = true
		out = append(out, s)
	}
	for _, m := range reDecimalDotUnit.FindAllString(cleaned, -1) {
		add(m)
	}
	for _, m := range reNoSpaceUnit.FindAllString(cleaned, -1) {
		add(m)
	}
	return out
}

func stripURLsAndHashtags(text string) string {
	s := reURLOrPlaceholder.ReplaceAllString(text, " ")
	s = reHashtag.ReplaceAllString(s, " ")
	return s
}
