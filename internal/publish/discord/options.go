package discord

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"
)

const (
	maxAutoReactions    = 10
	maxActionRowButtons = 5
	defaultCTALabel     = "Mehr erfahren"

	customIDVoucherPrefix = "zc_community:voucher:"
	customIDHelpGeneral   = "zc_community:help:general"
	customIDFeedbackPost  = "zc_community:feedback:post"
)

var voucherSlugRe = regexp.MustCompile(`^[a-z0-9_-]{1,64}$`)

// PostOptions holds per-post Discord publishing and community options.
type PostOptions struct {
	UseEmbed           *bool    `json:"useEmbed,omitempty"`
	CTALabel           string   `json:"ctaLabel,omitempty"`
	ThreadTitle        string   `json:"threadTitle,omitempty"`
	AutoThread         bool     `json:"autoThread,omitempty"`
	ForumTagIDs        []string `json:"forumTagIds,omitempty"`
	AutoReactions      []string `json:"autoReactions,omitempty"`
	VoucherSlug        string   `json:"voucherSlug,omitempty"`
	ShowHelpButton     bool     `json:"showHelpButton,omitempty"`
	ShowFeedbackButton bool     `json:"showFeedbackButton,omitempty"`
}

// ParsePostOptions parses raw JSON options into PostOptions.
// Empty, whitespace-only, or JSON null inputs return zero PostOptions with nil error.
// Both top-level objects ({"autoReactions":["🔥"]}) and nested objects under the
// "discord" key ({"discord":{"autoReactions":["🔥"]}}) are accepted.
func ParsePostOptions(raw json.RawMessage) (PostOptions, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return PostOptions{}, nil
	}
	var envelope map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &envelope); err != nil {
		return PostOptions{}, fmt.Errorf("discord post options: %w", err)
	}
	target := trimmed
	if nested, ok := envelope["discord"]; ok {
		nt := bytes.TrimSpace(nested)
		if len(nt) > 0 && nt[0] == '{' {
			target = nt
		}
	}
	var opt PostOptions
	if err := json.Unmarshal(target, &opt); err != nil {
		return PostOptions{}, fmt.Errorf("discord post options: %w", err)
	}
	return opt, nil
}

// ValidatePostOptions validates Discord per-post options and returns German
// validation messages for any violated constraint.
func ValidatePostOptions(opt PostOptions) []string {
	var errs []string
	if len(opt.AutoReactions) > maxAutoReactions {
		errs = append(errs, fmt.Sprintf("Es sind maximal %d automatische Reaktionen erlaubt.", maxAutoReactions))
	}
	if opt.VoucherSlug != "" && !voucherSlugRe.MatchString(opt.VoucherSlug) {
		errs = append(errs, "Der Gutschein-Slug darf nur Kleinbuchstaben (a-z), Ziffern (0-9), Bindestrich (-) und Unterstrich (_) enthalten (1–64 Zeichen).")
	}
	if utf8.RuneCountInString(opt.CTALabel) > maxButtonLabel {
		errs = append(errs, fmt.Sprintf("Das CTA-Button-Label darf maximal %d Zeichen lang sein.", maxButtonLabel))
	}
	if utf8.RuneCountInString(opt.ThreadTitle) > maxThreadName {
		errs = append(errs, fmt.Sprintf("Der Thread-Titel darf maximal %d Zeichen lang sein.", maxThreadName))
	}
	return errs
}

// BuildInteractiveComponents builds a single Discord action row (type 1)
// containing up to 5 buttons (type 2): optional CTA link button, voucher claim
// button, help button, and feedback button. Returns nil if no buttons apply.
func BuildInteractiveComponents(ctaLabel, ctaURL string, opt PostOptions) []ActionRowComponent {
	var buttons []ButtonComponent

	if link := strings.TrimSpace(ctaURL); link != "" && isHTTPURL(link) && len(link) <= maxButtonURL {
		label := strings.TrimSpace(ctaLabel)
		if label == "" {
			label = defaultCTALabel
		}
		buttons = append(buttons, ButtonComponent{
			Type:  2,
			Style: 5,
			Label: truncateRunes(label, maxButtonLabel),
			URL:   link,
		})
	}

	if slug := strings.TrimSpace(opt.VoucherSlug); slug != "" && voucherSlugRe.MatchString(slug) {
		buttons = append(buttons, ButtonComponent{
			Type:     2,
			Style:    3,
			Label:    "Gutschein holen",
			CustomID: customIDVoucherPrefix + slug,
		})
	}

	if opt.ShowHelpButton {
		buttons = append(buttons, ButtonComponent{
			Type:     2,
			Style:    2,
			Label:    "Hilfe",
			CustomID: customIDHelpGeneral,
		})
	}

	if opt.ShowFeedbackButton {
		buttons = append(buttons, ButtonComponent{
			Type:     2,
			Style:    2,
			Label:    "Feedback",
			CustomID: customIDFeedbackPost,
		})
	}

	if len(buttons) == 0 {
		return nil
	}
	if len(buttons) > maxActionRowButtons {
		buttons = buttons[:maxActionRowButtons]
	}
	return []ActionRowComponent{
		{
			Type:       1,
			Components: buttons,
		},
	}
}

func mergePostOptions(base, override PostOptions) PostOptions {
	out := base
	if override.UseEmbed != nil {
		out.UseEmbed = override.UseEmbed
	}
	if strings.TrimSpace(override.CTALabel) != "" {
		out.CTALabel = override.CTALabel
	}
	if strings.TrimSpace(override.ThreadTitle) != "" {
		out.ThreadTitle = override.ThreadTitle
	}
	if override.AutoThread {
		out.AutoThread = true
	}
	if len(override.ForumTagIDs) > 0 {
		out.ForumTagIDs = override.ForumTagIDs
	}
	if len(override.AutoReactions) > 0 {
		out.AutoReactions = override.AutoReactions
	}
	if strings.TrimSpace(override.VoucherSlug) != "" {
		out.VoucherSlug = override.VoucherSlug
	}
	if override.ShowHelpButton {
		out.ShowHelpButton = true
	}
	if override.ShowFeedbackButton {
		out.ShowFeedbackButton = true
	}
	return out
}

func applyPostOptions(st Settings, opt PostOptions) Settings {
	if opt.UseEmbed != nil {
		st.UseEmbed = *opt.UseEmbed
	}
	if label := strings.TrimSpace(opt.CTALabel); label != "" {
		st.CTALabel = label
	}
	if title := strings.TrimSpace(opt.ThreadTitle); title != "" {
		st.ThreadNameTemplate = title
	}
	if opt.AutoThread {
		st.AutoThread = true
	}
	if len(opt.ForumTagIDs) > 0 {
		st.ForumTagIDs = opt.ForumTagIDs
	}
	return st
}

func dedupeReactions(reactions []string) []string {
	if len(reactions) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(reactions))
	out := make([]string, 0, len(reactions))
	for _, r := range reactions {
		emoji := strings.TrimSpace(r)
		if emoji == "" || seen[emoji] {
			continue
		}
		seen[emoji] = true
		out = append(out, emoji)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}
