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
	"github.com/Zenit-Hosting-de/ZenitCast/internal/media/card"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/settings"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store"
)

type mediaConfigProvider interface {
	Media() settings.MediaConfig
}

const (
	mediaPromptTemplatePath     = "prompts/media_prompt.txt"
	voiceoverScriptTemplatePath = "prompts/voiceover_script.txt"
	defaultMediaPromptTimeout   = 60 * time.Second
	defaultCardSpecTimeout      = 120 * time.Second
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
	if !mediaCfg.Autopilot.UseImportedStyle {
		return style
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

const (
	defaultImageNegativePrompt = "plastic skin, waxy texture, over-airbrushed, oversaturated HDR, artificial CGI sheen, deformed hands, extra fingers, garbled text, watermark"
	defaultVideoNegativePrompt = "morphing faces, flickering textures, jittery camera artifacts, melted limbs, synthetic CGI gloss, garbled text, watermark"
	defaultVideoDurationSecs   = 6
)

func requestsFlatGraphicStyle(brandVisualStyle string) bool {
	lower := strings.ToLower(brandVisualStyle)
	for _, kw := range []string{
		"flat", "graphic", "grafik", "vector", "vektor",
		"typograph", "typograf", "illustration", "infograph", "infograf",
		"text-overlay", "text overlay", "karten-layout", "card layout",
	} {
		if strings.Contains(lower, kw) {
			return true
		}
	}
	return false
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

	style := strings.TrimSpace(req.BrandVisualStyle)
	hint := strings.TrimSpace(req.Style)
	var parts []string
	var out domain.MediaPromptSuggestion

	switch req.Kind {
	case domain.MediaKindVideo:
		if aspect == "9:16" {
			parts = append(parts, "Cinematic vertical 9:16 Reel with UI safe-zone framing")
		} else {
			parts = append(parts, "Cinematic social media video with natural camera movement")
		}
		if text != "" {
			parts = append(parts, text)
		}
		parts = append(parts, "3-beat Reel direction: 0-1.5s immediate visual hook, 1.5-5s smooth camera movement with natural physical motion and reveal, 5-8s clean closing frame; natural directional lighting, realistic physics, tactile real-world textures, subtle realistic ambient sound cue")
		if style != "" {
			parts = append(parts, "style: "+style)
		}
		if hint != "" {
			parts = append(parts, hint)
		}
		out = domain.MediaPromptSuggestion{
			Prompt:          strings.Join(parts, ". "),
			NegativePrompt:  defaultVideoNegativePrompt,
			AltText:         truncate(req.Draft.Text, 160),
			AspectRatio:     aspect,
			DurationSeconds: defaultVideoDurationSecs,
		}
	default: // domain.MediaKindImage
		flat := requestsFlatGraphicStyle(style)
		if flat {
			parts = append(parts, "Clean editorial graphic visual for social media post")
		} else {
			parts = append(parts, "Candid editorial photograph for social media post")
		}
		if text != "" {
			parts = append(parts, text)
		}
		if !flat {
			parts = append(parts, "shot on 35mm or 50mm lens, natural directional lighting, tactile real-world textures, organic shallow depth of field, cohesive natural color grading, no stock-photo clichés or plastic CGI gloss")
		}
		if style != "" {
			parts = append(parts, "style: "+style)
		}
		if hint != "" {
			parts = append(parts, hint)
		}
		out = domain.MediaPromptSuggestion{
			Prompt:         strings.Join(parts, ". "),
			NegativePrompt: defaultImageNegativePrompt,
			AltText:        truncate(req.Draft.Text, 160),
			AspectRatio:    aspect,
		}
	}

	if req.IncludeVoiceover {
		out.VoiceoverScript = text
		out.DurationSeconds = 15
	}
	return out
}

// SuggestCardSpec uses the configured LLM adapter to distill a German draft
// into a crisp, structured card.Spec JSON for deterministic social-card
// rendering (no prose dumps, no ellipsis chops, no English photo prompts).
func (s *Service) SuggestCardSpec(ctx context.Context, draft domain.PlatformDraft, preferredTemplate, aspectRatio string) (*card.Spec, error) {
	if s == nil || s.opts.Jobs == nil || s.st == nil {
		return nil, errors.New("pipeline: card spec dependencies not configured")
	}
	prefTpl := card.NormalizeTemplate(preferredTemplate)
	aspect := normalizeAspectRatio(aspectRatio, domain.MediaKindImage)

	var sb strings.Builder
	sb.WriteString("Du gestaltest eine minimalistische deutsche Dark-Tech Social-Card im Editorial-Poster-Stil (1080x1350, 4:5).\n")
	sb.WriteString("Antworte AUSSCHLIESSLICH mit einem gültigen JSON-Objekt (kein Markdown-Text außenherum) für card.Spec:\n")
	sb.WriteString("{\n")
	sb.WriteString(`  "template": "pricing" | "hardware" | "discount" | "changelog" | "tip" | "status" | "spotlight" | "quote",` + "\n")
	sb.WriteString(`  "category": "kurze Kategorie oben rechts (z. B. ZENIT FLEX, GAMESERVER, RABATTE, MINECRAFT, DISCORD BOTS, TECHNIK, WIKI, SICHERHEIT)",` + "\n")
	sb.WriteString(`  "badge": "kurzer Eyebrow-Tag (1 bis 3 Wörter)",` + "\n")
	sb.WriteString(`  "headline": "weiße Hauptzeile (2 bis 5 Wörter, vollständige Aussage, endet sauber mit Punkt)",` + "\n")
	sb.WriteString(`  "headlineAccent": "rote Punchline (2 bis 4 Wörter, vollständige Aussage, ohne Auslassungspunkte)",` + "\n")
	sb.WriteString(`  "subline": "genau 1 kurzer Satz (höchstens 12 Wörter)",` + "\n")
	sb.WriteString(`  "price": "nur bei pricing (z. B. 0,038 € oder 1,29 €)",` + "\n")
	sb.WriteString(`  "pricePrefix": "optional z. B. ab",` + "\n")
	sb.WriteString(`  "priceUnit": "optional z. B. / Std. oder je 30 Tage",` + "\n")
	sb.WriteString(`  "priceNote": "optional 1 kurze Zeile (z. B. Preise nach § 19 UStG ohne USt.)",` + "\n")
	sb.WriteString(`  "metricValue": "nur bei discount (z. B. +20 % oder -9 %)",` + "\n")
	sb.WriteString(`  "metricLabel": "kurze Erklärung zur Kennzahl (höchstens 6 Wörter)",` + "\n")
	sb.WriteString(`  "specs": [{"label": "kurz", "value": "Zahl/Fakt", "subtext": "optional kurz nur bei hardware", "featured": false}],` + "\n")
	sb.WriteString(`  "highlights": ["entweder 3 bis 4 kurze Schritte (max 75 Zeichen) bei tip, oder 2 bis 3 kurze Chips (max 3 Wörter) bei pricing/discount/spotlight/quote"],` + "\n")
	sb.WriteString(`  "entries": [{"category": "Neu" | "Verbessert" | "Behoben" | "Sicherheit", "text": "kurzer Punkt"}],` + "\n")
	sb.WriteString(`  "quoteText": "nur bei quote (1 bis 2 prägnante Sätze)",` + "\n")
	sb.WriteString(`  "quoteAuthor": "nur bei quote (z. B. Zenit Hosting)",` + "\n")
	sb.WriteString(`  "quoteRole": "nur bei quote (z. B. Standort Deutschland)",` + "\n")
	sb.WriteString(`  "cta": "kurzer Footer-Hinweis (z. B. Link in der Bio, Tarife vergleichen, Guide im Wiki)"` + "\n")
	sb.WriteString("}\n\n")
	sb.WriteString("Harte Regeln:\n")
	if prefTpl != "" {
		sb.WriteString("- Bevorzugtes Template: \"" + prefTpl + "\" (nur auf \"discount\" wechseln, wenn es um Rabatt/Bonus in % ohne €-Tarifpreis geht).\n")
	}
	sb.WriteString("- Nutze AUSSCHLIESSLICH Zahlen und Fakten aus den Eingabedaten (keine erfundenen Preise, Rabatte, Zeiten oder Spezifikationen).\n")
	sb.WriteString("- Schreibe niemals den Städtenamen Nürnberg; verwende immer Deutschland.\n")
	sb.WriteString("- Keine Emojis, kein Markdown (**, *, #), keine URLs, keine Hashtags, keine Gedankenstriche (–/—), niemals Auslassungspunkte (...).\n")
	sb.WriteString("- Markiere bei specs höchstens EIN Element mit \"featured\": true.\n")
	sb.WriteString("- Bei hardware genau 6 kompakte Kacheln mit kurzem subtext; jedes value-Feld muss für sich allein verständlich sein (z. B. \"DDoS-Schutz\" statt \"Inklusive\"). Bei pricing/discount/spotlight 3 bis 4 kurze Zeilen ohne subtext.\n\n")

	data := struct {
		Platform string `json:"platform"`
		Text     string `json:"text"`
	}{
		Platform: draft.Platform,
		Text:     truncate(draft.Text, 2200),
	}
	block, err := dataBlock(data)
	if err != nil {
		return nil, err
	}
	sb.WriteString(block)

	job, err := s.opts.Jobs.EnqueueSpec(ctx, jobs.Spec{
		Task:       domain.TaskMediaPrompt,
		Prompt:     sb.String(),
		ExpectJSON: true,
		Correlation: map[string]any{
			"draftId": draft.ID,
			"kind":    "card-spec",
		},
	})
	if err != nil {
		return nil, err
	}

	waitCtx, cancel := context.WithTimeout(ctx, defaultCardSpecTimeout)
	defer cancel()
	ticker := time.NewTicker(mediaPromptPollInterval)
	defer ticker.Stop()

	for {
		cur, gerr := s.st.GetLLMJob(waitCtx, job.ID)
		if gerr != nil {
			return nil, gerr
		}
		switch cur.Status {
		case domain.JobDone:
			return parseCardSpecResult(cur.Result, prefTpl, aspect)
		case domain.JobFailed:
			return nil, errors.New("pipeline: card spec job failed")
		}
		select {
		case <-waitCtx.Done():
			return nil, waitCtx.Err()
		case <-ticker.C:
		}
	}
}

func parseCardSpecResult(raw json.RawMessage, defaultTpl, aspectRatio string) (*card.Spec, error) {
	var stored jobs.StoredResult
	if err := json.Unmarshal(raw, &stored); err != nil {
		return nil, err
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
			return nil, err
		}
		js = extracted
	}
	if len(js) == 0 {
		return nil, errors.New("pipeline: empty card spec JSON")
	}
	var spec card.Spec
	if err := json.Unmarshal(js, &spec); err != nil {
		return nil, fmt.Errorf("pipeline: invalid card spec JSON: %w", err)
	}
	if strings.TrimSpace(spec.Headline) == "" && strings.TrimSpace(spec.QuoteText) == "" {
		return nil, errors.New("pipeline: card spec has empty headline")
	}
	spec.AspectRatio = aspectRatio
	spec.Normalize(defaultTpl)
	return &spec, nil
}

// Compile-time checks.
var (
	_ media.PromptSuggester = (*MediaPromptSuggester)(nil)
	_ media.PromptSuggester = (*Service)(nil)
	_                       = store.ErrNotFound
)
