package pipeline

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/brand"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/llm"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
)

// Warning codes added by the pipeline (besides publish.Issue* and
// brand.WarningForbiddenPhrase).
const (
	WarningTooManyHashtags = "too-many-hashtags"
	WarningPlaceholder     = "placeholder"
)

var leftoverRe = regexp.MustCompile(`\{\{\s*[^{}]*\}\}`)

// Validate computes the warnings of a draft: forbidden brand phrases in the
// rendered text, the connector's Validate (length, empty text, …), the
// stricter length limit of the platform rules, too many hashtags and
// unfilled {{…}} placeholders. The result is never nil. It can be passed
// to review.Options.Validate.
func (s *Service) Validate(_ context.Context, d *domain.PlatformDraft) []domain.Warning {
	content := publish.PostContent{Text: d.Text, Hashtags: d.Hashtags, LinkURL: d.LinkURL}
	var conn publish.Connector
	if s.opts.Registry != nil {
		conn, _ = s.opts.Registry.Get(d.Platform)
	}
	rendered := content.Render()
	var caps publish.Capabilities
	if conn != nil {
		rendered = publish.Render(conn, content)
		caps = conn.Capabilities()
	}
	cfg := s.opts.Config
	out := brand.NewChecker(cfg.Brand().ForbiddenPhrases).Check(rendered)
	// The platform rules come first: their limit is the stricter one.
	if rules, ok := cfg.Platforms().Rules(d.Platform); ok {
		if rules.MaxLength > 0 && (caps.MaxLength == 0 || rules.MaxLength < caps.MaxLength) {
			out = append(out, publish.ValidateLength(rendered, publish.Capabilities{
				MaxLength: rules.MaxLength, LinkLength: caps.LinkLength})...)
		}
		if n := len(d.Hashtags); n > 0 && (!rules.Hashtags.Allowed() || n > rules.Hashtags.Max) {
			out = append(out, domain.Warning{Code: WarningTooManyHashtags,
				Message: fmt.Sprintf("Zu viele Hashtags: %d, erlaubt sind %d.", n, max(rules.Hashtags.Max, 0))})
		}
	}
	if conn != nil {
		out = append(out, conn.Validate(content)...)
	}
	if m := leftoverRe.FindString(rendered); m != "" {
		out = append(out, domain.Warning{Code: WarningPlaceholder,
			Message: fmt.Sprintf("Der Text enthält einen nicht ersetzten Platzhalter: %s", m)})
	}
	return dedupWarnings(out)
}

// dedupWarnings keeps the first warning per code, except that different
// forbidden phrases are all kept.
func dedupWarnings(in []domain.Warning) []domain.Warning {
	out := make([]domain.Warning, 0, len(in))
	seen := map[string]bool{}
	for _, w := range in {
		key := w.Code
		if w.Code == brand.WarningForbiddenPhrase {
			key += "\x00" + w.Message
		}
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, w)
	}
	return out
}

func extractJSON(text string) (json.RawMessage, error) { return llm.ExtractJSON(text) }

func sortStrings(s []string) { sort.Strings(s) }
