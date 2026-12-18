package reddit

import (
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
)

// post is the content split into Reddit's submit fields.
type post struct {
	Kind  string // KindSelf or KindLink
	Title string
	Body  string // self posts
	URL   string // link posts
	// Missing link: a link post was configured but there is no link.
	MissingLink bool
}

var headingTagRe = regexp.MustCompile(`(?m)^#([^\s#])`)

// compose splits content into title and body according to st. Hashtags are
// dropped: they have no meaning on Reddit and a leading "#" would render as
// a Markdown heading.
func compose(pc publish.PostContent, st Settings) post {
	link := strings.TrimSpace(pc.LinkURL)
	full := publish.PostContent{Text: pc.Text, LinkURL: pc.LinkURL}.Render()
	title, rest := splitTitle(full, st.TitleSource)

	kind := strings.ToLower(strings.TrimSpace(st.Kind))
	switch kind {
	case KindSelf, KindLink:
	default:
		kind = KindAuto
	}
	if kind == KindAuto {
		kind = KindSelf
		if link != "" && strings.TrimSpace(strings.ReplaceAll(rest, link, "")) == "" &&
			!strings.Contains(title, link) {
			kind = KindLink
		}
	}

	p := post{Kind: kind, Title: title}
	if kind == KindLink {
		p.URL = link
		p.MissingLink = link == ""
		return p
	}
	body := rest
	if st.KeepTitleInBody {
		body = strings.TrimSpace(full)
	}
	// Escape "#word" at line starts so it is not turned into a heading.
	p.Body = headingTagRe.ReplaceAllString(body, `\#$1`)
	return p
}

var sentenceEndRe = regexp.MustCompile(`[.!?…](\s|$)`)

// splitTitle returns the title and the remaining text.
func splitTitle(text, source string) (string, string) {
	text = strings.TrimSpace(text)
	line, rest := text, ""
	if i := strings.IndexByte(text, '\n'); i >= 0 {
		line, rest = text[:i], text[i+1:]
	}
	line = strings.TrimSpace(line)
	if source == TitleFirstSentence {
		if loc := sentenceEndRe.FindStringIndex(line); loc != nil {
			end := loc[0] + utf8RuneLenAt(line, loc[0])
			if end < len(line) {
				sentence, tail := strings.TrimSpace(line[:end]), strings.TrimSpace(line[end:])
				if tail != "" {
					rest = strings.TrimSpace(tail + "\n" + rest)
				}
				line = sentence
			}
		}
	}
	// A Markdown heading marker is not part of the title.
	line = strings.TrimSpace(strings.TrimLeft(line, "#"))
	return strings.Join(strings.Fields(line), " "), strings.TrimSpace(rest)
}

func utf8RuneLenAt(s string, i int) int {
	_, n := utf8.DecodeRuneInString(s[i:])
	return n
}

// validate reports issues of the composed post.
func validate(p post, pc publish.PostContent) []publish.Issue {
	var issues []publish.Issue
	n := utf8.RuneCountInString(p.Title)
	if n == 0 {
		issues = append(issues, publish.Issue{Code: publish.IssueEmpty, Message: "Der Reddit-Titel ist leer (erste Zeile des Textes)."})
	}
	if n > MaxTitleLength {
		issues = append(issues, publish.Issue{Code: publish.IssueTooLong, Message: fmt.Sprintf(
			"Der Reddit-Titel (erste Zeile) ist %d Zeichen lang, erlaubt sind höchstens %d. Kürze ihn um %d Zeichen.",
			n, MaxTitleLength, n-MaxTitleLength)})
	}
	if b := utf8.RuneCountInString(p.Body); b > MaxBodyLength {
		issues = append(issues, publish.Issue{Code: publish.IssueTooLong, Message: fmt.Sprintf(
			"Der Reddit-Text ist %d Zeichen lang, erlaubt sind höchstens %d. Kürze ihn um %d Zeichen.",
			b, MaxBodyLength, b-MaxBodyLength)})
	}
	link := strings.TrimSpace(pc.LinkURL)
	switch {
	case p.MissingLink:
		issues = append(issues, publish.Issue{Code: publish.IssueLink, Message: "Für einen Reddit-Link-Beitrag fehlt der Link."})
	case link != "" && !publish.ValidLink(link, false):
		issues = append(issues, publish.Issue{Code: publish.IssueLink, Message: "Der Link ist keine gültige http(s)-Adresse."})
	}
	if len(pc.Media) > 0 {
		issues = append(issues, publish.Issue{
			Code:    publish.IssueMediaUnsupported,
			Message: "Reddit unterstützt über die Text-API derzeit keine Medienanhänge.",
		})
	}
	return issues
}
