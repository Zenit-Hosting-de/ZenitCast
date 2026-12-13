package content

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/brand"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store"
)

type memFlowStore struct {
	sources  map[uuid.UUID]domain.Source
	items    map[uuid.UUID]domain.SourceItem
	contexts map[uuid.UUID]domain.SourceContext
	camps    map[uuid.UUID]domain.Campaign
	prompts  map[uuid.UUID]domain.FlowPrompt
}

func newMemFlowStore() *memFlowStore {
	return &memFlowStore{
		sources:  map[uuid.UUID]domain.Source{},
		items:    map[uuid.UUID]domain.SourceItem{},
		contexts: map[uuid.UUID]domain.SourceContext{},
		camps:    map[uuid.UUID]domain.Campaign{},
		prompts:  map[uuid.UUID]domain.FlowPrompt{},
	}
}

func (m *memFlowStore) GetSource(_ context.Context, id uuid.UUID) (*domain.Source, error) {
	s, ok := m.sources[id]
	if !ok {
		return nil, store.ErrNotFound
	}
	return &s, nil
}

func (m *memFlowStore) ListSources(_ context.Context) ([]domain.Source, error) {
	out := make([]domain.Source, 0, len(m.sources))
	for _, s := range m.sources {
		out = append(out, s)
	}
	return out, nil
}

func (m *memFlowStore) GetSourceItem(_ context.Context, id uuid.UUID) (*domain.SourceItem, error) {
	it, ok := m.items[id]
	if !ok {
		return nil, store.ErrNotFound
	}
	return &it, nil
}

func (m *memFlowStore) ListRecentSourceItems(_ context.Context, sourceID *uuid.UUID, _ int) ([]domain.SourceItem, error) {
	out := make([]domain.SourceItem, 0, len(m.items))
	for _, it := range m.items {
		if sourceID != nil && it.SourceID != *sourceID {
			continue
		}
		out = append(out, it)
	}
	return out, nil
}

func (m *memFlowStore) GetSourceContext(_ context.Context, sourceID uuid.UUID) (*domain.SourceContext, error) {
	c, ok := m.contexts[sourceID]
	if !ok {
		return nil, store.ErrNotFound
	}
	return &c, nil
}

func (m *memFlowStore) ListSourceContexts(_ context.Context, _ bool) ([]domain.SourceContext, error) {
	out := make([]domain.SourceContext, 0, len(m.contexts))
	for _, c := range m.contexts {
		out = append(out, c)
	}
	return out, nil
}

func (m *memFlowStore) GetCampaign(_ context.Context, id uuid.UUID) (*domain.Campaign, error) {
	c, ok := m.camps[id]
	if !ok {
		return nil, store.ErrNotFound
	}
	return &c, nil
}

func (m *memFlowStore) CreateFlowPrompt(_ context.Context, x *domain.FlowPrompt) error {
	if x.ID == uuid.Nil {
		x.ID = uuid.New()
	}
	m.prompts[x.ID] = *x
	return nil
}

func (m *memFlowStore) GetFlowPrompt(_ context.Context, id uuid.UUID) (*domain.FlowPrompt, error) {
	p, ok := m.prompts[id]
	if !ok {
		return nil, store.ErrNotFound
	}
	return &p, nil
}

func (m *memFlowStore) ListFlowPrompts(_ context.Context, f store.FlowPromptFilter) ([]domain.FlowPrompt, error) {
	out := []domain.FlowPrompt{}
	for _, p := range m.prompts {
		if f.CampaignID != nil && (p.CampaignID == nil || *p.CampaignID != *f.CampaignID) {
			continue
		}
		if f.TargetPlatform != "" && p.TargetPlatform != f.TargetPlatform {
			continue
		}
		if f.AspectRatio != "" && p.AspectRatio != f.AspectRatio {
			continue
		}
		out = append(out, p)
	}
	return out, nil
}

func (m *memFlowStore) DeleteFlowPrompt(_ context.Context, id uuid.UUID) error {
	if _, ok := m.prompts[id]; !ok {
		return store.ErrNotFound
	}
	delete(m.prompts, id)
	return nil
}

func testBrand() brand.Config {
	return brand.Config{
		Name:             "Zenit Hosting",
		DefaultHashtags:  []string{"ZenitHosting", "Gameserver"},
		ForbiddenPhrases: []string{"billig", "100% Uptime"},
		CTAs:             []string{"Jetzt Server mieten"},
	}
}

func TestFlowStudioGenerateFromContextFeedItem(t *testing.T) {
	ms := newMemFlowStore()
	campID := uuid.New()
	ms.camps[campID] = domain.Campaign{ID: campID, Slug: "minecraft-modpacks", Name: "Minecraft Modpacks", Active: true}

	srcID := uuid.New()
	ms.sources[srcID] = domain.Source{
		ID:                srcID,
		Type:              "context",
		Name:              "Zenit Kontext-Feed",
		Enabled:           true,
		DefaultCampaignID: &campID,
	}
	itemID := uuid.New()
	now := time.Date(2026, 12, 13, 0, 30, 0, 0, time.UTC)
	ms.items[itemID] = domain.SourceItem{
		ID:          itemID,
		SourceID:    srcID,
		ExternalID:  "mc-modpacks-2026",
		Title:       "Minecraft Modpacks mit 1-Klick-Installer auf Zenit Gameservern",
		Summary:     "Starte Modpacks ohne FTP-Gefummel und ohne billig wirkende Einrichtung.",
		URL:         "https://zenit-hosting.de/gameserver",
		PublishedAt: &now,
		Raw:         json.RawMessage(`{"tags":["Minecraft","Modpacks"]}`),
		CreatedAt:   now,
	}

	studio := NewFlowStudio(Options{
		Store: ms,
		Brand: testBrand,
		Now:   func() time.Time { return now },
	})

	fp, err := studio.Generate(context.Background(), GenerateRequest{
		SourceItemID:   &itemID,
		TargetPlatform: "tiktok",
	}, "editor1")
	if err != nil {
		t.Fatalf("Generate failed: %v", err)
	}
	if fp.AspectRatio != AspectRatio9x16 {
		t.Errorf("AspectRatio = %q, want 9:16", fp.AspectRatio)
	}
	if fp.DurationSec != 8 {
		t.Errorf("DurationSec = %d, want 8", fp.DurationSec)
	}
	if fp.CampaignID == nil || *fp.CampaignID != campID {
		t.Errorf("expected campaign inherited from source, got %v", fp.CampaignID)
	}
	if !strings.Contains(fp.FullPrompt, "9:16 Vertical | 8s") || !strings.Contains(fp.FullPrompt, "Scene:") || !strings.Contains(fp.FullPrompt, "Camera:") || !strings.Contains(fp.FullPrompt, "Lighting:") || !strings.Contains(fp.FullPrompt, "Style:") {
		t.Errorf("FullPrompt missing structured fields:\n%s", fp.FullPrompt)
	}
	if strings.Contains(strings.ToLower(fp.VoiceoverScript), "billig") {
		t.Errorf("VoiceoverScript contains forbidden phrase: %q", fp.VoiceoverScript)
	}
	if len(ms.prompts) != 1 {
		t.Fatalf("expected prompt persisted, got %d", len(ms.prompts))
	}

	// LinkedIn defaults to 16:9 landscape.
	fpLI, err := studio.Generate(context.Background(), GenerateRequest{
		Topic:          "NVMe VServer Cluster Upgrade im Frankfurter Rechenzentrum",
		TargetPlatform: "linkedin",
		DurationSec:    10,
		StylePreset:    "datacenter_clean",
		CameraPreset:   "tracking_shot",
		LightingPreset: "moody_datacenter",
	}, "editor1")
	if err != nil {
		t.Fatalf("LinkedIn generate failed: %v", err)
	}
	if fpLI.AspectRatio != AspectRatio16x9 || fpLI.DurationSec != 10 {
		t.Fatalf("LinkedIn format = %s/%ds, want 16:9/10s", fpLI.AspectRatio, fpLI.DurationSec)
	}
	if !strings.Contains(fpLI.FullPrompt, "16:9 Landscape | 10s") {
		t.Errorf("unexpected LinkedIn FullPrompt:\n%s", fpLI.FullPrompt)
	}
}

func TestFlowStudioContextEntryAndValidation(t *testing.T) {
	ms := newMemFlowStore()
	srcID := uuid.New()
	now := time.Date(2026, 12, 13, 0, 30, 0, 0, time.UTC)
	future := now.Add(24 * time.Hour)
	past := now.Add(-24 * time.Hour)
	ms.sources[srcID] = domain.Source{ID: srcID, Type: "context", Name: "Zenit Angebote", Enabled: true}
	ms.contexts[srcID] = domain.SourceContext{
		SourceID:   srcID,
		SourceName: "Zenit Angebote",
		UpdatedAt:  now,
		Entries: []domain.ContextEntry{
			{ID: "ctx-active", Title: "Palworld Dedicated Server mit DDoS-Schutz", Text: "Sofort spielbereit mit automatischen Backups.", ValidUntil: &future},
			{ID: "ctx-expired", Title: "Abgelaufene Aktion", Text: "Nicht mehr gültig.", ValidUntil: &past},
		},
	}

	studio := NewFlowStudio(Options{Store: ms, Brand: testBrand, Now: func() time.Time { return now }})

	choices, err := studio.ListContextItems(context.Background(), nil, 20)
	if err != nil {
		t.Fatalf("ListContextItems: %v", err)
	}
	if len(choices) != 1 || choices[0].ContextEntryID != "ctx-active" {
		t.Fatalf("expected only active context entry, got %+v", choices)
	}

	saveFalse := false
	fp, err := studio.Generate(context.Background(), GenerateRequest{
		SourceID:       &srcID,
		ContextEntryID: "ctx-active",
		TargetPlatform: "youtube_shorts",
		Save:           &saveFalse,
	}, "editor1")
	if err != nil {
		t.Fatalf("Generate from context entry: %v", err)
	}
	if fp.AspectRatio != AspectRatio9x16 || len(ms.prompts) != 0 {
		t.Fatalf("preview prompt unexpected: ratio=%s saved=%d", fp.AspectRatio, len(ms.prompts))
	}

	// Validation errors.
	for name, req := range map[string]GenerateRequest{
		"empty":          {},
		"bad ratio":      {Topic: "Test", AspectRatio: "4:3"},
		"short duration": {Topic: "Test", DurationSec: 1},
		"long duration":  {Topic: "Test", DurationSec: 60},
		"bad platform":   {Topic: "Test", TargetPlatform: "myspace"},
		"bad style":      {Topic: "Test", StylePreset: "unknown_style"},
		"bad camera":     {Topic: "Test", CameraPreset: "unknown_camera"},
		"bad lighting":   {Topic: "Test", LightingPreset: "unknown_light"},
		"long brief":     {Topic: "Test", Brief: strings.Repeat("a", 2001)},
		"long override":  {Topic: "Test", SceneOverride: strings.Repeat("b", 1001)},
	} {
		if _, err := studio.Generate(context.Background(), req, "editor"); !errors.Is(err, ErrInvalidInput) {
			t.Errorf("%s: expected ErrInvalidInput, got %v", name, err)
		}
	}
}

func TestStripForbiddenPhrasesUnicodeAndScene(t *testing.T) {
	// Turkish dotted capital I (İ, U+0130) changes byte length on strings.ToLower.
	got := stripForbiddenPhrases("İstanbul Hosting ist nicht billig, sondern stabil mit 100% Uptime.", []string{"billig", "100% Uptime"})
	if strings.Contains(strings.ToLower(got), "billig") || strings.Contains(strings.ToLower(got), "100% uptime") {
		t.Fatalf("forbidden phrases remained: %q", got)
	}
	if !strings.Contains(got, "İstanbul") {
		t.Fatalf("unexpectedly mangled unicode prefix: %q", got)
	}

	studio := NewFlowStudio(Options{Brand: testBrand})
	saveFalse := false
	fp, err := studio.Generate(context.Background(), GenerateRequest{
		Topic: "İstanbul VServer ohne billig Hosting",
		Brief: "Keine 100% Uptime Versprechen, sondern transparente Qualität.",
		Save:  &saveFalse,
	}, "editor")
	if err != nil {
		t.Fatalf("Generate failed: %v", err)
	}
	for _, field := range []string{fp.Scene, fp.FullPrompt, fp.VoiceoverScript} {
		lower := strings.ToLower(field)
		if strings.Contains(lower, "billig") || strings.Contains(lower, "100% uptime") {
			t.Errorf("forbidden phrase leaked into prompt output: %q", field)
		}
	}
}

func TestFlowStudioSourceValidationAndDisabledFiltering(t *testing.T) {
	ms := newMemFlowStore()
	now := time.Date(2026, 12, 13, 0, 30, 0, 0, time.UTC)
	campID := uuid.New()
	ms.camps[campID] = domain.Campaign{ID: campID, Slug: "infra", Name: "Infra", Active: true}

	enabledSrcID := uuid.New()
	disabledSrcID := uuid.New()
	ms.sources[enabledSrcID] = domain.Source{
		ID:                enabledSrcID,
		Type:              "context",
		Name:              "Aktiv",
		Enabled:           true,
		DefaultCampaignID: &campID,
		TargetPlatforms:   []string{"linkedin"},
	}
	ms.sources[disabledSrcID] = domain.Source{
		ID:      disabledSrcID,
		Type:    "context",
		Name:    "Deaktiviert",
		Enabled: false,
	}
	ms.items[uuid.New()] = domain.SourceItem{ID: uuid.New(), SourceID: enabledSrcID, Title: "Aktives Item", CreatedAt: now}
	ms.items[uuid.New()] = domain.SourceItem{ID: uuid.New(), SourceID: disabledSrcID, Title: "Deaktiviertes Item", CreatedAt: now}
	ms.contexts[disabledSrcID] = domain.SourceContext{
		SourceID:   disabledSrcID,
		SourceName: "Deaktiviert",
		UpdatedAt:  now,
		Entries:    []domain.ContextEntry{{ID: "off-1", Title: "Aus", Text: "Sollte ausgeblendet sein"}},
	}

	studio := NewFlowStudio(Options{Store: ms, Brand: testBrand, Now: func() time.Time { return now }})

	// Listing all context items excludes disabled sources.
	choices, err := studio.ListContextItems(context.Background(), nil, 20)
	if err != nil {
		t.Fatalf("ListContextItems: %v", err)
	}
	if len(choices) != 1 || choices[0].SourceID != enabledSrcID {
		t.Fatalf("expected only enabled source items, got %+v", choices)
	}

	// Standalone unknown sourceId returns ErrInvalidInput (422) instead of DB FK error.
	missingID := uuid.New()
	if _, err := studio.Generate(context.Background(), GenerateRequest{SourceID: &missingID, Topic: "Test"}, "editor"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for unknown sourceId, got %v", err)
	}

	// Standalone valid sourceId inherits default campaign and target platform.
	fp, err := studio.Generate(context.Background(), GenerateRequest{SourceID: &enabledSrcID, Topic: "Rechenzentrum Tour"}, "editor")
	if err != nil {
		t.Fatalf("Generate with sourceId: %v", err)
	}
	if fp.CampaignID == nil || *fp.CampaignID != campID || fp.TargetPlatform != "linkedin" || fp.AspectRatio != AspectRatio16x9 {
		t.Fatalf("expected inherited campaign/platform from source, got %+v", fp)
	}
}
