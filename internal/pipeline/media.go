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

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/defaults"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/brand"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/jobs"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/media"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/media/card"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/media/provider"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/settings"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store"
)

type mediaConfigProvider interface {
	Media() settings.MediaConfig
}

const (
	mediaPromptTemplatePath      = "prompts/media_prompt.txt"
	voiceoverScriptTemplatePath  = "prompts/voiceover_script.txt"
	defaultMediaPromptTimeout    = 60 * time.Second
	defaultCardSpecTimeout       = 120 * time.Second
	mediaPromptPollInterval      = 250 * time.Millisecond
	defaultVoiceoverDurationSecs = 12
	minVoiceoverDurationSecs     = 10
	maxVoiceoverDurationSecs     = 20
	maxVoiceoverWordBudget       = 38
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
	return s.SuggestCardSpecWithComment(ctx, draft, preferredTemplate, aspectRatio, "")
}

// SuggestCardSpecWithComment behaves like SuggestCardSpec and additionally
// honors an optional user change request (e.g. "anderes Layout, mehr Fokus auf
// Hardware") while preserving strict no-hallucination rules.
func (s *Service) SuggestCardSpecWithComment(ctx context.Context, draft domain.PlatformDraft, preferredTemplate, aspectRatio, comment string) (*card.Spec, error) {
	if s == nil || s.opts.Jobs == nil || s.st == nil {
		return nil, errors.New("pipeline: card spec dependencies not configured")
	}
	prefTpl := card.NormalizeTemplate(preferredTemplate)
	aspect := normalizeAspectRatio(aspectRatio, domain.MediaKindImage)
	cleanComment := truncate(strings.TrimSpace(comment), 2000)

	var sb strings.Builder
	sb.WriteString("Du gestaltest eine minimalistische deutsche Dark-Tech Social-Card im Editorial-Poster-Stil (1080x1350, 4:5).\n")
	sb.WriteString("Antworte AUSSCHLIESSLICH mit einem gültigen JSON-Objekt (kein Markdown-Text außenherum) für card.Spec:\n")
	sb.WriteString("{\n")
	sb.WriteString(`  "template": "pricing" | "hardware" | "discount" | "changelog" | "tip" | "status" | "spotlight" | "quote" | "event",` + "\n")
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
		Platform    string `json:"platform"`
		Text        string `json:"text"`
		UserComment string `json:"userComment,omitempty"`
	}{
		Platform:    draft.Platform,
		Text:        truncate(draft.Text, 2200),
		UserComment: cleanComment,
	}
	if cleanComment != "" {
		sb.WriteString("- WICHTIG: Berücksichtige den konkreten Änderungswunsch aus `userComment` für Bildaufbau, Schwerpunkt, Template-Wahl und Tonalität (ohne Fakten, Preise oder Rabatte zu erfinden).\n")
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

type llmJobGetter interface {
	GetLLMJob(ctx context.Context, id uuid.UUID) (*domain.LLMJob, error)
}

// SuggestVoiceoverForCard produces a clean, natural German spoken Reel
// voiceover script targeting targetDurationSecs (default 12s, clamped 10..20s).
// When an LLM adapter is available it requests a concise script via
// voiceover_script.txt and sanitizes the result with NormalizeGermanSpeechText
// and TrimSpeechToWordBudget(..., 38). Whenever the LLM is unavailable, fails,
// times out, or yields empty/unusable output, it deterministically falls back
// to provider.BuildFallbackVoiceoverScript built from spec or sanitized draft text.
func (s *Service) SuggestVoiceoverForCard(ctx context.Context, draft domain.PlatformDraft, spec *card.Spec, targetDurationSecs int) (script string, altText string, durationSecs int) {
	return s.SuggestVoiceoverForCardWithComment(ctx, draft, spec, targetDurationSecs, "")
}

// SuggestVoiceoverForCardWithComment behaves like SuggestVoiceoverForCard and
// honors an optional user comment (e.g. tone, focus, or occasion) as untrusted
// fenced input data.
func (s *Service) SuggestVoiceoverForCardWithComment(ctx context.Context, draft domain.PlatformDraft, spec *card.Spec, targetDurationSecs int, comment string) (script string, altText string, durationSecs int) {
	var getter llmJobGetter
	if s != nil && s.st != nil {
		getter = s.st
	}
	return s.suggestVoiceoverForCardWithComment(ctx, getter, draft, spec, targetDurationSecs, comment)
}

func (s *Service) suggestVoiceoverForCard(ctx context.Context, getter llmJobGetter, draft domain.PlatformDraft, spec *card.Spec, targetDurationSecs int) (script string, altText string, durationSecs int) {
	return s.suggestVoiceoverForCardWithComment(ctx, getter, draft, spec, targetDurationSecs, "")
}

func (s *Service) suggestVoiceoverForCardWithComment(ctx context.Context, getter llmJobGetter, draft domain.PlatformDraft, spec *card.Spec, targetDurationSecs int, comment string) (script string, altText string, durationSecs int) {
	dur := clampVoiceoverDuration(targetDurationSecs)
	fallback := func() (string, string, int) {
		return fallbackVoiceoverForCard(draft, spec, dur)
	}

	if s == nil || s.opts.Jobs == nil || getter == nil || ctx.Err() != nil {
		return fallback()
	}

	prompt, err := s.buildVoiceoverCardPromptText(draft, spec, dur, comment)
	if err != nil {
		if s.log != nil {
			s.log.Warn("build voiceover prompt failed; using deterministic fallback", "draftId", draft.ID, "err", err)
		}
		return fallback()
	}

	job, err := s.opts.Jobs.EnqueueSpec(ctx, jobs.Spec{
		Task:       domain.TaskMediaPrompt,
		Prompt:     prompt,
		ExpectJSON: true,
		Correlation: map[string]any{
			"draftId":          draft.ID,
			"kind":             domain.MediaKindAudio,
			"voiceoverForCard": true,
		},
	})
	if err != nil {
		if !errors.Is(err, jobs.ErrNoAdapters) && s.log != nil {
			s.log.Warn("enqueue voiceover job failed; using deterministic fallback", "draftId", draft.ID, "err", err)
		}
		return fallback()
	}

	waitCtx, cancel := context.WithTimeout(ctx, defaultMediaPromptTimeout)
	defer cancel()

	ticker := time.NewTicker(mediaPromptPollInterval)
	defer ticker.Stop()

	for {
		cur, gerr := getter.GetLLMJob(waitCtx, job.ID)
		if gerr != nil {
			return fallback()
		}
		switch cur.Status {
		case domain.JobDone:
			suggestion, perr := parseMediaPromptResult(cur.Result, "")
			if perr != nil {
				if s.log != nil {
					s.log.Warn("parse voiceover suggestion failed; using deterministic fallback", "job", job.ID, "err", perr)
				}
				return fallback()
			}
			rawScript := strings.TrimSpace(suggestion.VoiceoverScript)
			if rawScript == "" {
				rawScript = strings.TrimSpace(suggestion.Prompt)
			}
			cleaned := provider.NormalizeGermanSpeechText(rawScript)
			cleaned = provider.TrimSpeechToWordBudget(cleaned, maxVoiceoverWordBudget)
			if cleaned == "" {
				return fallback()
			}
			alt := provider.NormalizeGermanSpeechText(strings.TrimSpace(suggestion.AltText))
			if alt == "" {
				alt = truncate(cleaned, 160)
			} else {
				alt = truncate(alt, 240)
			}
			outDur := dur
			if suggestion.DurationSeconds > 0 {
				outDur = clampVoiceoverDuration(suggestion.DurationSeconds)
			}
			return cleaned, alt, outDur
		case domain.JobFailed:
			return fallback()
		}
		select {
		case <-waitCtx.Done():
			return fallback()
		case <-ticker.C:
		}
	}
}

func clampVoiceoverDuration(secs int) int {
	if secs <= 0 {
		return defaultVoiceoverDurationSecs
	}
	if secs < minVoiceoverDurationSecs {
		return minVoiceoverDurationSecs
	}
	if secs > maxVoiceoverDurationSecs {
		return maxVoiceoverDurationSecs
	}
	return secs
}

func (s *Service) buildVoiceoverCardPromptText(draft domain.PlatformDraft, spec *card.Spec, targetDurationSecs int, comment string) (string, error) {
	var rawTmpl []byte
	var err error
	if s.opts.Prompts != nil {
		rawTmpl, err = fs.ReadFile(s.opts.Prompts.fsys(), voiceoverScriptTemplatePath)
	}
	if len(rawTmpl) == 0 || err != nil {
		rawTmpl, err = fs.ReadFile(defaults.FS, voiceoverScriptTemplatePath)
		if err != nil {
			return "", fmt.Errorf("pipeline: load prompt template %s: %w", voiceoverScriptTemplatePath, err)
		}
	}

	lang := "Deutsch"
	var brandHeader string
	if s.opts.Config != nil {
		br := s.opts.Config.Brand()
		if strings.EqualFold(strings.TrimSpace(br.Language), "en") {
			lang = "English"
		}
		brandHeader = strings.TrimSpace(brand.Render(br))
	}

	platformName := strings.TrimSpace(draft.Platform)
	if s.opts.Prompts != nil {
		if pn := strings.TrimSpace(s.opts.Prompts.PlatformName(draft.Platform)); pn != "" {
			platformName = pn
		}
	}
	if platformName == "" {
		platformName = "Instagram"
	}

	vars := map[string]string{
		"platformName":          platformName,
		"language":              lang,
		"targetDurationSeconds": strconv.Itoa(targetDurationSecs),
	}

	type cardInput struct {
		Template       string                `json:"template,omitempty"`
		Category       string                `json:"category,omitempty"`
		Badge          string                `json:"badge,omitempty"`
		Headline       string                `json:"headline,omitempty"`
		HeadlineAccent string                `json:"headlineAccent,omitempty"`
		Subline        string                `json:"subline,omitempty"`
		Price          string                `json:"price,omitempty"`
		MetricValue    string                `json:"metricValue,omitempty"`
		MetricLabel    string                `json:"metricLabel,omitempty"`
		Specs          []card.SpecItem       `json:"specs,omitempty"`
		Highlights     []string              `json:"highlights,omitempty"`
		Entries        []card.ChangelogEntry `json:"entries,omitempty"`
		QuoteText      string                `json:"quoteText,omitempty"`
		CTA            string                `json:"cta,omitempty"`
	}

	hint := "Reel-Voiceover für @zenit.hosting: 25 bis 35 Wörter, klarer Einstieg, 1 bis 2 konkrete Fakten, knapper Abschluss."
	if cleanComment := truncate(strings.TrimSpace(comment), 2000); cleanComment != "" {
		hint += " Benutzer-Wunsch (ohne erfundene Fakten berücksichtigen): " + cleanComment
	}
	data := struct {
		Platform string     `json:"platform"`
		Text     string     `json:"text"`
		Hint     string     `json:"hint,omitempty"`
		Card     *cardInput `json:"card,omitempty"`
	}{
		Platform: draft.Platform,
		Text:     truncate(draft.Text, 2000),
		Hint:     hint,
	}
	if spec != nil {
		data.Card = &cardInput{
			Template:       strings.TrimSpace(spec.Template),
			Category:       strings.TrimSpace(spec.Category),
			Badge:          strings.TrimSpace(spec.Badge),
			Headline:       strings.TrimSpace(spec.Headline),
			HeadlineAccent: strings.TrimSpace(spec.HeadlineAccent),
			Subline:        strings.TrimSpace(spec.Subline),
			Price:          joinNonEmpty(" ", spec.PricePrefix, spec.Price, spec.PriceUnit),
			MetricValue:    strings.TrimSpace(spec.MetricValue),
			MetricLabel:    strings.TrimSpace(spec.MetricLabel),
			Specs:          spec.Specs,
			Highlights:     spec.Highlights,
			Entries:        spec.Entries,
			QuoteText:      strings.TrimSpace(spec.QuoteText),
			CTA:            strings.TrimSpace(spec.CTA),
		}
	}

	var sb strings.Builder
	if brandHeader != "" {
		sb.WriteString(brandHeader)
		sb.WriteString("\n\n")
	}
	if s.eventContextFn != nil {
		if evCtx := strings.TrimSpace(s.eventContextFn(context.Background())); evCtx != "" {
			sb.WriteString(evCtx)
			sb.WriteString("\n\n")
		}
	}
	sb.WriteString(strings.TrimSpace(RenderTemplate(string(rawTmpl), vars)))
	sb.WriteString("\n\n")
	block, err := dataBlock(data)
	if err != nil {
		return "", err
	}
	sb.WriteString(block)
	return sb.String(), nil
}

func fallbackVoiceoverForCard(draft domain.PlatformDraft, spec *card.Spec, targetDurationSecs int) (string, string, int) {
	dur := clampVoiceoverDuration(targetDurationSecs)
	var script string
	if spec != nil {
		headline := strings.TrimSpace(spec.Headline)
		accent := strings.TrimSpace(spec.HeadlineAccent)
		summary := strings.TrimSpace(spec.Subline)
		if summary == "" {
			summary = strings.TrimSpace(spec.QuoteText)
		}
		facts := collectCardVoiceoverFacts(spec)
		cta := strings.TrimSpace(spec.CTA)
		script = provider.BuildFallbackVoiceoverScript(headline, accent, summary, facts, cta)
	}
	if script == "" {
		script = provider.BuildFallbackVoiceoverScript("", "", draft.Text, nil, "")
	}
	altText := truncate(script, 160)
	return script, altText, dur
}

func collectCardVoiceoverFacts(spec *card.Spec) []string {
	if spec == nil {
		return nil
	}
	var facts []string
	if p := joinNonEmpty(" ", spec.PricePrefix, spec.Price, spec.PriceUnit); p != "" {
		facts = append(facts, p)
	}
	if m := joinNonEmpty(" ", spec.MetricValue, spec.MetricLabel); m != "" {
		facts = append(facts, m)
	}
	if len(spec.Specs) > 0 {
		ordered := make([]card.SpecItem, 0, len(spec.Specs))
		for _, item := range spec.Specs {
			if item.Featured {
				ordered = append(ordered, item)
			}
		}
		for _, item := range spec.Specs {
			if !item.Featured {
				ordered = append(ordered, item)
			}
		}
		added := 0
		for _, item := range ordered {
			if added >= 3 {
				break
			}
			label := strings.TrimSpace(item.Label)
			val := strings.TrimSpace(item.Value)
			switch {
			case label != "" && val != "":
				facts = append(facts, label+": "+val)
				added++
			case val != "":
				facts = append(facts, val)
				added++
			case label != "":
				facts = append(facts, label)
				added++
			}
		}
	}
	addedHL := 0
	for _, h := range spec.Highlights {
		if addedHL >= 3 {
			break
		}
		if t := strings.TrimSpace(h); t != "" {
			facts = append(facts, t)
			addedHL++
		}
	}
	addedEntries := 0
	for _, e := range spec.Entries {
		if addedEntries >= 3 {
			break
		}
		if t := strings.TrimSpace(e.Text); t != "" {
			facts = append(facts, t)
			addedEntries++
		}
	}
	return facts
}

func joinNonEmpty(sep string, parts ...string) string {
	clean := make([]string, 0, len(parts))
	for _, p := range parts {
		if t := strings.TrimSpace(p); t != "" {
			clean = append(clean, t)
		}
	}
	return strings.Join(clean, sep)
}

// Compile-time checks.
var (
	_ media.PromptSuggester = (*MediaPromptSuggester)(nil)
	_ media.PromptSuggester = (*Service)(nil)
	_                       = store.ErrNotFound
)
