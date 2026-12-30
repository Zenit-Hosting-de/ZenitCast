package provider

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

const defaultFallbackVoiceoverMaxWords = 38

var (
	reHTMLBlockTag      = regexp.MustCompile(`(?i)<\s*(?:br\s*/?|/\s*(?:p|div|li|h[1-6]|tr|section|article|blockquote))\s*>`)
	reHTMLTag           = regexp.MustCompile(`</?[a-zA-Z][a-zA-Z0-9-]*(?:\s[^<>]*)?/?>`)
	reMarkdownImage     = regexp.MustCompile(`!\[[^\]]*\]\([^)]*\)`)
	reMarkdownLink      = regexp.MustCompile(`\[([^\]]+)\]\((?:https?://|www\.|mailto:|/)[^)]*\)`)
	reCodeFenceLine     = regexp.MustCompile("(?m)^[ \t]*```[^\\n]*$")
	reInlineCode        = regexp.MustCompile("`([^`]*)`")
	reMarkdownHeading   = regexp.MustCompile(`^[ \t]*#{1,6}[ \t]+`)
	reMarkdownBullet    = regexp.MustCompile(`^[ \t]*(?:[-*+•·→▸▹▪▫‣⁃]|–|—)[ \t]+`)
	reLeadingArrowSym   = regexp.MustCompile(`^[ \t]*[•·→▸▹▪▫‣⁃]+[ \t]*`)
	reInlineBulletSym   = regexp.MustCompile(`[•·→▸▹▪▫‣⁃]+`)
	reItalicAsterisk    = regexp.MustCompile(`\*([^*\n]+)\*`)
	reItalicUnderscore  = regexp.MustCompile(`(^|[\s(\["„‚])_([^_\s\n][^_\n]*?)_($|[\s.,!?;:)\]"“”’])`)
	reURL               = regexp.MustCompile(`(?i)\b(?:https?://|www\.|mailto:)[^\s<>()\[\]"']+`)
	reZenitHandle       = regexp.MustCompile(`(?i)(^|[^A-Za-z0-9._%+-])@zenit(?:[._]?hosting)\b`)
	reGenericMention    = regexp.MustCompile(`(^|[^A-Za-z0-9._%+-])@[A-Za-z0-9_](?:[A-Za-z0-9_.-]*[A-Za-z0-9_])?`)
	reParenCue          = regexp.MustCompile(`\(([^()\n]{1,80})\)`)
	reBracketCue        = regexp.MustCompile(`\[([^\[\]\n]{1,80})\]`)
	reStageCueTimestamp = regexp.MustCompile(`^(?:\d{1,2}:\d{2}(?::\d{2})?|\d+(?:[.,]\d+)?\s*(?:s|sek|sekunden?|ms))$`)
	reKeycapEmoji       = regexp.MustCompile(`[0-9#*]\x{FE0F}?\x{20E3}`)

	reHashtagOnlyLine   = regexp.MustCompile(`^[ \t]*(?:#[\p{L}][\p{L}\p{N}_-]*[ \t,|/]*)+$`)
	reTrailingTagsAfter = regexp.MustCompile(`([.!?])[ \t]+(?:#[\p{L}][\p{L}\p{N}_-]*[ \t.,!?;:|/]*)+$`)
	reTrailingMultiTags = regexp.MustCompile(`[ \t]+(?:#[\p{L}][\p{L}\p{N}_-]*[ \t,|/]*){2,}[.!?]*$`)
	reTrailingBareTag   = regexp.MustCompile(`[ \t]+#[\p{L}][\p{L}\p{N}_-]*$`)
	reInlineHashtag     = regexp.MustCompile(`#([\p{L}][\p{L}\p{N}_-]*)`)

	reZenitDomain = regexp.MustCompile(`(?i)zenit-hosting\.de`)
	reDecimalEuro = regexp.MustCompile(`(\d+),(\d+)\s*€`)
	reIntegerEuro = regexp.MustCompile(`(\d+)\s*€`)
	reNumGbits    = regexp.MustCompile(`(?i)(\d+(?:[.,]\d+)?)\s*gbit/s`)
	reBareGbits   = regexp.MustCompile(`(?i)gbit/s`)
	reNumMbits    = regexp.MustCompile(`(?i)(\d+(?:[.,]\d+)?)\s*mbit/s`)
	reBareMbits   = regexp.MustCompile(`(?i)mbit/s`)
	re247         = regexp.MustCompile(`24\s*/\s*7`)
	reNumMS       = regexp.MustCompile(`(?i)(\d+(?:[.,]\d+)?)\s*ms`)
	reNumGB       = regexp.MustCompile(`(?i)(\d+(?:[.,]\d+)?)\s*gb`)
	reNumTB       = regexp.MustCompile(`(?i)(\d+(?:[.,]\d+)?)\s*tb`)
	reNumMB       = regexp.MustCompile(`(?i)(\d+(?:[.,]\d+)?)\s*mb`)
	reNumPercent  = regexp.MustCompile(`(\d+(?:[.,]\d+)?)\s*%`)
	reVCPU        = regexp.MustCompile(`(?i)vcpu`)
	reNVMe        = regexp.MustCompile(`(?i)nvme`)
	reDDoS        = regexp.MustCompile(`(?i)ddos`)
	reSSD         = regexp.MustCompile(`(?i)ssd`)
	reRAM         = regexp.MustCompile(`(?i)ram`)
	reCPU         = regexp.MustCompile(`(?i)cpu`)
	reFPS         = regexp.MustCompile(`(?i)fps`)
	reAbbrZB      = regexp.MustCompile(`(?i)z\.\s*b\.`)
	reAbbrInkl    = regexp.MustCompile(`(?i)inkl\.`)
	reAbbrZzgl    = regexp.MustCompile(`(?i)zzgl\.`)
	reAbbrCa      = regexp.MustCompile(`(?i)ca\.`)
	reAbbrBzw     = regexp.MustCompile(`(?i)bzw\.`)
	reEnEmDash    = regexp.MustCompile(`\s*[–—]\s*`)
	reAmpersand   = regexp.MustCompile(`\s*&\s*`)

	reWhitespace        = regexp.MustCompile(`\s+`)
	reSpaceBeforePunct  = regexp.MustCompile(` +([.,!?;:])`)
	reMultiDots         = regexp.MustCompile(`\.{2,}`)
	reMultiExclam       = regexp.MustCompile(`!{2,}`)
	reMultiQuestion     = regexp.MustCompile(`\?{2,}`)
	reMixedEndPunct     = regexp.MustCompile(`[!?]{2,}`)
	reMultiComma        = regexp.MustCompile(`,{2,}`)
	reMultiSemicolon    = regexp.MustCompile(`;{2,}`)
	reMultiColon        = regexp.MustCompile(`:{2,}`)
	reCommaBeforeEnd    = regexp.MustCompile(`[,;:]\s*([.!?])`)
	reEndBeforeComma    = regexp.MustCompile(`([.!?])\s*[,;:]`)
	reMissingSpaceAfter = regexp.MustCompile(`([.,!?;:])([\p{L}])`)

	reShortDomainOnly = regexp.MustCompile(`(?i)^(?:https?://)?(?:www\.)?([a-z0-9-]+\.[a-z]{2,})/?$`)
	reDanglingPrep    = regexp.MustCompile(`(?i)(?:^|\s)(?:auf|unter|bei|über|im|in|zu|für|via)\s*$`)
)

var stageCueExact = map[string]struct{}{
	"musik": {}, "music": {}, "hintergrundmusik": {}, "bg-musik": {}, "bgm": {},
	"beat": {}, "beat drop": {}, "drop": {}, "jingle": {}, "melodie": {},
	"pause": {}, "kurze pause": {}, "lange pause": {}, "stille": {}, "silence": {},
	"break": {}, "atem": {}, "atempause": {}, "atmet": {}, "atmet ein": {}, "atmet aus": {},
	"lacht": {}, "lachen": {}, "lächelt": {}, "grinst": {}, "kichert": {}, "schmunzelt": {},
	"seufzt": {}, "flüstert": {}, "räuspert sich": {}, "hustet": {}, "zwinkert": {},
	"laugh": {}, "laughs": {}, "laughter": {}, "sigh": {}, "sighs": {},
	"whisper": {}, "whispers": {}, "chuckle": {}, "smiles": {},
	"applaus": {}, "applause": {}, "jubel": {}, "klatschen": {},
	"sfx": {}, "sound": {}, "soundeffekt": {}, "sound effect": {}, "effekt": {},
	"whoosh": {}, "swoosh": {}, "pop": {}, "ding": {}, "klick": {}, "click": {},
	"plopp": {}, "boom": {}, "chime": {}, "glocke": {},
	"intro": {}, "outro": {}, "hook": {}, "cta": {}, "schnitt": {}, "cut": {},
	"zoom": {}, "fade": {}, "fade in": {}, "fade out": {}, "einblendung": {}, "ausblendung": {},
	"übergang": {}, "transition": {}, "b-roll": {}, "broll": {}, "overlay": {}, "texteinblendung": {},
	"leise": {}, "leiser": {}, "laut": {}, "lauter": {}, "ruhig": {},
	"schnell": {}, "schneller": {}, "langsam": {}, "langsamer": {},
	"betont": {}, "begeistert": {}, "enthusiastisch": {}, "energisch": {},
	"freundlich": {}, "ernst": {}, "dramatisch": {}, "ironisch": {}, "fröhlich": {}, "warm": {},
	"off-text": {}, "voiceover": {}, "regie": {}, "sprechernotiz": {},
}

var stageCuePrefixes = []string{
	"musik ", "musik:", "music ", "music:", "hintergrundmusik ", "hintergrundmusik:",
	"pause ", "pause:", "kurze pause ", "lange pause ",
	"sfx ", "sfx:", "sound ", "sound:", "soundeffekt ", "soundeffekt:",
	"beat ", "beat:", "regie:", "regie ", "szene ", "scene ", "cut ", "fade ",
	"b-roll ", "b-roll:", "overlay ", "overlay:", "voiceover:", "off-text:",
}

// NormalizeGermanSpeechText cleans and expands raw German marketing/social copy
// into natural, human-sounding TTS input for Piper, ElevenLabs, and OpenAI.
func NormalizeGermanSpeechText(raw string) string {
	s := strings.ToValidUTF8(raw, "")
	if strings.TrimSpace(s) == "" {
		return ""
	}

	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	s = normalizeUnicodeSpaces(s)

	// 1. Strip HTML tags and decode common HTML entities.
	s = reHTMLBlockTag.ReplaceAllString(s, "\n\n")
	s = reHTMLTag.ReplaceAllString(s, "")
	s = decodeBasicHTMLEntities(s)

	// 2. Unwrap Markdown links and drop Markdown images.
	s = reMarkdownImage.ReplaceAllString(s, "")
	s = reMarkdownLink.ReplaceAllString(s, "$1")

	// 3. Strip parenthetical and bracketed stage cues such as (Musik), [Pause], (lacht).
	s = stripStageCues(s)

	// 4. Strip URLs (https://..., http://..., www...., mailto:...) while preserving trailing sentence punctuation.
	s = stripURLs(s)

	// 5. Handle @mentions: read @zenit.hosting naturally, drop other handles.
	s = reZenitHandle.ReplaceAllString(s, "${1}Zenit Hosting")
	s = reGenericMention.ReplaceAllString(s, "${1}")

	// 6. Clean per-line markdown formatting, emojis, bullets, headings, and hashtag-only lines.
	s = cleanLinesAndMarkdown(s)

	// 7. Drop standalone trailing hashtag tails and unwrap remaining inline #hashtags.
	s = stripHashtags(s)

	// 8. Expand German hosting, pricing, tech, and abbreviation tokens for natural TTS.
	s = expandGermanHostingTokens(s)

	// 9. Collapse repeated punctuation/whitespace, trim, and guarantee terminal punctuation.
	return finalizeSpeechPunctuation(s)
}

// TrimSpeechToWordBudget limits text to at most maxWords words without splitting
// UTF-8 runes. If maxWords <= 0, text is returned unchanged. When truncation is
// required, it cuts at the last complete sentence boundary within maxWords, or
// at the word boundary plus "." if the first sentence exceeds maxWords.
func TrimSpeechToWordBudget(text string, maxWords int) string {
	if maxWords <= 0 {
		return text
	}
	valid := strings.ToValidUTF8(text, "")
	words := strings.Fields(valid)
	if len(words) == 0 {
		return ""
	}
	if len(words) <= maxWords {
		return strings.TrimSpace(valid)
	}

	window := words[:maxWords]
	lastSentenceEnd := -1
	for i, w := range window {
		if endsWithSentencePunct(w) {
			lastSentenceEnd = i
		}
	}
	if lastSentenceEnd >= 0 {
		return strings.Join(window[:lastSentenceEnd+1], " ")
	}

	trimmed := make([]string, len(window))
	copy(trimmed, window)
	for len(trimmed) > 0 {
		last := strings.TrimRightFunc(trimmed[len(trimmed)-1], func(r rune) bool {
			return r == ',' || r == ';' || r == ':' || r == '-' || r == '–' || r == '—' || r == '/' || r == '(' || r == '['
		})
		if last == "" {
			trimmed = trimmed[:len(trimmed)-1]
			continue
		}
		trimmed[len(trimmed)-1] = last
		break
	}
	if len(trimmed) == 0 {
		return ""
	}
	out := strings.Join(trimmed, " ")
	if !endsWithSentencePunct(out) {
		out += "."
	}
	return out
}

// BuildFallbackVoiceoverScript composes a punchy, natural German Reel narration
// (targeting 25–38 words, ~12–15s spoken) from card.Spec-like text fields,
// then runs NormalizeGermanSpeechText and TrimSpeechToWordBudget(..., 38).
func BuildFallbackVoiceoverScript(headline, headlineAccent, summary string, highlights []string, cta string) string {
	hook := composeVoiceoverHook(headline, headlineAccent)
	ctaClean := cleanVoiceoverCTA(cta)
	summaryClean := strings.TrimSpace(summary)

	var parts []string
	usedWords := 0

	if hook != "" {
		hookNorm := NormalizeGermanSpeechText(hook)
		if hookNorm != "" {
			parts = append(parts, ensureSentenceEnd(hook))
			usedWords += wordCount(hookNorm)
		}
	}

	ctaWords := 0
	if ctaClean != "" {
		if ctaNorm := NormalizeGermanSpeechText(ctaClean); ctaNorm != "" {
			ctaWords = wordCount(ctaNorm)
		} else {
			ctaClean = ""
		}
	}

	// Reserve budget for CTA when selecting facts so the CTA survives the 38-word cap.
	factBudget := defaultFallbackVoiceoverMaxWords - usedWords - ctaWords

	usedSummary := false
	if summaryClean != "" {
		if summaryNorm := NormalizeGermanSpeechText(summaryClean); summaryNorm != "" {
			summaryWords := wordCount(summaryNorm)
			switch {
			case factBudget <= 0 || summaryWords <= factBudget:
				parts = append(parts, ensureSentenceEnd(summaryClean))
				usedWords += summaryWords
				usedSummary = true
			case firstSentenceFits(summaryNorm, factBudget):
				trimmedSummary := TrimSpeechToWordBudget(summaryNorm, factBudget)
				parts = append(parts, trimmedSummary)
				usedWords += wordCount(trimmedSummary)
				usedSummary = true
			default:
				// Single-sentence summary exceeds factBudget: prefer complete highlights if available,
				// otherwise trim the summary cleanly at the word budget.
				existingLower := strings.ToLower(NormalizeGermanSpeechText(strings.Join(parts, " ")))
				if hl := selectVoiceoverHighlights(highlights, existingLower, true, factBudget); len(hl) > 0 {
					if factText := formatVoiceoverHighlights(hl); factText != "" {
						parts = append(parts, factText)
						usedWords += wordCount(NormalizeGermanSpeechText(factText))
						usedSummary = true
						highlights = nil
					}
				}
				if !usedSummary && factBudget >= 4 {
					trimmedSummary := TrimSpeechToWordBudget(summaryNorm, factBudget)
					parts = append(parts, trimmedSummary)
					usedWords += wordCount(trimmedSummary)
					usedSummary = true
				}
			}
			factBudget = defaultFallbackVoiceoverMaxWords - usedWords - ctaWords
		}
	}

	// Pick 1–2 concise non-duplicate highlights when they fit the narration budget.
	existingLower := strings.ToLower(NormalizeGermanSpeechText(strings.Join(parts, " ")))
	selectedHighlights := selectVoiceoverHighlights(highlights, existingLower, !usedSummary, factBudget)
	if len(selectedHighlights) > 0 {
		factText := formatVoiceoverHighlights(selectedHighlights)
		if factText != "" {
			parts = append(parts, factText)
		}
	}

	if ctaClean != "" {
		existingNorm := NormalizeGermanSpeechText(strings.Join(parts, " "))
		ctaNorm := NormalizeGermanSpeechText(ctaClean)
		if !containsCaseInsensitive(existingNorm, ctaNorm) {
			parts = append(parts, ensureSentenceEnd(ctaClean))
		}
	}

	if len(parts) == 0 {
		return ""
	}

	composed := strings.Join(parts, " ")
	normalized := NormalizeGermanSpeechText(composed)
	if normalized == "" {
		return ""
	}
	return TrimSpeechToWordBudget(normalized, defaultFallbackVoiceoverMaxWords)
}

func composeVoiceoverHook(headline, headlineAccent string) string {
	h := strings.TrimSpace(headline)
	a := strings.TrimSpace(headlineAccent)
	switch {
	case h == "" && a == "":
		return ""
	case h == "":
		return a
	case a == "":
		return h
	case containsCaseInsensitive(h, a):
		return h
	default:
		return h + " " + a
	}
}

func cleanVoiceoverCTA(cta string) string {
	s := strings.TrimSpace(strings.ToValidUTF8(cta, ""))
	if s == "" {
		return ""
	}
	// Allow short bare/root domains (e.g. "zenit-hosting.de" or "https://zenit-hosting.de"),
	// which normalize cleanly without robotic path spelling.
	if m := reShortDomainOnly.FindStringSubmatch(s); len(m) == 2 && len(m[1]) <= 24 {
		return m[1]
	}
	// Otherwise strip any embedded URLs so long paths are never spelled out.
	cleaned := stripURLs(s)
	cleaned = strings.TrimSpace(cleaned)
	cleaned = strings.TrimRight(cleaned, ":,-–—/")
	cleaned = strings.TrimSpace(cleaned)
	// Trim trailing prepositions left dangling after removing a URL ("Mehr unter https://...").
	if cleaned != s {
		cleaned = strings.TrimSpace(reDanglingPrep.ReplaceAllString(cleaned, ""))
		cleaned = strings.TrimRight(cleaned, ":,-–—/")
		cleaned = strings.TrimSpace(cleaned)
	}
	return cleaned
}

func selectVoiceoverHighlights(highlights []string, existingLower string, primary bool, budgetWords int) []string {
	if len(highlights) == 0 {
		return nil
	}
	if !primary && budgetWords < 3 {
		return nil
	}

	var candidates []string
	seen := make(map[string]struct{}, len(highlights))
	for _, raw := range highlights {
		h := strings.TrimSpace(raw)
		if h == "" {
			continue
		}
		hNorm := NormalizeGermanSpeechText(h)
		if hNorm == "" {
			continue
		}
		key := strings.ToLower(strings.TrimRight(hNorm, ".!?"))
		if _, dup := seen[key]; dup {
			continue
		}
		if key != "" && strings.Contains(existingLower, key) {
			continue
		}
		seen[key] = struct{}{}
		candidates = append(candidates, h)
	}
	if len(candidates) == 0 {
		return nil
	}

	// Allow up to 2 concise highlights (or 3 short noun-phrase tags when no summary exists).
	maxItems := 2
	if primary && len(candidates) >= 3 && allShortTags(candidates[:3]) {
		maxItems = 3
	}

	var chosen []string
	accWords := 0
	for _, c := range candidates {
		if len(chosen) >= maxItems {
			break
		}
		w := wordCount(NormalizeGermanSpeechText(c))
		if len(chosen) == 0 && primary {
			chosen = append(chosen, c)
			accWords += w
			continue
		}
		if budgetWords > 0 && accWords+w > budgetWords {
			continue
		}
		chosen = append(chosen, c)
		accWords += w
	}
	return chosen
}

func allShortTags(items []string) bool {
	for _, item := range items {
		if wordCount(item) > 4 || endsWithSentencePunct(item) {
			return false
		}
	}
	return true
}

func formatVoiceoverHighlights(items []string) string {
	if len(items) == 0 {
		return ""
	}
	if len(items) == 1 {
		return ensureSentenceEnd(items[0])
	}
	if allShortTags(items) {
		switch len(items) {
		case 2:
			return ensureSentenceEnd(items[0] + " und " + items[1])
		default:
			return ensureSentenceEnd(strings.Join(items[:len(items)-1], ", ") + " und " + items[len(items)-1])
		}
	}
	out := make([]string, 0, len(items))
	for _, item := range items {
		out = append(out, ensureSentenceEnd(item))
	}
	return strings.Join(out, " ")
}

func ensureSentenceEnd(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	if endsWithSentencePunct(s) {
		return s
	}
	return s + "."
}

func containsCaseInsensitive(haystack, needle string) bool {
	h := strings.ToLower(strings.TrimSpace(haystack))
	n := strings.ToLower(strings.TrimSpace(strings.TrimRight(needle, ".!?")))
	return n != "" && strings.Contains(h, n)
}

func wordCount(s string) int {
	return len(strings.Fields(s))
}

func firstSentenceFits(text string, maxWords int) bool {
	if maxWords <= 0 {
		return false
	}
	words := strings.Fields(text)
	if len(words) == 0 {
		return false
	}
	limit := min(len(words), maxWords)
	for i := 0; i < limit; i++ {
		if endsWithSentencePunct(words[i]) {
			return true
		}
	}
	return false
}

func normalizeUnicodeSpaces(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if r != '\n' && r != '\t' && unicode.IsSpace(r) {
			b.WriteByte(' ')
		} else {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func decodeBasicHTMLEntities(s string) string {
	replacer := strings.NewReplacer(
		"&amp;", "&",
		"&nbsp;", " ",
		"&euro;", "€",
		"&ndash;", "–",
		"&mdash;", "—",
		"&quot;", `"`,
		"&apos;", "'",
		"&#39;", "'",
		"&lt;", "<",
		"&gt;", ">",
	)
	return replacer.Replace(s)
}

func stripStageCues(s string) string {
	s = reParenCue.ReplaceAllStringFunc(s, func(m string) string {
		inner := strings.TrimSpace(m[1 : len(m)-1])
		if isStageCue(inner) {
			return " "
		}
		return m
	})
	s = reBracketCue.ReplaceAllStringFunc(s, func(m string) string {
		inner := strings.TrimSpace(m[1 : len(m)-1])
		if isStageCue(inner) {
			return " "
		}
		return m
	})
	return s
}

func isStageCue(inner string) bool {
	norm := strings.ToLower(strings.TrimSpace(inner))
	norm = strings.Trim(norm, ".!?,;:-–—")
	norm = strings.Join(strings.Fields(norm), " ")
	if norm == "" {
		return true
	}
	if _, ok := stageCueExact[norm]; ok {
		return true
	}
	if reStageCueTimestamp.MatchString(norm) {
		return true
	}
	for _, prefix := range stageCuePrefixes {
		if strings.HasPrefix(norm, prefix) {
			return true
		}
	}
	return false
}

func stripURLs(s string) string {
	return reURL.ReplaceAllStringFunc(s, func(m string) string {
		trimmed := strings.TrimRight(m, ".,;:!?")
		suffix := m[len(trimmed):]
		return suffix
	})
}

func cleanLinesAndMarkdown(s string) string {
	s = reCodeFenceLine.ReplaceAllString(s, "")
	s = reInlineCode.ReplaceAllString(s, "$1")
	s = strings.ReplaceAll(s, "`", "")
	s = strings.ReplaceAll(s, "**", "")
	s = strings.ReplaceAll(s, "__", "")
	s = strings.ReplaceAll(s, "~~", "")
	s = reItalicAsterisk.ReplaceAllString(s, "$1")
	s = reItalicUnderscore.ReplaceAllString(s, "${1}${2}${3}")

	rawLines := strings.Split(s, "\n")
	type lineItem struct {
		text       string
		structural bool
		blankAfter bool
	}
	var kept []lineItem

	for _, rawLine := range rawLines {
		line := stripEmojis(rawLine)
		line = strings.TrimSpace(line)
		if line == "" {
			if len(kept) > 0 {
				kept[len(kept)-1].blankAfter = true
			}
			continue
		}
		if reHashtagOnlyLine.MatchString(line) {
			continue
		}

		structural := false
		if reMarkdownHeading.MatchString(line) {
			line = reMarkdownHeading.ReplaceAllString(line, "")
			structural = true
		}
		if reMarkdownBullet.MatchString(line) {
			line = reMarkdownBullet.ReplaceAllString(line, "")
			structural = true
		} else if reLeadingArrowSym.MatchString(line) {
			line = reLeadingArrowSym.ReplaceAllString(line, "")
			structural = true
		}

		// Strip any stray markdown asterisks left over after emphasis/bullet handling.
		line = strings.ReplaceAll(line, "*", "")
		// Convert inline bullets/arrows into gentle pauses.
		line = reInlineBulletSym.ReplaceAllString(line, ", ")
		line = strings.TrimSpace(line)
		if line == "" || reHashtagOnlyLine.MatchString(line) {
			continue
		}
		kept = append(kept, lineItem{text: line, structural: structural})
	}

	if len(kept) == 0 {
		return ""
	}

	var b strings.Builder
	for i, item := range kept {
		if i > 0 {
			prev := kept[i-1]
			if (prev.structural || prev.blankAfter || item.structural) && !endsWithAnyPunct(prev.text) {
				b.WriteByte('.')
			}
			b.WriteByte(' ')
		}
		b.WriteString(item.text)
	}
	return b.String()
}

func stripEmojis(s string) string {
	s = reKeycapEmoji.ReplaceAllString(s, " ")
	var b strings.Builder
	b.Grow(len(s))
	lastSpace := false
	for _, r := range s {
		if isIgnoredFormatRune(r) {
			continue
		}
		if isEmojiOrPictograph(r) {
			if !lastSpace {
				b.WriteByte(' ')
				lastSpace = true
			}
			continue
		}
		b.WriteRune(r)
		lastSpace = (r == ' ' || r == '\t' || r == '\n')
	}
	return b.String()
}

func isIgnoredFormatRune(r rune) bool {
	return r == 0xFE0E || r == 0xFE0F ||
		r == 0x200B || r == 0x200C || r == 0x200D ||
		r == 0xFEFF || r == 0x00AD || r == 0x20E3 ||
		(r >= 0xE0100 && r <= 0xE01EF) ||
		(r >= 0xE0020 && r <= 0xE007F)
}

func isEmojiOrPictograph(r rune) bool {
	switch {
	case r >= 0x1F000 && r <= 0x1FAFF:
		return true
	case r >= 0x2600 && r <= 0x27BF:
		return true
	case r >= 0x231A && r <= 0x231B:
		return true
	case r >= 0x23E9 && r <= 0x23FA:
		return true
	case r >= 0x25AA && r <= 0x25FE:
		// Keep ▸ (0x25B8) and ▹ (0x25B9) for bullet/arrow handling.
		return r != 0x25B8 && r != 0x25B9
	case r >= 0x2B05 && r <= 0x2B55:
		return true
	case r >= 0x2934 && r <= 0x2935:
		return true
	case r >= 0x2194 && r <= 0x21AA:
		// Keep → (0x2192) is outside 0x2194..0x21AA anyway.
		return true
	case r == 0x00A9 || r == 0x00AE || r == 0x2122 || r == 0x3030 || r == 0x303D || r == 0x3297 || r == 0x3299:
		return true
	default:
		return false
	}
}

func stripHashtags(s string) string {
	s = strings.TrimSpace(s)
	if s == "" || reHashtagOnlyLine.MatchString(s) {
		return ""
	}
	// Drop trailing hashtag clusters after sentence-ending punctuation (e.g. "Jetzt starten! #hosting").
	s = reTrailingTagsAfter.ReplaceAllString(s, "$1")
	// Drop trailing multi-hashtag tails (e.g. "Schnelle Server #hosting #gaming").
	s = reTrailingMultiTags.ReplaceAllString(s, "")
	// Drop a single bare trailing hashtag without terminal punctuation (e.g. "Jetzt starten #hosting").
	s = reTrailingBareTag.ReplaceAllString(s, "")
	// For inline hashtags inside prose (e.g. "Dein #Minecraft Server"), strip only the "#" prefix.
	s = reInlineHashtag.ReplaceAllString(s, "$1")
	return strings.TrimSpace(s)
}

func expandGermanHostingTokens(s string) string {
	// Domain expansion for bare zenit-hosting.de.
	s = replaceWordBounded(s, reZenitDomain, func(string) string {
		return "zenit hosting punkt de"
	})

	// Euro pricing expansions.
	s = replaceLeftBounded(s, reDecimalEuro, func(m string) string {
		sub := reDecimalEuro.FindStringSubmatch(m)
		return sub[1] + " Komma " + sub[2] + " Euro"
	})
	s = replaceLeftBounded(s, reIntegerEuro, func(m string) string {
		sub := reIntegerEuro.FindStringSubmatch(m)
		return sub[1] + " Euro"
	})
	s = strings.ReplaceAll(s, "€", " Euro ")

	// Bandwidth units before GB/MB.
	s = replaceNumUnit(s, reNumGbits, "Gigabit pro Sekunde")
	s = replaceWordBounded(s, reBareGbits, func(string) string { return "Gigabit pro Sekunde" })
	s = replaceNumUnit(s, reNumMbits, "Megabit pro Sekunde")
	s = replaceWordBounded(s, reBareMbits, func(string) string { return "Megabit pro Sekunde" })

	// 24/7 availability.
	s = replaceWordBounded(s, re247, func(string) string { return "rund um die Uhr" })

	// Numeric units (ms, GB, TB, MB, %).
	s = replaceNumUnit(s, reNumMS, "Millisekunden")
	s = replaceNumUnit(s, reNumGB, "Gigabyte")
	s = replaceNumUnit(s, reNumTB, "Terabyte")
	s = replaceNumUnit(s, reNumMB, "Megabyte")
	s = replaceLeftBounded(s, reNumPercent, func(m string) string {
		sub := reNumPercent.FindStringSubmatch(m)
		return sub[1] + " Prozent"
	})

	// Tech acronyms (vCPU MUST run before CPU).
	s = replaceWordBounded(s, reVCPU, func(string) string { return "V-C P U" })
	s = replaceWordBounded(s, reNVMe, func(string) string { return "N V M E" })
	s = replaceWordBounded(s, reDDoS, func(string) string { return "D-Dos" })
	s = replaceWordBounded(s, reSSD, func(string) string { return "S S D" })
	s = replaceWordBounded(s, reRAM, func(string) string { return "Ram" })
	s = replaceWordBounded(s, reCPU, func(string) string { return "C P U" })
	s = replaceWordBounded(s, reFPS, func(string) string { return "F P S" })

	// Common German abbreviations (preserving initial capitalization).
	s = replaceAbbr(s, reAbbrZB, "zum Beispiel", "Zum Beispiel")
	s = replaceAbbr(s, reAbbrInkl, "inklusive", "Inklusive")
	s = replaceAbbr(s, reAbbrZzgl, "zuzüglich", "Zuzüglich")
	s = replaceAbbr(s, reAbbrCa, "circa", "Circa")
	s = replaceAbbr(s, reAbbrBzw, "beziehungsweise", "Beziehungsweise")

	// Natural pauses for en/em dashes and ampersand expansion.
	s = reEnEmDash.ReplaceAllString(s, ", ")
	s = reAmpersand.ReplaceAllString(s, " und ")

	return s
}

func replaceWordBounded(s string, re *regexp.Regexp, repl func(string) string) string {
	indices := re.FindAllStringIndex(s, -1)
	if len(indices) == 0 {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	pos := 0
	for _, idx := range indices {
		start, end := idx[0], idx[1]
		b.WriteString(s[pos:start])
		if hasLeftWordBoundary(s, start) && hasRightWordBoundary(s, end) {
			b.WriteString(repl(s[start:end]))
		} else {
			b.WriteString(s[start:end])
		}
		pos = end
	}
	b.WriteString(s[pos:])
	return b.String()
}

func replaceLeftBounded(s string, re *regexp.Regexp, repl func(string) string) string {
	indices := re.FindAllStringIndex(s, -1)
	if len(indices) == 0 {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	pos := 0
	for _, idx := range indices {
		start, end := idx[0], idx[1]
		b.WriteString(s[pos:start])
		if hasLeftWordBoundary(s, start) {
			b.WriteString(repl(s[start:end]))
			if end < len(s) {
				next, _ := utf8.DecodeRuneInString(s[end:])
				if unicode.IsLetter(next) || unicode.IsDigit(next) {
					b.WriteByte(' ')
				}
			}
		} else {
			b.WriteString(s[start:end])
		}
		pos = end
	}
	b.WriteString(s[pos:])
	return b.String()
}

func replaceNumUnit(s string, re *regexp.Regexp, unit string) string {
	indices := re.FindAllStringIndex(s, -1)
	if len(indices) == 0 {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	pos := 0
	for _, idx := range indices {
		start, end := idx[0], idx[1]
		b.WriteString(s[pos:start])
		if hasLeftWordBoundary(s, start) && hasRightNonLetterBoundary(s, end) {
			sub := re.FindStringSubmatch(s[start:end])
			b.WriteString(sub[1])
			b.WriteByte(' ')
			b.WriteString(unit)
		} else {
			b.WriteString(s[start:end])
		}
		pos = end
	}
	b.WriteString(s[pos:])
	return b.String()
}

func replaceAbbr(s string, re *regexp.Regexp, lowerRepl, upperRepl string) string {
	indices := re.FindAllStringIndex(s, -1)
	if len(indices) == 0 {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	pos := 0
	for _, idx := range indices {
		start, end := idx[0], idx[1]
		b.WriteString(s[pos:start])
		if hasLeftWordBoundary(s, start) && hasRightNonLetterBoundary(s, end) {
			first, _ := utf8.DecodeRuneInString(s[start:end])
			if unicode.IsUpper(first) {
				b.WriteString(upperRepl)
			} else {
				b.WriteString(lowerRepl)
			}
		} else {
			b.WriteString(s[start:end])
		}
		pos = end
	}
	b.WriteString(s[pos:])
	return b.String()
}

func isWordRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_'
}

func hasLeftWordBoundary(s string, start int) bool {
	if start == 0 {
		return true
	}
	prev, _ := utf8.DecodeLastRuneInString(s[:start])
	return !isWordRune(prev)
}

func hasRightWordBoundary(s string, end int) bool {
	if end >= len(s) {
		return true
	}
	next, _ := utf8.DecodeRuneInString(s[end:])
	return !isWordRune(next)
}

func hasRightNonLetterBoundary(s string, end int) bool {
	if end >= len(s) {
		return true
	}
	next, _ := utf8.DecodeRuneInString(s[end:])
	return !unicode.IsLetter(next)
}

func finalizeSpeechPunctuation(s string) string {
	s = strings.ReplaceAll(s, "…", ".")
	s = reWhitespace.ReplaceAllString(s, " ")
	s = reSpaceBeforePunct.ReplaceAllString(s, "$1")
	s = reMultiDots.ReplaceAllString(s, ".")
	s = reMultiExclam.ReplaceAllString(s, "!")
	s = reMultiQuestion.ReplaceAllString(s, "?")
	s = reMixedEndPunct.ReplaceAllStringFunc(s, func(m string) string {
		if strings.HasPrefix(m, "?") {
			return "?"
		}
		return "!"
	})
	s = reMultiComma.ReplaceAllString(s, ",")
	s = reMultiSemicolon.ReplaceAllString(s, ";")
	s = reMultiColon.ReplaceAllString(s, ":")
	s = reCommaBeforeEnd.ReplaceAllString(s, "$1")
	s = reEndBeforeComma.ReplaceAllString(s, "$1")
	s = reMissingSpaceAfter.ReplaceAllString(s, "$1 $2")
	s = reWhitespace.ReplaceAllString(s, " ")
	s = strings.TrimSpace(s)

	// Trim stray leading punctuation (e.g. from stripped emojis or dashes).
	s = strings.TrimLeftFunc(s, func(r rune) bool {
		return unicode.IsSpace(r) || r == ',' || r == ';' || r == ':' || r == '.' || r == '!' || r == '?' || r == '-' || r == '–' || r == '—'
	})
	// Trim stray trailing non-terminal punctuation (e.g. "Mehr Infos:" after URL removal).
	s = strings.TrimRightFunc(s, func(r rune) bool {
		return unicode.IsSpace(r) || r == ',' || r == ';' || r == ':' || r == '-' || r == '–' || r == '—'
	})
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	if !endsWithSentencePunct(s) {
		s += "."
	}
	return s
}

func endsWithSentencePunct(s string) bool {
	trimmed := strings.TrimRight(strings.TrimSpace(s), `"”„“»'’`)
	if trimmed == "" {
		return false
	}
	r, _ := utf8.DecodeLastRuneInString(trimmed)
	return r == '.' || r == '!' || r == '?'
}

func endsWithAnyPunct(s string) bool {
	trimmed := strings.TrimRight(strings.TrimSpace(s), `"”„“»'’`)
	if trimmed == "" {
		return false
	}
	r, _ := utf8.DecodeLastRuneInString(trimmed)
	return r == '.' || r == '!' || r == '?' || r == ',' || r == ';' || r == ':'
}
