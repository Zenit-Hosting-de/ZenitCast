// Package content provides the Google Flow / Veo-3 Prompt Studio.
// It transforms Zenit-Hosting context feed items, source items and manual
// briefs into structured, copy-ready prompts (scene, camera movement,
// lighting, visual style, aspect ratio and duration) tailored for vertical
// short-form (9:16) and landscape (16:9) publishing channels.
package content

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/brand"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store"
)

// Supported aspect ratios for Google Flow / Veo-3 renders.
const (
	AspectRatio9x16 = "9:16"
	AspectRatio16x9 = "16:9"
	AspectRatio1x1  = "1:1"
)

// Duration bounds for generated Veo-3 clips (seconds).
const (
	MinDurationSec     = 3
	MaxDurationSec     = 15
	DefaultDurationSec = 8
)

// ErrInvalidInput marks validation failures returned by FlowStudio.
var ErrInvalidInput = errors.New("content: invalid input")

// ValidationError carries a field path and a German user-facing message.
type ValidationError struct {
	Path    string
	Message string
}

func (e *ValidationError) Error() string { return e.Path + ": " + e.Message }
func (e *ValidationError) Unwrap() error { return ErrInvalidInput }

// FlowStore is the persistence subset needed by FlowStudio (*store.Store implements it).
type FlowStore interface {
	GetSource(ctx context.Context, id uuid.UUID) (*domain.Source, error)
	ListSources(ctx context.Context) ([]domain.Source, error)
	GetSourceItem(ctx context.Context, id uuid.UUID) (*domain.SourceItem, error)
	ListRecentSourceItems(ctx context.Context, sourceID *uuid.UUID, limit int) ([]domain.SourceItem, error)
	GetSourceContext(ctx context.Context, sourceID uuid.UUID) (*domain.SourceContext, error)
	ListSourceContexts(ctx context.Context, enabledOnly bool) ([]domain.SourceContext, error)
	GetCampaign(ctx context.Context, id uuid.UUID) (*domain.Campaign, error)
	CreateFlowPrompt(ctx context.Context, x *domain.FlowPrompt) error
	GetFlowPrompt(ctx context.Context, id uuid.UUID) (*domain.FlowPrompt, error)
	ListFlowPrompts(ctx context.Context, f store.FlowPromptFilter) ([]domain.FlowPrompt, error)
	DeleteFlowPrompt(ctx context.Context, id uuid.UUID) error
}

// Options configure a FlowStudio.
type Options struct {
	Store FlowStore
	Brand func() brand.Config
	Now   func() time.Time
}

// FlowStudio generates and manages Google Flow / Veo-3 video prompts.
type FlowStudio struct {
	st    FlowStore
	brand func() brand.Config
	now   func() time.Time
}

// NewFlowStudio builds a FlowStudio. Store may be nil for preview-only usage.
func NewFlowStudio(opts Options) *FlowStudio {
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	br := opts.Brand
	if br == nil {
		br = func() brand.Config { return brand.Config{Name: "Zenit Hosting"} }
	}
	return &FlowStudio{st: opts.Store, brand: br, now: now}
}

// PlatformPreset describes a target channel's default Flow / Veo-3 format.
type PlatformPreset struct {
	ID                  string `json:"id"`
	Label               string `json:"label"`
	DefaultAspectRatio  string `json:"defaultAspectRatio"`
	DefaultDurationSec  int    `json:"defaultDurationSec"`
	PublishPlatformHint string `json:"publishPlatformHint"`
	FormatSummary       string `json:"formatSummary"`
}

// PresetOption describes a selectable studio option (style, camera, lighting).
type PresetOption struct {
	ID          string `json:"id"`
	Label       string `json:"label"`
	Description string `json:"description"`
}

// StudioPresets is returned by GET /api/flow/presets to drive the studio UI.
type StudioPresets struct {
	Platforms    []PlatformPreset `json:"platforms"`
	AspectRatios []PresetOption   `json:"aspectRatios"`
	Styles       []PresetOption   `json:"styles"`
	Cameras      []PresetOption   `json:"cameras"`
	Lightings    []PresetOption   `json:"lightings"`
	DurationsSec []int            `json:"durationsSec"`
}

var platformPresets = []PlatformPreset{
	{ID: "tiktok", Label: "TikTok", DefaultAspectRatio: AspectRatio9x16, DefaultDurationSec: 8, PublishPlatformHint: domain.PlatformMeta, FormatSummary: "Vertikal 9:16, starker 1-Sekunden-Hook"},
	{ID: "instagram", Label: "Instagram Reels", DefaultAspectRatio: AspectRatio9x16, DefaultDurationSec: 8, PublishPlatformHint: domain.PlatformMeta, FormatSummary: "Vertikal 9:16, dynamischer Loop-Look"},
	{ID: "youtube_shorts", Label: "YouTube Shorts", DefaultAspectRatio: AspectRatio9x16, DefaultDurationSec: 8, PublishPlatformHint: domain.PlatformMeta, FormatSummary: "Vertikal 9:16, klarer Fokus im Mittelbereich"},
	{ID: "linkedin", Label: "LinkedIn", DefaultAspectRatio: AspectRatio16x9, DefaultDurationSec: 8, PublishPlatformHint: domain.PlatformLinkedIn, FormatSummary: "Querformat 16:9, moderner Infrastruktur-Look"},
	{ID: "youtube", Label: "YouTube", DefaultAspectRatio: AspectRatio16x9, DefaultDurationSec: 8, PublishPlatformHint: domain.PlatformLinkedIn, FormatSummary: "Querformat 16:9, cineastische B-Roll-Qualität"},
	{ID: "meta", Label: "Meta (Reels / Feed)", DefaultAspectRatio: AspectRatio9x16, DefaultDurationSec: 8, PublishPlatformHint: domain.PlatformMeta, FormatSummary: "Vertikal 9:16 für Reels & Stories"},
	{ID: "discord", Label: "Discord Community", DefaultAspectRatio: AspectRatio16x9, DefaultDurationSec: 6, PublishPlatformHint: domain.PlatformDiscord, FormatSummary: "Querformat 16:9, knackiger Teaser"},
	{ID: "mastodon", Label: "Mastodon", DefaultAspectRatio: AspectRatio16x9, DefaultDurationSec: 6, PublishPlatformHint: domain.PlatformMastodon, FormatSummary: "Querformat 16:9, sachlich & technisch"},
	{ID: "bluesky", Label: "Bluesky", DefaultAspectRatio: AspectRatio16x9, DefaultDurationSec: 6, PublishPlatformHint: domain.PlatformBluesky, FormatSummary: "Querformat 16:9, direkt & modern"},
	{ID: "x", Label: "X", DefaultAspectRatio: AspectRatio16x9, DefaultDurationSec: 6, PublishPlatformHint: domain.PlatformX, FormatSummary: "Querformat 16:9, schneller visueller Einstieg"},
}

var stylePresets = []PresetOption{
	{ID: "auto", Label: "Automatisch (nach Thema)", Description: "Wählt den passenden Look aus Kontext-Feed und Produktbereich."},
	{ID: "cyber_gaming", Label: "Gaming & Esport Cinematic", Description: "Atmosphärisches Gaming-Setup mit energiegeladenen Akzenten für Gameserver-Themen."},
	{ID: "datacenter_clean", Label: "Rechenzentrum & Cloud Tech", Description: "Präzise High-Tech-Serverästhetik mit ruhiger, vertrauenswürdiger Tiefe."},
	{ID: "product_showcase", Label: "Produkt- & Interface-Showcase", Description: "Moderner Tech-Showcase mit scharfer Tiefenstaffelung und klarem Fokus."},
	{ID: "community_vibe", Label: "Community & Creator Vibe", Description: "Authentisches, nahbares Creator-Setup ohne sterile Stock-Optik."},
	{ID: "cinematic_minimal", Label: "Cinematic Minimalistisch", Description: "Reduzierte, hochwertige Markenästhetik mit feinen Lichtreflexen."},
}

var cameraPresets = []PresetOption{
	{ID: "auto", Label: "Automatisch (nach Seitenverhältnis)", Description: "Optimiert Kamerafahrt und Framing für 9:16 oder 16:9."},
	{ID: "dolly_in", Label: "Sanfter Dolly-In", Description: "Kontinuierliche langsame Fahrt auf das Hauptmotiv zu."},
	{ID: "orbit", Label: "Orbital-Kamerafahrt", Description: "Gleichmäßiger Bogen um Hardware oder Setup mit Parallax-Tiefe."},
	{ID: "tracking_shot", Label: "Dynamischer Tracking-Shot", Description: "Fließende Bewegung entlang einer Serverreihe oder eines Gaming-Desks."},
	{ID: "aerial_reveal", Label: "Reveal / Crane-Shot", Description: "Dramatischer Auftakt von Detail zu weiter Raumansicht."},
	{ID: "macro_pan", Label: "Detail-Makro-Schwenk", Description: "Ruhiger Makro-Schwenk über Hardware, Status-LEDs und Texturen."},
}

var lightingPresets = []PresetOption{
	{ID: "auto", Label: "Automatisch", Description: "Stimmt Lichtfarbe und Kontrast auf Thema und Plattform ab."},
	{ID: "neon_cyber", Label: "Cyan & Cobalt Rim-Light", Description: "Kontrastreiche Cyan-/Blau-Kantenlichter mit dezenten warmen Akzenten."},
	{ID: "studio_clean", Label: "Sauberes Studio-Softlight", Description: "Ausgewogene, professionelle Ausleuchtung für LinkedIn & Produktclips."},
	{ID: "moody_datacenter", Label: "Moody Datacenter Glow", Description: "Tiefes Anthrazit, kühles Rack-Leuchten und subtile Lichtkegel."},
	{ID: "warm_creator", Label: "Warmes Creator-Desk-Licht", Description: "Gemütliche Raumstimmung mit Monitor-Glow und weichem Gegenlicht."},
}

// Presets returns all supported Flow Studio options.
func (s *FlowStudio) Presets() StudioPresets {
	return StudioPresets{
		Platforms: append([]PlatformPreset{}, platformPresets...),
		AspectRatios: []PresetOption{
			{ID: AspectRatio9x16, Label: "9:16 Vertikal", Description: "TikTok, Instagram Reels & YouTube Shorts"},
			{ID: AspectRatio16x9, Label: "16:9 Querformat", Description: "LinkedIn, YouTube & Discord"},
			{ID: AspectRatio1x1, Label: "1:1 Quadrat", Description: "Feed-Posts & universelle Vorschauen"},
		},
		Styles:       append([]PresetOption{}, stylePresets...),
		Cameras:      append([]PresetOption{}, cameraPresets...),
		Lightings:    append([]PresetOption{}, lightingPresets...),
		DurationsSec: []int{5, 6, 8, 10, 12},
	}
}

// ContextFeedChoice is one selectable Zenit-Hosting source or context item
// exposed to the Flow Studio UI.
type ContextFeedChoice struct {
	Kind                   string     `json:"kind"` // "source_item" or "context_entry"
	SourceID               uuid.UUID  `json:"sourceId"`
	SourceName             string     `json:"sourceName"`
	SourceType             string     `json:"sourceType"`
	SourceItemID           *uuid.UUID `json:"sourceItemId,omitempty"`
	ContextEntryID         string     `json:"contextEntryId,omitempty"`
	Title                  string     `json:"title"`
	Summary                string     `json:"summary"`
	URL                    string     `json:"url,omitempty"`
	PublishedAt            *time.Time `json:"publishedAt,omitempty"`
	Tags                   []string   `json:"tags,omitempty"`
	DefaultCampaignID      *uuid.UUID `json:"defaultCampaignId,omitempty"`
	RecommendedPlatform    string     `json:"recommendedPlatform"`
	RecommendedAspectRatio string     `json:"recommendedAspectRatio"`
}

// ListContextItems aggregates recent source items and active background
// context entries (prioritising context feeds) so the user can turn any
// Zenit-Hosting context item into a Google Flow prompt with one click.
func (s *FlowStudio) ListContextItems(ctx context.Context, sourceID *uuid.UUID, limit int) ([]ContextFeedChoice, error) {
	if s.st == nil {
		return []ContextFeedChoice{}, nil
	}
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	sources, err := s.st.ListSources(ctx)
	if err != nil {
		return nil, err
	}
	srcByID := make(map[uuid.UUID]domain.Source, len(sources))
	for _, src := range sources {
		srcByID[src.ID] = src
	}

	items, err := s.st.ListRecentSourceItems(ctx, sourceID, limit)
	if err != nil {
		return nil, err
	}
	choices := make([]ContextFeedChoice, 0, len(items))
	for _, it := range items {
		src, hasSrc := srcByID[it.SourceID]
		if sourceID == nil && hasSrc && !src.Enabled {
			continue
		}
		id := it.ID
		tags := extractTags(it.Raw)
		recPlat, recRatio := recommendFormat(it.Title+" "+it.Summary, src.TargetPlatforms)
		ts := it.CreatedAt
		if it.PublishedAt != nil {
			ts = *it.PublishedAt
		}
		summary := strings.TrimSpace(it.Summary)
		if summary == "" {
			summary = truncateRunes(it.Content, 300)
		}
		choices = append(choices, ContextFeedChoice{
			Kind:                   "source_item",
			SourceID:               it.SourceID,
			SourceName:             src.Name,
			SourceType:             src.Type,
			SourceItemID:           &id,
			Title:                  it.Title,
			Summary:                summary,
			URL:                    it.URL,
			PublishedAt:            &ts,
			Tags:                   tags,
			DefaultCampaignID:      src.DefaultCampaignID,
			RecommendedPlatform:    recPlat,
			RecommendedAspectRatio: recRatio,
		})
	}

	contexts, err := s.st.ListSourceContexts(ctx, sourceID == nil)
	if err != nil {
		return nil, err
	}
	now := s.now().UTC()
	for _, sc := range contexts {
		if sourceID != nil && sc.SourceID != *sourceID {
			continue
		}
		src, hasSrc := srcByID[sc.SourceID]
		if sourceID == nil && hasSrc && !src.Enabled {
			continue
		}
		updated := sc.UpdatedAt
		for _, entry := range sc.Entries {
			if !entry.Active(now) || strings.TrimSpace(entry.Title) == "" {
				continue
			}
			recPlat, recRatio := recommendFormat(entry.Title+" "+entry.Text, src.TargetPlatforms)
			choices = append(choices, ContextFeedChoice{
				Kind:                   "context_entry",
				SourceID:               sc.SourceID,
				SourceName:             sc.SourceName,
				SourceType:             src.Type,
				ContextEntryID:         entry.ID,
				Title:                  entry.Title,
				Summary:                truncateRunes(entry.Text, 300),
				URL:                    entry.URL,
				PublishedAt:            &updated,
				DefaultCampaignID:      src.DefaultCampaignID,
				RecommendedPlatform:    recPlat,
				RecommendedAspectRatio: recRatio,
			})
		}
	}

	// Put context-feed entries and context-feed items first, then newest first.
	sort.SliceStable(choices, func(i, j int) bool {
		ci := choices[i].SourceType == "context"
		cj := choices[j].SourceType == "context"
		if ci != cj {
			return ci
		}
		ti := time.Time{}
		if choices[i].PublishedAt != nil {
			ti = *choices[i].PublishedAt
		}
		tj := time.Time{}
		if choices[j].PublishedAt != nil {
			tj = *choices[j].PublishedAt
		}
		return ti.After(tj)
	})
	if len(choices) > limit {
		choices = choices[:limit]
	}
	return choices, nil
}

// GenerateRequest configures a Google Flow / Veo-3 prompt generation.
type GenerateRequest struct {
	SourceID         *uuid.UUID `json:"sourceId,omitempty"`
	SourceItemID     *uuid.UUID `json:"sourceItemId,omitempty"`
	ContextEntryID   string     `json:"contextEntryId,omitempty"`
	CampaignID       *uuid.UUID `json:"campaignId,omitempty"`
	Topic            string     `json:"topic,omitempty"`
	Brief            string     `json:"brief,omitempty"`
	TargetPlatform   string     `json:"targetPlatform,omitempty"`
	AspectRatio      string     `json:"aspectRatio,omitempty"`
	DurationSec      int        `json:"durationSec,omitempty"`
	StylePreset      string     `json:"stylePreset,omitempty"`
	CameraPreset     string     `json:"cameraPreset,omitempty"`
	LightingPreset   string     `json:"lightingPreset,omitempty"`
	SceneOverride    string     `json:"sceneOverride,omitempty"`
	CameraOverride   string     `json:"cameraOverride,omitempty"`
	LightingOverride string     `json:"lightingOverride,omitempty"`
	StyleOverride    string     `json:"styleOverride,omitempty"`
	AudioCueOverride string     `json:"audioCueOverride,omitempty"`
	IncludeAudio     *bool      `json:"includeAudio,omitempty"`
	Save             *bool      `json:"save,omitempty"`
}

// Generate builds a structured Google Flow / Veo-3 prompt and optionally
// persists it (default save=true when Store is configured).
func (s *FlowStudio) Generate(ctx context.Context, req GenerateRequest, actor string) (*domain.FlowPrompt, error) {
	req.Topic = strings.TrimSpace(req.Topic)
	req.Brief = strings.TrimSpace(req.Brief)
	req.ContextEntryID = strings.TrimSpace(req.ContextEntryID)
	req.TargetPlatform = strings.ToLower(strings.TrimSpace(req.TargetPlatform))
	req.AspectRatio = strings.TrimSpace(req.AspectRatio)

	var (
		sourceID     = req.SourceID
		sourceItemID = req.SourceItemID
		campaignID   = req.CampaignID
		contextTitle string
		contextText  string
		contextURL   string
		contextTags  []string
		sourceName   string
		targetPlats  []string
	)

	if req.SourceItemID != nil {
		if s.st == nil {
			return nil, &ValidationError{Path: "sourceItemId", Message: "Kontext-Item kann ohne Datenbank nicht geladen werden."}
		}
		item, err := s.st.GetSourceItem(ctx, *req.SourceItemID)
		if errors.Is(err, store.ErrNotFound) {
			return nil, &ValidationError{Path: "sourceItemId", Message: "Das ausgewählte Kontext-Feed-Item existiert nicht."}
		}
		if err != nil {
			return nil, err
		}
		sid := item.SourceID
		sourceID = &sid
		contextTitle = strings.TrimSpace(item.Title)
		contextText = strings.TrimSpace(item.Summary)
		if contextText == "" {
			contextText = strings.TrimSpace(item.Content)
		}
		contextURL = strings.TrimSpace(item.URL)
		contextTags = extractTags(item.Raw)
		if src, err := s.st.GetSource(ctx, item.SourceID); err == nil {
			sourceName = src.Name
			targetPlats = src.TargetPlatforms
			if campaignID == nil {
				campaignID = src.DefaultCampaignID
			}
		}
	} else if req.ContextEntryID != "" {
		if s.st == nil {
			return nil, &ValidationError{Path: "contextEntryId", Message: "Kontext-Eintrag kann ohne Datenbank nicht geladen werden."}
		}
		if req.SourceID == nil {
			return nil, &ValidationError{Path: "sourceId", Message: "Gib die Quelle für den Kontext-Eintrag an."}
		}
		sc, err := s.st.GetSourceContext(ctx, *req.SourceID)
		if errors.Is(err, store.ErrNotFound) {
			return nil, &ValidationError{Path: "contextEntryId", Message: "Für diese Quelle liegen keine Kontext-Einträge vor."}
		}
		if err != nil {
			return nil, err
		}
		sourceName = sc.SourceName
		var found *domain.ContextEntry
		for i := range sc.Entries {
			if sc.Entries[i].ID == req.ContextEntryID {
				found = &sc.Entries[i]
				break
			}
		}
		if found == nil {
			return nil, &ValidationError{Path: "contextEntryId", Message: "Der ausgewählte Kontext-Eintrag existiert nicht."}
		}
		contextTitle = strings.TrimSpace(found.Title)
		contextText = strings.TrimSpace(found.Text)
		contextURL = strings.TrimSpace(found.URL)
		if src, err := s.st.GetSource(ctx, *req.SourceID); err == nil {
			targetPlats = src.TargetPlatforms
			if campaignID == nil {
				campaignID = src.DefaultCampaignID
			}
		}
	} else if req.SourceID != nil && s.st != nil {
		src, err := s.st.GetSource(ctx, *req.SourceID)
		if errors.Is(err, store.ErrNotFound) {
			return nil, &ValidationError{Path: "sourceId", Message: "Die ausgewählte Quelle existiert nicht."}
		}
		if err != nil {
			return nil, err
		}
		sourceName = src.Name
		targetPlats = src.TargetPlatforms
		if campaignID == nil {
			campaignID = src.DefaultCampaignID
		}
	}

	var campaign *domain.Campaign
	if campaignID != nil && s.st != nil {
		c, err := s.st.GetCampaign(ctx, *campaignID)
		if errors.Is(err, store.ErrNotFound) {
			return nil, &ValidationError{Path: "campaignId", Message: "Die ausgewählte Kampagne existiert nicht."}
		}
		if err != nil {
			return nil, err
		}
		campaign = c
	}

	title := req.Topic
	if title == "" {
		title = contextTitle
	}
	if title == "" {
		return nil, &ValidationError{Path: "topic", Message: "Wähle ein Kontext-Feed-Item aus oder gib ein Thema ein."}
	}
	if len([]rune(title)) > 200 {
		return nil, &ValidationError{Path: "topic", Message: "Das Thema darf höchstens 200 Zeichen lang sein."}
	}
	if len([]rune(req.Brief)) > 2000 {
		return nil, &ValidationError{Path: "brief", Message: "Das Briefing darf höchstens 2000 Zeichen lang sein."}
	}
	for _, ov := range []struct {
		path string
		val  string
	}{
		{"sceneOverride", req.SceneOverride},
		{"cameraOverride", req.CameraOverride},
		{"lightingOverride", req.LightingOverride},
		{"styleOverride", req.StyleOverride},
		{"audioCueOverride", req.AudioCueOverride},
	} {
		if len([]rune(strings.TrimSpace(ov.val))) > 1000 {
			return nil, &ValidationError{Path: ov.path, Message: "Dieser Wert darf höchstens 1000 Zeichen lang sein."}
		}
	}
	req.StylePreset = strings.ToLower(strings.TrimSpace(req.StylePreset))
	req.CameraPreset = strings.ToLower(strings.TrimSpace(req.CameraPreset))
	req.LightingPreset = strings.ToLower(strings.TrimSpace(req.LightingPreset))
	if req.StylePreset != "" && !validPresetID(stylePresets, req.StylePreset) {
		return nil, &ValidationError{Path: "stylePreset", Message: fmt.Sprintf("Unbekanntes Stil-Preset „%s“.", req.StylePreset)}
	}
	if req.CameraPreset != "" && !validPresetID(cameraPresets, req.CameraPreset) {
		return nil, &ValidationError{Path: "cameraPreset", Message: fmt.Sprintf("Unbekanntes Kamera-Preset „%s“.", req.CameraPreset)}
	}
	if req.LightingPreset != "" && !validPresetID(lightingPresets, req.LightingPreset) {
		return nil, &ValidationError{Path: "lightingPreset", Message: fmt.Sprintf("Unbekanntes Licht-Preset „%s“.", req.LightingPreset)}
	}

	preset, err := resolvePlatformPreset(req.TargetPlatform, title+" "+contextText, targetPlats)
	if err != nil {
		return nil, err
	}

	aspectRatio := req.AspectRatio
	if aspectRatio == "" {
		aspectRatio = preset.DefaultAspectRatio
	}
	if !validAspectRatio(aspectRatio) {
		return nil, &ValidationError{Path: "aspectRatio", Message: "Erlaubte Seitenverhältnisse sind 9:16, 16:9 und 1:1."}
	}

	durationSec := req.DurationSec
	if durationSec == 0 {
		durationSec = preset.DefaultDurationSec
	}
	if durationSec < MinDurationSec || durationSec > MaxDurationSec {
		return nil, &ValidationError{
			Path:    "durationSec",
			Message: fmt.Sprintf("Die Videodauer muss zwischen %d und %d Sekunden liegen.", MinDurationSec, MaxDurationSec),
		}
	}

	br := s.brand()
	combined := strings.TrimSpace(strings.Join([]string{title, req.Brief, contextText}, " "))
	theme := detectTheme(combined, br)

	scene := strings.TrimSpace(req.SceneOverride)
	if scene == "" {
		scene = stripForbiddenPhrases(buildScene(title, req.Brief, contextText, campaign, br, theme, aspectRatio), br.ForbiddenPhrases)
	}
	camera := strings.TrimSpace(req.CameraOverride)
	if camera == "" {
		camera = buildCamera(req.CameraPreset, aspectRatio, theme)
	}
	lighting := strings.TrimSpace(req.LightingOverride)
	if lighting == "" {
		lighting = buildLighting(req.LightingPreset, theme, preset.ID)
	}
	style := strings.TrimSpace(req.StyleOverride)
	if style == "" {
		style = buildStyle(req.StylePreset, theme, preset.ID)
	}

	includeAudio := req.IncludeAudio == nil || *req.IncludeAudio
	audioCue := strings.TrimSpace(req.AudioCueOverride)
	if includeAudio && audioCue == "" {
		audioCue = buildAudioCue(theme, preset.ID)
	}
	negativePrompt := buildNegativePrompt(aspectRatio)
	fullPrompt := formatFlowPrompt(aspectRatio, durationSec, scene, camera, lighting, style, audioCue, negativePrompt)

	voiceover := buildVoiceoverScript(title, req.Brief, contextText, br, durationSec)
	hashtags := buildSuggestedHashtags(br, theme, contextTags, campaign)

	summaryParts := []string{}
	if sourceName != "" {
		summaryParts = append(summaryParts, sourceName)
	}
	if contextTitle != "" {
		summaryParts = append(summaryParts, contextTitle)
	}
	if contextURL != "" {
		summaryParts = append(summaryParts, contextURL)
	}

	metaMap := map[string]any{
		"theme":        theme,
		"stylePreset":  nonEmptyOr(req.StylePreset, "auto"),
		"cameraPreset": nonEmptyOr(req.CameraPreset, "auto"),
		"lightPreset":  nonEmptyOr(req.LightingPreset, "auto"),
		"platformHint": preset.PublishPlatformHint,
	}
	if contextURL != "" {
		metaMap["sourceUrl"] = contextURL
	}
	if campaign != nil {
		metaMap["campaignSlug"] = campaign.Slug
		metaMap["campaignName"] = campaign.Name
	}
	metaRaw, _ := json.Marshal(metaMap)

	fp := &domain.FlowPrompt{
		ID:                   uuid.New(),
		SourceID:             sourceID,
		SourceItemID:         sourceItemID,
		ContextEntryID:       req.ContextEntryID,
		CampaignID:           campaignID,
		Title:                truncateRunes(title, 200),
		TargetPlatform:       preset.ID,
		AspectRatio:          aspectRatio,
		DurationSec:          durationSec,
		Scene:                scene,
		CameraMovement:       camera,
		Lighting:             lighting,
		Style:                style,
		AudioCue:             audioCue,
		NegativePrompt:       negativePrompt,
		FullPrompt:           fullPrompt,
		VoiceoverScript:      voiceover,
		SuggestedHashtags:    hashtags,
		SourceContextSummary: strings.Join(summaryParts, " · "),
		Metadata:             metaRaw,
		CreatedBy:            nonEmptyOr(strings.TrimSpace(actor), "system:flow-studio"),
		CreatedAt:            s.now().UTC(),
	}

	shouldSave := req.Save == nil || *req.Save
	if shouldSave && s.st != nil {
		if err := s.st.CreateFlowPrompt(ctx, fp); err != nil {
			return nil, err
		}
	}
	return fp, nil
}

// Get loads a saved prompt by ID.
func (s *FlowStudio) Get(ctx context.Context, id uuid.UUID) (*domain.FlowPrompt, error) {
	if s.st == nil {
		return nil, store.ErrNotFound
	}
	return s.st.GetFlowPrompt(ctx, id)
}

// List returns saved prompts matching f.
func (s *FlowStudio) List(ctx context.Context, f store.FlowPromptFilter) ([]domain.FlowPrompt, error) {
	if s.st == nil {
		return []domain.FlowPrompt{}, nil
	}
	return s.st.ListFlowPrompts(ctx, f)
}

// Delete removes a saved prompt by ID.
func (s *FlowStudio) Delete(ctx context.Context, id uuid.UUID) error {
	if s.st == nil {
		return store.ErrNotFound
	}
	return s.st.DeleteFlowPrompt(ctx, id)
}

// --- prompt assembly helpers ------------------------------------------------

type promptTheme string

const (
	themeGameserver  promptTheme = "gameserver"
	themeVServer     promptTheme = "vserver"
	themeWebhosting  promptTheme = "webhosting"
	themeMaintenance promptTheme = "maintenance"
	themeGeneral     promptTheme = "general"
)

func resolvePlatformPreset(requested, text string, sourcePlatforms []string) (PlatformPreset, error) {
	if requested == "" {
		requested, _ = recommendFormat(text, sourcePlatforms)
	}
	// Accept common aliases.
	switch requested {
	case "reels", "ig", "instagram_reels":
		requested = "instagram"
	case "shorts", "yt_shorts":
		requested = "youtube_shorts"
	case "yt":
		requested = "youtube"
	}
	for _, p := range platformPresets {
		if p.ID == requested {
			return p, nil
		}
	}
	return PlatformPreset{}, &ValidationError{
		Path:    "targetPlatform",
		Message: fmt.Sprintf("Unbekannte Zielplattform „%s“ für das Flow-Studio.", requested),
	}
}

func validAspectRatio(ar string) bool {
	return ar == AspectRatio9x16 || ar == AspectRatio16x9 || ar == AspectRatio1x1
}

func validPresetID(presets []PresetOption, id string) bool {
	for _, p := range presets {
		if p.ID == id {
			return true
		}
	}
	return false
}

func recommendFormat(text string, sourcePlatforms []string) (platform, aspect string) {
	for _, p := range sourcePlatforms {
		switch strings.ToLower(strings.TrimSpace(p)) {
		case "tiktok", "instagram", "meta":
			return "instagram", AspectRatio9x16
		case "linkedin":
			return "linkedin", AspectRatio16x9
		}
	}
	lower := strings.ToLower(text)
	if containsAny(lower, "minecraft", "rust", "palworld", "valheim", "ark", "modpack", "wipe", "gaming", "gameserver") {
		return "tiktok", AspectRatio9x16
	}
	if containsAny(lower, "wartung", "rechenzentrum", "vserver", "vps", "linux", "uptime", "infrastruktur", "webhosting", "release") {
		return "linkedin", AspectRatio16x9
	}
	return "tiktok", AspectRatio9x16
}

func detectTheme(text string, br brand.Config) promptTheme {
	lower := strings.ToLower(text)
	if containsAny(lower, "wartung", "störung", "outage", "maintenance", "ddos", "netzwerk", "update", "patch") {
		return themeMaintenance
	}
	if containsAny(lower, "minecraft", "rust", "ark", "valheim", "palworld", "gameserver", "modpack", "mods", "wipe", "slots", "gaming", "clan") {
		return themeGameserver
	}
	if containsAny(lower, "vserver", "vps", "root", "nvme", "linux", "docker", "bot", "teamspeak", "cpu", "ram", "kubernetes") {
		return themeVServer
	}
	if containsAny(lower, "webhosting", "website", "wordpress", "ssl", "domain", "forum", "blog", "mail", "e-mail") {
		return themeWebhosting
	}
	for _, prod := range br.Products {
		for _, kw := range prod.Keywords {
			if kw != "" && strings.Contains(lower, strings.ToLower(kw)) {
				name := strings.ToLower(prod.Name)
				switch {
				case strings.Contains(name, "game"):
					return themeGameserver
				case strings.Contains(name, "vserver") || strings.Contains(name, "vps"):
					return themeVServer
				case strings.Contains(name, "web"):
					return themeWebhosting
				}
			}
		}
	}
	return themeGeneral
}

func buildScene(title, brief, contextText string, campaign *domain.Campaign, br brand.Config, theme promptTheme, aspectRatio string) string {
	brandName := strings.TrimSpace(br.Name)
	if brandName == "" {
		brandName = "Zenit Hosting"
	}
	focus := sanitizeContextSnippet(title, 110)
	detail := sanitizeContextSnippet(nonEmptyOr(brief, contextText), 200)
	framing := "vertical 9:16 portrait composition keeping the focal subject centered for mobile safe zones"
	if aspectRatio == AspectRatio16x9 {
		framing = "cinematic 16:9 widescreen composition with balanced foreground and background depth"
	} else if aspectRatio == AspectRatio1x1 {
		framing = "balanced 1:1 square studio composition centered on the hero subject"
	}

	var setting string
	switch theme {
	case themeGameserver:
		setting = fmt.Sprintf("An atmospheric European gaming studio transitioning seamlessly into a sleek high-performance %s server rack glowing with crisp teal status telemetry, visualizing low-latency multiplayer gameplay inspired by %q", brandName, focus)
	case themeVServer:
		setting = fmt.Sprintf("A modern minimalist server engineering workstation overlooking a dark-glass European datacenter aisle with NVMe blades and live infrastructure pulse indicators for %s, centered on %q", brandName, focus)
	case themeWebhosting:
		setting = fmt.Sprintf("A creative developer workspace with an ultrawide monitor showing a clean modern web interface launching smoothly while subtle optical fiber light trails converge into a glowing %s cloud node, illustrating %q", brandName, focus)
	case themeMaintenance:
		setting = fmt.Sprintf("A calm, ultra-clean German datacenter corridor where precision fiber-optic status lights synchronize from amber to steady emerald green, symbolizing reliable %s engineering for %q", brandName, focus)
	default:
		setting = fmt.Sprintf("A sleek modern tech environment blending a gamer-friendly desk setup with crisp %s cloud server hardware in motion, highlighting %q", brandName, focus)
	}

	parts := []string{setting, framing}
	if detail != "" {
		parts = append(parts, "visual storytelling cues drawn from: "+detail)
	}
	if campaign != nil && strings.TrimSpace(campaign.Name) != "" {
		parts = append(parts, fmt.Sprintf("aligned with campaign mood %q", sanitizeContextSnippet(campaign.Name, 80)))
	}
	return strings.Join(parts, ". ") + "."
}

func buildCamera(preset, aspectRatio string, theme promptTheme) string {
	switch strings.ToLower(strings.TrimSpace(preset)) {
	case "dolly_in":
		return "Smooth motorized dolly-in push on a 35mm cinema prime lens, shallow depth of field (f/2.0), steady gimbal motion with zero jitter."
	case "orbit":
		return "Fluid 120-degree orbital arc around the central hardware subject on a 50mm lens, rich parallax between foreground cables and background bokeh."
	case "tracking_shot":
		return "Dynamic low-angle tracking shot gliding along the illuminated hardware aisle, subtle speed ramp into the hero frame at 24fps."
	case "aerial_reveal":
		return "Elevated crane reveal starting tight on glowing status LEDs and pulling back smoothly to showcase the full environment in crisp focus."
	case "macro_pan":
		return "Intimate macro lateral pan across brushed anodized aluminum, fiber connectors and subtle light reflections, ultra-smooth focus pull."
	}
	if aspectRatio == AspectRatio9x16 {
		if theme == themeGameserver {
			return "Energetic smooth dolly-in on a 28mm cinema lens with vertical 9:16 lead-in motion, crisp hook in the first second and clean center framing."
		}
		return "Vertical-first gimbal push-in on a 35mm lens, subtle parallax sweep keeping the subject cleanly framed above lower caption safe areas."
	}
	if theme == themeMaintenance || theme == themeVServer {
		return "Measured widescreen Steadicam glide on a 40mm anamorphic lens, deliberate pace conveying technical precision and stability."
	}
	return "Cinematic slow dolly-in combined with a gentle horizontal parallax drift on a 35mm cinema lens, natural motion blur at 24fps."
}

func buildLighting(preset string, theme promptTheme, platform string) string {
	switch strings.ToLower(strings.TrimSpace(preset)) {
	case "neon_cyber":
		return "Deep charcoal shadows sculpted by electric cyan and cobalt rim lights, subtle warm amber practical desk accents and soft volumetric haze."
	case "studio_clean":
		return "Balanced cool-white diffused key light with soft natural fill, clean specular highlights on metallic surfaces and high legibility."
	case "moody_datacenter":
		return "Low-key architectural datacenter lighting, crisp cool blue rack glow, subtle floor reflections and controlled contrast."
	case "warm_creator":
		return "Cozy twilight room ambience with warm tungsten practical lamp glow balanced against cool monitor bounce light."
	}
	if platform == "linkedin" || theme == themeMaintenance {
		return "Clean architectural studio lighting with soft cool-blue datacenter accents, crisp specular reflections and zero harsh glare."
	}
	if theme == themeGameserver {
		return "Vibrant cyan and electric-blue rim lighting paired with warm desk ambient glow, subtle volumetric depth and natural skin/surface tones."
	}
	return "Modern high-contrast tech lighting: cool sapphire hardware accents balanced by soft neutral key light and gentle rim separation."
}

func buildStyle(preset string, theme promptTheme, platform string) string {
	switch strings.ToLower(strings.TrimSpace(preset)) {
	case "cyber_gaming":
		return "Photorealistic high-end gaming commercial cinematography, 4K UHD, crisp micro-textures, authentic European esports aesthetic, subtle film grain."
	case "datacenter_clean":
		return "Ultra-clean photorealistic industrial tech documentary style, 4K sharp optical glass look, refined color grading, trustworthy modern European cloud brand."
	case "product_showcase":
		return "Sleek flagship hardware reveal film, razor-sharp focus, smooth physical motion, minimalist dark-mode color palette with teal highlights."
	case "community_vibe":
		return "Authentic creator-shot cinematic realism, natural handheld polish, relatable gamer & admin workspace, rich color depth without sterile stock vibes."
	case "cinematic_minimal":
		return "Minimalist prestige tech cinematography, clean geometry, restrained teal-and-slate palette, natural lens falloff, 4K."
	}
	if platform == "linkedin" || theme == themeVServer || theme == themeMaintenance {
		return "Photorealistic modern European cloud & infrastructure cinematography, 4K clarity, refined teal-and-slate color grade, authentic hardware detail, zero corporate stock-photo clichés."
	}
	if theme == themeGameserver {
		return "High-impact photorealistic gaming & hosting reel cinematography, 4K UHD, tactile hardware and desk details, crisp modern color grading with signature cyan-indigo accents."
	}
	return "Photorealistic modern tech brand cinematography, 4K sharpness, natural depth of field, cohesive dark-slate and cyan visual language."
}

func buildAudioCue(theme promptTheme, platform string) string {
	switch theme {
	case themeGameserver:
		return "Crisp tactile mechanical keyboard clicks, subtle low-end server power-up whoosh, upbeat modern electronic synth pulse; no spoken dialogue."
	case themeMaintenance:
		return "Calm ambient datacenter air hum, soft precision relay chime, minimal atmospheric synth pad; no spoken dialogue."
	case themeVServer:
		return "Subtle high-tech server hum, clean rhythmic digital pulse, restrained modern ambient beat; no spoken dialogue."
	default:
		if platform == "linkedin" || platform == "youtube" {
			return "Clean minimalist modern tech ambient score with subtle tactile transitions; no spoken dialogue."
		}
		return "Modern punchy electronic underscore with subtle hardware transition foley; no spoken dialogue."
	}
}

func buildNegativePrompt(aspectRatio string) string {
	base := "readable text overlays, subtitles, watermarks, distorted hands, fake gibberish UI letters, shaky low-res footage, generic corporate stock-photo smiles, sudden morphing artifacts"
	if aspectRatio == AspectRatio9x16 {
		return base + ", letterbox black bars, horizontal cropping"
	}
	return base + ", vertical pillarbox bars"
}

func formatFlowPrompt(aspectRatio string, durationSec int, scene, camera, lighting, style, audioCue, negativePrompt string) string {
	orientation := "Landscape"
	switch aspectRatio {
	case AspectRatio9x16:
		orientation = "Vertical"
	case AspectRatio1x1:
		orientation = "Square"
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "[Google Flow / Veo-3 | %s %s | %ds]\n", aspectRatio, orientation, durationSec)
	fmt.Fprintf(&sb, "Scene: %s\n", scene)
	fmt.Fprintf(&sb, "Camera: %s\n", camera)
	fmt.Fprintf(&sb, "Lighting: %s\n", lighting)
	fmt.Fprintf(&sb, "Style: %s\n", style)
	if audioCue != "" {
		fmt.Fprintf(&sb, "Audio: %s\n", audioCue)
	}
	if negativePrompt != "" {
		fmt.Fprintf(&sb, "Avoid: %s\n", negativePrompt)
	}
	return strings.TrimSpace(sb.String())
}

func buildVoiceoverScript(title, brief, contextText string, br brand.Config, durationSec int) string {
	lead := strings.TrimSpace(title)
	extra := strings.TrimSpace(brief)
	if extra == "" {
		extra = strings.TrimSpace(contextText)
	}
	cta := "Schau direkt bei Zenit Hosting vorbei."
	if len(br.CTAs) > 0 && strings.TrimSpace(br.CTAs[0]) != "" {
		cta = strings.TrimSpace(br.CTAs[0])
		if !strings.HasSuffix(cta, ".") && !strings.HasSuffix(cta, "!") {
			cta += "."
		}
	}
	maxWords := durationSec * 2 // ~2 German words/sec for natural pacing
	if maxWords < 10 {
		maxWords = 10
	}
	script := lead
	if !strings.HasSuffix(script, ".") && !strings.HasSuffix(script, "!") && !strings.HasSuffix(script, "?") {
		script += "."
	}
	if extra != "" && len(strings.Fields(script)) < maxWords-6 {
		firstSentence := firstSentenceOf(extra, 100)
		if firstSentence != "" && !strings.EqualFold(firstSentence, lead) {
			script += " " + firstSentence
		}
	}
	script = strings.TrimSpace(script + " " + cta)
	return stripForbiddenPhrases(script, br.ForbiddenPhrases)
}

func buildSuggestedHashtags(br brand.Config, theme promptTheme, contextTags []string, campaign *domain.Campaign) []string {
	seen := map[string]bool{}
	out := []string{}
	add := func(tag string) {
		tag = strings.TrimLeft(strings.TrimSpace(tag), "#")
		tag = strings.ReplaceAll(tag, " ", "")
		if tag == "" {
			return
		}
		key := strings.ToLower(tag)
		if seen[key] || len(out) >= 6 {
			return
		}
		seen[key] = true
		out = append(out, tag)
	}
	for _, t := range br.DefaultHashtags {
		add(t)
	}
	switch theme {
	case themeGameserver:
		add("Gameserver")
		add("Gaming")
	case themeVServer:
		add("VServer")
		add("Linux")
	case themeWebhosting:
		add("Webhosting")
		add("WebDev")
	case themeMaintenance:
		add("ServerUpdate")
		add("Hosting")
	default:
		add("ZenitHosting")
		add("CloudHosting")
	}
	for _, t := range contextTags {
		add(t)
	}
	if campaign != nil && campaign.Slug != "" {
		add(strings.ReplaceAll(campaign.Slug, "-", ""))
	}
	return out
}

func stripForbiddenPhrases(text string, forbidden []string) string {
	out := text
	for _, phrase := range forbidden {
		p := strings.TrimSpace(phrase)
		if p == "" {
			continue
		}
		re, err := regexp.Compile("(?i)" + regexp.QuoteMeta(p))
		if err != nil {
			continue
		}
		out = re.ReplaceAllString(out, " ")
	}
	return strings.Join(strings.Fields(out), " ")
}

func extractTags(raw json.RawMessage) []string {
	if len(raw) == 0 {
		return nil
	}
	var m struct {
		Tags []string `json:"tags"`
	}
	if json.Unmarshal(raw, &m) != nil || len(m.Tags) == 0 {
		return nil
	}
	return m.Tags
}

func sanitizeContextSnippet(s string, maxRunes int) string {
	s = strings.Join(strings.Fields(strings.TrimSpace(s)), " ")
	s = strings.ReplaceAll(s, "\"", "'")
	return truncateRunes(s, maxRunes)
}

func firstSentenceOf(s string, maxRunes int) string {
	s = strings.Join(strings.Fields(strings.TrimSpace(s)), " ")
	for _, sep := range []string{". ", "! ", "? "} {
		if idx := strings.Index(s, sep); idx > 0 && idx < maxRunes {
			return strings.TrimSpace(s[:idx+1])
		}
	}
	out := truncateRunes(s, maxRunes)
	if out != "" && !strings.HasSuffix(out, ".") && !strings.HasSuffix(out, "!") && !strings.HasSuffix(out, "?") && !strings.HasSuffix(out, "…") {
		out += "."
	}
	return out
}

func truncateRunes(s string, max int) string {
	r := []rune(strings.TrimSpace(s))
	if max <= 0 || len(r) <= max {
		return string(r)
	}
	return strings.TrimSpace(string(r[:max-1])) + "…"
}

func containsAny(haystack string, needles ...string) bool {
	for _, n := range needles {
		if strings.Contains(haystack, n) {
			return true
		}
	}
	return false
}

func nonEmptyOr(v, fallback string) string {
	if strings.TrimSpace(v) != "" {
		return strings.TrimSpace(v)
	}
	return fallback
}
