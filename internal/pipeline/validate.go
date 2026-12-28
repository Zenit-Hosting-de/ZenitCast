package pipeline

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"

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
	// WarningPlatformDisabled marks a draft whose platform is turned off in
	// the platforms document.
	WarningPlatformDisabled = "platform-disabled"
	// WarningMissingAltText marks an attached image or video without alt text.
	WarningMissingAltText = "missing-alt-text"
)

var (
	leftoverRe = regexp.MustCompile(`\{\{\s*[^{}]*\}\}`)
	// hashtagRe matches hashtags like publish.PostContent.Render recognizes
	// them, plus those starting with the fullwidth "＃" that Bluesky and
	// Mastodon also turn into tags.
	hashtagRe = regexp.MustCompile(`(?:^|[^\p{L}\p{N}_&/])[#＃]([\p{L}\p{N}_]+)`)
	digitsRe  = regexp.MustCompile(`^\p{N}+$`)
)

// normalizeHashtag strips Unicode whitespace and leading ASCII/fullwidth hash
// prefixes before delegating to publish.NormalizeHashtag. Empty, whitespace,
// and hash-only inputs (e.g. "   ", "#", "# #", "＃") return "".
func normalizeHashtag(raw string) string {
	s := strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return -1
		}
		return r
	}, raw)
	s = strings.TrimLeft(s, "#＃")
	if s == "" {
		return ""
	}
	return publish.NormalizeHashtag(s)
}

// countHashtags counts the distinct hashtags (case-insensitive) of a draft:
// those in the rendered text (written inline by the model or appended from
// the hashtags field) and those of the field. Pure numbers ("#1") are not
// hashtags.
func countHashtags(rendered string, tags []string) int {
	seen := map[string]bool{}
	for _, m := range hashtagRe.FindAllStringSubmatch(rendered, -1) {
		if !digitsRe.MatchString(m[1]) {
			seen[strings.ToLower(m[1])] = true
		}
	}
	for _, t := range tags {
		t = strings.TrimPrefix(normalizeHashtag(t), "#")
		if t != "" && !digitsRe.MatchString(t) {
			seen[strings.ToLower(t)] = true
		}
	}
	return len(seen)
}

// ValidateOptions configures ValidateWithOptions.
type ValidateOptions struct {
	LocalOnly           bool
	Post                *domain.Post
	SkipStore           bool
	MediaPublicURLReady bool
	MediaURLFunc        func(domain.MediaAttachment) string
}

// Validate computes the warnings of a draft: forbidden brand phrases in the
// rendered text, the connector's Validate (length, empty text, …), the
// stricter length limit of the platform rules, too many hashtags,
// unfilled {{…}} placeholders and a link missing because the post's target
// URL is invalid. When the draft names an account, the
// connector's account-specific limits are used (publish.ValidateFor and
// publish.CapabilitiesFor, e.g. the character limit of a Mastodon
// instance). The result is never nil. It can be passed to
// review.Options.Validate.
func (s *Service) Validate(ctx context.Context, d *domain.PlatformDraft) []domain.Warning {
	return s.ValidateWithOptions(ctx, d, ValidateOptions{})
}

// ValidateLocal computes draft warnings without querying the store or remote
// platform endpoints. It can be passed to review.Options.ValidateLocal.
// Note: when callers know ZENITCAST_PUBLIC_URL is valid HTTPS, prefer
// ValidateWithOptions with LocalOnly: true, SkipStore: true, MediaPublicURLReady: true.
func (s *Service) ValidateLocal(ctx context.Context, d *domain.PlatformDraft) []domain.Warning {
	return s.ValidateWithOptions(ctx, d, ValidateOptions{LocalOnly: true, SkipStore: true})
}

// ValidateWithOptions computes the warnings of a draft according to opts.
func (s *Service) ValidateWithOptions(ctx context.Context, d *domain.PlatformDraft, opts ValidateOptions) []domain.Warning {
	if d == nil {
		return []domain.Warning{}
	}
	atts := decodeDraftMedia(d.Media)
	content := publish.PostContent{Text: d.Text, Hashtags: d.Hashtags, LinkURL: d.LinkURL, PlatformOptions: d.Options}
	if len(atts) > 0 {
		content.Media = make([]publish.MediaAttachment, len(atts))
		for i, a := range atts {
			var publicURL, localPath string
			if opts.MediaURLFunc != nil && a.AssetID != uuid.Nil {
				publicURL = strings.TrimSpace(opts.MediaURLFunc(a))
			} else if opts.MediaPublicURLReady && a.AssetID != uuid.Nil {
				publicURL = "https://media.zenitcast.invalid/api/media/public/" + a.AssetID.String()
			}
			// Mark ready attached assets with a non-URL path sentinel so
			// Facebook Page validation knows the asset will be loaded as binary
			// Data by MediaLoader at publish time.
			if opts.MediaPublicURLReady && a.AssetID != uuid.Nil && d.Platform == domain.PlatformMeta {
				localPath = "/media/ready/" + a.AssetID.String()
			}
			content.Media[i] = publish.MediaAttachment{
				Kind:       string(a.Kind),
				MIMEType:   a.MIMEType,
				AltText:    a.AltText,
				Transcript: a.Transcript,
				Path:       localPath,
				PublicURL:  publicURL,
				Width:      a.Width,
				Height:     a.Height,
				DurationMS: a.DurationMS,
			}
		}
	}
	var conn publish.Connector
	if s.opts.Registry != nil {
		conn, _ = s.opts.Registry.Get(d.Platform)
	}
	rendered := content.Render()
	var caps publish.Capabilities
	var acc *publish.Account
	vctx, cancel := context.WithTimeout(ctx, validationTimeout)
	defer cancel()
	if conn != nil {
		rendered = publish.Render(conn, content)
		if opts.LocalOnly {
			caps = conn.Capabilities()
		} else {
			acc = s.validationAccount(vctx, d)
			caps = publish.CapabilitiesFor(vctx, conn, acc)
		}
	}
	cfg := s.opts.Config
	out := brand.NewChecker(cfg.Brand().ForbiddenPhrases).Check(rendered)
	out = append(out, brand.CheckStyleRules(rendered, cfg.Brand().StyleRules)...)
	if s.platformDisabled(d.Platform) {
		out = append(out, domain.Warning{Code: WarningPlatformDisabled,
			Message: "Die Plattform ist deaktiviert. Aktiviere sie, bevor du den Entwurf freigibst oder einplanst."})
	}
	// The platform rules come first: their limit is the stricter one.
	if rules, ok := cfg.Platforms().Rules(d.Platform); ok {
		if rules.MaxLength > 0 && (caps.MaxLength == 0 || rules.MaxLength < caps.MaxLength) {
			displayName := caps.DisplayName
			if displayName == "" && s.opts.Prompts != nil {
				displayName = s.opts.Prompts.PlatformName(d.Platform)
			}
			if displayName == "" {
				displayName = d.Platform
			}
			out = append(out, publish.ValidateLength(rendered, publish.Capabilities{
				DisplayName: displayName, MaxLength: rules.MaxLength, LinkLength: caps.LinkLength})...)
		}
		if n := countHashtags(rendered, d.Hashtags); n > 0 && (!rules.Hashtags.Allowed() || n > rules.Hashtags.Max) {
			allowed := 0
			if rules.Hashtags.Allowed() {
				allowed = max(rules.Hashtags.Max, 0)
			}
			out = append(out, domain.Warning{Code: WarningTooManyHashtags,
				Message: fmt.Sprintf("Zu viele Hashtags: %d, erlaubt sind %d.", n, allowed)})
		}
	}
	if conn != nil {
		if opts.LocalOnly {
			out = append(out, conn.Validate(content)...)
		} else {
			out = append(out, publish.ValidateFor(vctx, conn, acc, content)...)
		}
	}
	for i, a := range atts {
		if (a.Kind == domain.MediaKindImage || a.Kind == domain.MediaKindVideo) && strings.TrimSpace(a.AltText) == "" {
			label := "ein Bild"
			if a.Kind == domain.MediaKindVideo {
				label = "ein Video"
			}
			out = append(out, domain.Warning{
				Code:    WarningMissingAltText,
				Message: fmt.Sprintf("Für %s (#%d) fehlt der Alternativtext (Alt-Text).", label, i+1),
			})
		}
	}
	if m := leftoverRe.FindString(rendered); m != "" {
		out = append(out, domain.Warning{Code: WarningPlaceholder,
			Message: fmt.Sprintf("Der Text enthält einen nicht ersetzten Platzhalter: %s", m)})
	}
	if s.linkMissing(vctx, d, opts) {
		out = append(out, domain.Warning{Code: publish.IssueLink, Message: "Die Ziel-Adresse des Beitrags ist ungültig; der Link fehlt."})
	}
	return dedupWarnings(out)
}

// linkMissing reports whether the draft has no link because the target URL
// of its post is invalid (e.g. a relative source item URL), so the warning
// is kept whenever the draft is validated again (edit, regenerate).
func (s *Service) linkMissing(ctx context.Context, d *domain.PlatformDraft, opts ValidateOptions) bool {
	if strings.TrimSpace(d.LinkURL) != "" {
		return false
	}
	var post *domain.Post
	if opts.Post != nil {
		post = opts.Post
	} else {
		if opts.SkipStore || d.PostID == uuid.Nil || s.st == nil {
			return false
		}
		var err error
		post, err = s.st.GetPost(ctx, d.PostID)
		if err != nil {
			return false
		}
	}
	_, err := s.draftLink(*post, d.Platform, nil)
	return err != nil
}

// validationTimeout bounds account-specific limit lookups (which may query
// the platform, e.g. a Mastodon instance) during validation.
const validationTimeout = 5 * time.Second

// validationAccount returns the connector view of the draft's account for
// account-specific validation, or nil when the draft has no account or it
// cannot be loaded (validation then uses the static limits). Only the
// non-secret settings are provided; credentials are never decrypted for
// validation.
func (s *Service) validationAccount(ctx context.Context, d *domain.PlatformDraft) *publish.Account {
	if d.AccountID == nil || s.st == nil {
		return nil
	}
	a, err := s.st.GetPlatformAccount(ctx, *d.AccountID)
	if err != nil || a.Platform != d.Platform {
		return nil
	}
	return &publish.Account{ID: a.ID, Platform: a.Platform, DisplayName: a.DisplayName, Settings: a.Settings}
}

// dedupWarnings keeps the first warning per code, except that different
// forbidden phrases and missing alt-text warnings are all kept.
func dedupWarnings(in []domain.Warning) []domain.Warning {
	out := make([]domain.Warning, 0, len(in))
	seen := map[string]bool{}
	for _, w := range in {
		key := w.Code
		if w.Code == brand.WarningForbiddenPhrase || w.Code == WarningMissingAltText {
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

func decodeDraftMedia(raw json.RawMessage) []domain.MediaAttachment {
	if len(raw) == 0 {
		return nil
	}
	var atts []domain.MediaAttachment
	if err := json.Unmarshal(raw, &atts); err != nil {
		return nil
	}
	return atts
}

func extractJSON(text string) (json.RawMessage, error) { return llm.ExtractJSON(text) }

func sortStrings(s []string) { sort.Strings(s) }
