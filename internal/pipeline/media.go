package pipeline

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/defaults"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/brand"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/jobs"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/media"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/settings"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store"
)

type mediaConfigProvider interface {
	Media() settings.MediaConfig
}

const (
	mediaPromptTemplatePath     = "prompts/media_prompt.txt"
	voiceoverScriptTemplatePath = "prompts/voiceover_script.txt"
	defaultMediaPromptTimeout   = 25 * time.Second
	mediaPromptPollInterval     = 250 * time.Millisecond
)

// MediaPromptSuggester adapts a *pipeline.Service to media.PromptSuggester.
type MediaPromptSuggester struct {
	svc *Service
}

// NewMediaPromptSuggester returns a media.PromptSuggester backed by svc.
func NewMediaPromptSuggester(svc *Service) *MediaPromptSuggester {
	return &MediaPromptSuggester{svc: svc}
}

// SuggestMediaPrompt delegates prompt suggestion to the wrapped pipeline service.
func (m *MediaPromptSuggester) SuggestMediaPrompt(ctx context.Context, req media.PromptSuggestRequest) (domain.MediaPromptSuggestion, error) {
	if m == nil || m.svc == nil {
		return domain.MediaPromptSuggestion{}, errors.New("pipeline: service is not configured")
	}
	return m.svc.SuggestMediaPrompt(ctx, req)
}

var aspectRatioRe = regexp.MustCompile(`^[1-9][0-9]?:[1-9][0-9]?$`)

func normalizeAspectRatio(raw string, kind domain.MediaKind) string {
	aspect := strings.TrimSpace(raw)
	if aspect != "" && aspectRatioRe.MatchString(aspect) {
		return aspect
	}
	if kind != domain.MediaKindAudio {
		return "16:9"
	}
	return ""
}

// SuggestMediaPrompt builds a media generation prompt (and optional voiceover
// script) for a draft using domain.TaskMediaPrompt and the shipped templates
// defaults/prompts/media_prompt.txt and defaults/prompts/voiceover_script.txt.
// When no LLM adapter is configured for TaskMediaPrompt, it falls back to a
// deterministic suggestion derived from the draft text and brand settings.
func (s *Service) SuggestMediaPrompt(ctx context.Context, req media.PromptSuggestRequest) (domain.MediaPromptSuggestion, error) {
	if !req.Kind.Valid() {
		return domain.MediaPromptSuggestion{}, fmt.Errorf("%w: invalid media kind %q", ErrInvalidInput, req.Kind)
	}
	aspect := normalizeAspectRatio(req.AspectRatio, req.Kind)
	req.BrandVisualStyle = s.enrichBrandVisualStyle(req.BrandVisualStyle, req.Kind)

	prompt, err := s.buildMediaPromptText(req, aspect)
	if err != nil {
		return domain.MediaPromptSuggestion{}, err
	}

	job, err := s.opts.Jobs.EnqueueSpec(ctx, jobs.Spec{
		Task:       domain.TaskMediaPrompt,
		Prompt:     prompt,
		ExpectJSON: true,
		Correlation: map[string]any{
			"draftId":          req.Draft.ID,
			"kind":             req.Kind,
			"includeVoiceover": req.IncludeVoiceover,
		},
	})
	if err != nil {
		if errors.Is(err, jobs.ErrNoAdapters) {
			return fallbackMediaPromptSuggestion(req, aspect), nil
		}
		return domain.MediaPromptSuggestion{}, err
	}

	waitCtx, cancel := context.WithTimeout(ctx, defaultMediaPromptTimeout)
	defer cancel()

	ticker := time.NewTicker(mediaPromptPollInterval)
	defer ticker.Stop()

	for {
		cur, gerr := s.st.GetLLMJob(waitCtx, job.ID)
		if gerr != nil {
			if errors.Is(gerr, context.DeadlineExceeded) || errors.Is(gerr, context.Canceled) {
				if ctx.Err() != nil {
					return domain.MediaPromptSuggestion{}, ctx.Err()
				}
				return fallbackMediaPromptSuggestion(req, aspect), nil
			}
			return domain.MediaPromptSuggestion{}, gerr
		}
		switch cur.Status {
		case domain.JobDone:
			suggestion, perr := parseMediaPromptResult(cur.Result, aspect)
			if perr != nil {
				s.log.Warn("parse media prompt suggestion failed; using fallback", "job", job.ID, "err", perr)
				return fallbackMediaPromptSuggestion(req, aspect), nil
			}
			return suggestion, nil
		case domain.JobFailed:
			return fallbackMediaPromptSuggestion(req, aspect), nil
		}
		select {
		case <-waitCtx.Done():
			if ctx.Err() != nil {
				return domain.MediaPromptSuggestion{}, ctx.Err()
			}
			return fallbackMediaPromptSuggestion(req, aspect), nil
		case <-ticker.C:
		}
	}
}

func (s *Service) buildMediaPromptText(req media.PromptSuggestRequest, aspect string) (string, error) {
	tmplPath := mediaPromptTemplatePath
	if req.Kind == domain.MediaKindAudio {
		tmplPath = voiceoverScriptTemplatePath
	}
	rawTmpl, err := fs.ReadFile(s.opts.Prompts.fsys(), tmplPath)
	if err != nil {
		rawTmpl, err = fs.ReadFile(defaults.FS, tmplPath)
		if err != nil {
			return "", fmt.Errorf("pipeline: load prompt template %s: %w", tmplPath, err)
		}
	}

	br := s.opts.Config.Brand()
	lang := "Deutsch"
	if strings.EqualFold(strings.TrimSpace(br.Language), "en") {
		lang = "English"
	}
	visualStyle := strings.TrimSpace(req.BrandVisualStyle)
	if visualStyle == "" {
		visualStyle = "sauber, modern, markenkonform"
	}
	hint := strings.TrimSpace(req.Style)
	if hint == "" {
		hint = "kein zusätzlicher Hinweis"
	}
	voiceoverFlag := "nein"
	if req.IncludeVoiceover {
		voiceoverFlag = "ja"
	}

	vars := map[string]string{
		"mediaKind":             string(req.Kind),
		"platformName":          s.opts.Prompts.PlatformName(req.Draft.Platform),
		"aspectRatio":           normalizeAspectRatio(aspect, req.Kind),
		"language":              lang,
		"includeVoiceover":      voiceoverFlag,
		"targetDurationSeconds": strconv.Itoa(15),
	}

	data := struct {
		Platform         string   `json:"platform"`
		Text             string   `json:"text"`
		Hashtags         []string `json:"hashtags,omitempty"`
		LinkURL          string   `json:"linkUrl,omitempty"`
		BrandVisualStyle string   `json:"brandVisualStyle,omitempty"`
		Hint             string   `json:"hint,omitempty"`
	}{
		Platform:         req.Draft.Platform,
		Text:             truncate(req.Draft.Text, 2000),
		Hashtags:         req.Draft.Hashtags,
		LinkURL:          req.Draft.LinkURL,
		BrandVisualStyle: visualStyle,
		Hint:             hint,
	}

	var sb strings.Builder
	sb.WriteString(strings.TrimSpace(brand.Render(br)))
	sb.WriteString("\n\n")
	sb.WriteString(strings.TrimSpace(RenderTemplate(string(rawTmpl), vars)))
	sb.WriteString("\n\n")
	block, err := dataBlock(data)
	if err != nil {
		return "", err
	}
	sb.WriteString(block)
	return sb.String(), nil
}

func (s *Service) enrichBrandVisualStyle(base string, kind domain.MediaKind) string {
	style := strings.TrimSpace(base)
	if s.opts.Config == nil {
		return style
	}
	mc, ok := s.opts.Config.(mediaConfigProvider)
	if !ok {
		return style
	}
	mediaCfg := mc.Media()
	if style == "" {
		style = strings.TrimSpace(mediaCfg.Defaults.BrandVisualStyle)
	}
	bs := mediaCfg.BrandStyle
	if bs == nil {
		return style
	}
	return mergeBrandStyleVisual(style, bs, kind)
}

func mergeBrandStyleVisual(base string, bs *domain.BrandStyleProfile, kind domain.MediaKind) string {
	base = strings.TrimSpace(base)
	if bs == nil {
		return base
	}
	lowerBase := strings.ToLower(base)
	var parts []string
	if base != "" {
		parts = append(parts, base)
	}
	addRaw := func(val string) {
		v := strings.TrimSpace(val)
		if v == "" || (lowerBase != "" && strings.Contains(lowerBase, strings.ToLower(v))) {
			return
		}
		parts = append(parts, v)
	}
	addLabeled := func(label, val string) {
		v := strings.TrimSpace(val)
		if v == "" || (lowerBase != "" && strings.Contains(lowerBase, strings.ToLower(v))) {
			return
		}
		parts = append(parts, label+": "+v)
	}

	addRaw(bs.VisualStyle)
	switch kind {
	case domain.MediaKindImage:
		addLabeled("Bild-Prompt-Leitfaden", bs.ImagePromptGuide)
	case domain.MediaKindVideo:
		addLabeled("Video-Prompt-Leitfaden", bs.VideoPromptGuide)
		addLabeled("Video-/Reel-Stil", bs.VideoStyle)
	}
	addLabeled("Layout & Bildaufbau", bs.LayoutPattern)
	addLabeled("Grafikstil", bs.GraphicStyle)
	addLabeled("Typografie", bs.TypographyStyle)
	addLabeled("Text-Overlays", bs.TextOverlayStyle)
	addLabeled("Hintergrund", bs.BackgroundStyle)
	if bs.ColorRoles != nil {
		var roles []string
		for _, role := range []struct {
			label string
			val   string
		}{
			{"Hintergrund", bs.ColorRoles.Background},
			{"Fläche", bs.ColorRoles.Surface},
			{"Akzent", bs.ColorRoles.Accent},
			{"Text", bs.ColorRoles.Text},
		} {
			if v := strings.TrimSpace(role.val); v != "" {
				roles = append(roles, role.label+"="+v)
			}
		}
		if len(roles) > 0 {
			addLabeled("Farbrollen", strings.Join(roles, ", "))
		}
	}
	if elems := cleanNonEmpty(bs.VisualElements); len(elems) > 0 {
		addLabeled("Wiederkehrende Elemente", strings.Join(elems, ", "))
	}
	if colors := cleanNonEmpty(bs.ColorPalette); len(colors) > 0 {
		addLabeled("Farbpalette", strings.Join(colors, ", "))
	}
	addLabeled("Licht & Stimmung", bs.LightingMood)
	addLabeled("Bildaufbau", bs.Composition)
	if dos := cleanNonEmpty(bs.DoRules); len(dos) > 0 {
		addLabeled("Do", strings.Join(dos, "; "))
	}
	if donts := cleanNonEmpty(bs.DontRules); len(donts) > 0 {
		addLabeled("Don't", strings.Join(donts, "; "))
	}
	return strings.Join(parts, ". ")
}

func cleanNonEmpty(in []string) []string {
	out := make([]string, 0, len(in))
	for _, s := range in {
		if t := strings.TrimSpace(s); t != "" {
			out = append(out, t)
		}
	}
	return out
}

// parseMediaPromptResult extracts and validates a MediaPromptSuggestion from a
// stored llm_job result JSON payload.
func parseMediaPromptResult(raw json.RawMessage, defaultAspect string) (domain.MediaPromptSuggestion, error) {
	var stored jobs.StoredResult
	if err := json.Unmarshal(raw, &stored); err != nil {
		return domain.MediaPromptSuggestion{}, err
	}
	js := stored.JSON
	if len(js) == 0 && len(stored.Variants) > 0 {
		js = stored.Variants[0].JSON
		if len(js) == 0 && strings.TrimSpace(stored.Variants[0].Text) != "" {
			if extracted, err := extractJSON(stored.Variants[0].Text); err == nil {
				js = extracted
			}
		}
	}
	if len(js) == 0 && strings.TrimSpace(stored.Text) != "" {
		extracted, err := extractJSON(stored.Text)
		if err != nil {
			return domain.MediaPromptSuggestion{}, err
		}
		js = extracted
	}
	if len(js) == 0 {
		return domain.MediaPromptSuggestion{}, errors.New("pipeline: empty media prompt response")
	}

	return parseMediaPromptJSON(js, defaultAspect)
}

func parseMediaPromptJSON(raw []byte, defaultAspect string) (domain.MediaPromptSuggestion, error) {
	var s domain.MediaPromptSuggestion
	if err := json.Unmarshal(raw, &s); err != nil {
		return domain.MediaPromptSuggestion{}, fmt.Errorf("pipeline: invalid media prompt JSON: %w", err)
	}
	s.Prompt = strings.TrimSpace(s.Prompt)
	s.NegativePrompt = strings.TrimSpace(s.NegativePrompt)
	s.AltText = strings.TrimSpace(s.AltText)
	s.AspectRatio = strings.TrimSpace(s.AspectRatio)
	s.VoiceoverScript = strings.TrimSpace(s.VoiceoverScript)
	if s.Prompt == "" && s.VoiceoverScript != "" {
		s.Prompt = s.VoiceoverScript
	}
	if s.Prompt == "" {
		return domain.MediaPromptSuggestion{}, errors.New("pipeline: media prompt suggestion has empty prompt")
	}
	if s.AltText == "" {
		s.AltText = truncate(s.Prompt, 160)
	}
	if s.AspectRatio == "" {
		s.AspectRatio = defaultAspect
	}
	if s.DurationSeconds < 0 {
		s.DurationSeconds = 0
	}
	return s, nil
}

func fallbackMediaPromptSuggestion(req media.PromptSuggestRequest, aspect string) domain.MediaPromptSuggestion {
	text := truncate(req.Draft.Text, 220)
	if req.Kind == domain.MediaKindAudio {
		return domain.MediaPromptSuggestion{
			Prompt:          text,
			AltText:         truncate(req.Draft.Text, 160),
			VoiceoverScript: text,
			DurationSeconds: 15,
		}
	}
	parts := []string{"Editorial visual for social media post"}
	if text != "" {
		parts = append(parts, text)
	}
	if style := strings.TrimSpace(req.BrandVisualStyle); style != "" {
		parts = append(parts, "style: "+style)
	}
	if hint := strings.TrimSpace(req.Style); hint != "" {
		parts = append(parts, hint)
	}
	out := domain.MediaPromptSuggestion{
		Prompt:      strings.Join(parts, ". "),
		AltText:     truncate(req.Draft.Text, 160),
		AspectRatio: aspect,
	}
	if req.IncludeVoiceover {
		out.VoiceoverScript = text
		out.DurationSeconds = 15
	}
	return out
}

// Compile-time checks.
var (
	_ media.PromptSuggester = (*MediaPromptSuggester)(nil)
	_ media.PromptSuggester = (*Service)(nil)
	_                       = store.ErrNotFound
)
