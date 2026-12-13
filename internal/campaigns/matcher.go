package campaigns

import (
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
)

var tokenSplitRe = regexp.MustCompile(`[^\p{L}\p{N}-]+`)

// ExtractItemTags reads tags/categories stored in a SourceItem.Raw JSON blob,
// normalizing and deduplicating them while preserving order.
func ExtractItemTags(raw json.RawMessage) []string {
	if len(raw) == 0 {
		return []string{}
	}
	var doc struct {
		Tags       []string `json:"tags"`
		Categories []string `json:"categories"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return []string{}
	}
	seen := make(map[string]bool)
	out := make([]string, 0, len(doc.Tags)+len(doc.Categories))
	for _, list := range [][]string{doc.Tags, doc.Categories} {
		for _, t := range list {
			norm := strings.ToLower(strings.TrimSpace(t))
			if norm == "" || seen[norm] {
				continue
			}
			seen[norm] = true
			out = append(out, norm)
		}
	}
	return out
}

// MatchResult describes the best deterministic template match for a source item.
type MatchResult struct {
	Template    domain.CampaignTemplate
	Score       int
	MatchedTags []string
	ItemTags    []string
}

// MatchItem deterministically scores a SourceItem against the 5 Zenit-Hosting
// campaign templates using item tags, title, summary and content. It returns
// ok=false when no template matches any keyword or tag.
func MatchItem(item domain.SourceItem) (MatchResult, bool) {
	itemTags := ExtractItemTags(item.Raw)
	titleLower := strings.ToLower(strings.TrimSpace(item.Title))
	bodyLower := strings.ToLower(strings.TrimSpace(item.Summary + "\n" + item.Content))
	titleTokens := tokenize(titleLower)
	bodyTokens := tokenize(bodyLower)

	var best MatchResult
	for _, tpl := range defaultTemplates {
		score := 0
		matched := map[string]bool{}
		for _, kw := range tpl.MatchTags {
			kwLower := strings.ToLower(kw)
			// 1. Tag match (strongest signal).
			for _, t := range itemTags {
				if t == kwLower || strings.Contains(t, kwLower) {
					score += 10
					matched[kwLower] = true
					break
				}
			}
			// 2. Title match.
			if matchesText(titleLower, titleTokens, kwLower) {
				score += 5
				matched[kwLower] = true
			}
			// 3. Summary/content match.
			if matchesText(bodyLower, bodyTokens, kwLower) {
				score += 2
				matched[kwLower] = true
			}
		}
		if score > best.Score {
			reasons := make([]string, 0, len(matched))
			for k := range matched {
				reasons = append(reasons, k)
			}
			sort.Strings(reasons)
			best = MatchResult{
				Template:    cloneTemplate(tpl),
				Score:       score,
				MatchedTags: reasons,
				ItemTags:    itemTags,
			}
		}
	}
	if best.Score == 0 {
		return MatchResult{}, false
	}
	return best, true
}

// SuggestFromItem builds a CampaignSuggestion for item if it matches one of the
// preconfigured Zenit-Hosting templates. It never publishes or creates a live
// campaign automatically (human-in-the-loop).
func SuggestFromItem(item domain.SourceItem) (*domain.CampaignSuggestion, bool) {
	m, ok := MatchItem(item)
	if !ok {
		return nil, false
	}
	title := strings.TrimSpace(item.Title)
	suggestedName := m.Template.Name
	if title != "" {
		if strings.HasPrefix(strings.ToLower(title), strings.ToLower(m.Template.Name)) {
			suggestedName = truncateRunes(title, 200)
		} else {
			suggestedName = truncateRunes(m.Template.Name+": "+title, 200)
		}
	}
	suggestedSlug := BuildSlug(m.Template.SlugPrefix, title)

	desc := strings.TrimSpace(item.Summary)
	if desc == "" {
		desc = strings.TrimSpace(item.Content)
	}
	if desc == "" {
		desc = m.Template.Description
	} else {
		desc = truncateRunes(desc, 500)
	}

	reason := fmt.Sprintf("Automatisch zugeordnet zum Template „%s“ über Treffer: %s.",
		m.Template.Name, strings.Join(m.MatchedTags, ", "))

	tags := m.ItemTags
	if len(tags) == 0 {
		tags = append([]string(nil), m.MatchedTags...)
	}
	if tags == nil {
		tags = []string{}
	}

	return &domain.CampaignSuggestion{
		SourceID:      item.SourceID,
		SourceItemID:  item.ID,
		TemplateID:    m.Template.ID,
		TemplateName:  m.Template.Name,
		SuggestedName: suggestedName,
		SuggestedSlug: suggestedSlug,
		Description:   desc,
		Reason:        reason,
		Tags:          tags,
		Status:        domain.SuggestionPending,
	}, true
}

func tokenize(s string) map[string]bool {
	out := map[string]bool{}
	for _, tok := range tokenSplitRe.Split(s, -1) {
		if tok != "" {
			out[tok] = true
		}
	}
	return out
}

func matchesText(lower string, tokens map[string]bool, kw string) bool {
	if lower == "" || kw == "" {
		return false
	}
	if tokens[kw] {
		return true
	}
	// Multi-word or hyphenated keywords and longer compound words (German
	// compounds like "GameServer-Update" or "Uptime-Rekord").
	if len(kw) >= 4 && strings.Contains(lower, kw) {
		return true
	}
	return false
}
